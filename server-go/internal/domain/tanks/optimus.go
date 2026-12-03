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

var optimusSlots = map[int]int{0: 819010, 1: 819021, 2: 819031, 10: 819041}

type optimusSword struct {
	id         uint32
	pos        geometry.Point
	power      *apd.Decimal
	generation int
	end        arena.Deadline
}

type optimusDash struct {
	previous arena.Deadline
	hits     map[arena.ActorGenKey]bool
	power    *apd.Decimal
}

var optimusRoundHalfEvenCtx = apd.Context{
	Precision:   pycompat.DefaultDecimalPrecision,
	MaxExponent: apd.MaxExponent,
	MinExponent: apd.MinExponent,
	Rounding:    apd.RoundHalfEven,
}

// OptimusBehavior implements tank 10000062 (Optimus).
type OptimusBehavior struct {
	arena.BaseBehavior
	form      *arena.Deadline
	swing     int
	swords    []*optimusSword
	procLocks map[arena.ActorGenKey]arena.Deadline
	dash      *optimusDash
}

// NewOptimusBehavior constructs an Optimus tank behavior.
func NewOptimusBehavior() arena.TankBehavior {
	return &OptimusBehavior{
		swing:     819012,
		procLocks: make(map[arena.ActorGenKey]arena.Deadline),
	}
}

// ShiftDeadlines shifts unregistered dynamic proc-lock deadlines during Arena.ShiftAll.
func (t *OptimusBehavior) ShiftDeadlines(deltaMS int64) {
	for key, dl := range t.procLocks {
		dl.Shift(deltaMS)
		t.procLocks[key] = dl
	}
}

func (t *OptimusBehavior) HandlesSlot0Cast() bool {
	return true
}

func (t *OptimusBehavior) CooldownPacket(_ *arena.Arena, self *arena.TankActor, slot int, _ int64) *arena.Packet {
	skill, ok := optimusSlots[slot]
	if !ok {
		return nil
	}
	if slot == 0 && t.form != nil {
		skill = t.swing
	}
	pkt := arena.EncodeCooldown(uint32(skill), uint8(slot), -1, uint64(max64(0, self.CooldownEnd(slot))), 0, uint32(self.ID))
	return &pkt
}

func (t *OptimusBehavior) emitCD(a *arena.Arena, self *arena.TankActor, slot int, changed bool) {
	if a.ActiveCaster == self && !changed && slot == a.CurrentSlot && a.DamageContextID != 0 {
		return
	}
	skill := optimusSlots[slot]
	if slot == 0 && t.form != nil {
		skill = t.swing
	}
	emitCooldownSlot(a, self, skill, slot, -1, max64(0, self.CooldownEnd(slot)), 0, changed)
}

func (t *OptimusBehavior) resource(a *arena.Arena, self *arena.TankActor, delta int, nowMS int64) {
	if self.NoelBoxID != 0 {
		return
	}
	old := self.MP
	next := old + delta
	if next < 0 {
		next = 0
	} else if next > 200 {
		next = 200
	}
	self.MP = next
	if next != old {
		a.QueueSceneUpdate().MP = append(a.QueueSceneUpdate().MP, arena.ValueEvent{Owner: uint32(self.ID), Value: int32(next)})
		self.SyncSpeed(a, nowMS)
	}
}

func (t *OptimusBehavior) AttrBonus(a *arena.Arena, self *arena.TankActor, attr int, nowMS int64) *apd.Decimal {
	if attr == 10 && self.HasBuff(8190101, nowMS) {
		mpRatio := new(apd.Decimal)
		_ = a.DecCtx.Quo(mpRatio, pycompat.DecimalFromInt(int64(self.MP)), pycompat.DecimalFromInt(200))
		return decMulStr(a.DecCtx, mpRatio, "0.5")
	}
	return pycompat.DecimalFromInt(0)
}

func (t *OptimusBehavior) Speed(a *arena.Arena, self *arena.TankActor, base float64, nowMS int64) float64 {
	_, ok36 := self.BuffTypes(a, nowMS)[36]
	if !ok36 && self.HasBuff(8190102, nowMS) {
		statSpeed := rowInt(self.Stats, "iSpeed", 180)
		num := decMulStr(a.DecCtx, pycompat.DecimalFromInt(int64(statSpeed)), "0.5")
		num = decMul(a.DecCtx, num, pycompat.DecimalFromInt(int64(self.MP)))
		var val, rounded apd.Decimal
		_ = a.DecCtx.Quo(&val, num, pycompat.DecimalFromInt(200))
		_, _ = optimusRoundHalfEvenCtx.Quantize(&rounded, &val, 0)
		if bonus, err := rounded.Int64(); err == nil {
			return base + float64(bonus)
		}
	}
	return base
}

func (t *OptimusBehavior) OnSpawn(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	self.MP = 0
	t.form = nil
	t.dash = nil
	t.swing = 819012
	t.procLocks = make(map[arena.ActorGenKey]arena.Deadline)
	if self.Cooldowns != nil {
		for s, sk := range optimusSlots {
			cs, ok := self.Cooldowns.Get(s)
			if !ok {
				self.Cooldowns.Set(s, &arena.CooldownSlot{Slot: s, SkillID: sk})
			} else if cs.SkillID == 0 {
				cs.SkillID = sk
			}
		}
	}
	a.QueueSceneUpdate().MP = append(a.QueueSceneUpdate().MP, arena.ValueEvent{Owner: uint32(self.ID), Value: 0})
	t.emitCD(a, self, 0, true)
	for tmpl := 8190101; tmpl <= 8190107; tmpl++ {
		applyBuffIDs(a, self, self, nowMS, tmpl)
	}
	t.stepRage(a, self.ID, self.Generation, nowMS+600)
}

func (t *OptimusBehavior) stepRage(a *arena.Arena, ownerID, gen int, atMS int64) {
	a.Queue(atMS, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(ownerID)
		if !ok || !cur.Alive || cur.Generation != gen {
			return
		}
		t.stepRage(ar, ownerID, gen, dueMS+600)
		t.resource(ar, cur, -5, dueMS)
	})
}

func (t *OptimusBehavior) OnDamage(a *arena.Arena, self, source *arena.TankActor, hit arena.HitOutcome, opts arena.DamageOptions, nowMS int64) {
	if self.Alive && hit.Applied && hit.Result.HPLoss != nil && hit.Result.HPLoss.Sign() > 0 {
		t.resource(a, self, 5, nowMS)
	}
}

func (t *OptimusBehavior) hit(a *arena.Arena, self, target *arena.TankActor, power *apd.Decimal, basic bool, school combatmath.School, current bool, nowMS int64) {
	before := pycompat.CloneDecimal(target.HP)
	key := arena.ActorGenKey{ID: target.ID, Generation: target.Generation}
	lockDL, hasLock := t.procLocks[key]
	proc := basic && (!hasLock || !lockDL.Active || lockDL.AtMS <= nowMS)
	out, _ := self.Damage(a, target, power, arena.DamageOptions{
		School: school,
		Basic:  basic,
	}, nowMS)
	lost := out.Applied && out.Result.HPLoss != nil && out.Result.HPLoss.Sign() > 0
	if lost && current && self.Alive {
		delta := 25
		if basic {
			delta = 5
		}
		t.resource(a, self, delta, nowMS)
	}
	if proc && lost {
		var nextLock arena.Deadline
		nextLock.Set(nowMS + 6000)
		t.procLocks[key] = nextLock
		_, _ = self.Damage(a, target, decMulStr(a.DecCtx, before, "0.1"), arena.DamageOptions{
			School: combatmath.SchoolTrue,
			Basic:  true,
		}, nowMS)
		applyBuffIDs(a, self, target, nowMS, 8190113)
	}
}

func (t *OptimusBehavior) HandleFlight(a *arena.Arena, self *arena.TankActor, proj *arena.FlightProjectile, nowMS int64) bool {
	if proj.SkillTemplate != 819010 {
		return false
	}
	piercingStep(a, self, proj, nowMS, false, geometry.TankContactRadius, func(target *arena.TankActor) {
		t.hit(a, self, target, proj.Raw, true, combatmath.SchoolPhysical, self.Alive && self.Generation == proj.SourceGeneration, nowMS)
	})
	return true
}

func (t *OptimusBehavior) endForm(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	if t.form == nil {
		return
	}
	t.form = nil
	self.SetCooldown(2, 819031, nowMS+self.SkillCooldown(a, 25000, 2))
	removeBuffIDs(a, self, nowMS, 8190311, 8190312, 8190315, 8190316, 8190114, 8190115)
	applyBuffIDs(a, self, self, nowMS, 8190321)
	t.emitCD(a, self, 0, true)
	t.emitCD(a, self, 2, false)
}

func (t *OptimusBehavior) Interrupt(a *arena.Arena, self *arena.TankActor, _ string, nowMS int64) {
	t.dash = nil
	if !self.Alive {
		t.endForm(a, self, nowMS)
	}
}

func (t *OptimusBehavior) swordArea(a *arena.Arena, self *arena.TankActor, cast *optimusSword, nowMS int64) {
	dur := min64(550, cast.end.AtMS-nowMS)
	if dur <= 0 {
		return
	}
	for _, tgt := range a.ActorsInOrder() {
		if !tgt.Alive || geometry.Dist(cast.pos, tgt.PositionAt(nowMS)) > 192 {
			continue
		}
		tmpl := 8190423
		if tgt.ID == self.ID && self.Generation == cast.generation {
			tmpl = 8190421
		} else if tgt.Camp == self.Camp {
			tmpl = 8190422
		}
		applyBuffDur(a, self, tgt, tmpl, dur, nowMS)
	}
}

func (t *OptimusBehavior) Cast(a *arena.Arena, self *arena.TankActor, req arena.CastRequest, nowMS int64) bool {
	slot := req.Slot
	skillID, ok := optimusSlots[slot]
	if !ok || self.Blocked(a, "attack", nowMS) || self.SkillSealed(a, slot, nowMS) || nowMS < self.CooldownEnd(slot) {
		return false
	}
	start := ptFromInt(req.Start)
	dest := ptFromInt(req.Dest)
	if ((slot == 0 || slot == 1) && start == dest) || (slot == 2 && (t.form != nil || self.MP < 100)) {
		return false
	}
	if slot == 10 && (!a.Map.Inside(dest) || geometry.Dist(start, dest) > 480) {
		return false
	}
	power := self.CombatStat(a, "iAttack", nowMS)
	baseCD := map[int]int64{0: self.FireIntervalMS(a, nowMS), 1: 6000, 2: 0, 10: 8000}[slot]
	self.SetCooldown(slot, skillID, nowMS+self.SkillCooldown(a, baseCD, slot))
	ownerID := self.ID
	switch slot {
	case 0:
		if t.form == nil {
			self.Shoot(a, dest, arena.ShootOptions{
				SkillTemplate: 819010,
				School:        combatmath.SchoolPhysical,
				Basic:         true,
				Raw:           power,
				Start:         &start,
			}, nowMS)
			t.emitCD(a, self, 0, false)
			return true
		}
		skill := t.swing
		emitSkillScene(a, self, skill, start, dest, 0)
		for _, tgt := range a.ActorsInOrder() {
			if !tgt.Alive || tgt.Camp == self.Camp || !tgt.IsAreaTargetable(a, nowMS) {
				continue
			}
			if geometry.InCone(tgt.PositionAt(nowMS), start, dest, 216, 180) {
				t.hit(a, self, tgt, power, true, combatmath.SchoolTrue, true, nowMS)
				applyBuffIDs(a, self, tgt, nowMS, 8190116)
			}
		}
		if skill == 819012 {
			t.swing = 819013
		} else {
			t.swing = 819012
		}
		t.emitCD(a, self, 0, true)
	case 1:
		emitSkillScene(a, self, 819021, start, dest, 0)
		for _, tgt := range a.ActorsInOrder() {
			if !tgt.Alive || tgt.Camp == self.Camp || !tgt.IsAreaTargetable(a, nowMS) {
				continue
			}
			if geometry.InStrip(tgt.PositionAt(nowMS), start, dest, 480, 72) {
				t.hit(a, self, tgt, decMulStr(a.DecCtx, power, "1.46"), false, combatmath.SchoolPhysical, true, nowMS)
				applyBuffIDs(a, self, tgt, nowMS, 8190214)
			}
		}
		applyBuffIDs(a, self, self, nowMS, 8190215)
		var chosen *optimusSword
		bestD := math.Inf(1)
		for _, s := range t.swords {
			if s.end.AtMS > nowMS && s.generation == self.Generation && geometry.InStrip(s.pos, start, dest, 480, 72) {
				d := geometry.Dist(start, s.pos)
				if chosen == nil || d < bestD {
					bestD = d
					chosen = s
				}
			}
		}
		if chosen != nil && !a.Finished() {
			dur := self.SetMotion(a, start, chosen.pos, 960, 8, 3, nowMS)
			self.ForcedUntil.Set(nowMS + dur)
			dash := &optimusDash{hits: make(map[arena.ActorGenKey]bool), power: power}
			dash.previous.Set(nowMS)
			a.RegisterDeadline(&dash.previous)
			t.dash = dash
			applyBuffDur(a, self, self, 8190221, dur, nowMS)
			if self.Motion != nil {
				emitMoveScene(a, self, intPoint(self.Motion.Dest), 960, 3)
			}
			t.stepDash(a, ownerID, dash, nowMS+min64(20, dur))
		}
	case 10:
		id := a.AddObject(8190411, self.Camp, self.ID, intPoint(dest))
		sw := &optimusSword{id: id, pos: dest, power: power, generation: self.Generation}
		sw.end.Set(nowMS + 2500)
		a.RegisterDeadline(&sw.end)
		t.swords = append(t.swords, sw)
		a.Queue(nowMS+500, func(ar *arena.Arena, dueMS int64) {
			ar.RemoveObject(sw.id, false)
			sw.id = ar.AddObject(8190412, self.Camp, ownerID, intPoint(sw.pos))
			sw.end.Set(dueMS + 2000)
			cur, ok := ar.Actor(ownerID)
			if ok {
				for _, tgt := range ar.ActorsInOrder() {
					if !tgt.Alive || tgt.Camp == cur.Camp || !tgt.IsAreaTargetable(ar, dueMS) {
						continue
					}
					if geometry.Dist(sw.pos, tgt.PositionAt(dueMS)) <= 192 {
						t.hit(ar, cur, tgt, decMulStr(ar.DecCtx, sw.power, "1.88"), false, combatmath.SchoolPhysical, cur.Alive && cur.Generation == sw.generation, dueMS)
					}
				}
				t.swordArea(ar, cur, sw, dueMS)
			}
			t.stepSwordArea(ar, ownerID, sw, dueMS+500)
		})
	case 2:
		t.resource(a, self, -100, nowMS)
		form := &arena.Deadline{}
		form.Set(nowMS + 8000)
		a.RegisterDeadline(form)
		t.form = form
		t.swing = 819012
		emitSkillScene(a, self, 819031, start, start, self.ID)
		for _, tgt := range a.ActorsInOrder() {
			if !tgt.Alive || tgt.Camp == self.Camp || !tgt.IsAreaTargetable(a, nowMS) {
				continue
			}
			dist := geometry.Dist(start, tgt.PositionAt(nowMS))
			if dist <= 216 {
				dDec := pycompat.MustDecimal(fmt.Sprintf("%v", dist))
				step := new(apd.Decimal)
				_ = a.DecCtx.Quo(step, decMulStr(a.DecCtx, dDec, "1.685"), pycompat.DecimalFromInt(216))
				ratio := decSub(a.DecCtx, pycompat.MustDecimal("3.37"), step)
				t.hit(a, self, tgt, decMul(a.DecCtx, power, ratio), false, combatmath.SchoolPhysical, true, nowMS)
				applyBuffIDs(a, self, tgt, nowMS, 8190313, 8190317)
			}
		}
		applyBuffIDs(a, self, self, nowMS, 8190311, 8190312, 8190315, 8190316)
		t.emitCD(a, self, 0, true)
		a.Queue(nowMS+8000, func(ar *arena.Arena, dueMS int64) {
			cur, ok := ar.Actor(ownerID)
			if ok && t.form == form {
				t.endForm(ar, cur, dueMS)
			}
		})
	}
	t.emitCD(a, self, slot, false)
	return true
}

func (t *OptimusBehavior) stepSwordArea(a *arena.Arena, ownerID int, sw *optimusSword, atMS int64) {
	a.Queue(atMS, func(ar *arena.Arena, dueMS int64) {
		if dueMS >= sw.end.AtMS {
			for i, s := range t.swords {
				if s == sw {
					t.swords = append(t.swords[:i], t.swords[i+1:]...)
					break
				}
			}
			ar.RemoveObject(sw.id, false)
			return
		}
		if cur, ok := ar.Actor(ownerID); ok {
			t.swordArea(ar, cur, sw, dueMS)
		}
		t.stepSwordArea(ar, ownerID, sw, dueMS+500)
	})
}

func (t *OptimusBehavior) stepDash(a *arena.Arena, ownerID int, dash *optimusDash, atMS int64) {
	a.Queue(atMS, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(ownerID)
		if !ok || t.dash != dash || !cur.Alive {
			return
		}
		start := cur.PositionAt(dash.previous.AtMS)
		end := cur.PositionAt(dueMS)
		for _, tgt := range ar.ActorsInOrder() {
			if !tgt.Alive || tgt.Camp == cur.Camp || tgt.IsUntargetable(ar, dueMS) {
				continue
			}
			key := arena.ActorGenKey{ID: tgt.ID, Generation: tgt.Generation}
			if dash.hits[key] {
				continue
			}
			if _, okC := arena.ActorContact(start, end, tgt, dash.previous.AtMS, dueMS, geometry.TankContactRadius); !okC {
				continue
			}
			dash.hits[key] = true
			applyBuffIDs(ar, cur, tgt, dueMS, 8190222)
			t.hit(ar, cur, tgt, decMulStr(ar.DecCtx, dash.power, "1.96"), false, combatmath.SchoolPhysical, true, dueMS)
		}
		if cur.Motion == nil || dueMS >= cur.Motion.End.AtMS {
			t.dash = nil
			return
		}
		dash.previous.Set(dueMS)
		t.stepDash(ar, ownerID, dash, min64(dueMS+20, cur.Motion.End.AtMS))
	})
}
