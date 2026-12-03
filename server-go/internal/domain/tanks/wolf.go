package tanks

import (
	"math"

	"github.com/cockroachdb/apd/v3"

	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/combatmath"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/pycompat"
)

var wolfSlots = map[int]int{0: 314100, 1: 314201, 2: 314301, 10: 314401}

type tauntMobileProvider interface {
	TauntMobile() bool
}

type tauntAttackProvider interface {
	TauntAttack(a *arena.Arena, target *arena.TankActor, nowMS int64)
}

type wolfDash struct {
	previous   arena.Deadline
	power      *apd.Decimal
	bullet     uint32
	generation int
}

type wolfTaunt struct {
	targetID         int
	targetGeneration int
	generation       int
	end              arena.Deadline
	version          int
	motion           *arena.MotionState
}

// WolfBehavior implements tank 10000040 (Werewolf).
type WolfBehavior struct {
	arena.BaseBehavior
	borrowed       bool
	rCount         int
	rNextCharge    arena.Deadline
	passiveReadyAt arena.Deadline
	counterReadyAt arena.Deadline
	dash           *wolfDash
	taunts         map[int]*wolfTaunt
}

// NewWolfBehavior constructs a Wolf tank behavior.
func NewWolfBehavior() arena.TankBehavior {
	return &WolfBehavior{
		rCount: 2,
		taunts: make(map[int]*wolfTaunt),
	}
}

// HandlesSlot0Cast prevents TankActor.executeCast from falling back to BaseBehavior slot 0 on rejection.
func (t *WolfBehavior) HandlesSlot0Cast() bool { return true }

// SetBorrowedMode marks whether this behavior runs as a borrowed Kakashi E executor (wolf_hit).
func (t *WolfBehavior) SetBorrowedMode(borrowed bool) {
	t.borrowed = borrowed
}

// ShiftDeadlines shifts per-cast dash/taunt deadlines on pause/resume without double-shifting Init deadlines.
func (t *WolfBehavior) ShiftDeadlines(deltaMS int64) {
	if deltaMS == 0 {
		return
	}
	if t.dash != nil {
		t.dash.previous.Shift(deltaMS)
	}
	for _, cast := range t.taunts {
		if cast != nil {
			cast.end.Shift(deltaMS)
		}
	}
}

func (t *WolfBehavior) syncRSlot(self *arena.TankActor) {
	if self == nil || self.Cooldowns == nil || t.borrowed {
		return
	}
	cs, ok := self.Cooldowns.Get(10)
	if !ok {
		cs = &arena.CooldownSlot{Slot: 10, SkillID: wolfSlots[10]}
		self.Cooldowns.Set(10, cs)
	}
	if cs.SkillID == 0 {
		cs.SkillID = wolfSlots[10]
	}
	if cs.Charges == nil {
		cs.Charges = &combatmath.Charges{Maximum: 2}
	}
	cs.Charges.Maximum = 2
	cs.Charges.Available = t.rCount
	if t.rNextCharge.Active {
		cs.NextCharge.Set(t.rNextCharge.AtMS)
	} else {
		cs.NextCharge.Clear()
	}
}

func (t *WolfBehavior) Init(a *arena.Arena, self *arena.TankActor) {
	a.RegisterDeadline(&t.rNextCharge, &t.passiveReadyAt, &t.counterReadyAt)
	t.syncRSlot(self)
}

// CooldownPacket returns the active cooldown packet for slot, preserving charge fields on slot 10.
func (t *WolfBehavior) CooldownPacket(_ *arena.Arena, self *arena.TankActor, slot int, _ int64) *arena.Packet {
	sid, ok := wolfSlots[slot]
	if !ok {
		return nil
	}
	cnt := int8(-1)
	var next int64
	if slot == 10 {
		cnt = int8(t.rCount)
		if t.rNextCharge.Active {
			next = t.rNextCharge.AtMS
		}
	}
	pkt := arena.EncodeCooldown(uint32(sid), uint8(slot), cnt, uint64(max64(0, self.CooldownEnd(slot))), uint64(max64(0, next)), uint32(self.ID))
	return &pkt
}

func (t *WolfBehavior) emitCD(a *arena.Arena, self *arena.TankActor, slot int) {
	cnt := -1
	var next int64
	if slot == 10 {
		cnt = t.rCount
		if t.rNextCharge.Active {
			next = t.rNextCharge.AtMS
		}
	}
	emitCooldownSlot(a, self, wolfSlots[slot], slot, int8(cnt), self.CooldownEnd(slot), next, false)
}

func emitWolfMove(a *arena.Arena, actor *arena.TankActor, dest geometry.IntPoint, speed int16, kind uint8) {
	a.QueueSceneUpdate().Moves = append(a.QueueSceneUpdate().Moves, arena.MoveEvent{
		Owner:     uint32(actor.ID),
		X:         int16(dest.X),
		Y:         int16(dest.Y),
		Speed:     speed,
		Direction: 8,
		Kind:      kind,
	})
}

func (t *WolfBehavior) OnSpawn(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	a.RegisterDeadline(&t.rNextCharge, &t.passiveReadyAt, &t.counterReadyAt)
	t.passiveReadyAt.Clear()
	t.counterReadyAt.Clear()
	t.syncRSlot(self)
	applyBuffIDs(a, self, self, nowMS, 314101, 314102, 314103, 314104)
}

func (t *WolfBehavior) Update(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	for t.rNextCharge.Active && nowMS >= t.rNextCharge.AtMS {
		if t.rCount < 2 {
			t.rCount++
		}
		if t.rCount < 2 {
			t.rNextCharge.Set(t.rNextCharge.AtMS + self.SkillCooldown(a, 8000, -1))
		} else {
			t.rNextCharge.Clear()
		}
		t.syncRSlot(self)
		t.emitCD(a, self, 10)
	}
}

func (t *WolfBehavior) Blocked(a *arena.Arena, self *arena.TankActor, action string, nowMS int64) bool {
	return t.dash != nil || t.BaseBehavior.Blocked(a, self, action, nowMS)
}

func (t *WolfBehavior) endDash(a *arena.Arena, self *arena.TankActor, hit bool, nowMS int64) {
	if t.dash == nil {
		return
	}
	cast := t.dash
	t.dash = nil
	self.Position = intPoint(self.PositionAt(nowMS))
	self.Motion = nil
	self.ForcedUntil.Set(nowMS)
	emitWolfMove(a, self, self.Position, 0, 5)
	if hit {
		a.QueueSceneUpdate().BlownBullets = append(a.QueueSceneUpdate().BlownBullets, cast.bullet)
	} else {
		a.QueueSceneUpdate().ExpiredBullets = append(a.QueueSceneUpdate().ExpiredBullets, cast.bullet)
	}
	removeBuffIDs(a, self, nowMS, 314202)
}

func (t *WolfBehavior) endTaunt(a *arena.Arena, self, target *arena.TankActor, cast *wolfTaunt, nowMS int64) {
	delete(t.taunts, target.ID)
	if target.Generation != cast.targetGeneration || target.BuffSource(314303) != self.ID {
		return
	}
	if target.HasBuff(314303, nowMS) && target.BuffVersion(314303) != cast.version {
		return
	}
	removeBuffIDs(a, target, nowMS, 314303, 314304, 314305)
	if target.Motion != nil && target.Motion == cast.motion {
		target.Position = intPoint(target.PositionAt(nowMS))
		target.Motion = nil
		target.ForcedUntil.Set(nowMS)
		emitWolfMove(a, target, target.Position, 0, 5)
	}
}

func (t *WolfBehavior) Interrupt(a *arena.Arena, self *arena.TankActor, _ string, nowMS int64) {
	t.endDash(a, self, false, nowMS)
	if !self.Alive {
		for _, tgt := range a.ActorsInOrder() {
			if cast, ok := t.taunts[tgt.ID]; ok {
				t.endTaunt(a, self, tgt, cast, nowMS)
			}
		}
	}
}

func (t *WolfBehavior) hit(a *arena.Arena, self, target *arena.TankActor, raw *apd.Decimal, ownRatio string, space, basic, current, reflected bool, nowMS int64) {
	missing := decSub(a.DecCtx, self.MaxHP, self.HP)
	if t.borrowed {
		_, _ = self.Damage(a, target, raw, arena.DamageOptions{
			School:    combatmath.SchoolPhysical,
			Basic:     basic,
			Reflected: reflected,
		}, nowMS)
		if ownRatio != "" && target.Alive {
			_, _ = self.Damage(a, target, decMulStr(a.DecCtx, missing, ownRatio), arena.DamageOptions{
				School:      combatmath.SchoolTrue,
				SkipPassive: true,
			}, nowMS)
		}
		return
	}
	targetHP := target.HP
	vamp := pycompat.MustDecimal("0.25")
	if !basic && self.MaxHP != nil && self.MaxHP.Sign() > 0 {
		// Python order: D('.25') + D('.25') * missing / self.max_hp
		num := decMulStr(a.DecCtx, missing, "0.25")
		ratio := new(apd.Decimal)
		_ = a.DecCtx.Quo(ratio, num, self.MaxHP)
		vamp = decAdd(a.DecCtx, vamp, ratio)
	}
	var ls *apd.Decimal
	if current {
		ls = vamp
	}
	out, _ := self.Damage(a, target, raw, arena.DamageOptions{
		School:    combatmath.SchoolPhysical,
		Basic:     basic,
		Reflected: reflected,
		Lifesteal: ls,
	}, nowMS)
	lost := out.Applied && out.Result.HPLoss != nil && out.Result.HPLoss.Sign() > 0
	if ownRatio != "" && target.Alive {
		out2, _ := self.Damage(a, target, decMulStr(a.DecCtx, missing, ownRatio), arena.DamageOptions{
			School:    combatmath.SchoolTrue,
			Reflected: reflected,
			Lifesteal: ls,
		}, nowMS)
		if out2.Applied && out2.Result.HPLoss != nil && out2.Result.HPLoss.Sign() > 0 {
			lost = true
		}
	}
	ready := !t.passiveReadyAt.Active || nowMS >= t.passiveReadyAt.AtMS
	bonus := space || (!basic && lost && current && ready)
	if bonus {
		if current {
			t.passiveReadyAt.Set(nowMS + 250)
		}
		if target.Alive {
			_, _ = self.Damage(a, target, decMulStr(a.DecCtx, targetHP, "0.05"), arena.DamageOptions{
				School:    combatmath.SchoolTrue,
				Reflected: reflected,
				Lifesteal: ls,
			}, nowMS)
		}
		if current {
			applyBuffIDs(a, self, self, nowMS, 314112)
		}
	}
}

func (t *WolfBehavior) castR(a *arena.Arena, self *arena.TankActor, reflected bool, nowMS int64) {
	pos := self.PositionAt(nowMS)
	emitSkillScene(a, self, 314401, pos, pos, 0)
	power := self.CombatStat(a, "iAttack", nowMS)
	for _, tgt := range areaEnemyTargets(a, self, pos, -1, nowMS) {
		if geometry.Dist(self.PositionAt(nowMS), tgt.PositionAt(nowMS)) <= 168 {
			t.hit(a, self, tgt, power, "0.05", false, false, true, reflected, nowMS)
		}
	}
}

func (t *WolfBehavior) OnBasicDamage(a *arena.Arena, self, source *arena.TankActor, hit arena.HitOutcome, nowMS int64) {
	if t.borrowed || !self.Alive || (t.counterReadyAt.Active && nowMS < t.counterReadyAt.AtMS) {
		return
	}
	t.counterReadyAt.Set(nowMS + 250)
	if a.RNG.Float64() >= 0.25 {
		return
	}
	gen := self.Generation
	ownerID := self.ID
	a.Queue(nowMS+50, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(ownerID)
		if ok && cur.Alive && cur.Generation == gen {
			t.castR(ar, cur, true, dueMS)
		}
	})
	applyBuffIDs(a, self, self, nowMS, 314121, 314122)
}

func (t *WolfBehavior) taunt(a *arena.Arena, self, target *arena.TankActor, nowMS int64) {
	if target.CCImmune(a, false, nowMS) {
		return
	}
	applyBuffDur(a, self, target, 314303, 3000, nowMS)
	buff303, ok := target.BuffByTemplate(314303, nowMS)
	if !ok {
		return
	}
	endMS := buff303.End.AtMS
	applyBuffDur(a, self, target, 314304, 3000, nowMS)
	applyBuffDur(a, self, target, 314305, 3000, nowMS)
	target.PrepareDisplacement(a, nowMS, true, false)
	cast := &wolfTaunt{
		targetID:         target.ID,
		targetGeneration: target.Generation,
		generation:       self.Generation,
		version:          target.BuffVersion(314303),
	}
	cast.end.Set(endMS)
	t.taunts[target.ID] = cast
	t.stepTaunt(a, self.ID, cast, nowMS)
}

func (t *WolfBehavior) stepTaunt(a *arena.Arena, ownerID int, cast *wolfTaunt, nowMS int64) {
	cur, ok := a.Actor(ownerID)
	tgt, okT := a.Actor(cast.targetID)
	if !ok || !okT || t.taunts[tgt.ID] != cast {
		return
	}
	if !cur.Alive || cur.Generation != cast.generation || !tgt.Alive || tgt.Generation != cast.targetGeneration || nowMS >= cast.end.AtMS || !tgt.HasBuff(314303, nowMS) || tgt.BuffVersion(314303) != cast.version {
		t.endTaunt(a, cur, tgt, cast, nowMS)
		return
	}
	pos := tgt.PositionAt(nowMS)
	dest := cur.PositionAt(nowMS)
	isNPC := tgt.IsNPC || tgt.IsSummon || tgt.NPCTemplateID != 0
	canMove := !isNPC
	if isNPC {
		if mp, ok := tgt.Behavior.(tauntMobileProvider); ok && mp.TauntMobile() {
			canMove = true
		}
	}
	if canMove {
		types := tgt.BuffTypes(a, nowMS)
		_, ok30 := types[30]
		_, ok36 := types[36]
		if !ok30 && !ok36 {
			if geometry.Dist(pos, dest) > 72 {
				spd := float64(pycompat.Round(float64(rowInt(tgt.Stats, "iSpeed", 180)) * 0.15))
				if spd < 1 {
					spd = 1
				}
				origin := ptFromInt(tgt.PrepareDisplacement(a, nowMS, false, false))
				rem := math.Max(0, geometry.Dist(origin, dest)-72)
				stepDist := math.Min(rem, spd*float64(min64(100, cast.end.AtMS-nowMS))/1000.0)
				end := aimedPoint(origin, dest, stepDist, false)
				dur := tgt.SetMotion(a, origin, end, spd, 8, 1, nowMS)
				tgt.ForcedUntil.Set(nowMS + dur)
				cast.motion = tgt.Motion
				if tgt.Motion != nil {
					emitWolfMove(a, tgt, intPoint(tgt.Motion.Dest), int16(spd), 1)
				}
			}
		}
	}
	if !cur.IsUntargetable(a, nowMS) && geometry.Dist(pos, dest) <= float64(rowInt(tgt.Stats, "nFireRange", 480)) {
		if _, hasWall := a.Map.WallContact(pos, dest, 0, nil, false); !hasWall && tgt.Behavior != nil {
			prevForced := a.ForcedBasicActor
			prevCaster := a.ActiveCaster
			prevSlot := a.CurrentSlot
			prevDmgID := a.DamageContextID
			a.ForcedBasicActor = tgt.ID
			// Leave ActiveCaster nil so taunted tanks emit their own S1572 cooldown packet
			// just like Python target.cast(0, ...).
			a.ActiveCaster = nil
			a.CurrentSlot = 0
			a.DamageContextID = 0
			if isNPC {
				if ap, ok := tgt.Behavior.(tauntAttackProvider); ok {
					ap.TauntAttack(a, cur, nowMS)
				}
			} else if !tgt.Blocked(a, "attack", nowMS) {
				startInt := intPoint(pos)
				destInt := intPoint(dest)
				casted := tgt.Behavior.Cast(a, tgt, arena.CastRequest{
					Slot:     0,
					Start:    startInt,
					Dest:     destInt,
					TargetID: cur.ID,
				}, nowMS)
				if !casted && !tgt.SkillSealed(a, 0, nowMS) && nowMS >= tgt.CooldownEnd(0) && startInt != destInt {
					handlesSlot0 := false
					if sc, ok := tgt.Behavior.(interface{ HandlesSlot0Cast() bool }); ok && sc.HandlesSlot0Cast() {
						handlesSlot0 = true
					}
					if !handlesSlot0 {
						tgt.SetCooldown(0, tgt.BasicSkillID, nowMS+tgt.FireIntervalMS(a, nowMS))
						startPt := ptFromInt(startInt)
						tgt.Shoot(a, ptFromInt(destInt), arena.ShootOptions{
							SkillTemplate: tgt.BasicSkillID,
							School:        combatmath.SchoolPhysical,
							Basic:         true,
							Start:         &startPt,
						}, nowMS)
						a.EmitPacket(tgt.CooldownPacket(a, 0, nowMS))
					}
				}
			}
			a.ForcedBasicActor = prevForced
			a.ActiveCaster = prevCaster
			a.CurrentSlot = prevSlot
			a.DamageContextID = prevDmgID
		}
	}
	a.Queue(min64(nowMS+100, cast.end.AtMS), func(ar *arena.Arena, dueMS int64) {
		t.stepTaunt(ar, ownerID, cast, dueMS)
	})
}

func (t *WolfBehavior) OnBulletHit(a *arena.Arena, self, target *arena.TankActor, proj *arena.FlightProjectile, _ arena.HitOutcome, nowMS int64) {
	// Basic attack damage and 0.25 lifesteal are handled by Shoot; OnBulletHit avoids double-hit.
}

func (t *WolfBehavior) Cast(a *arena.Arena, self *arena.TankActor, req arena.CastRequest, nowMS int64) bool {
	slot := req.Slot
	skillID, ok := wolfSlots[slot]
	if !ok || self.Blocked(a, "attack", nowMS) || self.SkillSealed(a, slot, nowMS) || nowMS < self.CooldownEnd(slot) {
		return false
	}
	start := ptFromInt(req.Start)
	dest := ptFromInt(req.Dest)
	if (slot == 10 && t.rCount == 0) || ((slot == 0 || slot == 1) && start == dest) {
		return false
	}
	emitAfter := !t.borrowed && (a.ActiveCaster != self || a.CurrentSlot != slot || a.DamageContextID == 0)
	power := self.CombatStat(a, "iAttack", nowMS)
	baseCD := map[int]int64{0: self.FireIntervalMS(a, nowMS), 1: 6000, 2: 30000, 10: 4000}[slot]
	self.SetCooldown(slot, skillID, nowMS+self.SkillCooldown(a, baseCD, slot))
	if slot == 0 {
		self.Shoot(a, dest, arena.ShootOptions{
			SkillTemplate: 314100,
			School:        combatmath.SchoolPhysical,
			Basic:         true,
			Raw:           power,
			Start:         &start,
			Lifesteal:     pycompat.MustDecimal("0.25"),
		}, nowMS)
		if emitAfter {
			t.emitCD(a, self, 0)
		}
		return true
	}
	if slot == 10 {
		t.rCount--
		if !t.rNextCharge.Active {
			t.rNextCharge.Set(nowMS + self.SkillCooldown(a, 8000, -1))
		}
		t.syncRSlot(self)
		t.castR(a, self, false, nowMS)
		if emitAfter {
			t.emitCD(a, self, 10)
		}
		return true
	}
	emitSkillScene(a, self, skillID, start, dest, 0)
	if slot == 1 {
		end := aimedPoint(start, dest, 360, true)
		oldMotion := self.Motion
		prep := self.PrepareDisplacement(a, nowMS, false, false)
		origin := start
		if oldMotion != nil && self.Motion == nil {
			origin = ptFromInt(prep)
		}
		dur := self.SetMotion(a, origin, end, 720, 8, 3, nowMS)
		self.ForcedUntil.Set(nowMS + dur)
		bulletID := a.NewObjectID(2)
		dash := &wolfDash{power: power, bullet: bulletID, generation: self.Generation}
		dash.previous.Set(nowMS)
		t.dash = dash
		applyBuffIDs(a, self, self, nowMS, 314202)
		if self.Motion != nil {
			emitFireScene(a, bulletID, self, start, self.Motion.Dest, 720, 314201)
			emitWolfMove(a, self, intPoint(self.Motion.Dest), 720, 3)
		}
		t.stepDash(a, self.ID, dash, nowMS+min64(20, dur))
	} else {
		for _, tgt := range areaEnemyTargets(a, self, start, -1, nowMS) {
			if geometry.Dist(start, tgt.PositionAt(nowMS)) <= 192 {
				t.hit(a, self, tgt, decMulStr(a.DecCtx, power, "2.68"), "0.1", true, false, true, false, nowMS)
				if a.Finished() {
					break
				}
				if tgt.Alive {
					t.taunt(a, self, tgt, nowMS)
				}
			}
		}
	}
	if emitAfter {
		t.emitCD(a, self, slot)
	}
	return true
}

func (t *WolfBehavior) stepDash(a *arena.Arena, ownerID int, dash *wolfDash, atMS int64) {
	a.Queue(atMS, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(ownerID)
		if !ok || t.dash != dash || !cur.Alive || cur.Generation != dash.generation {
			return
		}
		start := cur.PositionAt(dash.previous.AtMS)
		end := cur.PositionAt(dueMS)
		var best *arena.TankActor
		bestF := math.Inf(1)
		for _, tgt := range ar.ActorsInOrder() {
			if !tgt.Alive || tgt.Camp == cur.Camp || tgt.IsUntargetable(ar, dueMS) {
				continue
			}
			if f, okC := arena.ActorContact(start, end, tgt, dash.previous.AtMS, dueMS, geometry.TankContactRadius); okC {
				if best == nil || f < bestF || (f == bestF && tgt.ID < best.ID) {
					bestF = f
					best = tgt
				}
			}
		}
		if best != nil {
			impact := ptFromInt(intPoint(geometry.PointAt(start, end, bestF)))
			cur.Position = cur.StopPositionAt(ar, dueMS, impact, false)
			cur.Motion = nil
			ar.EmitPacket(arena.EncodeStopMove(ar.SceneID, uint32(cur.ID), int16(cur.Position.X), int16(cur.Position.Y)))
			t.endDash(ar, cur, true, dueMS)
			t.hit(ar, cur, best, decMulStr(ar.DecCtx, dash.power, "1.67"), "0.05", false, false, true, false, dueMS)
			applyBuffIDs(ar, cur, best, dueMS, 314212, 314213)
			emitSkillScene(ar, cur, 314211, impact, best.PositionAt(dueMS), best.ID)
			return
		}
		if cur.Motion == nil || dueMS >= cur.Motion.End.AtMS {
			t.endDash(ar, cur, false, dueMS)
			return
		}
		dash.previous.Set(dueMS)
		t.stepDash(ar, ownerID, dash, min64(dueMS+20, cur.Motion.End.AtMS))
	})
}
