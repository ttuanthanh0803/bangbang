package tanks

import (
	"math"
	"strconv"

	"github.com/cockroachdb/apd/v3"

	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/combatmath"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/pycompat"
)

var (
	saitamaSlots       = map[int]int{0: 377100, 1: 377201, 2: 377301, 10: 377401}
	saitamaChargeBuffs = []int{377321, 377322, 377323, 377324, 377325}
)

type saitamaCast struct {
	slot       int
	skill      int
	begin      arena.Deadline
	end        arena.Deadline
	previous   arena.Deadline
	dest       geometry.Point
	power      *apd.Decimal
	generation int
}

// SaitamaBehavior implements tank 10000102 (Saitama).
type SaitamaBehavior struct {
	arena.BaseBehavior
	stacks     int
	received   *apd.Decimal
	procClocks [2]arena.Deadline
	ready      *saitamaCast
	dash       *saitamaCast
	serious    *saitamaCast
}

// NewSaitamaBehavior constructs a Saitama tank behavior.
func NewSaitamaBehavior() arena.TankBehavior {
	return &SaitamaBehavior{received: pycompat.DecimalFromInt(0)}
}

func (t *SaitamaBehavior) HandlesSlot0Cast() bool {
	return true
}

func (t *SaitamaBehavior) IsReady() bool {
	return t.ready != nil
}

func (t *SaitamaBehavior) Init(a *arena.Arena, self *arena.TankActor) {
	a.RegisterDeadline(&t.procClocks[0], &t.procClocks[1])
}

func (t *SaitamaBehavior) CooldownPacket(_ *arena.Arena, self *arena.TankActor, slot int, _ int64) *arena.Packet {
	skill, ok := saitamaSlots[slot]
	if !ok {
		return nil
	}
	endMS := self.CooldownEnd(slot)
	if slot == 2 && t.ready != nil && t.ready.slot == 2 {
		skill = 377311
		endMS = 0
	}
	pkt := arena.EncodeCooldown(uint32(skill), uint8(slot), -1, uint64(max64(0, endMS)), 0, uint32(self.ID))
	return &pkt
}

func (t *SaitamaBehavior) emitCD(a *arena.Arena, self *arena.TankActor, slot int, changed bool) {
	if a.ActiveCaster == self {
		return
	}
	skill := saitamaSlots[slot]
	endMS := self.CooldownEnd(slot)
	if slot == 2 && t.ready != nil && t.ready.slot == 2 {
		skill = 377311
		endMS = 0
	}
	emitCooldownSlot(a, self, skill, slot, -1, endMS, 0, changed)
}

func (t *SaitamaBehavior) resource(a *arena.Arena, self *arena.TankActor, delta int, nowMS int64) {
	if self.InStasis(nowMS) {
		return
	}
	maxMP := rowInt(self.Stats, "iMp", 100)
	next := self.MP + delta
	if next < 0 {
		next = 0
	} else if next > maxMP {
		next = maxMP
	}
	if next != self.MP {
		self.MP = next
		a.QueueSceneUpdate().MP = append(a.QueueSceneUpdate().MP, arena.ValueEvent{Owner: uint32(self.ID), Value: int32(self.MP)})
	}
}

func (t *SaitamaBehavior) OnSpawn(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	a.RegisterDeadline(&t.procClocks[0], &t.procClocks[1])
	self.MP = rowInt(self.Stats, "iMp", 100)
	t.stacks = 0
	t.received = pycompat.DecimalFromInt(0)
	t.serious, t.dash, t.ready = nil, nil, nil
	t.procClocks[0].Clear()
	t.procClocks[1].Clear()
	if self.Cooldowns != nil {
		for s, sk := range saitamaSlots {
			cs, ok := self.Cooldowns.Get(s)
			if !ok {
				self.Cooldowns.Set(s, &arena.CooldownSlot{Slot: s, SkillID: sk})
			} else if cs.SkillID == 0 {
				cs.SkillID = sk
			}
		}
	}
	applyBuffIDs(a, self, self, nowMS, 377101, 377102, 377103)
	t.emitCD(a, self, 2, true)
	a.QueueSceneUpdate().MP = append(a.QueueSceneUpdate().MP, arena.ValueEvent{Owner: uint32(self.ID), Value: int32(self.MP)})
	t.stepEnergy(a, self.ID, self.Generation, nowMS+3000)
}

func (t *SaitamaBehavior) stepEnergy(a *arena.Arena, ownerID, gen int, atMS int64) {
	a.Queue(atMS, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(ownerID)
		if !ok || !cur.Alive || cur.Generation != gen {
			return
		}
		t.stepEnergy(ar, ownerID, gen, dueMS+3000)
		t.resource(ar, cur, 10, dueMS)
	})
}

func (t *SaitamaBehavior) SpeedOverride(a *arena.Arena, self *arena.TankActor, nowMS int64) (float64, bool) {
	if t.ready != nil {
		return 0, true
	}
	return 0, false
}

func (t *SaitamaBehavior) Blocked(a *arena.Arena, self *arena.TankActor, action string, nowMS int64) bool {
	if action == "skill:2" && t.ready != nil && t.ready.slot == 2 {
		return t.BaseBehavior.Blocked(a, self, action, nowMS)
	}
	return t.ready != nil || t.dash != nil || t.BaseBehavior.Blocked(a, self, action, nowMS)
}

func (t *SaitamaBehavior) CCImmune(a *arena.Arena, self *arena.TankActor, slow bool, nowMS int64) bool {
	return t.serious != nil || (t.ready != nil && t.ready.slot == 2)
}

func (t *SaitamaBehavior) stack(a *arena.Arena, self *arena.TankActor, count int, nowMS int64) {
	if !self.Alive || t.serious != nil || count <= 0 {
		return
	}
	if t.stacks > 0 && !self.HasBuff(377110+t.stacks, nowMS) {
		t.stacks = 0
	}
	for tmpl := 377111; tmpl <= 377120; tmpl++ {
		if self.HasBuff(tmpl, nowMS) {
			self.RemoveBuffByTemplate(a, tmpl, nowMS)
		}
	}
	t.stacks = min(10, t.stacks+count)
	applyBuffIDs(a, self, self, nowMS, 377110+t.stacks)
	if t.stacks == 10 {
		s := &saitamaCast{generation: self.Generation}
		s.end.Set(nowMS + 3000)
		a.RegisterDeadline(&s.end)
		t.serious = s
		applyBuffIDs(a, self, self, nowMS, 377121, 377122, 377123, 377124, 377126, 377127, 377128)
		t.stepHeal(a, self.ID, s, 1, nowMS+500)
	}
}

func (t *SaitamaBehavior) stepHeal(a *arena.Arena, ownerID int, s *saitamaCast, idx int, atMS int64) {
	a.Queue(atMS, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(ownerID)
		if !ok || t.serious != s || !cur.Alive {
			return
		}
		_, _ = cur.RestoreHP(ar, decMulStr(ar.DecCtx, decSub(ar.DecCtx, cur.MaxHP, cur.HP), "0.05"), cur, dueMS)
		if idx < 6 {
			t.stepHeal(ar, ownerID, s, idx+1, dueMS+500)
		} else {
			t.serious = nil
			t.stacks = 0
			for tmpl := 377111; tmpl <= 377129; tmpl++ {
				if cur.HasBuff(tmpl, dueMS) {
					cur.RemoveBuffByTemplate(ar, tmpl, dueMS)
				}
			}
			applyBuffIDs(ar, cur, cur, dueMS, 377141)
		}
	})
}

func (t *SaitamaBehavior) deal(a *arena.Arena, self, target *arena.TankActor, raw *apd.Decimal, gen int, basic bool, nowMS int64) bool {
	out, _ := self.Damage(a, target, raw, arena.DamageOptions{
		School:  combatmath.SchoolPhysical,
		SkillID: 377100,
		Basic:   basic,
	}, nowMS)
	lost := out.Applied && out.Result.HPLoss != nil && out.Result.HPLoss.Sign() > 0
	if lost && self.Alive && self.Generation == gen {
		if basic {
			t.resource(a, self, 5, nowMS)
		}
		idx := 0
		var dur int64 = 500
		if basic {
			idx = 1
			dur = 150
		}
		if nowMS >= t.procClocks[idx].AtMS {
			t.procClocks[idx].Set(nowMS + dur)
			if t.serious != nil {
				t.resource(a, self, 10, nowMS)
			} else {
				t.stack(a, self, 1, nowMS)
			}
		}
	}
	return lost
}

func (t *SaitamaBehavior) HandleFlight(a *arena.Arena, self *arena.TankActor, proj *arena.FlightProjectile, nowMS int64) bool {
	if proj.SkillTemplate != 377100 {
		return false
	}
	piercingStep(a, self, proj, nowMS, false, 36.0, func(tgt *arena.TankActor) {
		t.deal(a, self, tgt, proj.Raw, proj.SourceGeneration, true, nowMS)
	})
	return true
}

func (t *SaitamaBehavior) OnDamage(a *arena.Arena, self, source *arena.TankActor, hit arena.HitOutcome, opts arena.DamageOptions, nowMS int64) {
	if !self.Alive || !hit.Applied || hit.Result.HPLoss == nil || hit.Result.HPLoss.Sign() <= 0 {
		return
	}
	t.received = decAdd(a.DecCtx, t.received, hit.Result.HPLoss)
	step := decMulStr(a.DecCtx, self.MaxHP, "0.05")
	if step.Sign() > 0 {
		q := new(apd.Decimal)
		_, _ = apd.BaseContext.WithPrecision(28).QuoInteger(q, t.received, step)
		cnt, _ := q.Int64()
		if cnt > 0 {
			t.received = decSub(a.DecCtx, t.received, decMul(a.DecCtx, pycompat.DecimalFromInt(cnt), step))
			t.stack(a, self, int(cnt), nowMS)
		}
	}
}

func (t *SaitamaBehavior) clearCharge(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	removeBuffIDs(a, self, nowMS, saitamaChargeBuffs...)
	t.emitCD(a, self, 2, true)
	self.SyncSpeed(a, nowMS)
}

func (t *SaitamaBehavior) Interrupt(a *arena.Arena, self *arena.TankActor, _ string, nowMS int64) {
	if self.Alive && t.ready != nil && t.ready.slot == 2 {
		return
	}
	if t.ready != nil {
		a.EmitPacket(arena.EncodeInterrupt(uint32(self.ID), uint32(t.ready.skill)))
		t.ready = nil
		t.clearCharge(a, self, nowMS)
	}
	if t.dash != nil {
		t.dash = nil
		self.Position = intPoint(self.PositionAt(nowMS))
		self.Motion = nil
		self.ForcedUntil.Clear()
		removeBuffIDs(a, self, nowMS, 377202)
	}
	if !self.Alive {
		t.serious = nil
		t.stacks = 0
		t.received = pycompat.DecimalFromInt(0)
	}
	self.SyncSpeed(a, nowMS)
}

func (t *SaitamaBehavior) Update(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	if t.ready != nil && t.ready.slot != 2 && self.SkillSealed(a, t.ready.slot, nowMS) {
		t.Interrupt(a, self, "sealed", nowMS)
	}
}

func (t *SaitamaBehavior) push(a *arena.Arena, self, tgt *arena.TankActor, dx, dy float64, nowMS int64) {
	if !tgt.Alive || tgt.CCImmune(a, false, nowMS) {
		return
	}
	curPos := tgt.PositionAt(nowMS)
	start := ptFromInt(tgt.StopPosition(a, nowMS, false))
	dest := aimedPoint(start, geometry.Point{X: start.X + dx, Y: start.Y + dy}, 360, true)
	hitWall := false
	if frac, hw := a.Map.WallContact(start, dest, 36, nil, false); hw {
		dest = geometry.PointAt(start, dest, math.Max(0, frac-0.0001))
		hitWall = true
	}
	requested := dest
	if start != curPos {
		tgt.Position = intPoint(start)
		tgt.Motion = nil
	}
	if tgt.Behavior != nil {
		tgt.Behavior.Interrupt(a, tgt, "push", nowMS)
	}
	if start != curPos {
		a.EmitPacket(arena.EncodeStopMove(a.SceneID, uint32(tgt.ID), int16(tgt.Position.X), int16(tgt.Position.Y)))
	}
	dur := tgt.SetMotion(a, start, dest, 960, 0, 1, nowMS)
	tgt.ForcedUntil.Set(nowMS + dur)
	if !hitWall && tgt.Motion != nil && geometry.Dist(requested, tgt.Motion.Dest) > 0.1 {
		hitWall = true
	}
	applyBuffIDs(a, self, tgt, nowMS, 377303)
	if tgt.Motion != nil {
		emitMoveScene(a, tgt, intPoint(tgt.Motion.Dest), 960, 1)
	}
	t.stepWall(a, self.ID, tgt.ID, tgt.Generation, self.Generation, tgt.Motion, nowMS+dur, hitWall, nowMS+min64(20, dur))
}

func (t *SaitamaBehavior) stepWall(a *arena.Arena, ownerID, tID, tGen, srcGen int, mRef *arena.MotionState, endMS int64, hitWall bool, atMS int64) {
	a.Queue(atMS, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(ownerID)
		tgt, okT := ar.Actor(tID)
		if !ok || !okT || !tgt.Alive || tgt.Generation != tGen {
			return
		}
		if tgt.Motion != mRef {
			tgt.RemoveBuffByTemplate(ar, 377303, dueMS)
			return
		}
		if dueMS < endMS {
			t.stepWall(ar, ownerID, tID, tGen, srcGen, mRef, endMS, hitWall, min64(dueMS+20, endMS))
			return
		}
		tgt.RemoveBuffByTemplate(ar, 377303, dueMS)
		if hitWall {
			t.deal(ar, cur, tgt, decMulStr(ar.DecCtx, decSub(ar.DecCtx, tgt.MaxHP, tgt.HP), "0.5"), srcGen, false, dueMS)
			applyBuffIDs(ar, cur, tgt, dueMS, 377332)
		}
	})
}

func (t *SaitamaBehavior) release(a *arena.Arena, self *arena.TankActor, cast *saitamaCast, nowMS int64) {
	if t.ready != cast || !self.Alive {
		return
	}
	t.ready = nil
	frac := math.Min(1.0, math.Max(0.0, float64(nowMS-cast.begin.AtMS)/3000.0))
	rad := 240.0 + 360.0*frac
	mult := 1.0 + frac
	power := decMul(a.DecCtx, decMulStr(a.DecCtx, cast.power, "1.58"), pycompat.MustDecimal(strconv.FormatFloat(mult, 'f', -1, 64)))
	start := self.PositionAt(nowMS)
	t.clearCharge(a, self, nowMS)
	a.EmitPacket(arena.EncodeInterrupt(uint32(self.ID), 377301))
	emitSkillScene(a, self, 377301, start, cast.dest, 0)
	for _, tgt := range a.ActorsInOrder() {
		if !tgt.Alive || tgt.Camp == self.Camp || tgt.IsUntargetable(a, nowMS) {
			continue
		}
		if inCone(tgt.PositionAt(nowMS), start, cast.dest, rad, 60) {
			t.deal(a, self, tgt, power, cast.generation, false, nowMS)
			if a.Finished() {
				return
			}
			t.push(a, self, tgt, cast.dest.X-start.X, cast.dest.Y-start.Y, nowMS)
		}
	}
}

func (t *SaitamaBehavior) stepDash(a *arena.Arena, ownerID int, cast *saitamaCast, atMS int64) {
	a.Queue(atMS, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(ownerID)
		if !ok || t.dash != cast || !cur.Alive {
			return
		}
		start := cur.PositionAt(cast.previous.AtMS)
		end := cur.PositionAt(dueMS)
		var best *arena.TankActor
		bestF := math.Inf(1)
		for _, tgt := range ar.ActorsInOrder() {
			if !tgt.Alive || tgt.Camp == cur.Camp || tgt.IsUntargetable(ar, dueMS) {
				continue
			}
			if f, okC := arena.ActorContact(start, end, tgt, cast.previous.AtMS, dueMS, geometry.TankContactRadius); okC {
				if best == nil || f < bestF || (f == bestF && tgt.ID < best.ID) {
					bestF = f
					best = tgt
				}
			}
		}
		done := cur.Motion == nil || dueMS >= cur.Motion.End.AtMS || dueMS >= cast.end.AtMS
		if best != nil {
			impact := ptFromInt(intPoint(geometry.PointAt(start, end, bestF)))
			cur.Position = cur.StopPositionAt(ar, dueMS, impact, false)
			cur.Motion = nil
			cur.ForcedUntil.Set(dueMS)
			done = true
			ar.EmitPacket(arena.EncodeStopMove(ar.SceneID, uint32(cur.ID), int16(cur.Position.X), int16(cur.Position.Y)))
			emitMoveScene(ar, cur, cur.Position, 0, 5)
			emitSkillScene(ar, cur, 377211, impact, impact, 0)
			for _, tgt := range ar.ActorsInOrder() {
				if !tgt.Alive || tgt.Camp == cur.Camp || tgt.IsUntargetable(ar, dueMS) || geometry.Dist(impact, tgt.PositionAt(dueMS)) > 144 {
					continue
				}
				t.deal(ar, cur, tgt, decMulStr(ar.DecCtx, cast.power, "2.25"), cast.generation, false, dueMS)
				applyBuffIDs(ar, cur, tgt, dueMS, 377212)
			}
		}
		if done {
			t.dash = nil
			removeBuffIDs(ar, cur, dueMS, 377202)
		} else {
			cast.previous.Set(dueMS)
			t.stepDash(ar, ownerID, cast, min64(dueMS+20, cast.end.AtMS))
		}
	})
}

func (t *SaitamaBehavior) Cast(a *arena.Arena, self *arena.TankActor, req arena.CastRequest, nowMS int64) bool {
	slot := req.Slot
	if t.ready != nil && t.ready.slot == 2 && slot == 2 && self.Alive {
		t.release(a, self, t.ready, nowMS)
		return true
	}
	cost := map[int]int{0: 0, 1: 15, 2: 60, 10: 25}[slot]
	skillID, ok := saitamaSlots[slot]
	if !ok || self.Blocked(a, "attack", nowMS) || self.SkillSealed(a, slot, nowMS) || nowMS < self.CooldownEnd(slot) || self.MP < cost {
		return false
	}
	start := ptFromInt(req.Start)
	dest := ptFromInt(req.Dest)
	if start == dest {
		return false
	}
	baseCD := map[int]int64{0: self.FireIntervalMS(a, nowMS), 1: 6000, 2: 15000, 10: 8000}[slot]
	self.SetCooldown(slot, skillID, nowMS+self.SkillCooldown(a, baseCD, slot))
	t.resource(a, self, -cost, nowMS)
	t.emitCD(a, self, slot, false)
	if slot == 0 {
		self.Shoot(a, dest, arena.ShootOptions{
			SkillTemplate: 377100,
			School:        combatmath.SchoolPhysical,
			Basic:         true,
			Raw:           self.CombatStat(a, "iAttack", nowMS),
			Start:         &start,
		}, nowMS)
		return true
	}
	power := self.CombatStat(a, "iAttack", nowMS)
	prevMotion := self.Motion
	body := self.PrepareDisplacement(a, nowMS, false, false)
	if prevMotion == nil || self.Motion != nil {
		body = req.Start
	}
	self.Position = body
	self.Motion = nil
	cast := &saitamaCast{slot: slot, skill: skillID, dest: dest, power: power, generation: self.Generation}
	cast.begin.Set(nowMS)
	a.RegisterDeadline(&cast.begin, &cast.end, &cast.previous)
	t.ready = cast
	if slot == 2 {
		applyBuffIDs(a, self, self, nowMS, saitamaChargeBuffs...)
		t.emitCD(a, self, 2, true)
	}
	ownerID := self.ID
	delay := map[int]int64{1: 100, 2: 3000, 10: 300}[slot]
	a.Queue(nowMS+delay, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(ownerID)
		if !ok || t.ready != cast || !cur.Alive {
			return
		}
		if cast.slot == 2 {
			t.release(ar, cur, cast, dueMS)
			return
		}
		t.ready = nil
		cStart := cur.PositionAt(dueMS)
		cur.SyncSpeed(ar, dueMS)
		if cast.slot == 1 {
			dur := cur.SetMotion(ar, cStart, aimedPoint(cStart, cast.dest, 480, true), 960, 0, 3, dueMS)
			cur.ForcedUntil.Set(dueMS + dur)
			cast.end.Set(dueMS + dur)
			cast.previous.Set(dueMS)
			t.dash = cast
			t.stepDash(ar, ownerID, cast, dueMS+min64(20, dur))
			applyBuffDur(ar, cur, cur, 377202, dur, dueMS)
			if cur.Motion != nil {
				emitMoveScene(ar, cur, intPoint(cur.Motion.Dest), 960, 3)
			}
			return
		}
		emitSkillScene(ar, cur, 377401, cStart, cast.dest, 0)
		cnt := 0
		for _, tgt := range ar.ActorsInOrder() {
			if !tgt.Alive || tgt.Camp == cur.Camp || tgt.IsUntargetable(ar, dueMS) {
				continue
			}
			if !inCone(tgt.PositionAt(dueMS), cStart, cast.dest, 360, 60) {
				continue
			}
			if t.deal(ar, cur, tgt, decMulStr(ar.DecCtx, cast.power, "1.75"), cast.generation, false, dueMS) {
				cnt++
			}
			if ar.Finished() {
				return
			}
			applyBuffIDs(ar, cur, tgt, dueMS, 377403)
			if tgt.Alive && !tgt.CCImmune(ar, false, dueMS) {
				o := ptFromInt(tgt.PrepareDisplacement(ar, dueMS, true, false))
				end := aimedPoint(o, aimedPoint(cStart, cast.dest, 360, false), 120, false)
				dur := tgt.SetMotion(ar, o, end, 720, 0, 1, dueMS)
				tgt.ForcedUntil.Set(dueMS + dur)
				if tgt.Motion != nil {
					emitMoveScene(ar, tgt, intPoint(tgt.Motion.Dest), 720, 1)
				}
			}
		}
		if cnt > 1 {
			t.stack(ar, cur, cnt-1, dueMS)
		}
	})
	emitSkillReadyScene(a, self, skillID, start, dest, 0)
	self.SyncSpeed(a, nowMS)
	return true
}
