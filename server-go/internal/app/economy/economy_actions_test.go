package economy_test

import (
	"context"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/bangbang/server-go/internal/app/economy"
	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/protocol"
	"github.com/bangbang/server-go/internal/store/postgres/pgtest"
	"github.com/bangbang/server-go/internal/store/postgres/sqlcdb"
)

func encodeEconV1Frame(t *testing.T, v any) []byte {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	out := make([]byte, 2+len(raw))
	binary.LittleEndian.PutUint16(out[:2], uint16(len(raw)))
	copy(out[2:], raw)
	return out
}

func decodeS60005(t *testing.T, frames [][]byte) map[string]any {
	t.Helper()
	for _, fr := range frames {
		if len(fr) < protocol.HeaderSize {
			continue
		}
		mid := binary.LittleEndian.Uint16(fr[2:4])
		if mid == economy.MsgSEconomyV1Reply {
			body := fr[protocol.HeaderSize:]
			if len(body) < 2 {
				t.Fatalf("truncated S60005 body")
			}
			var out map[string]any
			if err := json.Unmarshal(body[2:], &out); err != nil {
				t.Fatalf("unmarshal S60005: %v", err)
			}
			return out
		}
	}
	t.Fatalf("missing S60005 frame in %d frames", len(frames))
	return nil
}

func TestEconomyV1GoldenPacketsAndLifecycleParity(t *testing.T) {
	t.Parallel()
	pool, _ := pgtest.OpenTestDB(t)
	cat := loadCatalogForEconomy(t)
	ctx := context.Background()
	now := time.Date(2026, 11, 24, 5, 0, 0, 0, time.UTC)
	clk := clock.NewFake(now)
	q := sqlcdb.New(pool)

	p := seedProfileForEconomy(t, ctx, pool, "econ_v1_hero", 100, 200, 0)
	sess := economy.NewShopSession()

	// Seed:
	// - cont 3 slot 0: 5x 4050041 (material)
	// - cont 3 slot 4: 2x 3700002 (chip, 100 EXP each)
	// - cont 5 slot 0: 1x 4100000 (helper, level 1, exp 0)
	// - cont 5 slot 1: 1x 4100100 (helper, level 1, exp 0, equipped as active)
	if err := q.InsertInventoryItem(ctx, sqlcdb.InsertInventoryItemParams{
		ProfileID: p.ProfileID, Container: 3, Uuid: "mat-uuid-1", TemplateID: 4050041, Count: 5, SlotNo: 0,
	}); err != nil {
		t.Fatal(err)
	}
	if err := q.InsertInventoryItem(ctx, sqlcdb.InsertInventoryItemParams{
		ProfileID: p.ProfileID, Container: 3, Uuid: "chip-uuid-1", TemplateID: 3700002, Count: 2, SlotNo: 4,
	}); err != nil {
		t.Fatal(err)
	}
	if err := q.InsertInventoryItem(ctx, sqlcdb.InsertInventoryItemParams{
		ProfileID: p.ProfileID, Container: 5, Uuid: "pet-1", TemplateID: 4100000, Count: 1, Level: 1, Exp: 0, SlotNo: 0,
	}); err != nil {
		t.Fatal(err)
	}
	if err := q.InsertInventoryItem(ctx, sqlcdb.InsertInventoryItemParams{
		ProfileID: p.ProfileID, Container: 5, Uuid: "pet-active", TemplateID: 4100100, Count: 1, Level: 1, Exp: 0, SlotNo: 1,
	}); err != nil {
		t.Fatal(err)
	}
	if err := q.UpsertBoosterProfile(ctx, sqlcdb.UpsertBoosterProfileParams{
		ProfileID: p.ProfileID, StarterReceived: true, ActiveUuid: "pet-active",
	}); err != nil {
		t.Fatal(err)
	}

	// 1. Reject duplicate JSON keys and float-encoded integers (matching Python json.loads + type(x) is int).
	dupRaw := []byte(`{"v":1,"v":1,"request_id":"r1","operation_id":"op1","action":"status"}`)
	dupFrame := make([]byte, 2+len(dupRaw))
	binary.LittleEndian.PutUint16(dupFrame[:2], uint16(len(dupRaw)))
	copy(dupFrame[2:], dupRaw)
	dupRes := economy.HandleEconomyV1(ctx, pool, cat, clk, sess, p.ProfileID, false, dupFrame)
	if rep := decodeS60005(t, dupRes.Frames); rep["ok"] != false {
		t.Fatalf("expected duplicate JSON key to be rejected, got %+v", rep)
	}

	floatRaw := []byte(`{"v":1.0,"request_id":"r2","operation_id":"op2","action":"status"}`)
	floatFrame := make([]byte, 2+len(floatRaw))
	binary.LittleEndian.PutUint16(floatFrame[:2], uint16(len(floatRaw)))
	copy(floatFrame[2:], floatRaw)
	floatRes := economy.HandleEconomyV1(ctx, pool, cat, clk, sess, p.ProfileID, false, floatFrame)
	if rep := decodeS60005(t, floatRes.Frames); rep["ok"] != false {
		t.Fatalf("expected float version 1.0 to be rejected, got %+v", rep)
	}

	// 2. Status returns S1100(2,3,5) + S1039(1,0,...) + S1056 + S60005(not_committed).
	stRes := economy.HandleEconomyV1(ctx, pool, cat, clk, sess, p.ProfileID, false, encodeEconV1Frame(t, map[string]any{
		"v": 1, "request_id": "st1", "operation_id": "op-sell-1", "action": "status",
	}))
	if rep := decodeS60005(t, stRes.Frames); rep["ok"] != true || rep["status"] != "not_committed" {
		t.Fatalf("unexpected status reply: %+v", rep)
	}

	// 3. Sell 5x mat-uuid-1 -> 5 gold, deletes item -> S1103 + S1039(1,0,105,200,0,0,0,0) matching Python struct.pack.
	sellIntent := map[string]any{
		"kind": "sell",
		"items": []map[string]any{{
			"container": 3, "uuid": "mat-uuid-1", "template_id": 4050041, "count": 5, "slot_no": 0, "quantity": 5,
		}},
	}
	prevSell := economy.HandleEconomyV1(ctx, pool, cat, clk, sess, p.ProfileID, false, encodeEconV1Frame(t, map[string]any{
		"v": 1, "request_id": "p1", "operation_id": "op-sell-1", "action": "preview", "intent": sellIntent,
	}))
	prevSellRep := decodeS60005(t, prevSell.Frames)
	if prevSellRep["ok"] != true || prevSellRep["status"] != "preview" {
		t.Fatalf("sell preview failed: %+v", prevSellRep)
	}
	appSell := economy.HandleEconomyV1(ctx, pool, cat, clk, sess, p.ProfileID, false, encodeEconV1Frame(t, map[string]any{
		"v": 1, "request_id": "a1", "operation_id": "op-sell-1", "action": "apply", "intent": sellIntent, "proof": prevSellRep["proof"],
	}))
	appSellRep := decodeS60005(t, appSell.Frames)
	if !appSell.Mutated || appSellRep["ok"] != true || appSellRep["status"] != "committed" || appSellRep["duplicate"] != false {
		t.Fatalf("sell apply failed: %+v", appSellRep)
	}

	// Verify exact S1039 payload hex from Python struct.pack('<HH6i', 1, 0, 105, 200, 0, 0, 0, 0).
	const wantS1039Hex = "0100000069000000c800000000000000000000000000000000000000"
	var gotS1039Hex string
	var saw1103 bool
	for _, fr := range appSell.Frames {
		mid := binary.LittleEndian.Uint16(fr[2:4])
		if mid == protocol.MsgSCurrencyUpdate {
			gotS1039Hex = hex.EncodeToString(fr[protocol.HeaderSize:])
		}
		if mid == protocol.MsgSInventoryDelete {
			saw1103 = true
		}
	}
	if !saw1103 {
		t.Fatal("expected S1103 delete frame after selling full stack")
	}
	if gotS1039Hex != wantS1039Hex {
		t.Fatalf("S1039 payload hex mismatch: got %s, want %s", gotS1039Hex, wantS1039Hex)
	}

	// Idempotent duplicate replay & operation_conflict check.
	dupApply := economy.HandleEconomyV1(ctx, pool, cat, clk, sess, p.ProfileID, false, encodeEconV1Frame(t, map[string]any{
		"v": 1, "request_id": "a1b", "operation_id": "op-sell-1", "action": "apply", "intent": sellIntent, "proof": prevSellRep["proof"],
	}))
	dupApplyRep := decodeS60005(t, dupApply.Frames)
	if dupApply.Mutated || dupApplyRep["ok"] != true || dupApplyRep["duplicate"] != true {
		t.Fatalf("expected duplicate=true on replay, got %+v", dupApplyRep)
	}

	// 4. Dismantle equipped helper must fail with helper_equipped and not_committed=true.
	disIntent := map[string]any{
		"kind": "dismantle",
		"items": []map[string]any{{
			"container": 5, "uuid": "pet-active", "template_id": 4100100, "count": 1, "slot_no": 1, "quantity": 1,
		}},
	}
	disRes := economy.HandleEconomyV1(ctx, pool, cat, clk, sess, p.ProfileID, false, encodeEconV1Frame(t, map[string]any{
		"v": 1, "request_id": "d1", "operation_id": "op-dis-eq", "action": "preview", "intent": disIntent,
	}))
	disRep := decodeS60005(t, disRes.Frames)
	errMap := disRep["error"].(map[string]any)
	if disRep["ok"] != false || errMap["code"] != "helper_equipped" || errMap["not_committed"] != true {
		t.Fatalf("expected helper_equipped with not_committed=true, got %+v", disRep)
	}

	// 5. Feed pet-1 (lvl 1 -> lvl 2 requires 200 EXP = 2x 3700002 chips) and check S1103 + S1106 exact Python bytes.
	feedIntent := map[string]any{
		"kind": "feed",
		"helper": map[string]any{
			"container": 5, "uuid": "pet-1", "template_id": 4100000, "count": 1, "slot_no": 0,
		},
		"chips": []map[string]any{{
			"container": 3, "uuid": "chip-uuid-1", "template_id": 3700002, "count": 2, "slot_no": 4,
		}},
		"level": 1,
		"exp":   0,
	}
	prevFeed := economy.HandleEconomyV1(ctx, pool, cat, clk, sess, p.ProfileID, false, encodeEconV1Frame(t, map[string]any{
		"v": 1, "request_id": "f1", "operation_id": "op-feed-1", "action": "preview", "intent": feedIntent,
	}))
	prevFeedRep := decodeS60005(t, prevFeed.Frames)
	if prevFeedRep["ok"] != true {
		t.Fatalf("feed preview failed: %+v", prevFeedRep)
	}
	appFeed := economy.HandleEconomyV1(ctx, pool, cat, clk, sess, p.ProfileID, false, encodeEconV1Frame(t, map[string]any{
		"v": 1, "request_id": "f2", "operation_id": "op-feed-1", "action": "apply", "intent": feedIntent, "proof": prevFeedRep["proof"],
	}))
	appFeedRep := decodeS60005(t, appFeed.Frames)
	if !appFeed.Mutated || appFeedRep["ok"] != true || appFeed.BoosterScore == nil {
		t.Fatalf("feed apply failed: %+v", appFeedRep)
	}

	// Exact hex from Python:
	// s1106 = struct.pack('<IBI', 31, 1, 0) + pstr('pet-1') + struct.pack('<ii', 1, 2)
	// s1103 = struct.pack('<IH', 3, 1) + struct.pack('<h', 4) + struct.pack('<H', 1) + pstr('chip-uuid-1')
	const wantS1106Hex = "1f000000010000000005007065742d310100000002000000"
	const wantS1103Hex = "030000000100040001000b00636869702d757569642d31"
	var gotS1106Hex, gotS1103Hex string
	for _, fr := range appFeed.Frames {
		mid := binary.LittleEndian.Uint16(fr[2:4])
		if mid == protocol.MsgSBoosterResult {
			gotS1106Hex = hex.EncodeToString(fr[protocol.HeaderSize:])
		}
		if mid == protocol.MsgSInventoryDelete {
			gotS1103Hex = hex.EncodeToString(fr[protocol.HeaderSize:])
		}
	}
	if gotS1106Hex != wantS1106Hex {
		t.Fatalf("S1106 hex mismatch: got %s, want %s", gotS1106Hex, wantS1106Hex)
	}
	if gotS1103Hex != wantS1103Hex {
		t.Fatalf("S1103 hex mismatch: got %s, want %s", gotS1103Hex, wantS1103Hex)
	}

	// 6. Dismantle pet-1 (now level 2, unequipped) -> +10 gold (105 -> 115).
	disPet1 := map[string]any{
		"kind": "dismantle",
		"items": []map[string]any{{
			"container": 5, "uuid": "pet-1", "template_id": 4100000, "count": 1, "slot_no": 0, "quantity": 1,
		}},
	}
	prevDis := economy.HandleEconomyV1(ctx, pool, cat, clk, sess, p.ProfileID, false, encodeEconV1Frame(t, map[string]any{
		"v": 1, "request_id": "d2", "operation_id": "op-dis-1", "action": "preview", "intent": disPet1,
	}))
	prevDisRep := decodeS60005(t, prevDis.Frames)
	appDis := economy.HandleEconomyV1(ctx, pool, cat, clk, sess, p.ProfileID, false, encodeEconV1Frame(t, map[string]any{
		"v": 1, "request_id": "d3", "operation_id": "op-dis-1", "action": "apply", "intent": disPet1, "proof": prevDisRep["proof"],
	}))
	if !appDis.Mutated {
		t.Fatalf("dismantle failed: %+v", decodeS60005(t, appDis.Frames))
	}
	pAfter, err := q.GetProfileByID(ctx, p.ProfileID)
	if err != nil {
		t.Fatal(err)
	}
	if pAfter.Gold != 115 {
		t.Fatalf("expected gold 115 after sell(+5) + dismantle(+10), got %d", pAfter.Gold)
	}
}

func TestEconomyV1ConcurrentSellRaceAndNoDoubleGold(t *testing.T) {
	t.Parallel()
	pool, _ := pgtest.OpenTestDB(t)
	cat := loadCatalogForEconomy(t)
	ctx := context.Background()
	clk := clock.NewFake(time.Date(2026, 11, 24, 5, 0, 0, 0, time.UTC))
	q := sqlcdb.New(pool)

	p := seedProfileForEconomy(t, ctx, pool, "econ_v1_race", 50, 0, 0)
	sess := economy.NewShopSession()
	if err := q.InsertInventoryItem(ctx, sqlcdb.InsertInventoryItemParams{
		ProfileID: p.ProfileID, Container: 3, Uuid: "race-mat", TemplateID: 4050041, Count: 3, SlotNo: 0,
	}); err != nil {
		t.Fatal(err)
	}

	intent := map[string]any{
		"kind": "sell",
		"items": []map[string]any{{
			"container": 3, "uuid": "race-mat", "template_id": 4050041, "count": 3, "slot_no": 0, "quantity": 3,
		}},
	}
	p1 := decodeS60005(t, economy.HandleEconomyV1(ctx, pool, cat, clk, sess, p.ProfileID, false, encodeEconV1Frame(t, map[string]any{
		"v": 1, "request_id": "r1", "operation_id": "race-op-1", "action": "preview", "intent": intent,
	})).Frames)
	p2 := decodeS60005(t, economy.HandleEconomyV1(ctx, pool, cat, clk, sess, p.ProfileID, false, encodeEconV1Frame(t, map[string]any{
		"v": 1, "request_id": "r2", "operation_id": "race-op-2", "action": "preview", "intent": intent,
	})).Frames)

	var wg sync.WaitGroup
	var wins int
	var mu sync.Mutex
	for idx, tc := range []struct {
		opID  string
		proof any
	}{
		{"race-op-1", p1["proof"]},
		{"race-op-2", p2["proof"]},
	} {
		wg.Add(1)
		go func(i int, op string, prf any) {
			defer wg.Done()
			res := economy.HandleEconomyV1(ctx, pool, cat, clk, sess, p.ProfileID, false, encodeEconV1Frame(t, map[string]any{
				"v": 1, "request_id": fmtReq(i), "operation_id": op, "action": "apply", "intent": intent, "proof": prf,
			}))
			if res.Mutated {
				mu.Lock()
				wins++
				mu.Unlock()
			}
		}(idx, tc.opID, tc.proof)
	}
	wg.Wait()

	if wins != 1 {
		t.Fatalf("expected exactly 1 sell winner under concurrency, got %d", wins)
	}
	pAfter, _ := q.GetProfileByID(ctx, p.ProfileID)
	if pAfter.Gold != 53 {
		t.Fatalf("expected gold 53 (no double credit), got %d", pAfter.Gold)
	}
}

func fmtReq(i int) string {
	return "app-" + string(rune('0'+i))
}
