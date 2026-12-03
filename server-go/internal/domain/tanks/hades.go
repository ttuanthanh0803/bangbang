package tanks

import (
	"github.com/cockroachdb/apd/v3"

	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/combatmath"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/pycompat"
)

var hadesSlots = map[int]int{0: 367100, 1: 367201, 2: 367301, 10: 367401}

type hadesCast struct {
	id               uint32
	start            geometry.Point
	pos              geometry.Point
	power            *apd.Decimal
	generation       int
	targetID         int
	targetGeneration int
	escaped          bool
	end              arena.Deadline
}

// HadesBehavior implements tank 10000092 (Hades).
type HadesBehavior struct {
	arena.BaseBehavior
	melee   bool
	eBanks  [2]arena.Deadline
	ready   *hadesCast
	vanish  *hadesCast
	domains map[uint32]*hadesCast
}

// NewHadesBehavior constructs a Hades tank behavior.
func NewHadesBehavior() arena.TankBehavior {
	return &HadesBehavior{domains: make(map[uint32]*hadesCast)}
}

func (t *HadesBehavior) skill(slot int, self *arena.TankActor, nowMS int64) int {
	if !t.melee {
		return hadesSlots[slot]
	}
	if slot == 0 {
		enh := self.HasBuff(367602, nowMS)
		alt := false
		if enh {
			alt = self.HasBuff(367124, nowMS)
		} else {
			alt = self.HasBuff(367113, nowMS)
		}
		if enh {
			if alt {
				return 367140
			}
			return 367120
		}
		if alt {
			return 367130
		}
		return 367110
	}
	return map[int]int{1: 367601, 2: 367301, 10: 367501}[slot]
}

func (t *HadesBehavior) HandlesSlot0Cast() bool {
	return true
}

func (t *HadesBehavior) IsReady() bool {
	return t.ready != nil
}

func (t *HadesBehavior) CooldownPacket(_ *arena.Arena, self *arena.TankActor, slot int, nowMS int64) *arena.Packet {
	if _, ok := hadesSlots[slot]; !ok {
		return nil
	}
	skillID := t.skill(slot, self, nowMS)
	pkt := arena.EncodeCooldown(uint32(skillID), uint8(slot), -1, uint64(max64(0, self.CooldownEnd(slot))), 0, uint32(self.ID))
	return &pkt
}

func (t *HadesBehavior) syncCooldownSlots(self *arena.TankActor) {
	if self == nil || self.Cooldowns == nil {
		return
	}
	for _, slot := range []int{0, 1, 2, 10} {
		skillID := hadesSlots[slot]
		cs, ok := self.Cooldowns.Get(slot)
		if !ok {
			self.Cooldowns.Set(slot, &arena.CooldownSlot{Slot: slot, SkillID: skillID})
		} else {
			cs.SkillID = skillID
		}
	}
}

func (t *HadesBehavior) emitCD(a *arena.Arena, self *arena.TankActor, slot int, changed bool, nowMS int64) {
	emitCooldownSlot(a, self, t.skill(slot, self, nowMS), slot, -1, self.CooldownEnd(slot), 0, changed)
}

func (t *HadesBehavior) AttrBonus(a *arena.Arena, self *arena.TankActor, attr int, nowMS int64) *apd.Decimal {
	if !t.melee && attr == 10 && self.HasBuff(367603, nowMS) {
		return pycompat.MustDecimal("-1.5")
	}
	return pycompat.DecimalFromInt(0)
}

func (t *HadesBehavior) OnSpawn(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	a.RegisterDeadline(&t.eBanks[0], &t.eBanks[1])
	t.melee = false
	t.ready, t.vanish = nil, nil
	t.syncCooldownSlots(self)
	bank0 := int64(0)
	if t.eBanks[0].Active {
		bank0 = t.eBanks[0].AtMS
	}
	self.SetCooldown(1, 367201, bank0)
	for _, s := range []int{0, 1, 2, 10} {
		t.emitCD(a, self, s, true, nowMS)
	}
}

func (t *HadesBehavior) Blocked(a *arena.Arena, self *arena.TankActor, action string, nowMS int64) bool {
	return t.ready != nil || t.vanish != nil || t.BaseBehavior.Blocked(a, self, action, nowMS)
}

func (t *HadesBehavior) CCImmune(a *arena.Arena, self *arena.TankActor, slow bool, nowMS int64) bool {
	return t.vanish != nil
}

func (t *HadesBehavior) IsUntargetable(a *arena.Arena, self *arena.TankActor, nowMS int64) bool {
	return t.vanish != nil
}

func (t *HadesBehavior) DamageImmune(a *arena.Arena, self, src *arena.TankActor, opts arena.DamageOptions, nowMS int64) bool {
	return t.vanish != nil
}

func (t *HadesBehavior) RejectBuff(a *arena.Arena, self *arena.TankActor, spec arena.BuffSpec, nowMS int64) bool {
	if t.vanish == nil {
		return false
	}
	src, ok := a.Actor(spec.SourceID)
	return ok && src.Camp != self.Camp
}

func (t *HadesBehavior) SpeedOverride(a *arena.Arena, self *arena.TankActor, nowMS int64) (float64, bool) {
	if t.ready != nil || t.vanish != nil {
		return 0, true
	}
	return 0, false
}

func (t *HadesBehavior) RemoveBuff(a *arena.Arena, self *arena.TankActor, buff *arena.BuffInstance, nowMS int64) {
	if buff == nil || !self.Alive {
		return
	}
	switch buff.TemplateID {
	case 367113, 367124, 367602:
		t.emitCD(a, self, 0, true, nowMS)
	}
}

func (t *HadesBehavior) switchForm(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	bIdx := 0
	if t.melee {
		bIdx = 1
	}
	if end := self.CooldownEnd(1); end > 0 {
		t.eBanks[bIdx].Set(end)
	} else {
		t.eBanks[bIdx].Clear()
	}
	t.melee = !t.melee
	nIdx := 0
	if t.melee {
		nIdx = 1
	}
	nextEnd := int64(0)
	if t.eBanks[nIdx].Active {
		nextEnd = t.eBanks[nIdx].AtMS
	}
	self.SetCooldown(1, t.skill(1, self, nowMS), nextEnd)
	removeBuffIDs(a, self, nowMS, 367401, 367402, 367403, 367404, 367504, 367113, 367124)
	if t.melee {
		applyBuffIDs(a, self, self, nowMS, 367401, 367402, 367403, 367404)
	} else {
		applyBuffIDs(a, self, self, nowMS, 367501, 367504)
	}
	applyBuffIDs(a, self, self, nowMS, 367405, 367406, 367407)
	for _, s := range []int{0, 1, 10} {
		t.emitCD(a, self, s, true, nowMS)
	}
}

func (t *HadesBehavior) OnBulletHit(a *arena.Arena, self, target *arena.TankActor, proj *arena.FlightProjectile, _ arena.HitOutcome, nowMS int64) {
	if proj.SkillTemplate != 367100 {
		return
	}
	applyBuffIDs(a, self, target, nowMS, 367102)
	if self.Alive && self.Generation == proj.SourceGeneration {
		rem := max64(0, self.CooldownEnd(10)-nowMS)
		self.SetCooldown(10, t.skill(10, self, nowMS), nowMS+pycompat.Round(float64(rem)*0.85))
		t.emitCD(a, self, 10, false, nowMS)
	}
}

func (t *HadesBehavior) endReturn(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	t.ready, t.vanish = nil, nil
	removeBuffIDs(a, self, nowMS, 367303)
	self.SyncSpeed(a, nowMS)
}

func (t *HadesBehavior) Interrupt(a *arena.Arena, self *arena.TankActor, _ string, nowMS int64) {
	if !self.Alive {
		t.endReturn(a, self, nowMS)
	}
}

func (t *HadesBehavior) stepDomain(a *arena.Arena, ownerID int, cast *hadesCast, nowMS int64) {
	cur, ok := a.Actor(ownerID)
	if !ok {
		return
	}
	rem := cast.end.AtMS - nowMS
	if rem <= 0 {
		delete(t.domains, cast.id)
		a.RemoveObject(cast.id, false)
		return
	}
	dur := min64(300, rem)
	for _, tgt := range areaEnemyTargets(a, cur, cast.pos, -1, nowMS) {
		pos := tgt.PositionAt(nowMS)
		dist := geometry.Dist(pos, cast.pos)
		if tgt.ID == cast.targetID && tgt.Generation == cast.targetGeneration {
			if dist > 264 {
				cast.escaped = true
			}
			if cast.escaped {
				applyBuffDur(a, cur, tgt, 367321, dur, nowMS)
			}
		} else if dist <= 264 && !tgt.CCImmune(a, false, nowMS) {
			for _, tmpl := range []int{367308, 367309, 367313} {
				applyBuffDur(a, cur, tgt, tmpl, dur, nowMS)
			}
			origin := ptFromInt(tgt.PrepareDisplacement(a, nowMS, true, false))
			d := geometry.Dist(origin, cast.pos)
			spd := float64(pycompat.Round(float64(rowInt(tgt.Stats, "iSpeed", 180)) * 1.5))
			dir := origin
			if d == 0 {
				dir = geometry.Point{X: origin.X + 1, Y: origin.Y}
			}
			end := aimedPoint(cast.pos, dir, d+spd*float64(min64(250, rem))/1000.0, true)
			el := tgt.SetMotion(a, origin, end, spd, 8, 1, nowMS)
			tgt.ForcedUntil.Set(nowMS + el)
			if tgt.Motion != nil {
				destInt := intPoint(tgt.Motion.Dest)
				a.QueueSceneUpdate().Moves = append(a.QueueSceneUpdate().Moves, arena.MoveEvent{
					Owner:     uint32(tgt.ID),
					X:         int16(destInt.X),
					Y:         int16(destInt.Y),
					Speed:     int16(spd),
					Direction: 8,
					Kind:      1,
				})
			}
		}
	}
	if cur.Alive && cur.Generation == cast.generation && geometry.Dist(cur.PositionAt(nowMS), cast.pos) <= 264 {
		applyBuffDur(a, cur, cur, 367310, dur, nowMS)
	}
	a.Queue(min64(nowMS+250, cast.end.AtMS), func(ar *arena.Arena, dueMS int64) {
		t.stepDomain(ar, ownerID, cast, dueMS)
	})
}

func (t *HadesBehavior) Cast(a *arena.Arena, self *arena.TankActor, req arena.CastRequest, nowMS int64) bool {
	slot := req.Slot
	if _, ok := hadesSlots[slot]; !ok || self.Blocked(a, "attack", nowMS) || self.SkillSealed(a, slot, nowMS) || nowMS < self.CooldownEnd(slot) {
		return false
	}
	start := ptFromInt(req.Start)
	dest := ptFromInt(req.Dest)
	if (slot == 0 || slot == 1) && start == dest {
		return false
	}
	var target *arena.TankActor
	if slot == 2 {
		target = findTargetActor(a, self, req.TargetID, -1, nowMS)
		if target == nil || geometry.Dist(start, target.PositionAt(nowMS)) > 480 || !a.TeamVisible(self, target, nowMS) {
			return false
		}
	}
	skill := t.skill(slot, self, nowMS)
	power := self.CombatStat(a, "iEgAtk", nowMS)
	baseCD := map[int]int64{0: self.FireIntervalMS(a, nowMS), 1: 6000, 2: 25000, 10: 6000}[slot]
	self.SetCooldown(slot, skill, nowMS+self.SkillCooldown(a, baseCD, slot))
	if slot == 0 && !t.melee {
		self.Shoot(a, dest, arena.ShootOptions{
			SkillTemplate: skill,
			School:        combatmath.SchoolEnergy,
			Basic:         true,
			Raw:           power,
			Start:         &start,
		}, nowMS)
		if a.ActiveCaster != self {
			t.emitCD(a, self, 0, false, nowMS)
		}
		return true
	}
	emitSkillScene(a, self, skill, start, dest, 0)
	if slot == 10 {
		t.switchForm(a, self, nowMS)
		if a.ActiveCaster != self {
			t.emitCD(a, self, 10, false, nowMS)
		}
		return true
	}
	ownerID := self.ID
	if slot == 2 {
		self.Position = intPoint(start)
		self.Motion = nil
		cast := &hadesCast{
			start:            start,
			power:            power,
			generation:       self.Generation,
			targetID:         target.ID,
			targetGeneration: target.Generation,
		}
		a.RegisterDeadline(&cast.end)
		t.ready = cast
		applyBuffIDs(a, self, target, nowMS, 367301, 367306, 367307)
		a.Queue(nowMS+10, func(ar *arena.Arena, dueMS int64) {
			cur, ok := ar.Actor(ownerID)
			if !ok || t.ready != cast || !cur.Alive {
				return
			}
			t.ready = nil
			t.vanish = cast
			id := ar.AddObject(367302, cur.Camp, cur.ID, intPoint(cast.start))
			ar.Queue(dueMS+1000, func(a2 *arena.Arena, _ int64) {
				a2.RemoveObject(id, false)
			})
			applyBuffIDs(ar, cur, cur, dueMS, 367303)
			cur.SyncSpeed(ar, dueMS)
			ar.Queue(dueMS+1000, func(a2 *arena.Arena, aMS int64) {
				c2, ok2 := a2.Actor(ownerID)
				if !ok2 || t.vanish != cast || !c2.Alive {
					return
				}
				t.endReturn(a2, c2, aMS)
				tgt, okT := a2.Actor(cast.targetID)
				if !okT || !tgt.Alive || tgt.Generation != cast.targetGeneration {
					return
				}
				pos := c2.BlinkDestination(a2, cast.start, tgt.PositionAt(aMS), aMS)
				c2.Position = pos
				c2.Motion = nil
				c2.ForcedUntil.Set(aMS)
				a2.QueueSceneUpdate().Moves = append(a2.QueueSceneUpdate().Moves, arena.MoveEvent{
					Owner:     uint32(c2.ID),
					X:         int16(pos.X),
					Y:         int16(pos.Y),
					Speed:     0,
					Direction: 8,
					Kind:      5,
				})
				applyBuffIDs(a2, c2, tgt, aMS, 367311)
				for _, en := range areaEnemyTargets(a2, c2, ptFromInt(pos), -1, aMS) {
					if geometry.Dist(ptFromInt(pos), en.PositionAt(aMS)) > 264 {
						continue
					}
					dealSchoolDamage(a2, c2, en, decMulStr(a2.DecCtx, cast.power, "2.23"), combatmath.SchoolEnergy, 367301, aMS)
					if a2.Finished() {
						return
					}
				}
				dID := a2.AddObject(367312, c2.Camp, c2.ID, pos)
				cast.id = dID
				cast.pos = ptFromInt(pos)
				cast.end.Set(aMS + 4000)
				t.domains[dID] = cast
				t.stepDomain(a2, ownerID, cast, aMS)
			})
		})
		self.SyncSpeed(a, nowMS)
		if a.ActiveCaster != self {
			t.emitCD(a, self, 2, false, nowMS)
		}
		return true
	}
	enh := t.melee && self.HasBuff(367602, nowMS)
	lostAny := false
	for _, en := range areaEnemyTargets(a, self, start, -1, nowMS) {
		pos := en.PositionAt(nowMS)
		if slot == 0 {
			if !inCone(pos, start, dest, 168, 180) {
				continue
			}
			marked := false
			for tmpl := 367203; tmpl <= 367206; tmpl++ {
				if en.HasBuff(tmpl, nowMS) && en.BuffSource(tmpl) == self.ID {
					marked = true
					break
				}
			}
			raw := power
			if marked {
				raw = decMulStr(a.DecCtx, power, "1.5")
			}
			ls := pycompat.MustDecimal("0.3")
			if enh {
				ls = pycompat.MustDecimal("1.8")
			}
			_, _ = self.Damage(a, en, raw, arena.DamageOptions{
				School:    combatmath.SchoolEnergy,
				Basic:     true,
				SkillID:   skill,
				Lifesteal: ls,
			}, nowMS)
			applyBuffIDs(a, self, en, nowMS, 367120)
		} else {
			if t.melee {
				if geometry.Dist(pos, start) > 192 {
					continue
				}
			} else if !inCone(pos, start, dest, 480, 45) {
				continue
			}
			mult := "1.32"
			if t.melee {
				mult = "1.67"
			}
			out := dealSchoolDamage(a, self, en, decMulStr(a.DecCtx, power, mult), combatmath.SchoolEnergy, skill, nowMS)
			if out.Applied && out.Result.HPLoss != nil && out.Result.HPLoss.Sign() > 0 {
				lostAny = true
			}
			if !t.melee {
				applyBuffDur(a, self, en, 367202, 2000, nowMS)
				applyBuffIDs(a, self, en, nowMS, 367203, 367204, 367205, 367206)
			}
		}
	}
	if slot == 0 {
		tmpl := 367113
		if enh {
			tmpl = 367124
		}
		if self.HasBuff(tmpl, nowMS) {
			self.RemoveBuffByTemplate(a, tmpl, nowMS)
		} else {
			applyBuffIDs(a, self, self, nowMS, tmpl)
		}
		t.emitCD(a, self, 0, true, nowMS)
	} else {
		idx := 0
		if t.melee {
			idx = 1
		}
		if end := self.CooldownEnd(1); end > 0 {
			t.eBanks[idx].Set(end)
		} else {
			t.eBanks[idx].Clear()
		}
		if t.melee && lostAny {
			applyBuffIDs(a, self, self, nowMS, 367602, 367603)
			t.emitCD(a, self, 0, true, nowMS)
		}
	}
	if a.ActiveCaster != self {
		t.emitCD(a, self, slot, false, nowMS)
	}
	return true
}
