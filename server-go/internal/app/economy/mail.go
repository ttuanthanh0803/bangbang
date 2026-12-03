package economy

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/domain/tanks"
	"github.com/bangbang/server-go/internal/gamedata"
	"github.com/bangbang/server-go/internal/protocol"
	pgstore "github.com/bangbang/server-go/internal/store/postgres"
	"github.com/bangbang/server-go/internal/store/postgres/sqlcdb"
)

const (
	MailV1Version          = 1
	MailSenderName         = "Quản trị offline"
	MailCapacity           = 30
	MailClaimRetentionSecs = 12 * 60 * 60
	MailDefaultPageSize    = 5
	MailMaxRows            = 16
)

var (
	reMailIdent = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
	reMailID    = regexp.MustCompile(`^mail-[0-9a-f]{32}$`)
)

// MailError carries a structured error code and Vietnamese message for mail operations.
type MailError struct {
	Code      string `json:"code"`
	Message   string `json:"message"`
	RequestID string `json:"request_id,omitempty"`
}

func (e *MailError) Error() string { return e.Message }

func newMailError(code, msg string) *MailError {
	return &MailError{Code: code, Message: msg}
}

// MailRecipient identifies the target character of an offline mail.
type MailRecipient struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

// MailReward describes one reward line in an offline mail.
type MailReward struct {
	Kind     string `json:"kind"`
	ID       any    `json:"id"`
	Quantity int    `json:"quantity"`
	Category string `json:"category,omitempty"`
	Name     string `json:"name,omitempty"`
}

// MailSendRequest is the input for SendOfflineMail.
type MailSendRequest struct {
	RequestID string        `json:"request_id"`
	Recipient MailRecipient `json:"recipient"`
	Subject   string        `json:"subject"`
	Body      string        `json:"body"`
	Rewards   []MailReward  `json:"rewards"`
}

// MailSendResult is returned by SendOfflineMail.
type MailSendResult struct {
	MailID    string        `json:"mail_id"`
	RequestID string        `json:"request_id"`
	Recipient MailRecipient `json:"recipient"`
	Status    string        `json:"status"`
	Duplicate bool          `json:"duplicate"`
	CreatedAt int64         `json:"created_at"`
	Removed   bool          `json:"removed,omitempty"`
}

// MailV1Result holds native frames + S60001 reply for C60000.
type MailV1Result struct {
	Frames   [][]byte
	ErrorMsg string
}

type mailV1Request struct {
	V         int    `json:"v"`
	RequestID string `json:"request_id"`
	Action    string `json:"action"`
	Offset    int    `json:"offset,omitempty"`
	Limit     int    `json:"limit,omitempty"`
	Filter    string `json:"filter,omitempty"`
	MailID    string `json:"mail_id,omitempty"`
}

// MailUnreadCount returns the unread mail count for profileID.
func MailUnreadCount(ctx context.Context, pool *pgxpool.Pool, profileID int64) int32 {
	if pool == nil || profileID <= 0 {
		return 0
	}
	cnt, err := sqlcdb.New(pool).CountMailsByProfile(ctx, profileID)
	if err != nil {
		return 0
	}
	return int32(cnt.Unread)
}

func normalizeMailRewards(rewards []MailReward, effCat *NormalShopCatalog) ([]MailReward, error) {
	if len(rewards) < 1 || len(rewards) > MailMaxRows {
		return nil, newMailError("rewards_invalid", "Mỗi thư cần từ 1 đến 16 dòng quà.")
	}
	seen := make(map[string]bool, len(rewards))
	out := make([]MailReward, 0, len(rewards))
	for _, r := range rewards {
		if r.Kind != "currency" && r.Kind != "tank" && r.Kind != "item" {
			return nil, newMailError("rewards_invalid", "Mã, loại hoặc số lượng quà không hợp lệ.")
		}
		if r.Quantity < 1 || r.Quantity > math.MaxInt32 {
			return nil, newMailError("quantity_invalid", "Số lượng quà vượt giới hạn an toàn.")
		}
		var key string
		var normID any
		var category string
		var name string
		if r.Kind == "currency" {
			idStr, ok := r.ID.(string)
			if !ok || (idStr != "cash" && idStr != "golden" && idStr != "gift") {
				return nil, newMailError("rewards_invalid", "Mã hoặc loại quà không hợp lệ.")
			}
			key = "currency:" + idStr
			normID = idStr
			category = "currency"
			switch idStr {
			case "cash":
				name = "Xu"
			case "golden":
				name = "Bạc"
			case "gift":
				name = "Xu khóa"
			}
		} else {
			idInt, ok := grantIDInt(r.ID)
			if !ok || idInt < 1 {
				return nil, newMailError("rewards_invalid", "Mã hoặc loại quà không hợp lệ.")
			}
			key = r.Kind + ":" + strconv.Itoa(idInt)
			normID = idInt
			if r.Kind == "tank" {
				category = "tank"
				name = fmt.Sprintf("Tank %d", idInt)
			} else {
				category = "material"
				name = fmt.Sprintf("Vật phẩm %d", idInt)
			}
		}
		if seen[key] {
			return nil, newMailError("reward_duplicate", "Mỗi món quà chỉ xuất hiện một dòng.")
		}
		seen[key] = true
		if r.Kind == "currency" {
			if r.Quantity > 2_000_000_000 {
				return nil, newMailError("quantity_invalid", "Số lượng quà vượt giới hạn an toàn.")
			}
		} else if effCat != nil && len(effCat.Rewards) > 0 {
			desc, ok := effCat.Rewards[key]
			if !ok {
				return nil, newMailError("reward_unsupported", "Quà chưa được runtime hỗ trợ; không mở nội dung còn khóa.")
			}
			if desc.MaxQuantity > 0 && r.Quantity > desc.MaxQuantity {
				return nil, newMailError("quantity_invalid", "Số lượng quà vượt giới hạn an toàn.")
			}
			if desc.Category != "" {
				category = desc.Category
			}
			if desc.Name != "" {
				name = desc.Name
			}
		}
		out = append(out, MailReward{
			Kind:     r.Kind,
			ID:       normID,
			Quantity: r.Quantity,
			Category: category,
			Name:     name,
		})
	}
	sort.SliceStable(out, func(i, j int) bool {
		return out[i].Kind+":"+fmt.Sprint(out[i].ID) < out[j].Kind+":"+fmt.Sprint(out[j].ID)
	})
	return out, nil
}

func validateMailText(field, val string, maxChars, maxBytes int, required bool) (string, error) {
	trimmed := strings.TrimSpace(norm.NFC.String(val))
	if (required && trimmed == "") || !utf8.ValidString(trimmed) ||
		utf8.RuneCountInString(trimmed) > maxChars || len([]byte(trimmed)) > maxBytes {
		return "", newMailError("text_invalid", "Tiêu đề tối đa 80 ký tự/240 byte; nội dung tối đa 2000 ký tự/6000 byte.")
	}
	for _, r := range trimmed {
		if r < 32 && r != '\n' && r != '\t' {
			return "", newMailError("text_invalid", "Tiêu đề hoặc nội dung chứa ký tự điều khiển.")
		}
	}
	_ = field
	return trimmed, nil
}

func mailPayloadHash(req MailSendRequest) (string, error) {
	canonicalRewards := make([]map[string]any, 0, len(req.Rewards))
	for _, r := range req.Rewards {
		var normID any = r.ID
		if idInt, ok := grantIDInt(r.ID); ok {
			normID = idInt
		}
		canonicalRewards = append(canonicalRewards, map[string]any{
			"id":       normID,
			"kind":     r.Kind,
			"quantity": r.Quantity,
		})
	}
	sort.SliceStable(canonicalRewards, func(i, j int) bool {
		return canonicalRewards[i]["kind"].(string)+":"+fmt.Sprint(canonicalRewards[i]["id"]) <
			canonicalRewards[j]["kind"].(string)+":"+fmt.Sprint(canonicalRewards[j]["id"])
	})
	canonical := map[string]any{
		"body":      req.Body,
		"recipient": map[string]any{"id": req.Recipient.ID, "name": req.Recipient.Name},
		"rewards":   canonicalRewards,
		"subject":   req.Subject,
	}
	raw, err := CanonicalJSON(canonical)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:]), nil
}

// SendOfflineMail atomically enqueues a durable gift mail and its idempotency receipt.
func SendOfflineMail(
	ctx context.Context,
	pool *pgxpool.Pool,
	cat *gamedata.Catalog,
	clk clock.Clock,
	req MailSendRequest,
) (*MailSendResult, error) {
	if !reMailIdent.MatchString(req.RequestID) {
		return nil, newMailError("request_id_invalid", "Mã yêu cầu cần 1–64 ký tự chữ/số/gạch nối.")
	}
	if req.Recipient.ID < 1 || req.Recipient.ID > math.MaxUint32 || req.Recipient.Name == "" || utf8.RuneCountInString(req.Recipient.Name) > 128 {
		return nil, newMailError("recipient_invalid", "Chọn chính xác ID và tên nhân vật nhận thư.")
	}
	var err error
	req.Subject, err = validateMailText("subject", req.Subject, 80, 240, true)
	if err != nil {
		return nil, err
	}
	req.Body, err = validateMailText("body", req.Body, 2000, 6000, false)
	if err != nil {
		return nil, err
	}
	effCat := buildMailRewardsCatalog(cat)
	req.Rewards, err = normalizeMailRewards(req.Rewards, effCat)
	if err != nil {
		return nil, err
	}
	hash, err := mailPayloadHash(req)
	if err != nil {
		return nil, err
	}
	if clk == nil {
		clk = clock.NewReal()
	}
	nowSec := clk.Now().Unix()

	var result *MailSendResult
	err = pgstore.WithTx(ctx, pool, func(ctx context.Context, q *sqlcdb.Queries) error {
		prev, pErr := q.GetMailSendReceiptByRequestID(ctx, req.RequestID)
		if pErr == nil {
			if prev.PayloadHash != hash {
				return newMailError("idempotency_conflict", "Mã yêu cầu này đã dùng cho nội dung khác; không gửi thêm thư.")
			}
			var rec MailRecipient
			_ = json.Unmarshal(prev.RecipientJson, &rec)
			status := "pending"
			if prev.LiveClaimedAtSec.Valid || prev.ClaimedAtSec.Valid {
				status = "claimed"
			}
			result = &MailSendResult{
				MailID:    prev.MailID,
				RequestID: req.RequestID,
				Recipient: rec,
				Status:    status,
				Duplicate: true,
				CreatedAt: prev.CreatedAtSec,
				Removed:   prev.DeletedAtSec.Valid,
			}
			return nil
		}
		if !errors.Is(pErr, pgx.ErrNoRows) {
			return pErr
		}

		profile, pErr := q.GetProfileForUpdate(ctx, req.Recipient.ID)
		if pErr != nil {
			if errors.Is(pErr, pgx.ErrNoRows) {
				return newMailError("recipient_missing", "Nhân vật không tồn tại; không tự tạo tài khoản nhận quà.")
			}
			return pErr
		}
		user, uErr := q.GetUserByUsername(ctx, profile.Username)
		if uErr == nil && user.Disabled {
			mErr := newMailError("recipient_deleted", "Tài khoản đã bị khóa; khôi phục tài khoản trước khi gửi thư mới.")
			mErr.RequestID = req.RequestID
			return mErr
		}
		if profile.Name != req.Recipient.Name {
			mErr := newMailError("recipient_changed", "Tên nhân vật đã đổi; chọn lại đúng ID và xem trước lần nữa.")
			mErr.RequestID = req.RequestID
			return mErr
		}

		if err := cleanupProfileMailsTx(ctx, q, profile.ProfileID, nowSec); err != nil {
			return err
		}
		if _, err := makeMailRoomTx(ctx, q, profile.ProfileID, MailCapacity-1, nowSec); err != nil {
			return err
		}
		cnt, err := q.CountMailsByProfile(ctx, profile.ProfileID)
		if err != nil {
			return err
		}
		if cnt.Total >= MailCapacity {
			mErr := newMailError("mailbox_full", "Hòm thư đã đủ 30 thư. Nhận quà và dọn thư trước khi gửi thêm.")
			mErr.RequestID = req.RequestID
			return mErr
		}

		mailID := "mail-" + newHex8() + newHex8() + newHex8() + newHex8()
		recJSON, _ := json.Marshal(req.Recipient)
		rewJSON, _ := json.Marshal(req.Rewards)
		if err := q.InsertMail(ctx, sqlcdb.InsertMailParams{
			ID:            mailID,
			ProfileID:     profile.ProfileID,
			RecipientJson: recJSON,
			Subject:       req.Subject,
			Body:          req.Body,
			RewardsJson:   rewJSON,
			CreatedAtSec:  nowSec,
		}); err != nil {
			return err
		}
		if err := q.InsertMailSendReceipt(ctx, sqlcdb.InsertMailSendReceiptParams{
			RequestID:     req.RequestID,
			PayloadHash:   hash,
			MailID:        mailID,
			ProfileID:     profile.ProfileID,
			RecipientJson: recJSON,
			CreatedAtSec:  nowSec,
		}); err != nil {
			return err
		}
		result = &MailSendResult{
			MailID:    mailID,
			RequestID: req.RequestID,
			Recipient: req.Recipient,
			Status:    "pending",
			Duplicate: false,
			CreatedAt: nowSec,
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

func cleanupProfileMailsTx(ctx context.Context, q *sqlcdb.Queries, profileID, nowSec int64) error {
	expired, err := q.ListClaimedExpiredMailsByProfile(ctx, sqlcdb.ListClaimedExpiredMailsByProfileParams{
		ProfileID:    profileID,
		ClaimedAtSec: pgInt8(nowSec - MailClaimRetentionSecs),
	})
	if err != nil {
		return err
	}
	_, err = deleteMailRowsTx(ctx, q, expired, nowSec)
	return err
}

func makeMailRoomTx(ctx context.Context, q *sqlcdb.Queries, profileID int64, target int64, nowSec int64) (map[string]bool, error) {
	cnt, err := q.CountMailsByProfile(ctx, profileID)
	if err != nil {
		return nil, err
	}
	excess := cnt.Total - target
	if excess <= 0 {
		return nil, nil
	}
	oldest, err := q.ListOldestClaimedMailsByProfile(ctx, sqlcdb.ListOldestClaimedMailsByProfileParams{
		ProfileID: profileID,
		Limit:     int32(excess),
	})
	if err != nil {
		return nil, err
	}
	deleted, err := deleteMailRowsTx(ctx, q, oldest, nowSec)
	if err != nil {
		return nil, err
	}
	out := make(map[string]bool, len(deleted))
	for _, id := range deleted {
		out[id] = true
	}
	return out, nil
}

func deleteMailRowsTx(ctx context.Context, q *sqlcdb.Queries, rows []sqlcdb.Mail, nowSec int64) ([]string, error) {
	deleted := make([]string, 0, len(rows))
	for _, m := range rows {
		if !m.ClaimedAtSec.Valid {
			return nil, newMailError("mail_unclaimed", "Thư còn quà. Hãy nhận hết quà trước khi xóa.")
		}
		if err := q.UpdateMailSendReceiptDeleted(ctx, sqlcdb.UpdateMailSendReceiptDeletedParams{
			MailID:       m.ID,
			ProfileID:    m.ProfileID,
			ClaimedAtSec: m.ClaimedAtSec,
			DeletedAtSec: pgInt8(nowSec),
		}); err != nil {
			return nil, err
		}
		if err := q.DeleteMailByID(ctx, sqlcdb.DeleteMailByIDParams{
			ID:        m.ID,
			ProfileID: m.ProfileID,
		}); err != nil {
			return nil, err
		}
		deleted = append(deleted, m.ID)
	}
	return deleted, nil
}

func pgInt8(v int64) pgtype.Int8 { return pgtype.Int8{Int64: v, Valid: true} }

func optInt8Ptr(v pgtype.Int8) any {
	if !v.Valid {
		return nil
	}
	return v.Int64
}

func decodeMailV1Request(body []byte) (*mailV1Request, error) {
	raw, err := protocol.DecodeMailV1Payload(body)
	if err != nil {
		return nil, newMailError("request_invalid", err.Error())
	}
	env, err := parseStrictJSONObject(raw)
	if err != nil {
		return nil, newMailError("request_invalid", "JSON thư không hợp lệ.")
	}
	vInt, okV := asStrictIntRange(env["v"], MailV1Version, MailV1Version)
	reqID, okR := env["request_id"].(string)
	action, okA := env["action"].(string)
	if !okV || !okR || !okA || !reMailIdent.MatchString(reqID) {
		return nil, newMailError("request_invalid", "Phiên bản hoặc mã yêu cầu thư không hợp lệ.")
	}
	req := mailV1Request{
		V:         int(vInt),
		RequestID: reqID,
		Action:    action,
	}
	switch req.Action {
	case "list":
		for k := range env {
			switch k {
			case "v", "request_id", "action", "offset", "limit", "filter":
			default:
				return nil, newMailError("request_invalid", "Gói danh sách thư chứa trường ngoài hợp đồng.")
			}
		}
		if rawOff, hasOff := env["offset"]; hasOff {
			off64, okOff := asStrictIntRange(rawOff, 0, math.MaxInt32)
			if !okOff {
				return nil, newMailError("request_invalid", "Phân trang thư không hợp lệ.")
			}
			req.Offset = int(off64)
		}
		if rawLim, hasLim := env["limit"]; hasLim {
			lim64, okLim := asStrictIntRange(rawLim, 1, 50)
			if !okLim {
				return nil, newMailError("request_invalid", "Phân trang thư không hợp lệ.")
			}
			req.Limit = int(lim64)
		} else {
			req.Limit = MailDefaultPageSize
		}
		if rawFilt, hasFilt := env["filter"]; hasFilt {
			filtStr, okFilt := rawFilt.(string)
			if !okFilt || (filtStr != "all" && filtStr != "unread") {
				return nil, newMailError("request_invalid", "Bộ lọc hòm thư không hợp lệ.")
			}
			req.Filter = filtStr
		} else {
			req.Filter = "all"
		}
	case "read", "claim", "delete":
		for k := range env {
			switch k {
			case "v", "request_id", "action", "mail_id":
			default:
				return nil, newMailError("request_invalid", "Mã thư không hợp lệ.")
			}
		}
		mailID, okM := env["mail_id"].(string)
		if len(env) != 4 || !okM || !reMailID.MatchString(mailID) {
			return nil, newMailError("request_invalid", "Mã thư không hợp lệ.")
		}
		req.MailID = mailID
	case "delete_read":
		for k := range env {
			switch k {
			case "v", "request_id", "action":
			default:
				return nil, newMailError("request_invalid", "Gói xóa thư chứa trường ngoài hợp đồng.")
			}
		}
		if len(env) != 3 {
			return nil, newMailError("request_invalid", "Gói xóa thư chứa trường ngoài hợp đồng.")
		}
	default:
		return nil, newMailError("request_invalid", "Thao tác thư không được hỗ trợ.")
	}
	return &req, nil
}

// HandleMailV1 executes C60000 offline-mail actions atomically on Postgres.
func HandleMailV1(
	ctx context.Context,
	pool *pgxpool.Pool,
	cat *gamedata.Catalog,
	clk clock.Clock,
	profileID int64,
	payload []byte,
	inRestrictedPhase bool,
) MailV1Result {
	req, err := decodeMailV1Request(payload)
	if err != nil {
		reqID, act := "", ""
		return mailV1ErrResult(reqID, act, err)
	}
	if clk == nil {
		clk = clock.NewReal()
	}
	nowSec := clk.Now().Unix()

	effCat := buildMailRewardsCatalog(cat)

	var nativeFrames [][]byte
	resp := map[string]any{
		"v":           MailV1Version,
		"request_id":  req.RequestID,
		"action":      req.Action,
		"ok":          true,
		"capacity":    MailCapacity,
		"server_time": nowSec,
	}

	txErr := pgstore.WithTx(ctx, pool, func(ctx context.Context, q *sqlcdb.Queries) error {
		profile, err := q.GetProfileForUpdate(ctx, profileID)
		if err != nil {
			return err
		}
		if err := cleanupProfileMailsTx(ctx, q, profileID, nowSec); err != nil {
			return err
		}

		switch req.Action {
		case "list":
			cnt, err := q.CountMailsByProfile(ctx, profileID)
			if err != nil {
				return err
			}
			total := cnt.Total
			if req.Filter == "unread" {
				total = cnt.Unread
			}
			offset := req.Offset
			if total > 0 {
				maxOff := int((total - 1) / int64(req.Limit) * int64(req.Limit))
				if offset > maxOff {
					offset = maxOff
				}
			} else {
				offset = 0
			}
			var rows []sqlcdb.Mail
			if req.Filter == "unread" {
				rows, err = q.ListUnreadMailsByProfile(ctx, sqlcdb.ListUnreadMailsByProfileParams{
					ProfileID: profileID,
					Limit:     int32(req.Limit),
					Offset:    int32(offset),
				})
			} else {
				rows, err = q.ListMailsByProfile(ctx, sqlcdb.ListMailsByProfileParams{
					ProfileID: profileID,
					Limit:     int32(req.Limit),
					Offset:    int32(offset),
				})
			}
			if err != nil {
				return err
			}
			outRows := make([]map[string]any, 0, len(rows))
			for _, m := range rows {
				var rews []MailReward
				_ = json.Unmarshal(m.RewardsJson, &rews)
				var expAt any
				if m.ClaimedAtSec.Valid {
					expAt = m.ClaimedAtSec.Int64 + MailClaimRetentionSecs
				}
				outRows = append(outRows, map[string]any{
					"id":           m.ID,
					"subject":      m.Subject,
					"sender":       MailSenderName,
					"created_at":   m.CreatedAtSec,
					"read":         m.ReadAtSec.Valid,
					"claimed":      m.ClaimedAtSec.Valid,
					"claimed_at":   optInt8Ptr(m.ClaimedAtSec),
					"expires_at":   expAt,
					"reward_count": len(rews),
				})
			}
			resp["rows"] = outRows
			resp["total"] = total
			resp["offset"] = offset
			resp["limit"] = req.Limit
			resp["filter"] = req.Filter

		case "delete_read":
			if inRestrictedPhase {
				return newMailError("claim_phase", "Về sảnh hoặc phòng chờ để nhận quà hoặc xóa thư.")
			}
			rows, err := q.ListClaimedReadMailsByProfile(ctx, profileID)
			if err != nil {
				return err
			}
			delIDs, err := deleteMailRowsTx(ctx, q, rows, nowSec)
			if err != nil {
				return err
			}
			kept, err := q.ListUnclaimedReadCountByProfile(ctx, profileID)
			if err != nil {
				return err
			}
			resp["deleted"] = delIDs
			resp["kept_unclaimed"] = kept

		default: // read, claim, delete
			m, mErr := q.GetMailByIDForUpdate(ctx, sqlcdb.GetMailByIDForUpdateParams{
				ID:        req.MailID,
				ProfileID: profileID,
			})
			if errors.Is(mErr, pgx.ErrNoRows) {
				if req.Action == "claim" || req.Action == "delete" {
					rec, rErr := q.GetMailSendReceiptByMailID(ctx, sqlcdb.GetMailSendReceiptByMailIDParams{
						MailID:    req.MailID,
						ProfileID: profileID,
					})
					if rErr == nil && rec.DeletedAtSec.Valid {
						resp["mail_id"] = rec.MailID
						resp["removed"] = true
						if req.Action == "claim" {
							resp["already_claimed"] = rec.ClaimedAtSec.Valid
						} else {
							resp["deleted"] = []string{}
						}
						break
					}
				}
				return newMailError("mail_missing", "Không tìm thấy thư của nhân vật này.")
			}
			if mErr != nil {
				return mErr
			}
			if req.Action == "delete" {
				if inRestrictedPhase {
					return newMailError("claim_phase", "Về sảnh hoặc phòng chờ để nhận quà hoặc xóa thư.")
				}
				delIDs, err := deleteMailRowsTx(ctx, q, []sqlcdb.Mail{m}, nowSec)
				if err != nil {
					return err
				}
				resp["mail_id"] = m.ID
				resp["deleted"] = delIDs
				resp["removed"] = true
				break
			}
			if req.Action == "claim" {
				if m.ClaimedAtSec.Valid {
					resp["already_claimed"] = true
				} else {
					if inRestrictedPhase {
						return newMailError("claim_phase", "Về sảnh hoặc phòng chờ để nhận quà hoặc xóa thư.")
					}
					frames, err := claimMailRewardsTx(ctx, q, cat, clk, &profile, m, effCat, nowSec)
					if err != nil {
						return err
					}
					nativeFrames = frames
					resp["already_claimed"] = false
				}
			}
			if err := q.MarkMailRead(ctx, sqlcdb.MarkMailReadParams{
				ID:        m.ID,
				ProfileID: profileID,
				ReadAtSec: pgInt8(nowSec),
			}); err != nil {
				return err
			}
			updated, err := q.GetMailByIDForUpdate(ctx, sqlcdb.GetMailByIDForUpdateParams{
				ID:        m.ID,
				ProfileID: profileID,
			})
			if err != nil {
				return err
			}
			resp["mail"] = mailDetailMap(updated, effCat)
			if req.Action == "claim" {
				removed, err := makeMailRoomTx(ctx, q, profileID, MailCapacity, nowSec)
				if err != nil {
					return err
				}
				if removed[m.ID] {
					delete(resp, "mail")
					resp["mail_id"] = m.ID
					resp["removed"] = true
				}
			}
		}

		cnt, err := q.CountMailsByProfile(ctx, profileID)
		if err != nil {
			return err
		}
		resp["unread"] = cnt.Unread
		resp["pending"] = cnt.Pending
		resp["total_inbox"] = cnt.Total
		return nil
	})
	if txErr != nil {
		return mailV1ErrResult(req.RequestID, req.Action, txErr)
	}

	replyFrame, err := protocol.EncodeMailV1Reply(resp)
	if err != nil {
		return mailV1ErrResult(req.RequestID, req.Action, err)
	}
	unread32 := int32(0)
	if u, ok := resp["unread"].(int64); ok {
		unread32 = int32(u)
	}
	final := append(nativeFrames, protocol.EncodeMailUnreadCount(unread32), replyFrame)
	return MailV1Result{Frames: final}
}

func claimMailRewardsTx(
	ctx context.Context,
	q *sqlcdb.Queries,
	cat *gamedata.Catalog,
	clk clock.Clock,
	profile *sqlcdb.Profile,
	m sqlcdb.Mail,
	effCat *NormalShopCatalog,
	nowSec int64,
) ([][]byte, error) {
	var rews []MailReward
	if err := json.Unmarshal(m.RewardsJson, &rews); err != nil {
		return nil, newMailError("mail_invalid", "Dữ liệu quà thư không hợp lệ.")
	}
	items, err := q.ListInventoryItemsByProfile(ctx, profile.ProfileID)
	if err != nil {
		return nil, err
	}
	garage, err := q.ListGarageTanksByProfile(ctx, profile.ProfileID)
	if err != nil {
		return nil, err
	}

	sim := cloneSimState(*profile, items, garage)
	grants := make([]BoxRewardGrant, 0, len(rews))
	for _, r := range rews {
		grants = append(grants, BoxRewardGrant{
			Kind:     r.Kind,
			ID:       r.ID,
			Quantity: r.Quantity,
		})
	}
	// All-or-nothing simulation on private copy before any DB write.
	if err := simulateGrants(&sim, grants, effCat, cat); err != nil {
		return nil, err
	}

	touchedContainers := make(map[int]bool)
	walletChanged := false
	garageChanged := false
	prevStars := CountMilitaryStars(garage)
	maxOrd := int32(-1)
	for _, g := range garage {
		if g.Ordinal > maxOrd {
			maxOrd = g.Ordinal
		}
	}

	var tankUUIDs []string
	for gIdx, g := range grants {
		desc := effCat.Rewards[rewardKey(g.Kind, g.ID)]
		switch g.Kind {
		case "currency":
			col, err := CatalogCurrencyToColumn(fmt.Sprint(g.ID))
			if err != nil {
				return nil, err
			}
			if err := ApplyCurrencyDeltaTx(
				ctx, q, profile, col, int64(g.Quantity),
				"offline_mail_claim", fmt.Sprintf("mail_claim:%s:grant_%d", m.ID, gIdx),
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
			tUUID := fmt.Sprintf("mail-tank-%s-%s", newHex8(), newHex8())
			extID := int32(0)
			if cat != nil {
				if row, err := cat.TableRow("TankUpTemplate_table.xml", map[string]string{
					"nTankId": strconv.Itoa(tid),
					"nLevel":  strconv.Itoa(int(lvl)),
				}); err == nil {
					extRaw := row["nExternal"]
					if extRaw == "" {
						extRaw = row["nExternalId"]
					}
					if v, err := strconv.Atoi(extRaw); err == nil {
						extID = int32(v)
					}
				}
			}
			gt := sqlcdb.GarageTank{
				ProfileID:  profile.ProfileID,
				Ordinal:    maxOrd,
				Uuid:       tUUID,
				TankID:     int32(tid),
				Level:      lvl,
				ExternalID: extID,
				OwnTime:    int32(nowSec),
			}
			if err := q.InsertGarageTank(ctx, sqlcdb.InsertGarageTankParams{
				ProfileID:  gt.ProfileID,
				Ordinal:    gt.Ordinal,
				Uuid:       gt.Uuid,
				TankID:     gt.TankID,
				Level:      gt.Level,
				ExternalID: gt.ExternalID,
				OwnTime:    gt.OwnTime,
			}); err != nil {
				return nil, err
			}
			garage = append(garage, gt)
			tankUUIDs = append(tankUUIDs, tUUID)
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
			for i := range items {
				it := &items[i]
				if int(it.Container) != cont {
					continue
				}
				usedSlots[int(it.SlotNo)] = true
				if remaining > 0 && int(it.TemplateID) == iid && it.LifeTime == 0 &&
					int(it.Level) == desc.Level && it.UpLevel == 0 && it.Rank == 0 && int(it.Count) < stackMax {
					add := min(remaining, stackMax-int(it.Count))
					it.Count += int32(add)
					remaining -= add
					if err := q.UpdateInventoryItemCountAndFlags(ctx, sqlcdb.UpdateInventoryItemCountAndFlagsParams{
						ProfileID: profile.ProfileID,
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
					return nil, newMailError("bag_full", "Túi không đủ ô. Dọn túi rồi nhận lại; toàn bộ quà vẫn trong thư.")
				}
				add := min(remaining, stackMax)
				usedSlots[slot] = true
				itUUID := fmt.Sprintf("mail-item-%s-%s", newHex8(), newHex8())
				newIt := sqlcdb.InventoryItem{
					ProfileID:  profile.ProfileID,
					Container:  int32(cont),
					Uuid:       itUUID,
					TemplateID: int32(iid),
					ExtFlag:    1,
					Count:      int32(add),
					Level:      int16(desc.Level),
					CreateTime: int32(clk.Now().Unix()),
					SlotNo:     int16(slot),
				}
				if err := q.InsertInventoryItem(ctx, sqlcdb.InsertInventoryItemParams{
					ProfileID:  newIt.ProfileID,
					Container:  newIt.Container,
					Uuid:       newIt.Uuid,
					TemplateID: newIt.TemplateID,
					ExtFlag:    newIt.ExtFlag,
					Count:      newIt.Count,
					Level:      newIt.Level,
					CreateTime: newIt.CreateTime,
					SlotNo:     newIt.SlotNo,
				}); err != nil {
					return nil, err
				}
				items = append(items, newIt)
				remaining -= add
			}
		}
	}

	bareRewards := make([]map[string]any, 0, len(rews))
	for _, r := range rews {
		var normID any = r.ID
		if idInt, ok := grantIDInt(r.ID); ok {
			normID = idInt
		}
		bareRewards = append(bareRewards, map[string]any{
			"id":       normID,
			"kind":     r.Kind,
			"quantity": r.Quantity,
		})
	}
	receiptRaw, _ := json.Marshal(map[string]any{
		"version":    1,
		"profile_id": profile.ProfileID,
		"rewards":    bareRewards,
		"tank_uuids": tankUUIDs,
	})
	rowsAffected, err := q.MarkMailClaimed(ctx, sqlcdb.MarkMailClaimedParams{
		ID:               m.ID,
		ProfileID:        profile.ProfileID,
		ClaimedAtSec:     pgInt8(nowSec),
		ClaimReceiptJson: receiptRaw,
	})
	if err != nil {
		return nil, err
	}
	if rowsAffected != 1 {
		return nil, newMailError("already_claimed", "Thư đã được nhận trước đó.")
	}
	_ = q.UpdateMailSendReceiptClaimed(ctx, sqlcdb.UpdateMailSendReceiptClaimedParams{
		MailID:       m.ID,
		ProfileID:    profile.ProfileID,
		ClaimedAtSec: pgInt8(nowSec),
	})

	var frames [][]byte
	if walletChanged {
		frames = append(frames, protocol.EncodeCurrencyUpdate(CurrenciesOf(*profile)))
	}
	for _, cont := range snapshotContainers {
		if !touchedContainers[cont] {
			continue
		}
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
	if garageChanged {
		if len(garage) > 0 {
			newStars := CountMilitaryStars(garage)
			if err := RecordMilitaryStarsTx(ctx, q, profile.ProfileID, newStars, nowSec*1_000_000_000); err != nil {
				return nil, err
			}
			if newStars != prevStars {
				frames = append(frames, protocol.EncodeMilitaryStarUpdate(uint32(newStars)))
			}
		}
		frames = append(frames, encodeGarageFrame(*profile, garage, cat))
	}
	if touchedContainers[6] {
		if frameUpdates, fErr := RecomputeTankSkinFramesTx(ctx, q, cat, profile.ProfileID, nil, nowSec); fErr != nil {
			return nil, fErr
		} else {
			frames = append(frames, frameUpdates...)
		}
	}
	return frames, nil
}

func mailDetailMap(m sqlcdb.Mail, effCat *NormalShopCatalog) map[string]any {
	var rec MailRecipient
	var rews []MailReward
	_ = json.Unmarshal(m.RecipientJson, &rec)
	_ = json.Unmarshal(m.RewardsJson, &rews)

	enriched := make([]map[string]any, 0, len(rews))
	for _, r := range rews {
		key := rewardKey(r.Kind, r.ID)
		category := r.Category
		name := r.Name
		if effCat != nil {
			if desc, ok := effCat.Rewards[key]; ok {
				if category == "" {
					category = desc.Category
				}
				if name == "" {
					name = desc.Name
				}
			}
		}
		if category == "" {
			if r.Kind == "currency" {
				category = "currency"
			} else if r.Kind == "tank" {
				category = "tank"
			} else {
				category = "material"
			}
		}
		if name == "" {
			if r.Kind == "currency" {
				switch fmt.Sprint(r.ID) {
				case "cash":
					name = "Xu"
				case "golden":
					name = "Bạc"
				case "gift":
					name = "Xu khóa"
				default:
					name = fmt.Sprint(r.ID)
				}
			} else if r.Kind == "tank" {
				name = fmt.Sprintf("Tank %v", r.ID)
			} else {
				name = fmt.Sprintf("Vật phẩm %v", r.ID)
			}
		}
		enriched = append(enriched, map[string]any{
			"kind":     r.Kind,
			"id":       r.ID,
			"quantity": r.Quantity,
			"category": category,
			"name":     name,
		})
	}

	var expAt any
	if m.ClaimedAtSec.Valid {
		expAt = m.ClaimedAtSec.Int64 + MailClaimRetentionSecs
	}
	return map[string]any{
		"id":           m.ID,
		"recipient":    rec,
		"subject":      m.Subject,
		"body":         m.Body,
		"sender":       MailSenderName,
		"rewards":      enriched,
		"created_at":   m.CreatedAtSec,
		"read":         m.ReadAtSec.Valid,
		"claimed":      m.ClaimedAtSec.Valid,
		"claimed_at":   optInt8Ptr(m.ClaimedAtSec),
		"expires_at":   expAt,
		"claim_policy": "all_or_nothing",
	}
}

func mailV1ErrResult(reqID, action string, err error) MailV1Result {
	code, msg := "mail_invalid", err.Error()
	var me *MailError
	var se *shopError
	if errors.As(err, &me) {
		code, msg = me.Code, me.Message
	} else if errors.As(err, &se) {
		code, msg = se.code, se.message
	}
	frame, encErr := protocol.EncodeMailV1Reply(map[string]any{
		"v":          MailV1Version,
		"request_id": reqID,
		"action":     action,
		"ok":         false,
		"error": map[string]any{
			"code":    code,
			"message": msg,
		},
	})
	if encErr != nil {
		return MailV1Result{ErrorMsg: msg}
	}
	return MailV1Result{Frames: [][]byte{frame}, ErrorMsg: msg}
}

func buildMailRewardsCatalog(cat *gamedata.Catalog) *NormalShopCatalog {
	var shopCat *NormalShopCatalog
	if cat != nil {
		shopCat, _ = LoadNormalShopCatalog(cat)
	}
	if cat == nil {
		return mailShopCatalog(shopCat)
	}

	rewards := make(map[string]RewardDescriptor)
	for id, name := range map[string]string{"cash": "Xu", "golden": "Bạc", "gift": "Xu khóa"} {
		key := "currency:" + id
		rewards[key] = RewardDescriptor{
			Key:         key,
			Kind:        "currency",
			ID:          id,
			Category:    "currency",
			Name:        name,
			MaxQuantity: 2_000_000_000,
		}
	}

	playable := make(map[int]tanks.PlayableTankSpec, len(tanks.PlayableTanks))
	for _, spec := range tanks.PlayableTanks {
		playable[spec.ID] = spec
	}

	tankLvl1 := make(map[int]bool)
	materialIDs := map[int]bool{
		2600002: true, 2600003: true, 2600006: true, 2600007: true,
		8000002: true, 8000024: true, 4000001: true,
		2003170: true,
	}
	if tbl, ok := cat.Table("TankUpTemplate_table.xml"); ok {
		for _, r := range tbl.Rows() {
			tid := atoiDef(r["nTankId"])
			if _, isPlayable := playable[tid]; !isPlayable {
				continue
			}
			if atoiDef(r["nLevel"]) == 1 {
				tankLvl1[tid] = true
			}
			for slot := 1; slot <= 5; slot++ {
				iid := atoiDef(r[fmt.Sprintf("nItemId%d", slot)])
				amt := atoiDef(r[fmt.Sprintf("iItemCount%d", slot)])
				if iid > 0 && amt > 0 {
					materialIDs[iid] = true
				}
			}
		}
	}
	if tbl, ok := cat.Table("TankStrengthenTemplate_table.xml"); ok {
		for _, r := range tbl.Rows() {
			tid := atoiDef(r["nTankId"])
			if _, isPlayable := playable[tid]; !isPlayable {
				continue
			}
			for slot := 1; slot <= 5; slot++ {
				iid := atoiDef(r[fmt.Sprintf("nItemId%d", slot)])
				amt := atoiDef(r[fmt.Sprintf("iItemCount%d", slot)])
				if iid > 0 && amt > 0 {
					materialIDs[iid] = true
				}
			}
		}
	}
	if tbl, ok := cat.Table("ConsumeLevelTemplate_table.xml"); ok {
		for _, r := range tbl.Rows() {
			tp := atoiDef(r["nType"])
			if (tp == 1 || tp == 2) && atoiDef(r["iItemCount"]) > 0 {
				if iid := atoiDef(r["nItemId"]); iid > 0 {
					materialIDs[iid] = true
				}
			}
		}
	}

	tankNames := make(map[int]string)
	if tbl, ok := cat.Table("TankTemplate_table.xml"); ok {
		for _, r := range tbl.Rows() {
			tid := atoiDef(r["nId"])
			if name := strings.TrimSpace(r["szName"]); tid > 0 && name != "" {
				tankNames[tid] = name
			}
		}
	}

	for _, spec := range tanks.PlayableTanks {
		if !tankLvl1[spec.ID] {
			continue
		}
		key := "tank:" + strconv.Itoa(spec.ID)
		name := tankNames[spec.ID]
		if shopCat != nil {
			if desc, ok := shopCat.Rewards[key]; ok && desc.Name != "" {
				name = desc.Name
			}
		}
		if name == "" {
			name = spec.ClassName
		}
		rewards[key] = RewardDescriptor{
			Key:         key,
			Kind:        "tank",
			ID:          spec.ID,
			Category:    "tank",
			Name:        name,
			MaxQuantity: 1,
			Unique:      true,
			Level:       1,
		}
	}

	pets := make(map[int]bool)
	if tbl, ok := cat.Table("BoosterTemplate_table.xml"); ok {
		for _, r := range tbl.Rows() {
			if pid := atoiDef(r["nId"]); pid > 0 {
				pets[pid] = true
			}
		}
	}
	cosmetics, _ := cosmeticCatalogMap(cat)

	addItem := func(id, kind, cont, stackMax, reuseA, reuseB, reuseD int, rawName string) {
		if stackMax < 1 || stackMax > math.MaxInt32 {
			return
		}
		var category string
		var unique bool
		var level int
		switch {
		case kind == 56 && cont == 10 && id%10000 >= 100 && reuseD >= 1 && reuseD <= 5:
			category = "crystal"
		case (cont == 2 || cont == 3) && (materialIDs[id] || ((kind == 37 || kind == 39) && reuseA > 0)):
			category = "material"
		case kind == 36 && cont == 5 && stackMax == 1 && pets[reuseA]:
			category = "helper"
			level = 1
		case (kind == 28 || kind == 30) && (cont == 4 || cont == 7):
			if entry, ok := cosmetics[id]; ok && entry.Container == cont {
				if cont == 4 {
					category = "avatar"
				} else {
					category = "background"
				}
				unique = true
			}
		case kind == 55 && cont == 9 && supportedHalos[uint32(id)]:
			category = "halo"
			unique = true
		case kind == 29 && cont == 6:
			if id == 2907415 && reuseA == 10000074 {
				reuseB = 3007415
			}
			if _, isPlayable := playable[reuseA]; isPlayable && skinEffectSupported(cat, id, reuseA, reuseB) {
				category = "skin"
				unique = true
			}
		}
		if category == "" {
			return
		}
		key := "item:" + strconv.Itoa(id)
		name := strings.TrimSpace(rawName)
		if shopCat != nil {
			if desc, ok := shopCat.Rewards[key]; ok && desc.Name != "" {
				name = desc.Name
			}
		}
		if name == "" {
			name = "Vật phẩm " + strconv.Itoa(id)
		}
		if len([]rune(name)) > 160 {
			name = string([]rune(name)[:160])
		}
		maxQty := 1_000_000
		if unique {
			maxQty = 1
		} else if category == "helper" {
			maxQty = 135
		}
		rewards[key] = RewardDescriptor{
			Key:         key,
			Kind:        "item",
			ID:          id,
			Category:    category,
			Name:        name,
			MaxQuantity: maxQty,
			Unique:      unique,
			Level:       level,
			Container:   cont,
			StackMax:    stackMax,
		}
	}

	if tbl, ok := cat.Table("ItemTemplate_table.xml"); ok {
		for _, r := range tbl.Rows() {
			id := atoiDef(r["nItemId"])
			if id <= 0 || atoiDef(r["nAutoUse"]) != 0 {
				continue
			}
			addItem(
				id,
				atoiDef(r["nType"]),
				atoiDef(r["nContType"]),
				atoiDef(r["iStackMax"]),
				atoiDef(r["iReuseA"]),
				atoiDef(r["iReuseB"]),
				atoiDef(r["iReuseD"]),
				r["szName"],
			)
		}
	}
	for id, spec := range m35SkinItemSpecs {
		addItem(id, 29, 6, 1, spec.tankID, spec.external, 0, "Trang phục "+spec.name)
	}
	return &NormalShopCatalog{Rewards: rewards}
}

func mailShopCatalog(base *NormalShopCatalog) *NormalShopCatalog {
	rewards := make(map[string]RewardDescriptor)
	if base != nil {
		for k, v := range base.Rewards {
			rewards[k] = v
		}
	}
	for id, name := range map[string]string{"cash": "Xu", "golden": "Bạc", "gift": "Xu khóa"} {
		key := "currency:" + id
		if _, ok := rewards[key]; !ok {
			rewards[key] = RewardDescriptor{
				Key:         key,
				Kind:        "currency",
				ID:          id,
				Category:    "currency",
				Name:        name,
				MaxQuantity: 2_000_000_000,
			}
		}
	}
	return &NormalShopCatalog{Rewards: rewards}
}

// SweepExpiredMails removes fully claimed mails older than 12 hours across all profiles.
func SweepExpiredMails(ctx context.Context, pool *pgxpool.Pool, clk clock.Clock) ([]int64, error) {
	if pool == nil {
		return nil, errors.New("pool is nil")
	}
	if clk == nil {
		clk = clock.NewReal()
	}
	nowSec := clk.Now().Unix()
	cutoff := nowSec - MailClaimRetentionSecs

	var affectedProfiles []int64
	err := pgstore.WithTx(ctx, pool, func(ctx context.Context, q *sqlcdb.Queries) error {
		expired, err := q.ListClaimedExpiredMails(ctx, pgInt8(cutoff))
		if err != nil {
			return err
		}
		if len(expired) == 0 {
			return nil
		}
		seen := make(map[int64]bool)
		for _, m := range expired {
			if !seen[m.ProfileID] {
				seen[m.ProfileID] = true
				affectedProfiles = append(affectedProfiles, m.ProfileID)
			}
		}
		_, err = deleteMailRowsTx(ctx, q, expired, nowSec)
		return err
	})
	if err != nil {
		return nil, err
	}
	return affectedProfiles, nil
}

// EncodeMailChangedFrames builds S1230 unread count and optional S60001 changed reply matching Python offline_mail.changed_packets.
func EncodeMailChangedFrames(unread, pending int32, includeExtension bool) [][]byte {
	frames := [][]byte{protocol.EncodeMailUnreadCount(unread)}
	if includeExtension {
		reply, err := protocol.EncodeMailV1Reply(map[string]any{
			"v":          MailV1Version,
			"request_id": "",
			"action":     "changed",
			"ok":         true,
			"unread":     unread,
			"pending":    pending,
		})
		if err == nil {
			frames = append(frames, reply)
		}
	}
	return frames
}
