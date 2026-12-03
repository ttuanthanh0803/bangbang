package arena

import (
	"encoding/binary"
	"errors"
	"math"
	"sort"
	"strconv"

	"github.com/cockroachdb/apd/v3"

	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/gamedata"
	"github.com/bangbang/server-go/internal/pycompat"
)

const (
	// MsgSBattleLevelUp is the server-to-client battle level-up broadcast (1595): <IB (5 bytes).
	MsgSBattleLevelUp uint16 = 1595
	// MsgSBattleExpUpdate is the private battle EXP / kill-orb packet (1585): <HhhB (7 bytes).
	MsgSBattleExpUpdate uint16 = 1585

	// MaxBattleLevel is the maximum in-battle progression level in BattleExpTemplate_table.xml.
	MaxBattleLevel = 20
	// PlayerKillBattleExp is the fixed battle EXP granted on killing a non-NPC actor.
	PlayerKillBattleExp = 50
)

// BattleLevelState tracks per-actor in-battle level and EXP progression (1..20).
type BattleLevelState struct {
	Level         int
	Exp           int
	NPCTemplateID int
}

// NewBattleLevelState returns an initialized level-1 BattleLevelState.
func NewBattleLevelState() *BattleLevelState {
	return &BattleLevelState{Level: 1, Exp: 0}
}

// BattleLevelFormScaler is implemented by tank behaviors (e.g. 10000082 Nezha)
// that capture an untransformed MaxHP while in an alternate form.
type BattleLevelFormScaler interface {
	ScaleFormMaxHP(dc *pycompat.DecimalContext, factor *apd.Decimal)
}

// RefreshStatsOptions provides optional loadout and guild passive hooks for RefreshBattleLevelStats.
type RefreshStatsOptions struct {
	Loadout           *LoadoutInfo
	ApplyGuildPassive func(stats gamedata.Row)
}

// EncodeBattleLevelUp builds S1595 (<IB, 5 bytes): actorID (uint32), level (uint8).
func EncodeBattleLevelUp(actorID uint32, level uint8) Packet {
	buf := make([]byte, 5)
	binary.LittleEndian.PutUint32(buf[0:4], actorID)
	buf[4] = level
	return Packet{MsgID: MsgSBattleLevelUp, Payload: buf}
}

// EncodeBattleExp builds private S1585 (<HhhB, 7 bytes): exp (uint16), x (int16), y (int16), kill (uint8).
func EncodeBattleExp(viewerID int, exp uint16, x, y int16, kill bool) Packet {
	buf := make([]byte, 7)
	binary.LittleEndian.PutUint16(buf[0:2], exp)
	binary.LittleEndian.PutUint16(buf[2:4], uint16(x))
	binary.LittleEndian.PutUint16(buf[4:6], uint16(y))
	if kill {
		buf[6] = 1
	}
	return Packet{MsgID: MsgSBattleExpUpdate, Payload: buf, ViewerID: viewerID}
}

// BattleLevelsMapEnabled reports whether battle-level progression is active on mapID,
// matching server/domain/battle/battle_levels.py::enabled (maps 12, 14, 50, 169).
func BattleLevelsMapEnabled(mapID int) bool {
	return mapID == 12 || mapID == 14 || mapID == 50 || mapID == 169
}

// BattleLevelsEnabled reports whether battle-level progression applies to an actor on mapID.
func BattleLevelsEnabled(mapID int, isNPCTemplate bool) bool {
	return BattleLevelsMapEnabled(mapID) && !isNPCTemplate
}

// BattleLevelsEnabledForActor reports whether battle-level progression applies to actor in Arena a.
func BattleLevelsEnabledForActor(a *Arena, actor *TankActor) bool {
	if a == nil || actor == nil {
		return false
	}
	isNPC := actor.IsNPC || actor.IsMapObject || actor.IsBase || actor.IsSummon
	return BattleLevelsEnabled(a.MapID, isNPC)
}

// BattleExpRow fetches the BattleExpTemplate_table.xml row for nMode=1, nLevel=level.
func BattleExpRow(cat *gamedata.Catalog, level int) (gamedata.Row, error) {
	if cat == nil {
		return nil, errors.New("catalog unavailable")
	}
	return cat.TableRowRef("BattleExpTemplate_table.xml", map[string]string{
		"nMode":  "1",
		"nLevel": strconv.Itoa(level),
	})
}

// RefreshBattleLevelStats rebuilds excluded static stats (iHp, iAttack, iEgAtk) for battleLevel
// without healing, matching server/domain/battle/battle_levels.py::refresh_stats.
func RefreshBattleLevelStats(
	a *Arena,
	actor *TankActor,
	battleLevel int,
	opts *RefreshStatsOptions,
) error {
	if a == nil || actor == nil || !BattleLevelsEnabledForActor(a, actor) {
		return nil
	}
	if battleLevel <= 1 {
		return nil
	}
	bonus, err := BattleExpRow(a.Catalog, battleLevel)
	if err != nil {
		return err
	}
	base, err := a.Catalog.TankStats(actor.TankID, actor.TankLevel, actor.TankStrength)
	if err != nil {
		return err
	}
	dc := a.DecCtx
	if dc == nil {
		dc = pycompat.NewDecimalContext()
	}
	if opts != nil && opts.Loadout != nil && LoadoutEligible(actor.ID, *opts.Loadout) {
		ApplyCrystalFlat(dc, base, opts.Loadout.Crystals)
		if MilitaryEquipped(actor.ID, *opts.Loadout) {
			ApplyMilitaryFlatRow(dc, base, opts.Loadout.MilitaryAttrs)
		}
		if opts.Loadout.Human {
			ApplySkinStats(dc, base, opts.Loadout.SkinAttrs)
		}
		if opts.ApplyGuildPassive != nil {
			opts.ApplyGuildPassive(base)
		}
	}
	if actor.Stats == nil {
		actor.Stats = make(gamedata.Row)
	}
	one := pycompat.DecimalFromInt(1)
	pairs := [][2]string{
		{"iHp", "fMaxHpAddRate"},
		{"iAttack", "fAtkAddRate"},
		{"iEgAtk", "fAtkAddRate"},
	}
	for _, pair := range pairs {
		key, field := pair[0], pair[1]
		baseVal, err := pycompat.ParseDecimal(base[key])
		if err != nil {
			return err
		}
		rateVal, err := pycompat.ParseDecimal(bonus[field])
		if err != nil {
			return err
		}
		var mult, scaled apd.Decimal
		if err := dc.Add(&mult, one, rateVal); err != nil {
			return err
		}
		if err := dc.Mul(&scaled, baseVal, &mult); err != nil {
			return err
		}
		actor.Stats[key] = pycompat.FormatString(&scaled)
	}
	return nil
}

// BattleLevelCooldown applies battle-level skill cooldown reduction (fSkillCoolTimeReduceRate),
// matching server/domain/battle/battle_levels.py::cooldown.
func BattleLevelCooldown(
	cat *gamedata.Catalog,
	dc *pycompat.DecimalContext,
	durationMS int64,
	slot int,
	hasChargeSlot bool,
	enabled bool,
	battleLevel int,
) int64 {
	if !enabled || slot == 0 {
		return durationMS
	}
	if (slot == 1 || slot == 2 || slot == 10) && hasChargeSlot {
		return durationMS
	}
	if cat == nil {
		return durationMS
	}
	if battleLevel <= 0 {
		battleLevel = 1
	}
	row, err := BattleExpRow(cat, battleLevel)
	if err != nil {
		return durationMS
	}
	rate, err := pycompat.ParseDecimal(row["fSkillCoolTimeReduceRate"])
	if err != nil {
		return durationMS
	}
	if dc == nil {
		dc = pycompat.NewDecimalContext()
	}
	one := pycompat.DecimalFromInt(1)
	var mult, scaled apd.Decimal
	_ = dc.Sub(&mult, one, rate)
	_ = dc.Mul(&scaled, pycompat.DecimalFromInt(durationMS), &mult)
	rounded := roundDecimalHalfEven(&scaled)
	if rounded < 0 {
		return 0
	}
	return rounded
}

// GrantBattleExp grants battle EXP to actor, processing multi-level ups up to level 20,
// scaling HP/MaxHP (and Nezha 10000082 form MaxHP), refreshing stats, and returning emitted packets
// matching server/domain/battle/battle_levels.py::grant.
func GrantBattleExp(
	a *Arena,
	actor *TankActor,
	state *BattleLevelState,
	amount int,
	nowMS int64,
	position *geometry.Point,
	kill bool,
	opts *RefreshStatsOptions,
) []Packet {
	if a == nil || actor == nil || state == nil || !BattleLevelsEnabledForActor(a, actor) || amount <= 0 {
		return nil
	}
	if state.Level <= 0 {
		state.Level = 1
	}
	level := state.Level
	if level >= MaxBattleLevel {
		return nil
	}
	exp := state.Exp + amount
	var packets []Packet
	oldLevel := level

	resolvePos := func() geometry.Point {
		if position != nil {
			return *position
		}
		return actor.PositionAt(nowMS)
	}

	for level < MaxBattleLevel {
		r, err := BattleExpRow(a.Catalog, level)
		if err != nil {
			break
		}
		need, err := strconv.Atoi(r["nExp"])
		if err != nil || need <= 0 || exp < need {
			break
		}
		exp -= need
		level++
		packets = append(packets, EncodeBattleLevelUp(uint32(actor.ID), uint8(level)))
		if actor.Human {
			pos := resolvePos()
			packets = append(packets, EncodeBattleExp(
				actor.ID,
				0,
				int16(pycompat.Round(pos.X)),
				int16(pycompat.Round(pos.Y)),
				kill,
			))
		}
	}

	if level < MaxBattleLevel {
		state.Exp = exp
	} else {
		state.Exp = 0
	}
	state.Level = level

	if level != oldLevel {
		dc := a.DecCtx
		if dc == nil {
			dc = pycompat.NewDecimalContext()
		}
		newRow, newErr := BattleExpRow(a.Catalog, level)
		oldRow, oldErr := BattleExpRow(a.Catalog, oldLevel)
		if newErr == nil && oldErr == nil {
			newRate, err1 := pycompat.ParseDecimal(newRow["fMaxHpAddRate"])
			oldRate, err2 := pycompat.ParseDecimal(oldRow["fMaxHpAddRate"])
			if err1 == nil && err2 == nil {
				one := pycompat.DecimalFromInt(1)
				var num, den, factor apd.Decimal
				_ = dc.Add(&num, one, newRate)
				_ = dc.Add(&den, one, oldRate)
				_ = dc.Quo(&factor, &num, &den)

				var nextMax, nextHP apd.Decimal
				_ = dc.Mul(&nextMax, actor.MaxHP, &factor)
				_ = dc.Mul(&nextHP, actor.HP, &factor)
				actor.MaxHP = &nextMax
				actor.HP = &nextHP

				if actor.TankID == 10000082 && actor.Behavior != nil {
					if scaler, ok := actor.Behavior.(BattleLevelFormScaler); ok {
						scaler.ScaleFormMaxHP(dc, &factor)
					}
				}
			}
		}
		_ = RefreshBattleLevelStats(a, actor, level, opts)

		dc2 := a.DecCtx
		if dc2 == nil {
			dc2 = pycompat.NewDecimalContext()
		}
		maxHPCeil, _ := dc2.CeilInt64(actor.MaxHP)
		hpCeil, _ := dc2.CeilInt64(actor.HP)
		packets = append(packets,
			EncodeAttrSync(actor.AcctID, 3, int32(maxHPCeil)),
			EncodeSceneUpdate(SceneUpdate{
				HP: []ValueEvent{{Owner: uint32(actor.ID), Value: int32(hpCeil)}},
			}),
		)
	}

	if actor.Human {
		pos := resolvePos()
		packets = append(packets, EncodeBattleExp(
			actor.ID,
			uint16(state.Exp),
			int16(pycompat.Round(pos.X)),
			int16(pycompat.Round(pos.Y)),
			kill,
		))
	}

	return packets
}

// RewardBattleLevelDeath awards battle EXP on victim death (50 XP for player/bot kills,
// or nCampBattleExp/nSingleBattleExp for map objects and base robots),
// matching server/domain/battle/battle_levels.py::reward_death.
func RewardBattleLevelDeath(
	a *Arena,
	victim *TankActor,
	nowMS int64,
	getState func(actor *TankActor) *BattleLevelState,
	getOpts func(actor *TankActor) *RefreshStatsOptions,
	victimNPCTemplateID int,
) []Packet {
	if a == nil || victim == nil || !BattleLevelsMapEnabled(a.MapID) || a.finished {
		return nil
	}
	if !victim.HasDamageCredit {
		return nil
	}
	source, ok := a.Actor(victim.DamageCreditID)
	if !ok || source.Generation != victim.DamageCreditGen || (source.Camp != 1 && source.Camp != 2) || source.Camp == victim.Camp {
		return nil
	}
	vPos := victim.PositionAt(nowMS)
	var sourceOpts *RefreshStatsOptions
	if getOpts != nil {
		sourceOpts = getOpts(source)
	}

	isNPCTemplate := victim.IsNPC || victim.IsMapObject || victim.IsBase || victim.IsSummon || victimNPCTemplateID != 0
	if !isNPCTemplate {
		return GrantBattleExp(a, source, getState(source), PlayerKillBattleExp, nowMS, &vPos, true, sourceOpts)
	}

	tmplID := victimNPCTemplateID
	if tmplID == 0 {
		tmplID = victim.TankID
	}
	var tableName string
	switch {
	case victim.IsMapObject:
		tableName = "NpcTemplate_table.xml"
	case victim.IsBase:
		tableName = "AINpcTemplate_table.xml"
	default:
		return nil
	}
	if a.Catalog == nil {
		return nil
	}
	reward, err := a.Catalog.TableRowRef(tableName, map[string]string{
		"nTemplateId": strconv.Itoa(tmplID),
	})
	if err != nil {
		return nil
	}

	common, _ := strconv.Atoi(reward["nCampBattleExp"])
	single, _ := strconv.Atoi(reward["nSingleBattleExp"])
	radius, _ := strconv.Atoi(reward["nCampBattleRadius"])

	var targets []*TankActor
	for _, cand := range a.ActorsInOrder() {
		if !BattleLevelsEnabledForActor(a, cand) || !cand.Alive || cand.Camp != source.Camp {
			continue
		}
		cPos := cand.PositionAt(nowMS)
		if math.Hypot(cPos.X-vPos.X, cPos.Y-vPos.Y) <= float64(radius) {
			targets = append(targets, cand)
		}
	}
	sort.SliceStable(targets, func(i, j int) bool {
		return targets[i].ID < targets[j].ID
	})

	var packets []Packet
	if common > 0 && len(targets) > 0 {
		share := common / len(targets)
		remainder := common % len(targets)
		for i, target := range targets {
			amt := share
			if i < remainder {
				amt++
			}
			var tOpts *RefreshStatsOptions
			if getOpts != nil {
				tOpts = getOpts(target)
			}
			packets = append(packets, GrantBattleExp(a, target, getState(target), amt, nowMS, &vPos, false, tOpts)...)
		}
	}
	packets = append(packets, GrantBattleExp(a, source, getState(source), single, nowMS, &vPos, true, sourceOpts)...)
	return packets
}
