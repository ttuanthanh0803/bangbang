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
