package tanks

import (
	"encoding/binary"
	"math"

	"github.com/cockroachdb/apd/v3"

	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/combatmath"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/pycompat"
)

var supermanSlots = map[int]int{0: 328100, 1: 328201, 2: 328301}

type supermanDash struct {
	previous   arena.Deadline
	generation int
	power      *apd.Decimal
	hits       map[arena.ActorGenKey]bool
	count      int
	direction  geometry.Point
}

// SupermanBehavior implements tank 10000053 (Superman).
type SupermanBehavior struct {
	arena.BaseBehavior
	dash   *supermanDash
	nearby int
}

// NewSupermanBehavior constructs a Superman tank behavior.
func NewSupermanBehavior() arena.TankBehavior {
	return &SupermanBehavior{}
}

func (t *SupermanBehavior) HandlesSlot0Cast() bool { return true }

// ShiftDeadlines shifts unregistered active dash timestamps during Arena.ShiftAll.
func (t *SupermanBehavior) ShiftDeadlines(deltaMS int64) {
	if t.dash != nil {
		t.dash.previous.Shift(deltaMS)
	}
}

func (t *SupermanBehavior) emitCD(a *arena.Arena, self *arena.TankActor, slot int) {
	emitCooldownSlot(a, self, supermanSlots[slot], slot, -1, self.CooldownEnd(slot), 0, false)
}

func (t *SupermanBehavior) OnSpawn(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	self.Cooldowns.Delete(10)
	t.dash = nil
	t.nearby = 0
	applyBuffIDs(a, self, self, nowMS, 328131)
	t.stepAura(a, self.ID, self.Generation, nowMS)
}

func (t *SupermanBehavior) stepAura(a *arena.Arena, ownerID, gen int, atMS int64) {
	a.Queue(atMS, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(ownerID)
		if !ok || !cur.Alive || cur.Generation != gen {
			return
		}
		pos := cur.PositionAt(dueMS)
		cnt := 0
		for _, ac := range ar.ActorsInOrder() {
			if ac.Alive && ac.Camp != cur.Camp && !ac.IsNPC && ac.NPCTemplateID == 0 && geometry.Dist(pos, ac.PositionAt(dueMS)) <= 408 {
				cnt++
				if cnt == 5 {
					break
				}
			}
		}
		if cnt != t.nearby {
			if t.nearby > 0 {
				removeBuffIDs(ar, cur, dueMS, 328100+t.nearby, 328110+t.nearby, 328120+t.nearby)
			}
			t.nearby = cnt
		}
		if cnt > 0 {
			applyBuffIDs(ar, cur, cur, dueMS, 328100+cnt, 328110+cnt, 328120+cnt)
		}
		t.stepAura(ar, ownerID, gen, dueMS+1000)
	})
}

func (t *SupermanBehavior) Interrupt(a *arena.Arena, self *arena.TankActor, _ string, nowMS int64) {
	if t.dash == nil {
		return
	}
	t.dash = nil
	self.Position = intPoint(self.PositionAt(nowMS))
	self.Motion = nil
	self.ForcedUntil.Set(nowMS)
	removeBuffIDs(a, self, nowMS, 328212)
	self.SyncSpeed(a, nowMS)
}

func (t *SupermanBehavior) Cast(a *arena.Arena, self *arena.TankActor, req arena.CastRequest, nowMS int64) bool {
	slot := req.Slot
	skillID, ok := supermanSlots[slot]
	if !ok || self.Blocked(a, "attack", nowMS) || self.SkillSealed(a, slot, nowMS) || nowMS < self.CooldownEnd(slot) {
		return false
	}
	start := ptFromInt(req.Start)
	dest := ptFromInt(req.Dest)
	if !a.Map.Inside(dest) || ((slot == 0 || slot == 1) && start == dest) {
		return false
	}
	var target *arena.TankActor
	if slot == 2 {
		bestD := math.Inf(1)
		for _, ac := range a.ActorsInOrder() {
			if !ac.Alive || ac.Camp == self.Camp || isNonTankActor(ac) || ac.IsUntargetable(a, nowMS) || !a.TeamVisible(self, ac, nowMS) {
				continue
			}
			d := geometry.Dist(start, ac.PositionAt(nowMS))
			if d <= 240 && (target == nil || d < bestD || (d == bestD && ac.ID < target.ID)) {
				bestD = d
				target = ac
			}
		}
		if target == nil {
			return false
		}
	}
	power := self.CombatStat(a, "iAttack", nowMS)
	baseCD := map[int]int64{0: self.FireIntervalMS(a, nowMS), 1: 6000, 2: 20000}[slot]
	self.SetCooldown(slot, skillID, nowMS+self.SkillCooldown(a, baseCD, slot))
	if slot == 0 {
		self.Shoot(a, dest, arena.ShootOptions{
			SkillTemplate: 328100,
			School:        combatmath.SchoolPhysical,
			Basic:         true,
			Raw:           power,
			Start:         &start,
		}, nowMS)
		t.emitCD(a, self, 0)
		return true
	}
	t.emitCD(a, self, slot)
	ownerID := self.ID
	if slot == 1 {
		d := geometry.Dist(start, dest)
		dir := geometry.Point{X: (dest.X - start.X) / d, Y: (dest.Y - start.Y) / d}
		endpoint := geometry.PointAt(start, dest, math.Min(1.0, 480.0/d))
		before := intPoint(self.PositionAt(nowMS))
		disp := self.PrepareDisplacement(a, nowMS, false, false)
		origin := start
		if disp != before {
			origin = ptFromInt(disp)
		}
		dur := self.SetMotion(a, origin, endpoint, 600, 8, 3, nowMS)
		self.ForcedUntil.Set(nowMS + dur)
		dash := &supermanDash{
			generation: self.Generation,
			power:      power,
			hits:       make(map[arena.ActorGenKey]bool),
			direction:  dir,
		}
		dash.previous.Set(nowMS)
		t.dash = dash
		applyBuffDur(a, self, self, 328212, dur, nowMS)
		if self.Motion != nil {
			emitSkillScene(a, self, 328201, start, self.Motion.Dest, 0)
			emitMoveScene(a, self, intPoint(self.Motion.Dest), 600, 3)
			t.stepDash(a, ownerID, dash, min64(nowMS+20, self.Motion.End.AtMS))
		}
		return true
	}
	d := geometry.Dist(start, dest)
	desired := geometry.PointAt(start, dest, math.Min(1.0, 528.0/math.Max(1.0, d)))
	origin := target.PositionAt(nowMS)
	immune := target.CCImmune(a, false, nowMS)
	if !immune {
		origin = ptFromInt(target.PrepareDisplacement(a, nowMS, true, false))
	}
	landing := origin
	if !immune {
		landing = ptFromInt(target.MoveDestination(a, origin, desired, nowMS))
	}
	emitSkillScene(a, self, 328301, start, landing, target.ID)
	if !immune {
		spd := math.Max(1.0, geometry.Dist(origin, landing)*1000.0/900.0)
		dur := target.SetMotion(a, origin, landing, spd, 8, 4, nowMS)
		target.ForcedUntil.Set(nowMS + dur)
		if target.Motion != nil {
			emitForceMove1578(a, target.ID, origin, target.Motion.Dest, dur)
		}
	}
	warnID := a.AddObject(328311, self.Camp, self.ID, intPoint(landing))
	dealSchoolDamage(a, self, target, decMulStr(a.DecCtx, power, "1.05"), combatmath.SchoolPhysical, 328301, nowMS)
	applyBuffIDs(a, self, target, nowMS, 328303)
	tID := target.ID
	tGen := target.Generation
	a.Queue(nowMS+1000, func(ar *arena.Arena, dueMS int64) {
		ar.RemoveObject(warnID, false)
		cur, ok := ar.Actor(ownerID)
		tgt, okT := ar.Actor(tID)
		if !ok || !okT || !tgt.Alive || tgt.Generation != tGen {
			return
		}
		pos := tgt.PositionAt(dueMS)
		applyBuffIDs(ar, cur, tgt, dueMS, 328304, 328307)
		for _, enemy := range ar.ActorsInOrder() {
			if enemy.Alive && enemy.Camp != cur.Camp && geometry.Dist(pos, enemy.PositionAt(dueMS)) <= 120 {
				dealSchoolDamage(ar, cur, enemy, decMulStr(ar.DecCtx, power, "2.62"), combatmath.SchoolPhysical, 328301, dueMS)
				applyBuffIDs(ar, cur, enemy, dueMS, 328306)
			}
		}
	})
	return true
}

func emitForceMove1578(a *arena.Arena, targetID int, origin, dest geometry.Point, durMS int64) {
	payload := make([]byte, 17)
	binary.LittleEndian.PutUint32(payload[0:4], uint32(targetID))
	binary.LittleEndian.PutUint16(payload[4:6], uint16(int16(pycompat.Round(origin.X))))
	binary.LittleEndian.PutUint16(payload[6:8], uint16(int16(pycompat.Round(origin.Y))))
	binary.LittleEndian.PutUint16(payload[8:10], uint16(int16(pycompat.Round(dest.X))))
	binary.LittleEndian.PutUint16(payload[10:12], uint16(int16(pycompat.Round(dest.Y))))
	binary.LittleEndian.PutUint32(payload[12:16], uint32(durMS))
	payload[16] = 0
	a.EmitPacket(arena.Packet{MsgID: 1578, Payload: payload})
}

func (t *SupermanBehavior) stepDash(a *arena.Arena, ownerID int, dash *supermanDash, atMS int64) {
	a.Queue(atMS, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(ownerID)
		if !ok || t.dash != dash || !cur.Alive {
			return
		}
		start := cur.PositionAt(dash.previous.AtMS)
		end := cur.PositionAt(dueMS)
		for _, tgt := range ar.ActorsInOrder() {
			key := arena.ActorGenKey{ID: tgt.ID, Generation: tgt.Generation}
			if !tgt.Alive || tgt.Camp == cur.Camp || dash.hits[key] || tgt.IsUntargetable(ar, dueMS) {
				continue
			}
			if _, okC := arena.ActorContact(start, end, tgt, dash.previous.AtMS, dueMS, geometry.TankContactRadius); !okC {
				continue
			}
			dash.hits[key] = true
			dealSchoolDamage(ar, cur, tgt, decMulStr(ar.DecCtx, dash.power, "1.32"), combatmath.SchoolPhysical, 328201, dueMS)
			if ar.Finished() {
				break
			}
			immune := tgt.CCImmune(ar, false, dueMS)
			applyBuffIDs(ar, cur, tgt, dueMS, 328222)
			if tgt.Alive && !immune {
				origin := tgt.PositionAt(dueMS)
				pDest := geometry.Point{X: origin.X + dash.direction.X*72, Y: origin.Y + dash.direction.Y*72}
				dur := tgt.SetMotion(ar, origin, pDest, 480, 8, 1, dueMS)
				tgt.ForcedUntil.Set(dueMS + dur)
				if tgt.Motion != nil {
					emitMoveScene(ar, tgt, intPoint(tgt.Motion.Dest), 480, 1)
				}
			}
			if !tgt.IsNPC && tgt.NPCTemplateID == 0 {
				dash.count++
				if dash.count > 4 {
					dash.count = 4
				}
				for tmpl := 328231; tmpl <= 328235; tmpl++ {
					removeBuffIDs(ar, cur, dueMS, tmpl)
				}
				applyBuffIDs(ar, cur, cur, dueMS, 328230+dash.count)
			}
		}
		if cur.Motion == nil || dueMS >= cur.Motion.End.AtMS {
			t.dash = nil
			removeBuffIDs(ar, cur, dueMS, 328212)
			return
		}
		dash.previous.Set(dueMS)
		t.stepDash(ar, ownerID, dash, min64(dueMS+20, cur.Motion.End.AtMS))
	})
}
