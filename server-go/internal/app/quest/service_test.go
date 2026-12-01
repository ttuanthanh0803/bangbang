package quest_test

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/bangbang/server-go/internal/app/quest"
	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/gamedata"
	"github.com/bangbang/server-go/internal/protocol"
	"github.com/bangbang/server-go/internal/store/postgres/pgtest"
	"github.com/bangbang/server-go/internal/store/postgres/sqlcdb"
)

func wrapQuestPayload(t *testing.T, v any) []byte {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}
	w := protocol.NewWriter(len(raw) + 2)
	w.WritePString(string(raw))
	return w.Bytes()
}

func decodeOneFrame(t *testing.T, raw []byte) protocol.Frame {
	t.Helper()
	var dec protocol.StreamDecoder
	frames, err := dec.Feed(raw)
	if err != nil || len(frames) != 1 {
		t.Fatalf("decode frame: err=%v len=%d", err, len(frames))
	}
	return frames[0]
}

func decodeQuestReply(t *testing.T, frames [][]byte) map[string]any {
	t.Helper()
	for _, fr := range frames {
		dec := decodeOneFrame(t, fr)
		if dec.MsgID == protocol.MsgSQuestV1Reply {
			r := protocol.NewReader(dec.Payload)
			s, err := r.ReadPString()
			if err != nil {
				t.Fatalf("read reply string: %v", err)
			}
			var out map[string]any
			if err := json.Unmarshal([]byte(s), &out); err != nil {
				t.Fatalf("unmarshal reply: %v", err)
			}
			return out
		}
	}
	t.Fatal("missing MsgSQuestV1Reply frame")
	return nil
}

func hasMsgID(t *testing.T, frames [][]byte, id uint16) bool {
	t.Helper()
	for _, fr := range frames {
		if decodeOneFrame(t, fr).MsgID == id {
			return true
		}
	}
	return false
}

func TestQuestLifecycleAndDailyChest(t *testing.T) {
	ctx := context.Background()
	pool, _ := pgtest.OpenTestDB(t)
	dataDir := filepath.Join("..", "..", "..", "..", "data")
	cat, err := gamedata.Load(dataDir)
	if err != nil {
		t.Fatalf("load gamedata: %v", err)
	}
	clk := clock.NewFake(time.Date(2026, 11, 26, 10, 0, 0, 0, time.UTC))

	q := sqlcdb.New(pool)
	if _, err := q.CreateUser(ctx, sqlcdb.CreateUserParams{
		Username:     "quest_tester",
		PasswordHash: "hash",
	}); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	pid, err := q.NextProfileID(ctx)
	if err != nil {
		t.Fatalf("NextProfileID: %v", err)
	}
	prof, err := q.CreateProfile(ctx, sqlcdb.CreateProfileParams{
		ProfileID:        pid,
		Username:         "quest_tester",
		CharUuid:         "char-quest-1",
		Name:             "QuestTester",
		Level:            1,
		Sex:              1,
		Avatar:           2801001,
		InventorySlots:   48,
		SelectedTankUuid: "tank-1",
		TankID:           10000001,
		TankLevel:        1,
		Gold:             100,
		Silver:           1000,
		Voucher:          0,
	})
	if err != nil {
		t.Fatalf("CreateProfile: %v", err)
	}

	// 1. Initial list
	res := quest.HandleQuestV1(ctx, pool, cat, clk, prof.ProfileID, wrapQuestPayload(t, map[string]any{
		"v": 1, "request_id": "q1", "action": "list",
	}), false)
	reply := decodeQuestReply(t, res.Frames)
	if reply["ok"] != true {
		t.Fatalf("list failed: %v", reply)
	}

	// 2. Record shop buy (1004, target=1, fizz=10) & PvP win (1010, target=1, fizz=20)
	if err := quest.RecordEvent(ctx, pool, cat, clk, prof.ProfileID, quest.Event{Kind: quest.CheckShopBuy, Delta: 1}); err != nil {
		t.Fatalf("record shop buy: %v", err)
	}
	if err := quest.RecordEvent(ctx, pool, cat, clk, prof.ProfileID, quest.Event{Kind: quest.CheckPvPWin, Delta: 1}); err != nil {
		t.Fatalf("record pvp win: %v", err)
	}

	// 3. Claim 1004 and 1010
	c1 := quest.HandleQuestV1(ctx, pool, cat, clk, prof.ProfileID, wrapQuestPayload(t, map[string]any{
		"v": 1, "request_id": "c1", "action": "claim", "quest_id": 1004,
	}), false)
	r1 := decodeQuestReply(t, c1.Frames)
	if r1["ok"] != true || int(r1["daily_fizz"].(float64)) != 10 {
		t.Fatalf("expected daily_fizz=10, got %v", r1)
	}
	if !hasMsgID(t, c1.Frames, protocol.MsgSNotifyCompleteQuest) || !hasMsgID(t, c1.Frames, protocol.MsgSNotifyQuestList) {
		t.Fatalf("expected 1253 and 1250 after Quest V1 claim, got %d frames", len(c1.Frames))
	}

	// Duplicate claim must fail
	dup := quest.HandleQuestV1(ctx, pool, cat, clk, prof.ProfileID, wrapQuestPayload(t, map[string]any{
		"v": 1, "request_id": "dup", "action": "claim", "quest_id": 1004,
	}), false)
	rDup := decodeQuestReply(t, dup.Frames)
	if rDup["ok"] != false {
		t.Fatalf("expected duplicate claim to fail, got %v", rDup)
	}

	c2 := quest.HandleQuestV1(ctx, pool, cat, clk, prof.ProfileID, wrapQuestPayload(t, map[string]any{
		"v": 1, "request_id": "c2", "action": "claim", "quest_id": 1010,
	}), false)
	r2 := decodeQuestReply(t, c2.Frames)
	if r2["ok"] != true || int(r2["daily_fizz"].(float64)) != 30 {
		t.Fatalf("expected daily_fizz=30, got %v", r2)
	}

	// 4. Claim daily chest milestone 20 (1500 silver + 20 voucher)
	ch := quest.HandleQuestV1(ctx, pool, cat, clk, prof.ProfileID, wrapQuestPayload(t, map[string]any{
		"v": 1, "request_id": "ch1", "action": "claim_chest", "milestone": 20,
	}), false)
	rCh := decodeQuestReply(t, ch.Frames)
	if rCh["ok"] != true {
		t.Fatalf("claim chest 20 failed: %v", rCh)
	}
	if !hasMsgID(t, ch.Frames, protocol.MsgSCurrencyUpdate) {
		t.Fatalf("expected MsgSCurrencyUpdate after chest claim")
	}

	updatedProf, err := q.GetProfileByID(ctx, prof.ProfileID)
	if err != nil {
		t.Fatalf("reload profile: %v", err)
	}
	if updatedProf.Silver != 2500 || updatedProf.Voucher != 20 {
		t.Fatalf("unexpected balances after chest claim: silver=%d voucher=%d", updatedProf.Silver, updatedProf.Voucher)
	}

	// 5. Native Flash protocol: BuildNativeQuestListFrame (1250) & ClaimNativeQuest (280 -> 1253 + 1250)
	if err := quest.RecordEvent(ctx, pool, cat, clk, prof.ProfileID, quest.Event{Kind: quest.CheckStaminaBuy, Delta: 1}); err != nil {
		t.Fatalf("record stamina buy: %v", err)
	}
	list1250, err := quest.BuildNativeQuestListFrame(ctx, pool, cat, clk, prof.ProfileID)
	if err != nil || len(list1250) == 0 {
		t.Fatalf("BuildNativeQuestListFrame failed: err=%v len=%d", err, len(list1250))
	}
	if dec := decodeOneFrame(t, list1250); dec.MsgID != protocol.MsgSNotifyQuestList {
		t.Fatalf("expected MsgSNotifyQuestList (1250), got %d", dec.MsgID)
	}

	nativeClaim := quest.ClaimNativeQuest(ctx, pool, cat, clk, prof.ProfileID, 1003, false)
	if !hasMsgID(t, nativeClaim, protocol.MsgSNotifyCompleteQuest) || !hasMsgID(t, nativeClaim, protocol.MsgSNotifyQuestList) {
		t.Fatalf("expected 1253 and 1250 after ClaimNativeQuest, got %d frames", len(nativeClaim))
	}
}

func TestHardPvEMapClearQuestCompletesFromHardMapsJSON(t *testing.T) {
	ctx := context.Background()
	pool, _ := pgtest.OpenTestDB(t)
	dataDir := filepath.Join("..", "..", "..", "..", "data")
	cat, err := gamedata.Load(dataDir)
	if err != nil {
		t.Fatalf("load gamedata: %v", err)
	}
	clk := clock.NewFake(time.Date(2026, 11, 26, 10, 0, 0, 0, time.UTC))

	q := sqlcdb.New(pool)
	if _, err := q.CreateUser(ctx, sqlcdb.CreateUserParams{
		Username:     "quest_hard_pve_tester",
		PasswordHash: "hash",
	}); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	pid, err := q.NextProfileID(ctx)
	if err != nil {
		t.Fatalf("NextProfileID: %v", err)
	}
	prof, err := q.CreateProfile(ctx, sqlcdb.CreateProfileParams{
		ProfileID:        pid,
		Username:         "quest_hard_pve_tester",
		CharUuid:         "char-quest-hard-1",
		Name:             "QuestHardTester",
		Level:            10,
		Sex:              1,
		Avatar:           2801001,
		InventorySlots:   48,
		SelectedTankUuid: "tank-1",
		Gold:             0,
		Silver:           0,
	})
	if err != nil {
		t.Fatalf("CreateProfile: %v", err)
	}

	// Mark pre-quest 8201 (normal map 211) as claimed, and record hard-mode clear for map 211 (hard ID 5211).
	// Notice maps_json has NO clear for normal map 211 so we also verify hard_maps_json does not pollute normal map 211.
	if _, err := pool.Exec(ctx, `
		INSERT INTO quest_progress (profile_id, quest_id, period_key, progress, completed_at_sec, claimed_at_sec)
		VALUES ($1, 8201, '', 1, 1000, 1000)
	`, prof.ProfileID); err != nil {
		t.Fatalf("insert pre-quest 8201: %v", err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO pve_progress (profile_id, clears, best_grade, maps_json, hard_maps_json, last_run)
		VALUES ($1, 1, 7, '{}'::jsonb, '{"211":{"clears":1,"best_grade":7}}'::jsonb, 'run-1')
	`, prof.ProfileID); err != nil {
		t.Fatalf("insert pve_progress: %v", err)
	}

	res := quest.HandleQuestV1(ctx, pool, cat, clk, prof.ProfileID, wrapQuestPayload(t, map[string]any{
		"v": 1, "request_id": "hard1", "action": "list",
	}), false)
	reply := decodeQuestReply(t, res.Frames)
	if reply["ok"] != true {
		t.Fatalf("quest list failed: %v", reply)
	}
	quests, _ := reply["quests"].([]any)
	var found8211 bool
	for _, raw := range quests {
		qm, _ := raw.(map[string]any)
		if int(qm["id"].(float64)) == 8211 {
			found8211 = true
			if qm["status"] != "claimable" || int(qm["progress"].(float64)) != 1 {
				t.Fatalf("quest 8211 = %v, want status=claimable progress=1", qm)
			}
		}
	}
	if !found8211 {
		t.Fatalf("quest 8211 not found in quest list")
	}

	// If pre-quest 8201 was NOT claimed and maps_json is empty, clearing hard 211 must not mark normal 211 as cleared.
	if _, err := pool.Exec(ctx, `DELETE FROM quest_progress WHERE profile_id = $1 AND quest_id = 8201`, prof.ProfileID); err != nil {
		t.Fatalf("delete 8201: %v", err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO quest_progress (profile_id, quest_id, period_key, progress, completed_at_sec, claimed_at_sec)
		VALUES ($1, 8104, '', 1, 1000, 1000)
	`, prof.ProfileID); err != nil {
		t.Fatalf("insert 8104: %v", err)
	}
	res2 := quest.HandleQuestV1(ctx, pool, cat, clk, prof.ProfileID, wrapQuestPayload(t, map[string]any{
		"v": 1, "request_id": "hard2", "action": "list",
	}), false)
	reply2 := decodeQuestReply(t, res2.Frames)
	quests2, _ := reply2["quests"].([]any)
	for _, raw := range quests2 {
		qm, _ := raw.(map[string]any)
		if int(qm["id"].(float64)) == 8201 {
			if qm["status"] != "active" || int(qm["progress"].(float64)) != 0 {
				t.Fatalf("quest 8201 (normal 211) = %v, want status=active progress=0", qm)
			}
		}
	}
}

func TestBuildCatalogIncludesCheckType46PvEMapsOnly(t *testing.T) {
	dataDir := filepath.Join("..", "..", "..", "..", "data")
	cat, err := gamedata.Load(dataDir)
	if err != nil {
		t.Fatalf("load gamedata: %v", err)
	}
	qCat := quest.BuildCatalog(cat)

	want := map[int]int{
		8501: 301,
		8502: 302,
		8503: 303,
	}
	for qid, wantMap := range want {
		tpl, ok := qCat.ByID[qid]
		if !ok {
			t.Fatalf("expected quest %d in catalog", qid)
		}
		if tpl.CheckKind != quest.CheckPvEMapClear || tpl.CheckParam != wantMap {
			t.Fatalf("quest %d = (%s, %d), want (%s, %d)", qid, tpl.CheckKind, tpl.CheckParam, quest.CheckPvEMapClear, wantMap)
		}
	}
	if _, ok := qCat.ByID[3702]; ok {
		t.Fatalf("did not expect unsupported special dungeon quest 3702 in catalog")
	}
}
