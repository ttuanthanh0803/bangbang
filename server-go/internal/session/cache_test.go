package session_test

import (
	"sync/atomic"
	"testing"
	"time"

	"github.com/bangbang/server-go/internal/session"
)

func TestCachePutGetAndPushInvalidate(t *testing.T) {
	c := session.NewCache()
	now := time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC)

	c.PutSession(session.SessionEntry{
		Token:     "tok-cookie",
		Username:  "alice",
		Cookie:    "cookie-a",
		ExpiresAt: now.Add(time.Hour),
	})
	c.PutSession(session.SessionEntry{
		Token:     "tok-native-5m",
		Username:  "alice",
		Cookie:    "cookie-a",
		ExpiresAt: now.Add(5 * time.Minute),
	})
	gt, err := c.MintGameToken(30000800, "alice", "cookie-a", now.Add(time.Hour), now)
	if err != nil || gt == 0 {
		t.Fatalf("MintGameToken = (%d, %v)", gt, err)
	}

	if got, ok := c.GetByCookie("cookie-a", now); !ok || got.Username != "alice" {
		t.Fatalf("GetByCookie = (%+v, %v)", got, ok)
	}
	if _, ok := c.GetByToken("tok-native-5m", now.Add(6*time.Minute)); ok {
		t.Fatal("expected 5m token to be expired after 6m")
	}
	if got, ok := c.GetGameToken(gt, now); !ok || got.ProfileID != 30000800 {
		t.Fatalf("GetGameToken = (%+v, %v)", got, ok)
	}

	var cookieRevoked atomic.Int32
	unsub := c.Subscribe("cookie-a", "alice", func(reason string) {
		if reason == "logged out" {
			cookieRevoked.Add(1)
		}
	})
	defer unsub()

	c.RevokeCookie("cookie-a", "logged out")
	if cookieRevoked.Load() != 1 {
		t.Fatalf("expected immediate cookie revoke notification, got %d", cookieRevoked.Load())
	}
	if _, ok := c.GetByCookie("cookie-a", now); ok {
		t.Fatal("expected cookie-a removed after revoke")
	}
	if _, ok := c.GetByToken("tok-native-5m", now); ok {
		t.Fatal("expected native token linked to cookie-a removed after revoke")
	}
	if _, ok := c.GetGameToken(gt, now); ok {
		t.Fatal("expected game token linked to cookie-a removed after revoke")
	}

	// RevokeUser test across remaining/new sessions.
	c.PutSession(session.SessionEntry{
		Token:     "tok-b",
		Username:  "alice",
		Cookie:    "cookie-b",
		ExpiresAt: now.Add(time.Hour),
	})
	var userRevoked atomic.Int32
	unsub2 := c.Subscribe("cookie-b", "alice", func(reason string) {
		if reason == "password reset" {
			userRevoked.Add(1)
		}
	})
	defer unsub2()

	c.RevokeUser("alice", "password reset")
	if userRevoked.Load() != 1 {
		t.Fatalf("expected immediate user revoke notification, got %d", userRevoked.Load())
	}
	if _, ok := c.GetByCookie("cookie-b", now); ok {
		t.Fatal("expected cookie-b removed after RevokeUser")
	}
}

func TestCachePruneExpired(t *testing.T) {
	c := session.NewCache()
	now := time.Unix(1_700_000_000, 0)

	c.PutSession(session.SessionEntry{
		Token:     "tok-expired",
		Username:  "alice",
		Cookie:    "cookie-expired",
		ExpiresAt: now.Add(-time.Second),
	})
	c.PutSession(session.SessionEntry{
		Token:     "tok-active",
		Username:  "bob",
		Cookie:    "cookie-active",
		ExpiresAt: now.Add(time.Minute),
	})
	if _, err := c.MintGameToken(1, "alice", "cookie-expired", now.Add(-time.Second), now); err != nil {
		t.Fatalf("MintGameToken expired: %v", err)
	}
	gtActive, err := c.MintGameToken(2, "bob", "cookie-active", now.Add(time.Minute), now)
	if err != nil {
		t.Fatalf("MintGameToken active: %v", err)
	}
	// Put another expired session after MintGameToken to exercise PruneExpired directly.
	c.PutSession(session.SessionEntry{
		Token:     "tok-expired-2",
		Username:  "alice",
		Cookie:    "cookie-expired-2",
		ExpiresAt: now.Add(-time.Second),
	})

	// MintGameToken no longer prunes synchronously; PruneExpired cleans all 5 expired entries
	// (tok-expired, cookie-expired, expired game token, tok-expired-2, cookie-expired-2).
	if removed := c.PruneExpired(now); removed != 5 {
		t.Fatalf("expected 5 expired entries pruned, got %d", removed)
	}
	if removed := c.PruneExpired(now); removed != 0 {
		t.Fatalf("expected 0 entries pruned on second pass, got %d", removed)
	}
	if _, ok := c.GetByCookie("cookie-active", now); !ok {
		t.Fatal("expected active cookie to remain")
	}
	if _, ok := c.GetGameToken(gtActive, now); !ok {
		t.Fatal("expected active game token to remain")
	}
}
