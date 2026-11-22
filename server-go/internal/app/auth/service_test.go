package auth_test

import (
	"context"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bangbang/server-go/internal/app/auth"
	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/session"
	"github.com/bangbang/server-go/internal/store/postgres/pgtest"
	"github.com/bangbang/server-go/internal/store/postgres/sqlcdb"
)

func fastHasher() auth.PasswordHasher {
	return auth.PasswordHasher{
		Time:    1,
		Memory:  16 * 1024,
		Threads: 1,
		KeyLen:  32,
		SaltLen: 16,
	}
}

func TestRegisterLoginRefreshLogoutAndReset(t *testing.T) {
	pool, _ := pgtest.OpenTestDB(t)
	ctx := context.Background()
	clk := clock.NewFake(time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC))
	cache := session.NewCache()

	cfg := auth.DefaultConfig()
	cfg.Hasher = fastHasher()
	cfg.LoginIPLimit = 100 // Test account limiter separately from IP limiter.
	svc := auth.NewService(pool, cache, clk, cfg)

	// 1. Register succeeds, stores Argon2id hash (never plaintext), sets cookie + token.
	regRes, err := svc.Register(ctx, "127.0.0.1", "tanker_alpha", "secret123")
	if err != nil {
		t.Fatalf("Register failed: %v", err)
	}
	if !regRes.Body.Success || regRes.SetCookie == "" || regRes.Body.LoginToken == "" {
		t.Fatalf("unexpected Register result: %+v", regRes)
	}

	q := sqlcdb.New(pool)
	userRow, err := q.GetUserByUsername(ctx, "tanker_alpha")
	if err != nil {
		t.Fatalf("GetUserByUsername after Register: %v", err)
	}
	if !strings.HasPrefix(userRow.PasswordHash, "$argon2id$") || strings.Contains(userRow.PasswordHash, "secret123") {
		t.Fatalf("password hash must be Argon2id and never plaintext: %q", userRow.PasswordHash)
	}

	// 2. Duplicate register is rejected cleanly.
	dupRes, err := svc.Register(ctx, "127.0.0.1", "tanker_alpha", "otherpass")
	if err != nil {
		t.Fatalf("duplicate Register errored: %v", err)
	}
	if dupRes.Body.Success || dupRes.SetCookie != "" || !dupRes.ClearCookie {
		t.Fatalf("expected duplicate Register failure, got %+v", dupRes)
	}

	// 3. Login with unknown account fails AND must NOT create a user row (ADR-0008).
	unknownRes, err := svc.Login(ctx, "127.0.0.1", "ghost_user", "secret123")
	if err != nil {
		t.Fatalf("Login unknown errored: %v", err)
	}
	if unknownRes.Body.Success || unknownRes.Body.Message != "Sai tài khoản hoặc mật khẩu." {
		t.Fatalf("unexpected Login unknown response: %+v", unknownRes)
	}
	if _, err := q.GetUserByUsername(ctx, "ghost_user"); err == nil {
		t.Fatal("Login must NEVER auto-register unknown accounts")
	}

	// 4. Test account "1" shortcut is rejected (ADR-0008).
	oneRes, err := svc.Login(ctx, "127.0.0.1", "1", "1")
	if err != nil {
		t.Fatalf("Login '1' errored: %v", err)
	}
	if oneRes.Body.Success || oneRes.Body.Message != "Tài khoản 3–32 ký tự, mật khẩu ≥ 6." {
		t.Fatalf("expected test account '1' rejection, got %+v", oneRes)
	}

	// 5. Wrong password returns golden message; brute force triggers 429 rate limit.
	for i := 0; i < cfg.LoginAccountFailLimit; i++ {
		badRes, err := svc.Login(ctx, "127.0.0.2", "tanker_alpha", "wrongpass")
		if err != nil {
			t.Fatalf("Login wrong pass #%d errored: %v", i, err)
		}
		if badRes.StatusCode != http.StatusOK || badRes.Body.Success || badRes.Body.Message != "Sai tài khoản hoặc mật khẩu." {
			t.Fatalf("unexpected wrong password response #%d: %+v", i, badRes)
		}
	}
	blockedRes, err := svc.Login(ctx, "127.0.0.2", "tanker_alpha", "secret123")
	if err != nil {
		t.Fatalf("Login blocked errored: %v", err)
	}
	if blockedRes.StatusCode != http.StatusTooManyRequests || blockedRes.Body.Success {
		t.Fatalf("expected 429 rate limit after %d failures, got %+v", cfg.LoginAccountFailLimit, blockedRes)
	}

	// Advance clock past rate-limit window, verify valid login works again.
	clk.Advance(2 * time.Minute)
	okRes, err := svc.Login(ctx, "127.0.0.3", "tanker_alpha", "secret123")
	if err != nil || !okRes.Body.Success || okRes.SetCookie == "" {
		t.Fatalf("Login after cooldown = (%+v, %v)", okRes, err)
	}

	// 6. RefreshSession mints 5-min loginToken without shortening 24h cookie TTL.
	sessRes, err := svc.RefreshSession(ctx, okRes.SetCookie)
	if err != nil || !sessRes.Body.Success || sessRes.Body.LoginToken == okRes.Body.LoginToken {
		t.Fatalf("RefreshSession = (%+v, %v)", sessRes, err)
	}
	if _, ok := cache.GetByCookie(okRes.SetCookie, clk.Now().Add(20*time.Hour)); !ok {
		t.Fatal("cookie lifetime should stay 24h after RefreshSession")
	}

	// Missing cookie returns success=false & clears cookie.
	missRes, err := svc.RefreshSession(ctx, "nonexistent-cookie")
	if err != nil || missRes.Body.Success || !missRes.ClearCookie {
		t.Fatalf("RefreshSession missing cookie = (%+v, %v)", missRes, err)
	}

	// 7. Logout push-invalidates subscribed connections immediately.
	var pushCount atomic.Int32
	unsub := cache.Subscribe(okRes.SetCookie, "tanker_alpha", func(string) {
		pushCount.Add(1)
	})
	defer unsub()

	logoutRes, err := svc.Logout(ctx, okRes.SetCookie)
	if err != nil || !logoutRes.Body.Success || !logoutRes.ClearCookie {
		t.Fatalf("Logout = (%+v, %v)", logoutRes, err)
	}
	if pushCount.Load() != 1 {
		t.Fatalf("expected immediate push invalidation on Logout, got %d", pushCount.Load())
	}

	// 8. ResetPassword updates hash, removes DB sessions, and push-invalidates active user sessions.
	login2, err := svc.Login(ctx, "127.0.0.4", "tanker_alpha", "secret123")
	if err != nil || !login2.Body.Success {
		t.Fatalf("re-login before ResetPassword failed: %+v (%v)", login2, err)
	}
	var resetPushed atomic.Int32
	unsub2 := cache.Subscribe(login2.SetCookie, "tanker_alpha", func(string) {
		resetPushed.Add(1)
	})
	defer unsub2()

	if err := svc.ResetPassword(ctx, "tanker_alpha", "newsecret456"); err != nil {
		t.Fatalf("ResetPassword failed: %v", err)
	}
	if resetPushed.Load() != 1 {
		t.Fatalf("expected immediate push invalidation on ResetPassword, got %d", resetPushed.Load())
	}
	// Fresh service (cold cache) must also see old cookie as gone in Postgres.
	coldSvc := auth.NewService(pool, session.NewCache(), clk, cfg)
	if _, ok, err := coldSvc.ResolveCookie(ctx, login2.SetCookie); err != nil || ok {
		t.Fatalf("expected old cookie deleted in Postgres after ResetPassword, got (%v, %v)", ok, err)
	}
	// Login with new password succeeds.
	login3, err := coldSvc.Login(ctx, "127.0.0.4", "tanker_alpha", "newsecret456")
	if err != nil || !login3.Body.Success {
		t.Fatalf("login with new password failed: %+v (%v)", login3, err)
	}
}
