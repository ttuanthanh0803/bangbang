package tanks

import (
	"encoding/binary"
	"math"

	"github.com/cockroachdb/apd/v3"

	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/combatmath"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/protocol"
)

var zoroSlots = map[int]int{0: 351100, 1: 351201, 2: 351301, 10: 351401}

type zoroMark struct {
	generation       int
	targetGeneration int
	end              arena.Deadline
	version          int
}

type zoroReflect struct {
	generation int
	power      *apd.Decimal
	end        arena.Deadline
}

type zoroCast struct {
	start      geometry.Point
	dest       geometry.Point
	power      *apd.Decimal
	generation int
}

// ZoroBehavior implements tank 10000077 (Zoro).
type ZoroBehavior struct {
	arena.BaseBehavior
	borrowed        bool
	ready           *zoroCast
	spaceCount      int
	spaceNextCharge arena.Deadline
	scatterCount    int
	marks           map[int]*zoroMark
	reflections     []*zoroReflect
}

// NewZoroBehavior constructs a Zoro tank behavior.
func NewZoroBehavior() arena.TankBehavior {
	return &ZoroBehavior{
		spaceCount: 3,
		marks:      make(map[int]*zoroMark),
	}
}

// SetBorrowedMode isolates Kakashi's borrowed E from Zoro's passive Oni mark (_mark).
func (t *ZoroBehavior) SetBorrowedMode(borrowed bool) {
	t.borrowed = borrowed
}

func (t *ZoroBehavior) HandlesSlot0Cast() bool { return true }

func (t *ZoroBehavior) IsReady() bool { return t.ready != nil }

func (t *ZoroBehavior) syncSpaceCharge(self *arena.TankActor) {
	if self == nil || self.Cooldowns == nil {
		return
	}
	if cs, ok := self.Cooldowns.Get(2); ok && cs != nil {
		cs.Charges = &combatmath.Charges{Maximum: 3, Available: t.spaceCount}
		cs.NextCharge = t.spaceNextCharge
	}
}

func (t *ZoroBehavior) emitCD(a *arena.Arena, self *arena.TankActor, slot int) {
	cnt := int8(-1)
	var next int64
	if slot == 2 {
		cnt = int8(t.spaceCount)
		if t.spaceNextCharge.Active {
			next = t.spaceNextCharge.AtMS
		}
	}
	emitCooldownSlot(a, self, zoroSlots[slot], slot, cnt, self.CooldownEnd(slot), next, false)
}

// CooldownPacket returns the MsgSBattleCooldown (1572) packet for slot, including Space charge state on slot 2.
func (t *ZoroBehavior) CooldownPacket(_ *arena.Arena, self *arena.TankActor, slot int, _ int64) *arena.Packet {
	skillID, ok := zoroSlots[slot]
	if !ok {
		return nil
	}
	cnt := int8(-1)
	var next uint64
	if slot == 2 {
		cnt = int8(t.spaceCount)
		if t.spaceNextCharge.Active {
			next = uint64(t.spaceNextCharge.AtMS)
		}
	}
	pkt := arena.EncodeCooldown(uint32(skillID), uint8(slot), cnt, uint64(self.CooldownEnd(slot)), next, uint32(self.ID))
	return &pkt
}

func (t *ZoroBehavior) OnSpawn(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	a.RegisterDeadline(&t.spaceNextCharge)
	t.reflections = nil
	t.syncSpaceCharge(self)
	applyBuffIDs(a, self, self, nowMS, 351101)
}

func (t *ZoroBehavior) applyMark(a *arena.Arena, self, target *arena.TankActor, gen int, nowMS int64) {
	if t.borrowed {
		return
	}
	applyBuffIDs(a, self, target, nowMS, 351111, 351112, 351113)
	if target.HasBuff(351112, nowMS) && target.BuffSource(351112) == self.ID {
		mk := &zoroMark{
			generation:       gen,
			targetGeneration: target.Generation,
			version:          target.BuffVersion(351112),
		}
		mk.end.Set(nowMS + 3000)
		a.RegisterDeadline(&mk.end)
		t.marks[target.ID] = mk
	}
}

func (t *ZoroBehavior) OnTargetDeath(a *arena.Arena, self, target *arena.TankActor, nowMS int64) {
	mk, ok := t.marks[target.ID]
	delete(t.marks, target.ID)
	if !ok || mk.end.AtMS <= nowMS || mk.generation != self.Generation || !self.Alive || mk.targetGeneration != target.Generation || target.BuffVersion(351112) != mk.version || target.BuffSource(351112) != self.ID {
		return
	}
	self.SetCooldown(1, 351201, nowMS)
	t.emitCD(a, self, 1)
	pos := self.PositionAt(nowMS)
	emitSkillScene(a, self, 351121, pos, pos, 0)
}

func (t *ZoroBehavior) basicHit(a *arena.Arena, self, target *arena.TankActor, proj *arena.FlightProjectile, nowMS int64) {
	mk := t.marks[target.ID]
	marked := mk != nil && mk.end.AtMS > nowMS && mk.targetGeneration == target.Generation && target.HasBuff(351112, nowMS) && target.BuffSource(351112) == self.ID
	_, _ = self.Damage(a, target, proj.Raw, arena.DamageOptions{
		School:           combatmath.SchoolPhysical,
		SkillID:          proj.SkillTemplate,
		Basic:            true,
		BulletID:         proj.ID,
		AttackerAP:       proj.AttackerAP,
		SourceGeneration: proj.SourceGeneration,
		HasSourceGen:     true,
	}, nowMS)
	if marked && self.Alive && self.Generation == proj.SourceGeneration && self.Generation == mk.generation {
		t.applyMark(a, self, target, mk.generation, nowMS)
		_, _ = self.RestoreHP(a, decMulStr(a.DecCtx, proj.AttackerAP, "0.25"), self, nowMS)
		for _, slot := range []int{1, 10} {
			self.SetCooldown(slot, zoroSlots[slot], max64(nowMS, self.CooldownEnd(slot)-500))
			t.emitCD(a, self, slot)
		}
		if t.spaceNextCharge.Active {
			t.spaceNextCharge.Set(max64(nowMS, t.spaceNextCharge.AtMS-500))
			t.syncSpaceCharge(self)
			t.emitCD(a, self, 2)
		}
	}
}

func (t *ZoroBehavior) skillHit(a *arena.Arena, self, target *arena.TankActor, proj *arena.FlightProjectile, nowMS int64) {
	missing := decSub(a.DecCtx, target.MaxHP, target.HP)
	t.applyMark(a, self, target, proj.SourceGeneration, nowMS)
	_, _ = self.Damage(a, target, proj.Raw, arena.DamageOptions{
		School:           combatmath.SchoolPhysical,
		SkillID:          proj.SkillTemplate,
		BulletID:         proj.ID,
		Reflected:        proj.Reflected,
		AttackerAP:       proj.AttackerAP,
		SourceGeneration: proj.SourceGeneration,
		HasSourceGen:     true,
	}, nowMS)
	if proj.SkillTemplate == 351301 {
		dealSchoolDamage(a, self, target, decMulStr(a.DecCtx, missing, "0.05"), combatmath.SchoolTrue, 351301, nowMS)
		applyBuffIDs(a, self, target, nowMS, 351303)
	}
}

func (t *ZoroBehavior) HandleFlight(a *arena.Arena, self *arena.TankActor, proj *arena.FlightProjectile, nowMS int64) bool {
	if proj.SkillTemplate == 351100 {
		piercingStep(a, self, proj, nowMS, false, geometry.TankContactRadius, func(target *arena.TankActor) {
			t.basicHit(a, self, target, proj, nowMS)
		})
		return true
	}
	switch proj.SkillTemplate {
	case 351301, 351411:
		piercingStep(a, self, proj, nowMS, true, geometry.TankContactRadius, func(target *arena.TankActor) {
			t.skillHit(a, self, target, proj, nowMS)
		})
		return true
	}
	return false
}

// AbsorbProjectile implements arena.ProjectileAbsorber for Zoro's R reflect buff (351401).
func (t *ZoroBehavior) AbsorbProjectile(a *arena.Arena, self *arena.TankActor, proj *arena.FlightProjectile, start, end geometry.Point, prevMS, nowMS int64) bool {
	if !self.HasBuff(351401, nowMS) || self.IsUntargetable(a, nowMS) {
		return false
	}
	if proj.TargetID != 0 && proj.TargetID != self.ID {
		return false
	}
	selfKey := arena.ActorGenKey{ID: self.ID, Generation: self.Generation}
	for _, k := range proj.HitsGen {
		if k == selfKey {
			return false
		}
	}
	if proj.SharedHits != nil {
		if _, ok := proj.SharedHits[selfKey]; ok {
			return false
		}
	}
	hitFrac, hit := arena.ActorContact(start, end, self, prevMS, nowMS, geometry.TankContactRadius)
	if !hit {
		return false
	}
	if !proj.ThroughWalls {
		if wf, ok := a.Map.WallContact(start, end, 0, nil, true); ok && wf <= hitFrac {
			return false
		}
	}
	if proj.SkillTemplate != 352501 {
		if water := a.WaterWallRects(nowMS); len(water) > 0 {
			if wf, ok := geometry.RectContact(start, end, water, 0); ok && wf <= hitFrac {
				return false
			}
		}
	}
	if proj.Reflected {
		return true
	}
	req := &zoroReflect{generation: self.Generation, power: self.CombatStat(a, "iAttack", nowMS)}
	req.end.Set(nowMS + 2000)
	a.RegisterDeadline(&req.end)
	ownerID := self.ID
	a.Queue(nowMS, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(ownerID)
		if !ok || !cur.Alive || cur.Generation != req.generation {
			return
		}
		t.reflections = append(t.reflections, req)
		if cur.Human {
			ar.EmitPacket(arena.Packet{MsgID: 1590, ViewerID: cur.ID})
		}
	})
	return true
}

func (t *ZoroBehavior) reflectReply(a *arena.Arena, self *arena.TankActor, dest geometry.Point, nowMS int64) {
	if len(t.reflections) == 0 {
		return
	}
	req := t.reflections[0]
	t.reflections = t.reflections[1:]
	start := self.PositionAt(nowMS)
	if !self.Alive || self.Generation != req.generation || req.end.AtMS < nowMS || start == dest {
		return
	}
	self.Shoot(a, dest, arena.ShootOptions{
		SkillTemplate: 351411,
		School:        combatmath.SchoolPhysical,
		Raw:           decMulStr(a.DecCtx, req.power, "1.5"),
		Start:         &start,
		Reflected:     true,
		ThroughWalls:  true,
	}, nowMS)
}

func (t *ZoroBehavior) HandleInput(a *arena.Arena, self *arena.TankActor, msgID uint16, payload []byte, nowMS int64) bool {
	if msgID == protocol.MsgCBattleAttack {
		if len(payload) >= 12 && binary.LittleEndian.Uint32(payload[0:4]) == a.SceneID {
			x := float64(int16(binary.LittleEndian.Uint16(payload[8:10])))
			y := float64(int16(binary.LittleEndian.Uint16(payload[10:12])))
			t.reflectReply(a, self, geometry.Point{X: x, Y: y}, nowMS)
		}
		return true
	}
	return false
}

func (t *ZoroBehavior) SpeedOverride(a *arena.Arena, self *arena.TankActor, nowMS int64) (float64, bool) {
	if t.ready != nil {
		return 0, true
	}
	return 0, false
}

func (t *ZoroBehavior) Blocked(a *arena.Arena, self *arena.TankActor, action string, nowMS int64) bool {
	return t.ready != nil || t.BaseBehavior.Blocked(a, self, action, nowMS)
}

func (t *ZoroBehavior) Interrupt(a *arena.Arena, self *arena.TankActor, _ string, nowMS int64) {
	if t.ready != nil {
		t.ready = nil
		a.EmitPacket(arena.EncodeInterrupt(uint32(self.ID), 351201))
	}
	removeBuffIDs(a, self, nowMS, 351401, 351402)
	self.SyncSpeed(a, nowMS)
}

func (t *ZoroBehavior) Update(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	if t.spaceNextCharge.Active && nowMS >= t.spaceNextCharge.AtMS {
		for t.spaceCount < 3 && nowMS >= t.spaceNextCharge.AtMS {
			t.spaceCount++
			if t.spaceCount < 3 {
				t.spaceNextCharge.Set(t.spaceNextCharge.AtMS + self.SkillCooldown(a, 10000, -1))
			} else {
				t.spaceNextCharge.Clear()
			}
		}
		if t.spaceCount >= 3 {
			t.spaceNextCharge.Clear()
		}
		t.syncSpaceCharge(self)
		t.emitCD(a, self, 2)
	}
	if (t.ready != nil && self.SkillSealed(a, 1, nowMS)) || (self.HasBuff(351401, nowMS) && self.SkillSealed(a, 10, nowMS)) {
		t.Interrupt(a, self, "sealed", nowMS)
	}
	for k, mk := range t.marks {
		if mk.end.AtMS <= nowMS {
			delete(t.marks, k)
		}
	}
}

func (t *ZoroBehavior) Cast(a *arena.Arena, self *arena.TankActor, req arena.CastRequest, nowMS int64) bool {
	slot := req.Slot
	skillID, ok := zoroSlots[slot]
	if !ok || self.Blocked(a, "attack", nowMS) || self.SkillSealed(a, slot, nowMS) || nowMS < self.CooldownEnd(slot) {
		return false
	}
	start := ptFromInt(req.Start)
	dest := ptFromInt(req.Dest)
	if (slot != 10 && (start == dest || !a.Map.Inside(dest))) || (slot == 2 && t.spaceCount == 0) {
		return false
	}
	power := self.CombatStat(a, "iAttack", nowMS)
	baseCD := map[int]int64{0: self.FireIntervalMS(a, nowMS), 1: 10000, 2: 1500, 10: 10000}[slot]
	self.SetCooldown(slot, skillID, nowMS+self.SkillCooldown(a, baseCD, slot))
	if slot == 2 {
		t.spaceCount--
		if !t.spaceNextCharge.Active {
			t.spaceNextCharge.Set(nowMS + self.SkillCooldown(a, 10000, -1))
		}
		t.syncSpaceCharge(self)
	}
	if a.ActiveCaster != self {
		t.emitCD(a, self, slot)
	}
	if slot == 0 {
		scatter := self.HasBuff(351204, nowMS) && t.scatterCount > 0
		if scatter {
			t.scatterCount--
			if t.scatterCount == 0 {
				removeBuffIDs(a, self, nowMS, 351204)
			}
		}
		angles := []float64{0}
		var sharedHits map[arena.ActorGenKey]struct{}
		if scatter {
			angles = []float64{-15, 0, 15}
			sharedHits = make(map[arena.ActorGenKey]struct{})
		}
		for _, off := range angles {
			aim := angleStepDest(start, dest, off, 336)
			self.Shoot(a, aim, arena.ShootOptions{
				SkillTemplate: 351100,
				School:        combatmath.SchoolPhysical,
				Basic:         true,
				Raw:           power,
				Start:         &start,
				SharedHits:    sharedHits,
			}, nowMS)
		}
		return true
	}
	if slot == 10 {
		applyBuffIDs(a, self, self, nowMS, 351401, 351402)
		return true
	}
	if slot == 2 {
		self.Shoot(a, dest, arena.ShootOptions{
			SkillTemplate: 351301,
			School:        combatmath.SchoolPhysical,
			Raw:           decMulStr(a.DecCtx, power, "3.22"),
			Start:         &start,
			ThroughWalls:  true,
		}, nowMS)
		return true
	}
	self.Position = self.PrepareDisplacement(a, nowMS, false, false)
	self.Motion = nil
	cast := &zoroCast{
		start:      start,
		dest:       aimedPoint(start, dest, 456, true),
		power:      power,
		generation: self.Generation,
	}
	t.ready = cast
	ownerID := self.ID
	a.Queue(nowMS+50, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(ownerID)
		if !ok || t.ready != cast || !cur.Alive || cur.Generation != cast.generation {
			return
		}
		t.ready = nil
		cur.Position = cur.BlinkDestination(ar, cast.start, cast.dest, dueMS)
		cur.Motion = nil
		emitMoveScene(ar, cur, cur.Position, 0, 5)
		emitSkillScene(ar, cur, 351201, cast.start, ptFromInt(cur.Position), 0)
		maxLen := math.Min(432.0, geometry.Dist(cast.start, ptFromInt(cur.Position)))
		for _, tgt := range inStripEnemyTargets(ar, cur, cast.start, ptFromInt(cur.Position), maxLen, 96, dueMS) {
			applyBuffIDs(ar, cur, tgt, dueMS, 351202)
			t.applyMark(ar, cur, tgt, cast.generation, dueMS)
			dealSchoolDamage(ar, cur, tgt, decMulStr(ar.DecCtx, cast.power, "2.07"), combatmath.SchoolPhysical, 351201, dueMS)
		}
		t.scatterCount = 3
		applyBuffIDs(ar, cur, cur, dueMS, 351204, 351205, 351206)
		cur.SyncSpeed(ar, dueMS)
	})
	emitSkillReadyScene(a, self, 351201, start, cast.dest, 0)
	self.SyncSpeed(a, nowMS)
	return true
}
