package bots

import (
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/cockroachdb/apd/v3"

	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/gamedata"
	"github.com/bangbang/server-go/internal/pycompat"
)

// RecommendFallbacks maps tanks without a native level-5 recommendation row to their
// corresponding native archetype recommendation (bot_loadouts.py::RECOMMEND_FALLBACKS).
var RecommendFallbacks = map[int]int{
	10000002: 10000032,
	10000098: 10000086,
}

// LoadoutSlots lists the five Guild skill slots equipped on virtual bots (bot_loadouts.py::SLOTS).
var LoadoutSlots = []string{"1", "5", "6", "7", "8"}

// CrystalRecommendation records the native level-5 crystal recommendation metadata.
type CrystalRecommendation struct {
	Tank           int
	Native         bool
	SourceItems    []int
	LevelFiveItems []int
}

// MilitaryLoadoutBuild summarizes the maximum military rank build for virtual bots.
type MilitaryLoadoutBuild struct {
	Stars int
	Rank  int
	Name  string
	Attrs []arena.CrystalAttr
}

// TankLoadoutBuild holds the precomputed frozen loadout for one tank ID.
type TankLoadoutBuild struct {
	Role           string
	Guild          arena.GuildBuild
	Board          []int
	Crystals       []arena.CrystalAttr
	Recommendation CrystalRecommendation
}

// LoadoutCatalog holds precomputed virtual bot equipment builds from native templates.
type LoadoutCatalog struct {
	Builds     map[int]TankLoadoutBuild
	GuildOwned map[string]int
	Military   MilitaryLoadoutBuild
}

// LoadoutSetup configures optional bot equipment flags (bot_loadouts.py::apply setup).
type LoadoutSetup struct {
	Ranked      bool
	BotGuild    bool
	BotCrystals bool
	BotMilitary bool
}

// BotLoadoutTarget captures the mutable bot profile fields populated by Apply.
type BotLoadoutTarget struct {
	TankID                int
	Elo                   int
	NPCTemplate           int
	Human                 bool
	ObjectID              int
	BotLoadoutVersion     int
	BotLoadoutTank        int
	BotLoadoutRole        string
	BotRankFull           bool
	Military              MilitaryLoadoutBuild
	MilitaryStar          int
	Guild                 arena.GuildBuild
	GuildOwned            map[string]int
	CrystalBoard          []int
	Crystals              []arena.CrystalAttr
	CrystalRecommendation *CrystalRecommendation
}

// Eligible reports whether an actor is eligible for a virtual bot loadout
// (bot_loadouts.py::eligible). NPCs, clones, summons, and map objects never inherit one.
func Eligible(ident int, info arena.LoadoutInfo) bool {
	return arena.LoadoutEligible(ident, info)
}

type gemTemplate struct {
	id        int
	color     int
	attrGroup int
	level     int
}

type attrSig struct {
	attrType  int
	valueType int
}

// BuildLoadoutCatalog constructs the native bot loadout catalog from XML templates
// (bot_loadouts.py::catalog).
func BuildLoadoutCatalog(cat *gamedata.Catalog) (*LoadoutCatalog, error) {
	if cat == nil {
		return nil, errors.New("loadouts: nil gamedata catalog")
	}
	itemTable, ok := cat.Table("ItemTemplate_table.xml")
	if !ok {
		return nil, errors.New("loadouts: missing ItemTemplate_table.xml")
	}
	gems := make(map[int]gemTemplate)
	gemIDs := make([]int, 0, 64)
	for _, r := range itemTable.Rows() {
		id, err := strconv.Atoi(r["nItemId"])
		if err != nil {
			continue
		}
		nType, _ := strconv.Atoi(r["nType"])
		if nType == 56 && id%10000 >= 100 {
			color, _ := strconv.Atoi(r["iReuseA"])
			attrGroup, _ := strconv.Atoi(r["iReuseC"])
			level, _ := strconv.Atoi(r["iReuseD"])
			gems[id] = gemTemplate{id: id, color: color, attrGroup: attrGroup, level: level}
			gemIDs = append(gemIDs, id)
		}
	}
	sort.Ints(gemIDs)
	if len(gems) != 53 {
		return nil, fmt.Errorf("loadouts: expected 53 modern crystals, got %d", len(gems))
	}

	schemeTable, ok := cat.Table("CrystalSchemeTemplate_table.xml")
	if !ok {
		return nil, errors.New("loadouts: missing CrystalSchemeTemplate_table.xml")
	}
	positions := make(map[int]int, 30)
	for _, r := range schemeTable.Rows() {
		posID, err1 := strconv.Atoi(r["nPosId"])
		cType, err2 := strconv.Atoi(r["nCrystalType"])
		if err1 == nil && err2 == nil {
			positions[posID] = cType
		}
	}
	if len(positions) != 30 {
		return nil, fmt.Errorf("loadouts: invalid crystal board slot count %d", len(positions))
	}
	for p := 1; p <= 30; p++ {
		if _, exists := positions[p]; !exists {
			return nil, fmt.Errorf("loadouts: missing crystal board slot %d", p)
		}
	}

	attrTable, ok := cat.Table("CrystalAttrTemplate_table.xml")
	if !ok {
		return nil, errors.New("loadouts: missing CrystalAttrTemplate_table.xml")
	}
	attrs := make(map[int][]arena.CrystalAttr)
	for _, r := range attrTable.Rows() {
		gid, err := strconv.Atoi(r["nAttrGroupId"])
		if err != nil {
			continue
		}
		at, _ := strconv.Atoi(r["nAttrType"])
		vt, _ := strconv.Atoi(r["nValueType"])
		attrs[gid] = append(attrs[gid], arena.CrystalAttr{
			AttrType:  at,
			ValueType: vt,
			Value:     r["fAttrValue"],
		})
	}

	baseTable, ok := cat.Table("TankBaseTemplate_table.xml")
	if !ok {
		return nil, errors.New("loadouts: missing TankBaseTemplate_table.xml")
	}
	baseRows := make(map[int]gamedata.Row, len(baseTable.Rows()))
	baseIDs := make([]int, 0, len(baseTable.Rows()))
	for _, r := range baseTable.Rows() {
		tid, err := strconv.Atoi(r["nTankId"])
		if err != nil {
			continue
		}
		baseRows[tid] = r
		baseIDs = append(baseIDs, tid)
	}
	sort.Ints(baseIDs)

	rmdTable, ok := cat.Table("CrystalTankRmdTemplate_table.xml")
	if !ok {
		return nil, errors.New("loadouts: missing CrystalTankRmdTemplate_table.xml")
	}
	recommendations := make(map[int][]int)
	for _, r := range rmdTable.Rows() {
		lvl, _ := strconv.Atoi(r["nCrystalLevel"])
		if lvl != 5 {
			continue
		}
		tid, err := strconv.Atoi(r["nTankId"])
		if err != nil {
			continue
		}
		parts := strings.Split(r["szRmdCrystal"], "|")
		items := make([]int, 0, len(parts))
		for _, p := range parts {
			v, pErr := strconv.Atoi(strings.TrimSpace(p))
			if pErr != nil {
				return nil, fmt.Errorf("loadouts: invalid rmd crystal %q for tank %d: %w", p, tid, pErr)
			}
			items = append(items, v)
		}
		recommendations[tid] = items
	}

	guildTable, ok := cat.Table("GuildSkillTemplate_table.xml")
	if !ok {
		return nil, errors.New("loadouts: missing GuildSkillTemplate_table.xml")
	}
	maxGuild := make(map[int]arena.GuildSkillItem)
	for _, r := range guildTable.Rows() {
		group, err1 := strconv.Atoi(r["nGuildSkillId"])
		level, err2 := strconv.Atoi(r["nLevel"])
		skill, err3 := strconv.Atoi(r["nSkillTpltPvpId"])
		if err1 != nil || err2 != nil || err3 != nil {
			continue
		}
		if cur, exists := maxGuild[group]; !exists || level > cur.Level {
			maxGuild[group] = arena.GuildSkillItem{
				Group: group,
				Level: level,
				Skill: skill,
			}
		}
	}

	military, err := maximumMilitaryBuild(cat, attrs)
	if err != nil {
		return nil, err
	}

	signatureOf := func(attrGroup int) []attrSig {
		list := attrs[attrGroup]
		sig := make([]attrSig, len(list))
		for i, a := range list {
			sig[i] = attrSig{attrType: a.AttrType, valueType: a.ValueType}
		}
		return sig
	}
	sameSignature := func(a, b []attrSig) bool {
		if len(a) != len(b) {
			return false
		}
		for i := range a {
			if a[i] != b[i] {
				return false
			}
		}
		return true
	}

	levelFive := func(ident int) (int, error) {
		g, exists := gems[ident]
		if !exists {
			return 0, fmt.Errorf("loadouts: unknown crystal item %d", ident)
		}
		if g.level == 5 {
			return ident, nil
		}
		sig := signatureOf(g.attrGroup)
		var matches []int
		for _, id := range gemIDs {
			cand := gems[id]
			if cand.level == 5 && cand.color == g.color && sameSignature(signatureOf(cand.attrGroup), sig) {
				matches = append(matches, id)
			}
		}
		// Old combined armor has separate physical/energy versions at level 5.
		// The physical branch is the native same-family upgrade (5650205).
		if len(matches) == 0 && len(sig) == 1 && sig[0] == (attrSig{attrType: 2, valueType: 1}) {
			return 5650205, nil
		}
		if len(matches) != 1 {
			return 0, fmt.Errorf("loadouts: ambiguous level-five recommendation %d (%d matches)", ident, len(matches))
		}
		return matches[0], nil
	}

	decCtx := pycompat.NewDecimalContext()
	builds := make(map[int]TankLoadoutBuild, len(baseIDs))
	for _, tank := range baseIDs {
		row := baseRows[tank]
		source := tank
		if fb, hasFB := RecommendFallbacks[tank]; hasFB {
			source = fb
		}
		srcItems, hasRmd := recommendations[source]
		if !hasRmd {
			continue
		}
		selected := make([]int, len(srcItems))
		byColor := make(map[int]int, 3)
		for i, itemID := range srcItems {
			lv5, lErr := levelFive(itemID)
			if lErr != nil {
				return nil, lErr
			}
			selected[i] = lv5
			byColor[gems[lv5].color] = lv5
		}
		if len(byColor) != 3 {
			return nil, fmt.Errorf("loadouts: native bot crystal board for tank %d has %d colors", tank, len(byColor))
		}
		board := make([]int, 30)
		for p := 1; p <= 30; p++ {
			board[p-1] = byColor[positions[p]]
		}
		var flattened []arena.CrystalAttr
		for _, itemID := range board {
			flattened = append(flattened, attrs[gems[itemID].attrGroup]...)
		}

		stats, sErr := cat.TankStats(tank, 6, 0)
		if sErr != nil {
			return nil, fmt.Errorf("loadouts: TankStats(%d, 6, 0): %w", tank, sErr)
		}
		egAtk, eErr := pycompat.ParseDecimal(stats["iEgAtk"])
		if eErr != nil {
			egAtk = pycompat.DecimalFromInt(0)
		}
		atk, aErr := pycompat.ParseDecimal(stats["iAttack"])
		if aErr != nil {
			atk = pycompat.DecimalFromInt(0)
		}
		cmp := egAtk.Cmp(atk)
		energy := cmp > 0
		if cmp == 0 {
			for _, itemID := range selected {
				for _, a := range attrs[gems[itemID].attrGroup] {
					if a.AttrType == 5 {
						energy = true
						break
					}
				}
				if energy {
					break
				}
			}
		}
		attack, penetration := 1600, 2100
		if energy {
			attack, penetration = 1700, 2200
		}

		kind, _ := strconv.Atoi(row["nClassification"])
		desc := row["szDescription"]
		var role string
		var groups [5]int
		switch {
		case kind == 2:
			role = "tank"
			groups = [5]int{1500, 1200, 1300, 1400, 2800}
		case kind == 3:
			role = "support"
			groups = [5]int{1100, 1200, 1300, 1400, attack}
		case strings.Contains(desc, "射手") || strings.Contains(desc, "Xạ thủ") || tank == 10000101:
			role = "marksman"
			groups = [5]int{1800, attack, penetration, 2500, 2800}
		case strings.Contains(desc, "刺客") || strings.Contains(desc, "Sát thủ"):
			role = "assassin"
			groups = [5]int{3100, attack, penetration, 1200, 2800}
		case strings.Contains(desc, "法师") || strings.Contains(desc, "Pháp sư"):
			role = "caster"
			groups = [5]int{3300, attack, penetration, 1200, 2800}
		default:
			role = "fighter"
			groups = [5]int{2600, attack, penetration, 1200, 2800}
		}

		guildSlots := make(map[string]arena.GuildSkillItem, len(LoadoutSlots))
		for i, slot := range LoadoutSlots {
			guildSlots[slot] = maxGuild[groups[i]]
		}

		_ = decCtx
		builds[tank] = TankLoadoutBuild{
			Role:     role,
			Guild:    arena.GuildBuild{Slots: guildSlots},
			Board:    board,
			Crystals: flattened,
			Recommendation: CrystalRecommendation{
				Tank:           source,
				Native:         source == tank,
				SourceItems:    append([]int(nil), srcItems...),
				LevelFiveItems: selected,
			},
		}
	}

	owned := make(map[string]int, len(maxGuild))
	for g, item := range maxGuild {
		owned[strconv.Itoa(g)] = item.Level
	}

	return &LoadoutCatalog{
		Builds:     builds,
		GuildOwned: owned,
		Military:   military,
	}, nil
}

func maximumMilitaryBuild(cat *gamedata.Catalog, attrs map[int][]arena.CrystalAttr) (MilitaryLoadoutBuild, error) {
	rankTable, ok := cat.Table("MilitaryRankTemplate_table.xml")
	if !ok {
		return MilitaryLoadoutBuild{}, errors.New("loadouts: missing MilitaryRankTemplate_table.xml")
	}
	type rankRow struct {
		threshold int
		id        int
		name      string
		attrs     []arena.CrystalAttr
	}
	rows := make([]rankRow, 0, len(rankTable.Rows()))
	for _, r := range rankTable.Rows() {
		threshold, _ := strconv.Atoi(r["nTankStar"])
		id, _ := strconv.Atoi(r["nRankId"])
		var rowAttrs []arena.CrystalAttr
		for _, key := range []string{"nAttrGroupId", "nSpecAttrGroupId"} {
			gid, _ := strconv.Atoi(r[key])
			if gid > 0 {
				list, exists := attrs[gid]
				if !exists {
					return MilitaryLoadoutBuild{}, fmt.Errorf("loadouts: missing military attr group %d", gid)
				}
				rowAttrs = append(rowAttrs, list...)
			}
		}
		rows = append(rows, rankRow{
			threshold: threshold,
			id:        id,
			name:      r["szRankName"],
			attrs:     rowAttrs,
		})
	}
	sort.SliceStable(rows, func(i, j int) bool {
		if rows[i].threshold != rows[j].threshold {
			return rows[i].threshold < rows[j].threshold
		}
		return rows[i].id < rows[j].id
	})
	if len(rows) == 0 || rows[0].threshold != 0 {
		return MilitaryLoadoutBuild{}, errors.New("loadouts: invalid military rank thresholds")
	}
	maxStars := rows[len(rows)-1].threshold
	decCtx := pycompat.NewDecimalContext()
	totals := make(map[attrSig]*apd.Decimal)
	var rankID int
	var rankName string
	for _, r := range rows {
		if r.threshold > maxStars {
			break
		}
		rankID = r.id
		rankName = r.name
		if r.threshold != 0 {
			for _, a := range r.attrs {
				sig := attrSig{attrType: a.AttrType, valueType: a.ValueType}
				v, err := pycompat.ParseDecimal(a.Value)
				if err != nil {
					return MilitaryLoadoutBuild{}, fmt.Errorf("loadouts: invalid military attr %q: %w", a.Value, err)
				}
				cur, exists := totals[sig]
				if !exists {
					totals[sig] = v
				} else {
					sum := new(apd.Decimal)
					if err := decCtx.Add(sum, cur, v); err != nil {
						return MilitaryLoadoutBuild{}, err
					}
					totals[sig] = sum
				}
			}
		}
	}
	keys := make([]attrSig, 0, len(totals))
	for k := range totals {
		keys = append(keys, k)
	}
	sort.SliceStable(keys, func(i, j int) bool {
		if keys[i].attrType != keys[j].attrType {
			return keys[i].attrType < keys[j].attrType
		}
		return keys[i].valueType < keys[j].valueType
	})
	outAttrs := make([]arena.CrystalAttr, 0, len(keys))
	for _, k := range keys {
		outAttrs = append(outAttrs, arena.CrystalAttr{
			AttrType:  k.attrType,
			ValueType: k.valueType,
			Value:     totals[k].Text('f'),
		})
	}
	return MilitaryLoadoutBuild{
		Stars: maxStars,
		Rank:  rankID,
		Name:  rankName,
		Attrs: outAttrs,
	}, nil
}

// Apply freezes optional gear onto bot and returns the resulting arena.LoadoutInfo and
// arena.GuildBuild (bot_loadouts.py::apply).
// A ranked bot's own Gold+ rating (elo >= 1300, section type >= 3) enables all three.
func Apply(
	cat *gamedata.Catalog,
	bot *BotLoadoutTarget,
	setup LoadoutSetup,
) (arena.LoadoutInfo, arena.GuildBuild, error) {
	lc, err := BuildLoadoutCatalog(cat)
	if err != nil {
		return arena.LoadoutInfo{}, arena.GuildBuild{}, err
	}
	return ApplyWithCatalog(lc, bot, setup)
}

// ApplyWithCatalog applies a prebuilt LoadoutCatalog onto bot and returns arena.LoadoutInfo and
// arena.GuildBuild.
func ApplyWithCatalog(
	lc *LoadoutCatalog,
	bot *BotLoadoutTarget,
	setup LoadoutSetup,
) (arena.LoadoutInfo, arena.GuildBuild, error) {
	if lc == nil {
		return arena.LoadoutInfo{}, arena.GuildBuild{}, errors.New("loadouts: nil LoadoutCatalog")
	}
	if bot == nil {
		return arena.LoadoutInfo{}, arena.GuildBuild{}, errors.New("loadouts: nil bot target")
	}
	// Clear prior BUILD_KEYS unconditionally.
	bot.BotLoadoutVersion = 0
	bot.BotLoadoutTank = 0
	bot.BotLoadoutRole = ""
	bot.BotRankFull = false
	bot.Military = MilitaryLoadoutBuild{}
	bot.MilitaryStar = 0
	bot.Guild = arena.GuildBuild{}
	bot.GuildOwned = nil
	bot.CrystalBoard = nil
	bot.Crystals = nil
	bot.CrystalRecommendation = nil

	info := arena.LoadoutInfo{
		NPCTemplate: bot.NPCTemplate,
		Human:       bot.Human,
		ObjectID:    bot.ObjectID,
	}

	elo := bot.Elo
	if elo == 0 {
		elo = 1000
	}
	// ranked_matches.py: type >= 3 starts at Gold I (1300).
	rankedFull := setup.Ranked && elo >= 1300
	guildOn := rankedFull || setup.BotGuild
	crystalsOn := rankedFull || setup.BotCrystals
	militaryOn := rankedFull || setup.BotMilitary
	if !guildOn && !crystalsOn && !militaryOn {
		return info, arena.GuildBuild{}, nil
	}

	build, ok := lc.Builds[bot.TankID]
	if !ok {
		return arena.LoadoutInfo{}, arena.GuildBuild{}, fmt.Errorf("loadouts: missing build for tank %d", bot.TankID)
	}
	bot.BotLoadoutVersion = 1
	bot.BotLoadoutTank = bot.TankID
	bot.BotLoadoutRole = build.Role
	info.BotLoadoutVersion = 1

	if rankedFull {
		bot.BotRankFull = true
	}
	if militaryOn {
		mil := lc.Military
		mil.Attrs = append([]arena.CrystalAttr(nil), lc.Military.Attrs...)
		bot.Military = mil
		bot.MilitaryStar = mil.Stars
		info.MilitaryStars = mil.Stars
		info.MilitaryBuildStars = mil.Stars
		info.MilitaryAttrs = append([]arena.CrystalAttr(nil), mil.Attrs...)
	}

	var guildOut arena.GuildBuild
	if guildOn {
		slots := make(map[string]arena.GuildSkillItem, len(build.Guild.Slots))
		for k, v := range build.Guild.Slots {
			slots[k] = v
		}
		guildOut = arena.GuildBuild{Slots: slots}
		bot.Guild = guildOut
		owned := make(map[string]int, len(lc.GuildOwned))
		for k, v := range lc.GuildOwned {
			owned[k] = v
		}
		bot.GuildOwned = owned
	}

	if crystalsOn {
		bot.CrystalBoard = append([]int(nil), build.Board...)
		bot.Crystals = append([]arena.CrystalAttr(nil), build.Crystals...)
		rec := build.Recommendation
		rec.SourceItems = append([]int(nil), build.Recommendation.SourceItems...)
		rec.LevelFiveItems = append([]int(nil), build.Recommendation.LevelFiveItems...)
		bot.CrystalRecommendation = &rec
		info.Crystals = append([]arena.CrystalAttr(nil), build.Crystals...)
	}

	return info, guildOut, nil
}
