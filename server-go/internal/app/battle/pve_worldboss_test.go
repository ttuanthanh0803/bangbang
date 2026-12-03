package battle_test

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/bangbang/server-go/internal/app/battle"
	"github.com/bangbang/server-go/internal/app/economy"
	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/domain/arena"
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
	invItems, invErr := q.ListInventoryItemsByProfile(ctx, prof.ProfileID)
	if invErr != nil {
		t.Fatalf("ListInventoryItemsByProfile: %v", invErr)
	}
	hasCont3 := false
	hasPet4300000 := false
	for _, it := range invItems {
		if it.Container == 3 && it.TemplateID == 3700002 && it.Count == 2 {
			hasCont3 = true
		}
		if it.Container == 5 && it.TemplateID == modes.PvERewardSecondPetID {
			hasPet4300000 = true
		}
	}
	if !hasCont3 || !hasPet4300000 || len(out.SyncFrames) != 2 {
		t.Fatalf("expected PvE reward items delivered (cont3=%v pet=%v syncFrames=%d)", hasCont3, hasPet4300000, len(out.SyncFrames))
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

func TestStartPvEMatchSnapshotObjectsSkillsAndIntro(t *testing.T) {
	t.Parallel()
	cat, err := gamedata.Load(filepath.Join("..", "..", "..", "..", "data"))
	if err != nil {
		t.Fatalf("LoadDefaultCatalog: %v", err)
	}
	nowMS := int64(1_700_000_000_000)
	clk := clock.NewFake(time.UnixMilli(nowMS))
	mgr := battle.NewManager(battle.ManagerConfig{
		Catalog: cat,
		Clock:   clk,
	})
	handle, entry, err := mgr.StartPvEMatch(context.Background(), battle.PvEMatchRequest{
		MatchID:        "pve-201-check",
		ProfileID:      888,
		PlayerName:     "PvETester",
		RequestedMapID: 201,
		PlayerTankID:   10000001, // Ironman
		PlayerLevel:    5,
		TickInterval:   10 * time.Millisecond,
		SkipDBCommit:   true,
	})
	if err != nil {
		t.Fatalf("StartPvEMatch: %v", err)
	}
	defer func() {
		handle.Arena.ForceFinish(0, false)
		<-handle.Done()
	}()

	if entry.State == nil || !entry.State.IntroUntil.Active {
		t.Fatalf("expected active PvE IntroUntil")
	}

	// 1. Snapshot includes S1586 (enterSec = now/1000 + 3), S1556 map objects, and 3 S1558 intro locks.
	snapFrames, ok := mgr.SoloInitialSnapshotFor(888, handle.SceneID)
	if !ok || len(snapFrames) == 0 {
		t.Fatalf("expected non-empty SoloInitialSnapshotFor")
	}
	var got1586, count1556, count1558 int
	var enterSec uint32
	for _, fr := range snapFrames {
		mid := binary.LittleEndian.Uint16(fr[2:4])
		switch mid {
		case protocol.MsgSBattleEnter:
			got1586++
			enterSec = binary.LittleEndian.Uint32(fr[8:12])
		case protocol.MsgSBattleSpawnObj:
			count1556++
		case protocol.MsgSBattleBuffAdd:
			count1558++
		}
	}
	if got1586 != 1 || enterSec != uint32(nowMS/1000+3) {
		t.Fatalf("S1586 count=%d enterSec=%d, want 1 and %d", got1586, enterSec, nowMS/1000+3)
	}
	if count1556 == 0 {
		t.Fatalf("expected S1556 static map objects in PvE snapshot, got 0")
	}
	if count1558 < 3 {
		t.Fatalf("expected at least 3 S1558 intro lock buffs in PvE snapshot, got %d", count1558)
	}

	// 2. Player actor uses real tank behavior (not BaseBehavior) and can cast skills after intro.
	clk.Advance(3500 * time.Millisecond)
	var skillPkts []arena.Packet
	if !handle.Arena.Do(func(a *arena.Arena) {
		actor, exists := a.Actor(1)
		if !exists || actor == nil {
			t.Fatalf("missing player actor")
		}
		if _, isBase := actor.Behavior.(*arena.BaseBehavior); isBase {
			t.Fatalf("expected real tank behavior on PvE player, got *arena.BaseBehavior")
		}
		if !actor.Human {
			t.Fatalf("expected Human=true on PvE player")
		}
		skillPkts = a.HandleInput(1, protocol.MsgCBattleSkill, arena.EncodeSkillInput(arena.SkillInput{
			SceneID: a.SceneID,
			Slot:    1,
			DX:      int16(actor.Position.X + 100),
			DY:      int16(actor.Position.Y),
		}), a.Clock.NowMillis())
	}) {
		t.Fatalf("Arena.Do failed")
	}
	if len(skillPkts) == 0 {
		t.Fatalf("expected skill cast packets from PvE player after intro, got 0")
	}
}

func TestStartPvEMatchAppliesBoosterStats(t *testing.T) {
	t.Parallel()
	cat, err := gamedata.Load(filepath.Join("..", "..", "..", "..", "data"))
	if err != nil {
		t.Fatalf("LoadDefaultCatalog: %v", err)
	}
	baseStats, err := cat.TankStats(10000001, 5, 0)
	if err != nil {
		t.Fatalf("TankStats: %v", err)
	}
	clk := clock.NewFake(time.UnixMilli(1_700_000_000_000))
	mgr := battle.NewManager(battle.ManagerConfig{
		Catalog: cat,
		Clock:   clk,
	})
	booster := &economy.BoosterAttrs{
		HP:          500,
		Attack:      120,
		Armor:       45,
		Penetration: 30,
	}
	handle, _, err := mgr.StartPvEMatch(context.Background(), battle.PvEMatchRequest{
		MatchID:        "pve-booster-check",
		ProfileID:      889,
		PlayerName:     "PvEBoosterTester",
		RequestedMapID: 201,
		PlayerTankID:   10000001,
		PlayerLevel:    5,
		PlayerBooster:  booster,
		TickInterval:   10 * time.Millisecond,
		SkipDBCommit:   true,
	})
	if err != nil {
		t.Fatalf("StartPvEMatch: %v", err)
	}
	defer func() {
		handle.Arena.ForceFinish(0, false)
		<-handle.Done()
	}()

	var gotHP, wantHP string
	var gotAtk, gotArmor, gotPen string
	if !handle.Arena.Do(func(a *arena.Arena) {
		actor, ok := a.Actor(1)
		if !ok || actor == nil {
			t.Fatalf("missing player actor")
		}
		gotHP = actor.MaxHP.Text('f')
		gotAtk = actor.Stats["iAttack"]
		gotArmor = actor.Stats["iArmor"]
		gotPen = actor.Stats["iCentesis"]
	}) {
		t.Fatalf("Arena.Do failed")
	}

	var baseHPVal, baseAtkVal, baseArmorVal, basePenVal int
	_, _ = fmt.Sscanf(baseStats["iHp"], "%d", &baseHPVal)
	_, _ = fmt.Sscanf(baseStats["iAttack"], "%d", &baseAtkVal)
	_, _ = fmt.Sscanf(baseStats["iArmor"], "%d", &baseArmorVal)
	_, _ = fmt.Sscanf(baseStats["iCentesis"], "%d", &basePenVal)
	wantHP = fmt.Sprintf("%d", baseHPVal+500)
	if gotHP != wantHP {
		t.Fatalf("player MaxHP = %s, want %s", gotHP, wantHP)
	}
	if gotAtk != fmt.Sprintf("%d", baseAtkVal+120) {
		t.Fatalf("player iAttack = %s, want %d", gotAtk, baseAtkVal+120)
	}
	if gotArmor != fmt.Sprintf("%d", baseArmorVal+45) {
		t.Fatalf("player iArmor = %s, want %d", gotArmor, baseArmorVal+45)
	}
	if gotPen != fmt.Sprintf("%d", basePenVal+30) {
		t.Fatalf("player iCentesis = %s, want %d", gotPen, basePenVal+30)
	}
}

func TestStartPvEMatchSettlementGradesWithBoosterAndTargetTime(t *testing.T) {
	t.Parallel()
	cat, err := gamedata.Load(filepath.Join("..", "..", "..", "..", "data"))
	if err != nil {
		t.Fatalf("LoadDefaultCatalog: %v", err)
	}
	clk := clock.NewFake(time.UnixMilli(1_700_000_000_000))
	var mu sync.Mutex
	var settleGrades [5]uint8
	var saw1708 bool
	mgr := battle.NewManager(battle.ManagerConfig{
		Catalog: cat,
		Clock:   clk,
		Sink: func(_ int64, _ uint32, frames [][]byte) {
			for _, fr := range frames {
				if len(fr) >= 4 && binary.LittleEndian.Uint16(fr[2:4]) == protocol.MsgSBattleSettlement && len(fr) >= 155 {
					mu.Lock()
					saw1708 = true
					// PvE S1708 payload has 21-byte header + 126-byte row; grades are at row[121:126].
					copy(settleGrades[:], fr[8+21+121:8+21+126])
					mu.Unlock()
				}
			}
		},
	})
	handle, entry, err := mgr.StartPvEMatch(context.Background(), battle.PvEMatchRequest{
		MatchID:        "pve-grade-check",
		ProfileID:      890,
		PlayerName:     "PvEGradeTester",
		RequestedMapID: 201,
		PlayerTankID:   10000001,
		PlayerLevel:    5,
		PlayerBooster:  &economy.BoosterAttrs{Score: 9000},
		TickInterval:   10 * time.Millisecond,
		SkipDBCommit:   true,
	})
	if err != nil {
		t.Fatalf("StartPvEMatch: %v", err)
	}
	entry.State.Damage = 1000
	entry.State.DamageTotal = 1000
	clk.Advance(10 * time.Second)
	handle.Arena.ForceFinish(1, false)
	<-handle.Done()

	mu.Lock()
	defer mu.Unlock()
	if !saw1708 {
		t.Fatalf("expected S1708 settlement packet")
	}
	// Normal mode caps grades at S (5).
	want := [5]uint8{5, 5, 5, 5, 5}
	if settleGrades != want {
		t.Fatalf("Normal PvE settlement grades = %v, want %v", settleGrades, want)
	}
}

func TestStartPvEMatchHardModeReachesSSS(t *testing.T) {
	t.Parallel()
	cat, err := gamedata.Load(filepath.Join("..", "..", "..", "..", "data"))
	if err != nil {
		t.Fatalf("LoadDefaultCatalog: %v", err)
	}
	clk := clock.NewFake(time.UnixMilli(1_700_000_000_000))
	var mu sync.Mutex
	var settleGrades [5]uint8
	var saw1708 bool
	mgr := battle.NewManager(battle.ManagerConfig{
		Catalog: cat,
		Clock:   clk,
		Sink: func(_ int64, _ uint32, frames [][]byte) {
			for _, fr := range frames {
				if len(fr) >= 4 && binary.LittleEndian.Uint16(fr[2:4]) == protocol.MsgSBattleSettlement && len(fr) >= 155 {
					mu.Lock()
					saw1708 = true
					copy(settleGrades[:], fr[8+21+121:8+21+126])
					mu.Unlock()
				}
			}
		},
	})
	handle, entry, err := mgr.StartPvEMatch(context.Background(), battle.PvEMatchRequest{
		MatchID:        "pve-hard-grade-check",
		ProfileID:      891,
		PlayerName:     "PvEHardTester",
		RequestedMapID: 5211,
		PlayerTankID:   10000001,
		PlayerLevel:    5,
		PlayerBooster:  &economy.BoosterAttrs{Score: 50000},
		TickInterval:   10 * time.Millisecond,
		SkipDBCommit:   true,
	})
	if err != nil {
		t.Fatalf("StartPvEMatch(5211): %v", err)
	}
	entry.State.Damage = 1000
	entry.State.DamageTotal = 1000
	clk.Advance(10 * time.Second)
	handle.Arena.ForceFinish(1, false)
	<-handle.Done()

	mu.Lock()
	defer mu.Unlock()
	if !saw1708 {
		t.Fatalf("expected S1708 settlement packet")
	}
	want := [5]uint8{7, 5, 5, 5, 7}
	if settleGrades != want {
		t.Fatalf("Hard PvE settlement grades = %v, want %v", settleGrades, want)
	}
}

func TestStartPvEMatchPersistsSSSGradeToProgressAndS1304(t *testing.T) {
	t.Parallel()
	pool, _ := pgtest.OpenTestDB(t)
	ctx := context.Background()
	q := sqlcdb.New(pool)

	prof := seedTestProfile(t, ctx, q, "pve_sss_grade_player")
	if _, err := q.EnsurePvEStamina(ctx, sqlcdb.EnsurePvEStaminaParams{
		ProfileID: prof.ProfileID,
		Thew:      100,
		Tickets:   3,
	}); err != nil {
		t.Fatalf("EnsurePvEStamina: %v", err)
	}

	cat, err := gamedata.Load(filepath.Join("..", "..", "..", "..", "data"))
	if err != nil {
		t.Fatalf("LoadDefaultCatalog: %v", err)
	}
	clk := clock.NewFake(time.UnixMilli(1_700_000_000_000))
	var mu sync.Mutex
	var settleGrades [5]uint8
	var saw1708, saw1304, saw60011, saw1250, saw1516 bool
	var s1304Map201Grade, s1304Map211HardGrade, s1516NotifyType uint8
	mgr := battle.NewManager(battle.ManagerConfig{
		Pool:    pool,
		Catalog: cat,
		Clock:   clk,
		Sink: func(_ int64, _ uint32, frames [][]byte) {
			mu.Lock()
			defer mu.Unlock()
			for _, fr := range frames {
				if len(fr) < 4 {
					continue
				}
				switch binary.LittleEndian.Uint16(fr[2:4]) {
				case protocol.MsgSBattleSettlement:
					if len(fr) >= 155 {
						saw1708 = true
						copy(settleGrades[:], fr[8+21+121:8+21+126])
					}
				case 1304:
					if len(fr) >= 8+2+6*18 {
						saw1304 = true
						s1304Map201Grade = fr[8+2+8]
						s1304Map211HardGrade = fr[8+2+5*18+9]
					}
				case 1516:
					saw1516 = true
					s1516NotifyType = fr[len(fr)-1]
				case protocol.MsgSQuestV1Reply:
					saw60011 = true
				case protocol.MsgSNotifyQuestList:
					saw1250 = true
				}
			}
		},
	})
	handle, entry, err := mgr.StartPvEMatch(ctx, battle.PvEMatchRequest{
		MatchID:        "pve-normal-persist-check",
		ProfileID:      prof.ProfileID,
		PlayerName:     prof.Name,
		RequestedMapID: 201,
		PlayerTankID:   10000001,
		PlayerLevel:    5,
		PlayerBooster:  &economy.BoosterAttrs{Score: 9000},
		TickInterval:   10 * time.Millisecond,
		SkipDBCommit:   false,
	})
	if err != nil {
		t.Fatalf("StartPvEMatch: %v", err)
	}
	entry.State.Damage = 1000
	entry.State.DamageTotal = 1000
	clk.Advance(10 * time.Second)
	handle.Arena.ForceFinish(1, false)
	<-handle.Done()

	mu.Lock()
	got1708 := saw1708
	gotGrades := settleGrades
	got1304 := saw1304
	got1304Grade := s1304Map201Grade
	got60011 := saw60011
	got1250 := saw1250
	got1516 := saw1516
	got1516Type := s1516NotifyType
	mu.Unlock()

	if !got1708 || gotGrades[0] != 5 {
		t.Fatalf("S1708 saw=%v grades=%v, want grades[0]=5 (Normal S)", got1708, gotGrades)
	}
	if !got1304 || got1304Grade != 5 {
		t.Fatalf("S1304 saw=%v map 201 best_grade=%d, want 5", got1304, got1304Grade)
	}
	if !got1516 || got1516Type != battle.PvERecordNotifyNew {
		t.Fatalf("expected S1516 NEW_RECORD (2), got saw=%v type=%d", got1516, got1516Type)
	}
	if !got60011 || !got1250 {
		t.Fatalf("expected post-PvE quest sync frames: S60011=%v S1250=%v", got60011, got1250)
	}

	row, err := q.GetPvEProgress(ctx, prof.ProfileID)
	if err != nil {
		t.Fatalf("GetPvEProgress: %v", err)
	}
	if row.BestGrade != 5 {
		t.Fatalf("pve_progress.best_grade = %d, want 5", row.BestGrade)
	}

	rec201, err := battle.GetPvERecord(ctx, pool, 201, clk.Now().Unix())
	if err != nil {
		t.Fatalf("GetPvERecord(201): %v", err)
	}
	if rec201.UseTime != 7 || len(rec201.Players) != 1 || rec201.Players[0].Name != prof.Name {
		t.Fatalf("unexpected GetPvERecord(201): %+v", rec201)
	}

	// Hard map 5211 must persist hard_grade = 7 (SSS), record 5211 clear time, and keep fastest time.
	if _, err := pool.Exec(ctx, `UPDATE pve_progress SET maps_json = '{"211":{"clears":1,"best_grade":5}}'::jsonb WHERE profile_id = $1`, prof.ProfileID); err != nil {
		t.Fatalf("unlock map 211 for hard 5211 test: %v", err)
	}
	mu.Lock()
	saw1708, saw1304, saw1516 = false, false, false
	mu.Unlock()
	hardHandle, hardEntry, err := mgr.StartPvEMatch(ctx, battle.PvEMatchRequest{
		MatchID:        "pve-hard-persist-check",
		ProfileID:      prof.ProfileID,
		PlayerName:     prof.Name,
		RequestedMapID: 5211,
		PlayerTankID:   10000001,
		PlayerLevel:    5,
		PlayerBooster:  &economy.BoosterAttrs{Score: 50000},
		TickInterval:   10 * time.Millisecond,
		SkipDBCommit:   false,
	})
	if err != nil {
		t.Fatalf("StartPvEMatch(5211): %v", err)
	}
	hardEntry.State.Damage = 1000
	hardEntry.State.DamageTotal = 1000
	clk.Advance(15 * time.Second)
	hardHandle.Arena.ForceFinish(1, false)
	<-hardHandle.Done()

	mu.Lock()
	gotHardGrade := s1304Map211HardGrade
	gotHard1516 := saw1516
	mu.Unlock()
	if gotHardGrade != 7 || !gotHard1516 {
		t.Fatalf("Hard 5211: s1304 hard_grade=%d saw1516=%v, want 7 and true", gotHardGrade, gotHard1516)
	}

	// Slower clear (25s) must NOT overwrite 15s; faster clear (8s) MUST overwrite.
	if _, isNewSlow, err := battle.RecordPvEClear(ctx, pool, 5211, 25, clk.Now().Unix(), []battle.PvERecordPlayer{{AcctID: 999, Name: "SlowPlayer"}}); err != nil || isNewSlow {
		t.Fatalf("expected slower clear not to overwrite record, isNew=%v err=%v", isNewSlow, err)
	}
	if recFast, isNewFast, err := battle.RecordPvEClear(ctx, pool, 5211, 8, clk.Now().Unix(), []battle.PvERecordPlayer{{AcctID: 888, Name: "FastPlayer"}}); err != nil || !isNewFast || recFast.UseTime != 8 {
		t.Fatalf("expected faster clear to overwrite record, rec=%+v isNew=%v err=%v", recFast, isNewFast, err)
	}
}

func TestSharedTeamPvEMatchSettlesProgressAndQuestSync(t *testing.T) {
	t.Parallel()
	pool, _ := pgtest.OpenTestDB(t)
	ctx := context.Background()
	q := sqlcdb.New(pool)

	prof := seedTestProfile(t, ctx, q, "team_pve_settle_player")
	if _, err := q.EnsurePvEStamina(ctx, sqlcdb.EnsurePvEStaminaParams{
		ProfileID: prof.ProfileID,
		Thew:      100,
		Tickets:   3,
	}); err != nil {
		t.Fatalf("EnsurePvEStamina: %v", err)
	}

	cat, err := gamedata.Load(filepath.Join("..", "..", "..", "..", "data"))
	if err != nil {
		t.Fatalf("LoadDefaultCatalog: %v", err)
	}
	clk := clock.NewFake(time.UnixMilli(1_700_000_000_000))
	var mu sync.Mutex
	var saw1304, saw60011, saw1250, saw1516 bool
	var s1304Map201Grade uint8
	mgr := battle.NewManager(battle.ManagerConfig{
		Pool:    pool,
		Catalog: cat,
		Clock:   clk,
		Sink: func(_ int64, _ uint32, frames [][]byte) {
			mu.Lock()
			defer mu.Unlock()
			for _, fr := range frames {
				if len(fr) < 4 {
					continue
				}
				switch binary.LittleEndian.Uint16(fr[2:4]) {
				case 1304:
					if len(fr) >= 8+2+18 {
						saw1304 = true
						s1304Map201Grade = fr[8+2+8]
					}
				case 1516:
					saw1516 = true
				case protocol.MsgSQuestV1Reply:
					saw60011 = true
				case protocol.MsgSNotifyQuestList:
					saw1250 = true
				}
			}
		},
	})
	defer mgr.Close()

	sh, err := mgr.StartSharedMatch(ctx, battle.SharedBattleRequest{
		MatchUUID:    "team-pve-settle-001",
		RoomID:       345678,
		SceneID:      345678,
		MapID:        201,
		RoomType:     3,
		Mode:         "pve",
		TickInterval: 10 * time.Millisecond,
		Humans: []battle.SharedHumanSpec{
			{
				ProfileID: prof.ProfileID,
				AcctID:    uint32(prof.ProfileID),
				ActorID:   1,
				Name:      prof.Name,
				Camp:      1,
				TankID:    10000001,
				TankLevel: 5,
			},
		},
	})
	if err != nil {
		t.Fatalf("StartSharedMatch(RoomType=3): %v", err)
	}
	sh.PK.PvE.Damage = 1000
	sh.PK.PvE.DamageTotal = 1000
	clk.Advance(10 * time.Second)
	sh.Arena.ForceFinish(1, false)
	<-sh.Done()

	mu.Lock()
	got1304, gotGrade, got60011, got1250, got1516 := saw1304, s1304Map201Grade, saw60011, saw1250, saw1516
	mu.Unlock()

	if !got1304 || gotGrade != 5 {
		t.Fatalf("Team PvE S1304 saw=%v map 201 best_grade=%d, want 5 (Normal S)", got1304, gotGrade)
	}
	if !got1516 {
		t.Fatalf("expected Team PvE S1516 record packet")
	}
	if !got60011 || !got1250 {
		t.Fatalf("expected Team PvE quest sync frames: S60011=%v S1250=%v", got60011, got1250)
	}

	row, err := q.GetPvEProgress(ctx, prof.ProfileID)
	if err != nil {
		t.Fatalf("GetPvEProgress: %v", err)
	}
	if row.Clears != 1 || row.BestGrade != 5 {
		t.Fatalf("Team PvE pve_progress = (clears=%d, best_grade=%d), want (1, 5)", row.Clears, row.BestGrade)
	}
	rec201, err := battle.GetPvERecord(ctx, pool, 201, clk.Now().Unix())
	if err != nil || rec201.UseTime != 7 || len(rec201.Players) != 1 || rec201.Players[0].Name != prof.Name {
		t.Fatalf("expected Team PvE GetPvERecord(201) populated, got %+v err=%v", rec201, err)
	}
}
