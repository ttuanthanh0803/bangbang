package tanks

import (
	"math"

	"github.com/cockroachdb/apd/v3"

	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/combatmath"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/gamedata"
	"github.com/bangbang/server-go/internal/pycompat"
)

var (
	aquamanSlots  = map[int]int{0: 385100, 1: 385201, 2: 385301, 10: 385401}
	aquamanCharge = []int{385311, 385312, 385313, 385314, 385316}
)

type aquaReadyState struct {
	begin      arena.Deadline
	power      *apd.Decimal
	generation int
}

type aquaDashState struct {
	generation int
	power      *apd.Decimal
	begin      arena.Deadline
	end        arena.Deadline
}

type aquaRWindow struct {
	phase int
	end   arena.Deadline
}

// AquamanBehavior ports server/domain/actions/aquaman_actions.py (10000110) with ProjectileAbsorber.
type AquamanBehavior struct {
	arena.BaseBehavior
	cat *gamedata.Catalog

	shots   int
	ready   *aquaReadyState
	dash    *aquaDashState
	rWindow *aquaRWindow
}

func newAquamanBehavior(cat *gamedata.Catalog) *AquamanBehavior {
	return &AquamanBehavior{cat: cat}
}

func (aq *AquamanBehavior) skillForSlot(slot int) int {
	if slot == 0 && aq.shots == 2 {
		return 385111
	}
	if slot == 2 && aq.ready != nil {
		return 385321
	}
	if slot == 10 && aq.rWindow != nil {
		return 385401 + 10*aq.rWindow.phase
	}
	return aquamanSlots[slot]
}

func (aq *AquamanBehavior) emitCD(a *arena.Arena, self *arena.TankActor, slot int, changed bool) {
	emitCooldownSlot(a, self, aq.skillForSlot(slot), slot, -1, self.CooldownEnd(slot), 0, changed)
}

func (aq *AquamanBehavior) OnSpawn(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	self.MP = 100
	self.MaxMP = 100
	aq.shots = 0
	aq.ready = nil
	aq.dash = nil
	aq.rWindow = nil
	self.AddMP(a, 0, true)
	for _, s := range []int{0, 1, 2, 10} {
		aq.emitCD(a, self, s, true)
	}
	gen := self.Generation
	id := self.ID
	var regenFn func(*arena.Arena, int64)
	regenFn = func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(id)
		if !ok || !cur.Alive || cur.Generation != gen {
			return
		}
		ar.Queue(dueMS+3000, regenFn)
		cur.AddMP(ar, 5, false)
	}
	a.Queue(nowMS+3000, regenFn)
}

func (aq *AquamanBehavior) Speed(_ *arena.Arena, _ *arena.TankActor, base float64, _ int64) float64 {
	if aq.ready != nil {
		return 0
	}
	return base
}

func (aq *AquamanBehavior) Blocked(_ *arena.Arena, _ *arena.TankActor, _ string, _ int64) bool {
	return aq.ready != nil
}

// AbsorbProjectile intercepts enemy bullets within 96px during Aquaman's Q dash unless blocked/hit earlier.
func (aq *AquamanBehavior) AbsorbProjectile(a *arena.Arena, self *arena.TankActor, proj *arena.FlightProjectile, start, end geometry.Point, prevMS, nowMS int64) bool {
	if aq.dash == nil || !self.Alive || proj.Kind != "bullet" {
		return false
	}
	hit, ok := arena.ActorContact(start, end, self, prevMS, nowMS, 96.0)
	if !ok {
		return false
	}
	if !proj.ThroughWalls {
		if wf, hitW := a.Map.WallContact(start, end, 0, nil, true); hitW && wf < hit {
			return false
		}
	}
	if water := a.WaterWallRects(nowMS); len(water) > 0 {
		if wf, hitWater := geometry.RectContact(start, end, water, 0); hitWater && wf < hit {
			return false
		}
	}
	source, okSrc := a.Actor(proj.OwnerID)
	if !okSrc {
		return false
	}
	for _, tgt := range a.ActorsInOrder() {
		if !tgt.Alive || tgt.Camp == source.Camp || tgt.IsUntargetable(a, nowMS) {
			continue
		}
		if h, okT := arena.ActorContact(start, end, tgt, prevMS, nowMS, geometry.TankContactRadius); okT && h < hit {
			return false
		}
	}
	return true
}

func (aq *AquamanBehavior) HandleFlight(a *arena.Arena, self *arena.TankActor, proj *arena.FlightProjectile, nowMS int64) bool {
	if proj.SkillTemplate != 385100 && proj.SkillTemplate != 385111 {
		return false
	}
	pierce := proj.SkillTemplate == 385111
	piercingStep(a, self, proj, nowMS, pierce, geometry.TankContactRadius, func(target *arena.TankActor) {
		_, _ = self.Damage(a, target, proj.Raw, arena.DamageOptions{School: combatmath.SchoolPhysical, Basic: true}, nowMS)
		current := self.Alive && self.Generation == proj.SourceGeneration
		if proj.SkillTemplate == 385111 {
			target.ApplyBuff(a, arena.BuffSpec{TemplateID: 385112, SourceID: self.ID}, nowMS)
			if current {
				_, _ = self.RestoreHP(a, decMulStr(a.DecCtx, self.MaxHP, "0.03"), self, nowMS)
			}
		}
		if current {
			self.AddMP(a, 5, false)
		}
	})
	return true
}

func (aq *AquamanBehavior) endR(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	aq.rWindow = nil
	self.SetCooldown(10, 385401, nowMS+skillCooldown(a, 8000))
	self.RemoveBuffByTemplate(a, 385402, nowMS)
	self.RemoveBuffByTemplate(a, 385412, nowMS)
	aq.emitCD(a, self, 10, true)
	aq.emitCD(a, self, 10, false)
}

func (aq *AquamanBehavior) releaseCharge(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	cast := aq.ready
	aq.ready = nil
	if cast == nil {
		return
	}
	for _, tmpl := range aquamanCharge {
		self.RemoveBuffByTemplate(a, tmpl, nowMS)
	}
	elapsedDec := pycompat.DecimalFromInt(max64(0, nowMS-cast.begin.AtMS))
	ratioDec := pycompat.DecimalFromInt(0)
	_ = a.DecCtx.Quo(ratioDec, elapsedDec, pycompat.DecimalFromInt(3000))
	if ratioDec.Cmp(pycompat.DecimalFromInt(1)) > 0 {
		ratioDec = pycompat.DecimalFromInt(1)
	}
	ratioFloat := math.Min(1.0, float64(max64(0, nowMS-cast.begin.AtMS))/3000.0)
	radius := 120.0 + 240.0*ratioFloat
	pos := self.PositionAt(nowMS)
	a.QueueSceneUpdate().Skills = append(a.QueueSceneUpdate().Skills, arena.SkillEvent{
		Owner: uint32(self.ID), SkillID: 385301,
		SX: int16(pos.X), SY: int16(pos.Y), DX: int16(pos.X), DY: int16(pos.Y),
	})
	onePlusRatio := decAdd(a.DecCtx, pycompat.DecimalFromInt(1), ratioDec)
	raw := decMul(a.DecCtx, decMulStr(a.DecCtx, cast.power, "1.145"), onePlusRatio)
	for _, tgt := range a.ActorsInOrder() {
		if !tgt.Alive || tgt.Camp == self.Camp || !tgt.IsAreaTargetable(a, nowMS) {
			continue
		}
		if tgt.TankID == 20006 || tgt.TankID == 20017 {
			continue
		}
		if geometry.Dist(pos, tgt.PositionAt(nowMS)) > radius {
			continue
		}
		_, _ = self.Damage(a, tgt, raw, arena.DamageOptions{School: combatmath.SchoolPhysical}, nowMS)
		tgt.ApplyBuff(a, arena.BuffSpec{TemplateID: 385302, SourceID: self.ID}, nowMS)
		tgt.ApplyBuff(a, arena.BuffSpec{TemplateID: 385303, SourceID: self.ID}, nowMS)
	}
	aq.emitCD(a, self, 2, true)
	aq.emitCD(a, self, 2, false)
	self.SyncSpeed(a, nowMS)
}

func (aq *AquamanBehavior) Interrupt(a *arena.Arena, self *arena.TankActor, _ string, nowMS int64) {
	if aq.ready != nil && !self.Alive {
		aq.ready = nil
		for _, tmpl := range aquamanCharge {
			self.RemoveBuffByTemplate(a, tmpl, nowMS)
		}
		aq.emitCD(a, self, 2, true)
	}
	if aq.dash != nil {
		aq.dash = nil
		self.ForcedUntil.Set(nowMS)
		self.StopPosition(a, nowMS, false)
		self.RemoveBuffByTemplate(a, 385202, nowMS)
		a.QueueSceneUpdate().Moves = append(a.QueueSceneUpdate().Moves, arena.MoveEvent{
			Owner: uint32(self.ID), X: int16(self.Position.X), Y: int16(self.Position.Y), Speed: 0, Direction: 8, Kind: 5,
		})
	}
	if !self.Alive && aq.rWindow != nil {
		aq.endR(a, self, nowMS)
	}
	self.SyncSpeed(a, nowMS)
}

func (aq *AquamanBehavior) OnControl(a *arena.Arena, self *arena.TankActor, _ *arena.TankActor, buff *arena.BuffInstance, nowMS int64) {
	if buff != nil && (buff.EffectType == 30 || buff.EffectType == 35 || buff.EffectType == 66) {
		aq.Interrupt(a, self, "cc", nowMS)
	}
}

func (aq *AquamanBehavior) Cast(a *arena.Arena, self *arena.TankActor, req arena.CastRequest, nowMS int64) bool {
	if aq.ready != nil && req.Slot == 2 && self.Alive && nowMS-aq.ready.begin.AtMS >= 750 {
		aq.releaseCharge(a, self, nowMS)
		return true
	}
	skillID, ok := aquamanSlots[req.Slot]
	if !ok {
		return false
	}
	if self.Blocked(a, "attack", nowMS) || self.CooldownEnd(req.Slot) > nowMS {
		return true
	}
	start := ptFromInt(req.Start)
	dest := ptFromInt(req.Dest)
	if (req.Slot == 0 || req.Slot == 1 || req.Slot == 10) && start == dest {
		return true
	}
	follow := req.Slot == 10 && aq.rWindow != nil
	cost := map[int]int{0: 0, 1: 20, 2: 60, 10: 30}[req.Slot]
	if follow {
		cost = 0
	}
	if self.MP < cost {
		return true
	}
	self.AddMP(a, -cost, false)
	power := self.CombatStat(a, "iAttack", nowMS)
	ownerID := self.ID

	switch req.Slot {
	case 0:
		tmpl := aq.skillForSlot(0)
		aq.shots = (aq.shots + 1) % 3
		self.SetCooldown(0, tmpl, nowMS+self.FireIntervalMS(a, nowMS))
		if tmpl == 385111 {
			self.RemoveBuffByTemplate(a, 385121, nowMS)
			self.RemoveBuffByTemplate(a, 385122, nowMS)
		}
		raw := power
		if tmpl == 385111 {
			raw = decMulStr(a.DecCtx, power, "1.5")
		}
		self.Shoot(a, dest, arena.ShootOptions{
			SkillTemplate: tmpl,
			School:        combatmath.SchoolPhysical,
			Basic:         true,
			Start:         &start,
			Raw:           raw,
			ThroughWalls:  tmpl == 385111,
		}, nowMS)
		if aq.shots == 2 {
			self.ApplyBuff(a, arena.BuffSpec{TemplateID: 385121, SourceID: self.ID, DurationMS: -1, HasDuration: true}, nowMS)
		}
		aq.emitCD(a, self, 0, true)
		aq.emitCD(a, self, 0, false)
		return true

	case 1:
		self.SetCooldown(1, skillID, nowMS+skillCooldown(a, 8000))
		intended := aimedPoint(start, dest, 480.0, true)
		body := self.PrepareDisplacement(a, nowMS, false, false)
		bodyPt := ptFromInt(body)
		dur := self.SetMotion(a, bodyPt, intended, 960, 8, 3, nowMS)
		self.ForcedUntil.Set(nowMS + dur)
		dash := &aquaDashState{generation: self.Generation, power: power}
		dash.begin.Set(nowMS)
		dash.end.Set(nowMS + dur)
		a.RegisterDeadline(&dash.begin, &dash.end)
		aq.dash = dash
		self.ApplyBuff(a, arena.BuffSpec{TemplateID: 385202, SourceID: self.ID, DurationMS: dur, HasDuration: true}, nowMS)
		a.QueueSceneUpdate().Skills = append(a.QueueSceneUpdate().Skills, arena.SkillEvent{
			Owner: uint32(self.ID), SkillID: 385201,
			SX: int16(start.X), SY: int16(start.Y), DX: int16(self.Motion.Dest.X), DY: int16(self.Motion.Dest.Y),
		})
		a.Queue(nowMS+dur, func(ar *arena.Arena, dueMS int64) {
			cur, ok2 := ar.Actor(ownerID)
			if !ok2 || aq.dash != dash || !cur.Alive || cur.Generation != dash.generation {
				return
			}
			pos := cur.PositionAt(dueMS)
			lBody := cur.PrepareDisplacement(ar, dueMS, false, false)
			cur.Position = lBody
			cur.Motion = nil
			aq.dash = nil
			cur.ForcedUntil.Set(dueMS)
			cur.RemoveBuffByTemplate(ar, 385202, dueMS)
			posInt := intPoint(pos)
			ar.QueueSceneUpdate().Skills = append(ar.QueueSceneUpdate().Skills, arena.SkillEvent{
				Owner: uint32(cur.ID), SkillID: 385211,
				SX: int16(posInt.X), SY: int16(posInt.Y), DX: int16(posInt.X), DY: int16(posInt.Y),
			})
			dmg1 := decMulStr(ar.DecCtx, dash.power, "1.35")
			for _, tgt := range ar.ActorsInOrder() {
				if tgt.Alive && tgt.Camp != cur.Camp && tgt.IsAreaTargetable(ar, dueMS) && geometry.Dist(pos, tgt.PositionAt(dueMS)) <= 168.0 {
					_, _ = cur.Damage(ar, tgt, dmg1, arena.DamageOptions{School: combatmath.SchoolPhysical}, dueMS)
				}
			}
			whirlObj := ar.AddObject(385212, cur.Camp, cur.ID, posInt)
			cur.ApplyBuff(ar, arena.BuffSpec{TemplateID: 385213, SourceID: cur.ID}, dueMS)
			ar.Queue(dueMS+1000, func(ar2 *arena.Arena, wMS int64) {
				ar2.RemoveObject(whirlObj, true)
				owner2, ok3 := ar2.Actor(ownerID)
				if !ok3 {
					return
				}
				dmg2 := decMulStr(ar2.DecCtx, dash.power, "1.87")
				for _, tgt := range ar2.ActorsInOrder() {
					if !tgt.Alive || tgt.Camp == owner2.Camp || !tgt.IsAreaTargetable(ar2, wMS) || geometry.Dist(pos, tgt.PositionAt(wMS)) > 168.0 {
						continue
					}
					_, _ = owner2.Damage(ar2, tgt, dmg2, arena.DamageOptions{School: combatmath.SchoolPhysical}, wMS)
					if ar2.Finished() {
						return
					}
					if tgt.Alive && !tgt.CCImmune(ar2, false, wMS) && !tgt.InStasis(wMS) {
						tBody := tgt.PrepareDisplacement(ar2, wMS, false, false)
						tgt.Position = tgt.MoveDestination(ar2, ptFromInt(tBody), pos, wMS)
						tgt.Motion = nil
						ar2.QueueSceneUpdate().Moves = append(ar2.QueueSceneUpdate().Moves, arena.MoveEvent{
							Owner: uint32(tgt.ID), X: int16(tgt.Position.X), Y: int16(tgt.Position.Y), Speed: 0, Direction: 8, Kind: 5,
						})
					}
					tgt.ApplyBuff(ar2, arena.BuffSpec{TemplateID: 385223, SourceID: owner2.ID}, wMS)
				}
			})
		})
		aq.emitCD(a, self, 1, false)
		return true

	case 10:
		phase := 0
		if follow {
			phase = aq.rWindow.phase
			self.RemoveBuffByTemplate(a, 385402, nowMS)
			self.RemoveBuffByTemplate(a, 385412, nowMS)
		}
		a.QueueSceneUpdate().Skills = append(a.QueueSceneUpdate().Skills, arena.SkillEvent{
			Owner: uint32(self.ID), SkillID: uint32(385401 + phase*10),
			SX: int16(start.X), SY: int16(start.Y), DX: int16(dest.X), DY: int16(dest.Y),
		})
		coneR := 168.0
		if phase == 2 {
			coneR = 192.0
		}
		raw := decMulStr(a.DecCtx, power, "1.01")
		for k := 0; k < phase; k++ {
			raw = decMulStr(a.DecCtx, raw, "1.25")
		}
		anyHit := false
		for _, tgt := range a.ActorsInOrder() {
			if !tgt.Alive || tgt.Camp == self.Camp || !tgt.IsAreaTargetable(a, nowMS) {
				continue
			}
			if !inCone(tgt.PositionAt(nowMS), start, dest, coneR, 180.0) {
				continue
			}
			out, _ := self.Damage(a, tgt, raw, arena.DamageOptions{School: combatmath.SchoolPhysical}, nowMS)
			if a.Finished() {
				return true
			}
			if out.Result.HPLoss != nil && out.Result.HPLoss.Sign() > 0 {
				anyHit = true
				healPct, mpGain := "0.05", 10
				if phase == 2 {
					healPct, mpGain = "0.1", 20
				}
				missing := decSub(a.DecCtx, self.MaxHP, self.HP)
				_, _ = self.RestoreHP(a, decMul(a.DecCtx, missing, pycompat.MustDecimal(healPct)), self, nowMS)
				self.AddMP(a, mpGain, false)
				for _, s := range []int{1, 2} {
					rem := max64(0, self.CooldownEnd(s)-nowMS)
					self.SetCooldown(s, aquamanSlots[s], nowMS+pycompat.Round(float64(rem)*0.9))
					aq.emitCD(a, self, s, false)
				}
			}
			if phase == 2 {
				tgt.ApplyBuff(a, arena.BuffSpec{TemplateID: 385423, SourceID: self.ID}, nowMS)
			} else if tgt.Alive && !tgt.CCImmune(a, false, nowMS) {
				tBody := tgt.PrepareDisplacement(a, nowMS, false, false)
				tPt := ptFromInt(tBody)
				pushEnd := geometry.Point{X: tPt.X + dest.X - start.X, Y: tPt.Y + dest.Y - start.Y}
				dur := tgt.SetMotion(a, tPt, aimedPoint(tPt, pushEnd, 36.0, true), 240, 8, 1, nowMS)
				tgt.ForcedUntil.Set(nowMS + dur)
			}
		}
		intended := aimedPoint(start, dest, 36.0, true)
		body := self.PrepareDisplacement(a, nowMS, false, false)
		bodyPt := ptFromInt(body)
		dur := self.SetMotion(a, bodyPt, intended, 240, 8, 3, nowMS)
		self.ForcedUntil.Set(nowMS + dur)
		if anyHit && phase < 2 {
			rw := &aquaRWindow{phase: phase + 1}
			rw.end.Set(nowMS + 3000)
			a.RegisterDeadline(&rw.end)
			aq.rWindow = rw
			self.SetCooldown(10, 385401, nowMS+500)
			if phase == 0 {
				self.ApplyBuff(a, arena.BuffSpec{TemplateID: 385402, SourceID: self.ID}, nowMS)
			} else {
				self.ApplyBuff(a, arena.BuffSpec{TemplateID: 385412, SourceID: self.ID}, nowMS)
			}
			self.ApplyBuff(a, arena.BuffSpec{TemplateID: 385408, SourceID: self.ID}, nowMS)
			a.Queue(nowMS+3000, func(ar *arena.Arena, dueMS int64) {
				if cur, ok2 := ar.Actor(ownerID); ok2 && aq.rWindow == rw {
					aq.endR(ar, cur, dueMS)
				}
			})
			aq.emitCD(a, self, 10, true)
		} else {
			aq.endR(a, self, nowMS)
		}
		return true

	default: // slot 2
		self.SetCooldown(2, 385301, nowMS+skillCooldown(a, 15000))
		self.PrepareDisplacement(a, nowMS, false, false)
		self.Position = intPoint(self.PositionAt(nowMS))
		self.Motion = nil
		cast := &aquaReadyState{power: power, generation: self.Generation}
		cast.begin.Set(nowMS)
		a.RegisterDeadline(&cast.begin)
		aq.ready = cast
		for _, tmpl := range aquamanCharge {
			self.ApplyBuff(a, arena.BuffSpec{TemplateID: tmpl, SourceID: self.ID}, nowMS)
		}
		prevVer := self.BuffVersion(385315)
		if self.AddBuffShield(a, 385315, self.MaxHP, self, 0, false, nowMS) && self.BuffVersion(385315) != prevVer {
			curVer := self.BuffVersion(385315)
			decayAmt := decMulStr(a.DecCtx, self.MaxHP, "0.05")
			for delay := int64(250); delay <= 5000; delay += 250 {
				a.Queue(nowMS+delay, func(ar *arena.Arena, dueMS int64) {
					cur, ok2 := ar.Actor(ownerID)
					if !ok2 || !cur.Alive || cur.Generation != cast.generation || cur.BuffVersion(385315) != curVer {
						return
					}
					for i := range cur.Shields {
						if cur.Shields[i].ShieldID != "385315" {
							continue
						}
						rem := decSub(ar.DecCtx, cur.Shields[i].Remaining, decayAmt)
						if rem.Sign() <= 0 {
							cur.RemoveBuffByTemplate(ar, 385315, dueMS)
							return
						}
						q, err := ar.Calc.Quantize(rem)
						if err == nil {
							cur.Shields[i].Remaining = q
						}
						ar.QueueSceneUpdate().Shields = append(ar.QueueSceneUpdate().Shields, arena.ValueEvent{
							Owner: uint32(cur.ID),
							Value: cur.ActiveShieldCeil(dueMS),
						})
						return
					}
				})
			}
		}
		a.Queue(nowMS+3000, func(ar *arena.Arena, dueMS int64) {
			if cur, ok2 := ar.Actor(ownerID); ok2 && cur.Alive && aq.ready == cast {
				aq.releaseCharge(ar, cur, dueMS)
			}
		})
		a.QueueSceneUpdate().Skills = append(a.QueueSceneUpdate().Skills, arena.SkillEvent{
			Owner: uint32(self.ID), SkillID: 385301,
			SX: int16(start.X), SY: int16(start.Y), DX: int16(start.X), DY: int16(start.Y), Ready: 1,
		})
		aq.emitCD(a, self, 2, true)
		aq.emitCD(a, self, 2, false)
		self.SyncSpeed(a, nowMS)
		return true
	}
}
