package tanks

import (
	"encoding/binary"
	"math"

	"github.com/cockroachdb/apd/v3"

	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/combatmath"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/gamedata"
	"github.com/bangbang/server-go/internal/pycompat"
)

var minionSlots = map[int]int{0: 335100, 1: 335201, 2: 335301, 10: 335401}

type minionCast struct {
	dest  geometry.Point
	power *apd.Decimal
}

type minionItem struct {
	id         uint32
	pos        geometry.Point
	generation int
	end        arena.Deadline
}

type minionDeviceState struct {
	id    uint32
	visID uint32
	end   arena.Deadline
}

type minionTurretMarkKey struct {
	ownerGen  int
	targetID  int
	targetGen int
}

type minionTurretMark struct {
	stacks int
	end    arena.Deadline
}

// MinionBehavior implements tank 10000060 (Minion).
type MinionBehavior struct {
	arena.BaseBehavior
	eCount      int
	eNextCharge arena.Deadline
	ready       *minionCast
	components  map[uint32]*minionItem
	devices     []*minionDeviceState
	turretMarks map[minionTurretMarkKey]*minionTurretMark
	registered  bool
	borrowed    bool
}

// NewMinionBehavior constructs a Minion tank behavior.
func NewMinionBehavior() arena.TankBehavior {
	return &MinionBehavior{
		eCount:      2,
		components:  make(map[uint32]*minionItem),
		turretMarks: make(map[minionTurretMarkKey]*minionTurretMark),
	}
}

func (t *MinionBehavior) HandlesSlot0Cast() bool {
	return true
}

func (t *MinionBehavior) IsReady() bool {
	return t.ready != nil
}

// SetBorrowedMode isolates borrowed E execution from drop_component and host slot overwrites.
func (t *MinionBehavior) SetBorrowedMode(borrowed bool) {
	t.borrowed = borrowed
}

// ShiftDeadlines shifts unregistered dynamic deadlines (items, devices, turret marks, and borrowed eNextCharge) during Arena.ShiftAll.
func (t *MinionBehavior) ShiftDeadlines(deltaMS int64) {
	if deltaMS == 0 {
		return
	}
	if !t.registered {
		t.eNextCharge.Shift(deltaMS)
	}
	for _, item := range t.components {
		item.end.Shift(deltaMS)
	}
	for _, dev := range t.devices {
		dev.end.Shift(deltaMS)
	}
	for _, mk := range t.turretMarks {
		mk.end.Shift(deltaMS)
	}
}

func (t *MinionBehavior) syncECharge(self *arena.TankActor) {
	if t.borrowed || self == nil || self.Cooldowns == nil {
		return
	}
	cs, ok := self.Cooldowns.Get(1)
	if !ok {
		cs = &arena.CooldownSlot{Slot: 1, SkillID: minionSlots[1]}
		self.Cooldowns.Set(1, cs)
	}
	if cs.Charges == nil {
		cs.Charges = &combatmath.Charges{Maximum: 2}
	}
	cs.Charges.Maximum = 2
	cs.Charges.Available = t.eCount
	if t.eNextCharge.Active {
		cs.NextCharge.Set(t.eNextCharge.AtMS)
	} else {
		cs.NextCharge.Clear()
	}
}

func (t *MinionBehavior) syncCooldownSlots(self *arena.TankActor) {
	if t.borrowed || self == nil || self.Cooldowns == nil {
		return
	}
	for _, slot := range []int{0, 1, 2, 10} {
		skillID := minionSlots[slot]
		cs, ok := self.Cooldowns.Get(slot)
		if !ok {
			self.Cooldowns.Set(slot, &arena.CooldownSlot{Slot: slot, SkillID: skillID})
		} else if cs.SkillID == 0 {
			cs.SkillID = skillID
		}
	}
	t.syncECharge(self)
}

func (t *MinionBehavior) CooldownPacket(_ *arena.Arena, self *arena.TankActor, slot int, _ int64) *arena.Packet {
	if sid, ok := minionSlots[slot]; ok {
		cnt := int8(-1)
		var next uint64
		if slot == 1 {
			cnt = int8(t.eCount)
			next = uint64(max64(0, t.eNextCharge.AtMS))
		}
		pkt := arena.EncodeCooldown(uint32(sid), uint8(slot), cnt, uint64(max64(0, self.CooldownEnd(slot))), next, uint32(self.ID))
		return &pkt
	}
	return nil
}

func (t *MinionBehavior) emitCD(a *arena.Arena, self *arena.TankActor, slot int) {
	if t.borrowed {
		return
	}
	cnt := int8(-1)
	var next int64
	if slot == 1 {
		cnt = int8(t.eCount)
		next = t.eNextCharge.AtMS
	}
	emitCooldownSlot(a, self, minionSlots[slot], slot, cnt, self.CooldownEnd(slot), next, false)
}

func (t *MinionBehavior) resource(a *arena.Arena, self *arena.TankActor, delta int, nowMS int64) {
	if self.InStasis(nowMS) {
		return
	}
	old := self.MP
	next := old + delta
	if next < 0 {
		next = 0
	} else if next > 100 {
		next = 100
	}
	self.MP = next
	if next != old {
		a.QueueSceneUpdate().MP = append(a.QueueSceneUpdate().MP, arena.ValueEvent{Owner: uint32(self.ID), Value: int32(next)})
	}
}

func (t *MinionBehavior) OnSpawn(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	a.RegisterDeadline(&t.eNextCharge)
	t.registered = true
	self.MP = 100
	t.ready = nil
	t.syncCooldownSlots(self)
	a.QueueSceneUpdate().MP = append(a.QueueSceneUpdate().MP, arena.ValueEvent{Owner: uint32(self.ID), Value: 100})
	t.emitCD(a, self, 1)
	t.stepEnergy(a, self.ID, self.Generation, nowMS+1000)
}

func (t *MinionBehavior) stepEnergy(a *arena.Arena, ownerID, gen int, atMS int64) {
	a.Queue(atMS, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(ownerID)
		if !ok || !cur.Alive || cur.Generation != gen {
			return
		}
		t.stepEnergy(ar, ownerID, gen, dueMS+1000)
		t.resource(ar, cur, 5, dueMS)
	})
}

func (t *MinionBehavior) baseBlocked(a *arena.Arena, self *arena.TankActor, action string, nowMS int64) bool {
	saved := t.ready
	t.ready = nil
	blocked := self.Blocked(a, action, nowMS)
	t.ready = saved
	return blocked
}

func (t *MinionBehavior) Blocked(a *arena.Arena, self *arena.TankActor, action string, nowMS int64) bool {
	return t.ready != nil || t.BaseBehavior.Blocked(a, self, action, nowMS)
}

func (t *MinionBehavior) SpeedOverride(a *arena.Arena, self *arena.TankActor, nowMS int64) (float64, bool) {
	if t.ready != nil {
		return 0, true
	}
	return 0, false
}

func (t *MinionBehavior) Interrupt(a *arena.Arena, self *arena.TankActor, _ string, nowMS int64) {
	if t.ready == nil {
		return
	}
	t.ready = nil
	self.SetCooldown(10, 335401, nowMS+self.SkillCooldown(a, 3000, 10))
	a.EmitPacket(arena.EncodeInterrupt(uint32(self.ID), 335401))
	t.emitCD(a, self, 10)
	self.SyncSpeed(a, nowMS)
}

func (t *MinionBehavior) Update(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	for k, mk := range t.turretMarks {
		if !mk.end.Active || mk.end.AtMS <= nowMS {
			delete(t.turretMarks, k)
		}
	}
	if t.ready != nil && (t.baseBlocked(a, self, "attack", nowMS) || self.SkillSealed(a, 10, nowMS)) {
		t.Interrupt(a, self, "sealed", nowMS)
	}
	for t.eNextCharge.Active && t.eNextCharge.AtMS <= nowMS {
		if t.eCount < 2 {
			t.eCount++
		}
		if t.eCount < 2 {
			t.eNextCharge.Set(t.eNextCharge.AtMS + self.SkillCooldown(a, 6000, -1))
		} else {
			t.eNextCharge.Clear()
		}
		t.syncECharge(self)
		t.emitCD(a, self, 1)
	}
}

func (t *MinionBehavior) DamageBonus(a *arena.Arena, self, target *arena.TankActor, opts arena.DamageOptions, nowMS int64) *apd.Decimal {
	if opts.Basic && target != nil && target.HasBuff(335311, nowMS) && target.BuffSource(335311) == self.ID {
		return pycompat.MustDecimal("1.25")
	}
	return nil
}

func (t *MinionBehavior) dropComponent(a *arena.Arena, self *arena.TankActor, pos geometry.Point, gen int, nowMS int64) {
	if t.borrowed {
		return
	}
	id := a.AddObject(335101, self.Camp, self.ID, intPoint(pos))
	item := &minionItem{id: id, pos: pos, generation: gen}
	item.end.Set(nowMS + 5000)
	t.components[id] = item
	t.stepPickup(a, self.ID, item, nowMS+100)
}

func (t *MinionBehavior) stepPickup(a *arena.Arena, ownerID int, item *minionItem, atMS int64) {
	a.Queue(atMS, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(ownerID)
		if t.components[item.id] != item {
			return
		}
		if dueMS >= item.end.AtMS {
			delete(t.components, item.id)
			ar.RemoveObject(item.id, false)
			return
		}
		if ok && cur.Alive && cur.Generation == item.generation && geometry.Dist(cur.PositionAt(dueMS), item.pos) <= 72 {
			delete(t.components, item.id)
			ar.RemoveObject(item.id, false)
			t.resource(ar, cur, 10, dueMS)
			for _, slot := range []int{2, 10} {
				cur.SetCooldown(slot, minionSlots[slot], max64(dueMS, cur.CooldownEnd(slot)-4000))
				t.emitCD(ar, cur, slot)
			}
			if t.eNextCharge.Active {
				t.eNextCharge.Set(max64(dueMS, t.eNextCharge.AtMS-4000))
				t.syncECharge(cur)
			}
			t.Update(ar, cur, dueMS)
			t.emitCD(ar, cur, 1)
			power := cur.CombatStat(ar, "iAttack", dueMS)
			cur.AddBuffShield(ar, 335103, power, cur, 0, false, dueMS)
			if cur.HasBuff(335103, dueMS) {
				ver := cur.BuffVersion(335103)
				decay := decMulStr(ar.DecCtx, power, "0.1")
				for i := 1; i <= 4; i++ {
					ar.Queue(dueMS+int64(i)*1000, func(a2 *arena.Arena, sMS int64) {
						c2, ok2 := a2.Actor(ownerID)
						if ok2 && c2.Alive && c2.Generation == item.generation && c2.BuffVersion(335103) == ver {
							t.decayShield(a2, c2, "335103", decay, sMS)
						}
					})
				}
			}
			return
		}
		t.stepPickup(ar, ownerID, item, min64(dueMS+100, item.end.AtMS))
	})
}

func (t *MinionBehavior) decayShield(a *arena.Arena, self *arena.TankActor, shieldID string, amount *apd.Decimal, nowMS int64) {
	for i := range self.Shields {
		if self.Shields[i].ShieldID != shieldID {
			continue
		}
		rem := decSub(a.DecCtx, self.Shields[i].Remaining, amount)
		if rem.Sign() < 0 {
			rem = pycompat.DecimalFromInt(0)
		}
		if a.Calc != nil {
			if q, err := a.Calc.Quantize(rem); err == nil {
				rem = q
			}
		}
		self.Shields[i].Remaining = rem
		a.QueueSceneUpdate().Shields = append(a.QueueSceneUpdate().Shields, arena.ValueEvent{Owner: uint32(self.ID), Value: self.ActiveShieldCeil(nowMS)})
		return
	}
}

func (t *MinionBehavior) deviceArea(a *arena.Arena, self *arena.TankActor, pos geometry.Point, gen int, nowMS int64) {
	for _, tgt := range areaEnemyTargets(a, self, pos, 264, nowMS) {
		d := geometry.Dist(pos, tgt.PositionAt(nowMS))
		if d <= 240 {
			applyBuffIDs(a, self, tgt, nowMS, 335311, 335312)
		}
		if d >= 240 && d <= 264 {
			applyBuffIDs(a, self, tgt, nowMS, 335313, 335314)
		}
	}
	if self.Alive && self.Generation == gen && geometry.Dist(pos, self.PositionAt(nowMS)) <= 264 {
		applyBuffIDs(a, self, self, nowMS, 335315)
	}
}

func (t *MinionBehavior) removeDevice(dev *minionDeviceState) {
	for i, cur := range t.devices {
		if cur == dev {
			t.devices = append(t.devices[:i], t.devices[i+1:]...)
			return
		}
	}
}

func (t *MinionBehavior) Cast(a *arena.Arena, self *arena.TankActor, req arena.CastRequest, nowMS int64) bool {
	slot := req.Slot
	skillID, ok := minionSlots[slot]
	if !ok || self.Blocked(a, "attack", nowMS) || self.SkillSealed(a, slot, nowMS) || nowMS < self.CooldownEnd(slot) {
		return false
	}
	start := ptFromInt(req.Start)
	dest := ptFromInt(req.Dest)
	if (slot == 0 || slot == 10) && start == dest {
		return false
	}
	if slot == 1 || slot == 2 {
		maxD := 600.0
		if slot == 1 {
			maxD = 480.0
		}
		if !a.Map.Inside(dest) || geometry.Dist(start, dest) > maxD {
			return false
		}
	}
	if slot == 1 {
		if t.eCount < 1 || self.MP < 30 || a.Map.ClampTankPosition(dest) != intPoint(dest) {
			return false
		}
		if _, hasW := a.Map.WallContact(dest, dest, 36, nil, false); hasW {
			return false
		}
		if _, hasWater := geometry.RectContact(dest, dest, a.WaterWallRects(nowMS), 36); hasWater {
			return false
		}
	}
	power := self.CombatStat(a, "iAttack", nowMS)
	baseCD := map[int]int64{0: self.FireIntervalMS(a, nowMS), 1: 1000, 2: 25000, 10: 8000}[slot]
	self.SetCooldown(slot, skillID, nowMS+self.SkillCooldown(a, baseCD, slot))
	ownerID := self.ID
	switch slot {
	case 0:
		self.Shoot(a, dest, arena.ShootOptions{
			SkillTemplate: 335100,
			School:        combatmath.SchoolPhysical,
			Basic:         true,
			Raw:           power,
			Start:         &start,
		}, nowMS)
	case 10:
		self.Position = self.PrepareDisplacement(a, nowMS, false, false)
		self.Motion = nil
		cast := &minionCast{dest: dest, power: power}
		t.ready = cast
		a.Queue(nowMS+600, func(ar *arena.Arena, dueMS int64) {
			cur, ok := ar.Actor(ownerID)
			if !ok || t.ready != cast || !cur.Alive {
				return
			}
			if t.baseBlocked(ar, cur, "attack", dueMS) || cur.SkillSealed(ar, 10, dueMS) {
				t.Interrupt(ar, cur, "blocked", dueMS)
				return
			}
			t.ready = nil
			cStart := cur.PositionAt(dueMS)
			emitSkillScene(ar, cur, 335401, cStart, cast.dest, 0)
			cur.SyncSpeed(ar, dueMS)
			for _, tgt := range ar.ActorsInOrder() {
				if !tgt.Alive || tgt.Camp == cur.Camp || !tgt.IsAreaTargetable(ar, dueMS) {
					continue
				}
				if geometry.InStrip(tgt.PositionAt(dueMS), cStart, cast.dest, 600, 96) {
					dealSchoolDamage(ar, cur, tgt, decMulStr(ar.DecCtx, cast.power, "1.99"), combatmath.SchoolPhysical, 335401, dueMS)
					applyBuffIDs(ar, cur, tgt, dueMS, 335402)
				}
			}
		})
		emitSkillReadyScene(a, self, 335401, start, dest, 0)
		self.SyncSpeed(a, nowMS)
	case 1:
		emitSkillScene(a, self, skillID, start, dest, 0)
		t.eCount--
		if !t.eNextCharge.Active {
			t.eNextCharge.Set(nowMS + self.SkillCooldown(a, 6000, -1))
		}
		t.syncECharge(self)
		t.resource(a, self, -30, nowMS)
		stats := make(gamedata.Row, len(self.Stats)+4)
		for k, v := range self.Stats {
			stats[k] = v
		}
		for _, k := range []string{"iAttack", "iEgAtk", "iArmor", "iEgArmor", "iCentesis", "iEgCtsis"} {
			stats[k] = self.CombatStat(a, k, nowMS).String()
		}
		hp := decMulStr(a.DecCtx, self.MaxHP, "0.6")
		stats["iHp"] = hp.String()
		stats["iSpeed"] = "0"
		stats["iFireInterv"] = "1000"
		stats["nFireRange"] = "480"
		sp := intPoint(dest)
		_, _ = a.SpawnSummon(self, arena.SummonConfig{
			TankID:   10000060,
			Level:    self.TankLevel,
			Strength: self.TankStrength,
			Camp:     self.Camp,
			Name:     "Minion",
			Position: sp,
			IsNPC:    true,
			Behavior: &minionTurretBehavior{
				ownerID:  self.ID,
				ownerGen: self.Generation,
				host:     t,
				spawn:    ptFromInt(sp),
				stats:    stats,
				hp:       hp,
			},
		}, nowMS)
	case 2:
		emitSkillScene(a, self, skillID, start, dest, 0)
		prepID := a.AddObject(335301, self.Camp, self.ID, intPoint(dest))
		visID := a.AddObject(335304, self.Camp, self.ID, intPoint(dest))
		gen := self.Generation
		a.Queue(nowMS+1000, func(ar *arena.Arena, dueMS int64) {
			ar.RemoveObject(prepID, false)
			cur, ok := ar.Actor(ownerID)
			if !ok {
				ar.RemoveObject(visID, false)
				return
			}
			for _, tgt := range areaEnemyTargets(ar, cur, dest, 240, dueMS) {
				dealSchoolDamage(ar, cur, tgt, decMulStr(ar.DecCtx, power, "3.98"), combatmath.SchoolPhysical, 335301, dueMS)
			}
			devID := ar.NewObjectID(arena.ObjectTypeRobo)
			ar.TrackSceneObject(devID)
			buffID := ar.NewObjectID(arena.ObjectTypeBuff)
			dp := intPoint(dest)
			pkt := arena.EncodeSpawnObject(ar.SceneID, devID, 20007, int16(dp.X), int16(dp.Y), 1, uint8(cur.Camp), 1, uint32(cur.ID))
			binary.LittleEndian.PutUint16(pkt.Payload[33:35], 1)
			buf := make([]byte, len(pkt.Payload)+13)
			copy(buf, pkt.Payload)
			binary.LittleEndian.PutUint32(buf[35:39], 335321)
			binary.LittleEndian.PutUint32(buf[39:43], buffID)
			buf[43] = 1
			binary.LittleEndian.PutUint32(buf[44:48], 3000)
			pkt.Payload = buf
			ar.EmitPacket(pkt)

			dev := &minionDeviceState{id: devID, visID: visID}
			dev.end.Set(dueMS + 3000)
			t.devices = append(t.devices, dev)
			t.deviceArea(ar, cur, dest, gen, dueMS)
			t.stepDevice(ar, ownerID, dev, dest, gen, dueMS+100)
		})
	}
	if a.ActiveCaster != self {
		t.emitCD(a, self, slot)
	}
	return true
}

func (t *MinionBehavior) stepDevice(a *arena.Arena, ownerID int, dev *minionDeviceState, pos geometry.Point, gen int, atMS int64) {
	a.Queue(atMS, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(ownerID)
		if dueMS >= dev.end.AtMS {
			t.removeDevice(dev)
			ar.QueueSceneUpdate().Removed = append(ar.QueueSceneUpdate().Removed, dev.id)
			ar.UntrackSceneObject(dev.id)
			ar.RemoveObject(dev.visID, false)
			if ok {
				t.dropComponent(ar, cur, pos, gen, dueMS)
			}
			return
		}
		if ok {
			t.deviceArea(ar, cur, pos, gen, dueMS)
		}
		t.stepDevice(ar, ownerID, dev, pos, gen, dueMS+100)
	})
}

type minionTurretBehavior struct {
	arena.BaseBehavior
	selfID           int
	ownerID          int
	ownerGen         int
	host             *MinionBehavior
	spawn            geometry.Point
	stats            gamedata.Row
	hp               *apd.Decimal
	passiveReadyAt   arena.Deadline
	componentDropped bool
}

func (m *minionTurretBehavior) PositionOverride(int64) (geometry.Point, bool) {
	return m.spawn, true
}

func (m *minionTurretBehavior) RejectBuff(_ *arena.Arena, _ *arena.TankActor, spec arena.BuffSpec, _ int64) bool {
	return spec.TemplateID == 50353
}

func (m *minionTurretBehavior) OnSpawn(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	m.selfID = self.ID
	m.spawn = ptFromInt(self.Position)
	self.NPCTemplateID = 20006
	if m.stats != nil {
		self.Stats = m.stats
	}
	if m.hp != nil {
		var maxCopy, hpCopy apd.Decimal
		maxCopy.Set(m.hp)
		hpCopy.Set(m.hp)
		self.MaxHP = &maxCopy
		self.HP = &hpCopy
	}
	self.LastSpeed = 0
	self.LastInterval = 1000
	self.Cooldowns.Delete(0)
	self.Cooldowns.Delete(1)
	self.Cooldowns.Delete(2)
	self.Cooldowns.Delete(10)
	m.passiveReadyAt.Set(nowMS + 1000)
	a.RegisterDeadline(&m.passiveReadyAt)
	m.componentDropped = false

	hpCeil, _ := a.DecCtx.CeilInt64(self.HP)
	maxHPCeil, _ := a.DecCtx.CeilInt64(self.MaxHP)
	a.EmitPacket(arena.EncodeSpawnObject(a.SceneID, uint32(self.ID), 20006, int16(self.Position.X), int16(self.Position.Y), int32(hpCeil), uint8(self.Camp), int32(maxHPCeil), uint32(self.OwnerID)))

	applyBuffIDs(a, self, self, nowMS, 335221)
	m.stepTick(a, self.ID, 1, nowMS+1000)
}

func (m *minionTurretBehavior) OnDeath(a *arena.Arena, self, killer *arena.TankActor, nowMS int64) {
	a.QueueSceneUpdate().Removed = append(a.QueueSceneUpdate().Removed, uint32(self.ID))
	if !m.componentDropped {
		m.componentDropped = true
		if owner, ok := a.Actor(m.ownerID); ok {
			m.host.dropComponent(a, owner, self.PositionAt(nowMS), m.ownerGen, nowMS)
		}
	}
}

func (m *minionTurretBehavior) DamageBonus(a *arena.Arena, self, target *arena.TankActor, opts arena.DamageOptions, nowMS int64) *apd.Decimal {
	if !opts.Basic || target == nil {
		return nil
	}
	owner, okO := a.Actor(m.ownerID)
	if !okO {
		return nil
	}
	key := minionTurretMarkKey{ownerGen: m.ownerGen, targetID: target.ID, targetGen: target.Generation}
	mk := m.host.turretMarks[key]
	stacks := 0
	if mk != nil && mk.end.Active && mk.end.AtMS > nowMS {
		stacks = mk.stacks
	}
	factor := pycompat.DecimalFromInt(1)
	if stacks > 0 {
		factor = decAdd(a.DecCtx, factor, decMulStr(a.DecCtx, pycompat.DecimalFromInt(int64(stacks)), "0.025"))
	}
	if target.HasBuff(335312, nowMS) && target.BuffSource(335312) == owner.ID {
		factor = decMulStr(a.DecCtx, factor, "1.25")
	}
	return factor
}

// TauntAttack fires a homing turret shot at target (used by minion_turret_tick and Wolf taunt).
func (m *minionTurretBehavior) TauntAttack(a *arena.Arena, target *arena.TankActor, nowMS int64) {
	self, ok := a.Actor(m.selfID)
	if !ok || target == nil || !self.Alive || !target.Alive || target.IsUntargetable(a, nowMS) ||
		self.Blocked(a, "attack", nowMS) || self.SkillSealed(a, 0, nowMS) ||
		(m.passiveReadyAt.Active && nowMS < m.passiveReadyAt.AtMS) {
		return
	}
	start := self.PositionAt(nowMS)
	dest := target.PositionAt(nowMS)
	if geometry.Dist(start, dest) > 480 {
		return
	}
	if _, hasW := a.Map.WallContact(start, dest, 0, nil, false); hasW {
		return
	}
	if _, hasWater := geometry.RectContact(start, dest, a.WaterWallRects(nowMS), 0); hasWater {
		return
	}
	m.passiveReadyAt.Set(nowMS + 1000)
	raw := decMulStr(a.DecCtx, self.CombatStat(a, "iAttack", nowMS), "0.5")
	self.Shoot(a, dest, arena.ShootOptions{
		SkillTemplate: 335211,
		School:        combatmath.SchoolPhysical,
		Basic:         true,
		Raw:           raw,
		Start:         &start,
		Target:        target,
	}, nowMS)
}

func minionTurretCanSee(ar *arena.Arena, turret, tgt *arena.TankActor, start, tPos geometry.Point, nowMS int64) bool {
	if tgt.IsMapObject && !tgt.IsMapTurret && tgt.Stats["energy_barrier"] != "1" {
		return false
	}
	targetTypes := tgt.BuffTypes(ar, nowMS)
	_, invisible := targetTypes[26]
	_, revealed := targetTypes[32]
	if invisible && !revealed {
		return false
	}
	if ar.MapID != 1 && ar.MapID != 40 {
		return true
	}
	if arena.VisibleFrom(ar, turret, tgt, nowMS) {
		return true
	}
	maxScoutR := 960.0
	if ar.MapID == 40 {
		maxScoutR = 600.0
	}
	var exclude []geometry.Rect
	if mr, ok := tgt.Behavior.(arena.MapActorRect); ok {
		if rect, hasRect := mr.CollisionRect(); hasRect {
			exclude = []geometry.Rect{rect}
		}
	}
	for _, scout := range ar.ActorsInOrder() {
		if !scout.Alive || scout.Camp != turret.Camp || scout.IsNPC || scout.IsSummon {
			continue
		}
		scoutPos := scout.PositionAt(nowMS)
		if geometry.Dist(scoutPos, tPos) > maxScoutR {
			continue
		}
		if !arena.VisibleFrom(ar, scout, tgt, nowMS) {
			continue
		}
		if _, blocked := ar.Map.WallContact(scoutPos, tPos, 0, exclude, false); !blocked {
			return true
		}
	}
	return false
}

func (m *minionTurretBehavior) stepTick(a *arena.Arena, selfID, tick int, atMS int64) {
	a.Queue(atMS, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(selfID)
		if !ok || !cur.Alive {
			return
		}
		nextHP := pycompat.DecimalFromInt(0)
		if tick < 20 {
			nextHP = decSub(ar.DecCtx, cur.HP, decMulStr(ar.DecCtx, cur.MaxHP, "0.05"))
			if nextHP.Sign() < 0 {
				nextHP = pycompat.DecimalFromInt(0)
			}
		}
		cur.CommitHP(ar, nextHP, cur, false, dueMS)
		if !cur.Alive {
			return
		}
		start := cur.PositionAt(dueMS)
		if !cur.Blocked(ar, "attack", dueMS) && !cur.SkillSealed(ar, 0, dueMS) && (!m.passiveReadyAt.Active || dueMS >= m.passiveReadyAt.AtMS) {
			var best *arena.TankActor
			bestD := math.Inf(1)
			water := ar.WaterWallRects(dueMS)
			for _, tgt := range ar.ActorsInOrder() {
				if !tgt.Alive || tgt.Camp == cur.Camp || tgt.IsUntargetable(ar, dueMS) {
					continue
				}
				tPos := tgt.PositionAt(dueMS)
				d := geometry.Dist(start, tPos)
				if d > 480 {
					continue
				}
				if !minionTurretCanSee(ar, cur, tgt, start, tPos, dueMS) {
					continue
				}
				if _, hasW := ar.Map.WallContact(start, tPos, 0, nil, false); hasW {
					continue
				}
				if _, hasWater := geometry.RectContact(start, tPos, water, 0); hasWater {
					continue
				}
				if best == nil || d < bestD || (d == bestD && tgt.ID < best.ID) {
					bestD = d
					best = tgt
				}
			}
			if best != nil {
				m.TauntAttack(ar, best, dueMS)
			}
		}
		m.stepTick(ar, selfID, tick+1, dueMS+1000)
	})
}

func (m *minionTurretBehavior) OnBulletHit(a *arena.Arena, self, target *arena.TankActor, proj *arena.FlightProjectile, _ arena.HitOutcome, nowMS int64) {
	if proj.Basic && target != nil && target.Alive {
		if _, ok := a.Actor(m.ownerID); ok {
			key := minionTurretMarkKey{ownerGen: m.ownerGen, targetID: target.ID, targetGen: target.Generation}
			mk := m.host.turretMarks[key]
			stacks := 0
			if mk != nil && mk.end.Active && mk.end.AtMS > nowMS {
				stacks = mk.stacks
			}
			stacks++
			if stacks > 40 {
				stacks = 40
			}
			if mk == nil {
				mk = &minionTurretMark{}
				m.host.turretMarks[key] = mk
			}
			mk.stacks = stacks
			mk.end.Set(nowMS + 1500)
			target.ApplyBuff(a, arena.BuffSpec{TemplateID: 335212, SourceID: self.ID, Stacks: stacks, HasStacks: true}, nowMS)
		}
	}
}
