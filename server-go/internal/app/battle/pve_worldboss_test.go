package battle_test

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/bangbang/server-go/internal/app/battle"
	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/domain/modes"
	"github.com/bangbang/server-go/internal/gamedata"
	"github.com/bangbang/server-go/internal/protocol"
	"github.com/bangbang/server-go/internal/store/postgres/pgtest"
	"github.com/bangbang/server-go/internal/store/postgres/sqlcdb"
)

func TestPvEADR0004CrashRefundAndAtomicSettlement(t *testing.T) {
	t.Parallel()
	pool, _ := pgtest.OpenTestDB(t)
	ctx := context.Background()
	q := sqlcdb.New(pool)

	prof := seedTestProfile(t, ctx, q, "pve_adr0004_player")
	if _, err := q.EnsurePvEStamina(ctx, sqlcdb.EnsurePvEStaminaParams{
		ProfileID: prof.ProfileID,
		Thew:      100,
		Tickets:   3,
	}); err != nil {
		t.Fatalf("EnsurePvEStamina: %v", err)
	}

	clk := clock.NewFake(time.UnixMilli(1_700_000_000_000))
	mgr1 := battle.NewManager(battle.ManagerConfig{
		Pool:  pool,
		Clock: clk,
	})

	// 1. Enter PvE match: read-only check + in-memory 1-match/profile lock.
	sess, err := mgr1.EnterPvEMatch(ctx, battle.PvEEntryRequest{
		MatchID:        "pve-crash-001",
		ProfileID:      prof.ProfileID,
		RequestedMapID: 201,
		StaminaCost:    10,
		EnforceUnlock:  true,
	})
	if err != nil {
		t.Fatalf("EnterPvEMatch: %v", err)
	}
	if sess.CanonicalMapID != 201 || sess.Difficulty != 0 {
		t.Fatalf("unexpected session: %+v", sess)
	}

	// Concurrent entry on same profile must fail with ErrAlreadyInMatch.
	if _, err := mgr1.EnterPvEMatch(ctx, battle.PvEEntryRequest{
		MatchID:        "pve-crash-002",
		ProfileID:      prof.ProfileID,
		RequestedMapID: 201,
		StaminaCost:    10,
	}); !errors.Is(err, battle.ErrAlreadyInMatch) {
		t.Fatalf("expected ErrAlreadyInMatch, got %v", err)
	}

	// Verify DB stamina is completely untouched while match is in RAM (ADR-0004).
	stMid, err := q.GetPvEStamina(ctx, prof.ProfileID)
	if err != nil {
		t.Fatalf("GetPvEStamina mid-match: %v", err)
	}
	if stMid.Thew != 100 || stMid.Tickets != 3 {
		t.Fatalf("DB stamina was modified before match end: %+v", stMid)
	}

	// 2. Simulate server crash (mgr1 is dropped without calling SettlePvEMatch).
	// On restart, mgr2 has a clean in-memory lock table and DB stamina is 100% intact.
	mgr2 := battle.NewManager(battle.ManagerConfig{
		Pool:  pool,
		Clock: clk,
	})
	sess2, err := mgr2.EnterPvEMatch(ctx, battle.PvEEntryRequest{
		MatchID:        "pve-run-002",
		ProfileID:      prof.ProfileID,
		RequestedMapID: 201,
		StaminaCost:    10,
		EnforceUnlock:  true,
	})
	if err != nil {
		t.Fatalf("EnterPvEMatch after simulated crash: %v", err)
	}

	// 3. Atomic 1-transaction settlement on win.
	out, err := mgr2.SettlePvEMatch(ctx, battle.PvESettleRequest{
		MatchID:        sess2.MatchID,
		ProfileID:      prof.ProfileID,
		CanonicalMapID: sess2.CanonicalMapID,
		Difficulty:     sess2.Difficulty,
		Won:            true,
		Grade:          7,
		Kills:          5,
		Deaths:         0,
		StaminaCost:    10,
		Reward:         battle.MatchReward{Gold: 15, Silver: 200},
	})
	if err != nil {
		t.Fatalf("SettlePvEMatch: %v", err)
	}
	if out.AlreadyCommitted || out.ThewAfter != 90 || out.GoldAfter != 115 || out.SilverAfter != 700 || out.ClearsAfter != 1 {
		t.Fatalf("unexpected PvE settle outcome: %+v", out)
	}

	// Replay idempotency under concurrency.
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			dup, dupErr := mgr2.SettlePvEMatch(ctx, battle.PvESettleRequest{
				MatchID:        sess2.MatchID,
				ProfileID:      prof.ProfileID,
				CanonicalMapID: sess2.CanonicalMapID,
				Difficulty:     sess2.Difficulty,
				Won:            true,
				Grade:          7,
				StaminaCost:    10,
				Reward:         battle.MatchReward{Gold: 15, Silver: 200},
			})
			if dupErr != nil {
				t.Errorf("replay SettlePvEMatch: %v", dupErr)
				return
			}
			if !dup.AlreadyCommitted || dup.ThewAfter != 90 || dup.SilverAfter != 700 {
				t.Errorf("replay drifted: %+v", dup)
			}
		}()
	}
	wg.Wait()

	// Verify profile lock was released and map 204 is now unlocked.
	sess3, err := mgr2.EnterPvEMatch(ctx, battle.PvEEntryRequest{
		MatchID:        "pve-run-003",
		ProfileID:      prof.ProfileID,
		RequestedMapID: 204,
		StaminaCost:    10,
		EnforceUnlock:  true,
	})
	if err != nil {
		t.Fatalf("EnterPvEMatch(204) after clearing 201: %v", err)
	}
	mgr2.ReleaseProfileLock(prof.ProfileID, sess3.MatchID)
}

func TestWorldBossRoundLifecycleAndADR0004(t *testing.T) {
	t.Parallel()
	pool, _ := pgtest.OpenTestDB(t)
	ctx := context.Background()
	q := sqlcdb.New(pool)

	p1 := seedTestProfile(t, ctx, q, "wb_alice")
	if _, err := q.EnsurePvEStamina(ctx, sqlcdb.EnsurePvEStaminaParams{
		ProfileID: p1.ProfileID,
		Thew:      100,
		Tickets:   2,
	}); err != nil {
		t.Fatalf("EnsurePvEStamina: %v", err)
	}

	nowMS := int64(1_700_000_000_000)
	clk := clock.NewFake(time.UnixMilli(nowMS))
	mgr := battle.NewManager(battle.ManagerConfig{
		Pool:  pool,
		Clock: clk,
	})

	// Enter World Boss: read-only ticket check, round auto-created, lock acquired.
	entry, err := mgr.EnterWorldBossMatch(ctx, battle.WorldBossEntryRequest{
		MatchID:    "wb-match-001",
		ProfileID:  p1.ProfileID,
		TicketCost: 1,
		NowMS:      nowMS,
	})
	if err != nil {
		t.Fatalf("EnterWorldBossMatch: %v", err)
	}
	if !entry.Round.IsActive() || entry.Round.HP != modes.WorldBossMaxHPThousandth {
		t.Fatalf("unexpected initial round: %+v", entry.Round)
	}

	// Simulate crash before settlement: tickets remain 2.
	stMid, err := q.GetPvEStamina(ctx, p1.ProfileID)
	if err != nil {
		t.Fatalf("GetPvEStamina: %v", err)
	}
	if stMid.Tickets != 2 {
		t.Fatalf("expected 2 tickets untouched before settle, got %d", stMid.Tickets)
	}

	// Settle killing blow: debits 1 ticket, closes round, records contribution, credits rewards.
	settleOut, err := mgr.SettleWorldBossMatch(ctx, battle.WorldBossSettleRequest{
		MatchID:           entry.MatchID,
		RoundID:           entry.Round.ID,
		ProfileID:         p1.ProfileID,
		UUID:              p1.CharUuid,
		Name:              p1.Name,
		DamageThousandths: modes.WorldBossMaxHPThousandth + 5000, // overkill capped cleanly
		TicketCost:        1,
		NowMS:             nowMS + 5000,
		Reward:            battle.MatchReward{Gold: 20, Silver: 500},
	})
	if err != nil {
		t.Fatalf("SettleWorldBossMatch: %v", err)
	}
	if settleOut.RoundHP != 0 || !settleOut.RoundClosed || settleOut.TicketsAfter != 1 || settleOut.TotalDamage != modes.WorldBossMaxHPThousandth || !settleOut.IsKiller {
		t.Fatalf("unexpected WB settle outcome: %+v", settleOut)
	}

	// After 60s intermission, PollOrAdvanceWorldBossRound opens round 2.
	nextRound, err := battle.PollOrAdvanceWorldBossRound(ctx, pool, nowMS+5000+modes.WorldBossIntermissionMS)
	if err != nil {
		t.Fatalf("PollOrAdvanceWorldBossRound: %v", err)
	}
	if nextRound.ID <= entry.Round.ID || !nextRound.IsActive() || nextRound.HP != modes.WorldBossMaxHPThousandth {
		t.Fatalf("expected fresh round 2, got %+v", nextRound)
	}
}

func TestWorldBossLateSettlementAfterRoundExpiryDoesNotCreditDamage(t *testing.T) {
	t.Parallel()
	pool, _ := pgtest.OpenTestDB(t)
	ctx := context.Background()
	q := sqlcdb.New(pool)

	p1 := seedTestProfile(t, ctx, q, "wb_late_player")
	if _, err := q.EnsurePvEStamina(ctx, sqlcdb.EnsurePvEStaminaParams{
		ProfileID: p1.ProfileID,
		Thew:      100,
		Tickets:   2,
	}); err != nil {
		t.Fatalf("EnsurePvEStamina: %v", err)
	}

	nowMS := int64(1_700_000_000_000)
	clk := clock.NewFake(time.UnixMilli(nowMS))
	mgr := battle.NewManager(battle.ManagerConfig{
		Pool:  pool,
		Clock: clk,
	})

	entry, err := mgr.EnterWorldBossMatch(ctx, battle.WorldBossEntryRequest{
		MatchID:    "wb-late-001",
		ProfileID:  p1.ProfileID,
		TicketCost: 1,
		NowMS:      nowMS,
	})
	if err != nil {
		t.Fatalf("EnterWorldBossMatch: %v", err)
	}

	// Settle AFTER round.EndMS: round must close before accepting damage,
	// so RoundHP remains full, IsKiller is false, TotalDamage is 0, and no 0-damage row is inserted.
	settleOut, err := mgr.SettleWorldBossMatch(ctx, battle.WorldBossSettleRequest{
		MatchID:           entry.MatchID,
		RoundID:           entry.Round.ID,
		ProfileID:         p1.ProfileID,
		UUID:              p1.CharUuid,
		Name:              p1.Name,
		DamageThousandths: 500_000,
		TicketCost:        1,
		NowMS:             entry.Round.EndMS + 1000,
		Reward:            battle.MatchReward{Gold: 0, Silver: 50},
	})
	if err != nil {
		t.Fatalf("SettleWorldBossMatch: %v", err)
	}
	if !settleOut.RoundClosed || settleOut.RoundHP != modes.WorldBossMaxHPThousandth || settleOut.TotalDamage != 0 || settleOut.IsKiller {
		t.Fatalf("expected expired round to reject late damage, got %+v", settleOut)
	}
	contribs, err := q.ListWorldBossContributions(ctx, entry.Round.ID)
	if err != nil {
		t.Fatalf("ListWorldBossContributions: %v", err)
	}
	if len(contribs) != 0 {
		t.Fatalf("expected no contribution row for 0-damage late settle, got %+v", contribs)
	}
}

func TestBuyPvEStaminaAtomicAndGuards(t *testing.T) {
	t.Parallel()
	pool, _ := pgtest.OpenTestDB(t)
	ctx := context.Background()
	q := sqlcdb.New(pool)

	prof := seedTestProfile(t, ctx, q, "buy_thew_player")
	if _, err := q.EnsurePvEStamina(ctx, sqlcdb.EnsurePvEStaminaParams{
		ProfileID: prof.ProfileID,
		Thew:      100,
		Tickets:   3,
	}); err != nil {
		t.Fatalf("EnsurePvEStamina: %v", err)
	}

	// Valid C78 payload: <HIi (1, 1, 1)
	payload := make([]byte, 10)
	binary.LittleEndian.PutUint16(payload[0:2], 1)
	binary.LittleEndian.PutUint32(payload[2:6], 1)
	binary.LittleEndian.PutUint32(payload[6:10], 1)

	// Restricted state rejects without debiting.
	restrictedFrames := battle.BuyPvEStamina(ctx, pool, prof.ProfileID, payload, true)
	if len(restrictedFrames) != 1 || binary.LittleEndian.Uint16(restrictedFrames[0][2:4]) != protocol.MsgSTip {
		t.Fatalf("expected S1017 tip in restricted state, got %d frames", len(restrictedFrames))
	}

	// Valid purchase debits 1 gold (100 -> 99) and credits +100 thew (100 -> 200).
	frames := battle.BuyPvEStamina(ctx, pool, prof.ProfileID, payload, false)
	if len(frames) != 2 {
		t.Fatalf("expected 2 frames (S1039 + S1027), got %d", len(frames))
	}
	if binary.LittleEndian.Uint16(frames[0][2:4]) != protocol.MsgSCurrencyUpdate {
		t.Fatalf("expected first frame S1039, got %d", binary.LittleEndian.Uint16(frames[0][2:4]))
	}
	if binary.LittleEndian.Uint16(frames[1][2:4]) != modes.MsgSNotifyThew {
		t.Fatalf("expected second frame S1027, got %d", binary.LittleEndian.Uint16(frames[1][2:4]))
	}
	thew := int32(binary.LittleEndian.Uint32(frames[1][8:12]))
	thewBuy := int32(binary.LittleEndian.Uint32(frames[1][12:16]))
	if thew != 200 || thewBuy != 1 {
		t.Fatalf("expected thew=200, thewBuy=1, got %d, %d", thew, thewBuy)
	}
	afterProf, _ := q.GetProfileByID(ctx, prof.ProfileID)
	if afterProf.Gold != 99 {
		t.Fatalf("expected gold=99 after purchase, got %d", afterProf.Gold)
	}
}

func TestSyncAndDeliverWorldBossRewards(t *testing.T) {
	t.Parallel()
	pool, _ := pgtest.OpenTestDB(t)
	ctx := context.Background()
	q := sqlcdb.New(pool)

	p1 := seedTestProfile(t, ctx, q, "wb_deliver_player")
	if _, err := q.EnsurePvEStamina(ctx, sqlcdb.EnsurePvEStaminaParams{
		ProfileID: p1.ProfileID,
		Thew:      100,
		Tickets:   3,
	}); err != nil {
		t.Fatalf("EnsurePvEStamina: %v", err)
	}

	nowMS := int64(1_700_000_000_000)
	mgr := battle.NewManager(battle.ManagerConfig{
		Pool:  pool,
		Clock: clock.NewFake(time.UnixMilli(nowMS)),
	})

	entry, err := mgr.EnterWorldBossMatch(ctx, battle.WorldBossEntryRequest{
		MatchID:    "wb-deliver-001",
		ProfileID:  p1.ProfileID,
		TicketCost: 1,
		NowMS:      nowMS,
	})
	if err != nil {
		t.Fatalf("EnterWorldBossMatch: %v", err)
	}

	// Kill the boss so round closes and p1 has an undelivered reward.
	_, err = mgr.SettleWorldBossMatch(ctx, battle.WorldBossSettleRequest{
		MatchID:           entry.MatchID,
		RoundID:           entry.Round.ID,
		ProfileID:         p1.ProfileID,
		UUID:              p1.CharUuid,
		Name:              p1.Name,
		DamageThousandths: modes.WorldBossMaxHPThousandth,
		TicketCost:        1,
		NowMS:             nowMS + 5000,
	})
	if err != nil {
		t.Fatalf("SettleWorldBossMatch: %v", err)
	}

	// SyncWorldBoss with transition=true, includeMetadata=true -> S1952, S1951, S60003.
	syncFrames, round, err := battle.SyncWorldBoss(ctx, pool, p1.ProfileID, nowMS+6000, true, true)
	if err != nil {
		t.Fatalf("SyncWorldBoss: %v", err)
	}
	if round.IsActive() {
		t.Fatalf("expected closed round")
	}
	if len(syncFrames) != 3 {
		t.Fatalf("expected 3 sync frames (S1952, S1951, S60003), got %d", len(syncFrames))
	}
	metaFrame := syncFrames[2]
	if binary.LittleEndian.Uint16(metaFrame[2:4]) != modes.WorldBossMetaReply {
		t.Fatalf("expected S60003 frame, got %d", binary.LittleEndian.Uint16(metaFrame[2:4]))
	}
	var meta modes.WorldBossMetadata
	if err := json.Unmarshal(metaFrame[10:], &meta); err != nil {
		t.Fatalf("unmarshal S60003: %v", err)
	}
	if meta.Rewards.Status != "pending" || meta.Rewards.PendingRounds != 1 {
		t.Fatalf("expected pending reward in metadata, got %+v", meta.Rewards)
	}

	// DeliverWorldBossRewards grants REWARD_V3 items into container 3 and marks delivered.
	cat, _ := gamedata.Load(filepath.Join("..", "..", "..", "..", "data"))
	delivFrames, err := battle.DeliverWorldBossRewards(ctx, pool, cat, p1.ProfileID, nowMS+7000)
	if err != nil {
		t.Fatalf("DeliverWorldBossRewards: %v", err)
	}
	if len(delivFrames) != 2 {
		t.Fatalf("expected 2 delivery frames (S1100 + S1017), got %d", len(delivFrames))
	}
	if binary.LittleEndian.Uint16(delivFrames[0][2:4]) != protocol.MsgSInventoryList {
		t.Fatalf("expected S1100 frame, got %d", binary.LittleEndian.Uint16(delivFrames[0][2:4]))
	}

	// Second call is idempotent (0 frames).
	delivAgain, err := battle.DeliverWorldBossRewards(ctx, pool, cat, p1.ProfileID, nowMS+8000)
	if err != nil || len(delivAgain) != 0 {
		t.Fatalf("expected idempotent 0 frames on second deliver, got %d, err=%v", len(delivAgain), err)
	}
}

func TestStartWorldBossMatchLiveArena(t *testing.T) {
	t.Parallel()
	cat, err := gamedata.Load(filepath.Join("..", "..", "..", "..", "data"))
	if err != nil {
		t.Fatalf("LoadDefaultCatalog: %v", err)
	}
	mgr := battle.NewManager(battle.ManagerConfig{
		Catalog: cat,
		Clock:   clock.NewFake(time.UnixMilli(1_700_000_000_000)),
	})
	handle, entry, err := mgr.StartWorldBossMatch(context.Background(), battle.WorldBossMatchRequest{
		MatchID:      "wb-live-001",
		ProfileID:    777,
		PlayerName:   "BossTester",
		PlayerTankID: 10000001,
		PlayerLevel:  1,
		TickInterval: 10 * time.Millisecond,
		SkipDBCommit: true,
	})
	if err != nil {
		t.Fatalf("StartWorldBossMatch: %v", err)
	}
	if handle == nil || handle.Arena == nil || entry == nil {
		t.Fatalf("expected non-nil handle, arena, and entry")
	}
	handle.Arena.ForceFinish(0, false)
	<-handle.Done()
}
