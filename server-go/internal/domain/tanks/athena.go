package tanks

import (
	"math"

	"github.com/cockroachdb/apd/v3"

	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/combatmath"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/pycompat"
)

var athenaSlots = map[int]int{0: 359100, 1: 359201, 2: 359301, 10: 359401}

type athenaCast struct {
	slot             int
	targetID         int
	targetGeneration int
	power            *apd.Decimal
	maxHP            *apd.Decimal
	generation       int
	dest             geometry.Point
	version          int
}

// AthenaBehavior implements tank 10000085 (Athena).
type AthenaBehavior struct {
	arena.BaseBehavior
	borrowed bool
	rCount   int
	ready    *athenaCast
}

// NewAthenaBehavior constructs an Athena tank behavior.
func NewAthenaBehavior() arena.TankBehavior {
	return &AthenaBehavior{rCount: 3}
}

// HandlesSlot0Cast prevents TankActor.executeCast from falling back to generic physical shots on rejected slot-0 casts.
func (t *AthenaBehavior) HandlesSlot0Cast() bool { return true }

// IsReady reports whether Athena is in the 50ms E windup (359201), blocking portal entry and bot casting.
func (t *AthenaBehavior) IsReady() bool { return t.ready != nil }

// SetBorrowedMode marks whether this behavior is running as a borrowed Kakashi E executor.
func (t *AthenaBehavior) SetBorrowedMode(borrowed bool) {
	t.borrowed = borrowed
}

func (t *AthenaBehavior) syncRSlot(self *arena.TankActor) *arena.CooldownSlot {
	if self == nil || self.Cooldowns == nil || t.borrowed {
		return nil
	}
	cs, ok := self.Cooldowns.Get(10)
	if !ok {
		cs = &arena.CooldownSlot{Slot: 10, SkillID: athenaSlots[10]}
		self.Cooldowns.Set(10, cs)
	}
	if cs.SkillID == 0 {
		cs.SkillID = athenaSlots[10]
	}
	if cs.Charges == nil {
		cs.Charges = &combatmath.Charges{Maximum: 3}
	}
	cs.Charges.Maximum = 3
	cs.Charges.Available = t.rCount
	return cs
}

func (t *AthenaBehavior) rNextChargeAt(self *arena.TankActor) (int64, bool) {
	if self == nil || self.Cooldowns == nil {
		return 0, false
	}
	cs, ok := self.Cooldowns.Get(10)
	if !ok || !cs.NextCharge.Active {
		return 0, false
	}
	return cs.NextCharge.AtMS, true
}

func (t *AthenaBehavior) syncCooldownSlots(self *arena.TankActor) {
	if self == nil || self.Cooldowns == nil || t.borrowed {
		return
	}
	for _, slot := range []int{0, 1, 2, 10} {
		skillID := athenaSlots[slot]
		cs, ok := self.Cooldowns.Get(slot)
		if !ok {
			cs = &arena.CooldownSlot{Slot: slot, SkillID: skillID}
			self.Cooldowns.Set(slot, cs)
		} else if cs.SkillID == 0 {
			cs.SkillID = skillID
		}
	}
	t.syncRSlot(self)
}

// CooldownPacket returns the MsgSBattleCooldown (1572) packet for slot, including R charge state on slot 10.
func (t *AthenaBehavior) CooldownPacket(_ *arena.Arena, self *arena.TankActor, slot int, _ int64) *arena.Packet {
	if t.borrowed {
		return nil
	}
	skillID, ok := athenaSlots[slot]
	if !ok {
		return nil
	}
	cnt := int8(-1)
	var next uint64
	if slot == 10 {
		cnt = int8(t.rCount)
		if at, active := t.rNextChargeAt(self); active {
			next = uint64(at)
		}
	}
	pkt := arena.EncodeCooldown(uint32(skillID), uint8(slot), cnt, uint64(max64(0, self.CooldownEnd(slot))), next, uint32(self.ID))
	return &pkt
}

func (t *AthenaBehavior) emitCD(a *arena.Arena, self *arena.TankActor, slot int) {
	if t.borrowed {
		return
	}
	cnt := -1
	var next int64
	if slot == 10 {
		cnt = t.rCount
		if at, active := t.rNextChargeAt(self); active {
			next = at
		}
	}
	emitCooldownSlot(a, self, athenaSlots[slot], slot, int8(cnt), self.CooldownEnd(slot), next, false)
}

func (t *AthenaBehavior) AddResource(a *arena.Arena, self *arena.TankActor, delta int, nowMS int64) {
	t.resource(a, self, delta, nowMS)
}

func (t *AthenaBehavior) resource(a *arena.Arena, self *arena.TankActor, delta int, nowMS int64) {
	if self.InStasis(nowMS) {
		return
	}
	maxMP := rowInt(self.Stats, "iMp", 150)
	next := self.MP + delta
	if next < 0 {
		next = 0
	} else if next > maxMP {
		next = maxMP
	}
	if next != self.MP {
		self.MP = next
		a.QueueSceneUpdate().MP = append(a.QueueSceneUpdate().MP, arena.ValueEvent{Owner: uint32(self.ID), Value: int32(self.MP)})
	}
}

func (t *AthenaBehavior) OnSpawn(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	if t.borrowed {
		return
	}
	t.ready = nil
	maxMP := rowInt(self.Stats, "iMp", 150)
	self.MaxMP = maxMP
	self.MP = maxMP
	t.syncCooldownSlots(self)
	applyBuffIDs(a, self, self, nowMS, 359101)
	a.QueueSceneUpdate().MP = append(a.QueueSceneUpdate().MP, arena.ValueEvent{Owner: uint32(self.ID), Value: int32(self.MP)})
	t.stepMP(a, self.ID, self.Generation, nowMS+3000)
}

func (t *AthenaBehavior) stepMP(a *arena.Arena, ownerID, gen int, atMS int64) {
	a.Queue(atMS, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(ownerID)
		if !ok || !cur.Alive || cur.Generation != gen {
			return
		}
		t.stepMP(ar, ownerID, gen, dueMS+3000)
		t.resource(ar, cur, 10, dueMS)
	})
}

func (t *AthenaBehavior) Update(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	if t.ready != nil && self.SkillSealed(a, 1, nowMS) {
		t.Interrupt(a, self, "sealed", nowMS)
	}
	if !t.borrowed {
		cs := t.syncRSlot(self)
		for cs != nil && cs.NextCharge.Active && nowMS >= cs.NextCharge.AtMS {
			t.rCount = min(3, t.rCount+1)
			if t.rCount < 3 {
				cs.NextCharge.Set(cs.NextCharge.AtMS + self.SkillCooldown(a, 6000, -1))
			} else {
				cs.NextCharge.Clear()
			}
			t.syncRSlot(self)
			t.emitCD(a, self, 10)
		}
	}
}

func (t *AthenaBehavior) Speed(_ *arena.Arena, _ *arena.TankActor, base float64, _ int64) float64 {
	if t.ready != nil {
		return 0
	}
	return base
}

func (t *AthenaBehavior) Blocked(a *arena.Arena, self *arena.TankActor, action string, nowMS int64) bool {
	return t.ready != nil || (action == "attack" && self.HasBuff(320311, nowMS)) || t.BaseBehavior.Blocked(a, self, action, nowMS)
}

func (t *AthenaBehavior) Interrupt(a *arena.Arena, self *arena.TankActor, _ string, nowMS int64) {
	if t.ready == nil {
		return
	}
	t.ready = nil
	a.EmitPacket(arena.EncodeInterrupt(uint32(self.ID), 359201))
	self.SyncSpeed(a, nowMS)
}

func isAthenaNonTank(a *arena.TankActor) bool {
	return uint32(a.ID)>>26 != 0 || a.IsNPC || a.IsSummon || a.IsMapObject
}

func (t *AthenaBehavior) passive(a *arena.Arena, self *arena.TankActor, power *apd.Decimal, nowMS int64) {
	if t.borrowed {
		return
	}
	pos := self.PositionAt(nowMS)
	var best *arena.TankActor
	var bestRatio *apd.Decimal
	for _, tgt := range a.ActorsInOrder() {
		if !tgt.Alive || tgt.Camp != self.Camp || isAthenaNonTank(tgt) || tgt.MaxHP == nil || tgt.MaxHP.Sign() <= 0 || geometry.Dist(pos, tgt.PositionAt(nowMS)) > 300 {
			continue
		}
		r := new(apd.Decimal)
		_ = a.DecCtx.Quo(r, tgt.HP, tgt.MaxHP)
		if best == nil || r.Cmp(bestRatio) < 0 || (r.Cmp(bestRatio) == 0 && tgt.ID < best.ID) {
			best = tgt
			bestRatio = r
		}
	}
	if best != nil {
		emitSkillScene(a, self, 359111, pos, best.PositionAt(nowMS), best.ID)
		applyBuffIDs(a, self, best, nowMS, 359112)
		_, _ = best.RestoreHP(a, decMulStr(a.DecCtx, power, "1.5"), self, nowMS)
	}
	applyBuffIDs(a, self, self, nowMS, 359113)
	if !self.HasBuff(359113, nowMS) {
		return
	}
	ver := self.BuffVersion(359113)
	gen := self.Generation
	ownerID := self.ID
	amount := decMulStr(a.DecCtx, power, "0.3")
	for i := 1; i <= 5; i++ {
		a.Queue(nowMS+int64(400*i), func(ar *arena.Arena, dueMS int64) {
			cur, ok := ar.Actor(ownerID)
			if ok && cur.Alive && cur.Generation == gen && cur.BuffVersion(359113) == ver {
				_, _ = cur.RestoreHP(ar, amount, cur, dueMS)
			}
		})
	}
}

func (t *AthenaBehavior) Cast(a *arena.Arena, self *arena.TankActor, req arena.CastRequest, nowMS int64) bool {
	slot := req.Slot
	skillID, ok := athenaSlots[slot]
	if !ok || self.Blocked(a, "attack", nowMS) || self.SkillSealed(a, slot, nowMS) || nowMS < self.CooldownEnd(slot) {
		return false
	}
	start := ptFromInt(req.Start)
	dest := ptFromInt(req.Dest)
	if slot == 0 {
		if start == dest || !a.Map.Inside(dest) {
			return false
		}
		self.SetCooldown(0, 359100, nowMS+self.FireIntervalMS(a, nowMS))
		self.Shoot(a, dest, arena.ShootOptions{
			SkillTemplate: 359100,
			School:        combatmath.SchoolEnergy,
			Basic:         true,
			Raw:           self.CombatStat(a, "iEgAtk", nowMS),
			Start:         &start,
		}, nowMS)
		if !t.borrowed && a.ActiveCaster != self {
			t.emitCD(a, self, 0)
		}
		return true
	}
	var target *arena.TankActor
	if slot == 1 || slot == 2 {
		cand, okC := a.Actor(req.TargetID)
		if !okC || !cand.Alive || cand.Camp != self.Camp || geometry.Dist(start, cand.PositionAt(nowMS)) > 480 {
			return false
		}
		target = cand
	} else {
		if t.rCount <= 0 || self.MP < 50 {
			return false
		}
		bestD := math.Inf(1)
		bestNonTank := true
		for _, cand := range a.ActorsInOrder() {
			if !cand.Alive || cand.Camp == self.Camp || cand.IsUntargetable(a, nowMS) {
				continue
			}
			d := geometry.Dist(start, cand.PositionAt(nowMS))
			if d > 600 || !a.TeamVisible(self, cand, nowMS) {
				continue
			}
			candNonTank := isAthenaNonTank(cand)
			if target == nil || (!candNonTank && bestNonTank) || (candNonTank == bestNonTank && (d < bestD || (d == bestD && cand.ID < target.ID))) {
				target = cand
				bestD = d
				bestNonTank = candNonTank
			}
		}
		if target == nil {
			return false
		}
	}
	power := pycompat.CloneDecimal(self.CombatStat(a, "iEgAtk", nowMS))
	baseCD := map[int]int64{1: 8000, 2: 25000, 10: 2000}[slot]
	if slot == 10 {
		t.syncRSlot(self)
	}
	self.SetCooldown(slot, skillID, nowMS+self.SkillCooldown(a, baseCD, slot))
	cast := &athenaCast{
		slot:             slot,
		targetID:         target.ID,
		targetGeneration: target.Generation,
		power:            power,
		maxHP:            pycompat.CloneDecimal(self.MaxHP),
		generation:       self.Generation,
		dest:             target.PositionAt(nowMS),
	}
	ownerID := self.ID
	if slot == 1 {
		self.Position = intPoint(start)
		self.Motion = nil
		t.ready = cast
		a.Queue(nowMS+50, func(ar *arena.Arena, dueMS int64) {
			cur, ok := ar.Actor(ownerID)
			if !ok || t.ready != cast {
				return
			}
			t.ready = nil
			baseBlocked := cur.Blocked(ar, "attack", dueMS) || cur.HasBuff(320311, dueMS)
			if !cur.Alive || cur.SkillSealed(ar, 1, dueMS) || baseBlocked {
				t.ready = cast
				t.Interrupt(ar, cur, "blocked", dueMS)
				return
			}
			cur.SyncSpeed(ar, dueMS)
			tgt, okT := ar.Actor(cast.targetID)
			if !okT || !tgt.Alive || tgt.Generation != cast.targetGeneration {
				return
			}
			emitSkillScene(ar, cur, 359201, cur.PositionAt(dueMS), tgt.PositionAt(dueMS), tgt.ID)
			tgt.Cleanse(ar, dueMS)
			prevVer := tgt.BuffVersion(359201)
			tgt.AddBuffShield(ar, 359201, decMulStr(ar.DecCtx, cast.maxHP, "0.3"), cur, -1, false, dueMS)
			if tgt.HasBuff(359201, dueMS) && tgt.BuffVersion(359201) > prevVer {
				tgt.AthenaShield = &arena.AthenaShieldGrant{
					OwnerID:    cur.ID,
					Generation: cur.Generation,
					Step:       decMulStr(ar.DecCtx, cast.maxHP, "0.03"),
					Absorbed:   apd.New(0, 0),
				}
			}
			t.passive(ar, cur, cast.power, dueMS)
		})
		emitSkillReadyScene(a, self, 359201, start, cast.dest, target.ID)
		if !t.borrowed && a.ActiveCaster != self {
			t.emitCD(a, self, 1)
		}
		self.SyncSpeed(a, nowMS)
		return true
	}
	emitSkillScene(a, self, skillID, start, cast.dest, target.ID)
	if slot == 2 {
		ver := target.BuffVersion(359302) + 1
		healAmt := decMulStr(a.DecCtx, cast.maxHP, "0.3")
		tID := target.ID
		tGen := target.Generation
		a.Queue(nowMS+3000, func(ar *arena.Arena, dueMS int64) {
			cur, _ := ar.Actor(ownerID)
			tgt, okT := ar.Actor(tID)
			if okT && tgt.Alive && tgt.Generation == tGen && tgt.BuffVersion(359302) == ver {
				_, _ = tgt.RestoreHP(ar, healAmt, cur, dueMS)
			}
		})
		applyBuffDur(a, self, target, 359301, 3000, nowMS)
		applyBuffIDs(a, self, target, nowMS, 359302)
	} else {
		t.rCount--
		if cs := t.syncRSlot(self); cs != nil && !cs.NextCharge.Active {
			cs.NextCharge.Set(nowMS + self.SkillCooldown(a, 6000, -1))
		}
		t.syncRSlot(self)
		t.resource(a, self, -50, nowMS)
		applyBuffIDs(a, self, target, nowMS, 359401)
		if target.HasBuff(359401, nowMS) {
			cast.version = target.BuffVersion(359401)
			a.Queue(nowMS+1000, func(ar *arena.Arena, dueMS int64) {
				cur, ok := ar.Actor(ownerID)
				tgt, okT := ar.Actor(cast.targetID)
				if !ok || !okT || !tgt.Alive || tgt.Generation != cast.targetGeneration || tgt.BuffVersion(359401) != cast.version {
					return
				}
				pos := tgt.PositionAt(dueMS)
				objID := ar.AddObject(359701, cur.Camp, cur.ID, intPoint(pos))
				ar.Queue(dueMS+500, func(a2 *arena.Arena, _ int64) {
					a2.RemoveObject(objID, false)
				})
				for _, enemy := range ar.ActorsInOrder() {
					if !enemy.Alive || enemy.Camp == cur.Camp || geometry.Dist(pos, enemy.PositionAt(dueMS)) > 96 {
						continue
					}
					missing := decSub(ar.DecCtx, enemy.MaxHP, enemy.HP)
					dealSchoolDamage(ar, cur, enemy, decMulStr(ar.DecCtx, cast.power, "1.76"), combatmath.SchoolEnergy, 359401, dueMS)
					dealSchoolDamage(ar, cur, enemy, decMulStr(ar.DecCtx, missing, "0.15"), combatmath.SchoolTrue, 359401, dueMS)
				}
			})
		}
	}
	if !t.borrowed && a.ActiveCaster != self {
		t.emitCD(a, self, slot)
	}
	t.passive(a, self, power, nowMS)
	return true
}
