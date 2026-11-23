package tanks

import (
	"math"

	"github.com/cockroachdb/apd/v3"

	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/combatmath"
	"github.com/bangbang/server-go/internal/domain/geometry"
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
	rCount      int
	rNextCharge arena.Deadline
	ready       *athenaCast
}

// NewAthenaBehavior constructs an Athena tank behavior.
func NewAthenaBehavior() arena.TankBehavior {
	return &AthenaBehavior{rCount: 3}
}

func (t *AthenaBehavior) Init(a *arena.Arena, self *arena.TankActor) {
	a.RegisterDeadline(&t.rNextCharge)
}

func (t *AthenaBehavior) emitCD(a *arena.Arena, self *arena.TankActor, slot int) {
	cnt := -1
	var next int64
	if slot == 10 {
		cnt = t.rCount
		next = t.rNextCharge.AtMS
	}
	emitCooldownSlot(a, self, athenaSlots[slot], slot, int8(cnt), self.CooldownEnd(slot), next, false)
}

func (t *AthenaBehavior) resource(a *arena.Arena, self *arena.TankActor, delta int, nowMS int64) {
	if self.InStasis(nowMS) {
		return
	}
	maxMP := rowInt(self.Stats, "iMp", 100)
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
	self.MP = rowInt(self.Stats, "iMp", 100)
	t.rCount = 3
	t.rNextCharge.Clear()
	t.ready = nil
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
	if t.rNextCharge.Active && nowMS >= t.rNextCharge.AtMS {
		for t.rCount < 3 && nowMS >= t.rNextCharge.AtMS {
			t.rCount++
			if t.rCount < 3 {
				t.rNextCharge.Set(t.rNextCharge.AtMS + skillCooldown(a, 6000))
			} else {
				t.rNextCharge.Clear()
			}
		}
		t.emitCD(a, self, 10)
	}
}

func (t *AthenaBehavior) SpeedOverride(a *arena.Arena, self *arena.TankActor, nowMS int64) (float64, bool) {
	if t.ready != nil {
		return 0, true
	}
	return 0, false
}

func (t *AthenaBehavior) Blocked(a *arena.Arena, self *arena.TankActor, action string, nowMS int64) bool {
	return t.ready != nil || t.BaseBehavior.Blocked(a, self, action, nowMS)
}

func (t *AthenaBehavior) Interrupt(a *arena.Arena, self *arena.TankActor, _ string, nowMS int64) {
	if t.ready == nil {
		return
	}
	t.ready = nil
	a.EmitPacket(arena.EncodeInterrupt(uint32(self.ID), 359201))
	self.SyncSpeed(a, nowMS)
}

func (t *AthenaBehavior) passive(a *arena.Arena, self *arena.TankActor, power *apd.Decimal, nowMS int64) {
	pos := self.PositionAt(nowMS)
	var best *arena.TankActor
	var bestRatio *apd.Decimal
	for _, tgt := range a.ActorsInOrder() {
		if !tgt.Alive || tgt.Camp != self.Camp || tgt.IsNPC || geometry.Dist(pos, tgt.PositionAt(nowMS)) > 300 {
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
		t.emitCD(a, self, 0)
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
		if t.rCount == 0 || self.MP < 50 {
			return false
		}
		bestD := math.Inf(1)
		bestNPC := true
		for _, cand := range a.ActorsInOrder() {
			if !cand.Alive || cand.Camp == self.Camp || cand.IsUntargetable(a, nowMS) {
				continue
			}
			d := geometry.Dist(start, cand.PositionAt(nowMS))
			if d > 600 || !a.TeamVisible(self, cand, nowMS) {
				continue
			}
			if target == nil || (!cand.IsNPC && bestNPC) || (cand.IsNPC == bestNPC && (d < bestD || (d == bestD && cand.ID < target.ID))) {
				target = cand
				bestD = d
				bestNPC = cand.IsNPC
			}
		}
		if target == nil {
			return false
		}
	}
	power := self.CombatStat(a, "iEgAtk", nowMS)
	baseCD := map[int]int64{1: 8000, 2: 25000, 10: 2000}[slot]
	self.SetCooldown(slot, skillID, nowMS+skillCooldown(a, baseCD))
	cast := &athenaCast{
		slot:             slot,
		targetID:         target.ID,
		targetGeneration: target.Generation,
		power:            power,
		maxHP:            self.MaxHP,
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
			if !cur.Alive || cur.SkillSealed(ar, 1, dueMS) || t.BaseBehavior.Blocked(ar, cur, "attack", dueMS) {
				t.Interrupt(ar, cur, "blocked", dueMS)
				return
			}
			t.ready = nil
			cur.SyncSpeed(ar, dueMS)
			tgt, okT := ar.Actor(cast.targetID)
			if !okT || !tgt.Alive || tgt.Generation != cast.targetGeneration {
				return
			}
			emitSkillScene(ar, cur, 359201, cur.PositionAt(dueMS), tgt.PositionAt(dueMS), tgt.ID)
			tgt.Cleanse(ar, dueMS)
			tgt.AddBuffShield(ar, 359201, decMulStr(ar.DecCtx, cast.maxHP, "0.3"), cur, -1, false, dueMS)
			t.passive(ar, cur, cast.power, dueMS)
		})
		emitSkillReadyScene(a, self, 359201, start, cast.dest, target.ID)
		t.emitCD(a, self, 1)
		self.SyncSpeed(a, nowMS)
		return true
	}
	emitSkillScene(a, self, skillID, start, cast.dest, target.ID)
	if slot == 2 {
		ver := target.BuffVersion(359302) + 1
		healAmt := decMulStr(a.DecCtx, self.MaxHP, "0.3")
		tID := target.ID
		tGen := target.Generation
		a.Queue(nowMS+3000, func(ar *arena.Arena, dueMS int64) {
			cur, ok := ar.Actor(ownerID)
			tgt, okT := ar.Actor(tID)
			if ok && okT && tgt.Alive && tgt.Generation == tGen && tgt.BuffVersion(359302) == ver {
				_, _ = tgt.RestoreHP(ar, healAmt, cur, dueMS)
			}
		})
		applyBuffDur(a, self, target, 359301, 3000, nowMS)
		applyBuffIDs(a, self, target, nowMS, 359302)
	} else {
		t.rCount--
		if !t.rNextCharge.Active {
			t.rNextCharge.Set(nowMS + skillCooldown(a, 6000))
		}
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
				for _, enemy := range areaEnemyTargets(ar, cur, pos, 96, dueMS) {
					missing := decSub(ar.DecCtx, enemy.MaxHP, enemy.HP)
					dealSchoolDamage(ar, cur, enemy, decMulStr(ar.DecCtx, cast.power, "1.76"), combatmath.SchoolEnergy, 359401, dueMS)
					dealSchoolDamage(ar, cur, enemy, decMulStr(ar.DecCtx, missing, "0.15"), combatmath.SchoolTrue, 359401, dueMS)
				}
			})
		}
	}
	t.emitCD(a, self, slot)
	t.passive(a, self, power, nowMS)
	return true
}
