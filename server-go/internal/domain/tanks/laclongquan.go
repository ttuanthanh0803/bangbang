package tanks

import (
	"math"

	"github.com/cockroachdb/apd/v3"

	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/combatmath"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/pycompat"
)

var lacSlots = map[int]int{0: 387100, 1: 387201, 2: 387301, 10: 387401}

type lacDash struct {
	previous   arena.Deadline
	motion     *arena.MotionState
	generation int
	power      *apd.Decimal
	dx, dy     float64
	distance   float64
	speed      float64
	second     bool
	hits       map[arena.ActorGenKey]bool
}

type lacForm struct {
	end        arena.Deadline
	used       bool
	generation int
}

// LacLongQuanBehavior implements tank 10000094 (LacLongQuan).
type LacLongQuanBehavior struct {
	arena.BaseBehavior
	dash           *lacDash
	form           *lacForm
	eSecondUntil   arena.Deadline
	eGapUntil      arena.Deadline
	passiveReadyAt arena.Deadline
}

// NewLacLongQuanBehavior constructs a LacLongQuan tank behavior.
func NewLacLongQuanBehavior() arena.TankBehavior {
	return &LacLongQuanBehavior{}
}

func (t *LacLongQuanBehavior) HandlesSlot0Cast() bool {
	return true
}

func isLacStructure(target *arena.TankActor) bool {
	if target == nil {
		return false
	}
	return target.IsMapTurret || target.IsBase ||
		target.Name == "map_turret" || target.Name == "base" ||
		(target.Stats != nil && (target.Stats["map_turret"] == "1" || target.Stats["base"] == "1"))
}

func isLacNonTank(target *arena.TankActor) bool {
	if target == nil {
		return true
	}
	return target.NPCTemplateID != 0 || target.IsNPC || target.IsMapObject || target.IsSummon
}

func emitLacMoveScene(a *arena.Arena, self *arena.TankActor, dest geometry.IntPoint, speed int16, kind uint8) {
	a.QueueSceneUpdate().Moves = append(a.QueueSceneUpdate().Moves, arena.MoveEvent{
		Owner:     uint32(self.ID),
		X:         int16(dest.X),
		Y:         int16(dest.Y),
		Speed:     speed,
		Direction: 8,
		Kind:      kind,
	})
}

func (t *LacLongQuanBehavior) syncCooldownSlots(self *arena.TankActor) {
	if self == nil || self.Cooldowns == nil {
		return
	}
	for _, slot := range []int{0, 1, 2, 10} {
		skillID := lacSlots[slot]
		cs, ok := self.Cooldowns.Get(slot)
		if !ok {
			self.Cooldowns.Set(slot, &arena.CooldownSlot{Slot: slot, SkillID: skillID})
		} else if cs.SkillID == 0 {
			cs.SkillID = skillID
		}
	}
}

func (t *LacLongQuanBehavior) CooldownPacket(a *arena.Arena, self *arena.TankActor, slot int, nowMS int64) *arena.Packet {
	skill, ok := lacSlots[slot]
	if !ok {
		return nil
	}
	endMS := self.CooldownEnd(slot)
	if slot == 0 && t.form != nil {
		skill = 387311
	}
	if slot == 1 && t.eSecondUntil.Active && nowMS < t.eSecondUntil.AtMS {
		skill = 387231
		endMS = t.eGapUntil.AtMS
	}
	if slot == 2 && t.form != nil {
		skill = 387321
		if b, ok := self.BuffByTemplate(387313, nowMS); ok && b.Stacks >= 4 {
			skill = 387331
		}
		if !t.form.used {
			endMS = 0
		}
	}
	pkt := arena.EncodeCooldown(uint32(skill), uint8(slot), -1, uint64(max64(0, endMS)), 0, uint32(self.ID))
	return &pkt
}

func (t *LacLongQuanBehavior) emitCD(a *arena.Arena, self *arena.TankActor, slot int, changed bool, nowMS int64) {
	skill := lacSlots[slot]
	endMS := self.CooldownEnd(slot)
	if slot == 0 && t.form != nil {
		skill = 387311
	}
	if slot == 1 && t.eSecondUntil.Active && nowMS < t.eSecondUntil.AtMS {
		skill = 387231
		endMS = t.eGapUntil.AtMS
	}
	if slot == 2 && t.form != nil {
		skill = 387321
		if b, ok := self.BuffByTemplate(387313, nowMS); ok && b.Stacks >= 4 {
			skill = 387331
		}
		if !t.form.used {
			endMS = 0
		}
	}
	emitCooldownSlot(a, self, skill, slot, -1, endMS, 0, changed)
}

func (t *LacLongQuanBehavior) OnSpawn(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	a.RegisterDeadline(&t.eSecondUntil, &t.eGapUntil, &t.passiveReadyAt)
	t.dash, t.form = nil, nil
	t.eSecondUntil.Clear()
	t.eGapUntil.Clear()
	t.passiveReadyAt.Clear()
	t.syncCooldownSlots(self)
	self.AddBuffShield(a, 387101, decMulStr(a.DecCtx, self.MaxHP, "0.15"), self, -1, false, nowMS)
	for _, s := range []int{0, 1, 2} {
		t.emitCD(a, self, s, true, nowMS)
	}
}

func (t *LacLongQuanBehavior) AttrBonus(a *arena.Arena, self *arena.TankActor, attr int, nowMS int64) *apd.Decimal {
	if attr == 5 {
		if b, ok := self.BuffByTemplate(387313, nowMS); ok {
			st := max(1, b.Stacks)
			return decMulStr(a.DecCtx, pycompat.DecimalFromInt(int64(st)), "-0.05")
		}
	}
	return zeroDecimal()
}

func (t *LacLongQuanBehavior) Blocked(a *arena.Arena, self *arena.TankActor, action string, nowMS int64) bool {
	return t.dash != nil || t.BaseBehavior.Blocked(a, self, action, nowMS)
}

func (t *LacLongQuanBehavior) Interrupt(a *arena.Arena, self *arena.TankActor, _ string, nowMS int64) {
	if t.dash != nil {
		pos := self.StopPosition(a, nowMS, false)
		t.dash = nil
		self.Position = pos
		self.Motion = nil
		self.ForcedUntil.Set(nowMS)
		a.EmitPacket(arena.EncodeStopMove(a.SceneID, uint32(self.ID), int16(pos.X), int16(pos.Y)))
		removeBuffIDs(a, self, nowMS, 387201, 387206)
	}
	if !self.Alive && t.form != nil {
		self.SetCooldown(2, 387301, nowMS+self.SkillCooldown(a, 30000, 2))
		t.form = nil
	}
	self.SyncSpeed(a, nowMS)
}

func (t *LacLongQuanBehavior) RemoveBuff(a *arena.Arena, self *arena.TankActor, buff *arena.BuffInstance, nowMS int64) {
	if buff == nil {
		return
	}
	if buff.TemplateID == 387313 {
		for vis := 387351; vis <= 387354; vis++ {
			if self.HasBuff(vis, nowMS) {
				self.RemoveBuffByTemplate(a, vis, nowMS)
			}
		}
	}
	if buff.TemplateID == 387202 && t.eSecondUntil.Active && nowMS >= t.eSecondUntil.AtMS {
		t.eSecondUntil.Clear()
		t.emitCD(a, self, 1, true, nowMS)
	}
}

func (t *LacLongQuanBehavior) OnShieldBreak(a *arena.Arena, self *arena.TankActor, shieldID string, nowMS int64) {
	if shieldID != "387101" || !self.Alive {
		return
	}
	t.passiveReadyAt.Set(nowMS + 15000)
	gen := self.Generation
	ownerID := self.ID
	a.Queue(nowMS+15000, func(ar *arena.Arena, dueMS int64) {
		if cur, ok := ar.Actor(ownerID); ok && cur.Alive && cur.Generation == gen {
			cur.AddBuffShield(ar, 387101, decMulStr(ar.DecCtx, cur.MaxHP, "0.15"), cur, -1, false, dueMS)
		}
	})
	applyBuffIDs(a, self, self, nowMS, 387102, 387104)
	pos := self.PositionAt(nowMS)
	for _, tgt := range t.targets(a, self, pos, 192, nowMS) {
		dealSchoolDamage(a, self, tgt, decMulStr(a.DecCtx, self.CombatStat(a, "iAttack", nowMS), "2.31"), combatmath.SchoolPhysical, 387101, nowMS)
		if a.Finished() {
			return
		}
		applyBuffIDs(a, self, tgt, nowMS, 387105)
	}
}

func (t *LacLongQuanBehavior) targets(a *arena.Arena, self *arena.TankActor, pos geometry.Point, radius float64, nowMS int64) []*arena.TankActor {
	water := a.WaterWallRects(nowMS)
	var out []*arena.TankActor
	for _, tgt := range areaEnemyTargets(a, self, pos, radius, nowMS) {
		if _, hw := geometry.RectContact(pos, tgt.PositionAt(nowMS), water, 0); !hw {
			out = append(out, tgt)
		}
	}
	return out
}

func (t *LacLongQuanBehavior) HandleFlight(a *arena.Arena, self *arena.TankActor, proj *arena.FlightProjectile, nowMS int64) bool {
	if proj.SkillTemplate != 387311 {
		return false
	}
	piercingStep(a, self, proj, nowMS, false, 48.0, func(tgt *arena.TankActor) {
		for _, en := range t.targets(a, self, tgt.PositionAt(nowMS), 144, nowMS) {
			raw := proj.Raw
			if isLacStructure(en) {
				raw = decMulStr(a.DecCtx, raw, "0.5")
			}
			_, _ = self.Damage(a, en, raw, arena.DamageOptions{
				School:           combatmath.SchoolPhysical,
				Basic:            true,
				SkillID:          387311,
				SourceGeneration: proj.SourceGeneration,
				HasSourceGen:     true,
			}, nowMS)
			if a.Finished() {
				return
			}
			applyBuffIDs(a, self, en, nowMS, 387312, 387316)
		}
		if self.Alive && self.Generation == proj.SourceGeneration && t.form != nil {
			missing := decSub(a.DecCtx, self.MaxHP, self.HP)
			if missing.Sign() < 0 {
				missing = zeroDecimal()
			}
			_, _ = self.RestoreHP(a, decMulStr(a.DecCtx, missing, "0.05"), self, nowMS)
			cnt := 1
			if b, ok := self.BuffByTemplate(387313, nowMS); ok {
				cnt = min(5, b.Stacks+1)
			}
			self.ApplyBuff(a, arena.BuffSpec{TemplateID: 387313, SourceID: self.ID, Stacks: cnt, HasStacks: true}, nowMS)
			self.ApplyBuff(a, arena.BuffSpec{TemplateID: 387314, SourceID: self.ID, Stacks: cnt, HasStacks: true}, nowMS)
			vis := 387350 + min(cnt, 4)
			for o := 387351; o <= 387354; o++ {
				if o != vis && self.HasBuff(o, nowMS) {
					self.RemoveBuffByTemplate(a, o, nowMS)
				}
			}
			applyBuffIDs(a, self, self, nowMS, vis)
			if cnt >= 4 && !t.form.used {
				applyBuffDur(a, self, self, 387318, max64(1, t.form.end.AtMS-nowMS), nowMS)
			}
			t.emitCD(a, self, 2, true, nowMS)
		}
	})
	return true
}

func (t *LacLongQuanBehavior) stepDash(a *arena.Arena, ownerID int, cast *lacDash, atMS int64) {
	a.Queue(atMS, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(ownerID)
		if !ok || t.dash != cast || !cur.Alive {
			return
		}
		if cur.Motion != cast.motion {
			t.Interrupt(ar, cur, "reclip", dueMS)
			return
		}
		start := cur.PositionAt(cast.previous.AtMS)
		end := cur.PositionAt(dueMS)
		for _, tgt := range areaEnemyTargets(ar, cur, start, -1, dueMS) {
			key := arena.ActorGenKey{ID: tgt.ID, Generation: tgt.Generation}
			if cast.hits[key] {
				continue
			}
			if _, okC := arena.ActorContact(start, end, tgt, cast.previous.AtMS, dueMS, 36.0); !okC {
				continue
			}
			cast.hits[key] = true
			if tgt.Alive && !tgt.CCImmune(ar, false, dueMS) {
				o := ptFromInt(tgt.PrepareDisplacement(ar, dueMS, true, false))
				d := tgt.MoveDestination(ar, o, aimedPoint(o, geometry.Point{X: o.X + cast.dx, Y: o.Y + cast.dy}, cast.distance, true), dueMS)
				if d != intPoint(o) {
					dur := tgt.SetMotion(ar, o, ptFromInt(d), cast.speed, 8, 1, dueMS)
					tgt.ForcedUntil.Set(dueMS + dur)
					if tgt.Motion != nil {
						emitLacMoveScene(ar, tgt, intPoint(tgt.Motion.Dest), int16(cast.speed), 1)
					}
				}
			}
			if ar.Finished() {
				return
			}
		}
		if dueMS < cur.Motion.End.AtMS {
			cast.previous.Set(dueMS)
			t.stepDash(ar, ownerID, cast, min64(dueMS+20, cur.Motion.End.AtMS))
			return
		}
		cur.Position = cur.StopPosition(ar, dueMS, false)
		cur.Motion = nil
		cur.ForcedUntil.Set(dueMS)
		t.dash = nil
		removeBuffIDs(ar, cur, dueMS, 387201, 387206)
		ar.EmitPacket(arena.EncodeStopMove(ar.SceneID, uint32(cur.ID), int16(cur.Position.X), int16(cur.Position.Y)))
		b := 387203
		mult := "1.23"
		skillID := 387201
		if cast.second {
			b = 387207
			mult = "1.57"
			skillID = 387231
		}
		applyBuffIDs(ar, cur, cur, dueMS, b)
		for _, tgt := range t.targets(ar, cur, ptFromInt(cur.Position), 168, dueMS) {
			raw := decMulStr(ar.DecCtx, cast.power, mult)
			if isLacStructure(tgt) {
				raw = decMulStr(ar.DecCtx, raw, "0.5")
			}
			_, _ = cur.Damage(ar, tgt, raw, arena.DamageOptions{
				School:           combatmath.SchoolPhysical,
				SkillID:          skillID,
				SourceGeneration: cast.generation,
				HasSourceGen:     true,
			}, dueMS)
			if ar.Finished() {
				return
			}
			if cast.second {
				applyBuffIDs(ar, cur, tgt, dueMS, 387210)
			}
		}
		cur.SyncSpeed(ar, dueMS)
	})
}

func (t *LacLongQuanBehavior) Cast(a *arena.Arena, self *arena.TankActor, req arena.CastRequest, nowMS int64) bool {
	slot := req.Slot
	if a.Finished() || slot < 0 {
		return false
	}
	skillID, ok := lacSlots[slot]
	if !ok || self.Blocked(a, "attack", nowMS) || self.SkillSealed(a, slot, nowMS) {
		return false
	}
	second := slot == 1 && t.eSecondUntil.Active && nowMS < t.eSecondUntil.AtMS
	wave := slot == 2 && t.form != nil
	cdEnd := self.CooldownEnd(slot)
	if second {
		cdEnd = t.eGapUntil.AtMS
	} else if wave {
		if t.form.used {
			return false
		}
		cdEnd = 0
	}
	if nowMS < cdEnd {
		return false
	}
	start := ptFromInt(req.Start)
	dest := ptFromInt(req.Dest)
	if ((slot == 0 || slot == 1) && (start == dest || !a.Map.Inside(dest))) || (wave && (!a.Map.Inside(dest) || geometry.Dist(start, dest) > 600)) {
		return false
	}
	var rTarget *arena.TankActor
	if slot == 10 {
		bestD := math.Inf(1)
		bestNPC := true
		for _, cand := range a.ActorsInOrder() {
			if !cand.Alive || cand.Camp == self.Camp || cand.IsUntargetable(a, nowMS) {
				continue
			}
			d := geometry.Dist(start, cand.PositionAt(nowMS))
			if d > 192 || !a.TeamVisible(self, cand, nowMS) {
				continue
			}
			candIsNPC := isLacNonTank(cand)
			if rTarget == nil || (!candIsNPC && bestNPC) || (candIsNPC == bestNPC && (d < bestD || (d == bestD && cand.ID < rTarget.ID))) {
				rTarget = cand
				bestD = d
				bestNPC = candIsNPC
			}
		}
		if rTarget == nil {
			return false
		}
		dest = rTarget.PositionAt(nowMS)
	}
	power := self.CombatStat(a, "iAttack", nowMS)
	if slot == 0 {
		self.SetCooldown(0, 387100, nowMS+self.FireIntervalMS(a, nowMS))
		if a.ActiveCaster != self {
			t.emitCD(a, self, 0, false, nowMS)
		}
		sk := 387100
		raw := power
		if t.form != nil {
			sk = 387311
			raw = decMulStr(a.DecCtx, power, "1.5")
		}
		self.Shoot(a, dest, arena.ShootOptions{
			SkillTemplate: sk,
			School:        combatmath.SchoolPhysical,
			Basic:         true,
			Raw:           raw,
			Power:         power,
			Start:         &start,
		}, nowMS)
		return true
	}
	if !second && !wave {
		baseCD := map[int]int64{1: 8000, 2: 30000, 10: 6000}[slot]
		self.SetCooldown(slot, skillID, nowMS+self.SkillCooldown(a, baseCD, slot))
	}
	skill := skillID
	if second {
		skill = 387231
	} else if wave {
		skill = 387321
		if b, ok := self.BuffByTemplate(387313, nowMS); ok && b.Stacks >= 4 {
			skill = 387331
		}
	}
	targetID := 0
	if slot == 10 {
		targetID = rTarget.ID
	}
	emitSkillScene(a, self, skill, start, dest, targetID)
	ownerID := self.ID
	if slot == 1 {
		bOrigin := ptFromInt(self.PrepareDisplacement(a, nowMS, false, false))
		dist := 192.0
		spd := 480.0
		if second {
			dist = 240.0
			spd = 600.0
		}
		end := ptFromInt(self.MoveDestination(a, bOrigin, aimedPoint(bOrigin, dest, dist, false), nowMS))
		dur := self.SetMotion(a, bOrigin, end, spd, 8, 1, nowMS)
		self.ForcedUntil.Set(nowMS + dur)
		dash := &lacDash{
			motion:     self.Motion,
			generation: self.Generation,
			power:      power,
			dx:         dest.X - bOrigin.X,
			dy:         dest.Y - bOrigin.Y,
			distance:   dist,
			speed:      spd,
			second:     second,
			hits:       make(map[arena.ActorGenKey]bool),
		}
		dash.previous.Set(nowMS)
		a.RegisterDeadline(&dash.previous)
		t.dash = dash
		if second {
			t.eSecondUntil.Clear()
			removeBuffIDs(a, self, nowMS, 387202)
			applyBuffDur(a, self, self, 387206, dur, nowMS)
		} else {
			t.eSecondUntil.Set(nowMS + 2000)
			t.eGapUntil.Set(nowMS + 500)
			applyBuffIDs(a, self, self, nowMS, 387202)
			applyBuffDur(a, self, self, 387201, dur, nowMS)
		}
		emitLacMoveScene(a, self, intPoint(end), int16(spd), 1)
		t.stepDash(a, ownerID, dash, nowMS+min64(20, dur))
	} else if slot == 2 && !wave {
		form := &lacForm{generation: self.Generation}
		form.end.Set(nowMS + 8000)
		a.RegisterDeadline(&form.end)
		t.form = form
		self.SetCooldown(2, 387301, form.end.AtMS+self.SkillCooldown(a, 30000, 2))
		applyBuffIDs(a, self, self, nowMS, 387301, 387302, 387303, 387304)
		a.Queue(form.end.AtMS, func(ar *arena.Arena, dueMS int64) {
			cur, ok := ar.Actor(ownerID)
			if !ok || t.form != form {
				return
			}
			t.form = nil
			cur.SetCooldown(2, 387301, dueMS+cur.SkillCooldown(ar, 30000, 2))
			removeBuffIDs(ar, cur, dueMS, 387301, 387302, 387303, 387304, 387318)
			t.emitCD(ar, cur, 0, true, dueMS)
			t.emitCD(ar, cur, 2, true, dueMS)
			cur.SyncSpeed(ar, dueMS)
		})
		t.emitCD(a, self, 0, true, nowMS)
	} else if wave {
		t.form.used = true
		enh := skill == 387331
		objT := 387321
		vis1 := 387322
		if enh {
			objT = 387331
			vis1 = 387332
		}
		id1 := a.AddObject(objT, self.Camp, self.ID, intPoint(dest))
		a.Queue(nowMS+1000, func(ar *arena.Arena, _ int64) {
			ar.RemoveObject(id1, false)
		})
		vID1 := a.AddObject(vis1, self.Camp, self.ID, intPoint(dest))
		a.Queue(nowMS+300, func(ar *arena.Arena, _ int64) {
			ar.RemoveObject(vID1, true)
		})
		if enh {
			vID2 := a.AddObject(387333, self.Camp, self.ID, intPoint(dest))
			a.Queue(nowMS+1300, func(ar *arena.Arena, _ int64) {
				ar.RemoveObject(vID2, true)
			})
		}
		gen := self.Generation
		fireWave := func(ar *arena.Arena, idx int, dueMS int64) {
			if ar.Finished() {
				return
			}
			cur, ok := ar.Actor(ownerID)
			if !ok {
				return
			}
			mult := "2.16"
			if enh && idx == 1 {
				mult = "3.68"
			}
			deb := 387327
			if idx == 2 {
				deb = 387339
			} else if enh {
				deb = 387337
			}
			for _, tgt := range t.targets(ar, cur, dest, 192, dueMS) {
				_, _ = cur.Damage(ar, tgt, decMulStr(ar.DecCtx, power, mult), arena.DamageOptions{
					School:           combatmath.SchoolPhysical,
					SkillID:          skill,
					SourceGeneration: gen,
					HasSourceGen:     true,
				}, dueMS)
				if ar.Finished() {
					return
				}
				applyBuffIDs(ar, cur, tgt, dueMS, deb)
			}
		}
		a.Queue(nowMS+1000, func(ar *arena.Arena, dueMS int64) { fireWave(ar, 1, dueMS) })
		if enh {
			a.Queue(nowMS+2000, func(ar *arena.Arena, dueMS int64) { fireWave(ar, 2, dueMS) })
		}
		removeBuffIDs(a, self, nowMS, 387304, 387318)
	} else {
		objID := a.AddObject(387401, self.Camp, self.ID, intPoint(dest))
		a.Queue(nowMS+50, func(ar *arena.Arena, _ int64) {
			ar.RemoveObject(objID, true)
		})
		for _, en := range t.targets(a, self, dest, 168, nowMS) {
			raw := decMulStr(a.DecCtx, power, "2.04")
			if isLacStructure(en) {
				raw = decMulStr(a.DecCtx, raw, "0.5")
			}
			dealSchoolDamage(a, self, en, raw, combatmath.SchoolPhysical, 387401, nowMS)
			if a.Finished() {
				return true
			}
			applyBuffIDs(a, self, en, nowMS, 387402, 387404)
		}
		self.AddBuffShield(a, 387405, decMulStr(a.DecCtx, self.MaxHP, "0.15"), self, -1, false, nowMS)
	}
	if a.ActiveCaster != self || self.ID == 1 {
		t.emitCD(a, self, slot, true, nowMS)
	}
	self.SyncSpeed(a, nowMS)
	return true
}
