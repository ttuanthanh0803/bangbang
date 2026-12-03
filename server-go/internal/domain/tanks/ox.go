package tanks

import (
	"math"

	"github.com/cockroachdb/apd/v3"

	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/combatmath"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/pycompat"
)

var oxSlots = map[int]int{0: 378100, 1: 378201, 2: 378301, 10: 378401}

type oxHeld struct {
	generation int
	motion     *arena.MotionState
}

type oxCast struct {
	slot       int
	dest       geometry.Point
	power      *apd.Decimal
	generation int
	previous   arena.Deadline
	hits       map[arena.ActorGenKey]bool
	held       map[int]oxHeld
	heldOrder  []int
}

// OxBehavior implements tank 10000103 (Ox King).
type OxBehavior struct {
	arena.BaseBehavior
	ready       *oxCast
	dash        *oxCast
	rCount      int
	rNextCharge arena.Deadline
	received    *apd.Decimal
}

// NewOxBehavior constructs an Ox King tank behavior.
func NewOxBehavior() arena.TankBehavior {
	return &OxBehavior{rCount: 2, received: pycompat.DecimalFromInt(0)}
}

func (t *OxBehavior) HandlesSlot0Cast() bool {
	return true
}

func (t *OxBehavior) IsReady() bool {
	return t.ready != nil
}

func (t *OxBehavior) Init(a *arena.Arena, self *arena.TankActor) {
	a.RegisterDeadline(&t.rNextCharge)
	t.syncRCharge(self)
}

// ShiftDeadlines shifts active cast previous timestamps on Arena.ShiftAll.
func (t *OxBehavior) ShiftDeadlines(deltaMS int64) {
	if t.ready != nil {
		t.ready.previous.Shift(deltaMS)
	}
	if t.dash != nil && t.dash != t.ready {
		t.dash.previous.Shift(deltaMS)
	}
}

func (t *OxBehavior) CooldownPacket(_ *arena.Arena, self *arena.TankActor, slot int, _ int64) *arena.Packet {
	sk, ok := oxSlots[slot]
	if !ok {
		return nil
	}
	cnt := int8(-1)
	var next int64
	if slot == 10 {
		cnt = int8(t.rCount)
		if t.rNextCharge.Active {
			next = t.rNextCharge.AtMS
		}
	}
	pkt := arena.EncodeCooldown(uint32(sk), uint8(slot), cnt, uint64(max64(0, self.CooldownEnd(slot))), uint64(max64(0, next)), uint32(self.ID))
	return &pkt
}

func (t *OxBehavior) syncRCharge(self *arena.TankActor) {
	if self == nil || self.Cooldowns == nil {
		return
	}
	for s, sk := range oxSlots {
		cs, ok := self.Cooldowns.Get(s)
		if !ok {
			cs = &arena.CooldownSlot{Slot: s, SkillID: sk}
			self.Cooldowns.Set(s, cs)
		} else if cs.SkillID == 0 {
			cs.SkillID = sk
		}
	}
	cs, ok := self.Cooldowns.Get(10)
	if !ok {
		return
	}
	if cs.Charges == nil {
		cs.Charges = &combatmath.Charges{Maximum: 2}
	}
	cs.Charges.Available = t.rCount
	if t.rNextCharge.Active {
		cs.NextCharge.Set(t.rNextCharge.AtMS)
	} else {
		cs.NextCharge.Clear()
	}
}

func emitOxMoveScene(a *arena.Arena, self *arena.TankActor, dest geometry.IntPoint, speed int16, kind uint8) {
	a.QueueSceneUpdate().Moves = append(a.QueueSceneUpdate().Moves, arena.MoveEvent{
		Owner:     uint32(self.ID),
		X:         int16(dest.X),
		Y:         int16(dest.Y),
		Speed:     speed,
		Direction: 8,
		Kind:      kind,
	})
}

func (t *OxBehavior) emitCD(a *arena.Arena, self *arena.TankActor, slot int) {
	if a.ActiveCaster == self && a.CurrentSlot == slot && a.DamageContextID != 0 {
		return
	}
	if pkt := t.CooldownPacket(a, self, slot, 0); pkt != nil {
		a.EmitPacket(*pkt)
	}
}

func (t *OxBehavior) OnSpawn(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	a.RegisterDeadline(&t.rNextCharge)
	t.ready, t.dash = nil, nil
	t.received = pycompat.DecimalFromInt(0)
	t.syncRCharge(self)
	applyBuffIDs(a, self, self, nowMS, 378111, 378112, 378113)
	t.stepPeriodic(a, self.ID, self.Generation, nowMS+3000)
}

func (t *OxBehavior) stepPeriodic(a *arena.Arena, ownerID, gen int, atMS int64) {
	a.Queue(atMS, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(ownerID)
		if !ok || !cur.Alive || cur.Generation != gen {
			return
		}
		t.stepPeriodic(ar, ownerID, gen, dueMS+3000)
		t.cry(ar, cur, dueMS)
	})
}

func (t *OxBehavior) AttrBonus(a *arena.Arena, self *arena.TankActor, attr int, nowMS int64) *apd.Decimal {
	if inst, ok := self.BuffByTemplate(378131, nowMS); ok {
		st := inst.Stacks
		if attr == 6 {
			return decMulStr(a.DecCtx, pycompat.DecimalFromInt(int64(st)), "-0.05")
		}
		if attr == 7 {
			return decMulStr(a.DecCtx, pycompat.DecimalFromInt(int64(st)), "0.1")
		}
	}
	return pycompat.DecimalFromInt(0)
}

func (t *OxBehavior) cry(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	if !self.Alive || a.Finished() {
		return
	}
	center := self.PositionAt(nowMS)
	power := self.CombatStat(a, "iAttack", nowMS)
	emitSkillScene(a, self, 378501, center, center, self.ID)
	applyBuffIDs(a, self, self, nowMS, 378131, 378502)
	for _, tgt := range areaEnemyTargets(a, self, center, 240, nowMS) {
		st := 0
		if inst, ok := tgt.BuffByTemplate(378503, nowMS); ok && inst.SourceID == self.ID {
			st = inst.Stacks
		}
		mult := decAdd(a.DecCtx, pycompat.DecimalFromInt(1), decMulStr(a.DecCtx, pycompat.DecimalFromInt(int64(st)), "0.15"))
		dealSchoolDamage(a, self, tgt, decMul(a.DecCtx, decMulStr(a.DecCtx, power, "0.5"), mult), combatmath.SchoolPhysical, 378501, nowMS)
		if a.Finished() {
			return
		}
		applyBuffIDs(a, self, tgt, nowMS, 378503, 378505)
	}
}

func (t *OxBehavior) OnDamage(a *arena.Arena, self, source *arena.TankActor, hit arena.HitOutcome, opts arena.DamageOptions, nowMS int64) {
	if !self.Alive || !hit.Applied || hit.Result.HPLoss == nil || hit.Result.HPLoss.Sign() <= 0 {
		return
	}
	t.received = decAdd(a.DecCtx, t.received, hit.Result.HPLoss)
	thresh := decMulStr(a.DecCtx, self.MaxHP, "0.1")
	for thresh.Sign() > 0 && t.received.Cmp(thresh) >= 0 && self.Alive {
		t.received = decSub(a.DecCtx, t.received, thresh)
		t.cry(a, self, nowMS)
	}
}

func (t *OxBehavior) SpeedOverride(a *arena.Arena, self *arena.TankActor, nowMS int64) (float64, bool) {
	if t.ready != nil || t.dash != nil {
		return 0, true
	}
	return 0, false
}

func (t *OxBehavior) Blocked(a *arena.Arena, self *arena.TankActor, action string, nowMS int64) bool {
	return t.ready != nil || t.dash != nil || t.BaseBehavior.Blocked(a, self, action, nowMS)
}

func (t *OxBehavior) finishDash(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	cast := t.dash
	t.dash = nil
	if cast == nil {
		return
	}
	self.Position = intPoint(self.PositionAt(nowMS))
	self.Motion = nil
	self.ForcedUntil.Clear()
	emitOxMoveScene(a, self, self.Position, 0, 5)
	fin := a.Finished()
	for _, id := range cast.heldOrder {
		held := cast.held[id]
		tgt, ok := a.Actor(id)
		if !ok {
			continue
		}
		if tgt.Generation == held.generation && (tgt.Motion == held.motion || (fin && tgt.Motion == nil)) {
			tgt.Position = intPoint(tgt.PositionAt(nowMS))
			tgt.Motion = nil
			tgt.ForcedUntil.Clear()
			emitOxMoveScene(a, tgt, tgt.Position, 0, 5)
		}
	}
	if !fin {
		self.SyncSpeed(a, nowMS)
	}
}

func (t *OxBehavior) Interrupt(a *arena.Arena, self *arena.TankActor, _ string, nowMS int64) {
	if t.ready != nil {
		slot := t.ready.slot
		t.ready = nil
		if slot == 2 {
			self.SetCooldown(slot, oxSlots[slot], nowMS+self.SkillCooldown(a, 5000, slot))
			t.emitCD(a, self, slot)
		}
		a.EmitPacket(arena.EncodeInterrupt(uint32(self.ID), uint32(oxSlots[slot])))
	}
	t.finishDash(a, self, nowMS)
	self.SyncSpeed(a, nowMS)
}

func (t *OxBehavior) Update(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	if t.ready != nil && self.SkillSealed(a, t.ready.slot, nowMS) {
		t.Interrupt(a, self, "sealed", nowMS)
	}
	for t.rNextCharge.Active && nowMS >= t.rNextCharge.AtMS {
		if t.rCount < 2 {
			t.rCount++
		}
		if t.rCount < 2 {
			t.rNextCharge.Set(t.rNextCharge.AtMS + self.SkillCooldown(a, 6000, -1))
		} else {
			t.rNextCharge.Clear()
		}
		t.syncRCharge(self)
		t.emitCD(a, self, 10)
	}
}

func (t *OxBehavior) stepDash(a *arena.Arena, ownerID int, cast *oxCast, atMS int64) {
	a.Queue(atMS, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(ownerID)
		if !ok || t.dash != cast || !cur.Alive {
			return
		}
		if cur.Motion == nil {
			t.finishDash(ar, cur, dueMS)
			return
		}
		start := cur.PositionAt(cast.previous.AtMS)
		end := cur.PositionAt(dueMS)
		for _, tgt := range ar.ActorsInOrder() {
			if !tgt.Alive || tgt.Camp == cur.Camp || tgt.IsUntargetable(ar, dueMS) {
				continue
			}
			key := arena.ActorGenKey{ID: tgt.ID, Generation: tgt.Generation}
			if cast.hits[key] {
				continue
			}
			if _, okC := arena.ActorContact(start, end, tgt, cast.previous.AtMS, dueMS, geometry.TankContactRadius); !okC {
				continue
			}
			cast.hits[key] = true
			if !tgt.CCImmune(ar, false, dueMS) {
				if tgt.Behavior != nil {
					tgt.Behavior.Interrupt(ar, tgt, "carry", dueMS)
				}
				if t.dash != cast {
					return
				}
				if cur.Motion == nil {
					t.finishDash(ar, cur, dueMS)
					return
				}
				dur := tgt.SetMotion(ar, tgt.PositionAt(dueMS), cur.Motion.Dest, 360, 8, 1, dueMS)
				tgt.ForcedUntil.Set(dueMS + dur)
				if _, exists := cast.held[tgt.ID]; !exists {
					cast.heldOrder = append(cast.heldOrder, tgt.ID)
				}
				cast.held[tgt.ID] = oxHeld{generation: tgt.Generation, motion: tgt.Motion}
				if tgt.Motion != nil {
					emitOxMoveScene(ar, tgt, intPoint(tgt.Motion.Dest), 360, 1)
				}
			}
			dealSchoolDamage(ar, cur, tgt, decMulStr(ar.DecCtx, cast.power, "1.62"), combatmath.SchoolPhysical, 378201, dueMS)
			if ar.Finished() {
				t.finishDash(ar, cur, dueMS)
				return
			}
			applyBuffIDs(ar, cur, tgt, dueMS, 378213)
			if t.dash != cast {
				return
			}
			if cur.Motion == nil {
				t.finishDash(ar, cur, dueMS)
				return
			}
		}
		if dueMS >= cur.Motion.End.AtMS {
			t.finishDash(ar, cur, dueMS)
			return
		}
		cast.previous.Set(dueMS)
		t.stepDash(ar, ownerID, cast, min64(dueMS+20, cur.Motion.End.AtMS))
	})
}

func (t *OxBehavior) Cast(a *arena.Arena, self *arena.TankActor, req arena.CastRequest, nowMS int64) bool {
	slot := req.Slot
	skillID, ok := oxSlots[slot]
	if !ok || self.Blocked(a, "attack", nowMS) || self.SkillSealed(a, slot, nowMS) || nowMS < self.CooldownEnd(slot) || (slot == 10 && t.rCount == 0) {
		return false
	}
	start := ptFromInt(req.Start)
	dest := ptFromInt(req.Dest)
	if slot != 10 && (!a.Map.Inside(dest) || start == dest) {
		return false
	}
	power := self.CombatStat(a, "iAttack", nowMS)
	baseCD := map[int]int64{0: self.FireIntervalMS(a, nowMS), 1: 8000, 2: 25000, 10: 3000}[slot]
	self.SetCooldown(slot, skillID, nowMS+self.SkillCooldown(a, baseCD, slot))
	if slot == 0 {
		self.Shoot(a, dest, arena.ShootOptions{
			SkillTemplate: 378100,
			School:        combatmath.SchoolPhysical,
			Basic:         true,
			Raw:           power,
			Start:         &start,
		}, nowMS)
		t.emitCD(a, self, 0)
		return true
	}
	if slot == 10 {
		t.rCount--
		if !t.rNextCharge.Active {
			t.rNextCharge.Set(nowMS + self.SkillCooldown(a, 6000, -1))
		}
		t.syncRCharge(self)
	}
	t.cry(a, self, nowMS)
	if !self.Alive || a.Finished() {
		t.emitCD(a, self, slot)
		return true
	}
	hadMotion := self.Motion != nil
	body := self.PrepareDisplacement(a, nowMS, false, false)
	if !hadMotion || self.Motion != nil {
		body = req.Start
	}
	self.Position = body
	self.Motion = nil
	cast := &oxCast{
		slot:       slot,
		dest:       dest,
		power:      power,
		generation: self.Generation,
		hits:       make(map[arena.ActorGenKey]bool),
		held:       make(map[int]oxHeld),
	}
	t.ready = cast
	ownerID := self.ID
	var delay int64 = 300
	if slot == 2 {
		delay = 1000
	}
	a.Queue(nowMS+delay, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(ownerID)
		if !ok || t.ready != cast || !cur.Alive || cast.generation != cur.Generation {
			return
		}
		if cur.SkillSealed(ar, cast.slot, dueMS) {
			t.Interrupt(ar, cur, "sealed", dueMS)
			return
		}
		t.ready = nil
		cStart := cur.PositionAt(dueMS)
		cur.SyncSpeed(ar, dueMS)
		if cast.slot == 1 {
			dist := math.Max(1.0, geometry.Dist(cStart, cast.dest))
			dDest := geometry.PointAt(cStart, cast.dest, math.Min(1.0, 408.0/dist))
			dur := cur.SetMotion(ar, cStart, dDest, 360, 8, 3, dueMS)
			cur.ForcedUntil.Set(dueMS + dur)
			cast.previous.Set(dueMS)
			t.dash = cast
			// Queue the fifth conversion before the native shield expiry at 4000.
			convVer := 0
			amt := decMulStr(ar.DecCtx, cur.MaxHP, "0.05")
			for i := 1; i <= 5; i++ {
				ar.Queue(dueMS+int64(800*i), func(a2 *arena.Arena, cMS int64) {
					c2, ok2 := a2.Actor(ownerID)
					if !ok2 || !c2.Alive || c2.Generation != cast.generation || c2.BuffVersion(378202) != convVer {
						return
					}
					for idx := range c2.Shields {
						if c2.Shields[idx].ShieldID == "378202" && c2.Shields[idx].ExpiresMS >= cMS {
							rem := c2.Shields[idx].Remaining
							give := amt
							if rem.Cmp(give) < 0 {
								give = rem
							}
							newRem := decSub(a2.DecCtx, rem, give)
							c2.Shields[idx].Remaining = newRem
							a2.QueueSceneUpdate().Shields = append(a2.QueueSceneUpdate().Shields, arena.ValueEvent{
								Owner: uint32(c2.ID),
								Value: c2.ActiveShieldCeil(cMS),
							})
							_, _ = c2.RestoreHP(a2, give, c2, cMS)
							if newRem.Sign() == 0 {
								removeBuffIDs(a2, c2, cMS, 378202, 378203)
							}
							break
						}
					}
				})
			}
			cur.AddBuffShield(ar, 378202, decMulStr(ar.DecCtx, cur.MaxHP, "0.25"), cur, -1, false, dueMS)
			applyBuffIDs(ar, cur, cur, dueMS, 378203)
			convVer = cur.BuffVersion(378202)
			if cur.Motion != nil {
				emitOxMoveScene(ar, cur, intPoint(cur.Motion.Dest), 360, 3)
				cur.SyncSpeed(ar, dueMS)
				t.stepDash(ar, ownerID, cast, min64(dueMS+20, cur.Motion.End.AtMS))
			} else {
				t.finishDash(ar, cur, dueMS)
			}
			return
		}
		emitSkillScene(ar, cur, oxSlots[cast.slot], cStart, cast.dest, 0)
		maxR := 240.0
		if cast.slot == 2 {
			maxR = math.Hypot(720, 132)
		}
		dist := math.Max(1.0, geometry.Dist(cStart, cast.dest))
		dirX := (cast.dest.X - cStart.X) / dist
		dirY := (cast.dest.Y - cStart.Y) / dist
		tgts := areaEnemyTargets(ar, cur, cStart, maxR, dueMS)
		mult := "1"
		if cast.slot == 2 {
			mult = "3.57"
		}
		for _, tgt := range tgts {
			pos := tgt.PositionAt(dueMS)
			if cast.slot == 2 {
				dx := pos.X - cStart.X
				dy := pos.Y - cStart.Y
				along := dx*dirX + dy*dirY
				side := math.Abs(dx*dirY - dy*dirX)
				if along < 0 || along > 720 || side > 96+36 {
					continue
				}
			}
			dealSchoolDamage(ar, cur, tgt, decMulStr(ar.DecCtx, cast.power, mult), combatmath.SchoolPhysical, oxSlots[cast.slot], dueMS)
			if ar.Finished() {
				return
			}
			buff := 378402
			if cast.slot == 2 {
				buff = 378304
			}
			applyBuffIDs(ar, cur, tgt, dueMS, buff)
			if inst, okB := tgt.BuffByTemplate(buff, dueMS); okB {
				endMS := inst.End.AtMS
				tID, tGen, ver, sSlot := tgt.ID, tgt.Generation, tgt.BuffVersion(buff), cast.slot
				ar.Queue(endMS, func(a2 *arena.Arena, eMS int64) {
					c2, ok2 := a2.Actor(ownerID)
					t2, okT := a2.Actor(tID)
					if !ok2 || !okT || !t2.Alive || t2.Generation != tGen || t2.BuffVersion(buff) != ver {
						return
					}
					if sSlot == 2 {
						applyBuffDur(a2, c2, t2, 378302, 2500, eMS)
						applyBuffDur(a2, c2, t2, 378303, 2500, eMS)
					} else {
						for _, b2 := range []int{378411, 378412, 378413} {
							applyBuffDur(a2, c2, t2, b2, 2000, eMS)
						}
					}
				})
				if cast.slot == 10 {
					if d := geometry.Dist(cStart, pos); d > 0 {
						kDest := geometry.PointAt(cStart, pos, 1.0+72.0/d)
						o := ptFromInt(tgt.PrepareDisplacement(ar, dueMS, false, false))
						kDur := tgt.SetMotion(ar, o, kDest, 360, 8, 1, dueMS)
						tgt.ForcedUntil.Set(dueMS + kDur)
						if tgt.Motion != nil {
							emitOxMoveScene(ar, tgt, intPoint(tgt.Motion.Dest), 360, 1)
						}
					}
				}
			}
		}
	})
	emitSkillReadyScene(a, self, skillID, start, dest, 0)
	t.emitCD(a, self, slot)
	self.SyncSpeed(a, nowMS)
	return true
}
