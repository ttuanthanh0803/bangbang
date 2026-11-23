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

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/bangbang/server-go/internal/clock"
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
	Code    string `json:"code"`
	Message string `json:"message"`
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

func normalizeMailRewards(rewards []MailReward, shopCat *NormalShopCatalog) ([]MailReward, error) {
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
		if r.Kind == "currency" {
			idStr, ok := r.ID.(string)
			if !ok || (idStr != "cash" && idStr != "golden" && idStr != "gift") {
				return nil, newMailError("rewards_invalid", "Mã hoặc loại quà không hợp lệ.")
			}
			key = "currency:" + idStr
			normID = idStr
		} else {
			idInt, ok := grantIDInt(r.ID)
			if !ok || idInt < 1 {
				return nil, newMailError("rewards_invalid", "Mã hoặc loại quà không hợp lệ.")
			}
			key = r.Kind + ":" + strconv.Itoa(idInt)
			normID = idInt
		}
		if seen[key] {
			return nil, newMailError("reward_duplicate", "Mỗi món quà chỉ xuất hiện một dòng.")
		}
		seen[key] = true
		if r.Kind == "currency" {
			if r.Quantity > 2_000_000_000 {
				return nil, newMailError("quantity_invalid", "Số lượng quà vượt giới hạn an toàn.")
			}
		} else if shopCat != nil && len(shopCat.Rewards) > 0 {
			desc, ok := shopCat.Rewards[key]
			if !ok {
				return nil, newMailError("reward_unsupported", "Quà chưa được runtime hỗ trợ; không mở nội dung còn khóa.")
			}
			if desc.MaxQuantity > 0 && r.Quantity > desc.MaxQuantity {
				return nil, newMailError("quantity_invalid", "Số lượng quà vượt giới hạn an toàn.")
			}
		}
		out = append(out, MailReward{Kind: r.Kind, ID: normID, Quantity: r.Quantity})
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Kind+":"+fmt.Sprint(out[i].ID) < out[j].Kind+":"+fmt.Sprint(out[j].ID)
	})
	return out, nil
}

func validateMailText(field, val string, maxChars, maxBytes int, required bool) (string, error) {
	trimmed := strings.TrimSpace(val)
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
	canonical := map[string]any{
		"recipient": map[string]any{"id": req.Recipient.ID, "name": req.Recipient.Name},
		"subject":   req.Subject,
		"body":      req.Body,
		"rewards":   req.Rewards,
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
	if req.Recipient.ID < 1 || req.Recipient.Name == "" || len(req.Recipient.Name) > 128 {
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
	var shopCat *NormalShopCatalog
	if cat != nil {
		shopCat, _ = LoadNormalShopCatalog(cat)
	}
	req.Rewards, err = normalizeMailRewards(req.Rewards, shopCat)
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
			return newMailError("recipient_deleted", "Tài khoản đã bị khóa; khôi phục tài khoản trước khi gửi thư mới.")
		}
		if profile.Name != req.Recipient.Name {
			return newMailError("recipient_changed", "Tên nhân vật đã đổi; chọn lại đúng ID và xem trước lần nữa.")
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
			return newMailError("mailbox_full", "Hòm thư đã đủ 30 thư. Nhận quà và dọn thư trước khi gửi thêm.")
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
	var env map[string]json.RawMessage
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, newMailError("request_invalid", "JSON thư không hợp lệ.")
	}
	var req mailV1Request
	if err := json.Unmarshal(raw, &req); err != nil {
		return nil, newMailError("request_invalid", "JSON thư không hợp lệ.")
	}
	if req.V != MailV1Version || !reMailIdent.MatchString(req.RequestID) {
		return nil, newMailError("request_invalid", "Phiên bản hoặc mã yêu cầu thư không hợp lệ.")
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
		if _, hasLim := env["limit"]; !hasLim {
			req.Limit = MailDefaultPageSize
		}
		if _, hasFilt := env["filter"]; !hasFilt {
			req.Filter = "all"
		}
		if req.Offset < 0 || req.Limit < 1 || req.Limit > 50 {
			return nil, newMailError("request_invalid", "Phân trang thư không hợp lệ.")
		}
		if req.Filter != "all" && req.Filter != "unread" {
			return nil, newMailError("request_invalid", "Bộ lọc hòm thư không hợp lệ.")
		}
	case "read", "claim", "delete":
		if len(env) != 4 || !reMailID.MatchString(req.MailID) {
			return nil, newMailError("request_invalid", "Mã thư không hợp lệ.")
		}
	case "delete_read":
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

	var shopCat *NormalShopCatalog
	if cat != nil {
		shopCat, _ = LoadNormalShopCatalog(cat)
	}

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
					frames, err := claimMailRewardsTx(ctx, q, cat, clk, &profile, m, shopCat, nowSec)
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
			resp["mail"] = mailDetailMap(updated)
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
	shopCat *NormalShopCatalog,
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
	effCat := mailShopCatalog(shopCat)
	grants := make([]BoxRewardGrant, 0, len(rews))
	for _, r := range rews {
		grants = append(grants, BoxRewardGrant(r))
	}
	// All-or-nothing simulation on private copy before any DB write.
	if err := simulateGrants(&sim, grants, effCat); err != nil {
		return nil, err
	}

	touchedContainers := make(map[int]bool)
	walletChanged := false
	garageChanged := false
	maxOrd := int32(-1)
	for _, g := range garage {
		if g.Ordinal > maxOrd {
			maxOrd = g.Ordinal
		}
	}

	var tankUUIDs []string
	for gIdx, g := range grants {
		desc := shopCat.Rewards[rewardKey(g.Kind, g.ID)]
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
					if v, err := strconv.Atoi(row["nExternalId"]); err == nil {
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
				if remaining > 0 && int(it.TemplateID) == iid && int(it.Count) < stackMax {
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

	receiptRaw, _ := json.Marshal(map[string]any{
		"version":    1,
		"profile_id": profile.ProfileID,
		"rewards":    rews,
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
		frames = append(frames, encodeGarageFrame(*profile, garage, cat))
	}
	return frames, nil
}

func mailDetailMap(m sqlcdb.Mail) map[string]any {
	var rec MailRecipient
	var rews []MailReward
	_ = json.Unmarshal(m.RecipientJson, &rec)
	_ = json.Unmarshal(m.RewardsJson, &rews)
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
		"rewards":      rews,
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
