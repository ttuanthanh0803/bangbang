package arena

import (
	"fmt"
	"math"
	"sort"
	"strconv"

	"github.com/cockroachdb/apd/v3"

	"github.com/bangbang/server-go/internal/domain/combatmath"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/gamedata"
	"github.com/bangbang/server-go/internal/pycompat"
)

// GuildPassiveAttributes maps BuffTemplate_table.xml nTypeParam to tank stat field names (guild_combat.py::PASSIVE_ATTRIBUTES).
var GuildPassiveAttributes = map[int]string{
	4:  "iAttack",
	5:  "iEgAtk",
	6:  "iArmor",
	7:  "iEgArmor",
	8:  "iCentesis",
	9:  "iEgCtsis",
	10: "iFireInterv",
	11: "iSpeed",
	12: "iHp",
}

// GuildSkillItem represents one frozen Guild skill slot entry.
type GuildSkillItem struct {
	Group int `json:"group"`
	Level int `json:"level"`
	Skill int `json:"skill"`
}

// GuildBuild holds a player's or opted-in bot's frozen Guild skill loadout.
type GuildBuild struct {
	Slots map[string]GuildSkillItem
}

// Active returns the active Guild skill (slot "1") if present.
func (b GuildBuild) Active() (GuildSkillItem, bool) {
	if len(b.Slots) == 0 {
		return GuildSkillItem{}, false
	}
	item, ok := b.Slots["1"]
	return item, ok && item.Skill > 0
}

// PassiveIDs returns all passive Guild buff template IDs (slots other than "1") in deterministic slot order.
func (b GuildBuild) PassiveIDs() []int {
	if len(b.Slots) == 0 {
		return nil
	}
	keys := make([]string, 0, len(b.Slots))
	for k := range b.Slots {
		if k != "1" {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	out := make([]int, 0, len(keys))
	for _, k := range keys {
		if b.Slots[k].Skill > 0 {
			out = append(out, b.Slots[k].Skill)
		}
	}
	return out
}

// GuildCommand encodes the active Guild skill group and level for S1553/lobby info (guild_combat.py::command).
func GuildCommand(b GuildBuild) int {
	item, ok := b.Active()
	if !ok {
		return 0
	}
	return (item.Group << 4) | item.Level
}

// IsGuildEligible mirrors bot_loadouts.eligible so NPCs, summons, and non-opted bots never inherit Guild builds.
func IsGuildEligible(actorID int, isNPC, human bool, objectID, botLoadoutVersion int) bool {
	if isNPC {
		return false
	}
	if human {
		return true
	}
	return actorID >= 2 && actorID <= 10 && objectID == actorID && botLoadoutVersion == 1
}

// IsGuildPassiveBuff reports whether templateID is a Guild passive buff (500101..508109).
func IsGuildPassiveBuff(templateID int) bool {
	return templateID >= 500101 && templateID <= 508109
}

// IsGuildWeakenBuff reports whether templateID is a Guild weaken debuff (510801..510839).
func IsGuildWeakenBuff(templateID int) bool {
	return templateID >= 510801 && templateID <= 510839
}

// ENextChargeReducer is an optional TankBehavior interface for tanks that manage E charges via e_next_charge.
type ENextChargeReducer interface {
	ReduceENextCharge(a *Arena, self *TankActor, deltaMS, nowMS int64) bool
}

// GuildActorState holds frozen per-actor Guild combat state and cooldown deadline.
type GuildActorState struct {
	Build         GuildBuild
	Eligible      bool
	ReadyAt       Deadline
	CooldownRate  *apd.Decimal
	LastShotMS    int64 `arena:"non_deadline"`
	LastShotSkill int
}

// RegisterDeadlines registers GuildActorState deadlines with an Arena registry.
func (s *GuildActorState) RegisterDeadlines(reg *DeadlineRegistry) {
	if s == nil || reg == nil {
		return
	}
	reg.Register(&s.ReadyAt)
}

func roundDecimalToInt64(x *apd.Decimal) int64 {
	if x == nil {
		return 0
	}
	var q apd.Decimal
	ctx := apd.Context{Precision: 60, Rounding: apd.RoundHalfEven}
	_, _ = ctx.Quantize(&q, x, 0)
	v, err := q.Int64()
	if err != nil {
		f, _ := x.Float64()
		return pycompat.Round(f)
	}
	return v
}

// ApplyGuildPassives applies frozen Guild passive stat bonuses to stats using apd.Decimal (prec=60, ROUND_HALF_UP)
// matching guild_combat.py::apply_passives.
func ApplyGuildPassives(cat *gamedata.Catalog, dc *pycompat.DecimalContext, stats gamedata.Row, build GuildBuild) {
	if cat == nil || stats == nil {
		return
	}
	if dc == nil {
		dc = pycompat.NewDecimalContext()
	}
	one := pycompat.DecimalFromInt(1)
	for _, skill := range build.PassiveIDs() {
		row, err := cat.TableRowRef("BuffTemplate_table.xml", map[string]string{"nBuffId": strconv.Itoa(skill)})
		if err != nil {
			continue
		}
		attr := int(statIntOrDefault(row, "nTypeParam", 0))
		field, ok := GuildPassiveAttributes[attr]
		if !ok {
			continue
		}
		val := statDecimalOrDefault(stats, field, "0")
		amount := statDecimalOrDefault(row, "fEffectValA", "0")
		iValType := int(statIntOrDefault(row, "iValType", 0))

		switch {
		case attr == 10:
			var denom, quo apd.Decimal
			_ = dc.Add(&denom, one, amount)
			_ = dc.Quo(&quo, val, &denom)
			rounded := roundDecimalToInt64(&quo)
			if rounded < 1 {
				rounded = 1
			}
			stats[field] = strconv.FormatInt(rounded, 10)
		case attr == 8 || attr == 9:
			fixParam := statDecimalOrDefault(row, "fFixParam", "0")
			var mult, prod, sum apd.Decimal
			_ = dc.Add(&mult, one, fixParam)
			_ = dc.Mul(&prod, val, &mult)
			_ = dc.Add(&sum, &prod, amount)
			stats[field] = sum.Text('f')
		case iValType == 1:
			var sum apd.Decimal
			_ = dc.Add(&sum, val, amount)
			stats[field] = sum.Text('f')
		default:
			var mult, prod apd.Decimal
			_ = dc.Add(&mult, one, amount)
			_ = dc.Mul(&prod, val, &mult)
			stats[field] = prod.Text('f')
		}
	}
}

// GuildWeakenFactor computes the multiplicative Guild weaken factor for the requested BuffTemplate nTypeParam attributes
// matching guild_combat.py::weaken_factor.
func GuildWeakenFactor(a *Arena, actor *TankActor, attributes map[int]bool, nowMS int64) *apd.Decimal {
	factor := pycompat.DecimalFromInt(1)
	if a == nil || actor == nil || actor.Buffs == nil || a.Catalog == nil || len(attributes) == 0 {
		return factor
	}
	zero := pycompat.DecimalFromInt(0)
	one := pycompat.DecimalFromInt(1)
	for _, b := range actor.Buffs.Values() {
		if !IsGuildWeakenBuff(b.TemplateID) || !actor.HasBuff(b.TemplateID, nowMS) {
			continue
		}
		row, err := a.Catalog.TableRowRef("BuffTemplate_table.xml", map[string]string{"nBuffId": strconv.Itoa(b.TemplateID)})
		if err != nil {
			continue
		}
		attr := int(statIntOrDefault(row, "nTypeParam", 0))
		if !attributes[attr] {
			continue
		}
		valA := statDecimalOrDefault(row, "fEffectValA", "0")
		var term apd.Decimal
		_ = a.DecCtx.Add(&term, one, valA)
		if term.Cmp(zero) < 0 {
			term.Set(zero)
		}
		var next apd.Decimal
		_ = a.DecCtx.Mul(&next, factor, &term)
		factor = &next
	}
	return factor
}

// SpawnGuildPassives applies any missing permanent Guild passive buffs on actor spawn (guild_combat.py::spawn_passives).
func SpawnGuildPassives(a *Arena, st *GuildActorState, actor *TankActor, nowMS int64) {
	if a == nil || st == nil || actor == nil || !st.Eligible || len(st.Build.Slots) == 0 {
		return
	}
	for _, tpl := range st.Build.PassiveIDs() {
		if !actor.HasBuff(tpl, nowMS) {
			actor.ApplyBuff(a, BuffSpec{
				TemplateID:  tpl,
				SourceID:    actor.ID,
				DurationMS:  -1,
				HasDuration: true,
			}, nowMS)
		}
	}
}

// GuildSlotInfo returns the active Guild skill ID and cooldown end timestamp for slot 4 (guild_combat.py::slot).
func GuildSlotInfo(st *GuildActorState, actor *TankActor, nowMS int64) (skillID int, endMS int64, ok bool) {
	if st == nil || actor == nil || !st.Eligible {
		return 0, 0, false
	}
	item, has := st.Build.Active()
	if !has {
		return 0, 0, false
	}
	skillID = item.Skill
	if st.ReadyAt.Active {
		endMS = st.ReadyAt.AtMS
	}
	if item.Group == 2750 && actor.HasBuff(511201, nowMS) {
		for _, b := range actor.Buffs.Values() {
			if b.TemplateID == 511201 && b.End.Active && b.End.AtMS > nowMS {
				skillID = 511210
				endMS = b.Started.AtMS + 1000
				break
			}
		}
	}
	return skillID, endMS, true
}

// NotifyGuildSlot emits S1579 (for player 1 state change) or S1572 for Guild skill slot 4 (guild_combat.py::notify).
func NotifyGuildSlot(a *Arena, st *GuildActorState, actor *TankActor, nowMS int64, changed bool) {
	if a == nil || actor == nil {
		return
	}
	skillID, endMS, ok := GuildSlotInfo(st, actor, nowMS)
	if !ok {
		return
	}
	end := uint64(max64(0, endMS))
	if changed && actor.ID == 1 {
		a.EmitPacket(EncodeCooldownChg(uint32(skillID), 4, -1, end, 0))
		return
	}
	a.EmitPacket(EncodeCooldown(uint32(skillID), 4, -1, end, 0, uint32(actor.ID)))
}

// GuildLineOfSight checks wall and water line-of-sight between actor and target (guild_combat.py::line).
func GuildLineOfSight(a *Arena, actor, target *TankActor, nowMS int64) bool {
	if a == nil || actor == nil || target == nil || a.Map == nil {
		return false
	}
	start := actor.PositionAt(nowMS)
	end := target.PositionAt(nowMS)
	var exclude []geometry.Rect
	if mr, ok := target.Behavior.(MapActorRect); ok {
		if r, has := mr.CollisionRect(); has {
			exclude = []geometry.Rect{r}
		}
	}
	if _, hit := a.Map.WallContact(start, end, 0, exclude, false); hit {
		return false
	}
	if _, hit := geometry.RectContact(start, end, a.WaterWallRects(nowMS), 0); hit {
		return false
	}
	return true
}

// GuildTargetFor resolves and validates an enemy target for single-target Guild skills (guild_combat.py::target_for).
func GuildTargetFor(a *Arena, actor *TankActor, targetID int, radius float64, nowMS int64) *TankActor {
	if a == nil || actor == nil {
		return nil
	}
	target, ok := a.Actor(targetID)
	if !ok || !target.Alive || target.Camp == actor.Camp || target.IsUntargetable(a, nowMS) {
		return nil
	}
	if geometry.Dist(actor.PositionAt(nowMS), target.PositionAt(nowMS)) > radius {
		return nil
	}
	if !GuildLineOfSight(a, actor, target, nowMS) || !a.TeamVisible(actor, target, nowMS) {
		return nil
	}
	return target
}

// GuildNearby returns alive actors within radius matching camp/tank/LOS filters (guild_combat.py::nearby).
func GuildNearby(a *Arena, actor *TankActor, radius float64, nowMS int64, allies, tanksOnly bool) []*TankActor {
	if a == nil || actor == nil {
		return nil
	}
	myPos := actor.PositionAt(nowMS)
	var out []*TankActor
	for _, cand := range a.ActorsInOrder() {
		if !cand.Alive || (cand.Camp == actor.Camp) != allies {
			continue
		}
		if tanksOnly && cand.IsNPC {
			continue
		}
		if allies {
			if cand.InStasis(nowMS) {
				continue
			}
		} else {
			if !cand.IsAreaTargetable(a, nowMS) {
				continue
			}
		}
		if geometry.Dist(myPos, cand.PositionAt(nowMS)) > radius {
			continue
		}
		if !GuildLineOfSight(a, actor, cand, nowMS) {
			continue
		}
		out = append(out, cand)
	}
	return out
}

// IsGuildMobileNPC reports whether target is a mobile combat NPC eligible for group 3200 (guild_combat.py::mobile_npc).
func IsGuildMobileNPC(target *TankActor) bool {
	if target == nil || !target.IsNPC {
		return false
	}
	if target.IsMapObject || target.IsMapTurret || target.IsBase || target.IsSummon {
		return false
	}
	return statIntOrDefault(target.Stats, "iSpeed", 0) > 0
}

func guildAimed(start geometry.Point, dest geometry.IntPoint, distance float64) geometry.Point {
	destPt := geometry.Point{X: float64(dest.X), Y: float64(dest.Y)}
	length := geometry.Dist(start, destPt)
	if length == 0 {
		return start
	}
	frac := math.Min(1.0, distance/length)
	p := geometry.PointAt(start, destPt, frac)
	return geometry.Point{
		X: float64(pycompat.Round(p.X)),
		Y: float64(pycompat.Round(p.Y)),
	}
}

// CastGuildSkill executes active Guild skill slot 4 (guild_combat.py::cast).
func CastGuildSkill(a *Arena, st *GuildActorState, actor *TankActor, dest geometry.IntPoint, targetID int, nowMS int64) bool {
	if a == nil || st == nil || actor == nil || !st.Eligible {
		return false
	}
	item, has := st.Build.Active()
	if !has || !actor.Alive || actor.InStasis(nowMS) {
		return false
	}
	if actor.DraculaRitualActive || (actor.CaoCaoHostageOwnerID != 0 && actor.CaoCaoHostageEnd.Active && actor.CaoCaoHostageEnd.AtMS > nowMS) {
		return false
	}
	group, skill := item.Group, item.Skill
	if group == 2750 && actor.HasBuff(511201, nowMS) {
		var startMS int64
		for _, b := range actor.Buffs.Values() {
			if b.TemplateID == 511201 && b.End.Active && b.End.AtMS > nowMS {
				startMS = b.Started.AtMS
				break
			}
		}
		if nowMS < startMS+1000 {
			return false
		}
		for _, b := range []int{511201, 511202, 511203, 511204} {
			actor.RemoveBuffByTemplate(a, b, nowMS)
		}
		NotifyGuildSlot(a, st, actor, nowMS, true)
		return true
	}
	if st.ReadyAt.Active && nowMS < st.ReadyAt.AtMS {
		return false
	}
	// Purify (2300) is explicitly usable while controlled, but never during suppression.
	if group != 2300 && (actor.Blocked(a, "attack", nowMS) || actor.SkillSealed(a, 4, nowMS)) {
		return false
	}

	var skillRow gamedata.Row
	if a.Catalog != nil {
		if r, err := a.Catalog.TableRowRef("SkillTemplate_table.xml", map[string]string{"nId": strconv.Itoa(skill)}); err == nil {
			skillRow = r
		}
	}
	if skillRow == nil {
		return false
	}

	var target *TankActor
	if group == 2000 || group == 2400 || group == 3200 {
		iRange := float64(statIntOrDefault(skillRow, "iRange", 0))
		target = GuildTargetFor(a, actor, targetID, iRange, nowMS)
		if target == nil {
			return false
		}
		if group == 3200 && target.IsNPC && !IsGuildMobileNPC(target) {
			return false
		}
	}
	if group == 3000 && actor.Blocked(a, "move", nowMS) {
		return false
	}

	coolTime := statDecimalOrDefault(skillRow, "iCoolTime", "0")
	one := pycompat.DecimalFromInt(1)
	zero := pycompat.DecimalFromInt(0)
	cdr := st.CooldownRate
	if cdr == nil {
		cdr = zero
	}
	var rate, rawCD apd.Decimal
	_ = a.DecCtx.Add(&rate, one, cdr)
	if rate.Cmp(zero) < 0 {
		rate.Set(zero)
	}
	_ = a.DecCtx.Mul(&rawCD, coolTime, &rate)
	cdMS := roundDecimalToInt64(&rawCD)
	if cdMS < 0 {
		cdMS = 0
	}
	st.ReadyAt.Set(nowMS + cdMS)

	start := actor.PositionAt(nowMS)
	evTargetID := uint32(actor.ID)
	evDest := geometry.IntPoint{X: int(pycompat.Round(start.X)), Y: int(pycompat.Round(start.Y))}
	if target != nil {
		evTargetID = uint32(target.ID)
		tp := target.PositionAt(nowMS)
		evDest = geometry.IntPoint{X: int(pycompat.Round(tp.X)), Y: int(pycompat.Round(tp.Y))}
	} else if group == 3000 {
		evDest = dest
	}
	var ready uint8
	if statIntOrDefault(skillRow, "iReadyTime", 0) > 0 {
		ready = 1
	}
	a.QueueSceneUpdate().Skills = append(a.QueueSceneUpdate().Skills, SkillEvent{
		Owner:   uint32(actor.ID),
		Target:  evTargetID,
		SkillID: uint32(skill),
		SX:      int16(pycompat.Round(start.X)),
		SY:      int16(pycompat.Round(start.Y)),
		DX:      int16(evDest.X),
		DY:      int16(evDest.Y),
		Ready:   ready,
	})

	effect := int(statIntOrDefault(skillRow, "fEffect", 0))
	switch group {
	case 1100:
		for _, ally := range GuildNearby(a, actor, 192, nowMS, true, true) {
			var healAmt apd.Decimal
			_ = a.DecCtx.Mul(&healAmt, ally.MaxHP, pycompat.MustDecimal("0.15"))
			_, _ = ally.RestoreHP(a, &healAmt, actor, nowMS)
			ally.ApplyBuff(a, BuffSpec{TemplateID: 510110, SourceID: actor.ID}, nowMS)
		}
	case 1500:
		if buffRow, err := a.Catalog.TableRowRef("BuffTemplate_table.xml", map[string]string{"nBuffId": strconv.Itoa(effect)}); err == nil {
			valA := statDecimalOrDefault(buffRow, "fEffectValA", "0")
			fixParam := statDecimalOrDefault(buffRow, "fFixParam", "0")
			var scaled, amt apd.Decimal
			_ = a.DecCtx.Mul(&scaled, fixParam, actor.MaxHP)
			_ = a.DecCtx.Add(&amt, valA, &scaled)
			actor.AddBuffShield(a, effect, &amt, actor, 0, false, nowMS)
		}
	case 1800, 1900:
		actor.ApplyBuff(a, BuffSpec{TemplateID: effect, SourceID: actor.ID}, nowMS)
	case 2000:
		target.ApplyBuff(a, BuffSpec{TemplateID: effect, SourceID: actor.ID}, nowMS)
		target.ApplyBuff(a, BuffSpec{TemplateID: 510610, SourceID: actor.ID}, nowMS)
		if target.HasBuff(effect, nowMS) {
			ver := target.BuffVersions[effect]
			tID := target.ID
			tGen := target.Generation
			sID := actor.ID
			sGen := actor.Generation
			var bleedRaw apd.Decimal
			_ = a.DecCtx.Mul(&bleedRaw, target.MaxHP, pycompat.MustDecimal("0.03"))
			rawCopy := cloneDecimal(&bleedRaw)
			for tick := int64(1); tick <= 5; tick++ {
				a.Queue(nowMS+1000*tick, func(ar *Arena, curMS int64) {
					src, okS := ar.Actor(sID)
					tgt, okT := ar.Actor(tID)
					if !okS || !okT || !tgt.Alive || tgt.Generation != tGen || tgt.BuffVersions[effect] != ver {
						return
					}
					_, _ = src.Damage(ar, tgt, rawCopy, DamageOptions{
						School:           combatmath.SchoolTrue,
						Periodic:         true,
						SourceGeneration: sGen,
						HasSourceGen:     true,
					}, curMS)
				})
			}
		}
	case 2300:
		actor.Cleanse(a, nowMS)
		actor.ApplyBuff(a, BuffSpec{TemplateID: 510711, SourceID: actor.ID}, nowMS)
		actor.ApplyBuff(a, BuffSpec{TemplateID: 510720, SourceID: actor.ID}, nowMS)
	case 2400:
		for _, buffID := range []int{effect, effect + 10, effect + 20, effect + 30, 510841} {
			target.ApplyBuff(a, BuffSpec{TemplateID: buffID, SourceID: actor.ID}, nowMS)
		}
	case 2600:
		actor.ApplyBuff(a, BuffSpec{TemplateID: 510901, SourceID: actor.ID}, nowMS)
		actor.ApplyBuff(a, BuffSpec{TemplateID: 510911, SourceID: actor.ID}, nowMS)
	case 2700:
		actor.ApplyBuff(a, BuffSpec{TemplateID: 511101, SourceID: actor.ID}, nowMS)
		actor.ApplyBuff(a, BuffSpec{TemplateID: 511111, SourceID: actor.ID}, nowMS)
		for _, enemy := range GuildNearby(a, actor, 240, nowMS, false, false) {
			if !enemy.CCImmune(a, false, nowMS) && !enemy.InStasis(nowMS) {
				originInt := enemy.PrepareDisplacement(a, nowMS, false, false)
				origin := geometry.Point{X: float64(originInt.X), Y: float64(originInt.Y)}
				length := geometry.Dist(start, origin)
				var end geometry.Point
				if length > 0 {
					scale := 1.0 + 240.0/length
					end = geometry.Point{
						X: float64(pycompat.Round(start.X + (origin.X-start.X)*scale)),
						Y: float64(pycompat.Round(start.Y + (origin.Y-start.Y)*scale)),
					}
				} else {
					end = geometry.Point{X: origin.X + 240, Y: origin.Y}
				}
				dur := enemy.SetMotion(a, origin, end, 720, 0, 1, nowMS)
				enemy.ForcedUntil.Set(nowMS + dur)
			}
			enemy.ApplyBuff(a, BuffSpec{TemplateID: 511113, SourceID: actor.ID}, nowMS)
		}
	case 2750:
		for _, buffID := range []int{511201, 511202, 511203, 511204} {
			actor.ApplyBuff(a, BuffSpec{TemplateID: buffID, SourceID: actor.ID}, nowMS)
		}
		actorID := actor.ID
		gen := actor.Generation
		a.Queue(nowMS+3000, func(ar *Arena, curMS int64) {
			cur, ok := ar.Actor(actorID)
			if ok && cur.Generation == gen {
				NotifyGuildSlot(ar, st, cur, curMS, true)
			}
		})
	case 2900:
		actor.ApplyBuff(a, BuffSpec{TemplateID: 510501, SourceID: actor.ID}, nowMS)
		actor.ApplyBuff(a, BuffSpec{TemplateID: 510510, SourceID: actor.ID}, nowMS)
	case 3000:
		aimed := guildAimed(start, dest, 288)
		blinkDest := actor.BlinkDestination(a, start, aimed, nowMS)
		actorID := actor.ID
		gen := actor.Generation
		a.Queue(nowMS+50, func(ar *Arena, curMS int64) {
			cur, ok := ar.Actor(actorID)
			if !ok || !cur.Alive || cur.Generation != gen || cur.Blocked(ar, "move", curMS) || cur.SkillSealed(ar, 4, curMS) {
				return
			}
			curPos := cur.PositionAt(curMS)
			finalPos := cur.BlinkDestination(ar, curPos, geometry.Point{X: float64(blinkDest.X), Y: float64(blinkDest.Y)}, curMS)
			cur.Position = finalPos
			cur.Motion = nil
			ar.EmitPacket(EncodeStopMove(ar.SceneID, uint32(cur.ID), int16(finalPos.X), int16(finalPos.Y)))
		})
	case 3100:
		for _, enemy := range GuildNearby(a, actor, 192, nowMS, false, true) {
			var missing, dmg apd.Decimal
			_ = a.DecCtx.Sub(&missing, enemy.MaxHP, enemy.HP)
			if missing.Cmp(zero) < 0 {
				missing.Set(zero)
			}
			_ = a.DecCtx.Mul(&dmg, &missing, pycompat.MustDecimal("0.2"))
			_, _ = actor.Damage(a, enemy, &dmg, DamageOptions{School: combatmath.SchoolTrue}, nowMS)
		}
	case 3200:
		target.ApplyBuff(a, BuffSpec{TemplateID: 511501, SourceID: actor.ID}, nowMS)
		if !target.IsNPC {
			target.ApplyBuff(a, BuffSpec{TemplateID: 511511, SourceID: actor.ID}, nowMS)
		}
		var dmg apd.Decimal
		if target.IsNPC {
			dmg.SetInt64(2000)
		} else {
			_ = a.DecCtx.Mul(&dmg, target.MaxHP, pycompat.MustDecimal("0.05"))
		}
		_, _ = actor.Damage(a, target, &dmg, DamageOptions{School: combatmath.SchoolTrue}, nowMS)
	case 3300:
		handled := false
		if red, ok := actor.Behavior.(ENextChargeReducer); ok {
			handled = red.ReduceENextCharge(a, actor, 10000, nowMS)
			if handled {
				actor.Update(a, nowMS)
			}
		}
		if !handled && actor.Cooldowns != nil {
			if cd, ok := actor.Cooldowns.Get(1); ok {
				if cd.NextCharge.Active {
					cd.NextCharge.Set(max64(nowMS, cd.NextCharge.AtMS-10000))
					actor.Update(a, nowMS)
				} else if cd.End.Active {
					cd.End.Set(max64(nowMS, cd.End.AtMS-10000))
				}
			}
		}
		a.EmitPacket(actor.CooldownPacket(a, 1, nowMS))
	default:
		panic(fmt.Sprintf("unknown Guild skill group %d", group))
	}

	NotifyGuildSlot(a, st, actor, nowMS, group == 2750)
	return true
}

// BreakGuildStealth removes Guild stealth buffs 510501 and 510510 if active (guild_combat.py::break_stealth).
func BreakGuildStealth(a *Arena, actor *TankActor, nowMS int64) {
	if a == nil || actor == nil {
		return
	}
	for _, buffID := range []int{510501, 510510} {
		if actor.HasBuff(buffID, nowMS) {
			actor.RemoveBuffByTemplate(a, buffID, nowMS)
		}
	}
}

// EnhanceGuildExtraShots spawns Guild split (510401 -> 105) or burst (510301 -> 106) extra basic projectiles
// matching guild_combat.py::extra_shots.
func EnhanceGuildExtraShots(a *Arena, st *GuildActorState, actor *TankActor, proj *FlightProjectile, opts ShootOptions, nowMS int64) {
	if a == nil || st == nil || actor == nil || proj == nil {
		return
	}
	var mode int
	switch {
	case actor.HasBuff(510401, nowMS):
		mode = 105
	case actor.HasBuff(510301, nowMS):
		mode = 106
	default:
		return
	}
	if !actor.Alive || actor.IsNPC {
		return
	}
	if !opts.Basic || opts.Proc || opts.Reflected || opts.Target != nil || len(proj.Hits) > 0 || proj.SkillTemplate == 386100 {
		return
	}
	if proj.SkillTemplate != actor.BasicSkillID {
		return
	}
	for _, b := range actor.Buffs.Values() {
		if b.TemplateID == 30103 || b.TemplateID == 30104 || b.TemplateID == 510301 || b.TemplateID == 510401 || !b.End.Active || b.End.AtMS <= nowMS {
			continue
		}
		if !b.xmlCached && a.Catalog != nil {
			b.populateXMLCache(a)
		}
		if b.EffectType == 24 || b.EffectType == 25 || b.EffectType == 52 {
			return
		}
	}
	if st.LastShotMS == nowMS && st.LastShotSkill == proj.SkillTemplate {
		return
	}
	st.LastShotMS = nowMS
	st.LastShotSkill = proj.SkillTemplate

	dx := proj.End.X - proj.Start.X
	dy := proj.End.Y - proj.Start.Y
	length := math.Hypot(dx, dy)
	baseAngle := math.Atan2(dy, dx)
	durMS := max64(1, proj.Finish.AtMS-proj.Begin.AtMS)

	for _, i := range []int{1, 2} {
		if mode == 105 {
			deg := -15.0
			if i == 2 {
				deg = 15.0
			}
			ang := baseAngle + deg*math.Pi/180.0
			extraEnd := geometry.Point{
				X: float64(pycompat.Round(proj.Start.X + length*math.Cos(ang))),
				Y: float64(pycompat.Round(proj.Start.Y + length*math.Sin(ang))),
			}
			actor.launchMapAmmoExtra(a, proj, proj.Start, extraEnd, durMS, nowMS)
		} else {
			gen := actor.Generation
			actorID := actor.ID
			delay := int64(i) * 100
			dirX, dirY := dx, dy
			tplProj := proj
			a.Queue(nowMS+delay, func(ar *Arena, curMS int64) {
				cur, ok := ar.Actor(actorID)
				if !ok || !cur.Alive || cur.Generation != gen {
					return
				}
				curStart := cur.PositionAt(curMS)
				curEnd := geometry.Point{X: curStart.X + dirX, Y: curStart.Y + dirY}
				cur.launchMapAmmoExtra(ar, tplProj, curStart, curEnd, durMS, curMS)
			})
		}
	}
}
