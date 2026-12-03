package tanks

import (
	"fmt"
	"math"
	"sort"

	"github.com/cockroachdb/apd/v3"

	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/combatmath"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/pycompat"
)

var giongSlots = map[int]int{0: 317100, 1: 317201, 2: 317301, 10: 317401}

var giongSlotOrder = [...]int{0, 1, 2, 10}

type giongCast struct {
	slot             int
	dest             geometry.Point
	power            *apd.Decimal
	generation       int
	targetID         int
	targetGeneration int
}

// GiongBehavior implements tank 10000043 (Thanh Giong).
type GiongBehavior struct {
	arena.BaseBehavior
	shotCount     int
	enhancedCount int
	ready         *giongCast
}

// NewGiongBehavior constructs a Giong tank behavior.
func NewGiongBehavior() arena.TankBehavior {
	return &GiongBehavior{}
}

func (t *GiongBehavior) HandlesSlot0Cast() bool {
	return true
}

func (t *GiongBehavior) IsReady() bool {
	return t.ready != nil
}

func (t *GiongBehavior) CooldownPacket(_ *arena.Arena, self *arena.TankActor, slot int, _ int64) *arena.Packet {
	skillID, ok := giongSlots[slot]
	if !ok {
		return nil
	}
	pkt := arena.EncodeCooldown(uint32(skillID), uint8(slot), -1, uint64(max64(0, self.CooldownEnd(slot))), 0, uint32(self.ID))
	return &pkt
}

func (t *GiongBehavior) syncCooldownSlots(self *arena.TankActor) {
	if self == nil || self.Cooldowns == nil {
		return
	}
	for _, slot := range giongSlotOrder {
		skillID := giongSlots[slot]
		cs, ok := self.Cooldowns.Get(slot)
		if !ok {
			self.Cooldowns.Set(slot, &arena.CooldownSlot{Slot: slot, SkillID: skillID})
		} else if cs.SkillID == 0 {
			cs.SkillID = skillID
		}
	}
}

func (t *GiongBehavior) emitCD(a *arena.Arena, self *arena.TankActor, slot int) {
	emitCooldownSlot(a, self, giongSlots[slot], slot, -1, self.CooldownEnd(slot), 0, false)
}

func (t *GiongBehavior) OnSpawn(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	t.shotCount = 0
	t.enhancedCount = 0
	t.ready = nil
	t.syncCooldownSlots(self)
	applyBuffIDs(a, self, self, nowMS, 317101)
}

func (t *GiongBehavior) Blocked(a *arena.Arena, self *arena.TankActor, action string, nowMS int64) bool {
	return t.BaseBehavior.Blocked(a, self, action, nowMS) || t.ready != nil
}

func (t *GiongBehavior) Interrupt(a *arena.Arena, self *arena.TankActor, _ string, nowMS int64) {
	cast := t.ready
	t.ready = nil
	if cast == nil {
		return
	}
	a.EmitPacket(arena.EncodeInterrupt(uint32(self.ID), uint32(giongSlots[cast.slot])))
	if cast.slot == 2 {
		self.SetCooldown(2, 317301, nowMS+self.SkillCooldown(a, 6000, 2))
		t.emitCD(a, self, 2)
	}
}

func (t *GiongBehavior) OnTargetDeath(a *arena.Arena, self, target *arena.TankActor, nowMS int64) {
	if target != nil && t.ready != nil && t.ready.targetID != 0 && t.ready.targetID == target.ID {
		t.Interrupt(a, self, "target_death", nowMS)
	}
}

func (t *GiongBehavior) bamboo(a *arena.Arena, self *arena.TankActor, pos geometry.Point, power *apd.Decimal, primary *arena.TankActor, skillID int, nowMS int64) {
	for _, tgt := range a.ActorsInOrder() {
		if !tgt.Alive || tgt.Camp == self.Camp {
			continue
		}
		dist := geometry.Dist(pos, tgt.PositionAt(nowMS))
		if dist <= 144 {
			// ratio = 2.5 - 1.25 * D(str(dist)) / 144
			dDec := pycompat.MustDecimal(fmt.Sprintf("%v", dist))
			step := new(apd.Decimal)
			_ = a.DecCtx.Quo(step, decMulStr(a.DecCtx, dDec, "1.25"), pycompat.DecimalFromInt(144))
			ratio := decSub(a.DecCtx, pycompat.MustDecimal("2.5"), step)
			_, _ = self.Damage(a, tgt, decMul(a.DecCtx, power, ratio), arena.DamageOptions{
				School:  combatmath.SchoolPhysical,
				SkillID: skillID,
				Basic:   true,
			}, nowMS)
		}
	}
	if primary != nil {
		applyBuffIDs(a, self, primary, nowMS, 317103)
	}
}

func (t *GiongBehavior) spaceBlast(a *arena.Arena, self *arena.TankActor, proj *arena.FlightProjectile, pos geometry.Point, nowMS int64) {
	type victimMissing struct {
		actor   *arena.TankActor
		missing *apd.Decimal
	}
	var list []victimMissing
	for _, ac := range a.ActorsInOrder() {
		if ac.Alive && ac.Camp != self.Camp && geometry.Dist(pos, ac.PositionAt(nowMS)) <= 168 {
			list = append(list, victimMissing{actor: ac, missing: decSub(a.DecCtx, ac.MaxHP, ac.HP)})
		}
	}
	for _, item := range list {
		mult := "2"
		if item.actor.ID == proj.TargetID && item.actor.Generation == proj.TargetGeneration {
			mult = "3"
		}
		dealSchoolDamage(a, self, item.actor, decMulStr(a.DecCtx, proj.Power, mult), combatmath.SchoolPhysical, 317301, nowMS)
		dealSchoolDamage(a, self, item.actor, decMulStr(a.DecCtx, item.missing, "0.2"), combatmath.SchoolTrue, 317301, nowMS)
		applyBuffIDs(a, self, item.actor, nowMS, 317304)
	}
}

func giongFlightSegment(proj *arena.FlightProjectile, homingTarget *arena.TankActor, atMS int64) (start, end, dest geometry.Point) {
	if proj.SkillTemplate == 317301 {
		start = proj.Pos
		dest = homingTarget.PositionAt(atMS)
		dist := math.Max(1, geometry.Dist(start, dest))
		frac := math.Min(1.0, proj.Speed*float64(atMS-proj.Previous.AtMS)/1000.0/dist)
		end = geometry.PointAt(start, dest, frac)
		return start, end, dest
	}
	total := float64(max64(1, proj.Finish.AtMS-proj.Begin.AtMS))
	start = geometry.PointAt(proj.Start, proj.End, float64(proj.Previous.AtMS-proj.Begin.AtMS)/total)
	end = geometry.PointAt(proj.Start, proj.End, math.Min(1.0, float64(atMS-proj.Begin.AtMS)/total))
	return start, end, geometry.Point{}
}

func (t *GiongBehavior) HandleFlight(a *arena.Arena, self *arena.TankActor, proj *arena.FlightProjectile, nowMS int64) bool {
	switch proj.SkillTemplate {
	case 317100, 317102, 317201, 317301, 317401:
	default:
		return false
	}
	homing := proj.SkillTemplate == 317301
	var homingTarget *arena.TankActor
	if homing {
		tgt, ok := a.Actor(proj.TargetID)
		if !ok || !tgt.Alive || tgt.Generation != proj.TargetGeneration {
			a.UnregisterProjectile(proj.ID)
			a.QueueSceneUpdate().ExpiredBullets = append(a.QueueSceneUpdate().ExpiredBullets, proj.ID)
			return true
		}
		homingTarget = tgt
	}
	start, end, dest := giongFlightSegment(proj, homingTarget, nowMS)
	stepMS := nowMS
	waterBlocked := false
	if water := a.WaterWallRects(nowMS); len(water) > 0 {
		if wh, ok := geometry.RectContact(start, end, water, 0); ok {
			waterBlocked = true
			stepMS = max64(proj.Previous.AtMS, min64(proj.Finish.AtMS-1, proj.Previous.AtMS+int64(math.Floor(float64(nowMS-proj.Previous.AtMS)*wh))))
			start, end, dest = giongFlightSegment(proj, homingTarget, stepMS)
		}
	}
	if a.CheckAbsorbed(self, proj, start, end, proj.Previous.AtMS, stepMS) {
		a.UnregisterProjectile(proj.ID)
		a.QueueSceneUpdate().ExpiredBullets = append(a.QueueSceneUpdate().ExpiredBullets, proj.ID)
		return true
	}
	if homing && dest != proj.End {
		sp, dp := intPoint(start), intPoint(dest)
		a.EmitPacket(arena.EncodeRetarget(proj.ID, int16(sp.X), int16(sp.Y), int16(dp.X), int16(dp.Y)))
		proj.End = dest
	}
	rad := 36.0
	if proj.SkillTemplate == 317201 {
		rad = 72.0
	}
	type contact struct {
		f float64
		a *arena.TankActor
	}
	var contacts []contact
	for _, tgt := range a.ActorsInOrder() {
		if tgt.Alive && tgt.Camp != self.Camp && !hasGenKey(proj.HitsGen, tgt.ID, tgt.Generation) {
			if f, ok := arena.ActorContact(start, end, tgt, proj.Previous.AtMS, stepMS, rad); ok {
				contacts = append(contacts, contact{f: f, a: tgt})
			}
		}
	}
	sort.SliceStable(contacts, func(i, j int) bool {
		if contacts[i].f != contacts[j].f {
			return contacts[i].f < contacts[j].f
		}
		return contacts[i].a.ID < contacts[j].a.ID
	})
	var wallFrac float64
	var hasWall bool
	if !proj.ThroughWalls {
		wallFrac, hasWall = a.Map.WallContact(start, end, 0, nil, true)
	}
	for _, c := range contacts {
		if hasWall && c.f >= wallFrac {
			break
		}
		absorbed := false
		if ab, ok := c.a.Behavior.(arena.ProjectileAbsorber); ok {
			absorbed = ab.AbsorbProjectile(a, c.a, proj, start, end, proj.Previous.AtMS, stepMS)
		}
		if absorbed || self.ProjectileBlockedInArena(a, c.a, proj.Basic, stepMS) {
			a.UnregisterProjectile(proj.ID)
			a.QueueSceneUpdate().ExpiredBullets = append(a.QueueSceneUpdate().ExpiredBullets, proj.ID)
			return true
		}
		proj.HitsGen = append(proj.HitsGen, arena.ActorGenKey{ID: c.a.ID, Generation: c.a.Generation})
		if proj.SkillTemplate == 317100 {
			_, _ = self.Damage(a, c.a, proj.Raw, arena.DamageOptions{School: combatmath.SchoolPhysical, SkillID: 317100, Basic: true}, stepMS)
			a.UnregisterProjectile(proj.ID)
			a.QueueSceneUpdate().BlownBullets = append(a.QueueSceneUpdate().BlownBullets, proj.ID)
			return true
		}
		if proj.SkillTemplate == 317201 {
			dealSchoolDamage(a, self, c.a, decMulStr(a.DecCtx, proj.Power, "2.15"), combatmath.SchoolPhysical, 317201, stepMS)
			applyBuffIDs(a, self, c.a, stepMS, 317211)
		} else {
			pos := c.a.PositionAt(stepMS)
			if homing {
				t.spaceBlast(a, self, proj, pos, stepMS)
			} else {
				t.bamboo(a, self, pos, proj.Power, c.a, proj.SkillTemplate, stepMS)
			}
			a.UnregisterProjectile(proj.ID)
			a.QueueSceneUpdate().BlownBullets = append(a.QueueSceneUpdate().BlownBullets, proj.ID)
			return true
		}
	}
	if hasWall {
		a.UnregisterProjectile(proj.ID)
		a.QueueSceneUpdate().BlownBullets = append(a.QueueSceneUpdate().BlownBullets, proj.ID)
		return true
	}
	if waterBlocked || stepMS >= proj.Finish.AtMS {
		a.UnregisterProjectile(proj.ID)
		a.QueueSceneUpdate().ExpiredBullets = append(a.QueueSceneUpdate().ExpiredBullets, proj.ID)
		return true
	}
	proj.Pos = end
	proj.Previous.Set(stepMS)
	ownerID := self.ID
	a.Queue(min64(nowMS+20, proj.Finish.AtMS), func(ar *arena.Arena, dueMS int64) {
		if owner, ok := ar.Actor(ownerID); ok {
			owner.FlightStep(ar, proj, dueMS)
		} else {
			ar.UnregisterProjectile(proj.ID)
		}
	})
	return true
}

func (t *GiongBehavior) Cast(a *arena.Arena, self *arena.TankActor, req arena.CastRequest, nowMS int64) bool {
	slot := req.Slot
	skillID, ok := giongSlots[slot]
	if !ok || self.Blocked(a, "attack", nowMS) || self.SkillSealed(a, slot, nowMS) || nowMS < self.CooldownEnd(slot) {
		return false
	}
	start := ptFromInt(req.Start)
	dest := ptFromInt(req.Dest)
	if !a.Map.Inside(dest) || start == dest {
		return false
	}
	var target *arena.TankActor
	if slot == 2 {
		if cand, okT := a.Actor(req.TargetID); okT && cand.Alive && cand.Camp != self.Camp && !cand.IsUntargetable(a, nowMS) && geometry.Dist(start, cand.PositionAt(nowMS)) <= 960 {
			target = cand
		}
		if target == nil {
			return false
		}
	}
	power := self.CombatStat(a, "iAttack", nowMS)
	var baseCD int64
	switch slot {
	case 0:
		baseCD = self.FireIntervalMS(a, nowMS)
	case 1:
		baseCD = 8000
	case 2:
		baseCD = 25000
	case 10:
		baseCD = 6000
	}
	self.SetCooldown(slot, skillID, nowMS+self.SkillCooldown(a, baseCD, slot))
	switch slot {
	case 0:
		t.shotCount = (t.shotCount + 1) % 3
		tmpl := 317100
		if t.shotCount == 0 {
			tmpl = 317102
		}
		enhanced := t.enhancedCount > 0 && self.HasBuff(317402, nowMS)
		rangeMult := 1.0
		if enhanced {
			rangeMult = 1.25
		}
		self.Shoot(a, dest, arena.ShootOptions{
			SkillTemplate:   tmpl,
			School:          combatmath.SchoolPhysical,
			Basic:           true,
			Raw:             decMulStr(a.DecCtx, power, "1.5"),
			Start:           &start,
			SpeedMultiplier: 1.5,
			Power:           power,
			RangeMultiplier: rangeMult,
		}, nowMS)
		if enhanced {
			t.enhancedCount--
			if t.enhancedCount == 0 {
				removeBuffIDs(a, self, nowMS, 317402, 317403)
			}
		}
	case 1:
		self.Shoot(a, dest, arena.ShootOptions{
			SkillTemplate: 317201,
			School:        combatmath.SchoolPhysical,
			Raw:           decMulStr(a.DecCtx, power, "2.15"),
			Start:         &start,
			Power:         power,
			ThroughWalls:  true,
		}, nowMS)
	default:
		hadMotion := self.Motion != nil
		origin := self.PrepareDisplacement(a, nowMS, false, true)
		if slot == 10 {
			self.Cleanse(a, nowMS)
			applyBuffIDs(a, self, self, nowMS, 317401, 317402, 317403)
			t.enhancedCount = 3
		} else {
			applyBuffIDs(a, self, target, nowMS, 317311)
		}
		cast := &giongCast{slot: slot, dest: dest, power: power, generation: self.Generation}
		if target != nil {
			cast.targetID = target.ID
			cast.targetGeneration = target.Generation
		}
		t.ready = cast
		if hadMotion {
			self.Position = origin
		} else {
			self.Position = intPoint(start)
		}
		self.Motion = nil
		delay := int64(50)
		if slot == 2 {
			delay = 1000
		}
		ownerID := self.ID
		a.Queue(nowMS+delay, func(ar *arena.Arena, dueMS int64) {
			cur, ok := ar.Actor(ownerID)
			if !ok || t.ready != cast || !cur.Alive || cur.Generation != cast.generation {
				return
			}
			var tgt *arena.TankActor
			if cast.slot == 2 {
				tgt2, okT := ar.Actor(cast.targetID)
				if !okT || !tgt2.Alive || tgt2.Generation != cast.targetGeneration {
					t.Interrupt(ar, cur, "target_missing", dueMS)
					return
				}
				tgt = tgt2
			}
			t.ready = nil
			curStart := cur.PositionAt(dueMS)
			curDest := cast.dest
			if tgt != nil {
				curDest = tgt.PositionAt(dueMS)
			}
			spdMult := 1.0
			if cast.slot == 10 {
				spdMult = 1.5
			}
			cur.Shoot(ar, curDest, arena.ShootOptions{
				SkillTemplate:   giongSlots[cast.slot],
				School:          combatmath.SchoolPhysical,
				Basic:           cast.slot == 10,
				Raw:             cast.power,
				Start:           &curStart,
				Target:          tgt,
				SpeedMultiplier: spdMult,
				Power:           cast.power,
				ThroughWalls:    true,
			}, dueMS)
		})
		sDest := dest
		sTID := 0
		if target != nil {
			sDest = target.PositionAt(nowMS)
			sTID = target.ID
		}
		emitSkillReadyScene(a, self, skillID, start, sDest, sTID)
	}
	if a.ActiveCaster != self {
		t.emitCD(a, self, slot)
	}
	return true
}
