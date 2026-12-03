package tanks

import (
	"math"
	"sort"

	"github.com/cockroachdb/apd/v3"

	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/combatmath"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/gamedata"
	"github.com/bangbang/server-go/internal/pycompat"
)

var assassinSlots = map[int]int{0: 322100, 1: 322201, 2: 322301, 10: 322401}

type assassinDash struct {
	kind       string // "roll", "track", "pierce"
	start      geometry.Point
	previous   arena.Deadline
	generation int
	targetID   int
	targetGen  int
	aim        geometry.Point
	power      *apd.Decimal
	critical   bool
	hits       []arena.ActorGenKey
}

type assassinMark struct {
	targetGen  int
	sourceGen  int
	power      *apd.Decimal
	version    int
	end        arena.Deadline
	first      bool
	multiplier *apd.Decimal
}

type assassinReady struct {
	dest       geometry.Point
	power      *apd.Decimal
	generation int
}

// AssassinBehavior ports server/domain/actions/assassin_actions.py (10000048).
type AssassinBehavior struct {
	arena.BaseBehavior
	borrowed        bool
	spaceCount      int
	spaceNextCharge arena.Deadline
	ready           *assassinReady
	dash            *assassinDash
	marks           *pycompat.OrderedMap[int, *assassinMark]
}

func newAssassinBehavior(_ *gamedata.Catalog) *AssassinBehavior {
	return &AssassinBehavior{
		spaceCount: 3,
		marks:      pycompat.NewOrderedMap[int, *assassinMark](4),
	}
}

// HandlesSlot0Cast prevents TankActor.executeCast from falling back to generic slot-0 shots when Assassin rejects Cast(0).
func (*AssassinBehavior) HandlesSlot0Cast() bool { return true }

// SetBorrowedMode isolates borrowed E execution from Assassin passive state when piloted by Kakashi.
func (as *AssassinBehavior) SetBorrowedMode(borrowed bool) {
	as.borrowed = borrowed
}

// ShiftDeadlines shifts active dash and mark deadlines during Arena.ShiftAll pause/resume
// without double-shifting spaceNextCharge (already registered on Arena.Deadlines).
func (as *AssassinBehavior) ShiftDeadlines(deltaMS int64) {
	if deltaMS == 0 {
		return
	}
	if as.dash != nil {
		as.dash.previous.Shift(deltaMS)
	}
	if as.marks != nil {
		for _, mark := range as.marks.Values() {
			if mark != nil {
				mark.end.Shift(deltaMS)
			}
		}
	}
}

func (as *AssassinBehavior) syncSpaceSlot(self *arena.TankActor) {
	if self == nil || self.Cooldowns == nil || as.borrowed {
		return
	}
	cs, ok := self.Cooldowns.Get(2)
	if !ok {
		cs = &arena.CooldownSlot{Slot: 2, SkillID: assassinSlots[2]}
		self.Cooldowns.Set(2, cs)
	}
	if cs.SkillID == 0 {
		cs.SkillID = assassinSlots[2]
	}
	if cs.Charges == nil {
		cs.Charges = &combatmath.Charges{Maximum: 3}
	}
	cs.Charges.Maximum = 3
	cs.Charges.Available = as.spaceCount
	if as.spaceNextCharge.Active {
		cs.NextCharge.Set(as.spaceNextCharge.AtMS)
	} else {
		cs.NextCharge.Clear()
	}
}

// CooldownPacket returns the MsgSBattleCooldown (1572) packet for slot, reflecting Space recast (322311)
// and Space charge count / next recharge timestamp.
func (as *AssassinBehavior) CooldownPacket(_ *arena.Arena, self *arena.TankActor, slot int, nowMS int64) *arena.Packet {
	sid, ok := assassinSlots[slot]
	if !ok {
		return nil
	}
	if slot == 2 && !as.borrowed && self.HasBuff(322302, nowMS) {
		pkt := arena.EncodeCooldown(322311, uint8(slot), -1, 0, 0, uint32(self.ID))
		return &pkt
	}
	count := int8(-1)
	var nextCharge int64
	if slot == 2 && !as.borrowed {
		count = int8(as.spaceCount)
		if as.spaceNextCharge.Active {
			nextCharge = as.spaceNextCharge.AtMS
		}
	}
	pkt := arena.EncodeCooldown(uint32(sid), uint8(slot), count, uint64(self.CooldownEnd(slot)), uint64(nextCharge), uint32(self.ID))
	return &pkt
}

func (as *AssassinBehavior) emitCD(a *arena.Arena, self *arena.TankActor, slot int, changed bool, nowMS int64) {
	recast := slot == 2 && self.HasBuff(322302, nowMS)
	if recast {
		emitCooldownSlot(a, self, 322311, slot, -1, 0, 0, changed)
		return
	}
	count := int8(-1)
	var nextCharge int64
	if slot == 2 {
		count = int8(as.spaceCount)
		if as.spaceNextCharge.Active {
			nextCharge = as.spaceNextCharge.AtMS
		}
	}
	emitCooldownSlot(a, self, assassinSlots[slot], slot, count, self.CooldownEnd(slot), nextCharge, changed)
}

func (as *AssassinBehavior) syncVisibility(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	if as.borrowed {
		return
	}
	types := self.BuffTypes(a, nowMS)
	_, has26 := types[26]
	_, has32 := types[32]
	self.UntargetableFlag = has26 && !has32
}

func (as *AssassinBehavior) isolated(a *arena.Arena, self *arena.TankActor, nowMS int64) bool {
	selfPos := self.PositionAt(nowMS)
	for _, other := range a.ActorsInOrder() {
		if other.ID != self.ID && other.Alive && other.Camp == self.Camp && !other.IsMapObject &&
			geometry.Dist(selfPos, other.PositionAt(nowMS)) <= 300.0 {
			return false
		}
	}
	return true
}

func (as *AssassinBehavior) AttrBonus(_ *arena.Arena, self *arena.TankActor, attr int, nowMS int64) *apd.Decimal {
	if !as.borrowed && attr == 1 && self.HasBuff(322101, nowMS) {
		return pycompat.MustDecimal("-0.25")
	}
	return nil
}

func (as *AssassinBehavior) Speed(_ *arena.Arena, self *arena.TankActor, base float64, nowMS int64) float64 {
	if self.HasBuff(322113, nowMS) && self.HasBuff(322203, nowMS) {
		rawSpeed := rowIntStr(self.Stats, "iSpeed", 180)
		base -= float64(pycompat.Round(float64(rawSpeed) * 0.25))
	}
	if base < 0 {
		return 0
	}
	return base
}

func (as *AssassinBehavior) OnSpawn(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	if as.borrowed {
		return
	}
	a.RegisterDeadline(&as.spaceNextCharge)
	as.syncSpaceSlot(self)
	for _, tmpl := range []int{322102, 322103} {
		self.ApplyBuff(a, arena.BuffSpec{TemplateID: tmpl, SourceID: self.ID}, nowMS)
	}
	as.syncVisibility(a, self, nowMS)
	as.emitCD(a, self, 0, true, nowMS)
	as.emitCD(a, self, 0, false, nowMS)
	as.emitCD(a, self, 2, true, nowMS)
	as.emitCD(a, self, 2, false, nowMS)
}

func (as *AssassinBehavior) Update(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	if as.borrowed {
		self.SyncSpeed(a, nowMS)
		return
	}
	if as.dash != nil && self.Motion == nil {
		as.endDash(a, self, nowMS)
	}
	iso := self.Alive && as.isolated(a, self, nowMS)
	if iso && !self.HasBuff(322101, nowMS) {
		self.ApplyBuff(a, arena.BuffSpec{TemplateID: 322101, SourceID: self.ID}, nowMS)
	} else if !iso && self.HasBuff(322101, nowMS) {
		self.RemoveBuffByTemplate(a, 322101, nowMS)
	}
	as.syncVisibility(a, self, nowMS)
	if as.spaceNextCharge.Active && nowMS >= as.spaceNextCharge.AtMS {
		for as.spaceCount < 3 && nowMS >= as.spaceNextCharge.AtMS {
			as.spaceCount++
			as.spaceNextCharge.Set(as.spaceNextCharge.AtMS + self.SkillCooldown(a, 6000, -1))
		}
		if as.spaceCount >= 3 {
			as.spaceNextCharge.Clear()
		}
		as.syncSpaceSlot(self)
		as.emitCD(a, self, 2, false, nowMS)
	}
}

func (as *AssassinBehavior) RemoveBuff(a *arena.Arena, self *arena.TankActor, buff *arena.BuffInstance, nowMS int64) {
	if buff == nil {
		return
	}
	if buff.TemplateID == 322201 {
		for _, other := range []int{322202, 322203, 322204} {
			self.RemoveBuffByTemplate(a, other, nowMS)
		}
		if self.Alive {
			for _, other := range []int{322211, 322212, 322213, 322214} {
				self.ApplyBuff(a, arena.BuffSpec{
					TemplateID:  other,
					SourceID:    self.ID,
					HasDuration: true,
					DurationMS:  3000,
				}, nowMS)
			}
		}
	}
	if buff.TemplateID == 322302 {
		as.emitCD(a, self, 2, true, nowMS)
		if a.ActiveCaster != self || a.CurrentSlot != 2 {
			as.emitCD(a, self, 2, false, nowMS)
		}
	}
	if buff.TemplateID == 322201 || buff.TemplateID == 322202 || buff.TemplateID == 322303 {
		as.syncVisibility(a, self, nowMS)
	}
}

func (as *AssassinBehavior) reveal(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	self.RemoveBuffByTemplate(a, 322201, nowMS)
	self.RemoveBuffByTemplate(a, 322303, nowMS)
}

func (as *AssassinBehavior) Blocked(_ *arena.Arena, _ *arena.TankActor, _ string, _ int64) bool {
	return as.ready != nil || as.dash != nil
}

func (as *AssassinBehavior) endDash(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	pos := self.PositionAt(nowMS)
	if as.dash != nil {
		pos = ptFromInt(self.MoveDestination(a, as.dash.start, pos, nowMS))
	}
	self.Position = intPoint(pos)
	self.Motion = nil
	self.ForcedUntil.Set(nowMS)
	as.dash = nil
	a.EmitPacket(arena.EncodeStopMove(a.SceneID, uint32(self.ID), int16(self.Position.X), int16(self.Position.Y)))
	for _, tmpl := range []int{322311, 322312, 322341, 50353} {
		self.RemoveBuffByTemplate(a, tmpl, nowMS)
	}
	self.SyncSpeed(a, nowMS)
}

func (as *AssassinBehavior) Interrupt(a *arena.Arena, self *arena.TankActor, _ string, nowMS int64) {
	if as.dash != nil {
		as.endDash(a, self, nowMS)
	}
	if as.ready != nil {
		as.ready = nil
		a.EmitPacket(arena.EncodeInterrupt(uint32(self.ID), 322401))
	}
	if !self.Alive {
		self.UntargetableFlag = false
	}
}

func (as *AssassinBehavior) OnTargetDeath(_ *arena.Arena, _ *arena.TankActor, victim *arena.TankActor, _ int64) {
	as.marks.Delete(victim.ID)
}

func (as *AssassinBehavior) deal(a *arena.Arena, self, target *arena.TankActor, raw *apd.Decimal, nowMS int64, gen int, basic bool, school combatmath.School, mult *apd.Decimal, critHandled bool) {
	if mult == nil {
		if as.isolated(a, self, nowMS) {
			mult = pycompat.MustDecimal("1.25")
		} else {
			mult = pycompat.DecimalFromInt(1)
		}
	}
	wasAlive := target.Alive
	_, _ = self.Damage(a, target, decMul(a.DecCtx, raw, mult), arena.DamageOptions{
		School:          school,
		Basic:           basic,
		CanCrit:         basic,
		Critical:        false,
		CriticalHandled: critHandled,
		CriticalDisplay: critHandled,
	}, nowMS)
	if a.Finished() {
		return
	}
	if wasAlive && !target.Alive && self.Alive && gen == self.Generation {
		self.SetCooldown(1, 322201, 0)
		self.SetCooldown(10, 322401, 0)
		as.emitCD(a, self, 1, false, nowMS)
		as.emitCD(a, self, 10, false, nowMS)
		self.ApplyBuff(a, arena.BuffSpec{TemplateID: 322113, SourceID: self.ID}, nowMS)
	}
}

func (as *AssassinBehavior) ownMark(target *arena.TankActor, nowMS int64) *assassinMark {
	mark, ok := as.marks.Get(target.ID)
	if !ok || !mark.end.Active || mark.end.AtMS <= nowMS ||
		mark.targetGen != target.Generation || !target.HasBuff(322404, nowMS) ||
		target.BuffVersion(322404) != mark.version {
		return nil
	}
	return mark
}

func (as *AssassinBehavior) applyMark(a *arena.Arena, self, target *arena.TankActor, power *apd.Decimal, gen int, nowMS int64) {
	if !target.Alive || target.Behavior.RejectBuff(a, target, arena.BuffSpec{EffectType: 201, SourceID: self.ID, Harmful: target.Camp != self.Camp}, nowMS) {
		return
	}
	for _, tmpl := range []int{322402, 322403, 322404, 322405, 322406, 322407, 322409} {
		target.ApplyBuff(a, arena.BuffSpec{TemplateID: tmpl, SourceID: self.ID}, nowMS)
	}
	if !target.HasBuff(322404, nowMS) || target.BuffSource(322404) != self.ID {
		return
	}
	mult := pycompat.DecimalFromInt(1)
	if as.isolated(a, self, nowMS) {
		mult = pycompat.MustDecimal("1.25")
	}
	var endDL arena.Deadline
	endDL.Set(nowMS + 3000)
	mark := &assassinMark{
		targetGen:  target.Generation,
		sourceGen:  gen,
		power:      power,
		version:    target.BuffVersion(322404),
		end:        endDL,
		first:      true,
		multiplier: mult,
	}
	as.marks.Set(target.ID, mark)
	selfID := self.ID
	tgtID := target.ID
	a.Queue(nowMS+3000, func(ar *arena.Arena, dueMS int64) {
		curSelf, ok1 := ar.Actor(selfID)
		curTgt, ok2 := ar.Actor(tgtID)
		if !ok1 || !ok2 {
			return
		}
		curMark, exists := as.marks.Get(tgtID)
		if !exists || curMark != mark {
			return
		}
		as.marks.Delete(tgtID)
		if !curTgt.Alive || curTgt.Generation != mark.targetGen || curTgt.BuffVersion(322404) != mark.version {
			return
		}
		missing := decSub(ar.DecCtx, curTgt.MaxHP, curTgt.HP)
		as.deal(ar, curSelf, curTgt, decMulStr(ar.DecCtx, missing, "0.2"), dueMS, mark.sourceGen, false, combatmath.SchoolTrue, mark.multiplier, false)
		curTgt.ApplyBuff(ar, arena.BuffSpec{TemplateID: 322412, SourceID: curSelf.ID}, dueMS)
	})
}

func (as *AssassinBehavior) basicHit(a *arena.Arena, self, target *arena.TankActor, power *apd.Decimal, gen int, nowMS int64, stab, critical bool) {
	mark := as.ownMark(target, nowMS)
	ratio := pycompat.DecimalFromInt(1)
	if stab {
		ratio = pycompat.MustDecimal("1.8")
	}
	amp := pycompat.DecimalFromInt(0)
	if mark != nil {
		amp = pycompat.MustDecimal("0.25")
	}
	if stab && target.HasBuff(322322, nowMS) && target.BuffSource(322322) == self.ID {
		if b, ok := target.BuffByTemplate(322322, nowMS); ok {
			add := decMul(a.DecCtx, pycompat.MustDecimal("0.25"), pycompat.DecimalFromInt(int64(b.Stacks)))
			amp = decAdd(a.DecCtx, amp, add)
		}
	}
	onePlusAmp := decAdd(a.DecCtx, pycompat.DecimalFromInt(1), amp)
	raw := decMul(a.DecCtx, decMul(a.DecCtx, power, ratio), onePlusAmp)
	if critical {
		raw = decMulStr(a.DecCtx, raw, "1.5")
	}
	as.deal(a, self, target, raw, nowMS, gen, true, combatmath.SchoolPhysical, nil, critical)
	if a.Finished() {
		return
	}
	if mark != nil && mark.first && gen == mark.sourceGen && gen == self.Generation && self.Alive {
		mark.first = false
		_, _ = self.RestoreHP(a, decMulStr(a.DecCtx, power, "1.5"), self, nowMS)
		self.ApplyBuff(a, arena.BuffSpec{TemplateID: 322422, SourceID: self.ID}, nowMS)
		target.ApplyBuff(a, arena.BuffSpec{TemplateID: 322431, SourceID: self.ID}, nowMS)
	}
	if stab {
		target.ApplyBuff(a, arena.BuffSpec{TemplateID: 322322, SourceID: self.ID}, nowMS)
		target.ApplyBuff(a, arena.BuffSpec{TemplateID: 322323, SourceID: self.ID}, nowMS)
		sPos := self.PositionAt(nowMS)
		tPos := target.PositionAt(nowMS)
		a.QueueSceneUpdate().Skills = append(a.QueueSceneUpdate().Skills, arena.SkillEvent{
			Owner: uint32(self.ID), Target: uint32(target.ID), SkillID: 322321,
			SX: int16(sPos.X), SY: int16(sPos.Y), DX: int16(tPos.X), DY: int16(tPos.Y),
		})
	}
}

func (as *AssassinBehavior) HandleFlight(a *arena.Arena, self *arena.TankActor, proj *arena.FlightProjectile, nowMS int64) bool {
	if proj.Kind != "bullet" {
		return false
	}
	prevMS := proj.Previous.AtMS
	beginMS := proj.Begin.AtMS
	finishMS := proj.Finish.AtMS
	denom := float64(max64(1, finishMS-beginMS))
	start := geometry.PointAt(proj.Start, proj.End, float64(prevMS-beginMS)/denom)
	end := geometry.PointAt(proj.Start, proj.End, math.Min(1.0, float64(nowMS-beginMS)/denom))

	if a.CheckAbsorbed(self, proj, start, end, prevMS, nowMS) {
		a.UnregisterProjectile(proj.ID)
		a.QueueSceneUpdate().ExpiredBullets = append(a.QueueSceneUpdate().ExpiredBullets, proj.ID)
		return true
	}

	type contactItem struct {
		frac float64
		id   int
	}
	var contacts []contactItem
	for _, tgt := range a.ActorsInOrder() {
		if !tgt.Alive || tgt.Camp == self.Camp || hasGenKey(proj.HitsGen, tgt.ID, tgt.Generation) || tgt.IsUntargetable(a, nowMS) {
			continue
		}
		if frac, hit := arena.ActorContact(start, end, tgt, prevMS, nowMS, geometry.TankContactRadius); hit {
			contacts = append(contacts, contactItem{frac: frac, id: tgt.ID})
		}
	}
	sort.SliceStable(contacts, func(i, j int) bool {
		if contacts[i].frac != contacts[j].frac {
			return contacts[i].frac < contacts[j].frac
		}
		return contacts[i].id < contacts[j].id
	})
	var staticFrac float64
	var hasStaticWall bool
	if proj.SkillTemplate == 322100 {
		staticFrac, hasStaticWall = a.Map.WallContact(start, end, 0, nil, true)
	}
	var waterFrac float64
	var hasWaterWall bool
	if water := a.WaterWallRects(nowMS); len(water) > 0 {
		waterFrac, hasWaterWall = geometry.RectContact(start, end, water, 0)
	}
	hasWall := hasStaticWall || hasWaterWall
	wallFrac := staticFrac
	waterStopped := false
	if hasWaterWall && (!hasStaticWall || waterFrac <= staticFrac) {
		wallFrac = waterFrac
		waterStopped = true
	}
	for _, c := range contacts {
		if hasWall && c.frac >= wallFrac {
			break
		}
		tgt, ok := a.Actor(c.id)
		if !ok {
			continue
		}
		proj.HitsGen = append(proj.HitsGen, arena.ActorGenKey{ID: tgt.ID, Generation: tgt.Generation})
		if self.ProjectileBlockedInArena(a, tgt, proj.Basic, nowMS) {
			a.UnregisterProjectile(proj.ID)
			a.QueueSceneUpdate().ExpiredBullets = append(a.QueueSceneUpdate().ExpiredBullets, proj.ID)
			return true
		}
		if proj.SkillTemplate == 322100 {
			as.basicHit(a, self, tgt, proj.Power, proj.SourceGeneration, nowMS, false, proj.Proc)
			a.UnregisterProjectile(proj.ID)
			a.QueueSceneUpdate().BlownBullets = append(a.QueueSceneUpdate().BlownBullets, proj.ID)
			return true
		}
		as.deal(a, self, tgt, proj.Raw, nowMS, proj.SourceGeneration, false, combatmath.SchoolPhysical, nil, false)
		as.applyMark(a, self, tgt, proj.Power, proj.SourceGeneration, nowMS)
	}
	if nowMS >= finishMS || hasWall {
		a.UnregisterProjectile(proj.ID)
		su := a.QueueSceneUpdate()
		if hasWall && !waterStopped {
			su.BlownBullets = append(su.BlownBullets, proj.ID)
		} else {
			su.ExpiredBullets = append(su.ExpiredBullets, proj.ID)
		}
		return true
	}
	proj.Previous.Set(nowMS)
	actorID := self.ID
	a.Queue(min64(nowMS+20, finishMS), func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(actorID)
		if ok {
			cur.FlightStep(ar, proj, dueMS)
		}
	})
	return true
}

func (as *AssassinBehavior) startDash(a *arena.Arena, self *arena.TankActor, start, dest geometry.Point, nowMS int64, dash *assassinDash) {
	kind := uint8(3)
	if dash.kind == "roll" {
		kind = 4
	}
	dur := self.SetMotion(a, start, dest, 720, 8, kind, nowMS)
	self.ForcedUntil.Set(nowMS + dur)
	dash.previous.Set(nowMS)
	as.dash = dash
	self.ApplyBuff(a, arena.BuffSpec{TemplateID: 50353, SourceID: self.ID}, nowMS)
	a.EmitPacket(arena.EncodeStopMove(a.SceneID, uint32(self.ID), int16(start.X), int16(start.Y)))
	emitMoveScene(a, self, intPoint(self.Motion.Dest), 720, kind)
	actorID := self.ID
	a.Queue(nowMS+min64(20, dur), func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(actorID)
		if ok {
			as.dashStep(ar, cur, dash, dueMS)
		}
	})
}

func (as *AssassinBehavior) dashStep(a *arena.Arena, self *arena.TankActor, dash *assassinDash, nowMS int64) {
	if a.Finished() {
		as.dash = nil
		return
	}
	if as.dash != dash || !self.Alive || dash.generation != self.Generation {
		return
	}
	if self.Motion == nil {
		as.endDash(a, self, nowMS)
		return
	}
	prevMS := dash.previous.AtMS
	start := self.PositionAt(prevMS)
	end := self.PositionAt(nowMS)
	touched := false
	if dash.kind != "roll" {
		for _, tgt := range a.ActorsInOrder() {
			if !tgt.Alive || tgt.Camp == self.Camp || hasGenKey(dash.hits, tgt.ID, tgt.Generation) {
				continue
			}
			if _, hit := arena.ActorContact(start, end, tgt, prevMS, nowMS, geometry.TankContactRadius); hit {
				dash.hits = append(dash.hits, arena.ActorGenKey{ID: tgt.ID, Generation: tgt.Generation})
				as.basicHit(a, self, tgt, dash.power, dash.generation, nowMS, true, dash.critical)
				if a.Finished() {
					as.dash = nil
					return
				}
				if as.dash != dash {
					return
				}
				if self.Motion == nil {
					as.endDash(a, self, nowMS)
					return
				}
				if tgt.ID == dash.targetID {
					touched = true
				}
			}
		}
	}
	if dash.kind == "track" {
		tgt, ok := a.Actor(dash.targetID)
		if touched || nowMS >= self.Motion.End.AtMS || !ok || !tgt.Alive || tgt.Generation != dash.targetGen {
			dir := self.Motion.Dest
			if dir == start {
				dir = dash.aim
			}
			dist := geometry.Dist(start, end) + 240.0
			dest := geometry.PointAt(start, dir, dist/math.Max(1.0, geometry.Dist(start, dir)))
			dash.kind = "pierce"
			dur := self.SetMotion(a, end, dest, 720, 8, 4, nowMS)
			self.ForcedUntil.Set(nowMS + dur)
			self.RemoveBuffByTemplate(a, 322312, nowMS)
			self.ApplyBuff(a, arena.BuffSpec{TemplateID: 322332, SourceID: self.ID}, nowMS)
			self.ApplyBuff(a, arena.BuffSpec{TemplateID: 322341, SourceID: self.ID}, nowMS)
			emitMoveScene(a, self, intPoint(self.Motion.Dest), 720, 4)
		} else {
			tPos := tgt.PositionAt(nowMS)
			if tPos != self.Motion.Dest {
				dur := self.SetMotion(a, end, tPos, 720, 8, 3, nowMS)
				self.ForcedUntil.Set(nowMS + dur)
				emitMoveScene(a, self, intPoint(self.Motion.Dest), 720, 3)
			}
		}
	} else if nowMS >= self.Motion.End.AtMS {
		as.endDash(a, self, nowMS)
		return
	}
	dash.previous.Set(nowMS)
	actorID := self.ID
	a.Queue(min64(nowMS+20, self.Motion.End.AtMS), func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(actorID)
		if ok {
			as.dashStep(ar, cur, dash, dueMS)
		}
	})
}

func (as *AssassinBehavior) stabTarget(a *arena.Arena, self *arena.TankActor, start, cursor geometry.Point, nowMS int64) *arena.TankActor {
	type cand struct {
		actor      *arena.TankActor
		dist       float64
		cursorDist float64
	}
	var all []cand
	for _, actor := range a.ActorsInOrder() {
		if (actor.Camp != 1 && actor.Camp != 2) || actor.Camp == self.Camp || !actor.Alive || actor.IsNPC || actor.IsSummon || actor.NPCTemplateID != 0 || actor.IsUntargetable(a, nowMS) {
			continue
		}
		types := actor.BuffTypes(a, nowMS)
		_, inv := types[26]
		_, rev := types[32]
		if (inv && !rev) || !a.TeamVisible(self, actor, nowMS) {
			continue
		}
		d := geometry.Dist(start, actor.PositionAt(nowMS))
		if d > 0 && d <= 300.0 {
			all = append(all, cand{
				actor:      actor,
				dist:       d,
				cursorDist: geometry.Dist(cursor, actor.PositionAt(nowMS)),
			})
		}
	}
	if len(all) == 0 {
		return nil
	}
	var near []cand
	for _, c := range all {
		if c.cursorDist <= 72.0 {
			near = append(near, c)
		}
	}
	if len(near) > 0 {
		best := near[0]
		for _, c := range near[1:] {
			if c.cursorDist < best.cursorDist || (c.cursorDist == best.cursorDist && (c.dist < best.dist || (c.dist == best.dist && c.actor.ID < best.actor.ID))) {
				best = c
			}
		}
		return best.actor
	}
	best := all[0]
	for _, c := range all[1:] {
		cmp := compareHPRatio(c.actor, best.actor, a.DecCtx)
		if cmp < 0 || (cmp == 0 && (c.dist < best.dist || (c.dist == best.dist && c.actor.ID < best.actor.ID))) {
			best = c
		}
	}
	return best.actor
}

func compareHPRatio(aActor, bActor *arena.TankActor, dc *pycompat.DecimalContext) int {
	var left, right apd.Decimal
	_ = dc.Mul(&left, aActor.HP, bActor.MaxHP)
	_ = dc.Mul(&right, bActor.HP, aActor.MaxHP)
	return left.Cmp(&right)
}

func (as *AssassinBehavior) scheduleWarn(a *arena.Arena, self *arena.TankActor, gen, ver int, nowMS int64) {
	actorID := self.ID
	a.Queue(nowMS+1000, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(actorID)
		if !ok || cur.Generation != gen || !cur.HasBuff(322201, dueMS) || cur.BuffVersion(322201) != ver {
			return
		}
		curPos := cur.PositionAt(dueMS)
		for _, tgt := range ar.ActorsInOrder() {
			if tgt.Alive && tgt.Camp != cur.Camp && geometry.Dist(curPos, tgt.PositionAt(dueMS)) <= 600.0 {
				tgt.ApplyBuff(ar, arena.BuffSpec{TemplateID: 305221, SourceID: cur.ID}, dueMS)
			}
		}
		as.scheduleWarn(ar, cur, gen, ver, dueMS)
	})
}

func (as *AssassinBehavior) Cast(a *arena.Arena, self *arena.TankActor, req arena.CastRequest, nowMS int64) bool {
	if _, ok := assassinSlots[req.Slot]; !ok {
		return false
	}
	if as.borrowed && req.Slot != 1 {
		return true
	}
	recast := req.Slot == 2 && self.HasBuff(322302, nowMS)
	if self.Blocked(a, "attack", nowMS) || self.SkillSealed(a, req.Slot, nowMS) || (!recast && self.CooldownEnd(req.Slot) > nowMS) {
		return true
	}
	start := ptFromInt(req.Start)
	dest := ptFromInt(req.Dest)

	if req.Slot == 1 {
		if self.HasBuff(322201, nowMS) {
			return true
		}
		self.SetCooldown(1, 322201, nowMS+self.SkillCooldown(a, 10000, 1))
		for _, tmpl := range []int{322201, 322202, 322203, 322204} {
			self.ApplyBuff(a, arena.BuffSpec{TemplateID: tmpl, SourceID: self.ID}, nowMS)
		}
		as.scheduleWarn(a, self, self.Generation, self.BuffVersion(322201), nowMS)
		as.syncVisibility(a, self, nowMS)
		if a.ActiveCaster != self || a.CurrentSlot != 1 {
			as.emitCD(a, self, 1, false, nowMS)
		}
		a.QueueSceneUpdate().Skills = append(a.QueueSceneUpdate().Skills, arena.SkillEvent{
			Owner: uint32(self.ID), Target: uint32(self.ID), SkillID: 322201,
			SX: int16(start.X), SY: int16(start.Y), DX: int16(start.X), DY: int16(start.Y),
		})
		return true
	}

	if recast {
		tgt := as.stabTarget(a, self, start, dest, nowMS)
		if tgt == nil {
			return true
		}
		tPos := tgt.PositionAt(nowMS)
		as.reveal(a, self, nowMS)
		self.RemoveBuffByTemplate(a, 322302, nowMS)
		self.RemoveBuffByTemplate(a, 322307, nowMS)
		self.ApplyBuff(a, arena.BuffSpec{TemplateID: 322312, SourceID: self.ID}, nowMS)
		a.QueueSceneUpdate().Skills = append(a.QueueSceneUpdate().Skills, arena.SkillEvent{
			Owner: uint32(self.ID), Target: uint32(tgt.ID), SkillID: 322311,
			SX: int16(start.X), SY: int16(start.Y), DX: int16(tPos.X), DY: int16(tPos.Y),
		})
		as.startDash(a, self, start, tPos, nowMS, &assassinDash{
			kind:       "track",
			start:      start,
			generation: self.Generation,
			targetID:   tgt.ID,
			targetGen:  tgt.Generation,
			aim:        tPos,
			power:      self.CombatStat(a, "iAttack", nowMS),
			critical:   self.HasBuff(322212, nowMS),
		})
		return true
	}

	if !a.Map.Inside(dest) || start == dest {
		return true
	}
	if req.Slot == 2 && as.spaceCount <= 0 {
		return true
	}
	if req.Slot == 0 || req.Slot == 10 {
		as.reveal(a, self, nowMS)
	}
	power := self.CombatStat(a, "iAttack", nowMS)
	if req.Slot == 0 {
		self.SetCooldown(0, 322100, nowMS+self.FireIntervalMS(a, nowMS))
		self.Shoot(a, dest, arena.ShootOptions{
			SkillTemplate: 322100,
			School:        combatmath.SchoolPhysical,
			Basic:         true,
			Start:         &start,
			Raw:           power,
			Power:         power,
			Proc:          self.HasBuff(322212, nowMS),
		}, nowMS)
		return true
	}
	if req.Slot == 10 {
		self.SetCooldown(10, 322401, nowMS+self.SkillCooldown(a, 8000, 10))
		ready := &assassinReady{dest: dest, power: power, generation: self.Generation}
		as.ready = ready
		actorID := self.ID
		a.Queue(nowMS+100, func(ar *arena.Arena, dueMS int64) {
			cur, ok := ar.Actor(actorID)
			if !ok || !cur.Alive || as.ready != ready || cur.Generation != ready.generation {
				return
			}
			as.ready = nil
			curStart := cur.PositionAt(dueMS)
			cur.Shoot(ar, ready.dest, arena.ShootOptions{
				SkillTemplate: 322401,
				School:        combatmath.SchoolPhysical,
				Start:         &curStart,
				Raw:           decMulStr(ar.DecCtx, ready.power, "1.25"),
				Power:         ready.power,
				ThroughWalls:  true,
			}, dueMS)
		})
		origin := self.PrepareDisplacement(a, nowMS, false, true)
		self.Position = origin
		self.Motion = nil
		if a.ActiveCaster != self || a.CurrentSlot != 10 {
			as.emitCD(a, self, 10, false, nowMS)
		}
		a.QueueSceneUpdate().Skills = append(a.QueueSceneUpdate().Skills, arena.SkillEvent{
			Owner: uint32(self.ID), SkillID: 322401,
			SX: int16(start.X), SY: int16(start.Y), DX: int16(dest.X), DY: int16(dest.Y), Ready: 1,
		})
		return true
	}

	// Slot 2 initial roll.
	as.spaceCount--
	if !as.spaceNextCharge.Active {
		as.spaceNextCharge.Set(nowMS + self.SkillCooldown(a, 6000, -1))
	}
	self.SetCooldown(2, 322301, nowMS+self.SkillCooldown(a, 1000, 2))
	as.syncSpaceSlot(self)
	rollDest := ptFromInt(self.MoveDestination(a, start, geometry.PointAt(start, dest, 240.0/geometry.Dist(start, dest)), nowMS))
	for _, tmpl := range []int{322302, 322303, 322304, 322305, 322306, 322307, 322311} {
		spec := arena.BuffSpec{TemplateID: tmpl, SourceID: self.ID}
		if tmpl == 322303 {
			spec.HasDuration = true
			spec.DurationMS = 500
		}
		self.ApplyBuff(a, spec, nowMS)
	}
	as.syncVisibility(a, self, nowMS)
	as.emitCD(a, self, 2, true, nowMS)
	if a.ActiveCaster != self || a.CurrentSlot != 2 {
		as.emitCD(a, self, 2, false, nowMS)
	}
	ident := a.NewObjectID(arena.ObjectTypeBullet)
	su := a.QueueSceneUpdate()
	su.Fires = append(su.Fires, arena.FireEvent{
		BulletID: ident, Owner: uint32(self.ID),
		SX: roundToInt16(start.X), SY: roundToInt16(start.Y),
		DX: roundToInt16(rollDest.X), DY: roundToInt16(rollDest.Y),
		Speed: 720, SkillTemplate: 322301,
	})
	su.ExpiredBullets = append(su.ExpiredBullets, ident)
	as.startDash(a, self, start, rollDest, nowMS, &assassinDash{
		kind:       "roll",
		start:      start,
		generation: self.Generation,
	})
	return true
}

func rowIntStr(row gamedata.Row, key string, def int) int {
	return rowInt(row, key, def)
}
