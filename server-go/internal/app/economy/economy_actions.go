package economy

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"sort"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/gamedata"
	"github.com/bangbang/server-go/internal/protocol"
	pgstore "github.com/bangbang/server-go/internal/store/postgres"
	"github.com/bangbang/server-go/internal/store/postgres/sqlcdb"
)

const (
	// MsgCEconomyV1Request is the HTML5 economy-v1 C->S opcode (sell, dismantle, feed).
	MsgCEconomyV1Request uint16 = 60004
	// MsgSEconomyV1Reply is the HTML5 economy-v1 S->C JSON reply opcode.
	MsgSEconomyV1Reply uint16 = 60005

	economyV1Version         = 1
	economyV1PreviewSeconds  = 120
	economyV1MaxRows         = 135
	economyV1MaxRequestBytes = 32768
	economyV1MaxReplyBytes   = 60000
	economyReceiptPrefix     = "economy_v1:"
)

// EconomyV1Result holds encoded native delta frames + the JSON S60005 reply frame.
type EconomyV1Result struct {
	Frames       [][]byte
	Mutated      bool
	BoosterScore *int
	ErrorMsg     string
}

type economyError struct {
	code    string
	message string
	details map[string]any
}

func (e *economyError) Error() string { return e.message }

func newEconomyError(code, msg string, details ...map[string]any) *economyError {
	var det map[string]any
	if len(details) > 0 {
		det = details[0]
	}
	return &economyError{code: code, message: msg, details: det}
}

type economyItemRef struct {
	Container  int    `json:"container"`
	UUID       string `json:"uuid"`
	TemplateID uint32 `json:"template_id"`
	Count      int    `json:"count"`
	SlotNo     int    `json:"slot_no"`
	Quantity   int    `json:"quantity,omitempty"`
}

type economyRequest struct {
	V           int
	RequestID   string
	OperationID string
	Action      string
	Intent      map[string]any
	Proof       *shopProof
	IntentKind  string
	Items       []economyItemRef
	Helper      *economyItemRef
	Chips       []economyItemRef
	Level       int
	Exp         int
	DiscardExp  int
}

func parseStrictJSONObject(raw []byte) (map[string]any, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	val, err := parseStrictJSONValue(dec)
	if err != nil {
		return nil, err
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, errors.New("trailing JSON data")
	}
	obj, ok := val.(map[string]any)
	if !ok {
		return nil, errors.New("JSON root must be an object")
	}
	return obj, nil
}

func parseStrictJSONValue(dec *json.Decoder) (any, error) {
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	switch d := tok.(type) {
	case json.Delim:
		switch d {
		case '{':
			m := make(map[string]any)
			for dec.More() {
				keyTok, err := dec.Token()
				if err != nil {
					return nil, err
				}
				key, ok := keyTok.(string)
				if !ok {
					return nil, errors.New("expected string key")
				}
				if _, dup := m[key]; dup {
					return nil, fmt.Errorf("duplicate key %q", key)
				}
				v, err := parseStrictJSONValue(dec)
				if err != nil {
					return nil, err
				}
				m[key] = v
			}
			endTok, err := dec.Token()
			if err != nil || endTok != json.Delim('}') {
				return nil, errors.New("unterminated JSON object")
			}
			return m, nil
		case '[':
			arr := make([]any, 0)
			for dec.More() {
				v, err := parseStrictJSONValue(dec)
				if err != nil {
					return nil, err
				}
				arr = append(arr, v)
			}
			endTok, err := dec.Token()
			if err != nil || endTok != json.Delim(']') {
				return nil, errors.New("unterminated JSON array")
			}
			return arr, nil
		}
	default:
		return d, nil
	}
	return nil, errors.New("unexpected JSON token")
}

func asStrictIntRange(v any, low, high int64) (int64, bool) {
	num, ok := v.(json.Number)
	if !ok {
		return 0, false
	}
	s := num.String()
	for i := 0; i < len(s); i++ {
		if s[i] == '.' || s[i] == 'e' || s[i] == 'E' {
			return 0, false
		}
	}
	n, err := num.Int64()
	if err != nil {
		return 0, false
	}
	return n, n >= low && n <= high
}

func decodeEconomyItemRef(raw any, withQuantity bool) (economyItemRef, error) {
	obj, ok := raw.(map[string]any)
	if !ok {
		return economyItemRef{}, newEconomyError("target_invalid", "UUID, ô, loại hoặc số lượng vật phẩm không hợp lệ.")
	}
	expectedLen := 5
	if withQuantity {
		expectedLen = 6
	}
	if len(obj) != expectedLen {
		return economyItemRef{}, newEconomyError("target_invalid", "UUID, ô, loại hoặc số lượng vật phẩm không hợp lệ.")
	}
	cont, okC := asStrictIntRange(obj["container"], 1, 10)
	uuidStr, okU := obj["uuid"].(string)
	tpl, okT := asStrictIntRange(obj["template_id"], 1, 0xFFFFFFFF)
	cnt, okCnt := asStrictIntRange(obj["count"], 1, math.MaxInt32)
	slot, okS := asStrictIntRange(obj["slot_no"], 0, 32767)
	if !okC || !okU || len(uuidStr) < 1 || len(uuidStr) > 128 || !okT || !okCnt || !okS {
		return economyItemRef{}, newEconomyError("target_invalid", "UUID, ô, loại hoặc số lượng vật phẩm không hợp lệ.")
	}
	for i := 0; i < len(uuidStr); i++ {
		if uuidStr[i] < 32 {
			return economyItemRef{}, newEconomyError("target_invalid", "UUID, ô, loại hoặc số lượng vật phẩm không hợp lệ.")
		}
	}
	ref := economyItemRef{
		Container:  int(cont),
		UUID:       uuidStr,
		TemplateID: uint32(tpl),
		Count:      int(cnt),
		SlotNo:     int(slot),
	}
	if withQuantity {
		qty, okQ := asStrictIntRange(obj["quantity"], 1, cnt)
		if !okQ {
			return economyItemRef{}, newEconomyError("target_invalid", "UUID, ô, loại hoặc số lượng vật phẩm không hợp lệ.")
		}
		ref.Quantity = int(qty)
	}
	return ref, nil
}

func economyRefMap(ref economyItemRef, withQuantity bool) map[string]any {
	m := map[string]any{
		"container":   ref.Container,
		"uuid":        ref.UUID,
		"template_id": ref.TemplateID,
		"count":       ref.Count,
		"slot_no":     ref.SlotNo,
	}
	if withQuantity {
		m["quantity"] = ref.Quantity
	}
	return m
}

func decodeEconomyV1Request(body []byte) (*economyRequest, error) {
	if len(body) < 2 {
		return nil, newEconomyError("request_invalid", "Chiều dài gói kho không hợp lệ.")
	}
	declared := int(binary.LittleEndian.Uint16(body[:2]))
	if declared <= 0 || declared > economyV1MaxRequestBytes || len(body) < declared+2 || !protocol.AllZeroBytes(body[declared+2:]) {
		return nil, newEconomyError("request_invalid", "Chiều dài gói kho không hợp lệ.")
	}
	obj, err := parseStrictJSONObject(body[2 : declared+2])
	if err != nil {
		return nil, newEconomyError("request_invalid", "JSON kho không hợp lệ.")
	}
	vInt, okV := asStrictIntRange(obj["v"], economyV1Version, economyV1Version)
	reqID, okR := obj["request_id"].(string)
	opID, okO := obj["operation_id"].(string)
	action, okA := obj["action"].(string)
	if !okV || !okR || !okO || !okA || !reShopIdent.MatchString(reqID) || !reShopIdent.MatchString(opID) {
		return nil, newEconomyError("request_invalid", "Phiên bản hoặc mã yêu cầu kho không hợp lệ.")
	}

	req := &economyRequest{
		V:           int(vInt),
		RequestID:   reqID,
		OperationID: opID,
		Action:      action,
	}

	switch action {
	case "status":
		if len(obj) != 4 {
			return nil, newEconomyError("request_invalid", "Gói kiểm tra kết quả chứa trường ngoài hợp đồng.")
		}
		return req, nil
	case "preview", "apply":
		expectedLen := 5
		if action == "apply" {
			expectedLen = 6
		}
		if _, hasIntent := obj["intent"]; !hasIntent || len(obj) != expectedLen {
			return nil, newEconomyError("request_invalid", "Gói thao tác kho chứa trường ngoài hợp đồng.")
		}
		if err := canonicalizeEconomyIntent(obj["intent"], req); err != nil {
			return nil, err
		}
		if action == "apply" {
			proofObj, okP := obj["proof"].(map[string]any)
			if !okP || len(proofObj) != 4 {
				return nil, newEconomyError("request_invalid", "Xác nhận kho không hợp lệ.")
			}
			gen, okG := proofObj["generation"].(string)
			rev, okRev := proofObj["revision"].(string)
			tok, okTok := proofObj["token"].(string)
			exp, okExp := asStrictIntRange(proofObj["expires"], 1, math.MaxInt64)
			if !okG || !okRev || !okTok || !okExp ||
				!reShopGen.MatchString(gen) || !reShopHash.MatchString(rev) || !reShopHash.MatchString(tok) {
				return nil, newEconomyError("request_invalid", "Xác nhận kho không hợp lệ.")
			}
			req.Proof = &shopProof{
				Generation: gen,
				Revision:   rev,
				Expires:    exp,
				Token:      tok,
			}
		}
		return req, nil
	default:
		return nil, newEconomyError("request_invalid", "Thao tác kho chưa được hỗ trợ.")
	}
}

func canonicalizeEconomyIntent(raw any, req *economyRequest) error {
	m, ok := raw.(map[string]any)
	if !ok {
		return newEconomyError("intent_invalid", "Thao tác kho không hợp lệ.")
	}
	kind, _ := m["kind"].(string)
	switch kind {
	case "sell", "dismantle":
		rawItems, okItems := m["items"].([]any)
		if len(m) != 2 || !okItems || len(rawItems) < 1 || len(rawItems) > economyV1MaxRows {
			return newEconomyError("selection_empty", "Chọn ít nhất một vật phẩm hoặc trợ thủ trước khi xem trước.")
		}
		items := make([]economyItemRef, 0, len(rawItems))
		seenUUID := make(map[string]bool, len(rawItems))
		for _, el := range rawItems {
			ref, err := decodeEconomyItemRef(el, true)
			if err != nil {
				return err
			}
			if kind == "sell" {
				if ref.Container != 2 && ref.Container != 3 {
					return newEconomyError("container_blocked", "Chỉ bán Vật phẩm/Nguyên liệu; chỉ tách Trợ thủ ở ngăn trợ thủ.")
				}
			} else {
				if ref.Container != 5 || ref.Quantity != 1 {
					return newEconomyError("container_blocked", "Chỉ bán Vật phẩm/Nguyên liệu; chỉ tách Trợ thủ ở ngăn trợ thủ.")
				}
			}
			if seenUUID[ref.UUID] {
				return newEconomyError("target_duplicate", "Một UUID chỉ được xuất hiện một lần trong thao tác.")
			}
			seenUUID[ref.UUID] = true
			items = append(items, ref)
		}
		sort.SliceStable(items, func(i, j int) bool {
			if items[i].Container != items[j].Container {
				return items[i].Container < items[j].Container
			}
			if items[i].SlotNo != items[j].SlotNo {
				return items[i].SlotNo < items[j].SlotNo
			}
			return items[i].UUID < items[j].UUID
		})
		canonItems := make([]map[string]any, len(items))
		for i, it := range items {
			canonItems[i] = economyRefMap(it, true)
		}
		req.IntentKind = kind
		req.Items = items
		req.Intent = map[string]any{
			"kind":  kind,
			"items": canonItems,
		}
		return nil

	case "feed":
		hasDiscard := false
		if _, okD := m["discard_exp"]; okD {
			hasDiscard = true
		}
		expectedKeys := 5
		if hasDiscard {
			expectedKeys = 6
		}
		rawChips, okChips := m["chips"].([]any)
		_, okHelper := m["helper"]
		_, okLevel := m["level"]
		_, okExp := m["exp"]
		if len(m) != expectedKeys || !okChips || !okHelper || !okLevel || !okExp || len(rawChips) > economyV1MaxRows {
			return newEconomyError("intent_invalid", "Yêu cầu tăng một cấp trợ thủ không hợp lệ.")
		}
		discardExp := 0
		if hasDiscard {
			d, okD := asStrictIntRange(m["discard_exp"], 1, math.MaxInt32)
			if !okD {
				return newEconomyError("intent_invalid", "Số EXP đồng ý bỏ không hợp lệ.")
			}
			discardExp = int(d)
		}
		helperRef, err := decodeEconomyItemRef(m["helper"], false)
		if err != nil {
			return err
		}
		chips := make([]economyItemRef, 0, len(rawChips))
		seenUUID := make(map[string]bool, len(rawChips))
		var chipTpl uint32
		for _, el := range rawChips {
			ref, err := decodeEconomyItemRef(el, false)
			if err != nil {
				return err
			}
			if ref.Container != 3 {
				return newEconomyError("intent_invalid", "Chọn một loại chip và đúng trợ thủ hiện tại.")
			}
			if seenUUID[ref.UUID] {
				return newEconomyError("intent_invalid", "Chọn một loại chip và đúng trợ thủ hiện tại.")
			}
			seenUUID[ref.UUID] = true
			if chipTpl == 0 {
				chipTpl = ref.TemplateID
			} else if ref.TemplateID != chipTpl {
				return newEconomyError("intent_invalid", "Chọn một loại chip và đúng trợ thủ hiện tại.")
			}
			chips = append(chips, ref)
		}
		lvl, okL := asStrictIntRange(m["level"], 0, 255)
		exp, okE := asStrictIntRange(m["exp"], 0, math.MaxInt32)
		if helperRef.Container != 5 || !okL || !okE {
			return newEconomyError("intent_invalid", "Chọn một loại chip và đúng trợ thủ hiện tại.")
		}
		sort.SliceStable(chips, func(i, j int) bool {
			if chips[i].SlotNo != chips[j].SlotNo {
				return chips[i].SlotNo < chips[j].SlotNo
			}
			return chips[i].UUID < chips[j].UUID
		})
		canonChips := make([]map[string]any, len(chips))
		for i, c := range chips {
			canonChips[i] = economyRefMap(c, false)
		}
		intentMap := map[string]any{
			"kind":   "feed",
			"helper": economyRefMap(helperRef, false),
			"chips":  canonChips,
			"level":  int(lvl),
			"exp":    int(exp),
		}
		if hasDiscard {
			intentMap["discard_exp"] = discardExp
		}
		req.IntentKind = "feed"
		req.Helper = &helperRef
		req.Chips = chips
		req.Level = int(lvl)
		req.Exp = int(exp)
		req.DiscardExp = discardExp
		req.Intent = intentMap
		return nil

	default:
		return newEconomyError("intent_invalid", "Thao tác kho chưa được hỗ trợ.")
	}
}

// HandleEconomyV1 executes one C60004 economy-v1 action (status, preview, apply)
// for sell, dismantle, and feed transactionally on Postgres matching economy_actions.py.
func HandleEconomyV1(
	ctx context.Context,
	pool *pgxpool.Pool,
	gd *gamedata.Catalog,
	clk clock.Clock,
	sess *ShopSession,
	profileID int64,
	inRestrictedPhase bool,
	body []byte,
) EconomyV1Result {
	if clk == nil {
		clk = clock.NewReal()
	}
	if sess == nil {
		sess = NewShopSession()
	}
	if profileID <= 0 {
		return economyErrorReply(0, "", "", "", newEconomyError("profile_mismatch", "Phiên kho không khớp nhân vật đã đăng nhập."), false)
	}

	req, err := decodeEconomyV1Request(body)
	if err != nil {
		return economyErrorReply(profileID, "", "", "", err, false)
	}
	if gd == nil {
		return economyErrorReply(profileID, req.RequestID, req.OperationID, req.Action, newEconomyError("economy_invalid", "catalog unavailable"), false)
	}

	var result EconomyV1Result
	knownAbsent := false
	receiptKey := economyReceiptPrefix + req.OperationID

	txErr := pgstore.WithTx(ctx, pool, func(ctx context.Context, q *sqlcdb.Queries) error {
		profile, err := q.GetProfileForUpdate(ctx, profileID)
		if err != nil {
			return err
		}
		items, err := q.ListInventoryItemsByProfile(ctx, profileID)
		if err != nil {
			return err
		}
		bp, err := q.GetBoosterProfile(ctx, profileID)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		activeUUID := bp.ActiveUuid

		receiptRow, recErr := q.GetShopReceipt(ctx, sqlcdb.GetShopReceiptParams{
			ProfileID:   profileID,
			OperationID: receiptKey,
		})
		hasReceipt := recErr == nil
		if recErr != nil && !errors.Is(recErr, pgx.ErrNoRows) {
			return recErr
		}

		if req.Action == "status" {
			var parsedRec any
			status := "not_committed"
			if hasReceipt {
				status = "committed"
				_ = json.Unmarshal(receiptRow.ReceiptJson, &parsedRec)
			}
			native := economySnapshotFrames(profile, items, activeUUID)
			reply, err := encodeEconomyV1Reply(map[string]any{
				"v":            economyV1Version,
				"request_id":   req.RequestID,
				"operation_id": req.OperationID,
				"action":       req.Action,
				"ok":           true,
				"profile_id":   profileID,
				"status":       status,
				"receipt":      parsedRec,
			})
			if err != nil {
				return err
			}
			result.Frames = append(native, reply)
			return validateEconomyFrames(result.Frames)
		}

		intentHash, err := DigestSHA256(req.Intent)
		if err != nil {
			return err
		}
		if hasReceipt {
			if receiptRow.IntentHash != intentHash {
				return newEconomyError("operation_conflict", "Mã thao tác đã dùng cho nội dung khác; không thực hiện thêm.")
			}
			var parsedRec any
			_ = json.Unmarshal(receiptRow.ReceiptJson, &parsedRec)
			native := economySnapshotFrames(profile, items, activeUUID)
			reply, err := encodeEconomyV1Reply(map[string]any{
				"v":            economyV1Version,
				"request_id":   req.RequestID,
				"operation_id": req.OperationID,
				"action":       req.Action,
				"ok":           true,
				"profile_id":   profileID,
				"status":       "committed",
				"duplicate":    true,
				"receipt":      parsedRec,
			})
			if err != nil {
				return err
			}
			result.Frames = append(native, reply)
			return validateEconomyFrames(result.Frames)
		}

		knownAbsent = true
		if inRestrictedPhase {
			return newEconomyError("economy_phase", "Về sảnh hoặc phòng chờ để bán/tách/nâng trợ thủ.")
		}

		planRes, err := planEconomyAction(req, gd, profile, items, activeUUID)
		if err != nil {
			return err
		}

		nowSec := clk.Now().Unix()
		if req.Action == "preview" {
			expires := nowSec + economyV1PreviewSeconds
			tok, err := signProof(sess, profileID, req.OperationID, intentHash, planRes.revision, planRes.quote, expires)
			if err != nil {
				return err
			}
			reply, err := encodeEconomyV1Reply(map[string]any{
				"v":            economyV1Version,
				"request_id":   req.RequestID,
				"operation_id": req.OperationID,
				"action":       req.Action,
				"ok":           true,
				"profile_id":   profileID,
				"status":       "preview",
				"quote":        planRes.quote,
				"proof": map[string]any{
					"generation": sess.Generation,
					"revision":   planRes.revision,
					"expires":    expires,
					"token":      tok,
				},
			})
			if err != nil {
				return err
			}
			result.Frames = [][]byte{reply}
			return validateEconomyFrames(result.Frames)
		}

		expectedTok, err := signProof(sess, profileID, req.OperationID, intentHash, planRes.revision, planRes.quote, req.Proof.Expires)
		if err != nil {
			return err
		}
		if req.Proof.Generation != sess.Generation ||
			req.Proof.Revision != planRes.revision ||
			req.Proof.Expires < nowSec ||
			req.Proof.Expires > nowSec+economyV1PreviewSeconds ||
			subtle.ConstantTimeCompare([]byte(req.Proof.Token), []byte(expectedTok)) != 1 {
			return newEconomyError("preview_stale", "Xác nhận đã hết hạn hoặc túi/tiền/trợ thủ đã đổi; chưa tiêu gì. Hãy xem trước lại.")
		}

		native := economyBagUpdates(items, planRes.afterItems, []int{2, 3, 5})
		if req.IntentKind == "feed" {
			helperUUID := planRes.quote["helper_uuid"].(string)
			prevLvl := int32(planRes.quote["previous_level"].(int))
			currLvl := int32(planRes.quote["current_level"].(int))
			native = append(native, protocol.EncodeBoosterResult(31, true, helperUUID, prevLvl, currLvl))
			if err := applyEconomyMutationsTx(ctx, q, profileID, items, planRes.afterItems); err != nil {
				return err
			}
			score, sErr := GetActiveBoosterScore(ctx, q, gd, profileID)
			if sErr != nil {
				return newEconomyError("helper_active_missing", "Trợ thủ chủ chiến không còn trong túi; chưa thay đổi dữ liệu.")
			}
			if activeUUID != "" && score == 0 {
				// Active helper must exist if activeUUID is non-empty.
				foundActive := false
				for _, it := range planRes.afterItems {
					if it.Container == 5 && it.Uuid == activeUUID {
						foundActive = true
						break
					}
				}
				if !foundActive {
					return newEconomyError("helper_active_missing", "Trợ thủ chủ chiến không còn trong túi; chưa thay đổi dữ liệu.")
				}
			}
			result.BoosterScore = &score
		} else {
			if err := applyEconomyMutationsTx(ctx, q, profileID, items, planRes.afterItems); err != nil {
				return err
			}
			if err := ApplyCurrencyDeltaTx(
				ctx, q, &profile, CurrencyGold, planRes.goldDelta,
				"economy_v1_"+req.IntentKind, "economy_v1:"+req.OperationID+":gold",
			); err != nil {
				return err
			}
			native = append(native, encodeEconomyCurrency1039(CurrenciesOf(profile)))
		}

		receipt := map[string]any{
			"operation_id": req.OperationID,
			"profile_id":   profileID,
			"intent_hash":  intentHash,
			"quote":        planRes.quote,
			"committed_at": nowSec,
		}
		recBytes, err := json.Marshal(receipt)
		if err != nil {
			return err
		}
		if err := q.InsertShopReceipt(ctx, sqlcdb.InsertShopReceiptParams{
			ProfileID:   profileID,
			OperationID: receiptKey,
			IntentHash:  intentHash,
			ReceiptJson: recBytes,
		}); err != nil {
			return err
		}

		reply, err := encodeEconomyV1Reply(map[string]any{
			"v":            economyV1Version,
			"request_id":   req.RequestID,
			"operation_id": req.OperationID,
			"action":       req.Action,
			"ok":           true,
			"profile_id":   profileID,
			"status":       "committed",
			"duplicate":    false,
			"receipt":      receipt,
		})
		if err != nil {
			return err
		}
		frames := append(native, reply)
		if err := validateEconomyFrames(frames); err != nil {
			return err
		}
		result.Frames = frames
		result.Mutated = true
		return nil
	})
	if txErr != nil {
		reqID, opID, act := req.RequestID, req.OperationID, req.Action
		var ee *economyError
		notCommitted := knownAbsent && errors.As(txErr, &ee)
		return economyErrorReply(profileID, reqID, opID, act, txErr, notCommitted)
	}
	return result
}

type economyPlan struct {
	afterItems []sqlcdb.InventoryItem
	goldDelta  int64
	quote      map[string]any
	revision   string
}

func planEconomyAction(
	req *economyRequest,
	gd *gamedata.Catalog,
	profile sqlcdb.Profile,
	items []sqlcdb.InventoryItem,
	activeUUID string,
) (*economyPlan, error) {
	cur := CurrenciesOf(profile)
	for _, c := range cur {
		if c < 0 {
			return nil, newEconomyError("wallet_invalid", "Ví vượt miền native an toàn; chưa thay đổi vật phẩm hoặc tiền.")
		}
	}
	rev, err := economyStateRevision(profile, items, activeUUID)
	if err != nil {
		return nil, err
	}

	after := make([]sqlcdb.InventoryItem, len(items))
	copy(after, items)

	quote := map[string]any{
		"kind":       req.IntentKind,
		"items":      make([]map[string]any, 0),
		"gold_xu":    int64(0),
		"currency":   "cash",
		"unit_price": 0,
		"policy":     "all_or_nothing",
		"profile_id": profile.ProfileID,
	}

	if req.IntentKind == "sell" || req.IntentKind == "dismantle" {
		unitPrice := int64(1)
		if req.IntentKind == "dismantle" {
			unitPrice = 10
		}
		quote["unit_price"] = int(unitPrice)
		quoteItems := make([]map[string]any, 0, len(req.Items))
		totalGold := int64(0)

		for _, ref := range req.Items {
			idx := findEconomyItemIdx(after, ref)
			if idx < 0 {
				return nil, newEconomyError("target_changed", "Vật phẩm đã đổi ô/số lượng hoặc không thuộc túi của bạn. Hãy chọn và xem trước lại.")
			}
			it := after[idx]
			row, rErr := gd.TableRow("ItemTemplate_table.xml", map[string]string{"nItemId": strconv.Itoa(int(it.TemplateID))})
			if rErr != nil || atoiDef(row["nContType"]) != ref.Container {
				return nil, newEconomyError("container_mismatch", "Cấu hình vật phẩm không khớp ngăn đang chứa.")
			}
			if err := checkEconomyProtection(it, activeUUID, req.IntentKind == "dismantle"); err != nil {
				return nil, err
			}
			if req.IntentKind == "dismantle" {
				if _, err := validateHelperRow(gd, it, row); err != nil {
					return nil, err
				}
			}
			quoteItems = append(quoteItems, economyQuoteRow(ref, it, row, ref.Quantity))
			totalGold += int64(ref.Quantity) * unitPrice
			after[idx].Count -= int32(ref.Quantity)
			if after[idx].Count == 0 {
				after = append(after[:idx], after[idx+1:]...)
			}
		}
		if totalGold > math.MaxInt32-profile.Gold {
			return nil, newEconomyError("wallet_overflow", "Xu vàng sẽ vượt giới hạn 2.147.483.647; chưa bán/tách hoặc cộng tiền.")
		}
		quote["items"] = quoteItems
		quote["gold_xu"] = totalGold
		return &economyPlan{
			afterItems: after,
			goldDelta:  totalGold,
			quote:      quote,
			revision:   rev,
		}, nil
	}

	// feed
	petIdx := findEconomyItemIdx(after, *req.Helper)
	if petIdx < 0 {
		return nil, newEconomyError("target_changed", "Vật phẩm đã đổi ô/số lượng hoặc không thuộc túi của bạn. Hãy chọn và xem trước lại.")
	}
	petRow, err := gd.TableRow("ItemTemplate_table.xml", map[string]string{"nItemId": strconv.Itoa(int(after[petIdx].TemplateID))})
	if err != nil {
		return nil, newEconomyError("helper_invalid", "Trợ thủ thiếu cấu hình gốc hợp lệ; chưa thay đổi túi.")
	}
	helperCfg, err := validateHelperRow(gd, after[petIdx], petRow)
	if err != nil {
		return nil, err
	}
	if after[petIdx].ExtFlag&2 != 0 {
		return nil, newEconomyError("item_locked", "Trợ thủ đang khóa bảo vệ; chưa tiêu chip hoặc EXP.")
	}
	if after[petIdx].ExtFlag&^49 != 0 || after[petIdx].LifeTime != 0 {
		return nil, newEconomyError("helper_protected", "Trợ thủ có thời hạn/trạng thái chưa hỗ trợ; chưa tiêu chip hoặc EXP.")
	}
	if int(after[petIdx].Level) != req.Level || int(after[petIdx].Exp) != req.Exp {
		return nil, newEconomyError("helper_changed", "Tiến trình trợ thủ đã đổi. Kiểm tra lại mức EXP/cấp trước khi nâng.")
	}

	capLvl := atoiDef(helperCfg["iLevelLimit"])
	oldLvl := int(after[petIdx].Level)
	oldExp := int(after[petIdx].Exp)
	if capLvl < 1 || capLvl > 255 || oldLvl >= capLvl {
		return nil, newEconomyError("helper_capped", "Trợ thủ đã đạt cấp tối đa; không tiêu chip.")
	}

	lvlNeeds := make(map[int]int)
	if bt, ok := gd.Table("BoosterLevelTemplate_table.xml"); ok {
		for _, r := range bt.Rows() {
			lvlNeeds[atoiDef(r["nLevel"])] = atoiDef(r["iExp"])
		}
	}
	need := lvlNeeds[oldLvl]
	if need < 1 || need > math.MaxInt32 {
		return nil, newEconomyError("exp_config", "Thiếu cấu hình EXP gốc; không tiêu chip.")
	}
	remaining := need - oldExp
	if remaining < 0 {
		remaining = 0
	}

	type chipPlan struct {
		ref  economyItemRef
		uuid string
		row  map[string]string
	}
	var chips []chipPlan
	gain := 0
	available := 0
	for _, ref := range req.Chips {
		idx := findEconomyItemIdx(after, ref)
		if idx < 0 {
			return nil, newEconomyError("target_changed", "Vật phẩm đã đổi ô/số lượng hoặc không thuộc túi của bạn. Hãy chọn và xem trước lại.")
		}
		chip := after[idx]
		cRow, cErr := gd.TableRow("ItemTemplate_table.xml", map[string]string{"nItemId": strconv.Itoa(int(chip.TemplateID))})
		thisGain := 0
		if cErr == nil {
			thisGain = atoiDef(cRow["iReuseA"])
		}
		if cErr != nil || atoiDef(cRow["nType"]) != 37 || atoiDef(cRow["nContType"]) != 3 || thisGain < 1 || thisGain > math.MaxInt32 {
			return nil, newEconomyError("chip_invalid", "Chọn chip EXP hợp lệ trong Nguyên liệu.")
		}
		if err := checkEconomyProtection(chip, "", false); err != nil {
			return nil, err
		}
		gain = thisGain
		available += int(chip.Count)
		chips = append(chips, chipPlan{ref: ref, uuid: chip.Uuid, row: cRow})
	}
	if remaining > 0 && len(chips) == 0 {
		return nil, newEconomyError("chip_missing", "Chọn loại chip EXP để lên đúng một cấp.")
	}
	required := 0
	if remaining > 0 {
		required = (remaining + gain - 1) / gain
	}
	if required > available {
		return nil, newEconomyError(
			"chips_insufficient",
			fmt.Sprintf("Cần %s chip để lên một cấp, hiện có %s; chưa tiêu chip hoặc EXP.", formatCommaInt(required), formatCommaInt(available)),
			map[string]any{"required_count": required, "available_count": available, "exp_needed": remaining},
		)
	}
	remainder64 := int64(oldExp) + int64(required)*int64(gain) - int64(need)
	if remainder64 > math.MaxInt32 {
		return nil, newEconomyError("exp_overflow", "EXP dư vượt miền native; chưa tiêu chip.")
	}
	remainder := int(remainder64)
	discarded := 0
	if oldLvl+1 == capLvl {
		discarded = remainder
	}
	if req.DiscardExp != discarded {
		return nil, newEconomyError(
			"cap_remainder",
			fmt.Sprintf("Cần xác nhận bỏ %s EXP dư ở cấp tối đa; chưa tiêu chip.", formatCommaInt(discarded)),
			map[string]any{
				"required_count":  required,
				"available_count": available,
				"excess_exp":      discarded,
				"exp_needed":      remaining,
			},
		)
	}
	remainder -= discarded

	left := required
	quoteItems := make([]map[string]any, 0, len(chips))
	for _, cp := range chips {
		if left <= 0 {
			break
		}
		idx := findItemByContainerUUID(after, 3, cp.uuid)
		if idx < 0 {
			return nil, newEconomyError("target_changed", "Vật phẩm đã đổi ô/số lượng.")
		}
		take := left
		if int(after[idx].Count) < take {
			take = int(after[idx].Count)
		}
		if take > 0 {
			quoteItems = append(quoteItems, economyQuoteRow(cp.ref, after[idx], cp.row, take))
			after[idx].Count -= int32(take)
			left -= take
			if after[idx].Count == 0 {
				after = append(after[:idx], after[idx+1:]...)
			}
		}
	}

	petIdx = findItemByContainerUUID(after, 5, req.Helper.UUID)
	if petIdx < 0 {
		return nil, newEconomyError("target_changed", "Trợ thủ không còn trong túi.")
	}
	after[petIdx].Level = int16(oldLvl + 1)
	after[petIdx].Exp = int32(remainder)

	nextThreshold := lvlNeeds[oldLvl+1]

	quote["items"] = quoteItems
	quote["helper_uuid"] = after[petIdx].Uuid
	quote["helper_name"] = economyItemLabel(after[petIdx].TemplateID, petRow)
	quote["previous_level"] = oldLvl
	quote["current_level"] = oldLvl + 1
	quote["previous_exp"] = oldExp
	quote["current_exp"] = remainder
	quote["discarded_exp"] = discarded
	quote["exp_threshold"] = need
	quote["chip_exp"] = gain
	quote["required_count"] = required
	quote["available_count"] = available
	quote["next_exp_threshold"] = nextThreshold
	quote["cap"] = capLvl

	return &economyPlan{
		afterItems: after,
		quote:      quote,
		revision:   rev,
	}, nil
}

func findEconomyItemIdx(items []sqlcdb.InventoryItem, ref economyItemRef) int {
	uuidMatches := 0
	slotMatches := 0
	matchedIdx := -1
	for i := range items {
		it := &items[i]
		if it.Uuid == ref.UUID {
			uuidMatches++
			if int(it.Container) == ref.Container &&
				uint32(it.TemplateID) == ref.TemplateID &&
				int(it.Count) == ref.Count &&
				int(it.SlotNo) == ref.SlotNo {
				matchedIdx = i
			}
		}
		if int(it.Container) == ref.Container && int(it.SlotNo) == ref.SlotNo {
			slotMatches++
		}
	}
	if uuidMatches != 1 || slotMatches != 1 {
		return -1
	}
	return matchedIdx
}

func findItemByContainerUUID(items []sqlcdb.InventoryItem, container int32, uuid string) int {
	for i := range items {
		if items[i].Container == container && items[i].Uuid == uuid {
			return i
		}
	}
	return -1
}

func checkEconomyProtection(it sqlcdb.InventoryItem, activeUUID string, helper bool) error {
	flags := uint32(it.ExtFlag)
	if flags&2 != 0 {
		return newEconomyError("item_locked", "Vật phẩm/trợ thủ đang khóa bảo vệ; không bán/tách/tiêu.")
	}
	if flags&^uint32(17) != 0 {
		return newEconomyError("item_protected", "Vật phẩm đang có cờ bảo vệ/trạng thái chưa hỗ trợ; chưa tiêu vật phẩm.")
	}
	if it.LifeTime != 0 {
		return newEconomyError("item_timed", "Chưa hỗ trợ bán/tách/tiêu vật phẩm có thời hạn.")
	}
	if helper && it.Uuid == activeUUID {
		return newEconomyError("helper_equipped", "Trợ thủ đang làm chủ chiến. Tháo trang bị trước khi tách.")
	}
	return nil
}

func validateHelperRow(gd *gamedata.Catalog, it sqlcdb.InventoryItem, itemRow map[string]string) (map[string]string, error) {
	if it.Count != 1 || atoiDef(itemRow["nType"]) != 36 || atoiDef(itemRow["nContType"]) != 5 {
		return nil, newEconomyError("helper_invalid", "Trợ thủ thiếu cấu hình gốc hợp lệ; chưa thay đổi túi.")
	}
	helperRow, err := gd.TableRow("BoosterTemplate_table.xml", map[string]string{"nId": strconv.Itoa(atoiDef(itemRow["iReuseA"]))})
	if err != nil {
		return nil, newEconomyError("helper_invalid", "Trợ thủ thiếu cấu hình gốc hợp lệ; chưa thay đổi túi.")
	}
	return helperRow, nil
}

func economyItemLabel(tplID int32, row map[string]string) string {
	src := row["szName"]
	if src == "" {
		src = row["szName1"]
	}
	if src == "" {
		src = strconv.Itoa(int(tplID))
	}
	runes := []rune(src)
	if len(runes) > 300 {
		return string(runes[:300])
	}
	return src
}

func economyQuoteRow(ref economyItemRef, it sqlcdb.InventoryItem, row map[string]string, quantity int) map[string]any {
	return map[string]any{
		"container":     ref.Container,
		"uuid":          it.Uuid,
		"template_id":   uint32(it.TemplateID),
		"slot_no":       int(it.SlotNo),
		"count":         int(it.Count),
		"quantity":      quantity,
		"name":          economyItemLabel(it.TemplateID, row),
		"level":         int(it.Level),
		"exp":           int(it.Exp),
		"upgrade_level": int(it.UpLevel),
		"rank":          int(it.Rank),
	}
}

func economyStateRevision(profile sqlcdb.Profile, items []sqlcdb.InventoryItem, activeUUID string) (string, error) {
	itemSig := make([]string, 0, len(items))
	for _, it := range items {
		itemSig = append(itemSig, fmt.Sprintf(
			"%d:%s:%d:%d:%d:%d:%d:%d:%d:%d",
			it.Container, it.Uuid, it.TemplateID, it.Count, it.SlotNo, it.ExtFlag,
			it.Level, it.Exp, it.UpLevel, it.Rank,
		))
	}
	sort.SliceStable(itemSig, func(i, j int) bool { return itemSig[i] < itemSig[j] })
	return DigestSHA256(map[string]any{
		"wallet": curToSlice(CurrenciesOf(profile)),
		"items":  itemSig,
		"active": activeUUID,
	})
}

func curToSlice(c [6]int32) []int32 {
	return []int32{c[0], c[1], c[2], c[3], c[4], c[5]}
}

func economySnapshotFrames(profile sqlcdb.Profile, items []sqlcdb.InventoryItem, activeUUID string) [][]byte {
	frames := make([][]byte, 0, 5)
	for _, cont := range []int{2, 3, 5} {
		var wire []protocol.InventoryItem
		for _, it := range items {
			if int(it.Container) == cont {
				wire = append(wire, dbItemToWire(it))
			}
		}
		sort.SliceStable(wire, func(i, j int) bool {
			if wire[i].SlotNo != wire[j].SlotNo {
				return wire[i].SlotNo < wire[j].SlotNo
			}
			return wire[i].UUID < wire[j].UUID
		})
		frames = append(frames, protocol.EncodeFrame(
			protocol.MsgSInventoryList,
			protocol.EncodeInventoryList(uint32(cont), wire, 1),
		))
	}
	frames = append(frames, encodeEconomyCurrency1039(CurrenciesOf(profile)))
	frames = append(frames, protocol.EncodeBoosterActive(activeUUID))
	return frames
}

func economyBagUpdates(before, after []sqlcdb.InventoryItem, containers []int) [][]byte {
	var frames [][]byte
	for _, cont := range containers {
		oldByUUID := make(map[string]sqlcdb.InventoryItem)
		newByUUID := make(map[string]sqlcdb.InventoryItem)
		var oldOrder, newOrder []string
		for _, it := range before {
			if int(it.Container) == cont {
				oldByUUID[it.Uuid] = it
				oldOrder = append(oldOrder, it.Uuid)
			}
		}
		for _, it := range after {
			if int(it.Container) == cont {
				newByUUID[it.Uuid] = it
				newOrder = append(newOrder, it.Uuid)
			}
		}
		var delSlots []int16
		var delUUIDs []string
		for _, u := range oldOrder {
			if _, ok := newByUUID[u]; !ok {
				delSlots = append(delSlots, oldByUUID[u].SlotNo)
				delUUIDs = append(delUUIDs, u)
			}
		}
		if len(delUUIDs) > 0 {
			frames = append(frames, protocol.EncodeInventoryDelete(uint32(cont), delSlots, delUUIDs))
		}
		var changed []protocol.InventoryItem
		for _, u := range newOrder {
			n := newByUUID[u]
			o, existed := oldByUUID[u]
			if !existed || o != n {
				changed = append(changed, dbItemToWire(n))
			}
		}
		if len(changed) > 0 {
			frames = append(frames, protocol.EncodeFrame(
				protocol.MsgSInventoryList,
				protocol.EncodeInventoryList(uint32(cont), changed, 2),
			))
		}
	}
	return frames
}

func applyEconomyMutationsTx(
	ctx context.Context,
	q *sqlcdb.Queries,
	profileID int64,
	before, after []sqlcdb.InventoryItem,
) error {
	afterMap := make(map[string]sqlcdb.InventoryItem, len(after))
	for _, it := range after {
		afterMap[strconv.Itoa(int(it.Container))+":"+it.Uuid] = it
	}
	beforeMap := make(map[string]sqlcdb.InventoryItem, len(before))
	for _, it := range before {
		k := strconv.Itoa(int(it.Container)) + ":" + it.Uuid
		beforeMap[k] = it
		if _, ok := afterMap[k]; !ok {
			if err := q.DeleteInventoryItem(ctx, sqlcdb.DeleteInventoryItemParams{
				ProfileID: profileID,
				Container: it.Container,
				Uuid:      it.Uuid,
			}); err != nil {
				return err
			}
		}
	}
	for _, it := range after {
		k := strconv.Itoa(int(it.Container)) + ":" + it.Uuid
		prev, ok := beforeMap[k]
		if !ok || prev == it {
			continue
		}
		if err := q.UpdateInventoryItemProgression(ctx, sqlcdb.UpdateInventoryItemProgressionParams{
			ProfileID: profileID,
			Container: it.Container,
			Uuid:      it.Uuid,
			Count:     it.Count,
			Level:     it.Level,
			UpLevel:   it.UpLevel,
			Exp:       it.Exp,
			Rank:      it.Rank,
			UpCost:    it.UpCost,
			RankCost:  it.RankCost,
			ExtFlag:   it.ExtFlag,
		}); err != nil {
			return err
		}
	}
	return nil
}

func encodeEconomyCurrency1039(currencies [6]int32) []byte {
	w := protocol.NewWriter(28)
	w.WriteU16(1)
	w.WriteU16(0)
	for _, c := range currencies {
		w.WriteI32(c)
	}
	return protocol.EncodeFrame(protocol.MsgSCurrencyUpdate, w.Bytes())
}

func encodeEconomyV1Reply(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	raw := bytes.TrimRight(buf.Bytes(), "\n")
	if len(raw) > economyV1MaxReplyBytes {
		return nil, newEconomyError("packet_limit", "Danh sách vượt giới hạn gói tin; chưa thay đổi vật phẩm.")
	}
	body := make([]byte, 2+len(raw))
	binary.LittleEndian.PutUint16(body[:2], uint16(len(raw)))
	copy(body[2:], raw)
	return protocol.EncodeFrame(MsgSEconomyV1Reply, body), nil
}

func validateEconomyFrames(frames [][]byte) error {
	for _, f := range frames {
		if len(f) > 65535 {
			return newEconomyError("packet_limit", "Danh sách vượt giới hạn gói tin; chưa thay đổi vật phẩm.")
		}
	}
	return nil
}

func economyErrorReply(profileID int64, reqID, opID, action string, err error, notCommitted bool) EconomyV1Result {
	code := "economy_invalid"
	msg := "Dữ liệu kho chưa hợp lệ; chưa thay đổi vật phẩm."
	var details map[string]any
	var ee *economyError
	if errors.As(err, &ee) {
		code = ee.code
		msg = ee.message
		details = ee.details
	}
	errMap := map[string]any{
		"code":          code,
		"message":       msg,
		"not_committed": notCommitted,
	}
	for k, v := range details {
		errMap[k] = v
	}
	replyMap := map[string]any{
		"v":            economyV1Version,
		"request_id":   reqID,
		"operation_id": opID,
		"action":       action,
		"ok":           false,
		"profile_id":   profileID,
		"error":        errMap,
	}
	frame, encErr := encodeEconomyV1Reply(replyMap)
	if encErr != nil {
		return EconomyV1Result{ErrorMsg: msg}
	}
	return EconomyV1Result{
		Frames:   [][]byte{frame},
		ErrorMsg: msg,
	}
}

func formatCommaInt(n int) string {
	s := strconv.Itoa(n)
	if n < 1000 {
		return s
	}
	var parts []string
	for len(s) > 3 {
		parts = append(parts, s[len(s)-3:])
		s = s[:len(s)-3]
	}
	parts = append(parts, s)
	for i, j := 0, len(parts)-1; i < j; i, j = i+1, j-1 {
		parts[i], parts[j] = parts[j], parts[i]
	}
	return strings.Join(parts, ",")
}
