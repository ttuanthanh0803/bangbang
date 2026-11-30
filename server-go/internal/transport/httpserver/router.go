package httpserver

import (
	"encoding/json"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"path"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/bangbang/server-go/internal/app/auth"
	"github.com/bangbang/server-go/internal/app/economy"
	"github.com/bangbang/server-go/internal/app/lobby"
	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/gamedata"
	"github.com/bangbang/server-go/internal/netutil"
	"github.com/bangbang/server-go/internal/store/postgres/sqlcdb"
	"github.com/bangbang/server-go/internal/transport/wsbridge"
)

// Options wires all HTTP dependencies for the Go server.
type Options struct {
	Pool               *pgxpool.Pool
	Catalog            *gamedata.Catalog
	AuthSvc            *auth.Service
	WSHandler          *wsbridge.Handler
	Clock              clock.Clock
	Logger             *slog.Logger
	WWWDir             string
	AssetR2URL         string
	AssetPreferR2      bool
	AssetR2Redirect    bool
	AssetFallbackURL   string
	AssetCacheFallback bool
	AssetHTTPClient    *http.Client
	LaunchID           string
	AdvertiseHost      string
	TCPPort            uint16
	SecureCookies      bool
	EnableAdminBuff         bool
	AdminKey                string
	TrustedProxies          []netip.Prefix
	LeaderboardCacheTTL     time.Duration
	DisableLeaderboardCache bool
	StartedAt               func() int64
}

// NewMux constructs the complete HTTP/WS router preserving health, auth, WS, /capi*,
// character_info, static www/, and loopback-guarded admin endpoints.
func NewMux(opts Options) http.Handler {
	clk := opts.Clock
	if clk == nil {
		clk = clock.NewReal()
	}
	logger := opts.Logger
	if logger == nil {
		logger = slog.Default()
	}
	startedAt := clk.Now()
	capi := newCAPIHandler(opts.Pool, opts.Catalog, clk, opts.LeaderboardCacheTTL, opts.DisableLeaderboardCache)
	assets := newAssetServer(assetConfig{
		WWWDir:        opts.WWWDir,
		R2URL:         opts.AssetR2URL,
		PreferR2:      opts.AssetPreferR2,
		RedirectR2:    opts.AssetR2Redirect,
		FallbackURL:   opts.AssetFallbackURL,
		CacheFallback: opts.AssetCacheFallback,
		HTTPClient:    opts.AssetHTTPClient,
		AdvertiseHost: opts.AdvertiseHost,
		TCPPort:       opts.TCPPort,
		Logger:        logger,
	})

	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {
		storageKind := "none"
		ok := true
		if opts.Pool != nil {
			storageKind = "postgres"
			if err := opts.Pool.Ping(r.Context()); err != nil {
				ok = false
			}
		}
		tables := 0
		if opts.Catalog != nil {
			tables = opts.Catalog.TableCount()
		}
		uptime := clk.Since(startedAt).Milliseconds()
		if opts.StartedAt != nil {
			uptime = opts.StartedAt()
		}
		status := http.StatusOK
		if !ok {
			status = http.StatusServiceUnavailable
		}
		writeJSON(w, status, map[string]any{
			"ok":              ok,
			"service":         "bangbang-go",
			"storage":         storageKind,
			"instance":        opts.LaunchID,
			"gamedata_tables": tables,
			"uptime_ms":       uptime,
		})
	})

	r2Base := strings.TrimRight(opts.AssetR2URL, "/")
	mux.HandleFunc("GET /api/client-config", func(w http.ResponseWriter, r *http.Request) {
		assetBaseURL := ""
		if r2Base != "" && opts.AssetR2Redirect && !isLoopbackHostHeader(r.Host) {
			assetBaseURL = r2Base + "/"
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"assetBaseUrl": assetBaseURL,
		})
	})

	if opts.AuthSvc != nil {
		RegisterAuthRoutesWithProxies(mux, opts.AuthSvc, opts.SecureCookies, opts.TrustedProxies, logger)
		if opts.Pool != nil {
			RegisterBotSetupRoutes(mux, opts.AuthSvc, opts.Pool, logger)
		}
	}
	if opts.WSHandler != nil {
		mux.Handle("/html5/ws", opts.WSHandler)
	}
	adminEnabled := opts.EnableAdminBuff && opts.Pool != nil && opts.AdminKey != ""
	socialAdmin := NewSocialAdminHandler(opts.Pool, opts.Catalog, clk, opts.AdminKey, adminEnabled)
	if adminEnabled {
		mux.Handle("POST /admin/buff", socialAdmin)
		mux.Handle("GET /admin/accounts", socialAdmin)
		mux.Handle("POST /admin/accounts/disable", socialAdmin)
		mux.Handle("POST /admin/accounts/enable", socialAdmin)
		mux.Handle("POST /admin/accounts/reset-password", socialAdmin)
		mux.Handle("POST /admin/mail/send", socialAdmin)
	}
	mux.Handle("GET /api/admin/session", socialAdmin)
	mux.Handle("POST /api/admin/session", socialAdmin)
	mux.Handle("POST /api/admin/unlock", socialAdmin)
	mux.Handle("POST /api/admin/logout", socialAdmin)
	mux.Handle("GET /api/admin/logging", socialAdmin)
	mux.Handle("POST /api/admin/logging", socialAdmin)
	mux.Handle("GET /api/admin/accounts", socialAdmin)
	mux.Handle("GET /api/admin/accounts/receipt", socialAdmin)
	mux.Handle("POST /api/admin/accounts/preview", socialAdmin)
	mux.Handle("POST /api/admin/accounts/execute", socialAdmin)
	mux.Handle("POST /api/admin/accounts/cancel", socialAdmin)
	mux.Handle("GET /api/admin/recipients", socialAdmin)
	mux.Handle("GET /api/admin/catalog", socialAdmin)
	mux.Handle("POST /api/admin/mail/preview", socialAdmin)
	mux.Handle("POST /api/admin/mail/send", socialAdmin)

	mux.HandleFunc("POST /api/admin/buff-91", func(w http.ResponseWriter, r *http.Request) {
		if !opts.EnableAdminBuff {
			http.NotFound(w, r)
			return
		}
		if !isDirectLoopbackAdminRequest(r) {
			http.Error(w, "Admin endpoint is loopback-only", http.StatusForbidden)
			return
		}
		if opts.AdminKey == "" || !economy.VerifyAdminKey(opts.AdminKey, extractAdminKeyHeader(r)) {
			http.Error(w, "Forbidden", http.StatusForbidden)
			return
		}
		if opts.Pool == nil || opts.Catalog == nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]any{"success": false, "message": "storage unavailable"})
			return
		}
		var req struct {
			Username  string `json:"username"`
			ProfileID int64  `json:"profile_id"`
		}
		r.Body = http.MaxBytesReader(w, r.Body, maxAuthBodyBytes)
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"success": false, "message": "invalid json"})
			return
		}
		pid := req.ProfileID
		if pid == 0 && strings.TrimSpace(req.Username) != "" {
			p, err := sqlcdb.New(opts.Pool).GetProfileByUsername(r.Context(), strings.TrimSpace(req.Username))
			if err != nil {
				writeJSON(w, http.StatusNotFound, map[string]any{"success": false, "message": "profile not found"})
				return
			}
			pid = p.ProfileID
		}
		if pid == 0 {
			writeJSON(w, http.StatusBadRequest, map[string]any{"success": false, "message": "username or profile_id required"})
			return
		}
		granted, err := lobby.BuffProfileAll91Tanks(r.Context(), opts.Pool, opts.Catalog, clk, pid)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"success": false, "message": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"success": true, "profile_id": pid, "tanks": granted})
	})

	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if isAdminPath(r.URL.Path) {
			if !isDirectLoopbackAdminRequest(r) {
				http.Error(w, "Forbidden", http.StatusForbidden)
				return
			}
			if !opts.EnableAdminBuff {
				http.Error(w, "Not Found", http.StatusNotFound)
				return
			}
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("X-Content-Type-Options", "nosniff")
			w.Header().Set("Referrer-Policy", "no-referrer")
			w.Header().Set("X-Frame-Options", "DENY")
			w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self'; connect-src 'self'; frame-ancestors 'none'; object-src 'none'; base-uri 'none'; form-action 'self'")
		}

		if r.Method == http.MethodGet || r.Method == http.MethodPost {
			if capi.handle(w, r) {
				return
			}
		}

		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.NotFound(w, r)
			return
		}
		assets.ServeHTTP(w, r)
	})

	return mux
}

func isAdminPath(raw string) bool {
	decoded, err := url.PathUnescape(raw)
	if err != nil {
		decoded = raw
	}
	norm := path.Clean("/" + decoded)
	return norm == "/admin" || strings.HasPrefix(norm, "/admin/") ||
		norm == "/api/admin" || strings.HasPrefix(norm, "/api/admin/")
}

func isDirectLoopbackAdminRequest(r *http.Request) bool {
	if netutil.HasProxyHeaders(r.Header) {
		return false
	}
	ipStr := ClientIP(r)
	ip := net.ParseIP(ipStr)
	return ip != nil && ip.IsLoopback()
}

func extractAdminKeyHeader(r *http.Request) string {
	if provided := r.Header.Get("X-Admin-Key"); provided != "" {
		return provided
	}
	if authHdr := r.Header.Get("Authorization"); strings.HasPrefix(authHdr, "Bearer ") {
		return strings.TrimPrefix(authHdr, "Bearer ")
	}
	return ""
}

func unmarshalRaw(raw json.RawMessage, dst any) error {
	if len(raw) == 0 {
		return nil
	}
	return json.Unmarshal(raw, dst)
}
