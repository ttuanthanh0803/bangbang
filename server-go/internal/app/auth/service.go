package auth

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"runtime"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/session"
	pgstore "github.com/bangbang/server-go/internal/store/postgres"
	"github.com/bangbang/server-go/internal/store/postgres/sqlcdb"
)

const (
	// CookieName is the browser HTTP-only session cookie name matching HTML5 client expectations.
	CookieName = "bb_web_session"

	msgInvalidLength = "Tài khoản 3–32 ký tự, mật khẩu ≥ 6."
	msgBadCreds      = "Sai tài khoản hoặc mật khẩu."
	msgUserExists    = "Tài khoản đã tồn tại."
	msgRateLimited   = "Thử lại quá nhanh. Vui lòng chờ một lát."
	msgHashBusy      = "Máy chủ đang bận xử lý đăng nhập, vui lòng thử lại sau vài giây."
)

// ErrHashBusy indicates the Argon2id concurrency semaphore timed out waiting for a slot.
var ErrHashBusy = errors.New("auth hash concurrency limit reached")

// Config tunes auth TTLs and rate limits.
type Config struct {
	CookieTTL             time.Duration
	LoginTokenTTL         time.Duration
	RegisterIPLimit       int
	LoginIPLimit          int
	LoginAccountFailLimit int
	RateWindow            time.Duration
	HashConcurrency       int
	HashWaitTimeout       time.Duration
	Hasher                PasswordHasher
	OnUserRegistered      func(ctx context.Context, q *sqlcdb.Queries, username string) error
}

// DefaultConfig returns production-safe authentication defaults per ADR-0008.
func DefaultConfig() Config {
	conns := runtime.NumCPU()
	if conns < 1 {
		conns = 1
	}
	return Config{
		CookieTTL:             24 * time.Hour,
		LoginTokenTTL:         5 * time.Minute,
		RegisterIPLimit:       5,
		LoginIPLimit:          10,
		LoginAccountFailLimit: 5,
		RateWindow:            time.Minute,
		HashConcurrency:       conns,
		HashWaitTimeout:       3 * time.Second,
		Hasher:                DefaultHasher(),
	}
}

// Result mirrors the JSON contract expected by /api/register, /api/login, /api/session, and /api/logout.
type Result struct {
	StatusCode  int
	SetCookie   string
	ClearCookie bool
	Body        ResponseBody
}

// ResponseBody is serialized to JSON for browser auth endpoints.
type ResponseBody struct {
	Success    bool   `json:"success"`
	Username   string `json:"username,omitempty"`
	LoginToken string `json:"loginToken,omitempty"`
	Message    string `json:"message,omitempty"`
}

// Service implements public registration, login, session refresh, logout, and password reset.
type Service struct {
	pool             *pgxpool.Pool
	cache            *session.Cache
	clk              clock.Clock
	cfg              Config
	regIPLimiter     *RateLimiter
	loginIPLimiter   *RateLimiter
	loginFailLimiter *RateLimiter
	hashSem          chan struct{}
	hashActive       atomic.Int32
	hashPeak         atomic.Int32
}

// NewService constructs an auth Service backed by Postgres and the in-memory session cache.
func NewService(pool *pgxpool.Pool, cache *session.Cache, clk clock.Clock, cfg Config) *Service {
	if clk == nil {
		clk = clock.NewReal()
	}
	if cfg.CookieTTL <= 0 {
		cfg.CookieTTL = 24 * time.Hour
	}
	if cfg.LoginTokenTTL <= 0 {
		cfg.LoginTokenTTL = 5 * time.Minute
	}
	if cfg.RateWindow <= 0 {
		cfg.RateWindow = time.Minute
	}
	if cfg.HashConcurrency <= 0 {
		cfg.HashConcurrency = runtime.NumCPU()
		if cfg.HashConcurrency < 1 {
			cfg.HashConcurrency = 1
		}
	}
	if cfg.HashWaitTimeout <= 0 {
		cfg.HashWaitTimeout = 3 * time.Second
	}
	if cfg.Hasher.Time == 0 {
		cfg.Hasher = DefaultHasher()
	}
	return &Service{
		pool:             pool,
		cache:            cache,
		clk:              clk,
		cfg:              cfg,
		regIPLimiter:     NewRateLimiter(clk, cfg.RegisterIPLimit, cfg.RateWindow),
		loginIPLimiter:   NewRateLimiter(clk, cfg.LoginIPLimit, cfg.RateWindow),
		loginFailLimiter: NewRateLimiter(clk, cfg.LoginAccountFailLimit, cfg.RateWindow),
		hashSem:          make(chan struct{}, cfg.HashConcurrency),
	}
}

// PeakHashConcurrency returns the maximum observed number of concurrent Argon2id hash operations.
func (s *Service) PeakHashConcurrency() int {
	return int(s.hashPeak.Load())
}

func (s *Service) trackHashAcquire() {
	cur := s.hashActive.Add(1)
	for {
		prev := s.hashPeak.Load()
		if cur <= prev || s.hashPeak.CompareAndSwap(prev, cur) {
			break
		}
	}
}

func (s *Service) acquireHashSlot(ctx context.Context) (func(), error) {
	select {
	case s.hashSem <- struct{}{}:
		s.trackHashAcquire()
		return func() {
			s.hashActive.Add(-1)
			<-s.hashSem
		}, nil
	default:
	}
	timer := time.NewTimer(s.cfg.HashWaitTimeout)
	defer timer.Stop()
	select {
	case s.hashSem <- struct{}{}:
		s.trackHashAcquire()
		return func() {
			s.hashActive.Add(-1)
			<-s.hashSem
		}, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-timer.C:
		return nil, ErrHashBusy
	}
}

var errUserConflict = errors.New("user already exists")

// Register creates a brand-new account and issues its initial web session + native token.
func (s *Service) Register(ctx context.Context, clientIP, username, password string) (Result, error) {
	if !s.regIPLimiter.Allow(clientIP) {
		return Result{
			StatusCode: http.StatusTooManyRequests,
			Body:       ResponseBody{Success: false, Message: msgRateLimited},
		}, nil
	}
	username = strings.TrimSpace(username)
	if !validCredentials(username, password) {
		return Result{
			StatusCode:  http.StatusOK,
			ClearCookie: true,
			Body:        ResponseBody{Success: false, Message: msgInvalidLength},
		}, nil
	}

	releaseHash, err := s.acquireHashSlot(ctx)
	if err != nil {
		if errors.Is(err, ErrHashBusy) {
			return Result{
				StatusCode: http.StatusServiceUnavailable,
				Body:       ResponseBody{Success: false, Message: msgHashBusy},
			}, nil
		}
		return Result{}, err
	}
	hash, err := s.cfg.Hasher.Hash(password)
	releaseHash()
	if err != nil {
		return Result{}, fmt.Errorf("hash password: %w", err)
	}

	cookie, err := randomHex(16)
	if err != nil {
		return Result{}, err
	}
	token, err := randomHex(16)
	if err != nil {
		return Result{}, err
	}
	now := s.clk.Now()
	expiresAt := now.Add(s.cfg.CookieTTL)

	err = pgstore.WithTx(ctx, s.pool, func(ctx context.Context, q *sqlcdb.Queries) error {
		if _, err := q.CreateUser(ctx, sqlcdb.CreateUserParams{
			Username:     username,
			PasswordHash: hash,
		}); err != nil {
			var pgErr *pgconn.PgError
			if errors.As(err, &pgErr) && pgErr.Code == "23505" {
				return errUserConflict
			}
			return fmt.Errorf("create user: %w", err)
		}
		if s.cfg.OnUserRegistered != nil {
			if err := s.cfg.OnUserRegistered(ctx, q, username); err != nil {
				return fmt.Errorf("on user registered: %w", err)
			}
		}
		if _, err := q.CreateSession(ctx, sqlcdb.CreateSessionParams{
			Token:     token,
			Username:  username,
			Cookie:    cookie,
			ExpiresAt: expiresAt,
		}); err != nil {
			return fmt.Errorf("create session: %w", err)
		}
		return nil
	})
	if errors.Is(err, errUserConflict) {
		return Result{
			StatusCode:  http.StatusOK,
			ClearCookie: true,
			Body:        ResponseBody{Success: false, Message: msgUserExists},
		}, nil
	}
	if err != nil {
		return Result{}, err
	}

	s.cache.PutSession(session.SessionEntry{
		Token:     token,
		Username:  username,
		Cookie:    cookie,
		ExpiresAt: expiresAt,
	})
	return Result{
		StatusCode: http.StatusOK,
		SetCookie:  cookie,
		Body: ResponseBody{
			Success:    true,
			Username:   username,
			LoginToken: token,
		},
	}, nil
}

// Login authenticates an existing user without ever creating missing accounts.
func (s *Service) Login(ctx context.Context, clientIP, username, password string) (Result, error) {
	username = strings.TrimSpace(username)
	if !s.loginIPLimiter.Allow(clientIP) || (username != "" && !s.loginFailLimiter.Peek(username)) {
		return Result{
			StatusCode: http.StatusTooManyRequests,
			Body:       ResponseBody{Success: false, Message: msgRateLimited},
		}, nil
	}
	if !validCredentials(username, password) {
		return Result{
			StatusCode:  http.StatusOK,
			ClearCookie: true,
			Body:        ResponseBody{Success: false, Message: msgInvalidLength},
		}, nil
	}

	q := sqlcdb.New(s.pool)
	user, err := q.GetUserByUsername(ctx, username)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			s.loginFailLimiter.Record(username)
			return Result{
				StatusCode:  http.StatusOK,
				ClearCookie: true,
				Body:        ResponseBody{Success: false, Message: msgBadCreds},
			}, nil
		}
		return Result{}, fmt.Errorf("get user: %w", err)
	}
	if user.Disabled {
		s.loginFailLimiter.Record(username)
		return Result{
			StatusCode:  http.StatusOK,
			ClearCookie: true,
			Body:        ResponseBody{Success: false, Message: msgBadCreds},
		}, nil
	}
	releaseHash, err := s.acquireHashSlot(ctx)
	if err != nil {
		if errors.Is(err, ErrHashBusy) {
			return Result{
				StatusCode: http.StatusServiceUnavailable,
				Body:       ResponseBody{Success: false, Message: msgHashBusy},
			}, nil
		}
		return Result{}, err
	}
	passOK := VerifyPassword(password, user.PasswordHash)
	releaseHash()
	if !passOK {
		s.loginFailLimiter.Record(username)
		return Result{
			StatusCode:  http.StatusOK,
			ClearCookie: true,
			Body:        ResponseBody{Success: false, Message: msgBadCreds},
		}, nil
	}

	s.loginFailLimiter.Clear(username)
	cookie, err := randomHex(16)
	if err != nil {
		return Result{}, err
	}
	token, err := randomHex(16)
	if err != nil {
		return Result{}, err
	}
	now := s.clk.Now()
	expiresAt := now.Add(s.cfg.CookieTTL)

	if _, err := q.CreateSession(ctx, sqlcdb.CreateSessionParams{
		Token:     token,
		Username:  username,
		Cookie:    cookie,
		ExpiresAt: expiresAt,
	}); err != nil {
		return Result{}, fmt.Errorf("create login session: %w", err)
	}

	s.cache.PutSession(session.SessionEntry{
		Token:     token,
		Username:  username,
		Cookie:    cookie,
		ExpiresAt: expiresAt,
	})
	return Result{
		StatusCode: http.StatusOK,
		SetCookie:  cookie,
		Body: ResponseBody{
			Success:    true,
			Username:   username,
			LoginToken: token,
		},
	}, nil
}

// RefreshSession validates cookie and mints a short-lived loginToken without shortening the browser cookie.
func (s *Service) RefreshSession(ctx context.Context, cookie string) (Result, error) {
	entry, ok, err := s.ResolveCookie(ctx, cookie)
	if err != nil {
		return Result{}, err
	}
	if !ok {
		return Result{
			StatusCode:  http.StatusOK,
			ClearCookie: true,
			Body:        ResponseBody{Success: false},
		}, nil
	}

	token, err := randomHex(16)
	if err != nil {
		return Result{}, err
	}
	now := s.clk.Now()
	cookieExpires := now.Add(s.cfg.CookieTTL)
	tokenExpires := now.Add(s.cfg.LoginTokenTTL)

	err = pgstore.WithTx(ctx, s.pool, func(ctx context.Context, txq *sqlcdb.Queries) error {
		if _, err := txq.ExtendSessionByCookie(ctx, sqlcdb.ExtendSessionByCookieParams{
			Cookie:    cookie,
			ExpiresAt: cookieExpires,
		}); err != nil {
			return err
		}
		// Keep cookie="" on the 5-min DB row so browser cookie lookups never pick the 5-min TTL,
		// while linking the in-memory token entry to the browser cookie for instant logout revocation.
		_, err := txq.CreateSession(ctx, sqlcdb.CreateSessionParams{
			Token:     token,
			Username:  entry.Username,
			Cookie:    "",
			ExpiresAt: tokenExpires,
		})
		return err
	})
	if err != nil {
		return Result{}, fmt.Errorf("refresh session: %w", err)
	}

	entry.ExpiresAt = cookieExpires
	s.cache.PutSession(entry)
	s.cache.PutSession(session.SessionEntry{
		Token:        token,
		Username:     entry.Username,
		LinkedCookie: cookie,
		ExpiresAt:    tokenExpires,
	})

	return Result{
		StatusCode: http.StatusOK,
		Body: ResponseBody{
			Success:    true,
			Username:   entry.Username,
			LoginToken: token,
		},
	}, nil
}

// Logout deletes the browser cookie from Postgres and immediately push-invalidates the session cache.
func (s *Service) Logout(ctx context.Context, cookie string) (Result, error) {
	if cookie != "" {
		q := sqlcdb.New(s.pool)
		if _, err := q.DeleteSessionByCookie(ctx, cookie); err != nil {
			return Result{}, fmt.Errorf("delete session: %w", err)
		}
		s.cache.RevokeCookie(cookie, "logged out")
	}
	return Result{
		StatusCode:  http.StatusOK,
		ClearCookie: true,
		Body:        ResponseBody{Success: true},
	}, nil
}

// ResetPassword replaces the user's Argon2id password hash, revokes DB sessions, and push-disconnects all sockets.
func (s *Service) ResetPassword(ctx context.Context, username, newPassword string) error {
	username = strings.TrimSpace(username)
	if !validCredentials(username, newPassword) {
		return errors.New("invalid username or password length")
	}
	releaseHash, err := s.acquireHashSlot(ctx)
	if err != nil {
		return err
	}
	hash, err := s.cfg.Hasher.Hash(newPassword)
	releaseHash()
	if err != nil {
		return fmt.Errorf("hash password: %w", err)
	}
	err = pgstore.WithTx(ctx, s.pool, func(ctx context.Context, q *sqlcdb.Queries) error {
		n, err := q.UpdateUserPasswordHash(ctx, sqlcdb.UpdateUserPasswordHashParams{
			Username:     username,
			PasswordHash: hash,
		})
		if err != nil {
			return err
		}
		if n == 0 {
			return pgx.ErrNoRows
		}
		_, err = q.DeleteSessionsByUsername(ctx, username)
		return err
	})
	if err != nil {
		return err
	}
	s.cache.RevokeUser(username, "password reset")
	return nil
}

// ResolveCookie returns an active SessionEntry from cache, falling back to Postgres on cache miss.
func (s *Service) ResolveCookie(ctx context.Context, cookie string) (session.SessionEntry, bool, error) {
	if cookie == "" {
		return session.SessionEntry{}, false, nil
	}
	now := s.clk.Now()
	if cached, ok := s.cache.GetByCookie(cookie, now); ok {
		return cached, true, nil
	}
	q := sqlcdb.New(s.pool)
	row, err := q.GetSessionByCookie(ctx, sqlcdb.GetSessionByCookieParams{
		Cookie:    cookie,
		ExpiresAt: now,
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return session.SessionEntry{}, false, nil
		}
		return session.SessionEntry{}, false, fmt.Errorf("lookup session by cookie: %w", err)
	}
	user, err := q.GetUserByUsername(ctx, row.Username)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return session.SessionEntry{}, false, nil
		}
		return session.SessionEntry{}, false, fmt.Errorf("lookup session user: %w", err)
	}
	if user.Disabled {
		return session.SessionEntry{}, false, nil
	}
	entry := session.SessionEntry{
		Token:     row.Token,
		Username:  row.Username,
		Cookie:    row.Cookie,
		ExpiresAt: row.ExpiresAt,
	}
	s.cache.PutSession(entry)
	return entry, true, nil
}

// ResolveToken returns an active SessionEntry by loginToken from cache or Postgres.
func (s *Service) ResolveToken(ctx context.Context, token string) (session.SessionEntry, bool, error) {
	if token == "" {
		return session.SessionEntry{}, false, nil
	}
	now := s.clk.Now()
	if cached, ok := s.cache.GetByToken(token, now); ok {
		return cached, true, nil
	}
	q := sqlcdb.New(s.pool)
	row, err := q.GetSessionByToken(ctx, sqlcdb.GetSessionByTokenParams{
		Token:     token,
		ExpiresAt: now,
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return session.SessionEntry{}, false, nil
		}
		return session.SessionEntry{}, false, fmt.Errorf("lookup session by token: %w", err)
	}
	user, err := q.GetUserByUsername(ctx, row.Username)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return session.SessionEntry{}, false, nil
		}
		return session.SessionEntry{}, false, fmt.Errorf("lookup session user: %w", err)
	}
	if user.Disabled {
		return session.SessionEntry{}, false, nil
	}
	entry := session.SessionEntry{
		Token:     row.Token,
		Username:  row.Username,
		Cookie:    row.Cookie,
		ExpiresAt: row.ExpiresAt,
	}
	s.cache.PutSession(entry)
	return entry, true, nil
}

func validCredentials(username, password string) bool {
	if len(password) < 6 || len(password) > 128 {
		return false
	}
	runeCount := utf8.RuneCountInString(username)
	if runeCount < 3 || runeCount > 32 {
		return false
	}
	for _, r := range username {
		if r < 0x21 || r == 0x7f || strings.ContainsRune("<>&", r) {
			return false
		}
	}
	return true
}

func randomHex(numBytes int) (string, error) {
	buf := make([]byte, numBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("generate random token: %w", err)
	}
	return hex.EncodeToString(buf), nil
}
