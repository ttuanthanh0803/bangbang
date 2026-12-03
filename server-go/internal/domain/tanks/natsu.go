package tanks

import (
	"math"

	"github.com/cockroachdb/apd/v3"

	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/combatmath"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/gamedata"
)

var (
	natsuSlots     = map[int]int{0: 365100, 1: 365201, 2: 365401, 10: 365301}
	natsuStages    = [][2]int{{365102, 365103}, {365104, 365105}, {365106, 365107}}
	natsuAuraBuffs = []int{365402, 365403, 365404, 365405, 365406, 365407}
)

type natsuReady struct {
	skill      int
	dest       geometry.Point
	power      *apd.Decimal
	generation int
	enhanced   bool
}

type natsuDash struct {
	power      *apd.Decimal
	generation int
	enhanced   bool
	buff       int
}

type natsuAura struct {
	power      *apd.Decimal
	generation int
	end        arena.Deadline
}

// NatsuBehavior ports server/domain/actions/natsu_actions.py (10000090).
type NatsuBehavior struct {
	arena.BaseBehavior
	powerStacks int
	ready       *natsuReady
	dash        *natsuDash
	aura        *natsuAura
}

func newNatsuBehavior(_ *gamedata.Catalog) *NatsuBehavior {
	return &NatsuBehavior{}
}

func (n *NatsuBehavior) slotSkill(self *arena.TankActor, slot int, nowMS int64) int {
	if slot == 1 && self.HasBuff(365405, nowMS) {
		return 365501
	}
	if slot == 10 && self.HasBuff(365406, nowMS) {
		return 365601
	}
	return natsuSlots[slot]
}

func (n *NatsuBehavior) HandlesSlot0Cast() bool {
	return true
}

func (n *NatsuBehavior) IsReady() bool {
	return n.ready != nil
}

func (n *NatsuBehavior) syncCooldownSlots(self *arena.TankActor) {
	if self == nil || self.Cooldowns == nil {
		return
	}
	for _, slot := range []int{0, 1, 2, 10} {
		skillID := natsuSlots[slot]
		cs, ok := self.Cooldowns.Get(slot)
		if !ok {
			self.Cooldowns.Set(slot, &arena.CooldownSlot{Slot: slot, SkillID: skillID})
		} else if cs.SkillID == 0 {
			cs.SkillID = skillID
		}
	}
}

func (n *NatsuBehavior) emitCD(a *arena.Arena, self *arena.TankActor, slot int, changed bool, nowMS int64) {
	emitCooldownSlot(a, self, n.slotSkill(self, slot, nowMS), slot, -1, self.CooldownEnd(slot), 0, changed)
}

func (n *NatsuBehavior) CooldownPacket(_ *arena.Arena, self *arena.TankActor, slot int, nowMS int64) *arena.Packet {
	if _, ok := natsuSlots[slot]; !ok {
		return nil
	}
	pkt := arena.EncodeCooldown(uint32(n.slotSkill(self, slot, nowMS)), uint8(slot), -1, uint64(self.CooldownEnd(slot)), 0, uint32(self.ID))
	return &pkt
}

func (n *NatsuBehavior) emitSlots(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	for _, sl := range []int{1, 10} {
		n.emitCD(a, self, sl, true, nowMS)
		n.emitCD(a, self, sl, false, nowMS)
	}
}

func (n *NatsuBehavior) OnSpawn(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	n.syncCooldownSlots(self)
	self.ApplyBuff(a, arena.BuffSpec{TemplateID: 365101, SourceID: self.ID}, nowMS)
	n.emitSlots(a, self, nowMS)
}

func (n *NatsuBehavior) OnDeath(_ *arena.Arena, _ *arena.TankActor, _ *arena.TankActor, _ int64) {
	n.powerStacks = 0
	n.aura = nil
}

func (n *NatsuBehavior) Blocked(_ *arena.Arena, _ *arena.TankActor, _ string, _ int64) bool {
	return n.ready != nil || n.dash != nil
}

func (n *NatsuBehavior) SpeedOverride(_ *arena.Arena, _ *arena.TankActor, _ int64) (float64, bool) {
	if n.ready != nil || n.dash != nil {
		return 0, true
	}
	return 0, false
}

func (n *NatsuBehavior) RemoveBuff(a *arena.Arena, self *arena.TankActor, buff *arena.BuffInstance, nowMS int64) {
	if buff != nil && (buff.TemplateID == 365405 || buff.TemplateID == 365406) {
		sl := 1
		if buff.TemplateID == 365406 {
			sl = 10
		}
		n.emitCD(a, self, sl, true, nowMS)
		n.emitCD(a, self, sl, false, nowMS)
	}
}

// ShiftDeadlines shifts active Natsu deadlines on Arena.ShiftAll.
func (n *NatsuBehavior) ShiftDeadlines(deltaMS int64) {
	if n.aura != nil {
		n.aura.end.Shift(deltaMS)
	}
}

func (n *NatsuBehavior) passive(a *arena.Arena, self *arena.TankActor, slot int, nowMS int64) {
	for _, st := range natsuStages {
		for _, tmpl := range st {
			for _, b := range self.Buffs.ValuesView() {
				if b.TemplateID == tmpl {
					self.RemoveBuff(a, b.InstID, nowMS)
					break
				}
			}
		}
	}
	if n.powerStacks == 3 {
		n.powerStacks = 0
		self.RemoveBuffByTemplate(a, 365108, nowMS)
		self.SetCooldown(slot, n.slotSkill(self, slot, nowMS), max64(nowMS, self.CooldownEnd(slot)-6000))
		applyBuffIDs(a, self, self, nowMS, 365109, 365110)
	} else {
		n.powerStacks++
		st := natsuStages[n.powerStacks-1]
		applyBuffIDs(a, self, self, nowMS, st[0], st[1])
		if n.powerStacks == 3 {
			applyBuffIDs(a, self, self, nowMS, 365108)
		}
	}
}

func (n *NatsuBehavior) Interrupt(a *arena.Arena, self *arena.TankActor, _ string, nowMS int64) {
	if n.ready != nil {
		a.EmitPacket(arena.EncodeInterrupt(uint32(self.ID), uint32(n.ready.skill)))
		n.ready = nil
	}
	if n.dash != nil {
		tmpl := n.dash.buff
		n.dash = nil
		self.Position = intPoint(self.PositionAt(nowMS))
		self.Motion = nil
		self.ForcedUntil.Set(nowMS)
		self.RemoveBuffByTemplate(a, tmpl, nowMS)
	}
	self.SyncSpeed(a, nowMS)
}

func (n *NatsuBehavior) Cast(a *arena.Arena, self *arena.TankActor, req arena.CastRequest, nowMS int64) bool {
	slot := req.Slot
	if _, ok := natsuSlots[slot]; !ok || self.Blocked(a, "attack", nowMS) || self.SkillSealed(a, slot, nowMS) || self.CooldownEnd(slot) > nowMS {
		return false
	}
	start := ptFromInt(req.Start)
	dest := ptFromInt(req.Dest)
	if slot != 2 && (!a.Map.Inside(dest) || start == dest) {
		return false
	}
	power := self.CombatStat(a, "iEgAtk", nowMS)
	skill := n.slotSkill(self, slot, nowMS)
	enhanced := skill == 365501 || skill == 365601
	var baseCD int64
	switch slot {
	case 0:
		baseCD = self.FireIntervalMS(a, nowMS)
	case 1:
		baseCD = 6000
	case 2:
		baseCD = 25000
	case 10:
		baseCD = 8000
	}
	self.SetCooldown(slot, skill, nowMS+self.SkillCooldown(a, baseCD, slot))
	if slot != 0 {
		n.passive(a, self, slot, nowMS)
	}
	switch slot {
	case 0:
		self.Shoot(a, dest, arena.ShootOptions{
			SkillTemplate: skill,
			School:        combatmath.SchoolEnergy,
			Basic:         true,
			Raw:           power,
			Start:         &start,
			Power:         power,
		}, nowMS)
	case 1:
		cast := &natsuReady{skill: skill, dest: dest, power: power, generation: self.Generation, enhanced: enhanced}
		n.ready = cast
		hadMotion := self.Motion != nil
		body := self.PrepareDisplacement(a, nowMS, false, false)
		if !(hadMotion && self.Motion == nil) {
			body = req.Start
		}
		self.Position = body
		self.Motion = nil
		ownerID := self.ID
		a.Queue(nowMS+100, func(ar *arena.Arena, dueMS int64) {
			cur, ok := ar.Actor(ownerID)
			if !ok || n.ready != cast || !cur.Alive || cur.Generation != cast.generation {
				return
			}
			n.ready = nil
			cur.SyncSpeed(ar, dueMS)
			center := cur.PositionAt(dueMS)
			emitSkillScene(ar, cur, cast.skill, center, cast.dest, 0)
			radius := 480.0
			if cast.enhanced {
				radius = 528.0
			}
			length := geometry.Dist(center, cast.dest)
			if length == 0 {
				return
			}
			dx, dy := (cast.dest.X-center.X)/length, (cast.dest.Y-center.Y)/length
			cos225 := math.Cos(22.5 * math.Pi / 180.0)
			for _, tgt := range areaEnemyTargets(ar, cur, center, radius+36, dueMS) {
				pos := tgt.PositionAt(dueMS)
				rx, ry := pos.X-center.X, pos.Y-center.Y
				along := rx*dx + ry*dy
				across := math.Abs(rx*dy - ry*dx)
				var hit bool
				if cast.enhanced {
					d := geometry.Dist(center, pos)
					hit = d <= 528 && along >= d*cos225
				} else {
					hit = along >= 0 && along <= 480 && across <= 48+36
				}
				if !hit {
					continue
				}
				mult := "1.28"
				var steal *apd.Decimal
				if cast.enhanced {
					mult = "1.66"
					steal = pycompatZeroOrStr("0.3")
				}
				_, _ = cur.Damage(ar, tgt, decMulStr(ar.DecCtx, cast.power, mult), arena.DamageOptions{
					School:    combatmath.SchoolEnergy,
					Lifesteal: steal,
				}, dueMS)
				applyBuffIDs(ar, cur, tgt, dueMS, 365202)
				if cast.enhanced {
					applyBuffIDs(ar, cur, tgt, dueMS, 365503)
				}
			}
		})
		emitSkillReadyScene(a, self, skill, start, dest, 0)
		self.SyncSpeed(a, nowMS)
	case 10:
		if d := geometry.Dist(start, dest); d > 336 {
			dest = geometry.PointAt(start, dest, 336.0/d)
		}
		hadMotion := self.Motion != nil
		stoppedBody := self.PrepareDisplacement(a, nowMS, false, false)
		body := start
		if hadMotion && self.Motion == nil {
			body = ptFromInt(stoppedBody)
		}
		dur := self.SetMotion(a, body, dest, 600, 8, 3, nowMS)
		self.ForcedUntil.Set(nowMS + dur)
		buffID := 365301
		if enhanced {
			buffID = 365601
		}
		dash := &natsuDash{power: power, generation: self.Generation, enhanced: enhanced, buff: buffID}
		n.dash = dash
		ownerID := self.ID
		a.Queue(nowMS+dur, func(ar *arena.Arena, dueMS int64) {
			cur, ok := ar.Actor(ownerID)
			if !ok || n.dash != dash || !cur.Alive || cur.Generation != dash.generation {
				return
			}
			n.dash = nil
			center := cur.PositionAt(dueMS)
			cur.Position = intPoint(center)
			cur.Motion = nil
			cur.ForcedUntil.Set(dueMS)
			cur.RemoveBuffByTemplate(ar, dash.buff, dueMS)
			cur.SyncSpeed(ar, dueMS)
			rad := 192.0
			if dash.enhanced {
				rad = 240.0
			}
			type tgtMissing struct {
				tgt     *arena.TankActor
				missing *apd.Decimal
			}
			var targets []tgtMissing
			for _, tgt := range areaEnemyTargets(ar, cur, center, rad, dueMS) {
				targets = append(targets, tgtMissing{tgt: tgt, missing: decSub(ar.DecCtx, tgt.MaxHP, tgt.HP)})
			}
			for _, tm := range targets {
				mult := "1.76"
				var steal *apd.Decimal
				if dash.enhanced {
					mult = "2.29"
					steal = pycompatZeroOrStr("0.3")
				}
				_, _ = cur.Damage(ar, tm.tgt, decMulStr(ar.DecCtx, dash.power, mult), arena.DamageOptions{
					School:    combatmath.SchoolEnergy,
					Lifesteal: steal,
				}, dueMS)
				if dash.enhanced && tm.tgt.Alive {
					dealSchoolDamage(ar, cur, tm.tgt, decMulStr(ar.DecCtx, tm.missing, "0.06"), combatmath.SchoolTrue, 365601, dueMS)
				}
			}
			if dash.enhanced {
				applyBuffIDs(ar, cur, cur, dueMS, 365604, 365303)
			} else {
				applyBuffIDs(ar, cur, cur, dueMS, 365303, 365304, 365305)
			}
		})
		applyBuffDur(a, self, self, buffID, dur, nowMS)
		finalDest := intPoint(dest)
		if self.Motion != nil {
			finalDest = intPoint(self.Motion.Dest)
		}
		a.QueueSceneUpdate().Moves = append(a.QueueSceneUpdate().Moves, arena.MoveEvent{
			Owner:     uint32(self.ID),
			X:         int16(finalDest.X),
			Y:         int16(finalDest.Y),
			Speed:     600,
			Direction: 8,
			Kind:      3,
		})
		self.SyncSpeed(a, nowMS)
	case 2:
		aura := &natsuAura{power: power, generation: self.Generation}
		aura.end.Set(nowMS + 8000)
		n.aura = aura
		applyBuffIDs(a, self, self, nowMS, natsuAuraBuffs...)
		n.emitSlots(a, self, nowMS)
		n.queueAura(a, self, aura, 1, nowMS+500)
	}
	if a.ActiveCaster != self {
		n.emitCD(a, self, slot, false, nowMS)
	}
	return true
}

func (n *NatsuBehavior) queueAura(a *arena.Arena, self *arena.TankActor, aura *natsuAura, idx int, atMS int64) {
	ownerID := self.ID
	a.Queue(atMS, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(ownerID)
		if !ok || n.aura != aura || !cur.Alive || cur.Generation != aura.generation {
			return
		}
		center := cur.PositionAt(dueMS)
		emitSkillScene(ar, cur, 365801, center, center, cur.ID)
		for _, tgt := range areaEnemyTargets(ar, cur, center, 240, dueMS) {
			mult := "0.5"
			if geometry.Dist(center, tgt.PositionAt(dueMS)) <= 120 {
				mult = "0.75"
			}
			_, _ = cur.Damage(ar, tgt, decMulStr(ar.DecCtx, aura.power, mult), arena.DamageOptions{
				School:   combatmath.SchoolEnergy,
				Periodic: true,
			}, dueMS)
		}
		_, _ = cur.RestoreHP(ar, decMulStr(ar.DecCtx, decSub(ar.DecCtx, cur.MaxHP, cur.HP), "0.03"), cur, dueMS)
		if idx == 16 {
			n.aura = nil
		} else {
			n.queueAura(ar, cur, aura, idx+1, dueMS+500)
		}
	})
}
