// Package session manages in-memory session caching, push-invalidation,
// and WebSocket client sessions.
package session

import (
	"crypto/rand"
	"encoding/binary"
	"sync"
	"time"
)

// SessionEntry represents an active web session or native login token.
type SessionEntry struct {
	Token        string
	Username     string
	Cookie       string
	LinkedCookie string
	ExpiresAt    time.Time
}

// LinkedCookieOrSelf returns the owning browser cookie identifier for this session or token.
func (e SessionEntry) LinkedCookieOrSelf() string {
	if e.LinkedCookie != "" {
		return e.LinkedCookie
	}
	return e.Cookie
}

// GameTokenEntry represents an active 32-bit native Sixcube game token.
type GameTokenEntry struct {
	Token     uint32
	ProfileID int64
	Username  string
	Cookie    string
	ExpiresAt time.Time
}

type subscriber struct {
	id       uint64
	cookie   string
	username string
	fn       func(reason string)
}

// Cache stores active web sessions and native game tokens in memory and delivers
// immediate push-invalidation callbacks on logout or password reset.
type Cache struct {
	mu          sync.RWMutex
	byCookie    map[string]SessionEntry
	byToken     map[string]SessionEntry
	gameTokens  map[uint32]GameTokenEntry
	nextSubID   uint64
	subscribers map[uint64]subscriber
}

// NewCache creates an empty in-memory session cache.
func NewCache() *Cache {
	return &Cache{
		byCookie:    make(map[string]SessionEntry),
		byToken:     make(map[string]SessionEntry),
		gameTokens:  make(map[uint32]GameTokenEntry),
		subscribers: make(map[uint64]subscriber),
	}
}

// PutSession stores or updates a session entry indexed by token and optionally cookie.
func (c *Cache) PutSession(entry SessionEntry) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if entry.Cookie != "" {
		c.byCookie[entry.Cookie] = entry
	}
	if entry.Token != "" {
		c.byToken[entry.Token] = entry
	}
}

// GetByCookie returns an unexpired session matching cookie.
func (c *Cache) GetByCookie(cookie string, now time.Time) (SessionEntry, bool) {
	if cookie == "" {
		return SessionEntry{}, false
	}
	c.mu.RLock()
	entry, ok := c.byCookie[cookie]
	c.mu.RUnlock()
	if !ok || entry.ExpiresAt.Before(now) {
		return SessionEntry{}, false
	}
	return entry, true
}

// GetByToken returns an unexpired session matching token.
func (c *Cache) GetByToken(token string, now time.Time) (SessionEntry, bool) {
	if token == "" {
		return SessionEntry{}, false
	}
	c.mu.RLock()
	entry, ok := c.byToken[token]
	c.mu.RUnlock()
	if !ok || entry.ExpiresAt.Before(now) {
		return SessionEntry{}, false
	}
	return entry, true
}

// MintGameToken allocates a random non-zero uint32 game token tied to username and cookie.
func (c *Cache) MintGameToken(profileID int64, username, cookie string, expiresAt time.Time, now time.Time) (uint32, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	var buf [4]byte
	for {
		if _, err := rand.Read(buf[:]); err != nil {
			return 0, err
		}
		tok := binary.LittleEndian.Uint32(buf[:])
		if tok == 0 {
			continue
		}
		if existing, exists := c.gameTokens[tok]; exists && !existing.ExpiresAt.Before(now) {
			continue
		}
		c.gameTokens[tok] = GameTokenEntry{
			Token:     tok,
			ProfileID: profileID,
			Username:  username,
			Cookie:    cookie,
			ExpiresAt: expiresAt,
		}
		return tok, nil
	}
}

// PruneExpired removes expired cookies, tokens, and game tokens from memory and returns the count removed.
func (c *Cache) PruneExpired(now time.Time) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.pruneExpiredLocked(now)
}

func (c *Cache) pruneExpiredLocked(now time.Time) int {
	removed := 0
	for k, v := range c.byCookie {
		if v.ExpiresAt.Before(now) {
			delete(c.byCookie, k)
			removed++
		}
	}
	for k, v := range c.byToken {
		if v.ExpiresAt.Before(now) {
			delete(c.byToken, k)
			removed++
		}
	}
	for k, v := range c.gameTokens {
		if v.ExpiresAt.Before(now) {
			delete(c.gameTokens, k)
			removed++
		}
	}
	return removed
}

// GetGameToken returns an unexpired native game token.
func (c *Cache) GetGameToken(token uint32, now time.Time) (GameTokenEntry, bool) {
	if token == 0 {
		return GameTokenEntry{}, false
	}
	c.mu.RLock()
	entry, ok := c.gameTokens[token]
	c.mu.RUnlock()
	if !ok || entry.ExpiresAt.Before(now) {
		return GameTokenEntry{}, false
	}
	return entry, true
}

// Subscribe registers a callback invoked immediately if the given cookie or username is revoked.
func (c *Cache) Subscribe(cookie, username string, onRevoke func(reason string)) func() {
	c.mu.Lock()
	c.nextSubID++
	id := c.nextSubID
	c.subscribers[id] = subscriber{
		id:       id,
		cookie:   cookie,
		username: username,
		fn:       onRevoke,
	}
	c.mu.Unlock()

	return func() {
		c.mu.Lock()
		delete(c.subscribers, id)
		c.mu.Unlock()
	}
}

// RevokeCookie removes all cached sessions and game tokens linked to cookie and notifies subscribers.
func (c *Cache) RevokeCookie(cookie, reason string) {
	if cookie == "" {
		return
	}
	var callbacks []func(string)

	c.mu.Lock()
	delete(c.byCookie, cookie)
	for tok, entry := range c.byToken {
		if entry.Cookie == cookie || entry.LinkedCookie == cookie {
			delete(c.byToken, tok)
		}
	}
	for gt, entry := range c.gameTokens {
		if entry.Cookie == cookie {
			delete(c.gameTokens, gt)
		}
	}
	for _, sub := range c.subscribers {
		if sub.cookie == cookie {
			callbacks = append(callbacks, sub.fn)
		}
	}
	c.mu.Unlock()

	for _, fn := range callbacks {
		fn(reason)
	}
}

// RevokeUser removes all cached sessions and game tokens for username and notifies subscribers.
func (c *Cache) RevokeUser(username, reason string) {
	if username == "" {
		return
	}
	var callbacks []func(string)

	c.mu.Lock()
	for cookie, entry := range c.byCookie {
		if entry.Username == username {
			delete(c.byCookie, cookie)
		}
	}
	for tok, entry := range c.byToken {
		if entry.Username == username {
			delete(c.byToken, tok)
		}
	}
	for gt, entry := range c.gameTokens {
		if entry.Username == username {
			delete(c.gameTokens, gt)
		}
	}
	for _, sub := range c.subscribers {
		if sub.username == username {
			callbacks = append(callbacks, sub.fn)
		}
	}
	c.mu.Unlock()

	for _, fn := range callbacks {
		fn(reason)
	}
}
