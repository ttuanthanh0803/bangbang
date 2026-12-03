package tanks

import (
	"math"
	"sort"

	"github.com/cockroachdb/apd/v3"

	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/combatmath"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/gamedata"
)

var (
	pikachuSlots = map[int]int{0: 321100, 1: 321201, 2: 321301, 10: 321401}
	pikachuMarks = []int{321121, 321122, 321123, 321124}
)

type pikachuReady struct {
	slot       int
	dest       geometry.Point
	power      *apd.Decimal
	generation int
}

type pikachuContact struct {
	power    *apd.Decimal
	previous arena.Deadline
	end      arena.Deadline
	hits     []arena.ActorGenKey
}

type pikachuDischarge struct {
	power *apd.Decimal
	end   arena.Deadline
}

// PikachuBehavior ports server/domain/actions/pikachu_actions.py (10000047).
type PikachuBehavior struct {
	arena.BaseBehavior
	rCount      int
	rNextCharge arena.Deadline
	ready       *pikachuReady
	contact     *pikachuContact
	discharge   *pikachuDischarge
}

func newPikachuBehavior(_ *gamedata.Catalog) *PikachuBehavior {
	return &PikachuBehavior{rCount: 2}
}

func (p *PikachuBehavior) HandlesSlot0Cast() bool {
	return true
}

func (p *PikachuBehavior) IsReady() bool {
	return p.ready != nil
}

func (p *PikachuBehavior) syncRCharge(self *arena.TankActor) {
	if self == nil || self.Cooldowns == nil {
		return
	}
	for s, sk := range pikachuSlots {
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
	cs.Charges.Available = p.rCount
	if p.rNextCharge.Active {
		cs.NextCharge.Set(p.rNextCharge.AtMS)
	} else {
		cs.NextCharge.Clear()
	}
}

func (p *PikachuBehavior) emitCD(a *arena.Arena, self *arena.TankActor, slot int) {
	if a.ActiveCaster == self && a.CurrentSlot == slot {
		return
	}
	cnt := int8(-1)
	var nextCharge int64
	if slot == 10 {
		cnt = int8(p.rCount)
		if p.rNextCharge.Active {
			nextCharge = p.rNextCharge.AtMS
		}
	}
	emitCooldownSlot(a, self, pikachuSlots[slot], slot, cnt, self.CooldownEnd(slot), nextCharge, false)
}

func (p *PikachuBehavior) CooldownPacket(_ *arena.Arena, self *arena.TankActor, slot int, _ int64) *arena.Packet {
	sid, ok := pikachuSlots[slot]
	if !ok {
		return nil
	}
	cnt := int8(-1)
	var nextCharge int64
	if slot == 10 {
		cnt = int8(p.rCount)
		if p.rNextCharge.Active {
			nextCharge = p.rNextCharge.AtMS
		}
	}
	pkt := arena.EncodeCooldown(uint32(sid), uint8(slot), cnt, uint64(self.CooldownEnd(slot)), uint64(nextCharge), uint32(self.ID))
	return &pkt
}

func (p *PikachuBehavior) OnSpawn(a *arena.Arena, self *arena.TankActor, _ int64) {
	a.RegisterDeadline(&p.rNextCharge)
	p.syncRCharge(self)
}

func (p *PikachuBehavior) Update(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	if p.rNextCharge.Due(nowMS) {
		cd := self.SkillCooldown(a, 6000, -1)
		for p.rCount < 2 && p.rNextCharge.Due(nowMS) {
			p.rCount++
			p.rNextCharge.Set(p.rNextCharge.AtMS + cd)
		}
		if p.rCount >= 2 {
			p.rNextCharge.Clear()
		}
		p.syncRCharge(self)
		p.emitCD(a, self, 10)
	}
}

func (p *PikachuBehavior) Blocked(_ *arena.Arena, _ *arena.TankActor, _ string, _ int64) bool {
	return p.ready != nil
}

func (p *PikachuBehavior) Interrupt(a *arena.Arena, self *arena.TankActor, _ string, _ int64) {
	if p.ready != nil {
		slot := p.ready.slot
		p.ready = nil
		a.EmitPacket(arena.EncodeInterrupt(uint32(self.ID), uint32(pikachuSlots[slot])))
	}
	if !self.Alive {
		p.contact = nil
		p.discharge = nil
	}
}

func (p *PikachuBehavior) applyMark(a *arena.Arena, self, target *arena.TankActor, count int, periodic bool, nowMS int64) {
	for i := 0; i < count && target.Alive; i++ {
		stage := 0
		for idx, tmpl := range pikachuMarks {
			if target.HasBuff(tmpl, nowMS) {
				stage = idx + 1
			}
		}
		for _, tmpl := range pikachuMarks {
			if target.HasBuff(tmpl, nowMS) {
				target.RemoveBuffByTemplate(a, tmpl, nowMS)
			}
		}
		if stage < 4 {
			applyBuffIDs(a, self, target, nowMS, pikachuMarks[stage])
		} else {
			applyBuffIDs(a, self, target, nowMS, 321111)
			_, _ = self.Damage(a, target, decMulStr(a.DecCtx, target.MaxHP, "0.1"), arena.DamageOptions{
				School:   combatmath.SchoolEnergy,
				Periodic: periodic,
			}, nowMS)
			applyBuffIDs(a, self, target, nowMS, 321113, 321114, 321115)
		}
		applyBuffIDs(a, self, target, nowMS, 321102)
	}
}

func (p *PikachuBehavior) OnBulletHit(a *arena.Arena, self, target *arena.TankActor, proj *arena.FlightProjectile, _ arena.HitOutcome, nowMS int64) {
	if proj.SourceGeneration != self.Generation || !self.Alive || proj.SkillTemplate != 321100 {
		return
	}
	p.applyMark(a, self, target, 1, false, nowMS)
}

func (p *PikachuBehavior) HandleFlight(a *arena.Arena, self *arena.TankActor, proj *arena.FlightProjectile, nowMS int64) bool {
	if proj.SkillTemplate != 321401 {
		return false
	}
	prevMS := proj.Previous.AtMS
	beginMS := proj.Begin.AtMS
	finishMS := proj.Finish.AtMS
	denom := float64(max64(1, finishMS-beginMS))
	start := geometry.PointAt(proj.Start, proj.End, float64(prevMS-beginMS)/denom)
	end := geometry.PointAt(proj.Start, proj.End, math.Min(1.0, float64(nowMS-beginMS)/denom))
	if a.CheckAbsorbed(self, proj, start, end, prevMS, nowMS) {
		a.UnregisterProjectile(proj.ID)
		a.QueueSceneUpdate().ExpiredBullets = append(a.QueueSceneUpdate().ExpiredBullets, proj.ID)
		return true
	}
	stepMS := nowMS
	waterBlocked := false
	if water := a.WaterWallRects(nowMS); len(water) > 0 {
		if wf, ok := geometry.RectContact(start, end, water, 0); ok {
			waterBlocked = true
			stepMS = max64(prevMS, min64(finishMS-1, prevMS+int64(math.Floor(float64(nowMS-prevMS)*wf))))
			end = geometry.PointAt(proj.Start, proj.End, math.Min(1.0, float64(stepMS-beginMS)/denom))
		}
	}
	proj.Pos = end
	type hitPair struct {
		frac   float64
		target *arena.TankActor
	}
	var contacts []hitPair
	for _, tgt := range a.ActorsInOrder() {
		if tgt.Alive && tgt.Camp != self.Camp && !hasGenKey(proj.HitsGen, tgt.ID, tgt.Generation) {
			if f, ok := arena.ActorContact(start, end, tgt, prevMS, stepMS, 36+48); ok {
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
		if self.ProjectileBlockedInArena(a, c.target, proj.Basic, stepMS) {
			a.UnregisterProjectile(proj.ID)
			a.QueueSceneUpdate().ExpiredBullets = append(a.QueueSceneUpdate().ExpiredBullets, proj.ID)
			return true
		}
		proj.HitsGen = append(proj.HitsGen, arena.ActorGenKey{ID: c.target.ID, Generation: c.target.Generation})
		dealSchoolDamage(a, self, c.target, proj.Raw, combatmath.SchoolEnergy, 321401, stepMS)
		applyBuffIDs(a, self, c.target, stepMS, 321402)
		if self.Alive && self.Generation == proj.SourceGeneration {
			if p.rNextCharge.Active {
				p.rNextCharge.Set(max64(stepMS, p.rNextCharge.AtMS-1000))
				p.syncRCharge(self)
				p.Update(a, self, stepMS)
				p.emitCD(a, self, 10)
			}
			p.applyMark(a, self, c.target, 1, false, stepMS)
		}
	}
	if waterBlocked || stepMS >= finishMS {
		a.UnregisterProjectile(proj.ID)
		a.QueueSceneUpdate().ExpiredBullets = append(a.QueueSceneUpdate().ExpiredBullets, proj.ID)
		return true
	}
	proj.Previous.Set(stepMS)
	ownerID := self.ID
	a.Queue(min64(stepMS+20, finishMS), func(ar *arena.Arena, dueMS int64) {
		if owner, ok := ar.Actor(ownerID); ok {
			owner.FlightStep(ar, proj, dueMS)
		} else {
			ar.UnregisterProjectile(proj.ID)
		}
	})
	return true
}

func (p *PikachuBehavior) Cast(a *arena.Arena, self *arena.TankActor, req arena.CastRequest, nowMS int64) bool {
	slot := req.Slot
	skillID, ok := pikachuSlots[slot]
	if !ok || self.Blocked(a, "attack", nowMS) || self.SkillSealed(a, slot, nowMS) || self.CooldownEnd(slot) > nowMS {
		return false
	}
	start := ptFromInt(req.Start)
	dest := ptFromInt(req.Dest)
	if (slot != 2 && (!a.Map.Inside(dest) || start == dest)) || (slot == 10 && p.rCount == 0) {
		return false
	}
	power := self.CombatStat(a, "iEgAtk", nowMS)
	if slot == 10 {
		p.syncRCharge(self)
	}
	baseCD := map[int]int64{0: self.FireIntervalMS(a, nowMS), 1: 8000, 2: 25000, 10: 1000}[slot]
	self.SetCooldown(slot, skillID, nowMS+self.SkillCooldown(a, baseCD, slot))
	switch slot {
	case 0:
		self.Shoot(a, dest, arena.ShootOptions{
			SkillTemplate: 321100,
			School:        combatmath.SchoolEnergy,
			Basic:         true,
			Raw:           power,
			Start:         &start,
		}, nowMS)
	case 1, 10:
		if slot == 10 {
			p.rCount--
			if !p.rNextCharge.Active {
				p.rNextCharge.Set(nowMS + self.SkillCooldown(a, 6000, -1))
			}
			p.syncRCharge(self)
		}
		cast := &pikachuReady{slot: slot, dest: dest, power: power, generation: self.Generation}
		p.ready = cast
		ownerID := self.ID
		a.Queue(nowMS+150, func(ar *arena.Arena, dueMS int64) {
			cur, ok := ar.Actor(ownerID)
			if !ok || p.ready != cast || !cur.Alive || cast.generation != cur.Generation {
				return
			}
			p.ready = nil
			curStart := cur.PositionAt(dueMS)
			if cast.slot == 10 {
				cur.Shoot(ar, cast.dest, arena.ShootOptions{
					SkillTemplate: 321401,
					School:        combatmath.SchoolEnergy,
					Raw:           decMulStr(ar.DecCtx, cast.power, "1.55"),
					Start:         &curStart,
					Power:         cast.power,
				}, dueMS)
				return
			}
			dist := geometry.Dist(curStart, cast.dest)
			if dist == 0 {
				return
			}
			end := geometry.PointAt(curStart, cast.dest, 360.0/dist)
			dur := cur.SetMotion(ar, curStart, end, 720, 8, 3, dueMS)
			finalEnd := end
			if cur.Motion != nil {
				finalEnd = cur.Motion.Dest
			}
			cur.ForcedUntil.Set(dueMS + dur)
			contact := &pikachuContact{power: cast.power}
			contact.previous.Set(dueMS)
			contact.end.Set(dueMS + 4000)
			ar.RegisterDeadline(&contact.previous, &contact.end)
			p.contact = contact
			ar.Queue(dueMS+20, func(ar2 *arena.Arena, tMS int64) {
				p.stepContact(ar2, ownerID, contact, tMS)
			})
			fe := intPoint(finalEnd)
			ar.QueueSceneUpdate().Moves = append(ar.QueueSceneUpdate().Moves, arena.MoveEvent{
				Owner:     uint32(cur.ID),
				X:         int16(fe.X),
				Y:         int16(fe.Y),
				Speed:     720,
				Direction: 8,
				Kind:      3,
			})
			emitSkillScene(ar, cur, 321201, curStart, finalEnd, 0)
			applyBuffIDs(ar, cur, cur, dueMS, 321202, 321203, 321204, 321205, 321221)
		})
		emitSkillReadyScene(a, self, skillID, start, dest, 0)
	case 2:
		dis := &pikachuDischarge{power: power}
		dis.end.Set(nowMS + 5000)
		a.RegisterDeadline(&dis.end)
		p.discharge = dis
		ownerID := self.ID
		a.Queue(nowMS+500, func(ar *arena.Arena, dueMS int64) {
			p.stepDischarge(ar, ownerID, dis, dueMS)
		})
		emitSkillScene(a, self, 321301, start, start, self.ID)
		for _, tmpl := range []int{321301, 321302, 321303, 321304} {
			applyBuffDur(a, self, self, tmpl, 5000, nowMS)
		}
	}
	p.emitCD(a, self, slot)
	return true
}

func (p *PikachuBehavior) stepContact(a *arena.Arena, ownerID int, contact *pikachuContact, nowMS int64) {
	cur, ok := a.Actor(ownerID)
	if !ok || p.contact != contact || !cur.Alive {
		return
	}
	if nowMS > contact.end.AtMS {
		p.contact = nil
		return
	}
	start := cur.PositionAt(contact.previous.AtMS)
	end := cur.PositionAt(nowMS)
	for _, tgt := range a.ActorsInOrder() {
		if !tgt.Alive || tgt.Camp == cur.Camp || hasGenKey(contact.hits, tgt.ID, tgt.Generation) {
			continue
		}
		if _, hit := arena.ActorContact(start, end, tgt, contact.previous.AtMS, nowMS, 73); !hit {
			continue
		}
		contact.hits = append(contact.hits, arena.ActorGenKey{ID: tgt.ID, Generation: tgt.Generation})
		dealSchoolDamage(a, cur, tgt, decMulStr(a.DecCtx, contact.power, "1.85"), combatmath.SchoolEnergy, 321201, nowMS)
		p.applyMark(a, cur, tgt, 2, false, nowMS)
		applyBuffIDs(a, cur, tgt, nowMS, 321213)
	}
	contact.previous.Set(nowMS)
	if nowMS < contact.end.AtMS {
		a.Queue(min64(nowMS+20, contact.end.AtMS), func(ar *arena.Arena, dueMS int64) {
			p.stepContact(ar, ownerID, contact, dueMS)
		})
	} else {
		p.contact = nil
	}
}

func (p *PikachuBehavior) stepDischarge(a *arena.Arena, ownerID int, dis *pikachuDischarge, nowMS int64) {
	cur, ok := a.Actor(ownerID)
	if !ok || p.discharge != dis || !cur.Alive {
		return
	}
	for _, tgt := range a.ActorsInOrder() {
		pos := cur.PositionAt(nowMS)
		if !tgt.Alive || tgt.Camp == cur.Camp || geometry.Dist(pos, tgt.PositionAt(nowMS)) > 240 {
			continue
		}
		_, _ = cur.Damage(a, tgt, decMulStr(a.DecCtx, dis.power, "0.75"), arena.DamageOptions{
			School:    combatmath.SchoolEnergy,
			Lifesteal: pycompatZeroOrStr("0.3"),
			Periodic:  true,
		}, nowMS)
		p.applyMark(a, cur, tgt, 1, true, nowMS)
	}
	if nowMS < dis.end.AtMS {
		a.Queue(nowMS+500, func(ar *arena.Arena, dueMS int64) {
			p.stepDischarge(ar, ownerID, dis, dueMS)
		})
	} else {
		p.discharge = nil
	}
}

func pycompatZeroOrStr(s string) *apd.Decimal {
	d, _, _ := apd.NewFromString(s)
	return d
}
