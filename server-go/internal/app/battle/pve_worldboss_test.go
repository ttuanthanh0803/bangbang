package battle_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/bangbang/server-go/internal/app/battle"
	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/domain/modes"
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
	if settleOut.RoundHP != 0 || !settleOut.RoundClosed || settleOut.TicketsAfter != 1 || settleOut.TotalDamage != modes.WorldBossMaxHPThousandth {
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
