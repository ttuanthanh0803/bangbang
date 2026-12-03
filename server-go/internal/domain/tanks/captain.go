package tanks

import (
	"fmt"
	"math"

	"github.com/cockroachdb/apd/v3"

	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/combatmath"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/pycompat"
)

var captainSlots = map[int]int{0: 323100, 1: 323201, 2: 323301, 10: 323401}

type captainCast struct {
	power      *apd.Decimal
	generation int
}

// CaptainBehavior implements tank 10000031 (Captain).
type CaptainBehavior struct {
	arena.BaseBehavior
	eCount      int
	eNextCharge arena.Deadline
	ready       *captainCast
	borrowed    bool
}

// NewCaptainBehavior constructs a Captain tank behavior.
func NewCaptainBehavior() arena.TankBehavior {
	return &CaptainBehavior{
		eCount: 2,
	}
}

// HandlesSlot0Cast prevents TankActor.executeCast from falling back to generic physical shots on rejected slot-0 casts.
func (t *CaptainBehavior) HandlesSlot0Cast() bool { return true }

// IsReady reports whether Captain is winding up Courage (323301).
func (t *CaptainBehavior) IsReady() bool { return t.ready != nil }

// SetBorrowedMode marks whether this behavior runs as a borrowed Kakashi E executor.
func (t *CaptainBehavior) SetBorrowedMode(borrowed bool) {
	t.borrowed = borrowed
}

// ShiftDeadlines shifts active Captain deadlines on pause/resume (Arena.ShiftAll).
func (t *CaptainBehavior) ShiftDeadlines(deltaMS int64) {
	if deltaMS != 0 {
		t.eNextCharge.Shift(deltaMS)
	}
}

// ReduceENextCharge implements arena.ENextChargeReducer for Guild skill 3300.
func (t *CaptainBehavior) ReduceENextCharge(_ *arena.Arena, self *arena.TankActor, deltaMS, nowMS int64) bool {
	if t.eNextCharge.Active {
		t.eNextCharge.Set(max64(nowMS, t.eNextCharge.AtMS-deltaMS))
	}
	t.syncESlot(self)
	return true
}

func applyBuffIDsRefresh(a *arena.Arena, caster, target *arena.TankActor, nowMS int64, templates ...int) {
	if target == nil {
		return
	}
	for _, tmpl := range templates {
		target.ApplyBuff(a, arena.BuffSpec{TemplateID: tmpl, SourceID: caster.ID, Refresh: true}, nowMS)
	}
}

func (t *CaptainBehavior) syncESlot(self *arena.TankActor) {
	if self == nil || self.Cooldowns == nil {
		return
	}
	cs, ok := self.Cooldowns.Get(1)
	if !ok {
		cs = &arena.CooldownSlot{Slot: 1, SkillID: captainSlots[1]}
		self.Cooldowns.Set(1, cs)
	}
	if cs.SkillID == 0 {
		cs.SkillID = captainSlots[1]
	}
	if cs.Charges == nil {
		cs.Charges = &combatmath.Charges{Maximum: 2}
	}
	cs.Charges.Maximum = 2
	cs.Charges.Available = t.eCount
	if t.eNextCharge.Active {
		cs.NextCharge.Set(t.eNextCharge.AtMS)
	} else {
		cs.NextCharge.Clear()
	}
}

func (t *CaptainBehavior) syncCooldownSlots(self *arena.TankActor) {
	if self == nil || self.Cooldowns == nil {
		return
	}
	for slot, skillID := range captainSlots {
		cs, ok := self.Cooldowns.Get(slot)
		if !ok {
			self.Cooldowns.Set(slot, &arena.CooldownSlot{Slot: slot, SkillID: skillID})
		} else if cs.SkillID == 0 {
			cs.SkillID = skillID
		}
	}
	t.syncESlot(self)
}

// CooldownPacket returns the MsgSBattleCooldown (1572) packet for slot, including E charge state on slot 1.
func (t *CaptainBehavior) CooldownPacket(_ *arena.Arena, self *arena.TankActor, slot int, _ int64) *arena.Packet {
	skillID, ok := captainSlots[slot]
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
	pkt := arena.EncodeCooldown(uint32(skillID), uint8(slot), cnt, uint64(max64(0, self.CooldownEnd(slot))), next, uint32(self.ID))
	return &pkt
}

func (t *CaptainBehavior) emitCD(a *arena.Arena, self *arena.TankActor, slot int) {
	cnt := -1
	var next int64
	if slot == 1 {
		cnt = t.eCount
		if t.eNextCharge.Active {
			next = t.eNextCharge.AtMS
		}
	}
	emitCooldownSlot(a, self, captainSlots[slot], slot, int8(cnt), self.CooldownEnd(slot), next, false)
}

func (t *CaptainBehavior) OnSpawn(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	if t.borrowed {
		return
	}
	t.syncCooldownSlots(self)
	applyBuffIDs(a, self, self, nowMS, 323101)
	t.stepCommandAura(a, self.ID, self.Generation, nowMS)
}

func (t *CaptainBehavior) stepCommandAura(a *arena.Arena, ownerID, gen int, atMS int64) {
	a.Queue(atMS, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(ownerID)
		if !ok || !cur.Alive || cur.Generation != gen {
			return
		}
		t.stepCommandAura(ar, ownerID, gen, dueMS+1000)
		pos := cur.PositionAt(dueMS)
		for _, ally := range t.allies(ar, cur, pos, 480, dueMS) {
			applyBuffIDsRefresh(ar, cur, ally, dueMS, 323102, 323103, 323104)
		}
	})
}

func (t *CaptainBehavior) allies(a *arena.Arena, self *arena.TankActor, center geometry.Point, radius float64, nowMS int64) []*arena.TankActor {
	var out []*arena.TankActor
	for _, ac := range a.ActorsInOrder() {
		if !ac.Alive || ac.Camp != self.Camp || ac.IsMapObject {
			continue
		}
		if ac.Stats != nil && (ac.Stats["totem"] == "1" || ac.Stats["cow_object"] == "1") {
			continue
		}
		if geometry.Dist(center, ac.PositionAt(nowMS)) <= radius {
			out = append(out, ac)
		}
	}
	return out
}

func (t *CaptainBehavior) Blocked(a *arena.Arena, self *arena.TankActor, action string, nowMS int64) bool {
	return t.BaseBehavior.Blocked(a, self, action, nowMS) || t.ready != nil
}

func (t *CaptainBehavior) Interrupt(a *arena.Arena, self *arena.TankActor, _ string, nowMS int64) {
	if t.ready == nil {
		return
	}
	t.ready = nil
	self.SetCooldown(2, 323301, nowMS+self.SkillCooldown(a, 10000, 2))
	a.EmitPacket(arena.EncodeInterrupt(uint32(self.ID), 323301))
	t.emitCD(a, self, 2)
}

func (t *CaptainBehavior) RemoveBuff(a *arena.Arena, self *arena.TankActor, inst *arena.BuffInstance, nowMS int64) {
	if inst != nil && inst.TemplateID == 323301 {
		self.RemoveBuffByTemplate(a, 323302, nowMS)
		self.RemoveBuffByTemplate(a, 323303, nowMS)
	}
}

func (t *CaptainBehavior) Update(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	if t.eNextCharge.Active && nowMS >= t.eNextCharge.AtMS {
		for t.eCount < 2 && nowMS >= t.eNextCharge.AtMS {
			t.eCount++
			t.eNextCharge.Set(t.eNextCharge.AtMS + self.SkillCooldown(a, 8000, -1))
		}
		if t.eCount == 2 {
			t.eNextCharge.Clear()
		}
		if !t.borrowed {
			t.syncESlot(self)
			t.emitCD(a, self, 1)
		}
	}
}

func hasCaptainHitGen(proj *arena.FlightProjectile, tgt *arena.TankActor) bool {
	key := arena.ActorGenKey{ID: tgt.ID, Generation: tgt.Generation}
	for _, k := range proj.HitsGen {
		if k == key {
			return true
		}
	}
	return false
}

func recordCaptainHitGen(proj *arena.FlightProjectile, tgt *arena.TankActor) {
	key := arena.ActorGenKey{ID: tgt.ID, Generation: tgt.Generation}
	for _, k := range proj.HitsGen {
		if k == key {
			return
		}
	}
	proj.HitsGen = append(proj.HitsGen, key)
}

func captainFlightSegment(self *arena.TankActor, proj *arena.FlightProjectile, returning bool, atMS int64) (start, end, dest geometry.Point, reached bool) {
	if returning {
		start = proj.Pos
		dest = self.PositionAt(atMS)
		dist := math.Max(1, geometry.Dist(start, dest))
		frac := math.Min(1.0, proj.Speed*float64(atMS-proj.Previous.AtMS)/1000.0/dist)
		end = geometry.PointAt(start, dest, frac)
		reached = geometry.Dist(end, dest) < 1
		return start, end, dest, reached
	}
	total := float64(max64(1, proj.Finish.AtMS-proj.Begin.AtMS))
	start = geometry.PointAt(proj.Start, proj.End, float64(proj.Previous.AtMS-proj.Begin.AtMS)/total)
	end = geometry.PointAt(proj.Start, proj.End, math.Min(1.0, float64(atMS-proj.Begin.AtMS)/total))
	reached = atMS >= proj.Finish.AtMS
	return start, end, geometry.Point{}, reached
}

func (t *CaptainBehavior) HandleFlight(a *arena.Arena, self *arena.TankActor, proj *arena.FlightProjectile, nowMS int64) bool {
	if proj.SkillTemplate != 323201 && proj.SkillTemplate != 323211 {
		return false
	}
	returning := proj.SkillTemplate == 323211
	if returning && (!self.Alive || self.Generation != proj.SourceGeneration) {
		a.UnregisterProjectile(proj.ID)
		a.QueueSceneUpdate().ExpiredBullets = append(a.QueueSceneUpdate().ExpiredBullets, proj.ID)
		return true
	}
	start, end, dest, reached := captainFlightSegment(self, proj, returning, nowMS)
	stepMS := nowMS
	waterBlocked := false
	if water := a.WaterWallRects(nowMS); len(water) > 0 {
		if wh, ok := geometry.RectContact(start, end, water, 0); ok {
			waterBlocked = true
			stepMS = max64(proj.Previous.AtMS, min64(proj.Finish.AtMS-1, proj.Previous.AtMS+int64(math.Floor(float64(nowMS-proj.Previous.AtMS)*wh))))
			start, end, dest, reached = captainFlightSegment(self, proj, returning, stepMS)
		}
	}
	if returning && dest != proj.End {
		sp, dp := intPoint(start), intPoint(dest)
		a.EmitPacket(arena.EncodeRetarget(proj.ID, int16(sp.X), int16(sp.Y), int16(dp.X), int16(dp.Y)))
		proj.End = dest
	}
	if a.CheckAbsorbed(self, proj, start, end, proj.Previous.AtMS, stepMS) {
		a.UnregisterProjectile(proj.ID)
		a.QueueSceneUpdate().ExpiredBullets = append(a.QueueSceneUpdate().ExpiredBullets, proj.ID)
		return true
	}
	for _, tgt := range a.ActorsInOrder() {
		if !tgt.Alive || tgt.Camp == self.Camp || hasCaptainHitGen(proj, tgt) {
			continue
		}
		if _, ok := arena.ActorContact(start, end, tgt, proj.Previous.AtMS, stepMS, 72.0); !ok {
			continue
		}
		if self.ProjectileBlockedInArena(a, tgt, proj.Basic, stepMS) {
			a.UnregisterProjectile(proj.ID)
			a.QueueSceneUpdate().ExpiredBullets = append(a.QueueSceneUpdate().ExpiredBullets, proj.ID)
			return true
		}
		recordCaptainHitGen(proj, tgt)
		dealSchoolDamage(a, self, tgt, proj.Raw, combatmath.SchoolPhysical, proj.SkillTemplate, stepMS)
		buffID := 323202
		if returning {
			buffID = 323212
		}
		applyBuffIDs(a, self, tgt, stepMS, buffID)
		if returning && t.eNextCharge.Active {
			t.eNextCharge.Set(max64(stepMS, t.eNextCharge.AtMS-1200))
			if !t.borrowed {
				t.syncESlot(self)
				t.Update(a, self, stepMS)
				t.emitCD(a, self, 1)
			}
		}
	}
	proj.Pos = end
	if reached {
		a.UnregisterProjectile(proj.ID)
		a.QueueSceneUpdate().ExpiredBullets = append(a.QueueSceneUpdate().ExpiredBullets, proj.ID)
		if !returning && self.Alive && self.Generation == proj.SourceGeneration {
			pos := ptFromInt(intPoint(end))
			ab, _ := self.AttrBonus(a, []int{37}, stepMS).Float64()
			speed := float64(pycompat.Round(800.0 * (1.0 + ab)))
			rDest := self.PositionAt(stepMS)
			dur := int64(math.Ceil(geometry.Dist(pos, rDest) * 1000.0 / math.Max(1.0, speed)))
			if dur < 1 {
				dur = 1
			}
			retID := a.NewObjectID(2)
			ret := &arena.FlightProjectile{
				ID:               retID,
				Kind:             "bullet",
				OwnerID:          self.ID,
				SkillTemplate:    323211,
				Start:            pos,
				End:              rDest,
				Pos:              pos,
				Speed:            speed,
				Raw:              decMulStr(a.DecCtx, proj.Power, "1.59"),
				AttackerAP:       proj.AttackerAP,
				Power:            proj.Power,
				School:           combatmath.SchoolPhysical,
				SourceGeneration: self.Generation,
				TargetID:         self.ID,
				TargetGeneration: self.Generation,
				ThroughWalls:     proj.ThroughWalls,
			}
			ret.Begin.Set(stepMS)
			ret.Previous.Set(stepMS)
			ret.Finish.Set(stepMS + dur)
			a.RegisterProjectile(ret)
			emitFireScene(a, retID, self, pos, rDest, int16(speed), 323211)
			ownerID := self.ID
			a.Queue(stepMS+min64(20, dur), func(ar *arena.Arena, dueMS int64) {
				if owner, ok := ar.Actor(ownerID); ok {
					owner.FlightStep(ar, ret, dueMS)
				} else {
					ar.UnregisterProjectile(ret.ID)
				}
			})
		}
		return true
	}
	if waterBlocked {
		a.UnregisterProjectile(proj.ID)
		a.QueueSceneUpdate().ExpiredBullets = append(a.QueueSceneUpdate().ExpiredBullets, proj.ID)
		return true
	}
	proj.Previous.Set(stepMS)
	if returning {
		rem := int64(math.Ceil(geometry.Dist(end, self.PositionAt(stepMS)) * 1000.0 / math.Max(1.0, proj.Speed)))
		if rem < 1 {
			rem = 1
		}
		proj.Finish.Set(stepMS + rem)
	}
	ownerID := self.ID
	a.Queue(min64(stepMS+20, proj.Finish.AtMS), func(ar *arena.Arena, dueMS int64) {
		if owner, ok := ar.Actor(ownerID); ok {
			owner.FlightStep(ar, proj, dueMS)
		} else {
			ar.UnregisterProjectile(proj.ID)
		}
	})
	return true
}

func (t *CaptainBehavior) Cast(a *arena.Arena, self *arena.TankActor, req arena.CastRequest, nowMS int64) bool {
	slot := req.Slot
	skillID, ok := captainSlots[slot]
	if !ok || self.Blocked(a, "attack", nowMS) || self.SkillSealed(a, slot, nowMS) || nowMS < self.CooldownEnd(slot) {
		return false
	}
	start := ptFromInt(req.Start)
	dest := ptFromInt(req.Dest)
	if ((slot == 0 || slot == 1) && (start == dest || !a.Map.Inside(dest))) || (slot == 1 && t.eCount == 0) {
		return false
	}
	var target *arena.TankActor
	if slot == 10 {
		if tgt, ok2 := a.Actor(req.TargetID); ok2 && tgt.Alive && tgt.Camp == self.Camp && geometry.Dist(start, tgt.PositionAt(nowMS)) <= 600 {
			target = tgt
		}
		if target == nil {
			return false
		}
	}
	power := self.CombatStat(a, "iAttack", nowMS)
	baseCD := map[int]int64{0: self.FireIntervalMS(a, nowMS), 1: 4000, 2: 30000, 10: 6000}[slot]
	self.SetCooldown(slot, skillID, nowMS+self.SkillCooldown(a, baseCD, slot))
	if slot != 0 && !t.borrowed {
		for _, ally := range t.allies(a, self, self.PositionAt(nowMS), 480, nowMS) {
			applyBuffIDsRefresh(a, self, ally, nowMS, 323121, 323122)
		}
	}
	switch slot {
	case 0, 1:
		raw := power
		if slot == 1 {
			t.eCount--
			if !t.eNextCharge.Active {
				t.eNextCharge.Set(nowMS + self.SkillCooldown(a, 8000, -1))
			}
			if !t.borrowed {
				t.syncESlot(self)
			}
			raw = decMulStr(a.DecCtx, power, "0.76")
		}
		self.Shoot(a, dest, arena.ShootOptions{
			SkillTemplate: skillID,
			School:        combatmath.SchoolPhysical,
			Basic:         slot == 0,
			Raw:           raw,
			Start:         &start,
			Power:         power,
		}, nowMS)
	case 10:
		emitSkillScene(a, self, 323401, start, target.PositionAt(nowMS), target.ID)
		applyBuffDur(a, self, self, 323401, 1250, nowMS)
		applyBuffDur(a, self, self, 323402, 1250, nowMS)
		if target.ID != self.ID {
			applyBuffDur(a, self, target, 323401, 1250, nowMS)
			applyBuffDur(a, self, target, 323402, 1250, nowMS)
		}
	case 2:
		cast := &captainCast{power: power, generation: self.Generation}
		t.ready = cast
		ownerID := self.ID
		a.Queue(nowMS+500, func(ar *arena.Arena, dueMS int64) {
			cur, ok := ar.Actor(ownerID)
			if !ok || t.ready != cast || !cur.Alive || cur.Generation != cast.generation {
				return
			}
			t.ready = nil
			cStart := cur.PositionAt(dueMS)
			emitSkillScene(ar, cur, 323301, cStart, cStart, cur.ID)
			for _, ally := range t.allies(ar, cur, cStart, 360, dueMS) {
				prevVer := ally.BuffVersion(323301)
				ally.AddBuffShield(ar, 323301, decMulStr(ar.DecCtx, cast.power, "7.2"), cur, 0, false, dueMS)
				ver := ally.BuffVersion(323301)
				if ver == prevVer {
					continue
				}
				applyBuffIDs(ar, cur, ally, dueMS, 323302, 323303)
				decay := decMulStr(ar.DecCtx, cast.power, "0.72")
				allyID := ally.ID
				allyGen := ally.Generation
				for offset := int64(500); offset <= 5000; offset += 500 {
					ar.Queue(dueMS+offset, func(a2 *arena.Arena, tMS int64) {
						tgt, ok2 := a2.Actor(allyID)
						if !ok2 || !tgt.Alive || tgt.Generation != allyGen || tgt.BuffVersion(323301) != ver {
							return
						}
						t.decayShield(a2, tgt, fmt.Sprintf("%d", 323301), decay, tMS)
					})
				}
			}
		})
		emitSkillReadyScene(a, self, 323301, start, start, self.ID)
	}
	if !t.borrowed && a.ActiveCaster != self {
		t.emitCD(a, self, slot)
	}
	return true
}

func (t *CaptainBehavior) decayShield(a *arena.Arena, target *arena.TankActor, shieldID string, amount *apd.Decimal, nowMS int64) {
	for i := range target.Shields {
		if target.Shields[i].ShieldID != shieldID {
			continue
		}
		rem := decSub(a.DecCtx, target.Shields[i].Remaining, amount)
		var q apd.Decimal
		if err := a.DecCtx.QuantizeMilli(&q, rem); err == nil {
			rem = &q
		}
		if rem.Sign() <= 0 {
			target.RemoveBuffByTemplate(a, 323301, nowMS)
			target.RemoveBuffByTemplate(a, 323302, nowMS)
			target.RemoveBuffByTemplate(a, 323303, nowMS)
			return
		}
		target.Shields[i].Remaining = rem
		total := pycompat.DecimalFromInt(0)
		for _, s := range target.Shields {
			if s.ExpiresMS > nowMS {
				total = decAdd(a.DecCtx, total, s.Remaining)
			}
		}
		ceilVal, _ := a.DecCtx.CeilInt64(total)
		a.QueueSceneUpdate().Shields = append(a.QueueSceneUpdate().Shields, arena.ValueEvent{
			Owner: uint32(target.ID),
			Value: int32(ceilVal),
		})
		target.SyncSpeed(a, nowMS)
		return
	}
}
