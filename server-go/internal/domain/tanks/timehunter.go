package tanks

import (
	"encoding/binary"
	"fmt"
	"math"

	"github.com/cockroachdb/apd/v3"

	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/combatmath"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/pycompat"
)

var timeHunterSlots = map[int]int{0: 325100, 1: 325201, 2: 325601, 10: 325501}

type thRewind struct {
	id    uint32
	pos   geometry.Point
	hp    *apd.Decimal
	begin arena.Deadline
}

type thWorm struct {
	id      uint32
	warning uint32
	npc     uint32
	pos     geometry.Point
	power   *apd.Decimal
	begin   arena.Deadline
	used    bool
}

type thPull struct {
	generation int
	motion     *arena.MotionState
}

type thCast struct {
	id    uint32
	slot  int
	skill int
	dest  geometry.Point
	power *apd.Decimal
	pulls map[int]thPull
}

// TimeHunterBehavior implements tank 10000050 (Time Hunter).
type TimeHunterBehavior struct {
	arena.BaseBehavior
	rewind         *thRewind
	worm           *thWorm
	ready          *thCast
	channel        *thCast
	passiveReadyAt arena.Deadline
}

// NewTimeHunterBehavior constructs a TimeHunter tank behavior.
func NewTimeHunterBehavior() arena.TankBehavior {
	return &TimeHunterBehavior{}
}

func (t *TimeHunterBehavior) HandlesSlot0Cast() bool { return true }

func (t *TimeHunterBehavior) IsReady() bool { return t.ready != nil }

func (t *TimeHunterBehavior) IsChanneling() bool { return t.channel != nil }

// CooldownPacket returns the active cooldown packet for slot, overriding slot 10
// with 325701 and worm.begin+300 while the wormhole warp window is active.
func (t *TimeHunterBehavior) CooldownPacket(_ *arena.Arena, self *arena.TankActor, slot int, nowMS int64) *arena.Packet {
	skill, ok := timeHunterSlots[slot]
	if !ok {
		return nil
	}
	end := self.CooldownEnd(slot)
	if slot == 10 && t.worm != nil && !t.worm.used && self.HasBuff(325502, nowMS) {
		skill = 325701
		end = t.worm.begin.AtMS + 300
	}
	pkt := arena.EncodeCooldown(uint32(skill), uint8(slot), -1, uint64(end), 0, uint32(self.ID))
	return &pkt
}

func (t *TimeHunterBehavior) emitCD(a *arena.Arena, self *arena.TankActor, slot int, changed bool, nowMS int64) {
	warp := slot == 10 && t.worm != nil && !t.worm.used && self.HasBuff(325502, nowMS)
	skill := timeHunterSlots[slot]
	end := self.CooldownEnd(slot)
	if warp {
		skill = 325701
		end = t.worm.begin.AtMS + 300
	}
	emitCooldownSlot(a, self, skill, slot, -1, end, 0, changed)
}

func (t *TimeHunterBehavior) OnSpawn(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	a.RegisterDeadline(&t.passiveReadyAt)
	applyBuffIDs(a, self, self, nowMS, 325401)
	t.emitCD(a, self, 10, true, nowMS)
}

func (t *TimeHunterBehavior) SpeedOverride(a *arena.Arena, self *arena.TankActor, nowMS int64) (float64, bool) {
	if t.ready != nil || t.channel != nil {
		return 0, true
	}
	return 0, false
}

func (t *TimeHunterBehavior) Blocked(a *arena.Arena, self *arena.TankActor, action string, nowMS int64) bool {
	return t.ready != nil || t.channel != nil || t.BaseBehavior.Blocked(a, self, action, nowMS)
}

func (t *TimeHunterBehavior) RejectBuff(a *arena.Arena, self *arena.TankActor, spec arena.BuffSpec, nowMS int64) bool {
	if t.rewind == nil || nowMS >= t.rewind.begin.AtMS+2000 {
		return false
	}
	src, ok := a.Actor(spec.SourceID)
	if !ok || src.Camp == self.Camp {
		return false
	}
	bRow := buffRow(a.Catalog, spec.TemplateID)
	et := rowInt(bRow, "nEffectType", 0)
	if et == 0 {
		et = spec.EffectType
	}
	mask := rowInt(bRow, "fEffectValB", 31)
	return et == 35 || (et == 66 && (mask&30) != 0)
}

func (t *TimeHunterBehavior) silenced(a *arena.Arena, self *arena.TankActor, nowMS int64) bool {
	for _, b := range self.Buffs.Values() {
		if b.End.AtMS <= nowMS || self.BuffSource(b.TemplateID) == self.ID {
			continue
		}
		bRow := buffRow(a.Catalog, b.TemplateID)
		et := rowInt(bRow, "nEffectType", 0)
		if et == 0 {
			et = b.EffectType
		}
		if et == 35 || et == 66 {
			mask := rowInt(bRow, "fEffectValB", 0)
			if mask == 0 || (mask&30) != 0 {
				return true
			}
		}
	}
	return false
}

func (t *TimeHunterBehavior) endRewind(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	cast := t.rewind
	t.rewind = nil
	if cast == nil {
		return
	}
	a.RemoveObject(cast.id, false)
	removeBuffIDs(a, self, nowMS, 325201, 325202, 325211, 325212, 325213)
}

func emitTHMoveScene(a *arena.Arena, actor *arena.TankActor, dest geometry.IntPoint, speed int16, kind uint8) {
	a.QueueSceneUpdate().Moves = append(a.QueueSceneUpdate().Moves, arena.MoveEvent{
		Owner:     uint32(actor.ID),
		X:         int16(dest.X),
		Y:         int16(dest.Y),
		Speed:     speed,
		Direction: 8,
		Kind:      kind,
	})
}

func (t *TimeHunterBehavior) Interrupt(a *arena.Arena, self *arena.TankActor, _ string, nowMS int64) {
	cast := t.channel
	if cast == nil {
		cast = t.ready
	}
	t.channel = nil
	t.ready = nil
	if cast != nil {
		skill := cast.skill
		if skill == 0 {
			skill = 325601
		}
		a.EmitPacket(arena.EncodeInterrupt(uint32(self.ID), uint32(skill)))
		if skill == 325601 {
			a.RemoveObject(cast.id, false)
			removeBuffIDs(a, self, nowMS, 325611, 325612, 325613, 325605)
			applyBuffIDs(a, self, self, nowMS, 325621)
			for _, tgt := range a.ActorsInOrder() {
				if tgt.BuffSource(325607) != self.ID {
					continue
				}
				if pull, ok := cast.pulls[tgt.ID]; ok {
					if tgt.HasBuff(325607, nowMS) && tgt.Motion != nil && tgt.Motion.Kind == 1 && tgt.Generation == pull.generation && tgt.Motion == pull.motion {
						tgt.Position = intPoint(tgt.PositionAt(nowMS))
						tgt.Motion = nil
						tgt.ForcedUntil.Set(nowMS)
						emitTHMoveScene(a, tgt, tgt.Position, 0, 5)
					}
				}
				for _, tmpl := range []int{325601, 325603, 325604, 325607} {
					if tgt.BuffSource(tmpl) == self.ID {
						tgt.RemoveBuffByTemplate(a, tmpl, nowMS)
					}
				}
			}
		}
	}
	if !self.Alive {
		t.endRewind(a, self, nowMS)
	}
	self.SyncSpeed(a, nowMS)
}

func (t *TimeHunterBehavior) Update(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	if t.rewind != nil && nowMS >= t.rewind.begin.AtMS+2000 && t.silenced(a, self, nowMS) {
		t.endRewind(a, self, nowMS)
	}
	if (t.ready != nil || t.channel != nil) && t.silenced(a, self, nowMS) {
		t.Interrupt(a, self, "silenced", nowMS)
	}
}

func (t *TimeHunterBehavior) OnBasicDamage(a *arena.Arena, self, source *arena.TankActor, hit arena.HitOutcome, nowMS int64) {
	if !self.Alive || nowMS < t.passiveReadyAt.AtMS {
		return
	}
	t.passiveReadyAt.Set(nowMS + 1000)
	applyBuffIDs(a, self, self, nowMS, 325412)
	pos := self.PositionAt(nowMS)
	power := self.CombatStat(a, "iEgAtk", nowMS)
	for _, tgt := range a.ActorsInOrder() {
		if !tgt.Alive || tgt.Camp == self.Camp || geometry.Dist(pos, tgt.PositionAt(nowMS)) > 192 {
			continue
		}
		dealSchoolDamage(a, self, tgt, decMulStr(a.DecCtx, power, "1.5"), combatmath.SchoolEnergy, 325401, nowMS)
		applyBuffIDs(a, self, tgt, nowMS, 325413)
	}
}

func (t *TimeHunterBehavior) pulse(a *arena.Arena, self *arena.TankActor, cast *thCast, index int, nowMS int64) {
	pos := self.PositionAt(nowMS)
	applyBuffIDs(a, self, self, nowMS, 325605, 325613)
	for _, tgt := range a.ActorsInOrder() {
		if !tgt.Alive || tgt.Camp == self.Camp {
			continue
		}
		dist := geometry.Dist(pos, tgt.PositionAt(nowMS))
		if dist > 264 {
			continue
		}
		if index > 0 {
			dDec := pycompat.MustDecimal(fmt.Sprintf("%v", dist))
			step := new(apd.Decimal)
			_ = a.DecCtx.Quo(step, decMulStr(a.DecCtx, dDec, "0.63"), pycompat.DecimalFromInt(264))
			ratio := decSub(a.DecCtx, pycompat.MustDecimal("1.26"), step)
			_, _ = self.Damage(a, tgt, decMul(a.DecCtx, cast.power, ratio), arena.DamageOptions{
				School:   combatmath.SchoolEnergy,
				SkillID:  325601,
				Periodic: true,
			}, nowMS)
			if a.Finished() {
				return
			}
		}
		if !tgt.Alive || tgt.CCImmune(a, false, nowMS) || index == 10 {
			continue
		}
		for _, tmpl := range []int{325601, 325603, 325604, 325607} {
			applyBuffDur(a, self, tgt, tmpl, 300, nowMS)
		}
		if dist > 72 {
			start := ptFromInt(tgt.PrepareDisplacement(a, nowMS, true, false))
			rem := geometry.Dist(start, pos)
			frac := math.Min(27.0, math.Max(0, rem-72.0)) / math.Max(1.0, rem)
			dest := geometry.PointAt(start, pos, frac)
			dur := tgt.SetMotion(a, start, dest, 90, 8, 1, nowMS)
			tgt.ForcedUntil.Set(nowMS + dur)
			if cast.pulls == nil {
				cast.pulls = make(map[int]thPull)
			}
			cast.pulls[tgt.ID] = thPull{generation: tgt.Generation, motion: tgt.Motion}
			if tgt.Motion != nil {
				emitTHMoveScene(a, tgt, intPoint(tgt.Motion.Dest), 90, 1)
			}
		}
	}
}

func (t *TimeHunterBehavior) Cast(a *arena.Arena, self *arena.TankActor, req arena.CastRequest, nowMS int64) bool {
	slot := req.Slot
	skillID, ok := timeHunterSlots[slot]
	if !ok || self.Blocked(a, "attack", nowMS) || self.SkillSealed(a, slot, nowMS) {
		return false
	}
	warp := slot == 10 && t.worm != nil && !t.worm.used && self.HasBuff(325502, nowMS)
	if !warp && nowMS < self.CooldownEnd(slot) {
		return false
	}
	start := ptFromInt(req.Start)
	dest := ptFromInt(req.Dest)
	if slot == 0 && (!a.Map.Inside(dest) || dest == start) {
		return false
	}
	if slot == 10 {
		if warp {
			if geometry.Dist(start, t.worm.pos) > 600 {
				return false
			}
		} else if !a.Map.Inside(dest) || geometry.Dist(start, dest) > 480 {
			return false
		}
	}
	power := self.CombatStat(a, "iEgAtk", nowMS)
	ownerID := self.ID
	if warp {
		cast := &thCast{slot: 10, skill: 325701, dest: t.worm.pos}
		t.ready = cast
		t.worm.used = true
		removeBuffIDs(a, self, nowMS, 325502)
		a.Queue(nowMS+50, func(ar *arena.Arena, dueMS int64) {
			cur, ok := ar.Actor(ownerID)
			if !ok {
				return
			}
			if t.ready != cast || !cur.Alive || t.silenced(ar, cur, dueMS) {
				if t.ready == cast {
					t.Interrupt(ar, cur, "silenced", dueMS)
				}
				return
			}
			t.ready = nil
			curStart := cur.PositionAt(dueMS)
			bDest := cur.BlinkDestination(ar, curStart, cast.dest, dueMS)
			cur.Position = bDest
			cur.Motion = nil
			cur.ForcedUntil.Set(dueMS)
			emitSkillScene(ar, cur, 325701, curStart, ptFromInt(bDest), 0)
			emitTHMoveScene(ar, cur, bDest, 0, 5)
			cur.SyncSpeed(ar, dueMS)
		})
		t.emitCD(a, self, 10, true, nowMS)
		emitSkillReadyScene(a, self, 325701, start, cast.dest, 0)
		self.SyncSpeed(a, nowMS)
		return true
	}
	baseCD := map[int]int64{0: self.FireIntervalMS(a, nowMS), 1: 8000, 2: 30000, 10: 8000}[slot]
	self.SetCooldown(slot, skillID, nowMS+self.SkillCooldown(a, baseCD, slot))
	if slot == 0 {
		self.Shoot(a, dest, arena.ShootOptions{
			SkillTemplate: 325100,
			School:        combatmath.SchoolEnergy,
			Basic:         true,
			Raw:           power,
			Start:         &start,
		}, nowMS)
		return true
	}
	if slot == 2 {
		emitSkillReadyScene(a, self, skillID, start, dest, 0)
	} else {
		emitSkillScene(a, self, skillID, start, dest, 0)
	}
	switch slot {
	case 1:
		id := a.AddObject(325221, self.Camp, self.ID, intPoint(start))
		hpSnap := new(apd.Decimal)
		hpSnap.Set(self.HP)
		rw := &thRewind{id: id, pos: start, hp: hpSnap}
		rw.begin.Set(nowMS)
		a.RegisterDeadline(&rw.begin)
		t.rewind = rw
		a.Queue(nowMS+2000, func(ar *arena.Arena, dueMS int64) {
			cur, ok := ar.Actor(ownerID)
			if !ok || t.rewind != rw || !cur.Alive {
				return
			}
			if t.silenced(ar, cur, dueMS) {
				t.endRewind(ar, cur, dueMS)
				return
			}
			applyBuffIDs(ar, cur, cur, dueMS, 325213)
		})
		a.Queue(nowMS+3500, func(ar *arena.Arena, dueMS int64) {
			cur, ok := ar.Actor(ownerID)
			if !ok || t.rewind != rw || !cur.Alive {
				return
			}
			if t.silenced(ar, cur, dueMS) {
				t.endRewind(ar, cur, dueMS)
				return
			}
			cur.Position = cur.BlinkDestination(ar, cur.PositionAt(dueMS), rw.pos, dueMS)
			cur.Motion = nil
			cur.ForcedUntil.Set(dueMS)
			hp := rw.hp
			if hp.Cmp(cur.MaxHP) > 0 {
				hp = cur.MaxHP
			}
			cur.CommitHP(ar, hp, cur, false, dueMS)
			emitTHMoveScene(ar, cur, cur.Position, 0, 5)
			t.endRewind(ar, cur, dueMS)
		})
		applyBuffIDs(a, self, self, nowMS, 325201, 325202, 325211, 325212)
	case 10:
		warnID := a.AddObject(325501, self.Camp, self.ID, intPoint(dest))
		id := a.AddObject(325504, self.Camp, self.ID, intPoint(dest))
		worm := &thWorm{id: id, warning: warnID, pos: dest, power: power}
		worm.begin.Set(nowMS)
		a.RegisterDeadline(&worm.begin)
		t.worm = worm
		a.Queue(nowMS+300, func(ar *arena.Arena, dueMS int64) {
			cur, ok := ar.Actor(ownerID)
			if !ok {
				return
			}
			ar.RemoveObject(worm.warning, false)
			worm.npc = ar.NewObjectID(arena.ObjectTypeRobo)
			ar.TrackSceneObject(worm.npc)
			wp := intPoint(worm.pos)
			pkt := arena.EncodeSpawnObject(ar.SceneID, worm.npc, 325511, int16(wp.X), int16(wp.Y), 1, uint8(cur.Camp), 1, uint32(cur.ID))
			binary.LittleEndian.PutUint16(pkt.Payload[33:35], 2)
			buf := make([]byte, len(pkt.Payload)+26)
			copy(buf, pkt.Payload)
			off := 35
			for _, bTpl := range []uint32{325511, 325512} {
				binary.LittleEndian.PutUint32(buf[off:off+4], bTpl)
				binary.LittleEndian.PutUint32(buf[off+4:off+8], ar.NewObjectID(arena.ObjectTypeBuff))
				buf[off+8] = 1
				binary.LittleEndian.PutUint32(buf[off+9:off+13], uint32(cur.ID))
				off += 13
			}
			pkt.Payload = buf
			ar.EmitPacket(pkt)
		})
		a.Queue(nowMS+3500, func(ar *arena.Arena, dueMS int64) {
			cur, ok := ar.Actor(ownerID)
			if !ok || t.worm != worm {
				return
			}
			worm.used = true
			removeBuffIDs(ar, cur, dueMS, 325502)
			t.emitCD(ar, cur, 10, true, dueMS)
			t.emitCD(ar, cur, 10, false, dueMS)
		})
		a.Queue(nowMS+3800, func(ar *arena.Arena, dueMS int64) {
			ar.RemoveObject(worm.id, false)
			if worm.npc != 0 {
				ar.QueueSceneUpdate().Removed = append(ar.QueueSceneUpdate().Removed, worm.npc)
				ar.UntrackSceneObject(worm.npc)
			}
			if t.worm == worm {
				t.worm = nil
			}
			cur, ok := ar.Actor(ownerID)
			if !ok {
				return
			}
			for _, tgt := range ar.ActorsInOrder() {
				if !tgt.Alive || tgt.Camp == cur.Camp || geometry.Dist(worm.pos, tgt.PositionAt(dueMS)) > 192 {
					continue
				}
				dealSchoolDamage(ar, cur, tgt, decMulStr(ar.DecCtx, worm.power, "3.24"), combatmath.SchoolEnergy, 325501, dueMS)
				applyBuffIDs(ar, cur, tgt, dueMS, 325522)
			}
		})
		applyBuffIDs(a, self, self, nowMS, 325502, 325503)
		t.emitCD(a, self, 10, true, nowMS)
	case 2:
		id := a.AddObject(325614, self.Camp, self.ID, intPoint(start))
		cast := &thCast{id: id, slot: 2, skill: 325601, dest: start, power: power}
		t.ready = cast
		t.stepChannel(a, ownerID, cast, 0, nowMS+200)
		self.Position = intPoint(start)
		self.Motion = nil
		for _, tmpl := range []int{325611, 325612, 325613} {
			applyBuffDur(a, self, self, tmpl, 3200, nowMS)
		}
	}
	self.SyncSpeed(a, nowMS)
	return true
}

func (t *TimeHunterBehavior) stepChannel(a *arena.Arena, ownerID int, cast *thCast, index int, atMS int64) {
	a.Queue(atMS, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(ownerID)
		if !ok || (t.ready != cast && t.channel != cast) || !cur.Alive {
			return
		}
		_, ok30 := cur.BuffTypes(ar, dueMS)[30]
		if t.silenced(ar, cur, dueMS) || ok30 {
			t.Interrupt(ar, cur, "control", dueMS)
			return
		}
		t.ready = nil
		t.channel = cast
		if index == 0 {
			pos := cur.PositionAt(dueMS)
			emitSkillScene(ar, cur, 325601, pos, pos, cur.ID)
		}
		t.pulse(ar, cur, cast, index, dueMS)
		if index == 10 {
			t.Interrupt(ar, cur, "end", dueMS)
			return
		}
		t.stepChannel(ar, ownerID, cast, index+1, dueMS+300)
	})
}
