package tanks

import (
	"math"
	"strconv"

	"github.com/cockroachdb/apd/v3"

	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/combatmath"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/gamedata"
	"github.com/bangbang/server-go/internal/pycompat"
)

var (
	fireGodSlots = map[int]int{0: 380100, 1: 380201, 2: 380301, 10: 380401}
	fireGodBurns = []int{380121, 380122, 380123, 380124, 380125}
)

type fireGodMark struct {
	template    int
	stacks      int
	version     int
	end         arena.Deadline
	nextStackAt arena.Deadline
	power       *apd.Decimal
	srcGen      int
	targetGen   int
}

type fireGodTrail struct {
	end        arena.Deadline
	previous   geometry.Point
	power      *apd.Decimal
	generation int
}

type fireGodCast struct {
	dest       geometry.Point
	power      *apd.Decimal
	generation int
}

// FireGodBehavior ports server/domain/actions/firegod_actions.py (10000105).
type FireGodBehavior struct {
	arena.BaseBehavior
	marks map[int]*fireGodMark
	ready *fireGodCast
	jump  *fireGodCast
	trail *fireGodTrail
}

func newFireGodBehavior(_ *gamedata.Catalog) *FireGodBehavior {
	return &FireGodBehavior{marks: make(map[int]*fireGodMark)}
}

// HandlesSlot0Cast prevents TankActor.executeCast from falling back to generic physical shots on rejected slot-0 casts.
func (f *FireGodBehavior) HandlesSlot0Cast() bool { return true }

// IsReady reports whether FireGod is in 300ms E ready windup or jump.
func (f *FireGodBehavior) IsReady() bool { return f.ready != nil || f.jump != nil }

func (f *FireGodBehavior) syncCooldownSlots(self *arena.TankActor) {
	if self == nil || self.Cooldowns == nil {
		return
	}
	for _, slot := range []int{0, 1, 2, 10} {
		skillID := fireGodSlots[slot]
		cs, ok := self.Cooldowns.Get(slot)
		if !ok {
			self.Cooldowns.Set(slot, &arena.CooldownSlot{Slot: slot, SkillID: skillID})
		} else if cs.SkillID == 0 {
			cs.SkillID = skillID
		}
	}
}

func (f *FireGodBehavior) meleeStage(self *arena.TankActor, nowMS int64) int {
	for i := 0; i < 3; i++ {
		if self.HasBuff(380402+i, nowMS) {
			return i
		}
	}
	return -1
}

func (f *FireGodBehavior) emitCD(a *arena.Arena, self *arena.TankActor, slot int, changed bool, nowMS int64) {
	skill := fireGodSlots[slot]
	if slot == 0 {
		if st := f.meleeStage(self, nowMS); st >= 0 {
			skill = 380141 + st
		}
	}
	emitCooldownSlot(a, self, skill, slot, -1, self.CooldownEnd(slot), 0, changed)
}

func (f *FireGodBehavior) CooldownPacket(_ *arena.Arena, self *arena.TankActor, slot int, nowMS int64) *arena.Packet {
	skill, ok := fireGodSlots[slot]
	if !ok {
		return nil
	}
	if slot == 0 {
		if st := f.meleeStage(self, nowMS); st >= 0 {
			skill = 380141 + st
		}
	}
	pkt := arena.EncodeCooldown(uint32(skill), uint8(slot), -1, uint64(self.CooldownEnd(slot)), 0, uint32(self.ID))
	return &pkt
}

func (f *FireGodBehavior) emitBasicSlot(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	f.emitCD(a, self, 0, true, nowMS)
	f.emitCD(a, self, 0, false, nowMS)
}

func (f *FireGodBehavior) OnSpawn(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	f.syncCooldownSlots(self)
	applyBuffIDs(a, self, self, nowMS, 380101, 380102)
	f.emitBasicSlot(a, self, nowMS)
}

func (f *FireGodBehavior) RemoveBuff(a *arena.Arena, self *arena.TankActor, buff *arena.BuffInstance, nowMS int64) {
	if buff != nil && (buff.TemplateID == 380402 || buff.TemplateID == 380403 || buff.TemplateID == 380404) {
		f.emitBasicSlot(a, self, nowMS)
	}
}

func (f *FireGodBehavior) validMark(target *arena.TankActor, mark *fireGodMark, nowMS int64, final bool) bool {
	if f.marks[target.ID] != mark || !target.Alive || target.Generation != mark.targetGen || target.BuffVersion(mark.template) != mark.version {
		return false
	}
	if final {
		return nowMS <= mark.end.AtMS
	}
	return nowMS < mark.end.AtMS && target.HasBuff(mark.template, nowMS)
}

func (f *FireGodBehavior) BurningCount(a *arena.Arena, self *arena.TankActor, nowMS int64) int {
	return f.burningCount(a, self, nowMS)
}

func (f *FireGodBehavior) burningCount(a *arena.Arena, self *arena.TankActor, nowMS int64) int {
	if !self.Alive {
		return 0
	}
	cnt := 0
	for id, m := range f.marks {
		if tgt, ok := a.Actor(id); ok && m.srcGen == self.Generation && f.validMark(tgt, m, nowMS, false) {
			cnt++
		}
	}
	return cnt
}

func (f *FireGodBehavior) AttrBonus(a *arena.Arena, self *arena.TankActor, attr int, nowMS int64) *apd.Decimal {
	if attr == 5 && self.HasBuff(380146, nowMS) {
		return pycompat.MustDecimal("-0.1")
	}
	return nil
}

func (f *FireGodBehavior) DamageBonus(a *arena.Arena, self, _ *arena.TankActor, _ arena.DamageOptions, nowMS int64) *apd.Decimal {
	cnt := f.burningCount(a, self, nowMS)
	if cnt <= 0 {
		return nil
	}
	return decAdd(a.DecCtx, pycompat.DecimalFromInt(1), decMulStr(a.DecCtx, pycompat.DecimalFromInt(int64(cnt)), "0.1"))
}

func (f *FireGodBehavior) burn(a *arena.Arena, self, target *arena.TankActor, power *apd.Decimal, gen int, nowMS int64) {
	if !target.Alive || target.InStasis(nowMS) || a.Finished() || (target.Behavior != nil && target.Behavior.RejectBuff(a, target, arena.BuffSpec{EffectType: 201, SourceID: self.ID, Harmful: target.Camp != self.Camp}, nowMS)) {
		return
	}
	old := f.marks[target.ID]
	valid := old != nil && old.srcGen == gen && f.validMark(target, old, nowMS, false)
	stacks := 0
	var nextStack int64
	if valid {
		stacks = old.stacks
		nextStack = old.nextStackAt.AtMS
	}
	if !valid || nowMS >= nextStack {
		stacks = min(5, stacks+1)
		nextStack = nowMS + 100
	}
	for _, b := range fireGodBurns {
		if target.HasBuff(b, nowMS) {
			target.RemoveBuffByTemplate(a, b, nowMS)
		}
	}
	tmpl := fireGodBurns[stacks-1]
	prevVer := target.BuffVersion(tmpl)
	applyBuffIDs(a, self, target, nowMS, tmpl)
	ver := target.BuffVersion(tmpl)
	if ver == prevVer || !target.HasBuff(tmpl, nowMS) || target.BuffSource(tmpl) != self.ID {
		return
	}
	mark := old
	if !valid {
		mark = &fireGodMark{}
		a.RegisterDeadline(&mark.end, &mark.nextStackAt)
	}
	mark.template = tmpl
	mark.stacks = stacks
	mark.version = ver
	mark.end.Set(nowMS + 3000)
	mark.nextStackAt.Set(nextStack)
	mark.power = power
	mark.srcGen = gen
	mark.targetGen = target.Generation
	f.marks[target.ID] = mark
	if !valid {
		f.queueDot(a, self.ID, target.ID, mark, nowMS+1000)
	}
	if stacks == 5 && !target.HasBuff(380126, nowMS) && !target.HasBuff(380127, nowMS) {
		applyBuffIDs(a, self, target, nowMS, 380126)
		if inst, ok := target.BuffByTemplate(380126, nowMS); ok {
			tgtID, tgtGen, cVer := target.ID, target.Generation, inst.Version
			a.Queue(inst.End.AtMS, func(ar *arena.Arena, dueMS int64) {
				if t2, ok2 := ar.Actor(tgtID); ok2 && t2.Alive && t2.Generation == tgtGen && t2.BuffVersion(380126) == cVer {
					if owner, ok3 := ar.Actor(self.ID); ok3 {
						applyBuffIDs(ar, owner, t2, dueMS, 380127)
					}
				}
			})
		}
	}
	if self.Alive && gen == self.Generation {
		applyBuffIDs(a, self, self, nowMS, 380146, 380147)
	}
}

func (f *FireGodBehavior) queueDot(a *arena.Arena, ownerID, tgtID int, mark *fireGodMark, atMS int64) {
	a.Queue(atMS, func(ar *arena.Arena, dueMS int64) {
		tgt, ok := ar.Actor(tgtID)
		if !ok {
			return
		}
		if !f.validMark(tgt, mark, dueMS, true) {
			if f.marks[tgtID] == mark {
				delete(f.marks, tgtID)
			}
			return
		}
		owner, ok2 := ar.Actor(ownerID)
		if !ok2 {
			return
		}
		raw := decMul(ar.DecCtx, decMulStr(ar.DecCtx, mark.power, "0.25"), pycompat.DecimalFromInt(int64(mark.stacks)))
		_, _ = owner.Damage(ar, tgt, raw, arena.DamageOptions{
			School:   combatmath.SchoolTrue,
			Periodic: true,
		}, dueMS)
		if ar.Finished() {
			return
		}
		if owner.Alive && mark.srcGen == owner.Generation && dueMS < mark.end.AtMS {
			applyBuffIDs(ar, owner, owner, dueMS, 380146, 380147)
		}
		if f.marks[tgtID] == mark {
			if dueMS < mark.end.AtMS {
				f.queueDot(ar, ownerID, tgtID, mark, dueMS+1000)
			} else {
				delete(f.marks, tgtID)
			}
		}
	})
}

func (f *FireGodBehavior) hit(a *arena.Arena, self, target *arena.TankActor, raw, power *apd.Decimal, gen int, nowMS int64) {
	out := dealSchoolDamage(a, self, target, raw, combatmath.SchoolEnergy, 0, nowMS)
	if out.Applied && out.Result.HPLoss != nil && out.Result.HPLoss.Sign() > 0 {
		f.burn(a, self, target, power, gen, nowMS)
	}
}

func (f *FireGodBehavior) OnTargetDeath(a *arena.Arena, self *arena.TankActor, victim *arena.TankActor, nowMS int64) {
	mark, ok := f.marks[victim.ID]
	delete(f.marks, victim.ID)
	if !ok || victim.Generation != mark.targetGen || nowMS > mark.end.AtMS || victim.BuffVersion(mark.template) != mark.version {
		return
	}
	pos := victim.PositionAt(nowMS)
	objID := a.AddObject(380160+mark.stacks, self.Camp, self.ID, intPoint(pos))
	ownerID := self.ID
	a.Queue(nowMS+300, func(ar *arena.Arena, dueMS int64) {
		ar.RemoveObject(objID, false)
		cur, ok := ar.Actor(ownerID)
		if !ok {
			return
		}
		mDec := decAdd(ar.DecCtx, pycompat.DecimalFromInt(1), decMulStr(ar.DecCtx, pycompat.DecimalFromInt(int64(mark.stacks-1)), "0.25"))
		raw := decMul(ar.DecCtx, mark.power, mDec)
		for _, tgt := range areaEnemyTargets(ar, cur, pos, 168, dueMS) {
			dealSchoolDamage(ar, cur, tgt, raw, combatmath.SchoolTrue, 0, dueMS)
		}
	})
}

func (f *FireGodBehavior) Speed(_ *arena.Arena, _ *arena.TankActor, base float64, _ int64) float64 {
	if f.ready != nil || f.jump != nil {
		return 0
	}
	return base
}

func (f *FireGodBehavior) Blocked(_ *arena.Arena, _ *arena.TankActor, _ string, _ int64) bool {
	return f.ready != nil || f.jump != nil
}

func (f *FireGodBehavior) Update(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	if f.ready != nil && self.SkillSealed(a, 1, nowMS) {
		f.Interrupt(a, self, "sealed", nowMS)
	}
}

func (f *FireGodBehavior) Interrupt(a *arena.Arena, self *arena.TankActor, _ string, nowMS int64) {
	if f.ready != nil {
		f.ready = nil
		a.EmitPacket(arena.EncodeInterrupt(uint32(self.ID), 380201))
	}
	if f.jump != nil {
		f.jump = nil
		pos := intPoint(self.PositionAt(nowMS))
		self.Position = pos
		self.Motion = nil
		self.ForcedUntil.Set(nowMS)
		a.QueueSceneUpdate().Moves = append(a.QueueSceneUpdate().Moves, arena.MoveEvent{
			Owner:     uint32(self.ID),
			X:         int16(pos.X),
			Y:         int16(pos.Y),
			Speed:     0,
			Direction: 8,
			Kind:      5,
		})
	}
	if !self.Alive {
		f.trail = nil
	}
	self.SyncSpeed(a, nowMS)
}

func (f *FireGodBehavior) beginTrail(a *arena.Arena, self *arena.TankActor, power *apd.Decimal, nowMS int64) {
	tr := &fireGodTrail{previous: self.PositionAt(nowMS), power: power, generation: self.Generation}
	tr.end.Set(nowMS + 2000)
	a.RegisterDeadline(&tr.end)
	f.trail = tr
	f.queueTrail(a, self.ID, tr, nowMS+300)
	applyBuffIDs(a, self, self, nowMS, 380111)
}

func (f *FireGodBehavior) queueTrail(a *arena.Arena, ownerID int, tr *fireGodTrail, atMS int64) {
	a.Queue(atMS, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(ownerID)
		if !ok || f.trail != tr || !cur.Alive || cur.Generation != tr.generation || dueMS > tr.end.AtMS {
			return
		}
		pos := cur.PositionAt(dueMS)
		if geometry.Dist(pos, tr.previous) > 0 {
			id := ar.AddObject(380144, cur.Camp, cur.ID, intPoint(pos))
			tr.previous = pos
			var lavaEnd arena.Deadline
			lavaEnd.Set(dueMS + 6000)
			ar.RegisterDeadline(&lavaEnd)
			f.queueLava(ar, ownerID, id, pos, tr.power, tr.generation, &lavaEnd, dueMS+1000)
		}
		f.queueTrail(ar, ownerID, tr, dueMS+300)
	})
}

func (f *FireGodBehavior) queueLava(a *arena.Arena, ownerID int, objID uint32, pos geometry.Point, power *apd.Decimal, gen int, end *arena.Deadline, atMS int64) {
	a.Queue(atMS, func(ar *arena.Arena, dueMS int64) {
		if cur, ok := ar.Actor(ownerID); ok {
			for _, tgt := range areaEnemyTargets(ar, cur, pos, 72, dueMS) {
				f.burn(ar, cur, tgt, power, gen, dueMS)
			}
		}
		if dueMS < end.AtMS {
			f.queueLava(ar, ownerID, objID, pos, power, gen, end, dueMS+1000)
		} else {
			ar.RemoveObject(objID, false)
		}
	})
}

func (f *FireGodBehavior) radial(a *arena.Arena, self *arena.TankActor, pos geometry.Point, maxMult string, cast *fireGodCast, space bool, nowMS int64) {
	for _, tgt := range areaEnemyTargets(a, self, pos, 192, nowMS) {
		d := geometry.Dist(pos, tgt.PositionAt(nowMS))
		dDec, _, _ := apd.NewFromString(strconv.FormatFloat(d, 'f', -1, 64))
		var dDiv, factor apd.Decimal
		_ = a.DecCtx.Quo(&dDiv, dDec, pycompat.DecimalFromInt(384))
		_ = a.DecCtx.Sub(&factor, pycompat.DecimalFromInt(1), &dDiv)
		raw := decMul(a.DecCtx, decMulStr(a.DecCtx, cast.power, maxMult), &factor)
		f.hit(a, self, tgt, raw, cast.power, cast.generation, nowMS)
		if a.Finished() {
			return
		}
		if space {
			if d <= 96 {
				applyBuffIDs(a, self, tgt, nowMS, 380312)
			}
		} else {
			applyBuffIDs(a, self, tgt, nowMS, 380212)
			if inst, ok := tgt.BuffByTemplate(380212, nowMS); ok {
				tgtID, tgtGen, ver := tgt.ID, tgt.Generation, inst.Version
				ownerID := self.ID
				a.Queue(inst.End.AtMS, func(ar *arena.Arena, dueMS int64) {
					if t2, ok2 := ar.Actor(tgtID); ok2 && t2.Alive && t2.Generation == tgtGen && t2.BuffVersion(380212) == ver {
						if cur, ok3 := ar.Actor(ownerID); ok3 {
							applyBuffDur(ar, cur, t2, 380213, 1500, dueMS)
						}
					}
				})
			}
		}
	}
}

func (f *FireGodBehavior) Cast(a *arena.Arena, self *arena.TankActor, req arena.CastRequest, nowMS int64) bool {
	slot := req.Slot
	skillID, ok := fireGodSlots[slot]
	if !ok || self.Blocked(a, "attack", nowMS) || self.SkillSealed(a, slot, nowMS) || self.CooldownEnd(slot) > nowMS {
		return false
	}
	start := ptFromInt(req.Start)
	dest := ptFromInt(req.Dest)
	if (slot == 0 || slot == 1) && (!a.Map.Inside(dest) || start == dest) {
		return false
	}
	power := self.CombatStat(a, "iEgAtk", nowMS)
	baseCD := map[int]int64{0: self.FireIntervalMS(a, nowMS), 1: 8000, 2: 20000, 10: 8000}[slot]
	self.SetCooldown(slot, skillID, nowMS+self.SkillCooldown(a, baseCD, slot))
	if slot != 0 {
		f.beginTrail(a, self, power, nowMS)
	}
	ownerID := self.ID
	switch slot {
	case 0:
		st := f.meleeStage(self, nowMS)
		if st < 0 {
			self.Shoot(a, dest, arena.ShootOptions{
				SkillTemplate: 380100,
				School:        combatmath.SchoolEnergy,
				Basic:         true,
				Raw:           power,
				Start:         &start,
			}, nowMS)
			if a.ActiveCaster != self {
				f.emitCD(a, self, 0, false, nowMS)
			}
			return true
		}
		emitSkillScene(a, self, 380141+st, start, dest, 0)
		dx, dy := dest.X-start.X, dest.Y-start.Y
		rad := 192.0
		if st == 2 {
			rad = 216.0
		}
		hit := false
		for _, tgt := range areaEnemyTargets(a, self, start, rad, nowMS) {
			tp := tgt.PositionAt(nowMS)
			if st < 2 && ((tp.X-start.X)*dx+(tp.Y-start.Y)*dy) < 0 {
				continue
			}
			out, _ := self.Damage(a, tgt, decMulStr(a.DecCtx, power, "1.5"), arena.DamageOptions{
				School:    combatmath.SchoolEnergy,
				Basic:     true,
				Lifesteal: pycompat.MustDecimal("0.75"),
			}, nowMS)
			if out.Applied && out.Result.HPLoss != nil && out.Result.HPLoss.Sign() > 0 {
				hit = true
			}
		}
		self.RemoveBuffByTemplate(a, 380402+st, nowMS)
		if st < 2 {
			applyBuffIDs(a, self, self, nowMS, 380403+st)
		} else {
			self.RemoveBuffByTemplate(a, 380411, nowMS)
		}
		if hit {
			rem := max64(0, self.CooldownEnd(1)-nowMS)
			self.SetCooldown(1, 380201, nowMS+pycompat.Round(float64(rem)*0.9))
			f.emitCD(a, self, 1, false, nowMS)
		}
		f.emitBasicSlot(a, self, nowMS)
	case 1:
		if d := geometry.Dist(start, dest); d > 480 {
			dest = geometry.PointAt(start, dest, 480.0/d)
		}
		forcedUntil := int64(0)
		if self.ForcedUntil.Active {
			forcedUntil = self.ForcedUntil.AtMS
		}
		hadForcedMotion := self.Motion != nil && (self.Motion.Kind != 0 || forcedUntil > nowMS) && self.Motion.End.AtMS > nowMS
		body := self.PrepareDisplacement(a, nowMS, false, false)
		if !hadForcedMotion || self.Motion != nil {
			body = req.Start
		}
		cast := &fireGodCast{dest: dest, power: power, generation: self.Generation}
		f.ready = cast
		self.Position = body
		self.Motion = nil
		objID := a.AddObject(380221, self.Camp, self.ID, intPoint(start))
		a.Queue(nowMS+300, func(ar *arena.Arena, dueMS int64) {
			ar.RemoveObject(objID, false)
			cur, ok := ar.Actor(ownerID)
			if !ok || f.ready != cast || !cur.Alive || cur.Generation != cast.generation {
				return
			}
			if cur.SkillSealed(ar, 1, dueMS) {
				f.Interrupt(ar, cur, "sealed", dueMS)
				return
			}
			f.ready = nil
			f.jump = cast
			curStart := cur.PositionAt(dueMS)
			mvDest := ptFromInt(cur.MoveDestination(ar, curStart, cast.dest, dueMS))
			spd := math.Max(1, geometry.Dist(curStart, mvDest)*2)
			dur := cur.SetMotion(ar, curStart, mvDest, spd, 8, 4, dueMS)
			cur.ForcedUntil.Set(dueMS + dur)
			id2 := ar.AddObject(380202, cur.Camp, cur.ID, intPoint(mvDest))
			ar.Queue(dueMS+200, func(ar2 *arena.Arena, _ int64) { ar2.RemoveObject(id2, false) })
			applyBuffIDs(ar, cur, cur, dueMS, 380203)
			if cur.Motion != nil {
				mvPt := intPoint(cur.Motion.Dest)
				ar.QueueSceneUpdate().Moves = append(ar.QueueSceneUpdate().Moves, arena.MoveEvent{
					Owner:     uint32(cur.ID),
					X:         int16(mvPt.X),
					Y:         int16(mvPt.Y),
					Speed:     int16(pycompat.Round(spd)),
					Direction: 8,
					Kind:      4,
				})
			}
			ar.Queue(dueMS+550, func(ar2 *arena.Arena, landMS int64) {
				cur2, ok := ar2.Actor(ownerID)
				if !ok || f.jump != cast || !cur2.Alive || cur2.Generation != cast.generation {
					return
				}
				pos := cur2.PositionAt(landMS)
				f.jump = nil
				cur2.Position = intPoint(pos)
				cur2.Motion = nil
				cur2.ForcedUntil.Set(landMS)
				emitSkillScene(ar2, cur2, 380211, pos, pos, cur2.ID)
				f.radial(ar2, cur2, pos, "2.29", cast, false, landMS)
				if ar2.Finished() {
					return
				}
				applyBuffDur(ar2, cur2, cur2, 380214, 2000, landMS)
				applyBuffDur(ar2, cur2, cur2, 380215, 2000, landMS)
				cur2.SyncSpeed(ar2, landMS)
			})
		})
		emitSkillReadyScene(a, self, 380201, start, dest, 0)
		self.SyncSpeed(a, nowMS)
	case 2:
		applyBuffIDs(a, self, self, nowMS, 380301, 380302)
		cast := &fireGodCast{power: power, generation: self.Generation}
		a.Queue(nowMS+2000, func(ar *arena.Arena, dueMS int64) {
			cur, ok := ar.Actor(ownerID)
			if !ok || !cur.Alive || cur.Generation != cast.generation {
				return
			}
			pos := cur.PositionAt(dueMS)
			emitSkillScene(ar, cur, 380311, pos, pos, cur.ID)
			f.radial(ar, cur, pos, "7.25", cast, true, dueMS)
		})
	case 10:
		removeBuffIDs(a, self, nowMS, 380402, 380403, 380404)
		applyBuffIDs(a, self, self, nowMS, 380401, 380402, 380411)
		self.AddBuffShield(a, 380413, decMulStr(a.DecCtx, power, "1.5"), self, 0, false, nowMS)
		f.emitBasicSlot(a, self, nowMS)
	}
	if a.ActiveCaster != self {
		f.emitCD(a, self, slot, false, nowMS)
	}
	return true
}
