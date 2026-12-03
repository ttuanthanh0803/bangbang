package tanks

import (
	"fmt"
	"math"

	"github.com/cockroachdb/apd/v3"

	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/combatmath"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/pycompat"
)

var (
	narutoSlots     = map[int]int{0: 318100, 1: 318201, 2: 318301, 10: 318401}
	narutoSlotOrder = []int{0, 1, 2, 10}
)

type narutoReady struct {
	start      geometry.Point
	dest       geometry.Point
	power      *apd.Decimal
	generation int
}

type narutoDash struct {
	dest       geometry.Point
	power      *apd.Decimal
	previous   arena.Deadline
	direction  geometry.Point
	generation int
}

type narutoField struct {
	pos        geometry.Point
	power      *apd.Decimal
	generation int
}

type narutoHitKey struct {
	sourceGen int
	targetID  int
	targetGen int
}

type narutoHitMark struct {
	count int
	end   arena.Deadline
}

// NarutoBehavior implements tank 10000044 (Naruto).
type NarutoBehavior struct {
	arena.BaseBehavior
	shots   int
	ready   *narutoReady
	dash    *narutoDash
	hitting *arena.ActorGenKey
	assists map[arena.ActorGenKey]arena.Deadline
	fields  map[uint32]*narutoField
	eHits   map[narutoHitKey]*narutoHitMark
}

// NewNarutoBehavior constructs a Naruto tank behavior.
func NewNarutoBehavior() arena.TankBehavior {
	return &NarutoBehavior{
		assists: make(map[arena.ActorGenKey]arena.Deadline),
		fields:  make(map[uint32]*narutoField),
		eHits:   make(map[narutoHitKey]*narutoHitMark),
	}
}

func (t *NarutoBehavior) HandlesSlot0Cast() bool {
	return true
}

func (t *NarutoBehavior) IsReady() bool {
	return t.ready != nil
}

func (t *NarutoBehavior) CooldownPacket(_ *arena.Arena, self *arena.TankActor, slot int, nowMS int64) *arena.Packet {
	sk, ok := narutoSlots[slot]
	if !ok {
		return nil
	}
	if slot == 0 && t.shots > 0 && self.HasBuff(318201, nowMS) {
		sk = 318211
	}
	pkt := arena.EncodeCooldown(uint32(sk), uint8(slot), -1, uint64(max64(0, self.CooldownEnd(slot))), 0, uint32(self.ID))
	return &pkt
}

func (t *NarutoBehavior) syncCooldownSlots(self *arena.TankActor) {
	if self == nil || self.Cooldowns == nil {
		return
	}
	for _, slot := range narutoSlotOrder {
		skillID := narutoSlots[slot]
		cs, ok := self.Cooldowns.Get(slot)
		if !ok {
			self.Cooldowns.Set(slot, &arena.CooldownSlot{Slot: slot, SkillID: skillID})
		} else if cs.SkillID == 0 {
			cs.SkillID = skillID
		}
	}
}

func (t *NarutoBehavior) emitCD(a *arena.Arena, self *arena.TankActor, slot int, changed bool, nowMS int64) {
	sk := narutoSlots[slot]
	if slot == 0 && t.shots > 0 && self.HasBuff(318201, nowMS) {
		sk = 318211
	}
	emitCooldownSlot(a, self, sk, slot, -1, self.CooldownEnd(slot), 0, changed)
}

func isNarutoNPCTarget(target *arena.TankActor) bool {
	return target.IsNPC || target.NPCTemplateID != 0 || target.IsSummon || target.IsMapObject
}

// AddResource implements arena.ResourceProvider for external MP grants/drains.
func (t *NarutoBehavior) AddResource(a *arena.Arena, self *arena.TankActor, delta int, _ int64) {
	t.resource(a, self, delta)
}

// ShiftDeadlines shifts dynamic assist, enhanced-hit, and dash deadlines during Arena.ShiftAll.
func (t *NarutoBehavior) ShiftDeadlines(deltaMS int64) {
	if deltaMS == 0 {
		return
	}
	if t.dash != nil {
		t.dash.previous.Shift(deltaMS)
	}
	for k, dl := range t.assists {
		dl.Shift(deltaMS)
		t.assists[k] = dl
	}
	for _, mark := range t.eHits {
		if mark != nil {
			mark.end.Shift(deltaMS)
		}
	}
}

func (t *NarutoBehavior) resource(a *arena.Arena, self *arena.TankActor, delta int) {
	if self.NoelBoxID != 0 {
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

func (t *NarutoBehavior) OnSpawn(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	self.MP = rowInt(self.Stats, "iMp", 100)
	t.shots = 0
	t.ready = nil
	t.dash = nil
	t.hitting = nil
	t.assists = make(map[arena.ActorGenKey]arena.Deadline)
	t.eHits = make(map[narutoHitKey]*narutoHitMark)
	t.syncCooldownSlots(self)
	a.QueueSceneUpdate().MP = append(a.QueueSceneUpdate().MP, arena.ValueEvent{Owner: uint32(self.ID), Value: int32(self.MP)})
	t.emitCD(a, self, 0, true, nowMS)
	applyBuffIDs(a, self, self, nowMS, 318101, 318102, 318103)
	t.stepEnergy(a, self.ID, self.Generation, nowMS+3000)
}

func (t *NarutoBehavior) stepEnergy(a *arena.Arena, ownerID, gen int, atMS int64) {
	a.Queue(atMS, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(ownerID)
		if !ok || !cur.Alive || cur.Generation != gen {
			return
		}
		t.stepEnergy(ar, ownerID, gen, dueMS+3000)
		t.resource(ar, cur, 10)
	})
}

func (t *NarutoBehavior) RemoveBuff(a *arena.Arena, self *arena.TankActor, buff *arena.BuffInstance, nowMS int64) {
	if buff != nil && buff.TemplateID == 318201 {
		t.shots = 0
		t.emitCD(a, self, 0, true, nowMS)
	}
}

func (t *NarutoBehavior) deal(a *arena.Arena, self, target *arena.TankActor, raw *apd.Decimal, gen int, basic, periodic bool, ls *apd.Decimal, school combatmath.School, nowMS int64) {
	current := self.Alive && self.Generation == gen
	if current {
		k := arena.ActorGenKey{ID: target.ID, Generation: target.Generation}
		t.hitting = &k
	} else {
		t.hitting = nil
	}
	out, _ := self.Damage(a, target, raw, arena.DamageOptions{
		School:    school,
		Basic:     basic,
		Periodic:  periodic,
		Lifesteal: ls,
	}, nowMS)
	t.hitting = nil
	if out.Applied && out.Result.HPLoss != nil && out.Result.HPLoss.Sign() > 0 && current && target.Alive && !isNarutoNPCTarget(target) {
		var dl arena.Deadline
		dl.Set(nowMS + 5000)
		t.assists[arena.ActorGenKey{ID: target.ID, Generation: target.Generation}] = dl
	}
}

func (t *NarutoBehavior) OnTargetDeath(a *arena.Arena, self, target *arena.TankActor, nowMS int64) {
	key := arena.ActorGenKey{ID: target.ID, Generation: target.Generation}
	dl, hasAssist := t.assists[key]
	delete(t.assists, key)
	if !self.Alive || target.Camp == self.Camp || isNarutoNPCTarget(target) {
		return
	}
	hitMatch := t.hitting != nil && *t.hitting == key
	if !hitMatch && (!hasAssist || !dl.Active || dl.AtMS < nowMS) {
		return
	}
	t.resource(a, self, 50)
	applyBuffIDs(a, self, self, nowMS, 318111, 318112, 318113, 318115, 318116, 318117)
}

func (t *NarutoBehavior) SpeedOverride(a *arena.Arena, self *arena.TankActor, nowMS int64) (float64, bool) {
	if t.ready != nil {
		return 0, true
	}
	return 0, false
}

func (t *NarutoBehavior) Blocked(a *arena.Arena, self *arena.TankActor, action string, nowMS int64) bool {
	return t.ready != nil || t.dash != nil || t.BaseBehavior.Blocked(a, self, action, nowMS)
}

func (t *NarutoBehavior) Interrupt(a *arena.Arena, self *arena.TankActor, _ string, nowMS int64) {
	if t.ready != nil {
		t.ready = nil
		self.SetCooldown(2, 318301, nowMS+self.SkillCooldown(a, 5000, 2))
		a.EmitPacket(arena.EncodeInterrupt(uint32(self.ID), 318301))
		t.emitCD(a, self, 2, false, nowMS)
	}
	if t.dash != nil {
		t.dash = nil
		removeBuffIDs(a, self, nowMS, 318416)
	}
	self.SyncSpeed(a, nowMS)
}

func (t *NarutoBehavior) OnControl(a *arena.Arena, self, source *arena.TankActor, buff *arena.BuffInstance, nowMS int64) {
	if t.ready != nil && buff != nil {
		et := rowInt(buffRow(a.Catalog, buff.TemplateID), "nEffectType", 0)
		if et == 30 || et == 35 || et == 66 {
			t.Interrupt(a, self, "control", nowMS)
		}
	}
}

func (t *NarutoBehavior) Update(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	for k, dl := range t.assists {
		if !dl.Active || dl.AtMS <= nowMS {
			delete(t.assists, k)
		}
	}
	for k, mark := range t.eHits {
		if mark == nil || !mark.end.Active || mark.end.AtMS <= nowMS {
			delete(t.eHits, k)
		}
	}
	if t.ready != nil && self.SkillSealed(a, 2, nowMS) {
		t.Interrupt(a, self, "sealed", nowMS)
	}
}

func (t *NarutoBehavior) basicHit(a *arena.Arena, self, target *arena.TankActor, proj *arena.FlightProjectile, nowMS int64) {
	current := self.Alive && self.Generation == proj.SourceGeneration
	enhanced := proj.SkillTemplate == 318211
	raw := proj.Raw
	if enhanced {
		dist := geometry.Dist(self.PositionAt(nowMS), target.PositionAt(nowMS))
		dDec := pycompat.MustDecimal(fmt.Sprintf("%v", dist))
		step := new(apd.Decimal)
		_ = a.DecCtx.Quo(step, dDec, pycompat.DecimalFromInt(480))
		if step.Cmp(pycompat.DecimalFromInt(1)) > 0 {
			step = pycompat.DecimalFromInt(1)
		}
		raw = decMul(a.DecCtx, raw, decAdd(a.DecCtx, pycompat.MustDecimal("0.75"), step))
	}
	if target.HasBuff(318313, nowMS) && target.BuffSource(318313) == self.ID {
		raw = decMulStr(a.DecCtx, raw, "1.5")
	}
	var ls *apd.Decimal
	if current {
		ls = proj.Lifesteal
	}
	t.deal(a, self, target, raw, proj.SourceGeneration, true, false, ls, combatmath.SchoolPhysical, nowMS)
	if current {
		// Drain 5 MP from target if applicable, gain 5 MP, reduce CDs by 5%.
		if rp, ok := target.Behavior.(arena.ResourceProvider); ok {
			rp.AddResource(a, target, -5, nowMS)
		} else if target.MaxMP > 0 && target.MP > 0 && target.NoelBoxID == 0 {
			nextMP := target.MP - 5
			if nextMP < 0 {
				nextMP = 0
			}
			if nextMP != target.MP {
				target.MP = nextMP
				a.QueueSceneUpdate().MP = append(a.QueueSceneUpdate().MP, arena.ValueEvent{Owner: uint32(target.ID), Value: int32(nextMP)})
			}
		}
		t.resource(a, self, 5)
		for _, pair := range []struct {
			slot int
			base int64
		}{{1, 5000}, {2, 25000}, {10, 8000}} {
			self.SetCooldown(pair.slot, narutoSlots[pair.slot], max64(nowMS, self.CooldownEnd(pair.slot)-pair.base/20))
			t.emitCD(a, self, pair.slot, false, nowMS)
		}
	}
	if enhanced && target.Alive {
		key := narutoHitKey{sourceGen: proj.SourceGeneration, targetID: target.ID, targetGen: target.Generation}
		mark := t.eHits[key]
		cnt := 0
		if mark != nil && mark.end.Active && mark.end.AtMS > nowMS {
			cnt = mark.count
		}
		for _, tmpl := range []int{318212, 318213, 318214} {
			if target.BuffSource(tmpl) == self.ID {
				removeBuffIDs(a, target, nowMS, tmpl)
			}
		}
		if cnt == 3 {
			delete(t.eHits, key)
			t.deal(a, self, target, decMulStr(a.DecCtx, target.MaxHP, "0.1"), proj.SourceGeneration, false, false, nil, combatmath.SchoolTrue, nowMS)
			applyBuffIDs(a, self, target, nowMS, 318216)
		} else {
			var dl arena.Deadline
			dl.Set(nowMS + 1500)
			t.eHits[key] = &narutoHitMark{count: cnt + 1, end: dl}
			applyBuffIDs(a, self, target, nowMS, 318212+cnt)
		}
	}
}

// OnTargetCleanse clears Naruto's eHits marks against target matching Python tank_actions.cleanse.
func (t *NarutoBehavior) OnTargetCleanse(_ *arena.Arena, _ *arena.TankActor, target *arena.TankActor, _ int64) {
	if target == nil {
		return
	}
	for k := range t.eHits {
		if k.targetID == target.ID && k.targetGen == target.Generation {
			delete(t.eHits, k)
		}
	}
}

func (t *NarutoBehavior) vortex(a *arena.Arena, self *arena.TankActor, proj *arena.FlightProjectile, pos geometry.Point, nowMS int64) {
	for _, tgt := range areaEnemyTargets(a, self, pos, -1, nowMS) {
		if geometry.Dist(pos, tgt.PositionAt(nowMS)) > 144 {
			continue
		}
		t.deal(a, self, tgt, decMulStr(a.DecCtx, proj.Power, "3.5"), proj.SourceGeneration, false, false, nil, combatmath.SchoolPhysical, nowMS)
		applyBuffIDs(a, self, tgt, nowMS, 318302, 318303)
	}
	id := a.AddObject(318304, self.Camp, self.ID, intPoint(pos))
	t.fields[id] = &narutoField{pos: pos, power: proj.Power, generation: proj.SourceGeneration}
	t.stepVortex(a, self.ID, id, 1, nowMS+500)
}

func (t *NarutoBehavior) stepVortex(a *arena.Arena, ownerID int, id uint32, idx int, atMS int64) {
	a.Queue(atMS, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(ownerID)
		f, okF := t.fields[id]
		if !ok || !okF {
			return
		}
		for _, tgt := range areaEnemyTargets(ar, cur, f.pos, -1, dueMS) {
			if geometry.Dist(f.pos, tgt.PositionAt(dueMS)) > 144 {
				continue
			}
			applyBuffIDs(ar, cur, tgt, dueMS, 318311, 318313)
			t.deal(ar, cur, tgt, decMulStr(ar.DecCtx, f.power, "0.5"), f.generation, false, true, nil, combatmath.SchoolPhysical, dueMS)
		}
		if idx < 8 {
			t.stepVortex(ar, ownerID, id, idx+1, dueMS+500)
		} else {
			delete(t.fields, id)
			ar.RemoveObject(id, true)
		}
	})
}

func (t *NarutoBehavior) HandleFlight(a *arena.Arena, self *arena.TankActor, proj *arena.FlightProjectile, nowMS int64) bool {
	switch proj.SkillTemplate {
	case 318100, 318211:
		piercingStep(a, self, proj, nowMS, proj.SkillTemplate == 318211, geometry.TankContactRadius, func(target *arena.TankActor) {
			t.basicHit(a, self, target, proj, nowMS)
		})
		return true
	case 318301:
	default:
		return false
	}
	total := float64(max64(1, proj.Finish.AtMS-proj.Begin.AtMS))
	prevMS := proj.Previous.AtMS
	start := geometry.PointAt(proj.Start, proj.End, float64(prevMS-proj.Begin.AtMS)/total)
	end := geometry.PointAt(proj.Start, proj.End, math.Min(1.0, float64(nowMS-proj.Begin.AtMS)/total))
	proj.Pos = end
	if a.CheckAbsorbed(self, proj, start, end, prevMS, nowMS) {
		a.UnregisterProjectile(proj.ID)
		a.QueueSceneUpdate().ExpiredBullets = append(a.QueueSceneUpdate().ExpiredBullets, proj.ID)
		return true
	}
	stepNow := nowMS
	hasWater := false
	if water := a.WaterWallRects(nowMS); len(water) > 0 {
		if wf, ok := geometry.RectContact(start, end, water, 0); ok {
			hasWater = true
			stepNow = max64(prevMS, min64(proj.Finish.AtMS-1, prevMS+int64(math.Floor(float64(nowMS-prevMS)*wf))))
			end = geometry.PointAt(proj.Start, proj.End, math.Min(1.0, float64(stepNow-proj.Begin.AtMS)/total))
			proj.Pos = end
		}
	}
	var best *arena.TankActor
	bestF := math.Inf(1)
	for _, tgt := range a.ActorsInOrder() {
		if !tgt.Alive || tgt.Camp == self.Camp || tgt.IsUntargetable(a, stepNow) {
			continue
		}
		if f, ok := arena.ActorContact(start, end, tgt, prevMS, stepNow, geometry.TankContactRadius); ok {
			if best == nil || f < bestF || (f == bestF && tgt.ID < best.ID) {
				bestF = f
				best = tgt
			}
		}
	}
	if best != nil && self.ProjectileBlockedInArena(a, best, proj.Basic, stepNow) {
		a.UnregisterProjectile(proj.ID)
		a.QueueSceneUpdate().ExpiredBullets = append(a.QueueSceneUpdate().ExpiredBullets, proj.ID)
		return true
	}
	if best != nil || (!hasWater && nowMS >= proj.Finish.AtMS) {
		frac := 1.0
		if best != nil {
			frac = bestF
		}
		pos := roundPoint(geometry.PointAt(start, end, frac))
		a.UnregisterProjectile(proj.ID)
		a.QueueSceneUpdate().BlownBullets = append(a.QueueSceneUpdate().BlownBullets, proj.ID)
		t.vortex(a, self, proj, pos, stepNow)
		return true
	}
	if hasWater {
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

func (t *NarutoBehavior) Cast(a *arena.Arena, self *arena.TankActor, req arena.CastRequest, nowMS int64) bool {
	slot := req.Slot
	skillID, ok := narutoSlots[slot]
	if !ok || self.Blocked(a, "attack", nowMS) || self.SkillSealed(a, slot, nowMS) || nowMS < self.CooldownEnd(slot) {
		return false
	}
	start := ptFromInt(req.Start)
	dest := ptFromInt(req.Dest)
	if (slot == 0 || slot == 2 || slot == 10) && start == dest {
		return false
	}
	cost := map[int]int{0: 0, 1: 25, 2: 50, 10: 25}[slot]
	if self.MP < cost {
		return false
	}
	power := self.CombatStat(a, "iAttack", nowMS)
	t.resource(a, self, -cost)
	baseCD := map[int]int64{0: self.FireIntervalMS(a, nowMS), 1: 5000, 2: 25000, 10: 8000}[slot]
	self.SetCooldown(slot, skillID, nowMS+self.SkillCooldown(a, baseCD, slot))
	ownerID := self.ID
	switch slot {
	case 0:
		enhanced := t.shots > 0 && self.HasBuff(318201, nowMS)
		nine := self.HasBuff(318111, nowMS)
		tmpl := 318100
		if enhanced {
			tmpl = 318211
		}
		raw := power
		if nine {
			raw = decMulStr(a.DecCtx, power, "1.5")
		}
		var ls *apd.Decimal
		if nine {
			ls = pycompat.MustDecimal("0.5")
		}
		self.Shoot(a, dest, arena.ShootOptions{
			SkillTemplate: tmpl,
			School:        combatmath.SchoolPhysical,
			Basic:         true,
			Raw:           raw,
			Start:         &start,
			Lifesteal:     ls,
			ThroughWalls:  enhanced,
		}, nowMS)
		if enhanced {
			t.shots--
			if t.shots == 0 {
				removeBuffIDs(a, self, nowMS, 318201)
			}
		}
	case 1:
		t.shots = 4
		applyBuffIDs(a, self, self, nowMS, 318201, 318202)
		t.emitCD(a, self, 0, true, nowMS)
	case 2:
		wasMoving := self.Motion != nil
		body := self.PrepareDisplacement(a, nowMS, false, false)
		if !wasMoving || self.Motion != nil {
			body = req.Start
		}
		self.Position = body
		self.Motion = nil
		ready := &narutoReady{start: start, dest: dest, power: power, generation: self.Generation}
		t.ready = ready
		a.Queue(nowMS+500, func(ar *arena.Arena, dueMS int64) {
			cur, ok := ar.Actor(ownerID)
			if !ok || t.ready != ready || !cur.Alive || cur.Generation != ready.generation {
				return
			}
			t.ready = nil
			cur.Shoot(ar, ready.dest, arena.ShootOptions{
				SkillTemplate: 318301,
				School:        combatmath.SchoolPhysical,
				Raw:           zeroDecimal(),
				Start:         &ready.start,
				Power:         ready.power,
				ThroughWalls:  true,
			}, dueMS)
			cur.SyncSpeed(ar, dueMS)
		})
		emitSkillReadyScene(a, self, 318301, start, dest, 0)
	case 10:
		d := geometry.Dist(start, dest)
		dir := geometry.Point{X: (dest.X - start.X) / d, Y: (dest.Y - start.Y) / d}
		wasMoving := self.Motion != nil
		bodyInt := self.PrepareDisplacement(a, nowMS, false, false)
		body := start
		if wasMoving && self.Motion == nil {
			body = ptFromInt(bodyInt)
		}
		dur := self.SetMotion(a, body, aimedPoint(start, dest, 480, false), 960, 8, 3, nowMS)
		finalDest := dest
		if self.Motion != nil {
			finalDest = self.Motion.Dest
		}
		self.ForcedUntil.Set(nowMS + dur)
		dash := &narutoDash{dest: finalDest, power: power, direction: dir, generation: self.Generation}
		dash.previous.Set(nowMS)
		t.dash = dash
		t.stepDash(a, ownerID, dash, nowMS+min64(20, dur))
		applyBuffIDs(a, self, self, nowMS, 318402, 318416)
		emitSkillScene(a, self, 318401, start, finalDest, 0)
		emitMoveScene(a, self, intPoint(finalDest), 960, 3)
	}
	if a.ActiveCaster != self {
		t.emitCD(a, self, slot, false, nowMS)
	}
	self.SyncSpeed(a, nowMS)
	return true
}

func (t *NarutoBehavior) stepDash(a *arena.Arena, ownerID int, dash *narutoDash, atMS int64) {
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
			impact := roundPoint(geometry.PointAt(start, end, bestF))
			pos := cur.StopPositionAt(ar, dueMS, impact, false)
			t.dash = nil
			cur.Position = pos
			cur.Motion = nil
			removeBuffIDs(ar, cur, dueMS, 318416)
			ar.EmitPacket(arena.EncodeStopMove(ar.SceneID, uint32(cur.ID), int16(pos.X), int16(pos.Y)))
			emitSkillScene(ar, cur, 318411, impact, dash.dest, 0)
			for _, tgt := range areaEnemyTargets(ar, cur, impact, -1, dueMS) {
				tpos := tgt.PositionAt(dueMS)
				dist := geometry.Dist(impact, tpos)
				if dist > 144 {
					continue
				}
				t.deal(ar, cur, tgt, decMulStr(ar.DecCtx, dash.power, "1.96"), dash.generation, false, false, nil, combatmath.SchoolPhysical, dueMS)
				if ar.Finished() {
					return
				}
				if tgt.Alive && !tgt.CCImmune(ar, false, dueMS) && dist > 72 {
					body := ptFromInt(tgt.PrepareDisplacement(ar, dueMS, false, false))
					pDest := tgt.MoveDestination(ar, body, geometry.PointAt(impact, tpos, 72.0/dist), dueMS)
					if tgt.Behavior != nil {
						tgt.Behavior.Interrupt(ar, tgt, "pull", dueMS)
					}
					tgt.Position = pDest
					tgt.Motion = nil
					tgt.ForcedUntil.Set(dueMS)
					emitMoveScene(ar, tgt, pDest, 0, 5)
				}
				applyBuffIDs(ar, cur, tgt, dueMS, 318413)
			}
			if !cur.Alive || cur.Generation != dash.generation {
				return
			}
			rDest := geometry.Point{X: float64(pos.X) - dash.direction.X*240, Y: float64(pos.Y) - dash.direction.Y*240}
			dur := cur.SetMotion(ar, ptFromInt(pos), rDest, 960, 8, 4, dueMS)
			cur.ForcedUntil.Set(dueMS + dur)
			t.resource(ar, cur, 25)
			applyBuffIDs(ar, cur, cur, dueMS, 318414, 318415)
			if cur.Motion != nil {
				emitMoveScene(ar, cur, intPoint(cur.Motion.Dest), 960, 4)
			}
			return
		}
		if cur.Motion == nil || dueMS >= cur.Motion.End.AtMS {
			t.dash = nil
			removeBuffIDs(ar, cur, dueMS, 318416)
			return
		}
		dash.previous.Set(dueMS)
		t.stepDash(ar, ownerID, dash, min64(dueMS+20, cur.Motion.End.AtMS))
	})
}
