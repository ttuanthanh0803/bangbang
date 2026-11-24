package tanks

import (
	"math"

	"github.com/cockroachdb/apd/v3"

	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/combatmath"
	"github.com/bangbang/server-go/internal/domain/geometry"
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

type minionTurretMark struct {
	stacks int
	endMS  int64
}

// MinionBehavior implements tank 10000060 (Minion).
type MinionBehavior struct {
	arena.BaseBehavior
	eCount      int
	eNextCharge arena.Deadline
	ready       *minionCast
	components  map[uint32]*minionItem
	turretMarks map[arena.ActorGenKey]*minionTurretMark
}

// NewMinionBehavior constructs a Minion tank behavior.
func NewMinionBehavior() arena.TankBehavior {
	return &MinionBehavior{
		eCount:      2,
		components:  make(map[uint32]*minionItem),
		turretMarks: make(map[arena.ActorGenKey]*minionTurretMark),
	}
}

func (t *MinionBehavior) HandlesSlot0Cast() bool {
	return true
}

func (t *MinionBehavior) IsReady() bool {
	return t.ready != nil
}

func (t *MinionBehavior) syncECharge(self *arena.TankActor) {
	if self == nil || self.Cooldowns == nil {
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
	if self == nil || self.Cooldowns == nil {
		return
	}
	for slot, skillID := range minionSlots {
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
	t.emitCD(a, self, 10)
	a.EmitPacket(arena.EncodeInterrupt(uint32(self.ID), 335401))
	self.SyncSpeed(a, nowMS)
}

func (t *MinionBehavior) Update(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	for k, mk := range t.turretMarks {
		if mk.endMS <= nowMS {
			delete(t.turretMarks, k)
		}
	}
	if t.ready != nil && (t.baseBlocked(a, self, "attack", nowMS) || self.SkillSealed(a, 10, nowMS)) {
		t.Interrupt(a, self, "sealed", nowMS)
	}
	if t.eNextCharge.Active && nowMS >= t.eNextCharge.AtMS {
		for t.eCount < 2 && nowMS >= t.eNextCharge.AtMS {
			t.eCount++
			if t.eCount < 2 {
				t.eNextCharge.Set(t.eNextCharge.AtMS + self.SkillCooldown(a, 6000, -1))
			} else {
				t.eNextCharge.Clear()
			}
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
	id := a.AddObject(335101, self.Camp, self.ID, intPoint(pos))
	item := &minionItem{id: id, pos: pos, generation: gen}
	item.end.Set(nowMS + 5000)
	a.RegisterDeadline(&item.end)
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
		total := pycompat.DecimalFromInt(0)
		for _, s := range self.Shields {
			total = decAdd(a.DecCtx, total, s.Remaining)
		}
		ceilVal, _ := a.DecCtx.CeilInt64(total)
		a.QueueSceneUpdate().Shields = append(a.QueueSceneUpdate().Shields, arena.ValueEvent{Owner: uint32(self.ID), Value: int32(ceilVal)})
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
	if a.ActiveCaster != self {
		t.emitCD(a, self, slot)
	}
	ownerID := self.ID
	if slot == 0 {
		self.Shoot(a, dest, arena.ShootOptions{
			SkillTemplate: 335100,
			School:        combatmath.SchoolPhysical,
			Basic:         true,
			Raw:           power,
			Start:         &start,
		}, nowMS)
		return true
	}
	if slot == 10 {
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
		return true
	}
	emitSkillScene(a, self, skillID, start, dest, 0)
	if slot == 1 {
		t.eCount--
		if !t.eNextCharge.Active {
			t.eNextCharge.Set(nowMS + self.SkillCooldown(a, 6000, -1))
		}
		t.syncECharge(self)
		t.resource(a, self, -30, nowMS)
		t.emitCD(a, self, 1)
		stats := make(map[string]string, len(self.Stats)+4)
		for k, v := range self.Stats {
			stats[k] = v
		}
		for _, k := range []string{"iAttack", "iEgAtk", "iArmor", "iEgArmor", "iCentesis", "iEgCtsis"} {
			stats[k] = self.CombatStat(a, k, nowMS).String()
		}
		stats["iHp"] = decMulStr(a.DecCtx, self.MaxHP, "0.6").String()
		stats["iSpeed"] = "0"
		stats["iFireInterv"] = "1000"
		stats["nFireRange"] = "480"
		turret, err := a.SpawnSummon(self, arena.SummonConfig{
			TankID:   10000060,
			Level:    rowInt(self.Stats, "nLevel", 1),
			Camp:     self.Camp,
			Position: intPoint(dest),
			IsNPC:    true,
			Behavior: &minionTurretBehavior{ownerID: self.ID, ownerGen: self.Generation, host: t, stats: stats},
		}, nowMS)
		if err == nil && turret != nil {
			turret.Stats = stats
			turret.LastSpeed = 0
			turret.MaxHP = decMulStr(a.DecCtx, self.MaxHP, "0.6")
			turret.HP = turret.MaxHP
		}
		return true
	}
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
		devID := ar.AddObjectWithType(5, 20007, cur.Camp, cur.ID, intPoint(dest))
		t.deviceArea(ar, cur, dest, gen, dueMS)
		t.stepDevice(ar, ownerID, devID, visID, dest, gen, dueMS+3000, dueMS+100)
	})
	return true
}

func (t *MinionBehavior) stepDevice(a *arena.Arena, ownerID int, devID, visID uint32, pos geometry.Point, gen int, endMS, atMS int64) {
	a.Queue(atMS, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(ownerID)
		if dueMS >= endMS {
			ar.RemoveObject(devID, true)
			ar.RemoveObject(visID, false)
			if ok {
				t.dropComponent(ar, cur, pos, gen, dueMS)
			}
			return
		}
		if ok {
			t.deviceArea(ar, cur, pos, gen, dueMS)
		}
		t.stepDevice(ar, ownerID, devID, visID, pos, gen, endMS, dueMS+100)
	})
}

type minionTurretBehavior struct {
	arena.BaseBehavior
	ownerID          int
	ownerGen         int
	host             *MinionBehavior
	stats            map[string]string
	passiveReadyAt   arena.Deadline
	componentDropped bool
}

func (m *minionTurretBehavior) OnSpawn(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	a.RegisterDeadline(&m.passiveReadyAt)
	self.Cooldowns.Delete(0)
	self.Cooldowns.Delete(1)
	self.Cooldowns.Delete(2)
	self.Cooldowns.Delete(10)
	m.passiveReadyAt.Set(nowMS + 1000)
	m.componentDropped = false
	applyBuffIDs(a, self, self, nowMS, 335221)
	m.stepTick(a, self.ID, 1, nowMS+1000)
}

func (m *minionTurretBehavior) OnDeath(a *arena.Arena, self, killer *arena.TankActor, nowMS int64) {
	a.QueueSceneUpdate().Removed = append(a.QueueSceneUpdate().Removed, uint32(self.ID))
	if !m.componentDropped {
		m.componentDropped = true
		if owner, ok := a.Actor(m.ownerID); ok && owner.Generation == m.ownerGen {
			m.host.dropComponent(a, owner, self.PositionAt(nowMS), m.ownerGen, nowMS)
		}
	}
}

func (m *minionTurretBehavior) DamageBonus(a *arena.Arena, self, target *arena.TankActor, opts arena.DamageOptions, nowMS int64) *apd.Decimal {
	if !opts.Basic || target == nil {
		return nil
	}
	owner, okO := a.Actor(m.ownerID)
	if !okO || owner.Generation != m.ownerGen {
		return nil
	}
	key := arena.ActorGenKey{ID: target.ID, Generation: target.Generation}
	mk := m.host.turretMarks[key]
	stacks := 0
	if mk != nil && mk.endMS > nowMS {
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
		if !cur.Blocked(ar, "attack", dueMS) && !cur.SkillSealed(ar, 0, dueMS) && dueMS >= m.passiveReadyAt.AtMS {
			var best *arena.TankActor
			bestD := math.Inf(1)
			for _, tgt := range ar.ActorsInOrder() {
				if !tgt.Alive || tgt.Camp == cur.Camp || tgt.IsUntargetable(ar, dueMS) {
					continue
				}
				tPos := tgt.PositionAt(dueMS)
				d := geometry.Dist(start, tPos)
				if d > 480 {
					continue
				}
				targetTypes := tgt.BuffTypes(ar, dueMS)
				_, invisible := targetTypes[26]
				_, revealed := targetTypes[32]
				if invisible && !revealed {
					continue
				}
				if _, hasW := ar.Map.WallContact(start, tPos, 0, nil, false); hasW {
					continue
				}
				if _, hasWater := geometry.RectContact(start, tPos, ar.WaterWallRects(dueMS), 0); hasWater {
					continue
				}
				if best == nil || d < bestD || (d == bestD && tgt.ID < best.ID) {
					bestD = d
					best = tgt
				}
			}
			if best != nil {
				m.passiveReadyAt.Set(dueMS + 1000)
				raw := decMulStr(ar.DecCtx, cur.CombatStat(ar, "iAttack", dueMS), "0.5")
				cur.Shoot(ar, best.PositionAt(dueMS), arena.ShootOptions{
					SkillTemplate: 335211,
					School:        combatmath.SchoolPhysical,
					Basic:         true,
					Raw:           raw,
					Start:         &start,
					Target:        best,
				}, dueMS)
			}
		}
		m.stepTick(ar, selfID, tick+1, dueMS+1000)
	})
}

func (m *minionTurretBehavior) OnBulletHit(a *arena.Arena, self, target *arena.TankActor, proj *arena.FlightProjectile, _ arena.HitOutcome, nowMS int64) {
	if proj.Basic && target != nil && target.Alive {
		if owner, ok := a.Actor(m.ownerID); ok && owner.Generation == m.ownerGen {
			key := arena.ActorGenKey{ID: target.ID, Generation: target.Generation}
			mk := m.host.turretMarks[key]
			stacks := 0
			if mk != nil && mk.endMS > nowMS {
				stacks = mk.stacks
			}
			stacks++
			if stacks > 40 {
				stacks = 40
			}
			m.host.turretMarks[key] = &minionTurretMark{stacks: stacks, endMS: nowMS + 1500}
			target.ApplyBuff(a, arena.BuffSpec{TemplateID: 335212, SourceID: self.ID, Stacks: stacks, HasStacks: true}, nowMS)
		}
	}
}
