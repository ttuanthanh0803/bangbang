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
	cat      *gamedata.Catalog
	borrowed bool

	shots   int
	ready   *aquaReadyState
	dash    *aquaDashState
	rWindow *aquaRWindow
}

func newAquamanBehavior(cat *gamedata.Catalog) *AquamanBehavior {
	return &AquamanBehavior{cat: cat}
}

// HandlesSlot0Cast prevents TankActor.executeCast from falling back to generic slot 0 on rejection.
func (aq *AquamanBehavior) HandlesSlot0Cast() bool { return true }

// IsReady reports whether Aquaman is charging Space (385301), blocking portal entry.
func (aq *AquamanBehavior) IsReady() bool { return aq.ready != nil }

// SetBorrowedMode marks whether this behavior runs as a borrowed Kakashi E executor.
func (aq *AquamanBehavior) SetBorrowedMode(borrowed bool) {
	aq.borrowed = borrowed
}

// AddResource implements arena.ResourceProvider for external MP grants/drains (0..100).
func (aq *AquamanBehavior) AddResource(a *arena.Arena, self *arena.TankActor, delta int, _ int64) {
	self.AddMP(a, delta, false)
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

// CooldownPacket returns the active MsgSBattleCooldown (1572) packet for slot.
func (aq *AquamanBehavior) CooldownPacket(_ *arena.Arena, self *arena.TankActor, slot int, _ int64) *arena.Packet {
	if _, ok := aquamanSlots[slot]; !ok {
		return nil
	}
	pkt := arena.EncodeCooldown(uint32(aq.skillForSlot(slot)), uint8(slot), -1, uint64(self.CooldownEnd(slot)), 0, uint32(self.ID))
	return &pkt
}

func emitAquaMove(a *arena.Arena, actor *arena.TankActor, dest geometry.IntPoint, speed int16, kind uint8) {
	a.QueueSceneUpdate().Moves = append(a.QueueSceneUpdate().Moves, arena.MoveEvent{
		Owner:     uint32(actor.ID),
		X:         int16(dest.X),
		Y:         int16(dest.Y),
		Speed:     speed,
		Direction: 8,
		Kind:      kind,
	})
}

func (aq *AquamanBehavior) emitCD(a *arena.Arena, self *arena.TankActor, slot int, changed bool) {
	if aq.borrowed {
		return
	}
	emitCooldownSlot(a, self, aq.skillForSlot(slot), slot, -1, self.CooldownEnd(slot), 0, changed)
}

func (aq *AquamanBehavior) OnSpawn(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	if aq.borrowed {
		return
	}
	self.MP = 100
	self.MaxMP = 100
	aq.shots = 0
	aq.ready = nil
	aq.dash = nil
	aq.rWindow = nil
	self.AddMP(a, 0, true)
	for _, s := range []int{0, 1, 2, 10} {
		self.SetCooldown(s, aq.skillForSlot(s), self.CooldownEnd(s))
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
	ptCheck, hasPT := source.Behavior.(interface {
		ProjectileTargetable(a *arena.Arena, proj *arena.FlightProjectile, target *arena.TankActor, nowMS int64) bool
	})
	for _, tgt := range a.ActorsInOrder() {
		if !tgt.Alive || tgt.Camp == source.Camp {
			continue
		}
		targetable := !tgt.IsUntargetable(a, nowMS)
		if hasPT {
			targetable = ptCheck.ProjectileTargetable(a, proj, tgt, nowMS)
		}
		if !targetable {
			continue
		}
		if source.IsMapTurret && proj.TargetID != 0 && tgt.ID != proj.TargetID {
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
		ls := proj.Lifesteal
		if proj.SourceGeneration != self.Generation {
			ls = nil
		}
		_, _ = self.Damage(a, target, proj.Raw, arena.DamageOptions{
			School:           combatmath.SchoolPhysical,
			SkillID:          proj.SkillTemplate,
			Basic:            true,
			BulletID:         proj.ID,
			Reflected:        proj.Reflected,
			Lifesteal:        ls,
			AttackerAP:       proj.AttackerAP,
			SourceGeneration: proj.SourceGeneration,
			HasSourceGen:     true,
		}, nowMS)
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
	self.SetCooldown(10, 385401, nowMS+self.SkillCooldown(a, 8000, 10))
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
	radiusDec := decAdd(a.DecCtx, pycompat.DecimalFromInt(120), decMul(a.DecCtx, pycompat.DecimalFromInt(240), ratioDec))
	radiusFloat := 120.0 + 240.0*math.Min(1.0, float64(max64(0, nowMS-cast.begin.AtMS))/3000.0)
	pos := self.PositionAt(nowMS)
	posInt := intPoint(pos)
	a.QueueSceneUpdate().Skills = append(a.QueueSceneUpdate().Skills, arena.SkillEvent{
		Owner: uint32(self.ID), SkillID: 385301,
		SX: int16(posInt.X), SY: int16(posInt.Y), DX: int16(posInt.X), DY: int16(posInt.Y),
	})
	onePlusRatio := decAdd(a.DecCtx, pycompat.DecimalFromInt(1), ratioDec)
	raw := decMul(a.DecCtx, decMulStr(a.DecCtx, cast.power, "1.145"), onePlusRatio)
	for _, tgt := range a.ActorsInOrder() {
		if !tgt.Alive || tgt.Camp == self.Camp || !tgt.IsAreaTargetable(a, nowMS) {
			continue
		}
		if tgt.NPCTemplateID == 20006 || tgt.NPCTemplateID == 20017 || tgt.NPCTemplateID == 353201 ||
			tgt.TankID == 20006 || tgt.TankID == 20017 || tgt.TankID == 353201 {
			continue
		}
		dist := geometry.Dist(pos, tgt.PositionAt(nowMS))
		if distDec, errD := pycompat.ParseDecimal(strconv.FormatFloat(dist, 'g', -1, 64)); errD == nil {
			if distDec.Cmp(radiusDec) > 0 {
				continue
			}
		} else if dist > radiusFloat {
			continue
		}
		_, _ = self.Damage(a, tgt, raw, arena.DamageOptions{School: combatmath.SchoolPhysical, SkillID: 385301}, nowMS)
		tgt.ApplyBuff(a, arena.BuffSpec{TemplateID: 385302, SourceID: self.ID}, nowMS)
		tgt.ApplyBuff(a, arena.BuffSpec{TemplateID: 385303, SourceID: self.ID}, nowMS)
	}
	self.SetCooldown(2, 385301, self.CooldownEnd(2))
	aq.emitCD(a, self, 2, true)
	if !aq.borrowed && (a.ActiveCaster != self || a.CurrentSlot != 2 || a.DamageContextID == 0) {
		aq.emitCD(a, self, 2, false)
	}
	self.SyncSpeed(a, nowMS)
}

func (aq *AquamanBehavior) Interrupt(a *arena.Arena, self *arena.TankActor, _ string, nowMS int64) {
	if aq.ready != nil && !self.Alive {
		aq.ready = nil
		for _, tmpl := range aquamanCharge {
			self.RemoveBuffByTemplate(a, tmpl, nowMS)
		}
		self.SetCooldown(2, 385301, self.CooldownEnd(2))
		aq.emitCD(a, self, 2, true)
	}
	if aq.dash != nil {
		aq.dash = nil
		self.ForcedUntil.Set(nowMS)
		self.StopPosition(a, nowMS, false)
		self.RemoveBuffByTemplate(a, 385202, nowMS)
		emitAquaMove(a, self, self.Position, 0, 5)
	}
	if !self.Alive && aq.rWindow != nil {
		aq.endR(a, self, nowMS)
	}
	self.SyncSpeed(a, nowMS)
}

func (aq *AquamanBehavior) OnControl(a *arena.Arena, self *arena.TankActor, _ *arena.TankActor, buff *arena.BuffInstance, nowMS int64) {
	if buff == nil {
		return
	}
	et := buff.EffectType
	if et == 0 {
		cat := aq.cat
		if cat == nil {
			cat = a.Catalog
		}
		et = rowInt(buffRow(cat, buff.TemplateID), "nEffectType", 0)
	}
	if et == 30 || et == 35 || et == 66 {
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
	if self.Blocked(a, "attack", nowMS) || self.SkillSealed(a, req.Slot, nowMS) || self.CooldownEnd(req.Slot) > nowMS {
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
		self.SetCooldown(0, aq.skillForSlot(0), nowMS+self.FireIntervalMS(a, nowMS))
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
		if !aq.borrowed && (a.ActiveCaster != self || a.CurrentSlot != 0 || a.DamageContextID == 0) {
			aq.emitCD(a, self, 0, false)
		}
		return true

	case 1:
		self.SetCooldown(1, skillID, nowMS+self.SkillCooldown(a, 8000, 1))
		intended := aimedPoint(start, dest, 480.0, true)
		hadMotion := self.Motion != nil
		body := self.PrepareDisplacement(a, nowMS, false, false)
		bodyPt := start
		if hadMotion && self.Motion == nil {
			bodyPt = ptFromInt(body)
		}
		dur := self.SetMotion(a, bodyPt, intended, 960, 8, 3, nowMS)
		self.ForcedUntil.Set(nowMS + dur)
		dash := &aquaDashState{generation: self.Generation, power: power}
		dash.begin.Set(nowMS)
		dash.end.Set(nowMS + dur)
		a.RegisterDeadline(&dash.begin, &dash.end)
		aq.dash = dash
		self.ApplyBuff(a, arena.BuffSpec{TemplateID: 385202, SourceID: self.ID, DurationMS: dur, HasDuration: true}, nowMS)
		if self.Motion != nil {
			emitAquaMove(a, self, intPoint(self.Motion.Dest), 960, 3)
			a.QueueSceneUpdate().Skills = append(a.QueueSceneUpdate().Skills, arena.SkillEvent{
				Owner: uint32(self.ID), SkillID: 385201,
				SX: int16(start.X), SY: int16(start.Y), DX: int16(intPoint(self.Motion.Dest).X), DY: int16(intPoint(self.Motion.Dest).Y),
			})
		}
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
					_, _ = cur.Damage(ar, tgt, dmg1, arena.DamageOptions{
						School:           combatmath.SchoolPhysical,
						SkillID:          385211,
						SourceGeneration: dash.generation,
						HasSourceGen:     true,
					}, dueMS)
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
					_, _ = owner2.Damage(ar2, tgt, dmg2, arena.DamageOptions{
						School:  combatmath.SchoolPhysical,
						SkillID: 385221,
					}, wMS)
					if ar2.Finished() {
						return
					}
					if tgt.Alive && !tgt.CCImmune(ar2, false, wMS) && !tgt.InStasis(wMS) {
						tBody := tgt.PrepareDisplacement(ar2, wMS, false, false)
						tgt.Position = tgt.MoveDestination(ar2, ptFromInt(tBody), pos, wMS)
						tgt.Motion = nil
						emitAquaMove(ar2, tgt, tgt.Position, 0, 5)
					}
					tgt.ApplyBuff(ar2, arena.BuffSpec{TemplateID: 385223, SourceID: owner2.ID}, wMS)
				}
			})
		})
		if !aq.borrowed && (a.ActiveCaster != self || a.CurrentSlot != 1 || a.DamageContextID == 0) {
			aq.emitCD(a, self, 1, false)
		}
		return true

	case 10:
		phase := 0
		if follow {
			phase = aq.rWindow.phase
			self.RemoveBuffByTemplate(a, 385402, nowMS)
			self.RemoveBuffByTemplate(a, 385412, nowMS)
		}
		rSkillID := 385401 + phase*10
		a.QueueSceneUpdate().Skills = append(a.QueueSceneUpdate().Skills, arena.SkillEvent{
			Owner: uint32(self.ID), SkillID: uint32(rSkillID),
			SX: int16(start.X), SY: int16(start.Y), DX: int16(dest.X), DY: int16(dest.Y),
		})
		coneR := 168.0
		if phase == 2 {
			coneR = 192.0
		}
		raw := decMulStr(a.DecCtx, power, "1.01")
		if phase == 1 {
			raw = decMulStr(a.DecCtx, raw, "1.25")
		} else if phase == 2 {
			raw = decMulStr(a.DecCtx, raw, "1.5625")
		}
		anyHit := false
		for _, tgt := range a.ActorsInOrder() {
			if !tgt.Alive || tgt.Camp == self.Camp || !tgt.IsAreaTargetable(a, nowMS) {
				continue
			}
			if !inCone(tgt.PositionAt(nowMS), start, dest, coneR, 180.0) {
				continue
			}
			out, _ := self.Damage(a, tgt, raw, arena.DamageOptions{
				School:  combatmath.SchoolPhysical,
				SkillID: rSkillID,
			}, nowMS)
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
					tenths := rem * 9
					reduced := tenths / 10
					if r := tenths % 10; r > 5 || (r == 5 && reduced%2 == 1) {
						reduced++
					}
					self.SetCooldown(s, aq.skillForSlot(s), nowMS+reduced)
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
				if tgt.Motion != nil {
					emitAquaMove(a, tgt, intPoint(tgt.Motion.Dest), 240, 1)
				}
			}
		}
		intended := aimedPoint(start, dest, 36.0, true)
		hadMotion := self.Motion != nil
		body := self.PrepareDisplacement(a, nowMS, false, false)
		bodyPt := start
		if hadMotion && self.Motion == nil {
			bodyPt = ptFromInt(body)
		}
		dur := self.SetMotion(a, bodyPt, intended, 240, 8, 3, nowMS)
		self.ForcedUntil.Set(nowMS + dur)
		if self.Motion != nil {
			emitAquaMove(a, self, intPoint(self.Motion.Dest), 240, 3)
		}
		if anyHit && phase < 2 {
			rw := &aquaRWindow{phase: phase + 1}
			rw.end.Set(nowMS + 3000)
			a.RegisterDeadline(&rw.end)
			aq.rWindow = rw
			self.SetCooldown(10, aq.skillForSlot(10), nowMS+500)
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
		if !aq.borrowed && (a.ActiveCaster != self || a.CurrentSlot != 10 || a.DamageContextID == 0) {
			aq.emitCD(a, self, 10, false)
		}
		return true

	default: // slot 2
		self.SetCooldown(2, 385321, nowMS+self.SkillCooldown(a, 15000, 2))
		hadMotion := self.Motion != nil
		body := self.PrepareDisplacement(a, nowMS, false, false)
		if hadMotion && self.Motion == nil {
			self.Position = body
		} else {
			self.Position = intPoint(start)
		}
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
						if rem.Sign() < 0 {
							rem = pycompat.DecimalFromInt(0)
						}
						q, err := ar.Calc.Quantize(rem)
						if err != nil {
							q = rem
						}
						if q.Sign() <= 0 {
							cur.RemoveBuffByTemplate(ar, 385315, dueMS)
							return
						}
						cur.Shields[i].Remaining = q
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
		if !aq.borrowed && (a.ActiveCaster != self || a.CurrentSlot != 2 || a.DamageContextID == 0) {
			aq.emitCD(a, self, 2, false)
		}
		self.SyncSpeed(a, nowMS)
		return true
	}
}
