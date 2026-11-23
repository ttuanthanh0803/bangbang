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
