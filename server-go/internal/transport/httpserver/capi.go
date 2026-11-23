package httpserver

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/bangbang/server-go/internal/app/economy"
	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/gamedata"
	"github.com/bangbang/server-go/internal/store/postgres/sqlcdb"
)

const cosmeticGoodsBase = 70_000_000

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
		writeCharacterInfoResponse(w, r.Context(), pool, name, qs)
		return true
	}

	if isGuildHTTPRoute(name) {
		handleGuildHTTP(w, r, pool, catalog, clk, name, qs)
		return true
	}

	gt := qs.Get("gt")
	if !strings.HasPrefix(path, "/capi") && !strings.HasSuffix(name, ".php") {
		return false
	}

	if name == "goodsshopquery.php" || (name == "cshopquery.php" && gt != "") {
		rawXML := buildCosmeticShopXML(catalog, qs, clk.Now().Unix())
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

type cosmeticEntry struct {
	ID    int `json:"id"`
	Label int `json:"label"`
}

func buildCosmeticShopXML(catalog *gamedata.Catalog, qs url.Values, nowSec int64) []byte {
	gt := parseQueryInt(qs, "gt", 3)
	st := parseQueryInt(qs, "st", 1)
	page := max(0, parseQueryInt(qs, "p", 0))
	size := max(1, min(100, parseQueryInt(qs, "r", 3)))

	if gt != 3 && gt != 9 {
		return buildNormalShopXML(catalog, gt, st, page, size, nowSec)
	}

	var rows []cosmeticEntry
	if catalog != nil && st == 1 {
		var catMap map[string]cosmeticEntry
		if err := unmarshalRaw(catalog.CosmeticShopCatalog(), &catMap); err == nil {
			for _, entry := range catMap {
				if entry.Label == gt {
					rows = append(rows, entry)
				}
			}
		}
	}
	slices.SortFunc(rows, func(a, b cosmeticEntry) int {
		return a.ID - b.ID
	})

	start := min(page*size, len(rows))
	end := min((page+1)*size, len(rows))

	var b strings.Builder
	b.WriteString(xml.Header)
	fmt.Fprintf(&b, `<query amount="%d" cur_time="%d">`, len(rows), nowSec)
	goodsType := 8
	if gt == 3 {
		goodsType = 3
	}
	for _, row := range rows[start:end] {
		fmt.Fprintf(
			&b,
			`<row goods_id="%d" template_oid="%d" slot_no="0" first_label="%d" second_label="1" goods_type="%d" coin_type="2" price1="100" price2="0" price3="0" count_1="0" count_2="0" count_3="0" coin_type2="0" is_agio="0" is_new="0" is_hot="0" is_limit_time="0" is_limit_count="0" limit_level="0" vip_level="0" can_use_gift="0" />`,
			cosmeticGoodsBase+row.ID, row.ID, gt, goodsType,
		)
	}
	b.WriteString(`</query>`)
	return []byte(b.String())
}

func buildNormalShopXML(catalog *gamedata.Catalog, gt, st, page, size int, nowSec int64) []byte {
	var offers []economy.ShopOffer
	if shopCat, err := economy.LoadNormalShopCatalog(catalog); err == nil {
		for _, o := range shopCat.Offers {
			if !o.Available || o.Tab != gt || len(o.Payments) == 0 {
				continue
			}
			if st == 0 || st == 1 {
				offers = append(offers, o)
			} else if st == 3 {
				hasGift := o.CanUseGift
				for _, p := range o.Payments {
					if p.CoinType == 3 {
						hasGift = true
						break
					}
				}
				if hasGift {
					offers = append(offers, o)
				}
			}
		}
	}
	start := min(page*size, len(offers))
	end := min((page+1)*size, len(offers))

	var b strings.Builder
	b.WriteString(xml.Header)
	fmt.Fprintf(&b, `<query amount="%d" cur_time="%d">`, len(offers), nowSec)
	secondLabel := st
	if secondLabel == 0 {
		secondLabel = 1
	}
	for idx, o := range offers[start:end] {
		primary := o.Payments[0]
		coinType2, price21 := 0, 0
		if len(o.Payments) > 1 {
			coinType2 = o.Payments[1].CoinType
			price21 = o.Payments[1].Price
		}
		goodsType := 4
		switch o.GrantKind {
		case "tank":
			goodsType = 2
		case "skin":
			goodsType = 6
		}
		count1 := 0
		if primary.Quantity > 1 {
			count1 = primary.Quantity
		}
		isNewHot := 0
		if gt == 1 {
			isNewHot = 1
		}
		canUseGift := 0
		if o.CanUseGift {
			canUseGift = 1
		}
		fmt.Fprintf(
			&b,
			`<row goods_uuid="offline-goods-%d" goods_id="%d" template_oid="%d" slot_no="%d" goods_sort="%d" first_label="%d" second_label="%d" goods_type="%d" coin_type="%d" token_itemid="0" price1="%d" price2="0" price3="0" count_1="%d" count_2="0" count_3="0" coin_type2="%d" price2_1="%d" price2_2="0" price2_3="0" is_agio="0" agio_price1="0" agio_price2="0" agio_price3="0" agio_price2_1="0" agio_price2_2="0" agio_price2_3="0" agio_time="0000-00-00 00:00:00" agio_time_out="0000-00-00 00:00:00" is_new="%d" is_hot="%d" is_limit_time="0" sale_time="0000-00-00 00:00:00" sale_time_out="0000-00-00 00:00:00" is_limit_count="0" limit_count="0" char_limit_count="0" char_limit_cyc="0" space_count="0" salesum="0" char_count="" limit_level="0" vip_level="0" can_use_gift="%d" />`,
			o.GoodsID, o.GoodsID, o.ItemID, idx, idx, gt, secondLabel, goodsType, primary.CoinType, primary.Price, count1, coinType2, price21, isNewHot, isNewHot, canUseGift,
		)
	}
	b.WriteString(`</query>`)
	return []byte(b.String())
}

func writeCharacterInfoResponse(w http.ResponseWriter, ctx context.Context, pool *pgxpool.Pool, name string, qs url.Values) {
	switch name {
	case "observechar.php":
		res := observeCharacter(ctx, pool, qs.Get("charoid"))
		writeJSON(w, http.StatusOK, res)
	case "ctoppowertanklist.php":
		writeJSON(w, http.StatusOK, []any{})
	case "ccharrankquery.php":
		writeJSON(w, http.StatusOK, map[string]any{"today_rank": 0, "yestoday_rank": 0, "total_rank": 0})
	case "cchallengerankquery.php":
		writeJSON(w, http.StatusOK, map[string]any{"amount": 0, "datas": []any{}})
	case "crankstatus.php":
		writeJSON(w, http.StatusOK, map[string]any{"error": "Không tìm thấy nhân vật."})
	default:
		writeJSON(w, http.StatusOK, map[string]any{"amount": 0, "rank": []any{}})
	}
}

func observeCharacter(ctx context.Context, pool *pgxpool.Pool, identity string) map[string]any {
	notFound := map[string]any{"state": 0, "char_tank": []any{}, "msg": "Không tìm thấy nhân vật."}
	if pool == nil || identity == "" || len(identity) > 200 {
		return notFound
	}
	q := sqlcdb.New(pool)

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
	if err != nil {
		return notFound
	}

	tanks, err := q.ListGarageTanksByProfile(ctx, profile.ProfileID)
	if err != nil {
		return notFound
	}
	// Selected tank first, matching character_info.py::_garage.
	slices.SortStableFunc(tanks, func(a, b sqlcdb.GarageTank) int {
		aSel := a.Uuid == profile.SelectedTankUuid
		bSel := b.Uuid == profile.SelectedTankUuid
		if aSel == bSel {
			return 0
		}
		if aSel {
			return -1
		}
		return 1
	})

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

	return map[string]any{
		"state":               1,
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
		"guild_id":            0,
		"guild_level":         0,
		"guild_name":          "",
		"team_id":             0,
		"team_level":          0,
		"team_name":           "",
		"char_tank":           charTanks,
		"booster":             nil,
		"military_star":       0,
		"char_tech":           charTech,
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
