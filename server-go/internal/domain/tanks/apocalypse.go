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

var apocalypseSlots = map[int]int{0: 346100, 1: 346201, 2: 346301, 10: 346401}

type apocCast struct {
	slot       int
	skill      int
	dest       geometry.Point
	power      *apd.Decimal
	generation int
	budget     map[arena.ActorGenKey]*apd.Decimal
}

// ApocalypseBehavior ports server/domain/actions/apocalypse_actions.py (10000072).
type ApocalypseBehavior struct {
	arena.BaseBehavior
	cat            *gamedata.Catalog
	ready          *apocCast
	burstCount     int
	passiveReadyAt arena.Deadline
}

func newApocalypseBehavior(cat *gamedata.Catalog) *ApocalypseBehavior {
	return &ApocalypseBehavior{cat: cat}
}

func (ap *ApocalypseBehavior) CooldownPacket(_ *arena.Arena, self *arena.TankActor, slot int, _ int64) *arena.Packet {
	if sid, ok := apocalypseSlots[slot]; ok {
		pkt := arena.EncodeCooldown(uint32(sid), uint8(slot), -1, uint64(self.CooldownEnd(slot)), 0, uint32(self.ID))
		return &pkt
	}
	return nil
}

func (ap *ApocalypseBehavior) OnSpawn(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	a.RegisterDeadline(&ap.passiveReadyAt)
	ap.ready = nil
	ap.burstCount = 0
	ap.passiveReadyAt.Clear()
	applyBuffIDs(a, self, self, nowMS, 346101, 346102, 346103)
	ap.queueReload(a, self, self.Generation, nowMS+3000)
}

func (ap *ApocalypseBehavior) queueReload(a *arena.Arena, self *arena.TankActor, gen int, atMS int64) {
	id := self.ID
	a.Queue(atMS, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(id)
		if !ok || !cur.Alive || cur.Generation != gen {
			return
		}
		ap.queueReload(ar, cur, gen, dueMS+3000)
		applyBuffIDs(ar, cur, cur, dueMS, 346121)
	})
}

func (ap *ApocalypseBehavior) Blocked(_ *arena.Arena, _ *arena.TankActor, _ string, _ int64) bool {
	return ap.ready != nil
}

func (ap *ApocalypseBehavior) Speed(_ *arena.Arena, _ *arena.TankActor, base float64, _ int64) float64 {
	if ap.ready != nil {
		return 0
	}
	return base
}

func (ap *ApocalypseBehavior) Interrupt(a *arena.Arena, self *arena.TankActor, _ string, nowMS int64) {
	if ap.ready != nil {
		a.EmitPacket(arena.EncodeInterrupt(uint32(self.ID), uint32(ap.ready.skill)))
		ap.ready = nil
	}
	self.SyncSpeed(a, nowMS)
}

func (ap *ApocalypseBehavior) OnControl(a *arena.Arena, self *arena.TankActor, _ *arena.TankActor, buff *arena.BuffInstance, nowMS int64) {
	if buff == nil {
		return
	}
	eff := rowInt(buffRow(ap.cat, buff.TemplateID), "nEffectType", 0)
	if eff == 30 || eff == 35 || eff == 66 {
		ap.Interrupt(a, self, "control", nowMS)
	}
}

func (ap *ApocalypseBehavior) OnDamage(a *arena.Arena, self *arena.TankActor, _ *arena.TankActor, out arena.HitOutcome, _ arena.DamageOptions, nowMS int64) {
	if !self.Alive || out.Result.HPLoss == nil || out.Result.HPLoss.Sign() <= 0 {
		return
	}
	half := decMulStr(a.DecCtx, self.MaxHP, "0.5")
	if self.HP.Cmp(half) >= 0 || (ap.passiveReadyAt.Active && nowMS < ap.passiveReadyAt.AtMS) {
		return
	}
	ap.passiveReadyAt.Set(nowMS + 30000)
	self.Cleanse(a, nowMS)
	applyBuffIDs(a, self, self, nowMS, 346112)
	applyBuffDur(a, self, self, 346113, 30000, nowMS)
	_, _ = self.RestoreHP(a, decMulStr(a.DecCtx, self.MaxHP, "0.1"), self, nowMS)
	id, gen := self.ID, self.Generation
	for tick := 1; tick <= 5; tick++ {
		a.Queue(nowMS+int64(1000*tick), func(ar *arena.Arena, dueMS int64) {
			if cur, ok := ar.Actor(id); ok && cur.Alive && cur.Generation == gen {
				_, _ = cur.RestoreHP(ar, decMulStr(ar.DecCtx, cur.MaxHP, "0.04"), cur, dueMS)
			}
		})
	}
}

func (ap *ApocalypseBehavior) HandleFlight(a *arena.Arena, self *arena.TankActor, proj *arena.FlightProjectile, nowMS int64) bool {
	if proj.SkillTemplate == 346401 {
		piercingStep(a, self, proj, nowMS, false, 36.0, func(target *arena.TankActor) {
			if cast, ok := proj.Context.(*apocCast); ok {
				key := arena.ActorGenKey{ID: target.ID, Generation: target.Generation}
				used := cast.budget[key]
				if used == nil {
					used = pycompat.DecimalFromInt(0)
				}
				capAmt := decSub(a.DecCtx, decMulStr(a.DecCtx, cast.power, "2.5"), used)
				if capAmt.Sign() < 0 {
					capAmt = pycompat.DecimalFromInt(0)
				}
				raw := proj.Raw
				if capAmt.Cmp(raw) < 0 {
					raw = capAmt
				}
				cast.budget[key] = decAdd(a.DecCtx, used, raw)
				_, _ = self.Damage(a, target, raw, arena.DamageOptions{
					School: combatmath.SchoolPhysical,
					Basic:  true,
				}, nowMS)
				applyBuffIDs(a, self, target, nowMS, 346201)
			}
		})
		return true
	}
	if proj.SkillTemplate != 346301 {
		return false
	}
	prevMS := proj.Previous.AtMS
	beginMS := proj.Begin.AtMS
	finishMS := proj.Finish.AtMS
	denom := float64(max64(1, finishMS-beginMS))
	start := geometry.PointAt(proj.Start, proj.End, float64(prevMS-beginMS)/denom)
	end := geometry.PointAt(proj.Start, proj.End, math.Min(1.0, float64(nowMS-beginMS)/denom))
	var bestTgt *arena.TankActor
	bestFrac := math.Inf(1)
	for _, tgt := range a.ActorsInOrder() {
		if tgt.Alive && tgt.Camp != self.Camp && !tgt.IsUntargetable(a, nowMS) {
			if f, ok := arena.ActorContact(start, end, tgt, prevMS, nowMS, 36.0); ok {
				if bestTgt == nil || f < bestFrac || (f == bestFrac && tgt.ID < bestTgt.ID) {
					bestFrac = f
					bestTgt = tgt
				}
			}
		}
	}
	if bestTgt != nil {
		if a.CheckAbsorbed(self, proj, start, end, prevMS, nowMS) {
			a.UnregisterProjectile(proj.ID)
			a.QueueSceneUpdate().ExpiredBullets = append(a.QueueSceneUpdate().ExpiredBullets, proj.ID)
			return true
		}
		pos := roundPoint(geometry.PointAt(start, end, bestFrac))
		d := geometry.Dist(proj.Start, pos)
		ratio := math.Min(1.0, d/840.0)
		mult := 2.03 + 3.15*ratio
		multDec, _, _ := apd.NewFromString(strconv.FormatFloat(mult, 'f', -1, 64))
		raw := decMul(a.DecCtx, proj.Raw, multDec)
		objID := a.AddObject(346302, self.Camp, self.ID, intPoint(pos))
		a.Queue(nowMS+2000, func(ar *arena.Arena, _ int64) { ar.RemoveObject(objID, false) })
		a.UnregisterProjectile(proj.ID)
		a.QueueSceneUpdate().BlownBullets = append(a.QueueSceneUpdate().BlownBullets, proj.ID)
		for _, tgt := range areaEnemyTargets(a, self, pos, 120, nowMS) {
			dealSchoolDamage(a, self, tgt, raw, combatmath.SchoolPhysical, 346301, nowMS)
			applyBuffIDs(a, self, tgt, nowMS, 346303)
		}
		return true
	}
	if nowMS >= finishMS {
		a.UnregisterProjectile(proj.ID)
		a.QueueSceneUpdate().ExpiredBullets = append(a.QueueSceneUpdate().ExpiredBullets, proj.ID)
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

func (ap *ApocalypseBehavior) Cast(a *arena.Arena, self *arena.TankActor, req arena.CastRequest, nowMS int64) bool {
	slot := req.Slot
	skillID, ok := apocalypseSlots[slot]
	if !ok || self.Blocked(a, "attack", nowMS) || self.SkillSealed(a, slot, nowMS) || nowMS < self.CooldownEnd(slot) {
		return false
	}
	start := ptFromInt(req.Start)
	dest := ptFromInt(req.Dest)
	if start == dest {
		return false
	}
	power := self.CombatStat(a, "iAttack", nowMS)
	baseCD := map[int]int64{0: self.FireIntervalMS(a, nowMS), 1: 6000, 2: 25000, 10: 8000}[slot]
	startSlotCooldown(a, self, skillID, slot, baseCD, nowMS)
	if slot == 0 {
		self.Shoot(a, dest, arena.ShootOptions{
			SkillTemplate:   346100,
			School:          combatmath.SchoolPhysical,
			Basic:           true,
			Raw:             decMulStr(a.DecCtx, power, "1.5"),
			Start:           &start,
			SpeedMultiplier: 1.5,
		}, nowMS)
		burst := false
		if self.HasBuff(346131, nowMS) && ap.burstCount > 0 {
			ap.burstCount--
			burst = true
			if ap.burstCount == 0 {
				removeBuffIDs(a, self, nowMS, 346131, 346132)
			}
		} else if self.HasBuff(346121, nowMS) {
			burst = true
			self.RemoveBuffByTemplate(a, 346121, nowMS)
		}
		if burst {
			dx, dy := dest.X-start.X, dest.Y-start.Y
			ownerID, gen := self.ID, self.Generation
			for _, delay := range []int64{100, 200} {
				a.Queue(nowMS+delay, func(ar *arena.Arena, dueMS int64) {
					cur, ok := ar.Actor(ownerID)
					if !ok || !cur.Alive || cur.Generation != gen || cur.Blocked(ar, "attack", dueMS) || cur.SkillSealed(ar, 0, dueMS) {
						return
					}
					s := cur.PositionAt(dueMS)
					d := geometry.Point{X: s.X + dx, Y: s.Y + dy}
					cur.Shoot(ar, d, arena.ShootOptions{
						SkillTemplate:   346100,
						School:          combatmath.SchoolPhysical,
						Basic:           true,
						Raw:             decMulStr(ar.DecCtx, power, "1.5"),
						Start:           &s,
						SpeedMultiplier: 1.5,
						Proc:            true,
					}, dueMS)
				})
			}
		}
		return true
	}
	body := self.PrepareDisplacement(a, nowMS, false, true)
	self.Position = body
	self.Motion = nil
	cast := &apocCast{
		slot:       slot,
		skill:      skillID,
		dest:       dest,
		power:      power,
		generation: self.Generation,
		budget:     make(map[arena.ActorGenKey]*apd.Decimal),
	}
	ap.ready = cast
	ownerID := self.ID
	a.Queue(nowMS+100, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(ownerID)
		if !ok || ap.ready != cast || !cur.Alive || cur.Generation != cast.generation {
			return
		}
		ap.ready = nil
		curStart := cur.PositionAt(dueMS)
		cur.SyncSpeed(ar, dueMS)
		ap.burstCount = 2
		applyBuffIDs(ar, cur, cur, dueMS, 346131, 346132)
		switch cast.slot {
		case 1:
			emitSkillScene(ar, cur, 346201, curStart, cast.dest, 0)
			for _, tgt := range stripEnemyTargets(ar, cur, curStart, cast.dest, 480, 72, dueMS) {
				dealSchoolDamage(ar, cur, tgt, decMulStr(ar.DecCtx, cast.power, "1.5"), combatmath.SchoolPhysical, 346201, dueMS)
				applyBuffIDs(ar, cur, tgt, dueMS, 346203)
			}
			applyBuffIDs(ar, cur, cur, dueMS, 346204)
		case 10:
			for _, tgt := range coneEnemyTargets(ar, cur, curStart, cast.dest, 168, 30, dueMS) {
				if tgt.CCImmune(ar, false, dueMS) {
					continue
				}
				pos := ptFromInt(tgt.PrepareDisplacement(ar, dueMS, false, false))
				pushed := aimedPoint(curStart, pos, geometry.Dist(curStart, pos)+240, true)
				clipped := ptFromInt(ar.ClipMotion(pos, pushed, dueMS))
				dur := tgt.SetMotion(ar, pos, clipped, 720, 0, 1, dueMS)
				tgt.ForcedUntil.Set(dueMS + dur)
				if tgt.Motion != nil {
					emitMoveScene(ar, tgt, intPoint(tgt.Motion.Dest), 720, 1)
				}
			}
			ang := math.Atan2(cast.dest.Y-curStart.Y, cast.dest.X-curStart.X)
			for _, deg := range []float64{-15, -7.5, 0, 7.5, 15} {
				rad := ang + deg*(math.Pi/180.0)
				end := geometry.Point{
					X: float64(pycompat.Round(curStart.X + 600*math.Cos(rad))),
					Y: float64(pycompat.Round(curStart.Y + 600*math.Sin(rad))),
				}
				cur.Shoot(ar, end, arena.ShootOptions{
					SkillTemplate: 346401,
					School:        combatmath.SchoolPhysical,
					Basic:         true,
					Raw:           decMulStr(ar.DecCtx, cast.power, "1.6"),
					Start:         &curStart,
					ThroughWalls:  true,
					Context:       cast,
				}, dueMS)
			}
		case 2:
			cur.Shoot(ar, cast.dest, arena.ShootOptions{
				SkillTemplate: 346301,
				School:        combatmath.SchoolPhysical,
				Raw:           cast.power,
				Start:         &curStart,
				ThroughWalls:  true,
			}, dueMS)
		}
	})
	emitSkillReadyScene(a, self, skillID, start, dest, 0)
	self.SyncSpeed(a, nowMS)
	return true
}
