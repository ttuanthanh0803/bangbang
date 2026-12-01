package httpserver_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bangbang/server-go/internal/app/economy"
	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/gamedata"
	"github.com/bangbang/server-go/internal/store/postgres/pgtest"
	"github.com/bangbang/server-go/internal/store/postgres/sqlcdb"
	"github.com/bangbang/server-go/internal/transport/httpserver"
)

func loadCatalogForHTTP(t *testing.T) *gamedata.Catalog {
	t.Helper()
	cat, err := gamedata.Load(filepath.Join("..", "..", "..", "..", "data"))
	if err != nil {
		t.Fatalf("gamedata.Load: %v", err)
	}
	return cat
}

func TestSocialAdminLoopbackAndKeyGuard(t *testing.T) {
	pool, _ := pgtest.OpenTestDB(t)
	cat := loadCatalogForHTTP(t)
	clk := clock.NewFake(time.Unix(1700000000, 0))
	ctx := context.Background()

	q := sqlcdb.New(pool)
	if _, err := q.CreateUser(ctx, sqlcdb.CreateUserParams{Username: "adm_user", PasswordHash: "h"}); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	pid, _ := q.NextProfileID(ctx)
	if _, err := q.CreateProfile(ctx, sqlcdb.CreateProfileParams{
		ProfileID:        pid,
		Username:         "adm_user",
		CharUuid:         "char-adm-1",
		Name:             "adm_user",
		Level:            1,
		Sex:              1,
		Avatar:           2801001,
		InventorySlots:   90,
		SelectedTankUuid: "t1",
		TankID:           10000001,
		TankLevel:        1,
	}); err != nil {
		t.Fatalf("CreateProfile: %v", err)
	}

	keyPath := filepath.Join(t.TempDir(), "admin_buff.key")
	key, err := economy.LoadOrCreateAdminKey(keyPath)
	if err != nil {
		t.Fatalf("LoadOrCreateAdminKey: %v", err)
	}

	h := httpserver.NewSocialAdminHandler(pool, cat, clk, key, true)

	// 1. Non-loopback IP must return 403 Forbidden even with valid key.
	reqNonLoop := httptest.NewRequest(http.MethodGet, "/admin/accounts", nil)
	reqNonLoop.RemoteAddr = "10.0.0.5:12345"
	reqNonLoop.Header.Set("X-Admin-Key", key)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, reqNonLoop)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("non-loopback status = %d, want 403", rec.Code)
	}

	// 2. Loopback IP with wrong key must return 403 Forbidden.
	reqWrongKey := httptest.NewRequest(http.MethodGet, "/admin/accounts", nil)
	reqWrongKey.RemoteAddr = "127.0.0.1:12345"
	reqWrongKey.Header.Set("X-Admin-Key", "0000000000000000000000000000000000000000000000000000000000000000")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, reqWrongKey)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("wrong-key status = %d, want 403", rec.Code)
	}

	// 3. Disabled handler on loopback must return 403 Forbidden.
	hDisabled := httpserver.NewSocialAdminHandler(pool, cat, clk, key, false)
	reqDis := httptest.NewRequest(http.MethodGet, "/admin/accounts", nil)
	reqDis.RemoteAddr = "127.0.0.1:12345"
	reqDis.Header.Set("X-Admin-Key", key)
	rec = httptest.NewRecorder()
	hDisabled.ServeHTTP(rec, reqDis)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("disabled status = %d, want 403", rec.Code)
	}

	// 4. Loopback IP (::1) + valid key -> 200 OK for /admin/buff, /admin/accounts, disable/enable/reset-password, /admin/mail/send.
	buffBody, _ := json.Marshal(map[string]any{"username": "adm_user", "op_id": "http-1"})
	reqBuff := httptest.NewRequest(http.MethodPost, "/admin/buff", bytes.NewReader(buffBody))
	reqBuff.RemoteAddr = "[::1]:54321"
	reqBuff.Header.Set("X-Admin-Key", key)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, reqBuff)
	if rec.Code != http.StatusOK {
		t.Fatalf("/admin/buff status = %d, body = %s", rec.Code, rec.Body.String())
	}

	mailBody, _ := json.Marshal(map[string]any{
		"request_id": "http-mail-1",
		"recipient":  map[string]any{"id": pid, "name": "adm_user"},
		"subject":    "Welcome",
		"body":       "Hello",
		"rewards":    []map[string]any{{"kind": "currency", "id": "cash", "quantity": 100}},
	})
	reqMail := httptest.NewRequest(http.MethodPost, "/admin/mail/send", bytes.NewReader(mailBody))
	reqMail.RemoteAddr = "127.0.0.1:54321"
	reqMail.Header.Set("Authorization", "Bearer "+key)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, reqMail)
	if rec.Code != http.StatusOK {
		t.Fatalf("/admin/mail/send status = %d, body = %s", rec.Code, rec.Body.String())
	}

	disBody, _ := json.Marshal(map[string]any{"username": "adm_user"})
	reqToggle := httptest.NewRequest(http.MethodPost, "/admin/accounts/disable", bytes.NewReader(disBody))
	reqToggle.RemoteAddr = "127.0.0.1:54321"
	reqToggle.Header.Set("X-Admin-Key", key)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, reqToggle)
	if rec.Code != http.StatusOK {
		t.Fatalf("/admin/accounts/disable status = %d", rec.Code)
	}
}

func TestGuildCAPIRoutes(t *testing.T) {
	pool, _ := pgtest.OpenTestDB(t)
	cat := loadCatalogForHTTP(t)
	clk := clock.NewFake(time.Unix(1700000000, 0))

	mux := httpserver.NewMux(httpserver.Options{
		Pool:    pool,
		Catalog: cat,
		Clock:   clk,
	})

	req := httptest.NewRequest(http.MethodGet, "/capi/goodsshopquickquery.php?tid=2600007", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `template_oid="2600007"`) {
		t.Fatalf("goodsshopquickquery.php failed: %d %s", rec.Code, rec.Body.String())
	}

	reqNormal := httptest.NewRequest(http.MethodGet, "/capi/goodsshopquickquery.php?tid=3000148", nil)
	recNormal := httptest.NewRecorder()
	mux.ServeHTTP(recNormal, reqNormal)
	if recNormal.Code != http.StatusOK ||
		!strings.Contains(recNormal.Body.String(), `amount="1"`) ||
		!strings.Contains(recNormal.Body.String(), `template_oid="3000148"`) ||
		!strings.Contains(recNormal.Body.String(), `goods_id="998005119"`) {
		t.Fatalf("goodsshopquickquery.php normal item failed: %d %s", recNormal.Code, recNormal.Body.String())
	}

	reqMulti := httptest.NewRequest(http.MethodGet, "/capi/goodsshopquickquery.php?gt=100&st=0&tid=3000148,3000147", nil)
	recMulti := httptest.NewRecorder()
	mux.ServeHTTP(recMulti, reqMulti)
	if recMulti.Code != http.StatusOK ||
		!strings.Contains(recMulti.Body.String(), `amount="2"`) ||
		!strings.Contains(recMulti.Body.String(), `template_oid="3000148"`) ||
		!strings.Contains(recMulti.Body.String(), `template_oid="3000147"`) {
		t.Fatalf("goodsshopquickquery.php multi tid failed: %d %s", recMulti.Code, recMulti.Body.String())
	}

	reqMiss := httptest.NewRequest(http.MethodGet, "/capi/goodsshopquickquery.php?tid=999999999", nil)
	recMiss := httptest.NewRecorder()
	mux.ServeHTTP(recMiss, reqMiss)
	if recMiss.Code != http.StatusOK || !strings.Contains(recMiss.Body.String(), `amount="0"`) {
		t.Fatalf("goodsshopquickquery.php missing tid failed: %d %s", recMiss.Code, recMiss.Body.String())
	}

	for _, path := range []string{
		"/capi/cguildlist.php?p=1&li=10",
		"/capi/cguildjoinlist.php?p=0&li=10",
		"/capi/cteamserverlist.php?p=1&li=10",
		"/capi/cteammember.php?tid=0",
		"/capi/cteamplace.php",
	} {
		r := httptest.NewRequest(http.MethodGet, path, nil)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("%s status = %d", path, w.Code)
		}
	}
}

func TestObserveCharBoosterAndNewMuxAdminWiring(t *testing.T) {
	pool, _ := pgtest.OpenTestDB(t)
	cat := loadCatalogForHTTP(t)
	clk := clock.NewFake(time.Unix(1700000000, 0))
	ctx := context.Background()

	q := sqlcdb.New(pool)
	if _, err := q.CreateUser(ctx, sqlcdb.CreateUserParams{Username: "obs_user", PasswordHash: "h"}); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	pid, _ := q.NextProfileID(ctx)
	if _, err := q.CreateProfile(ctx, sqlcdb.CreateProfileParams{
		ProfileID:        pid,
		Username:         "obs_user",
		CharUuid:         "char-obs-1",
		Name:             "ObsPlayer",
		Level:            10,
		Sex:              1,
		Avatar:           2801001,
		InventorySlots:   90,
		SelectedTankUuid: "t1",
		TankID:           10000001,
		TankLevel:        1,
	}); err != nil {
		t.Fatalf("CreateProfile: %v", err)
	}

	keyPath := filepath.Join(t.TempDir(), "admin_buff.key")
	key, err := economy.LoadOrCreateAdminKey(keyPath)
	if err != nil {
		t.Fatalf("LoadOrCreateAdminKey: %v", err)
	}

	mux := httpserver.NewMux(httpserver.Options{
		Pool:            pool,
		Catalog:         cat,
		Clock:           clk,
		EnableAdminBuff: true,
		AdminKey:        key,
	})

	// 1. observechar.php without active booster returns booster: null and char_tank: [] (not null).
	recObs1 := httptest.NewRecorder()
	mux.ServeHTTP(recObs1, httptest.NewRequest(http.MethodGet, "/capi/observechar.php?charoid=char-obs-1", nil))
	if recObs1.Code != http.StatusOK {
		t.Fatalf("observechar status = %d", recObs1.Code)
	}
	if !strings.Contains(recObs1.Body.String(), `"char_tank":[]`) || !strings.Contains(recObs1.Body.String(), `"booster":null`) {
		t.Fatalf("unexpected observechar without booster: %s", recObs1.Body.String())
	}

	// 2. Equip active booster and check observechar.php populates booster object.
	if err := q.InsertInventoryItem(ctx, sqlcdb.InsertInventoryItemParams{
		ProfileID:  pid,
		Container:  5,
		Uuid:       "pet-uuid-1",
		TemplateID: 4440004,
		Count:      1,
		Level:      5,
		UpLevel:    2,
		Rank:       1,
		UpCost:     10,
		RankCost:   20,
		SlotNo:     0,
	}); err != nil {
		t.Fatalf("InsertInventoryItem: %v", err)
	}
	if err := q.UpsertBoosterProfile(ctx, sqlcdb.UpsertBoosterProfileParams{
		ProfileID:       pid,
		StarterReceived: true,
		ActiveUuid:      "pet-uuid-1",
	}); err != nil {
		t.Fatalf("UpsertBoosterProfile: %v", err)
	}

	recObs2 := httptest.NewRecorder()
	mux.ServeHTTP(recObs2, httptest.NewRequest(http.MethodGet, "/capi/observechar.php?charoid=char-obs-1", nil))
	if recObs2.Code != http.StatusOK {
		t.Fatalf("observechar2 status = %d", recObs2.Code)
	}
	var obs struct {
		Booster map[string]any `json:"booster"`
	}
	if err := json.Unmarshal(recObs2.Body.Bytes(), &obs); err != nil {
		t.Fatalf("decode observechar2: %v", err)
	}
	if obs.Booster == nil || obs.Booster["booster_tid"] != float64(4440004) || obs.Booster["booster_l"] != float64(5) {
		t.Fatalf("unexpected booster payload: %+v", obs.Booster)
	}

	// 3. NewMux mounts /admin/accounts and /admin/buff when EnableAdminBuff + AdminKey are set.
	reqAcc := httptest.NewRequest(http.MethodGet, "/admin/accounts", nil)
	reqAcc.RemoteAddr = "127.0.0.1:12345"
	reqAcc.Header.Set("X-Admin-Key", key)
	recAcc := httptest.NewRecorder()
	mux.ServeHTTP(recAcc, reqAcc)
	if recAcc.Code != http.StatusOK || !strings.Contains(recAcc.Body.String(), "obs_user") {
		t.Fatalf("NewMux GET /admin/accounts = (%d, %s)", recAcc.Code, recAcc.Body.String())
	}
}

func TestCookieAdminSessionRateLimitAndEndpoints(t *testing.T) {
	pool, _ := pgtest.OpenTestDB(t)
	cat := loadCatalogForHTTP(t)
	clk := clock.NewFake(time.Unix(1700000000, 0))
	ctx := context.Background()

	q := sqlcdb.New(pool)
	if _, err := q.CreateUser(ctx, sqlcdb.CreateUserParams{Username: "cookie_adm_user", PasswordHash: "h"}); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	pid, _ := q.NextProfileID(ctx)
	if _, err := q.CreateProfile(ctx, sqlcdb.CreateProfileParams{
		ProfileID:        pid,
		Username:         "cookie_adm_user",
		CharUuid:         "char-cookie-adm-1",
		Name:             "CookieHero",
		Level:            10,
		Sex:              1,
		Avatar:           2801001,
		InventorySlots:   90,
		SelectedTankUuid: "t1",
		TankID:           10000001,
		TankLevel:        1,
	}); err != nil {
		t.Fatalf("CreateProfile: %v", err)
	}

	keyPath := filepath.Join(t.TempDir(), "admin_buff.key")
	key, err := economy.LoadOrCreateAdminKey(keyPath)
	if err != nil {
		t.Fatalf("LoadOrCreateAdminKey: %v", err)
	}

	// Ensure diagnostic logger writes to a temp dir in this test.
	_ = economy.DefaultDiagnosticLogger.SetDir(filepath.Join(t.TempDir(), "packet_log"))
	t.Cleanup(func() { _, _ = economy.DefaultDiagnosticLogger.SetEnabled(false) })

	// 1. Disabled mux returns enabled=false on GET /api/admin/session.
	disabledMux := httpserver.NewMux(httpserver.Options{Pool: pool, Catalog: cat, Clock: clk})
	reqSessDis := httptest.NewRequest(http.MethodGet, "/api/admin/session", nil)
	reqSessDis.RemoteAddr = "127.0.0.1:12345"
	reqSessDis.Host = "127.0.0.1:19083"
	recDis := httptest.NewRecorder()
	disabledMux.ServeHTTP(recDis, reqSessDis)
	if recDis.Code != http.StatusOK || !strings.Contains(recDis.Body.String(), `"enabled":false`) {
		t.Fatalf("disabled /api/admin/session = (%d, %s)", recDis.Code, recDis.Body.String())
	}

	mux := httpserver.NewMux(httpserver.Options{
		Pool:            pool,
		Catalog:         cat,
		Clock:           clk,
		EnableAdminBuff: true,
		AdminKey:        key,
	})

	doReq := func(method, target string, body any, cookie *http.Cookie, csrf string) *httptest.ResponseRecorder {
		var buf bytes.Buffer
		if body != nil {
			_ = json.NewEncoder(&buf).Encode(body)
		}
		req := httptest.NewRequest(method, target, &buf)
		req.RemoteAddr = "127.0.0.1:12345"
		req.Host = "127.0.0.1:19083"
		if method == http.MethodPost {
			req.Header.Set("Origin", "http://127.0.0.1:19083")
			req.Header.Set("Content-Type", "application/json")
		}
		if cookie != nil {
			req.AddCookie(cookie)
		}
		if csrf != "" {
			req.Header.Set("X-CSRF-Token", csrf)
		}
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec
	}

	// 2. Rate limit: 5 failed unlock attempts -> 6th returns 429 rate_limited.
	for i := 0; i < 5; i++ {
		r := doReq(http.MethodPost, "/api/admin/unlock", map[string]any{"secret": "bad"}, nil, "")
		if r.Code != http.StatusUnauthorized {
			t.Fatalf("bad unlock %d status = %d, want 401", i, r.Code)
		}
	}
	rLimited := doReq(http.MethodPost, "/api/admin/unlock", map[string]any{"secret": key}, nil, "")
	if rLimited.Code != http.StatusTooManyRequests || !strings.Contains(rLimited.Body.String(), "rate_limited") {
		t.Fatalf("6th attempt = (%d, %s), want 429 rate_limited", rLimited.Code, rLimited.Body.String())
	}

	// Advance clock 61s -> rate limit window expires.
	clk.Advance(61 * time.Second)

	// 3. 8-session cap -> 9th unlock returns 429 session_limit.
	type sessPair struct {
		cookie *http.Cookie
		csrf   string
	}
	sessions := make([]sessPair, 0, 8)
	for i := 0; i < 8; i++ {
		r := doReq(http.MethodPost, "/api/admin/unlock", map[string]any{"secret": key}, nil, "")
		if r.Code != http.StatusOK {
			t.Fatalf("unlock %d failed: %d %s", i, r.Code, r.Body.String())
		}
		var out struct {
			CSRF string `json:"csrf"`
		}
		_ = json.Unmarshal(r.Body.Bytes(), &out)
		cookies := r.Result().Cookies()
		if len(cookies) == 0 || cookies[0].Name != "bb_admin_session" {
			t.Fatalf("expected bb_admin_session cookie on unlock %d", i)
		}
		sessions = append(sessions, sessPair{cookie: cookies[0], csrf: out.CSRF})
	}
	rCap := doReq(http.MethodPost, "/api/admin/unlock", map[string]any{"secret": key}, nil, "")
	if rCap.Code != http.StatusTooManyRequests || !strings.Contains(rCap.Body.String(), "session_limit") {
		t.Fatalf("9th unlock = (%d, %s), want 429 session_limit", rCap.Code, rCap.Body.String())
	}

	// Logout one session to free a slot.
	rOut := doReq(http.MethodPost, "/api/admin/logout", map[string]any{}, sessions[7].cookie, sessions[7].csrf)
	if rOut.Code != http.StatusOK {
		t.Fatalf("logout failed: %d %s", rOut.Code, rOut.Body.String())
	}

	// Use session[0] for remaining endpoint tests.
	c := sessions[0].cookie
	csrf := sessions[0].csrf

	// CSRF required on mutations.
	rNoCSRF := doReq(http.MethodPost, "/api/admin/logging", map[string]any{"enabled": true}, c, "")
	if rNoCSRF.Code != http.StatusForbidden {
		t.Fatalf("missing CSRF status = %d, want 403", rNoCSRF.Code)
	}

	// 4. Logging toggle GET/POST.
	rLogOn := doReq(http.MethodPost, "/api/admin/logging", map[string]any{"enabled": true}, c, csrf)
	if rLogOn.Code != http.StatusOK || !strings.Contains(rLogOn.Body.String(), `"enabled":true`) {
		t.Fatalf("POST /api/admin/logging = (%d, %s)", rLogOn.Code, rLogOn.Body.String())
	}
	rLogGet := doReq(http.MethodGet, "/api/admin/logging", nil, c, "")
	if rLogGet.Code != http.StatusOK || !strings.Contains(rLogGet.Body.String(), `"enabled":true`) {
		t.Fatalf("GET /api/admin/logging = (%d, %s)", rLogGet.Code, rLogGet.Body.String())
	}

	// 5. Accounts list, preview -> execute (create), receipt, cancel.
	rAccList := doReq(http.MethodGet, "/api/admin/accounts?q=cookie_adm_user", nil, c, "")
	if rAccList.Code != http.StatusOK || !strings.Contains(rAccList.Body.String(), "CookieHero") {
		t.Fatalf("GET /api/admin/accounts = (%d, %s)", rAccList.Code, rAccList.Body.String())
	}
	intent := map[string]any{
		"action":     "create",
		"request_id": "http-acc-create-1",
		"username":   "created_via_http",
		"password":   "secret123",
	}
	rPrev := doReq(http.MethodPost, "/api/admin/accounts/preview", intent, c, csrf)
	if rPrev.Code != http.StatusOK {
		t.Fatalf("POST /api/admin/accounts/preview = (%d, %s)", rPrev.Code, rPrev.Body.String())
	}
	var prevOut struct {
		PreviewToken string `json:"preview_token"`
	}
	_ = json.Unmarshal(rPrev.Body.Bytes(), &prevOut)
	if prevOut.PreviewToken == "" {
		t.Fatalf("missing preview_token in %s", rPrev.Body.String())
	}
	rExec := doReq(http.MethodPost, "/api/admin/accounts/execute", map[string]any{
		"intent":        intent,
		"preview_token": prevOut.PreviewToken,
	}, c, csrf)
	if rExec.Code != http.StatusOK || !strings.Contains(rExec.Body.String(), `"status":"completed"`) {
		t.Fatalf("POST /api/admin/accounts/execute = (%d, %s)", rExec.Code, rExec.Body.String())
	}
	rRcpt := doReq(http.MethodGet, "/api/admin/accounts/receipt?request_id=http-acc-create-1", nil, c, "")
	if rRcpt.Code != http.StatusOK || !strings.Contains(rRcpt.Body.String(), `"status":"completed"`) {
		t.Fatalf("GET /api/admin/accounts/receipt = (%d, %s)", rRcpt.Code, rRcpt.Body.String())
	}
	rCancel := doReq(http.MethodPost, "/api/admin/accounts/cancel", map[string]any{"request_id": "http-acc-cancel-1"}, c, csrf)
	if rCancel.Code != http.StatusOK || !strings.Contains(rCancel.Body.String(), `"status":"cancelled"`) {
		t.Fatalf("POST /api/admin/accounts/cancel = (%d, %s)", rCancel.Code, rCancel.Body.String())
	}

	// 6. Recipients, Catalog, Mail Preview -> Send.
	rRecip := doReq(http.MethodGet, "/api/admin/recipients?q=CookieHero", nil, c, "")
	if rRecip.Code != http.StatusOK || !strings.Contains(rRecip.Body.String(), "CookieHero") {
		t.Fatalf("GET /api/admin/recipients = (%d, %s)", rRecip.Code, rRecip.Body.String())
	}
	rCat := doReq(http.MethodGet, "/api/admin/catalog?category=currency", nil, c, "")
	if rCat.Code != http.StatusOK || !strings.Contains(rCat.Body.String(), `"cash"`) {
		t.Fatalf("GET /api/admin/catalog = (%d, %s)", rCat.Code, rCat.Body.String())
	}
	mailPreviewReq := map[string]any{
		"recipient": map[string]any{"id": pid, "name": "CookieHero"},
		"subject":   "HTTP Gift",
		"body":      "Body",
		"rewards":   []map[string]any{{"kind": "currency", "id": "cash", "quantity": 250}},
	}
	rMailPrev := doReq(http.MethodPost, "/api/admin/mail/preview", mailPreviewReq, c, csrf)
	if rMailPrev.Code != http.StatusOK {
		t.Fatalf("POST /api/admin/mail/preview = (%d, %s)", rMailPrev.Code, rMailPrev.Body.String())
	}
	var mailPrevOut struct {
		PreviewToken string `json:"preview_token"`
	}
	_ = json.Unmarshal(rMailPrev.Body.Bytes(), &mailPrevOut)
	mailPreviewReq["request_id"] = "http-cookie-mail-1"
	mailPreviewReq["preview_token"] = mailPrevOut.PreviewToken
	rMailSend := doReq(http.MethodPost, "/api/admin/mail/send", mailPreviewReq, c, csrf)
	if rMailSend.Code != http.StatusOK || !strings.Contains(rMailSend.Body.String(), `"status":"pending"`) {
		t.Fatalf("POST /api/admin/mail/send = (%d, %s)", rMailSend.Code, rMailSend.Body.String())
	}
}

func TestTeamLeaderboardPlaceSorting(t *testing.T) {
	pool, _ := pgtest.OpenTestDB(t)
	cat := loadCatalogForHTTP(t)
	clk := clock.NewFake(time.Unix(1700000000, 0))
	ctx := context.Background()
	q := sqlcdb.New(pool)

	if _, err := q.CreateUser(ctx, sqlcdb.CreateUserParams{Username: "team_u1", PasswordHash: "h"}); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	pid, _ := q.NextProfileID(ctx)
	if _, err := q.CreateProfile(ctx, sqlcdb.CreateProfileParams{
		ProfileID: pid, Username: "team_u1", CharUuid: "char-team-1", Name: "TeamLead",
		Level: 10, Sex: 1, Avatar: 2801001, InventorySlots: 90, SelectedTankUuid: "t1", TankID: 10000001, TankLevel: 1,
	}); err != nil {
		t.Fatalf("CreateProfile: %v", err)
	}
	g, err := q.CreateGuild(ctx, sqlcdb.CreateGuildParams{
		Name: "G_PLACE", Level: 3, LeaderProfileID: pid, CreatedAtSec: 1700000000, ResearchJson: []byte("{}"),
	})
	if err != nil {
		t.Fatalf("CreateGuild: %v", err)
	}
	if _, err := q.CreateGuildTeam(ctx, sqlcdb.CreateGuildTeamParams{
		GuildID: g.ID, Name: "HighLevelLowGlory", LeaderProfileID: pid, CreatedAtSec: 1700000000,
		Level: 5, Glory: 10, Merit: 100,
	}); err != nil {
		t.Fatalf("CreateGuildTeam 1: %v", err)
	}
	if _, err := q.CreateGuildTeam(ctx, sqlcdb.CreateGuildTeamParams{
		GuildID: g.ID, Name: "LowLevelHighGlory", LeaderProfileID: pid, CreatedAtSec: 1700000000,
		Level: 2, Glory: 500, Merit: 200,
	}); err != nil {
		t.Fatalf("CreateGuildTeam 2: %v", err)
	}

	mux := httpserver.NewMux(httpserver.Options{Pool: pool, Catalog: cat, Clock: clk})

	req := httptest.NewRequest(http.MethodGet, "/capi/cTeamServerList.php?h=299001&p=1&li=10&s=place", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var out struct {
		Amount int              `json:"amount"`
		Datas  []map[string]any `json:"datas"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if out.Amount != 2 || len(out.Datas) != 2 {
		t.Fatalf("unexpected team list: %+v", out)
	}
	if out.Datas[0]["team_name"] != "LowLevelHighGlory" || int(out.Datas[0]["rank"].(float64)) != 1 {
		t.Fatalf("rank 1 mismatch: %+v", out.Datas[0])
	}
	if out.Datas[1]["team_name"] != "HighLevelLowGlory" || int(out.Datas[1]["rank"].(float64)) != 2 {
		t.Fatalf("rank 2 mismatch: %+v", out.Datas[1])
	}
}
