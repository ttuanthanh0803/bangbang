// Package httpserver implements HTTP endpoints, static asset serving,
// and WebSocket routing for BangBang Go server.
package httpserver

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"time"

	"github.com/bangbang/server-go/internal/app/auth"
	"github.com/bangbang/server-go/internal/netutil"
)

const maxAuthBodyBytes = 4096

type authPayload struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

// RegisterAuthRoutes registers /api/register, /api/login, /api/session, and /api/logout on mux.
func RegisterAuthRoutes(mux *http.ServeMux, svc *auth.Service, secureCookies bool, logger *slog.Logger) {
	RegisterAuthRoutesWithProxies(mux, svc, secureCookies, nil, logger)
}

// RegisterAuthRoutesWithProxies registers auth routes extracting real client IPs from trustedProxies.
func RegisterAuthRoutesWithProxies(mux *http.ServeMux, svc *auth.Service, secureCookies bool, trustedProxies []netip.Prefix, logger *slog.Logger) {
	if logger == nil {
		logger = slog.Default()
	}
	mux.HandleFunc("POST /api/register", func(w http.ResponseWriter, r *http.Request) {
		payload, ok := readAuthPayload(w, r)
		if !ok {
			return
		}
		clientIP := netutil.ExtractHTTPClientIP(r, trustedProxies)
		res, err := svc.Register(r.Context(), clientIP, payload.Username, payload.Password)
		if err != nil {
			logger.Error("register failed", slog.Any("err", err))
			writeJSON(w, http.StatusInternalServerError, auth.ResponseBody{Success: false, Message: "Lỗi máy chủ xác thực."})
			return
		}
		writeAuthResult(w, r, res, secureCookies)
	})

	mux.HandleFunc("POST /api/login", func(w http.ResponseWriter, r *http.Request) {
		payload, ok := readAuthPayload(w, r)
		if !ok {
			return
		}
		clientIP := netutil.ExtractHTTPClientIP(r, trustedProxies)
		res, err := svc.Login(r.Context(), clientIP, payload.Username, payload.Password)
		if err != nil {
			logger.Error("login failed", slog.Any("err", err))
			writeJSON(w, http.StatusInternalServerError, auth.ResponseBody{Success: false, Message: "Lỗi máy chủ xác thực."})
			return
		}
		writeAuthResult(w, r, res, secureCookies)
	})

	mux.HandleFunc("POST /api/session", func(w http.ResponseWriter, r *http.Request) {
		res, err := svc.RefreshSession(r.Context(), ReadSessionCookie(r))
		if err != nil {
			logger.Error("session refresh failed", slog.Any("err", err))
			writeJSON(w, http.StatusInternalServerError, auth.ResponseBody{Success: false})
			return
		}
		writeAuthResult(w, r, res, secureCookies)
	})

	mux.HandleFunc("POST /api/logout", func(w http.ResponseWriter, r *http.Request) {
		res, err := svc.Logout(r.Context(), ReadSessionCookie(r))
		if err != nil {
			logger.Error("logout failed", slog.Any("err", err))
			writeJSON(w, http.StatusInternalServerError, auth.ResponseBody{Success: false})
			return
		}
		writeAuthResult(w, r, res, secureCookies)
	})
}

// ReadSessionCookie extracts the bb_web_session cookie value from r.
func ReadSessionCookie(r *http.Request) string {
	c, err := r.Cookie(auth.CookieName)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(c.Value)
}

// ClientIP returns the remote IP address parsed from r.RemoteAddr without trusting X-Forwarded-For.
func ClientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(strings.TrimSpace(r.RemoteAddr))
	if err == nil && host != "" {
		return host
	}
	if ip := net.ParseIP(strings.TrimSpace(r.RemoteAddr)); ip != nil {
		return ip.String()
	}
	return r.RemoteAddr
}

func readAuthPayload(w http.ResponseWriter, r *http.Request) (authPayload, bool) {
	r.Body = http.MaxBytesReader(w, r.Body, maxAuthBodyBytes)
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeJSON(w, http.StatusRequestEntityTooLarge, auth.ResponseBody{Success: false, Message: "Dữ liệu quá lớn."})
			return authPayload{}, false
		}
		return authPayload{}, true
	}
	if len(strings.TrimSpace(string(raw))) == 0 {
		return authPayload{}, true
	}
	var payload authPayload
	if err := json.Unmarshal(raw, &payload); err != nil {
		return authPayload{}, true
	}
	return payload, true
}

func writeAuthResult(w http.ResponseWriter, r *http.Request, res auth.Result, secureCookies bool) {
	isSecure := secureCookies || r.TLS != nil
	if res.ClearCookie {
		http.SetCookie(w, &http.Cookie{
			Name:     auth.CookieName,
			Value:    "",
			Path:     "/",
			MaxAge:   -1,
			Expires:  time.Unix(0, 0).UTC(),
			HttpOnly: true,
			SameSite: http.SameSiteLaxMode,
			Secure:   isSecure,
		})
	} else if res.SetCookie != "" {
		http.SetCookie(w, &http.Cookie{
			Name:     auth.CookieName,
			Value:    res.SetCookie,
			Path:     "/",
			MaxAge:   86400,
			HttpOnly: true,
			SameSite: http.SameSiteLaxMode,
			Secure:   isSecure,
		})
	}
	writeJSON(w, res.StatusCode, res.Body)
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=UTF-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(payload)
}
