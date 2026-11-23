package tanks

import (
	"strconv"

	"github.com/cockroachdb/apd/v3"

	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/combatmath"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/gamedata"
	"github.com/bangbang/server-go/internal/pycompat"
)

var falconSlots = map[int]int{0: 379100, 1: 379201, 2: 379301, 10: 379401}

type falconMark struct {
	targetGen int
	gen       int
	power     *apd.Decimal
	version   int
	index     int
	end       arena.Deadline
}

// FalconBehavior ports server/domain/actions/falcon_actions.py (10000104).
type FalconBehavior struct {
	arena.BaseBehavior
	enhanced       int
	precisionCount int
	reloadGen      int
	reloading      bool
	dashing        bool
	dashGen        int
	marks          map[int]*falconMark
}

func newFalconBehavior(_ *gamedata.Catalog) *FalconBehavior {
	return &FalconBehavior{marks: make(map[int]*falconMark)}
}

func (f *FalconBehavior) emitCD(a *arena.Arena, self *arena.TankActor, slot int, changed bool) {
	skill := falconSlots[slot]
	if slot == 0 && f.enhanced > 0 {
		skill = 379211
	}
	emitCooldownSlot(a, self, skill, slot, -1, self.CooldownEnd(slot), 0, changed)
}

func (f *FalconBehavior) CooldownPacket(_ *arena.Arena, self *arena.TankActor, slot int, _ int64) *arena.Packet {
	skill, ok := falconSlots[slot]
	if !ok {
		return nil
	}
	if slot == 0 && f.enhanced > 0 {
		skill = 379211
	}
	pkt := arena.EncodeCooldown(uint32(skill), uint8(slot), -1, uint64(self.CooldownEnd(slot)), 0, uint32(self.ID))
	return &pkt
}

func (f *FalconBehavior) OnSpawn(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	if self.MaxMP == 0 {
		self.MaxMP = rowInt(self.Stats, "iMp", 0)
	}
	self.MP = self.MaxMP
	f.reloading = false
	f.dashing = false
	f.enhanced = 0
	f.precisionCount = 0
	for t := 379101; t <= 379106; t++ {
		applyBuffIDs(a, self, self, nowMS, t)
	}
	f.emitCD(a, self, 0, true)
	a.QueueSceneUpdate().MP = append(a.QueueSceneUpdate().MP, arena.ValueEvent{
		Owner: uint32(self.ID),
		Value: int32(self.MP),
	})
}

func (f *FalconBehavior) AttrBonus(a *arena.Arena, self *arena.TankActor, attr int, _ int64) *apd.Decimal {
	if attr == 5 || attr == 28 {
		var frac apd.Decimal
		_ = a.DecCtx.Quo(&frac, self.HP, self.MaxHP)
		return decMulStr(a.DecCtx, decSub(a.DecCtx, pycompat.DecimalFromInt(1), &frac), "0.5")
	}
	return nil
}

func (f *FalconBehavior) startReload(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	if f.reloading || !self.Alive || self.MP >= 10 {
		return
	}
	f.reloading = true
	f.reloadGen++
	rg := f.reloadGen
	ownerID := self.ID
	a.Queue(nowMS+1000, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(ownerID)
		if !ok || !f.reloading || f.reloadGen != rg || !cur.Alive {
			return
		}
		f.reloading = false
		if !cur.InStasis(dueMS) {
			cur.AddMP(ar, 100, false)
		}
		cur.RemoveBuffByTemplate(ar, 379114, dueMS)
	})
	applyBuffIDs(a, self, self, nowMS, 379114)
}

func (f *FalconBehavior) Interrupt(a *arena.Arena, self *arena.TankActor, _ string, nowMS int64) {
	if !f.dashing {
		return
	}
	f.dashing = false
	f.dashGen++
	self.PrepareDisplacement(a, nowMS, false, true)
	removeBuffIDs(a, self, nowMS, 379202, 379207)
}

func (f *FalconBehavior) Update(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	f.startReload(a, self, nowMS)
}

func (f *FalconBehavior) precision(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	if f.precisionCount > 0 {
		buff := []int{379111, 379121, 379122}[f.precisionCount-1]
		if !self.HasBuff(buff, nowMS) {
			f.precisionCount = 0
		}
	}
	removeBuffIDs(a, self, nowMS, 379111, 379121, 379122)
	f.precisionCount++
	if f.precisionCount == 4 {
		f.precisionCount = 0
		applyBuffIDs(a, self, self, nowMS, 379113)
	} else {
		applyBuffIDs(a, self, self, nowMS, []int{379111, 379121, 379122}[f.precisionCount-1])
	}
}

func (f *FalconBehavior) OnBulletHit(a *arena.Arena, self, target *arena.TankActor, proj *arena.FlightProjectile, _ arena.HitOutcome, nowMS int64) {
	current := self.Alive && proj.SourceGeneration == self.Generation
	if proj.SkillTemplate == 379301 {
		applyBuffIDs(a, self, target, nowMS, 379302, 379303)
		if target.HasBuff(379302, nowMS) && target.BuffSource(379302) == self.ID &&
			target.HasBuff(379303, nowMS) && target.BuffSource(379303) == self.ID {
			mk := &falconMark{
				targetGen: target.Generation,
				gen:       proj.SourceGeneration,
				power:     proj.Power,
				version:   target.BuffVersion(379302),
			}
			mk.end.Set(nowMS + 4000)
			a.RegisterDeadline(&mk.end)
			f.marks[target.ID] = mk
		}
		return
	}
	if !proj.Basic {
		return
	}
	if current {
		f.precision(a, self, nowMS)
	}
	if proj.SkillTemplate == 379211 && a.RNG.Float64() < 0.25 {
		applyBuffIDs(a, self, target, nowMS, 379212)
	}
	mark, ok := f.marks[target.ID]
	if ok && target.Alive && mark.targetGen == target.Generation && mark.end.AtMS > nowMS &&
		target.HasBuff(379302, nowMS) && target.BuffVersion(379302) == mark.version &&
		mark.index < 4 && proj.SourceGeneration == mark.gen {
		idx := mark.index
		mark.index++
		pos := target.PositionAt(nowMS)
		objID := a.AddObject(379321+idx, self.Camp, self.ID, intPoint(pos))
		ownerID := self.ID
		a.Queue(nowMS+400, func(ar *arena.Arena, dueMS int64) {
			ar.RemoveObject(objID, false)
			cur, ok := ar.Actor(ownerID)
			if !ok {
				return
			}
			for _, tgt := range areaEnemyTargets(ar, cur, pos, 192, dueMS) {
				dist := geometry.Dist(pos, tgt.PositionAt(dueMS))
				mult1 := 0.75 + 0.25*float64(idx)
				mult2 := 1.0 - 0.5*dist/192.0
				m1, _, _ := apd.NewFromString(strconv.FormatFloat(mult1, 'f', -1, 64))
				m2, _, _ := apd.NewFromString(strconv.FormatFloat(mult2, 'f', -1, 64))
				raw := decMul(ar.DecCtx, decMul(ar.DecCtx, mark.power, m1), m2)
				dealSchoolDamage(ar, cur, tgt, raw, combatmath.SchoolEnergy, 379301, dueMS)
			}
		})
		rmTmpl := 379303
		if idx > 0 {
			rmTmpl = 379310 + idx
		}
		target.RemoveBuffByTemplate(a, rmTmpl, nowMS)
		if idx < 3 {
			applyBuffDur(a, self, target, 379311+idx, mark.end.AtMS-nowMS, nowMS)
		}
	}
}

func (f *FalconBehavior) OnTargetDeath(_ *arena.Arena, _ *arena.TankActor, victim *arena.TankActor, _ int64) {
	delete(f.marks, victim.ID)
}

func (f *FalconBehavior) radarPulse(a *arena.Arena, self *arena.TankActor, pos geometry.Point, nowMS int64) {
	for _, tgt := range areaEnemyTargets(a, self, pos, 192, nowMS) {
		applyBuffIDs(a, self, tgt, nowMS, 379411, 379412)
	}
}

func (f *FalconBehavior) Cast(a *arena.Arena, self *arena.TankActor, req arena.CastRequest, nowMS int64) bool {
	slot := req.Slot
	skillID, ok := falconSlots[slot]
	if !ok || self.Blocked(a, "attack", nowMS) || self.SkillSealed(a, slot, nowMS) || self.CooldownEnd(slot) > nowMS {
		return false
	}
	start := ptFromInt(req.Start)
	dest := ptFromInt(req.Dest)
	if !a.Map.Inside(dest) || (slot != 10 && start == dest) || (slot == 10 && geometry.Dist(start, dest) > 600) {
		return false
	}
	if slot == 0 && self.MP < 10 {
		f.startReload(a, self, nowMS)
		return true
	}
	power := self.CombatStat(a, "iEgAtk", nowMS)
	baseCD := map[int]int64{0: self.FireIntervalMS(a, nowMS), 1: 6000, 2: 25000, 10: 8000}[slot]
	self.SetCooldown(slot, skillID, nowMS+skillCooldown(a, baseCD))
	switch slot {
	case 0:
		enh := f.enhanced > 0
		steal := self.AttrBonus(a, []int{28}, nowMS)
		if enh {
			if steal == nil {
				steal = pycompat.MustDecimal("0.5")
			} else {
				steal = decAdd(a.DecCtx, steal, pycompat.MustDecimal("0.5"))
			}
		}
		tmpl := 379100
		if enh {
			tmpl = 379211
		}
		self.Shoot(a, dest, arena.ShootOptions{
			SkillTemplate:   tmpl,
			School:          combatmath.SchoolEnergy,
			Basic:           true,
			Raw:             power,
			Start:           &start,
			SpeedMultiplier: 1.5,
			Lifesteal:       steal,
			Power:           power,
		}, nowMS)
		if !self.InStasis(nowMS) {
			self.AddMP(a, -10, false)
		}
		if enh {
			f.enhanced--
			if f.enhanced == 0 {
				removeBuffIDs(a, self, nowMS, 379203, 379204)
				f.emitCD(a, self, 0, true)
			}
		}
		f.startReload(a, self, nowMS)
	case 1:
		dashDest := clampDistDest(start, dest, 336)
		body := ptFromInt(self.PrepareDisplacement(a, nowMS, false, false))
		dur := self.SetMotion(a, body, dashDest, 720, 0, 4, nowMS)
		self.ForcedUntil.Set(nowMS + dur)
		f.dashing = true
		f.dashGen++
		dg := f.dashGen
		ownerID := self.ID
		a.Queue(nowMS+450, func(ar *arena.Arena, dueMS int64) {
			cur, ok := ar.Actor(ownerID)
			if !ok || !f.dashing || f.dashGen != dg || !cur.Alive {
				return
			}
			f.dashing = false
			f.reloading = false
			f.reloadGen++
			f.enhanced = 5
			if !cur.InStasis(dueMS) {
				cur.AddMP(ar, 100, false)
			}
			cur.RemoveBuffByTemplate(ar, 379114, dueMS)
			applyBuffIDs(ar, cur, cur, dueMS, 379203, 379204, 379206)
			f.emitCD(ar, cur, 0, true)
			f.emitCD(ar, cur, 0, false)
			cur.SyncSpeed(ar, dueMS)
		})
		applyBuffIDs(a, self, self, nowMS, 379202, 379207)
		finalDest := intPoint(dashDest)
		if self.Motion != nil {
			finalDest = intPoint(self.Motion.Dest)
		}
		emitSkillScene(a, self, 379201, start, ptFromInt(finalDest), 0)
		emitMoveScene(a, self, finalDest, 720, 4)
	case 2:
		self.Shoot(a, dest, arena.ShootOptions{
			SkillTemplate: 379301,
			School:        combatmath.SchoolEnergy,
			Raw:           decMulStr(a.DecCtx, power, "1.57"),
			Start:         &start,
			ThroughWalls:  true,
			Power:         power,
		}, nowMS)
	case 10:
		objID := a.AddObject(379402, self.Camp, self.ID, intPoint(dest))
		endMS := nowMS + 5000
		emitSkillScene(a, self, 379401, start, dest, 0)
		f.radarPulse(a, self, dest, nowMS)
		f.queueRadar(a, self.ID, objID, dest, endMS, nowMS+250)
	}
	f.emitCD(a, self, slot, false)
	return true
}

func (f *FalconBehavior) queueRadar(a *arena.Arena, ownerID int, objID uint32, pos geometry.Point, endMS, atMS int64) {
	a.Queue(atMS, func(ar *arena.Arena, dueMS int64) {
		if cur, ok := ar.Actor(ownerID); ok {
			f.radarPulse(ar, cur, pos, dueMS)
		}
		if dueMS < endMS {
			f.queueRadar(ar, ownerID, objID, pos, endMS, min64(dueMS+250, endMS))
		} else {
			ar.RemoveObject(objID, false)
		}
	})
}
