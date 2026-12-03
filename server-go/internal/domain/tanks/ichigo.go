package tanks

import (
	"math"

	"github.com/cockroachdb/apd/v3"

	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/combatmath"
	"github.com/bangbang/server-go/internal/domain/geometry"
)

var ichigoSlots = map[int]int{0: 339100, 1: 339201, 2: 339301, 10: 339401}

type ichigoReady struct {
	slot             int
	targetID         int
	targetGeneration int
	power            *apd.Decimal
}

type ichigoVanish struct {
	power   *apd.Decimal
	targets []arena.ActorGenKey
	object  uint32
}

// IchigoBehavior implements tank 10000064 (Ichigo).
type IchigoBehavior struct {
	arena.BaseBehavior
	borrowed    bool
	eCount      int
	eNextCharge arena.Deadline
	ready       *ichigoReady
	vanish      *ichigoVanish
	nextStackAt arena.Deadline
}

// NewIchigoBehavior constructs an Ichigo tank behavior.
func NewIchigoBehavior() arena.TankBehavior {
	return &IchigoBehavior{
		eCount: 3,
	}
}

func (t *IchigoBehavior) HandlesSlot0Cast() bool {
	return true
}

func (t *IchigoBehavior) IsReady() bool {
	return t.ready != nil
}

// SetBorrowedMode isolates Kakashi's borrowed E execution from Ichigo's passives and slot overwrites.
func (t *IchigoBehavior) SetBorrowedMode(borrowed bool) {
	t.borrowed = borrowed
}

func (t *IchigoBehavior) syncECharge(self *arena.TankActor) {
	if t.borrowed || self == nil || self.Cooldowns == nil {
		return
	}
	cs, ok := self.Cooldowns.Get(1)
	if !ok {
		cs = &arena.CooldownSlot{Slot: 1, SkillID: ichigoSlots[1]}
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

func (t *IchigoBehavior) syncCooldownSlots(self *arena.TankActor) {
	if self == nil || self.Cooldowns == nil {
		return
	}
	for _, slot := range []int{0, 1, 2, 10} {
		skillID := ichigoSlots[slot]
		cs, ok := self.Cooldowns.Get(slot)
		if !ok {
			self.Cooldowns.Set(slot, &arena.CooldownSlot{Slot: slot, SkillID: skillID})
		} else if cs.SkillID == 0 {
			cs.SkillID = skillID
		}
	}
	t.syncECharge(self)
}

func (t *IchigoBehavior) CooldownPacket(_ *arena.Arena, self *arena.TankActor, slot int, nowMS int64) *arena.Packet {
	if _, ok := ichigoSlots[slot]; !ok {
		return nil
	}
	sk := t.skill(self, slot, nowMS)
	cnt := int8(-1)
	var next int64
	if slot == 1 {
		cnt = int8(t.eCount)
		if t.eNextCharge.Active {
			next = t.eNextCharge.AtMS
		}
	}
	end := self.CooldownEnd(slot)
	if sk == 339306 {
		end = 0
	}
	pkt := arena.EncodeCooldown(uint32(sk), uint8(slot), cnt, uint64(max64(0, end)), uint64(max64(0, next)), uint32(self.ID))
	return &pkt
}

func (t *IchigoBehavior) skill(self *arena.TankActor, slot int, nowMS int64) int {
	if slot == 0 {
		if self.HasBuff(339111, nowMS) {
			return 339121
		}
		if self.HasBuff(339308, nowMS) {
			return 339106
		}
		return 339100
	}
	if slot == 2 && self.HasBuff(339303, nowMS) {
		return 339306
	}
	if slot == 10 && self.HasBuff(339302, nowMS) {
		return 339305
	}
	return ichigoSlots[slot]
}

func (t *IchigoBehavior) emitCD(a *arena.Arena, self *arena.TankActor, slot int, changed bool, nowMS int64) {
	if t.borrowed {
		return
	}
	sk := t.skill(self, slot, nowMS)
	cnt := int8(-1)
	var next int64
	if slot == 1 {
		cnt = int8(t.eCount)
		if t.eNextCharge.Active {
			next = t.eNextCharge.AtMS
		}
	}
	end := self.CooldownEnd(slot)
	if sk == 339306 {
		end = 0
	}
	emitCooldownSlot(a, self, sk, slot, cnt, max64(0, end), max64(0, next), changed)
}

// AddResource implements arena.ResourceProvider for external MP grants/drains (0..150).
func (t *IchigoBehavior) AddResource(a *arena.Arena, self *arena.TankActor, delta int, nowMS int64) {
	t.resource(a, self, delta, nowMS)
}

func (t *IchigoBehavior) resource(a *arena.Arena, self *arena.TankActor, delta int, _ int64) {
	if self.NoelBoxID != 0 {
		return
	}
	old := self.MP
	next := old + delta
	if next < 0 {
		next = 0
	} else if next > 150 {
		next = 150
	}
	self.MP = next
	if next != old {
		a.QueueSceneUpdate().MP = append(a.QueueSceneUpdate().MP, arena.ValueEvent{Owner: uint32(self.ID), Value: int32(next)})
	}
}

func (t *IchigoBehavior) OnSpawn(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	if t.borrowed {
		return
	}
	a.RegisterDeadline(&t.eNextCharge, &t.nextStackAt)
	self.MP = 150
	t.ready = nil
	t.vanish = nil
	t.nextStackAt.Clear()
	t.syncCooldownSlots(self)
	applyBuffIDs(a, self, self, nowMS, 339101, 339102)
	a.QueueSceneUpdate().MP = append(a.QueueSceneUpdate().MP, arena.ValueEvent{Owner: uint32(self.ID), Value: 150})
	for _, s := range []int{0, 2, 10} {
		t.emitCD(a, self, s, true, nowMS)
	}
	t.stepEnergy(a, self.ID, self.Generation, nowMS+3000)
}

func (t *IchigoBehavior) stepEnergy(a *arena.Arena, ownerID, gen int, atMS int64) {
	a.Queue(atMS, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(ownerID)
		if !ok || !cur.Alive || cur.Generation != gen {
			return
		}
		t.stepEnergy(ar, ownerID, gen, dueMS+3000)
		t.resource(ar, cur, 5, dueMS)
	})
}

func (t *IchigoBehavior) empower(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	if t.borrowed {
		return
	}
	applyBuffIDs(a, self, self, nowMS, 339111)
	t.emitCD(a, self, 0, true, nowMS)
}

func (t *IchigoBehavior) hit(a *arena.Arena, self, target *arena.TankActor, power *apd.Decimal, critDisplay bool, nowMS int64) {
	out, _ := self.Damage(a, target, power, arena.DamageOptions{
		School:          combatmath.SchoolPhysical,
		CriticalDisplay: critDisplay,
	}, nowMS)
	if !t.borrowed && out.Applied && out.Result.HPLoss != nil && out.Result.HPLoss.Sign() > 0 && self.Alive && (!t.nextStackAt.Active || nowMS >= t.nextStackAt.AtMS) {
		t.nextStackAt.Set(nowMS + 500)
		applyBuffIDs(a, self, self, nowMS, 339112, 339113, 339114)
	}
}

func (t *IchigoBehavior) RemoveBuff(a *arena.Arena, self *arena.TankActor, buff *arena.BuffInstance, nowMS int64) {
	if buff == nil {
		return
	}
	slot := -1
	switch buff.TemplateID {
	case 339111, 339308:
		slot = 0
	case 339303:
		slot = 2
	case 339302:
		slot = 10
	}
	if slot >= 0 && !t.borrowed {
		t.emitCD(a, self, slot, true, nowMS)
		t.emitCD(a, self, slot, false, nowMS)
	}
}

func (t *IchigoBehavior) cleanseAll(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	self.Cleanse(a, nowMS)
	for _, b := range self.Buffs.Values() {
		src, ok := a.Actor(b.SourceID)
		if ok && src.Camp != self.Camp {
			et := rowInt(buffRow(a.Catalog, b.TemplateID), "nEffectType", 0)
			if et == 0 {
				et = b.EffectType
			}
			if et == 30 || et == 35 || et == 36 || et == 39 || et == 62 || et == 66 {
				self.RemoveBuffByTemplate(a, b.TemplateID, nowMS)
			}
		}
	}
}

func (t *IchigoBehavior) SpeedOverride(a *arena.Arena, self *arena.TankActor, nowMS int64) (float64, bool) {
	if t.vanish != nil {
		return 0, true
	}
	return 0, false
}

func (t *IchigoBehavior) Blocked(a *arena.Arena, self *arena.TankActor, action string, nowMS int64) bool {
	return t.vanish != nil || t.BaseBehavior.Blocked(a, self, action, nowMS)
}

func (t *IchigoBehavior) CCImmune(a *arena.Arena, self *arena.TankActor, slow bool, nowMS int64) bool {
	return t.vanish != nil
}

func (t *IchigoBehavior) RejectBuff(a *arena.Arena, self *arena.TankActor, spec arena.BuffSpec, nowMS int64) bool {
	if t.vanish == nil {
		return false
	}
	src, ok := a.Actor(spec.SourceID)
	return ok && src.Camp != self.Camp
}

func (t *IchigoBehavior) IsUntargetable(a *arena.Arena, self *arena.TankActor, nowMS int64) bool {
	return t.vanish != nil
}

func (t *IchigoBehavior) DamageImmune(a *arena.Arena, self, src *arena.TankActor, opts arena.DamageOptions, nowMS int64) bool {
	return t.vanish != nil
}

func (t *IchigoBehavior) endVanish(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	cast := t.vanish
	t.vanish = nil
	if cast == nil {
		return
	}
	removeBuffIDs(a, self, nowMS, 339336, 339346)
	a.RemoveObject(cast.object, false)
	self.SyncSpeed(a, nowMS)
}

func (t *IchigoBehavior) Interrupt(a *arena.Arena, self *arena.TankActor, _ string, nowMS int64) {
	if self.Alive && t.vanish != nil {
		return
	}
	t.ready = nil
	if !self.Alive {
		t.endVanish(a, self, nowMS)
	}
}

func (t *IchigoBehavior) Update(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	for t.eNextCharge.Active && nowMS >= t.eNextCharge.AtMS {
		t.eCount = min(3, t.eCount+1)
		if t.eCount < 3 {
			t.eNextCharge.Set(t.eNextCharge.AtMS + self.SkillCooldown(a, 6000, -1))
		} else {
			t.eNextCharge.Clear()
		}
		t.syncECharge(self)
		t.emitCD(a, self, 1, false, nowMS)
	}
}

func (t *IchigoBehavior) HandleFlight(a *arena.Arena, self *arena.TankActor, proj *arena.FlightProjectile, nowMS int64) bool {
	if proj.SkillTemplate == 339201 {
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
		a.UnregisterProjectile(proj.ID)
		a.QueueSceneUpdate().ExpiredBullets = append(a.QueueSceneUpdate().ExpiredBullets, proj.ID)
		return true
	}
	switch proj.SkillTemplate {
	case 339100, 339106, 339305, 339401:
	default:
		return false
	}
	piercingStep(a, self, proj, nowMS, !proj.Basic, geometry.TankContactRadius, func(target *arena.TankActor) {
		if proj.Basic {
			targets := []*arena.TankActor{target}
			if proj.SkillTemplate != 339100 {
				targets = areaEnemyTargets(a, self, target.PositionAt(nowMS), 96, nowMS)
			}
			for _, tgt := range targets {
				_, _ = self.Damage(a, tgt, proj.Raw, arena.DamageOptions{
					School: combatmath.SchoolPhysical,
					Basic:  true,
				}, nowMS)
			}
			return
		}
		current := self.Alive && self.Generation == proj.SourceGeneration
		if current {
			t.hit(a, self, target, proj.Raw, false, nowMS)
		} else {
			dealSchoolDamage(a, self, target, proj.Raw, combatmath.SchoolPhysical, proj.SkillTemplate, nowMS)
		}
		buffID := 339402
		if proj.SkillTemplate == 339305 {
			buffID = 339315
		}
		applyBuffIDs(a, self, target, nowMS, buffID)
	})
	return true
}

func (t *IchigoBehavior) enhanced(a *arena.Arena, self *arena.TankActor, start, dest geometry.Point, nowMS int64) {
	power := self.CombatStat(a, "iAttack", nowMS)
	landed := false
	for _, tgt := range areaEnemyTargets(a, self, geometry.Point{}, -1, nowMS) {
		pos := tgt.PositionAt(nowMS)
		if !geometry.InStrip(pos, start, dest, 408, 72) {
			continue
		}
		if _, hasWater := geometry.RectContact(start, pos, a.WaterWallRects(nowMS), 0); hasWater {
			continue
		}
		tip := !geometry.InStrip(pos, start, dest, 240, 72)
		raw := power
		if tip {
			raw = decMulStr(a.DecCtx, power, "1.5")
		}
		out, _ := self.Damage(a, tgt, raw, arena.DamageOptions{
			School: combatmath.SchoolPhysical,
			Basic:  true,
		}, nowMS)
		if out.Applied && out.Result.HPLoss != nil && out.Result.HPLoss.Sign() > 0 {
			landed = true
		}
		if tip {
			applyBuffIDs(a, self, tgt, nowMS, 339122)
		}
		if tgt.BuffSource(339210) == self.ID {
			removeBuffIDs(a, tgt, nowMS, 339210)
		}
		applyBuffIDs(a, self, tgt, nowMS, 339127)
	}
	if landed {
		_, _ = self.RestoreHP(a, power, self, nowMS)
		t.resource(a, self, 15, nowMS)
	}
	emitSkillScene(a, self, 339121, start, dest, 0)
	removeBuffIDs(a, self, nowMS, 339111)
}

func (t *IchigoBehavior) airborne(a *arena.Arena, target *arena.TankActor, nowMS int64) bool {
	for _, b := range target.Buffs.Values() {
		if b.End.Active && b.End.AtMS > nowMS && rowInt(buffRow(a.Catalog, b.TemplateID), "nBuffShowType", 0) == 1 {
			return true
		}
	}
	return false
}

func (t *IchigoBehavior) Cast(a *arena.Arena, self *arena.TankActor, req arena.CastRequest, nowMS int64) bool {
	slot := req.Slot
	if _, ok := ichigoSlots[slot]; !ok || !self.Alive || t.vanish != nil {
		return false
	}
	sk := t.skill(self, slot, nowMS)
	if slot != 2 || sk == 339306 {
		if self.Blocked(a, "attack", nowMS) || self.SkillSealed(a, slot, nowMS) {
			return false
		}
	}
	if sk != 339306 && nowMS < self.CooldownEnd(slot) {
		return false
	}
	start := ptFromInt(req.Start)
	dest := ptFromInt(req.Dest)
	if ((slot == 0 || slot == 10) && start == dest) || t.ready != nil {
		return false
	}
	var target *arena.TankActor
	if slot == 1 {
		if t.eCount == 0 || self.MP < 40 {
			return false
		}
		tgt, ok := a.Actor(req.TargetID)
		if !ok || tgt.ID == self.ID || !tgt.Alive || tgt.IsUntargetable(a, nowMS) || geometry.Dist(start, tgt.PositionAt(nowMS)) > 432 {
			return false
		}
		if tgt.HasBuff(339210, nowMS) && tgt.BuffSource(339210) == self.ID {
			return false
		}
		if tgt.Camp != self.Camp && !a.TeamVisible(self, tgt, nowMS) {
			return false
		}
		target = tgt
	}
	if slot == 10 && self.MP < 30 {
		return false
	}
	if sk == 339306 {
		bestD := math.Inf(1)
		for _, ac := range a.ActorsInOrder() {
			if !ac.Alive || ac.Camp == self.Camp || ac.IsUntargetable(a, nowMS) || !t.airborne(a, ac, nowMS) || !a.TeamVisible(self, ac, nowMS) {
				continue
			}
			d := geometry.Dist(start, ac.PositionAt(nowMS))
			if d <= 600 && (target == nil || d < bestD || (d == bestD && ac.ID < target.ID)) {
				bestD = d
				target = ac
			}
		}
		if target == nil {
			return false
		}
	}
	power := self.CombatStat(a, "iAttack", nowMS)
	ownerID := self.ID
	switch {
	case slot == 0:
		self.SetCooldown(0, sk, nowMS+self.SkillCooldown(a, self.FireIntervalMS(a, nowMS), 0))
		if sk == 339121 {
			t.enhanced(a, self, start, dest, nowMS)
		} else {
			self.Shoot(a, dest, arena.ShootOptions{
				SkillTemplate: sk,
				School:        combatmath.SchoolPhysical,
				Basic:         true,
				Raw:           power,
				Start:         &start,
			}, nowMS)
		}
	case slot == 1:
		t.eCount--
		if !t.eNextCharge.Active {
			t.eNextCharge.Set(nowMS + self.SkillCooldown(a, 6000, -1))
		}
		t.syncECharge(self)
		self.SetCooldown(1, 339201, nowMS+self.SkillCooldown(a, 1500, 1))
		ready := &ichigoReady{slot: 1, targetID: target.ID, targetGeneration: target.Generation, power: power}
		t.ready = ready
		a.Queue(nowMS+50, func(ar *arena.Arena, dueMS int64) {
			cur, ok := ar.Actor(ownerID)
			if !ok || t.ready != ready || !cur.Alive {
				return
			}
			t.ready = nil
			tgt, okT := ar.Actor(ready.targetID)
			if !okT || !tgt.Alive || tgt.Generation != ready.targetGeneration {
				return
			}
			cStart := cur.PositionAt(dueMS)
			aim := tgt.PositionAt(dueMS)
			bDest := cur.BlinkDestination(ar, cStart, aim, dueMS)
			cur.Position = bDest
			cur.Motion = nil
			cur.ForcedUntil.Set(dueMS)
			cur.Shoot(ar, aim, arena.ShootOptions{
				SkillTemplate: 339201,
				School:        combatmath.SchoolPhysical,
				Raw:           zeroDecimal(),
				Start:         &cStart,
				Target:        tgt,
				FixedDest:     true,
				ThroughWalls:  true,
			}, dueMS)
			emitMoveScene(ar, cur, bDest, 0, 5)
			if tgt.Camp != cur.Camp {
				t.hit(ar, cur, tgt, decMulStr(ar.DecCtx, ready.power, "1.25"), false, dueMS)
				applyBuffIDs(ar, cur, tgt, dueMS, 339210)
			}
			applyBuffIDs(ar, cur, cur, dueMS, 339204, 339205, 339206)
			t.empower(ar, cur, dueMS)
		})
		t.resource(a, self, -40, nowMS)
		applyBuffIDs(a, self, self, nowMS, 339207)
	case slot == 10:
		self.SetCooldown(10, sk, nowMS+self.SkillCooldown(a, 8000, 10))
		t.resource(a, self, -30, nowMS)
		self.Shoot(a, dest, arena.ShootOptions{
			SkillTemplate: sk,
			School:        combatmath.SchoolPhysical,
			Raw:           decMulStr(a.DecCtx, power, "1.65"),
			Start:         &start,
			ThroughWalls:  true,
		}, nowMS)
		if sk == 339305 {
			removeBuffIDs(a, self, nowMS, 339302)
		}
		t.empower(a, self, nowMS)
	case sk == 339301:
		self.SetCooldown(2, 339301, nowMS+self.SkillCooldown(a, 25000, 2))
		ready := &ichigoReady{slot: 2}
		t.ready = ready
		a.Queue(nowMS+50, func(ar *arena.Arena, dueMS int64) {
			cur, ok := ar.Actor(ownerID)
			if !ok || t.ready != ready || !cur.Alive {
				return
			}
			t.ready = nil
			t.cleanseAll(ar, cur, dueMS)
			t.resource(ar, cur, 75, dueMS)
			cur.SetCooldown(10, 339305, 0)
			applyBuffIDs(ar, cur, cur, dueMS, 339301, 339302, 339303, 339308, 339309)
			t.empower(ar, cur, dueMS)
			for _, s := range []int{0, 2, 10} {
				t.emitCD(ar, cur, s, true, dueMS)
			}
			t.emitCD(ar, cur, 10, false, dueMS)
		})
		emitSkillScene(a, self, sk, start, start, 0)
	default:
		center := target.PositionAt(nowMS)
		targets := areaEnemyTargets(a, self, center, 96, nowMS)
		self.Position = self.BlinkDestination(a, start, center, nowMS)
		self.Motion = nil
		removeBuffIDs(a, self, nowMS, 339303)
		objID := a.AddObject(339327, self.Camp, self.ID, intPoint(center))
		keys := make([]arena.ActorGenKey, 0, len(targets))
		for _, tgt := range targets {
			keys = append(keys, arena.ActorGenKey{ID: tgt.ID, Generation: tgt.Generation})
		}
		van := &ichigoVanish{
			power:   power,
			targets: keys,
			object:  objID,
		}
		t.vanish = van
		for _, tgt := range targets {
			applyBuffIDs(a, self, tgt, nowMS, 339306)
		}
		applyBuffIDs(a, self, self, nowMS, 339336, 339346)
		t.empower(a, self, nowMS)
		self.SyncSpeed(a, nowMS)
		emitMoveScene(a, self, self.Position, 0, 5)
		t.stepCut(a, ownerID, van, 0, nowMS+375)
	}
	if a.ActiveCaster != self {
		t.emitCD(a, self, slot, false, nowMS)
	}
	return true
}

func (t *IchigoBehavior) stepCut(a *arena.Arena, ownerID int, van *ichigoVanish, idx int, atMS int64) {
	a.Queue(atMS, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(ownerID)
		if !ok || t.vanish != van || !cur.Alive {
			return
		}
		for _, k := range van.targets {
			if tgt, okT := ar.Actor(k.ID); okT && tgt.Alive && tgt.Generation == k.Generation {
				t.hit(ar, cur, tgt, decMulStr(ar.DecCtx, van.power, "1.5"), true, dueMS)
			}
		}
		if idx < 3 {
			t.stepCut(ar, ownerID, van, idx+1, dueMS+375)
		} else {
			t.endVanish(ar, cur, dueMS)
		}
	})
}

func zeroDecimal() *apd.Decimal {
	return apd.New(0, 0)
}
