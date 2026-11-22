package economy

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/big"
	"regexp"
	"strconv"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/gamedata"
	"github.com/bangbang/server-go/internal/protocol"
	pgstore "github.com/bangbang/server-go/internal/store/postgres"
	"github.com/bangbang/server-go/internal/store/postgres/sqlcdb"
)

const (
	shopV1Version        = 1
	shopV1PreviewSeconds = 120
	shopV1MaxQty         = 99
)

var (
	reShopIdent = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
	reShopHash  = regexp.MustCompile(`^[0-9a-f]{64}$`)
	reShopGen   = regexp.MustCompile(`^[0-9a-f]{32}$`)

	containerCapacities = map[int]int{
		3: 135, 4: 100, 5: 135, 6: 512, 7: 80, 9: 80, 10: 100,
	}
	snapshotContainers = []int{2, 3, 4, 5, 6, 7, 9, 10}
	garageTrailerBytes = []byte{1, 0}
)

// ShopSession binds preview HMAC proof tokens to one active WebSocket connection.
type ShopSession struct {
	Generation string
	Secret     []byte
}

// NewShopSession creates a fresh per-connection ShopSession secret (never persisted).
func NewShopSession() *ShopSession {
	var genBytes [16]byte
	var sec [32]byte
	_, _ = rand.Read(genBytes[:])
	_, _ = rand.Read(sec[:])
	return &ShopSession{
		Generation: hex.EncodeToString(genBytes[:]),
		Secret:     sec[:],
	}
}

type shopError struct {
	code    string
	message string
}

func (e *shopError) Error() string { return e.message }

func newShopError(code, msg string) *shopError {
	return &shopError{code: code, message: msg}
}

type shopItemRef struct {
	Container  int    `json:"container"`
	UUID       string `json:"uuid"`
	TemplateID uint32 `json:"template_id"`
	Count      int    `json:"count"`
	SlotNo     int    `json:"slot_no"`
}

type shopProof struct {
	Generation string `json:"generation"`
	Revision   string `json:"revision"`
	Expires    int64  `json:"expires"`
	Token      string `json:"token"`
}

type shopRequest struct {
	V           int          `json:"v"`
	RequestID   string       `json:"request_id"`
	OperationID string       `json:"operation_id"`
	Action      string       `json:"action"`
	Intent      any          `json:"intent,omitempty"`
	Proof       *shopProof   `json:"proof,omitempty"`
	BuyGoodsID  int
	BuyPayment  string
	BuyQty      int
	OpenItem    *shopItemRef
	IntentKind  string
}

// ShopV1Result holds encoded native delta frames + the JSON S60009 reply frame.
type ShopV1Result struct {
	Frames   [][]byte
	Mutated  bool
	ErrorMsg string
}

func decodeShopV1Request(body []byte) (*shopRequest, error) {
	raw, err := protocol.DecodeShopV1Payload(body)
	if err != nil {
		return nil, newShopError("request_invalid", err.Error())
	}
	var env map[string]json.RawMessage
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, newShopError("request_invalid", "JSON shop không hợp lệ.")
	}
	var base shopRequest
	if err := json.Unmarshal(raw, &base); err != nil {
		return nil, newShopError("request_invalid", "Cấu trúc gói shop không hợp lệ.")
	}
	if base.V != shopV1Version || !reShopIdent.MatchString(base.RequestID) || !reShopIdent.MatchString(base.OperationID) {
		return nil, newShopError("request_invalid", "Phiên bản hoặc mã yêu cầu shop không hợp lệ.")
	}
	switch base.Action {
	case "status":
		if len(env) != 4 {
			return nil, newShopError("request_invalid", "Gói kiểm tra kết quả chứa trường ngoài hợp đồng.")
		}
	case "preview", "apply":
		expectedFields := 5
		if base.Action == "apply" {
			expectedFields = 6
		}
		if len(env) != expectedFields {
			return nil, newShopError("request_invalid", "Gói shop chứa trường ngoài hợp đồng.")
		}
		if err := validateCanonicalIntent(env["intent"], &base); err != nil {
			return nil, err
		}
		if base.Action == "apply" {
			if base.Proof == nil ||
				!reShopGen.MatchString(base.Proof.Generation) ||
				base.Proof.Expires < 1 ||
				!reShopHash.MatchString(base.Proof.Revision) ||
				!reShopHash.MatchString(base.Proof.Token) {
				return nil, newShopError("request_invalid", "Xác nhận mua/mở hộp không hợp lệ.")
			}
		}
	default:
		return nil, newShopError("request_invalid", "Thao tác shop chưa được hỗ trợ.")
	}
	return &base, nil
}

func validateCanonicalIntent(raw json.RawMessage, req *shopRequest) error {
	if len(raw) == 0 {
		return newShopError("intent_invalid", "Thiếu intent shop.")
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return newShopError("intent_invalid", "Thao tác shop không hợp lệ.")
	}
	kind, _ := m["kind"].(string)
	switch kind {
	case "buy":
		if len(m) != 4 {
			return newShopError("intent_invalid", "Thao tác mua chứa trường ngoài hợp đồng.")
		}
		goodsF, okG := m["goods_id"].(float64)
		pay, okP := m["payment"].(string)
		qtyF, okQ := m["quantity"].(float64)
		if !okG || goodsF < 1 || goodsF > math.MaxUint32 || goodsF != math.Trunc(goodsF) ||
			!okP || (pay != "primary" && pay != "alternate") ||
			!okQ || qtyF < 1 || qtyF > shopV1MaxQty || qtyF != math.Trunc(qtyF) {
			return newShopError("intent_invalid", "Mã hàng, cách trả hoặc số lượng mua không hợp lệ.")
		}
		req.IntentKind = "buy"
		req.BuyGoodsID = int(goodsF)
		req.BuyPayment = pay
		req.BuyQty = int(qtyF)
		req.Intent = map[string]any{
			"kind":     "buy",
			"goods_id": req.BuyGoodsID,
			"payment":  req.BuyPayment,
			"quantity": req.BuyQty,
		}
		return nil
	case "open_box":
		if len(m) != 2 {
			return newShopError("intent_invalid", "Thao tác mở hộp chứa trường ngoài hợp đồng.")
		}
		itemRaw, err := json.Marshal(m["item"])
		if err != nil {
			return newShopError("target_invalid", "Mục tiêu mở hộp không hợp lệ.")
		}
		var itemObj map[string]any
		if err := json.Unmarshal(itemRaw, &itemObj); err != nil || len(itemObj) != 5 {
			return newShopError("target_invalid", "UUID, ô, loại hoặc số lượng vật phẩm không hợp lệ.")
		}
		var ref shopItemRef
		if err := json.Unmarshal(itemRaw, &ref); err != nil ||
			ref.UUID == "" || len(ref.UUID) > 128 || ref.TemplateID == 0 || ref.Count < 1 || ref.SlotNo < 0 {
			return newShopError("target_invalid", "UUID, ô, loại hoặc số lượng vật phẩm không hợp lệ.")
		}
		if ref.Container != 2 {
			return newShopError("container_blocked", "Chỉ mở hộp được hỗ trợ trong ngăn Vật phẩm.")
		}
		req.IntentKind = "open_box"
		req.OpenItem = &ref
		req.Intent = map[string]any{
			"kind": "open_box",
			"item": ref,
		}
		return nil
	default:
		return newShopError("intent_invalid", "Thao tác shop chưa được hỗ trợ.")
	}
}

type simState struct {
	profile sqlcdb.Profile
	items   []sqlcdb.InventoryItem
	garage  []sqlcdb.GarageTank
}

func cloneSimState(profile sqlcdb.Profile, items []sqlcdb.InventoryItem, garage []sqlcdb.GarageTank) simState {
	out := simState{
		profile: profile,
		items:   make([]sqlcdb.InventoryItem, len(items)),
		garage:  make([]sqlcdb.GarageTank, len(garage)),
	}
	copy(out.items, items)
	copy(out.garage, garage)
	return out
}

type plannedBranch struct {
	outcome string
	grants  []BoxRewardGrant
	debit   struct {
		currency string
		amount   int64
	}
	consume *shopItemRef
}

// HandleShopV1 executes one C60008 shop-v1 action (preview, apply, or status) transactionally on Postgres.
func HandleShopV1(
	ctx context.Context,
	pool *pgxpool.Pool,
	gd *gamedata.Catalog,
	clk clock.Clock,
	sess *ShopSession,
	profileID int64,
	inRestrictedPhase bool,
	body []byte,
) ShopV1Result {
	if clk == nil {
		clk = clock.NewReal()
	}
	if sess == nil {
		sess = NewShopSession()
	}

	req, err := decodeShopV1Request(body)
	if err != nil {
		return shopErrorReply("", "", "", err, true)
	}

	shopCat, err := LoadNormalShopCatalog(gd)
	if err != nil {
		return shopErrorReply(req.RequestID, req.OperationID, req.Action, newShopError("catalog_invalid", err.Error()), true)
	}

	var result ShopV1Result
	knownAbsent := false

	txErr := pgstore.WithTx(ctx, pool, func(ctx context.Context, q *sqlcdb.Queries) error {
		profile, err := q.GetProfileForUpdate(ctx, profileID)
		if err != nil {
			return err
		}
		items, err := q.ListInventoryItemsByProfile(ctx, profileID)
		if err != nil {
			return err
		}
		garage, err := q.ListGarageTanksByProfile(ctx, profileID)
		if err != nil {
			return err
		}

		receiptRow, recErr := q.GetShopReceipt(ctx, sqlcdb.GetShopReceiptParams{
			ProfileID:   profileID,
			OperationID: req.OperationID,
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
			native := buildSnapshotFrames(profile, items, garage, gd)
			reply, err := protocol.EncodeShopV1Reply(map[string]any{
				"v":            shopV1Version,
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
			return nil
		}

		intentHash, err := DigestSHA256(req.Intent)
		if err != nil {
			return err
		}
		if hasReceipt {
			if receiptRow.IntentHash != intentHash {
				return newShopError("operation_conflict", "Mã thao tác đã dùng cho nội dung khác; không mua hoặc mở thêm.")
			}
			var parsedRec any
			_ = json.Unmarshal(receiptRow.ReceiptJson, &parsedRec)
			native := buildSnapshotFrames(profile, items, garage, gd)
			reply, err := protocol.EncodeShopV1Reply(map[string]any{
				"v":            shopV1Version,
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
			return nil
		}

		knownAbsent = true
		if inRestrictedPhase {
			return newShopError("shop_phase", "Về sảnh để mua hoặc mở vật phẩm.")
		}

		revHash, err := stateRevision(profile, items, garage, shopCat.Revision)
		if err != nil {
			return err
		}

		quote, branches, err := planShopAction(req, shopCat, profile, items, garage)
		if err != nil {
			return err
		}

		nowSec := clk.Now().Unix()
		if req.Action == "preview" {
			expires := nowSec + shopV1PreviewSeconds
			tok, err := signProof(sess, profileID, req.OperationID, intentHash, revHash, quote, expires)
			if err != nil {
				return err
			}
			reply, err := protocol.EncodeShopV1Reply(map[string]any{
				"v":            shopV1Version,
				"request_id":   req.RequestID,
				"operation_id": req.OperationID,
				"action":       req.Action,
				"ok":           true,
				"profile_id":   profileID,
				"status":       "preview",
				"intent_hash":  intentHash,
				"quote":        quote,
				"proof": map[string]any{
					"generation": sess.Generation,
					"revision":   revHash,
					"expires":    expires,
					"token":      tok,
				},
			})
			if err != nil {
				return err
			}
			result.Frames = [][]byte{reply}
			return nil
		}

		// apply: verify fresh proof
		expectedTok, err := signProof(sess, profileID, req.OperationID, intentHash, revHash, quote, req.Proof.Expires)
		if err != nil {
			return err
		}
		if req.Proof.Generation != sess.Generation ||
			req.Proof.Revision != revHash ||
			req.Proof.Expires < nowSec ||
			req.Proof.Expires > nowSec+shopV1PreviewSeconds ||
			subtle.ConstantTimeCompare([]byte(req.Proof.Token), []byte(expectedTok)) != 1 {
			return newShopError("preview_stale", "Xác nhận đã hết hạn hoặc túi/tiền/danh mục đã đổi; chưa tiêu gì. Hãy xem trước lại.")
		}

		chosen, err := selectBranch(req.IntentKind, branches)
		if err != nil {
			return err
		}

		nativeFrames, err := commitShopBranch(ctx, q, gd, clk, profileID, req.OperationID, &profile, &items, &garage, chosen, shopCat)
		if err != nil {
			return err
		}

		receipt := map[string]any{
			"operation_id": req.OperationID,
			"profile_id":   profileID,
			"intent_hash":  intentHash,
			"committed_at": nowSec,
			"quote":        quote,
			"outcome":      chosen.outcome,
			"rewards":      shopCat.describeGrants(chosen.grants),
		}
		recBytes, err := json.Marshal(receipt)
		if err != nil {
			return err
		}
		if err := q.InsertShopReceipt(ctx, sqlcdb.InsertShopReceiptParams{
			ProfileID:   profileID,
			OperationID: req.OperationID,
			IntentHash:  intentHash,
			ReceiptJson: recBytes,
		}); err != nil {
			return err
		}

		reply, err := protocol.EncodeShopV1Reply(map[string]any{
			"v":            shopV1Version,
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
		result.Frames = append(nativeFrames, reply)
		result.Mutated = true
		return nil
	})
	if txErr != nil {
		reqID, opID, act := req.RequestID, req.OperationID, req.Action
		return shopErrorReply(reqID, opID, act, txErr, knownAbsent)
	}
	return result
}

func planShopAction(
	req *shopRequest,
	cat *NormalShopCatalog,
	profile sqlcdb.Profile,
	items []sqlcdb.InventoryItem,
	garage []sqlcdb.GarageTank,
) (map[string]any, []plannedBranch, error) {
	if req.IntentKind == "buy" {
		var offer *ShopOffer
		for i := range cat.Offers {
			if cat.Offers[i].GoodsID == req.BuyGoodsID && cat.Offers[i].Available {
				offer = &cat.Offers[i]
				break
			}
		}
		if offer == nil {
			return nil, nil, newShopError("offer_unknown", "Mặt hàng này chưa được bán hoặc chưa được runtime hỗ trợ.")
		}
		var pay *ShopPayment
		for i := range offer.Payments {
			if offer.Payments[i].Key == req.BuyPayment {
				pay = &offer.Payments[i]
				break
			}
		}
		if pay == nil || req.BuyQty > offer.MaxCount {
			return nil, nil, newShopError("payment_invalid", "Cách trả hoặc số lượng không có trong mặt hàng hiện tại.")
		}
		cost64 := int64(pay.Price) * int64(req.BuyQty)
		count64 := int64(pay.Quantity) * int64(req.BuyQty)
		if cost64 < 1 || cost64 > math.MaxInt32 || count64 < 1 || count64 > math.MaxInt32 {
			return nil, nil, newShopError("quantity_invalid", "Tổng giá hoặc số lượng vượt giới hạn native; chưa mua.")
		}
		curCol, err := CoinTypeToCurrency(pay.CoinType)
		if err != nil {
			return nil, nil, newShopError("payment_invalid", err.Error())
		}

		var rewards []BoxRewardGrant
		if box, hasBox := cat.Boxes[strconv.Itoa(offer.ItemID)]; hasBox {
			if err := checkBoxUsableMain(box, items, garage); err != nil {
				return nil, nil, err
			}
			if offer.AutoUse {
				if box.Mode != "fixed" {
					return nil, nil, newShopError("offer_unsupported", "Hộp ngẫu nhiên dùng ngay chưa được hỗ trợ.")
				}
				for _, fg := range box.FixedRewards {
					rewards = append(rewards, BoxRewardGrant{
						Kind:     fg.Kind,
						ID:       fg.ID,
						Quantity: fg.Quantity * int(count64),
					})
				}
			}
		}
		if len(rewards) == 0 {
			kind := "item"
			if offer.GrantKind == "tank" {
				kind = "tank"
			}
			rewards = []BoxRewardGrant{{Kind: kind, ID: offer.ItemID, Quantity: int(count64)}}
		}

		sim := cloneSimState(profile, items, garage)
		if err := applySimulatedCurrency(&sim, curCol, -cost64); err != nil {
			if errors.Is(err, ErrInsufficientFunds) {
				return nil, nil, newShopError("insufficient_funds", "Không đủ "+CurrencyLabel(curCol)+"; chưa mua.")
			}
			return nil, nil, newShopError("wallet_overflow", err.Error())
		}
		if err := simulateGrants(&sim, rewards, cat); err != nil {
			return nil, nil, err
		}

		branch := plannedBranch{
			outcome: "purchase",
			grants:  rewards,
		}
		branch.debit.currency = curCol
		branch.debit.amount = cost64
		quote := map[string]any{
			"kind":        "buy",
			"profile_id":  profile.ProfileID,
			"policy":      "all_or_nothing",
			"goods_id":    offer.GoodsID,
			"item_id":     offer.ItemID,
			"name":        offer.Name,
			"quantity":    req.BuyQty,
			"payment":     pay.Key,
			"coin_type":   pay.CoinType,
			"unit_price":  pay.Price,
			"total_price": cost64,
			"rewards":     cat.describeGrants(rewards),
		}
		return quote, []plannedBranch{branch}, nil
	}

	// open_box
	ref := req.OpenItem
	box, ok := cat.Boxes[strconv.Itoa(int(ref.TemplateID))]
	if !ok {
		return nil, nil, newShopError("box_unsupported", "Vật phẩm này chưa có cơ chế mở hộp được hỗ trợ.")
	}
	foundItem := findInventoryRef(items, ref)
	if foundItem == nil {
		return nil, nil, newShopError("target_missing", "Không tìm thấy hộp trong ngăn Vật phẩm.")
	}
	var branches []plannedBranch
	if box.Mode == "fixed" {
		branches = []plannedBranch{{outcome: "fixed", grants: box.FixedRewards, consume: ref}}
	} else {
		for _, g := range box.MainRewards {
			branches = append(branches, plannedBranch{outcome: "main", grants: []BoxRewardGrant{g}, consume: ref})
		}
		for _, g := range box.MaterialRewards {
			branches = append(branches, plannedBranch{outcome: "material", grants: []BoxRewardGrant{g}, consume: ref})
		}
	}
	if len(branches) == 0 {
		return nil, nil, newShopError("box_config", "Hộp chưa có phần thưởng hợp lệ.")
	}
	// All-or-nothing preflight across EVERY possible outcome before roll.
	for _, br := range branches {
		sim := cloneSimState(profile, items, garage)
		if err := simulateConsumeBox(&sim, ref); err != nil {
			return nil, nil, err
		}
		if err := simulateGrants(&sim, br.grants, cat); err != nil {
			return nil, nil, err
		}
	}
	quote := map[string]any{
		"kind":       "open_box",
		"profile_id": profile.ProfileID,
		"policy":     "all_or_nothing",
		"item_id":    box.ItemID,
		"name":       box.Name,
		"quantity":   1,
		"box":        cat.PublicCatalogPayload()["boxes"].(map[string]any)[strconv.Itoa(box.ItemID)],
	}
	return quote, branches, nil
}

func checkBoxUsableMain(box ShopBox, items []sqlcdb.InventoryItem, garage []sqlcdb.GarageTank) error {
	if box.Mode != "random" {
		return nil
	}
	for _, g := range box.MainRewards {
		switch g.Kind {
		case "tank":
			tid, _ := grantIDInt(g.ID)
			for _, t := range garage {
				if int(t.TankID) == tid && t.ContType == 0 {
					return newShopError("already_owned", "Bạn đã sở hữu phần thưởng vĩnh viễn trong hộp. Không thể mua thêm hộp này; chưa trừ tiền.")
				}
			}
		case "item":
			iid, _ := grantIDInt(g.ID)
			for _, it := range items {
				if int(it.TemplateID) == iid && it.Count > 0 && it.LifeTime == 0 {
					return newShopError("already_owned", "Bạn đã sở hữu phần thưởng vĩnh viễn trong hộp. Không thể mua thêm hộp này; chưa trừ tiền.")
				}
			}
		}
	}
	return nil
}

func findInventoryRef(items []sqlcdb.InventoryItem, ref *shopItemRef) *sqlcdb.InventoryItem {
	for i := range items {
		it := &items[i]
		if int(it.Container) == ref.Container &&
			it.Uuid == ref.UUID &&
			uint32(it.TemplateID) == ref.TemplateID &&
			int(it.Count) == ref.Count &&
			int(it.SlotNo) == ref.SlotNo {
			return it
		}
	}
	return nil
}

func simulateConsumeBox(sim *simState, ref *shopItemRef) error {
	for i := range sim.items {
		it := &sim.items[i]
		if int(it.Container) == ref.Container && it.Uuid == ref.UUID {
			if it.Count <= 0 {
				return newShopError("target_missing", "Số lượng hộp không hợp lệ.")
			}
			it.Count--
			if it.Count == 0 {
				sim.items = append(sim.items[:i], sim.items[i+1:]...)
			}
			return nil
		}
	}
	return newShopError("target_missing", "Không tìm thấy hộp.")
}

func applySimulatedCurrency(sim *simState, currency string, delta int64) error {
	var ptr *int64
	switch currency {
	case CurrencyGold:
		ptr = &sim.profile.Gold
	case CurrencySilver:
		ptr = &sim.profile.Silver
	case CurrencyVoucher:
		ptr = &sim.profile.Voucher
	default:
		return fmt.Errorf("unsupported currency %s", currency)
	}
	next := *ptr + delta
	if next < 0 {
		return ErrInsufficientFunds
	}
	if next > math.MaxInt32 {
		return ErrWalletOverflow
	}
	*ptr = next
	return nil
}

func capacityForContainer(container int, profile sqlcdb.Profile) int {
	if container == 2 {
		if profile.InventorySlots > 0 {
			return int(profile.InventorySlots)
		}
		return 45
	}
	if capVal, ok := containerCapacities[container]; ok {
		return capVal
	}
	return 90
}

func simulateGrants(sim *simState, grants []BoxRewardGrant, cat *NormalShopCatalog) error {
	for _, g := range grants {
		desc, ok := cat.Rewards[rewardKey(g.Kind, g.ID)]
		if !ok {
			return newShopError("catalog_mismatch", "Phần thưởng không tồn tại trong danh mục.")
		}
		switch g.Kind {
		case "currency":
			col, err := CatalogCurrencyToColumn(fmt.Sprint(g.ID))
			if err != nil {
				return newShopError("catalog_mismatch", err.Error())
			}
			if err := applySimulatedCurrency(sim, col, int64(g.Quantity)); err != nil {
				return newShopError("wallet_overflow", "Ví sẽ vượt giới hạn; giữ nguyên.")
			}
		case "tank":
			tid, _ := grantIDInt(g.ID)
			for _, t := range sim.garage {
				if int(t.TankID) == tid && t.ContType == 0 {
					return newShopError("already_owned", "Bạn đã sở hữu tank vĩnh viễn này; giữ nguyên.")
				}
			}
			sim.garage = append(sim.garage, sqlcdb.GarageTank{TankID: int32(tid), ContType: 0})
		case "item":
			iid, _ := grantIDInt(g.ID)
			cont := desc.Container
			if cont <= 0 {
				cont = 2
			}
			stackMax := desc.StackMax
			if stackMax <= 0 {
				stackMax = 1
			}
			if desc.Unique {
				for _, it := range sim.items {
					if int(it.TemplateID) == iid && it.Count > 0 && it.LifeTime == 0 {
						return newShopError("already_owned", "Bạn đã sở hữu vật phẩm vĩnh viễn này; giữ nguyên.")
					}
				}
			}
			remaining := g.Quantity
			usedSlots := make(map[int]bool)
			for i := range sim.items {
				if int(sim.items[i].Container) != cont {
					continue
				}
				usedSlots[int(sim.items[i].SlotNo)] = true
				if remaining > 0 && int(sim.items[i].TemplateID) == iid && int(sim.items[i].Count) < stackMax {
					add := min(remaining, stackMax-int(sim.items[i].Count))
					sim.items[i].Count += int32(add)
					remaining -= add
				}
			}
			capLimit := capacityForContainer(cont, sim.profile)
			slot := 0
			for remaining > 0 {
				for slot < capLimit && usedSlots[slot] {
					slot++
				}
				if slot >= capLimit {
					return newShopError("bag_full", "Túi không đủ chỗ; chưa tiêu hoặc nhận thêm.")
				}
				add := min(remaining, stackMax)
				usedSlots[slot] = true
				sim.items = append(sim.items, sqlcdb.InventoryItem{
					Container:  int32(cont),
					TemplateID: int32(iid),
					Count:      int32(add),
					SlotNo:     int16(slot),
				})
				remaining -= add
			}
		}
	}
	return nil
}

func selectBranch(kind string, branches []plannedBranch) (plannedBranch, error) {
	if kind == "buy" || (len(branches) == 1 && branches[0].outcome == "fixed") {
		return branches[0], nil
	}
	nBig, err := rand.Int(rand.Reader, big.NewInt(100))
	if err != nil {
		return plannedBranch{}, err
	}
	targetOutcome := "material"
	if nBig.Int64() < 10 {
		targetOutcome = "main"
	}
	var pool []plannedBranch
	for _, br := range branches {
		if br.outcome == targetOutcome {
			pool = append(pool, br)
		}
	}
	if len(pool) == 0 {
		pool = branches
	}
	idxBig, err := rand.Int(rand.Reader, big.NewInt(int64(len(pool))))
	if err != nil {
		return plannedBranch{}, err
	}
	return pool[idxBig.Int64()], nil
}

func commitShopBranch(
	ctx context.Context,
	q *sqlcdb.Queries,
	gd *gamedata.Catalog,
	clk clock.Clock,
	profileID int64,
	opID string,
	profile *sqlcdb.Profile,
	items *[]sqlcdb.InventoryItem,
	garage *[]sqlcdb.GarageTank,
	branch plannedBranch,
	cat *NormalShopCatalog,
) ([][]byte, error) {
	touchedContainers := make(map[int]bool)
	walletChanged := false
	garageChanged := false

	if branch.debit.amount > 0 {
		if err := ApplyCurrencyDeltaTx(
			ctx, q, profile, branch.debit.currency, -branch.debit.amount,
			"normal_shop_buy", "shop_v1:"+opID+":debit",
		); err != nil {
			return nil, err
		}
		walletChanged = true
	}

	if branch.consume != nil {
		ref := branch.consume
		for i := range *items {
			it := &(*items)[i]
			if int(it.Container) == ref.Container && it.Uuid == ref.UUID {
				if it.Count <= 1 {
					if err := q.DeleteInventoryItem(ctx, sqlcdb.DeleteInventoryItemParams{
						ProfileID: profileID,
						Container: it.Container,
						Uuid:      it.Uuid,
					}); err != nil {
						return nil, err
					}
					*items = append((*items)[:i], (*items)[i+1:]...)
				} else {
					it.Count--
					if err := q.UpdateInventoryItemCountAndFlags(ctx, sqlcdb.UpdateInventoryItemCountAndFlagsParams{
						ProfileID: profileID,
						Container: it.Container,
						Uuid:      it.Uuid,
						Count:     it.Count,
						ExtFlag:   it.ExtFlag,
					}); err != nil {
						return nil, err
					}
				}
				touchedContainers[ref.Container] = true
				break
			}
		}
	}

	nowSec := int32(clk.Now().Unix())
	maxOrd := int32(-1)
	for _, g := range *garage {
		if g.Ordinal > maxOrd {
			maxOrd = g.Ordinal
		}
	}

	for gIdx, g := range branch.grants {
		desc := cat.Rewards[rewardKey(g.Kind, g.ID)]
		switch g.Kind {
		case "currency":
			col, _ := CatalogCurrencyToColumn(fmt.Sprint(g.ID))
			if err := ApplyCurrencyDeltaTx(
				ctx, q, profile, col, int64(g.Quantity),
				"normal_shop_reward", fmt.Sprintf("shop_v1:%s:grant_%d", opID, gIdx),
			); err != nil {
				return nil, err
			}
			walletChanged = true
		case "tank":
			tid, _ := grantIDInt(g.ID)
			lvl := int16(desc.Level)
			if lvl <= 0 {
				lvl = 1
			}
			maxOrd++
			tUUID := fmt.Sprintf("shop-%d-%d-%s", profileID, tid, newHex8())
			extID := int32(0)
			if gd != nil {
				if row, err := gd.TableRow("TankUpTemplate_table.xml", map[string]string{
					"nTankId": strconv.Itoa(tid),
					"nLevel":  strconv.Itoa(int(lvl)),
				}); err == nil {
					if v, err := strconv.Atoi(row["nExternalId"]); err == nil {
						extID = int32(v)
					}
				}
			}
			gt := sqlcdb.GarageTank{
				ProfileID:  profileID,
				Ordinal:    maxOrd,
				Uuid:       tUUID,
				TankID:     int32(tid),
				Level:      lvl,
				ExternalID: extID,
				OwnTime:    nowSec,
			}
			if err := q.InsertGarageTank(ctx, sqlcdb.InsertGarageTankParams{
				ProfileID:       gt.ProfileID,
				Ordinal:         gt.Ordinal,
				Uuid:            gt.Uuid,
				TankID:          gt.TankID,
				Level:           gt.Level,
				ExternalID:      gt.ExternalID,
				OwnTime:         gt.OwnTime,
			}); err != nil {
				return nil, err
			}
			*garage = append(*garage, gt)
			garageChanged = true
		case "item":
			iid, _ := grantIDInt(g.ID)
			cont := desc.Container
			if cont <= 0 {
				cont = 2
			}
			stackMax := desc.StackMax
			if stackMax <= 0 {
				stackMax = 1
			}
			touchedContainers[cont] = true
			remaining := g.Quantity
			usedSlots := make(map[int]bool)
			for i := range *items {
				it := &(*items)[i]
				if int(it.Container) != cont {
					continue
				}
				usedSlots[int(it.SlotNo)] = true
				if remaining > 0 && int(it.TemplateID) == iid && int(it.Count) < stackMax {
					add := min(remaining, stackMax-int(it.Count))
					it.Count += int32(add)
					remaining -= add
					if err := q.UpdateInventoryItemCountAndFlags(ctx, sqlcdb.UpdateInventoryItemCountAndFlagsParams{
						ProfileID: profileID,
						Container: it.Container,
						Uuid:      it.Uuid,
						Count:     it.Count,
						ExtFlag:   it.ExtFlag,
					}); err != nil {
						return nil, err
					}
				}
			}
			capLimit := capacityForContainer(cont, *profile)
			slot := 0
			for remaining > 0 {
				for slot < capLimit && usedSlots[slot] {
					slot++
				}
				if slot >= capLimit {
					return nil, newShopError("bag_full", "Túi không đủ chỗ.")
				}
				add := min(remaining, stackMax)
				usedSlots[slot] = true
				itUUID := fmt.Sprintf("shop-%d-%s", iid, newHex8())
				newIt := sqlcdb.InventoryItem{
					ProfileID:  profileID,
					Container:  int32(cont),
					Uuid:       itUUID,
					TemplateID: int32(iid),
					Count:      int32(add),
					CreateTime: nowSec,
					SlotNo:     int16(slot),
				}
				if err := q.InsertInventoryItem(ctx, sqlcdb.InsertInventoryItemParams{
					ProfileID:  newIt.ProfileID,
					Container:  newIt.Container,
					Uuid:       newIt.Uuid,
					TemplateID: newIt.TemplateID,
					Count:      newIt.Count,
					CreateTime: newIt.CreateTime,
					SlotNo:     newIt.SlotNo,
				}); err != nil {
					return nil, err
				}
				*items = append(*items, newIt)
				remaining -= add
			}
		}
	}

	var frames [][]byte
	if walletChanged {
		frames = append(frames, protocol.EncodeCurrencyUpdate(CurrenciesOf(*profile)))
	}
	for _, cont := range snapshotContainers {
		if !touchedContainers[cont] {
			continue
		}
		var wire []protocol.InventoryItem
		for _, it := range *items {
			if int(it.Container) == cont {
				wire = append(wire, dbItemToWire(it))
			}
		}
		frames = append(frames, protocol.EncodeFrame(
			protocol.MsgSInventoryList,
			protocol.EncodeInventoryList(uint32(cont), wire, 1),
		))
	}
	if garageChanged {
		frames = append(frames, encodeGarageFrame(*profile, *garage, gd))
	}
	return frames, nil
}

func buildSnapshotFrames(profile sqlcdb.Profile, items []sqlcdb.InventoryItem, garage []sqlcdb.GarageTank, gd *gamedata.Catalog) [][]byte {
	frames := make([][]byte, 0, len(snapshotContainers)+2)
	frames = append(frames, protocol.EncodeCurrencyUpdate(CurrenciesOf(profile)))
	for _, cont := range snapshotContainers {
		var wire []protocol.InventoryItem
		for _, it := range items {
			if int(it.Container) == cont {
				wire = append(wire, dbItemToWire(it))
			}
		}
		frames = append(frames, protocol.EncodeFrame(
			protocol.MsgSInventoryList,
			protocol.EncodeInventoryList(uint32(cont), wire, 1),
		))
	}
	frames = append(frames, encodeGarageFrame(profile, garage, gd))
	return frames
}

func encodeGarageFrame(profile sqlcdb.Profile, garage []sqlcdb.GarageTank, gd *gamedata.Catalog) []byte {
	wire := make([]protocol.GarageTank, 0, len(garage))
	for _, g := range garage {
		active := false
		if profile.SelectedTankUuid != "" {
			active = g.Uuid == profile.SelectedTankUuid
		} else {
			active = g.TankID == profile.TankID
		}
		flag := uint32(g.ExtFlag) &^ 2
		if active {
			flag |= 2
		}
		wire = append(wire, protocol.GarageTank{
			UUID:            g.Uuid,
			TankID:          uint32(g.TankID),
			Level:           uint8(g.Level),
			Exp:             uint32(g.NExp),
			ExtFlag:         flag,
			StthLevel:       uint8(g.StthLevel),
			ExternalID:      uint32(g.ExternalID),
			WarCount:        uint32(g.WarCount),
			WeekWarCount:    uint32(g.WeekWarCount),
			ContType:        uint8(g.ContType),
			CashHire:        uint8(g.CashHire),
			CoinHire:        uint8(g.CoinHire),
			ExistTime:       uint32(g.ExistTime),
			HaloID:          uint32(g.HaloID),
			SkinFrameType:   uint8(g.SkinFrameType),
			OwnTime:         uint32(g.OwnTime),
			StthCount:       uint8(g.StthCount),
			ComSkillID:      uint32(g.ComSkillID),
			CrystalSchemeID: uint8(g.CrystalSchemeID),
			TalPageUUID:     g.TalPageUuid,
			ProfVal:         uint32(g.ProfVal),
			BattleGains:     g.BattleGains,
		})
	}
	trailer := garageTrailerBytes
	if gd != nil && len(gd.GarageTrailer()) >= 2 {
		trailer = gd.GarageTrailer()
	}
	return protocol.EncodeFrame(protocol.MsgSGarageList, protocol.EncodeGaragePayload(wire, trailer))
}

func stateRevision(profile sqlcdb.Profile, items []sqlcdb.InventoryItem, garage []sqlcdb.GarageTank, catRev string) (string, error) {
	itemSig := make([]string, 0, len(items))
	for _, it := range items {
		itemSig = append(itemSig, fmt.Sprintf("%d:%s:%d:%d:%d:%d", it.Container, it.Uuid, it.TemplateID, it.Count, it.SlotNo, it.ExtFlag))
	}
	garageSig := make([]string, 0, len(garage))
	for _, g := range garage {
		garageSig = append(garageSig, fmt.Sprintf("%s:%d:%d:%d", g.Uuid, g.TankID, g.Level, g.ContType))
	}
	return DigestSHA256(map[string]any{
		"catalog":  catRev,
		"wallet":   CurrenciesOf(profile),
		"items":    itemSig,
		"garage":   garageSig,
		"selected": profile.SelectedTankUuid,
	})
}

func signProof(
	sess *ShopSession,
	profileID int64,
	opID, intentHash, revHash string,
	quote map[string]any,
	expires int64,
) (string, error) {
	canon, err := CanonicalJSON(map[string]any{
		"profile":    profileID,
		"generation": sess.Generation,
		"operation_id": opID,
		"intent":     intentHash,
		"revision":   revHash,
		"quote":      quote,
		"expires":    expires,
	})
	if err != nil {
		return "", err
	}
	mac := hmac.New(sha256.New, sess.Secret)
	mac.Write([]byte(canon))
	return hex.EncodeToString(mac.Sum(nil)), nil
}

func shopErrorReply(reqID, opID, action string, err error, notCommitted bool) ShopV1Result {
	code := "shop_invalid"
	msg := err.Error()
	var se *shopError
	if errors.As(err, &se) {
		code = se.code
		msg = se.message
	}
	frame, encErr := protocol.EncodeShopV1Reply(map[string]any{
		"v":            shopV1Version,
		"request_id":   reqID,
		"operation_id": opID,
		"action":       action,
		"ok":           false,
		"error": map[string]any{
			"code":          code,
			"message":       msg,
			"not_committed": notCommitted,
		},
	})
	if encErr != nil {
		return ShopV1Result{ErrorMsg: msg}
	}
	return ShopV1Result{
		Frames:   [][]byte{frame},
		ErrorMsg: msg,
	}
}

func newHex8() string {
	var b [4]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}
