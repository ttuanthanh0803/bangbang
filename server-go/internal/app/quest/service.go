package quest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/bangbang/server-go/internal/app/economy"
	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/domain/modes"
	"github.com/bangbang/server-go/internal/gamedata"
	"github.com/bangbang/server-go/internal/protocol"
	pgstore "github.com/bangbang/server-go/internal/store/postgres"
	"github.com/bangbang/server-go/internal/store/postgres/sqlcdb"
)

const (
	// QuestV1Version is the wire version for C60010 / S60011.
	QuestV1Version = 1
	maxQuestBytes  = 4096
)

var requestIDRe = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
var vnZone = time.FixedZone("Asia/Ho_Chi_Minh", 7*3600)

// Event represents a player action that can advance active quests.
type Event struct {
	Kind  CheckKind
	Param int
	Delta int
}

// QuestV1Result holds the response and any native sync frames from HandleQuestV1.
type QuestV1Result struct {
	Frames [][]byte
}

type questError struct {
	code    string
	message string
}

func (e *questError) Error() string { return e.message }

func newQuestError(code, msg string) *questError {
	return &questError{code: code, message: msg}
}

type questRequest struct {
	V         int    `json:"v"`
	RequestID string `json:"request_id"`
	Action    string `json:"action"`
	QuestID   int    `json:"quest_id"`
	Milestone int    `json:"milestone"`
}

// PeriodKey returns the YYYY-MM-DD daily reset key in Vietnam time (UTC+7).
func PeriodKey(clk clock.Clock) string {
	if clk == nil {
		clk = clock.NewReal()
	}
	return clk.Now().In(vnZone).Format("2006-01-02")
}

func decodeQuestV1Request(payload []byte) (*questRequest, error) {
	r := protocol.NewReader(payload)
	rawStr, err := r.ReadPString()
	if err != nil || r.Remaining() != 0 || len(rawStr) == 0 || len(rawStr) > maxQuestBytes {
		return nil, newQuestError("request_invalid", "Gói nhiệm vụ không hợp lệ.")
	}
	var env map[string]any
	if err := json.Unmarshal([]byte(rawStr), &env); err != nil {
		return nil, newQuestError("request_invalid", "JSON nhiệm vụ không hợp lệ.")
	}
	var req questRequest
	if err := json.Unmarshal([]byte(rawStr), &req); err != nil {
		return nil, newQuestError("request_invalid", "Gói nhiệm vụ không hợp lệ.")
	}
	if req.V != QuestV1Version || !requestIDRe.MatchString(req.RequestID) {
		return nil, newQuestError("request_invalid", "Phiên bản hoặc mã yêu cầu nhiệm vụ không hợp lệ.")
	}
	switch req.Action {
	case "list":
		if len(env) != 3 {
			return nil, newQuestError("request_invalid", "Gói danh sách nhiệm vụ chứa trường thừa.")
		}
	case "claim":
		if len(env) != 4 || req.QuestID <= 0 {
			return nil, newQuestError("request_invalid", "Mã nhiệm vụ không hợp lệ.")
		}
	case "claim_chest":
		if len(env) != 4 || !isValidMilestone(req.Milestone) {
			return nil, newQuestError("request_invalid", "Mốc rương năng động không hợp lệ.")
		}
	default:
		return nil, newQuestError("request_invalid", "Thao tác nhiệm vụ không được hỗ trợ.")
	}
	return &req, nil
}

func isValidMilestone(m int) bool {
	return m == 20 || m == 40 || m == 60 || m == 80 || m == 100
}

func questErrResult(reqID, action string, err error) QuestV1Result {
	code, msg := "internal_error", "Không thể xử lý yêu cầu nhiệm vụ."
	var qe *questError
	if errors.As(err, &qe) {
		code, msg = qe.code, qe.message
	}
	frame, encErr := protocol.EncodeQuestV1Frame(protocol.MsgSQuestV1Reply, map[string]any{
		"v":          QuestV1Version,
		"request_id": reqID,
		"action":     action,
		"ok":         false,
		"error": map[string]any{
			"code":    code,
			"message": msg,
		},
	})
	if encErr != nil {
		return QuestV1Result{}
	}
	return QuestV1Result{Frames: [][]byte{frame}}
}

type progressRow struct {
	progress    int
	completedAt *int64
	claimedAt   *int64
}

type liveStats struct {
	charLevel         int
	maxTankLevel      int
	maxBoosterLevel   int
	maxBoosterStrenth int
	clearedMaps       map[int]bool
}

func loadLiveStatsTx(ctx context.Context, tx pgx.Tx, profileID int64) (liveStats, error) {
	stats := liveStats{clearedMaps: make(map[int]bool)}
	var lvl int16
	if err := tx.QueryRow(ctx, `SELECT level FROM profiles WHERE profile_id = $1`, profileID).Scan(&lvl); err != nil {
		return stats, err
	}
	stats.charLevel = int(lvl)

	var maxTank int16
	if err := tx.QueryRow(ctx, `SELECT COALESCE(MAX(level), 0) FROM garage_tanks WHERE profile_id = $1`, profileID).Scan(&maxTank); err != nil {
		return stats, err
	}
	stats.maxTankLevel = int(maxTank)

	var maxBLvl, maxBStr int16
	if err := tx.QueryRow(ctx, `SELECT COALESCE(MAX(level), 0), COALESCE(MAX(up_level), 0) FROM inventory_items WHERE profile_id = $1 AND container = 5`, profileID).Scan(&maxBLvl, &maxBStr); err != nil {
		return stats, err
	}
	stats.maxBoosterLevel = int(maxBLvl)
	stats.maxBoosterStrenth = int(maxBStr)

	var clears int32
	var mapsRaw, hardRaw []byte
	err := tx.QueryRow(ctx, `SELECT clears, maps_json, hard_maps_json FROM pve_progress WHERE profile_id = $1`, profileID).Scan(&clears, &mapsRaw, &hardRaw)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return stats, err
	}
	if err == nil {
		if clears > 0 {
			stats.clearedMaps[201] = true
		}
		parseClearedJSON(mapsRaw, stats.clearedMaps)
		parseHardClearedJSON(hardRaw, stats.clearedMaps)
	}
	return stats, nil
}

func parseClearedJSON(raw []byte, dst map[int]bool) {
	if len(raw) == 0 {
		return
	}
	var m map[string]struct {
		Clears int `json:"clears"`
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		return
	}
	for k, v := range m {
		if v.Clears > 0 {
			if id, err := strconv.Atoi(k); err == nil && id > 0 {
				dst[id] = true
			}
		}
	}
}

func parseHardClearedJSON(raw []byte, dst map[int]bool) {
	if len(raw) == 0 {
		return
	}
	var m map[string]struct {
		Clears int `json:"clears"`
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		return
	}
	for k, v := range m {
		if v.Clears <= 0 {
			continue
		}
		id, err := strconv.Atoi(k)
		if err != nil || id <= 0 {
			continue
		}
		if hardID, ok := modes.NormalToHardMap[id]; ok {
			dst[hardID] = true
		} else if _, isHard := modes.HardToNormalMap[id]; isHard {
			dst[id] = true
		}
	}
}

func evalLiveProgress(tpl Template, stats liveStats) int {
	switch tpl.CheckKind {
	case CheckCharLevel:
		return stats.charLevel
	case CheckTankLevel:
		return stats.maxTankLevel
	case CheckBoosterLevel:
		return stats.maxBoosterLevel
	case CheckBoosterStrengthen:
		return stats.maxBoosterStrenth
	case CheckPvEMapClear:
		if stats.clearedMaps[tpl.CheckParam] {
			return 1
		}
		return 0
	default:
		return 0
	}
}

func loadProgressMapTx(ctx context.Context, tx pgx.Tx, profileID int64, periodKey string) (map[int]progressRow, error) {
	rows, err := tx.Query(ctx, `
		SELECT quest_id, progress, completed_at_sec, claimed_at_sec
		FROM quest_progress
		WHERE profile_id = $1 AND period_key IN ('', $2)
	`, profileID, periodKey)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make(map[int]progressRow)
	for rows.Next() {
		var qid int
		var prog int
		var comp, claim *int64
		if err := rows.Scan(&qid, &prog, &comp, &claim); err != nil {
			return nil, err
		}
		out[qid] = progressRow{progress: prog, completedAt: comp, claimedAt: claim}
	}
	return out, rows.Err()
}

func loadClaimedChestsTx(ctx context.Context, tx pgx.Tx, profileID int64, periodKey string) (map[int]int64, error) {
	rows, err := tx.Query(ctx, `
		SELECT milestone, claimed_at_sec
		FROM quest_daily_chests
		WHERE profile_id = $1 AND period_key = $2
	`, profileID, periodKey)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make(map[int]int64)
	for rows.Next() {
		var ms int
		var ts int64
		if err := rows.Scan(&ms, &ts); err != nil {
			return nil, err
		}
		out[ms] = ts
	}
	return out, rows.Err()
}

type questView struct {
	Template
	Progress int    `json:"progress"`
	Status   string `json:"status"`
}

func buildSnapshotTx(ctx context.Context, tx pgx.Tx, qCat *Catalog, profileID int64, periodKey string) (map[string]any, error) {
	stats, err := loadLiveStatsTx(ctx, tx, profileID)
	if err != nil {
		return nil, err
	}
	progMap, err := loadProgressMapTx(ctx, tx, profileID, periodKey)
	if err != nil {
		return nil, err
	}
	chestsClaimed, err := loadClaimedChestsTx(ctx, tx, profileID, periodKey)
	if err != nil {
		return nil, err
	}

	dailyFizz := 0
	claimableCount := 0
	views := make([]questView, 0, 64)
	lockedShown := 0
	claimedShown := 0

	for _, tpl := range qCat.List {
		pr := progMap[tpl.ID]
		progress := max(pr.progress, evalLiveProgress(tpl, stats))
		if progress > tpl.Target {
			progress = tpl.Target
		}

		unlocked := true
		if tpl.PreQuestID != 0 {
			pre := progMap[tpl.PreQuestID]
			if pre.claimedAt == nil {
				unlocked = false
			}
		}
		if tpl.LevelMin > 0 && stats.charLevel < tpl.LevelMin {
			unlocked = false
		}

		status := "active"
		if pr.claimedAt != nil {
			status = "claimed"
			if tpl.Category == CategoryDaily {
				dailyFizz += tpl.RewardFizz
			}
		} else if !unlocked {
			status = "locked"
		} else if progress >= tpl.Target {
			status = "claimable"
			claimableCount++
		}

		if tpl.Category != CategoryDaily {
			if status == "locked" {
				if lockedShown >= 12 {
					continue
				}
				lockedShown++
			} else if status == "claimed" {
				if claimedShown >= 12 {
					continue
				}
				claimedShown++
			}
		}

		views = append(views, questView{
			Template: tpl,
			Progress: progress,
			Status:   status,
		})
	}

	chestViews := make([]map[string]any, 0, len(DailyChestMilestones))
	for _, spec := range DailyChestMilestones {
		_, claimed := chestsClaimed[spec.Milestone]
		if !claimed && dailyFizz >= spec.Milestone {
			claimableCount++
		}
		chestViews = append(chestViews, map[string]any{
			"milestone": spec.Milestone,
			"silver":    spec.Silver,
			"voucher":   spec.Voucher,
			"claimed":   claimed,
			"claimable": !claimed && dailyFizz >= spec.Milestone,
		})
	}

	return map[string]any{
		"period_key":      periodKey,
		"daily_fizz":      dailyFizz,
		"daily_chests":    chestViews,
		"claimable_count": claimableCount,
		"quests":          views,
	}, nil
}

// HandleQuestV1 executes C60010 quest actions atomically on Postgres.
func HandleQuestV1(
	ctx context.Context,
	pool *pgxpool.Pool,
	gd *gamedata.Catalog,
	clk clock.Clock,
	profileID int64,
	payload []byte,
	inBattle bool,
) QuestV1Result {
	req, err := decodeQuestV1Request(payload)
	if err != nil {
		return questErrResult("", "", err)
	}
	if clk == nil {
		clk = clock.NewReal()
	}
	if pool == nil || gd == nil {
		return questErrResult(req.RequestID, req.Action, newQuestError("unavailable", "Dịch vụ nhiệm vụ chưa sẵn sàng."))
	}
	if inBattle && req.Action != "list" {
		return questErrResult(req.RequestID, req.Action, newQuestError("in_battle", "Không thể nhận thưởng nhiệm vụ khi đang trong trận."))
	}

	qCat := BuildCatalog(gd)
	periodKey := PeriodKey(clk)
	nowSec := clk.Now().Unix()

	var nativeFrames [][]byte
	var snap map[string]any

	txErr := pgstore.WithTx(ctx, pool, func(txCtx context.Context, q *sqlcdb.Queries) error {
		// Re-use pool via pgx.Tx from sqlcdb or open direct tx: pgstore.WithTx doesn't expose raw pgx.Tx,
		// so we lock profile via sqlcdb and query via pool? No, we need the SAME tx for atomicity!
		return nil
	})
	_ = txErr

	tx, err := pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return questErrResult(req.RequestID, req.Action, err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	q := sqlcdb.New(tx)
	profile, err := q.GetProfileForUpdate(ctx, profileID)
	if err != nil {
		return questErrResult(req.RequestID, req.Action, err)
	}

	switch req.Action {
	case "list":
		snap, err = buildSnapshotTx(ctx, tx, qCat, profileID, periodKey)
		if err != nil {
			return questErrResult(req.RequestID, req.Action, err)
		}
		nativeFrames = append(nativeFrames,
			protocol.EncodeNotifyCompleteQuest(uint32(req.QuestID)),
			protocol.EncodeNotifyQuestList(protocol.QuestListInit, nativeQuestsFromSnapshot(snap, uint32(max(0, nowSec)))),
		)

	case "claim":
		frames, err := claimQuestTx(ctx, tx, q, gd, clk, qCat, &profile, req.QuestID, periodKey, nowSec)
		if err != nil {
			return questErrResult(req.RequestID, req.Action, err)
		}
		nativeFrames = append(nativeFrames, frames...)

		snap, err = buildSnapshotTx(ctx, tx, qCat, profileID, periodKey)
		if err != nil {
			return questErrResult(req.RequestID, req.Action, err)
		}
		nativeFrames = append(nativeFrames,
			protocol.EncodeNotifyCompleteQuest(uint32(req.QuestID)),
			protocol.EncodeNotifyQuestList(protocol.QuestListInit, nativeQuestsFromSnapshot(snap, uint32(max(0, nowSec)))),
		)

	case "claim_chest":
		var spec *DailyChestSpec
		for i := range DailyChestMilestones {
			if DailyChestMilestones[i].Milestone == req.Milestone {
				spec = &DailyChestMilestones[i]
				break
			}
		}
		if spec == nil {
			return questErrResult(req.RequestID, req.Action, newQuestError("chest_not_found", "Mốc rương năng động không tồn tại."))
		}
		snapBefore, err := buildSnapshotTx(ctx, tx, qCat, profileID, periodKey)
		if err != nil {
			return questErrResult(req.RequestID, req.Action, err)
		}
		fizz, _ := snapBefore["daily_fizz"].(int)
		if fizz < spec.Milestone {
			return questErrResult(req.RequestID, req.Action, newQuestError("fizz_not_enough", "Điểm năng động chưa đạt mốc."))
		}
		tag, err := tx.Exec(ctx, `
			INSERT INTO quest_daily_chests (profile_id, period_key, milestone, claimed_at_sec)
			VALUES ($1, $2, $3, $4)
			ON CONFLICT (profile_id, period_key, milestone) DO NOTHING
		`, profileID, periodKey, spec.Milestone, nowSec)
		if err != nil {
			return questErrResult(req.RequestID, req.Action, err)
		}
		if tag.RowsAffected() == 0 {
			return questErrResult(req.RequestID, req.Action, newQuestError("already_claimed", "Rương mốc này đã được nhận."))
		}

		var grants []economy.BoxRewardGrant
		if spec.Silver > 0 {
			grants = append(grants, economy.BoxRewardGrant{Kind: "currency", ID: "golden", Quantity: int(spec.Silver)})
		}
		if spec.Voucher > 0 {
			grants = append(grants, economy.BoxRewardGrant{Kind: "currency", ID: "gift", Quantity: int(spec.Voucher)})
		}
		refPrefix := fmt.Sprintf("quest_chest:%d:%s:%d", profileID, periodKey, spec.Milestone)
		frames, err := economy.GrantQuestRewardsTx(ctx, q, gd, clk, &profile, grants, "quest_daily_chest", refPrefix)
		if err != nil {
			return questErrResult(req.RequestID, req.Action, newQuestError("reward_failed", err.Error()))
		}
		nativeFrames = append(nativeFrames, frames...)

		snap, err = buildSnapshotTx(ctx, tx, qCat, profileID, periodKey)
		if err != nil {
			return questErrResult(req.RequestID, req.Action, err)
		}
		nativeFrames = append(nativeFrames,
			protocol.EncodeNotifyCompleteQuest(uint32(req.QuestID)),
			protocol.EncodeNotifyQuestList(protocol.QuestListInit, nativeQuestsFromSnapshot(snap, uint32(max(0, nowSec)))),
		)
	}

	if err := tx.Commit(ctx); err != nil {
		return questErrResult(req.RequestID, req.Action, err)
	}

	resp := map[string]any{
		"v":           QuestV1Version,
		"request_id":  req.RequestID,
		"action":      req.Action,
		"ok":          true,
		"server_time": nowSec,
	}
	for k, v := range snap {
		resp[k] = v
	}
	replyFrame, err := protocol.EncodeQuestV1Frame(protocol.MsgSQuestV1Reply, resp)
	if err != nil {
		return questErrResult(req.RequestID, req.Action, err)
	}
	return QuestV1Result{Frames: append(nativeFrames, replyFrame)}
}

// RecordEvent advances progress for all unlocked, unclaimed quests matching ev.
func RecordEvent(ctx context.Context, pool *pgxpool.Pool, gd *gamedata.Catalog, clk clock.Clock, profileID int64, ev Event) error {
	if pool == nil || gd == nil || profileID <= 0 {
		return nil
	}
	delta := ev.Delta
	if delta <= 0 {
		delta = 1
	}
	if clk == nil {
		clk = clock.NewReal()
	}
	qCat := BuildCatalog(gd)
	periodKey := PeriodKey(clk)
	nowSec := clk.Now().Unix()

	tx, err := pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	progMap, err := loadProgressMapTx(ctx, tx, profileID, periodKey)
	if err != nil {
		return err
	}

	for _, tpl := range qCat.List {
		if tpl.CheckKind != ev.Kind {
			continue
		}
		if tpl.CheckParam != 0 && tpl.CheckParam != ev.Param {
			continue
		}
		pr := progMap[tpl.ID]
		if pr.claimedAt != nil || pr.progress >= tpl.Target {
			continue
		}
		if tpl.PreQuestID != 0 && progMap[tpl.PreQuestID].claimedAt == nil {
			continue
		}
		pKey := ""
		if tpl.Category == CategoryDaily {
			pKey = periodKey
		}
		next := min(tpl.Target, pr.progress+delta)
		var compAt any
		if next >= tpl.Target {
			compAt = nowSec
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO quest_progress (profile_id, quest_id, period_key, progress, completed_at_sec)
			VALUES ($1, $2, $3, $4, $5)
			ON CONFLICT (profile_id, quest_id, period_key) DO UPDATE
			SET progress = LEAST($6, quest_progress.progress + $7),
			    completed_at_sec = COALESCE(quest_progress.completed_at_sec, CASE WHEN LEAST($6, quest_progress.progress + $7) >= $6 THEN $8::bigint ELSE NULL END)
		`, profileID, tpl.ID, pKey, next, compAt, tpl.Target, delta, nowSec); err != nil {
			return err
		}
	}

	return tx.Commit(ctx)
}

// NotifyQuestChangedFrame returns a S60011 changed notification frame with the current claimable count.
func NotifyQuestChangedFrame(ctx context.Context, pool *pgxpool.Pool, gd *gamedata.Catalog, clk clock.Clock, profileID int64) ([]byte, error) {
	if pool == nil || gd == nil || profileID <= 0 {
		return nil, nil
	}
	if clk == nil {
		clk = clock.NewReal()
	}
	qCat := BuildCatalog(gd)
	periodKey := PeriodKey(clk)
	tx, err := pool.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	snap, err := buildSnapshotTx(ctx, tx, qCat, profileID, periodKey)
	if err != nil {
		return nil, err
	}
	resp := map[string]any{
		"v":               QuestV1Version,
		"request_id":      "",
		"action":          "changed",
		"ok":              true,
		"server_time":     clk.Now().Unix(),
		"period_key":      snap["period_key"],
		"daily_fizz":      snap["daily_fizz"],
		"claimable_count": snap["claimable_count"],
	}
	return protocol.EncodeQuestV1Frame(protocol.MsgSQuestV1Reply, resp)
}

func claimQuestTx(
	ctx context.Context,
	tx pgx.Tx,
	q *sqlcdb.Queries,
	gd *gamedata.Catalog,
	clk clock.Clock,
	qCat *Catalog,
	profile *sqlcdb.Profile,
	questID int,
	periodKey string,
	nowSec int64,
) ([][]byte, error) {
	tpl, ok := qCat.ByID[questID]
	if !ok {
		return nil, newQuestError("quest_not_found", "Nhiệm vụ không tồn tại.")
	}
	stats, err := loadLiveStatsTx(ctx, tx, profile.ProfileID)
	if err != nil {
		return nil, err
	}
	progMap, err := loadProgressMapTx(ctx, tx, profile.ProfileID, periodKey)
	if err != nil {
		return nil, err
	}
	pr := progMap[tpl.ID]
	if pr.claimedAt != nil {
		return nil, newQuestError("already_claimed", "Nhiệm vụ này đã được nhận thưởng.")
	}
	if tpl.PreQuestID != 0 && progMap[tpl.PreQuestID].claimedAt == nil {
		return nil, newQuestError("quest_locked", "Cần hoàn thành nhiệm vụ trước đó.")
	}
	if tpl.LevelMin > 0 && stats.charLevel < tpl.LevelMin {
		return nil, newQuestError("level_too_low", "Cấp độ nhân vật chưa đủ.")
	}
	progress := max(pr.progress, evalLiveProgress(tpl, stats))
	if progress < tpl.Target {
		return nil, newQuestError("not_completed", "Nhiệm vụ chưa hoàn thành.")
	}

	pKey := ""
	if tpl.Category == CategoryDaily {
		pKey = periodKey
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO quest_progress (profile_id, quest_id, period_key, progress, completed_at_sec, claimed_at_sec)
		VALUES ($1, $2, $3, $4, $5, $5)
		ON CONFLICT (profile_id, quest_id, period_key) DO UPDATE
		SET progress = GREATEST(quest_progress.progress, EXCLUDED.progress),
		    completed_at_sec = COALESCE(quest_progress.completed_at_sec, EXCLUDED.completed_at_sec),
		    claimed_at_sec = EXCLUDED.claimed_at_sec
	`, profile.ProfileID, tpl.ID, pKey, tpl.Target, nowSec); err != nil {
		return nil, err
	}

	var grants []economy.BoxRewardGrant
	if tpl.RewardSilver > 0 {
		grants = append(grants, economy.BoxRewardGrant{Kind: "currency", ID: "golden", Quantity: int(tpl.RewardSilver)})
	}
	for _, it := range tpl.Items {
		grants = append(grants, economy.BoxRewardGrant{Kind: "item", ID: it.ItemID, Quantity: it.Count})
	}
	refPrefix := fmt.Sprintf("quest_claim:%d:%s:%d", profile.ProfileID, pKey, tpl.ID)
	frames, err := economy.GrantQuestRewardsTx(ctx, q, gd, clk, profile, grants, "quest_claim", refPrefix)
	if err != nil {
		return nil, newQuestError("reward_failed", err.Error())
	}

	if tpl.RewardExp > 0 {
		oldLevel := int(profile.Level)
		newLevel, newExp := applyProfileExp(gd, oldLevel, int(profile.Exp), tpl.RewardExp)
		if _, err := q.UpdateProfileLevelAndExp(ctx, sqlcdb.UpdateProfileLevelAndExpParams{
			ProfileID: profile.ProfileID,
			Level:     int16(newLevel),
			Exp:       int32(newExp),
		}); err != nil {
			return nil, err
		}
		frames = append(frames, protocol.EncodeNotifyCharExp(uint32(newExp), int32(tpl.RewardExp), 1))
		if newLevel > oldLevel {
			frames = append(frames, protocol.EncodeNotifyAddLevel(uint32(profile.ProfileID), uint32(newLevel), 1))
		}
	}
	return frames, nil
}

func nativeQuestsFromSnapshot(snap map[string]any, nowSec uint32) []protocol.NativeQuestInfo {
	views, _ := snap["quests"].([]questView)
	out := make([]protocol.NativeQuestInfo, 0, len(views))
	for _, v := range views {
		var st uint32
		switch v.Status {
		case "active":
			st = protocol.QuestStateGoing
		case "claimable":
			st = protocol.QuestStateComplete
		default:
			continue
		}
		out = append(out, protocol.NativeQuestInfo{
			ID:         uint32(v.ID),
			State:      st,
			CheckCount: uint32(v.Progress),
			AcceptTime: nowSec,
			ChangeTime: nowSec,
		})
	}
	return out
}

// BuildNativeQuestListFrame builds MsgSNotifyQuestList (1250, QLT_INIT) for the Flash client.
func BuildNativeQuestListFrame(ctx context.Context, pool *pgxpool.Pool, gd *gamedata.Catalog, clk clock.Clock, profileID int64) ([]byte, error) {
	if pool == nil || gd == nil || profileID <= 0 {
		return nil, nil
	}
	if clk == nil {
		clk = clock.NewReal()
	}
	qCat := BuildCatalog(gd)
	periodKey := PeriodKey(clk)
	tx, err := pool.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	snap, err := buildSnapshotTx(ctx, tx, qCat, profileID, periodKey)
	if err != nil {
		return nil, err
	}
	nowSec := uint32(max(0, clk.Now().Unix()))
	return protocol.EncodeNotifyQuestList(protocol.QuestListInit, nativeQuestsFromSnapshot(snap, nowSec)), nil
}

// ClaimNativeQuest handles Flash MsgCCompleteQuest (280) and returns native sync + quest frames.
func ClaimNativeQuest(ctx context.Context, pool *pgxpool.Pool, gd *gamedata.Catalog, clk clock.Clock, profileID int64, questID int, inBattle bool) [][]byte {
	fail := func(msg string) [][]byte {
		return [][]byte{
			protocol.EncodeNotifyCompleteQuestFail(uint32(questID)),
			protocol.EncodeTip(uint32(protocol.MsgCCompleteQuest), msg),
		}
	}
	if pool == nil || gd == nil {
		return fail("Dịch vụ nhiệm vụ chưa sẵn sàng.")
	}
	if inBattle {
		return fail("Không thể nhận thưởng nhiệm vụ khi đang trong trận.")
	}
	if clk == nil {
		clk = clock.NewReal()
	}
	qCat := BuildCatalog(gd)
	periodKey := PeriodKey(clk)
	nowSec := clk.Now().Unix()

	tx, err := pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return fail("Không thể xử lý yêu cầu nhiệm vụ.")
	}
	defer func() { _ = tx.Rollback(ctx) }()

	q := sqlcdb.New(tx)
	profile, err := q.GetProfileForUpdate(ctx, profileID)
	if err != nil {
		return fail("Không tìm thấy nhân vật.")
	}
	frames, err := claimQuestTx(ctx, tx, q, gd, clk, qCat, &profile, questID, periodKey, nowSec)
	if err != nil {
		return fail(err.Error())
	}
	snap, err := buildSnapshotTx(ctx, tx, qCat, profileID, periodKey)
	if err != nil {
		return fail("Không thể cập nhật danh sách nhiệm vụ.")
	}
	if err := tx.Commit(ctx); err != nil {
		return fail("Không thể lưu thưởng nhiệm vụ.")
	}
	frames = append(frames,
		protocol.EncodeNotifyCompleteQuest(uint32(questID)),
		protocol.EncodeNotifyQuestList(protocol.QuestListInit, nativeQuestsFromSnapshot(snap, uint32(max(0, nowSec)))),
	)
	return frames
}

func applyProfileExp(cat *gamedata.Catalog, curLevel, curExp, addExp int) (int, int) {
	if curLevel < 1 {
		curLevel = 1
	}
	if addExp <= 0 {
		return curLevel, curExp
	}
	exp := curExp + addExp
	if cat == nil {
		return curLevel, exp
	}
	for {
		row, err := cat.TableRow("CharLevelTemplate_table.xml", map[string]string{"nLevel": strconv.Itoa(curLevel)})
		if err != nil {
			break
		}
		need, err := strconv.Atoi(strings.TrimSpace(row["iNeedExp"]))
		if err != nil || need <= 0 || exp < need {
			break
		}
		exp -= need
		curLevel++
	}
	return curLevel, exp
}
