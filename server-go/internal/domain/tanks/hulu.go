package tanks

import (
	"math"

	"github.com/cockroachdb/apd/v3"

	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/combatmath"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/gamedata"
)

var huluSlots = map[int]int{0: 311100, 1: 311201, 2: 311301, 10: 311401}

type huluAreaState struct {
	id  uint32
	end arena.Deadline
}

// HuluBehavior ports server/domain/actions/hulu_actions.py (10000037).
type HuluBehavior struct {
	arena.BaseBehavior
	areas []*huluAreaState
}

func newHuluBehavior(_ *gamedata.Catalog) *HuluBehavior {
	return &HuluBehavior{}
}

func (h *HuluBehavior) ShiftDeadlines(deltaMS int64) {
	for _, area := range h.areas {
		area.end.Shift(deltaMS)
	}
}

func (h *HuluBehavior) HandlesSlot0Cast() bool {
	return true
}

func (h *HuluBehavior) syncCooldownSlots(self *arena.TankActor) {
	if self == nil || self.Cooldowns == nil {
		return
	}
	for _, slot := range []int{0, 1, 2, 10} {
		skillID := huluSlots[slot]
		cs, ok := self.Cooldowns.Get(slot)
		if !ok {
			self.Cooldowns.Set(slot, &arena.CooldownSlot{Slot: slot, SkillID: skillID})
		} else if cs.SkillID == 0 {
			cs.SkillID = skillID
		}
	}
}

func (h *HuluBehavior) CooldownPacket(_ *arena.Arena, self *arena.TankActor, slot int, _ int64) *arena.Packet {
	if sid, ok := huluSlots[slot]; ok {
		pkt := arena.EncodeCooldown(uint32(sid), uint8(slot), -1, uint64(max64(0, self.CooldownEnd(slot))), 0, uint32(self.ID))
		return &pkt
	}
	return nil
}

func (h *HuluBehavior) OnSpawn(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	h.syncCooldownSlots(self)
	self.ApplyBuff(a, arena.BuffSpec{TemplateID: 311101, SourceID: self.ID}, nowMS)
	h.queuePassive(a, self, self.Generation, nowMS+3000)
}

func (h *HuluBehavior) queuePassive(a *arena.Arena, self *arena.TankActor, gen int, atMS int64) {
	id := self.ID
	a.Queue(atMS, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(id)
		if !ok || !cur.Alive || cur.Generation != gen {
			return
		}
		h.queuePassive(ar, cur, gen, dueMS+3000)
		pos := cur.PositionAt(dueMS)
		power := cur.CombatStat(ar, "iEgAtk", dueMS)
		emitSkillScene(ar, cur, 311111, pos, pos, cur.ID)
		for _, tgt := range areaAllyTargets(ar, cur, pos, 360, true, dueMS) {
			_, _ = tgt.RestoreHP(ar, decMulStr(ar.DecCtx, power, "0.5"), tgt, dueMS)
		}
	})
}

func (h *HuluBehavior) Cast(a *arena.Arena, self *arena.TankActor, req arena.CastRequest, nowMS int64) bool {
	slot := req.Slot
	skillID, ok := huluSlots[slot]
	if !ok || self.Blocked(a, "attack", nowMS) || self.SkillSealed(a, slot, nowMS) || self.CooldownEnd(slot) > nowMS {
		return false
	}
	start := ptFromInt(req.Start)
	dest := ptFromInt(req.Dest)
	var target *arena.TankActor
	if slot == 1 {
		t, ok := a.Actor(req.TargetID)
		if !ok || !t.Alive || t.Camp != self.Camp || geometry.Dist(start, t.PositionAt(nowMS)) > 480 {
			return false
		}
		target = t
	} else {
		if !a.Map.Inside(dest) || (slot == 0 && start == dest) {
			return false
		}
		if (slot == 2 && geometry.Dist(start, dest) > 480) || (slot == 10 && geometry.Dist(start, dest) > 336) {
			return false
		}
	}
	if slot == 10 {
		clamped := intPoint(dest)
		if a.Map.ClampTankPosition(dest) != clamped {
			return false
		}
		if _, hit := a.Map.WallContact(dest, dest, 36, nil, false); hit {
			return false
		}
	}
	power := self.CombatStat(a, "iEgAtk", nowMS)
	baseCD := map[int]int64{0: self.FireIntervalMS(a, nowMS), 1: 6000, 2: 25000, 10: 8000}[slot]
	self.SetCooldown(slot, skillID, nowMS+self.SkillCooldown(a, baseCD, slot))
	if a.ActiveCaster != self {
		emitCooldownSlot(a, self, skillID, slot, -1, self.CooldownEnd(slot), 0, false)
	}
	if slot == 0 {
		self.Shoot(a, dest, arena.ShootOptions{
			SkillTemplate: 311100,
			School:        combatmath.SchoolEnergy,
			Basic:         true,
			Raw:           power,
			Start:         &start,
		}, nowMS)
		return true
	}
	evDest := dest
	evTarget := 0
	if slot == 1 {
		evDest = target.PositionAt(nowMS)
		evTarget = target.ID
	}
	emitSkillScene(a, self, skillID, start, evDest, evTarget)
	switch slot {
	case 1:
		ver := target.BuffVersion(311201) + 1
		convAmt := decMulStr(a.DecCtx, power, "0.45")
		tid, tgen := target.ID, target.Generation
		for i := 1; i <= 5; i++ {
			a.Queue(nowMS+int64(i)*1200, func(ar *arena.Arena, dueMS int64) {
				tgt, ok := ar.Actor(tid)
				if !ok || !tgt.Alive || tgt.Generation != tgen || tgt.BuffVersion(311201) != ver {
					return
				}
				shieldIdx := -1
				for idx, sh := range tgt.Shields {
					if sh.ShieldID == "311201" && sh.ExpiresMS >= dueMS {
						shieldIdx = idx
						break
					}
				}
				if shieldIdx < 0 {
					return
				}
				origRem := tgt.Shields[shieldIdx].Remaining
				conv := convAmt
				if origRem.Cmp(conv) < 0 {
					conv = origRem
				}
				nextRem, err := ar.Calc.Quantize(decSub(ar.DecCtx, origRem, conv))
				if err == nil {
					tgt.Shields[shieldIdx].Remaining = nextRem
				}
				_, _ = tgt.RestoreHP(ar, conv, tgt, dueMS)
				if conv.Cmp(origRem) == 0 {
					// RemoveBuffByTemplate already emits SceneUpdate.Shields when removing an active shield.
					tgt.RemoveBuffByTemplate(ar, 311201, dueMS)
				} else {
					ar.QueueSceneUpdate().Shields = append(ar.QueueSceneUpdate().Shields, arena.ValueEvent{
						Owner: uint32(tgt.ID),
						Value: tgt.ActiveShieldCeil(dueMS),
					})
				}
			})
		}
		target.AddBuffShield(a, 311201, decMulStr(a.DecCtx, power, "2.25"), self, 6000, false, nowMS)
		if target.HasBuff(311201, nowMS) && target.BuffVersion(311201) == ver {
			applyBuffIDs(a, self, target, nowMS, 311202, 311203, 311204)
		}
	case 2:
		ident := a.AddObject(311301, self.Camp, self.ID, intPoint(dest))
		var endDL arena.Deadline
		endDL.Set(nowMS + 4000)
		area := &huluAreaState{id: ident, end: endDL}
		h.areas = append(h.areas, area)
		h.applyArea(a, self, dest, power, area.end.AtMS, false, nowMS)
		h.queueArea(a, self, area, dest, power, nowMS+500)
	case 10:
		stats := make(gamedata.Row, len(self.Stats)+4)
		for k, v := range self.Stats {
			stats[k] = v
		}
		for _, k := range []string{"iAttack", "iEgAtk", "iArmor", "iEgArmor", "iCentesis", "iEgCtsis"} {
			stats[k] = self.CombatStat(a, k, nowMS).String()
		}
		hp := decMulStr(a.DecCtx, self.MaxHP, "0.5")
		stats["iHp"] = hp.String()
		stats["iSpeed"] = "0"
		stats["iFireInterv"] = "1000"
		stats["nFireRange"] = "360"
		sp := intPoint(dest)
		_, _ = a.SpawnSummon(self, arena.SummonConfig{
			TankID:   10000037,
			Level:    self.TankLevel,
			Camp:     self.Camp,
			Name:     "Hồ Lô",
			Position: sp,
			IsNPC:    true,
			Behavior: &huluTurretBehavior{
				spawn: ptFromInt(sp),
				stats: stats,
				hp:    hp,
			},
		}, nowMS)
	}
	return true
}

func (h *HuluBehavior) applyArea(a *arena.Arena, self *arena.TankActor, pos geometry.Point, power *apd.Decimal, endMS int64, healing bool, nowMS int64) {
	dur := endMS - nowMS
	if dur > 550 {
		dur = 550
	}
	for _, tgt := range areaAllyTargets(a, self, pos, 264, true, nowMS) {
		if healing {
			_, _ = tgt.RestoreHP(a, decMulStr(a.DecCtx, power, "0.5"), tgt, nowMS)
		}
		if dur > 0 {
			applyBuffDur(a, self, tgt, 311312, dur, nowMS)
			applyBuffDur(a, self, tgt, 311313, dur, nowMS)
		}
	}
}

func (h *HuluBehavior) removeAreaState(area *huluAreaState) {
	for i, cur := range h.areas {
		if cur == area {
			h.areas = append(h.areas[:i], h.areas[i+1:]...)
			return
		}
	}
}

func (h *HuluBehavior) queueArea(a *arena.Arena, self *arena.TankActor, area *huluAreaState, pos geometry.Point, power *apd.Decimal, atMS int64) {
	ownerID := self.ID
	a.Queue(atMS, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(ownerID)
		if !ok {
			h.removeAreaState(area)
			ar.RemoveObject(area.id, false)
			return
		}
		endMS := area.end.AtMS
		h.applyArea(ar, cur, pos, power, endMS, true, dueMS)
		if dueMS < endMS {
			h.queueArea(ar, cur, area, pos, power, dueMS+500)
		} else {
			h.removeAreaState(area)
			ar.RemoveObject(area.id, false)
		}
	})
}

type huluTurretBehavior struct {
	arena.BaseBehavior
	selfID         int
	spawn          geometry.Point
	stats          gamedata.Row
	hp             *apd.Decimal
	passiveReadyAt arena.Deadline
}

func (t *huluTurretBehavior) PositionOverride(int64) (geometry.Point, bool) {
	return t.spawn, true
}

func (t *huluTurretBehavior) RejectBuff(_ *arena.Arena, _ *arena.TankActor, spec arena.BuffSpec, _ int64) bool {
	return spec.TemplateID == 50353
}

func (t *huluTurretBehavior) OnDeath(a *arena.Arena, self, _ *arena.TankActor, _ int64) {
	a.QueueSceneUpdate().Removed = append(a.QueueSceneUpdate().Removed, uint32(self.ID))
}

func (t *huluTurretBehavior) OnSpawn(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	t.selfID = self.ID
	t.spawn = ptFromInt(self.Position)
	self.NPCTemplateID = 20017
	if t.stats != nil {
		self.Stats = t.stats
	}
	if t.hp != nil {
		var maxCopy, hpCopy apd.Decimal
		maxCopy.Set(t.hp)
		hpCopy.Set(t.hp)
		self.MaxHP = &maxCopy
		self.HP = &hpCopy
	}
	self.LastSpeed = 0
	self.LastInterval = 1000
	for _, k := range self.Cooldowns.Keys() {
		self.Cooldowns.Delete(k)
	}
	t.passiveReadyAt.Set(nowMS + 1000)
	a.RegisterDeadline(&t.passiveReadyAt)

	hpCeil, _ := a.DecCtx.CeilInt64(self.HP)
	maxHPCeil, _ := a.DecCtx.CeilInt64(self.MaxHP)
	a.EmitPacket(arena.EncodeSpawnObject(a.SceneID, uint32(self.ID), 20017, int16(self.Position.X), int16(self.Position.Y), int32(hpCeil), uint8(self.Camp), int32(maxHPCeil), uint32(self.OwnerID)))

	applyBuffIDs(a, self, self, nowMS, 311421, 311431)
	t.queueTick(a, self, 1, nowMS+1000)
	t.queueReveal(a, self, nowMS+250)
}

func (t *huluTurretBehavior) queueReveal(a *arena.Arena, self *arena.TankActor, atMS int64) {
	id := self.ID
	a.Queue(atMS, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(id)
		if !ok || !cur.Alive {
			return
		}
		pos := cur.PositionAt(dueMS)
		for _, tgt := range ar.ActorsInOrder() {
			if tgt.Alive && tgt.Camp != cur.Camp && geometry.Dist(pos, tgt.PositionAt(dueMS)) <= 480 {
				applyBuffIDs(ar, cur, tgt, dueMS, 311422)
			}
		}
		t.queueReveal(ar, cur, dueMS+250)
	})
}

// TauntAttack fires the turret's instant laser ray at target (used by turret_tick and Wolf taunt).
func (t *huluTurretBehavior) TauntAttack(a *arena.Arena, target *arena.TankActor, nowMS int64) {
	self, ok := a.Actor(t.selfID)
	if !ok || target == nil || !self.Alive || !target.Alive || target.IsUntargetable(a, nowMS) ||
		self.Blocked(a, "attack", nowMS) || self.SkillSealed(a, 0, nowMS) || nowMS < t.passiveReadyAt.AtMS {
		return
	}
	start := self.PositionAt(nowMS)
	pos := target.PositionAt(nowMS)
	dist := geometry.Dist(start, pos)
	if dist > 360 {
		return
	}
	if _, wall := a.Map.WallContact(start, pos, 0, nil, false); wall {
		return
	}
	t.passiveReadyAt.Set(nowMS + 1000)
	if dist < 1 {
		dist = 1
	}
	dest := geometry.PointAt(start, pos, 360.0/dist)
	if wf, wall := a.Map.WallContact(start, dest, 0, nil, false); wall {
		f := wf - 0.001
		if f < 0 {
			f = 0
		}
		dest = geometry.PointAt(start, dest, f)
	}
	dest = roundPoint(dest)
	ident := a.NewObjectID(arena.ObjectTypeBullet)
	emitFireScene(a, ident, self, start, dest, 32767, 311411)
	for _, enemy := range a.ActorsInOrder() {
		if enemy.Alive && enemy.Camp != self.Camp {
			if _, hit := arena.ActorContact(start, dest, enemy, nowMS, nowMS, 48); hit {
				_, _ = self.Damage(a, enemy, enPower(a, self, "0.5", nowMS), arena.DamageOptions{
					School:           combatmath.SchoolEnergy,
					SkillID:          311411,
					Basic:            true,
					SourceGeneration: self.Generation,
					HasSourceGen:     true,
				}, nowMS)
				applyBuffIDs(a, self, enemy, nowMS, 311412)
			}
		}
	}
	sp := intPoint(dest)
	a.EmitPacket(arena.EncodeRetarget(ident, int16(sp.X), int16(sp.Y), int16(sp.X), int16(sp.Y)))
	a.QueueSceneUpdate().BlownBullets = append(a.QueueSceneUpdate().BlownBullets, ident)
}

func (t *huluTurretBehavior) queueTick(a *arena.Arena, self *arena.TankActor, tick int, atMS int64) {
	id := self.ID
	a.Queue(atMS, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(id)
		if !ok || !cur.Alive {
			return
		}
		if tick == 10 {
			cur.CommitHP(ar, pycompatZeroOrStr("0"), cur, false, dueMS)
			return
		}
		nextHP := decSub(ar.DecCtx, cur.HP, decMulStr(ar.DecCtx, cur.MaxHP, "0.02"))
		if nextHP.Sign() < 0 {
			nextHP = pycompatZeroOrStr("0")
		}
		cur.CommitHP(ar, nextHP, cur, false, dueMS)
		if !cur.Alive {
			return
		}
		start := cur.PositionAt(dueMS)
		var best *arena.TankActor
		bestD := math.Inf(1)
		for _, ac := range ar.ActorsInOrder() {
			if !ac.Alive || ac.Camp == cur.Camp || ac.IsUntargetable(ar, dueMS) {
				continue
			}
			tPos := ac.PositionAt(dueMS)
			d := geometry.Dist(start, tPos)
			if d <= 360 {
				if _, wall := ar.Map.WallContact(start, tPos, 0, nil, false); !wall {
					if best == nil || d < bestD || (d == bestD && ac.ID < best.ID) {
						bestD = d
						best = ac
					}
				}
			}
		}
		if best != nil && !cur.Blocked(ar, "attack", dueMS) && !cur.SkillSealed(ar, 0, dueMS) {
			t.TauntAttack(ar, best, dueMS)
		}
		t.queueTick(ar, cur, tick+1, dueMS+1000)
	})
}
