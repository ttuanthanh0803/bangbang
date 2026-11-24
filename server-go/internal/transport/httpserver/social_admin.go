package httpserver

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/bangbang/server-go/internal/app/economy"
	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/gamedata"
	"github.com/bangbang/server-go/internal/store/postgres/sqlcdb"
)

var guildHTTPRoutes = map[string]struct{}{
	"cguildjoinlist.php":      {},
	"cguildinfo.php":          {},
	"cteaminfo.php":           {},
	"cteamplace.php":          {},
	"goodsshopquickquery.php": {},
	"cguildlist.php":          {},
	"cteamserverlist.php":     {},
	"cteammember.php":         {},
	"cleaguelist.php":         {},
}

func isGuildHTTPRoute(name string) bool {
	_, ok := guildHTTPRoutes[name]
	return ok
}

func handleGuildHTTP(w http.ResponseWriter, r *http.Request, pool *pgxpool.Pool, catalog *gamedata.Catalog, clk clock.Clock, name string, qs url.Values) {
	if clk == nil {
		clk = clock.NewReal()
	}
	if name == "goodsshopquickquery.php" {
		rawXML := buildGuildQuickShopXML(qs, clk.Now().Unix())
		writeRaw(w, http.StatusOK, "application/xml; charset=utf-8", rawXML)
		return
	}
	if name == "cleaguelist.php" {
		writeRaw(w, http.StatusOK, "application/xml; charset=utf-8",
			[]byte(`<?xml version="1.0" encoding="utf-8"?><query state="1" success="1"></query>`))
		return
	}
	if pool == nil {
		writeGuildFallback(w, name)
		return
	}

	ctx := r.Context()
	q := sqlcdb.New(pool)

	switch name {
	case "cteamplace.php":
		writeJSON(w, http.StatusOK, map[string]any{"rank": 0, "score": 0, "wins": 0, "loses": 0})

	case "cteammember.php":
		tid, _ := strconv.ParseInt(qs.Get("tid"), 10, 64)
		t, err := q.GetGuildTeamByID(ctx, tid)
		if err != nil {
			writeJSON(w, http.StatusOK, []any{})
			return
		}
		members, err := q.ListGuildMembersByTeam(ctx, tid)
		if err != nil {
			writeJSON(w, http.StatusOK, []any{})
			return
		}
		rows := make([]map[string]any, 0, len(members))
		for _, m := range members {
			p, err := q.GetProfileByID(ctx, m.ProfileID)
			if err != nil {
				continue
			}
			post := 0
			if t.LeaderProfileID == m.ProfileID {
				post = 5
			}
			rows = append(rows, map[string]any{
				"char_uuid":         p.CharUuid,
				"char_name":         p.Name,
				"char_level":        p.Level,
				"char_oid":          m.ProfileID,
				"team_post":         post,
				"team_name":         t.Name,
				"char_elo":          0,
				"team_merit":        m.Merit,
				"char_viptime":      0,
				"char_superviptime": 0,
				"char_vippoints":    0,
				"elo_section_id":    0,
			})
		}
		writeJSON(w, http.StatusOK, rows)

	case "cguildinfo.php":
		var g sqlcdb.Guild
		var err error
		if qs.Has("gid") {
			gid, _ := strconv.ParseInt(qs.Get("gid"), 10, 64)
			g, err = q.GetGuildByID(ctx, gid)
		} else {
			g, err = q.GetGuildByName(ctx, qs.Get("gn"))
		}
		if err != nil {
			writeRaw(w, http.StatusOK, "application/json; charset=utf-8", nil)
			return
		}
		writeJSON(w, http.StatusOK, buildGuildDetail(ctx, q, g))

	case "cteaminfo.php":
		tid, _ := strconv.ParseInt(qs.Get("tid"), 10, 64)
		t, err := q.GetGuildTeamByID(ctx, tid)
		if err != nil {
			writeRaw(w, http.StatusOK, "application/json; charset=utf-8", nil)
			return
		}
		writeJSON(w, http.StatusOK, buildTeamRow(ctx, q, t))

	case "cguildjoinlist.php":
		page := max(0, parseQueryInt(qs, "p", 0))
		size := max(1, min(100, parseQueryInt(qs, "li", 10)))
		guilds, err := q.ListGuilds(ctx)
		if err != nil {
			writeGuildFallback(w, name)
			return
		}
		if char := qs.Get("char"); char != "" {
			p, err := q.GetProfileByNameOrUUID(ctx, char)
			if err != nil {
				writeJSON(w, http.StatusOK, map[string]any{"amount": 0, "datas": []any{}})
				return
			}
			filtered := guilds[:0]
			for _, g := range guilds {
				if (g.Settings&2) == 0 && int32(p.Level) >= g.MinLevel && g.MinLadder == 0 {
					filtered = append(filtered, g)
				}
			}
			guilds = filtered
		}
		start := min(page*size, len(guilds))
		end := min((page+1)*size, len(guilds))
		datas := make([]map[string]any, 0, end-start)
		for _, g := range guilds[start:end] {
			datas = append(datas, buildGuildListRow(ctx, q, catalog, g))
		}
		writeJSON(w, http.StatusOK, map[string]any{"amount": len(guilds), "datas": datas})

	case "cguildlist.php":
		page := max(1, parseQueryInt(qs, "p", 1))
		size := max(1, min(100, parseQueryInt(qs, "li", 10)))
		guilds, err := q.ListGuilds(ctx)
		if err != nil {
			writeGuildFallback(w, name)
			return
		}
		sort.SliceStable(guilds, func(i, j int) bool {
			if guilds[i].Level != guilds[j].Level {
				return guilds[i].Level > guilds[j].Level
			}
			return guilds[i].ID < guilds[j].ID
		})
		rows := make([]map[string]any, 0, len(guilds))
		for idx, g := range guilds {
			row := buildGuildListRow(ctx, q, catalog, g)
			teams, _ := q.ListGuildTeamsByGuild(ctx, g.ID)
			teamLvlSum := int32(0)
			for _, t := range teams {
				teamLvlSum += t.Level
			}
			row["rank"] = idx + 1
			row["guild_teamlevel"] = teamLvlSum
			row["guild_month_liveness"] = 0
			row["guild_leader_yl"] = 0
			row["guild_leader_iyy"] = 0
			row["guild_leader_ihy"] = 0
			row["guild_leader_bl"] = 0
			row["guild_leader_iyb"] = 0
			row["guild_leader_ihb"] = 0
			rows = append(rows, row)
		}
		start := min((page-1)*size, len(rows))
		end := min(page*size, len(rows))
		writeJSON(w, http.StatusOK, map[string]any{"amount": len(rows), "datas": rows[start:end]})

	case "cteamserverlist.php":
		page := max(1, parseQueryInt(qs, "p", 1))
		size := max(1, min(100, parseQueryInt(qs, "li", 10)))
		teams, err := q.ListAllGuildTeams(ctx)
		if err != nil {
			writeGuildFallback(w, name)
			return
		}
		byLevel := qs.Get("s") == "" || qs.Get("s") == "level"
		if byLevel {
			sort.SliceStable(teams, func(i, j int) bool {
				if teams[i].Level != teams[j].Level {
					return teams[i].Level > teams[j].Level
				}
				return teams[i].ID < teams[j].ID
			})
		}
		rows := make([]map[string]any, 0, len(teams))
		for idx, t := range teams {
			row := buildTeamRow(ctx, q, t)
			if byLevel {
				row["rank"] = idx + 1
			}
			rows = append(rows, row)
		}
		start := min((page-1)*size, len(rows))
		end := min(page*size, len(rows))
		writeJSON(w, http.StatusOK, map[string]any{"amount": len(rows), "datas": rows[start:end]})
	}
}

func writeGuildFallback(w http.ResponseWriter, name string) {
	switch name {
	case "cteammember.php":
		writeJSON(w, http.StatusOK, []any{})
	case "cguildlist.php", "cteamserverlist.php", "cguildjoinlist.php":
		writeJSON(w, http.StatusOK, map[string]any{"amount": 0, "datas": []any{}})
	default:
		writeRaw(w, http.StatusOK, "application/json; charset=utf-8", nil)
	}
}

func buildGuildQuickShopXML(qs url.Values, nowSec int64) []byte {
	ident, _ := strconv.Atoi(qs.Get("tid"))
	isCard := ident == economy.GuildCardCreateID || ident == economy.GuildCardRenameID || ident == economy.GuildCardRenameTeamID
	isDonate := ident == economy.GuildDonationItem
	amount := 0
	if isCard || isDonate {
		amount = 1
	}
	var b strings.Builder
	b.WriteString(xml.Header)
	fmt.Fprintf(&b, `<query amount="%d" cur_time="%d">`, amount, nowSec)
	if amount == 1 {
		coinType := 2
		price1 := economy.GuildCardPrice
		coinType2 := 0
		price21 := 0
		if isDonate {
			coinType = 1
			price1 = 1
			coinType2 = 2
			price21 = 100
		}
		fmt.Fprintf(
			&b,
			`<row goods_id="%d" first_label="100" second_label="0" goods_type="4" template_oid="%d" limit_level="0" vip_level="0" count_1="0" count_2="0" count_3="0" coin_type="%d" price1="%d" price2="0" price3="0" coin_type2="%d" price2_1="%d" price2_2="0" price2_3="0" is_new="0" is_hot="0" is_agio="0" is_limit_time="0" is_limit_count="0" can_use_gift="0" slot_no="0" goods_uuid="guild-goods-%d" />`,
			economy.GuildGoodsBase+ident, ident, coinType, price1, coinType2, price21, ident,
		)
	}
	b.WriteString(`</query>`)
	return []byte(b.String())
}

func buildGuildListRow(ctx context.Context, q *sqlcdb.Queries, catalog *gamedata.Catalog, g sqlcdb.Guild) map[string]any {
	leader, _ := q.GetProfileByID(ctx, g.LeaderProfileID)
	members, _ := q.ListGuildMembersByGuild(ctx, g.ID)
	teamCount := 1
	if catalog != nil {
		if row, err := catalog.TableRow("GuildTemplate_table.xml", map[string]string{
			"nLevel": strconv.Itoa(int(g.Level)),
		}); err == nil {
			if n, err := strconv.Atoi(row["nTeamCount"]); err == nil && n > 0 {
				teamCount = n
			}
		}
	}
	return map[string]any{
		"guild_id":               g.ID,
		"guild_name":             g.Name,
		"guild_leader":           leader.Name,
		"guild_leader_level":     leader.Level,
		"guild_leader_mil_level": 0,
		"guild_leader_vippoint":  0,
		"guild_leader_vip":       0,
		"guild_leader_super_vip": 0,
		"guild_number":           len(members),
		"guild_maxnum":           10 * teamCount,
		"guild_level":            g.Level,
		"guild_coin":             g.Coin,
		"guild_active":           0,
		"guild_level_limit":      g.MinLevel,
		"guild_ladder_limit":     g.MinLadder,
		"guild_notice":           g.Recruit,
		"auto_join":              (g.Settings & 1) != 0,
	}
}

func buildGuildDetail(ctx context.Context, q *sqlcdb.Queries, g sqlcdb.Guild) map[string]any {
	leader, _ := q.GetProfileByID(ctx, g.LeaderProfileID)
	members, _ := q.ListGuildMembersByGuild(ctx, g.ID)
	teams, _ := q.ListGuildTeamsByGuild(ctx, g.ID)
	allTeams := make([]map[string]any, 0, len(teams))
	for _, t := range teams {
		var tLeaderName string
		var tLeaderLvl int16
		if t.LeaderProfileID > 0 {
			if p, err := q.GetProfileByID(ctx, t.LeaderProfileID); err == nil {
				tLeaderName = p.Name
				tLeaderLvl = p.Level
			}
		}
		cnt, _ := q.CountGuildMembersByTeam(ctx, t.ID)
		allTeams = append(allTeams, map[string]any{
			"nTeamId":                 t.ID,
			"szTeamName":              t.Name,
			"szTeamLeader":            tLeaderName,
			"nTeamLeaderLevel":        tLeaderLvl,
			"nTeamPlace":              0,
			"nTeamNumMember":          cnt,
			"nTeamLeaderViptime":      0,
			"nTeamLeaderSuperViptime": 0,
			"nTeamLeaderVippoint":     0,
		})
	}
	return map[string]any{
		"nGuildId":        g.ID,
		"szGuildName":     g.Name,
		"szGuildLeader":   leader.Name,
		"nGuildNumMember": len(members),
		"nGuildLv":        g.Level,
		"allTeams":        allTeams,
	}
}

func buildTeamRow(ctx context.Context, q *sqlcdb.Queries, t sqlcdb.GuildTeam) map[string]any {
	g, _ := q.GetGuildByID(ctx, t.GuildID)
	var tLeaderName string
	var tLeaderLvl int16
	if t.LeaderProfileID > 0 {
		if p, err := q.GetProfileByID(ctx, t.LeaderProfileID); err == nil {
			tLeaderName = p.Name
			tLeaderLvl = p.Level
		}
	}
	return map[string]any{
		"rank":                  0,
		"team_id":               t.ID,
		"team_name":             t.Name,
		"team_level":            t.Level,
		"team_leader":           tLeaderName,
		"team_leader_level":     tLeaderLvl,
		"team_leader_mil_level": 0,
		"team_leader_vip":       0,
		"team_leader_super_vip": 0,
		"team_leader_vippoint":  0,
		"team_glory":            t.Glory,
		"team_coin":             t.Coin,
		"team_merit":            t.Merit,
		"guild_name":            g.Name,
		"team_score":            0,
		"team_wins":             0,
		"team_loses":            0,
		"team_leader_yl":        0,
		"team_leader_iyy":       0,
		"team_leader_ihy":       0,
		"team_leader_bl":        0,
		"team_leader_iyb":       0,
		"team_leader_ihb":       0,
	}
}

// NewSocialAdminHandler constructs a loopback + constant-time key-file guarded HTTP handler
// for local admin lifecycle, 91-tank AdminBuff, and offline mail dispatch.
func NewSocialAdminHandler(pool *pgxpool.Pool, catalog *gamedata.Catalog, clk clock.Clock, adminKey string, enabled bool) http.Handler {
	if clk == nil {
		clk = clock.NewReal()
	}
	mux := http.NewServeMux()
	guard := func(next http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if !enabled || !isLoopbackRequest(r) {
				http.Error(w, "Forbidden", http.StatusForbidden)
				return
			}
			provided := r.Header.Get("X-Admin-Key")
			if provided == "" {
				if auth := r.Header.Get("Authorization"); strings.HasPrefix(auth, "Bearer ") {
					provided = strings.TrimPrefix(auth, "Bearer ")
				}
			}
			if !economy.VerifyAdminKey(adminKey, provided) {
				http.Error(w, "Forbidden", http.StatusForbidden)
				return
			}
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("X-Content-Type-Options", "nosniff")
			w.Header().Set("X-Frame-Options", "DENY")
			next(w, r)
		}
	}

	mux.HandleFunc("POST /admin/buff", guard(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Username  string `json:"username"`
			ProfileID int64  `json:"profile_id"`
			OpID      string `json:"op_id"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxAuthBodyBytes)).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid json"})
			return
		}
		pid := req.ProfileID
		if pid == 0 && strings.TrimSpace(req.Username) != "" {
			p, err := sqlcdb.New(pool).GetProfileByUsername(r.Context(), strings.TrimSpace(req.Username))
			if err != nil {
				writeJSON(w, http.StatusNotFound, map[string]any{"ok": false, "error": "profile not found"})
				return
			}
			pid = p.ProfileID
		}
		if pid == 0 {
			writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "username or profile_id required"})
			return
		}
		res, err := economy.AdminBuff(r.Context(), pool, catalog, clk, pid, req.OpID)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "result": res})
	}))

	mux.HandleFunc("GET /admin/accounts", guard(func(w http.ResponseWriter, r *http.Request) {
		rows, err := economy.AdminListAccounts(r.Context(), pool)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		if rows == nil {
			rows = []economy.AdminAccountSummary{}
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "rows": rows})
	}))

	mux.HandleFunc("POST /admin/accounts/disable", guard(func(w http.ResponseWriter, r *http.Request) {
		handleAccountToggle(w, r, pool, true)
	}))

	mux.HandleFunc("POST /admin/accounts/enable", guard(func(w http.ResponseWriter, r *http.Request) {
		handleAccountToggle(w, r, pool, false)
	}))

	mux.HandleFunc("POST /admin/accounts/reset-password", guard(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Username string `json:"username"`
			Password string `json:"password"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxAuthBodyBytes)).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid json"})
			return
		}
		if err := economy.AdminResetPassword(r.Context(), pool, req.Username, req.Password); err != nil {
			status := http.StatusBadRequest
			if errors.Is(err, pgx.ErrNoRows) {
				status = http.StatusNotFound
			}
			writeJSON(w, status, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	}))

	mux.HandleFunc("POST /admin/mail/send", guard(func(w http.ResponseWriter, r *http.Request) {
		var req economy.MailSendRequest
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32768)).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid json"})
			return
		}
		res, err := economy.SendOfflineMail(r.Context(), pool, catalog, clk, req)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "result": res})
	}))

	// Cookie-session /api/admin/* routes (admin_buff.py parity).
	var access *economy.AdminAccess
	var opMgr *economy.AdminAccountOpManager
	if enabled {
		if a, aErr := economy.NewAdminAccess(adminKey, clk); aErr == nil {
			access = a
			opMgr = economy.NewAdminAccountOpManager(a.SecretKey())
		}
	}
	registerCookieAdminRoutes(mux, pool, catalog, clk, access, opMgr, economy.DefaultDiagnosticLogger, enabled)

	return mux
}

const adminCookieName = "bb_admin_session"

func writeAdminJSON(w http.ResponseWriter, status int, payload map[string]any) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'")
	writeJSON(w, status, payload)
}

func writeAdminErr(w http.ResponseWriter, status int, code, msg string) {
	writeAdminJSON(w, status, map[string]any{
		"ok": false,
		"error": map[string]any{
			"code":    code,
			"message": msg,
		},
	})
}

func adminErrToHTTP(w http.ResponseWriter, err error) {
	var aErr *economy.AdminError
	if errors.As(err, &aErr) {
		writeAdminErr(w, aErr.Status, aErr.Code, aErr.Message)
		return
	}
	var mErr *economy.MailError
	if errors.As(err, &mErr) {
		status := http.StatusBadRequest
		switch mErr.Code {
		case "idempotency_conflict", "recipient_changed", "already_owned", "bag_full", "wallet_overflow", "preview_required":
			status = http.StatusConflict
		}
		errPayload := map[string]any{
			"code":    mErr.Code,
			"message": mErr.Message,
		}
		if mErr.RequestID != "" {
			errPayload["not_created"] = true
			errPayload["request_id"] = mErr.RequestID
		}
		writeAdminJSON(w, status, map[string]any{
			"ok":    false,
			"error": errPayload,
		})
		return
	}
	writeAdminErr(w, http.StatusInternalServerError, "admin_error", err.Error())
}

func isAllowedAdminHost(host string) bool {
	if host == "" {
		return false
	}
	h := host
	if strings.Contains(host, ":") {
		parsedHost, _, err := net.SplitHostPort(host)
		if err != nil {
			// Handle bare IPv6 "[::1]" without port.
			if host != "[::1]" {
				return false
			}
			h = "::1"
		} else {
			h = parsedHost
		}
	}
	return h == "127.0.0.1" || h == "localhost" || h == "::1"
}

func adminCookieGuard(r *http.Request, mutation bool) (int, string, string) {
	if !isLoopbackRequest(r) {
		return http.StatusForbidden, "local_only", "Web quản trị chỉ mở trên máy chạy server."
	}
	if !isAllowedAdminHost(r.Host) {
		return http.StatusForbidden, "host_invalid", "Dùng đúng địa chỉ localhost hoặc 127.0.0.1 và cổng server."
	}
	scheme := "http://"
	if r.TLS != nil {
		scheme = "https://"
	}
	origin := r.Header.Get("Origin")
	if mutation && origin == "" {
		return http.StatusForbidden, "header_invalid", "Header quản trị không hợp lệ."
	}
	if origin != "" && origin != scheme+r.Host {
		return http.StatusForbidden, "origin_invalid", "Nguồn yêu cầu không khớp trang quản trị."
	}
	if fs := r.Header.Get("Sec-Fetch-Site"); fs != "" && fs != "none" && fs != "same-origin" {
		return http.StatusForbidden, "origin_invalid", "Không cho phép website khác gọi quản trị local."
	}
	if mutation {
		ct := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Type")))
		if ct != "application/json" && ct != "application/json; charset=utf-8" {
			return http.StatusUnsupportedMediaType, "content_type", "Yêu cầu quản trị phải dùng JSON."
		}
		if r.URL.RawQuery != "" {
			return http.StatusBadRequest, "query_invalid", "Không truyền dữ liệu quản trị trong URL."
		}
	}
	return 0, "", ""
}

func setAdminSessionCookie(w http.ResponseWriter, r *http.Request, token string, clear bool) {
	maxAge := 1800
	val := token
	if clear {
		maxAge = 0
		val = ""
	}
	http.SetCookie(w, &http.Cookie{
		Name:     adminCookieName,
		Value:    val,
		Path:     "/api/admin/",
		MaxAge:   maxAge,
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
		Secure:   r.TLS != nil,
	})
}

func registerCookieAdminRoutes(
	mux *http.ServeMux,
	pool *pgxpool.Pool,
	catalog *gamedata.Catalog,
	clk clock.Clock,
	access *economy.AdminAccess,
	opMgr *economy.AdminAccountOpManager,
	diagLog *economy.DiagnosticLogger,
	enabled bool,
) {
	validateAdminQuery := func(r *http.Request, allowed map[string]struct{}) bool {
		for k, v := range r.URL.Query() {
			if _, ok := allowed[k]; !ok || len(v) != 1 {
				return false
			}
		}
		return true
	}

	requireSession := func(mutation bool, next func(http.ResponseWriter, *http.Request, *economy.AdminSession, string)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if mutation {
				if r.Method != http.MethodPost {
					writeAdminErr(w, http.StatusMethodNotAllowed, "method_invalid", "Phương thức không được hỗ trợ.")
					return
				}
				if r.URL.RawQuery != "" {
					writeAdminErr(w, http.StatusBadRequest, "query_invalid", "Không truyền dữ liệu quản trị trong URL.")
					return
				}
			} else {
				if r.Method != http.MethodGet {
					writeAdminErr(w, http.StatusMethodNotAllowed, "method_invalid", "Phương thức không được hỗ trợ.")
					return
				}
			}
			if st, code, msg := adminCookieGuard(r, mutation); st != 0 {
				writeAdminErr(w, st, code, msg)
				return
			}
			if !enabled || access == nil {
				writeAdminErr(w, http.StatusServiceUnavailable, "admin_disabled", "Dừng server rồi mở bằng --enable-admin-buff để bật quản trị local.")
				return
			}
			var tok string
			if c, err := r.Cookie(adminCookieName); err == nil {
				tok = c.Value
			}
			sess := access.Session(tok)
			if sess == nil {
				writeAdminErr(w, http.StatusUnauthorized, "admin_required", "Mở khóa quản trị trước khi tiếp tục.")
				return
			}
			if mutation {
				csrf := r.Header.Get("X-CSRF-Token")
				if len(csrf) != 64 || subtle.ConstantTimeCompare([]byte(csrf), []byte(sess.CSRF)) != 1 {
					writeAdminErr(w, http.StatusForbidden, "csrf_invalid", "Phiên xác nhận đã đổi; tải lại trang quản trị.")
					return
				}
			}
			next(w, r, sess, tok)
		}
	}

	mux.HandleFunc("GET /api/admin/session", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			writeAdminErr(w, http.StatusMethodNotAllowed, "method_invalid", "Phương thức không được hỗ trợ.")
			return
		}
		if st, code, msg := adminCookieGuard(r, false); st != 0 {
			writeAdminErr(w, st, code, msg)
			return
		}
		if r.URL.RawQuery != "" {
			writeAdminErr(w, http.StatusBadRequest, "query_invalid", "Trạng thái quản trị không nhận tham số URL.")
			return
		}
		if !enabled || access == nil {
			writeAdminJSON(w, http.StatusOK, map[string]any{
				"ok": true, "enabled": false, "authenticated": false, "version": "m29",
			})
			return
		}
		var tok string
		if c, err := r.Cookie(adminCookieName); err == nil {
			tok = c.Value
		}
		sess := access.Session(tok)
		resp := map[string]any{
			"ok": true, "enabled": true, "authenticated": sess != nil, "version": "m29",
		}
		if sess != nil {
			resp["csrf"] = sess.CSRF
			resp["expires_at"] = sess.ExpiresAt
		}
		writeAdminJSON(w, http.StatusOK, resp)
	})

	handleUnlock := func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeAdminErr(w, http.StatusMethodNotAllowed, "method_invalid", "Phương thức không được hỗ trợ.")
			return
		}
		if r.URL.RawQuery != "" {
			writeAdminErr(w, http.StatusBadRequest, "query_invalid", "Không truyền dữ liệu quản trị trong URL.")
			return
		}
		if st, code, msg := adminCookieGuard(r, true); st != 0 {
			writeAdminErr(w, st, code, msg)
			return
		}
		if !enabled || access == nil {
			writeAdminErr(w, http.StatusServiceUnavailable, "admin_disabled", "Dừng server rồi mở bằng --enable-admin-buff để bật quản trị local.")
			return
		}
		var raw map[string]any
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32768)).Decode(&raw); err != nil {
			writeAdminErr(w, http.StatusBadRequest, "payload_invalid", "Nhập khóa quản trị local.")
			return
		}
		if len(raw) != 1 {
			writeAdminErr(w, http.StatusBadRequest, "payload_invalid", "Nhập khóa quản trị local.")
			return
		}
		secretVal, hasSecret := raw["secret"]
		secretStr, isStr := secretVal.(string)
		if !hasSecret || !isStr || secretStr == "" {
			writeAdminErr(w, http.StatusBadRequest, "payload_invalid", "Nhập khóa quản trị local.")
			return
		}
		newTok, sess, err := access.Unlock(secretStr)
		if err != nil {
			adminErrToHTTP(w, err)
			return
		}
		if oldCookie, cErr := r.Cookie(adminCookieName); cErr == nil && oldCookie.Value != "" {
			access.Logout(oldCookie.Value)
		}
		setAdminSessionCookie(w, r, newTok, false)
		writeAdminJSON(w, http.StatusOK, map[string]any{
			"ok": true, "enabled": true, "authenticated": true, "version": "m29",
			"csrf": sess.CSRF, "expires_at": sess.ExpiresAt,
		})
	}
	mux.HandleFunc("POST /api/admin/session", handleUnlock)
	mux.HandleFunc("POST /api/admin/unlock", handleUnlock)

	mux.HandleFunc("POST /api/admin/logout", requireSession(true, func(w http.ResponseWriter, r *http.Request, _ *economy.AdminSession, tok string) {
		if r.Body != nil {
			var raw map[string]any
			dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32768))
			if err := dec.Decode(&raw); err == nil && len(raw) > 0 {
				writeAdminErr(w, http.StatusBadRequest, "payload_invalid", "Yêu cầu đăng xuất không hợp lệ.")
				return
			}
		}
		access.Logout(tok)
		setAdminSessionCookie(w, r, "", true)
		writeAdminJSON(w, http.StatusOK, map[string]any{"ok": true, "authenticated": false})
	}))

	mux.HandleFunc("GET /api/admin/logging", requireSession(false, func(w http.ResponseWriter, r *http.Request, _ *economy.AdminSession, _ string) {
		if r.URL.RawQuery != "" {
			writeAdminErr(w, http.StatusBadRequest, "query_invalid", "Log không nhận tham số URL.")
			return
		}
		st := diagLog.Status()
		writeAdminJSON(w, http.StatusOK, map[string]any{
			"ok": true, "enabled": st.Enabled, "level": st.Level,
			"location": st.Location, "max_bytes": st.MaxBytes, "backups": st.Backups,
		})
	}))

	mux.HandleFunc("POST /api/admin/logging", requireSession(true, func(w http.ResponseWriter, r *http.Request, _ *economy.AdminSession, _ string) {
		var req struct {
			Enabled *bool `json:"enabled"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32768)).Decode(&req); err != nil || req.Enabled == nil {
			writeAdminErr(w, http.StatusBadRequest, "payload_invalid", "Chọn bật hoặc tắt ghi log.")
			return
		}
		st, err := diagLog.SetEnabled(*req.Enabled)
		if err != nil {
			writeAdminErr(w, http.StatusInternalServerError, "log_unavailable", "Không mở được file log. Kiểm tra quyền ghi thư mục game.")
			return
		}
		writeAdminJSON(w, http.StatusOK, map[string]any{
			"ok": true, "enabled": st.Enabled, "level": st.Level,
			"location": st.Location, "max_bytes": st.MaxBytes, "backups": st.Backups,
		})
	}))

	mux.HandleFunc("GET /api/admin/accounts", requireSession(false, func(w http.ResponseWriter, r *http.Request, _ *economy.AdminSession, _ string) {
		if !validateAdminQuery(r, map[string]struct{}{"q": {}, "status": {}, "offset": {}, "limit": {}}) {
			writeAdminErr(w, http.StatusBadRequest, "query_invalid", "Bộ lọc quản trị không hợp lệ.")
			return
		}
		q := r.URL.Query()
		offset, limit, ok := parseAdminPage(q, 25, 100)
		if !ok {
			writeAdminErr(w, http.StatusBadRequest, "query_invalid", "Phân trang không hợp lệ.")
			return
		}
		query := strings.TrimSpace(q.Get("q"))
		if len(query) > 128 {
			writeAdminErr(w, http.StatusBadRequest, "query_invalid", "Từ khóa tài khoản quá dài.")
			return
		}
		rows, total, err := opMgr.ListAccounts(r.Context(), pool, query, q.Get("status"), offset, limit)
		if err != nil {
			adminErrToHTTP(w, err)
			return
		}
		writeAdminJSON(w, http.StatusOK, map[string]any{
			"ok": true, "rows": rows, "total": total, "offset": offset, "limit": limit,
		})
	}))

	mux.HandleFunc("GET /api/admin/accounts/receipt", requireSession(false, func(w http.ResponseWriter, r *http.Request, _ *economy.AdminSession, _ string) {
		if !validateAdminQuery(r, map[string]struct{}{"request_id": {}}) {
			writeAdminErr(w, http.StatusBadRequest, "query_invalid", "Bộ lọc quản trị không hợp lệ.")
			return
		}
		rec, err := opMgr.Receipt(r.URL.Query().Get("request_id"))
		if err != nil {
			adminErrToHTTP(w, err)
			return
		}
		writeAdminJSON(w, http.StatusOK, map[string]any{
			"ok": true, "request_id": rec.RequestID, "status": rec.Status,
			"action": rec.Action, "summary": rec.Summary, "result": rec.Result,
		})
	}))

	mux.HandleFunc("POST /api/admin/accounts/preview", requireSession(true, func(w http.ResponseWriter, r *http.Request, sess *economy.AdminSession, _ string) {
		var req economy.AdminAccountOpRequest
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32768)).Decode(&req); err != nil {
			writeAdminErr(w, http.StatusBadRequest, "json_invalid", "JSON không hợp lệ.")
			return
		}
		rec, payloadHash, err := opMgr.Preview(r.Context(), pool, req)
		if err != nil {
			adminErrToHTTP(w, err)
			return
		}
		var proof *string
		var expiry *int64
		if payloadHash != "" {
			tok, exp := access.Prove(sess, payloadHash)
			proof = &tok
			expiry = &exp
		}
		resp := map[string]any{
			"ok": true, "preview_token": proof, "expires_at": expiry,
			"request_id": rec.RequestID, "status": rec.Status, "action": rec.Action,
		}
		for k, v := range rec.Summary {
			resp[k] = v
		}
		if rec.Result != nil {
			resp["result"] = rec.Result
		}
		writeAdminJSON(w, http.StatusOK, resp)
	}))

	mux.HandleFunc("POST /api/admin/accounts/execute", requireSession(true, func(w http.ResponseWriter, r *http.Request, sess *economy.AdminSession, _ string) {
		var req economy.AdminAccountExecuteRequest
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32768)).Decode(&req); err != nil {
			writeAdminErr(w, http.StatusBadRequest, "json_invalid", "JSON không hợp lệ.")
			return
		}
		rec, err := opMgr.Execute(r.Context(), pool, req, func(tok, hash string) bool {
			return access.CheckProof(sess, tok, hash)
		})
		if err != nil {
			adminErrToHTTP(w, err)
			return
		}
		writeAdminJSON(w, http.StatusOK, map[string]any{
			"ok": true, "request_id": rec.RequestID, "status": rec.Status,
			"action": rec.Action, "summary": rec.Summary, "result": rec.Result, "duplicate": rec.Duplicate,
		})
	}))

	mux.HandleFunc("POST /api/admin/accounts/cancel", requireSession(true, func(w http.ResponseWriter, r *http.Request, _ *economy.AdminSession, _ string) {
		var req struct {
			RequestID string `json:"request_id"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32768)).Decode(&req); err != nil {
			writeAdminErr(w, http.StatusBadRequest, "json_invalid", "JSON không hợp lệ.")
			return
		}
		rec, err := opMgr.Cancel(req.RequestID)
		if err != nil {
			adminErrToHTTP(w, err)
			return
		}
		writeAdminJSON(w, http.StatusOK, map[string]any{
			"ok": true, "request_id": rec.RequestID, "status": rec.Status,
			"action": rec.Action, "summary": rec.Summary, "result": rec.Result,
		})
	}))

	mux.HandleFunc("GET /api/admin/recipients", requireSession(false, func(w http.ResponseWriter, r *http.Request, _ *economy.AdminSession, _ string) {
		if !validateAdminQuery(r, map[string]struct{}{"q": {}, "offset": {}, "limit": {}}) {
			writeAdminErr(w, http.StatusBadRequest, "query_invalid", "Bộ lọc quản trị không hợp lệ.")
			return
		}
		q := r.URL.Query()
		offset, limit, ok := parseAdminPage(q, 25, 100)
		if !ok {
			writeAdminErr(w, http.StatusBadRequest, "query_invalid", "Phân trang không hợp lệ.")
			return
		}
		query := strings.TrimSpace(q.Get("q"))
		if len(query) > 128 {
			writeAdminErr(w, http.StatusBadRequest, "query_invalid", "Từ khóa quá dài.")
			return
		}
		rows, total, err := economy.AdminListRecipients(r.Context(), pool, query, offset, limit)
		if err != nil {
			adminErrToHTTP(w, err)
			return
		}
		writeAdminJSON(w, http.StatusOK, map[string]any{
			"ok": true, "rows": rows, "total": total, "offset": offset, "limit": limit,
		})
	}))

	mux.HandleFunc("GET /api/admin/catalog", requireSession(false, func(w http.ResponseWriter, r *http.Request, _ *economy.AdminSession, _ string) {
		if !validateAdminQuery(r, map[string]struct{}{"q": {}, "category": {}, "offset": {}, "limit": {}}) {
			writeAdminErr(w, http.StatusBadRequest, "query_invalid", "Bộ lọc quản trị không hợp lệ.")
			return
		}
		q := r.URL.Query()
		offset, limit, ok := parseAdminPage(q, 100, 200)
		if !ok {
			writeAdminErr(w, http.StatusBadRequest, "query_invalid", "Phân trang không hợp lệ.")
			return
		}
		res, err := economy.AdminMailCatalog(catalog, q.Get("category"), q.Get("q"), offset, limit)
		if err != nil {
			adminErrToHTTP(w, err)
			return
		}
		res["ok"] = true
		writeAdminJSON(w, http.StatusOK, res)
	}))

	mux.HandleFunc("POST /api/admin/mail/preview", requireSession(true, func(w http.ResponseWriter, r *http.Request, sess *economy.AdminSession, _ string) {
		var req economy.MailSendRequest
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32768)).Decode(&req); err != nil {
			writeAdminErr(w, http.StatusBadRequest, "json_invalid", "JSON không hợp lệ.")
			return
		}
		res, hash, canSend, err := economy.AdminMailPreview(r.Context(), pool, catalog, req)
		if err != nil {
			adminErrToHTTP(w, err)
			return
		}
		var proof *string
		var expiry *int64
		if canSend {
			tok, exp := access.Prove(sess, hash)
			proof = &tok
			expiry = &exp
		}
		res["ok"] = true
		res["preview_token"] = proof
		res["expires_at"] = expiry
		writeAdminJSON(w, http.StatusOK, res)
	}))

	mux.HandleFunc("POST /api/admin/mail/send", requireSession(true, func(w http.ResponseWriter, r *http.Request, sess *economy.AdminSession, _ string) {
		var req struct {
			economy.MailSendRequest
			PreviewToken string `json:"preview_token"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32768)).Decode(&req); err != nil {
			writeAdminErr(w, http.StatusBadRequest, "json_invalid", "JSON không hợp lệ.")
			return
		}
		hash, existing, err := economy.AdminMailHashAndReceipt(r.Context(), pool, catalog, req.MailSendRequest)
		if err != nil {
			adminErrToHTTP(w, err)
			return
		}
		var res *economy.MailSendResult
		if existing != nil {
			res = existing
		} else {
			if !access.CheckProof(sess, req.PreviewToken, hash) {
				writeAdminErr(w, http.StatusConflict, "preview_required", "Xác nhận xem trước đã hết hạn hoặc không khớp; vui lòng xem trước lại.")
				return
			}
			res, err = economy.SendOfflineMail(r.Context(), pool, catalog, clk, req.MailSendRequest)
			if err != nil {
				adminErrToHTTP(w, err)
				return
			}
		}
		writeAdminJSON(w, http.StatusOK, map[string]any{
			"ok": true, "mail_id": res.MailID, "request_id": res.RequestID,
			"recipient": res.Recipient, "status": res.Status, "duplicate": res.Duplicate,
			"created_at": res.CreatedAt,
		})
	}))
}

func parseAdminPage(q url.Values, defLimit, maxLimit int) (int, int, bool) {
	offset := 0
	limit := defLimit
	if raw := q.Get("offset"); raw != "" {
		v, err := strconv.Atoi(raw)
		if err != nil || v < 0 || v > 0x7FFFFFFF {
			return 0, 0, false
		}
		offset = v
	}
	if raw := q.Get("limit"); raw != "" {
		v, err := strconv.Atoi(raw)
		if err != nil || v < 1 || v > maxLimit {
			return 0, 0, false
		}
		limit = v
	}
	return offset, limit, true
}

func handleAccountToggle(w http.ResponseWriter, r *http.Request, pool *pgxpool.Pool, disable bool) {
	var req struct {
		Username string `json:"username"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxAuthBodyBytes)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid json"})
		return
	}
	var err error
	if disable {
		err = economy.AdminDisableAccount(r.Context(), pool, req.Username)
	} else {
		err = economy.AdminEnableAccount(r.Context(), pool, req.Username)
	}
	if err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, pgx.ErrNoRows) {
			status = http.StatusNotFound
		}
		writeJSON(w, status, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}
