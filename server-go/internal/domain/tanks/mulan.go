package tanks

import (
	"math"
	"strconv"

	"github.com/cockroachdb/apd/v3"

	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/combatmath"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/pycompat"
)

var (
	mulanSlots       = map[int]int{0: 374100, 1: 374201, 2: 374301, 10: 374401}
	mulanMarks       = []int{374111, 374112, 374113, 374114}
	mulanEBuffs      = []int{374204, 374205, 374206, 374207, 374211}
	mulanChargeBuffs = []int{374311, 374312, 374313, 374314, 374315}
)

type mulanCast struct {
	slot       int
	begin      arena.Deadline
	end        arena.Deadline
	previous   arena.Deadline
	dest       geometry.Point
	power      *apd.Decimal
	generation int
	hits       map[arena.ActorGenKey]bool
	swingHits  [3]map[arena.ActorGenKey]bool
	dx, dy     float64
	targetID   int
	second     bool
}

type mulanField struct {
	id          uint32
	pos         geometry.Point
	power       *apd.Decimal
	generation  int
	end         arena.Deadline
	nextStackAt arena.Deadline
}

// MulanBehavior implements tank 10000099 (Mulan).
type MulanBehavior struct {
	arena.BaseBehavior
	ready   *mulanCast
	dash    *mulanCast
	fields  map[uint32]*mulanField
	rWindow arena.Deadline
}

// NewMulanBehavior constructs a Mulan tank behavior.
func NewMulanBehavior() arena.TankBehavior {
	return &MulanBehavior{fields: make(map[uint32]*mulanField)}
}

func (t *MulanBehavior) HandlesSlot0Cast() bool {
	return true
}

func (t *MulanBehavior) IsReady() bool {
	return t.ready != nil
}

func (t *MulanBehavior) CooldownPacket(_ *arena.Arena, self *arena.TankActor, slot int, nowMS int64) *arena.Packet {
	sk, ok := mulanSlots[slot]
	if !ok {
		return nil
	}
	endMS := self.CooldownEnd(slot)
	if slot == 2 && t.ready != nil {
		sk = 374321
		endMS = 0
	} else if slot == 10 && t.rWindow.Active && t.rWindow.AtMS > nowMS {
		sk = 374411
		endMS = 0
	}
	pkt := arena.EncodeCooldown(uint32(sk), uint8(slot), -1, uint64(max64(0, endMS)), 0, uint32(self.ID))
	return &pkt
}

func (t *MulanBehavior) syncCooldownSlots(self *arena.TankActor) {
	if self == nil || self.Cooldowns == nil {
		return
	}
	for slot, skillID := range mulanSlots {
		cs, ok := self.Cooldowns.Get(slot)
		if !ok {
			self.Cooldowns.Set(slot, &arena.CooldownSlot{Slot: slot, SkillID: skillID})
		} else if cs.SkillID == 0 {
			cs.SkillID = skillID
		}
	}
}

func (t *MulanBehavior) emitCD(a *arena.Arena, self *arena.TankActor, slot int, changed bool, nowMS int64) {
	sk := mulanSlots[slot]
	endMS := self.CooldownEnd(slot)
	if slot == 2 && t.ready != nil {
		sk = 374321
		endMS = 0
	} else if slot == 10 && t.rWindow.Active && t.rWindow.AtMS > nowMS {
		sk = 374411
		endMS = 0
	}
	emitCooldownSlot(a, self, sk, slot, -1, max64(0, endMS), 0, changed)
}

func (t *MulanBehavior) OnSpawn(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	a.RegisterDeadline(&t.rWindow)
	t.ready, t.dash = nil, nil
	t.rWindow.Clear()
	t.syncCooldownSlots(self)
	applyBuffIDs(a, self, self, nowMS, 374101, 374102)
	t.emitCD(a, self, 2, true, nowMS)
	t.emitCD(a, self, 10, true, nowMS)
}

func (t *MulanBehavior) SpeedOverride(a *arena.Arena, self *arena.TankActor, nowMS int64) (float64, bool) {
	if t.ready != nil {
		return 0, true
	}
	return 0, false
}

func (t *MulanBehavior) Blocked(a *arena.Arena, self *arena.TankActor, action string, nowMS int64) bool {
	if action == "skill:2" && t.ready != nil {
		return t.BaseBehavior.Blocked(a, self, action, nowMS)
	}
	return t.ready != nil || t.dash != nil || t.BaseBehavior.Blocked(a, self, action, nowMS)
}

func (t *MulanBehavior) CCImmune(a *arena.Arena, self *arena.TankActor, slow bool, nowMS int64) bool {
	return t.ready != nil || t.dash != nil || self.HasBuff(374125, nowMS) || self.HasBuff(374414, nowMS)
}

func (t *MulanBehavior) mark(a *arena.Arena, self, target *arena.TankActor, nowMS int64) {
	if !target.Alive || (target.Behavior != nil && target.Behavior.RejectBuff(a, target, arena.BuffSpec{TemplateID: 374111, EffectType: 49, SourceID: self.ID}, nowMS)) {
		return
	}
	cnt := 0
	for i, tmpl := range mulanMarks {
		if target.HasBuff(tmpl, nowMS) && target.BuffSource(tmpl) == self.ID {
			cnt = i + 1
		}
	}
	removeBuffIDs(a, target, nowMS, mulanMarks...)
	if cnt < 4 {
		applyBuffIDs(a, self, target, nowMS, mulanMarks[cnt])
		return
	}
	dealSchoolDamage(a, self, target, decMulStr(a.DecCtx, target.MaxHP, "0.08"), combatmath.SchoolPhysical, 374101, nowMS)
	applyBuffIDs(a, self, target, nowMS, 374122)
	applyBuffDur(a, self, target, 374123, 2000, nowMS)
	applyBuffDur(a, self, target, 374124, 2000, nowMS)
	applyBuffIDs(a, self, self, nowMS, 374125, 374126)
}

func (t *MulanBehavior) hit(a *arena.Arena, self, target *arena.TankActor, raw *apd.Decimal, gen int, basic bool, school combatmath.School, periodic bool, nowMS int64) {
	out, _ := self.Damage(a, target, raw, arena.DamageOptions{
		School:   school,
		Basic:    basic,
		Periodic: periodic,
	}, nowMS)
	if out.Applied && out.Result.HPLoss != nil && out.Result.HPLoss.Sign() > 0 && self.Alive && self.Generation == gen {
		t.mark(a, self, target, nowMS)
	}
}

func (t *MulanBehavior) HandleFlight(a *arena.Arena, self *arena.TankActor, proj *arena.FlightProjectile, nowMS int64) bool {
	if proj.SkillTemplate != 374100 {
		return false
	}
	piercingStep(a, self, proj, nowMS, false, 36.0, func(tgt *arena.TankActor) {
		t.hit(a, self, tgt, proj.Raw, proj.SourceGeneration, true, combatmath.SchoolPhysical, false, nowMS)
	})
	return true
}

func (t *MulanBehavior) endDash(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	t.dash = nil
	self.Position = intPoint(self.PositionAt(nowMS))
	self.Motion = nil
	self.ForcedUntil.Clear()
	removeBuffIDs(a, self, nowMS, append(append([]int{}, mulanEBuffs...), 374431)...)
}

func (t *MulanBehavior) clearCharge(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	removeBuffIDs(a, self, nowMS, mulanChargeBuffs...)
	t.emitCD(a, self, 2, true, nowMS)
	self.SyncSpeed(a, nowMS)
}

func (t *MulanBehavior) Interrupt(a *arena.Arena, self *arena.TankActor, _ string, nowMS int64) {
	if self.Alive {
		return
	}
	t.ready = nil
	t.rWindow.Clear()
	t.endDash(a, self, nowMS)
	t.clearCharge(a, self, nowMS)
	t.emitCD(a, self, 10, true, nowMS)
}

func (t *MulanBehavior) Update(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	if t.rWindow.Active && nowMS >= t.rWindow.AtMS {
		t.rWindow.Clear()
		t.emitCD(a, self, 10, true, nowMS)
	}
}

func mulanEmitMove(a *arena.Arena, target *arena.TankActor, dest geometry.IntPoint, speed int16, kind uint8) {
	a.QueueSceneUpdate().Moves = append(a.QueueSceneUpdate().Moves, arena.MoveEvent{
		Owner:     uint32(target.ID),
		X:         int16(dest.X),
		Y:         int16(dest.Y),
		Speed:     speed,
		Direction: 8,
		Kind:      kind,
	})
}

func (t *MulanBehavior) moveTarget(a *arena.Arena, tgt *arena.TankActor, dest geometry.Point, spd float64, nowMS int64) {
	if !tgt.Alive || tgt.CCImmune(a, false, nowMS) {
		return
	}
	start := ptFromInt(tgt.PrepareDisplacement(a, nowMS, true, false))
	dur := tgt.SetMotion(a, start, dest, spd, 8, 1, nowMS)
	tgt.ForcedUntil.Set(nowMS + dur)
	if tgt.Motion != nil {
		mulanEmitMove(a, tgt, intPoint(tgt.Motion.Dest), int16(spd), 1)
	}
}

func (t *MulanBehavior) swing(a *arena.Arena, self, tgt *arena.TankActor, cast *mulanCast, idx int, nowMS int64) {
	key := arena.ActorGenKey{ID: tgt.ID, Generation: tgt.Generation}
	if cast.swingHits[idx][key] {
		return
	}
	cast.swingHits[idx][key] = true
	mult := []string{"1.27", "1.59", "1.98"}[idx]
	t.hit(a, self, tgt, decMulStr(a.DecCtx, cast.power, mult), cast.generation, false, combatmath.SchoolPhysical, false, nowMS)
	if a.Finished() {
		return
	}
	applyBuffIDs(a, self, tgt, nowMS, 374213)
	if idx == 2 {
		dealSchoolDamage(a, self, tgt, decMulStr(a.DecCtx, tgt.MaxHP, "0.03"), combatmath.SchoolTrue, 374201, nowMS)
		applyBuffIDs(a, self, tgt, nowMS, 374233)
	}
}

func (t *MulanBehavior) release(a *arena.Arena, self *arena.TankActor, cast *mulanCast, nowMS int64) {
	if t.ready != cast || !self.Alive {
		return
	}
	t.ready = nil
	frac := math.Min(1.0, math.Max(0.0, float64(nowMS-cast.begin.AtMS)/3000.0))
	length := 120.0 + 360.0*frac
	start := self.PositionAt(nowMS)
	fracDec := pycompat.MustDecimal(strconv.FormatFloat(frac, 'f', -1, 64))
	power := decMul(a.DecCtx, decMulStr(a.DecCtx, cast.power, "2.23"), decAdd(a.DecCtx, pycompat.MustDecimal("1"), fracDec))
	t.clearCharge(a, self, nowMS)
	a.EmitPacket(arena.EncodeInterrupt(uint32(self.ID), 374301))
	emitSkillScene(a, self, 374301, start, cast.dest, 0)
	for _, tgt := range areaEnemyTargets(a, self, start, -1, nowMS) {
		if !geometry.InStrip(tgt.PositionAt(nowMS), start, cast.dest, length, 300) {
			continue
		}
		t.hit(a, self, tgt, power, self.Generation, false, combatmath.SchoolPhysical, false, nowMS)
		if a.Finished() {
			return
		}
		applyBuffIDs(a, self, tgt, nowMS, 374213)
		o := tgt.PositionAt(nowMS)
		t.moveTarget(a, tgt, aimedPoint(o, geometry.Point{X: o.X + cast.dest.X - start.X, Y: o.Y + cast.dest.Y - start.Y}, 120, true), 360, nowMS)
	}
}

func (t *MulanBehavior) stepDash(a *arena.Arena, ownerID int, cast *mulanCast, atMS int64) {
	a.Queue(atMS, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(ownerID)
		if !ok || t.dash != cast || !cur.Alive {
			return
		}
		start := cur.PositionAt(cast.previous.AtMS)
		end := cur.PositionAt(dueMS)
		for _, tgt := range ar.ActorsInOrder() {
			if !tgt.Alive || tgt.Camp == cur.Camp || tgt.IsUntargetable(ar, dueMS) {
				continue
			}
			key := arena.ActorGenKey{ID: tgt.ID, Generation: tgt.Generation}
			if cast.hits[key] {
				continue
			}
			if _, okC := arena.ActorContact(start, end, tgt, cast.previous.AtMS, dueMS, geometry.TankContactRadius); !okC {
				continue
			}
			cast.hits[key] = true
			if cast.slot == 1 {
				t.swing(ar, cur, tgt, cast, 0, dueMS)
				if ar.Finished() {
					t.endDash(ar, cur, dueMS)
					return
				}
				dest := end
				if cur.Motion != nil {
					dest = cur.Motion.Dest
				}
				t.moveTarget(ar, tgt, dest, 240, dueMS)
			} else {
				t.hit(ar, cur, tgt, decMulStr(ar.DecCtx, cast.power, "1.62"), cast.generation, false, combatmath.SchoolPhysical, false, dueMS)
				if ar.Finished() {
					t.endDash(ar, cur, dueMS)
					return
				}
				o := tgt.PositionAt(dueMS)
				dDist := 180.0
				if tgt.ID == cast.targetID {
					dDist = 360.0
				}
				t.moveTarget(ar, tgt, aimedPoint(o, geometry.Point{X: o.X + cast.dx, Y: o.Y + cast.dy}, dDist, true), 600, dueMS)
				applyBuffIDs(ar, cur, tgt, dueMS, 374434, 374435)
			}
		}
		done := dueMS >= cast.end.AtMS
		if cast.slot != 1 {
			done = cur.Motion == nil || dueMS >= cur.Motion.End.AtMS || dueMS >= cast.end.AtMS
		}
		if done && cast.slot == 10 && !cast.second {
			cast.second = true
			dur := cur.SetMotion(ar, end, aimedPoint(end, geometry.Point{X: end.X + cast.dx, Y: end.Y + cast.dy}, 168, true), 720, 8, 3, dueMS)
			cast.end.Set(dueMS + dur)
			cur.ForcedUntil.Set(cast.end.AtMS)
			done = false
			if cur.Motion != nil {
				mulanEmitMove(ar, cur, intPoint(cur.Motion.Dest), 720, 3)
			}
		}
		if done {
			t.endDash(ar, cur, dueMS)
		} else {
			cast.previous.Set(dueMS)
			t.stepDash(ar, ownerID, cast, min64(dueMS+20, cast.end.AtMS))
		}
	})
}

func (t *MulanBehavior) stepField(a *arena.Arena, ownerID int, f *mulanField, atMS int64) {
	a.Queue(atMS, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(ownerID)
		if !ok || t.fields[f.id] != f {
			return
		}
		dmgTick := dueMS >= f.nextStackAt.AtMS
		if dmgTick {
			f.nextStackAt.Set(f.nextStackAt.AtMS + 1000)
		}
		for _, tgt := range areaEnemyTargets(ar, cur, f.pos, 144, dueMS) {
			if dmgTick {
				t.hit(ar, cur, tgt, decMulStr(ar.DecCtx, f.power, "0.67"), f.generation, false, combatmath.SchoolPhysical, true, dueMS)
			}
			if dueMS < f.end.AtMS {
				cnt := 0
				if inst, ok := tgt.BuffByTemplate(374422, dueMS); ok && tgt.BuffSource(374422) == cur.ID {
					cnt = inst.Stacks
				}
				add := 0
				if dmgTick {
					add = 1
				}
				st := min(5, max(1, cnt+add))
				tgt.ApplyBuff(ar, arena.BuffSpec{TemplateID: 374422, SourceID: cur.ID, DurationMS: min64(550, f.end.AtMS-dueMS), HasDuration: true, Stacks: st, HasStacks: true}, dueMS)
			}
		}
		if dueMS >= f.end.AtMS {
			delete(t.fields, f.id)
			ar.RemoveObject(f.id, true)
		} else {
			t.stepField(ar, ownerID, f, min64(dueMS+250, f.end.AtMS))
		}
	})
}

func (t *MulanBehavior) Cast(a *arena.Arena, self *arena.TankActor, req arena.CastRequest, nowMS int64) bool {
	slot := req.Slot
	if t.ready != nil && slot == 2 && self.Alive {
		t.release(a, self, t.ready, nowMS)
		return true
	}
	second := slot == 10 && t.rWindow.Active && t.rWindow.AtMS > nowMS
	skillID, ok := mulanSlots[slot]
	if !ok || self.Blocked(a, "attack", nowMS) || self.SkillSealed(a, slot, nowMS) || (!second && nowMS < self.CooldownEnd(slot)) {
		return false
	}
	start := ptFromInt(req.Start)
	dest := ptFromInt(req.Dest)
	if ((slot == 0 || slot == 1 || slot == 2) && start == dest) || (slot == 10 && !second && (!a.Map.Inside(dest) || geometry.Dist(start, dest) > 480)) {
		return false
	}
	var target *arena.TankActor
	if second {
		for _, cand := range a.ActorsInOrder() {
			if !cand.Alive || cand.Camp == self.Camp || cand.IsUntargetable(a, nowMS) || geometry.Dist(start, cand.PositionAt(nowMS)) > 600 {
				continue
			}
			if cand.HasBuff(374405, nowMS) && cand.BuffSource(374405) == self.ID && a.TeamVisible(self, cand, nowMS) {
				if target == nil || cand.HP.Cmp(target.HP) < 0 || (cand.HP.Cmp(target.HP) == 0 && cand.ID < target.ID) {
					target = cand
				}
			}
		}
		if target == nil {
			return false
		}
		dest = target.PositionAt(nowMS)
	}
	power := self.CombatStat(a, "iAttack", nowMS)
	if !second {
		baseCD := map[int]int64{0: self.FireIntervalMS(a, nowMS), 1: 8000, 2: 20000, 10: 6000}[slot]
		self.SetCooldown(slot, skillID, nowMS+self.SkillCooldown(a, baseCD, slot))
	}
	if slot == 0 {
		self.Shoot(a, dest, arena.ShootOptions{
			SkillTemplate: 374100,
			School:        combatmath.SchoolPhysical,
			Basic:         true,
			Raw:           power,
			Start:         &start,
		}, nowMS)
		if a.ActiveCaster != self {
			t.emitCD(a, self, 0, false, nowMS)
		}
		return true
	}
	ownerID := self.ID
	if slot == 2 {
		self.Position = self.PrepareDisplacement(a, nowMS, false, false)
		self.Motion = nil
		cast := &mulanCast{slot: 2, dest: dest, power: power, generation: self.Generation}
		cast.begin.Set(nowMS)
		a.RegisterDeadline(&cast.begin)
		t.ready = cast
		applyBuffIDs(a, self, self, nowMS, mulanChargeBuffs...)
		a.Queue(nowMS+3000, func(ar *arena.Arena, dueMS int64) {
			if cur, ok := ar.Actor(ownerID); ok {
				t.release(ar, cur, cast, dueMS)
			}
		})
		t.emitCD(a, self, 2, true, nowMS)
		emitSkillReadyScene(a, self, 374301, start, dest, 0)
		self.SyncSpeed(a, nowMS)
		return true
	}
	if slot == 10 && !second {
		id := a.AddObject(374401, self.Camp, self.ID, intPoint(dest))
		f := &mulanField{id: id, pos: dest, power: power, generation: self.Generation}
		a.RegisterDeadline(&f.end, &f.nextStackAt)
		t.fields[id] = f
		a.Queue(nowMS+500, func(ar *arena.Arena, dueMS int64) {
			cur, ok := ar.Actor(ownerID)
			if !ok || t.fields[id] != f {
				return
			}
			delete(t.fields, id)
			ar.RemoveObject(id, true)
			id2 := ar.AddObject(374402, cur.Camp, cur.ID, intPoint(f.pos))
			f.id = id2
			f.end.Set(dueMS + 4000)
			f.nextStackAt.Set(dueMS + 1000)
			t.fields[id2] = f
			hitAny := false
			for _, tgt := range areaEnemyTargets(ar, cur, f.pos, 144, dueMS) {
				hitAny = true
				t.hit(ar, cur, tgt, decMulStr(ar.DecCtx, f.power, "1.34"), f.generation, false, combatmath.SchoolPhysical, false, dueMS)
				applyBuffDur(ar, cur, tgt, 374404, 2000, dueMS)
				applyBuffIDs(ar, cur, tgt, dueMS, 374405)
			}
			if hitAny && cur.Alive && cur.Generation == f.generation {
				t.rWindow.Set(dueMS + 2000)
				applyBuffIDs(ar, cur, cur, dueMS, 374406)
				t.emitCD(ar, cur, 10, true, dueMS)
			}
			t.stepField(ar, ownerID, f, dueMS+250)
		})
		if a.ActiveCaster != self {
			t.emitCD(a, self, 10, false, nowMS)
		}
		return true
	}
	spd := 720.0
	end := dest
	if slot == 1 {
		spd = 240.0
		end = aimedPoint(start, dest, 360, true)
	}
	dur := self.SetMotion(a, start, end, spd, 8, 3, nowMS)
	self.ForcedUntil.Set(nowMS + dur)
	cast := &mulanCast{
		slot:       slot,
		power:      power,
		generation: self.Generation,
		hits:       make(map[arena.ActorGenKey]bool),
		swingHits:  [3]map[arena.ActorGenKey]bool{make(map[arena.ActorGenKey]bool), make(map[arena.ActorGenKey]bool), make(map[arena.ActorGenKey]bool)},
		dx:         dest.X - start.X,
		dy:         dest.Y - start.Y,
	}
	if target != nil {
		cast.targetID = target.ID
	}
	cast.previous.Set(nowMS)
	cast.end.Set(nowMS + dur)
	a.RegisterDeadline(&cast.previous, &cast.end)
	t.dash = cast
	if slot == 1 {
		cast.end.Set(nowMS + 1500)
		applyBuffIDs(a, self, self, nowMS, 374203)
		for _, tmpl := range mulanEBuffs {
			applyBuffDur(a, self, self, tmpl, 1500, nowMS)
		}
		for _, idx := range []int{1, 2} {
			sIdx := idx
			a.Queue(nowMS+int64(650*idx), func(ar *arena.Arena, dueMS int64) {
				cur, ok := ar.Actor(ownerID)
				if !ok || t.dash != cast || !cur.Alive {
					return
				}
				b := 374232
				if sIdx == 1 {
					b = 374222
				}
				applyBuffIDs(ar, cur, cur, dueMS, b)
				for _, tgt := range areaEnemyTargets(ar, cur, cur.PositionAt(dueMS), 144, dueMS) {
					t.swing(ar, cur, tgt, cast, sIdx, dueMS)
					if ar.Finished() {
						t.endDash(ar, cur, dueMS)
						return
					}
					d := cur.PositionAt(dueMS)
					if cur.Motion != nil {
						d = cur.Motion.Dest
					}
					t.moveTarget(ar, tgt, d, 240, dueMS)
				}
			})
		}
	} else {
		t.rWindow.Clear()
		self.RemoveBuffByTemplate(a, 374406, nowMS)
		t.emitCD(a, self, 10, true, nowMS)
		for _, tmpl := range []int{374412, 374413, 374414, 374431} {
			applyBuffDur(a, self, self, tmpl, 2000, nowMS)
		}
	}
	t.stepDash(a, ownerID, cast, nowMS+min64(20, dur))
	if self.Motion != nil {
		mulanEmitMove(a, self, intPoint(self.Motion.Dest), int16(spd), 3)
	}
	if a.ActiveCaster != self {
		t.emitCD(a, self, slot, false, nowMS)
	}
	return true
}
