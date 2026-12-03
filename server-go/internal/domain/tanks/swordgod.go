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

var swordGodSlots = map[int]int{0: 355100, 1: 355201, 2: 355301, 10: 355401}

func isSwordGodNonPlayer(target *arena.TankActor) bool {
	return target.IsNPC || target.NPCTemplateID != 0 || target.IsSummon || target.IsMapObject || target.IsRobo || target.IsBase
}

type swordGodCast struct {
	dest  geometry.Point
	power *apd.Decimal
	speed float64
}

// SwordGodBehavior implements tank 10000081 (Kiem Than).
type SwordGodBehavior struct {
	arena.BaseBehavior
	borrowed          bool
	registered        bool
	emittedCastCDSlot int
	eCount            int
	eNextCharge       arena.Deadline
	ready             *swordGodCast
	nearby            bool
	walkPrev          arena.Deadline
	walkEnd           arena.Deadline
	walkNextAt        arena.Deadline
	walkDist          float64
}

// NewSwordGodBehavior constructs a SwordGod tank behavior.
func NewSwordGodBehavior() arena.TankBehavior {
	return &SwordGodBehavior{
		eCount:            3,
		emittedCastCDSlot: -1,
	}
}

func (t *SwordGodBehavior) HandlesSlot0Cast() bool { return true }

func (t *SwordGodBehavior) syncECharge(self *arena.TankActor) {
	if t.borrowed || self == nil || self.Cooldowns == nil {
		return
	}
	if cs, ok := self.Cooldowns.Get(1); ok && cs != nil {
		cs.Charges = &combatmath.Charges{Maximum: 3, Available: t.eCount}
		cs.NextCharge = t.eNextCharge
	}
}

// SetBorrowedMode marks this behavior as a Kakashi borrowed-E donor.
func (t *SwordGodBehavior) SetBorrowedMode(borrowed bool) {
	t.borrowed = borrowed
}

// ShiftDeadlines shifts unregistered behavior deadlines on pause/resume (Arena.ShiftAll).
func (t *SwordGodBehavior) ShiftDeadlines(deltaMS int64) {
	if deltaMS == 0 || t.registered {
		return
	}
	t.eNextCharge.Shift(deltaMS)
	t.walkPrev.Shift(deltaMS)
	t.walkEnd.Shift(deltaMS)
	t.walkNextAt.Shift(deltaMS)
}

// CooldownPacket returns the MsgSBattleCooldown (1572) packet for slot, including E charge state on slot 1.
func (t *SwordGodBehavior) CooldownPacket(a *arena.Arena, self *arena.TankActor, slot int, _ int64) *arena.Packet {
	if t.borrowed {
		return nil
	}
	if a != nil && a.ActiveCaster == self && a.CurrentSlot == slot && t.emittedCastCDSlot == slot {
		t.emittedCastCDSlot = -1
		return nil
	}
	skillID, ok := swordGodSlots[slot]
	if !ok {
		return nil
	}
	cnt := int8(-1)
	var next uint64
	if slot == 1 {
		cnt = int8(t.eCount)
		if t.eNextCharge.Active {
			next = uint64(t.eNextCharge.AtMS)
		}
	}
	pkt := arena.EncodeCooldown(uint32(skillID), uint8(slot), cnt, uint64(self.CooldownEnd(slot)), next, uint32(self.ID))
	return &pkt
}

func (t *SwordGodBehavior) emitCD(a *arena.Arena, self *arena.TankActor, slot int) {
	if t.borrowed {
		return
	}
	cnt := int8(-1)
	var next int64
	if slot == 1 {
		cnt = int8(t.eCount)
		if t.eNextCharge.Active {
			next = t.eNextCharge.AtMS
		}
	}
	emitCooldownSlot(a, self, swordGodSlots[slot], slot, cnt, self.CooldownEnd(slot), next, false)
	if a != nil && a.ActiveCaster == self && a.CurrentSlot == slot && a.DamageContextID != 0 {
		t.emittedCastCDSlot = slot
	}
}

// AddResource implements arena.ResourceProvider for external MP grants/drains.
func (t *SwordGodBehavior) AddResource(a *arena.Arena, self *arena.TankActor, delta int, nowMS int64) {
	t.resource(a, self, delta, nowMS)
}

func (t *SwordGodBehavior) resource(a *arena.Arena, self *arena.TankActor, delta int, nowMS int64) {
	if self.NoelBoxID != 0 {
		return
	}
	if t.borrowed {
		self.AddMP(a, delta, false)
		return
	}
	old := self.MP
	next := old + delta
	if next < 0 {
		next = 0
	} else if next > 100 {
		next = 100
	}
	self.MP = next
	if delta > 0 {
		t.walkEnd.Set(nowMS + 2000)
	}
	if next != old {
		a.QueueSceneUpdate().MP = append(a.QueueSceneUpdate().MP, arena.ValueEvent{Owner: uint32(self.ID), Value: int32(next)})
	}
}

func (t *SwordGodBehavior) OnSpawn(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	if t.borrowed {
		return
	}
	t.registered = true
	t.emittedCastCDSlot = -1
	a.RegisterDeadline(&t.eNextCharge, &t.walkPrev, &t.walkEnd, &t.walkNextAt)
	self.MP = 0
	t.ready = nil
	t.nearby = false
	t.walkPrev.Set(nowMS)
	t.walkEnd.Set(nowMS + 2000)
	t.walkNextAt.Clear()
	t.walkDist = 0
	t.syncECharge(self)
	a.QueueSceneUpdate().MP = append(a.QueueSceneUpdate().MP, arena.ValueEvent{Owner: uint32(self.ID), Value: 0})
	t.stepAura(a, self.ID, self.Generation, nowMS)
}

func (t *SwordGodBehavior) stepAura(a *arena.Arena, ownerID, gen int, atMS int64) {
	a.Queue(atMS, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(ownerID)
		if !ok || !cur.Alive || cur.Generation != gen {
			return
		}
		nearby := false
		curPos := cur.PositionAt(dueMS)
		for _, tgt := range ar.ActorsInOrder() {
			if !tgt.Alive || tgt.Camp == cur.Camp || tgt.IsUntargetable(ar, dueMS) {
				continue
			}
			if geometry.Dist(curPos, tgt.PositionAt(dueMS)) <= 360 {
				nearby = true
				break
			}
		}
		t.nearby = nearby
		t.stepAura(ar, ownerID, gen, dueMS+1000)
		cur.SyncSpeed(ar, dueMS)
	})
}

func (t *SwordGodBehavior) Speed(a *arena.Arena, self *arena.TankActor, baseSpeed float64, nowMS int64) float64 {
	if t.borrowed {
		return baseSpeed
	}
	_, ok36 := self.BuffTypes(a, nowMS)[36]
	if t.nearby && !ok36 {
		statSpeed := float64(rowInt(self.Stats, "iSpeed", 180))
		return baseSpeed + float64(pycompat.Round(statSpeed*0.25))
	}
	return baseSpeed
}

func (t *SwordGodBehavior) cleanseAll(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	self.Cleanse(a, nowMS)
	for _, b := range self.Buffs.Values() {
		src, ok := a.Actor(b.SourceID)
		if ok && src.Camp != self.Camp {
			et := rowInt(buffRow(a.Catalog, b.TemplateID), "nEffectType", 0)
			if et == 0 {
				et = b.EffectType
			}
			if et == 30 || et == 35 || et == 36 || et == 39 || et == 62 || et == 66 {
				self.RemoveBuffByTemplate(a, b.TemplateID, nowMS)
			}
		}
	}
}

func (t *SwordGodBehavior) Interrupt(a *arena.Arena, self *arena.TankActor, _ string, nowMS int64) {
	t.ready = nil
}

func (t *SwordGodBehavior) Update(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	if t.borrowed {
		self.SyncSpeed(a, nowMS)
		return
	}
	for t.eNextCharge.Active && nowMS >= t.eNextCharge.AtMS {
		if t.eCount < 3 {
			t.eCount++
		}
		if t.eCount < 3 {
			t.eNextCharge.Set(t.eNextCharge.AtMS + self.SkillCooldown(a, 6000, -1))
		} else {
			t.eNextCharge.Clear()
		}
		t.syncECharge(self)
		t.emitCD(a, self, 1)
	}
	dist := 0.0
	if self.Alive && self.Motion != nil && self.Motion.Kind == 0 {
		start := max64(self.Motion.Begin.AtMS, t.walkPrev.AtMS)
		finish := min64(nowMS, self.Motion.End.AtMS)
		if finish > start && self.Motion.End.AtMS > self.Motion.Begin.AtMS {
			dist = geometry.Dist(self.Motion.Start, self.Motion.Dest) * float64(finish-start) / float64(self.Motion.End.AtMS-self.Motion.Begin.AtMS)
		}
	}
	if dist > 0 {
		t.walkDist += dist
		t.walkEnd.Set(nowMS + 2000)
		if t.walkDist >= 120 && (!t.walkNextAt.Active || nowMS >= t.walkNextAt.AtMS) {
			t.walkDist -= 120
			t.walkNextAt.Set(nowMS + 1000)
			t.resource(a, self, 5, nowMS)
		}
	} else if self.Alive && t.walkEnd.Due(nowMS) {
		t.walkDist = 0
		t.resource(a, self, -100, nowMS)
	}
	t.walkPrev.Set(nowMS)
}

func (t *SwordGodBehavior) HandleFlight(a *arena.Arena, self *arena.TankActor, proj *arena.FlightProjectile, nowMS int64) bool {
	if proj.SkillTemplate != 355201 {
		return false
	}
	piercingStep(a, self, proj, nowMS, false, geometry.TankContactRadius, func(target *arena.TankActor) {
		cast, _ := proj.Context.(*swordGodCast)
		if cast == nil {
			return
		}
		dist := math.Min(840.0, geometry.Dist(proj.Start, target.PositionAt(nowMS)))
		dDec := pycompat.MustDecimal(strconv.FormatFloat(dist, 'g', -1, 64))
		step := new(apd.Decimal)
		_ = a.DecCtx.Quo(step, dDec, pycompat.DecimalFromInt(840))
		raw := decMul(a.DecCtx, cast.power, decAdd(a.DecCtx, pycompat.DecimalFromInt(1), step))
		out, _ := self.Damage(a, target, raw, arena.DamageOptions{
			School:      combatmath.SchoolPhysical,
			SkillID:     355201,
			IgnoreArmor: true,
		}, nowMS)
		if a.Finished() {
			return
		}
		if !isSwordGodNonPlayer(target) {
			applyBuffIDs(a, self, target, nowMS, 355202)
		}
		if out.Applied && out.Result.HPLoss != nil && out.Result.HPLoss.Sign() > 0 && self.Alive && self.Generation == proj.SourceGeneration {
			prevVer := self.BuffVersion(355204)
			applyBuffIDs(a, self, self, nowMS, 355204)
			ver := self.BuffVersion(355204)
			if ver != prevVer && self.HasBuff(355204, nowMS) && self.BuffSource(355204) == self.ID {
				t.stepRefund(a, self.ID, self.Generation, ver, 0, nowMS+300)
			}
		}
	})
	return true
}

func (t *SwordGodBehavior) stepRefund(a *arena.Arena, ownerID, gen, ver, idx int, atMS int64) {
	a.Queue(atMS, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(ownerID)
		if !ok || !cur.Alive || cur.Generation != gen || cur.BuffVersion(355204) != ver {
			return
		}
		if idx < 4 {
			t.stepRefund(ar, ownerID, gen, ver, idx+1, dueMS+300)
		}
		t.resource(ar, cur, 5, dueMS)
	})
}

func (t *SwordGodBehavior) Cast(a *arena.Arena, self *arena.TankActor, req arena.CastRequest, nowMS int64) bool {
	t.emittedCastCDSlot = -1
	slot := req.Slot
	skillID, ok := swordGodSlots[slot]
	if !ok || !self.Alive || nowMS < self.CooldownEnd(slot) {
		return false
	}
	if slot != 10 && (self.Blocked(a, "attack", nowMS) || self.SkillSealed(a, slot, nowMS)) {
		return false
	}
	start := ptFromInt(req.Start)
	dest := ptFromInt(req.Dest)
	if ((slot == 0 || slot == 1) && start == dest) || (slot == 1 && (t.eCount == 0 || t.ready != nil)) {
		return false
	}
	energy := self.MP
	if energy > 100 {
		energy = 100
	}
	if energy < 0 {
		energy = 0
	}
	eDec := pycompat.DecimalFromInt(int64(energy))
	step := new(apd.Decimal)
	_ = a.DecCtx.Quo(step, decMulStr(a.DecCtx, eDec, "0.25"), pycompat.DecimalFromInt(100))
	power := decMul(a.DecCtx, self.CombatStat(a, "iAttack", nowMS), decAdd(a.DecCtx, pycompat.DecimalFromInt(1), step))
	ownerID := self.ID
	if slot == 0 {
		self.SetCooldown(0, 355100, nowMS+self.FireIntervalMS(a, nowMS))
		self.Shoot(a, dest, arena.ShootOptions{
			SkillTemplate: 355100,
			School:        combatmath.SchoolPhysical,
			Basic:         true,
			Raw:           power,
			Start:         &start,
		}, nowMS)
		t.emitCD(a, self, 0)
		return true
	}
	if slot == 1 {
		t.eCount--
		if !t.eNextCharge.Active {
			t.eNextCharge.Set(nowMS + self.SkillCooldown(a, 6000, -1))
		}
		t.syncECharge(self)
		self.SetCooldown(1, 355201, nowMS+self.SkillCooldown(a, 2000, 1))
		step5 := new(apd.Decimal)
		_ = a.DecCtx.Quo(step5, decMulStr(a.DecCtx, eDec, "0.5"), pycompat.DecimalFromInt(100))
		cast := &swordGodCast{
			dest:  dest,
			power: decMul(a.DecCtx, self.CombatStat(a, "iAttack", nowMS), decAdd(a.DecCtx, pycompat.DecimalFromInt(1), step5)),
			speed: 1.0 + 0.5*float64(energy)/100.0,
		}
		castGen := self.Generation
		t.ready = cast
		a.Queue(nowMS+50, func(ar *arena.Arena, dueMS int64) {
			cur, ok := ar.Actor(ownerID)
			if !ok || t.ready != cast || !cur.Alive || cur.Generation != castGen {
				return
			}
			t.ready = nil
			cStart := cur.PositionAt(dueMS)
			cur.Shoot(ar, cast.dest, arena.ShootOptions{
				SkillTemplate:   355201,
				School:          combatmath.SchoolPhysical,
				Raw:             zeroDecimal(),
				Start:           &cStart,
				ThroughWalls:    true,
				SpeedMultiplier: cast.speed,
				Context:         cast,
			}, dueMS)
		})
		t.resource(a, self, -100, nowMS)
		applyBuffIDs(a, self, self, nowMS, 355211)
		t.emitCD(a, self, 1)
		return true
	}
	baseCD := int64(10000)
	if slot == 2 {
		baseCD = 25000
	}
	self.SetCooldown(slot, skillID, nowMS+self.SkillCooldown(a, baseCD, slot))
	t.emitCD(a, self, slot)
	if slot == 2 {
		for _, tgt := range areaEnemyTargets(a, self, start, 1200, nowMS) {
			if isSwordGodNonPlayer(tgt) || tgt.HasBuff(355301, nowMS) {
				continue
			}
			applyBuffIDs(a, self, tgt, nowMS, 355301)
			if !tgt.HasBuff(355301, nowMS) || tgt.BuffSource(355301) != self.ID {
				continue
			}
			tID := tgt.ID
			tGen := tgt.Generation
			ver := tgt.BuffVersion(355301)
			a.Queue(nowMS+1500, func(ar *arena.Arena, dueMS int64) {
				cur, ok := ar.Actor(ownerID)
				tgt2, okT := ar.Actor(tID)
				if !ok || !okT || !tgt2.Alive || tgt2.Generation != tGen || tgt2.BuffVersion(355301) != ver {
					return
				}
				marked := tgt2.HasBuff(355202, dueMS) && tgt2.BuffSource(355202) == cur.ID
				missing := decSub(ar.DecCtx, tgt2.MaxHP, tgt2.HP)
				removeBuffIDs(ar, tgt2, dueMS, 355301)
				if marked {
					removeBuffIDs(ar, tgt2, dueMS, 355202)
				}
				mult := "1"
				if marked {
					mult = "3"
				}
				dealSchoolDamage(ar, cur, tgt2, decMulStr(ar.DecCtx, power, mult), combatmath.SchoolPhysical, 355301, dueMS)
				dealSchoolDamage(ar, cur, tgt2, decMulStr(ar.DecCtx, missing, "0.15"), combatmath.SchoolTrue, 355301, dueMS)
				applyBuffIDs(ar, cur, tgt2, dueMS, 355305)
			})
		}
		return true
	}
	t.cleanseAll(a, self, nowMS)
	t.resource(a, self, 50, nowMS)
	applyBuffIDs(a, self, self, nowMS, 355403)
	emitSkillScene(a, self, 355401, start, start, 0)
	for _, tgt := range areaEnemyTargets(a, self, start, 196, nowMS) {
		dealSchoolDamage(a, self, tgt, power, combatmath.SchoolPhysical, 355401, nowMS)
		if a.Finished() {
			return true
		}
		applyBuffIDs(a, self, tgt, nowMS, 355406)
		if tgt.Alive && !tgt.CCImmune(a, false, nowMS) {
			origin := ptFromInt(tgt.PrepareDisplacement(a, nowMS, true, false))
			aimTgt := origin
			if origin == start {
				aimTgt = geometry.Point{X: start.X + 1, Y: start.Y}
			}
			pDest := aimedPoint(start, aimTgt, geometry.Dist(start, origin)+240, true)
			dur := tgt.SetMotion(a, origin, pDest, 720, 8, 1, nowMS)
			tgt.ForcedUntil.Set(nowMS + dur)
			if tgt.Motion != nil {
				dPt := intPoint(tgt.Motion.Dest)
				a.QueueSceneUpdate().Moves = append(a.QueueSceneUpdate().Moves, arena.MoveEvent{
					Owner:     uint32(tgt.ID),
					X:         int16(dPt.X),
					Y:         int16(dPt.Y),
					Speed:     720,
					Direction: 8,
					Kind:      1,
				})
			}
		}
	}
	return true
}
