package tanks

import (
	"math"

	"github.com/cockroachdb/apd/v3"

	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/combatmath"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/pycompat"
)

var luffySlots = map[int]int{0: 320100, 1: 320301, 2: 320201}

type luffyChannel struct {
	start      geometry.Point
	dest       geometry.Point
	power      *apd.Decimal
	generation int
}

type luffyPush struct {
	targetID         int
	targetGeneration int
	generation       int
	end              arena.Deadline
	previous         arena.Deadline
	motion           *arena.MotionState
	pairs            map[[2]arena.ActorGenKey]bool
	wall             bool
}

// LuffyBehavior implements tank 10000046 (Luffy).
type LuffyBehavior struct {
	arena.BaseBehavior
	channel         *luffyChannel
	passiveReadyAt  arena.Deadline
	pendingPassive  bool
	cdEmittedInCast int
}

// NewLuffyBehavior constructs a Luffy tank behavior.
func NewLuffyBehavior() arena.TankBehavior {
	return &LuffyBehavior{}
}

func (t *LuffyBehavior) HandlesSlot0Cast() bool {
	return true
}

func (t *LuffyBehavior) IsReady() bool {
	return t.channel != nil
}

func (t *LuffyBehavior) CooldownPacket(_ *arena.Arena, self *arena.TankActor, slot int, _ int64) *arena.Packet {
	if t.cdEmittedInCast == slot+1 {
		t.cdEmittedInCast = 0
		return nil
	}
	sid, ok := luffySlots[slot]
	if !ok {
		return nil
	}
	pkt := arena.EncodeCooldown(uint32(sid), uint8(slot), -1, uint64(max64(0, self.CooldownEnd(slot))), 0, uint32(self.ID))
	return &pkt
}

func (t *LuffyBehavior) syncCooldownSlots(self *arena.TankActor) {
	if self == nil || self.Cooldowns == nil {
		return
	}
	for slot, skillID := range luffySlots {
		cs, ok := self.Cooldowns.Get(slot)
		if !ok {
			self.Cooldowns.Set(slot, &arena.CooldownSlot{Slot: slot, SkillID: skillID})
		} else if cs.SkillID == 0 {
			cs.SkillID = skillID
		}
	}
}

func (t *LuffyBehavior) emitCD(a *arena.Arena, self *arena.TankActor, slot int) {
	emitCooldownSlot(a, self, luffySlots[slot], slot, -1, self.CooldownEnd(slot), 0, false)
}

func (t *LuffyBehavior) OnSpawn(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	a.RegisterDeadline(&t.passiveReadyAt)
	self.Cooldowns.Delete(10)
	t.syncCooldownSlots(self)
	applyBuffIDs(a, self, self, nowMS, 320102)
}

func (t *LuffyBehavior) OnBeforeCommitHP(a *arena.Arena, self *arena.TankActor, hp *apd.Decimal, nowMS int64) (*apd.Decimal, bool) {
	if self.HP.Sign() > 0 && hp.Cmp(self.HP) < 0 && hp.Cmp(decMulStr(a.DecCtx, self.MaxHP, "0.4")) < 0 && (!t.passiveReadyAt.Active || nowMS >= t.passiveReadyAt.AtMS) {
		t.passiveReadyAt.Set(nowMS + 30000)
		t.pendingPassive = true
		one := pycompat.DecimalFromInt(1)
		if hp.Cmp(one) < 0 {
			return one, true
		}
	}
	return hp, false
}

func (t *LuffyBehavior) CommitHP(a *arena.Arena, self *arena.TankActor, _, _ *apd.Decimal, _ *arena.TankActor, nowMS int64) {
	if !t.pendingPassive {
		return
	}
	t.pendingPassive = false
	applyBuffIDs(a, self, self, nowMS, 320101)
}

func (t *LuffyBehavior) SpeedOverride(a *arena.Arena, self *arena.TankActor, nowMS int64) (float64, bool) {
	if t.channel != nil {
		return 0, true
	}
	return 0, false
}

func (t *LuffyBehavior) Blocked(a *arena.Arena, self *arena.TankActor, action string, nowMS int64) bool {
	return t.channel != nil || t.BaseBehavior.Blocked(a, self, action, nowMS)
}

func (t *LuffyBehavior) Interrupt(a *arena.Arena, self *arena.TankActor, _ string, nowMS int64) {
	if t.channel == nil {
		return
	}
	t.channel = nil
	a.EmitPacket(arena.EncodeInterrupt(uint32(self.ID), 320201))
	self.SyncSpeed(a, nowMS)
}

func (t *LuffyBehavior) Update(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	if t.channel != nil && self.SkillSealed(a, 2, nowMS) {
		t.Interrupt(a, self, "sealed", nowMS)
	}
}

func (t *LuffyBehavior) pushTarget(a *arena.Arena, self, target *arena.TankActor, vec geometry.Point, pairs map[[2]arena.ActorGenKey]bool, nowMS int64) {
	if !target.Alive || target.CCImmune(a, false, nowMS) {
		return
	}
	cur := target.PositionAt(nowMS)
	start := ptFromInt(target.PeekStopPosition(a, nowMS))
	finish := aimedPoint(start, geometry.Point{X: start.X + vec.X, Y: start.Y + vec.Y}, 240, true)
	wallFrac, hasWall := a.Map.WallContact(start, finish, 36, nil, false)
	if hasWall {
		finish = geometry.PointAt(start, finish, math.Max(0, wallFrac-0.00001))
	}
	requested := finish
	stopped := intPoint(start) != intPoint(cur)
	if stopped {
		target.Position = intPoint(start)
		target.Motion = nil
	}
	if target.Behavior != nil {
		target.Behavior.Interrupt(a, target, "push", nowMS)
	}
	if stopped {
		a.EmitPacket(arena.EncodeStopMove(a.SceneID, uint32(target.ID), int16(start.X), int16(start.Y)))
	}
	dur := target.SetMotion(a, start, finish, 480, 8, 1, nowMS)
	finalDest := finish
	if target.Motion != nil {
		finalDest = target.Motion.Dest
	}
	target.ForcedUntil.Set(nowMS + dur)
	cast := &luffyPush{
		targetID:         target.ID,
		targetGeneration: target.Generation,
		generation:       self.Generation,
		motion:           target.Motion,
		pairs:            pairs,
		wall:             hasWall || geometry.Dist(finalDest, requested) > 0.1,
	}
	cast.previous.Set(nowMS)
	cast.end.Set(nowMS + dur)
	a.RegisterDeadline(&cast.previous, &cast.end)
	t.stepPush(a, self.ID, cast, nowMS+min64(20, dur))
	applyBuffDur(a, self, target, 320311, dur, nowMS)
	applyBuffDur(a, self, target, 320321, dur, nowMS)
	destInt := intPoint(finalDest)
	a.QueueSceneUpdate().Moves = append(a.QueueSceneUpdate().Moves, arena.MoveEvent{
		Owner:     uint32(target.ID),
		X:         int16(destInt.X),
		Y:         int16(destInt.Y),
		Speed:     480,
		Direction: 8,
		Kind:      1,
	})
}

func (t *LuffyBehavior) stepPush(a *arena.Arena, ownerID int, cast *luffyPush, atMS int64) {
	a.Queue(atMS, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(ownerID)
		if !ok {
			cast.previous.Clear()
			cast.end.Clear()
			return
		}
		tgt, okT := ar.Actor(cast.targetID)
		if !okT || !tgt.Alive || tgt.Generation != cast.targetGeneration {
			cast.previous.Clear()
			cast.end.Clear()
			return
		}
		if tgt.Motion != cast.motion {
			cast.previous.Clear()
			cast.end.Clear()
			removeBuffIDs(ar, tgt, dueMS, 320311, 320321)
			return
		}
		start := tgt.PositionAt(cast.previous.AtMS)
		end := tgt.PositionAt(dueMS)
		var best *arena.TankActor
		bestF := math.Inf(1)
		var bestPair [2]arena.ActorGenKey
		for _, other := range ar.ActorsInOrder() {
			if other.ID == tgt.ID || !other.Alive || other.IsUntargetable(ar, dueMS) {
				continue
			}
			k1 := arena.ActorGenKey{ID: tgt.ID, Generation: tgt.Generation}
			k2 := arena.ActorGenKey{ID: other.ID, Generation: other.Generation}
			pair := [2]arena.ActorGenKey{k1, k2}
			if other.ID < tgt.ID {
				pair = [2]arena.ActorGenKey{k2, k1}
			}
			if cast.pairs[pair] {
				continue
			}
			if f, okC := arena.ActorContact(start, end, other, cast.previous.AtMS, dueMS, 72.0); okC {
				if best == nil || f < bestF || (f == bestF && other.ID < best.ID) {
					bestF = f
					best = other
					bestPair = pair
				}
			}
		}
		if best != nil || dueMS >= cast.end.AtMS {
			cast.previous.Clear()
			cast.end.Clear()
			if best != nil {
				cast.pairs[bestPair] = true
				tgt.Position = tgt.MoveDestination(ar, start, geometry.PointAt(start, end, bestF), dueMS)
			} else {
				tgt.Position = intPoint(end)
			}
			tgt.Motion = nil
			tgt.ForcedUntil.Set(dueMS)
			removeBuffIDs(ar, tgt, dueMS, 320311, 320321)
			ar.QueueSceneUpdate().Moves = append(ar.QueueSceneUpdate().Moves, arena.MoveEvent{
				Owner:     uint32(tgt.ID),
				X:         int16(tgt.Position.X),
				Y:         int16(tgt.Position.Y),
				Speed:     0,
				Direction: 8,
				Kind:      5,
			})
			if best != nil || cast.wall {
				amt := decMulStr(ar.DecCtx, tgt.MaxHP, "0.05")
				victims := []*arena.TankActor{tgt}
				if best != nil && best.Camp != cur.Camp {
					victims = append(victims, best)
				}
				for _, v := range victims {
					applyBuffIDs(ar, cur, v, dueMS, 320411)
					dealSchoolDamage(ar, cur, v, amt, combatmath.SchoolPhysical, 320301, dueMS)
				}
			}
			return
		}
		cast.previous.Set(dueMS)
		t.stepPush(ar, ownerID, cast, min64(dueMS+20, cast.end.AtMS))
	})
}

func (t *LuffyBehavior) Cast(a *arena.Arena, self *arena.TankActor, req arena.CastRequest, nowMS int64) bool {
	slot := req.Slot
	skillID, ok := luffySlots[slot]
	if !ok || self.Blocked(a, "attack", nowMS) || self.SkillSealed(a, slot, nowMS) || nowMS < self.CooldownEnd(slot) {
		return false
	}
	start := ptFromInt(req.Start)
	dest := ptFromInt(req.Dest)
	if start == dest || !a.Map.Inside(dest) {
		return false
	}
	power := self.CombatStat(a, "iAttack", nowMS)
	baseCD := map[int]int64{0: self.FireIntervalMS(a, nowMS), 1: 8000, 2: 25000}[slot]
	self.SetCooldown(slot, skillID, nowMS+self.SkillCooldown(a, baseCD, slot))
	if a.ActiveCaster != self {
		t.emitCD(a, self, slot)
	} else if self.Behavior == t {
		t.emitCD(a, self, slot)
		t.cdEmittedInCast = slot + 1
	}
	if slot == 0 {
		self.Shoot(a, dest, arena.ShootOptions{
			SkillTemplate: 320100,
			School:        combatmath.SchoolPhysical,
			Basic:         true,
			Raw:           power,
			Start:         &start,
		}, nowMS)
		return true
	}
	if slot == 1 {
		emitSkillScene(a, self, 320301, start, dest, 0)
		pairs := make(map[[2]arena.ActorGenKey]bool)
		vec := geometry.Point{X: dest.X - start.X, Y: dest.Y - start.Y}
		enemies := areaEnemyTargets(a, self, start, -1, nowMS)
		for _, tgt := range enemies {
			if !geometry.InStrip(tgt.PositionAt(nowMS), start, dest, 360, 72) {
				continue
			}
			dealSchoolDamage(a, self, tgt, decMulStr(a.DecCtx, power, "1.24"), combatmath.SchoolPhysical, 320301, nowMS)
			if a.Finished() {
				return true
			}
			t.pushTarget(a, self, tgt, vec, pairs, nowMS)
		}
		return true
	}
	hadForced := self.Motion != nil && (self.Motion.Kind != 0 || (self.ForcedUntil.Active && self.ForcedUntil.AtMS > nowMS)) && self.Motion.End.AtMS > nowMS
	body := self.PrepareDisplacement(a, nowMS, false, false)
	if !hadForced || self.Motion != nil {
		body = req.Start
	}
	self.Position = body
	self.Motion = nil
	ch := &luffyChannel{start: start, dest: dest, power: power, generation: self.Generation}
	t.channel = ch
	enemies := areaEnemyTargets(a, self, start, -1, nowMS)
	for _, tgt := range enemies {
		if inCone(tgt.PositionAt(nowMS), start, dest, 360, 60) {
			applyBuffDur(a, self, tgt, 320211, 1000, nowMS)
		}
	}
	ownerID := self.ID
	for idx := 1; idx <= 5; idx++ {
		punchIdx := idx
		a.Queue(nowMS+int64(idx)*200, func(ar *arena.Arena, dueMS int64) {
			cur, ok := ar.Actor(ownerID)
			if !ok || t.channel != ch || !cur.Alive || cur.Generation != ch.generation {
				return
			}
			emitSkillScene(ar, cur, 320201, ch.start, ch.dest, 0)
			punchEnemies := areaEnemyTargets(ar, cur, ch.start, -1, dueMS)
			for _, tgt := range punchEnemies {
				if inCone(tgt.PositionAt(dueMS), ch.start, ch.dest, 360, 60) {
					dealSchoolDamage(ar, cur, tgt, decMulStr(ar.DecCtx, ch.power, "0.91"), combatmath.SchoolPhysical, 320201, dueMS)
					if punchIdx < 5 {
						applyBuffDur(ar, cur, tgt, 320211, 200, dueMS)
					}
				}
			}
			if punchIdx == 5 {
				t.channel = nil
				cur.SyncSpeed(ar, dueMS)
			}
		})
	}
	self.SyncSpeed(a, nowMS)
	return true
}
