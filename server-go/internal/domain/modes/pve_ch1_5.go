package modes

import (
	"container/heap"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"

	"github.com/cockroachdb/apd/v3"

	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/combatmath"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/gamedata"
	"github.com/bangbang/server-go/internal/pycompat"
)

// =============================================================================
// 1. PvE Balance (server/domain/modes/pve_balance.py)
// =============================================================================

var (
	pveLevelFields = []string{"iHp", "iBdAtk", "iEgAtk", "iBdArmor", "iEgArmor", "iBdCtsis", "iEgCtsis", "iK"}
	pveStatFields  = []struct {
		stat       string
		field      string
		coeff      string
		multiplier string
	}{
		{"iHp", "iHp", "fHpCoef", "hp_multiplier"},
		{"iAttack", "iBdAtk", "fBdAtkCoef", "attack_multiplier"},
		{"iEgAtk", "iEgAtk", "fEgAtkCoef", "attack_multiplier"},
		{"iArmor", "iBdArmor", "fBdArmorCoef", "armor_multiplier"},
		{"iEgArmor", "iEgArmor", "fEgArmorCoef", "armor_multiplier"},
		{"iCentesis", "iBdCtsis", "fBdCtsisCoef", "penetration_multiplier"},
		{"iEgCtsis", "iEgCtsis", "fEgCtsisCoef", "penetration_multiplier"},
	}
)

// PvEBalanceConfig mirrors server/data_configs/pve_balance_config.json.
type PvEBalanceConfig struct {
	Schema                int    `json:"schema"`
	Version               int    `json:"version"`
	NpcArmorCurve         string `json:"npc_armor_curve"`
	HPMultiplier          string `json:"hp_multiplier"`
	AttackMultiplier      string `json:"attack_multiplier"`
	ArmorMultiplier       string `json:"armor_multiplier"`
	PenetrationMultiplier string `json:"penetration_multiplier"`
	EnemyHPMultiplier     string `json:"enemy_hp_multiplier"`
	EnemyDamageMultiplier string `json:"enemy_damage_multiplier"`
	BombPuzzlesVersion    int    `json:"bomb_puzzles_version"`
}

// DefaultPvEBalanceConfig returns the frozen M28 v2 PvE balance configuration.
func DefaultPvEBalanceConfig() PvEBalanceConfig {
	return PvEBalanceConfig{
		Schema:                1,
		Version:               2,
		NpcArmorCurve:         "source_iK_target_only_v1",
		HPMultiplier:          "2",
		AttackMultiplier:      "1",
		ArmorMultiplier:       "1",
		PenetrationMultiplier: "1",
		EnemyHPMultiplier:     "1.5",
		EnemyDamageMultiplier: "1.2",
		BombPuzzlesVersion:    1,
	}
}

// PvEBalanceProfile holds the frozen map-quality rows and multipliers for a PvE run.
type PvEBalanceProfile struct {
	Version               int                  `json:"version"`
	MapID                 int                  `json:"map_id"`
	RequestedMapID        int                  `json:"requested_map_id"`
	LocalMechanicsVersion int                  `json:"local_mechanics_version"`
	PvETacticsVersion     int                  `json:"pve_tactics_version"`
	PvEBossTacticsVersion int                  `json:"pve_boss_tactics_version"`
	PvEMobTacticsVersion  int                  `json:"pve_mob_tactics_version"`
	Difficulty            int                  `json:"difficulty"`
	Quality               int                  `json:"quality"`
	RecommendedPower      int                  `json:"recommended_power"`
	MinimumPower          int                  `json:"minimum_power"`
	Levels                map[int]gamedata.Row `json:"levels"`
	NpcArmorCurve         string               `json:"npc_armor_curve"`
	HPMultiplier          string               `json:"hp_multiplier"`
	AttackMultiplier      string               `json:"attack_multiplier"`
	ArmorMultiplier       string               `json:"armor_multiplier"`
	PenetrationMultiplier string               `json:"penetration_multiplier"`
	EnemyHPMultiplier     string               `json:"enemy_hp_multiplier"`
	EnemyDamageMultiplier string               `json:"enemy_damage_multiplier"`
	BombPuzzlesVersion    int                  `json:"bomb_puzzles_version"`
}

func (p *PvEBalanceProfile) multiplier(key string) string {
	switch key {
	case "hp_multiplier":
		return p.HPMultiplier
	case "attack_multiplier":
		return p.AttackMultiplier
	case "armor_multiplier":
		return p.ArmorMultiplier
	case "penetration_multiplier":
		return p.PenetrationMultiplier
	case "enemy_hp_multiplier":
		return p.EnemyHPMultiplier
	case "enemy_damage_multiplier":
		return p.EnemyDamageMultiplier
	default:
		return "1"
	}
}

func pveMustDec(v string) *apd.Decimal {
	d, _ := pycompat.ParseDecimal(v)
	return d
}

func pveDecAdd(dc *pycompat.DecimalContext, a, b *apd.Decimal) *apd.Decimal {
	out := new(apd.Decimal)
	_ = dc.Add(out, a, b)
	return out
}

func pveDecSub(dc *pycompat.DecimalContext, a, b *apd.Decimal) *apd.Decimal {
	out := new(apd.Decimal)
	_ = dc.Sub(out, a, b)
	return out
}

func pveDecMul(dc *pycompat.DecimalContext, a, b *apd.Decimal) *apd.Decimal {
	out := new(apd.Decimal)
	_ = dc.Mul(out, a, b)
	return out
}

func pvePositiveDecimal(dc *pycompat.DecimalContext, val, label string) (string, error) {
	d, err := pycompat.ParseDecimal(val)
	if err != nil || d.Form != apd.Finite || d.Cmp(pycompat.DecimalFromInt(0)) <= 0 || d.Cmp(pycompat.DecimalFromInt(16)) > 0 {
		return "", fmt.Errorf("pve multiplier invalid: %s", label)
	}
	return d.String(), nil
}

// ValidatePvEBalanceConfig validates a PvEBalanceConfig matching pve_balance.py::_config.
func ValidatePvEBalanceConfig(dc *pycompat.DecimalContext, cfg PvEBalanceConfig) (PvEBalanceConfig, error) {
	if cfg.Schema != 1 || (cfg.Version != 1 && cfg.Version != 2) {
		return cfg, errors.New("unsupported PvE balance configuration")
	}
	if cfg.NpcArmorCurve != "source_iK_target_only_v1" {
		return cfg, errors.New("unsupported PvE armor curve")
	}
	var err error
	if cfg.HPMultiplier, err = pvePositiveDecimal(dc, cfg.HPMultiplier, "hp_multiplier"); err != nil {
		return cfg, err
	}
	if cfg.AttackMultiplier, err = pvePositiveDecimal(dc, cfg.AttackMultiplier, "attack_multiplier"); err != nil {
		return cfg, err
	}
	if cfg.ArmorMultiplier, err = pvePositiveDecimal(dc, cfg.ArmorMultiplier, "armor_multiplier"); err != nil {
		return cfg, err
	}
	if cfg.PenetrationMultiplier, err = pvePositiveDecimal(dc, cfg.PenetrationMultiplier, "penetration_multiplier"); err != nil {
		return cfg, err
	}
	if cfg.Version == 2 {
		if cfg.BombPuzzlesVersion != 1 {
			return cfg, errors.New("unsupported PvE bomb puzzle rule")
		}
		if cfg.EnemyHPMultiplier, err = pvePositiveDecimal(dc, cfg.EnemyHPMultiplier, "enemy_hp_multiplier"); err != nil {
			return cfg, err
		}
		if cfg.EnemyDamageMultiplier, err = pvePositiveDecimal(dc, cfg.EnemyDamageMultiplier, "enemy_damage_multiplier"); err != nil {
			return cfg, err
		}
	}
	return cfg, nil
}

// ProfileForRoom builds a frozen PvEBalanceProfile matching pve_balance.py::profile_for_room.
func ProfileForRoom(cat *gamedata.Catalog, mapID, difficulty, requestedMapID int, cfg *PvEBalanceConfig) (*PvEBalanceProfile, error) {
	if _, ok := pveMapIndex[mapID]; !ok {
		return nil, fmt.Errorf("pve balance requires a supported solo room: %d", mapID)
	}
	if difficulty != 0 && difficulty != 1 {
		return nil, errors.New("invalid PvE difficulty")
	}
	if requestedMapID == 0 {
		if difficulty != 0 {
			requestedMapID = NormalToHardMap[mapID]
		} else {
			requestedMapID = mapID
		}
	}
	canonical, reqDiff, err := ResolvePvERequest(requestedMapID)
	if err != nil || canonical != mapID || reqDiff != difficulty {
		return nil, errors.New("pve map and difficulty disagree")
	}
	if cat == nil {
		return nil, errors.New("pve balance requires non-nil catalog")
	}
	dc := pycompat.NewDecimalContext()
	useCfg := DefaultPvEBalanceConfig()
	if cfg != nil {
		useCfg = *cfg
	}
	useCfg, err = ValidatePvEBalanceConfig(dc, useCfg)
	if err != nil {
		return nil, err
	}
	mapRow, err := cat.TableRowRef("MapTemplate_table.xml", map[string]string{"nMapId": strconv.Itoa(requestedMapID)})
	if err != nil {
		return nil, fmt.Errorf("missing MapTemplate row for %d: %w", requestedMapID, err)
	}
	quality, _ := strconv.Atoi(mapRow["nQuality"])
	if quality < 0 || quality > 100 {
		return nil, errors.New("pve map quality is outside the source table")
	}
	recPower := 489
	if v, e := strconv.Atoi(mapRow["nBoosterAttack"]); e == nil && v > 0 {
		recPower = v
	}
	minPower := 489
	if v, e := strconv.Atoi(mapRow["nBoosterAttackMin"]); e == nil && v > 0 {
		minPower = v
	}
	levels := make(map[int]gamedata.Row, 5)
	zero := pycompat.DecimalFromInt(0)
	for role := 1; role <= 5; role++ {
		key := role*100000 + quality
		src, err := cat.TableRowRef("AINpcLevelTemplate_table.xml", map[string]string{"nLevelId": strconv.Itoa(key)})
		if err != nil {
			return nil, fmt.Errorf("missing AINpcLevelTemplate row %d: %w", key, err)
		}
		row := make(gamedata.Row, len(pveLevelFields)+1)
		for _, f := range pveLevelFields {
			val, err := pycompat.ParseDecimal(src[f])
			if err != nil || val.Form != apd.Finite || val.Cmp(zero) < 0 || (f == "iK" && val.Cmp(zero) == 0) {
				return nil, fmt.Errorf("invalid PvE source stat %s=%q", f, src[f])
			}
			row[f] = val.String()
		}
		row["nLevelId"] = strconv.Itoa(key)
		levels[role] = row
	}
	return &PvEBalanceProfile{
		Version:               1,
		MapID:                 mapID,
		RequestedMapID:        requestedMapID,
		LocalMechanicsVersion: 1,
		PvETacticsVersion:     1,
		PvEBossTacticsVersion: 1,
		PvEMobTacticsVersion:  1,
		Difficulty:            difficulty,
		Quality:               quality,
		RecommendedPower:      recPower,
		MinimumPower:          minPower,
		Levels:                levels,
		NpcArmorCurve:         useCfg.NpcArmorCurve,
		HPMultiplier:          useCfg.HPMultiplier,
		AttackMultiplier:      useCfg.AttackMultiplier,
		ArmorMultiplier:       useCfg.ArmorMultiplier,
		PenetrationMultiplier: useCfg.PenetrationMultiplier,
		EnemyHPMultiplier:     useCfg.EnemyHPMultiplier,
		EnemyDamageMultiplier: useCfg.EnemyDamageMultiplier,
		BombPuzzlesVersion:    useCfg.BombPuzzlesVersion,
	}, nil
}

// PvENpcLevel returns a fresh level row for templateID from profile (or legacy role table if profile is nil).
func PvENpcLevel(cat *gamedata.Catalog, profile *PvEBalanceProfile, templateID int) (gamedata.Row, error) {
	if cat == nil {
		return nil, errors.New("nil catalog")
	}
	row, err := cat.TableRowRef("AINpcTemplate_table.xml", map[string]string{"nTemplateId": strconv.Itoa(templateID)})
	if err != nil {
		return nil, err
	}
	role, err := strconv.Atoi(row["nLevelId"])
	if err != nil {
		return nil, err
	}
	if profile == nil {
		lvl, err := cat.TableRowRef("AINpcLevelTemplate_table.xml", map[string]string{"nLevelId": strconv.Itoa(role)})
		if err != nil {
			return nil, err
		}
		return lvl.Clone(), nil
	}
	lvl, ok := profile.Levels[role]
	if !ok {
		return nil, fmt.Errorf("unsupported PvE NPC stat role: %d", role)
	}
	return lvl.Clone(), nil
}

// PvEEnemyMultiplier returns the M28 enemy_hp_multiplier or enemy_damage_multiplier for hostile finite-HP NPCs.
func PvEEnemyMultiplier(cat *gamedata.Catalog, profile *PvEBalanceProfile, templateID int, key string, camp int) *apd.Decimal {
	one := pycompat.DecimalFromInt(1)
	if key != "enemy_hp_multiplier" && key != "enemy_damage_multiplier" {
		return one
	}
	if profile == nil || camp == 1 || cat == nil {
		return one
	}
	rawMult := profile.multiplier(key)
	if rawMult == "" {
		return one
	}
	row, err := cat.TableRowRef("AINpcTemplate_table.xml", map[string]string{"nTemplateId": strconv.Itoa(templateID)})
	if err != nil {
		return one
	}
	arms, err := cat.TableRowRef("AINpcArmsTemplate_table.xml", map[string]string{"nTemplateId": row["nArmsId"]})
	if err != nil {
		return one
	}
	coefStr := arms["fHpCoef"]
	if coefStr == "" {
		coefStr = "1"
	}
	coef, err := pycompat.ParseDecimal(coefStr)
	if err != nil || coef.Cmp(pycompat.DecimalFromInt(0)) <= 0 {
		return one
	}
	val, err := pycompat.ParseDecimal(rawMult)
	if err != nil || val.Cmp(pycompat.DecimalFromInt(0)) <= 0 {
		return one
	}
	return val
}

// PvENpcStats computes map-quality stats matching pve_balance.py::npc_stats.
func PvENpcStats(dc *pycompat.DecimalContext, cat *gamedata.Catalog, profile *PvEBalanceProfile, templateID int, camp int) (gamedata.Row, error) {
	if cat == nil {
		return nil, errors.New("nil catalog")
	}
	if dc == nil {
		dc = pycompat.NewDecimalContext()
	}
	row, err := cat.TableRowRef("AINpcTemplate_table.xml", map[string]string{"nTemplateId": strconv.Itoa(templateID)})
	if err != nil {
		return nil, err
	}
	arms, err := cat.TableRowRef("AINpcArmsTemplate_table.xml", map[string]string{"nTemplateId": row["nArmsId"]})
	if err != nil {
		return nil, err
	}
	level, err := PvENpcLevel(cat, profile, templateID)
	if err != nil {
		return nil, err
	}
	zero := pycompat.DecimalFromInt(0)
	result := make(gamedata.Row, len(pveStatFields))
	for _, sf := range pveStatFields {
		baseVal, err := pycompat.ParseDecimal(level[sf.field])
		if err != nil {
			return nil, err
		}
		coefStr := arms[sf.coeff]
		if coefStr == "" {
			coefStr = "1"
		}
		coefVal, err := pycompat.ParseDecimal(coefStr)
		if err != nil {
			return nil, err
		}
		val := pveDecMul(dc, baseVal, coefVal)
		if profile != nil && (sf.stat != "iHp" || val.Cmp(zero) > 0) {
			mStr := profile.multiplier(sf.multiplier)
			if mStr == "" {
				mStr = "1"
			}
			mVal, err := pycompat.ParseDecimal(mStr)
			if err != nil {
				return nil, err
			}
			val = pveDecMul(dc, val, mVal)
		}
		if sf.stat == "iHp" && val.Cmp(zero) > 0 {
			em := PvEEnemyMultiplier(cat, profile, templateID, "enemy_hp_multiplier", camp)
			val = pveDecMul(dc, val, em)
		}
		if val.Form != apd.Finite || (sf.stat != "iHp" && val.Cmp(zero) < 0) {
			return nil, fmt.Errorf("invalid PvE NPC stat: %s", sf.stat)
		}
		result[sf.stat] = val.String()
	}
	return result, nil
}

// PvEHPFor computes expected NPC HP matching pve_balance.py::hp_for.
func PvEHPFor(dc *pycompat.DecimalContext, cat *gamedata.Catalog, profile *PvEBalanceProfile, templateID int, camp int) (*apd.Decimal, error) {
	stats, err := PvENpcStats(dc, cat, profile, templateID, camp)
	if err != nil {
		return pycompat.DecimalFromInt(0), err
	}
	hp, err := pycompat.ParseDecimal(stats["iHp"])
	if err != nil {
		return pycompat.DecimalFromInt(0), err
	}
	if profile != nil && hp.Cmp(pycompat.DecimalFromInt(0)) < 0 {
		return pycompat.DecimalFromInt(0), nil
	}
	return hp, nil
}

// PvEArmorConstant returns the target armor constant iK for an NPC (or 300 if profile is nil).
func PvEArmorConstant(cat *gamedata.Catalog, profile *PvEBalanceProfile, templateID int) (*apd.Decimal, error) {
	if profile == nil {
		return pycompat.DecimalFromInt(300), nil
	}
	level, err := PvENpcLevel(cat, profile, templateID)
	if err != nil {
		return pycompat.DecimalFromInt(300), err
	}
	val, err := pycompat.ParseDecimal(level["iK"])
	if err != nil || val.Form != apd.Finite || val.Cmp(pycompat.DecimalFromInt(0)) <= 0 {
		return pycompat.DecimalFromInt(300), errors.New("invalid PvE NPC armor constant")
	}
	return val, nil
}

// ApplyPvEBalance applies frozen map-quality stats to an existing TankActor.
func ApplyPvEBalance(dc *pycompat.DecimalContext, cat *gamedata.Catalog, profile *PvEBalanceProfile, actor *arena.TankActor, templateID int, camp int) error {
	if actor == nil {
		return errors.New("nil actor")
	}
	stats, err := PvENpcStats(dc, cat, profile, templateID, camp)
	if err != nil {
		return err
	}
	if actor.Stats == nil {
		actor.Stats = make(gamedata.Row)
	}
	for k, v := range stats {
		actor.Stats[k] = v
	}
	if hp, err := pycompat.ParseDecimal(stats["iHp"]); err == nil {
		actor.HP = new(apd.Decimal).Set(hp)
		actor.MaxHP = new(apd.Decimal).Set(hp)
	}
	return nil
}

// =============================================================================
// 2. PvE Map JSON Schema & Loader
// =============================================================================

// PvEScript represents one 4-element script entry `[kind, arg, _, _]` in PvE waves/zones/NPCs.
type PvEScript struct {
	Kind int
	Arg  int
}

func (s *PvEScript) UnmarshalJSON(data []byte) error {
	var raw []json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	if len(raw) >= 1 {
		_ = json.Unmarshal(raw[0], &s.Kind)
	}
	if len(raw) >= 2 {
		_ = json.Unmarshal(raw[1], &s.Arg)
	}
	return nil
}

// PvESpawnRecord represents one entry in `pve_spawns`.
type PvESpawnRecord struct {
	Index     int    `json:"index"`
	Map       int    `json:"map"`
	Point     int    `json:"point"`
	Position  [2]int `json:"position"`
	Camp      int    `json:"camp"`
	Wave      int    `json:"wave"`
	Delay     int    `json:"delay"`
	Interval  int    `json:"interval"`
	Repeat    int    `json:"repeat" arena:"non_deadline"`
	Logic     int    `json:"logic"`
	Templates []int  `json:"templates"`
}

// PvEWaveRecord represents one entry in `pve_waves`.
type PvEWaveRecord struct {
	Fields  int         `json:"fields"`
	Scripts []PvEScript `json:"scripts"`
}

// PvEZoneRecord represents one entry in `pve_zones`.
type PvEZoneRecord struct {
	Fields  [5]int      `json:"fields"`
	Scripts []PvEScript `json:"scripts"`
}

// PvELogicNode represents one node in a `pve_logics` graph.
type PvELogicNode struct {
	ID   int   `json:"id"`
	Next []int `json:"next"`
}

// PvELogicGroup represents one patrol graph in `pve_logics`.
type PvELogicGroup struct {
	ID     int            `json:"id"`
	Points []PvELogicNode `json:"points"`
}

// PvEPathEdge represents one waypoint edge in `pve_paths`.
type PvEPathEdge struct {
	Ends   [2]int   `json:"ends"`
	Points [][2]int `json:"points"`
}

// PvEPropRecord represents one entry `[ident, template, camp, x, y]` in `pve_props`.
type PvEPropRecord struct {
	Ident    int
	Template int
	Camp     int
	X        int
	Y        int
}

func (p *PvEPropRecord) UnmarshalJSON(data []byte) error {
	var arr [5]int
	if err := json.Unmarshal(data, &arr); err != nil {
		return err
	}
	p.Ident = arr[0]
	p.Template = arr[1]
	p.Camp = arr[2]
	p.X = arr[3]
	p.Y = arr[4]
	return nil
}

// PvEMapNPC represents one NPC/object definition in the map JSON `npcs` list.
type PvEMapNPC struct {
	Instance   int         `json:"instance"`
	Template   int         `json:"template"`
	X          float64     `json:"x"`
	Y          float64     `json:"y"`
	Camp       int         `json:"camp"`
	HP         int         `json:"hp"`
	PvEGate    bool        `json:"pve_gate"`
	PvEScripts []PvEScript `json:"pve_scripts"`
}

// PvEMapData holds parsed PvE-specific metadata from battle_map_<id>.json.
type PvEMapData struct {
	Source struct {
		Path   string `json:"path"`
		SHA256 string `json:"sha256"`
	} `json:"source"`
	PvESpawns   []PvESpawnRecord `json:"pve_spawns"`
	PvEWaves    []PvEWaveRecord  `json:"pve_waves"`
	PvEZones    []PvEZoneRecord  `json:"pve_zones"`
	PvELogics   []PvELogicGroup  `json:"pve_logics"`
	PvEPaths    []PvEPathEdge    `json:"pve_paths"`
	PvEProps    []PvEPropRecord  `json:"pve_props"`
	PvERespawns [][]int          `json:"pve_respawns"`
	NPCs        []PvEMapNPC      `json:"npcs"`
}

// LoadPvEMapData loads and parses PvEMapData for mapID from Catalog.
func LoadPvEMapData(cat *gamedata.Catalog, mapID int) *PvEMapData {
	if cat == nil {
		return &PvEMapData{}
	}
	raw, ok := cat.BattleMapByID(mapID)
	if !ok || len(raw) == 0 {
		return &PvEMapData{}
	}
	var md PvEMapData
	if err := json.Unmarshal(raw, &md); err != nil {
		return &PvEMapData{}
	}
	return &md
}

// =============================================================================
// 3. PvE Bomb Puzzles (server/domain/modes/pve_bomb_puzzles.py)
// =============================================================================

// PvEBombGroup defines one bomb prop and the brick instances it destroys.
type PvEBombGroup struct {
	PropInstance int
	Pos          geometry.IntPoint
	Bricks       []int
}

type pveBombMapRule struct {
	SHA256 string
	Groups []PvEBombGroup
}

var pveBombPuzzles = map[int]pveBombMapRule{
	211: {
		SHA256: "29cd00d2e500300c858b3814206a34f514a835d6dc536f9df284c6cc782ce772",
		Groups: []PvEBombGroup{
			{PropInstance: 4, Pos: geometry.IntPoint{X: 708, Y: 1356}, Bricks: []int{349, 350, 352, 353}},
		},
	},
	212: {
		SHA256: "3a931857336ecae7e0486df5133f8ef1cca7382f5366b377eba3b9ebe4d2ac15",
		Groups: []PvEBombGroup{
			{PropInstance: 3, Pos: geometry.IntPoint{X: 1020, Y: 1044}, Bricks: []int{308, 309, 310, 311}},
			{PropInstance: 4, Pos: geometry.IntPoint{X: 852, Y: 2268}, Bricks: []int{324, 325, 326, 327}},
		},
	},
	301: {
		SHA256: "fe9e1edd4c48b17716aae710ea3d7bfa93fa239cdb2c25f6155f27c663af822c",
		Groups: []PvEBombGroup{
			{PropInstance: 1, Pos: geometry.IntPoint{X: 564, Y: 660}, Bricks: []int{158, 159, 160, 161, 162, 163}},
			{PropInstance: 2, Pos: geometry.IntPoint{X: 372, Y: 2076}, Bricks: []int{110, 111, 112, 113, 166, 167}},
		},
	},
	302: {
		SHA256: "af152ddc6f77e8837012cb4a0f90acdc968c2c6508b65e0cebd7ce65f40ffada",
		Groups: []PvEBombGroup{
			{PropInstance: 1, Pos: geometry.IntPoint{X: 972, Y: 3516}, Bricks: []int{20, 21}},
			{PropInstance: 18, Pos: geometry.IntPoint{X: 804, Y: 1980}, Bricks: []int{117, 118, 119, 120, 121, 122, 131, 132}},
			{PropInstance: 19, Pos: geometry.IntPoint{X: 804, Y: 1692}, Bricks: []int{144, 145, 146, 147, 148, 149, 150, 151, 152, 153, 154, 155, 156, 157, 158, 159, 160, 161, 162}},
			{PropInstance: 20, Pos: geometry.IntPoint{X: 804, Y: 1332}, Bricks: []int{177, 178, 179, 180, 181, 182, 183, 184, 185, 186, 187, 188, 189, 198, 199, 209}},
			{PropInstance: 64, Pos: geometry.IntPoint{X: 852, Y: 684}, Bricks: []int{351, 352, 353, 354}},
		},
	},
	303: {
		SHA256: "bc329b9cdc7bb155f389146b9cb38e05f1f605b7553395b0e46dba41acb16093",
		Groups: []PvEBombGroup{
			{PropInstance: 5, Pos: geometry.IntPoint{X: 420, Y: 1764}, Bricks: []int{87, 88, 89, 90}},
		},
	},
	304: {
		SHA256: "1256fb0a52ae33575ce669891090e257de620f7037cc6ce2799363e8e1b3370c",
		Groups: []PvEBombGroup{
			{PropInstance: 23, Pos: geometry.IntPoint{X: 468, Y: 2076}, Bricks: []int{139, 140, 141, 142, 143}},
			{PropInstance: 24, Pos: geometry.IntPoint{X: 828, Y: 1260}, Bricks: []int{150, 151}},
		},
	},
	305: {
		SHA256: "8a0556a7ecb109fa0ffce2ad2739c0532aba30a9616778659907e4efbac16041",
		Groups: []PvEBombGroup{
			{PropInstance: 15, Pos: geometry.IntPoint{X: 852, Y: 1740}, Bricks: []int{14, 15, 16, 17}},
		},
	},
	306: {
		SHA256: "20dbdaf01048ed8b13c3f38fa11e766ec52674038d67492a59f2320a447f57e4",
		Groups: []PvEBombGroup{
			{PropInstance: 21, Pos: geometry.IntPoint{X: 852, Y: 3132}, Bricks: []int{109, 110, 113, 114}},
			{PropInstance: 22, Pos: geometry.IntPoint{X: 516, Y: 2196}, Bricks: []int{46, 47}},
		},
	},
	703: {
		SHA256: "56cd5383937d4006ce2babcaf5ee64266932d43465a433ccf8a0b0f421744366",
		Groups: []PvEBombGroup{
			{PropInstance: 1, Pos: geometry.IntPoint{X: 1788, Y: 1932}, Bricks: []int{100, 101, 102, 103, 104, 105}},
			{PropInstance: 2, Pos: geometry.IntPoint{X: 1788, Y: 2364}, Bricks: []int{93, 94, 95, 96, 97, 98}},
		},
	},
}

// PvEBombPuzzleGroups returns the verified bomb barrier groups for the current map/profile.
func PvEBombPuzzleGroups(a *arena.Arena, md *PvEMapData, profile *PvEBalanceProfile) []PvEBombGroup {
	if a == nil || md == nil || profile == nil || profile.BombPuzzlesVersion != 1 {
		return nil
	}
	rule, ok := pveBombPuzzles[a.MapID]
	if !ok || md.Source.SHA256 != rule.SHA256 {
		return nil
	}
	propSet := make(map[PvEPropRecord]bool, len(md.PvEProps))
	for _, p := range md.PvEProps {
		propSet[p] = true
	}
	var out []PvEBombGroup
	for _, g := range rule.Groups {
		key := PvEPropRecord{Ident: g.PropInstance, Template: 800, Camp: 0, X: g.Pos.X, Y: g.Pos.Y}
		if propSet[key] {
			out = append(out, g)
		}
	}
	return out
}

// PvEBombPuzzleProtected reports whether def is a bomb-only indestructible brick wall.
func PvEBombPuzzleProtected(a *arena.Arena, md *PvEMapData, profile *PvEBalanceProfile, def geometry.MapNPC) bool {
	if def.Template != 2002 || def.Camp != 2 || def.HP <= 0 {
		return false
	}
	for _, npc := range md.NPCs {
		if npc.Instance == def.Instance && npc.PvEGate {
			return false
		}
	}
	for _, g := range PvEBombPuzzleGroups(a, md, profile) {
		for _, inst := range g.Bricks {
			if inst == def.Instance {
				return true
			}
		}
	}
	return false
}

// PvEBombActivationRadius returns 144 for Map 302 prop 20 at (804, 1332), else 72.
func PvEBombActivationRadius(a *arena.Arena, md *PvEMapData, profile *PvEBalanceProfile, hazard *PvEHazardRecord) float64 {
	if a != nil && a.MapID == 302 && hazard != nil && hazard.Template == 800 && hazard.Source == 20 &&
		hazard.Position == (geometry.IntPoint{X: 804, Y: 1332}) {
		for _, g := range PvEBombPuzzleGroups(a, md, profile) {
			if g.PropInstance == 20 && g.Pos == (geometry.IntPoint{X: 804, Y: 1332}) {
				return 144
			}
		}
	}
	return 72
}

// =============================================================================
// 4. PvE Hazards (server/domain/modes/pve_hazards.py)
// =============================================================================

// PvEHazardRecord tracks a mine (700), airstrike (600), or timed bomb (800).
type PvEHazardRecord struct {
	Source   int
	Template int
	Camp     int
	Position geometry.IntPoint
	Active   bool
	Done     bool
	VisualID uint32
	End      arena.Deadline
}

func pveInitHazards(a *arena.Arena, md *PvEMapData, airstrikes bool) []*PvEHazardRecord {
	if a == nil || md == nil {
		return nil
	}
	var out []*PvEHazardRecord
	for _, p := range md.PvEProps {
		if p.Template != 700 && p.Template != 800 && !(airstrikes && p.Template == 600) {
			continue
		}
		rec := &PvEHazardRecord{
			Source:   p.Ident,
			Template: p.Template,
			Camp:     p.Camp,
			Position: geometry.IntPoint{X: p.X, Y: p.Y},
		}
		a.RegisterDeadline(&rec.End)
		if p.Template == 800 {
			rec.VisualID = a.AddObject(p.Template, 0, 0, rec.Position)
		}
		out = append(out, rec)
	}
	return out
}

func pveHazardContacts(a *arena.Arena, rec *PvEHazardRecord, radius float64, nowMS int64) []*arena.TankActor {
	if a == nil || rec == nil {
		return nil
	}
	pos := geometry.Point{X: float64(rec.Position.X), Y: float64(rec.Position.Y)}
	water := a.WaterWallRects(nowMS)
	var out []*arena.TankActor
	for _, actor := range a.ActorsInOrder() {
		if !actor.Alive || pveIsHostage(actor) {
			continue
		}
		if (rec.Template == 600 || rec.Template == 700) && (actor.Camp == rec.Camp || actor.IsMapObject) {
			continue
		}
		dest := actor.PositionAt(nowMS)
		if math.Hypot(pos.X-dest.X, pos.Y-dest.Y) > radius {
			continue
		}
		if !actor.IsAreaTargetable(a, nowMS) {
			continue
		}
		var excl []geometry.Rect
		if mr, ok := pveActorMapRect(actor); ok {
			excl = []geometry.Rect{mr}
		}
		if a.Map != nil {
			if _, hit := a.Map.WallContact(pos, dest, 0, excl, false); hit {
				continue
			}
		}
		if _, hit := geometry.RectContact(pos, dest, water, 0); hit {
			continue
		}
		out = append(out, actor)
	}
	return out
}

func pveEnvironmentHit(a *arena.Arena, target *arena.TankActor, raw *apd.Decimal, nowMS int64) {
	if a == nil || target == nil || !target.Alive {
		return
	}
	_, _ = target.Damage(a, target, raw, arena.DamageOptions{
		School:        combatmath.SchoolTrue,
		IgnoreArmor:   true,
		AllowFriendly: true,
		Tag:           "environment",
	}, nowMS)
}

// =============================================================================
// 5. PvE Support & Flame (server/domain/modes/pve_support.py)
// =============================================================================

func pveIsSupportSkill(skill int) bool {
	return skill == 1000057 || skill == 1000060 || skill == 1000061
}

func pveSupportAllies(a *arena.Arena, actor *arena.TankActor, radius float64, nowMS int64, healing bool) []*arena.TankActor {
	if a == nil || actor == nil {
		return nil
	}
	pos := actor.PositionAt(nowMS)
	water := a.WaterWallRects(nowMS)
	var out []*arena.TankActor
	for _, target := range a.ActorsInOrder() {
		beh, ok := target.Behavior.(*FullPvENpcBehavior)
		if !ok || target.Camp != actor.Camp || !target.Alive || target.InStasis(nowMS) || beh.PvEHostage || beh.PvETrap {
			continue
		}
		if healing && beh.PvEStationary {
			continue
		}
		if healing && (target == actor || target.HP.Cmp(target.MaxHP) >= 0) {
			continue
		}
		dest := target.PositionAt(nowMS)
		if math.Hypot(pos.X-dest.X, pos.Y-dest.Y) > radius {
			continue
		}
		if a.Map != nil {
			if _, hit := a.Map.WallContact(pos, dest, 0, nil, false); hit {
				continue
			}
		}
		if _, hit := geometry.RectContact(pos, dest, water, 0); hit {
			continue
		}
		out = append(out, target)
	}
	return out
}

func pveSupportPulse(a *arena.Arena, actor *arena.TankActor, beh *FullPvENpcBehavior, nowMS int64) {
	skill := beh.ShotSkill
	radius := 200.0
	if skill == 1000057 {
		radius = 216.0
	}
	for _, target := range pveSupportAllies(a, actor, radius, nowMS, skill == 1000057) {
		switch skill {
		case 1000057:
			fivePct := pveDecMul(a.DecCtx, target.MaxHP, pveMustDec("0.05"))
			healAmt := pveDecAdd(a.DecCtx, pycompat.DecimalFromInt(300), fivePct)
			_, _ = target.RestoreHP(a, healAmt, actor, nowMS)
		case 1000061:
			_, _ = target.ApplyBuff(a, arena.BuffSpec{TemplateID: 252, SourceID: actor.ID}, nowMS)
		default:
			_, _ = target.ApplyBuff(a, arena.BuffSpec{TemplateID: 251, SourceID: actor.ID}, nowMS)
			_, _ = target.ApplyBuff(a, arena.BuffSpec{TemplateID: 247, SourceID: actor.ID}, nowMS)
		}
	}
}

func pveCastSupport(a *arena.Arena, actor *arena.TankActor, beh *FullPvENpcBehavior, nowMS int64) bool {
	if actor.Blocked(a, "attack", nowMS) || actor.SkillSealed(a, 0, nowMS) || nowMS < actor.CooldownEnd(0) {
		return false
	}
	if beh.ShotSkill == 1000057 && len(pveSupportAllies(a, actor, 216, nowMS, true)) == 0 {
		return false
	}
	cd := int64(max(0, beh.PvECount-1))*beh.PvEBreakMS + actor.FireIntervalMS(a, nowMS)
	actor.SetCooldown(0, beh.ShotSkill, nowMS+cd)
	if beh.ShotSkill == 1000060 {
		gen := actor.Generation
		for idx := 1; idx < 5; idx++ {
			a.Queue(nowMS+int64(idx)*1000, func(ar *arena.Arena, ts int64) {
				if actor.Alive && actor.Generation == gen && !actor.Blocked(ar, "attack", ts) && !actor.SkillSealed(ar, 0, ts) {
					pveSupportPulse(ar, actor, beh, ts)
				}
			})
		}
	}
	pveSupportPulse(a, actor, beh, nowMS)
	return true
}

func pveExplode(a *arena.Arena, actor *arena.TankActor, beh *FullPvENpcBehavior, nowMS int64) {
	if beh.PvEExploded {
		return
	}
	beh.PvEExploded = true
	oil := beh.ShotSkill == 1000062
	atk := actor.CombatStat(a, "iAttack", nowMS)
	var raw *apd.Decimal
	var radius float64
	school := combatmath.SchoolPhysical
	if oil {
		raw = pveDecAdd(a.DecCtx, pycompat.DecimalFromInt(100), atk)
		radius = 144
		school = combatmath.SchoolTrue
	} else {
		raw = pveDecMul(a.DecCtx, atk, pycompat.DecimalFromInt(10))
		radius = 216
	}
	pos := actor.PositionAt(nowMS)
	for _, target := range pveTargets(a, actor, pos, radius, nowMS, nil) {
		_, _ = actor.Damage(a, target, raw, arena.DamageOptions{
			School:        school,
			Basic:         true,
			ArmorConstant: pveTargetArmorConstant(target),
		}, nowMS)
	}
	if actor.Alive {
		actor.CommitHP(a, pycompat.DecimalFromInt(0), actor, false, nowMS)
	}
}

func pveSignal(a *arena.Arena, actor *arena.TankActor, dest geometry.IntPoint, nowMS int64) {
	ident := a.AddObject(253, 0, 0, dest)
	gen := actor.Generation
	pos := geometry.Point{X: float64(dest.X), Y: float64(dest.Y)}
	a.Queue(nowMS+2000, func(ar *arena.Arena, ts int64) {
		ar.RemoveObject(ident, false)
		if ar.Finished() {
			return
		}
		for _, target := range pveTargets(ar, actor, pos, 216, ts, nil) {
			_, _ = actor.Damage(ar, target, pycompat.DecimalFromInt(220), arena.DamageOptions{
				School:           combatmath.SchoolPhysical,
				Basic:            true,
				SourceGeneration: gen,
				HasSourceGen:     true,
				ArmorConstant:    pveTargetArmorConstant(target),
			}, ts)
		}
	})
}

func pveScheduleFlameTick(a *arena.Arena, actor, target *arena.TankActor, version, gen, remaining int, dueMS int64) {
	a.Queue(dueMS, func(ar *arena.Arena, ts int64) {
		if !target.Alive || target.BuffVersion(224) != version || target.BuffSource(224) != actor.ID {
			return
		}
		if !target.HasBuff(224, ts) && remaining != 1 {
			return
		}
		_, _ = actor.Damage(ar, target, pycompat.DecimalFromInt(10), arena.DamageOptions{
			School:           combatmath.SchoolTrue,
			Periodic:         true,
			SourceGeneration: gen,
			HasSourceGen:     true,
			ArmorConstant:    pveTargetArmorConstant(target),
		}, ts)
		if remaining > 1 && !ar.Finished() {
			pveScheduleFlameTick(ar, actor, target, version, gen, remaining-1, ts+1000)
		}
	})
}

// =============================================================================
// 6. PvE Shots (server/domain/modes/pve_shots.py)
// =============================================================================

func pveTargets(a *arena.Arena, actor *arena.TankActor, pos geometry.Point, radius float64, nowMS int64, exclude map[int]bool) []*arena.TankActor {
	if a == nil || actor == nil {
		return nil
	}
	water := a.WaterWallRects(nowMS)
	var out []*arena.TankActor
	for _, target := range a.ActorsInOrder() {
		if (exclude != nil && exclude[target.ID]) || target.Camp == actor.Camp || !target.Alive ||
			!target.IsAreaTargetable(a, nowMS) || pveIsHostage(target) {
			continue
		}
		dest := target.PositionAt(nowMS)
		if math.Hypot(pos.X-dest.X, pos.Y-dest.Y) > radius {
			continue
		}
		var excl []geometry.Rect
		if mr, ok := pveActorMapRect(target); ok {
			excl = []geometry.Rect{mr}
		}
		if a.Map != nil {
			if _, hit := a.Map.WallContact(pos, dest, 0, excl, false); hit {
				continue
			}
		}
		if _, hit := geometry.RectContact(pos, dest, water, 0); hit {
			continue
		}
		out = append(out, target)
	}
	return out
}

func pvePointAt(a, b geometry.Point, frac float64) geometry.Point {
	return geometry.Point{X: a.X + (b.X-a.X)*frac, Y: a.Y + (b.Y-a.Y)*frac}
}

func pveInStrip(pt, start, end geometry.Point, length, halfWidth float64) bool {
	if length <= 0 {
		return math.Hypot(pt.X-start.X, pt.Y-start.Y) <= halfWidth
	}
	dx := (end.X - start.X) / length
	dy := (end.Y - start.Y) / length
	vx := pt.X - start.X
	vy := pt.Y - start.Y
	along := vx*dx + vy*dy
	perp := math.Abs(vx*dy - vy*dx)
	return along >= 0 && along <= length && perp <= halfWidth
}

func pveFixedLaserOrigin(a *arena.Arena, actor *arena.TankActor, beh *FullPvENpcBehavior, start, end geometry.Point, nowMS int64) geometry.Point {
	if a.MapID != 703 || beh.ShotSkill != 1000056 || beh.TemplateID != 2612 || beh.Point != 145 ||
		!beh.PvETrap || !beh.PvEStationary ||
		(geometry.IntPoint{X: int(pycompat.Round(start.X)), Y: int(pycompat.Round(start.Y))} != geometry.IntPoint{X: 612, Y: 2820}) ||
		actor.Spawn != (geometry.IntPoint{X: 612, Y: 2820}) ||
		end.X <= start.X || int(pycompat.Round(end.Y)) != int(pycompat.Round(start.Y)) {
		return start
	}
	housing := geometry.Rect{Left: 552, Top: 2784, Right: 672, Bottom: 2856}
	muzzle := geometry.Point{X: 673, Y: 2820}
	if a.Map == nil {
		return start
	}
	count := 0
	for _, w := range a.Map.Walls {
		if w == housing {
			count++
		}
	}
	if count != 1 || !a.Map.Inside(muzzle) {
		return start
	}
	if _, hit := a.Map.WallContact(start, muzzle, 0, []geometry.Rect{housing}, false); hit {
		return start
	}
	if _, hit := geometry.RectContact(start, muzzle, a.WaterWallRects(nowMS), 0); hit {
		return start
	}
	return muzzle
}

type pveLobContext struct {
	EnergyAP *apd.Decimal
}

func pveShot(a *arena.Arena, actor *arena.TankActor, beh *FullPvENpcBehavior, dest geometry.IntPoint, nowMS int64, target *arena.TankActor) bool {
	start := actor.PositionAt(nowMS)
	destPt := geometry.Point{X: float64(dest.X), Y: float64(dest.Y)}
	skill := beh.ShotSkill
	if start == destPt && skill != 1000034 {
		return false
	}
	if skill == 1000055 || skill == 1000134 {
		return pveTransportShot(a, actor, beh, dest, nowMS)
	}
	if skill == 1000040 {
		a.EmitPacket(arena.Packet{
			MsgID: 1559,
			Payload: arena.EncodeSkillEvent(uint32(actor.ID), 0, uint32(skill),
				int16(pycompat.Round(start.X)), int16(pycompat.Round(start.Y)),
				int16(pycompat.Round(start.X)), int16(pycompat.Round(start.Y)), 0),
		})
		raw := pveDecMul(a.DecCtx, actor.CombatStat(a, "iAttack", nowMS), pveMustDec("0.5"))
		for _, victim := range pveTargets(a, actor, start, 96, nowMS, nil) {
			_, _ = actor.Damage(a, victim, raw, arena.DamageOptions{
				School:        combatmath.SchoolPhysical,
				Basic:         true,
				ArmorConstant: pveTargetArmorConstant(victim),
			}, nowMS)
			if a.Finished() {
				return true
			}
			if victim.Alive {
				_, _ = victim.ApplyBuff(a, arena.BuffSpec{TemplateID: 222, SourceID: actor.ID}, nowMS)
			}
		}
		return true
	}
	if skill == 1000054 {
		pveSignal(a, actor, dest, nowMS)
		return true
	}
	if skill == 1000034 || skill == 1000062 {
		pveExplode(a, actor, beh, nowMS)
		return true
	}
	// Lasers
	if skill == 1000009 || skill == 1000031 || skill == 1000032 || skill == 1000033 || skill == 1000039 || skill == 1000056 {
		length := 360.0
		switch skill {
		case 1000031, 1000032:
			length = 500
		case 1000039:
			length = 200
		case 1000056:
			length = 300
		}
		d := math.Hypot(destPt.X-start.X, destPt.Y-start.Y)
		if d <= 0 {
			return false
		}
		rawEnd := pvePointAt(start, destPt, length/d)
		end := geometry.Point{X: float64(pycompat.Round(rawEnd.X)), Y: float64(pycompat.Round(rawEnd.Y))}
		start = pveFixedLaserOrigin(a, actor, beh, start, end, nowMS)
		frac := 1.0
		if a.Map != nil {
			if wf, hit := a.Map.WallContact(start, end, 0, nil, false); hit && wf < frac {
				frac = wf
			}
		}
		if wf, hit := geometry.RectContact(start, end, a.WaterWallRects(nowMS), 0); hit && wf < frac {
			frac = wf
		}
		endClipped := pvePointAt(start, end, frac)
		end = geometry.Point{X: float64(pycompat.Round(endClipped.X)), Y: float64(pycompat.Round(endClipped.Y))}
		ident := a.NewObjectID(arena.ObjectTypeBullet)
		a.QueueSceneUpdate().Fires = append(a.QueueSceneUpdate().Fires, arena.FireEvent{
			BulletID:      ident,
			Owner:         uint32(actor.ID),
			SX:            int16(pycompat.Round(start.X)),
			SY:            int16(pycompat.Round(start.Y)),
			DX:            int16(pycompat.Round(end.X)),
			DY:            int16(pycompat.Round(end.Y)),
			Speed:         32767,
			SkillTemplate: uint32(skill),
		})
		a.QueueSceneUpdate().BlownBullets = append(a.QueueSceneUpdate().BlownBullets, ident)
		segLen := math.Hypot(end.X-start.X, end.Y-start.Y)
		for _, tgt := range pveTargets(a, actor, start, length+36, nowMS, nil) {
			if pveInStrip(tgt.PositionAt(nowMS), start, end, segLen, 24) && !actor.ProjectileBlockedInArena(a, tgt, true, nowMS) {
				physical := skill == 1000031 || skill == 1000056
				statKey := "iEgAtk"
				school := combatmath.SchoolEnergy
				if physical {
					statKey = "iAttack"
					school = combatmath.SchoolPhysical
				}
				_, _ = actor.Damage(a, tgt, actor.CombatStat(a, statKey, nowMS), arena.DamageOptions{
					School:        school,
					Basic:         true,
					ArmorConstant: pveTargetArmorConstant(tgt),
				}, nowMS)
				if a.Finished() {
					return true
				}
				if skill == 1000039 && tgt.Alive {
					ver := tgt.BuffVersion(224)
					_, _ = tgt.ApplyBuff(a, arena.BuffSpec{TemplateID: 224, SourceID: actor.ID}, nowMS)
					if tgt.BuffVersion(224) != ver {
						pveScheduleFlameTick(a, actor, tgt, tgt.BuffVersion(224), actor.Generation, 5, nowMS+1000)
					}
				}
			}
		}
		return true
	}
	// Lob projectiles
	if skill == 1000010 || skill == 1000017 || skill == 1000037 || skill == 1000065 || skill == 1000069 {
		var flyRange, lifeTime int64 = 480, 1000
		if a.Catalog != nil {
			if row, err := a.Catalog.TableRowRef("SkillTemplate_table.xml", map[string]string{"nId": strconv.Itoa(skill)}); err == nil {
				if v, e := strconv.ParseInt(row["iFlyRange"], 10, 64); e == nil && v > 0 {
					flyRange = v
				}
				if v, e := strconv.ParseInt(row["iLifeTime"], 10, 64); e == nil && v > 0 {
					lifeTime = v
				}
			}
		}
		dist := math.Hypot(destPt.X-start.X, destPt.Y-start.Y)
		frac := 1.0
		if dist > 0 && float64(flyRange)/dist < 1.0 {
			frac = float64(flyRange) / dist
		}
		lobDest := pvePointAt(start, destPt, frac)
		lobDest = geometry.Point{X: float64(pycompat.Round(lobDest.X)), Y: float64(pycompat.Round(lobDest.Y))}
		spd := float64(max(1, int(pycompat.Round(math.Hypot(lobDest.X-start.X, lobDest.Y-start.Y)*1000.0/float64(lifeTime)))))
		ident := a.NewObjectID(arena.ObjectTypeBullet)
		school := combatmath.SchoolPhysical
		if skill == 1000065 || skill == 1000069 {
			school = combatmath.SchoolEnergy
		}
		var ctx *pveLobContext
		if skill == 1000065 {
			ctx = &pveLobContext{EnergyAP: actor.CombatStat(a, "iEgAtk", nowMS)}
		}
		proj := &arena.FlightProjectile{
			ID:               ident,
			Kind:             "bullet",
			OwnerID:          actor.ID,
			SkillTemplate:    skill,
			School:           school,
			Basic:            true,
			Raw:              actor.CombatStat(a, "iAttack", nowMS),
			Start:            start,
			End:              lobDest,
			Pos:              start,
			Speed:            spd,
			SourceGeneration: actor.Generation,
			ThroughWalls:     true,
			AttackerAP:       actor.CombatStat(a, "iAttack", nowMS),
			Tag:              "pve_lob",
			Context:          ctx,
		}
		proj.Begin.Set(nowMS)
		proj.Previous.Set(nowMS)
		proj.Finish.Set(nowMS + lifeTime)
		a.RegisterProjectile(proj)
		a.QueueSceneUpdate().Fires = append(a.QueueSceneUpdate().Fires, arena.FireEvent{
			BulletID:      ident,
			Owner:         uint32(actor.ID),
			SX:            int16(pycompat.Round(start.X)),
			SY:            int16(pycompat.Round(start.Y)),
			DX:            int16(pycompat.Round(lobDest.X)),
			DY:            int16(pycompat.Round(lobDest.Y)),
			Speed:         int16(spd),
			SkillTemplate: uint32(skill),
		})
		return true
	}
	// Standard / scatter / fan bullets
	angles := []float64{0}
	if beh.PvEScatter || skill == 1000071 {
		angles = []float64{-15, 0, 15}
	}
	if skill == 50333 || skill == 50337 {
		count, spread := 5, 75.0
		if skill == 50337 {
			count, spread = 7, 90.0
		}
		angles = make([]float64, count)
		for i := 0; i < count; i++ {
			angles[i] = -spread/2 + float64(i)*spread/float64(count-1)
		}
	}
	energy := pveIsEnergySkill(skill)
	school := combatmath.SchoolPhysical
	statKey := "iAttack"
	if energy {
		school = combatmath.SchoolEnergy
		statKey = "iEgAtk"
	}
	var lifesteal *apd.Decimal
	if skill == 1000087 {
		lifesteal = pveMustDec("0.1")
	} else if skill == 1020040 || skill == 1020050 {
		lifesteal = pveMustDec("0.02")
	}
	var homingTarget *arena.TankActor
	if skill == 1000015 || skill == 1000025 || skill == 1000026 {
		homingTarget = target
	}
	for _, ang := range angles {
		dx := destPt.X - start.X
		dy := destPt.Y - start.Y
		rad := ang * math.Pi / 180.0
		aim := geometry.Point{
			X: float64(pycompat.Round(start.X + dx*math.Cos(rad) - dy*math.Sin(rad))),
			Y: float64(pycompat.Round(start.Y + dx*math.Sin(rad) + dy*math.Cos(rad))),
		}
		var raw *apd.Decimal
		if skill == 1000016 {
			raw = pycompat.DecimalFromInt(0)
		} else {
			raw = actor.CombatStat(a, statKey, nowMS)
		}
		switch skill {
		case 1000030:
			raw = pveDecMul(a.DecCtx, raw, pycompat.DecimalFromInt(3))
		case 1000038:
			raw = pveDecMul(a.DecCtx, raw, pveMustDec("0.5"))
		case 1000071:
			half := pveDecMul(a.DecCtx, raw, pveMustDec("0.5"))
			raw = pveDecAdd(a.DecCtx, pycompat.DecimalFromInt(300), half)
		case 50337:
			raw = pveDecMul(a.DecCtx, raw, pycompat.DecimalFromInt(2))
		}
		actor.Shoot(a, aim, arena.ShootOptions{
			SkillTemplate: skill,
			School:        school,
			Basic:         true,
			Raw:           raw,
			Lifesteal:     lifesteal,
			Target:        homingTarget,
		}, nowMS)
	}
	return true
}

func pveIsEnergySkill(skill int) bool {
	switch skill {
	case 1000006, 1000008, 1000015, 1000018, 1000025, 1000027, 1000043, 1000064, 1000072, 1000073:
		return true
	default:
		return false
	}
}

func pveShotsOnHit(a *arena.Arena, actor, target *arena.TankActor, proj *arena.FlightProjectile, nowMS int64) {
	if a.Finished() || a.MapID == 201 {
		return
	}
	tpl := proj.SkillTemplate
	if tpl == 1000043 || tpl == 1000064 || tpl == 1000073 {
		if !target.Alive {
			return
		}
		buffID := 244
		if tpl == 1000064 {
			buffID = 50307
		} else if tpl == 1000073 {
			buffID = 101503
		}
		_, _ = target.ApplyBuff(a, arena.BuffSpec{TemplateID: buffID, SourceID: actor.ID, Refresh: true}, nowMS)
		if buffID == 244 && target.HasBuff(244, nowMS) && target.BuffSource(244) == actor.ID {
			pveSchedulePoisonTick(a, actor, target, target.BuffVersion(244), actor.Generation, 20, target.Generation, nowMS+2000)
		}
		return
	}
	if tpl == 1000016 || tpl == 50337 {
		_, _ = target.ApplyBuff(a, arena.BuffSpec{TemplateID: 3, SourceID: actor.ID}, nowMS)
		return
	}
	if tpl != 1000018 && tpl != 1000004 && tpl != 1000030 && tpl != 1000038 {
		return
	}
	if tpl == 1000038 {
		_, _ = target.ApplyBuff(a, arena.BuffSpec{TemplateID: 222, SourceID: actor.ID}, nowMS)
	}
	radius := 24.0
	switch tpl {
	case 1000004:
		radius = 144
	case 1000018:
		radius = 72
	case 1000030:
		radius = 216
	}
	excl := map[int]bool{target.ID: true}
	for _, other := range pveTargets(a, actor, target.PositionAt(nowMS), radius, nowMS, excl) {
		if (tpl == 1000004 || tpl == 1000030) && actor.ProjectileBlockedInArena(a, other, true, nowMS) {
			continue
		}
		_, _ = actor.Damage(a, other, proj.Raw, arena.DamageOptions{
			School:           proj.School,
			Basic:            true,
			SourceGeneration: proj.SourceGeneration,
			HasSourceGen:     true,
			ArmorConstant:    pveTargetArmorConstant(other),
		}, nowMS)
		if a.Finished() {
			return
		}
		if tpl == 1000038 && other.Alive {
			_, _ = other.ApplyBuff(a, arena.BuffSpec{TemplateID: 222, SourceID: actor.ID}, nowMS)
		}
	}
}

func pveSchedulePoisonTick(a *arena.Arena, actor, target *arena.TankActor, version, gen, remaining, targetGen int, dueMS int64) {
	a.Queue(dueMS, func(ar *arena.Arena, ts int64) {
		if ar.Finished() || !target.Alive || target.Generation != targetGen ||
			target.BuffVersion(244) != version || target.BuffSource(244) != actor.ID {
			return
		}
		if !target.HasBuff(244, ts) && remaining != 1 {
			return
		}
		_, _ = actor.Damage(ar, target, pycompat.DecimalFromInt(30), arena.DamageOptions{
			School:           combatmath.SchoolTrue,
			Periodic:         true,
			SourceGeneration: gen,
			HasSourceGen:     true,
			ArmorConstant:    pveTargetArmorConstant(target),
		}, ts)
		if remaining > 1 && !ar.Finished() {
			pveSchedulePoisonTick(ar, actor, target, version, gen, remaining-1, targetGen, ts+2000)
		}
	})
}

func pveLobStep(a *arena.Arena, actor *arena.TankActor, beh *FullPvENpcBehavior, proj *arena.FlightProjectile, nowMS int64) bool {
	dur := float64(max(int64(1), proj.Finish.AtMS-proj.Begin.AtMS))
	start := pvePointAt(proj.Start, proj.End, float64(proj.Previous.AtMS-proj.Begin.AtMS)/dur)
	frac := float64(nowMS-proj.Begin.AtMS) / dur
	if frac > 1 {
		frac = 1
	}
	end := pvePointAt(proj.Start, proj.End, frac)
	if _, hit := geometry.RectContact(start, end, a.WaterWallRects(nowMS), 0); hit {
		a.QueueSceneUpdate().ExpiredBullets = append(a.QueueSceneUpdate().ExpiredBullets, proj.ID)
		a.UnregisterProjectile(proj.ID)
		return true
	}
	if nowMS < proj.Finish.AtMS {
		proj.Previous.Set(nowMS)
		return true
	}
	a.QueueSceneUpdate().BlownBullets = append(a.QueueSceneUpdate().BlownBullets, proj.ID)
	a.UnregisterProjectile(proj.ID)
	nuclear := proj.SkillTemplate == 1000065 || proj.SkillTemplate == 1000069
	radius := 108.0
	if nuclear {
		radius = 144.0
	}
	var energyAP *apd.Decimal
	if ctx, ok := proj.Context.(*pveLobContext); ok && ctx != nil {
		energyAP = ctx.EnergyAP
	}
	for _, tgt := range pveTargets(a, actor, proj.End, radius, nowMS, nil) {
		if proj.SkillTemplate == 1000010 && actor.ProjectileBlockedInArena(a, tgt, true, nowMS) {
			continue
		}
		raw := proj.Raw
		school := combatmath.SchoolPhysical
		if nuclear {
			school = combatmath.SchoolEnergy
			if proj.SkillTemplate == 1000065 && energyAP != nil {
				raw = pveDecAdd(a.DecCtx, pycompat.DecimalFromInt(200), energyAP)
			} else {
				tenPct := pveDecMul(a.DecCtx, tgt.MaxHP, pveMustDec("0.1"))
				raw = pveDecAdd(a.DecCtx, pycompat.DecimalFromInt(1000), tenPct)
			}
		}
		_, _ = actor.Damage(a, tgt, raw, arena.DamageOptions{
			School:           school,
			Basic:            true,
			SourceGeneration: proj.SourceGeneration,
			HasSourceGen:     true,
			ArmorConstant:    pveTargetArmorConstant(tgt),
		}, nowMS)
		if a.Finished() {
			return true
		}
		if proj.SkillTemplate == 1000010 && tgt.Alive {
			_, _ = tgt.ApplyBuff(a, arena.BuffSpec{TemplateID: 20001, SourceID: actor.ID, DurationMS: 3000, HasDuration: true}, nowMS)
		}
	}
	if nuclear && !a.Finished() {
		endInt := geometry.IntPoint{X: int(pycompat.Round(proj.End.X)), Y: int(pycompat.Round(proj.End.Y))}
		ident := a.AddObject(50303, 0, 0, endInt)
		durMS := int64(5000)
		var energyRaw *apd.Decimal
		if proj.SkillTemplate == 1000065 {
			durMS = 3000
			if energyAP != nil {
				frac75 := pveDecMul(a.DecCtx, energyAP, pveMustDec("0.75"))
				energyRaw = pveDecAdd(a.DecCtx, pycompat.DecimalFromInt(80), frac75)
			}
		}
		pveScheduleRadiation(a, actor, beh, ident, proj.End, nowMS+durMS, proj.SourceGeneration, nowMS+1000, energyRaw, nowMS)
	}
	return true
}

func pveScheduleRadiation(a *arena.Arena, actor *arena.TankActor, beh *FullPvENpcBehavior, objID uint32, pos geometry.Point, endMS int64, gen int, nextTickAt int64, energyRaw *apd.Decimal, nowMS int64) {
	if a.Finished() {
		a.RemoveObject(objID, false)
		return
	}
	tick := nowMS >= nextTickAt
	for _, tgt := range pveTargets(a, actor, pos, 144, nowMS, nil) {
		if nowMS < endMS {
			rem := endMS - nowMS
			if rem > 100 {
				rem = 100
			}
			_, _ = tgt.ApplyBuff(a, arena.BuffSpec{TemplateID: 50311, SourceID: actor.ID, DurationMS: rem, HasDuration: true, Refresh: true}, nowMS)
		}
		if !tick {
			continue
		}
		if beh.RadiationHits == nil {
			beh.RadiationHits = make(map[int]int64)
		}
		if last, ok := beh.RadiationHits[tgt.ID]; ok && last+1000 > nowMS {
			continue
		}
		beh.RadiationHits[tgt.ID] = nowMS
		raw := energyRaw
		school := combatmath.SchoolEnergy
		if raw == nil {
			raw = pveDecMul(a.DecCtx, tgt.MaxHP, pveMustDec("0.06"))
			school = combatmath.SchoolPhysical
		}
		_, _ = actor.Damage(a, tgt, raw, arena.DamageOptions{
			School:           school,
			Periodic:         true,
			SourceGeneration: gen,
			HasSourceGen:     true,
			ArmorConstant:    pveTargetArmorConstant(tgt),
		}, nowMS)
		if a.Finished() {
			return
		}
	}
	if tick {
		nextTickAt = nowMS + 1000
	}
	if nowMS >= endMS {
		a.RemoveObject(objID, false)
		return
	}
	nextDue := nowMS + 100
	if endMS < nextDue {
		nextDue = endMS
	}
	a.Queue(nextDue, func(ar *arena.Arena, ts int64) {
		pveScheduleRadiation(ar, actor, beh, objID, pos, endMS, gen, nextTickAt, energyRaw, ts)
	})
}

// =============================================================================
// 7. PvE Transport Traps (server/domain/modes/pve_transport_traps.py)
// =============================================================================

type pveTransportSourceSpec struct {
	Template int
	Origin   geometry.IntPoint
}

var (
	pveTransportSources = map[[2]int]pveTransportSourceSpec{
		{501, 6}:     {519, geometry.IntPoint{X: 1740, Y: 1572}},
		{501, 8}:     {519, geometry.IntPoint{X: 1740, Y: 2052}},
		{501, 16}:    {520, geometry.IntPoint{X: 996, Y: 1188}},
		{502, 54}:    {520, geometry.IntPoint{X: 804, Y: 1476}},
		{502, 36}:    {519, geometry.IntPoint{X: 1572, Y: 900}},
		{502, 38}:    {518, geometry.IntPoint{X: 2052, Y: 516}},
		{502, 68}:    {520, geometry.IntPoint{X: 420, Y: 2052}},
		{503, 8}:     {520, geometry.IntPoint{X: 900, Y: 1764}},
		{503, 20}:    {517, geometry.IntPoint{X: 1668, Y: 1356}},
		{503, 38}:    {519, geometry.IntPoint{X: 1500, Y: 900}},
		{503, 40}:    {520, geometry.IntPoint{X: 1380, Y: 324}},
		{31601, 711}: {3160116, geometry.IntPoint{X: 843, Y: 430}},
		{31601, 712}: {3160113, geometry.IntPoint{X: 442, Y: 650}},
		{31601, 713}: {3160115, geometry.IntPoint{X: 1356, Y: 765}},
	}
	pveTransportDirections = map[int]geometry.IntPoint{
		517:     {X: 0, Y: -1},
		518:     {X: 0, Y: 1},
		519:     {X: -1, Y: 0},
		520:     {X: 1, Y: 0},
		3160113: {X: 0, Y: -1},
		3160115: {X: -1, Y: 0},
		3160116: {X: 1, Y: 0},
	}
	pveTransportLandings = map[[2]int]geometry.IntPoint{
		{31601, 712}: {X: 442, Y: 636},
	}
)

type pveTransportLatchEntry struct {
	Generation int
	HitAtMS    int64 `arena:"non_deadline"`
}

// PvETransportTargetState tracks per-target portal-safe cooldown and emitter latches.
type PvETransportTargetState struct {
	Generation      int
	PortalSafeUntil arena.Deadline
	Emitters        map[int]pveTransportLatchEntry
}

func pveTransportLatches(ctrl *Chapter1To5Controller, target *arena.TankActor, a *arena.Arena) *PvETransportTargetState {
	if ctrl.TransportLatches == nil {
		ctrl.TransportLatches = make(map[int]*PvETransportTargetState)
	}
	st, ok := ctrl.TransportLatches[target.ID]
	if !ok || st.Generation != target.Generation {
		st = &PvETransportTargetState{
			Generation: target.Generation,
			Emitters:   make(map[int]pveTransportLatchEntry),
		}
		a.RegisterDeadline(&st.PortalSafeUntil)
		ctrl.TransportLatches[target.ID] = st
	}
	return st
}

func pveTransportSource(a *arena.Arena, actor *arena.TankActor, beh *FullPvENpcBehavior, nowMS int64) ([2]int, geometry.IntPoint, geometry.IntPoint, bool) {
	if a == nil || actor == nil || beh == nil || a.Finished() || !actor.Alive {
		return [2]int{}, geometry.IntPoint{}, geometry.IntPoint{}, false
	}
	key := [2]int{a.MapID, beh.Point}
	spec, ok := pveTransportSources[key]
	if !ok || !beh.PvETrap || !beh.PvEStationary || beh.PvEFlying || actor.Camp != 0 ||
		beh.TemplateID != spec.Template || actor.Spawn != spec.Origin {
		return [2]int{}, geometry.IntPoint{}, geometry.IntPoint{}, false
	}
	pos := actor.PositionAt(nowMS)
	if int(pycompat.Round(pos.X)) != spec.Origin.X || int(pycompat.Round(pos.Y)) != spec.Origin.Y {
		return [2]int{}, geometry.IntPoint{}, geometry.IntPoint{}, false
	}
	wantSkill := 1000055
	if key[0] == 31601 {
		wantSkill = 1000134
	}
	if beh.ShotSkill != wantSkill {
		return [2]int{}, geometry.IntPoint{}, geometry.IntPoint{}, false
	}
	dir, ok := pveTransportDirections[spec.Template]
	if !ok {
		return [2]int{}, geometry.IntPoint{}, geometry.IntPoint{}, false
	}
	return key, spec.Origin, dir, true
}

func pveOutsideCorridor(pos geometry.Point, origin, dir geometry.IntPoint) bool {
	dx := pos.X - float64(origin.X)
	dy := pos.Y - float64(origin.Y)
	along := dx*float64(dir.X) + dy*float64(dir.Y)
	across := math.Abs(dx*float64(dir.Y) - dy*float64(dir.X))
	return along < 0 || along > 636 || across > 36
}

func pveTransportTickEmitter(a *arena.Arena, ctrl *Chapter1To5Controller, actor *arena.TankActor, beh *FullPvENpcBehavior, nowMS int64) {
	_, origin, dir, ok := pveTransportSource(a, actor, beh, nowMS)
	if !ok {
		return
	}
	for _, tgt := range a.ActorsInOrder() {
		if tgt.Alive && tgt.NPCTemplateID == 0 && !tgt.IsNPC {
			st := pveTransportLatches(ctrl, tgt, a)
			entry, exists := st.Emitters[actor.ID]
			if !exists {
				continue
			}
			if entry.Generation != actor.Generation {
				delete(st.Emitters, actor.ID)
				continue
			}
			if tgt.Motion != nil && tgt.Motion.Kind == 0 && tgt.Motion.Begin.AtMS > entry.HitAtMS &&
				tgt.Motion.Start != tgt.Motion.Dest && pveOutsideCorridor(tgt.PositionAt(nowMS), origin, dir) {
				delete(st.Emitters, actor.ID)
			}
		}
	}
	interval := max(int64(1), actor.FireIntervalMS(a, nowMS))
	if !beh.TurretNextShotAt.Active {
		beh.TurretNextShotAt.Set(nowMS + interval)
		return
	}
	if !beh.TurretNextShotAt.Due(nowMS) {
		return
	}
	beh.TurretNextShotAt.Set(nowMS + interval)
	if actor.Blocked(a, "attack", nowMS) || actor.SkillSealed(a, 0, nowMS) {
		return
	}
	dest := geometry.IntPoint{X: origin.X + dir.X*600, Y: origin.Y + dir.Y*600}
	pveShot(a, actor, beh, dest, nowMS, nil)
}

func pveTransportShot(a *arena.Arena, actor *arena.TankActor, beh *FullPvENpcBehavior, dest geometry.IntPoint, nowMS int64) bool {
	_, origin, dir, ok := pveTransportSource(a, actor, beh, nowMS)
	if !ok || actor.Blocked(a, "attack", nowMS) || actor.SkillSealed(a, 0, nowMS) {
		return false
	}
	end := geometry.IntPoint{X: origin.X + dir.X*600, Y: origin.Y + dir.Y*600}
	if dest != end {
		return false
	}
	flyRange, lifeTime := 600, 1000
	if a.Catalog != nil {
		if row, err := a.Catalog.TableRowRef("SkillTemplate_table.xml", map[string]string{"nId": strconv.Itoa(beh.ShotSkill)}); err == nil {
			if v, e := strconv.Atoi(row["iFlyRange"]); e == nil && v > 0 {
				flyRange = v
			}
			if v, e := strconv.Atoi(row["iLifeTime"]); e == nil && v > 0 {
				lifeTime = v
			}
		}
	}
	spd := float64(max(1, int(pycompat.Round(float64(flyRange)*1000.0/float64(lifeTime)))))
	durMS := int64(max(1, int(pycompat.Round(600.0*1000.0/spd))))
	ident := a.NewObjectID(arena.ObjectTypeBullet)
	gens := make(map[int]int)
	for _, tgt := range a.ActorsInOrder() {
		if tgt.Alive && tgt.NPCTemplateID == 0 && !tgt.IsNPC && tgt.Camp != actor.Camp {
			gens[tgt.ID] = tgt.Generation
		}
	}
	proj := &arena.FlightProjectile{
		ID:               ident,
		Kind:             "bullet",
		OwnerID:          actor.ID,
		SkillTemplate:    beh.ShotSkill,
		Start:            geometry.Point{X: float64(origin.X), Y: float64(origin.Y)},
		End:              geometry.Point{X: float64(end.X), Y: float64(end.Y)},
		Pos:              geometry.Point{X: float64(origin.X), Y: float64(origin.Y)},
		Speed:            spd,
		SourceGeneration: actor.Generation,
		Tag:              "pve_transport",
		Context:          gens,
	}
	proj.Begin.Set(nowMS)
	proj.Previous.Set(nowMS)
	proj.Finish.Set(nowMS + durMS)
	a.RegisterProjectile(proj)
	a.QueueSceneUpdate().Fires = append(a.QueueSceneUpdate().Fires, arena.FireEvent{
		BulletID:      ident,
		Owner:         uint32(actor.ID),
		SX:            int16(origin.X),
		SY:            int16(origin.Y),
		DX:            int16(end.X),
		DY:            int16(end.Y),
		Speed:         int16(spd),
		SkillTemplate: uint32(beh.ShotSkill),
	})
	return true
}

func pveTransportFlightStep(a *arena.Arena, ctrl *Chapter1To5Controller, actor *arena.TankActor, beh *FullPvENpcBehavior, proj *arena.FlightProjectile, nowMS int64) bool {
	key, origin, dir, ok := pveTransportSource(a, actor, beh, nowMS)
	if !ok || actor.Generation != proj.SourceGeneration || proj.SkillTemplate != beh.ShotSkill ||
		int(pycompat.Round(proj.Start.X)) != origin.X || int(pycompat.Round(proj.Start.Y)) != origin.Y {
		a.QueueSceneUpdate().ExpiredBullets = append(a.QueueSceneUpdate().ExpiredBullets, proj.ID)
		a.UnregisterProjectile(proj.ID)
		return true
	}
	dur := float64(max(int64(1), proj.Finish.AtMS-proj.Begin.AtMS))
	start := pvePointAt(proj.Start, proj.End, float64(proj.Previous.AtMS-proj.Begin.AtMS)/dur)
	frac := float64(nowMS-proj.Begin.AtMS) / dur
	if frac > 1 {
		frac = 1
	}
	end := pvePointAt(proj.Start, proj.End, frac)
	water := a.WaterWallRects(nowMS)
	wallHit := false
	wallFrac := 1.0
	if a.Map != nil {
		if wf, hit := a.Map.WallContact(start, end, 0, nil, false); hit {
			wallHit = true
			wallFrac = wf
		}
	}
	if wf, hit := geometry.RectContact(start, end, water, 0); hit && (!wallHit || wf < wallFrac) {
		wallHit = true
		wallFrac = wf
	}
	gens, _ := proj.Context.(map[int]int)
	var bestTgt *arena.TankActor
	bestFrac := 2.0
	for _, tgt := range a.ActorsInOrder() {
		if !tgt.Alive || tgt.NPCTemplateID != 0 || tgt.IsNPC || tgt.Camp == actor.Camp ||
			gens[tgt.ID] != tgt.Generation || tgt.IsUntargetable(a, nowMS) ||
			pveOutsideCorridor(tgt.PositionAt(nowMS), origin, dir) {
			continue
		}
		if hf, hit := geometry.CircleContact(start, end, tgt.PositionAt(proj.Previous.AtMS), tgt.PositionAt(nowMS), 36); hit {
			if (!wallHit || hf < wallFrac) && hf < bestFrac {
				bestFrac = hf
				bestTgt = tgt
			}
		}
	}
	if bestTgt != nil {
		if actor.ProjectileBlockedInArena(a, bestTgt, true, nowMS) {
			a.QueueSceneUpdate().ExpiredBullets = append(a.QueueSceneUpdate().ExpiredBullets, proj.ID)
			a.UnregisterProjectile(proj.ID)
			return true
		}
		pveTransportPull(a, ctrl, actor, bestTgt, key, origin, dir, nowMS)
		a.QueueSceneUpdate().BlownBullets = append(a.QueueSceneUpdate().BlownBullets, proj.ID)
		a.UnregisterProjectile(proj.ID)
		return true
	}
	if wallHit || nowMS >= proj.Finish.AtMS {
		a.QueueSceneUpdate().ExpiredBullets = append(a.QueueSceneUpdate().ExpiredBullets, proj.ID)
		a.UnregisterProjectile(proj.ID)
		return true
	}
	proj.Previous.Set(nowMS)
	return true
}

func pveTransportPull(a *arena.Arena, ctrl *Chapter1To5Controller, actor, tgt *arena.TankActor, key [2]int, origin, dir geometry.IntPoint, nowMS int64) {
	if !tgt.Alive || tgt.InStasis(nowMS) || tgt.CCImmune(a, false, nowMS) {
		return
	}
	st := pveTransportLatches(ctrl, tgt, a)
	if st.PortalSafeUntil.Active && nowMS < st.PortalSafeUntil.AtMS {
		return
	}
	if _, exists := st.Emitters[actor.ID]; exists {
		return
	}
	dest := origin
	if custom, ok := pveTransportLandings[key]; ok {
		dest = custom
	}
	destPt := geometry.Point{X: float64(dest.X), Y: float64(dest.Y)}
	if a.Map != nil {
		if a.Map.ClampTankPosition(destPt) != dest || !a.Map.InPlayableRegion(destPt) || !a.Map.CanWalkTo(destPt) {
			return
		}
		if _, hit := a.Map.WallContact(destPt, destPt, 35.999, nil, false); hit {
			return
		}
	}
	water := a.WaterWallRects(nowMS)
	if _, hit := geometry.RectContact(destPt, destPt, water, 35.999); hit {
		return
	}
	for _, other := range a.ActorsInOrder() {
		if other != tgt && other != actor && other.Alive && !other.IsMapObject && !other.IsUntargetable(a, nowMS) {
			op := other.PositionAt(nowMS)
			if math.Hypot(op.X-destPt.X, op.Y-destPt.Y) < 72 {
				return
			}
		}
	}
	hasExit := false
	if a.Map != nil {
		for _, d := range [][2]int{{24, 0}, {-24, 0}, {0, 24}, {0, -24}} {
			step := geometry.Point{X: float64(dest.X + d[0]), Y: float64(dest.Y + d[1])}
			if a.Map.CanWalkTo(step) {
				if _, wHit := a.Map.WallContact(destPt, step, 35.999, nil, false); !wHit {
					if _, rHit := geometry.RectContact(destPt, step, water, 35.999); !rHit {
						hasExit = true
						break
					}
				}
			}
		}
	} else {
		hasExit = true
	}
	if !hasExit {
		return
	}
	cur := tgt.PositionAt(nowMS)
	if (geometry.IntPoint{X: int(pycompat.Round(cur.X)), Y: int(pycompat.Round(cur.Y))}) == dest ||
		pveOutsideCorridor(cur, origin, dir) {
		return
	}
	if _, hit := geometry.RectContact(cur, destPt, water, 35.999); hit {
		return
	}
	tgt.Position = dest
	tgt.Motion = nil
	st.PortalSafeUntil.Set(nowMS + 3000)
	st.Emitters[actor.ID] = pveTransportLatchEntry{Generation: actor.Generation, HitAtMS: nowMS}
	a.EmitPacket(arena.EncodeStopMove(a.SceneID, uint32(tgt.ID), int16(dest.X), int16(dest.Y)))
}

// =============================================================================
// 8. PvE Navigation & Movement (pve_movement.py & bot_ai.py)
// =============================================================================

type pveAStarNode struct {
	f, g float64
	pt   geometry.IntPoint
}

type pveAStarHeap []pveAStarNode

func (h pveAStarHeap) Len() int           { return len(h) }
func (h pveAStarHeap) Less(i, j int) bool { return h[i].f < h[j].f }
func (h pveAStarHeap) Swap(i, j int)      { h[i], h[j] = h[j], h[i] }
func (h *pveAStarHeap) Push(x any)        { *h = append(*h, x.(pveAStarNode)) }
func (h *pveAStarHeap) Pop() any {
	old := *h
	n := len(old)
	item := old[n-1]
	*h = old[:n-1]
	return item
}

func pveGridNearest(bm *geometry.BattleMap, pos geometry.Point) (geometry.IntPoint, bool) {
	if bm == nil {
		return geometry.IntPoint{X: int(pycompat.Round(pos.X)), Y: int(pycompat.Round(pos.Y))}, true
	}
	cx := int(pycompat.Round((pos.X-12.0)/24.0))*24 + 12
	cy := int(pycompat.Round((pos.Y-12.0)/24.0))*24 + 12
	type cand struct {
		pt   geometry.IntPoint
		dist float64
	}
	choices := make([]cand, 0, 49)
	for x := -3; x <= 3; x++ {
		for y := -3; y <= 3; y++ {
			pt := geometry.IntPoint{X: cx + 24*x, Y: cy + 24*y}
			choices = append(choices, cand{
				pt:   pt,
				dist: math.Hypot(float64(pt.X)-pos.X, float64(pt.Y)-pos.Y),
			})
		}
	}
	sort.SliceStable(choices, func(i, j int) bool {
		return choices[i].dist < choices[j].dist
	})
	for _, c := range choices {
		fp := geometry.Point{X: float64(c.pt.X), Y: float64(c.pt.Y)}
		if bm.CanWalkTo(fp) && bm.WalkEnd(pos, fp, nil) == c.pt {
			return c.pt, true
		}
	}
	return geometry.IntPoint{}, false
}

func pveAStarPath(bm *geometry.BattleMap, start, goal geometry.Point, blockers []geometry.Point) []geometry.IntPoint {
	src, ok := pveGridNearest(bm, start)
	if !ok {
		return nil
	}
	end, ok := pveGridNearest(bm, goal)
	if !ok {
		return nil
	}
	if len(blockers) > 0 {
		blockedEnd := false
		endPt := geometry.Point{X: float64(end.X), Y: float64(end.Y)}
		for _, b := range blockers {
			if math.Hypot(endPt.X-b.X, endPt.Y-b.Y) < 64 {
				blockedEnd = true
				break
			}
		}
		if blockedEnd {
			cx := int(pycompat.Round((goal.X-12.0)/24.0))*24 + 12
			cy := int(pycompat.Round((goal.Y-12.0)/24.0))*24 + 12
			bestDist := math.Inf(1)
			foundAlt := false
			for x := -6; x <= 6; x++ {
				for y := -6; y <= 6; y++ {
					pt := geometry.IntPoint{X: cx + 24*x, Y: cy + 24*y}
					fp := geometry.Point{X: float64(pt.X), Y: float64(pt.Y)}
					if bm != nil && !bm.CanWalkTo(fp) {
						continue
					}
					clear := true
					for _, b := range blockers {
						if math.Hypot(fp.X-b.X, fp.Y-b.Y) < 64 {
							clear = false
							break
						}
					}
					if clear {
						d := math.Hypot(fp.X-goal.X, fp.Y-goal.Y)
						if d < bestDist {
							bestDist = d
							end = pt
							foundAlt = true
						}
					}
				}
			}
			if !foundAlt {
				return nil
			}
		}
	}
	estimate := func(p geometry.IntPoint) float64 {
		dx := math.Abs(float64(p.X - end.X))
		dy := math.Abs(float64(p.Y - end.Y))
		return max(dx, dy) + (math.Sqrt2-1)*min(dx, dy)
	}
	var open pveAStarHeap
	heap.Push(&open, pveAStarNode{f: estimate(src), g: 0, pt: src})
	cost := map[geometry.IntPoint]float64{src: 0}
	parent := make(map[geometry.IntPoint]geometry.IntPoint)
	best := src
	bestDist := math.Hypot(float64(src.X-end.X), float64(src.Y-end.Y))
	for iter := 0; iter < 4500 && len(open) > 0; iter++ {
		cur := heap.Pop(&open).(pveAStarNode)
		if cur.g != cost[cur.pt] {
			continue
		}
		curDist := math.Hypot(float64(cur.pt.X-end.X), float64(cur.pt.Y-end.Y))
		if curDist < bestDist {
			best = cur.pt
			bestDist = curDist
		}
		if cur.pt == end {
			break
		}
		pFp := geometry.Point{X: float64(cur.pt.X), Y: float64(cur.pt.Y)}
		for i := 0; i < 8; i++ {
			d := arena.Directions8[i]
			q := geometry.IntPoint{X: cur.pt.X + d.X*24, Y: cur.pt.Y + d.Y*24}
			qFp := geometry.Point{X: float64(q.X), Y: float64(q.Y)}
			if bm != nil && (!bm.CanWalkTo(pFp) || bm.WalkEnd(pFp, qFp, nil) != q) {
				continue
			}
			skip := false
			for _, b := range blockers {
				pb := math.Hypot(pFp.X-b.X, pFp.Y-b.Y)
				limit := 64.0
				if pb < limit {
					limit = pb
				}
				if math.Hypot(qFp.X-b.X, qFp.Y-b.Y) < limit {
					skip = true
					break
				}
			}
			if skip {
				continue
			}
			stepCost := 24.0
			if d.X != 0 && d.Y != 0 {
				stepCost = 24.0 * math.Sqrt2
			}
			ng := cur.g + stepCost
			if old, ok := cost[q]; !ok || ng < old {
				cost[q] = ng
				parent[q] = cur.pt
				heap.Push(&open, pveAStarNode{f: ng + estimate(q), g: ng, pt: q})
			}
		}
	}
	var rev []geometry.IntPoint
	for p := best; p != src; p = parent[p] {
		rev = append(rev, p)
	}
	rev = append(rev, src)
	for i, j := 0, len(rev)-1; i < j; i, j = i+1, j-1 {
		rev[i], rev[j] = rev[j], rev[i]
	}
	return rev
}

func pveObservable(a *arena.Arena, observer, target *arena.TankActor, nowMS int64, maxRange float64) bool {
	if a == nil || observer == nil || target == nil || !target.Alive || target.Camp == observer.Camp ||
		target.IsUntargetable(a, nowMS) {
		return false
	}
	pos := observer.PositionAt(nowMS)
	tPos := target.PositionAt(nowMS)
	if math.Hypot(tPos.X-pos.X, tPos.Y-pos.Y) > maxRange {
		return false
	}
	if !arena.VisibleFrom(a, observer, target, nowMS) {
		return false
	}
	if a.Map != nil {
		if _, hit := a.Map.WallContact(pos, tPos, 0, nil, false); hit {
			return false
		}
	}
	if _, hit := geometry.RectContact(pos, tPos, a.WaterWallRects(nowMS), 0); hit {
		return false
	}
	return true
}

func pveStopActor(a *arena.Arena, actor *arena.TankActor, nowMS int64) {
	if actor.Motion == nil {
		return
	}
	pos := actor.PositionAt(nowMS)
	ip := geometry.IntPoint{X: int(pycompat.Round(pos.X)), Y: int(pycompat.Round(pos.Y))}
	actor.Position = ip
	actor.Motion = nil
	a.EmitPacket(arena.EncodeStopMove(a.SceneID, uint32(actor.ID), int16(ip.X), int16(ip.Y)))
}

func pveAdvancePatrolEdge(a *arena.Arena, md *PvEMapData, actor *arena.TankActor, beh *FullPvENpcBehavior, nowMS int64) geometry.IntPoint {
	pos := actor.PositionAt(nowMS)
	posInt := geometry.IntPoint{X: int(pycompat.Round(pos.X)), Y: int(pycompat.Round(pos.Y))}
	if len(beh.RouteQueue) == 0 && md != nil {
		var graph *PvELogicGroup
		for i := range md.PvELogics {
			if md.PvELogics[i].ID == beh.PvELogic {
				graph = &md.PvELogics[i]
				break
			}
		}
		var node *PvELogicNode
		if graph != nil {
			for i := range graph.Points {
				if graph.Points[i].ID == beh.RoutePoint {
					node = &graph.Points[i]
					break
				}
			}
		}
		if node == nil || len(node.Next) == 0 {
			return posInt
		}
		var options []int
		for _, nxt := range node.Next {
			if nxt != beh.RoutePrevious {
				options = append(options, nxt)
			}
		}
		if len(options) == 0 {
			options = node.Next
		}
		end := options[a.RNG.Intn(len(options))]
		var edge *PvEPathEdge
		for i := range md.PvEPaths {
			e := &md.PvEPaths[i]
			if (e.Ends[0] == beh.RoutePoint && e.Ends[1] == end) || (e.Ends[1] == beh.RoutePoint && e.Ends[0] == end) {
				edge = e
				break
			}
		}
		if edge == nil {
			return posInt
		}
		pts := make([]geometry.IntPoint, 0, len(edge.Points))
		if edge.Ends[0] == beh.RoutePoint {
			for _, p := range edge.Points {
				pts = append(pts, geometry.IntPoint{X: p[0], Y: p[1]})
			}
		} else {
			for i := len(edge.Points) - 1; i >= 0; i-- {
				p := edge.Points[i]
				pts = append(pts, geometry.IntPoint{X: p[0], Y: p[1]})
			}
		}
		for _, pt := range pts {
			if beh.PvEFlying || a.Map == nil || a.Map.CanWalkTo(geometry.Point{X: float64(pt.X), Y: float64(pt.Y)}) {
				beh.RouteQueue = append(beh.RouteQueue, pt)
			}
		}
		beh.RoutePrevious = beh.RoutePoint
		beh.RoutePoint = end
	}
	for len(beh.RouteQueue) > 0 {
		head := beh.RouteQueue[0]
		if math.Hypot(pos.X-float64(head.X), pos.Y-float64(head.Y)) < 24 {
			beh.RouteQueue = beh.RouteQueue[1:]
		} else {
			break
		}
	}
	if len(beh.RouteQueue) > 0 {
		return beh.RouteQueue[0]
	}
	return posInt
}

func pvePatrolGoal(a *arena.Arena, md *PvEMapData, actor *arena.TankActor, beh *FullPvENpcBehavior, nowMS int64) geometry.IntPoint {
	beh.PvEPatrolling = true
	if beh.PvETrap {
		return pveAdvancePatrolEdge(a, md, actor, beh, nowMS)
	}
	if (actor.Motion != nil && actor.Motion.End.AtMS > nowMS) ||
		actor.Blocked(a, "move", nowMS) || beh.PvEStationary || actor.Speed(a, nowMS) <= 0 {
		if beh.Goal != nil {
			return *beh.Goal
		}
		p := actor.PositionAt(nowMS)
		return geometry.IntPoint{X: int(pycompat.Round(p.X)), Y: int(pycompat.Round(p.Y))}
	}
	pos := actor.PositionAt(nowMS)
	posInt := geometry.IntPoint{X: int(pycompat.Round(pos.X)), Y: int(pycompat.Round(pos.Y))}
	visited := make(map[[2]int]bool)
	for {
		if len(beh.RouteQueue) == 0 {
			if beh.TemplateID == 266 && (beh.RoutePoint == 12 || beh.RoutePoint == 14 || beh.RoutePoint == 16) {
				return posInt
			}
			edge := [2]int{beh.RoutePrevious, beh.RoutePoint}
			if visited[edge] {
				return posInt
			}
			visited[edge] = true
		}
		goal := pveAdvancePatrolEdge(a, md, actor, beh, nowMS)
		if len(beh.RouteQueue) == 0 {
			continue
		}
		cell := goal
		if !beh.PvEFlying && a.Map != nil {
			c, ok := pveGridNearest(a.Map, geometry.Point{X: float64(goal.X), Y: float64(goal.Y)})
			if !ok {
				return posInt
			}
			cell = c
		}
		if math.Hypot(pos.X-float64(cell.X), pos.Y-float64(cell.Y)) >= 20 {
			return cell
		}
		beh.RouteQueue = beh.RouteQueue[1:]
	}
}

func pveFly(a *arena.Arena, actor *arena.TankActor, dest geometry.IntPoint, nowMS int64) {
	if (actor.Motion != nil && actor.Motion.End.AtMS > nowMS) || actor.Speed(a, nowMS) <= 0 {
		return
	}
	start := actor.PositionAt(nowMS)
	destPt := geometry.Point{X: float64(dest.X), Y: float64(dest.Y)}
	if a.Map != nil {
		clamped := a.Map.ClampTankPosition(destPt)
		destPt = geometry.Point{X: float64(clamped.X), Y: float64(clamped.Y)}
	}
	bestDist := math.Inf(1)
	bestDir := 0
	var bestEnd geometry.IntPoint
	for i := 0; i < 8; i++ {
		d := arena.Directions8[i]
		end := geometry.IntPoint{X: int(pycompat.Round(start.X)) + 24*d.X, Y: int(pycompat.Round(start.Y)) + 24*d.Y}
		dist := math.Hypot(float64(end.X)-destPt.X, float64(end.Y)-destPt.Y)
		if dist < bestDist {
			bestDist = dist
			bestDir = i
			bestEnd = end
		}
	}
	spd := actor.Speed(a, nowMS)
	stepDist := math.Hypot(float64(bestEnd.X)-start.X, float64(bestEnd.Y)-start.Y)
	dur := int64(max(1, int(pycompat.Round(stepDist*1000.0/spd))))
	var beginDl, endDl arena.Deadline
	beginDl.Set(nowMS)
	endDl.Set(nowMS + dur)
	actor.Position = bestEnd
	actor.Motion = &arena.MotionState{
		Start: start,
		Dest:  geometry.Point{X: float64(bestEnd.X), Y: float64(bestEnd.Y)},
		Begin: beginDl,
		End:   endDl,
		Speed: spd,
		Kind:  0,
	}
	a.QueueSceneUpdate().Moves = append(a.QueueSceneUpdate().Moves, arena.MoveEvent{
		Owner:     uint32(actor.ID),
		X:         int16(pycompat.Round(start.X)),
		Y:         int16(pycompat.Round(start.Y)),
		Speed:     int16(spd),
		Direction: uint8(bestDir),
		Kind:      0,
	})
}

func pveMove(a *arena.Arena, md *PvEMapData, actor *arena.TankActor, beh *FullPvENpcBehavior, nowMS int64) {
	if a.Finished() || !actor.Alive || beh.Goal == nil || beh.PvEStationary {
		return
	}
	patrol := beh.PvEPatrolling && !beh.PvETrap
	if !patrol {
		beh.PvEPathGoal = nil
	}
	ready := actor.Motion == nil || actor.Motion.End.AtMS <= nowMS
	if patrol && ready && !actor.Blocked(a, "move", nowMS) && actor.Speed(a, nowMS) > 0 {
		g := pvePatrolGoal(a, md, actor, beh, nowMS)
		beh.Goal = &g
		if beh.PvEPathGoal == nil || *beh.PvEPathGoal != g {
			beh.Path = nil
			beh.RepathAt.Clear()
			cp := g
			beh.PvEPathGoal = &cp
		}
	}
	goal := *beh.Goal
	if beh.PvEFlying {
		pos := actor.PositionAt(nowMS)
		if !actor.Blocked(a, "move", nowMS) && math.Hypot(pos.X-float64(goal.X), pos.Y-float64(goal.Y)) > 12 {
			pveFly(a, actor, goal, nowMS)
		}
		return
	}
	pos := actor.PositionAt(nowMS)
	posInt := geometry.IntPoint{X: int(pycompat.Round(pos.X)), Y: int(pycompat.Round(pos.Y))}
	if ready && !actor.Blocked(a, "move", nowMS) && actor.Speed(a, nowMS) > 0 &&
		posInt == actor.Spawn && math.Hypot(pos.X-float64(goal.X), pos.Y-float64(goal.Y)) >= 20 &&
		!beh.PvETrap && a.Map != nil && !a.Map.CanWalkTo(pos) {
		water := a.WaterWallRects(nowMS)
		var occupied []geometry.Point
		for _, other := range a.ActorsInOrder() {
			if other != actor && other.Alive && other.Camp == actor.Camp && !other.IsMapObject {
				occupied = append(occupied, other.PositionAt(nowMS))
			}
		}
		if repaired, ok := a.Map.RecoverWalkPosition(pos, water, occupied); ok && repaired != posInt {
			actor.Position = repaired
			actor.Motion = nil
			beh.Path = nil
			beh.RepathAt.Clear()
			a.EmitPacket(arena.EncodeStopMove(a.SceneID, uint32(actor.ID), int16(repaired.X), int16(repaired.Y)))
			pos = geometry.Point{X: float64(repaired.X), Y: float64(repaired.Y)}
		}
	}
	if !ready || actor.Blocked(a, "move", nowMS) || actor.Speed(a, nowMS) <= 0 {
		return
	}
	if math.Hypot(pos.X-float64(goal.X), pos.Y-float64(goal.Y)) < 20 {
		return
	}
	var blockers []geometry.Point
	for _, other := range a.ActorsInOrder() {
		if other != actor && other.Alive && other.Camp == actor.Camp && !other.IsMapObject {
			blockers = append(blockers, other.PositionAt(nowMS))
		}
	}
	if len(beh.Path) == 0 || !beh.RepathAt.Active || beh.RepathAt.Due(nowMS) {
		beh.RepathAt.Set(nowMS + 1000)
		beh.Path = pveAStarPath(a.Map, pos, geometry.Point{X: float64(goal.X), Y: float64(goal.Y)}, blockers)
	}
	for len(beh.Path) > 0 {
		head := beh.Path[0]
		if math.Hypot(pos.X-float64(head.X), pos.Y-float64(head.Y)) < 12 {
			beh.Path = beh.Path[1:]
		} else {
			break
		}
	}
	if len(beh.Path) == 0 {
		return
	}
	nextCell := beh.Path[0]
	nextPt := geometry.Point{X: float64(nextCell.X), Y: float64(nextCell.Y)}
	water := a.WaterWallRects(nowMS)
	if a.Map != nil && !a.Map.CanWalkStep(pos, nextPt, water) {
		beh.Path = nil
		return
	}
	dx := nextCell.X - int(pycompat.Round(pos.X))
	dy := nextCell.Y - int(pycompat.Round(pos.Y))
	dir := uint8(0)
	bestDot := -math.Inf(1)
	for i := 0; i < 8; i++ {
		d := arena.Directions8[i]
		dot := float64(dx*d.X+dy*d.Y) / math.Hypot(float64(d.X), float64(d.Y))
		if dot > bestDot {
			bestDot = dot
			dir = uint8(i)
		}
	}
	spd := actor.Speed(a, nowMS)
	stepDist := math.Hypot(nextPt.X-pos.X, nextPt.Y-pos.Y)
	dur := int64(max(1, int(pycompat.Round(stepDist*1000.0/spd))))
	var beginDl, endDl arena.Deadline
	beginDl.Set(nowMS)
	endDl.Set(nowMS + dur)
	actor.Position = nextCell
	actor.Motion = &arena.MotionState{
		Start: pos,
		Dest:  nextPt,
		Begin: beginDl,
		End:   endDl,
		Speed: spd,
		Kind:  0,
	}
	a.QueueSceneUpdate().Moves = append(a.QueueSceneUpdate().Moves, arena.MoveEvent{
		Owner:     uint32(actor.ID),
		X:         int16(pycompat.Round(pos.X)),
		Y:         int16(pycompat.Round(pos.Y)),
		Speed:     int16(spd),
		Direction: dir,
		Kind:      0,
	})
}

// =============================================================================
// 9. Spawn Exits & Factory 505 (pve_spawn_exits.py, pve_factory505.py, ch5)
// =============================================================================

var pveCh5FactoryExits = map[[2]int]struct {
	Instance int
	Pos      geometry.IntPoint
}{
	{501, 9}:  {83, geometry.IntPoint{X: 2052, Y: 1764}},
	{502, 9}:  {46, geometry.IntPoint{X: 804, Y: 1572}},
	{502, 39}: {120, geometry.IntPoint{X: 1668, Y: 300}},
	{502, 30}: {193, geometry.IntPoint{X: 1836, Y: 1188}},
	{503, 9}:  {99, geometry.IntPoint{X: 1956, Y: 1092}},
	{503, 67}: {268, geometry.IntPoint{X: 516, Y: 324}},
}

func pveNPCTemplateID(actor *arena.TankActor) int {
	if actor == nil {
		return 0
	}
	if actor.NPCTemplateID != 0 {
		return actor.NPCTemplateID
	}
	switch b := actor.Behavior.(type) {
	case *FullPvENpcBehavior:
		return b.TemplateID
	case *arena.RoboBehavior:
		return b.TemplateID
	case *arena.MapObjectBehavior:
		return b.TemplateID
	case *arena.TurretBehavior:
		return b.TemplateID
	}
	return 0
}

func pveFactory505Exit(a *arena.Arena, md *PvEMapData, actor *arena.TankActor, beh *FullPvENpcBehavior, rec PvESpawnRecord, nowMS int64) {
	source := geometry.IntPoint{X: 2052, Y: 1956}
	outlet := geometry.IntPoint{X: 1980, Y: 1956}
	factoryRect := geometry.Rect{Left: 2028, Top: 1932, Right: 2076, Bottom: 1980}
	if a.MapID != 505 || a.Finished() || rec.Map != 505 || rec.Point != 901 ||
		(geometry.IntPoint{X: rec.Position[0], Y: rec.Position[1]}) != source ||
		rec.Camp != 0 || beh.Point != 901 || beh.PvERule != rec.Index ||
		(beh.TemplateID != 555 && beh.TemplateID != 556) || !actor.Alive || actor.Camp != 0 ||
		actor.Speed(a, nowMS) <= 0 || beh.PvEStationary || beh.PvEFlying || beh.PvETrap || beh.PvEHostage ||
		actor.Spawn != source || a.Map == nil || a.Map.CanWalkTo(geometry.Point{X: float64(source.X), Y: float64(source.Y)}) {
		return
	}
	factory, ok := a.Actor((3 << 26) | 20187)
	if !ok || !factory.Alive || !factory.IsMapObject || pveNPCTemplateID(factory) != 5019 {
		return
	}
	mr, hasMR := pveActorMapRect(factory)
	if !hasMR || mr != factoryRect {
		return
	}
	outletPt := geometry.Point{X: float64(outlet.X), Y: float64(outlet.Y)}
	sourcePt := geometry.Point{X: float64(source.X), Y: float64(source.Y)}
	if !a.Map.CanWalkTo(outletPt) || a.Map.ClampTankPosition(outletPt) != outlet {
		return
	}
	if _, hit := a.Map.WallContact(outletPt, outletPt, 35.999, nil, false); hit {
		return
	}
	if _, hit := a.Map.WallContact(sourcePt, outletPt, 35.999, []geometry.Rect{factoryRect}, false); hit {
		return
	}
	if _, hit := geometry.RectContact(sourcePt, outletPt, a.WaterWallRects(nowMS), 35.999); hit {
		return
	}
	actor.Position = outlet
	actor.Spawn = outlet
}

func pveFactoryExit(a *arena.Arena, md *PvEMapData, actor *arena.TankActor, beh *FullPvENpcBehavior, rec PvESpawnRecord, nowMS int64) {
	if a.MapID == 505 {
		pveFactory505Exit(a, md, actor, beh, rec, nowMS)
		return
	}
	spec, ok := pveCh5FactoryExits[[2]int{a.MapID, rec.Point}]
	if !ok || actor.Camp != 0 || actor.Speed(a, nowMS) <= 0 ||
		beh.PvEStationary || beh.PvEFlying || beh.PvETrap || beh.PvEHostage ||
		(geometry.IntPoint{X: rec.Position[0], Y: rec.Position[1]}) != spec.Pos ||
		a.Map == nil || a.Map.CanWalkTo(geometry.Point{X: float64(spec.Pos.X), Y: float64(spec.Pos.Y)}) {
		return
	}
	factory, ok := a.Actor((3 << 26) | spec.Instance)
	if !ok || !factory.Alive || !factory.IsMapObject || pveNPCTemplateID(factory) != 5019 {
		return
	}
	dest := pveAdvancePatrolEdge(a, md, actor, beh, nowMS)
	if len(beh.RouteQueue) > 0 && a.Map.CanWalkTo(geometry.Point{X: float64(dest.X), Y: float64(dest.Y)}) {
		actor.Position = dest
		actor.Spawn = dest
	}
}

// =============================================================================
// 10. Full PvE NPC Behavior (server/domain/modes/pve_npc.py)
// =============================================================================

// FullPvENpcBehavior implements arena.TankBehavior for full Chapters 1-5 PvE NPCs.
type FullPvENpcBehavior struct {
	arena.RoboBehavior
	Point               int
	PvERule             int
	PvELoop             bool
	PvERemaining        int
	PvELogic            int
	PvEUnscored         bool
	PvEHostage          bool
	PvEFlying           bool
	PvEStationary       bool
	PvETrap             bool
	PvEExploded         bool
	PvEArmorConstant    *apd.Decimal
	PvEDamageMultiplier *apd.Decimal
	ShotSkill           int
	PvEFireRange        int
	PvECount            int
	PvEBreakMS          int64 `arena:"non_deadline"`
	PvEScatter          bool
	TurretNextShotAt    arena.Deadline
	NoticeAt            arena.Deadline
	RepathAt            arena.Deadline
	Goal                *geometry.IntPoint
	Path                []geometry.IntPoint
	PvEPatrolling       bool
	PvEPathGoal         *geometry.IntPoint
	RadiationHits       map[int]int64
	Controller          *Chapter1To5Controller
}

// NewFullPvENpcBehavior creates a FullPvENpcBehavior and computes its balanced stats row.
func NewFullPvENpcBehavior(
	a *arena.Arena,
	ctrl *Chapter1To5Controller,
	templateID, point, rule, remaining, logic, camp int,
	loop, unscored bool,
) (*FullPvENpcBehavior, gamedata.Row, error) {
	var cat *gamedata.Catalog
	var dc *pycompat.DecimalContext
	if a != nil {
		cat = a.Catalog
		dc = a.DecCtx
	}
	if dc == nil {
		dc = pycompat.NewDecimalContext()
	}
	var profile *PvEBalanceProfile
	if ctrl != nil {
		profile = ctrl.Profile
	}
	stats := gamedata.Row{
		"iHp": "1000", "iAttack": "100", "iEgAtk": "100",
		"iArmor": "0", "iEgArmor": "0", "iCentesis": "0", "iEgCtsis": "0",
		"iSpeed": "0", "iFireInterv": "1000", "nFireRange": "0", "iMp": "0",
	}
	var npcRow, armsRow gamedata.Row
	if cat != nil {
		if r, err := cat.TableRowRef("AINpcTemplate_table.xml", map[string]string{"nTemplateId": strconv.Itoa(templateID)}); err == nil {
			npcRow = r
			if ar, err2 := cat.TableRowRef("AINpcArmsTemplate_table.xml", map[string]string{"nTemplateId": r["nArmsId"]}); err2 == nil {
				armsRow = ar
			}
		}
		if balStats, err := PvENpcStats(dc, cat, profile, templateID, camp); err == nil {
			for k, v := range balStats {
				stats[k] = v
			}
		}
	}
	armorConst, _ := PvEArmorConstant(cat, profile, templateID)
	dmgMult := PvEEnemyMultiplier(cat, profile, templateID, "enemy_damage_multiplier", camp)

	spdStr := armsRow["iSpeed"]
	if spdStr == "" {
		spdStr = "0"
	}
	intervStr := armsRow["iFireInterv"]
	if intervStr == "" {
		intervStr = "1000"
	}
	fireRangeStr := armsRow["iFireRange"]
	if armsRow["nSkillId"] == "1000009" {
		fireRangeStr = "360"
	} else if fireRangeStr == "" {
		fireRangeStr = "0"
	}
	stats["iSpeed"] = spdStr
	stats["iFireInterv"] = intervStr
	stats["nFireRange"] = fireRangeStr
	stats["iMp"] = "0"
	if npcRow != nil && npcRow["szName"] != "" {
		stats["szName"] = npcRow["szName"]
	}

	shotSkill := 0
	if armsRow["nSkillId"] != "" {
		shotSkill, _ = strconv.Atoi(armsRow["nSkillId"])
	}
	switch templateID {
	case 261:
		shotSkill = 304100
	case 263:
		shotSkill = 363100
	case 264:
		shotSkill = 301100
	}

	mapID := 0
	if a != nil {
		mapID = a.MapID
	}
	hostage := false
	flying := false
	stationary := false
	trap := false

	switch templateID {
	case 265, 266, 409, 414, 415, 612, 613:
		hostage = true
	}
	switch templateID {
	case 260, 626, 633, 413:
		flying = true
	}
	switch templateID {
	case 224, 265, 409, 414, 415, 416, 605, 610, 612, 613, 632, 410, 411, 419, 420:
		stationary = true
	}

	ch := ChapterForMap(mapID)
	spdInt, _ := strconv.Atoi(spdStr)
	if ch == 3 {
		switch templateID {
		case 1409, 1414, 353, 342:
			hostage = true
		}
		flying = templateID == 311 || templateID == 312 || templateID == 313 || templateID == 1436
		stationary = spdInt <= 0 || hostage || templateID == 1416
	} else if ch == 4 {
		switch templateID {
		case 1350, 1351, 1353, 2612, 2613, 2673, 2676:
			hostage = true
		}
		switch templateID {
		case 1350, 1351, 2612, 2613, 2673, 2676:
			trap = true
		}
		switch templateID {
		case 1331, 2635, 2609, 2610:
			flying = true
		}
		stationary = spdInt <= 0 || templateID == 1353 || templateID == 2612 || templateID == 2613
	} else if ch >= 5 {
		if hpCoef := armsRow["fHpCoef"]; hpCoef != "" {
			if d, err := pycompat.ParseDecimal(hpCoef); err == nil && d.Cmp(pycompat.DecimalFromInt(0)) < 0 {
				hostage = true
			}
		}
		switch templateID {
		case 517, 518, 519, 520, 524, 525, 526, 567:
			trap = true
		}
		stationary = spdInt <= 0 || templateID == 522
	}
	if hostage {
		stats["iHp"] = "1"
	}

	nFireRange, _ := strconv.Atoi(fireRangeStr)
	skillRange := 0
	if cat != nil && shotSkill > 0 {
		if skRow, err := cat.TableRowRef("SkillTemplate_table.xml", map[string]string{"nId": strconv.Itoa(shotSkill)}); err == nil {
			skillRange, _ = strconv.Atoi(skRow["iRange"])
		}
	}
	pveFireRange := min(nFireRange, skillRange)
	switch shotSkill {
	case 1000034, 1000062, 1000088, 1000103, 1000105, 1000117, 1000118, 1000119, 1000123, 1000128, 1000133, 1000151, 1000122:
		pveFireRange, _ = strconv.Atoi(armsRow["iFireRange"])
	case 1000054:
		pveFireRange = 480
	case 1000057:
		pveFireRange = 216
	case 1000060, 1000061:
		pveFireRange = 600
	}
	if ch == 5 && shotSkill == 1000040 {
		pveFireRange = 96
	}
	if ch == 5 && (templateID == 502 || templateID == 552) {
		pveFireRange = 100
	}

	pveCount := 1
	if c, err := strconv.Atoi(armsRow["iFireCount"]); err == nil && c > 0 {
		pveCount = c
	}
	pveBreak, _ := strconv.ParseInt(armsRow["iFireBreak"], 10, 64)
	pveScatter := armsRow["iBuffId1"] == "30107"

	robo := arena.NewRoboBehavior(templateID)
	robo.InitialRoutePoint = point
	beh := &FullPvENpcBehavior{
		RoboBehavior:        *robo,
		Point:               point,
		PvERule:             rule,
		PvELoop:             loop,
		PvERemaining:        remaining,
		PvELogic:            logic,
		PvEUnscored:         unscored,
		PvEHostage:          hostage,
		PvEFlying:           flying,
		PvEStationary:       stationary,
		PvETrap:             trap,
		PvEArmorConstant:    armorConst,
		PvEDamageMultiplier: dmgMult,
		ShotSkill:           shotSkill,
		PvEFireRange:        pveFireRange,
		PvECount:            pveCount,
		PvEBreakMS:          pveBreak,
		PvEScatter:          pveScatter,
		Controller:          ctrl,
	}
	beh.RoutePoint = point
	return beh, stats, nil
}

// RegisterDeadlines registers all deadlines on FullPvENpcBehavior.
func (b *FullPvENpcBehavior) RegisterDeadlines(reg *arena.DeadlineRegistry) {
	if b == nil || reg == nil {
		return
	}
	reg.Register(&b.NextShot, &b.TurretNextShotAt, &b.NoticeAt, &b.RepathAt)
}

func (b *FullPvENpcBehavior) OnSpawn(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	b.RegisterDeadlines(a.Deadlines)
	b.RoboBehavior.OnSpawn(a, self, nowMS)
}

func (b *FullPvENpcBehavior) SyncSpeed(_ *arena.Arena, _ *arena.TankActor, _ int64) {}

func (b *FullPvENpcBehavior) CCImmune(a *arena.Arena, self *arena.TankActor, slow bool, nowMS int64) bool {
	return b.PvEHostage || b.RoboBehavior.CCImmune(a, self, slow, nowMS)
}

func (b *FullPvENpcBehavior) RejectBuff(a *arena.Arena, self *arena.TankActor, spec arena.BuffSpec, nowMS int64) bool {
	return b.PvEHostage || b.RoboBehavior.RejectBuff(a, self, spec, nowMS)
}

func (b *FullPvENpcBehavior) DamageImmune(a *arena.Arena, self *arena.TankActor, src *arena.TankActor, opts arena.DamageOptions, nowMS int64) bool {
	return b.PvEHostage || self.HasBuff(251, nowMS) || self.HasBuff(50350, nowMS) || b.RoboBehavior.DamageImmune(a, self, src, opts, nowMS)
}

func (b *FullPvENpcBehavior) DamageBonus(a *arena.Arena, self *arena.TankActor, target *arena.TankActor, opts arena.DamageOptions, nowMS int64) *apd.Decimal {
	base := b.RoboBehavior.DamageBonus(a, self, target, opts, nowMS)
	if base == nil {
		base = pycompat.DecimalFromInt(1)
	}
	if b.PvEDamageMultiplier == nil {
		return base
	}
	return pveDecMul(a.DecCtx, base, b.PvEDamageMultiplier)
}

func (b *FullPvENpcBehavior) AttrBonus(a *arena.Arena, self *arena.TankActor, attr int, nowMS int64) *apd.Decimal {
	val := b.RoboBehavior.AttrBonus(a, self, attr, nowMS)
	if val == nil {
		val = pycompat.DecimalFromInt(0)
	}
	if attr == 4 && self.HasBuff(252, nowMS) {
		val = pveDecSub(a.DecCtx, val, pycompat.DecimalFromInt(100))
	}
	return val
}

func (b *FullPvENpcBehavior) CommitHP(a *arena.Arena, self *arena.TankActor, beforeHP, nextHP *apd.Decimal, src *arena.TankActor, nowMS int64) {
	if b.PvEHostage {
		return
	}
	zero := pycompat.DecimalFromInt(0)
	if self.Alive && nextHP.Cmp(zero) <= 0 && b.ShotSkill == 1000062 &&
		b.TemplateID != 502 && b.TemplateID != 552 && !b.PvEExploded {
		pveExplode(a, self, b, nowMS)
		return
	}
	b.RoboBehavior.CommitHP(a, self, beforeHP, nextHP, src, nowMS)
	if beforeHP.Cmp(zero) > 0 && !self.Alive {
		a.QueueSceneUpdate().Removed = append(a.QueueSceneUpdate().Removed, uint32(self.ID))
	}
}

func (b *FullPvENpcBehavior) Cast(a *arena.Arena, self *arena.TankActor, req arena.CastRequest, nowMS int64) bool {
	if b.PvEHostage || b.ShotSkill == 0 {
		return false
	}
	if req.Slot != 0 || !self.Alive || self.Blocked(a, "attack", nowMS) || self.SkillSealed(a, 0, nowMS) ||
		nowMS < self.CooldownEnd(0) || (req.Start == req.Dest && b.ShotSkill != 1000034 && b.ShotSkill != 1000062) {
		return false
	}
	if pveIsSupportSkill(b.ShotSkill) {
		return pveCastSupport(a, self, b, nowMS)
	}
	if b.TemplateID == 1120 {
		self.SetCooldown(0, b.ShotSkill, nowMS+4000)
		gen := self.Generation
		for _, off := range []int64{1000, 2000} {
			a.Queue(nowMS+off, func(ar *arena.Arena, ts int64) {
				b.fireBurst(ar, self, gen, req.TargetID, ts)
			})
		}
	} else if a.MapID != 201 {
		cd := int64(max(0, b.PvECount-1))*b.PvEBreakMS + self.FireIntervalMS(a, nowMS)
		self.SetCooldown(0, b.ShotSkill, nowMS+cd)
		gen := self.Generation
		for i := 1; i < b.PvECount; i++ {
			a.Queue(nowMS+int64(i)*b.PvEBreakMS, func(ar *arena.Arena, ts int64) {
				b.fireBurst(ar, self, gen, req.TargetID, ts)
			})
		}
	} else {
		self.SetCooldown(0, b.ShotSkill, nowMS+self.FireIntervalMS(a, nowMS))
	}
	var tgt *arena.TankActor
	if req.TargetID != 0 {
		tgt, _ = a.Actor(req.TargetID)
	}
	return pveShot(a, self, b, req.Dest, nowMS, tgt)
}

func (b *FullPvENpcBehavior) fireBurst(a *arena.Arena, self *arena.TankActor, gen, targetID int, nowMS int64) {
	if gen != self.Generation || !self.Alive || self.Blocked(a, "attack", nowMS) || self.SkillSealed(a, 0, nowMS) {
		return
	}
	tgt, ok := a.Actor(targetID)
	if !ok || !pveObservable(a, self, tgt, nowMS, float64(b.PvEFireRange)) {
		return
	}
	dest := tgt.PositionAt(nowMS)
	pveShot(a, self, b, geometry.IntPoint{X: int(pycompat.Round(dest.X)), Y: int(pycompat.Round(dest.Y))}, nowMS, tgt)
}

func (b *FullPvENpcBehavior) OnBulletHit(a *arena.Arena, self *arena.TankActor, target *arena.TankActor, proj *arena.FlightProjectile, out arena.HitOutcome, nowMS int64) {
	pveShotsOnHit(a, self, target, proj, nowMS)
}

func (b *FullPvENpcBehavior) HandleFlight(a *arena.Arena, self *arena.TankActor, proj *arena.FlightProjectile, nowMS int64) bool {
	if proj.Tag == "pve_transport" && b.Controller != nil {
		return pveTransportFlightStep(a, b.Controller, self, b, proj, nowMS)
	}
	if proj.Tag == "pve_lob" {
		return pveLobStep(a, self, b, proj, nowMS)
	}
	if proj.TargetID != 0 && (proj.SkillTemplate == 1000015 || proj.SkillTemplate == 1000025 || proj.SkillTemplate == 1000026) {
		tgt, ok := a.Actor(proj.TargetID)
		if !ok || tgt.Generation != proj.TargetGeneration || !arena.MissileTargetPresent(a, tgt, nowMS) {
			a.QueueSceneUpdate().ExpiredBullets = append(a.QueueSceneUpdate().ExpiredBullets, proj.ID)
			a.UnregisterProjectile(proj.ID)
			return true
		}
		proj.Finish.Set(nowMS + 480)
	}
	return false
}

// Update is a no-op here because Chapter1To5Controller drives PvE NPC AI in deterministic order.
func (b *FullPvENpcBehavior) Update(_ *arena.Arena, _ *arena.TankActor, _ int64) {}

func pveIsHostage(actor *arena.TankActor) bool {
	if beh, ok := actor.Behavior.(*FullPvENpcBehavior); ok {
		return beh.PvEHostage
	}
	return false
}

func pveTargetArmorConstant(target *arena.TankActor) *apd.Decimal {
	if beh, ok := target.Behavior.(*FullPvENpcBehavior); ok && beh.PvEArmorConstant != nil {
		return beh.PvEArmorConstant
	}
	return nil
}

func pveActorMapRect(actor *arena.TankActor) (geometry.Rect, bool) {
	if mp, ok := actor.Behavior.(interface{ CollisionRect() (geometry.Rect, bool) }); ok {
		return mp.CollisionRect()
	}
	return geometry.Rect{}, false
}

// =============================================================================
// 11. Chapters 1-5 Controller (pve_chapter1.py .. pve_chapter5.py)
// =============================================================================

var (
	ch1Stages = map[int][]int{
		204: {1, 2, 3, 5, 6, 7, 8},
		205: {1, 3, 4, 5},
		203: {1, 2, 3},
		206: {1, 2, 3, 4, 5},
	}
	ch2Stages = map[int][]int{
		401: {1, 2, 3, 4, 5},
		402: {1, 2, 3, 4, 5},
		403: {1, 2, 3, 4},
	}
	ch2Bosses   = map[int]int{211: 614, 212: 625, 213: 633, 401: 413, 403: 422}
	ch2Switches = map[int]map[int]int{
		402: {67: 3},
		403: {63: 2, 62: 3, 61: 4, 68: 65},
	}
	ch3Stages = map[int][]int{
		404: {1, 2, 3, 4, 5, 6},
		405: {1, 2, 3, 4, 5},
		406: {1, 2, 3, 4},
	}
	ch3Goals = map[int]map[int]int{
		405: {1437: 2},
		406: {1430: 1},
		301: {322: 4},
		302: {346: 4},
		303: {347: 1, 359: 1},
	}
	ch4Stages    = map[int][]int{701: {1, 2, 3, 4, 5}, 702: {1, 2, 3, 4}, 703: {1, 2}}
	ch4Bosses    = map[int]int{304: 1331, 306: 1332, 702: 2641, 703: 2610}
	ch4Tanks305  = map[int]bool{1321: true, 1322: true, 1323: true, 1324: true}
	ch4Fact305   = []int{33, 34, 35, 36}
	ch5Stages    = map[int]int{501: 6, 502: 7, 503: 6}
	ch5Bosses    = map[int]int{503: 515, 506: 566}
	ch5Lasers    = map[int]geometry.IntPoint{524: {X: 0, Y: 360}, 525: {X: -360, Y: 0}, 526: {X: 360, Y: 0}}
	ch5Crossings = map[int][2]geometry.IntPoint{
		501: {{X: 588, Y: 1548}, {X: 540, Y: 1500}},
		502: {{X: 1116, Y: 900}, {X: 1092, Y: 828}},
	}
)

// PvEChapterSpawnEvent represents a scheduled NPC spawn inside Chapters 1-5.
type PvEChapterSpawnEvent struct {
	Rule       int
	Template   int
	Remaining  int
	Loop       bool
	SpawnDueAt arena.Deadline
}

// Chapter1To5Controller manages PvE progression for Chapters 1-5 (excluding 201 ambush which lives in PvEState).
type Chapter1To5Controller struct {
	State            *PvEState
	Profile          *PvEBalanceProfile
	MapData          *PvEMapData
	Chapter          int
	Started          bool
	Stage            int
	ActiveRules      map[int]bool
	StoppedRules     map[int]bool
	ZoneDone         map[int]bool
	DisabledZones    map[int]bool
	OpenDoors        map[int]bool
	Rescued          map[int]bool
	RuleKills        map[int]int
	GoalKills        map[int]int
	ClaimedGuns      map[int]bool
	Switches         map[int]bool
	BossKills        int
	BossDead         bool
	Bridge           bool
	LaserDisabled    bool
	AlliesCalled     bool
	AtExit           bool
	CrossingLatched  bool
	Spawns           []*PvEChapterSpawnEvent
	Hazards          []*PvEHazardRecord
	TransportLatches map[int]*PvETransportTargetState
}

// NewChapter1To5Controller initializes a Chapter1To5Controller for the arena's map.
func NewChapter1To5Controller(a *arena.Arena, state *PvEState, profile *PvEBalanceProfile) *Chapter1To5Controller {
	ch := ChapterForMap(a.MapID)
	if ch == 0 {
		ch = 1
	}
	md := LoadPvEMapData(a.Catalog, a.MapID)
	ctrl := &Chapter1To5Controller{
		State:            state,
		Profile:          profile,
		MapData:          md,
		Chapter:          ch,
		ActiveRules:      make(map[int]bool),
		StoppedRules:     make(map[int]bool),
		ZoneDone:         make(map[int]bool),
		DisabledZones:    make(map[int]bool),
		OpenDoors:        make(map[int]bool),
		Rescued:          make(map[int]bool),
		RuleKills:        make(map[int]int),
		GoalKills:        make(map[int]int),
		ClaimedGuns:      make(map[int]bool),
		Switches:         make(map[int]bool),
		TransportLatches: make(map[int]*PvETransportTargetState),
	}
	ctrl.computeDamageTotal(a)
	return ctrl
}

// RegisterDeadlines registers all dynamic deadlines owned by the controller.
func (c *Chapter1To5Controller) RegisterDeadlines(reg *arena.DeadlineRegistry) {
	if c == nil || reg == nil {
		return
	}
	for _, sp := range c.Spawns {
		reg.Register(&sp.SpawnDueAt)
	}
	for _, hz := range c.Hazards {
		reg.Register(&hz.End)
	}
	for _, tl := range c.TransportLatches {
		reg.Register(&tl.PortalSafeUntil)
	}
}

// BombGuard returns a predicate suitable for arena.InstallMapObjectsWithBombGuard.
func (c *Chapter1To5Controller) BombGuard(a *arena.Arena) func(def geometry.MapNPC) bool {
	return func(def geometry.MapNPC) bool {
		return PvEBombPuzzleProtected(a, c.MapData, c.Profile, def)
	}
}

func (c *Chapter1To5Controller) isDecor(tpl int) bool {
	switch c.Chapter {
	case 1:
		return tpl == 255 || tpl == 265 || tpl == 266
	case 2:
		switch tpl {
		case 409, 414, 415, 416, 440, 612, 613:
			return true
		}
	case 3:
		switch tpl {
		case 1409, 1414, 1416, 1440, 353, 342:
			return true
		}
	case 4:
		switch tpl {
		case 1350, 1351, 1353, 2612, 2613, 2673, 2676:
			return true
		}
	case 5:
		switch tpl {
		case 517, 518, 519, 520, 522, 524, 525, 526, 527, 567, 578:
			return true
		}
	}
	return false
}

func (c *Chapter1To5Controller) isObjective(mapID int, rec PvESpawnRecord, tpl int) bool {
	switch c.Chapter {
	case 1:
		stages := ch1Stages[mapID]
		inStage := false
		for _, s := range stages {
			if s == rec.Wave {
				inStage = true
				break
			}
		}
		finite := (inStage && rec.Camp == 0 && rec.Repeat >= 0) || (mapID == 205 && rec.Wave == 0)
		return finite && tpl != 255 && tpl != 265 && tpl != 266
	case 2:
		return rec.Camp == 0 && rec.Repeat >= 0 && !c.isDecor(tpl)
	case 3:
		return rec.Camp != 1 && rec.Repeat >= 0 && !c.isDecor(tpl) &&
			(rec.Camp == 0 || (rec.Map == 405 && (tpl == 1408 || tpl == 1421 || tpl == 1437)))
	case 4:
		if rec.Map == 703 && rec.Point == 105 {
			return false
		}
		if rec.Map == 305 {
			return rec.Repeat == 0 && ch4Tanks305[tpl]
		}
		return rec.Camp == 0 && rec.Repeat >= 0 && !c.isDecor(tpl)
	case 5:
		if (rec.Map == 502 && rec.Point == 33) || (rec.Map == 503 && rec.Point == 15) {
			return false
		}
		return rec.Camp == 0 && rec.Repeat >= 0 && !c.isDecor(tpl)
	}
	return false
}

func (c *Chapter1To5Controller) computeDamageTotal(a *arena.Arena) {
	if c.State == nil || c.MapData == nil {
		return
	}
	total := pycompat.DecimalFromInt(0)
	for _, rec := range c.MapData.PvESpawns {
		for _, tpl := range rec.Templates {
			if !c.isObjective(a.MapID, rec, tpl) {
				continue
			}
			hp, err := PvEHPFor(a.DecCtx, a.Catalog, c.Profile, tpl, 0)
			if err != nil {
				continue
			}
			rep := pveDecMul(a.DecCtx, hp, pycompat.DecimalFromInt(int64(rec.Repeat+1)))
			total = pveDecAdd(a.DecCtx, total, rep)
		}
	}
	ceilTotal, _ := a.DecCtx.CeilInt64(total)
	c.State.DamageTotal = ceilTotal
}

func (c *Chapter1To5Controller) schedule(a *arena.Arena, rec PvESpawnRecord, nowMS int64, loopOverride *bool, delayOverride *int, triggered bool) {
	if c.Chapter == 4 && rec.Map == 703 && rec.Point == 105 {
		return
	}
	if c.ActiveRules[rec.Index] || c.StoppedRules[rec.Index] {
		return
	}
	c.ActiveRules[rec.Index] = true
	for n, tpl := range rec.Templates {
		if (c.Chapter == 1 && tpl == 255) ||
			(c.Chapter == 2 && tpl == 440) ||
			(c.Chapter == 3 && tpl == 1440) ||
			(c.Chapter == 4 && tpl == 2613) ||
			(c.Chapter == 5 && tpl == 578) {
			continue
		}
		delay := max(0, rec.Delay)
		if delayOverride != nil {
			delay = *delayOverride
		} else if c.Chapter == 3 && triggered && a.MapID == 406 && rec.Delay < -1 {
			delay = -rec.Delay
		} else if c.Chapter == 5 && a.MapID >= 504 && rec.Delay < 0 {
			delay = -rec.Delay
		}
		isDecor := c.isDecor(tpl)
		rem := rec.Repeat
		if isDecor {
			rem = 0
		}
		loop := !isDecor && rec.Repeat < 0
		if loopOverride != nil {
			loop = *loopOverride
		}
		ev := &PvEChapterSpawnEvent{
			Rule:      rec.Index,
			Template:  tpl,
			Remaining: rem,
			Loop:      loop,
		}
		ev.SpawnDueAt.Set(nowMS + int64(delay+n*max(1, rec.Interval))*1000)
		a.RegisterDeadline(&ev.SpawnDueAt)
		c.Spawns = append(c.Spawns, ev)
	}
}

func (c *Chapter1To5Controller) stopPoints(points map[int]bool, recordStopped bool) {
	ids := make(map[int]bool)
	for _, r := range c.MapData.PvESpawns {
		if points[r.Point] {
			ids[r.Index] = true
			if recordStopped {
				c.StoppedRules[r.Index] = true
			}
		}
	}
	for id := range ids {
		delete(c.ActiveRules, id)
	}
	rem := make([]*PvEChapterSpawnEvent, 0, len(c.Spawns))
	for _, s := range c.Spawns {
		if !ids[s.Rule] {
			rem = append(rem, s)
		}
	}
	c.Spawns = rem
}

func (c *Chapter1To5Controller) openedBarrierRects(a *arena.Arena) []geometry.Rect {
	if c == nil || a == nil || a.Map == nil || a.Map.Data == nil || len(c.OpenDoors) == 0 {
		return nil
	}
	var rects []geometry.Rect
	for _, b := range a.Map.Data.PVEBarriers {
		if c.OpenDoors[b.Point] {
			rects = append(rects, b.Rect)
		}
	}
	return rects
}

// RemoveObjects removes static map objects by instance ID and rebuilds battle map geometry.
func (c *Chapter1To5Controller) RemoveObjects(a *arena.Arena, instances []int, nowMS int64) {
	changed := false
	for _, inst := range instances {
		obj, ok := a.Actor((3 << 26) | inst)
		if ok && obj.Alive {
			obj.HP = pycompat.DecimalFromInt(0)
			obj.Alive = false
			a.QueueSceneUpdate().Removed = append(a.QueueSceneUpdate().Removed, uint32(obj.ID))
			changed = true
		}
	}
	if changed {
		arena.RebuildMapGeometry(a, c.openedBarrierRects(a)...)
	}
}

func (c *Chapter1To5Controller) runScripts(a *arena.Arena, scripts []PvEScript, nowMS int64) {
	for _, sc := range scripts {
		switch sc.Kind {
		case 3:
			if c.Chapter == 5 {
				c.DisabledZones[sc.Arg] = true
			}
		case 4:
			c.RemoveObjects(a, []int{sc.Arg}, nowMS)
		case 5:
			c.stopPoints(map[int]bool{sc.Arg: true}, c.Chapter >= 4)
		case 7:
			for _, rec := range c.MapData.PvESpawns {
				if rec.Point != sc.Arg || rec.Delay >= 0 {
					continue
				}
				if c.Chapter == 1 {
					if rec.Wave == 0 {
						loopTrue := true
						zero := 0
						c.schedule(a, rec, nowMS, &loopTrue, &zero, true)
					}
					continue
				}
				if c.Chapter == 3 && rec.Camp == 1 {
					has1432 := false
					for _, t := range rec.Templates {
						if t == 1432 {
							has1432 = true
							break
						}
					}
					if has1432 {
						continue
					}
				}
				if rec.Wave != 0 && rec.Wave != c.Stage {
					if c.Chapter != 3 {
						continue
					}
					if _, ok := ch3Stages[a.MapID]; ok {
						continue
					}
				}
				c.schedule(a, rec, nowMS, nil, nil, true)
			}
		}
	}
}

// OnObjectDestroyed handles destroyed map objects' pve_scripts.
func (c *Chapter1To5Controller) OnObjectDestroyed(a *arena.Arena, obj *arena.TankActor, nowMS int64) {
	if c == nil || obj == nil || c.MapData == nil {
		return
	}
	for _, npc := range c.MapData.NPCs {
		if ((3 << 26) | npc.Instance) == obj.ID {
			c.runScripts(a, npc.PvEScripts, nowMS)
			break
		}
	}
}

func (c *Chapter1To5Controller) enterStage(a *arena.Arena, wave int, nowMS int64) {
	old := c.Stage
	c.Stage = wave
	if c.Chapter == 2 {
		looping := make(map[int]bool)
		for _, s := range c.Spawns {
			if s.Loop {
				looping[s.Rule] = true
			}
		}
		for _, act := range a.ActorsInOrder() {
			if beh, ok := act.Behavior.(*FullPvENpcBehavior); ok && beh.PvELoop {
				looping[beh.PvERule] = true
			}
		}
		for id := range looping {
			delete(c.ActiveRules, id)
		}
		rem := make([]*PvEChapterSpawnEvent, 0, len(c.Spawns))
		for _, s := range c.Spawns {
			if !looping[s.Rule] {
				rem = append(rem, s)
			}
		}
		c.Spawns = rem
	} else if c.Chapter >= 3 && old != 0 {
		pts := make(map[int]bool)
		for _, rec := range c.MapData.PvESpawns {
			if rec.Wave == old && rec.Repeat < 0 {
				pts[rec.Point] = true
			}
		}
		if len(pts) > 0 {
			c.stopPoints(pts, c.Chapter >= 4)
		}
	}
	for _, rec := range c.MapData.PvESpawns {
		if rec.Wave != wave {
			continue
		}
		if c.Chapter == 1 && a.MapID == 205 && wave == 4 {
			continue
		}
		if c.Chapter >= 2 && rec.Delay < 0 {
			continue
		}
		c.schedule(a, rec, nowMS, nil, nil, false)
	}
	for _, w := range c.MapData.PvEWaves {
		if w.Fields == wave {
			c.runScripts(a, w.Scripts, nowMS)
		}
	}
	if c.Chapter == 1 && a.MapID == 203 && wave == 3 {
		for _, rec := range c.MapData.PvESpawns {
			if rec.Point == 27 || rec.Point == 30 {
				loopTrue := true
				zero := 0
				c.schedule(a, rec, nowMS, &loopTrue, &zero, false)
			}
		}
	}
	if c.Chapter == 5 {
		for idx := range c.ZoneDone {
			if idx >= 0 && idx < len(c.MapData.PvEZones) {
				z := c.MapData.PvEZones[idx]
				if !c.DisabledZones[z.Fields[0]] {
					c.runScripts(a, z.Scripts, nowMS)
				}
			}
		}
	}
}

func pveSwitchEndPosition(md *PvEMapData, rec PvESpawnRecord) geometry.IntPoint {
	pos := geometry.IntPoint{X: rec.Position[0], Y: rec.Position[1]}
	if md == nil {
		return pos
	}
	var graph *PvELogicGroup
	for i := range md.PvELogics {
		if md.PvELogics[i].ID == rec.Logic {
			graph = &md.PvELogics[i]
			break
		}
	}
	if graph == nil {
		return pos
	}
	visited := map[int]bool{rec.Point: true}
	cur := rec.Point
	for {
		var node *PvELogicNode
		for i := range graph.Points {
			if graph.Points[i].ID == cur {
				node = &graph.Points[i]
				break
			}
		}
		if node == nil || len(node.Next) == 0 {
			break
		}
		nxt := 0
		for _, cand := range node.Next {
			if !visited[cand] {
				nxt = cand
				break
			}
		}
		if nxt == 0 {
			break
		}
		visited[nxt] = true
		for i := range md.PvEPaths {
			e := &md.PvEPaths[i]
			if len(e.Points) == 0 {
				continue
			}
			if e.Ends[0] == cur && e.Ends[1] == nxt {
				last := e.Points[len(e.Points)-1]
				pos = geometry.IntPoint{X: last[0], Y: last[1]}
				break
			}
			if e.Ends[1] == cur && e.Ends[0] == nxt {
				first := e.Points[0]
				pos = geometry.IntPoint{X: first[0], Y: first[1]}
				break
			}
		}
		cur = nxt
	}
	return pos
}

func (c *Chapter1To5Controller) switchDoorForPoint(mapID, point int) (int, bool) {
	if c.Chapter == 2 {
		door, ok := ch2Switches[mapID][point]
		return door, ok
	}
	if c.Chapter == 3 && mapID == 406 && point == 51 {
		return 48, true
	}
	return 0, false
}

func (c *Chapter1To5Controller) openSwitchDoor(a *arena.Arena, door int) {
	if c.OpenDoors[door] {
		return
	}
	c.OpenDoors[door] = true
	arena.RebuildMapGeometry(a, c.openedBarrierRects(a)...)
	for _, act := range a.ActorsInOrder() {
		if beh, ok := act.Behavior.(*FullPvENpcBehavior); ok && act.Alive &&
			(beh.TemplateID == 414 || beh.TemplateID == 415 || beh.TemplateID == 1414) && beh.Point == door {
			c.removeActor(a, act)
		}
	}
	rem := make([]*PvEChapterSpawnEvent, 0, len(c.Spawns))
	for _, s := range c.Spawns {
		if !((s.Template == 414 || s.Template == 415 || s.Template == 1414) &&
			s.Rule >= 0 && s.Rule < len(c.MapData.PvESpawns) && c.MapData.PvESpawns[s.Rule].Point == door) {
			rem = append(rem, s)
		}
	}
	c.Spawns = rem
}

func (c *Chapter1To5Controller) spawnEvent(a *arena.Arena, ev *PvEChapterSpawnEvent, nowMS int64) {
	if ev.Rule < 0 || ev.Rule >= len(c.MapData.PvESpawns) {
		return
	}
	rec := c.MapData.PvESpawns[ev.Rule]
	tpl := ev.Template
	if (tpl == 414 || tpl == 415 || tpl == 1414) && c.OpenDoors[rec.Point] {
		return
	}
	if (c.Chapter == 2 && tpl == 416) || (c.Chapter == 3 && tpl == 1416) {
		if door, ok := c.switchDoorForPoint(a.MapID, rec.Point); ok && c.OpenDoors[door] {
			return
		}
	}
	camp := rec.Camp
	if c.Chapter == 1 && (tpl == 265 || tpl == 266 || tpl == 261 || tpl == 263 || tpl == 264) {
		camp = 1
	}
	unscored := !c.isObjective(a.MapID, rec, tpl)
	if c.Chapter == 1 {
		unscored = ev.Loop || tpl == 265 || tpl == 266 || tpl == 261 || tpl == 263 || tpl == 264
	}
	pos := geometry.IntPoint{X: rec.Position[0], Y: rec.Position[1]}
	if (c.Chapter == 2 && tpl == 416) || (c.Chapter == 3 && tpl == 1416) {
		pos = pveSwitchEndPosition(c.MapData, rec)
	}
	if c.Chapter == 2 && a.MapID == 213 && tpl == 631 && rec.Point == 4 &&
		pos == (geometry.IntPoint{X: 1188, Y: 2436}) && a.Map != nil &&
		!a.Map.CanWalkTo(geometry.Point{X: 1188, Y: 2436}) &&
		a.Map.CanWalkTo(geometry.Point{X: 1140, Y: 2436}) {
		if _, hit := a.Map.WallContact(geometry.Point{X: 1188, Y: 2436}, geometry.Point{X: 1140, Y: 2436}, 0, nil, false); !hit {
			pos = geometry.IntPoint{X: 1140, Y: 2436}
		}
	}
	beh, stats, err := NewFullPvENpcBehavior(a, c, tpl, rec.Point, rec.Index, ev.Remaining, rec.Logic, camp, ev.Loop, unscored)
	if err != nil {
		return
	}
	id := int(a.NewObjectID(5))
	actor := arena.NewTankActor(arena.TankActorConfig{
		ID:             id,
		Name:           stats["szName"],
		TankID:         10000019,
		TankLevel:      1,
		Camp:           camp,
		IsNPC:          true,
		NPCTemplateID:  tpl,
		Stats:          stats,
		Position:       pos,
		RespawnDelayMS: -1,
		Behavior:       beh,
	})
	actor.InRoom = true
	if c.Chapter == 2 && (tpl == 612 || tpl == 613) {
		beh.TurretNextShotAt.Set(nowMS + 5000)
	} else if c.Chapter == 3 && tpl == 342 {
		beh.TurretNextShotAt.Set(nowMS + 5000)
	} else if c.Chapter == 4 && (tpl == 1350 || tpl == 1351 || tpl == 2612 || tpl == 2673) {
		delay := int64(5000)
		if tpl == 2612 {
			delay = 500
		}
		beh.TurretNextShotAt.Set(nowMS + delay)
	} else if c.Chapter == 5 {
		pveFactoryExit(a, c.MapData, actor, beh, rec, nowMS)
		if _, isLaser := ch5Lasers[tpl]; isLaser {
			beh.TurretNextShotAt.Set(nowMS + 3500)
		}
	}
	a.AddActor(actor, nowMS)
	if c.Chapter == 4 && tpl == 2619 {
		_, _ = actor.ApplyBuff(a, arena.BuffSpec{TemplateID: 50316, SourceID: actor.ID}, nowMS)
	}
	if c.Chapter == 5 {
		if tpl == 514 || tpl == 565 {
			_, _ = actor.ApplyBuff(a, arena.BuffSpec{TemplateID: 30101, SourceID: actor.ID}, nowMS)
			actor.MapShieldHits = 3
		}
		if tpl == 577 {
			c.AlliesCalled = true
		}
	}
}

// OnNPCDeath handles PvE NPC respawn schedules, kill goals, and boss win triggers.
func (c *Chapter1To5Controller) OnNPCDeath(a *arena.Arena, victim *arena.TankActor, nowMS int64) {
	if c == nil || victim == nil || a.Finished() {
		return
	}
	beh, ok := victim.Behavior.(*FullPvENpcBehavior)
	if !ok {
		return
	}
	tpl := beh.TemplateID
	if beh.PvERule < 0 || beh.PvERule >= len(c.MapData.PvESpawns) {
		return
	}
	rec := c.MapData.PvESpawns[beh.PvERule]
	c.RuleKills[rec.Index]++
	isHelper := c.Chapter == 1 && (tpl == 261 || tpl == 263 || tpl == 264)
	if isHelper || (c.ActiveRules[rec.Index] && (beh.PvELoop || beh.PvERemaining > 0)) {
		rem := beh.PvERemaining - 1
		if rem < 0 {
			rem = 0
		}
		delay := int64(max(1, rec.Interval)) * 1000
		if isHelper {
			delay = 3000
		}
		ev := &PvEChapterSpawnEvent{
			Rule:      rec.Index,
			Template:  tpl,
			Remaining: rem,
			Loop:      beh.PvELoop,
		}
		ev.SpawnDueAt.Set(nowMS + delay)
		a.RegisterDeadline(&ev.SpawnDueAt)
		c.Spawns = append(c.Spawns, ev)
	}
	switch c.Chapter {
	case 1:
		if (a.MapID == 203 && tpl == 233) || (a.MapID == 206 && tpl == 226) {
			pts := make(map[int]bool)
			for _, r := range c.MapData.PvESpawns {
				if r.Wave == 0 && r.Camp == 0 {
					pts[r.Point] = true
				}
			}
			c.stopPoints(pts, false)
			c.BossDead = true
		}
	case 2:
		if tpl == 416 {
			if door, ok := c.switchDoorForPoint(a.MapID, rec.Point); ok {
				c.openSwitchDoor(a, door)
			}
		}
		if tpl == ch2Bosses[a.MapID] {
			c.BossKills++
			need := 1
			if a.MapID == 213 {
				need = 2
			}
			if a.MapID != 212 && c.BossKills >= need {
				c.finishWin(a, nowMS)
			}
		}
	case 3:
		if tpl == 1416 {
			if door, ok := c.switchDoorForPoint(a.MapID, rec.Point); ok {
				c.openSwitchDoor(a, door)
			}
		}
		if goals, ok := ch3Goals[a.MapID]; ok {
			if _, inGoal := goals[tpl]; inGoal && !beh.PvELoop {
				c.GoalKills[tpl]++
				allMet := true
				for t, need := range goals {
					if c.GoalKills[t] < need {
						allMet = false
						break
					}
				}
				if allMet {
					c.finishWin(a, nowMS)
				}
			}
		}
	case 4:
		if tpl == ch4Bosses[a.MapID] {
			c.BossKills++
			if a.MapID == 304 || a.MapID == 306 {
				c.finishWin(a, nowMS)
			} else if a.MapID == 702 {
				c.Spawns = nil
				c.ActiveRules = make(map[int]bool)
			}
		}
	case 5:
		if tpl == ch5Bosses[a.MapID] {
			c.finishWin(a, nowMS)
		}
	}
}

// OnPlayerDeath delegates to PvEState.OnPvEPlayerDeath and finishes the arena on 0 lives.
func (c *Chapter1To5Controller) OnPlayerDeath(a *arena.Arena, _ *arena.TankActor, nowMS int64) {
	if c == nil || c.State == nil {
		return
	}
	if c.State.OnPvEPlayerDeath() {
		a.FinishWithWinner(2, nowMS)
	}
}

// RespawnPosition returns the checkpoint respawn position for Chapters 2-5.
func (c *Chapter1To5Controller) RespawnPosition(a *arena.Arena) geometry.IntPoint {
	if c != nil && c.MapData != nil {
		bestPhase := -1
		var bestPos geometry.IntPoint
		for _, r := range c.MapData.PvERespawns {
			if len(r) >= 4 && r[0] == 1 && r[3] <= c.Stage && r[3] > bestPhase {
				bestPhase = r[3]
				bestPos = geometry.IntPoint{X: r[1], Y: r[2]}
			}
		}
		if bestPhase >= 0 {
			return bestPos
		}
	}
	if a != nil && a.Map != nil {
		return a.Map.Spawn(1, 0, false)
	}
	return geometry.IntPoint{}
}

func (c *Chapter1To5Controller) finishWin(a *arena.Arena, nowMS int64) {
	if c.State != nil {
		c.State.Finished = true
		c.State.Winner = 1
	}
	c.Spawns = nil
	c.ActiveRules = make(map[int]bool)
	a.FinishWithWinner(1, nowMS)
}

func pveInsideRect(pos geometry.Point, fields [5]int) bool {
	x, y, w, h := float64(fields[1]), float64(fields[2]), float64(fields[3]), float64(fields[4])
	return pos.X >= x && pos.X <= x+w && pos.Y >= y && pos.Y <= y+h
}

func (c *Chapter1To5Controller) findPlayer(a *arena.Arena) *arena.TankActor {
	for _, act := range a.ActorsInOrder() {
		if !act.IsNPC && !act.IsSummon && act.Camp == 1 {
			return act
		}
	}
	return nil
}

func (c *Chapter1To5Controller) removeActor(a *arena.Arena, actor *arena.TankActor) {
	actor.HP = pycompat.DecimalFromInt(0)
	actor.Alive = false
	actor.InRoom = false
	actor.Motion = nil
	a.QueueSceneUpdate().Removed = append(a.QueueSceneUpdate().Removed, uint32(actor.ID))
}

// Tick advances Chapters 1-5 triggers, spawns, mechanisms, hazards, AI, and win conditions.
func (c *Chapter1To5Controller) Tick(a *arena.Arena, nowMS int64) {
	if c == nil || a == nil || a.Finished() || (c.State != nil && c.State.Finished) {
		return
	}
	if !c.Started {
		c.Started = true
		initWave := 0
		switch c.Chapter {
		case 1:
			initWave = 1
		case 2:
			if _, ok := ch2Stages[a.MapID]; ok {
				initWave = 1
			}
		case 3:
			if _, ok := ch3Stages[a.MapID]; ok {
				initWave = 1
			}
		case 4, 5:
			initWave = 1
		}
		c.enterStage(a, initWave, nowMS)
		if c.Chapter == 5 && a.MapID == 502 {
			c.RemoveObjects(a, []int{177}, nowMS)
		}
		for _, rec := range c.MapData.PvESpawns {
			if rec.Wave == 0 && rec.Delay >= 0 {
				c.schedule(a, rec, nowMS, nil, nil, false)
			}
		}
		if c.Chapter >= 2 && c.Chapter <= 4 {
			c.Hazards = pveInitHazards(a, c.MapData, c.Chapter >= 3)
		}
	}
	if c.Chapter == 5 {
		c.tickCh5Crossing(a, nowMS)
	}
	player := c.findPlayer(a)
	if player != nil && player.Alive && !player.InStasis(nowMS) {
		pPos := player.PositionAt(nowMS)
		for idx, z := range c.MapData.PvEZones {
			key := idx
			if c.Chapter == 1 {
				key = z.Fields[0]
			}
			if c.ZoneDone[key] || (c.Chapter == 5 && c.DisabledZones[z.Fields[0]]) {
				continue
			}
			if !pveInsideRect(pPos, z.Fields) {
				continue
			}
			c.ZoneDone[key] = true
			if c.Chapter == 2 && c.Stage == 0 {
				finalZone := map[int]int{211: 6, 212: 1, 213: 3}[a.MapID]
				if finalZone == z.Fields[0] {
					c.enterStage(a, 1, nowMS)
				}
			}
			c.runScripts(a, z.Scripts, nowMS)
			if c.Chapter == 5 && a.MapID == 506 {
				c.Switches[z.Fields[0]] = true
			}
		}
		if c.Chapter == 1 && a.MapID == 205 && c.Stage == 4 && c.ZoneDone[1] && !c.Bridge {
			c.Bridge = true
			n := 0
			for _, rec := range c.MapData.PvESpawns {
				if rec.Wave == 4 {
					d := 2 + n*2
					c.schedule(a, rec, nowMS, nil, &d, false)
					n++
				}
			}
		}
		if c.Chapter == 5 && a.MapID == 504 {
			c.AtExit = pveInsideRect(pPos, [5]int{0, 2030, 380, 80, 60})
		}
	}
	// Spawn due events
	waiting := c.Spawns
	c.Spawns = nil
	for _, ev := range waiting {
		if ev.SpawnDueAt.Due(nowMS) {
			c.spawnEvent(a, ev, nowMS)
		} else {
			c.Spawns = append(c.Spawns, ev)
		}
	}
	c.tickMechanisms(a, player, nowMS)
	if a.Finished() {
		return
	}
	c.tickHazards(a, player, nowMS)
	if a.Finished() {
		return
	}
	c.tickAI(a, nowMS)
	if a.Finished() {
		return
	}
	c.checkProgression(a, player, nowMS)
}

func (c *Chapter1To5Controller) tickCh5Crossing(a *arena.Arena, nowMS int64) {
	ends, ok := ch5Crossings[a.MapID]
	if !ok {
		return
	}
	p := c.findPlayer(a)
	if p == nil || !p.Alive || p.InStasis(nowMS) {
		return
	}
	pos := p.PositionAt(nowMS)
	if math.Hypot(pos.X-float64(ends[0].X), pos.Y-float64(ends[0].Y)) > 24 &&
		math.Hypot(pos.X-float64(ends[1].X), pos.Y-float64(ends[1].Y)) > 24 {
		c.CrossingLatched = false
	}
	if c.CrossingLatched {
		return
	}
	water := a.WaterWallRects(nowMS)
	for i := 0; i < 2; i++ {
		start := ends[i]
		dest := ends[1-i]
		startPt := geometry.Point{X: float64(start.X), Y: float64(start.Y)}
		destPt := geometry.Point{X: float64(dest.X), Y: float64(dest.Y)}
		if math.Hypot(pos.X-startPt.X, pos.Y-startPt.Y) > 24 {
			continue
		}
		if a.Map != nil {
			if _, hit := a.Map.WallContact(pos, startPt, 0, nil, false); hit {
				continue
			}
			if _, hit := a.Map.WallContact(destPt, destPt, 35.999, nil, false); hit || !a.Map.CanWalkTo(destPt) {
				continue
			}
		}
		if _, hit := geometry.RectContact(pos, destPt, water, 35.999); hit {
			continue
		}
		occupied := false
		for _, other := range a.ActorsInOrder() {
			if other != p && other.Alive && !other.IsMapObject && !other.IsUntargetable(a, nowMS) {
				op := other.PositionAt(nowMS)
				if math.Hypot(op.X-destPt.X, op.Y-destPt.Y) < 72 {
					occupied = true
					break
				}
			}
		}
		if occupied {
			continue
		}
		p.Position = dest
		p.Motion = nil
		c.CrossingLatched = true
		a.EmitPacket(arena.EncodeStopMove(a.SceneID, uint32(p.ID), int16(dest.X), int16(dest.Y)))
		return
	}
}

func (c *Chapter1To5Controller) tickMechanisms(a *arena.Arena, player *arena.TankActor, nowMS int64) {
	present := player != nil && player.Alive && !player.InStasis(nowMS)
	var pPos geometry.Point
	if player != nil {
		pPos = player.PositionAt(nowMS)
	}
	if c.Chapter == 4 && a.MapID == 703 && present && !c.LaserDisabled &&
		math.Hypot(pPos.X-540, pPos.Y-2820) <= 96 {
		c.LaserDisabled = true
		c.stopPoints(map[int]bool{145: true, 146: true}, true)
		for _, act := range a.ActorsInOrder() {
			if act.Alive && (act.NPCTemplateID == 2612 || act.NPCTemplateID == 2613) {
				c.removeActor(a, act)
			}
		}
	}
	for _, act := range a.ActorsInOrder() {
		beh, ok := act.Behavior.(*FullPvENpcBehavior)
		if !act.Alive || !ok {
			continue
		}
		tpl := beh.TemplateID
		pos := act.PositionAt(nowMS)
		if ((c.Chapter == 2 && tpl == 409) || (c.Chapter == 3 && (tpl == 1409 || tpl == 353)) ||
			(c.Chapter == 4 && tpl == 1353) || (c.Chapter == 5 && tpl == 522)) &&
			present && math.Hypot(pPos.X-pos.X, pPos.Y-pos.Y) <= 72 {
			c.Rescued[beh.PvERule] = true
			c.removeActor(a, act)
			continue
		}
		if c.Chapter == 2 && (tpl == 612 || tpl == 613) && beh.TurretNextShotAt.Due(nowMS) {
			beh.TurretNextShotAt.Set(nowMS + 5000)
			dx := 360
			if tpl == 612 {
				dx = -360
			}
			pveShot(a, act, beh, geometry.IntPoint{X: int(pycompat.Round(pos.X)) + dx, Y: int(pycompat.Round(pos.Y))}, nowMS, nil)
			if a.Finished() {
				return
			}
		} else if c.Chapter == 3 && tpl == 342 && beh.TurretNextShotAt.Due(nowMS) {
			beh.TurretNextShotAt.Set(nowMS + 5000)
			pveShot(a, act, beh, geometry.IntPoint{X: int(pycompat.Round(pos.X)), Y: int(pycompat.Round(pos.Y)) - 360}, nowMS, nil)
			if a.Finished() {
				return
			}
		} else if c.Chapter == 4 && (tpl == 1350 || tpl == 1351 || tpl == 2612 || tpl == 2673) && beh.TurretNextShotAt.Due(nowMS) {
			delay := int64(5000)
			if tpl == 2612 {
				delay = 500
			}
			beh.TurretNextShotAt.Set(nowMS + delay)
			var dx, dy int
			switch tpl {
			case 1350:
				dx = -360
			case 1351:
				dx = 360
			case 2612:
				dx = 300
			case 2673:
				dy = -360
			}
			pveShot(a, act, beh, geometry.IntPoint{X: int(pycompat.Round(pos.X)) + dx, Y: int(pycompat.Round(pos.Y)) + dy}, nowMS, nil)
			if a.Finished() {
				return
			}
		} else if c.Chapter == 5 {
			if tpl == 517 || tpl == 518 || tpl == 519 || tpl == 520 {
				pveTransportTickEmitter(a, c, act, beh, nowMS)
			} else if d, isLaser := ch5Lasers[tpl]; isLaser && beh.TurretNextShotAt.Due(nowMS) {
				beh.TurretNextShotAt.Set(nowMS + 4400)
				dest := geometry.IntPoint{X: int(pycompat.Round(pos.X)) + d.X, Y: int(pycompat.Round(pos.Y)) + d.Y}
				pveShot(a, act, beh, dest, nowMS, nil)
				if a.Finished() {
					return
				}
				gen := act.Generation
				for _, off := range []int64{450, 900} {
					a.Queue(nowMS+off, func(ar *arena.Arena, ts int64) {
						if act.Alive && act.Generation == gen && !ar.Finished() {
							pveShot(ar, act, beh, dest, ts, nil)
						}
					})
				}
			}
		}
	}
	if !present {
		return
	}
	if c.Chapter == 3 && a.MapID == 405 && c.Stage == 2 {
		for _, pt := range []int{14, 15} {
			if c.ClaimedGuns[pt] {
				continue
			}
			for _, rec := range c.MapData.PvESpawns {
				if rec.Point != pt {
					continue
				}
				has1432 := false
				for _, t := range rec.Templates {
					if t == 1432 {
						has1432 = true
						break
					}
				}
				if !has1432 || math.Hypot(pPos.X-float64(rec.Position[0]), pPos.Y-float64(rec.Position[1])) > 100 {
					continue
				}
				enemyRules := make(map[int]bool)
				for _, r := range c.MapData.PvESpawns {
					if r.Point == pt {
						for _, t := range r.Templates {
							if t == 1427 {
								enemyRules[r.Index] = true
								break
							}
						}
					}
				}
				blocked := false
				for _, s := range c.Spawns {
					if enemyRules[s.Rule] {
						blocked = true
						break
					}
				}
				if !blocked {
					for _, act := range a.ActorsInOrder() {
						if beh, ok := act.Behavior.(*FullPvENpcBehavior); ok && act.Alive && enemyRules[beh.PvERule] {
							blocked = true
							break
						}
					}
				}
				if !blocked {
					c.ClaimedGuns[pt] = true
					c.schedule(a, rec, nowMS, nil, nil, true)
				}
			}
		}
	}
}

func (c *Chapter1To5Controller) tickHazards(a *arena.Arena, player *arena.TankActor, nowMS int64) {
	for _, rec := range c.Hazards {
		if rec.Done {
			continue
		}
		mine := rec.Template == 700
		airstrike := rec.Template == 600
		if !rec.Active {
			trigger := false
			if mine || airstrike {
				trigger = len(pveHazardContacts(a, rec, 60, nowMS)) > 0
			} else if player != nil && player.Alive && !player.InStasis(nowMS) {
				pPos := player.PositionAt(nowMS)
				rad := PvEBombActivationRadius(a, c.MapData, c.Profile, rec)
				trigger = math.Hypot(pPos.X-float64(rec.Position.X), pPos.Y-float64(rec.Position.Y)) <= rad
			}
			if !trigger {
				continue
			}
			if rec.VisualID != 0 {
				a.RemoveObject(rec.VisualID, false)
			}
			dur := int64(5000)
			visTpl := 802
			if mine {
				dur = 1200
				visTpl = 702
			} else if airstrike {
				dur = 2000
				visTpl = 602
			}
			rec.Active = true
			rec.End.Set(nowMS + dur)
			rec.VisualID = a.AddObject(visTpl, 0, 0, rec.Position)
		}
		if !rec.End.Due(nowMS) {
			continue
		}
		rec.Done = true
		if rec.VisualID != 0 {
			a.RemoveObject(rec.VisualID, false)
			rec.VisualID = 0
		}
		blastRad := 216.0
		if mine {
			blastRad = 120.0
		} else if airstrike {
			blastRad = 192.0
		}
		victims := pveHazardContacts(a, rec, blastRad, nowMS)
		if rec.Template == 800 {
			for _, g := range PvEBombPuzzleGroups(a, c.MapData, c.Profile) {
				if g.PropInstance == rec.Source && g.Pos == rec.Position {
					c.RemoveObjects(a, g.Bricks, nowMS)
					for _, inst := range g.Bricks {
						if obj, ok := a.Actor((3 << 26) | inst); ok {
							c.OnObjectDestroyed(a, obj, nowMS)
						}
					}
					break
				}
			}
		}
		for _, v := range victims {
			var raw *apd.Decimal
			if mine {
				raw = pveDecMul(a.DecCtx, v.MaxHP, pveMustDec("0.25"))
			} else if airstrike {
				raw = pveDecMul(a.DecCtx, v.MaxHP, pveMustDec("0.4"))
			} else {
				pct := pveDecMul(a.DecCtx, v.MaxHP, pveMustDec("0.55"))
				raw = pveDecAdd(a.DecCtx, pycompat.DecimalFromInt(1000), pct)
			}
			pveEnvironmentHit(a, v, raw, nowMS)
			if a.Finished() {
				return
			}
		}
	}
}

func (c *Chapter1To5Controller) tickAI(a *arena.Arena, nowMS int64) {
	if a.Finished() {
		return
	}
	for _, act := range a.ActorsInOrder() {
		beh, ok := act.Behavior.(*FullPvENpcBehavior)
		if !act.Alive || !ok {
			continue
		}
		tpl := beh.TemplateID
		if c.Chapter == 1 && tpl == 265 {
			continue
		}
		if c.Chapter >= 2 && c.Chapter <= 3 && c.isDecor(tpl) {
			continue
		}
		if c.Chapter == 4 && c.isDecor(tpl) && tpl != 2676 {
			continue
		}
		if c.Chapter == 5 && c.isDecor(tpl) && tpl != 527 && tpl != 567 {
			continue
		}
		if !beh.NoticeAt.Active || beh.NoticeAt.Due(nowMS) {
			beh.NoticeAt.Set(nowMS + 200)
			pos := act.PositionAt(nowMS)
			beh.PvEPatrolling = false
			var target *arena.TankActor
			if !(c.Chapter == 1 && (tpl == 265 || tpl == 266)) {
				bestDist := math.Inf(1)
				for _, other := range a.ActorsInOrder() {
					if other.IsMapObject || pveIsHostage(other) || !pveObservable(a, act, other, nowMS, 600) {
						continue
					}
					op := other.PositionAt(nowMS)
					d := math.Hypot(pos.X-op.X, pos.Y-op.Y)
					if d < bestDist || (d == bestDist && (target == nil || other.ID < target.ID)) {
						bestDist = d
						target = other
					}
				}
			}
			if c.Chapter == 4 && beh.ShotSkill == 1000057 {
				if pveCastSupport(a, act, beh, nowMS) {
					g := geometry.IntPoint{X: int(pycompat.Round(pos.X)), Y: int(pycompat.Round(pos.Y))}
					beh.Goal = &g
				} else {
					g := pvePatrolGoal(a, c.MapData, act, beh, nowMS)
					beh.Goal = &g
				}
			} else if c.Chapter == 4 && (beh.ShotSkill == 1000060 || beh.ShotSkill == 1000061) {
				if target != nil {
					pveCastSupport(a, act, beh, nowMS)
				}
				g := pvePatrolGoal(a, c.MapData, act, beh, nowMS)
				beh.Goal = &g
			} else if c.Chapter == 4 && (tpl == 1354 || tpl == 2676) {
				g := pvePatrolGoal(a, c.MapData, act, beh, nowMS)
				beh.Goal = &g
				if target != nil {
					tp := target.PositionAt(nowMS)
					lim := 72.0
					if tpl == 1354 {
						lim = 144.0
					}
					if math.Hypot(pos.X-tp.X, pos.Y-tp.Y) <= lim {
						if tpl == 1354 {
							pveExplode(a, act, beh, nowMS)
						} else if !act.Blocked(a, "attack", nowMS) && nowMS >= act.CooldownEnd(0) {
							act.SetCooldown(0, beh.ShotSkill, nowMS+1000)
							pveShot(a, act, beh, geometry.IntPoint{X: int(pycompat.Round(tp.X)), Y: int(pycompat.Round(tp.Y))}, nowMS, target)
						}
					}
				}
			} else if c.Chapter == 5 && (tpl == 527 || tpl == 567) {
				g := pvePatrolGoal(a, c.MapData, act, beh, nowMS)
				beh.Goal = &g
				if tpl == 567 && target != nil {
					tp := target.PositionAt(nowMS)
					if math.Hypot(pos.X-tp.X, pos.Y-tp.Y) <= 72 && nowMS >= act.CooldownEnd(0) {
						act.SetCooldown(0, beh.ShotSkill, nowMS+1000)
						pveShot(a, act, beh, geometry.IntPoint{X: int(pycompat.Round(tp.X)), Y: int(pycompat.Round(tp.Y))}, nowMS, target)
					}
				}
			} else if target != nil {
				tp := target.PositionAt(nowMS)
				tpInt := geometry.IntPoint{X: int(pycompat.Round(tp.X)), Y: int(pycompat.Round(tp.Y))}
				inRange := math.Hypot(pos.X-tp.X, pos.Y-tp.Y) <= float64(beh.PvEFireRange)
				if inRange {
					posInt := geometry.IntPoint{X: int(pycompat.Round(pos.X)), Y: int(pycompat.Round(pos.Y))}
					beh.Goal = &posInt
					pveStopActor(a, act, nowMS)
					if c.Chapter == 5 && (tpl == 502 || tpl == 552) && !act.Blocked(a, "attack", nowMS) {
						pveExplode(a, act, beh, nowMS)
					} else {
						beh.Cast(a, act, arena.CastRequest{Slot: 0, TargetID: target.ID, Start: posInt, Dest: tpInt}, nowMS)
					}
				} else {
					beh.Goal = &tpInt
				}
			} else {
				g := pvePatrolGoal(a, c.MapData, act, beh, nowMS)
				if c.Chapter == 1 && tpl == 266 && len(beh.RouteQueue) == 0 && (beh.RoutePoint == 12 || beh.RoutePoint == 14 || beh.RoutePoint == 16) && a.Map != nil {
					g = a.Map.Spawn(1, 0, false)
					beh.PvEPatrolling = false
				}
				beh.Goal = &g
			}
		}
		if a.Finished() {
			return
		}
		pveMove(a, c.MapData, act, beh, nowMS)
		if c.Chapter == 1 && tpl == 266 && a.Map != nil {
			ext := a.Map.Spawn(1, 0, false)
			pos := act.PositionAt(nowMS)
			if math.Hypot(pos.X-float64(ext.X), pos.Y-float64(ext.Y)) <= 120 && !c.Rescued[act.ID] {
				c.Rescued[act.ID] = true
				act.InRoom = false
				act.Motion = nil
				a.QueueSceneUpdate().Removed = append(a.QueueSceneUpdate().Removed, uint32(act.ID))
			}
		}
		if a.Finished() {
			return
		}
	}
}

func (c *Chapter1To5Controller) ch4Or5Completed(rec PvESpawnRecord) bool {
	if c.StoppedRules[rec.Index] {
		return true
	}
	if c.Chapter == 5 && !c.ActiveRules[rec.Index] && rec.Delay < 0 {
		var refs []PvEZoneRecord
		for _, z := range c.MapData.PvEZones {
			for _, s := range z.Scripts {
				if s.Kind == 7 && s.Arg == rec.Point {
					refs = append(refs, z)
					break
				}
			}
		}
		if len(refs) > 0 {
			allDisabled := true
			for _, z := range refs {
				if !c.DisabledZones[z.Fields[0]] {
					allDisabled = false
					break
				}
			}
			if allDisabled {
				return true
			}
		}
	}
	expected := 0
	for _, tpl := range rec.Templates {
		if c.isObjective(rec.Map, rec, tpl) {
			expected++
		}
	}
	expected *= rec.Repeat + 1
	return c.RuleKills[rec.Index] >= expected
}

func (c *Chapter1To5Controller) checkProgression(a *arena.Arena, player *arena.TankActor, nowMS int64) {
	mid := a.MapID
	switch c.Chapter {
	case 1:
		stages := ch1Stages[mid]
		if len(stages) == 0 {
			return
		}
		if mid == 206 && c.Stage == 5 {
			if len(c.Rescued) == 3 {
				c.finishWin(a, nowMS)
			}
			return
		}
		enemies := false
		for _, act := range a.ActorsInOrder() {
			if beh, ok := act.Behavior.(*FullPvENpcBehavior); ok && act.Alive && act.Camp != 1 && !beh.PvEHostage {
				enemies = true
				break
			}
		}
		waiting := false
		for _, s := range c.Spawns {
			if s.Template != 261 && s.Template != 263 && s.Template != 264 && s.Template != 265 && s.Template != 266 {
				waiting = true
				break
			}
		}
		if !enemies && !waiting {
			if mid == 204 && c.Stage == 8 {
				for _, z := range c.MapData.PvEZones {
					if z.Fields[0] == 1 && player != nil && player.Alive && pveInsideRect(player.PositionAt(nowMS), z.Fields) {
						c.finishWin(a, nowMS)
					}
				}
			} else if mid == 205 && c.Stage == 4 && !c.Bridge {
				return
			} else if mid == 204 && c.Stage == 2 && !c.ZoneDone[9] {
				return
			} else if c.Stage == stages[len(stages)-1] {
				c.finishWin(a, nowMS)
			} else {
				for i, st := range stages {
					if st == c.Stage && i+1 < len(stages) {
						c.enterStage(a, stages[i+1], nowMS)
						break
					}
				}
			}
		}
	case 2:
		if mid == 212 && c.BossKills > 0 && player != nil && player.Alive {
			pp := player.PositionAt(nowMS)
			if math.Hypot(pp.X-852, pp.Y-324) <= 120 {
				c.finishWin(a, nowMS)
				return
			}
		}
		if stages, ok := ch2Stages[mid]; ok {
			enemies := false
			for _, act := range a.ActorsInOrder() {
				if beh, ok := act.Behavior.(*FullPvENpcBehavior); ok && act.Alive && act.Camp == 0 && !c.isDecor(beh.TemplateID) {
					enemies = true
					break
				}
			}
			waiting := false
			for _, s := range c.Spawns {
				if c.MapData.PvESpawns[s.Rule].Camp == 0 && !c.isDecor(s.Template) {
					waiting = true
					break
				}
			}
			if !enemies && !waiting {
				if c.Stage < stages[len(stages)-1] {
					for i, st := range stages {
						if st == c.Stage && i+1 < len(stages) {
							c.enterStage(a, stages[i+1], nowMS)
							break
						}
					}
				} else if mid == 402 {
					c.finishWin(a, nowMS)
				}
			}
		}
	case 3:
		if stages, ok := ch3Stages[mid]; ok {
			enemies := false
			for _, act := range a.ActorsInOrder() {
				if beh, ok := act.Behavior.(*FullPvENpcBehavior); ok && act.Alive && !beh.PvEUnscored {
					enemies = true
					break
				}
			}
			waiting := false
			for _, s := range c.Spawns {
				if c.isObjective(mid, c.MapData.PvESpawns[s.Rule], s.Template) {
					waiting = true
					break
				}
			}
			if !enemies && !waiting {
				if mid == 405 && c.Stage == 2 && len(c.ClaimedGuns) < 2 {
					return
				}
				if c.Stage < stages[len(stages)-1] {
					for i, st := range stages {
						if st == c.Stage && i+1 < len(stages) {
							c.enterStage(a, stages[i+1], nowMS)
							break
						}
					}
				} else if mid == 404 {
					c.finishWin(a, nowMS)
				}
			}
		}
	case 4:
		if stages, ok := ch4Stages[mid]; ok && c.Stage < stages[len(stages)-1] {
			done := true
			for _, r := range c.MapData.PvESpawns {
				if r.Wave == c.Stage && !c.ch4Or5Completed(r) {
					done = false
					break
				}
			}
			if done {
				c.enterStage(a, c.Stage+1, nowMS)
			}
		}
		if (mid == 701 || mid == 703) && c.Stage == ch4Stages[mid][len(ch4Stages[mid])-1] {
			allDone := true
			for _, r := range c.MapData.PvESpawns {
				if !c.ch4Or5Completed(r) {
					allDone = false
					break
				}
			}
			if allDone {
				c.finishWin(a, nowMS)
			}
		} else if mid == 702 && c.BossKills > 0 {
			anyAlive := false
			for _, act := range a.ActorsInOrder() {
				if beh, ok := act.Behavior.(*FullPvENpcBehavior); ok && act.Alive && act.Camp == 0 && !c.isDecor(beh.TemplateID) {
					anyAlive = true
					break
				}
			}
			if !anyAlive {
				c.finishWin(a, nowMS)
			}
		} else if mid == 305 {
			allFactDead := true
			for _, inst := range ch4Fact305 {
				if f, ok := a.Actor((3 << 26) | inst); ok && f.Alive {
					allFactDead = false
					break
				}
			}
			anyTankAlive := false
			for _, act := range a.ActorsInOrder() {
				if act.Alive && ch4Tanks305[act.NPCTemplateID] {
					anyTankAlive = true
					break
				}
			}
			if allFactDead && !anyTankAlive {
				c.finishWin(a, nowMS)
			}
		}
	case 5:
		if maxStage, ok := ch5Stages[mid]; ok && c.Stage < maxStage {
			done := true
			for _, r := range c.MapData.PvESpawns {
				if r.Wave == c.Stage && !c.ch4Or5Completed(r) {
					done = false
					break
				}
			}
			if done {
				c.enterStage(a, c.Stage+1, nowMS)
			}
		}
		allClear := true
		for _, r := range c.MapData.PvESpawns {
			if !c.ch4Or5Completed(r) {
				allClear = false
				break
			}
		}
		if allClear {
			for _, act := range a.ActorsInOrder() {
				if beh, ok := act.Behavior.(*FullPvENpcBehavior); ok && act.Alive && !beh.PvEUnscored {
					allClear = false
					break
				}
			}
		}
		if (mid == 501 || mid == 502) && c.Stage == ch5Stages[mid] && allClear && (mid == 501 || len(c.Rescued) == 6) {
			c.finishWin(a, nowMS)
		} else if mid == 504 && allClear && c.AlliesCalled && c.AtExit {
			c.finishWin(a, nowMS)
		} else if mid == 505 && allClear {
			factory, ok := a.Actor((3 << 26) | 20187)
			if ok && !factory.Alive {
				anyEnemy := false
				for _, act := range a.ActorsInOrder() {
					if beh, ok := act.Behavior.(*FullPvENpcBehavior); ok && act.Alive && act.Camp == 0 && !c.isDecor(beh.TemplateID) {
						anyEnemy = true
						break
					}
				}
				if !anyEnemy {
					c.finishWin(a, nowMS)
				}
			}
		} else if mid == 506 && c.Stage == 1 && len(c.Switches) == 3 {
			c.enterStage(a, 2, nowMS)
		}
	}
}
