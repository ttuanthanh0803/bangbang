package tanks

import (
	"github.com/cockroachdb/apd/v3"

	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/combatmath"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/pycompat"
)

var baymaxSlots = map[int]int{0: 347100, 1: 347201, 2: 347301, 10: 347401}

type baymaxCast struct {
	slot             int
	targetID         int
	targetGeneration int
	generation       int
	power            *apd.Decimal
	maxHP            *apd.Decimal
	dest             geometry.Point
	version          int
	guardVersion     int
	previous         arena.Deadline
	end              arena.Deadline
	hits             map[arena.ActorGenKey]bool
}

// BaymaxBehavior implements tank 10000073 (Baymax).
type BaymaxBehavior struct {
	arena.BaseBehavior
	borrowed       bool
	eCount         int
	eNextCharge    arena.Deadline
	passiveReadyAt arena.Deadline
	ready          *baymaxCast
	dash           *baymaxCast
	link           *baymaxCast
	form           *baymaxCast
}

// NewBaymaxBehavior constructs a Baymax tank behavior.
func NewBaymaxBehavior() arena.TankBehavior {
	return &BaymaxBehavior{
		eCount: 3,
	}
}

// HandlesSlot0Cast prevents TankActor.executeCast from falling back to generic slot 0 on rejection.
func (t *BaymaxBehavior) HandlesSlot0Cast() bool { return true }

// IsReady reports whether Baymax is winding up or dashing with Space (347301).
func (t *BaymaxBehavior) IsReady() bool { return t.ready != nil || t.dash != nil }

// SetBorrowedMode marks whether this behavior runs as a borrowed Kakashi E executor.
func (t *BaymaxBehavior) SetBorrowedMode(borrowed bool) {
	t.borrowed = borrowed
}

// ShiftDeadlines shifts active Baymax deadlines on pause/resume (Arena.ShiftAll).
func (t *BaymaxBehavior) ShiftDeadlines(deltaMS int64) {
	if deltaMS == 0 {
		return
	}
	t.eNextCharge.Shift(deltaMS)
	t.passiveReadyAt.Shift(deltaMS)
	if t.dash != nil {
		t.dash.previous.Shift(deltaMS)
	}
	if t.form != nil {
		t.form.end.Shift(deltaMS)
	}
}

// ReduceENextCharge implements arena.ENextChargeReducer for Guild skill 3300.
func (t *BaymaxBehavior) ReduceENextCharge(_ *arena.Arena, self *arena.TankActor, deltaMS, nowMS int64) bool {
	if t.eNextCharge.Active {
		t.eNextCharge.Set(max64(nowMS, t.eNextCharge.AtMS-deltaMS))
	}
	t.syncESlot(self)
	return true
}

// AddResource implements arena.ResourceProvider for external MP grants/drains.
func (t *BaymaxBehavior) AddResource(a *arena.Arena, self *arena.TankActor, delta int, nowMS int64) {
	t.resource(a, self, delta, nowMS)
}

func (t *BaymaxBehavior) skillForSlot(slot int) (int, bool) {
	sk, ok := baymaxSlots[slot]
	if !ok {
		return 0, false
	}
	if slot == 10 && t.link != nil {
		return 347421, true
	}
	return sk, true
}

func (t *BaymaxBehavior) syncESlot(self *arena.TankActor) {
	if self == nil || self.Cooldowns == nil || t.borrowed {
		return
	}
	cs, ok := self.Cooldowns.Get(1)
	if !ok {
		cs = &arena.CooldownSlot{Slot: 1, SkillID: baymaxSlots[1]}
		self.Cooldowns.Set(1, cs)
	}
	if cs.SkillID == 0 {
		cs.SkillID = baymaxSlots[1]
	}
	if cs.Charges == nil {
		cs.Charges = &combatmath.Charges{Maximum: 3}
	}
	cs.Charges.Maximum = 3
	cs.Charges.Available = t.eCount
	if t.eNextCharge.Active {
		cs.NextCharge.Set(t.eNextCharge.AtMS)
	} else {
		cs.NextCharge.Clear()
	}
}

func (t *BaymaxBehavior) syncLinkSlot(self *arena.TankActor) {
	if self == nil || self.Cooldowns == nil || t.borrowed {
		return
	}
	sk, ok := t.skillForSlot(10)
	if !ok {
		return
	}
	if cs, has := self.Cooldowns.Get(10); has {
		cs.SkillID = sk
	} else {
		self.Cooldowns.Set(10, &arena.CooldownSlot{Slot: 10, SkillID: sk})
	}
}

// CooldownPacket returns the active MsgSBattleCooldown (1572) packet for slot.
func (t *BaymaxBehavior) CooldownPacket(_ *arena.Arena, self *arena.TankActor, slot int, _ int64) *arena.Packet {
	sk, ok := t.skillForSlot(slot)
	if !ok {
		return nil
	}
	cnt := int8(-1)
	var next int64
	if slot == 1 {
		cnt = int8(t.eCount)
		if t.eNextCharge.Active {
			next = t.eNextCharge.AtMS
		}
	}
	pkt := arena.EncodeCooldown(uint32(sk), uint8(slot), cnt, uint64(self.CooldownEnd(slot)), uint64(next), uint32(self.ID))
	return &pkt
}

func (t *BaymaxBehavior) emitCD(a *arena.Arena, self *arena.TankActor, slot int, changed bool) {
	if t.borrowed {
		return
	}
	sk, ok := t.skillForSlot(slot)
	if !ok {
		return
	}
	cnt := int8(-1)
	var next int64
	if slot == 1 {
		cnt = int8(t.eCount)
		if t.eNextCharge.Active {
			next = t.eNextCharge.AtMS
		}
	}
	emitCooldownSlot(a, self, sk, slot, cnt, self.CooldownEnd(slot), next, changed)
}

func (t *BaymaxBehavior) emitLinkSlot(a *arena.Arena, self *arena.TankActor) {
	if t.borrowed {
		return
	}
	if self.ID == 1 {
		t.emitCD(a, self, 10, true)
	}
	t.emitCD(a, self, 10, false)
}

func emitBaymaxMove(a *arena.Arena, actor *arena.TankActor, dest geometry.IntPoint, speed int16, kind uint8) {
	a.QueueSceneUpdate().Moves = append(a.QueueSceneUpdate().Moves, arena.MoveEvent{
		Owner:     uint32(actor.ID),
		X:         int16(dest.X),
		Y:         int16(dest.Y),
		Speed:     speed,
		Direction: 8,
		Kind:      kind,
	})
}

func (t *BaymaxBehavior) superBlocked(a *arena.Arena, self *arena.TankActor, action string, nowMS int64) bool {
	savedReady, savedDash := t.ready, t.dash
	t.ready, t.dash = nil, nil
	blocked := self.Blocked(a, action, nowMS)
	t.ready, t.dash = savedReady, savedDash
	return blocked
}

func (t *BaymaxBehavior) resource(a *arena.Arena, self *arena.TankActor, delta int, nowMS int64) {
	if self.InStasis(nowMS) {
		return
	}
	maxMP := rowInt(self.Stats, "iMp", 100)
	old := self.MP
	next := old + delta
	if next < 0 {
		next = 0
	} else if next > maxMP {
		next = maxMP
	}
	self.MP = next
	if next != old {
		a.QueueSceneUpdate().MP = append(a.QueueSceneUpdate().MP, arena.ValueEvent{Owner: uint32(self.ID), Value: int32(next)})
	}
}

func (t *BaymaxBehavior) OnSpawn(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	if t.borrowed {
		return
	}
	self.MaxMP = rowInt(self.Stats, "iMp", 100)
	self.MP = self.MaxMP
	t.ready = nil
	t.dash = nil
	t.link = nil
	t.form = nil
	t.syncESlot(self)
	t.syncLinkSlot(self)
	applyBuffIDs(a, self, self, nowMS, 347101)
	a.QueueSceneUpdate().MP = append(a.QueueSceneUpdate().MP, arena.ValueEvent{Owner: uint32(self.ID), Value: int32(self.MP)})
	if t.passiveReadyAt.Active && t.passiveReadyAt.AtMS > nowMS {
		applyBuffDur(a, self, self, 347103, t.passiveReadyAt.AtMS-nowMS, nowMS)
	}
	t.emitLinkSlot(a, self)
	t.stepMP(a, self.ID, self.Generation, nowMS+1000)
}

func (t *BaymaxBehavior) stepMP(a *arena.Arena, ownerID, gen int, atMS int64) {
	a.Queue(atMS, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(ownerID)
		if !ok || !cur.Alive || cur.Generation != gen {
			return
		}
		t.stepMP(ar, ownerID, gen, dueMS+1000)
		t.resource(ar, cur, 5, dueMS)
	})
}

func (t *BaymaxBehavior) emergency(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	if t.borrowed || !self.Alive || (t.passiveReadyAt.Active && t.passiveReadyAt.AtMS > nowMS) {
		return
	}
	pos := self.PositionAt(nowMS)
	var best *arena.TankActor
	var bestRatio *apd.Decimal
	for _, ac := range a.ActorsInOrder() {
		if !ac.Alive || ac.Camp != self.Camp || ac.IsMapObject || ac.MaxHP == nil || ac.MaxHP.Sign() <= 0 {
			continue
		}
		if ac.HP.Cmp(decMulStr(a.DecCtx, ac.MaxHP, "0.3")) > 0 || geometry.Dist(pos, ac.PositionAt(nowMS)) > 360 {
			continue
		}
		rDec := new(apd.Decimal)
		_ = a.DecCtx.Quo(rDec, ac.HP, ac.MaxHP)
		cmp := -1
		if bestRatio != nil {
			cmp = rDec.Cmp(bestRatio)
		}
		if best == nil || cmp < 0 || (cmp == 0 && ac.ID < best.ID) {
			bestRatio = rDec
			best = ac
		}
	}
	if best == nil {
		return
	}
	t.passiveReadyAt.Set(nowMS + 30000)
	applyBuffIDs(a, self, self, nowMS, 347103)
	applyBuffIDs(a, self, best, nowMS, 347102, 347104)
	_, _ = best.RestoreHP(a, decMulStr(a.DecCtx, self.CombatStat(a, "iAttack", nowMS), "4.5"), self, nowMS)
}

// EmergencyCheck performs an immediate emergency rescue check when any actor takes damage, matching tank_actions.damage.
func (t *BaymaxBehavior) EmergencyCheck(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	if !t.borrowed {
		t.emergency(a, self, nowMS)
	}
}

func (t *BaymaxBehavior) validLink(a *arena.Arena, self *arena.TankActor, nowMS int64) bool {
	if t.link == nil || !self.Alive || self.MP <= 0 {
		return false
	}
	tgt, ok := a.Actor(t.link.targetID)
	if !ok || !tgt.Alive || tgt.Generation != t.link.targetGeneration || !tgt.HasBuff(347401, nowMS) || tgt.BuffVersion(347401) != t.link.version {
		return false
	}
	return geometry.Dist(self.PositionAt(nowMS), tgt.PositionAt(nowMS)) <= 360
}

func (t *BaymaxBehavior) endLink(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	t.endLinkWithCD(a, self, nowMS, true)
}

func (t *BaymaxBehavior) endLinkWithCD(a *arena.Arena, self *arena.TankActor, nowMS int64, emitS1572 bool) {
	cast := t.link
	t.link = nil
	if cast == nil {
		return
	}
	t.syncLinkSlot(self)
	removeBuffIDs(a, self, nowMS, 347402)
	if tgt, ok := a.Actor(cast.targetID); ok && tgt.BuffVersion(347401) == cast.version {
		removeBuffIDs(a, tgt, nowMS, 347401)
	}
	if !t.borrowed {
		if self.ID == 1 {
			t.emitCD(a, self, 10, true)
		}
		if emitS1572 {
			t.emitCD(a, self, 10, false)
		}
	}
}

func (t *BaymaxBehavior) clearGuard(a *arena.Arena, cast *baymaxCast, nowMS int64) {
	if tgt, ok := a.Actor(cast.targetID); ok && tgt.BuffVersion(347303) == cast.guardVersion {
		removeBuffIDs(a, tgt, nowMS, 347303)
	}
}

func (t *BaymaxBehavior) Interrupt(a *arena.Arena, self *arena.TankActor, _ string, nowMS int64) {
	cast := t.ready
	if cast == nil {
		cast = t.dash
	}
	if cast != nil {
		wasDash := t.dash != nil
		t.ready = nil
		t.dash = nil
		if wasDash {
			self.Position = self.StopPosition(a, nowMS, false)
			self.Motion = nil
			self.ForcedUntil.Clear()
			emitBaymaxMove(a, self, self.Position, 0, 5)
		}
		t.clearGuard(a, cast, nowMS)
		removeBuffIDs(a, self, nowMS, 347302)
		a.EmitPacket(arena.EncodeInterrupt(uint32(self.ID), 347301))
	}
	if !self.Alive {
		t.endLink(a, self, nowMS)
		t.form = nil
	}
	self.SyncSpeed(a, nowMS)
}

func (t *BaymaxBehavior) OnTargetDeath(a *arena.Arena, self, target *arena.TankActor, nowMS int64) {
	if t.link != nil && t.link.targetID == target.ID {
		t.endLink(a, self, nowMS)
	}
	cast := t.ready
	if cast == nil {
		cast = t.dash
	}
	if cast != nil && cast.targetID == target.ID {
		t.Interrupt(a, self, "target_death", nowMS)
	}
}

func (t *BaymaxBehavior) SpeedOverride(a *arena.Arena, self *arena.TankActor, nowMS int64) (float64, bool) {
	if t.ready != nil {
		return 0, true
	}
	return 0, false
}

func (t *BaymaxBehavior) Blocked(a *arena.Arena, self *arena.TankActor, action string, nowMS int64) bool {
	return t.ready != nil || t.dash != nil || t.BaseBehavior.Blocked(a, self, action, nowMS)
}

func (t *BaymaxBehavior) Update(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	if (t.ready != nil || t.dash != nil) && (self.SkillSealed(a, 2, nowMS) || (t.dash != nil && self.Motion == nil)) {
		t.Interrupt(a, self, "sealed", nowMS)
	}
	if t.link != nil && !t.validLink(a, self, nowMS) {
		t.endLink(a, self, nowMS)
	}
	for t.eNextCharge.Active && nowMS >= t.eNextCharge.AtMS {
		if t.eCount < 3 {
			t.eCount++
		}
		if t.eCount < 3 {
			t.eNextCharge.Set(t.eNextCharge.AtMS + self.SkillCooldown(a, 6000, -1))
		} else {
			t.eNextCharge.Clear()
		}
		t.syncESlot(self)
		t.emitCD(a, self, 1, false)
	}
	if !t.borrowed {
		t.emergency(a, self, nowMS)
	}
}

func (t *BaymaxBehavior) pushTarget(a *arena.Arena, target *arena.TankActor, origin geometry.Point, dist, speed float64, nowMS int64) {
	if !target.Alive || target.CCImmune(a, false, nowMS) {
		return
	}
	cur := target.PositionAt(nowMS)
	start := ptFromInt(target.PeekStopPosition(a, nowMS))
	length := geometry.Dist(origin, start)
	var dest geometry.Point
	if length > 0 {
		dest = geometry.PointAt(origin, start, 1.0+dist/length)
	} else {
		dest = geometry.Point{X: start.X + dist, Y: start.Y}
	}
	if start != cur {
		target.Position = intPoint(start)
		target.Motion = nil
	}
	if target.Behavior != nil {
		target.Behavior.Interrupt(a, target, "push", nowMS)
	}
	if start != cur {
		a.EmitPacket(arena.EncodeStopMove(a.SceneID, uint32(target.ID), int16(start.X), int16(start.Y)))
	}
	dur := target.SetMotion(a, start, dest, speed, 8, 1, nowMS)
	target.ForcedUntil.Set(nowMS + dur)
	if target.Motion != nil {
		emitBaymaxMove(a, target, intPoint(target.Motion.Dest), int16(speed), 1)
	}
}

func (t *BaymaxBehavior) arrive(a *arena.Arena, self *arena.TankActor, cast, target *arena.TankActor, castObj *baymaxCast, nowMS int64) {
	_ = self
	t.dash = nil
	cPos := cast.PositionAt(nowMS)
	cast.Position = intPoint(cPos)
	cast.Motion = nil
	cast.ForcedUntil.Clear()
	t.clearGuard(a, castObj, nowMS)
	removeBuffIDs(a, cast, nowMS, 347302)
	shAmt := decMulStr(a.DecCtx, castObj.maxHP, "0.5")
	cast.AddBuffShield(a, 347321, shAmt, cast, 0, false, nowMS)
	target.AddBuffShield(a, 347331, shAmt, cast, 0, false, nowMS)
	applyBuffIDs(a, cast, target, nowMS, 347322)
	for _, enemy := range a.ActorsInOrder() {
		if !enemy.Alive || enemy.Camp == cast.Camp || geometry.Dist(cPos, enemy.PositionAt(nowMS)) > 216 {
			continue
		}
		t.pushTarget(a, enemy, cPos, 240, 480, nowMS)
	}
	form := &baymaxCast{generation: cast.Generation, power: castObj.power}
	form.end.Set(nowMS + 10000)
	t.form = form
	applyBuffIDs(a, cast, cast, nowMS, 347324, 347325, 347326, 347327)
	t.stepForm(a, cast.ID, form, nowMS+500)
	cast.SyncSpeed(a, nowMS)
}

func (t *BaymaxBehavior) stepForm(a *arena.Arena, ownerID int, form *baymaxCast, atMS int64) {
	a.Queue(atMS, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(ownerID)
		if !ok || t.form != form || !cur.Alive || cur.Generation != form.generation {
			return
		}
		pos := cur.PositionAt(dueMS)
		emitSkillScene(ar, cur, 347321, pos, pos, cur.ID)
		for _, tgt := range ar.ActorsInOrder() {
			if !tgt.Alive || tgt.Camp == cur.Camp || geometry.Dist(pos, tgt.PositionAt(dueMS)) > 144 {
				continue
			}
			dealSchoolDamage(ar, cur, tgt, decMulStr(ar.DecCtx, form.power, "0.5"), combatmath.SchoolPhysical, 347321, dueMS)
			if ar.Finished() {
				break
			}
			t.pushTarget(ar, tgt, pos, 72, 480, dueMS)
		}
		if dueMS < form.end.AtMS {
			t.stepForm(ar, ownerID, form, dueMS+500)
		} else {
			t.form = nil
		}
	})
}

func (t *BaymaxBehavior) HandleFlight(a *arena.Arena, self *arena.TankActor, proj *arena.FlightProjectile, nowMS int64) bool {
	if proj.SkillTemplate != 347201 {
		return false
	}
	if nowMS < proj.Finish.AtMS {
		ownerID := self.ID
		a.Queue(proj.Finish.AtMS, func(ar *arena.Arena, dueMS int64) {
			if owner, ok := ar.Actor(ownerID); ok {
				owner.FlightStep(ar, proj, dueMS)
			} else {
				ar.UnregisterProjectile(proj.ID)
			}
		})
		return true
	}
	pos := proj.End
	a.UnregisterProjectile(proj.ID)
	a.QueueSceneUpdate().BlownBullets = append(a.QueueSceneUpdate().BlownBullets, proj.ID)
	id := a.AddObject(347201, self.Camp, self.ID, intPoint(pos))
	a.Queue(nowMS+100, func(ar *arena.Arena, dueMS int64) {
		ar.RemoveObject(id, false)
	})
	hit := false
	for _, tgt := range a.ActorsInOrder() {
		if !tgt.Alive || tgt.Camp == self.Camp || geometry.Dist(pos, tgt.PositionAt(nowMS)) > 120 {
			continue
		}
		hit = true
		opts := arena.DamageOptions{
			School:  combatmath.SchoolPhysical,
			SkillID: 347201,
		}
		if t.borrowed {
			opts.SourceGeneration = proj.SourceGeneration
			opts.HasSourceGen = true
		}
		_, _ = self.Damage(a, tgt, proj.Raw, opts, nowMS)
		if a.Finished() {
			return true
		}
		t.pushTarget(a, tgt, pos, 120, 360, nowMS)
		applyBuffIDs(a, self, tgt, nowMS, 347213)
	}
	if hit && self.Alive && self.Generation == proj.SourceGeneration {
		prevVer := self.BuffVersion(347214)
		applyBuffIDs(a, self, self, nowMS, 347214)
		ver := self.BuffVersion(347214)
		if ver != prevVer && self.HasBuff(347214, nowMS) && self.BuffSource(347214) == self.ID {
			ownerID := self.ID
			gen := self.Generation
			for i := 1; i <= 5; i++ {
				a.Queue(nowMS+int64(i)*200, func(ar *arena.Arena, dueMS int64) {
					cur, ok := ar.Actor(ownerID)
					if ok && cur.Alive && cur.Generation == gen && cur.BuffVersion(347214) == ver {
						t.resource(ar, cur, 5, dueMS)
					}
				})
			}
		}
	}
	return true
}

func (t *BaymaxBehavior) Cast(a *arena.Arena, self *arena.TankActor, req arena.CastRequest, nowMS int64) bool {
	slot := req.Slot
	if t.borrowed && slot != 1 {
		return false
	}
	inExecuteCast := !t.borrowed && a.ActiveCaster == self && a.CurrentSlot == slot && a.DamageContextID != 0
	if slot == 10 && t.link != nil && self.Alive && nowMS >= self.CooldownEnd(10) {
		emitS1572 := !inExecuteCast || (self.ID != 1 && !self.HasBuff(347402, nowMS))
		t.endLinkWithCD(a, self, nowMS, emitS1572)
		return true
	}
	skillID, ok := baymaxSlots[slot]
	if !ok || self.Blocked(a, "attack", nowMS) || self.SkillSealed(a, slot, nowMS) || nowMS < self.CooldownEnd(slot) {
		return false
	}
	start := ptFromInt(req.Start)
	dest := ptFromInt(req.Dest)
	var target *arena.TankActor
	if slot == 2 || slot == 10 {
		maxR := 336.0
		if slot == 2 {
			maxR = 1200.0
		}
		tgt, okT := a.Actor(req.TargetID)
		if !okT || !tgt.Alive || tgt.Camp != self.Camp || tgt == self || (slot == 2 && (uint32(tgt.ID)>>26) != 0) || geometry.Dist(start, tgt.PositionAt(nowMS)) > maxR {
			return false
		}
		target = tgt
	} else if !a.Map.Inside(dest) || (slot == 0 && start == dest) {
		return false
	}
	if (slot == 1 && (t.eCount == 0 || geometry.Dist(start, dest) > 600)) || (slot == 10 && self.MP < 20) {
		return false
	}
	power := self.CombatStat(a, "iAttack", nowMS)
	var cdMS int64
	switch slot {
	case 0:
		cdMS = self.FireIntervalMS(a, nowMS)
	case 1:
		cdMS = self.SkillCooldown(a, 1250, 1)
	case 2:
		cdMS = self.SkillCooldown(a, 25000, 2)
	case 10:
		cdMS = 1000
	}
	self.SetCooldown(slot, skillID, nowMS+cdMS)
	ownerID := self.ID
	switch slot {
	case 0:
		self.Shoot(a, dest, arena.ShootOptions{
			SkillTemplate: 347100,
			School:        combatmath.SchoolPhysical,
			Basic:         true,
			Raw:           power,
			Start:         &start,
		}, nowMS)
		if !inExecuteCast {
			t.emitCD(a, self, 0, false)
		}
		return true
	case 1:
		t.eCount--
		if !t.eNextCharge.Active {
			t.eNextCharge.Set(nowMS + self.SkillCooldown(a, 6000, -1))
		}
		t.syncESlot(self)
		factor := 1.0
		if self.HasBuff(10400233, nowMS) {
			factor = 1.15
		}
		dur := int64(pycompat.Round(500.0 / factor))
		spd := float64(pycompat.Round(geometry.Dist(start, dest) * 2.0 * factor))
		if spd < 1 {
			spd = 1
		}
		id := a.NewObjectID(2)
		proj := &arena.FlightProjectile{
			ID:               id,
			OwnerID:          self.ID,
			SkillTemplate:    347201,
			Start:            start,
			End:              dest,
			Pos:              start,
			Speed:            spd,
			Raw:              decMulStr(a.DecCtx, power, "2"),
			School:           combatmath.SchoolPhysical,
			SourceGeneration: self.Generation,
		}
		proj.Begin.Set(nowMS)
		proj.Previous.Set(nowMS)
		proj.Finish.Set(nowMS + dur)
		a.RegisterProjectile(proj)
		emitFireScene(a, id, self, start, dest, int16(spd), 347201)
		a.Queue(nowMS+dur, func(ar *arena.Arena, dueMS int64) {
			if owner, ok := ar.Actor(ownerID); ok {
				owner.FlightStep(ar, proj, dueMS)
			} else {
				ar.UnregisterProjectile(proj.ID)
			}
		})
		if !inExecuteCast && !t.borrowed {
			t.emitCD(a, self, 1, false)
		}
		return true
	case 2:
		cast := &baymaxCast{
			slot:             2,
			targetID:         target.ID,
			targetGeneration: target.Generation,
			generation:       self.Generation,
			power:            power,
			maxHP:            cloneDec(self.MaxHP),
			dest:             target.PositionAt(nowMS),
			hits:             make(map[arena.ActorGenKey]bool),
		}
		self.Position = intPoint(start)
		self.Motion = nil
		t.ready = cast
		applyBuffIDs(a, self, target, nowMS, 347303)
		cast.guardVersion = target.BuffVersion(347303)
		a.Queue(nowMS+500, func(ar *arena.Arena, dueMS int64) {
			cur, ok := ar.Actor(ownerID)
			if !ok || t.ready != cast {
				return
			}
			tgt, okT := ar.Actor(cast.targetID)
			if !cur.Alive || !okT || !tgt.Alive || tgt.Generation != cast.targetGeneration || cur.SkillSealed(ar, 2, dueMS) || t.superBlocked(ar, cur, "attack", dueMS) {
				t.Interrupt(ar, cur, "cancelled", dueMS)
				return
			}
			t.ready = nil
			t.dash = cast
			cStart := cur.PositionAt(dueMS)
			cDest := tgt.PositionAt(dueMS)
			dur := cur.SetMotion(ar, cStart, cDest, 720, 8, 3, dueMS)
			cur.ForcedUntil.Set(dueMS + dur)
			cast.previous.Set(dueMS)
			t.stepDash(ar, ownerID, cast, min64(dueMS+20, cur.ForcedUntil.AtMS))
			applyBuffIDs(ar, cur, cur, dueMS, 347302)
			emitSkillScene(ar, cur, 347301, cStart, cDest, tgt.ID)
			if cur.Motion != nil {
				emitBaymaxMove(ar, cur, intPoint(cur.Motion.Dest), 720, 3)
			}
			cur.SyncSpeed(ar, dueMS)
		})
		emitSkillReadyScene(a, self, 347301, start, cast.dest, target.ID)
		if !inExecuteCast {
			t.emitCD(a, self, 2, false)
		}
		self.SyncSpeed(a, nowMS)
		return true
	case 10:
		t.emitCD(a, self, 10, false)
		t.resource(a, self, -20, nowMS)
		applyBuffIDs(a, self, target, nowMS, 347401)
		applyBuffIDs(a, self, self, nowMS, 347402)
		cast := &baymaxCast{
			slot:             10,
			targetID:         target.ID,
			targetGeneration: target.Generation,
			generation:       self.Generation,
			power:            power,
			version:          target.BuffVersion(347401),
		}
		t.link = cast
		t.syncLinkSlot(self)
		t.stepLink(a, ownerID, cast, nowMS+1000)
		if self.ID == 1 {
			t.emitCD(a, self, 10, true)
		}
		if !inExecuteCast {
			t.emitCD(a, self, 10, false)
		}
		return true
	}
	return false
}

func (t *BaymaxBehavior) stepLink(a *arena.Arena, ownerID int, cast *baymaxCast, atMS int64) {
	a.Queue(atMS, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(ownerID)
		if !ok || t.link != cast {
			return
		}
		if !t.validLink(ar, cur, dueMS) || cur.MP < 10 {
			t.endLink(ar, cur, dueMS)
			return
		}
		tgt, _ := ar.Actor(cast.targetID)
		t.resource(ar, cur, -10, dueMS)
		_, _ = cur.RestoreHP(ar, cast.power, cur, dueMS)
		_, _ = tgt.RestoreHP(ar, cast.power, cur, dueMS)
		if cur.MP == 0 {
			t.endLink(ar, cur, dueMS)
			return
		}
		t.stepLink(ar, ownerID, cast, dueMS+1000)
	})
}

func (t *BaymaxBehavior) stepDash(a *arena.Arena, ownerID int, cast *baymaxCast, atMS int64) {
	a.Queue(atMS, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(ownerID)
		if !ok || t.dash != cast {
			return
		}
		if cur.Motion == nil {
			t.Interrupt(ar, cur, "nomotion", dueMS)
			return
		}
		tgt, okT := ar.Actor(cast.targetID)
		if !cur.Alive || !okT || !tgt.Alive || tgt.Generation != cast.targetGeneration || cur.SkillSealed(ar, 2, dueMS) || t.superBlocked(ar, cur, "attack", dueMS) {
			t.Interrupt(ar, cur, "cancelled", dueMS)
			return
		}
		start := cur.PositionAt(cast.previous.AtMS)
		end := cur.PositionAt(dueMS)
		for _, enemy := range ar.ActorsInOrder() {
			if !enemy.Alive || enemy.Camp == cur.Camp {
				continue
			}
			key := arena.ActorGenKey{ID: enemy.ID, Generation: enemy.Generation}
			if cast.hits[key] {
				continue
			}
			if _, okC := arena.ActorContact(start, end, enemy, cast.previous.AtMS, dueMS, geometry.TankContactRadius); !okC {
				continue
			}
			cast.hits[key] = true
			dealSchoolDamage(ar, cur, enemy, decMulStr(ar.DecCtx, cast.power, "2.66"), combatmath.SchoolPhysical, 347301, dueMS)
			applyBuffIDs(ar, cur, enemy, dueMS, 347312)
			if t.dash != cast || !cur.Alive {
				return
			}
			if cur.Motion == nil {
				t.Interrupt(ar, cur, "nomotion", dueMS)
				return
			}
		}
		dest := tgt.PositionAt(dueMS)
		if geometry.Dist(end, dest) <= 1.0 {
			t.arrive(ar, cur, cur, tgt, cast, dueMS)
			return
		}
		if cur.Motion.Dest != dest {
			dur := cur.SetMotion(ar, end, dest, 720, 8, 3, dueMS)
			cur.ForcedUntil.Set(dueMS + dur)
			if cur.Motion != nil {
				emitBaymaxMove(ar, cur, intPoint(cur.Motion.Dest), 720, 3)
			}
		}
		cast.previous.Set(dueMS)
		t.stepDash(ar, ownerID, cast, min64(dueMS+20, max64(dueMS+1, cur.ForcedUntil.AtMS)))
	})
}
