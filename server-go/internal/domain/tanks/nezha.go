package tanks

import (
	"math"

	"github.com/cockroachdb/apd/v3"

	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/combatmath"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/pycompat"
)

var (
	nezhaSlots     = map[int]int{0: 356100, 1: 356201, 2: 356301, 10: 356401}
	nezhaFormBuffs = []int{356303, 356305, 356306, 356307, 356308, 356309, 356310, 356311, 356324, 356325}
)

type nezhaCast struct {
	slot       int
	skill      int
	dest       geometry.Point
	power      *apd.Decimal
	objID      uint32
	hits       map[arena.ActorGenKey]bool
	caught     bool
	intangible bool
	landed     bool
	count      int
	maxHP      *apd.Decimal
	end        arena.Deadline
}

type nezhaFollow struct {
	end arena.Deadline
}

// NezhaBehavior implements tank 10000082 (Nezha).
type NezhaBehavior struct {
	arena.BaseBehavior
	arena          *arena.Arena `arena:"non_deadline"`
	self           *arena.TankActor
	ready          *nezhaCast
	form           *nezhaCast
	eFollow        *nezhaFollow
	passiveReadyAt arena.Deadline
}

// NewNezhaBehavior constructs a Nezha tank behavior.
func NewNezhaBehavior() arena.TankBehavior {
	return &NezhaBehavior{}
}

func (t *NezhaBehavior) HandlesSlot0Cast() bool {
	return true
}

func (t *NezhaBehavior) IsReady() bool {
	return t.ready != nil
}

func (t *NezhaBehavior) Init(a *arena.Arena, self *arena.TankActor) {
	t.arena = a
	t.self = self
	a.RegisterDeadline(&t.passiveReadyAt)
}

// ShiftDeadlines shifts active per-cast deadlines during Arena.ShiftAll without double-shifting passiveReadyAt.
func (t *NezhaBehavior) ShiftDeadlines(deltaMS int64) {
	if t.ready != nil {
		t.ready.end.Shift(deltaMS)
	}
	if t.form != nil {
		t.form.end.Shift(deltaMS)
	}
	if t.eFollow != nil {
		t.eFollow.end.Shift(deltaMS)
	}
}

func (t *NezhaBehavior) CooldownPacket(_ *arena.Arena, self *arena.TankActor, slot int, _ int64) *arena.Packet {
	if _, ok := nezhaSlots[slot]; !ok {
		return nil
	}
	endMS := self.CooldownEnd(slot)
	if (slot == 1 && t.eFollow != nil) || (slot == 2 && t.form != nil) {
		endMS = 0
	}
	pkt := arena.EncodeCooldown(uint32(t.skill(slot)), uint8(slot), -1, uint64(max64(0, endMS)), 0, uint32(self.ID))
	return &pkt
}

func (t *NezhaBehavior) skill(slot int) int {
	if slot == 1 && t.eFollow != nil {
		return 356211
	}
	if t.form != nil && t.form.landed {
		return map[int]int{0: 356601, 1: 356221, 2: 356301, 10: 356411}[slot]
	}
	return nezhaSlots[slot]
}

func (t *NezhaBehavior) emitCD(a *arena.Arena, self *arena.TankActor, slot int, changed bool) {
	if a.ActiveCaster == self && !changed && slot == a.CurrentSlot {
		return
	}
	endMS := self.CooldownEnd(slot)
	if (slot == 1 && t.eFollow != nil) || (slot == 2 && t.form != nil) {
		endMS = 0
	}
	emitCooldownSlot(a, self, t.skill(slot), slot, -1, endMS, 0, changed)
}

func (t *NezhaBehavior) OnSpawn(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	t.arena = a
	t.self = self
	a.RegisterDeadline(&t.passiveReadyAt)
	t.ready, t.form, t.eFollow = nil, nil, nil
	t.passiveReadyAt.Clear()
	if self.Cooldowns != nil {
		for s, sk := range nezhaSlots {
			cs, ok := self.Cooldowns.Get(s)
			if !ok {
				self.Cooldowns.Set(s, &arena.CooldownSlot{Slot: s, SkillID: sk})
			} else {
				cs.SkillID = sk
			}
		}
	}
	applyBuffIDs(a, self, self, nowMS, 356101, 356102, 356103)
	for _, s := range []int{0, 1, 10} {
		t.emitCD(a, self, s, true)
	}
}

func (t *NezhaBehavior) AttrBonus(a *arena.Arena, self *arena.TankActor, attr int, nowMS int64) *apd.Decimal {
	if attr == 1 && self.HasBuff(356325, nowMS) {
		st := 0
		for _, b := range self.Buffs.Values() {
			if b.TemplateID == 356325 {
				st = b.Stacks
			}
		}
		return decMulStr(a.DecCtx, pycompat.DecimalFromInt(int64(st)), "-0.1")
	}
	return pycompat.DecimalFromInt(0)
}

func (t *NezhaBehavior) StatLoanDelta(statKey string, nowMS int64) *apd.Decimal {
	if statKey == "iAttack" && t.form != nil && t.form.landed && t.self != nil && t.self.HasBuff(356325, nowMS) && t.arena != nil {
		// 0.15 * form.power * form.count
		c := pycompat.DecimalFromInt(int64(t.form.count))
		return decMul(t.arena.DecCtx, decMulStr(t.arena.DecCtx, t.form.power, "0.15"), c)
	}
	return nil
}

func (t *NezhaBehavior) DamageBonus(a *arena.Arena, self, target *arena.TankActor, opts arena.DamageOptions, nowMS int64) *apd.Decimal {
	if self.HasBuff(356121, nowMS) {
		st := 0
		for _, b := range self.Buffs.Values() {
			if b.TemplateID == 356121 {
				st = b.Stacks
			}
		}
		return decAdd(a.DecCtx, pycompat.DecimalFromInt(1), decMulStr(a.DecCtx, pycompat.DecimalFromInt(int64(st)), "0.1"))
	}
	return nil
}

func (t *NezhaBehavior) OnDamage(a *arena.Arena, self, source *arena.TankActor, hit arena.HitOutcome, opts arena.DamageOptions, nowMS int64) {
	if self.Alive && hit.Applied && hit.Result.HPLoss != nil && hit.Result.HPLoss.Sign() > 0 {
		applyBuffIDs(a, self, self, nowMS, 356121)
	}
}

func (t *NezhaBehavior) OnControl(a *arena.Arena, self, source *arena.TankActor, buff *arena.BuffInstance, nowMS int64) {
	if !self.Alive || (t.passiveReadyAt.Active && nowMS < t.passiveReadyAt.AtMS) {
		return
	}
	t.passiveReadyAt.Set(nowMS + 3000)
	_, _ = self.RestoreHP(a, decMulStr(a.DecCtx, decSub(a.DecCtx, self.MaxHP, self.HP), "0.1"), self, nowMS)
	for _, spec := range []struct {
		slot int
		amt  int64
	}{{1, 800}, {10, 800}, {2, 3000}} {
		self.SetCooldown(spec.slot, t.skill(spec.slot), max64(nowMS, self.CooldownEnd(spec.slot)-spec.amt))
		t.emitCD(a, self, spec.slot, false)
	}
}

func (t *NezhaBehavior) vanished() bool {
	return t.form != nil && !t.form.landed
}

func (t *NezhaBehavior) Blocked(a *arena.Arena, self *arena.TankActor, action string, nowMS int64) bool {
	return t.vanished() || t.ready != nil || t.BaseBehavior.Blocked(a, self, action, nowMS)
}

func (t *NezhaBehavior) SpeedOverride(a *arena.Arena, self *arena.TankActor, nowMS int64) (float64, bool) {
	if t.vanished() {
		return 0, true
	}
	return 0, false
}

func (t *NezhaBehavior) CCImmune(a *arena.Arena, self *arena.TankActor, slow bool, nowMS int64) bool {
	return t.vanished()
}

func (t *NezhaBehavior) IsUntargetable(a *arena.Arena, self *arena.TankActor, nowMS int64) bool {
	return t.form != nil && t.form.intangible
}

func (t *NezhaBehavior) DamageImmune(a *arena.Arena, self, src *arena.TankActor, opts arena.DamageOptions, nowMS int64) bool {
	return t.form != nil && t.form.intangible
}

func (t *NezhaBehavior) RejectBuff(a *arena.Arena, self *arena.TankActor, spec arena.BuffSpec, nowMS int64) bool {
	if !t.vanished() {
		return false
	}
	src, ok := a.Actor(spec.SourceID)
	return ok && src.Camp != self.Camp
}

// ScaleFormMaxHP implements arena.BattleLevelFormScaler.
func (t *NezhaBehavior) ScaleFormMaxHP(dc *pycompat.DecimalContext, factor *apd.Decimal) {
	if t.form != nil && t.form.maxHP != nil && factor != nil {
		t.form.maxHP = decMul(dc, t.form.maxHP, factor)
	}
}

func (t *NezhaBehavior) syncMaxHP(a *arena.Arena, self *arena.TankActor) {
	c, _ := a.DecCtx.CeilInt64(self.MaxHP)
	a.EmitPacket(arena.EncodeAttrSync(self.AcctID, 3, int32(c)))
}

func (t *NezhaBehavior) endForm(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	form := t.form
	t.form = nil
	if form == nil {
		return
	}
	self.MaxHP = form.maxHP
	self.SetCooldown(2, 356301, nowMS+self.SkillCooldown(a, 30000, 2))
	a.RemoveObject(form.objID, false)
	t.syncMaxHP(a, self)
	if self.HP.Cmp(self.MaxHP) > 0 {
		self.CommitHP(a, self.MaxHP, self, false, nowMS)
	}
	removeBuffIDs(a, self, nowMS, append(append([]int{}, nezhaFormBuffs...), 356302)...)
	for _, s := range []int{0, 1, 2, 10} {
		t.emitCD(a, self, s, true)
	}
	self.SyncSpeed(a, nowMS)
}

func (t *NezhaBehavior) endFollow(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	t.eFollow = nil
	removeBuffIDs(a, self, nowMS, 356205)
	t.emitCD(a, self, 1, true)
	t.emitCD(a, self, 1, false)
}

func (t *NezhaBehavior) Interrupt(a *arena.Arena, self *arena.TankActor, _ string, nowMS int64) {
	if t.vanished() && self.Alive {
		return
	}
	if t.ready != nil {
		if t.ready.objID != 0 {
			a.RemoveObject(t.ready.objID, false)
		}
		a.EmitPacket(arena.EncodeInterrupt(uint32(self.ID), uint32(t.ready.skill)))
		t.ready = nil
	}
	if !self.Alive {
		t.endForm(a, self, nowMS)
		t.endFollow(a, self, nowMS)
	}
}

func nezhaDirections(start, dest geometry.Point, angles []float64) []geometry.Point {
	ang := math.Atan2(dest.Y-start.Y, dest.X-start.X)
	out := make([]geometry.Point, len(angles))
	for i, deg := range angles {
		rad := ang + deg*math.Pi/180.0
		out[i] = geometry.Point{
			X: float64(pycompat.Round(start.X + 480*math.Cos(rad))),
			Y: float64(pycompat.Round(start.Y + 480*math.Sin(rad))),
		}
	}
	return out
}

func (t *NezhaBehavior) root(a *arena.Arena, self, target *arena.TankActor, visited map[arena.ActorGenKey]bool, nowMS int64) {
	key := arena.ActorGenKey{ID: target.ID, Generation: target.Generation}
	if visited[key] || target.HasBuff(356403, nowMS) {
		return
	}
	applyBuffIDs(a, self, target, nowMS, 356402)
	if !target.HasBuff(356402, nowMS) || target.BuffSource(356402) != self.ID {
		return
	}
	visited[key] = true
	applyBuffIDs(a, self, target, nowMS, 356403)
	ver := target.BuffVersion(356402)
	ownerID := self.ID
	a.Queue(nowMS+1000, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(ownerID)
		tgt, okT := ar.Actor(key.ID)
		if !ok || !okT || !tgt.Alive || tgt.Generation != key.Generation || tgt.BuffVersion(356402) != ver {
			return
		}
		pos := tgt.PositionAt(dueMS)
		for _, other := range ar.ActorsInOrder() {
			if !other.Alive || other.Camp == cur.Camp || !other.IsAreaTargetable(ar, dueMS) {
				continue
			}
			if geometry.Dist(pos, other.PositionAt(dueMS)) <= 144 {
				t.root(ar, cur, other, visited, dueMS)
			}
		}
	})
}

func (t *NezhaBehavior) bulletHit(a *arena.Arena, self, target *arena.TankActor, proj *arena.FlightProjectile, nowMS int64) {
	if proj.Basic {
		_, _ = self.Damage(a, target, proj.Raw, arena.DamageOptions{
			School:          combatmath.SchoolPhysical,
			Basic:           true,
			SkillID:         proj.SkillTemplate,
			CriticalHandled: proj.SkillTemplate == 356601,
			CriticalDisplay: proj.SkillTemplate == 356601,
		}, nowMS)
		return
	}
	if proj.SkillTemplate == 356401 || proj.SkillTemplate == 356411 {
		dealSchoolDamage(a, self, target, proj.Raw, combatmath.SchoolPhysical, proj.SkillTemplate, nowMS)
		if visited, ok := proj.Context.(map[arena.ActorGenKey]bool); ok {
			t.root(a, self, target, visited, nowMS)
		}
		return
	}
	cast, _ := proj.Context.(*nezhaCast)
	key := arena.ActorGenKey{ID: target.ID, Generation: target.Generation}
	raw := proj.Raw
	if cast != nil {
		if cast.hits[key] {
			raw = decMulStr(a.DecCtx, raw, "0.2")
		}
		cast.hits[key] = true
	}
	dealSchoolDamage(a, self, target, raw, combatmath.SchoolPhysical, proj.SkillTemplate, nowMS)
	applyBuffIDs(a, self, target, nowMS, 356202)
}

func (t *NezhaBehavior) HandleFlight(a *arena.Arena, self *arena.TankActor, proj *arena.FlightProjectile, nowMS int64) bool {
	if proj.SkillTemplate == 356501 {
		if !self.Alive || self.Generation != proj.SourceGeneration {
			a.UnregisterProjectile(proj.ID)
			a.QueueSceneUpdate().ExpiredBullets = append(a.QueueSceneUpdate().ExpiredBullets, proj.ID)
			return true
		}
		start := proj.Pos
		dest := self.PositionAt(nowMS)
		frac := math.Min(1.0, proj.Speed*float64(nowMS-proj.Previous.AtMS)/1000.0/math.Max(1.0, geometry.Dist(start, dest)))
		end := geometry.PointAt(start, dest, frac)
		if dest != proj.End {
			sp, dp := intPoint(start), intPoint(dest)
			a.EmitPacket(arena.EncodeRetarget(proj.ID, int16(sp.X), int16(sp.Y), int16(dp.X), int16(dp.Y)))
			proj.End = dest
		}
		proj.Pos = end
		_, caught := geometry.CircleContact(start, end, self.PositionAt(proj.Previous.AtMS), dest, 48.0)
		if caught || nowMS >= proj.Finish.AtMS {
			a.UnregisterProjectile(proj.ID)
			a.QueueSceneUpdate().ExpiredBullets = append(a.QueueSceneUpdate().ExpiredBullets, proj.ID)
			cast, _ := proj.Context.(*nezhaCast)
			if caught && cast != nil && !cast.caught {
				cast.caught = true
				self.SetCooldown(1, t.skill(1), nowMS+self.SkillCooldown(a, 1500, 1))
				applyBuffIDs(a, self, self, nowMS, 356501)
				t.emitCD(a, self, 1, false)
			}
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
	if proj.SkillTemplate != 356100 && proj.SkillTemplate != 356201 && proj.SkillTemplate != 356221 && proj.SkillTemplate != 356401 && proj.SkillTemplate != 356411 && proj.SkillTemplate != 356601 {
		return false
	}
	if proj.SkillTemplate != 356201 && proj.SkillTemplate != 356221 {
		piercingStep(a, self, proj, nowMS, false, 36.0, func(tgt *arena.TankActor) {
			t.bulletHit(a, self, tgt, proj, nowMS)
		})
		return true
	}
	total := float64(proj.Finish.AtMS - proj.Begin.AtMS)
	start := geometry.PointAt(proj.Start, proj.End, float64(proj.Previous.AtMS-proj.Begin.AtMS)/total)
	end := geometry.PointAt(proj.Start, proj.End, math.Min(1.0, float64(nowMS-proj.Begin.AtMS)/total))
	var best *arena.TankActor
	bestF := math.Inf(1)
	for _, tgt := range a.ActorsInOrder() {
		if !tgt.Alive || tgt.Camp == self.Camp || tgt.IsUntargetable(a, nowMS) {
			continue
		}
		if f, ok := arena.ActorContact(start, end, tgt, proj.Previous.AtMS, nowMS, geometry.TankContactRadius); ok {
			if best == nil || f < bestF || (f == bestF && tgt.ID < best.ID) {
				bestF = f
				best = tgt
			}
		}
	}
	if best != nil {
		if a.CheckAbsorbed(self, proj, start, end, proj.Previous.AtMS, nowMS) || self.ProjectileBlockedInArena(a, best, proj.Basic, nowMS) {
			a.UnregisterProjectile(proj.ID)
			a.QueueSceneUpdate().ExpiredBullets = append(a.QueueSceneUpdate().ExpiredBullets, proj.ID)
			return true
		}
		t.bulletHit(a, self, best, proj, nowMS)
		end = geometry.PointAt(start, end, bestF)
	}
	if best != nil || nowMS >= proj.Finish.AtMS {
		a.UnregisterProjectile(proj.ID)
		a.QueueSceneUpdate().BlownBullets = append(a.QueueSceneUpdate().BlownBullets, proj.ID)
		if self.Alive && self.Generation == proj.SourceGeneration {
			rStart := ptFromInt(intPoint(end))
			self.Shoot(a, self.PositionAt(nowMS), arena.ShootOptions{
				SkillTemplate: 356501,
				School:        combatmath.SchoolPhysical,
				Raw:           zeroDecimal(),
				Start:         &rStart,
				Target:        self,
				ThroughWalls:  true,
				Context:       proj.Context,
			}, nowMS)
		}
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

func (t *NezhaBehavior) Cast(a *arena.Arena, self *arena.TankActor, req arena.CastRequest, nowMS int64) bool {
	slot := req.Slot
	if _, ok := nezhaSlots[slot]; !ok || self.Blocked(a, "attack", nowMS) || self.SkillSealed(a, slot, nowMS) {
		return false
	}
	follow := slot == 1 && t.eFollow != nil
	if !follow && nowMS < self.CooldownEnd(slot) {
		return false
	}
	start := ptFromInt(req.Start)
	dest := ptFromInt(req.Dest)
	if start == dest || (slot == 2 && (t.form != nil || !a.Map.Inside(dest) || geometry.Dist(start, dest) > 720)) {
		return false
	}
	skill := t.skill(slot)
	power := self.CombatStat(a, "iAttack", nowMS)
	ownerID := self.ID
	if slot == 0 {
		self.SetCooldown(0, skill, nowMS+self.FireIntervalMS(a, nowMS))
		angles := []float64{0}
		if skill == 356601 {
			angles = []float64{-160, -120, -80, -40, 0, 40, 80, 120, 160}
		}
		for _, aim := range nezhaDirections(start, dest, angles) {
			self.Shoot(a, aim, arena.ShootOptions{
				SkillTemplate: skill,
				School:        combatmath.SchoolPhysical,
				Basic:         true,
				Raw:           power,
				Start:         &start,
			}, nowMS)
		}
		t.emitCD(a, self, 0, false)
		return true
	}
	if follow {
		t.endFollow(a, self, nowMS)
		applyBuffIDs(a, self, self, nowMS, 356111, 356112)
		dur := self.SetMotion(a, start, aimedPoint(start, dest, 240, true), 720, 8, 3, nowMS)
		self.ForcedUntil.Set(nowMS + dur)
		if self.Motion != nil {
			emitSkillScene(a, self, 356211, start, self.Motion.Dest, 0)
			emitMoveScene(a, self, intPoint(self.Motion.Dest), 720, 3)
		}
		t.emitCD(a, self, 1, false)
		return true
	}
	if slot == 1 {
		self.SetCooldown(1, skill, nowMS+self.SkillCooldown(a, 8000, 1))
		fl := &nezhaFollow{}
		fl.end.Set(nowMS + 3000)
		t.eFollow = fl
		applyBuffIDs(a, self, self, nowMS, 356111, 356112, 356205)
		cast := &nezhaCast{slot: 1, skill: skill, power: power, dest: dest, hits: make(map[arena.ActorGenKey]bool)}
		t.ready = cast
		a.Queue(nowMS+50, func(ar *arena.Arena, dueMS int64) {
			cur, ok := ar.Actor(ownerID)
			if !ok || t.ready != cast || !cur.Alive {
				return
			}
			t.ready = nil
			cStart := cur.PositionAt(dueMS)
			emitSkillScene(ar, cur, cast.skill, cStart, cast.dest, 0)
			angles := []float64{0}
			if cast.skill == 356221 {
				angles = []float64{0, 120, -120}
			}
			for _, d := range nezhaDirections(cStart, cast.dest, angles) {
				cur.Shoot(ar, d, arena.ShootOptions{
					SkillTemplate: cast.skill,
					School:        combatmath.SchoolPhysical,
					Raw:           decMulStr(ar.DecCtx, cast.power, "2.12"),
					Start:         &cStart,
					ThroughWalls:  true,
					Context:       cast,
				}, dueMS)
			}
		})
		emitSkillReadyScene(a, self, skill, start, dest, 0)
		a.Queue(nowMS+3000, func(ar *arena.Arena, dueMS int64) {
			if cur, ok := ar.Actor(ownerID); ok && t.eFollow == fl {
				t.endFollow(ar, cur, dueMS)
			}
		})
		t.emitCD(a, self, 1, true)
		t.emitCD(a, self, 1, false)
		return true
	}
	if slot == 10 {
		self.SetCooldown(10, skill, nowMS+self.SkillCooldown(a, 8000, 10))
		applyBuffIDs(a, self, self, nowMS, 356111, 356112)
		visited := make(map[arena.ActorGenKey]bool)
		angles := []float64{0}
		if skill == 356411 {
			angles = []float64{0, 120, -120}
		}
		for _, aim := range nezhaDirections(start, dest, angles) {
			self.Shoot(a, aim, arena.ShootOptions{
				SkillTemplate: skill,
				School:        combatmath.SchoolPhysical,
				Raw:           decMulStr(a.DecCtx, power, "1.69"),
				Start:         &start,
				ThroughWalls:  true,
				Context:       visited,
			}, nowMS)
		}
		t.emitCD(a, self, 10, false)
		return true
	}
	pos := ptFromInt(self.BlinkDestination(a, start, dest, nowMS))
	id := a.AddObject(356314, self.Camp, self.ID, intPoint(pos))
	cast := &nezhaCast{slot: 2, skill: 356301, dest: pos, objID: id, power: power}
	t.ready = cast
	self.SetCooldown(2, 356301, nowMS+self.SkillCooldown(a, 30000, 2))
	emitSkillReadyScene(a, self, 356301, start, pos, 0)
	applyBuffIDs(a, self, self, nowMS, 356111, 356112)
	a.Queue(nowMS+100, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(ownerID)
		if !ok || t.ready != cast || !cur.Alive {
			return
		}
		t.ready = nil
		t.form = cast
		cast.intangible = true
		cast.maxHP = cur.MaxHP
		cast.end.Set(dueMS + 13000)
		cur.Cleanse(ar, dueMS)
		_, _ = cur.RestoreHP(ar, decMulStr(ar.DecCtx, decSub(ar.DecCtx, cur.MaxHP, cur.HP), "0.4"), cur, dueMS)
		cur.Position = intPoint(cast.dest)
		cur.Motion = nil
		applyBuffIDs(ar, cur, cur, dueMS, 356302)
		emitMoveScene(ar, cur, cur.Position, 0, 5)
		cur.SyncSpeed(ar, dueMS)
		ar.Queue(dueMS+1000, func(a2 *arena.Arena, lMS int64) {
			c2, ok2 := a2.Actor(ownerID)
			if !ok2 || t.form != cast || !c2.Alive {
				return
			}
			cast.intangible = false
			a2.RemoveObject(cast.objID, true)
			removeBuffIDs(a2, c2, lMS, 356302)
			var tgts []*arena.TankActor
			for _, tgt := range a2.ActorsInOrder() {
				if !tgt.Alive || tgt.Camp == c2.Camp || !tgt.IsAreaTargetable(a2, lMS) {
					continue
				}
				if geometry.Dist(cast.dest, tgt.PositionAt(lMS)) <= 216 {
					tgts = append(tgts, tgt)
				}
			}
			cnt := 0
			for _, tgt := range tgts {
				if !tgt.IsNPC {
					cnt++
				}
			}
			if cnt > 3 {
				cnt = 3
			}
			cast.count = cnt
			for _, tgt := range tgts {
				dealSchoolDamage(a2, c2, tgt, decMulStr(a2.DecCtx, cast.power, "2.1"), combatmath.SchoolPhysical, 356301, lMS)
				applyBuffIDs(a2, c2, tgt, lMS, 356322)
			}
			cast.landed = true
			bonus := decMul(a2.DecCtx, decMulStr(a2.DecCtx, cast.maxHP, "0.15"), pycompat.DecimalFromInt(int64(cast.count)))
			c2.MaxHP = decAdd(a2.DecCtx, cast.maxHP, bonus)
			t.syncMaxHP(a2, c2)
			nextHP := decAdd(a2.DecCtx, c2.HP, bonus)
			if nextHP.Cmp(c2.MaxHP) > 0 {
				nextHP = c2.MaxHP
			}
			c2.CommitHP(a2, nextHP, c2, false, lMS)
			for _, tmpl := range nezhaFormBuffs {
				if tmpl == 356324 || tmpl == 356325 {
					if cast.count == 0 {
						continue
					}
					c2.ApplyBuff(a2, arena.BuffSpec{TemplateID: tmpl, SourceID: c2.ID, DurationMS: 12000, HasDuration: true, Stacks: cast.count, HasStacks: true}, lMS)
				} else {
					applyBuffDur(a2, c2, c2, tmpl, 12000, lMS)
				}
			}
			for _, s := range []int{0, 1, 10} {
				t.emitCD(a2, c2, s, true)
			}
			c2.SyncSpeed(a2, lMS)
		})
		ar.Queue(cast.end.AtMS, func(a2 *arena.Arena, eMS int64) {
			if c2, ok2 := a2.Actor(ownerID); ok2 && t.form == cast {
				t.endForm(a2, c2, eMS)
			}
		})
	})
	t.emitCD(a, self, 2, false)
	return true
}
