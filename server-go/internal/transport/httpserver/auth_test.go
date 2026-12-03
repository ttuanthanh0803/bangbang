package httpserver_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/bangbang/server-go/internal/app/auth"
	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/session"
	"github.com/bangbang/server-go/internal/store/postgres/pgtest"
	"github.com/bangbang/server-go/internal/transport/httpserver"
)

func TestHTTPAuthRegisterLoginSessionLogout(t *testing.T) {
	pool, _ := pgtest.OpenTestDB(t)
	clk := clock.NewFake(time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC))
	cache := session.NewCache()

	cfg := auth.DefaultConfig()
	cfg.Hasher = auth.PasswordHasher{Time: 1, Memory: 16 * 1024, Threads: 1, KeyLen: 32, SaltLen: 16}
	svc := auth.NewService(pool, cache, clk, cfg)

	mux := http.NewServeMux()
	httpserver.RegisterAuthRoutes(mux, svc, true, nil)

	// 1. POST /api/register
	regResp := postJSON(t, mux, "/api/register", map[string]string{"username": "player_one", "password": "password123"})
	if regResp.Code != http.StatusOK {
		t.Fatalf("register status = %d, want 200", regResp.Code)
	}
	cookies := regResp.Result().Cookies()
	if len(cookies) != 1 || cookies[0].Name != auth.CookieName || !cookies[0].HttpOnly || !cookies[0].Secure || cookies[0].SameSite != http.SameSiteLaxMode {
		t.Fatalf("expected HttpOnly/Secure/SameSite=Lax cookie, got %+v", cookies)
	}
	var regBody auth.ResponseBody
	if err := json.Unmarshal(regResp.Body.Bytes(), &regBody); err != nil || !regBody.Success || regBody.LoginToken == "" {
		t.Fatalf("unexpected register body: %s (%v)", regResp.Body.String(), err)
	}

	// 2. POST /api/login unknown user does not auto-create and clears cookie.
	badResp := postJSON(t, mux, "/api/login", map[string]string{"username": "unknown_acc", "password": "password123"})
	var badBody auth.ResponseBody
	if err := json.Unmarshal(badResp.Body.Bytes(), &badBody); err != nil || badBody.Success {
		t.Fatalf("expected failed login for unknown user: %s", badResp.Body.String())
	}

	// 3. POST /api/session with cookie returns fresh loginToken.
	req := httptest.NewRequest(http.MethodPost, "/api/session", bytes.NewReader([]byte("{}")))
	req.AddCookie(cookies[0])
	sessResp := httptest.NewRecorder()
	mux.ServeHTTP(sessResp, req)
	var sessBody auth.ResponseBody
	if err := json.Unmarshal(sessResp.Body.Bytes(), &sessBody); err != nil || !sessBody.Success || sessBody.LoginToken == regBody.LoginToken {
		t.Fatalf("unexpected session refresh response: %s", sessResp.Body.String())
	}

	// 4. POST /api/logout clears cookie.
	reqOut := httptest.NewRequest(http.MethodPost, "/api/logout", bytes.NewReader([]byte("{}")))
	reqOut.AddCookie(cookies[0])
	outResp := httptest.NewRecorder()
	mux.ServeHTTP(outResp, reqOut)
	outCookies := outResp.Result().Cookies()
	if len(outCookies) != 1 || outCookies[0].MaxAge != -1 {
		t.Fatalf("expected cleared cookie on logout, got %+v", outCookies)
	}
}

func postJSON(t *testing.T, h http.Handler, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatalf("marshal body: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	req.RemoteAddr = "127.0.0.1:44444"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}
