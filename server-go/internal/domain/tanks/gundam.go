package tanks

import (
	"math"

	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/combatmath"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/gamedata"
)

var (
	gundamSlots            = map[int]int{0: 302600, 1: 302701, 2: 302801, 10: 302901}
	gundamExtraMissileOdds = 0.25
)

// GundamBehavior ports server/domain/actions/gundam_actions.py (10000019).
type GundamBehavior struct {
	arena.BaseBehavior
	skills       map[int]gamedata.Row
	effects      map[int]gamedata.Row
	comboBuffRow gamedata.Row

	readyID     int
	castSerial  int
	comboTarget arena.ActorGenKey
	comboCount  int
	comboUntil  arena.Deadline
	borrowed    bool
}

// SetBorrowedMode enables/disables passive suppression when piloted by Kakashi's borrowed E.
func (g *GundamBehavior) SetBorrowedMode(borrowed bool) {
	g.borrowed = borrowed
}

func newGundamBehavior(cat *gamedata.Catalog) *GundamBehavior {
	skills := make(map[int]gamedata.Row, len(gundamSlots))
	for _, sid := range gundamSlots {
		skills[sid] = skillRow(cat, sid)
	}
	effects := make(map[int]gamedata.Row, 6)
	for _, eid := range []int{302600, 302611, 302701, 302801, 302902, 302911} {
		effects[eid] = effectRow(cat, eid)
	}
	return &GundamBehavior{
		skills:       skills,
		effects:      effects,
		comboBuffRow: buffRow(cat, 302601),
	}
}

func (g *GundamBehavior) HandlesSlot0Cast() bool {
	return true
}

func (g *GundamBehavior) IsReady() bool {
	return g.readyID != 0
}

func (g *GundamBehavior) CooldownPacket(_ *arena.Arena, self *arena.TankActor, slot int, _ int64) *arena.Packet {
	skillID, ok := gundamSlots[slot]
	if !ok {
		return nil
	}
	pkt := arena.EncodeCooldown(uint32(skillID), uint8(slot), -1, uint64(max64(0, self.CooldownEnd(slot))), 0, uint32(self.ID))
	return &pkt
}

func (g *GundamBehavior) syncCooldownSlots(self *arena.TankActor) {
	if self == nil || self.Cooldowns == nil {
		return
	}
	for slot, skillID := range gundamSlots {
		cs, ok := self.Cooldowns.Get(slot)
		if !ok {
			self.Cooldowns.Set(slot, &arena.CooldownSlot{Slot: slot, SkillID: skillID})
		} else if cs.SkillID == 0 {
			cs.SkillID = skillID
		}
	}
}

func (g *GundamBehavior) OnSpawn(a *arena.Arena, self *arena.TankActor, _ int64) {
	a.RegisterDeadline(&g.comboUntil)
	g.syncCooldownSlots(self)
}

func (g *GundamBehavior) Blocked(_ *arena.Arena, _ *arena.TankActor, _ string, _ int64) bool {
	return g.readyID != 0
}

func (g *GundamBehavior) OnDeath(_ *arena.Arena, _ *arena.TankActor, _ *arena.TankActor, _ int64) {
	g.readyID = 0
	g.comboTarget = arena.ActorGenKey{}
	g.comboCount = 0
	g.comboUntil.Clear()
}

func (g *GundamBehavior) Update(_ *arena.Arena, _ *arena.TankActor, nowMS int64) {
	if g.comboUntil.Active && nowMS >= g.comboUntil.AtMS {
		g.comboTarget = arena.ActorGenKey{}
		g.comboCount = 0
		g.comboUntil.Clear()
	}
}

func (g *GundamBehavior) Interrupt(a *arena.Arena, self *arena.TankActor, _ string, nowMS int64) {
	if g.readyID == 0 {
		return
	}
	g.readyID = 0
	breakCD := rowInt64(g.skills[302801], "iSkillBreakCoolTime", 10000)
	self.SetCooldown(2, 302801, nowMS+self.SkillCooldown(a, breakCD, 2))
	a.EmitPacket(arena.EncodeInterrupt(uint32(self.ID), 302801))
	emitCooldownSlot(a, self, 302801, 2, -1, self.CooldownEnd(2), 0, false)
}

func (g *GundamBehavior) OnBulletHit(a *arena.Arena, self, target *arena.TankActor, proj *arena.FlightProjectile, _ arena.HitOutcome, nowMS int64) {
	if g.borrowed {
		return
	}
	if proj.SkillTemplate == 302911 {
		target.ApplyBuff(a, arena.BuffSpec{TemplateID: 302912, SourceID: self.ID}, nowMS)
	}
	if proj.Proc || !proj.Basic || !self.Alive || proj.SourceGeneration != self.Generation || !target.Alive {
		return
	}
	key := arena.ActorGenKey{ID: target.ID, Generation: target.Generation}
	if g.comboTarget != key || !g.comboUntil.Active || nowMS >= g.comboUntil.AtMS {
		g.comboCount = 0
	}
	g.comboTarget = key
	g.comboCount++
	persist := rowInt64(g.comboBuffRow, "iPersistTime", 1000)
	g.comboUntil.Set(nowMS + persist)
	target.RemoveBuffByTemplate(a, 302601, nowMS)
	target.RemoveBuffByTemplate(a, 302602, nowMS)
	if g.comboCount == 3 {
		g.comboCount = 0
		target.ApplyBuff(a, arena.BuffSpec{TemplateID: 302612, SourceID: self.ID}, nowMS)
		dmg := decMul(a.DecCtx, proj.Power, rowDec(g.effects[302611], "fAddVal", "1.5"))
		_, _ = self.Damage(a, target, dmg, arena.DamageOptions{
			School: combatmath.SchoolEnergy,
			Basic:  true,
		}, nowMS)
	} else {
		target.ApplyBuff(a, arena.BuffSpec{TemplateID: 302600 + g.comboCount, SourceID: self.ID}, nowMS)
	}
	if target.Alive && a.RNG.Float64() < gundamExtraMissileOdds {
		start := self.PositionAt(nowMS)
		dmg := decMul(a.DecCtx, proj.Power, rowDec(g.effects[302701], "fAddVal", "0.90"))
		self.Shoot(a, target.PositionAt(nowMS), arena.ShootOptions{
			SkillTemplate: 302602,
			School:        combatmath.SchoolEnergy,
			Basic:         true,
			Target:        target,
			Proc:          true,
			Start:         &start,
			Raw:           dmg,
			Power:         proj.Power,
		}, nowMS)
	}
}

func (g *GundamBehavior) Cast(a *arena.Arena, self *arena.TankActor, req arena.CastRequest, nowMS int64) bool {
	skillID, ok := gundamSlots[req.Slot]
	if !ok {
		return false
	}
	if self.Blocked(a, "attack", nowMS) || self.CooldownEnd(req.Slot) > nowMS {
		return true
	}
	row := g.skills[skillID]
	power := self.CombatStat(a, "iEgAtk", nowMS)
	start := ptFromInt(req.Start)
	dest := ptFromInt(req.Dest)

	var homingTarget *arena.TankActor
	if req.Slot == 1 {
		target, exists := a.Actor(req.TargetID)
		if !exists || !target.Alive || target.Camp == self.Camp || target.IsUntargetable(a, nowMS) ||
			geometry.Dist(start, target.PositionAt(nowMS)) > float64(rowInt(row, "iRange", 600)) {
			return true
		}
		homingTarget = target
		dest = target.PositionAt(nowMS)
	} else if !a.Map.Inside(dest) || start == dest {
		return true
	}

	var cdMS int64
	if req.Slot == 0 {
		cdMS = self.SkillCooldown(a, self.FireIntervalMS(a, nowMS), 0)
	} else {
		defCD := map[int]int64{1: 6000, 2: 25000, 10: 8000}[req.Slot]
		cdMS = self.SkillCooldown(a, rowInt64(row, "iCoolTime", defCD), req.Slot)
	}
	self.SetCooldown(req.Slot, skillID, nowMS+cdMS)

	switch req.Slot {
	case 0:
		dmg := decMul(a.DecCtx, power, rowDec(g.effects[302600], "fAddVal", "1.5"))
		self.Shoot(a, dest, arena.ShootOptions{
			SkillTemplate:   skillID,
			School:          combatmath.SchoolEnergy,
			Basic:           true,
			SpeedMultiplier: 2,
			Start:           &start,
			Raw:             dmg,
			Power:           power,
		}, nowMS)
		if a.ActiveCaster != self {
			emitCooldownSlot(a, self, skillID, 0, -1, self.CooldownEnd(0), 0, false)
		}

	case 1:
		count := rowInt(row, "iCount", 4)
		interval := rowInt64(row, "iInterval", 500)
		selfID, selfGen := self.ID, self.Generation
		tgtID, tgtGen := homingTarget.ID, homingTarget.Generation
		dmg := decMul(a.DecCtx, power, rowDec(g.effects[302701], "fAddVal", "0.90"))
		for c := 1; c <= count; c++ {
			a.Queue(nowMS+int64(c)*interval, func(ar *arena.Arena, dueMS int64) {
				cur, ok1 := ar.Actor(selfID)
				tgt, ok2 := ar.Actor(tgtID)
				if !ok1 || !ok2 || !cur.Alive || cur.Generation != selfGen || !tgt.Alive || tgt.Generation != tgtGen {
					return
				}
				curStart := cur.PositionAt(dueMS)
				cur.Shoot(ar, tgt.PositionAt(dueMS), arena.ShootOptions{
					SkillTemplate: 302701,
					School:        combatmath.SchoolEnergy,
					Basic:         true,
					Target:        tgt,
					Start:         &curStart,
					Raw:           dmg,
					Power:         power,
				}, dueMS)
			})
		}
		a.QueueSceneUpdate().Skills = append(a.QueueSceneUpdate().Skills, arena.SkillEvent{
			Owner: uint32(self.ID), Target: uint32(homingTarget.ID), SkillID: uint32(skillID),
			SX: int16(start.X), SY: int16(start.Y), DX: int16(dest.X), DY: int16(dest.Y),
		})
		if a.ActiveCaster != self {
			emitCooldownSlot(a, self, skillID, 1, -1, self.CooldownEnd(1), 0, false)
		}

	case 10:
		dmg := decMul(a.DecCtx, power, rowDec(g.effects[302911], "fAddVal", "1.22"))
		self.Shoot(a, dest, arena.ShootOptions{
			SkillTemplate: 302911,
			School:        combatmath.SchoolEnergy,
			Basic:         true,
			Start:         &start,
			Raw:           dmg,
			Power:         power,
		}, nowMS)
		eff := g.effects[302902]
		recoilDist := float64(rowInt(eff, "nEffectValB", 300))
		aimDist := geometry.Dist(start, dest)
		end := geometry.PointAt(start, dest, -recoilDist/aimDist)
		clamped := a.Map.ClampTankPosition(end)
		end = ptFromInt(clamped)
		body := self.PrepareDisplacement(a, nowMS, false, false)
		bodyPt := ptFromInt(body)
		if wallFrac, hit := a.Map.WallContact(bodyPt, end, geometry.TankContactRadius, nil, false); hit {
			end = geometry.PointAt(bodyPt, end, math.Max(0, wallFrac-0.001))
		}
		end = roundPoint(end)
		speed := float64(rowInt(eff, "fEffectVal", 960))
		dur := self.SetMotion(a, bodyPt, end, speed, 8, 3, nowMS)
		self.ForcedUntil.Set(nowMS + dur)
		if self.Motion != nil {
			endPt := intPoint(self.Motion.Dest)
			a.QueueSceneUpdate().Moves = append(a.QueueSceneUpdate().Moves, arena.MoveEvent{
				Owner:     uint32(self.ID),
				X:         int16(endPt.X),
				Y:         int16(endPt.Y),
				Speed:     int16(speed),
				Direction: 8,
				Kind:      3,
			})
		}
		if a.ActiveCaster != self {
			emitCooldownSlot(a, self, skillID, 10, -1, self.CooldownEnd(10), 0, false)
		}

	case 2:
		g.castSerial++
		token := g.castSerial
		g.readyID = token
		body := self.PrepareDisplacement(a, nowMS, false, false)
		self.Position = body
		self.Motion = nil
		selfGen := self.Generation
		selfID := self.ID
		readyTime := rowInt64(row, "iReadyTime", 500)
		a.Queue(nowMS+readyTime, func(ar *arena.Arena, dueMS int64) {
			cur, ok := ar.Actor(selfID)
			if !ok || !cur.Alive || cur.Generation != selfGen || g.readyID != token {
				return
			}
			g.readyID = 0
			ar.QueueSceneUpdate().Skills = append(ar.QueueSceneUpdate().Skills, arena.SkillEvent{
				Owner: uint32(cur.ID), SkillID: 302801,
				SX: int16(start.X), SY: int16(start.Y), DX: int16(dest.X), DY: int16(dest.Y),
			})
			eff := g.effects[302801]
			length := float64(rowInt(eff, "iRange1", 528))
			halfW := float64(rowInt(eff, "iRange2", 72)) / 2.0
			dmg := decMul(ar.DecCtx, power, rowDec(eff, "fAddVal", "4.45"))
			for _, target := range ar.ActorsInOrder() {
				if !target.Alive || target.Camp == cur.Camp {
					continue
				}
				if stripHitCircleDistance(target.PositionAt(dueMS), start, dest, length, halfW) <= geometry.TankContactRadius {
					_, _ = cur.Damage(ar, target, dmg, arena.DamageOptions{School: combatmath.SchoolEnergy}, dueMS)
				}
			}
		})
		su := a.QueueSceneUpdate()
		su.Moves = append(su.Moves, arena.MoveEvent{
			Owner: uint32(self.ID), X: int16(start.X), Y: int16(start.Y), Speed: 0, Direction: 8, Kind: 5,
		})
		su.Skills = append(su.Skills, arena.SkillEvent{
			Owner: uint32(self.ID), SkillID: uint32(skillID),
			SX: int16(start.X), SY: int16(start.Y), DX: int16(dest.X), DY: int16(dest.Y), Ready: 1,
		})
		if a.ActiveCaster != self {
			emitCooldownSlot(a, self, skillID, 2, -1, self.CooldownEnd(2), 0, false)
		}
	}
	return true
}
