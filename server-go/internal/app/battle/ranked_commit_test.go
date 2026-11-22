package battle_test

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/bangbang/server-go/internal/app/battle"
	"github.com/bangbang/server-go/internal/domain/ranked"
	"github.com/bangbang/server-go/internal/store/postgres/pgtest"
	"github.com/bangbang/server-go/internal/store/postgres/sqlcdb"
)

func TestSettleSharedMatchAtomicAndIdempotentOnRealPostgres(t *testing.T) {
	t.Parallel()
	pool, _ := pgtest.OpenTestDB(t)
	ctx := context.Background()
	q := sqlcdb.New(pool)

	p1 := seedTestProfile(t, ctx, q, "ranked_alice")
	p2 := seedTestProfile(t, ctx, q, "ranked_bob")
	ended1 := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC).UnixMilli()

	// Match 1: p1 wins (1000 -> 1150), p2 loses at floor (1000 -> 1000), owner-scoped bot on camp 1 wins.
	req1 := battle.SharedMatchRequest{
		MatchUUID:  "ranked-match-001",
		Ranked:     true,
		Mode:       "pk_robo",
		MapID:      19,
		WinnerCamp: 1,
		ElapsedSec: 120,
		EndedMS:    ended1,
		Participants: []battle.SharedParticipant{
			{ProfileID: p1.ProfileID, AcctID: 1001, Name: p1.Name, Camp: 1, TankID: 10000019, Kills: 5, Deaths: 1, Assists: 2, SilverReward: 250, GoldReward: 10},
			{ProfileID: p2.ProfileID, AcctID: 1002, Name: p2.Name, Camp: 2, TankID: 10000001, Kills: 1, Deaths: 5, Assists: 0, SilverReward: 100, GoldReward: 0},
			{OwnerProfileID: p1.ProfileID, AcctID: 9001, Name: "BotGundam", Camp: 1, TankID: 10000019, Bot: true, Kills: 2, Deaths: 1},
		},
	}

	out1, err := battle.SettleSharedMatch(ctx, pool, req1)
	if err != nil {
		t.Fatalf("SettleSharedMatch(req1): %v", err)
	}
	if out1.Duplicate {
		t.Fatal("first settlement unexpectedly marked duplicate")
	}
	u1 := out1.HumanUpdates[p1.ProfileID]
	u2 := out1.HumanUpdates[p2.ProfileID]
	if u1.OldRating != 1000 || u1.NewRating != 1150 || u1.Delta != 150 || u1.SilverBalance != 750 || u1.GoldBalance != 110 {
		t.Fatalf("unexpected p1 outcome: %+v", u1)
	}
	if u2.OldRating != 1000 || u2.NewRating != 1000 || u2.Delta != 0 || u2.SilverBalance != 600 || u2.GoldBalance != 100 {
		t.Fatalf("unexpected p2 outcome (loss floor): %+v", u2)
	}
	if out1.RankResults[1001].New != 1150 || out1.RankResults[1002].New != 1000 {
		t.Fatalf("unexpected RankResults: %+v", out1.RankResults)
	}

	// Sequential & concurrent duplicate replay MUST be idempotent.
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			dup, err := battle.SettleSharedMatch(ctx, pool, req1)
			if err != nil {
				t.Errorf("concurrent replay error: %v", err)
				return
			}
			if !dup.Duplicate {
				t.Error("replay should have Duplicate=true")
			}
			if dup.RankResults[1001].New != 1150 || dup.HumanUpdates[p1.ProfileID].SilverBalance != 750 {
				t.Errorf("replay returned drifted values: %+v", dup)
			}
		}()
	}
	wg.Wait()

	// Match 2: reverse winner (p2 wins 1000 -> 1150, p1 loses 1150 -> 1135).
	ended2 := ended1 + 60_000
	out2, err := battle.SettleSharedMatch(ctx, pool, battle.SharedMatchRequest{
		MatchUUID:  "ranked-match-002",
		Ranked:     true,
		Mode:       "pk_robo",
		MapID:      19,
		WinnerCamp: 2,
		ElapsedSec: 180,
		EndedMS:    ended2,
		Participants: []battle.SharedParticipant{
			{ProfileID: p1.ProfileID, AcctID: 1001, Name: p1.Name, Camp: 1, TankID: 10000019, SilverReward: 50},
			{ProfileID: p2.ProfileID, AcctID: 1002, Name: p2.Name, Camp: 2, TankID: 10000001, SilverReward: 200},
		},
	})
	if err != nil {
		t.Fatalf("SettleSharedMatch(req2): %v", err)
	}
	if out2.HumanUpdates[p1.ProfileID].OldRating != 1150 || out2.HumanUpdates[p1.ProfileID].NewRating != 1135 {
		t.Errorf("p1 second match rating = %+v, want 1150 -> 1135", out2.HumanUpdates[p1.ProfileID])
	}
	if out2.HumanUpdates[p2.ProfileID].OldRating != 1000 || out2.HumanUpdates[p2.ProfileID].NewRating != 1150 {
		t.Errorf("p2 second match rating = %+v, want 1000 -> 1150", out2.HumanUpdates[p2.ProfileID])
	}

	// Verify GetRankBrief + Ledger + MatchHistory.
	brief1, err := battle.GetRankBrief(ctx, pool, p1.ProfileID, ended2/1000)
	if err != nil {
		t.Fatalf("GetRankBrief: %v", err)
	}
	if brief1.Rating != 1135 || brief1.Played != 2 || brief1.Wins != 1 || brief1.Losses != 1 || brief1.Section.ID != 3 {
		t.Errorf("unexpected brief1: %+v", brief1)
	}

	ledgers, err := q.ListLedgerByProfile(ctx, sqlcdb.ListLedgerByProfileParams{ProfileID: p1.ProfileID, Limit: 10})
	if err != nil {
		t.Fatalf("ListLedgerByProfile: %v", err)
	}
	if len(ledgers) != 3 {
		t.Errorf("expected 3 ledger entries for p1 (match1 silver+gold, match2 silver), got %d", len(ledgers))
	}

	hist, err := q.ListRecentMatchHistory(ctx, sqlcdb.ListRecentMatchHistoryParams{ProfileID: p1.ProfileID, Limit: 30})
	if err != nil {
		t.Fatalf("ListRecentMatchHistory: %v", err)
	}
	if len(hist) != 2 || hist[0].MatchUuid != "ranked-match-002" {
		t.Errorf("unexpected match history for p1: len=%d", len(hist))
	}
}

func TestMatchHistoryPruningTo20EntriesAndChallengerLeaderboard(t *testing.T) {
	t.Parallel()
	pool, _ := pgtest.OpenTestDB(t)
	ctx := context.Background()
	q := sqlcdb.New(pool)

	pMain := seedTestProfile(t, ctx, q, "hist_runner")
	baseMS := time.Date(2026, 11, 2, 10, 0, 0, 0, time.UTC).UnixMilli()
	for i := 1; i <= 23; i++ {
		_, err := battle.SettleSharedMatch(ctx, pool, battle.SharedMatchRequest{
			MatchUUID:  fmt.Sprintf("hist-match-%02d", i),
			Ranked:     true,
			Mode:       "pk_robo",
			MapID:      19,
			WinnerCamp: 1,
			ElapsedSec: 60,
			EndedMS:    baseMS + int64(i)*1000,
			Participants: []battle.SharedParticipant{
				{ProfileID: pMain.ProfileID, AcctID: 500, Name: pMain.Name, Camp: 1, TankID: 10000019},
			},
		})
		if err != nil {
			t.Fatalf("SettleSharedMatch #%d: %v", i, err)
		}
	}

	hist, err := q.ListRecentMatchHistory(ctx, sqlcdb.ListRecentMatchHistoryParams{ProfileID: pMain.ProfileID, Limit: 30})
	if err != nil {
		t.Fatalf("ListRecentMatchHistory: %v", err)
	}
	if len(hist) != ranked.HistoryLimit {
		t.Fatalf("len(match_history) = %d, want %d", len(hist), ranked.HistoryLimit)
	}
	if hist[0].MatchUuid != "hist-match-23" || hist[19].MatchUuid != "hist-match-04" {
		t.Errorf("unexpected pruning window: newest=%s oldest=%s", hist[0].MatchUuid, hist[19].MatchUuid)
	}

	// Seed 12 human profiles with rating >= 1800 and 1 bot with rating 2500 -> only top 10 humans become Thách Đấu.
	nowUnix := time.Date(2026, 11, 2, 12, 0, 0, 0, time.UTC).Unix()
	err = q.InsertRankSeasonIfAbsent(ctx, sqlcdb.InsertRankSeasonIfAbsentParams{
		SeasonID: ranked.SeasonNumber(nowUnix),
		StartsAt: baseMS / 1000,
		EndsAt:   baseMS/1000 + ranked.SeasonSeconds,
	})
	if err != nil {
		t.Fatalf("InsertRankSeasonIfAbsent: %v", err)
	}
	seasonID := ranked.SeasonNumber(nowUnix)
	for i := 0; i < 12; i++ {
		prof := seedTestProfile(t, ctx, q, fmt.Sprintf("champ_%02d", i))
		rating := 2200 - i*20 // 2200 down to 1980 (all >= 1800)
		key := fmt.Sprintf("human:%d", prof.ProfileID)
		if err := q.EnsureRankEntry(ctx, sqlcdb.EnsureRankEntryParams{
			SeasonID:  seasonID,
			EntryKey:  key,
			ProfileID: prof.ProfileID,
			OwnerID:   0,
			IsBot:     false,
			ObjectID:  10000019,
			Rating:    int32(rating),
			UpdatedMs: nowUnix*1000 + int64(i),
			Data:      []byte(fmt.Sprintf(`{"name":%q}`, prof.Name)),
		}); err != nil {
			t.Fatalf("EnsureRankEntry champ_%02d: %v", i, err)
		}
	}
	// Bot above 1800 owned by pMain MUST NOT consume one of the 10 human Challenger slots.
	if err := q.EnsureRankEntry(ctx, sqlcdb.EnsureRankEntryParams{
		SeasonID:  seasonID,
		EntryKey:  fmt.Sprintf("bot:%d:999", pMain.ProfileID),
		ProfileID: 0,
		OwnerID:   pMain.ProfileID,
		IsBot:     true,
		ObjectID:  10000056,
		Rating:    2500,
		UpdatedMs: nowUnix * 1000,
		Data:      []byte(`{"name":"ApexBot"}`),
	}); err != nil {
		t.Fatalf("EnsureRankEntry bot: %v", err)
	}

	board, err := battle.GetLeaderboard(ctx, pool, pMain.ProfileID, nowUnix)
	if err != nil {
		t.Fatalf("GetLeaderboard: %v", err)
	}
	challengerCount := 0
	commanderCount := 0
	for _, row := range board {
		if row.IsBot {
			if row.Challenger || row.SectionName == "Thách Đấu" {
				t.Errorf("bot unexpectedly promoted to Challenger: %+v", row)
			}
			continue
		}
		if row.Challenger {
			challengerCount++
			if row.SectionName != "Thách Đấu" {
				t.Errorf("challenger row missing Thách Đấu label: %+v", row)
			}
		} else if row.Rating >= ranked.ChallengerMinRating {
			commanderCount++
			if row.SectionName != "Chỉ Huy" {
				t.Errorf("non-top-10 >=1800 human should remain Chỉ Huy, got %q", row.SectionName)
			}
		}
	}
	if challengerCount != 10 || commanderCount != 3 { // 2 excess champs + pMain (4450 rating after 23 wins!)
		t.Errorf("challengerCount=%d (want 10), commanderCount=%d (want 3)", challengerCount, commanderCount)
	}
}
