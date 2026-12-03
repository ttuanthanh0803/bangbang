package tanks

import (
	"math"
	"sort"

	"github.com/cockroachdb/apd/v3"

	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/combatmath"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/gamedata"
	"github.com/bangbang/server-go/internal/pycompat"
)

var (
	diaoChanSlots = map[int]int{0: 348100, 1: 348201, 2: 348301, 10: 348401}
	diaoChanMarks = []int{348111, 348112, 348113, 348114}
)

type diaoChanCast struct {
	slot       int
	dest       geometry.Point
	power      *apd.Decimal
	generation int
}

type diaoChanCharm struct {
	targetID  int
	targetGen int
	version   int
	end       arena.Deadline
}

// DiaoChanBehavior ports server/domain/actions/diaochan_actions.py (10000074).
type DiaoChanBehavior struct {
	arena.BaseBehavior
	ready           *diaoChanCast
	dash            *diaoChanCast
	spaceCount      int
	spaceNextCharge arena.Deadline
	borrowed        bool
}

func newDiaoChanBehavior(_ *gamedata.Catalog) *DiaoChanBehavior {
	return &DiaoChanBehavior{spaceCount: 3}
}

// SetBorrowedMode suppresses DiaoChan's independent mark and skill lifesteal passives when piloted by Kakashi.
func (d *DiaoChanBehavior) SetBorrowedMode(borrowed bool) {
	d.borrowed = borrowed
}

func diaoChanMoveScene(a *arena.Arena, self *arena.TankActor, dest geometry.IntPoint, speed int16, kind uint8) {
	a.QueueSceneUpdate().Moves = append(a.QueueSceneUpdate().Moves, arena.MoveEvent{
		Owner:     uint32(self.ID),
		X:         int16(dest.X),
		Y:         int16(dest.Y),
		Speed:     speed,
		Direction: 8,
		Kind:      kind,
	})
}

// HandlesSlot0Cast prevents TankActor.executeCast from falling back to generic physical shots on rejected slot-0 casts.
func (d *DiaoChanBehavior) HandlesSlot0Cast() bool { return true }

// IsReady reports whether DiaoChan is in 100ms cast ready or E dash.
func (d *DiaoChanBehavior) IsReady() bool { return d.ready != nil || d.dash != nil }

func (d *DiaoChanBehavior) syncSpaceSlot(self *arena.TankActor) {
	if self == nil || self.Cooldowns == nil {
		return
	}
	cs, ok := self.Cooldowns.Get(2)
	if !ok {
		cs = &arena.CooldownSlot{Slot: 2, SkillID: diaoChanSlots[2]}
		self.Cooldowns.Set(2, cs)
	}
	if cs.SkillID == 0 {
		cs.SkillID = diaoChanSlots[2]
	}
	if cs.Charges == nil {
		cs.Charges = &combatmath.Charges{Maximum: 3}
	}
	cs.Charges.Maximum = 3
	cs.Charges.Available = d.spaceCount
	if d.spaceNextCharge.Active {
		cs.NextCharge.Set(d.spaceNextCharge.AtMS)
	} else {
		cs.NextCharge.Clear()
	}
}

func (d *DiaoChanBehavior) syncCooldownSlots(self *arena.TankActor) {
	if self == nil || self.Cooldowns == nil {
		return
	}
	for _, slot := range []int{0, 1, 2, 10} {
		skillID := diaoChanSlots[slot]
		cs, ok := self.Cooldowns.Get(slot)
		if !ok {
			self.Cooldowns.Set(slot, &arena.CooldownSlot{Slot: slot, SkillID: skillID})
		} else if cs.SkillID == 0 {
			cs.SkillID = skillID
		}
	}
	d.syncSpaceSlot(self)
}

func (d *DiaoChanBehavior) emitCD(a *arena.Arena, self *arena.TankActor, slot int) {
	cnt := int8(-1)
	var nextCharge int64
	if slot == 2 {
		cnt = int8(d.spaceCount)
		if d.spaceNextCharge.Active {
			nextCharge = d.spaceNextCharge.AtMS
		}
	}
	emitCooldownSlot(a, self, diaoChanSlots[slot], slot, cnt, self.CooldownEnd(slot), nextCharge, false)
}

func (d *DiaoChanBehavior) CooldownPacket(_ *arena.Arena, self *arena.TankActor, slot int, _ int64) *arena.Packet {
	sid, ok := diaoChanSlots[slot]
	if !ok {
		return nil
	}
	cnt := int8(-1)
	var nextCharge int64
	if slot == 2 {
		cnt = int8(d.spaceCount)
		if d.spaceNextCharge.Active {
			nextCharge = d.spaceNextCharge.AtMS
		}
	}
	pkt := arena.EncodeCooldown(uint32(sid), uint8(slot), cnt, uint64(self.CooldownEnd(slot)), uint64(nextCharge), uint32(self.ID))
	return &pkt
}

func (d *DiaoChanBehavior) OnSpawn(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	a.RegisterDeadline(&d.spaceNextCharge)
	d.syncCooldownSlots(self)
	applyBuffIDs(a, self, self, nowMS, 348101, 348102)
}

func (d *DiaoChanBehavior) Speed(_ *arena.Arena, _ *arena.TankActor, base float64, _ int64) float64 {
	if d.ready != nil || d.dash != nil {
		return 0
	}
	return base
}

func (d *DiaoChanBehavior) Blocked(_ *arena.Arena, _ *arena.TankActor, _ string, _ int64) bool {
	return d.ready != nil || d.dash != nil
}

func (d *DiaoChanBehavior) Interrupt(a *arena.Arena, self *arena.TankActor, _ string, nowMS int64) {
	if d.ready != nil {
		a.EmitPacket(arena.EncodeInterrupt(uint32(self.ID), uint32(diaoChanSlots[d.ready.slot])))
	}
	d.ready = nil
	d.dash = nil
	if self.Motion != nil {
		pos := intPoint(self.PositionAt(nowMS))
		self.Position = pos
		self.Motion = nil
		self.ForcedUntil.Set(nowMS)
		diaoChanMoveScene(a, self, pos, 0, 5)
	}
	self.SyncSpeed(a, nowMS)
}

func (d *DiaoChanBehavior) Update(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	if d.ready != nil && self.SkillSealed(a, d.ready.slot, nowMS) {
		d.Interrupt(a, self, "sealed", nowMS)
	}
	for d.spaceNextCharge.Active && d.spaceNextCharge.AtMS <= nowMS {
		d.spaceCount = min(3, d.spaceCount+1)
		if d.spaceCount < 3 {
			d.spaceNextCharge.Set(d.spaceNextCharge.AtMS + self.SkillCooldown(a, 8000, -1))
		} else {
			d.spaceNextCharge.Clear()
		}
		d.syncSpaceSlot(self)
		d.emitCD(a, self, 2)
	}
}

func (d *DiaoChanBehavior) applyMark(a *arena.Arena, self, target *arena.TankActor, power *apd.Decimal, gen int, nowMS int64) {
	if d.borrowed || !target.Alive || (target.Behavior != nil && target.Behavior.RejectBuff(a, target, arena.BuffSpec{EffectType: 49}, nowMS)) {
		return
	}
	count := 0
	for i, tmpl := range diaoChanMarks {
		if target.HasBuff(tmpl, nowMS) {
			count = i + 1
		}
	}
	for _, tmpl := range diaoChanMarks {
		if target.HasBuff(tmpl, nowMS) {
			target.RemoveBuffByTemplate(a, tmpl, nowMS)
		}
	}
	if count < 4 {
		applyBuffIDs(a, self, target, nowMS, diaoChanMarks[count])
		return
	}
	pos := target.PositionAt(nowMS)
	applyBuffIDs(a, self, target, nowMS, 348122)
	for _, v := range a.ActorsInOrder() {
		if !v.Alive || v.Camp == self.Camp || geometry.Dist(pos, v.PositionAt(nowMS)) > 192 {
			continue
		}
		var steal *apd.Decimal
		if self.Alive && gen == self.Generation {
			steal = pycompat.MustDecimal("0.25")
		}
		_, _ = self.Damage(a, v, power, arena.DamageOptions{
			School:    combatmath.SchoolTrue,
			Lifesteal: steal,
		}, nowMS)
		applyBuffIDs(a, self, v, nowMS, 348123)
	}
}

func (d *DiaoChanBehavior) impact(a *arena.Arena, self, target *arena.TankActor, proj *arena.FlightProjectile, nowMS int64) {
	var steal *apd.Decimal
	if !d.borrowed && self.Alive && proj.SourceGeneration == self.Generation {
		steal = pycompat.MustDecimal("0.25")
	}
	_, _ = self.Damage(a, target, proj.Raw, arena.DamageOptions{
		School:    combatmath.SchoolEnergy,
		Lifesteal: steal,
	}, nowMS)
	d.applyMark(a, self, target, proj.Power, proj.SourceGeneration, nowMS)
	if proj.SkillTemplate == 348211 || proj.SkillTemplate == 348301 || proj.SkillTemplate == 348311 {
		applyBuffIDs(a, self, target, nowMS, 348313)
	}
	if (proj.SkillTemplate == 348301 || proj.SkillTemplate == 348311) && self.Alive && proj.SourceGeneration == self.Generation {
		for _, sl := range []int{1, 10} {
			rem := max64(0, self.CooldownEnd(sl)-nowMS)
			self.SetCooldown(sl, diaoChanSlots[sl], nowMS+pycompat.Round(float64(rem)*0.7))
			d.emitCD(a, self, sl)
		}
	}
	if proj.SkillTemplate == 348401 && target.Alive {
		if a.Finished() {
			return
		}
		applyBuffIDs(a, self, target, nowMS, 348402, 348403, 348404)
		if target.HasBuff(348402, nowMS) && target.BuffSource(348402) == self.ID {
			ch := &diaoChanCharm{
				targetID:  target.ID,
				targetGen: target.Generation,
				version:   target.BuffVersion(348402),
			}
			ch.end.Set(nowMS + 1000)
			a.RegisterDeadline(&ch.end)
			target.PrepareDisplacement(a, nowMS, true, false)
			d.stepCharm(a, self.ID, ch, nowMS)
		}
	}
}

func (d *DiaoChanBehavior) stepCharm(a *arena.Arena, ownerID int, ch *diaoChanCharm, nowMS int64) {
	cur, ok1 := a.Actor(ownerID)
	tgt, ok2 := a.Actor(ch.targetID)
	if !ok1 || !ok2 || !tgt.Alive || tgt.Generation != ch.targetGen || !tgt.HasBuff(348402, nowMS) || tgt.BuffVersion(348402) != ch.version {
		return
	}
	start := tgt.PositionAt(nowMS)
	center := cur.PositionAt(nowMS)
	dist := geometry.Dist(start, center)
	spd := math.Max(1, float64(pycompat.Round(float64(rowInt(tgt.Stats, "iSpeed", 180))*0.5)))
	step := min64(100, ch.end.AtMS-nowMS)
	if dist > 72 {
		origin := ptFromInt(tgt.PrepareDisplacement(a, nowMS, false, false))
		rem := geometry.Dist(origin, center)
		moveDist := math.Min(spd*float64(step)/1000.0, math.Max(0, rem-72))
		dest := geometry.PointAt(origin, center, moveDist/math.Max(1, rem))
		dur := tgt.SetMotion(a, origin, dest, spd, 8, 1, nowMS)
		tgt.ForcedUntil.Set(nowMS + dur)
		if tgt.Motion != nil {
			diaoChanMoveScene(a, tgt, intPoint(tgt.Motion.Dest), int16(spd), 1)
		}
	}
	if nowMS+step < ch.end.AtMS {
		a.Queue(nowMS+step, func(ar *arena.Arena, dueMS int64) {
			d.stepCharm(ar, ownerID, ch, dueMS)
		})
	}
}

func (d *DiaoChanBehavior) HandleFlight(a *arena.Arena, self *arena.TankActor, proj *arena.FlightProjectile, nowMS int64) bool {
	if proj.SkillTemplate == 348100 {
		return false
	}
	returning := proj.SkillTemplate == 348311
	fan := proj.SkillTemplate == 348301 || proj.SkillTemplate == 348311
	if fan && (!self.Alive || self.Generation != proj.SourceGeneration) {
		a.UnregisterProjectile(proj.ID)
		a.QueueSceneUpdate().ExpiredBullets = append(a.QueueSceneUpdate().ExpiredBullets, proj.ID)
		return true
	}
	prevMS := proj.Previous.AtMS
	var homing *arena.TankActor
	if returning {
		homing = self
	} else if proj.TargetID != 0 {
		homing, _ = a.Actor(proj.TargetID)
	}
	var start, end geometry.Point
	var reached bool
	if homing != nil {
		if !homing.Alive || homing.Generation != proj.TargetGeneration || (!returning && homing.IsUntargetable(a, nowMS)) {
			a.UnregisterProjectile(proj.ID)
			a.QueueSceneUpdate().ExpiredBullets = append(a.QueueSceneUpdate().ExpiredBullets, proj.ID)
			return true
		}
		start = proj.Pos
		dest := homing.PositionAt(nowMS)
		dist := math.Max(1, geometry.Dist(start, dest))
		frac := math.Min(1.0, proj.Speed*float64(nowMS-prevMS)/1000.0/dist)
		end = geometry.PointAt(start, dest, frac)
		if dest != proj.End {
			sp, dp := intPoint(start), intPoint(dest)
			a.EmitPacket(arena.EncodeRetarget(proj.ID, int16(sp.X), int16(sp.Y), int16(dp.X), int16(dp.Y)))
			proj.End = dest
		}
		reached = geometry.Dist(end, dest) < 1
	} else {
		denom := float64(max64(1, proj.Finish.AtMS-proj.Begin.AtMS))
		start = geometry.PointAt(proj.Start, proj.End, float64(prevMS-proj.Begin.AtMS)/denom)
		end = geometry.PointAt(proj.Start, proj.End, math.Min(1.0, float64(nowMS-proj.Begin.AtMS)/denom))
		reached = nowMS >= proj.Finish.AtMS
	}
	if a.CheckAbsorbed(self, proj, start, end, prevMS, nowMS) {
		a.UnregisterProjectile(proj.ID)
		a.QueueSceneUpdate().ExpiredBullets = append(a.QueueSceneUpdate().ExpiredBullets, proj.ID)
		return true
	}
	rad := 36.0
	if fan {
		rad = 84.0
	} else if proj.SkillTemplate == 348401 {
		rad = 72.0
	}
	var candidates []*arena.TankActor
	if homing != nil && !returning {
		candidates = []*arena.TankActor{homing}
	} else {
		candidates = a.ActorsInOrder()
	}
	type hitPair struct {
		frac   float64
		target *arena.TankActor
	}
	var contacts []hitPair
	for _, tgt := range candidates {
		if tgt.Alive && tgt.Camp != self.Camp && !tgt.IsUntargetable(a, nowMS) && !hasGenKey(proj.HitsGen, tgt.ID, tgt.Generation) {
			if f, ok := arena.ActorContact(start, end, tgt, prevMS, nowMS, rad); ok {
				contacts = append(contacts, hitPair{frac: f, target: tgt})
			}
		}
	}
	sort.SliceStable(contacts, func(i, j int) bool {
		if contacts[i].frac != contacts[j].frac {
			return contacts[i].frac < contacts[j].frac
		}
		return contacts[i].target.ID < contacts[j].target.ID
	})
	for _, c := range contacts {
		if self.ProjectileBlockedInArena(a, c.target, proj.Basic, nowMS) {
			a.UnregisterProjectile(proj.ID)
			a.QueueSceneUpdate().ExpiredBullets = append(a.QueueSceneUpdate().ExpiredBullets, proj.ID)
			return true
		}
		proj.HitsGen = append(proj.HitsGen, arena.ActorGenKey{ID: c.target.ID, Generation: c.target.Generation})
		d.impact(a, self, c.target, proj, nowMS)
		if !fan {
			a.UnregisterProjectile(proj.ID)
			a.QueueSceneUpdate().BlownBullets = append(a.QueueSceneUpdate().BlownBullets, proj.ID)
			return true
		}
	}
	proj.Pos = end
	if reached || nowMS >= proj.Begin.AtMS+5000 {
		a.UnregisterProjectile(proj.ID)
		a.QueueSceneUpdate().ExpiredBullets = append(a.QueueSceneUpdate().ExpiredBullets, proj.ID)
		if fan && !returning {
			pos := roundPoint(end)
			dest := self.PositionAt(nowMS)
			b37 := self.AttrBonus(a, []int{37}, nowMS)
			mult := 1.0
			if b37 != nil {
				f, _ := b37.Float64()
				mult += f
			}
			spd := math.Max(1, float64(pycompat.Round(240*mult)))
			dur := max64(1, int64(math.Ceil(geometry.Dist(pos, dest)*1000.0/spd)))
			retID := a.NewObjectID(2)
			ret := &arena.FlightProjectile{
				ID:               retID,
				Kind:             "bullet",
				OwnerID:          self.ID,
				SkillTemplate:    348311,
				School:           combatmath.SchoolEnergy,
				Basic:            proj.Basic,
				Raw:              decMulStr(a.DecCtx, proj.Power, "1.8"),
				AttackerAP:       proj.AttackerAP,
				Power:            proj.Power,
				Lifesteal:        proj.Lifesteal,
				Reflected:        proj.Reflected,
				Proc:             proj.Proc,
				InverseArmor:     proj.InverseArmor,
				CriticalDisplay:  proj.CriticalDisplay,
				Start:            pos,
				End:              dest,
				Pos:              pos,
				Speed:            spd,
				SourceGeneration: proj.SourceGeneration,
				TargetID:         self.ID,
				TargetGeneration: self.Generation,
				ThroughWalls:     true,
			}
			ret.Begin.Set(nowMS)
			ret.Previous.Set(nowMS)
			ret.Finish.Set(nowMS + dur)
			a.RegisterProjectile(ret)
			emitFireScene(a, retID, self, pos, dest, int16(spd), 348311)
			ownerID := self.ID
			a.Queue(nowMS+min64(20, dur), func(ar *arena.Arena, dueMS int64) {
				if owner, ok := ar.Actor(ownerID); ok {
					owner.FlightStep(ar, ret, dueMS)
				} else {
					ar.UnregisterProjectile(ret.ID)
				}
			})
		}
		return true
	}
	proj.Previous.Set(nowMS)
	if homing != nil {
		eta := max64(1, int64(math.Ceil(geometry.Dist(end, homing.PositionAt(nowMS))*1000.0/proj.Speed)))
		proj.Finish.Set(min64(proj.Begin.AtMS+5000, nowMS+eta))
	}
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

func (d *DiaoChanBehavior) Cast(a *arena.Arena, self *arena.TankActor, req arena.CastRequest, nowMS int64) bool {
	slot := req.Slot
	skillID, ok := diaoChanSlots[slot]
	if !ok || self.Blocked(a, "attack", nowMS) || self.SkillSealed(a, slot, nowMS) || self.CooldownEnd(slot) > nowMS {
		return false
	}
	start := ptFromInt(req.Start)
	dest := ptFromInt(req.Dest)
	if !a.Map.Inside(dest) || start == dest || (slot == 2 && d.spaceCount == 0) {
		return false
	}
	power := self.CombatStat(a, "iEgAtk", nowMS)
	baseCD := map[int]int64{0: self.FireIntervalMS(a, nowMS), 1: 6000, 2: 3000, 10: 8000}[slot]
	self.SetCooldown(slot, skillID, nowMS+self.SkillCooldown(a, baseCD, slot))
	if slot == 0 {
		self.Shoot(a, dest, arena.ShootOptions{
			SkillTemplate: 348100,
			School:        combatmath.SchoolEnergy,
			Basic:         true,
			Raw:           power,
			Start:         &start,
			Power:         power,
		}, nowMS)
		if a.ActiveCaster != self {
			d.emitCD(a, self, 0)
		}
		return true
	}
	if slot == 1 {
		dest = ptFromInt(self.MoveDestination(a, start, geometry.PointAt(start, dest, 360.0/geometry.Dist(start, dest)), nowMS))
	}
	cast := &diaoChanCast{slot: slot, dest: dest, power: power, generation: self.Generation}
	d.ready = cast
	origin := self.PrepareDisplacement(a, nowMS, false, false)
	self.Position = origin
	self.Motion = nil
	ownerID := self.ID
	a.Queue(nowMS+100, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(ownerID)
		if !ok || d.ready != cast {
			return
		}
		if !cur.Alive || cur.SkillSealed(ar, cast.slot, dueMS) {
			d.Interrupt(ar, cur, "sealed", dueMS)
			return
		}
		d.ready = nil
		curStart := cur.PositionAt(dueMS)
		emitSkillScene(ar, cur, diaoChanSlots[cast.slot], curStart, cast.dest, 0)
		switch cast.slot {
		case 1:
			dur := cur.SetMotion(ar, curStart, cast.dest, 960, 8, 3, dueMS)
			cur.ForcedUntil.Set(dueMS + dur)
			d.dash = cast
			ar.Queue(dueMS+dur, func(ar2 *arena.Arena, endMS int64) {
				cur2, ok := ar2.Actor(ownerID)
				if !ok || d.dash != cast {
					return
				}
				orig := cur2.PrepareDisplacement(ar2, endMS, false, false)
				d.dash = nil
				cur2.Position = orig
				cur2.Motion = nil
				cur2.ForcedUntil.Set(endMS)
				cur2.SyncSpeed(ar2, endMS)
			})
			d.queueFlowers(ar, ownerID, cast, 0, dueMS+200)
			applyBuffDur(ar, cur, cur, 348202, 1000, dueMS)
			applyBuffIDs(ar, cur, cur, dueMS, 348203, 348204, 348205, 348211)
			if cur.Motion != nil {
				diaoChanMoveScene(ar, cur, intPoint(cur.Motion.Dest), 960, 3)
			}
		case 10:
			cur.Shoot(ar, cast.dest, arena.ShootOptions{
				SkillTemplate: 348401,
				School:        combatmath.SchoolEnergy,
				Raw:           decMulStr(ar.DecCtx, cast.power, "1.52"),
				Start:         &curStart,
				Power:         cast.power,
				ThroughWalls:  true,
			}, dueMS)
		case 2:
			theta := math.Atan2(cast.dest.Y-curStart.Y, cast.dest.X-curStart.X)
			for _, off := range []float64{-15, 0, 15} {
				rad := theta + off*(math.Pi/180.0)
				end := geometry.Point{
					X: curStart.X + float64(pycompat.Round(480*math.Cos(rad))),
					Y: curStart.Y + float64(pycompat.Round(480*math.Sin(rad))),
				}
				cur.Shoot(ar, end, arena.ShootOptions{
					SkillTemplate: 348301,
					School:        combatmath.SchoolEnergy,
					Raw:           decMulStr(ar.DecCtx, cast.power, "0.6"),
					Start:         &curStart,
					Power:         cast.power,
					ThroughWalls:  true,
				}, dueMS)
			}
		}
		cur.SyncSpeed(ar, dueMS)
	})
	if slot == 2 {
		d.spaceCount--
		if !d.spaceNextCharge.Active {
			d.spaceNextCharge.Set(nowMS + self.SkillCooldown(a, 8000, -1))
		}
		d.syncSpaceSlot(self)
		applyBuffIDs(a, self, self, nowMS, 348321)
	}
	if a.ActiveCaster != self {
		d.emitCD(a, self, slot)
	}
	emitSkillReadyScene(a, self, skillID, start, dest, 0)
	self.SyncSpeed(a, nowMS)
	return true
}

func (d *DiaoChanBehavior) queueFlowers(a *arena.Arena, ownerID int, cast *diaoChanCast, idx int, atMS int64) {
	a.Queue(atMS, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(ownerID)
		if !ok || !cur.Alive || cast.generation != cur.Generation {
			return
		}
		start := cur.PositionAt(dueMS)
		maxD := 480.0
		if idx == 0 {
			maxD = 336.0
		}
		var best *arena.TankActor
		bestNPC := true
		bestDist := math.Inf(1)
		for _, ac := range ar.ActorsInOrder() {
			if !ac.Alive || ac.Camp == cur.Camp || ac.IsUntargetable(ar, dueMS) {
				continue
			}
			dist := geometry.Dist(start, ac.PositionAt(dueMS))
			if dist <= maxD && ar.TeamVisible(cur, ac, dueMS) {
				npc := ac.NPCTemplateID != 0 || ac.IsNPC || ac.IsSummon || ac.IsMapObject
				if best == nil || (bestNPC && !npc) || (npc == bestNPC && (dist < bestDist || (dist == bestDist && ac.ID < best.ID))) {
					best = ac
					bestNPC = npc
					bestDist = dist
				}
			}
		}
		if idx == 0 && best == nil {
			return
		}
		if best != nil {
			cur.Shoot(ar, best.PositionAt(dueMS), arena.ShootOptions{
				SkillTemplate: 348211,
				School:        combatmath.SchoolEnergy,
				Raw:           decMulStr(ar.DecCtx, cast.power, "0.5"),
				Start:         &start,
				Target:        best,
				Power:         cast.power,
				ThroughWalls:  true,
			}, dueMS)
		}
		if idx < 3 {
			d.queueFlowers(ar, ownerID, cast, idx+1, dueMS+150)
		}
	})
}
