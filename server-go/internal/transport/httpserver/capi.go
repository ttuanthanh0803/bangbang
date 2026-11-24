package httpserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/bangbang/server-go/internal/app/economy"
	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/domain/ranked"
	"github.com/bangbang/server-go/internal/gamedata"
	pgstore "github.com/bangbang/server-go/internal/store/postgres"
	"github.com/bangbang/server-go/internal/store/postgres/sqlcdb"
)

var characterHTTPRoutes = map[string]struct{}{
	"observechar.php":         {},
	"crankquery.php":          {},
	"ccharrankquery.php":      {},
	"ctoppowertanklist.php":   {},
	"cchallengerankquery.php": {},
	"crankstatus.php":         {},
}

func handleCAPI(w http.ResponseWriter, r *http.Request, pool *pgxpool.Pool, catalog *gamedata.Catalog, clk clock.Clock) bool {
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
		writeCharacterInfoResponse(w, r.Context(), pool, catalog, clk, name, qs)
		return true
	}

	if isGuildHTTPRoute(name) {
		handleGuildHTTP(w, r, pool, catalog, clk, name, qs)
		return true
	}

	if !strings.HasPrefix(path, "/capi") && !strings.HasSuffix(name, ".php") {
		return false
	}

	if name == "goodsshopquery.php" || (name == "cshopquery.php" && qs.Has("gt")) {
		rawXML := economy.BuildCosmeticShopXML(catalog, qs, clk.Now().Unix())
		writeRaw(w, http.StatusOK, "application/xml; charset=utf-8", rawXML)
		return true
	}

	switch name {
	case "ongamestart.php", "ongamestart":
		writeJSON(w, http.StatusOK, map[string]any{
			"state":      1,
			"servertime": clk.Now().Unix(),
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
		if shopCat, err := economy.LoadNormalShopCatalog(catalog); err == nil {
			writeJSON(w, http.StatusOK, shopCat.PublicCatalogPayload())
			return true
		}
		writeJSON(w, http.StatusOK, map[string]any{"state": 1, "rows": []any{}})
		return true
	case "cshopquery.php":
		if raw, ok := readHTTPBootstrap(catalog,
			"live_netzone.id.vn_capi_cShopQuery.php_",
			"live_netzone.id.vn_8080_capi_cShopQuery.php_",
		); ok {
			writeRaw(w, http.StatusOK, "application/xml; charset=utf-8", raw)
			return true
		}
	case "ctankrentlist.php":
		if raw, ok := readHTTPBootstrap(catalog,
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

func writeCharacterInfoResponse(w http.ResponseWriter, ctx context.Context, pool *pgxpool.Pool, catalog *gamedata.Catalog, clk clock.Clock, name string, qs url.Values) {
	if name == "observechar.php" {
		writeJSON(w, http.StatusOK, observeCharacter(ctx, pool, qs.Get("charoid")))
		return
	}
	if name == "ctoppowertanklist.php" {
		writeJSON(w, http.StatusOK, []any{})
		return
	}
	if name == "crankstatus.php" || name == "cchallengerankquery.php" || ((name == "crankquery.php" || name == "ccharrankquery.php") && qs.Get("rt") == "4") {
		writeJSON(w, http.StatusOK, handleRankedHTTP(ctx, pool, clk, name, qs))
		return
	}
	if name == "crankquery.php" || name == "ccharrankquery.php" {
		writeJSON(w, http.StatusOK, handleMilitaryRankHTTP(ctx, pool, catalog, name, qs))
		return
	}
	writeJSON(w, http.StatusOK, characterEmptyFallback(name))
}

func handleMilitaryRankHTTP(ctx context.Context, pool *pgxpool.Pool, catalog *gamedata.Catalog, name string, qs url.Values) any {
	empty := characterEmptyFallback(name)
	if pool == nil {
		return empty
	}
	rt, err := parseQueryIntStrict(qs, "rt", 0)
	if err != nil || rt != 11 {
		return empty
	}
	if name == "crankquery.php" {
		rd := qs.Get("rd")
		if rd != "" && rd != "0" {
			return empty
		}
	}

	profiles, err := loadAllProfiles(ctx, pool)
	if err != nil {
		return empty
	}
	q := sqlcdb.New(pool)

	type militaryRankedRow struct {
		stars    int
		when     int64
		profile  sqlcdb.Profile
		mainTank sqlcdb.GarageTank
	}
	rankedRows := make([]militaryRankedRow, 0, len(profiles))
	for _, p := range profiles {
		tanks, tErr := q.ListGarageTanksByProfile(ctx, p.ProfileID)
		if tErr != nil || len(tanks) == 0 {
			continue
		}
		sortGarageTanksSelectedFirst(tanks, p)
		stars := economy.CountMilitaryStars(tanks)
		when := int64(math.MaxInt64)
		if stamp, sErr := q.GetMilitaryRankStamp(ctx, p.ProfileID); sErr == nil && int(stamp.Stars) == stars {
			when = stamp.AchievedAtNs
		}
		rankedRows = append(rankedRows, militaryRankedRow{
			stars:    stars,
			when:     when,
			profile:  p,
			mainTank: tanks[0],
		})
	}
	sort.SliceStable(rankedRows, func(i, j int) bool {
		if rankedRows[i].stars != rankedRows[j].stars {
			return rankedRows[i].stars > rankedRows[j].stars
		}
		if rankedRows[i].when != rankedRows[j].when {
			return rankedRows[i].when < rankedRows[j].when
		}
		return rankedRows[i].profile.ProfileID < rankedRows[j].profile.ProfileID
	})

	if name == "ccharrankquery.php" {
		found, ok := findProfileByIdentity(profiles, qs.Get("char"))
		rank := 0
		if ok {
			for i, row := range rankedRows {
				if row.profile.ProfileID == found.ProfileID {
					rank = i + 1
					break
				}
			}
		}
		return map[string]any{
			"today_rank":    rank,
			"yestoday_rank": 0,
			"total_rank":    rank,
		}
	}

	page, err := parseQueryIntStrict(qs, "p", 0)
	if err != nil {
		return empty
	}
	if page < 0 {
		page = 0
	}
	size, err := parseQueryIntStrict(qs, "limit", 10)
	if err != nil {
		return empty
	}
	if size < 1 {
		size = 1
	} else if size > 100 {
		size = 100
	}

	start := page * size
	end := start + size
	rows := make([]map[string]any, 0)
	if start < len(rankedRows) {
		if end > len(rankedRows) {
			end = len(rankedRows)
		}
		for i := start; i < end; i++ {
			item := rankedRows[i]
			row := buildPublicProfileMap(ctx, q, item.profile)
			milName := ""
			if catalog != nil {
				if b, bErr := economy.BuildMilitaryRank(catalog, item.stars); bErr == nil {
					milName = b.Name
				}
			}
			teamName, _ := row["team_name"].(string)
			row["char_rank"] = i + 1
			row["char_point"] = item.stars
			row["all_point"] = item.stars
			row["military_name"] = milName
			row["char_teamname"] = teamName
			row["char_maintank"] = item.mainTank.TankID
			row["char_maintank_l"] = item.mainTank.Level
			row["char_maintank_e"] = item.mainTank.ExternalID
			row["halo_id"] = item.mainTank.HaloID
			rows = append(rows, row)
		}
	}
	return map[string]any{
		"amount": len(rankedRows),
		"rank":   rows,
	}
}

func handleRankedHTTP(ctx context.Context, pool *pgxpool.Pool, clk clock.Clock, name string, qs url.Values) any {
	if pool == nil {
		return characterEmptyFallback(name)
	}
	nowUnix := time.Now().Unix()
	if clk != nil {
		nowUnix = clk.Now().Unix()
	}

	var result any = map[string]any{"amount": 0, "rank": []any{}}
	err := pgstore.WithTx(ctx, pool, func(ctx context.Context, q *sqlcdb.Queries) error {
		current, _, _, err := maintainRankSeasonsTx(ctx, q, nowUnix)
		if err != nil {
			return err
		}
		var ownerID int64
		if ident := qs.Get("char"); ident != "" && len(ident) <= 200 {
			if p, pErr := lookupProfileByIdentity(ctx, q, ident); pErr == nil {
				ownerID = p.ProfileID
			}
		}

		if name == "crankstatus.php" {
			if ownerID <= 0 {
				result = map[string]any{"error": "Không tìm thấy nhân vật."}
				return nil
			}
			rows, err := buildRankedRows(ctx, q, current, ownerID)
			if err != nil {
				return err
			}
			result = buildRankStatus(ctx, q, current, ownerID, nowUnix, rows)
			return nil
		}

		requested := qs.Get("season")
		season := current
		if requested == "previous" {
			season = current - 1
		}
		rows, err := buildRankedRows(ctx, q, season, ownerID)
		if err != nil {
			return err
		}

		switch name {
		case "ccharrankquery.php":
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
			result = map[string]any{
				"total_rank":    totalRank,
				"today_rank":    0,
				"yestoday_rank": 0,
			}
		case "cchallengerankquery.php":
			winners := make([]map[string]any, 0)
			for _, r := range rows {
				if isCh, _ := r["challenger"].(bool); isCh {
					winners = append(winners, r)
				}
			}
			result = map[string]any{
				"amount": len(winners),
				"datas":  winners,
			}
		default:
			page, err := parseQueryIntStrict(qs, "p", 0)
			if err != nil {
				return err
			}
			if page < 0 {
				page = 0
			}
			size, err := parseQueryIntStrict(qs, "limit", 10)
			if err != nil {
				return err
			}
			if size < 1 {
				size = 1
			} else if size > 100 {
				size = 100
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
			result = map[string]any{
				"amount":         len(rows),
				"rank":           sliced,
				"season_id":      season,
				"current_season": current,
			}
		}
		return nil
	})
	if err != nil {
		return map[string]any{"amount": 0, "rank": []any{}}
	}
	return result
}

func buildRankedRows(ctx context.Context, q *sqlcdb.Queries, season int32, ownerID int64) ([]map[string]any, error) {
	ownerFilter := ownerID
	if ownerFilter <= 0 {
		ownerFilter = -1
	}
	entries, err := q.ListRankEntriesForOwner(ctx, sqlcdb.ListRankEntriesForOwnerParams{
		SeasonID: season,
		OwnerID:  ownerFilter,
	})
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
			if p, pErr := q.GetProfileByID(ctx, r.ProfileID); pErr == nil {
				data["char_oid"] = p.ProfileID
				data["char_uuid"] = p.CharUuid
				data["char_name"] = p.Name
				data["char_level"] = p.Level
				data["char_avatar"] = p.Avatar
				data["char_decorate"] = p.DecorateID
				data["char_maintank"] = p.TankID
				data["char_maintank_l"] = p.TankLevel
				data["char_maintank_e"] = p.TankExt
				data["halo_id"] = p.HaloID
			}
		} else {
			if av, ok := data["char_avatar"]; !ok || av == nil {
				data["char_avatar"] = 2801001
			} else if avNum, ok := av.(float64); ok && avNum <= 0 {
				data["char_avatar"] = 2801001
			}
		}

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

func loadAllProfiles(ctx context.Context, pool *pgxpool.Pool) ([]sqlcdb.Profile, error) {
	rows, err := pool.Query(ctx, `
		SELECT profile_id, username, char_uuid, name, level, sex, vip_level, avatar, decorate_id,
		       inventory_slots, selected_tank_uuid, tank_id, tank_level, tank_strength, tank_ext,
		       halo_id, skin_frame_type, gold, silver, voucher, honor, crystal, present_point,
		       created_at, updated_at
		FROM profiles
		ORDER BY profile_id ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]sqlcdb.Profile, 0)
	for rows.Next() {
		var p sqlcdb.Profile
		if err := rows.Scan(
			&p.ProfileID, &p.Username, &p.CharUuid, &p.Name, &p.Level, &p.Sex, &p.VipLevel,
			&p.Avatar, &p.DecorateID, &p.InventorySlots, &p.SelectedTankUuid, &p.TankID,
			&p.TankLevel, &p.TankStrength, &p.TankExt, &p.HaloID, &p.SkinFrameType,
			&p.Gold, &p.Silver, &p.Voucher, &p.Honor, &p.Crystal, &p.PresentPoint,
			&p.CreatedAt, &p.UpdatedAt,
		); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func findProfileByIdentity(profiles []sqlcdb.Profile, identity string) (sqlcdb.Profile, bool) {
	if identity == "" || len(identity) > 200 {
		return sqlcdb.Profile{}, false
	}
	for _, p := range profiles {
		if identity == strconv.FormatInt(p.ProfileID, 10) || identity == p.CharUuid {
			return p, true
		}
	}
	return sqlcdb.Profile{}, false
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
	return map[string]any{
		"char_oid":            profile.ProfileID,
		"account_oid":         profile.ProfileID,
		"char_uuid":           profile.CharUuid,
		"char_name":           profile.Name,
		"char_level":          profile.Level,
		"char_avatar":         profile.Avatar,
		"char_decorate":       profile.DecorateID,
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
