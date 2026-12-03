package tanks

import (
	"math"
	"sort"

	"github.com/cockroachdb/apd/v3"

	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/combatmath"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/pycompat"
)

var legolasSlots = map[int]int{0: 315100, 1: 315201, 2: 315301, 10: 315401}
var legolasMarks = []int{315101, 315102, 315103}

type legolasCast struct {
	dest       geometry.Point
	power      *apd.Decimal
	generation int
}

type legolasField struct {
	id         uint32
	pos        geometry.Point
	power      *apd.Decimal
	end        arena.Deadline
	kind       string
	generation int
}

// LegolasBehavior implements tank 10000041 (Legolas).
type LegolasBehavior struct {
	arena.BaseBehavior
	eCount      int
	eNextCharge arena.Deadline
	ready       *legolasCast
	fields      map[uint32]*legolasField
	borrowed    bool
}

// NewLegolasBehavior constructs a Legolas tank behavior.
func NewLegolasBehavior() arena.TankBehavior {
	return &LegolasBehavior{
		eCount: 3,
		fields: make(map[uint32]*legolasField),
	}
}

func (t *LegolasBehavior) HandlesSlot0Cast() bool {
	return true
}

func (t *LegolasBehavior) IsReady() bool {
	return t.ready != nil
}

// SetBorrowedMode isolates borrowed E execution from independent passive hooks and host slot overwrites.
func (t *LegolasBehavior) SetBorrowedMode(borrowed bool) {
	t.borrowed = borrowed
}

// ShiftDeadlines shifts active deadlines for Kakashi borrowed-E donors (which skip OnSpawn registration).
func (t *LegolasBehavior) ShiftDeadlines(deltaMS int64) {
	if t.borrowed && deltaMS != 0 {
		t.eNextCharge.Shift(deltaMS)
	}
}

// ReduceENextCharge implements arena.ENextChargeReducer for Guild skill 3300.
func (t *LegolasBehavior) ReduceENextCharge(_ *arena.Arena, self *arena.TankActor, deltaMS, nowMS int64) bool {
	if t.eNextCharge.Active {
		t.eNextCharge.Set(max64(nowMS, t.eNextCharge.AtMS-deltaMS))
	}
	t.syncECharge(self)
	return true
}

func (t *LegolasBehavior) syncECharge(self *arena.TankActor) {
	if self == nil || self.Cooldowns == nil || t.borrowed {
		return
	}
	cs, ok := self.Cooldowns.Get(1)
	if !ok {
		cs = &arena.CooldownSlot{Slot: 1, SkillID: legolasSlots[1]}
		self.Cooldowns.Set(1, cs)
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

func (t *LegolasBehavior) syncCooldownSlots(self *arena.TankActor) {
	if self == nil || self.Cooldowns == nil || t.borrowed {
		return
	}
	for _, slot := range []int{0, 1, 2, 10} {
		skillID := legolasSlots[slot]
		cs, ok := self.Cooldowns.Get(slot)
		if !ok {
			self.Cooldowns.Set(slot, &arena.CooldownSlot{Slot: slot, SkillID: skillID})
		} else if cs.SkillID == 0 {
			cs.SkillID = skillID
		}
	}
	t.syncECharge(self)
}

func (t *LegolasBehavior) OnSpawn(a *arena.Arena, self *arena.TankActor, _ int64) {
	if t.borrowed {
		return
	}
	a.RegisterDeadline(&t.eNextCharge)
	t.syncCooldownSlots(self)
}

func (t *LegolasBehavior) emitCD(a *arena.Arena, self *arena.TankActor, slot int) {
	if t.borrowed {
		return
	}
	cnt := -1
	var next int64
	if slot == 1 {
		cnt = t.eCount
		next = t.eNextCharge.AtMS
	}
	emitCooldownSlot(a, self, legolasSlots[slot], slot, int8(cnt), self.CooldownEnd(slot), next, false)
}

func (t *LegolasBehavior) CooldownPacket(_ *arena.Arena, self *arena.TankActor, slot int, _ int64) *arena.Packet {
	sid, ok := legolasSlots[slot]
	if !ok {
		return nil
	}
	cnt := int8(-1)
	var next int64
	if slot == 1 {
		cnt = int8(t.eCount)
		next = t.eNextCharge.AtMS
	}
	pkt := arena.EncodeCooldown(uint32(sid), uint8(slot), cnt, uint64(self.CooldownEnd(slot)), uint64(next), uint32(self.ID))
	return &pkt
}

func (t *LegolasBehavior) Update(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	if t.eNextCharge.Active && nowMS >= t.eNextCharge.AtMS {
		for t.eCount < 3 && nowMS >= t.eNextCharge.AtMS {
			t.eCount++
			if t.eCount < 3 {
				t.eNextCharge.Set(t.eNextCharge.AtMS + self.SkillCooldown(a, 6000, -1))
			} else {
				t.eNextCharge.Clear()
			}
		}
		if t.eCount >= 3 {
			t.eNextCharge.Clear()
		}
		t.syncECharge(self)
		t.emitCD(a, self, 1)
	}
}

func (t *LegolasBehavior) Blocked(a *arena.Arena, self *arena.TankActor, action string, nowMS int64) bool {
	return t.BaseBehavior.Blocked(a, self, action, nowMS) || t.ready != nil
}

func (t *LegolasBehavior) Interrupt(a *arena.Arena, self *arena.TankActor, _ string, nowMS int64) {
	if t.ready == nil {
		return
	}
	t.ready = nil
	a.EmitPacket(arena.EncodeInterrupt(uint32(self.ID), 315401))
}

func (t *LegolasBehavior) markStage(self, target *arena.TankActor, nowMS int64) int {
	stage := 0
	for i, tmpl := range legolasMarks {
		if target.HasBuff(tmpl, nowMS) && target.BuffSource(tmpl) == self.ID {
			stage = i + 1
		}
	}
	return stage
}

func (t *LegolasBehavior) OnBulletHit(a *arena.Arena, self, target *arena.TankActor, proj *arena.FlightProjectile, _ arena.HitOutcome, nowMS int64) {
	if t.borrowed || proj.SkillTemplate != 315100 || proj.SourceGeneration != self.Generation || !self.Alive || !target.Alive {
		return
	}
	stage := t.markStage(self, target, nowMS) + 1
	if stage > 3 {
		stage = 3
	}
	for _, tmpl := range legolasMarks {
		if target.HasBuff(tmpl, nowMS) {
			target.RemoveBuffByTemplate(a, tmpl, nowMS)
		}
	}
	applyBuffIDs(a, self, target, nowMS, legolasMarks[stage-1])
	applyBuffIDs(a, self, self, nowMS, 315121)
}

func (t *LegolasBehavior) spawnField(a *arena.Arena, self *arena.TankActor, tmpl int, pos geometry.Point, power *apd.Decimal, durMS int64, kind string, gen int, nowMS int64) {
	id := a.AddObject(tmpl, self.Camp, self.ID, intPoint(pos))
	f := &legolasField{id: id, pos: pos, power: power, kind: kind, generation: gen}
	f.end.Set(nowMS + durMS)
	a.RegisterDeadline(&f.end)
	t.fields[id] = f
	t.stepField(a, self.ID, id, kind, nowMS+durMS)
}

func (t *LegolasBehavior) stepField(a *arena.Arena, ownerID int, fieldID uint32, kind string, atMS int64) {
	a.Queue(atMS, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(ownerID)
		if !ok {
			return
		}
		f, okF := t.fields[fieldID]
		if !okF {
			return
		}
		if kind == "root_start" || kind == "rain_start" {
			delete(t.fields, f.id)
			ar.RemoveObject(f.id, true)
			root := kind == "root_start"
			tmpl := 315403
			dur := int64(3000)
			nextKind := "rain_tick"
			nextAt := dueMS + 750
			if root {
				tmpl = 315304
				dur = 2000
				nextKind = "root_tick"
				nextAt = dueMS
			}
			newID := ar.AddObject(tmpl, cur.Camp, cur.ID, intPoint(f.pos))
			f.id = newID
			f.end.Set(dueMS + dur)
			f.kind = nextKind
			t.fields[newID] = f
			t.stepField(ar, ownerID, newID, nextKind, nextAt)
			return
		}
		for _, tgt := range ar.ActorsInOrder() {
			if !tgt.Alive || tgt.Camp == cur.Camp || geometry.Dist(f.pos, tgt.PositionAt(dueMS)) > 144 {
				continue
			}
			if kind == "root_tick" {
				if dueMS < f.end.AtMS {
					applyBuffDur(ar, cur, tgt, 315305, min64(750, f.end.AtMS-dueMS), dueMS)
				}
			} else {
				var ls *apd.Decimal
				if kind == "mark_blast" && cur.Alive && cur.Generation == f.generation {
					ls = pycompat.MustDecimal("0.5")
				}
				mult := "0.75"
				if kind == "mark_blast" {
					mult = "2"
				}
				_, _ = cur.Damage(ar, tgt, decMulStr(ar.DecCtx, f.power, mult), arena.DamageOptions{
					School:    combatmath.SchoolPhysical,
					Lifesteal: ls,
					Periodic:  kind == "rain_tick",
				}, dueMS)
				if kind == "rain_tick" {
					applyBuffIDs(ar, cur, tgt, dueMS, 315405)
					t.detonate(ar, cur, tgt, f.power, f.generation, dueMS)
				}
			}
		}
		if kind == "mark_blast" || dueMS >= f.end.AtMS {
			delete(t.fields, f.id)
			ar.RemoveObject(f.id, true)
		} else {
			t.stepField(ar, ownerID, f.id, kind, min64(dueMS+750, f.end.AtMS))
		}
	})
}

func (t *LegolasBehavior) detonate(a *arena.Arena, self, target *arena.TankActor, power *apd.Decimal, gen int, nowMS int64) {
	stage := t.markStage(self, target, nowMS)
	if stage == 0 || !target.Alive {
		return
	}
	for _, tmpl := range legolasMarks {
		if target.HasBuff(tmpl, nowMS) {
			target.RemoveBuffByTemplate(a, tmpl, nowMS)
		}
	}
	applyBuffIDs(a, self, target, nowMS, 315112)
	if stage == 3 {
		t.spawnField(a, self, 315104, target.PositionAt(nowMS), power, 400, "mark_blast", gen, nowMS)
		return
	}
	var ls *apd.Decimal
	if self.Alive && self.Generation == gen {
		ls = pycompat.MustDecimal("0.5")
	}
	mult := "1"
	if stage == 1 {
		mult = "0.5"
	}
	_, _ = self.Damage(a, target, decMulStr(a.DecCtx, power, mult), arena.DamageOptions{
		School:    combatmath.SchoolPhysical,
		Lifesteal: ls,
	}, nowMS)
}

func (t *LegolasBehavior) pushTarget(a *arena.Arena, target *arena.TankActor, start geometry.Point, nowMS int64) {
	if target.CCImmune(a, false, nowMS) {
		return
	}
	cur := target.PositionAt(nowMS)
	dist := geometry.Dist(start, cur)
	if dist == 0 {
		return
	}
	origin := ptFromInt(target.PeekStopPosition(a, nowMS))
	safeDist := geometry.Dist(start, origin)
	var dest geometry.Point
	if safeDist > 0 {
		dest = geometry.PointAt(start, origin, 1.0+72.0/safeDist)
	} else {
		dest = geometry.PointAt(start, cur, 72.0/dist)
	}
	dest = ptFromInt(a.Map.ClampTankPosition(dest))
	if wf, ok := a.Map.WallContact(origin, dest, geometry.TankContactRadius, nil, false); ok {
		dest = geometry.PointAt(origin, dest, math.Max(0, wf-0.001))
	}
	dest = roundPoint(dest)
	if origin != cur {
		target.Position = intPoint(origin)
		target.Motion = nil
	}
	if target.Behavior != nil {
		target.Behavior.Interrupt(a, target, "push", nowMS)
	}
	if origin != cur {
		a.EmitPacket(arena.EncodeStopMove(a.SceneID, uint32(target.ID), int16(origin.X), int16(origin.Y)))
	}
	dur := target.SetMotion(a, origin, dest, 720, 8, 3, nowMS)
	target.ForcedUntil.Set(nowMS + dur)
	if target.Motion != nil {
		mvDest := intPoint(target.Motion.Dest)
		a.QueueSceneUpdate().Moves = append(a.QueueSceneUpdate().Moves, arena.MoveEvent{
			Owner:     uint32(target.ID),
			X:         int16(mvDest.X),
			Y:         int16(mvDest.Y),
			Speed:     720,
			Direction: 8,
			Kind:      3,
		})
	}
}

func (t *LegolasBehavior) HandleFlight(a *arena.Arena, self *arena.TankActor, proj *arena.FlightProjectile, nowMS int64) bool {
	switch proj.SkillTemplate {
	case 315100, 315201, 315301:
	default:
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
	stepMS := nowMS
	waterBlocked := false
	if water := a.WaterWallRects(nowMS); len(water) > 0 {
		if wf, ok := geometry.RectContact(start, end, water, 0); ok {
			waterBlocked = true
			stepMS = max64(prevMS, min64(finishMS-1, prevMS+int64(math.Floor(float64(nowMS-prevMS)*wf))))
			end = geometry.PointAt(proj.Start, proj.End, math.Min(1.0, float64(stepMS-beginMS)/denom))
		}
	}
	proj.Pos = end

	rad := 36.0 + 48.0
	if proj.Basic {
		rad = 36.0
	}
	type hitEntry struct {
		frac   float64
		target *arena.TankActor
	}
	var contacts []hitEntry
	for _, target := range a.ActorsInOrder() {
		if !target.Alive || target.Camp == self.Camp || hasGenKey(proj.HitsGen, target.ID, target.Generation) {
			continue
		}
		if hit, ok := arena.ActorContact(start, end, target, prevMS, stepMS, rad); ok {
			contacts = append(contacts, hitEntry{frac: hit, target: target})
		}
	}
	sort.SliceStable(contacts, func(i, j int) bool {
		if contacts[i].frac != contacts[j].frac {
			return contacts[i].frac < contacts[j].frac
		}
		return contacts[i].target.ID < contacts[j].target.ID
	})
	for _, c := range contacts {
		target := c.target
		if self.ProjectileBlockedInArena(a, target, proj.Basic, stepMS) {
			a.UnregisterProjectile(proj.ID)
			a.QueueSceneUpdate().ExpiredBullets = append(a.QueueSceneUpdate().ExpiredBullets, proj.ID)
			return true
		}
		proj.HitsGen = append(proj.HitsGen, arena.ActorGenKey{ID: target.ID, Generation: target.Generation})
		pos := target.PositionAt(stepMS)
		_, _ = self.Damage(a, target, proj.Raw, arena.DamageOptions{
			School: combatmath.SchoolPhysical,
			Basic:  proj.Basic,
		}, stepMS)
		if proj.Basic {
			t.OnBulletHit(a, self, target, proj, arena.HitOutcome{}, stepMS)
			a.UnregisterProjectile(proj.ID)
			a.QueueSceneUpdate().BlownBullets = append(a.QueueSceneUpdate().BlownBullets, proj.ID)
			return true
		}
		if a.Finished() {
			break
		}
		t.detonate(a, self, target, proj.Power, proj.SourceGeneration, stepMS)
		if a.Finished() {
			break
		}
		if proj.SkillTemplate == 315301 {
			t.spawnField(a, self, 315303, pos, proj.Power, 200, "root_start", proj.SourceGeneration, stepMS)
			a.UnregisterProjectile(proj.ID)
			a.QueueSceneUpdate().BlownBullets = append(a.QueueSceneUpdate().BlownBullets, proj.ID)
			return true
		}
		if target.Alive {
			if target.HasBuff(315203, stepMS) && target.BuffSource(315203) == self.ID {
				target.RemoveBuffByTemplate(a, 315203, stepMS)
				t.pushTarget(a, target, proj.Start, stepMS)
			} else {
				applyBuffIDs(a, self, target, stepMS, 315203)
			}
		}
	}
	if waterBlocked || stepMS >= finishMS {
		a.UnregisterProjectile(proj.ID)
		a.QueueSceneUpdate().ExpiredBullets = append(a.QueueSceneUpdate().ExpiredBullets, proj.ID)
		return true
	}
	proj.Previous.Set(stepMS)
	ownerID := self.ID
	a.Queue(min64(nowMS+20, finishMS), func(ar *arena.Arena, dueMS int64) {
		owner, ok := ar.Actor(ownerID)
		if !ok {
			ar.UnregisterProjectile(proj.ID)
			return
		}
		owner.FlightStep(ar, proj, dueMS)
	})
	return true
}

func (t *LegolasBehavior) Cast(a *arena.Arena, self *arena.TankActor, req arena.CastRequest, nowMS int64) bool {
	slot := req.Slot
	skillID, ok := legolasSlots[slot]
	if !ok || self.Blocked(a, "attack", nowMS) || self.SkillSealed(a, slot, nowMS) || nowMS < self.CooldownEnd(slot) {
		return false
	}
	start := ptFromInt(req.Start)
	dest := ptFromInt(req.Dest)
	if !a.Map.Inside(dest) || (slot != 10 && dest == start) || (slot == 1 && t.eCount == 0) {
		return false
	}
	if slot == 10 && geometry.Dist(start, dest) > 600 {
		return false
	}
	power := self.CombatStat(a, "iAttack", nowMS)
	baseCD := map[int]int64{0: self.FireIntervalMS(a, nowMS), 1: 1000, 2: 25000, 10: 10000}[slot]
	self.SetCooldown(slot, skillID, nowMS+self.SkillCooldown(a, baseCD, slot))
	if slot == 10 {
		cast := &legolasCast{dest: dest, power: power, generation: self.Generation}
		t.ready = cast
		hadMotion := self.Motion != nil
		body := self.PrepareDisplacement(a, nowMS, false, true)
		if hadMotion {
			self.Position = body
		} else {
			self.Position = intPoint(start)
		}
		self.Motion = nil
		ownerID := self.ID
		a.Queue(nowMS+200, func(ar *arena.Arena, dueMS int64) {
			cur, ok := ar.Actor(ownerID)
			if !ok || t.ready != cast || !cur.Alive || cur.Generation != cast.generation {
				return
			}
			t.ready = nil
			for _, tgt := range ar.ActorsInOrder() {
				if tgt.Alive && tgt.Camp != cur.Camp && geometry.Dist(cast.dest, tgt.PositionAt(dueMS)) <= 144 {
					t.detonate(ar, cur, tgt, cast.power, cast.generation, dueMS)
				}
			}
			t.spawnField(ar, cur, 315402, cast.dest, cast.power, 500, "rain_start", cast.generation, dueMS)
		})
		emitSkillReadyScene(a, self, 315401, start, dest, 0)
		applyBuffIDs(a, self, self, nowMS, 315411)
	} else {
		if slot == 1 {
			t.eCount--
			if !t.eNextCharge.Active {
				t.eNextCharge.Set(nowMS + self.SkillCooldown(a, 6000, -1))
			}
			t.syncECharge(self)
		}
		mult := map[int]string{0: "1.5", 1: "2.01", 2: "4.37"}[slot]
		spdMult := 1.0
		if slot == 0 {
			spdMult = 1.5
		}
		self.Shoot(a, dest, arena.ShootOptions{
			SkillTemplate:   skillID,
			School:          combatmath.SchoolPhysical,
			Basic:           slot == 0,
			Raw:             decMulStr(a.DecCtx, power, mult),
			Start:           &start,
			SpeedMultiplier: spdMult,
			Power:           power,
			ThroughWalls:    true,
		}, nowMS)
	}
	if a.ActiveCaster != self {
		t.emitCD(a, self, slot)
	}
	return true
}
