package httpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/sync/singleflight"

	"github.com/bangbang/server-go/internal/app/economy"
	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/domain/ranked"
	"github.com/bangbang/server-go/internal/domain/vip"
	"github.com/bangbang/server-go/internal/gamedata"
	pgstore "github.com/bangbang/server-go/internal/store/postgres"
	"github.com/bangbang/server-go/internal/store/postgres/sqlcdb"
)

const (
	defaultLeaderboardCacheTTL = 20 * time.Second
	maxLeaderboardCacheEntries = 256
)

type cachedLeaderboardEntry struct {
	body      []byte
	expiresAt time.Time
}

type capiHandler struct {
	pool     *pgxpool.Pool
	catalog  *gamedata.Catalog
	clk      clock.Clock
	cacheTTL time.Duration

	seasonMu      sync.Mutex
	seasonReady   bool
	currentSeason int32
	seasonStarts  int64
	seasonEnds    int64

	lbMu    sync.RWMutex
	lbCache map[string]cachedLeaderboardEntry
	sf      singleflight.Group
}

func newCAPIHandler(pool *pgxpool.Pool, catalog *gamedata.Catalog, clk clock.Clock, cacheTTL time.Duration, disableCache bool) *capiHandler {
	if clk == nil {
		clk = clock.NewReal()
	}
	ttl := cacheTTL
	if disableCache {
		ttl = 0
	} else if ttl <= 0 {
		ttl = defaultLeaderboardCacheTTL
	}
	return &capiHandler{
		pool:     pool,
		catalog:  catalog,
		clk:      clk,
		cacheTTL: ttl,
		lbCache:  make(map[string]cachedLeaderboardEntry),
	}
}

var characterHTTPRoutes = map[string]struct{}{
	"observechar.php":         {},
	"crankquery.php":          {},
	"ccharrankquery.php":      {},
	"ctoppowertanklist.php":   {},
	"cchallengerankquery.php": {},
	"crankstatus.php":         {},
}

func (h *capiHandler) handle(w http.ResponseWriter, r *http.Request) bool {
	path := r.URL.Path
	name := strings.ToLower(path[strings.LastIndex(path, "/")+1:])
	qs := r.URL.Query()
	for k, vals := range qs {
		for i, v := range vals {
			if idx := strings.IndexByte(v, '?'); idx >= 0 {
				vals[i] = v[:idx]
			}
		}
		qs[k] = vals
	}

	if _, isCharRoute := characterHTTPRoutes[name]; isCharRoute {
		h.writeCharacterInfoResponse(w, r.Context(), name, qs)
		return true
	}

	if isGuildHTTPRoute(name) {
		handleGuildHTTP(w, r, h.pool, h.catalog, h.clk, name, qs)
		return true
	}

	if !strings.HasPrefix(path, "/capi") && !strings.HasSuffix(name, ".php") {
		return false
	}

	if name == "goodsshopquery.php" || (name == "cshopquery.php" && qs.Has("gt")) {
		rawXML := economy.BuildCosmeticShopXML(h.catalog, qs, h.clk.Now().Unix())
		writeRaw(w, http.StatusOK, "application/xml; charset=utf-8", rawXML)
		return true
	}

	switch name {
	case "ongamestart.php", "ongamestart":
		writeJSON(w, http.StatusOK, map[string]any{
			"state":      1,
			"servertime": h.clk.Now().Unix(),
			"opentime":   0,
		})
		return true
	case "getplayerlogins.php", "svrlinelist.php":
		writeJSON(w, http.StatusOK, okEmptyListResponse())
		return true
	case "cgetopbulletininfo.php":
		writeRaw(w, http.StatusOK, "text/html; charset=utf-8", []byte("ok"))
		return true
	case "getuseraward.php":
		writeJSON(w, http.StatusOK, map[string]any{
			"state":   1,
			"success": 1,
			"code":    0,
			"data":    []any{},
			"result":  []any{},
		})
		return true
	case "normalshopquery.php":
		if shopCat, err := economy.LoadNormalShopCatalog(h.catalog); err == nil {
			writeJSON(w, http.StatusOK, shopCat.PublicCatalogPayload())
			return true
		}
		writeJSON(w, http.StatusOK, map[string]any{"state": 1, "rows": []any{}})
		return true
	case "cshopquery.php":
		if raw, ok := readHTTPBootstrap(h.catalog,
			"live_netzone.id.vn_capi_cShopQuery.php_",
			"live_netzone.id.vn_8080_capi_cShopQuery.php_",
		); ok {
			writeRaw(w, http.StatusOK, "application/xml; charset=utf-8", raw)
			return true
		}
	case "ctankrentlist.php":
		if raw, ok := readHTTPBootstrap(h.catalog,
			"live_netzone.id.vn_capi_cTankRentList.php_noCache=1",
			"live_netzone.id.vn_8080_capi_cTankRentList.php_noCache=1",
		); ok {
			writeRaw(w, http.StatusOK, "application/json; charset=UTF-8", raw)
			return true
		}
	case "cleaguelist.php":
		writeRaw(w, http.StatusOK, "application/xml; charset=utf-8",
			[]byte(`<?xml version="1.0" encoding="utf-8"?><query state="1" success="1"></query>`))
		return true
	}

	if strings.HasSuffix(name, ".php") || name == "capi" {
		if r.Method == http.MethodPost && name == "capi" {
			writeJSON(w, http.StatusOK, map[string]any{"ok": true})
			return true
		}
		writeJSON(w, http.StatusOK, okEmptyListResponse())
		return true
	}
	return false
}

func okEmptyListResponse() map[string]any {
	return map[string]any{
		"state":   1,
		"success": 1,
		"code":    0,
		"ret":     0,
		"msg":     "ok",
		"data":    []any{},
		"result":  []any{},
	}
}

func readHTTPBootstrap(catalog *gamedata.Catalog, names ...string) ([]byte, bool) {
	if catalog == nil {
		return nil, false
	}
	for _, n := range names {
		if b, ok := catalog.HTTPBootstrap(n); ok && len(b) > 0 {
			return b, true
		}
	}
	return nil, false
}

func characterEmptyFallback(name string) any {
	switch name {
	case "observechar.php":
		return map[string]any{"state": 0, "char_tank": []any{}, "msg": "Không tìm thấy nhân vật."}
	case "ctoppowertanklist.php":
		return []any{}
	case "ccharrankquery.php":
		return map[string]any{"today_rank": 0, "yestoday_rank": 0, "total_rank": 0}
	case "cchallengerankquery.php":
		return map[string]any{"amount": 0, "datas": []any{}}
	case "crankstatus.php":
		return map[string]any{"error": "Không tìm thấy nhân vật."}
	default:
		return map[string]any{"amount": 0, "rank": []any{}}
	}
}

func (h *capiHandler) writeCharacterInfoResponse(w http.ResponseWriter, ctx context.Context, name string, qs url.Values) {
	if name == "observechar.php" {
		writeJSON(w, http.StatusOK, observeCharacter(ctx, h.pool, qs.Get("charoid")))
		return
	}
	if name == "ctoppowertanklist.php" {
		h.writeTopPowerTankListHTTP(w, ctx)
		return
	}
	if name == "crankstatus.php" || name == "cchallengerankquery.php" || ((name == "crankquery.php" || name == "ccharrankquery.php") && qs.Get("rt") == "4") {
		h.writeRankedHTTP(w, ctx, name, qs)
		return
	}
	if (name == "crankquery.php" || name == "ccharrankquery.php") && qs.Get("rt") == "10" {
		h.writeTankRankHTTP(w, ctx, name, qs)
		return
	}
	if (name == "crankquery.php" || name == "ccharrankquery.php") && qs.Get("rt") == "6" {
		h.writeHelperRankHTTP(w, ctx, name, qs)
		return
	}
	if name == "crankquery.php" || name == "ccharrankquery.php" {
		h.writeMilitaryRankHTTP(w, ctx, name, qs)
		return
	}
	writeJSON(w, http.StatusOK, characterEmptyFallback(name))
}

func (h *capiHandler) writeCachedJSON(w http.ResponseWriter, key string, build func() (any, error)) {
	h.writeCachedJSONWithFallback(w, key, map[string]any{"amount": 0, "rank": []any{}}, build)
}

func (h *capiHandler) writeCachedJSONWithFallback(w http.ResponseWriter, key string, fallback any, build func() (any, error)) {
	if h.cacheTTL <= 0 || key == "" {
		payload, err := build()
		if err != nil {
			writeJSON(w, http.StatusOK, fallback)
			return
		}
		writeJSON(w, http.StatusOK, payload)
		return
	}

	now := h.clk.Now()
	h.lbMu.RLock()
	if ent, ok := h.lbCache[key]; ok && now.Before(ent.expiresAt) {
		h.lbMu.RUnlock()
		writeRawJSON(w, ent.body)
		return
	}
	h.lbMu.RUnlock()

	v, err, _ := h.sf.Do(key, func() (any, error) {
		nowInner := h.clk.Now()
		h.lbMu.RLock()
		if ent, ok := h.lbCache[key]; ok && nowInner.Before(ent.expiresAt) {
			h.lbMu.RUnlock()
			return ent.body, nil
		}
		h.lbMu.RUnlock()

		payload, bErr := build()
		if bErr != nil {
			return nil, bErr
		}
		var buf bytes.Buffer
		enc := json.NewEncoder(&buf)
		enc.SetEscapeHTML(false)
		if eErr := enc.Encode(payload); eErr != nil {
			return nil, eErr
		}
		raw := buf.Bytes()

		h.lbMu.Lock()
		if len(h.lbCache) >= maxLeaderboardCacheEntries {
			for k, ent := range h.lbCache {
				if !nowInner.Before(ent.expiresAt) {
					delete(h.lbCache, k)
				}
			}
			if len(h.lbCache) >= maxLeaderboardCacheEntries {
				clear(h.lbCache)
			}
		}
		h.lbCache[key] = cachedLeaderboardEntry{
			body:      raw,
			expiresAt: nowInner.Add(h.cacheTTL),
		}
		h.lbMu.Unlock()
		return raw, nil
	})
	if err != nil {
		writeJSON(w, http.StatusOK, fallback)
		return
	}
	writeRawJSON(w, v.([]byte))
}

func writeRawJSON(w http.ResponseWriter, raw []byte) {
	w.Header().Set("Content-Type", "application/json; charset=UTF-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(raw)
}

func (h *capiHandler) writeMilitaryRankHTTP(w http.ResponseWriter, ctx context.Context, name string, qs url.Values) {
	empty := characterEmptyFallback(name)
	if h.pool == nil {
		writeJSON(w, http.StatusOK, empty)
		return
	}
	rt, err := parseQueryIntStrict(qs, "rt", 0)
	if err != nil || rt != 11 {
		writeJSON(w, http.StatusOK, empty)
		return
	}
	if name == "crankquery.php" {
		rd := qs.Get("rd")
		if rd != "" && rd != "0" {
			writeJSON(w, http.StatusOK, empty)
			return
		}
	}

	q := sqlcdb.New(h.pool)
	if name == "ccharrankquery.php" {
		ident := qs.Get("char")
		rank := 0
		if ident != "" && len(ident) <= 200 {
			var parsedID int64
			if id, pErr := strconv.ParseInt(ident, 10, 64); pErr == nil && id > 0 {
				parsedID = id
			}
			if pos, qErr := q.GetMilitaryRankPositionByIdentity(ctx, sqlcdb.GetMilitaryRankPositionByIdentityParams{
				ProfileID: parsedID,
				CharUuid:  ident,
			}); qErr == nil && pos > 0 {
				rank = int(pos)
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"today_rank":    rank,
			"yestoday_rank": 0,
			"total_rank":    rank,
		})
		return
	}

	page, err := parseQueryIntStrict(qs, "p", 0)
	if err != nil {
		writeJSON(w, http.StatusOK, empty)
		return
	}
	if page < 0 {
		page = 0
	}
	size, err := parseQueryIntStrict(qs, "limit", 10)
	if err != nil {
		writeJSON(w, http.StatusOK, empty)
		return
	}
	if size < 1 {
		size = 1
	} else if size > 100 {
		size = 100
	}

	cacheKey := fmt.Sprintf("mil:%d:%d", page, size)
	h.writeCachedJSON(w, cacheKey, func() (any, error) {
		start := page * size
		dbRows, qErr := q.ListMilitaryRankPage(ctx, sqlcdb.ListMilitaryRankPageParams{
			Limit:  int32(size),
			Offset: int32(start),
		})
		if qErr != nil {
			return nil, qErr
		}
		var total int64
		if len(dbRows) > 0 {
			total = dbRows[0].TotalCount
		} else if start > 0 {
			total, qErr = q.CountMilitaryRankEntries(ctx)
			if qErr != nil {
				return nil, qErr
			}
		}

		rows := make([]map[string]any, 0, len(dbRows))
		for i, item := range dbRows {
			row := buildPublicProfileFields(
				item.ProfileID,
				item.CharUuid,
				item.CharName,
				item.CharLevel,
				item.CharAvatar,
				item.CharDecorate,
				item.GuildID,
				item.GuildLevel,
				item.GuildName,
				item.TeamID,
				item.TeamLevel,
				item.TeamName,
			)
			applyPublicVIPFields(row, item.VipExpiresAt, item.SuperVipExpiresAt, item.VipPoints)
			milName := ""
			if h.catalog != nil {
				if b, bErr := economy.BuildMilitaryRank(h.catalog, int(item.Stars)); bErr == nil {
					milName = b.Name
				}
			}
			row["char_sex"] = item.CharSex
			row["char_rank"] = start + i + 1
			row["char_point"] = item.Stars
			row["all_point"] = item.Stars
			row["military_name"] = milName
			row["char_teamname"] = item.TeamName
			row["char_maintank"] = item.MainTankID
			row["char_maintank_l"] = item.MainTankLevel
			row["char_maintank_e"] = item.MainTankExt
			row["halo_id"] = item.MainTankHaloID
			rows = append(rows, row)
		}
		return map[string]any{
			"amount": total,
			"rank":   rows,
		}, nil
	})
}

func (h *capiHandler) ensureCurrentSeason(ctx context.Context, nowUnix int64) (int32, int64, int64, error) {
	h.seasonMu.Lock()
	if h.seasonReady && nowUnix >= h.seasonStarts && nowUnix < h.seasonEnds {
		cur, sAt, eAt := h.currentSeason, h.seasonStarts, h.seasonEnds
		h.seasonMu.Unlock()
		return cur, sAt, eAt, nil
	}
	h.seasonMu.Unlock()

	var current int32
	var startsAt, endsAt int64
	if err := pgstore.WithTx(ctx, h.pool, func(ctx context.Context, q *sqlcdb.Queries) error {
		var err error
		current, startsAt, endsAt, err = maintainRankSeasonsTx(ctx, q, nowUnix)
		return err
	}); err != nil {
		return 0, 0, 0, err
	}

	h.seasonMu.Lock()
	h.seasonReady = true
	h.currentSeason = current
	h.seasonStarts = startsAt
	h.seasonEnds = endsAt
	h.seasonMu.Unlock()
	return current, startsAt, endsAt, nil
}

func (h *capiHandler) writeRankedHTTP(w http.ResponseWriter, ctx context.Context, name string, qs url.Values) {
	if h.pool == nil {
		writeJSON(w, http.StatusOK, characterEmptyFallback(name))
		return
	}
	nowUnix := h.clk.Now().Unix()

	current, _, _, err := h.ensureCurrentSeason(ctx, nowUnix)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"amount": 0, "rank": []any{}})
		return
	}

	q := sqlcdb.New(h.pool)
	var ownerID int64
	if ident := qs.Get("char"); ident != "" && len(ident) <= 200 {
		if p, pErr := lookupProfileByIdentity(ctx, q, ident); pErr == nil {
			ownerID = p.ProfileID
		}
	}

	if name == "crankstatus.php" {
		if ownerID <= 0 {
			writeJSON(w, http.StatusOK, map[string]any{"error": "Không tìm thấy nhân vật."})
			return
		}
		rows, err := buildRankedRows(ctx, q, current, current, ownerID)
		if err != nil {
			writeJSON(w, http.StatusOK, map[string]any{"amount": 0, "rank": []any{}})
			return
		}
		writeJSON(w, http.StatusOK, buildRankStatus(ctx, q, current, ownerID, nowUnix, rows))
		return
	}

	requested := qs.Get("season")
	season := current
	if requested == "previous" {
		season = current - 1
	}

	if name == "ccharrankquery.php" {
		rows, err := buildRankedRows(ctx, q, season, current, ownerID)
		if err != nil {
			writeJSON(w, http.StatusOK, map[string]any{"amount": 0, "rank": []any{}})
			return
		}
		totalRank := 0
		if ownerID > 0 {
			for _, r := range rows {
				if isBot, _ := r["is_bot"].(bool); !isBot {
					if oid, _ := r["char_oid"].(int64); oid == ownerID {
						totalRank, _ = r["char_rank"].(int)
						break
					}
				}
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"total_rank":    totalRank,
			"today_rank":    0,
			"yestoday_rank": 0,
		})
		return
	}

	if name == "cchallengerankquery.php" {
		page, pErr := parseQueryIntStrict(qs, "p", 0)
		if pErr != nil {
			writeJSON(w, http.StatusOK, characterEmptyFallback(name))
			return
		}
		if page < 0 {
			page = 0
		}
		size, lErr := parseQueryIntStrict(qs, "li", 10)
		if lErr != nil {
			writeJSON(w, http.StatusOK, characterEmptyFallback(name))
			return
		}
		if size < 1 {
			size = 1
		} else if size > 100 {
			size = 100
		}

		cacheKey := fmt.Sprintf("chal:%d:%d:%d:%d:%d", season, current, ownerID, page, size)
		h.writeCachedJSONWithFallback(w, cacheKey, characterEmptyFallback(name), func() (any, error) {
			rows, rErr := buildRankedRows(ctx, q, season, current, ownerID)
			if rErr != nil {
				return nil, rErr
			}
			winners := make([]map[string]any, 0)
			for _, r := range rows {
				if isCh, _ := r["challenger"].(bool); isCh {
					winners = append(winners, buildChallengerRow(ctx, q, len(winners)+1, r))
				}
			}
			start := page * size
			end := start + size
			sliced := make([]map[string]any, 0)
			if start < len(winners) {
				if end > len(winners) {
					end = len(winners)
				}
				sliced = winners[start:end]
			}
			return map[string]any{
				"amount": len(winners),
				"datas":  sliced,
			}, nil
		})
		return
	}

	page, err := parseQueryIntStrict(qs, "p", 0)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"amount": 0, "rank": []any{}})
		return
	}
	if page < 0 {
		page = 0
	}
	size, err := parseQueryIntStrict(qs, "limit", 10)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"amount": 0, "rank": []any{}})
		return
	}
	if size < 1 {
		size = 1
	} else if size > 100 {
		size = 100
	}

	cacheKey := fmt.Sprintf("elo:%d:%d:%d:%d:%d", season, current, ownerID, page, size)
	h.writeCachedJSON(w, cacheKey, func() (any, error) {
		rows, rErr := buildRankedRows(ctx, q, season, current, ownerID)
		if rErr != nil {
			return nil, rErr
		}
		start := page * size
		end := start + size
		sliced := make([]map[string]any, 0)
		if start < len(rows) {
			if end > len(rows) {
				end = len(rows)
			}
			sliced = rows[start:end]
		}
		return map[string]any{
			"amount":         len(rows),
			"rank":           sliced,
			"season_id":      season,
			"current_season": current,
		}, nil
	})
}

type rankedEntryRow struct {
	EntryKey              string
	IsBot                 bool
	ObjectID              int32
	Rating                int32
	Played                int32
	Wins                  int32
	Losses                int32
	Draws                 int32
	Data                  []byte
	ProfID                int64
	ProfCharUuid          string
	ProfName              string
	ProfLevel             int16
	ProfSex               int16
	ProfAvatar            int32
	ProfDecorateID        int32
	ProfTankID            int32
	ProfTankLevel         int16
	ProfTankExt           int32
	ProfHaloID            int32
	ProfVipExpiresAt      int64
	ProfSuperVipExpiresAt int64
	ProfVipPoints         int32
	ProfTeamName          string
}

func loadRankedEntries(ctx context.Context, q *sqlcdb.Queries, season, current int32, ownerFilter int64) ([]rankedEntryRow, error) {
	if season == current {
		rawRows, err := q.ListCurrentSeasonRankedEntries(ctx, sqlcdb.ListCurrentSeasonRankedEntriesParams{
			Column1: season,
			OwnerID: ownerFilter,
		})
		if err != nil {
			return nil, err
		}
		out := make([]rankedEntryRow, 0, len(rawRows))
		for _, r := range rawRows {
			out = append(out, rankedEntryRow{
				EntryKey:              r.EntryKey,
				IsBot:                 r.IsBot,
				ObjectID:              r.ObjectID,
				Rating:                r.Rating,
				Played:                r.Played,
				Wins:                  r.Wins,
				Losses:                r.Losses,
				Draws:                 r.Draws,
				Data:                  r.Data,
				ProfID:                r.ProfID,
				ProfCharUuid:          r.ProfCharUuid,
				ProfName:              r.ProfName,
				ProfLevel:             r.ProfLevel,
				ProfSex:               r.ProfSex,
				ProfAvatar:            r.ProfAvatar,
				ProfDecorateID:        r.ProfDecorateID,
				ProfTankID:            r.ProfTankID,
				ProfTankLevel:         r.ProfTankLevel,
				ProfTankExt:           r.ProfTankExt,
				ProfHaloID:            r.ProfHaloID,
				ProfVipExpiresAt:      r.ProfVipExpiresAt,
				ProfSuperVipExpiresAt: r.ProfSuperVipExpiresAt,
				ProfVipPoints:         r.ProfVipPoints,
				ProfTeamName:          r.ProfTeamName,
			})
		}
		return out, nil
	}

	rawRows, err := q.ListRankedEntriesWithProfile(ctx, sqlcdb.ListRankedEntriesWithProfileParams{
		SeasonID: season,
		OwnerID:  ownerFilter,
	})
	if err != nil {
		return nil, err
	}
	out := make([]rankedEntryRow, 0, len(rawRows))
	for _, r := range rawRows {
		out = append(out, rankedEntryRow{
			EntryKey:              r.EntryKey,
			IsBot:                 r.IsBot,
			ObjectID:              r.ObjectID,
			Rating:                r.Rating,
			Played:                r.Played,
			Wins:                  r.Wins,
			Losses:                r.Losses,
			Draws:                 r.Draws,
			Data:                  r.Data,
			ProfID:                r.ProfID,
			ProfCharUuid:          r.ProfCharUuid,
			ProfName:              r.ProfName,
			ProfLevel:             r.ProfLevel,
			ProfSex:               r.ProfSex,
			ProfAvatar:            r.ProfAvatar,
			ProfDecorateID:        r.ProfDecorateID,
			ProfTankID:            r.ProfTankID,
			ProfTankLevel:         r.ProfTankLevel,
			ProfTankExt:           r.ProfTankExt,
			ProfHaloID:            r.ProfHaloID,
			ProfVipExpiresAt:      r.ProfVipExpiresAt,
			ProfSuperVipExpiresAt: r.ProfSuperVipExpiresAt,
			ProfVipPoints:         r.ProfVipPoints,
			ProfTeamName:          r.ProfTeamName,
		})
	}
	return out, nil
}

func buildRankedRows(ctx context.Context, q *sqlcdb.Queries, season, current int32, ownerID int64) ([]map[string]any, error) {
	ownerFilter := ownerID
	if ownerFilter <= 0 {
		ownerFilter = -1
	}
	entries, err := loadRankedEntries(ctx, q, season, current, ownerFilter)
	if err != nil {
		return nil, err
	}

	commanders := make(map[string]bool, ranked.ChallengerMaxCount)
	for _, r := range entries {
		if !r.IsBot && int(r.Rating) >= ranked.ChallengerMinRating && len(commanders) < ranked.ChallengerMaxCount {
			commanders[r.EntryKey] = true
		}
	}

	rows := make([]map[string]any, 0, len(entries))
	for i, r := range entries {
		data := make(map[string]any)
		if len(r.Data) > 0 {
			_ = json.Unmarshal(r.Data, &data)
		}
		if !r.IsBot {
			if r.ProfID > 0 {
				data["char_oid"] = r.ProfID
				data["account_oid"] = r.ProfID
				data["char_uuid"] = r.ProfCharUuid
				data["char_name"] = r.ProfName
				data["char_level"] = r.ProfLevel
				data["char_sex"] = r.ProfSex
				data["char_avatar"] = r.ProfAvatar
				data["char_decorate"] = r.ProfDecorateID
				data["char_maintank"] = r.ProfTankID
				data["char_maintank_l"] = r.ProfTankLevel
				data["char_maintank_e"] = r.ProfTankExt
				data["halo_id"] = r.ProfHaloID
				data["char_teamname"] = r.ProfTeamName
				data["team_name"] = r.ProfTeamName
				applyPublicVIPFields(data, r.ProfVipExpiresAt, r.ProfSuperVipExpiresAt, r.ProfVipPoints)
			}
		} else {
			if av, ok := data["char_avatar"]; !ok || av == nil {
				data["char_avatar"] = 2801001
			} else if avNum, ok := av.(float64); ok && avNum <= 0 {
				data["char_avatar"] = 2801001
			}
			setDefaultIfMissing(data, "char_oid", int64(r.ObjectID))
			if r.ObjectID > 0 {
				setDefaultIfMissing(data, "char_uuid", fmt.Sprintf("robot-pk-%d", r.ObjectID))
			} else {
				setDefaultIfMissing(data, "char_uuid", r.EntryKey)
			}
			if nameVal, ok := data["name"]; ok {
				setDefaultIfMissing(data, "char_name", nameVal)
			}
			setDefaultIfMissing(data, "char_name", "")
			setDefaultIfMissing(data, "char_level", 1)
			setDefaultIfMissing(data, "char_sex", 1)
			if tankVal, ok := data["tank_id"]; ok {
				setDefaultIfMissing(data, "char_maintank", tankVal)
			}
			setDefaultIfMissing(data, "char_maintank", r.ObjectID)
			setDefaultIfMissing(data, "char_maintank_l", 1)
			setDefaultIfMissing(data, "char_maintank_e", 0)
			setDefaultIfMissing(data, "halo_id", 0)
			setDefaultIfMissing(data, "char_teamname", "")
			setDefaultIfMissing(data, "char_vippoint", 0)
			setDefaultIfMissing(data, "char_vip_time", 0)
			setDefaultIfMissing(data, "char_super_vip_time", 0)
		}

		setDefaultIfMissing(data, "char_honor", 0)
		setDefaultIfMissing(data, "char_yl", 0)
		setDefaultIfMissing(data, "char_iyy", 0)
		setDefaultIfMissing(data, "char_ihy", 0)
		setDefaultIfMissing(data, "char_bl", 0)
		setDefaultIfMissing(data, "char_iyb", 0)
		setDefaultIfMissing(data, "char_ihb", 0)

		sec := ranked.SectionForRating(int(r.Rating))
		challenger := commanders[r.EntryKey]
		rankName := sec.Name
		if challenger {
			rankName = "Thách Đấu"
		}
		data["char_rank"] = i + 1
		data["char_point"] = r.Rating
		data["all_point"] = r.Rating
		data["char_elo"] = r.Rating
		data["elo_section_id"] = sec.ID
		data["rank_type"] = sec.Type
		data["rank_name"] = rankName
		data["challenger"] = challenger
		data["is_bot"] = r.IsBot
		data["played"] = r.Played
		data["wins"] = r.Wins
		data["losses"] = r.Losses
		data["draws"] = r.Draws
		data["entry_key"] = r.EntryKey
		rows = append(rows, data)
	}
	return rows, nil
}

func buildChallengerRow(ctx context.Context, q *sqlcdb.Queries, rank int, r map[string]any) map[string]any {
	profileID, _ := r["char_oid"].(int64)
	var boosterTID, boosterRank, boosterRankCost, boosterLevel, boosterUpLevel, boosterUpCost any = 0, 0, 0, 0, 0, 0
	if profileID > 0 {
		if comp := publicCompanion(ctx, q, profileID); comp != nil {
			boosterTID = comp["booster_tid"]
			boosterRank = comp["booster_r"]
			boosterRankCost = comp["booster_rcost"]
			boosterLevel = comp["booster_l"]
			boosterUpLevel = comp["booster_ul"]
			boosterUpCost = comp["booster_ulcost"]
		}
	}
	return map[string]any{
		"charOid":          r["char_oid"],
		"charUuid":         r["char_uuid"],
		"charName":         r["char_name"],
		"rank":             rank,
		"charLevel":        r["char_level"],
		"charSex":          r["char_sex"],
		"charAvatar":       r["char_avatar"],
		"charVippoint":     r["char_vippoint"],
		"charViptime":      r["char_vip_time"],
		"charSuperViptime": r["char_super_vip_time"],
		"tankId":           r["char_maintank"],
		"tankLevel":        r["char_maintank_l"],
		"tankExtId":        r["char_maintank_e"],
		"halo_id":          r["halo_id"],
		"boosterItemId":    boosterTID,
		"boosterRank":      boosterRank,
		"boosterRankCost":  boosterRankCost,
		"boosterLevel":     boosterLevel,
		"boosterUplevel":   boosterUpLevel,
		"boosterUpCost":    boosterUpCost,
		"char_honor":       r["char_honor"],
		"char_yl":          r["char_yl"],
		"char_iyy":         r["char_iyy"],
		"char_ihy":         r["char_ihy"],
		"char_bl":          r["char_bl"],
		"char_iyb":         r["char_iyb"],
		"char_ihb":         r["char_ihb"],
		"charAtk":          r["char_point"],
		"challenger":       true,
		"rank_name":        r["rank_name"],
	}
}

func setDefaultIfMissing(m map[string]any, key string, val any) {
	if _, ok := m[key]; !ok {
		m[key] = val
	}
}

func (h *capiHandler) writeTopPowerTankListHTTP(w http.ResponseWriter, ctx context.Context) {
	if h.pool == nil {
		writeJSON(w, http.StatusOK, []any{})
		return
	}
	q := sqlcdb.New(h.pool)
	h.writeCachedJSONWithFallback(w, "top_tanks", []any{}, func() (any, error) {
		dbRows, err := q.ListTopPowerTanks(ctx)
		if err != nil {
			return nil, err
		}
		rows := make([]map[string]any, 0, len(dbRows))
		for _, item := range dbRows {
			rows = append(rows, map[string]any{
				"char_oid":          item.ProfileID,
				"char_uuid":         item.CharUuid,
				"char_name":         item.CharName,
				"char_maintank":     item.TankID,
				"char_maintank_l":   item.TankLevel,
				"external_id":       item.ExternalID,
				"halo_id":           item.HaloID,
				"char_viptime":      vip.ExpiryTimestampU32(item.VipExpiresAt),
				"char_superviptime": vip.ExpiryTimestampU32(item.SuperVipExpiresAt),
				"char_vippoints":    nonNegativeI32(item.VipPoints),
			})
		}
		return rows, nil
	})
}

func (h *capiHandler) writeTankRankHTTP(w http.ResponseWriter, ctx context.Context, name string, qs url.Values) {
	empty := characterEmptyFallback(name)
	if h.pool == nil {
		writeJSON(w, http.StatusOK, empty)
		return
	}
	q := sqlcdb.New(h.pool)

	tankIDStr := qs.Get("tid")
	if tankIDStr == "" {
		tankIDStr = qs.Get("ti")
	}
	tankID, err := strconv.Atoi(tankIDStr)
	if err != nil || tankID <= 0 {
		writeJSON(w, http.StatusOK, empty)
		return
	}

	if name == "ccharrankquery.php" {
		ident := qs.Get("char")
		rank := 0
		if ident != "" && len(ident) <= 200 {
			var parsedID int64
			if id, pErr := strconv.ParseInt(ident, 10, 64); pErr == nil && id > 0 {
				parsedID = id
			}
			if pos, qErr := q.GetTankRankPositionByIdentity(ctx, sqlcdb.GetTankRankPositionByIdentityParams{
				TankID:    int32(tankID),
				ProfileID: parsedID,
				CharUuid:  ident,
			}); qErr == nil && pos > 0 {
				rank = int(pos)
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"today_rank":    rank,
			"yestoday_rank": 0,
			"total_rank":    rank,
		})
		return
	}

	rd := qs.Get("rd")
	if rd != "" && rd != "0" {
		writeJSON(w, http.StatusOK, empty)
		return
	}
	page, pageSize, ok := parsePageAndLimit(qs, "p", "limit")
	if !ok {
		writeJSON(w, http.StatusOK, empty)
		return
	}

	cacheKey := fmt.Sprintf("tank:%d:%d:%d", tankID, page, pageSize)
	h.writeCachedJSON(w, cacheKey, func() (any, error) {
		start := page * pageSize
		dbRows, qErr := q.ListTankRankPage(ctx, sqlcdb.ListTankRankPageParams{
			TankID: int32(tankID),
			Limit:  int32(pageSize),
			Offset: int32(start),
		})
		if qErr != nil {
			return nil, qErr
		}
		var total int64
		if len(dbRows) > 0 {
			total = dbRows[0].TotalCount
		} else if start > 0 {
			total, qErr = q.CountTankRankEntries(ctx, int32(tankID))
			if qErr != nil {
				return nil, qErr
			}
		}
		rows := make([]map[string]any, 0, len(dbRows))
		for i, item := range dbRows {
			row := map[string]any{
				"char_oid":       item.ProfileID,
				"char_uuid":      item.CharUuid,
				"char_name":      item.CharName,
				"char_rank":      start + i + 1,
				"char_point":     item.ProfVal,
				"char_level":     item.CharLevel,
				"tank_lv":        item.TankLevel,
				"tank_hplv":      item.TankHpLevel,
				"char_yl":        0,
				"char_iyy":       0,
				"char_ihy":       0,
				"char_bl":        0,
				"char_iyb":       0,
				"char_ihb":       0,
			}
			applyPublicVIPFields(row, item.VipExpiresAt, item.SuperVipExpiresAt, item.VipPoints)
			rows = append(rows, row)
		}
		return map[string]any{
			"amount": total,
			"rank":   rows,
		}, nil
	})
}

func (h *capiHandler) writeHelperRankHTTP(w http.ResponseWriter, ctx context.Context, name string, qs url.Values) {
	empty := characterEmptyFallback(name)
	if h.pool == nil {
		writeJSON(w, http.StatusOK, empty)
		return
	}
	if name == "ccharrankquery.php" {
		writeJSON(w, http.StatusOK, empty)
		return
	}
	rd := qs.Get("rd")
	if rd != "" && rd != "0" {
		writeJSON(w, http.StatusOK, empty)
		return
	}
	page, pageSize, ok := parsePageAndLimit(qs, "p", "limit")
	if !ok {
		writeJSON(w, http.StatusOK, empty)
		return
	}

	q := sqlcdb.New(h.pool)
	cacheKey := fmt.Sprintf("helper:%d:%d", page, pageSize)
	h.writeCachedJSON(w, cacheKey, func() (any, error) {
		start := page * pageSize
		dbRows, qErr := q.ListHelperRankPage(ctx, sqlcdb.ListHelperRankPageParams{
			Limit:  int32(pageSize),
			Offset: int32(start),
		})
		if qErr != nil {
			return nil, qErr
		}
		var total int64
		if len(dbRows) > 0 {
			total = dbRows[0].TotalCount
		} else if start > 0 {
			total, qErr = q.CountHelperRankEntries(ctx)
			if qErr != nil {
				return nil, qErr
			}
		}
		rows := make([]map[string]any, 0, len(dbRows))
		for i, item := range dbRows {
			score := int(item.BoosterRank)*100 + int(item.BoosterUpLevel)*10 + int(item.BoosterLevel)
			row := map[string]any{
				"char_oid":           item.ProfileID,
				"char_uuid":          item.CharUuid,
				"char_name":          item.CharName,
				"char_rank":          start + i + 1,
				"char_point":         score,
				"char_level":         item.CharLevel,
				"char_sex":           item.CharSex,
				"char_avatar":        item.CharAvatar,
				"char_teamname":      item.TeamName,
				"char_maintank":      item.MainTankID,
				"char_maintank_e":    item.MainTankExt,
				"halo_id":            item.MainTankHaloID,
				"char_maintank_l":    item.MainTankLevel,
				"char_booster_id":    item.BoosterID,
				"char_booster_r":     item.BoosterRank,
				"char_booster_rcost": item.BoosterRankCost,
				"char_booster_uid":   item.BoosterUuid,
				"char_booster_l":     item.BoosterLevel,
				"char_booster_ul":    item.BoosterUpLevel,
				"char_booster_ucost": item.BoosterUpCost,
				"char_honor":         0,
				"char_yl":            0,
				"char_iyy":           0,
				"char_ihy":           0,
				"char_bl":            0,
				"char_iyb":           0,
				"char_ihb":           0,
			}
			applyPublicVIPFields(row, item.VipExpiresAt, item.SuperVipExpiresAt, item.VipPoints)
			rows = append(rows, row)
		}
		return map[string]any{
			"amount": total,
			"rank":   rows,
		}, nil
	})
}

func parsePageAndLimit(qs url.Values, pageKey, limitKey string) (int, int, bool) {
	page, err := parseQueryIntStrict(qs, pageKey, 0)
	if err != nil {
		return 0, 0, false
	}
	if page < 0 {
		page = 0
	}
	size, err := parseQueryIntStrict(qs, limitKey, 10)
	if err != nil {
		return 0, 0, false
	}
	if size < 1 {
		size = 1
	} else if size > 100 {
		size = 100
	}
	return page, size, true
}

func applyPublicVIPFields(row map[string]any, vipExpiresAt, superVipExpiresAt int64, vipPoints int32) {
	row["char_vip_time"] = vip.ExpiryTimestampU32(vipExpiresAt)
	row["char_vippoint"] = nonNegativeI32(vipPoints)
	row["char_super_vip_time"] = vip.ExpiryTimestampU32(superVipExpiresAt)
}

func nonNegativeI32(v int32) int32 {
	if v < 0 {
		return 0
	}
	return v
}

func buildRankStatus(ctx context.Context, q *sqlcdb.Queries, current int32, ownerID int64, nowUnix int64, ranks []map[string]any) map[string]any {
	entry, err := q.GetRankEntry(ctx, sqlcdb.GetRankEntryParams{
		SeasonID: current,
		EntryKey: fmt.Sprintf("human:%d", ownerID),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		entry, err = q.GetRankEntry(ctx, sqlcdb.GetRankEntryParams{
			SeasonID: current,
			EntryKey: fmt.Sprintf("player:%d", ownerID),
		})
	}
	rating := ranked.InitialRating
	var played, wins, losses, draws int32
	if err == nil {
		rating = int(entry.Rating)
		played = entry.Played
		wins = entry.Wins
		losses = entry.Losses
		draws = entry.Draws
	}

	startsAt, endsAt := ranked.SeasonBounds(current)
	if rs, sErr := q.GetRankSeason(ctx, current); sErr == nil {
		startsAt = rs.StartsAt
		endsAt = rs.EndsAt
	}

	ownRank := 0
	ownChallenger := false
	for _, r := range ranks {
		if isBot, _ := r["is_bot"].(bool); !isBot {
			if oid, _ := r["char_oid"].(int64); oid == ownerID {
				ownRank, _ = r["char_rank"].(int)
				ownChallenger, _ = r["challenger"].(bool)
				break
			}
		}
	}

	mhRows, mhErr := q.ListRecentMatchHistory(ctx, sqlcdb.ListRecentMatchHistoryParams{
		ProfileID: ownerID,
		Limit:     ranked.HistoryLimit,
	})
	history := make([]map[string]any, 0)
	if mhErr == nil {
		for _, mh := range mhRows {
			var summary map[string]any
			if json.Unmarshal(mh.Summary, &summary) == nil && summary != nil {
				history = append(history, summary)
			}
		}
	}

	return map[string]any{
		"season": map[string]any{
			"id":        current,
			"starts_at": startsAt,
			"ends_at":   endsAt,
		},
		"server_time": nowUnix,
		"rating":      rating,
		"section":     ranked.SectionForRating(rating),
		"rank":        ownRank,
		"challenger":  ownChallenger,
		"played":      played,
		"wins":        wins,
		"losses":      losses,
		"draws":       draws,
		"history":     history,
		"rules": map[string]any{
			"win":                        ranked.WinDelta,
			"loss":                       ranked.LossDelta,
			"draw":                       ranked.DrawDelta,
			"initial":                    ranked.InitialRating,
			"days":                       14,
			"keep_seasons":               ranked.KeepSeasons,
			"history_limit":              ranked.HistoryLimit,
			"bot_initial_tier_offset":    -1,
			"bot_persistent":             true,
			"bot_rating_by_match_result": true,
		},
	}
}

func lookupProfileByIdentity(ctx context.Context, q *sqlcdb.Queries, identity string) (sqlcdb.Profile, error) {
	if identity == "" || len(identity) > 200 {
		return sqlcdb.Profile{}, pgx.ErrNoRows
	}
	var profile sqlcdb.Profile
	var err error
	if id, parseErr := strconv.ParseInt(identity, 10, 64); parseErr == nil {
		profile, err = q.GetProfileByID(ctx, id)
	} else {
		err = pgx.ErrNoRows
	}
	if errors.Is(err, pgx.ErrNoRows) {
		profile, err = q.GetProfileByUUID(ctx, identity)
	}
	return profile, err
}

func sortGarageTanksSelectedFirst(tanks []sqlcdb.GarageTank, profile sqlcdb.Profile) {
	selectedUUID := profile.SelectedTankUuid
	if selectedUUID == "" {
		for _, t := range tanks {
			if t.TankID == profile.TankID {
				selectedUUID = t.Uuid
				break
			}
		}
	}
	slices.SortStableFunc(tanks, func(a, b sqlcdb.GarageTank) int {
		aSel := a.Uuid == selectedUUID
		bSel := b.Uuid == selectedUUID
		if aSel == bSel {
			return 0
		}
		if aSel {
			return -1
		}
		return 1
	})
}

func buildPublicProfileMap(ctx context.Context, q *sqlcdb.Queries, profile sqlcdb.Profile) map[string]any {
	var (
		guildID    int64
		guildLevel int32
		guildName  string
		teamID     int64
		teamLevel  int32
		teamName   string
	)
	if member, mErr := q.GetGuildMemberByProfile(ctx, profile.ProfileID); mErr == nil {
		if g, gErr := q.GetGuildByID(ctx, member.GuildID); gErr == nil {
			guildID = g.ID
			guildLevel = g.Level
			guildName = g.Name
		}
		if member.TeamID > 0 {
			if t, tErr := q.GetGuildTeamByID(ctx, member.TeamID); tErr == nil {
				teamID = t.ID
				teamLevel = t.Level
				teamName = t.Name
			}
		}
	}
	row := buildPublicProfileFields(
		profile.ProfileID,
		profile.CharUuid,
		profile.Name,
		profile.Level,
		profile.Avatar,
		profile.DecorateID,
		guildID,
		guildLevel,
		guildName,
		teamID,
		teamLevel,
		teamName,
	)
	applyPublicVIPFields(row, profile.VipExpiresAt, profile.SuperVipExpiresAt, profile.VipPoints)
	return row
}

func buildPublicProfileFields(
	profileID int64,
	charUUID string,
	name string,
	level int16,
	avatar int32,
	decorateID int32,
	guildID int64,
	guildLevel int32,
	guildName string,
	teamID int64,
	teamLevel int32,
	teamName string,
) map[string]any {
	return map[string]any{
		"char_oid":            profileID,
		"account_oid":         profileID,
		"char_uuid":           charUUID,
		"char_name":           name,
		"char_level":          level,
		"char_avatar":         avatar,
		"char_decorate":       decorateID,
		"char_vip_time":       0,
		"char_vippoint":       0,
		"char_super_vip_time": 0,
		"char_elo":            0,
		"elo_section_id":      0,
		"char_charm":          0,
		"char_romantic":       0,
		"char_honors":         []any{},
		"char_honor":          0,
		"char_yl":             0,
		"char_iyy":            0,
		"char_ihy":            0,
		"char_bl":             0,
		"char_iyb":            0,
		"char_ihb":            0,
		"guild_id":            guildID,
		"guild_level":         guildLevel,
		"guild_name":          guildName,
		"team_id":             teamID,
		"team_level":          teamLevel,
		"team_name":           teamName,
	}
}

func maintainRankSeasonsTx(ctx context.Context, q *sqlcdb.Queries, nowUnix int64) (int32, int64, int64, error) {
	maxSeason, err := q.GetMaxRankSeasonID(ctx)
	if err != nil {
		return 0, 0, 0, fmt.Errorf("get max rank season: %w", err)
	}
	current := ranked.SeasonNumber(nowUnix)
	if maxSeason > current {
		current = maxSeason
	}
	prev := current - 1
	if prev < 1 {
		prev = 1
	}
	for id := prev; id <= current; id++ {
		sAt, eAt := ranked.SeasonBounds(id)
		if err := q.InsertRankSeasonIfAbsent(ctx, sqlcdb.InsertRankSeasonIfAbsentParams{
			SeasonID: id,
			StartsAt: sAt,
			EndsAt:   eAt,
		}); err != nil {
			return 0, 0, 0, fmt.Errorf("insert rank season %d: %w", id, err)
		}
	}
	cutoff := current - (ranked.KeepSeasons - 1)
	if cutoff > 1 {
		if err := q.DeleteOldRankSeasons(ctx, cutoff); err != nil {
			return 0, 0, 0, fmt.Errorf("prune rank seasons < %d: %w", cutoff, err)
		}
	}
	startsAt, endsAt := ranked.SeasonBounds(current)
	return current, startsAt, endsAt, nil
}

func parseQueryIntStrict(qs url.Values, key string, def int) (int, error) {
	raw := qs.Get(key)
	if raw == "" {
		return def, nil
	}
	return strconv.Atoi(raw)
}

func observeCharacter(ctx context.Context, pool *pgxpool.Pool, identity string) map[string]any {
	notFound := map[string]any{"state": 0, "char_tank": []any{}, "msg": "Không tìm thấy nhân vật."}
	if pool == nil || identity == "" || len(identity) > 200 {
		return notFound
	}
	q := sqlcdb.New(pool)

	profile, err := lookupProfileByIdentity(ctx, q, identity)
	if err != nil {
		return notFound
	}

	tanks, err := q.ListGarageTanksByProfile(ctx, profile.ProfileID)
	if err != nil {
		return notFound
	}
	// Selected tank first, matching character_info.py::_garage.
	sortGarageTanksSelectedFirst(tanks, profile)

	charTanks := make([]map[string]any, 0, len(tanks))
	for _, t := range tanks {
		charTanks = append(charTanks, map[string]any{
			"tank_tplt_id":    t.TankID,
			"level":           t.Level,
			"external_id":     t.ExternalID,
			"halo_id":         t.HaloID,
			"skin_frame_type": t.SkinFrameType,
			"proficiency_val": t.ProfVal,
			"winmatchs":       0,
			"totalkill":       0,
			"totalassist":     0,
			"fightScore":      0,
		})
	}

	charTech := make(map[string]any, 4)
	for _, kind := range []string{"total", "pvp", "league", "ladderpvp"} {
		charTech[kind] = map[string]any{
			"totalmatchs":      0,
			"winmatchs":        0,
			"winpercent":       0,
			"escapeprecent":    0,
			"killerkingmatchs": 0,
			"assistkingmatchs": 0,
			"kda_count":        0,
			"destroyer_count":  0,
		}
	}

	result := buildPublicProfileMap(ctx, q, profile)
	result["state"] = 1
	result["char_tank"] = charTanks
	result["booster"] = publicCompanion(ctx, q, profile.ProfileID)
	result["military_star"] = economy.CountMilitaryStars(tanks)
	result["char_tech"] = charTech
	return result
}

func publicCompanion(ctx context.Context, q *sqlcdb.Queries, profileID int64) map[string]any {
	bp, err := q.GetBoosterProfile(ctx, profileID)
	if err != nil || bp.ActiveUuid == "" {
		return nil
	}
	items, err := q.ListInventoryItemsByProfileAndContainer(ctx, sqlcdb.ListInventoryItemsByProfileAndContainerParams{
		ProfileID: profileID,
		Container: 5,
	})
	if err != nil {
		return nil
	}
	var found *sqlcdb.InventoryItem
	for i := range items {
		if items[i].Uuid == bp.ActiveUuid {
			if found != nil {
				return nil
			}
			found = &items[i]
		}
	}
	if found == nil || found.Count != 1 || found.TemplateID <= 0 {
		return nil
	}
	if found.Rank < 0 || found.RankCost < 0 || found.Level < 0 || found.UpLevel < 0 || found.UpCost < 0 {
		return nil
	}
	return map[string]any{
		"booster_tid":    found.TemplateID,
		"booster_r":      found.Rank,
		"booster_rcost":  found.RankCost,
		"booster_l":      found.Level,
		"booster_ul":     found.UpLevel,
		"booster_ulcost": found.UpCost,
	}
}

func writeRaw(w http.ResponseWriter, status int, contentType string, raw []byte) {
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = w.Write(raw)
}

func parseQueryInt(qs url.Values, key string, def int) int {
	raw := qs.Get(key)
	if raw == "" {
		return def
	}
	v, err := strconv.Atoi(raw)
	if err != nil {
		return def
	}
	return v
}
