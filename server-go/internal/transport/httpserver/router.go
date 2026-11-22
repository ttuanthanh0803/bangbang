package httpserver

import (
	"encoding/json"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/bangbang/server-go/internal/app/auth"
	"github.com/bangbang/server-go/internal/app/lobby"
	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/gamedata"
	"github.com/bangbang/server-go/internal/store/postgres/sqlcdb"
	"github.com/bangbang/server-go/internal/transport/wsbridge"
)

// Options wires all HTTP dependencies for the Go server.
type Options struct {
	Pool            *pgxpool.Pool
	Catalog         *gamedata.Catalog
	AuthSvc         *auth.Service
	WSHandler       *wsbridge.Handler
	Clock           clock.Clock
	Logger          *slog.Logger
	WWWDir          string
	LaunchID        string
	SecureCookies   bool
	EnableAdminBuff bool
	StartedAt       func() int64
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

	if opts.AuthSvc != nil {
		RegisterAuthRoutes(mux, opts.AuthSvc, opts.SecureCookies, logger)
		if opts.Pool != nil {
			RegisterBotSetupRoutes(mux, opts.AuthSvc, opts.Pool, logger)
		}
	}
	if opts.WSHandler != nil {
		mux.Handle("/html5/ws", opts.WSHandler)
	}

	mux.HandleFunc("POST /api/admin/buff-91", func(w http.ResponseWriter, r *http.Request) {
		if !opts.EnableAdminBuff {
			http.NotFound(w, r)
			return
		}
		if !isLoopbackRequest(r) {
			http.Error(w, "Admin endpoint is loopback-only", http.StatusForbidden)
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
			if !isLoopbackRequest(r) || !opts.EnableAdminBuff {
				status := http.StatusForbidden
				if !opts.EnableAdminBuff && isLoopbackRequest(r) {
					status = http.StatusNotFound
				}
				http.Error(w, "Forbidden", status)
				return
			}
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("X-Content-Type-Options", "nosniff")
			w.Header().Set("X-Frame-Options", "DENY")
		}

		if r.Method == http.MethodGet || r.Method == http.MethodPost {
			if handleCAPI(w, r, opts.Pool, opts.Catalog, clk) {
				return
			}
		}

		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.NotFound(w, r)
			return
		}
		serveStaticWWW(w, r, opts.WWWDir)
	})

	return mux
}

func serveStaticWWW(w http.ResponseWriter, r *http.Request, wwwDir string) {
	if wwwDir == "" {
		http.NotFound(w, r)
		return
	}
	reqPath := r.URL.Path
	if strings.Contains(reqPath, "..") {
		http.Error(w, "Invalid path", http.StatusBadRequest)
		return
	}
	cleaned := path.Clean("/" + reqPath)
	if cleaned == "/" || cleaned == "/index.html" {
		cleaned = "/index.html"
	}
	absRoot, err := filepath.Abs(wwwDir)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	target := filepath.Join(absRoot, filepath.FromSlash(strings.TrimPrefix(cleaned, "/")))
	if !strings.HasPrefix(target, absRoot+string(filepath.Separator)) && target != absRoot {
		http.Error(w, "Invalid path", http.StatusBadRequest)
		return
	}

	if info, err := os.Stat(target); err != nil {
		if strings.HasSuffix(strings.ToLower(cleaned), ".xml") {
			writeRaw(w, http.StatusOK, "application/xml; charset=utf-8",
				[]byte(`<?xml version="1.0" encoding="utf-8"?><config><localDatas></localDatas></config>`))
			return
		}
		http.NotFound(w, r)
		return
	} else if info.IsDir() {
		index := filepath.Join(target, "index.html")
		if _, err := os.Stat(index); err != nil {
			http.NotFound(w, r)
			return
		}
		target = index
	}

	http.ServeFile(w, r, target)
}

func isAdminPath(raw string) bool {
	decoded, err := url.PathUnescape(raw)
	if err != nil {
		decoded = raw
	}
	norm := path.Clean("/" + decoded)
	return norm == "/admin/buff" || strings.HasPrefix(norm, "/admin/buff/") || strings.HasPrefix(norm, "/api/admin/")
}

func isLoopbackRequest(r *http.Request) bool {
	ipStr := ClientIP(r)
	ip := net.ParseIP(ipStr)
	return ip != nil && ip.IsLoopback()
}

func unmarshalRaw(raw json.RawMessage, dst any) error {
	if len(raw) == 0 {
		return nil
	}
	return json.Unmarshal(raw, dst)
}
