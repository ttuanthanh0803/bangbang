package httpserver

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/bangbang/server-go/internal/app/auth"
	"github.com/bangbang/server-go/internal/domain/bots"
	"github.com/bangbang/server-go/internal/store/postgres/sqlcdb"
)

const maxBotSetupBodyBytes = 8192

// RegisterBotSetupRoutes registers cookie-authenticated /api/bots/get and /api/bots/save endpoints.
// Saved setups are strictly scoped to practice/custom rooms per ADR-0008.
func RegisterBotSetupRoutes(mux *http.ServeMux, authSvc *auth.Service, pool *pgxpool.Pool, logger *slog.Logger) {
	if logger == nil {
		logger = slog.Default()
	}

	mux.HandleFunc("POST /api/bots/get", func(w http.ResponseWriter, r *http.Request) {
		prof, ok := authenticateProfile(w, r, authSvc, pool, logger)
		if !ok {
			return
		}
		setup := bots.DefaultSetup()
		row, err := sqlcdb.New(pool).GetCustomBotSetup(r.Context(), prof.ProfileID)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			logger.Error("get custom bot setup failed", slog.Int64("profile_id", prof.ProfileID), slog.Any("err", err))
			writeJSON(w, http.StatusInternalServerError, map[string]any{
				"ok":      false,
				"success": false,
				"message": "Không thể tải cấu hình bot.",
			})
			return
		}
		if err == nil {
			var parsed bots.Setup
			if json.Unmarshal(row.Setup, &parsed) == nil {
				if valid, vErr := bots.ValidateSetup(parsed); vErr == nil {
					setup = valid
				}
			}
		}
		normalizeSetupSlices(&setup)
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":       true,
			"success":  true,
			"setup":    setup,
			"modes":    bots.ModeMaps,
			"ai_tanks": bots.AITankNames(),
			"tanks":    bots.AITankNames(),
		})
	})

	mux.HandleFunc("POST /api/bots/save", func(w http.ResponseWriter, r *http.Request) {
		prof, ok := authenticateProfile(w, r, authSvc, pool, logger)
		if !ok {
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, maxBotSetupBodyBytes)
		rawBody, err := io.ReadAll(r.Body)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{
				"ok":      false,
				"success": false,
				"message": "Dữ liệu cấu hình bot không hợp lệ.",
			})
			return
		}
		var req bots.Setup
		if err := json.Unmarshal(rawBody, &req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{
				"ok":      false,
				"success": false,
				"message": "JSON cấu hình bot không hợp lệ.",
			})
			return
		}
		valid, err := bots.ValidateSetup(req)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{
				"ok":      false,
				"success": false,
				"message": err.Error(),
			})
			return
		}
		normalizeSetupSlices(&valid)
		encoded, err := json.Marshal(valid)
		if err != nil {
			logger.Error("marshal validated bot setup failed", slog.Any("err", err))
			writeJSON(w, http.StatusInternalServerError, map[string]any{
				"ok":      false,
				"success": false,
				"message": "Không thể lưu cấu hình bot.",
			})
			return
		}
		if err := sqlcdb.New(pool).UpsertCustomBotSetup(r.Context(), sqlcdb.UpsertCustomBotSetupParams{
			ProfileID: prof.ProfileID,
			Setup:     encoded,
		}); err != nil {
			logger.Error("upsert custom bot setup failed", slog.Int64("profile_id", prof.ProfileID), slog.Any("err", err))
			writeJSON(w, http.StatusInternalServerError, map[string]any{
				"ok":      false,
				"success": false,
				"message": "Không thể lưu cấu hình bot.",
			})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":      true,
			"success": true,
			"setup":   valid,
			"tanks":   bots.AITankNames(),
		})
	})
}

func authenticateProfile(
	w http.ResponseWriter,
	r *http.Request,
	authSvc *auth.Service,
	pool *pgxpool.Pool,
	logger *slog.Logger,
) (sqlcdb.Profile, bool) {
	if authSvc == nil || pool == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{
			"ok":      false,
			"success": false,
			"message": "Dịch vụ xác thực chưa sẵn sàng.",
		})
		return sqlcdb.Profile{}, false
	}
	entry, ok, err := authSvc.ResolveCookie(r.Context(), ReadSessionCookie(r))
	if err != nil {
		logger.Error("resolve bot setup cookie failed", slog.Any("err", err))
		writeJSON(w, http.StatusInternalServerError, map[string]any{
			"ok":      false,
			"success": false,
			"message": "Lỗi xác thực phiên đăng nhập.",
		})
		return sqlcdb.Profile{}, false
	}
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]any{
			"ok":      false,
			"success": false,
			"message": "Chưa đăng nhập.",
		})
		return sqlcdb.Profile{}, false
	}
	prof, err := sqlcdb.New(pool).GetProfileByUsername(r.Context(), entry.Username)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeJSON(w, http.StatusUnauthorized, map[string]any{
				"ok":      false,
				"success": false,
				"message": "Không tìm thấy hồ sơ người chơi.",
			})
			return sqlcdb.Profile{}, false
		}
		logger.Error("load profile for bot setup failed", slog.String("username", entry.Username), slog.Any("err", err))
		writeJSON(w, http.StatusInternalServerError, map[string]any{
			"ok":      false,
			"success": false,
			"message": "Không thể tải hồ sơ người chơi.",
		})
		return sqlcdb.Profile{}, false
	}
	return prof, true
}

func normalizeSetupSlices(s *bots.Setup) {
	if s.Allies == nil {
		s.Allies = []int{}
	}
	if s.Enemies == nil {
		s.Enemies = []int{}
	}
}
