package httpserver_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/bangbang/server-go/internal/app/auth"
	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/domain/bots"
	"github.com/bangbang/server-go/internal/session"
	"github.com/bangbang/server-go/internal/store/postgres/pgtest"
	"github.com/bangbang/server-go/internal/store/postgres/sqlcdb"
	"github.com/bangbang/server-go/internal/transport/httpserver"
)

func TestBotsEndpointsAuthValidationAndPersistence(t *testing.T) {
	t.Parallel()
	pool, _ := pgtest.OpenTestDB(t)
	clk := clock.NewFake(time.Unix(1700000000, 0))
	cfg := auth.DefaultConfig()
	cfg.OnUserRegistered = func(ctx context.Context, q *sqlcdb.Queries, username string) error {
		pid, err := q.NextProfileID(ctx)
		if err != nil {
			return err
		}
		_, err = q.CreateProfile(ctx, sqlcdb.CreateProfileParams{
			ProfileID: pid,
			Username:  username,
			CharUuid:  "char-" + username,
			Name:      username,
			Level:     1,
			Sex:       1,
			Avatar:    2801001,
		})
		return err
	}
	authSvc := auth.NewService(pool, session.NewCache(), clk, cfg)
	mux := httpserver.NewMux(httpserver.Options{
		Pool:    pool,
		AuthSvc: authSvc,
		Clock:   clk,
	})

	// 1. Unauthenticated access must fail 401.
	req := httptest.NewRequest(http.MethodPost, "/api/bots/get", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated /api/bots/get status = %d, want 401", rec.Code)
	}

	req = httptest.NewRequest(http.MethodPost, "/api/bots/save", bytes.NewBufferString(`{"mode":"pk_robo"}`))
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated /api/bots/save status = %d, want 401", rec.Code)
	}

	// 2. Register user and capture session cookie.
	regBody := `{"username":"botowner","password":"password123"}`
	req = httptest.NewRequest(http.MethodPost, "/api/register", bytes.NewBufferString(regBody))
	req.Header.Set("Content-Type", "application/json")
	req.RemoteAddr = "127.0.0.1:12345"
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("register status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var sessionCookie *http.Cookie
	for _, c := range rec.Result().Cookies() {
		if c.Name == auth.CookieName {
			sessionCookie = c
			break
		}
	}
	if sessionCookie == nil {
		t.Fatal("missing session cookie after /api/register")
	}

	// 3. Authenticated /api/bots/get returns defaults + 24 modes + 91 AI tanks.
	req = httptest.NewRequest(http.MethodPost, "/api/bots/get", nil)
	req.AddCookie(sessionCookie)
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET default bots status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var getResp struct {
		OK      bool           `json:"ok"`
		Setup   bots.Setup     `json:"setup"`
		Modes   map[string]int `json:"modes"`
		AITanks []string       `json:"ai_tanks"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &getResp); err != nil {
		t.Fatalf("decode /api/bots/get response: %v", err)
	}
	if !getResp.OK || getResp.Setup.Mode != "pk_robo" || len(getResp.Modes) != 24 || len(getResp.AITanks) != 91 {
		t.Fatalf("unexpected /api/bots/get default payload: ok=%v mode=%q modes=%d tanks=%d",
			getResp.OK, getResp.Setup.Mode, len(getResp.Modes), len(getResp.AITanks))
	}

	// 4. Invalid save payload returns 400.
	req = httptest.NewRequest(http.MethodPost, "/api/bots/save", bytes.NewBufferString(`{"mode":"pk_robo","allies":[9],"enemies":[5],"bot_ai":"legacy"}`))
	req.AddCookie(sessionCookie)
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid /api/bots/save status = %d, want 400", rec.Code)
	}

	// 5. Valid save persists normalized custom setup and round-trips on real Postgres.
	savePayload := `{
		"mode":"test_desert",
		"allies":[1],
		"enemies":[2],
		"quanvu_execute_hint":true,
		"bot_guild":true,
		"bot_crystals":true,
		"bot_military":true,
		"bot_ai":"elite_v1"
	}`
	req = httptest.NewRequest(http.MethodPost, "/api/bots/save", bytes.NewBufferString(savePayload))
	req.AddCookie(sessionCookie)
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("valid /api/bots/save status = %d, body = %s", rec.Code, rec.Body.String())
	}

	req = httptest.NewRequest(http.MethodPost, "/api/bots/get", nil)
	req.AddCookie(sessionCookie)
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("roundtrip /api/bots/get status = %d", rec.Code)
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &getResp); err != nil {
		t.Fatalf("decode roundtrip response: %v", err)
	}
	if getResp.Setup.Mode != "test_desert" || !getResp.Setup.BotGuild || getResp.Setup.BotAIEnemies != bots.PolicyElite || len(getResp.Setup.Allies) != 0 || len(getResp.Setup.Enemies) != 5 {
		t.Fatalf("saved setup round-trip mismatch: %+v", getResp.Setup)
	}
	// Double-check ADR-0008: saved custom setup applies ONLY to custom/practice and never leaks to ranked.
	if rankedEff := bots.EffectiveRoomSetup(bots.RoomScopeRanked, 1000, getResp.Setup); rankedEff.BotGuild || rankedEff.Mode != "pk_robo" || rankedEff.BotAI != bots.PolicyLegacy {
		t.Fatalf("saved custom setup leaked into Ranked room: %+v", rankedEff)
	}

	// 6. Empty allies/enemies slices must serialize as JSON [] and NEVER null (www/bots.html reads .length).
	emptySlicePayload := `{"mode":"pk_robo","allies":[],"enemies":[5],"bot_ai":"legacy"}`
	req = httptest.NewRequest(http.MethodPost, "/api/bots/save", bytes.NewBufferString(emptySlicePayload))
	req.AddCookie(sessionCookie)
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("empty allies /api/bots/save status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if !bytes.Contains(rec.Body.Bytes(), []byte(`"allies":[]`)) {
		t.Fatalf("expected non-null empty JSON array \"allies\":[], got: %s", rec.Body.String())
	}
	req = httptest.NewRequest(http.MethodPost, "/api/bots/get", nil)
	req.AddCookie(sessionCookie)
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !bytes.Contains(rec.Body.Bytes(), []byte(`"allies":[]`)) {
		t.Fatalf("expected /api/bots/get to return \"allies\":[], got status=%d body=%s", rec.Code, rec.Body.String())
	}
}
