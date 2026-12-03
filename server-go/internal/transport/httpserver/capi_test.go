package httpserver_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/bangbang/server-go/internal/app/economy"
	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/domain/ranked"
	pgstore "github.com/bangbang/server-go/internal/store/postgres"
	"github.com/bangbang/server-go/internal/store/postgres/pgtest"
	"github.com/bangbang/server-go/internal/store/postgres/sqlcdb"
	"github.com/bangbang/server-go/internal/transport/httpserver"
)

func createHTTPTestProfile(t *testing.T, ctx context.Context, q *sqlcdb.Queries, username, charUUID, name string, tankID int32) sqlcdb.Profile {
	t.Helper()
	if _, err := q.CreateUser(ctx, sqlcdb.CreateUserParams{Username: username, PasswordHash: "h"}); err != nil {
		t.Fatalf("CreateUser(%s): %v", username, err)
	}
	pid, err := q.NextProfileID(ctx)
	if err != nil {
		t.Fatalf("NextProfileID: %v", err)
	}
	prof, err := q.CreateProfile(ctx, sqlcdb.CreateProfileParams{
		ProfileID:        pid,
		Username:         username,
		CharUuid:         charUUID,
		Name:             name,
		Level:            10,
		Sex:              1,
		Avatar:           2801001,
		InventorySlots:   90,
		SelectedTankUuid: charUUID + "-t1",
		TankID:           tankID,
		TankLevel:        3,
	})
	if err != nil {
		t.Fatalf("CreateProfile(%s): %v", username, err)
	}
	return prof
}

func doGETJSON(t *testing.T, h http.Handler, target string) map[string]any {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, target, nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET %s status = %d, body = %s", target, rec.Code, rec.Body.String())
	}
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("GET %s invalid JSON: %v (body=%s)", target, err, rec.Body.String())
	}
	return out
}

func TestMilitaryRankLeaderboardAndSelfRank(t *testing.T) {
	pool, _ := pgtest.OpenTestDB(t)
	cat := loadCatalogForHTTP(t)
	clk := clock.NewFake(time.Unix(1794000000, 0))
	ctx := context.Background()
	q := sqlcdb.New(pool)

	pA := createHTTPTestProfile(t, ctx, q, "mil_a", "uuid-mil-a", "Alpha", 10000001)
	pB := createHTTPTestProfile(t, ctx, q, "mil_b", "uuid-mil-b", "Bravo", 10000002)
	pC := createHTTPTestProfile(t, ctx, q, "mil_c", "uuid-mil-c", "Charlie", 10000003)
	pD := createHTTPTestProfile(t, ctx, q, "mil_d", "uuid-mil-d", "DeltaNoTank", 10000004)

	// pA: 2 tanks (lvl 3, lvl 2) => 2 + 1 = 3 stars, achieved at 2000ns
	for i, lvl := range []int16{3, 2} {
		if err := q.InsertGarageTank(ctx, sqlcdb.InsertGarageTankParams{
			ProfileID: pA.ProfileID,
			Ordinal:   int32(i),
			Uuid:      fmt.Sprintf("uuid-mil-a-t%d", i+1),
			TankID:    int32(10000001 + i),
			Level:     lvl,
		}); err != nil {
			t.Fatalf("InsertGarageTank pA: %v", err)
		}
	}
	if err := q.UpsertMilitaryRankStamp(ctx, sqlcdb.UpsertMilitaryRankStampParams{
		ProfileID:    pA.ProfileID,
		Stars:        3,
		AchievedAtNs: 2000,
	}); err != nil {
		t.Fatalf("UpsertMilitaryRankStamp pA: %v", err)
	}

	// pB: 1 tank (lvl 4) => 3 stars, achieved at 1000ns (earlier => ranks #1 ahead of pA)
	if err := q.InsertGarageTank(ctx, sqlcdb.InsertGarageTankParams{
		ProfileID:  pB.ProfileID,
		Ordinal:    0,
		Uuid:       "uuid-mil-b-t1",
		TankID:     10000002,
		Level:      4,
		ExternalID: 55,
		HaloID:     77,
	}); err != nil {
		t.Fatalf("InsertGarageTank pB: %v", err)
	}
	if err := q.UpsertMilitaryRankStamp(ctx, sqlcdb.UpsertMilitaryRankStampParams{
		ProfileID:    pB.ProfileID,
		Stars:        3,
		AchievedAtNs: 1000,
	}); err != nil {
		t.Fatalf("UpsertMilitaryRankStamp pB: %v", err)
	}

	// pC: 1 tank (lvl 2) => 1 star, stale stamp (stars=0) => treated as MaxInt64, ranks #3
	if err := q.InsertGarageTank(ctx, sqlcdb.InsertGarageTankParams{
		ProfileID: pC.ProfileID,
		Ordinal:   0,
		Uuid:      "uuid-mil-c-t1",
		TankID:    10000003,
		Level:     2,
	}); err != nil {
		t.Fatalf("InsertGarageTank pC: %v", err)
	}
	if err := q.UpsertMilitaryRankStamp(ctx, sqlcdb.UpsertMilitaryRankStampParams{
		ProfileID:    pC.ProfileID,
		Stars:        0,
		AchievedAtNs: 500,
	}); err != nil {
		t.Fatalf("UpsertMilitaryRankStamp pC: %v", err)
	}

	mux := httpserver.NewMux(httpserver.Options{Pool: pool, Catalog: cat, Clock: clk})

	// Page 0, limit 2
	page0 := doGETJSON(t, mux, "/capi/crankquery.php?rt=11&rd=0&p=0&limit=2")
	if got := int(page0["amount"].(float64)); got != 3 {
		t.Fatalf("amount = %d, want 3 (pD has no tanks)", got)
	}
	rank0 := page0["rank"].([]any)
	if len(rank0) != 2 {
		t.Fatalf("len(rank) = %d, want 2", len(rank0))
	}
	first := rank0[0].(map[string]any)
	second := rank0[1].(map[string]any)
	if first["char_uuid"] != "uuid-mil-b" || int(first["char_rank"].(float64)) != 1 || int(first["char_point"].(float64)) != 3 {
		t.Fatalf("rank[0] = %+v, want Bravo rank 1 stars 3", first)
	}
	if int(first["char_maintank"].(float64)) != 10000002 || int(first["char_maintank_l"].(float64)) != 4 ||
		int(first["char_maintank_e"].(float64)) != 55 || int(first["halo_id"].(float64)) != 77 {
		t.Fatalf("rank[0] tank fields mismatch: %+v", first)
	}
	wantBuild, _ := economy.BuildMilitaryRank(cat, 3)
	if first["military_name"] != wantBuild.Name {
		t.Fatalf("military_name = %v, want %q", first["military_name"], wantBuild.Name)
	}
	if second["char_uuid"] != "uuid-mil-a" || int(second["char_rank"].(float64)) != 2 {
		t.Fatalf("rank[1] = %+v, want Alpha rank 2", second)
	}

	// Page 1, limit 2
	page1 := doGETJSON(t, mux, "/capi/crankquery.php?rt=11&p=1&limit=2")
	rank1 := page1["rank"].([]any)
	if len(rank1) != 1 || rank1[0].(map[string]any)["char_uuid"] != "uuid-mil-c" || int(rank1[0].(map[string]any)["char_rank"].(float64)) != 3 {
		t.Fatalf("page1 rank = %+v, want Charlie rank 3", rank1)
	}

	// Out-of-range page must serialize [] not null
	pageEmpty := doGETJSON(t, mux, "/capi/crankquery.php?rt=11&p=5&limit=2")
	if arr, ok := pageEmpty["rank"].([]any); !ok || len(arr) != 0 {
		t.Fatalf("out-of-range rank = %#v, want empty []", pageEmpty["rank"])
	}

	// Invalid rd or non-integer page returns empty fallback
	if badRD := doGETJSON(t, mux, "/capi/crankquery.php?rt=11&rd=1"); int(badRD["amount"].(float64)) != 0 {
		t.Fatalf("rd=1 amount = %v, want 0", badRD["amount"])
	}
	if badP := doGETJSON(t, mux, "/capi/crankquery.php?rt=11&p=abc"); int(badP["amount"].(float64)) != 0 {
		t.Fatalf("p=abc amount = %v, want 0", badP["amount"])
	}

	// Self-rank for Alpha (rank 2) and DeltaNoTank (rank 0)
	selfA := doGETJSON(t, mux, "/capi/ccharrankquery.php?rt=11&char=uuid-mil-a")
	if int(selfA["today_rank"].(float64)) != 2 || int(selfA["total_rank"].(float64)) != 2 || int(selfA["yestoday_rank"].(float64)) != 0 {
		t.Fatalf("selfA = %+v, want today=2,yestoday=0,total=2", selfA)
	}
	selfD := doGETJSON(t, mux, fmt.Sprintf("/capi/ccharrankquery.php?rt=11&char=%d", pD.ProfileID))
	if int(selfD["total_rank"].(float64)) != 0 {
		t.Fatalf("selfD = %+v, want total_rank=0", selfD)
	}
}

func TestRankedELOLeaderboardChallengerAndStatus(t *testing.T) {
	pool, _ := pgtest.OpenTestDB(t)
	cat := loadCatalogForHTTP(t)
	clk := clock.NewFake(time.Unix(ranked.AnchorUnix+3600, 0))
	ctx := context.Background()
	q := sqlcdb.New(pool)

	// Create 11 human profiles with ratings 1900, 1890, ..., 1800
	humans := make([]sqlcdb.Profile, 11)
	for i := 0; i < 11; i++ {
		humans[i] = createHTTPTestProfile(
			t, ctx, q,
			fmt.Sprintf("elo_u%02d", i+1),
			fmt.Sprintf("uuid-elo-%02d", i+1),
			fmt.Sprintf("Player%02d", i+1),
			int32(10000001+i),
		)
	}

	var seasonID int32
	if err := pgstore.WithTx(ctx, pool, func(ctx context.Context, txq *sqlcdb.Queries) error {
		sid := ranked.SeasonNumber(clk.Now().Unix())
		sAt, eAt := ranked.SeasonBounds(sid)
		if err := txq.InsertRankSeasonIfAbsent(ctx, sqlcdb.InsertRankSeasonIfAbsentParams{
			SeasonID: sid,
			StartsAt: sAt,
			EndsAt:   eAt,
		}); err != nil {
			return err
		}
		seasonID = sid
		for i, p := range humans {
			rating := int32(1900 - i*10)
			data, _ := json.Marshal(map[string]any{"name": p.Name, "tank_id": p.TankID})
			if err := txq.EnsureRankEntry(ctx, sqlcdb.EnsureRankEntryParams{
				SeasonID:  sid,
				EntryKey:  fmt.Sprintf("human:%d", p.ProfileID),
				ProfileID: p.ProfileID,
				OwnerID:   p.ProfileID,
				IsBot:     false,
				ObjectID:  0,
				Rating:    rating,
				UpdatedMs: int64(1000 + i),
				Data:      data,
			}); err != nil {
				return err
			}
		}
		// Add a virtual ranked bot owned by humans[0] with rating 1855 (must be private to humans[0] and never Challenger)
		botData, _ := json.Marshal(map[string]any{"name": "Bot2", "tank_id": 10000002})
		if err := txq.EnsureRankEntry(ctx, sqlcdb.EnsureRankEntryParams{
			SeasonID:  sid,
			EntryKey:  fmt.Sprintf("bot:%d:2", humans[0].ProfileID),
			ProfileID: 0,
			OwnerID:   humans[0].ProfileID,
			IsBot:     true,
			ObjectID:  2,
			Rating:    1855,
			UpdatedMs: 1005,
			Data:      botData,
		}); err != nil {
			return err
		}
		_, err := txq.InsertMatchHistoryIfAbsent(ctx, sqlcdb.InsertMatchHistoryIfAbsentParams{
			ProfileID: humans[0].ProfileID,
			MatchUuid: "match-hist-1",
			SeasonID:  sid,
			EndedMs:   clk.Now().UnixMilli(),
			Ranked:    true,
			Summary:   []byte(`{"match_uuid":"match-hist-1","ranked":true,"delta":150}`),
		})
		return err
	}); err != nil {
		t.Fatalf("seed ranked data: %v", err)
	}

	mux := httpserver.NewMux(httpserver.Options{Pool: pool, Catalog: cat, Clock: clk})

	// 1. crankquery.php?rt=4 for humans[0] includes their private bot (12 entries total)
	lb0 := doGETJSON(t, mux, "/capi/crankquery.php?rt=4&char=uuid-elo-01&p=0&limit=12")
	if int(lb0["amount"].(float64)) != 12 || int(lb0["season_id"].(float64)) != int(seasonID) {
		t.Fatalf("lb0 header = %+v, want amount=12 season=%d", lb0, seasonID)
	}
	rows0 := lb0["rank"].([]any)
	var sawBot, saw11thNonChallenger bool
	for _, raw := range rows0 {
		r := raw.(map[string]any)
		if r["is_bot"].(bool) {
			sawBot = true
			if r["challenger"].(bool) {
				t.Fatalf("bot must never be challenger: %+v", r)
			}
			if int(r["char_avatar"].(float64)) != 2801001 {
				t.Fatalf("bot char_avatar = %v, want 2801001", r["char_avatar"])
			}
		}
		if r["char_uuid"] == "uuid-elo-11" {
			saw11thNonChallenger = !r["challenger"].(bool) && r["rank_name"] == "Chỉ Huy"
		}
	}
	if !sawBot || !saw11thNonChallenger {
		t.Fatalf("sawBot=%v saw11thNonChallenger=%v", sawBot, saw11thNonChallenger)
	}

	// 2. crankquery.php?rt=4 for humans[1] hides humans[0]'s private bot (11 entries)
	lb1 := doGETJSON(t, mux, "/capi/crankquery.php?rt=4&char=uuid-elo-02&p=0&limit=20")
	if int(lb1["amount"].(float64)) != 11 {
		t.Fatalf("lb1 amount = %v, want 11", lb1["amount"])
	}

	// 3. cchallengerankquery.php returns top 10 human commanders
	chal := doGETJSON(t, mux, "/capi/cchallengerankquery.php")
	if int(chal["amount"].(float64)) != 10 {
		t.Fatalf("challenger amount = %v, want 10", chal["amount"])
	}
	for _, raw := range chal["datas"].([]any) {
		r := raw.(map[string]any)
		if !r["challenger"].(bool) || r["rank_name"] != "Thách Đấu" {
			t.Fatalf("challenger row mismatch: %+v", r)
		}
	}

	// 4. ccharrankquery.php?rt=4 self-rank
	self0 := doGETJSON(t, mux, "/capi/ccharrankquery.php?rt=4&char=uuid-elo-01")
	if int(self0["total_rank"].(float64)) != 1 || int(self0["today_rank"].(float64)) != 0 || int(self0["yestoday_rank"].(float64)) != 0 {
		t.Fatalf("self0 = %+v, want total=1,today=0,yestoday=0", self0)
	}

	// 5. crankstatus.php
	st := doGETJSON(t, mux, "/capi/crankstatus.php?char=uuid-elo-01")
	if int(st["rating"].(float64)) != 1900 || int(st["rank"].(float64)) != 1 || !st["challenger"].(bool) {
		t.Fatalf("status rating/rank mismatch: %+v", st)
	}
	seasonObj := st["season"].(map[string]any)
	if int(seasonObj["id"].(float64)) != int(seasonID) {
		t.Fatalf("season.id = %v, want %d", seasonObj["id"], seasonID)
	}
	if hist := st["history"].([]any); len(hist) != 1 {
		t.Fatalf("len(history) = %d, want 1", len(hist))
	}
	rules := st["rules"].(map[string]any)
	if int(rules["win"].(float64)) != 150 || int(rules["loss"].(float64)) != -15 || int(rules["initial"].(float64)) != 1000 {
		t.Fatalf("rules mismatch: %+v", rules)
	}

	// 6. crankstatus.php unknown character
	stMissing := doGETJSON(t, mux, "/capi/crankstatus.php?char=missing-char")
	if stMissing["error"] != "Không tìm thấy nhân vật." {
		t.Fatalf("missing crankstatus = %+v", stMissing)
	}
}

type queryCountTracer struct {
	queries atomic.Int64
}

func (q *queryCountTracer) TraceQueryStart(ctx context.Context, _ *pgx.Conn, _ pgx.TraceQueryStartData) context.Context {
	q.queries.Add(1)
	return ctx
}

func (q *queryCountTracer) TraceQueryEnd(_ context.Context, _ *pgx.Conn, _ pgx.TraceQueryEndData) {}

func TestCAPIMilitaryRankIndexAndSingleflightCache(t *testing.T) {
	basePool, dbURL := pgtest.OpenTestDB(t)
	_ = basePool
	cat := loadCatalogForHTTP(t)
	clk := clock.NewFake(time.Unix(ranked.AnchorUnix+3600, 0))
	ctx := context.Background()

	tracer := &queryCountTracer{}
	pcfg, err := pgxpool.ParseConfig(dbURL)
	if err != nil {
		t.Fatalf("ParseConfig: %v", err)
	}
	pcfg.ConnConfig.Tracer = tracer
	tracedPool, err := pgxpool.NewWithConfig(ctx, pcfg)
	if err != nil {
		t.Fatalf("NewWithConfig: %v", err)
	}
	defer tracedPool.Close()

	q := sqlcdb.New(tracedPool)
	for i := 0; i < 5; i++ {
		p := createHTTPTestProfile(t, ctx, q, fmt.Sprintf("sf_u%d", i), fmt.Sprintf("uuid-sf-%d", i), fmt.Sprintf("SF%d", i), 10000001)
		if err := q.InsertGarageTank(ctx, sqlcdb.InsertGarageTankParams{
			ProfileID: p.ProfileID, Ordinal: 0, Uuid: fmt.Sprintf("uuid-sf-t%d", i), TankID: 10000001, Level: int16(2 + i),
		}); err != nil {
			t.Fatalf("InsertGarageTank: %v", err)
		}
		if err := q.UpsertMilitaryRankStamp(ctx, sqlcdb.UpsertMilitaryRankStampParams{
			ProfileID: p.ProfileID, Stars: int32(1 + i), AchievedAtNs: int64(1000 + i),
		}); err != nil {
			t.Fatalf("UpsertMilitaryRankStamp: %v", err)
		}
	}

	// Verify idx_military_rank_leaderboard exists and is chosen by planner when seqscan is off.
	tx, err := tracedPool.Begin(ctx)
	if err != nil {
		t.Fatalf("Begin: %v", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, "SET LOCAL enable_seqscan = off"); err != nil {
		t.Fatalf("SET LOCAL: %v", err)
	}
	var planJSON string
	if err := tx.QueryRow(ctx, `
		EXPLAIN (FORMAT JSON)
		SELECT m.profile_id, m.stars, m.achieved_at_ns
		FROM military_rank_stamps m
		ORDER BY m.stars DESC, m.achieved_at_ns ASC, m.profile_id ASC
		LIMIT 10 OFFSET 0
	`).Scan(&planJSON); err != nil {
		t.Fatalf("EXPLAIN: %v", err)
	}
	if !containsString(planJSON, "idx_military_rank_leaderboard") {
		t.Fatalf("expected EXPLAIN plan to use idx_military_rank_leaderboard, got: %s", planJSON)
	}
	_ = tx.Rollback(ctx)

	mux := httpserver.NewMux(httpserver.Options{Pool: tracedPool, Catalog: cat, Clock: clk})

	// 100 concurrent requests on cold cache must coalesce via singleflight into 1 SQL query.
	before := tracer.queries.Load()
	var wg sync.WaitGroup
	for i := 0; i < 100; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			req := httptest.NewRequest(http.MethodGet, "/capi/crankquery.php?rt=11&p=0&limit=10", nil)
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Errorf("status = %d", rec.Code)
			}
		}()
	}
	wg.Wait()
	afterBurst := tracer.queries.Load()
	if diff := afterBurst - before; diff != 1 {
		t.Fatalf("expected 1 SQL query for 100 concurrent singleflight requests, got %d", diff)
	}

	// Subsequent hit within 20s TTL must issue 0 SQL queries and complete < 1ms.
	t0 := time.Now()
	hit := doGETJSON(t, mux, "/capi/crankquery.php?rt=11&p=0&limit=10")
	elapsed := time.Since(t0)
	if int(hit["amount"].(float64)) != 5 {
		t.Fatalf("hit amount = %v, want 5", hit["amount"])
	}
	if got := tracer.queries.Load() - afterBurst; got != 0 {
		t.Fatalf("expected 0 SQL queries on cache hit, got %d", got)
	}
	if elapsed > 5*time.Millisecond {
		t.Fatalf("cache hit took %v, expected < 5ms", elapsed)
	}

	// Advance fake clock past 20s TTL -> refreshes with 1 SQL query.
	clk.Advance(21 * time.Second)
	_ = doGETJSON(t, mux, "/capi/crankquery.php?rt=11&p=0&limit=10")
	if got := tracer.queries.Load() - afterBurst; got != 1 {
		t.Fatalf("expected 1 SQL query after TTL expiry, got %d", got)
	}
}

func containsString(haystack, needle string) bool {
	return len(needle) == 0 || (len(haystack) >= len(needle) && func() bool {
		for i := 0; i <= len(haystack)-len(needle); i++ {
			if haystack[i:i+len(needle)] == needle {
				return true
			}
		}
		return false
	}())
}

func TestRankedELOLeaderboardIncludesUnplayedProfilesAndFields(t *testing.T) {
	pool, _ := pgtest.OpenTestDB(t)
	cat := loadCatalogForHTTP(t)
	clk := clock.NewFake(time.Unix(ranked.AnchorUnix+3600, 0))
	ctx := context.Background()
	q := sqlcdb.New(pool)

	pChamp := createHTTPTestProfile(t, ctx, q, "elo_champ", "uuid-elo-champ", "Champ", 10000030)
	pUnplayedHi := createHTTPTestProfile(t, ctx, q, "elo_hi", "uuid-elo-hi", "UnplayedHi", 10000001)
	pUnplayedLo := createHTTPTestProfile(t, ctx, q, "elo_lo", "uuid-elo-lo", "UnplayedLo", 10000002)

	// Update levels and VIP stats directly so tie-break (level DESC) and VIP fields are exercised.
	if _, err := pool.Exec(ctx, `UPDATE profiles SET level = 30, vip_expires_at = 1800000000, vip_points = 500 WHERE profile_id = $1`, pChamp.ProfileID); err != nil {
		t.Fatalf("update pChamp: %v", err)
	}
	if _, err := pool.Exec(ctx, `UPDATE profiles SET level = 25, vip_expires_at = 1800001234, vip_points = 120 WHERE profile_id = $1`, pUnplayedHi.ProfileID); err != nil {
		t.Fatalf("update pUnplayedHi: %v", err)
	}
	if _, err := pool.Exec(ctx, `UPDATE profiles SET level = 5 WHERE profile_id = $1`, pUnplayedLo.ProfileID); err != nil {
		t.Fatalf("update pUnplayedLo: %v", err)
	}

	// Give pChamp a guild team and an active booster for ChallengerRow testing.
	g, err := q.CreateGuild(ctx, sqlcdb.CreateGuildParams{
		Name: "GUILD_RANK", Level: 5, LeaderProfileID: pChamp.ProfileID, CreatedAtSec: 1700000000, ResearchJson: []byte("{}"),
	})
	if err != nil {
		t.Fatalf("CreateGuild: %v", err)
	}
	team, err := q.CreateGuildTeam(ctx, sqlcdb.CreateGuildTeamParams{
		GuildID: g.ID, Name: "TeamChamp", LeaderProfileID: pChamp.ProfileID, CreatedAtSec: 1700000000, Level: 3,
	})
	if err != nil {
		t.Fatalf("CreateGuildTeam: %v", err)
	}
	if err := q.UpsertGuildMember(ctx, sqlcdb.UpsertGuildMemberParams{
		ProfileID: pChamp.ProfileID, GuildID: g.ID, TeamID: team.ID, JoinedAtSec: 1700000000,
	}); err != nil {
		t.Fatalf("UpsertGuildMember: %v", err)
	}
	if err := q.InsertInventoryItem(ctx, sqlcdb.InsertInventoryItemParams{
		ProfileID: pChamp.ProfileID, Container: 5, Uuid: "boost-champ-1", TemplateID: 4441011, Count: 1,
		Level: 7, UpLevel: 30, Rank: 19, UpCost: 11, RankCost: 22, SlotNo: 0,
	}); err != nil {
		t.Fatalf("InsertInventoryItem: %v", err)
	}
	if err := q.UpsertBoosterProfile(ctx, sqlcdb.UpsertBoosterProfileParams{
		ProfileID: pChamp.ProfileID, StarterReceived: true, ActiveUuid: "boost-champ-1",
	}); err != nil {
		t.Fatalf("UpsertBoosterProfile: %v", err)
	}

	sid := ranked.SeasonNumber(clk.Now().Unix())
	sAt, eAt := ranked.SeasonBounds(sid)
	if err := q.InsertRankSeasonIfAbsent(ctx, sqlcdb.InsertRankSeasonIfAbsentParams{
		SeasonID: sid, StartsAt: sAt, EndsAt: eAt,
	}); err != nil {
		t.Fatalf("InsertRankSeasonIfAbsent: %v", err)
	}
	if err := q.EnsureRankEntry(ctx, sqlcdb.EnsureRankEntryParams{
		SeasonID: sid, EntryKey: fmt.Sprintf("human:%d", pChamp.ProfileID),
		ProfileID: pChamp.ProfileID, OwnerID: pChamp.ProfileID, Rating: 1850, UpdatedMs: 1000, Data: []byte(`{}`),
	}); err != nil {
		t.Fatalf("EnsureRankEntry: %v", err)
	}

	mux := httpserver.NewMux(httpserver.Options{Pool: pool, Catalog: cat, Clock: clk, DisableLeaderboardCache: true})

	lb := doGETJSON(t, mux, "/capi/crankquery.php?rt=4&p=0&limit=10")
	if int(lb["amount"].(float64)) != 3 {
		t.Fatalf("amount = %v, want 3 (all profiles included)", lb["amount"])
	}
	rows := lb["rank"].([]any)
	if len(rows) != 3 {
		t.Fatalf("len(rank) = %d, want 3", len(rows))
	}
	r0 := rows[0].(map[string]any)
	r1 := rows[1].(map[string]any)
	r2 := rows[2].(map[string]any)

	if r0["char_uuid"] != "uuid-elo-champ" || int(r0["char_rank"].(float64)) != 1 || int(r0["char_point"].(float64)) != 1850 {
		t.Fatalf("row0 mismatch: %+v", r0)
	}
	if r0["char_teamname"] != "TeamChamp" || int(r0["char_vippoint"].(float64)) != 500 || int64(r0["char_vip_time"].(float64)) != 1800000000 {
		t.Fatalf("row0 team/vip fields mismatch: %+v", r0)
	}
	if r1["char_uuid"] != "uuid-elo-hi" || int(r1["char_rank"].(float64)) != 2 || int(r1["char_point"].(float64)) != 1000 || r1["rank_name"] != "Đồng I" {
		t.Fatalf("row1 unplayed high-level mismatch: %+v", r1)
	}
	if r2["char_uuid"] != "uuid-elo-lo" || int(r2["char_rank"].(float64)) != 3 || int(r2["char_point"].(float64)) != 1000 {
		t.Fatalf("row2 unplayed low-level mismatch: %+v", r2)
	}

	selfHi := doGETJSON(t, mux, "/capi/ccharrankquery.php?rt=4&char=uuid-elo-hi")
	if int(selfHi["total_rank"].(float64)) != 2 {
		t.Fatalf("selfHi total_rank = %v, want 2", selfHi["total_rank"])
	}

	// Challenge rank query must return camelCase ChallengeRankData fields and respect pagination.
	chal := doGETJSON(t, mux, "/capi/cchallengerankquery.php?p=0&li=10")
	if int(chal["amount"].(float64)) != 1 {
		t.Fatalf("chal amount = %v, want 1", chal["amount"])
	}
	datas := chal["datas"].([]any)
	if len(datas) != 1 {
		t.Fatalf("len(datas) = %d, want 1", len(datas))
	}
	c0 := datas[0].(map[string]any)
	if c0["charUuid"] != "uuid-elo-champ" || c0["charName"] != "Champ" || int(c0["rank"].(float64)) != 1 ||
		int(c0["charAtk"].(float64)) != 1850 || int(c0["boosterItemId"].(float64)) != 4441011 ||
		int(c0["boosterRank"].(float64)) != 19 || int(c0["boosterUplevel"].(float64)) != 30 ||
		int(c0["charVippoint"].(float64)) != 500 || int64(c0["charViptime"].(float64)) != 1800000000 {
		t.Fatalf("challenger camelCase payload mismatch: %+v", c0)
	}

	chalPage2 := doGETJSON(t, mux, "/capi/cchallengerankquery.php?p=1&li=10")
	if int(chalPage2["amount"].(float64)) != 1 || len(chalPage2["datas"].([]any)) != 0 {
		t.Fatalf("chal page 2 = %+v, want amount=1 datas=[]", chalPage2)
	}
}

func TestTankAndHelperLeaderboards(t *testing.T) {
	pool, _ := pgtest.OpenTestDB(t)
	cat := loadCatalogForHTTP(t)
	clk := clock.NewFake(time.Unix(ranked.AnchorUnix+3600, 0))
	ctx := context.Background()
	q := sqlcdb.New(pool)

	p1 := createHTTPTestProfile(t, ctx, q, "th_u1", "uuid-th-1", "UserOne", 10000001)
	p2 := createHTTPTestProfile(t, ctx, q, "th_u2", "uuid-th-2", "UserTwo", 10000002)
	if _, err := pool.Exec(ctx, `UPDATE profiles SET vip_expires_at = 1800000555, vip_points = 333 WHERE profile_id = $1`, p1.ProfileID); err != nil {
		t.Fatalf("update p1 vip: %v", err)
	}

	// Tank 10000001: p2 has higher level (8 vs 5) with prof_val=0 -> p2 ranks #1.
	// Tank 10000008: p1 has prof_val=150 -> p1 ranks #1.
	for _, tc := range []sqlcdb.InsertGarageTankParams{
		{ProfileID: p1.ProfileID, Ordinal: 0, Uuid: "t-p1-1", TankID: 10000001, Level: 5, StthLevel: 1, ExternalID: 123, HaloID: 77, ProfVal: 0},
		{ProfileID: p1.ProfileID, Ordinal: 1, Uuid: "t-p1-8", TankID: 10000008, Level: 6, StthLevel: 2, ExternalID: 143, HaloID: 0, ProfVal: 150},
		{ProfileID: p2.ProfileID, Ordinal: 0, Uuid: "t-p2-1", TankID: 10000001, Level: 8, StthLevel: 3, ExternalID: 124, HaloID: 88, ProfVal: 0},
	} {
		if err := q.InsertGarageTank(ctx, tc); err != nil {
			t.Fatalf("InsertGarageTank: %v", err)
		}
	}

	// Boosters in container=5: p1 has rank=10, up=5, lvl=3 (score=1053); p2 has rank=19, up=30, lvl=7 (score=2207) -> p2 #1.
	if err := q.InsertInventoryItem(ctx, sqlcdb.InsertInventoryItemParams{
		ProfileID: p1.ProfileID, Container: 5, Uuid: "b-p1", TemplateID: 4441011, Count: 1,
		Rank: 10, UpLevel: 5, Level: 3, RankCost: 1, UpCost: 2, SlotNo: 0,
	}); err != nil {
		t.Fatalf("InsertInventoryItem p1: %v", err)
	}
	if err := q.InsertInventoryItem(ctx, sqlcdb.InsertInventoryItemParams{
		ProfileID: p2.ProfileID, Container: 5, Uuid: "b-p2", TemplateID: 4441012, Count: 1,
		Rank: 19, UpLevel: 30, Level: 7, RankCost: 3, UpCost: 4, SlotNo: 0,
	}); err != nil {
		t.Fatalf("InsertInventoryItem p2: %v", err)
	}

	mux := httpserver.NewMux(httpserver.Options{Pool: pool, Catalog: cat, Clock: clk, DisableLeaderboardCache: true})

	// 1. ctoppowertanklist.php returns JSON array with top owner per tank_id.
	reqTop := httptest.NewRequest(http.MethodGet, "/capi/ctoppowertanklist.php", nil)
	recTop := httptest.NewRecorder()
	mux.ServeHTTP(recTop, reqTop)
	if recTop.Code != http.StatusOK {
		t.Fatalf("ctoppowertanklist status = %d", recTop.Code)
	}
	var topList []map[string]any
	if err := json.Unmarshal(recTop.Body.Bytes(), &topList); err != nil {
		t.Fatalf("ctoppowertanklist json: %v (%s)", err, recTop.Body.String())
	}
	if len(topList) != 2 {
		t.Fatalf("len(topList) = %d, want 2", len(topList))
	}
	byTank := map[int]map[string]any{}
	for _, item := range topList {
		byTank[int(item["char_maintank"].(float64))] = item
	}
	if byTank[10000001]["char_uuid"] != "uuid-th-2" || int(byTank[10000001]["external_id"].(float64)) != 124 || int(byTank[10000001]["halo_id"].(float64)) != 88 {
		t.Fatalf("top tank 10000001 mismatch: %+v", byTank[10000001])
	}
	if byTank[10000008]["char_uuid"] != "uuid-th-1" || int(byTank[10000008]["char_vippoints"].(float64)) != 333 || int64(byTank[10000008]["char_viptime"].(float64)) != 1800000555 {
		t.Fatalf("top tank 10000008 mismatch: %+v", byTank[10000008])
	}

	// 2. rt=10 tank leaderboard & self-rank
	tankLB := doGETJSON(t, mux, "/capi/crankquery.php?rt=10&rd=0&p=0&limit=10&tid=10000001")
	if int(tankLB["amount"].(float64)) != 2 {
		t.Fatalf("tankLB amount = %v, want 2", tankLB["amount"])
	}
	tRows := tankLB["rank"].([]any)
	t0 := tRows[0].(map[string]any)
	t1 := tRows[1].(map[string]any)
	if t0["char_uuid"] != "uuid-th-2" || int(t0["char_rank"].(float64)) != 1 || int(t0["tank_lv"].(float64)) != 8 || int(t0["tank_hplv"].(float64)) != 3 {
		t.Fatalf("tank row0 mismatch: %+v", t0)
	}
	if t1["char_uuid"] != "uuid-th-1" || int(t1["char_rank"].(float64)) != 2 || int(t1["char_vippoint"].(float64)) != 333 {
		t.Fatalf("tank row1 mismatch: %+v", t1)
	}

	selfTank := doGETJSON(t, mux, "/capi/ccharrankquery.php?rt=10&char=uuid-th-1&ti=10000001")
	if int(selfTank["total_rank"].(float64)) != 2 || int(selfTank["today_rank"].(float64)) != 2 {
		t.Fatalf("selfTank = %+v, want rank 2", selfTank)
	}
	selfTankMiss := doGETJSON(t, mux, "/capi/ccharrankquery.php?rt=10&char=uuid-th-2&ti=10000008")
	if int(selfTankMiss["total_rank"].(float64)) != 0 {
		t.Fatalf("selfTankMiss = %+v, want 0", selfTankMiss)
	}

	// 3. rt=6 helper leaderboard
	helperLB := doGETJSON(t, mux, "/capi/crankquery.php?rt=6&rd=0&p=0&limit=10")
	if int(helperLB["amount"].(float64)) != 2 {
		t.Fatalf("helperLB amount = %v, want 2", helperLB["amount"])
	}
	hRows := helperLB["rank"].([]any)
	h0 := hRows[0].(map[string]any)
	h1 := hRows[1].(map[string]any)
	if h0["char_uuid"] != "uuid-th-2" || int(h0["char_rank"].(float64)) != 1 || int(h0["char_point"].(float64)) != 2207 ||
		int(h0["char_booster_id"].(float64)) != 4441012 || h0["char_booster_uid"] != "b-p2" {
		t.Fatalf("helper row0 mismatch: %+v", h0)
	}
	if h1["char_uuid"] != "uuid-th-1" || int(h1["char_rank"].(float64)) != 2 || int(h1["char_point"].(float64)) != 1053 ||
		int(h1["char_vippoint"].(float64)) != 333 {
		t.Fatalf("helper row1 mismatch: %+v", h1)
	}
}
