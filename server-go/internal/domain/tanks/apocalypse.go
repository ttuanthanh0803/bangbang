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
	borrowed       bool
	ready          *apocCast
	burstCount     int
	passiveReadyAt arena.Deadline
}

func newApocalypseBehavior(cat *gamedata.Catalog) *ApocalypseBehavior {
	return &ApocalypseBehavior{cat: cat}
}

// HandlesSlot0Cast prevents TankActor.executeCast from falling back to BaseBehavior slot 0 on rejection.
func (ap *ApocalypseBehavior) HandlesSlot0Cast() bool { return true }

// IsReady reports whether Apocalypse is in a 100ms skill windup (blocks portal entry).
func (ap *ApocalypseBehavior) IsReady() bool { return ap.ready != nil }

// SetBorrowedMode marks whether this behavior runs as a borrowed Kakashi E executor.
func (ap *ApocalypseBehavior) SetBorrowedMode(borrowed bool) {
	ap.borrowed = borrowed
}

func (ap *ApocalypseBehavior) CooldownPacket(_ *arena.Arena, self *arena.TankActor, slot int, _ int64) *arena.Packet {
	if ap.borrowed {
		return nil
	}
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
	if ap.borrowed {
		return
	}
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
	eff := buff.EffectType
	if eff == 0 {
		eff = rowInt(buffRow(ap.cat, buff.TemplateID), "nEffectType", 0)
	}
	if eff == 30 || eff == 35 || eff == 66 {
		ap.Interrupt(a, self, "control", nowMS)
	}
}

func (ap *ApocalypseBehavior) OnDamage(a *arena.Arena, self *arena.TankActor, _ *arena.TankActor, out arena.HitOutcome, _ arena.DamageOptions, nowMS int64) {
	if ap.borrowed || !self.Alive || out.Result.HPLoss == nil || out.Result.HPLoss.Sign() <= 0 {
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
					School:     combatmath.SchoolPhysical,
					SkillID:    proj.SkillTemplate,
					Basic:      true,
					BulletID:   proj.ID,
					AttackerAP: self.CombatStat(a, "iAttack", nowMS),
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
	proj.Pos = end
	if a.CheckAbsorbed(self, proj, start, end, prevMS, nowMS) {
		a.UnregisterProjectile(proj.ID)
		a.QueueSceneUpdate().ExpiredBullets = append(a.QueueSceneUpdate().ExpiredBullets, proj.ID)
		return true
	}
	waterFrac := 2.0
	hasWater := false
	if water := a.WaterWallRects(nowMS); len(water) > 0 {
		if wf, ok := geometry.RectContact(start, end, water, 0); ok {
			waterFrac = wf
			hasWater = true
		}
	}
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
	if hasWater && (bestTgt == nil || waterFrac <= bestFrac) {
		a.UnregisterProjectile(proj.ID)
		a.QueueSceneUpdate().ExpiredBullets = append(a.QueueSceneUpdate().ExpiredBullets, proj.ID)
		return true
	}
	if bestTgt != nil {
		if self.ProjectileBlockedInArena(a, bestTgt, proj.Basic, nowMS) {
			a.UnregisterProjectile(proj.ID)
			a.QueueSceneUpdate().ExpiredBullets = append(a.QueueSceneUpdate().ExpiredBullets, proj.ID)
			return true
		}
		pos := roundPoint(geometry.PointAt(start, end, bestFrac))
		d := geometry.Dist(proj.Start, pos)
		dDec, err := pycompat.ParseDecimal(strconv.FormatFloat(d, 'g', -1, 64))
		if err != nil {
			dDec = pycompat.DecimalFromInt(0)
		}
		var ratioDec apd.Decimal
		_ = a.DecCtx.Quo(&ratioDec, dDec, pycompat.DecimalFromInt(840))
		oneDec := pycompat.DecimalFromInt(1)
		if ratioDec.Cmp(oneDec) > 0 {
			ratioDec = *oneDec
		}
		baseMult := pycompat.MustDecimal("2.03")
		scaleMult := pycompat.MustDecimal("3.15")
		multDec := decAdd(a.DecCtx, baseMult, decMul(a.DecCtx, scaleMult, &ratioDec))
		raw := decMul(a.DecCtx, proj.Raw, multDec)
		objID := a.AddObject(346302, self.Camp, self.ID, intPoint(pos))
		a.Queue(nowMS+2000, func(ar *arena.Arena, _ int64) { ar.RemoveObject(objID, false) })
		a.UnregisterProjectile(proj.ID)
		a.QueueSceneUpdate().BlownBullets = append(a.QueueSceneUpdate().BlownBullets, proj.ID)
		apNow := self.CombatStat(a, "iAttack", nowMS)
		for _, tgt := range areaEnemyTargets(a, self, pos, -1, nowMS) {
			if geometry.Dist(pos, tgt.PositionAt(nowMS)) <= 120 {
				_, _ = self.Damage(a, tgt, raw, arena.DamageOptions{
					School:     combatmath.SchoolPhysical,
					SkillID:    346301,
					AttackerAP: apNow,
				}, nowMS)
				applyBuffIDs(a, self, tgt, nowMS, 346303)
			}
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
	emitAfter := !ap.borrowed && (a.ActiveCaster != self || a.CurrentSlot != slot || a.DamageContextID == 0)
	power := self.CombatStat(a, "iAttack", nowMS)
	baseCD := map[int]int64{0: self.FireIntervalMS(a, nowMS), 1: 6000, 2: 25000, 10: 8000}[slot]
	if !ap.borrowed {
		self.SetCooldown(slot, skillID, nowMS+self.SkillCooldown(a, baseCD, slot))
	}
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
		if emitAfter {
			emitCooldownSlot(a, self, skillID, 0, -1, self.CooldownEnd(0), 0, false)
		}
		return true
	}
	hadMotion := self.Motion != nil
	body := self.PrepareDisplacement(a, nowMS, false, true)
	if hadMotion {
		self.Position = body
	} else {
		self.Position = req.Start
	}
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
		if !ap.borrowed {
			ap.burstCount = 2
			applyBuffIDs(ar, cur, cur, dueMS, 346131, 346132)
		}
		switch cast.slot {
		case 1:
			emitSkillScene(ar, cur, 346201, curStart, cast.dest, 0)
			eDmg := decMulStr(ar.DecCtx, cast.power, "1.5")
			apNow := cur.CombatStat(ar, "iAttack", dueMS)
			for _, tgt := range areaEnemyTargets(ar, cur, curStart, -1, dueMS) {
				if geometry.InStrip(tgt.PositionAt(dueMS), curStart, cast.dest, 480, 72) {
					_, _ = cur.Damage(ar, tgt, eDmg, arena.DamageOptions{
						School:     combatmath.SchoolPhysical,
						SkillID:    346201,
						AttackerAP: apNow,
					}, dueMS)
					applyBuffIDs(ar, cur, tgt, dueMS, 346203)
				}
			}
			applyBuffIDs(ar, cur, cur, dueMS, 346204)
		case 10:
			for _, tgt := range areaEnemyTargets(ar, cur, curStart, -1, dueMS) {
				if geometry.InCone(tgt.PositionAt(dueMS), curStart, cast.dest, 168, 30) && !tgt.CCImmune(ar, false, dueMS) {
					pos := ptFromInt(tgt.PrepareDisplacement(ar, dueMS, false, false))
					pushed := aimedPoint(curStart, pos, geometry.Dist(curStart, pos)+240, true)
					clipped := ptFromInt(ar.ClipMotion(pos, pushed, dueMS))
					dur := tgt.SetMotion(ar, pos, clipped, 720, 8, 1, dueMS)
					tgt.ForcedUntil.Set(dueMS + dur)
					if tgt.Motion != nil {
						dst := intPoint(tgt.Motion.Dest)
						ar.QueueSceneUpdate().Moves = append(ar.QueueSceneUpdate().Moves, arena.MoveEvent{
							Owner:     uint32(tgt.ID),
							X:         int16(dst.X),
							Y:         int16(dst.Y),
							Speed:     720,
							Direction: 8,
							Kind:      1,
						})
					}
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
	if emitAfter {
		emitCooldownSlot(a, self, skillID, slot, -1, self.CooldownEnd(slot), 0, false)
	}
	self.SyncSpeed(a, nowMS)
	return true
}
