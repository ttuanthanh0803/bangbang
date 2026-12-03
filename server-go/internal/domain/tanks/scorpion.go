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
	scorpionSlots  = map[int]int{0: 343100, 1: 343201, 2: 343301, 10: 343401}
	scorpionPoison = []int{343111, 343112, 343113, 343114, 343115, 343116, 343117, 343118, 343119, 343120}
	scorpionDOT    = []string{"0.10", "0.13", "0.16", "0.20", "0.24", "0.31", "0.38", "0.48", "0.60", "0.75"}
)

type scorpionMark struct {
	stacks    int
	template  int
	version   int
	end       arena.Deadline
	power     *apd.Decimal
	srcGen    int
	targetGen int
}

type scorpionSpray struct {
	generation int
	power      *apd.Decimal
	dirX, dirY float64
}

// ScorpionBehavior ports server/domain/actions/scorpion_actions.py (10000069).
type ScorpionBehavior struct {
	arena.BaseBehavior
	marks           map[int]*scorpionMark
	spray           *scorpionSpray
	spaceCount      int
	spaceNextCharge arena.Deadline
}

func newScorpionBehavior(_ *gamedata.Catalog) *ScorpionBehavior {
	return &ScorpionBehavior{
		marks:      make(map[int]*scorpionMark),
		spaceCount: 2,
	}
}

func (s *ScorpionBehavior) HandlesSlot0Cast() bool {
	return true
}

func (s *ScorpionBehavior) syncSpaceCharge(self *arena.TankActor) {
	if self == nil || self.Cooldowns == nil {
		return
	}
	for slot, sk := range scorpionSlots {
		cs, ok := self.Cooldowns.Get(slot)
		if !ok {
			cs = &arena.CooldownSlot{Slot: slot, SkillID: sk}
			self.Cooldowns.Set(slot, cs)
		} else if cs.SkillID == 0 {
			cs.SkillID = sk
		}
	}
	cs, ok := self.Cooldowns.Get(2)
	if !ok {
		return
	}
	if cs.Charges == nil {
		cs.Charges = &combatmath.Charges{Maximum: 2}
	}
	cs.Charges.Available = s.spaceCount
	if s.spaceNextCharge.Active {
		cs.NextCharge.Set(s.spaceNextCharge.AtMS)
	} else {
		cs.NextCharge.Clear()
	}
}

func (s *ScorpionBehavior) emitCD(a *arena.Arena, self *arena.TankActor, slot int, changed bool, nowMS int64) {
	if a.ActiveCaster == self && !changed && slot == a.CurrentSlot {
		return
	}
	skill := scorpionSlots[slot]
	if slot == 0 && self.HasBuff(343201, nowMS) {
		skill = 343211
	}
	cnt := int8(-1)
	var nextCharge int64
	if slot == 2 {
		cnt = int8(s.spaceCount)
		if s.spaceNextCharge.Active {
			nextCharge = s.spaceNextCharge.AtMS
		}
	}
	emitCooldownSlot(a, self, skill, slot, cnt, self.CooldownEnd(slot), nextCharge, changed)
}

func (s *ScorpionBehavior) CooldownPacket(_ *arena.Arena, self *arena.TankActor, slot int, nowMS int64) *arena.Packet {
	skill, ok := scorpionSlots[slot]
	if !ok {
		return nil
	}
	if slot == 0 && self.HasBuff(343201, nowMS) {
		skill = 343211
	}
	cnt := int8(-1)
	var nextCharge int64
	if slot == 2 {
		cnt = int8(s.spaceCount)
		if s.spaceNextCharge.Active {
			nextCharge = s.spaceNextCharge.AtMS
		}
	}
	pkt := arena.EncodeCooldown(uint32(skill), uint8(slot), cnt, uint64(self.CooldownEnd(slot)), uint64(nextCharge), uint32(self.ID))
	return &pkt
}

func (s *ScorpionBehavior) emitBasicSlot(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	if self.ID == 1 {
		s.emitCD(a, self, 0, true, nowMS)
	}
	s.emitCD(a, self, 0, false, nowMS)
}

func (s *ScorpionBehavior) OnSpawn(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	a.RegisterDeadline(&s.spaceNextCharge)
	s.syncSpaceCharge(self)
	applyBuffIDs(a, self, self, nowMS, 343101, 343102)
	s.emitBasicSlot(a, self, nowMS)
}

func (s *ScorpionBehavior) RemoveBuff(a *arena.Arena, self *arena.TankActor, buff *arena.BuffInstance, nowMS int64) {
	if buff != nil && buff.TemplateID == 343201 {
		s.emitBasicSlot(a, self, nowMS)
	}
}

func (s *ScorpionBehavior) Update(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	if s.spaceNextCharge.Due(nowMS) {
		cd := self.SkillCooldown(a, 15000, -1)
		for s.spaceCount < 2 && s.spaceNextCharge.Due(nowMS) {
			s.spaceCount++
			s.spaceNextCharge.Set(s.spaceNextCharge.AtMS + cd)
		}
		if s.spaceCount >= 2 {
			s.spaceNextCharge.Clear()
		}
		s.syncSpaceCharge(self)
		s.emitCD(a, self, 2, false, nowMS)
	}
}

func (s *ScorpionBehavior) Interrupt(_ *arena.Arena, _ *arena.TankActor, _ string, _ int64) {
	s.spray = nil
}

func (s *ScorpionBehavior) OnTargetDeath(_ *arena.Arena, _ *arena.TankActor, victim *arena.TankActor, _ int64) {
	delete(s.marks, victim.ID)
}

func (s *ScorpionBehavior) markValid(target *arena.TankActor, mark *scorpionMark, nowMS int64, finalTick bool) bool {
	if s.marks[target.ID] != mark || !target.Alive || target.Generation != mark.targetGen {
		return false
	}
	if target.BuffVersion(mark.template) != mark.version {
		return false
	}
	if finalTick {
		return nowMS <= mark.end.AtMS
	}
	return nowMS < mark.end.AtMS && target.HasBuff(mark.template, nowMS)
}

func (s *ScorpionBehavior) applyPoison(a *arena.Arena, self, target *arena.TankActor, power *apd.Decimal, gen int, nowMS int64) {
	if !target.Alive || (target.Behavior != nil && target.Behavior.RejectBuff(a, target, arena.BuffSpec{EffectType: 201, SourceID: self.ID}, nowMS)) {
		return
	}
	old := s.marks[target.ID]
	valid := old != nil && old.srcGen == gen && s.markValid(target, old, nowMS, false)
	count := 1
	if valid {
		count = min(10, old.stacks+1)
	}
	for _, tmpl := range scorpionPoison {
		if target.HasBuff(tmpl, nowMS) {
			target.RemoveBuffByTemplate(a, tmpl, nowMS)
		}
	}
	tmpl := scorpionPoison[count-1]
	applyBuffIDs(a, self, target, nowMS, tmpl)
	mark := old
	if !valid {
		mark = &scorpionMark{}
		a.RegisterDeadline(&mark.end)
	}
	mark.stacks = count
	mark.template = tmpl
	mark.version = target.BuffVersion(tmpl)
	mark.end.Set(nowMS + 5000)
	mark.power = power
	mark.srcGen = gen
	mark.targetGen = target.Generation
	s.marks[target.ID] = mark
	if !valid {
		ownerID, tgtID := self.ID, target.ID
		a.Queue(nowMS+1000, func(ar *arena.Arena, dueMS int64) {
			s.dotTick(ar, ownerID, tgtID, mark, dueMS)
		})
	}
}

func (s *ScorpionBehavior) dotTick(a *arena.Arena, ownerID, targetID int, mark *scorpionMark, nowMS int64) {
	target, ok := a.Actor(targetID)
	if !ok {
		return
	}
	if !s.markValid(target, mark, nowMS, true) {
		if s.marks[targetID] == mark {
			delete(s.marks, targetID)
		}
		return
	}
	owner, ok := a.Actor(ownerID)
	if !ok {
		return
	}
	var steal *apd.Decimal
	if owner.Generation == mark.srcGen && owner.Alive {
		steal = pycompat.MustDecimal("0.5")
	}
	raw := decMulStr(a.DecCtx, mark.power, scorpionDOT[mark.stacks-1])
	_, _ = owner.Damage(a, target, raw, arena.DamageOptions{
		School:    combatmath.SchoolEnergy,
		Lifesteal: steal,
		Periodic:  true,
	}, nowMS)
	if s.marks[targetID] == mark {
		if nowMS < mark.end.AtMS {
			a.Queue(nowMS+1000, func(ar *arena.Arena, dueMS int64) {
				s.dotTick(ar, ownerID, targetID, mark, dueMS)
			})
		} else {
			delete(s.marks, targetID)
		}
	}
}

func (s *ScorpionBehavior) HandleFlight(a *arena.Arena, self *arena.TankActor, proj *arena.FlightProjectile, nowMS int64) bool {
	if proj.SkillTemplate != 343100 && proj.SkillTemplate != 343211 {
		return false
	}
	prevMS := proj.Previous.AtMS
	beginMS := proj.Begin.AtMS
	finishMS := proj.Finish.AtMS
	denom := float64(max64(1, finishMS-beginMS))
	start := geometry.PointAt(proj.Start, proj.End, float64(prevMS-beginMS)/denom)
	end := geometry.PointAt(proj.Start, proj.End, math.Min(1.0, float64(nowMS-beginMS)/denom))
	proj.Pos = end
	if a.CheckAbsorbed(self, proj, start, end, prevMS, nowMS) {
		a.UnregisterProjectile(proj.ID)
		a.QueueSceneUpdate().ExpiredBullets = append(a.QueueSceneUpdate().ExpiredBullets, proj.ID)
		return true
	}
	enhanced := proj.SkillTemplate == 343211
	radius := 36.0
	if enhanced {
		radius = 60.0
	}
	type hitPair struct {
		frac   float64
		target *arena.TankActor
	}
	var contacts []hitPair
	for _, tgt := range a.ActorsInOrder() {
		if tgt.Alive && tgt.Camp != self.Camp && !tgt.IsUntargetable(a, nowMS) && !hasGenKey(proj.HitsGen, tgt.ID, tgt.Generation) {
			if f, ok := arena.ActorContact(start, end, tgt, prevMS, nowMS, radius); ok {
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
	var wallFrac float64
	hasWall := false
	if !enhanced {
		if wf, ok := a.Map.WallContact(start, end, 0, nil, true); ok {
			wallFrac = wf
			hasWall = true
		}
	}
	for _, c := range contacts {
		if hasWall && c.frac >= wallFrac {
			break
		}
		proj.HitsGen = append(proj.HitsGen, arena.ActorGenKey{ID: c.target.ID, Generation: c.target.Generation})
		if self.ProjectileBlockedInArena(a, c.target, proj.Basic, nowMS) {
			a.UnregisterProjectile(proj.ID)
			a.QueueSceneUpdate().ExpiredBullets = append(a.QueueSceneUpdate().ExpiredBullets, proj.ID)
			return true
		}
		_, _ = self.Damage(a, c.target, proj.Raw, arena.DamageOptions{
			School: combatmath.SchoolEnergy,
			Basic:  true,
		}, nowMS)
		s.applyPoison(a, self, c.target, proj.Power, proj.SourceGeneration, nowMS)
		if !enhanced {
			a.UnregisterProjectile(proj.ID)
			a.QueueSceneUpdate().BlownBullets = append(a.QueueSceneUpdate().BlownBullets, proj.ID)
			return true
		}
	}
	if nowMS >= finishMS || hasWall {
		a.UnregisterProjectile(proj.ID)
		su := a.QueueSceneUpdate()
		if hasWall {
			su.BlownBullets = append(su.BlownBullets, proj.ID)
		} else {
			su.ExpiredBullets = append(su.ExpiredBullets, proj.ID)
		}
		return true
	}
	proj.Previous.Set(nowMS)
	ownerID := self.ID
	a.Queue(min64(nowMS+20, finishMS), func(ar *arena.Arena, dueMS int64) {
		if owner, ok := ar.Actor(ownerID); ok {
			owner.FlightStep(ar, proj, dueMS)
		} else {
			ar.UnregisterProjectile(proj.ID)
		}
	})
	return true
}

func (s *ScorpionBehavior) stepSpray(a *arena.Arena, self *arena.TankActor, cast *scorpionSpray, idx int, nowMS int64) {
	if s.spray != cast || !self.Alive || self.Generation != cast.generation {
		return
	}
	center := self.PositionAt(nowMS)
	dest := geometry.Point{
		X: float64(pycompat.Round(center.X + cast.dirX*480)),
		Y: float64(pycompat.Round(center.Y + cast.dirY*480)),
	}
	emitSkillScene(a, self, 343401, center, dest, 0)
	cos15 := math.Cos(15.0 * math.Pi / 180.0)
	for _, tgt := range a.ActorsInOrder() {
		if !tgt.Alive || tgt.Camp == self.Camp || tgt.IsUntargetable(a, nowMS) {
			continue
		}
		pos := tgt.PositionAt(nowMS)
		dist := geometry.Dist(center, pos)
		dot := (pos.X-center.X)*cast.dirX + (pos.Y-center.Y)*cast.dirY
		if dist <= 480 && (dist == 0 || dot >= dist*cos15) {
			dealSchoolDamage(a, self, tgt, decMulStr(a.DecCtx, cast.power, "0.58"), combatmath.SchoolEnergy, 343401, nowMS)
			s.applyPoison(a, self, tgt, cast.power, cast.generation, nowMS)
		}
	}
	if idx < 4 && s.spray == cast {
		ownerID := self.ID
		a.Queue(nowMS+300, func(ar *arena.Arena, dueMS int64) {
			if cur, ok := ar.Actor(ownerID); ok {
				s.stepSpray(ar, cur, cast, idx+1, dueMS)
			}
		})
	} else if s.spray == cast {
		s.spray = nil
	}
}

func (s *ScorpionBehavior) Cast(a *arena.Arena, self *arena.TankActor, req arena.CastRequest, nowMS int64) bool {
	slot := req.Slot
	skillID, ok := scorpionSlots[slot]
	if !ok || self.Blocked(a, "attack", nowMS) || self.SkillSealed(a, slot, nowMS) || self.CooldownEnd(slot) > nowMS {
		return false
	}
	start := ptFromInt(req.Start)
	dest := ptFromInt(req.Dest)
	if slot == 2 && s.spaceCount == 0 {
		return false
	}
	if (slot == 0 || slot == 10) && (!a.Map.Inside(dest) || start == dest) {
		return false
	}
	power := self.CombatStat(a, "iEgAtk", nowMS)
	baseCD := map[int]int64{0: self.FireIntervalMS(a, nowMS), 1: 6000, 2: 5000, 10: 8000}[slot]
	self.SetCooldown(slot, skillID, nowMS+self.SkillCooldown(a, baseCD, slot))
	switch slot {
	case 0:
		tmpl := 343100
		if self.HasBuff(343201, nowMS) {
			tmpl = 343211
		}
		self.Shoot(a, dest, arena.ShootOptions{
			SkillTemplate: tmpl,
			School:        combatmath.SchoolEnergy,
			Basic:         true,
			Raw:           power,
			Start:         &start,
			Power:         power,
		}, nowMS)
	case 1:
		applyBuffIDs(a, self, self, nowMS, 343201, 343202, 343203)
		s.emitBasicSlot(a, self, nowMS)
	case 10:
		length := geometry.Dist(start, dest)
		cast := &scorpionSpray{
			generation: self.Generation,
			power:      power,
			dirX:       (dest.X - start.X) / length,
			dirY:       (dest.Y - start.Y) / length,
		}
		s.spray = cast
		s.stepSpray(a, self, cast, 0, nowMS)
	case 2:
		if s.spaceCount == 2 {
			s.spaceNextCharge.Set(nowMS + self.SkillCooldown(a, 15000, -1))
		}
		s.spaceCount--
		s.syncSpaceCharge(self)
		var targets []*arena.TankActor
		type expEntry struct {
			target *arena.TankActor
			center geometry.Point
			stacks int
		}
		var explosions []expEntry
		for _, ac := range a.ActorsInOrder() {
			if ac.Alive && ac.Camp != self.Camp && !ac.IsUntargetable(a, nowMS) && geometry.Dist(start, ac.PositionAt(nowMS)) <= 600 {
				targets = append(targets, ac)
				if mark, ok := s.marks[ac.ID]; ok && s.markValid(ac, mark, nowMS, false) {
					explosions = append(explosions, expEntry{target: ac, center: ac.PositionAt(nowMS), stacks: mark.stacks})
					delete(s.marks, ac.ID)
					if ac.HasBuff(mark.template, nowMS) && ac.BuffSource(mark.template) == self.ID {
						ac.RemoveBuffByTemplate(a, mark.template, nowMS)
					}
				}
			}
		}
		emitSkillScene(a, self, 343301, start, start, self.ID)
		ident := a.AddObject(343303, self.Camp, self.ID, intPoint(start))
		a.Queue(nowMS+300, func(ar *arena.Arena, _ int64) {
			ar.RemoveObject(ident, false)
		})
		for _, tgt := range targets {
			_, _ = self.Damage(a, tgt, decMulStr(a.DecCtx, power, "2.37"), arena.DamageOptions{
				School:    combatmath.SchoolEnergy,
				Lifesteal: pycompat.MustDecimal("0.5"),
			}, nowMS)
			applyBuffIDs(a, self, tgt, nowMS, 343302, 343304, 343305)
		}
		for _, exp := range explosions {
			var raw *apd.Decimal
			switch (exp.stacks - 1) / 3 {
			case 0:
				raw = power
			case 1:
				raw = decMulStr(a.DecCtx, power, "1.5")
			case 2:
				raw = decMulStr(a.DecCtx, power, "2.0")
			default:
				raw = decMulStr(a.DecCtx, power, "2.5")
			}
			for _, v := range a.ActorsInOrder() {
				if v.Alive && v.Camp != self.Camp && geometry.Dist(exp.center, v.PositionAt(nowMS)) <= 120 {
					_, _ = self.Damage(a, v, raw, arena.DamageOptions{
						School:    combatmath.SchoolEnergy,
						Lifesteal: pycompat.MustDecimal("0.25"),
					}, nowMS)
				}
			}
			if exp.stacks == 10 {
				applyBuffIDs(a, self, exp.target, nowMS, 343321, 343322)
			}
		}
	}
	s.emitCD(a, self, slot, false, nowMS)
	return true
}
