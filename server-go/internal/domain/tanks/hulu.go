package tanks

import (
	"github.com/cockroachdb/apd/v3"

	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/combatmath"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/gamedata"
)

var huluSlots = map[int]int{0: 311100, 1: 311201, 2: 311301, 10: 311401}

// HuluBehavior ports server/domain/actions/hulu_actions.py (10000037).
type HuluBehavior struct {
	arena.BaseBehavior
}

func newHuluBehavior(_ *gamedata.Catalog) *HuluBehavior {
	return &HuluBehavior{}
}

func (h *HuluBehavior) CooldownPacket(_ *arena.Arena, self *arena.TankActor, slot int, _ int64) *arena.Packet {
	if sid, ok := huluSlots[slot]; ok {
		pkt := arena.EncodeCooldown(uint32(sid), uint8(slot), -1, uint64(self.CooldownEnd(slot)), 0, uint32(self.ID))
		return &pkt
	}
	return nil
}

func (h *HuluBehavior) OnSpawn(a *arena.Arena, self *arena.TankActor, nowMS int64) {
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
			_, _ = tgt.RestoreHP(ar, decMulStr(ar.DecCtx, power, "0.5"), cur, dueMS)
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
		target = findAllyTargetActor(a, self, req.TargetID, 480, true, nowMS)
		if target == nil {
			return false
		}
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
	startSlotCooldown(a, self, skillID, slot, baseCD, nowMS)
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
				var rem *apd.Decimal
				for _, sh := range tgt.Shields {
					if sh.ShieldID == "311201" && sh.ExpiresMS >= dueMS {
						rem = sh.Remaining
						break
					}
				}
				if rem == nil || rem.Sign() <= 0 {
					return
				}
				conv := convAmt
				if rem.Cmp(conv) < 0 {
					conv = rem
				}
				_, _ = tgt.RestoreHP(ar, conv, tgt, dueMS)
				if conv.Cmp(rem) == 0 {
					tgt.RemoveBuffByTemplate(ar, 311201, dueMS)
				}
			})
		}
		target.AddBuffShield(a, 311201, decMulStr(a.DecCtx, power, "2.25"), self, 0, false, nowMS)
		if target.HasBuff(311201, nowMS) && target.BuffVersion(311201) == ver {
			applyBuffIDs(a, self, target, nowMS, 311202, 311203, 311204)
		}
	case 2:
		ident := a.AddObject(311301, self.Camp, self.ID, intPoint(dest))
		endMS := nowMS + 4000
		h.applyArea(a, self, dest, power, endMS, false, nowMS)
		h.queueArea(a, self, ident, dest, power, endMS, nowMS+500)
	case 10:
		summon, err := a.SpawnSummon(self, arena.SummonConfig{
			TankID:   10000037,
			Level:    self.TankLevel,
			Camp:     self.Camp,
			Name:     "Hồ Lô",
			Position: intPoint(dest),
			IsNPC:    true,
			Behavior: &huluTurretBehavior{},
		}, nowMS)
		if err == nil && summon != nil {
			hp := decMulStr(a.DecCtx, self.MaxHP, "0.5")
			summon.MaxHP = hp
			summon.HP = hp
			for _, k := range []string{"iAttack", "iEgAtk", "iArmor", "iEgArmor", "iCentesis", "iEgCtsis"} {
				summon.Stats[k] = self.CombatStat(a, k, nowMS).String()
			}
			summon.Stats["iHp"] = hp.String()
			summon.Stats["iSpeed"] = "0"
			summon.Stats["iFireInterv"] = "1000"
			summon.Stats["nFireRange"] = "360"
		}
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
			_, _ = tgt.RestoreHP(a, decMulStr(a.DecCtx, power, "0.5"), self, nowMS)
		}
		if dur > 0 {
			applyBuffDur(a, self, tgt, 311312, dur, nowMS)
			applyBuffDur(a, self, tgt, 311313, dur, nowMS)
		}
	}
}

func (h *HuluBehavior) queueArea(a *arena.Arena, self *arena.TankActor, objID uint32, pos geometry.Point, power *apd.Decimal, endMS, atMS int64) {
	ownerID := self.ID
	a.Queue(atMS, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(ownerID)
		if !ok {
			ar.RemoveObject(objID, false)
			return
		}
		h.applyArea(ar, cur, pos, power, endMS, true, dueMS)
		if dueMS < endMS {
			h.queueArea(ar, cur, objID, pos, power, endMS, dueMS+500)
		} else {
			ar.RemoveObject(objID, false)
		}
	})
}

type huluTurretBehavior struct {
	arena.BaseBehavior
}

func (t *huluTurretBehavior) RejectBuff(_ *arena.Arena, _ *arena.TankActor, spec arena.BuffSpec, _ int64) bool {
	return spec.TemplateID == 50353
}

func (t *huluTurretBehavior) OnSpawn(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	for _, k := range self.Cooldowns.Keys() {
		self.Cooldowns.Delete(k)
	}
	applyBuffIDs(a, self, self, nowMS, 311421, 311431)
	t.queueReveal(a, self, nowMS+250)
	t.queueTick(a, self, 1, nowMS+1000)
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
		bestD := 1e18
		for _, ac := range ar.ActorsInOrder() {
			if !ac.Alive || ac.Camp == cur.Camp || ac.IsUntargetable(ar, dueMS) {
				continue
			}
			d := geometry.Dist(start, ac.PositionAt(dueMS))
			if d <= 360 {
				if _, wall := ar.Map.WallContact(start, ac.PositionAt(dueMS), 0, nil, true); !wall {
					if d < bestD || (d == bestD && (best == nil || ac.ID < best.ID)) {
						bestD = d
						best = ac
					}
				}
			}
		}
		if best != nil && !cur.Blocked(ar, "attack", dueMS) && !cur.SkillSealed(ar, 0, dueMS) {
			pos := best.PositionAt(dueMS)
			dist := geometry.Dist(start, pos)
			if dist < 1 {
				dist = 1
			}
			dest := geometry.PointAt(start, pos, 360.0/dist)
			if wf, wall := ar.Map.WallContact(start, dest, 0, nil, true); wall {
				f := wf - 0.001
				if f < 0 {
					f = 0
				}
				dest = geometry.PointAt(start, dest, f)
			}
			dest = roundPoint(dest)
			ident := ar.NewObjectID(2)
			emitFireScene(ar, ident, cur, start, dest, 32767, 311411)
			for _, enemy := range ar.ActorsInOrder() {
				if enemy.Alive && enemy.Camp != cur.Camp {
					if _, hit := arena.ActorContact(start, dest, enemy, dueMS, dueMS, 48); hit {
						_, _ = cur.Damage(ar, enemy, enPower(ar, cur, "0.5", dueMS), arena.DamageOptions{
							School: combatmath.SchoolEnergy,
							Basic:  true,
						}, dueMS)
						applyBuffIDs(ar, cur, enemy, dueMS, 311412)
					}
				}
			}
			sp := intPoint(dest)
			ar.EmitPacket(arena.EncodeRetarget(ident, int16(sp.X), int16(sp.Y), int16(sp.X), int16(sp.Y)))
			ar.QueueSceneUpdate().BlownBullets = append(ar.QueueSceneUpdate().BlownBullets, ident)
		}
		t.queueTick(ar, cur, tick+1, dueMS+1000)
	})
}
