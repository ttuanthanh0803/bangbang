package tanks

import (
	"math"

	"github.com/cockroachdb/apd/v3"

	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/combatmath"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/pycompat"
)

var (
	stoneSlots  = map[int]int{0: 384100, 1: 384201, 2: 384301, 10: 384401}
	stoneBurrow = []int{384201, 384202, 384203, 384204, 384205, 384206, 384207, 384208, 384209, 384210, 384217, 384218}
	stoneStorm  = []int{384401, 384402, 384414, 384415, 384416, 384417, 384418, 384431}
)

type stoneCast struct {
	slot             int
	skill            int
	dest             geometry.Point
	origin           geometry.Point
	power            *apd.Decimal
	maxHP            *apd.Decimal
	generation       int
	objID            uint32
	begin            arena.Deadline
	end              arena.Deadline
	phaseEnd         arena.Deadline
	previous         arena.Deadline
	count            int
	targetID         int
	targetGeneration int
	attachedTarget   *arena.TankActor
	wasImmune        bool
}

// StoneGodBehavior implements tank 10000109 (StoneGod).
type StoneGodBehavior struct {
	arena.BaseBehavior
	ready  *stoneCast
	burrow *stoneCast
	storm  *stoneCast
	dash   *stoneCast
	attach *stoneCast
}

// NewStoneGodBehavior constructs a StoneGod tank behavior.
func NewStoneGodBehavior() arena.TankBehavior {
	return &StoneGodBehavior{}
}

func (t *StoneGodBehavior) HandlesSlot0Cast() bool { return true }

func (t *StoneGodBehavior) IsReady() bool { return t.ready != nil }

func (t *StoneGodBehavior) PositionOverride(nowMS int64) (geometry.Point, bool) {
	if t.attach != nil && t.attach.attachedTarget != nil && t.attach.attachedTarget.Generation == t.attach.targetGeneration {
		return t.attach.attachedTarget.PositionAt(nowMS), true
	}
	return geometry.Point{}, false
}

func (t *StoneGodBehavior) CooldownPacket(_ *arena.Arena, self *arena.TankActor, slot int, nowMS int64) *arena.Packet {
	sk, ok := stoneSlots[slot]
	if !ok {
		return nil
	}
	if slot == 1 && t.burrow != nil && nowMS < t.burrow.phaseEnd.AtMS {
		sk = 384211
	}
	if slot == 10 && t.storm != nil && t.storm.count == 5 {
		sk = 384421
	}
	pkt := arena.EncodeCooldown(uint32(sk), uint8(slot), -1, uint64(self.CooldownEnd(slot)), 0, uint32(self.ID))
	return &pkt
}

func (t *StoneGodBehavior) emitCD(a *arena.Arena, self *arena.TankActor, slot int, changed bool, nowMS int64) {
	sk := stoneSlots[slot]
	if slot == 1 && t.burrow != nil && nowMS < t.burrow.phaseEnd.AtMS {
		sk = 384211
	}
	if slot == 10 && t.storm != nil && t.storm.count == 5 {
		sk = 384421
	}
	emitCooldownSlot(a, self, sk, slot, -1, self.CooldownEnd(slot), 0, changed)
}

func (t *StoneGodBehavior) OnSpawn(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	t.ready, t.burrow, t.storm, t.dash, t.attach = nil, nil, nil, nil, nil
	applyBuffIDs(a, self, self, nowMS, 384101, 384103)
	for _, s := range []int{0, 1, 2, 10} {
		t.emitCD(a, self, s, true, nowMS)
	}
	t.stepShield(a, self.ID, self.Generation, nowMS+3000)
}

func (t *StoneGodBehavior) stepShield(a *arena.Arena, ownerID, gen int, atMS int64) {
	a.Queue(atMS, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(ownerID)
		if !ok || !cur.Alive || cur.Generation != gen {
			return
		}
		t.stepShield(ar, ownerID, gen, dueMS+3000)
		cur.AddBuffShield(ar, 384111, decMulStr(ar.DecCtx, cur.MaxHP, "0.05"), cur, -1, false, dueMS)
	})
}

func (t *StoneGodBehavior) Blocked(a *arena.Arena, self *arena.TankActor, action string, nowMS int64) bool {
	return t.ready != nil || t.burrow != nil || t.attach != nil || t.dash != nil || t.BaseBehavior.Blocked(a, self, action, nowMS)
}

func (t *StoneGodBehavior) SpeedOverride(a *arena.Arena, self *arena.TankActor, nowMS int64) (float64, bool) {
	if t.ready != nil || t.burrow != nil || t.attach != nil {
		return 0, true
	}
	return 0, false
}

func (t *StoneGodBehavior) IsUntargetable(a *arena.Arena, self *arena.TankActor, nowMS int64) bool {
	_, ok32 := self.BuffTypes(a, nowMS)[32]
	return t.attach != nil || (self.HasBuff(384208, nowMS) && !ok32)
}

// AreaTargetableWhileUntargetable keeps burrowed StoneGod targetable by AoE skills even while untargetable via 384208 stealth.
func (t *StoneGodBehavior) AreaTargetableWhileUntargetable(a *arena.Arena, self *arena.TankActor, nowMS int64) bool {
	return t.attach == nil && t.burrow != nil
}

func (t *StoneGodBehavior) IsAreaTargetable(a *arena.Arena, self *arena.TankActor, nowMS int64) bool {
	return t.attach == nil && (t.burrow != nil || t.BaseBehavior.IsAreaTargetable(a, self, nowMS))
}

func (t *StoneGodBehavior) CCImmune(a *arena.Arena, self *arena.TankActor, slow bool, nowMS int64) bool {
	return t.attach != nil
}

func (t *StoneGodBehavior) RejectBuff(a *arena.Arena, self *arena.TankActor, spec arena.BuffSpec, nowMS int64) bool {
	if t.attach == nil {
		return false
	}
	src, ok := a.Actor(spec.SourceID)
	return ok && src.Camp != self.Camp
}

func (t *StoneGodBehavior) endStorm(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	if t.storm == nil {
		return
	}
	t.storm = nil
	self.SetCooldown(10, 384401, nowMS+self.SkillCooldown(a, 6000, 10))
	removeBuffIDs(a, self, nowMS, stoneStorm...)
	t.emitCD(a, self, 10, true, nowMS)
	t.emitCD(a, self, 10, false, nowMS)
}

func (t *StoneGodBehavior) endBurrow(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	if t.burrow == nil {
		return
	}
	t.burrow = nil
	self.SetCooldown(1, 384201, nowMS+self.SkillCooldown(a, 8000, 1))
	removeBuffIDs(a, self, nowMS, stoneBurrow...)
	t.emitCD(a, self, 1, true, nowMS)
	t.emitCD(a, self, 1, false, nowMS)
}

func stoneMoveScene(a *arena.Arena, self *arena.TankActor, dest geometry.IntPoint, speed int16, kind uint8) {
	a.QueueSceneUpdate().Moves = append(a.QueueSceneUpdate().Moves, arena.MoveEvent{
		Owner:     uint32(self.ID),
		X:         int16(dest.X),
		Y:         int16(dest.Y),
		Speed:     speed,
		Direction: 8,
		Kind:      kind,
	})
}

func (t *StoneGodBehavior) endAttach(a *arena.Arena, self *arena.TankActor, burst bool, nowMS int64) {
	cast := t.attach
	if cast == nil {
		return
	}
	pos := self.PositionAt(nowMS)
	t.attach = nil
	self.DamageImmuneFlag = cast.wasImmune
	self.Position = self.BlinkDestination(a, cast.origin, pos, nowMS)
	self.Motion = nil
	if tgt, ok := a.Actor(cast.targetID); ok && tgt.Generation == cast.targetGeneration {
		for _, tmpl := range []int{384321, 384322, 384331, 384335, 384336, 384337, 384338, 384340} {
			if tgt.BuffSource(tmpl) == self.ID {
				tgt.RemoveBuffByTemplate(a, tmpl, nowMS)
			}
		}
	}
	removeBuffIDs(a, self, nowMS, 384311, 384312, 384333)
	stoneMoveScene(a, self, self.Position, 0, 5)
	if burst && self.Alive {
		p := ptFromInt(self.Position)
		emitSkillScene(a, self, 384341, p, p, 0)
		for _, en := range areaEnemyTargets(a, self, p, -1, nowMS) {
			if !en.Alive || geometry.Dist(p, en.PositionAt(nowMS)) > 168 {
				continue
			}
			dealSchoolDamage(a, self, en, decMulStr(a.DecCtx, cast.power, "2.24"), combatmath.SchoolPhysical, 384341, nowMS)
			applyBuffIDs(a, self, en, nowMS, 384342)
		}
		for _, ally := range areaAllyTargets(a, self, p, -1, true, nowMS) {
			if !ally.Alive || geometry.Dist(p, ally.PositionAt(nowMS)) > 168 {
				continue
			}
			ally.AddBuffShield(a, 384343, decMulStr(a.DecCtx, cast.maxHP, "0.2"), self, -1, false, nowMS)
		}
	}
	self.SyncSpeed(a, nowMS)
}

func (t *StoneGodBehavior) OnTargetDeath(a *arena.Arena, self, target *arena.TankActor, nowMS int64) {
	if t.attach != nil && t.attach.targetID == target.ID {
		t.endAttach(a, self, true, nowMS)
	}
}

func (t *StoneGodBehavior) Interrupt(a *arena.Arena, self *arena.TankActor, _ string, nowMS int64) {
	if t.ready != nil && t.ready.slot == 1 && self.Alive {
		return
	}
	if t.ready != nil {
		a.EmitPacket(arena.EncodeInterrupt(uint32(self.ID), uint32(t.ready.skill)))
		if t.ready.objID != 0 {
			a.RemoveObject(t.ready.objID, false)
		}
		t.ready = nil
	}
	if t.dash != nil {
		self.Position = self.StopPosition(a, nowMS, false)
		self.Motion = nil
		self.ForcedUntil.Set(nowMS)
		t.dash = nil
		removeBuffIDs(a, self, nowMS, 384302)
		stoneMoveScene(a, self, self.Position, 0, 5)
	}
	if !self.Alive {
		t.endBurrow(a, self, nowMS)
		t.endStorm(a, self, nowMS)
		t.endAttach(a, self, false, nowMS)
	}
	self.SyncSpeed(a, nowMS)
}

func (t *StoneGodBehavior) OnControl(a *arena.Arena, self, source *arena.TankActor, buff *arena.BuffInstance, nowMS int64) {
	if buff == nil {
		return
	}
	et := rowInt(buffRow(a.Catalog, buff.TemplateID), "nEffectType", 0)
	if et == 0 {
		et = buff.EffectType
	}
	if et == 30 || et == 35 || et == 66 {
		t.Interrupt(a, self, "control", nowMS)
	}
}

func (t *StoneGodBehavior) HandleFlight(a *arena.Arena, self *arena.TankActor, proj *arena.FlightProjectile, nowMS int64) bool {
	if proj.SkillTemplate != 384100 && proj.SkillTemplate != 384421 {
		return false
	}
	piercingStep(a, self, proj, nowMS, proj.SkillTemplate == 384421, 36.0, func(tgt *arena.TankActor) {
		_, _ = self.Damage(a, tgt, proj.Raw, arena.DamageOptions{
			School:  combatmath.SchoolPhysical,
			Basic:   proj.Basic,
			SkillID: proj.SkillTemplate,
		}, nowMS)
		if !proj.Basic {
			applyBuffIDs(a, self, tgt, nowMS, 384422, 384423)
		}
	})
	return true
}

func (t *StoneGodBehavior) emerge(a *arena.Arena, self *arena.TankActor, cast *stoneCast, nowMS int64) {
	if t.ready != cast || !self.Alive {
		return
	}
	t.ready = nil
	pos := self.BlinkDestination(a, self.PositionAt(nowMS), cast.dest, nowMS)
	t.endBurrow(a, self, nowMS)
	a.RemoveObject(cast.objID, true)
	self.Position = pos
	self.Motion = nil
	stoneMoveScene(a, self, pos, 0, 5)
	p := ptFromInt(pos)
	emitSkillScene(a, self, 384211, p, p, 0)
	ownerID := self.ID
	for _, tgt := range areaEnemyTargets(a, self, p, -1, nowMS) {
		if !tgt.Alive || geometry.Dist(p, tgt.PositionAt(nowMS)) > 168 {
			continue
		}
		dealSchoolDamage(a, self, tgt, decMulStr(a.DecCtx, cast.power, "1.62"), combatmath.SchoolPhysical, 384211, nowMS)
		applyBuffIDs(a, self, tgt, nowMS, 384222)
		tID, tGen := tgt.ID, tgt.Generation
		var finDL arena.Deadline
		finDL.Set(nowMS + 1000)
		a.RegisterDeadline(&finDL)
		var stepFall func(at int64)
		stepFall = func(at int64) {
			a.Queue(at, func(ar *arena.Arena, dueMS int64) {
				cur, ok := ar.Actor(ownerID)
				t2, okT := ar.Actor(tID)
				if !ok || !okT || !t2.Alive || t2.Generation != tGen {
					return
				}
				if t2.HasBuff(384222, dueMS) && dueMS < finDL.AtMS {
					stepFall(min64(dueMS+100, finDL.AtMS))
					return
				}
				applyBuffDur(ar, cur, t2, 384223, 2000, dueMS)
			})
		}
		stepFall(nowMS + 100)
	}
	self.SyncSpeed(a, nowMS)
}

func (t *StoneGodBehavior) stepStorm(a *arena.Arena, ownerID int, cast *stoneCast, atMS int64) {
	a.Queue(atMS, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(ownerID)
		if !ok || t.storm != cast || !cur.Alive {
			return
		}
		if cast.count < 5 && dueMS >= cast.phaseEnd.AtMS {
			cast.count = 0
			removeBuffIDs(ar, cur, dueMS, 384414, 384415, 384416, 384417)
		}
		for _, tgt := range areaEnemyTargets(ar, cur, cur.PositionAt(dueMS), -1, dueMS) {
			d := geometry.Dist(cur.PositionAt(dueMS), tgt.PositionAt(dueMS))
			if !tgt.Alive || d > 192 {
				continue
			}
			applyBuffIDs(ar, cur, tgt, dueMS, 384411)
			if d <= 120 {
				applyBuffIDs(ar, cur, tgt, dueMS, 384412)
			}
			raw := decMulStr(ar.DecCtx, cast.power, "0.25")
			if d > 120 {
				raw = decMulStr(ar.DecCtx, raw, "5")
			}
			out := dealSchoolDamage(ar, cur, tgt, raw, combatmath.SchoolPhysical, 384401, dueMS)
			if out.Applied && out.Result.HPLoss != nil && out.Result.HPLoss.Sign() > 0 && cast.count < 5 {
				removeBuffIDs(ar, cur, dueMS, 384414, 384415, 384416, 384417)
				cast.count++
				cast.phaseEnd.Set(dueMS + 3000)
				applyBuffIDs(ar, cur, cur, dueMS, 384413+cast.count)
				if cast.count == 5 {
					cast.phaseEnd.Set(dueMS + 5000)
					cur.RemoveBuffByTemplate(ar, 384402, dueMS)
					applyBuffIDs(ar, cur, cur, dueMS, 384431)
					cur.SetCooldown(10, 384421, dueMS)
					t.emitCD(ar, cur, 10, true, dueMS)
					ar.Queue(cast.phaseEnd.AtMS, func(a2 *arena.Arena, eMS int64) {
						if c2, ok2 := a2.Actor(ownerID); ok2 && t.storm == cast {
							t.endStorm(a2, c2, eMS)
						}
					})
				}
			}
		}
		if dueMS < cast.end.AtMS {
			t.stepStorm(ar, ownerID, cast, min64(dueMS+500, cast.end.AtMS))
		} else if cast.count < 5 {
			t.endStorm(ar, cur, dueMS)
		}
	})
}

func (t *StoneGodBehavior) stepDash(a *arena.Arena, ownerID int, cast *stoneCast, atMS int64) {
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
			if tgt.ID == cur.ID || !tgt.Alive || tgt.IsNPC || tgt.IsMapObject || tgt.IsSummon || tgt.IsBase || tgt.IsUntargetable(ar, dueMS) {
				continue
			}
			if f, okC := arena.ActorContact(start, end, tgt, cast.previous.AtMS, dueMS, geometry.TankContactRadius); okC {
				if best == nil || f < bestF || (f == bestF && tgt.ID < best.ID) {
					best = tgt
					bestF = f
				}
			}
		}
		if best != nil {
			t.dash = nil
			cur.Motion = nil
			cur.ForcedUntil.Set(dueMS)
			cast.targetID = best.ID
			cast.targetGeneration = best.Generation
			cast.end.Set(dueMS + 5000)
			cast.wasImmune = cur.DamageImmuneFlag
			cast.maxHP = cur.MaxHP
			cast.attachedTarget = best
			t.attach = cast
			cur.DamageImmuneFlag = true
			removeBuffIDs(ar, cur, dueMS, 384302)
			applyBuffDur(ar, cur, cur, 384311, 5000, dueMS)
			applyBuffDur(ar, cur, cur, 384312, 5000, dueMS)
			applyBuffIDs(ar, cur, best, dueMS, 384321, 384322)
			t.stepAttach(ar, ownerID, cast, dueMS+500)
			cur.SyncSpeed(ar, dueMS)
			return
		}
		if dueMS >= cast.end.AtMS || cur.Motion == nil || dueMS >= cur.Motion.End.AtMS {
			t.dash = nil
			cur.ForcedUntil.Set(dueMS)
			removeBuffIDs(ar, cur, dueMS, 384302)
			return
		}
		cast.previous.Set(dueMS)
		t.stepDash(ar, ownerID, cast, min64(dueMS+20, cast.end.AtMS))
	})
}

func (t *StoneGodBehavior) stepAttach(a *arena.Arena, ownerID int, cast *stoneCast, atMS int64) {
	a.Queue(atMS, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(ownerID)
		if !ok || t.attach != cast || !cur.Alive {
			return
		}
		tgt, okT := ar.Actor(cast.targetID)
		if !okT || !tgt.Alive || tgt.Generation != cast.targetGeneration {
			t.endAttach(ar, cur, true, dueMS)
			return
		}
		tgtPos := tgt.PositionAt(dueMS)
		emitSkillScene(ar, cur, 384331, tgtPos, tgtPos, tgt.ID)
		applyBuffDur(ar, cur, cur, 384333, min64(600, max64(1, cast.end.AtMS-dueMS)), dueMS)
		if tgt.Camp == cur.Camp {
			tgt.AddBuffShield(ar, 384334, decMulStr(ar.DecCtx, cast.maxHP, "0.1"), cur, -1, false, dueMS)
			applyBuffIDs(ar, cur, tgt, dueMS, 384335, 384336)
		} else {
			applyBuffIDs(ar, cur, tgt, dueMS, 384337, 384338)
			_, _ = cur.Damage(ar, tgt, decMulStr(ar.DecCtx, cast.power, "0.35"), arena.DamageOptions{
				School:   combatmath.SchoolPhysical,
				SkillID:  384331,
				Periodic: true,
			}, dueMS)
		}
		if t.attach != cast {
			return
		}
		applyBuffIDs(ar, cur, tgt, dueMS, 384340)
		if dueMS >= cast.end.AtMS {
			t.endAttach(ar, cur, true, dueMS)
		} else {
			t.stepAttach(ar, ownerID, cast, dueMS+500)
		}
	})
}

func (t *StoneGodBehavior) Cast(a *arena.Arena, self *arena.TankActor, req arena.CastRequest, nowMS int64) bool {
	slot := req.Slot
	_, ok := stoneSlots[slot]
	e2 := slot == 1 && t.burrow != nil && nowMS >= t.burrow.begin.AtMS+1000 && nowMS < t.burrow.phaseEnd.AtMS && t.ready == nil
	r2 := slot == 10 && t.storm != nil && t.storm.count == 5
	if !ok || !self.Alive || self.SkillSealed(a, slot, nowMS) || (!e2 && self.Blocked(a, "attack", nowMS)) || nowMS < self.CooldownEnd(slot) {
		return false
	}
	start := ptFromInt(req.Start)
	dest := ptFromInt(req.Dest)
	if (slot == 0 || slot == 2 || r2) && start == dest {
		return false
	}
	power := self.CombatStat(a, "iAttack", nowMS)
	if slot == 0 {
		self.SetCooldown(0, 384100, nowMS+self.FireIntervalMS(a, nowMS))
		self.Shoot(a, dest, arena.ShootOptions{
			SkillTemplate: 384100,
			School:        combatmath.SchoolPhysical,
			Basic:         true,
			Raw:           power,
			Start:         &start,
		}, nowMS)
		if a.ActiveCaster != self {
			t.emitCD(a, self, 0, false, nowMS)
		}
		return true
	}
	ownerID := self.ID
	if e2 {
		if !a.Map.Inside(dest) || geometry.Dist(start, dest) > 480 {
			return false
		}
		bDest := ptFromInt(self.BlinkDestination(a, start, dest, nowMS))
		id := a.AddObject(384213, self.Camp, self.ID, intPoint(bDest))
		cast := &stoneCast{slot: 1, skill: 384211, dest: bDest, power: power, generation: self.Generation, objID: id}
		t.ready = cast
		self.RemoveBuffByTemplate(a, 384207, nowMS)
		t.burrow.phaseEnd.Set(nowMS)
		a.Queue(nowMS+500, func(ar *arena.Arena, dueMS int64) {
			if cur, ok := ar.Actor(ownerID); ok {
				t.emerge(ar, cur, cast, dueMS)
			}
		})
		emitSkillReadyScene(a, self, 384211, start, bDest, 0)
		if a.ActiveCaster != self {
			t.emitCD(a, self, 1, false, nowMS)
		}
		self.SyncSpeed(a, nowMS)
		return true
	}
	if slot == 1 {
		self.Position = self.PrepareDisplacement(a, nowMS, false, false)
		self.Motion = nil
		cast := &stoneCast{power: power, generation: self.Generation}
		cast.begin.Set(nowMS)
		cast.end.Set(nowMS + 4000)
		cast.phaseEnd.Set(nowMS + 3000)
		a.RegisterDeadline(&cast.begin, &cast.end, &cast.phaseEnd)
		t.burrow = cast
		self.SetCooldown(1, 384201, nowMS+1000)
		for tmpl := 384201; tmpl <= 384207; tmpl++ {
			applyBuffIDs(a, self, self, nowMS, tmpl)
		}
		applyBuffIDs(a, self, self, nowMS, 384209, 384210)
		self.AddBuffShield(a, 384111, decMulStr(a.DecCtx, self.MaxHP, "0.05"), self, -1, false, nowMS)
		for d := int64(500); d <= 4000; d += 500 {
			a.Queue(nowMS+d, func(ar *arena.Arena, dueMS int64) {
				cur, ok := ar.Actor(ownerID)
				if !ok || t.burrow != cast || !cur.Alive {
					return
				}
				_, _ = cur.RestoreHP(ar, decMulStr(ar.DecCtx, decSub(ar.DecCtx, cur.MaxHP, cur.HP), "0.05"), cur, dueMS)
				if dueMS == cast.begin.AtMS+1000 {
					applyBuffIDs(ar, cur, cur, dueMS, 384208, 384217, 384218)
				}
				if dueMS == cast.phaseEnd.AtMS {
					t.emitCD(ar, cur, 1, true, dueMS)
				}
				if dueMS == cast.begin.AtMS+3500 && t.ready == nil {
					pos := cur.PositionAt(dueMS)
					id := ar.AddObject(384213, cur.Camp, cur.ID, intPoint(pos))
					rCast := &stoneCast{slot: 1, skill: 384211, dest: pos, power: cast.power, generation: cur.Generation, objID: id}
					t.ready = rCast
					ar.Queue(dueMS+500, func(a2 *arena.Arena, eMS int64) {
						if c2, ok2 := a2.Actor(ownerID); ok2 {
							t.emerge(a2, c2, rCast, eMS)
						}
					})
				}
			})
		}
		t.emitCD(a, self, 1, true, nowMS)
		if a.ActiveCaster != self {
			t.emitCD(a, self, 1, false, nowMS)
		}
		emitSkillScene(a, self, 384201, start, start, 0)
		self.SyncSpeed(a, nowMS)
		return true
	}
	if slot == 10 && !r2 {
		cast := &stoneCast{power: power}
		cast.begin.Set(nowMS)
		cast.end.Set(nowMS + 5000)
		cast.phaseEnd.Set(nowMS + 3000)
		a.RegisterDeadline(&cast.begin, &cast.end, &cast.phaseEnd)
		t.storm = cast
		self.SetCooldown(10, 384401, nowMS+5000)
		applyBuffIDs(a, self, self, nowMS, 384401, 384402)
		t.stepStorm(a, ownerID, cast, nowMS+500)
		if a.ActiveCaster != self {
			t.emitCD(a, self, 10, false, nowMS)
		}
		self.SyncSpeed(a, nowMS)
		return true
	}
	t.endStorm(a, self, nowMS)
	if slot == 2 {
		self.SetCooldown(2, 384301, nowMS+self.SkillCooldown(a, 30000, 2))
	}
	sk := 384301
	var delay int64 = 300
	if slot == 10 {
		sk = 384421
		delay = 150
	}
	self.Position = self.PrepareDisplacement(a, nowMS, false, false)
	self.Motion = nil
	cast := &stoneCast{slot: slot, skill: sk, dest: dest, power: power, generation: self.Generation}
	a.RegisterDeadline(&cast.end, &cast.previous)
	t.ready = cast
	a.Queue(nowMS+delay, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(ownerID)
		if !ok || t.ready != cast || !cur.Alive || cur.Generation != cast.generation {
			return
		}
		t.ready = nil
		cur.SyncSpeed(ar, dueMS)
		cStart := cur.PositionAt(dueMS)
		if cast.slot == 10 {
			ang := math.Atan2(cast.dest.Y-cStart.Y, cast.dest.X-cStart.X)
			for _, deg := range []float64{0, 72, -72, 144, -144} {
				rad := ang + deg*math.Pi/180.0
				aim := geometry.Point{X: float64(pycompat.Round(cStart.X + 480*math.Cos(rad))), Y: float64(pycompat.Round(cStart.Y + 480*math.Sin(rad)))}
				cur.Shoot(ar, aim, arena.ShootOptions{
					SkillTemplate: 384421,
					School:        combatmath.SchoolPhysical,
					Raw:           decMulStr(ar.DecCtx, cast.power, "2.08"),
					Start:         &cStart,
					ThroughWalls:  true,
				}, dueMS)
			}
			return
		}
		dur := cur.SetMotion(ar, cStart, aimedPoint(cStart, cast.dest, 480, true), 960, 8, 3, dueMS)
		cur.ForcedUntil.Set(dueMS + dur)
		cast.origin = cStart
		cast.previous.Set(dueMS)
		cast.end.Set(dueMS + dur)
		t.dash = cast
		applyBuffDur(ar, cur, cur, 384302, dur, dueMS)
		if cur.Motion != nil {
			stoneMoveScene(ar, cur, intPoint(cur.Motion.Dest), 960, 3)
		}
		t.stepDash(ar, ownerID, cast, dueMS+min64(20, dur))
	})
	emitSkillReadyScene(a, self, sk, start, dest, 0)
	if a.ActiveCaster != self {
		t.emitCD(a, self, slot, false, nowMS)
	}
	self.SyncSpeed(a, nowMS)
	return true
}
