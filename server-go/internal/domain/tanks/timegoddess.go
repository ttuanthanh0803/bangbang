package tanks

import (
	"math"
	"strconv"

	"github.com/cockroachdb/apd/v3"

	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/combatmath"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/gamedata"
	"github.com/bangbang/server-go/internal/pycompat"
)

var timeGoddessSlots = map[int]int{0: 389100, 1: 389201, 2: 389301, 10: 389401}

func cloneTimeDec(d *apd.Decimal) *apd.Decimal {
	if d == nil {
		return pycompat.DecimalFromInt(0)
	}
	var out apd.Decimal
	out.Set(d)
	return &out
}

func timeClearLine(a *arena.Arena, start, end geometry.Point, nowMS int64) bool {
	if _, hw := a.Map.WallContact(start, end, 0, nil, false); hw {
		return false
	}
	if _, hw := geometry.RectContact(start, end, a.WaterWallRects(nowMS), 0); hw {
		return false
	}
	return true
}

type timeGuardianBehavior struct {
	arena.BaseBehavior
	ownerID  int
	ownerGen int
	spawn    geometry.Point
	stats    gamedata.Row
	hp       *apd.Decimal
	egAtk    *apd.Decimal
}

func (g *timeGuardianBehavior) PositionOverride(int64) (geometry.Point, bool) {
	return g.spawn, true
}

func (g *timeGuardianBehavior) SpeedOverride(a *arena.Arena, self *arena.TankActor, nowMS int64) (float64, bool) {
	return 0, true
}

func (g *timeGuardianBehavior) RejectBuff(_ *arena.Arena, _ *arena.TankActor, spec arena.BuffSpec, _ int64) bool {
	return spec.TemplateID == 50353
}

func (g *timeGuardianBehavior) OnDeath(a *arena.Arena, self, _ *arena.TankActor, _ int64) {
	a.QueueSceneUpdate().Removed = append(a.QueueSceneUpdate().Removed, uint32(self.ID))
}

func (g *timeGuardianBehavior) OnSpawn(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	g.spawn = ptFromInt(self.Position)
	self.NPCTemplateID = 389401
	if g.stats != nil {
		self.Stats = g.stats
	}
	if g.hp != nil {
		self.MaxHP = cloneTimeDec(g.hp)
		self.HP = cloneTimeDec(g.hp)
	}
	self.LastSpeed = 0
	self.LastInterval = 1000
	for _, s := range self.Cooldowns.Keys() {
		self.Cooldowns.Delete(s)
	}
	hpCeil, _ := a.DecCtx.CeilInt64(self.HP)
	maxHPCeil, _ := a.DecCtx.CeilInt64(self.MaxHP)
	a.EmitPacket(arena.EncodeSpawnObject(a.SceneID, uint32(self.ID), 389401, int16(self.Position.X), int16(self.Position.Y), int32(hpCeil), uint8(self.Camp), int32(maxHPCeil), uint32(g.ownerID)))
	applyBuffIDs(a, self, self, nowMS, 389402, 389403)
	g.step(a, self.ID, nowMS+1000)
}

func (g *timeGuardianBehavior) step(a *arena.Arena, selfID int, atMS int64) {
	a.Queue(atMS, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(selfID)
		if !ok || !cur.Alive {
			return
		}
		nextHP := decSub(ar.DecCtx, cur.HP, decMulStr(ar.DecCtx, cur.MaxHP, "0.08"))
		if nextHP.Sign() < 0 {
			nextHP = zeroDecimal()
		}
		cur.CommitHP(ar, nextHP, nil, false, dueMS)
		if !cur.Alive || ar.Finished() {
			return
		}
		if !cur.Blocked(ar, "attack", dueMS) && !cur.SkillSealed(ar, 0, dueMS) {
			pos := cur.PositionAt(dueMS)
			for _, ally := range ar.ActorsInOrder() {
				if !ally.Alive || ally.Camp != cur.Camp || ally.IsNPC || ally.NPCTemplateID != 0 || geometry.Dist(pos, ally.PositionAt(dueMS)) > 300 || !timeClearLine(ar, pos, ally.PositionAt(dueMS), dueMS) {
					continue
				}
				if ally.ID == g.ownerID && ally.Generation != g.ownerGen {
					continue
				}
				_, _ = ally.RestoreHP(ar, decMulStr(ar.DecCtx, g.egAtk, "0.75"), ally, dueMS)
			}
		}
		g.step(ar, selfID, dueMS+1000)
	})
}

// TimeGoddessBehavior implements tank 10000113 (TimeGoddess).
type TimeGoddessBehavior struct {
	arena.BaseBehavior
	combatUntil arena.Deadline
}

// NewTimeGoddessBehavior constructs a TimeGoddess tank behavior.
func NewTimeGoddessBehavior() arena.TankBehavior {
	return &TimeGoddessBehavior{}
}

func (t *TimeGoddessBehavior) HandlesSlot0Cast() bool { return true }

// CooldownPacket builds MsgSBattleCooldown (1572) matching Python _cooldown(slot).
func (t *TimeGoddessBehavior) CooldownPacket(_ *arena.Arena, self *arena.TankActor, slot int, _ int64) *arena.Packet {
	skillID, ok := timeGoddessSlots[slot]
	if !ok {
		return nil
	}
	pkt := arena.EncodeCooldown(uint32(skillID), uint8(slot), -1, uint64(self.CooldownEnd(slot)), 0, uint32(self.ID))
	return &pkt
}

// AddResource implements arena.ResourceProvider for TimeGoddess energy.
func (t *TimeGoddessBehavior) AddResource(a *arena.Arena, self *arena.TankActor, delta int, nowMS int64) {
	t.resource(a, self, delta, nowMS)
}

func (t *TimeGoddessBehavior) resource(a *arena.Arena, self *arena.TankActor, delta int, nowMS int64) {
	if !self.Alive || self.InStasis(nowMS) {
		return
	}
	next := self.MP + delta
	if next < 0 {
		next = 0
	} else if next > 100 {
		next = 100
	}
	if next != self.MP {
		self.MP = next
		a.QueueSceneUpdate().MP = append(a.QueueSceneUpdate().MP, arena.ValueEvent{Owner: uint32(self.ID), Value: int32(self.MP)})
	}
}

func (t *TimeGoddessBehavior) OnSpawn(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	a.RegisterDeadline(&t.combatUntil)
	self.MaxMP = 100
	self.MP = 100
	t.combatUntil.Set(nowMS)
	a.QueueSceneUpdate().MP = append(a.QueueSceneUpdate().MP, arena.ValueEvent{Owner: uint32(self.ID), Value: int32(self.MP)})
	t.stepEnergy(a, self.ID, self.Generation, nowMS+500)
}

func (t *TimeGoddessBehavior) stepEnergy(a *arena.Arena, ownerID, gen int, atMS int64) {
	a.Queue(atMS, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(ownerID)
		if !ok || !cur.Alive || cur.Generation != gen {
			return
		}
		t.stepEnergy(ar, ownerID, gen, dueMS+500)
		if !t.combatUntil.Active || dueMS >= t.combatUntil.AtMS {
			t.resource(ar, cur, 10, dueMS)
		}
	})
}

func (t *TimeGoddessBehavior) OnCombat(a *arena.Arena, _ *arena.TankActor, nowMS int64) {
	if !a.Finished() {
		t.combatUntil.Set(nowMS + 4000)
	}
}

func (t *TimeGoddessBehavior) OnDamage(a *arena.Arena, self, source *arena.TankActor, hit arena.HitOutcome, opts arena.DamageOptions, nowMS int64) {
	if !a.Finished() && hit.Applied && hit.Result.PotentialDamage != nil && hit.Result.PotentialDamage.Sign() > 0 {
		t.OnCombat(a, self, nowMS)
	}
}

func (t *TimeGoddessBehavior) OnDamageDealt(a *arena.Arena, self, _ *arena.TankActor, out arena.HitOutcome, _ arena.DamageOptions, nowMS int64) {
	if !a.Finished() && out.Applied && out.Result.PotentialDamage != nil && out.Result.PotentialDamage.Sign() > 0 {
		t.OnCombat(a, self, nowMS)
	}
}

func (t *TimeGoddessBehavior) impact(a *arena.Arena, self, target *arena.TankActor, proj *arena.FlightProjectile, nowMS int64) {
	if proj.SkillTemplate == 389201 {
		_, _ = self.Damage(a, target, proj.Raw, arena.DamageOptions{
			School:           combatmath.SchoolEnergy,
			SkillID:          389201,
			SourceGeneration: proj.SourceGeneration,
			HasSourceGen:     true,
		}, nowMS)
		if a.Finished() {
			return
		}
		applyBuffIDs(a, self, target, nowMS, 389202, 389203)
		return
	}
	pos := target.PositionAt(nowMS)
	for _, en := range areaEnemyTargets(a, self, pos, 144, nowMS) {
		if _, hw := geometry.RectContact(pos, en.PositionAt(nowMS), a.WaterWallRects(nowMS), 0); hw {
			continue
		}
		dist := math.Min(720.0, geometry.Dist(proj.Start, en.PositionAt(nowMS)))
		factor := decAdd(a.DecCtx, pycompat.MustDecimal("0.5"), pycompat.MustDecimal(strconv.FormatFloat(dist/1440.0, 'g', -1, 64)))
		_, _ = self.Damage(a, en, decMul(a.DecCtx, proj.Power, factor), arena.DamageOptions{
			School:           combatmath.SchoolEnergy,
			Basic:            true,
			IgnoreReductions: dist >= 720.0,
			SkillID:          389100,
			SourceGeneration: proj.SourceGeneration,
			HasSourceGen:     true,
		}, nowMS)
		if a.Finished() {
			return
		}
	}
	for _, ally := range a.ActorsInOrder() {
		if !ally.Alive || ally.Camp != self.Camp || ally.IsNPC || ally.NPCTemplateID != 0 || geometry.Dist(pos, ally.PositionAt(nowMS)) > 144 || !timeClearLine(a, pos, ally.PositionAt(nowMS), nowMS) {
			continue
		}
		if ally.ID != self.ID || self.Generation == proj.SourceGeneration {
			_, _ = ally.RestoreHP(a, proj.Power, ally, nowMS)
		}
	}
}

func (t *TimeGoddessBehavior) HandleFlight(a *arena.Arena, self *arena.TankActor, proj *arena.FlightProjectile, nowMS int64) bool {
	if proj.SkillTemplate == 389201 {
		piercingStep(a, self, proj, nowMS, false, 36.0, func(tgt *arena.TankActor) {
			t.impact(a, self, tgt, proj, nowMS)
		})
		return true
	}
	if proj.SkillTemplate != 389100 {
		return false
	}
	denom := float64(max64(1, proj.Finish.AtMS-proj.Begin.AtMS))
	start := geometry.PointAt(proj.Start, proj.End, float64(proj.Previous.AtMS-proj.Begin.AtMS)/denom)
	end := geometry.PointAt(proj.Start, proj.End, math.Min(1.0, float64(nowMS-proj.Begin.AtMS)/denom))
	proj.Pos = end
	var best *arena.TankActor
	bestF := math.Inf(1)
	for _, cand := range a.ActorsInOrder() {
		if !cand.Alive || (cand.Camp == self.Camp && (cand.ID == self.ID || cand.IsNPC || cand.NPCTemplateID != 0 || cand.InStasis(nowMS))) || (cand.Camp != self.Camp && cand.IsUntargetable(a, nowMS)) {
			continue
		}
		if f, ok := arena.ActorContact(start, end, cand, proj.Previous.AtMS, nowMS, 24.0); ok {
			if best == nil || f < bestF || (f == bestF && cand.ID < best.ID) {
				bestF = f
				best = cand
			}
		}
	}
	if best != nil {
		if best.Camp != self.Camp && (self.ProjectileBlockedInArena(a, best, proj.Basic, nowMS) || a.CheckAbsorbed(self, proj, start, end, proj.Previous.AtMS, nowMS)) {
			a.UnregisterProjectile(proj.ID)
			a.QueueSceneUpdate().ExpiredBullets = append(a.QueueSceneUpdate().ExpiredBullets, proj.ID)
			return true
		}
		t.impact(a, self, best, proj, nowMS)
		a.UnregisterProjectile(proj.ID)
		a.QueueSceneUpdate().BlownBullets = append(a.QueueSceneUpdate().BlownBullets, proj.ID)
		return true
	}
	if nowMS >= proj.Finish.AtMS {
		a.UnregisterProjectile(proj.ID)
		a.QueueSceneUpdate().ExpiredBullets = append(a.QueueSceneUpdate().ExpiredBullets, proj.ID)
		return true
	}
	proj.Previous.Set(nowMS)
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

func (t *TimeGoddessBehavior) Cast(a *arena.Arena, self *arena.TankActor, req arena.CastRequest, nowMS int64) bool {
	slot := req.Slot
	if a.Finished() {
		return false
	}
	skillID, ok := timeGoddessSlots[slot]
	if !ok || self.Blocked(a, "attack", nowMS) || self.SkillSealed(a, slot, nowMS) || nowMS < self.CooldownEnd(slot) {
		return false
	}
	start := ptFromInt(req.Start)
	dest := ptFromInt(req.Dest)
	if !a.Map.Inside(dest) || ((slot == 0 || slot == 1) && start == dest) || ((slot == 2 || slot == 10) && geometry.Dist(start, dest) > 480) || (slot == 0 && self.MP < 20) {
		return false
	}
	if slot == 10 {
		if a.Map.ClampTankPosition(dest) != intPoint(dest) {
			return false
		}
		if _, hw := a.Map.WallContact(dest, dest, 36, nil, false); hw {
			return false
		}
		if _, hw := geometry.RectContact(dest, dest, a.WaterWallRects(nowMS), 36); hw {
			return false
		}
	}
	power := self.CombatStat(a, "iEgAtk", nowMS)
	cdMS := self.FireIntervalMS(a, nowMS)
	if slot != 0 {
		cdMS = self.SkillCooldown(a, map[int]int64{1: 8000, 2: 30000, 10: 8000}[slot], slot)
	}
	self.SetCooldown(slot, skillID, nowMS+cdMS)
	t.combatUntil.Set(nowMS + 4000)
	ownerID := self.ID
	if slot == 0 || slot == 1 {
		raw := power
		if slot == 1 {
			raw = decMulStr(a.DecCtx, power, "1.75")
		}
		self.Shoot(a, dest, arena.ShootOptions{
			SkillTemplate: skillID,
			School:        combatmath.SchoolEnergy,
			Basic:         slot == 0,
			Raw:           raw,
			Power:         power,
			Start:         &start,
			ThroughWalls:  slot == 0,
		}, nowMS)
		if slot == 0 {
			t.resource(a, self, -20, nowMS)
			if self.MP == 0 {
				ver := self.BuffVersion(389121) + 1
				gen := self.Generation
				a.Queue(nowMS+1000, func(ar *arena.Arena, dueMS int64) {
					if cur, ok := ar.Actor(ownerID); ok && cur.Alive && cur.Generation == gen && cur.BuffVersion(389121) == ver {
						cur.RemoveBuffByTemplate(ar, 389121, dueMS)
						t.resource(ar, cur, 100, dueMS)
					}
				})
				applyBuffIDs(a, self, self, nowMS, 389121)
			}
		}
		return true
	}
	emitSkillScene(a, self, skillID, start, dest, 0)
	if slot == 2 {
		for _, ally := range a.ActorsInOrder() {
			if !ally.Alive || ally.Camp != self.Camp || ally.IsNPC || ally.NPCTemplateID != 0 || ally.InStasis(nowMS) || geometry.Dist(dest, ally.PositionAt(nowMS)) > 300 || !timeClearLine(a, dest, ally.PositionAt(nowMS), nowMS) || !timeClearLine(a, start, ally.PositionAt(nowMS), nowMS) {
				continue
			}
			tID, tGen, snapHP, ver := ally.ID, ally.Generation, cloneTimeDec(ally.HP), ally.BuffVersion(389301)+1
			a.Queue(nowMS+2000, func(ar *arena.Arena, dueMS int64) {
				cur, ok := ar.Actor(ownerID)
				a2, okA := ar.Actor(tID)
				if !ok || !okA || !a2.Alive || a2.InStasis(dueMS) || a2.Generation != tGen || a2.BuffVersion(389301) != ver {
					return
				}
				removeBuffIDs(ar, a2, dueMS, 389301, 389305)
				nhp := snapHP
				if nhp.Cmp(a2.MaxHP) > 0 {
					nhp = a2.MaxHP
				}
				a2.CommitHP(ar, nhp, nil, false, dueMS)
				applyBuffIDs(ar, cur, a2, dueMS, 389302)
			})
			applyBuffIDs(a, self, ally, nowMS, 389301, 389305)
			if ally.TankID != 10000104 && ally.TankID != 10000060 {
				if rp, ok := ally.Behavior.(arena.ResourceProvider); ok {
					rp.AddResource(a, ally, 100, nowMS)
				}
			}
		}
		applyBuffIDs(a, self, self, nowMS, 389304)
		return true
	}
	summonStats := self.Stats.Clone()
	for _, k := range []string{"iAttack", "iEgAtk", "iArmor", "iEgArmor", "iCentesis", "iEgCtsis"} {
		summonStats[k] = pycompat.FormatString(self.CombatStat(a, k, nowMS))
	}
	hp := decMulStr(a.DecCtx, self.MaxHP, "0.5")
	summonStats["iHp"] = pycompat.FormatString(hp)
	summonStats["iSpeed"] = "0"
	summonStats["iFireInterv"] = "1000"
	summonStats["nFireRange"] = "0"
	_, _ = a.SpawnSummon(self, arena.SummonConfig{
		TankID:   self.TankID,
		Level:    self.TankLevel,
		Camp:     self.Camp,
		Name:     "Thủ Hộ Thời Gian",
		Position: intPoint(dest),
		IsNPC:    true,
		Behavior: &timeGuardianBehavior{
			ownerID:  self.ID,
			ownerGen: self.Generation,
			stats:    summonStats,
			hp:       hp,
			egAtk:    power,
		},
	}, nowMS)
	return true
}
