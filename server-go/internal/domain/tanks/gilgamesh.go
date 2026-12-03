package tanks

import (
	"github.com/cockroachdb/apd/v3"

	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/combatmath"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/pycompat"
)

var (
	gilgameshSlotOrder  = []int{0, 1, 2, 10}
	gilgameshSlots      = map[int]int{0: 362100, 1: 362201, 2: 362301, 10: 362401}
	gilgameshSpaceBuffs = []int{362302, 362303, 362304, 362305}
)

type gilField struct {
	id         uint32
	pos        geometry.Point
	power      *apd.Decimal
	generation int
	end        arena.Deadline
}

type gilMark struct {
	hits             []arena.Deadline
	targetGeneration int
	version          int
}

type gilSweep struct {
	begin      arena.Deadline
	end        arena.Deadline
	generation int
	direction  geometry.Point
}

// GilgameshBehavior implements tank 10000088 (Gilgamesh).
type GilgameshBehavior struct {
	arena.BaseBehavior
	fields map[uint32]*gilField
	marks  map[int]*gilMark
	sweep  *gilSweep
}

// NewGilgameshBehavior constructs a Gilgamesh tank behavior.
func NewGilgameshBehavior() arena.TankBehavior {
	return &GilgameshBehavior{
		fields: make(map[uint32]*gilField),
		marks:  make(map[int]*gilMark),
	}
}

// HandlesSlot0Cast prevents TankActor.executeCast from falling back to generic physical shots on rejected slot-0 casts.
func (t *GilgameshBehavior) HandlesSlot0Cast() bool { return true }

func (t *GilgameshBehavior) syncCooldownSlots(self *arena.TankActor) {
	if self == nil || self.Cooldowns == nil {
		return
	}
	for _, slot := range gilgameshSlotOrder {
		skillID := gilgameshSlots[slot]
		cs, ok := self.Cooldowns.Get(slot)
		if !ok {
			self.Cooldowns.Set(slot, &arena.CooldownSlot{Slot: slot, SkillID: skillID})
		} else if cs.SkillID == 0 {
			cs.SkillID = skillID
		}
	}
}

// ShiftDeadlines shifts active passive mark hit timestamps during Arena.ShiftAll.
func (t *GilgameshBehavior) ShiftDeadlines(deltaMS int64) {
	for _, mark := range t.marks {
		for i := range mark.hits {
			mark.hits[i].Shift(deltaMS)
		}
	}
}

// CooldownPacket returns the MsgSBattleCooldown (1572) packet for slot.
func (t *GilgameshBehavior) CooldownPacket(_ *arena.Arena, self *arena.TankActor, slot int, _ int64) *arena.Packet {
	skillID, ok := gilgameshSlots[slot]
	if !ok {
		return nil
	}
	pkt := arena.EncodeCooldown(uint32(skillID), uint8(slot), -1, uint64(max64(0, self.CooldownEnd(slot))), 0, uint32(self.ID))
	return &pkt
}

func (t *GilgameshBehavior) emitCD(a *arena.Arena, self *arena.TankActor, slot int) {
	emitCooldownSlot(a, self, gilgameshSlots[slot], slot, -1, self.CooldownEnd(slot), 0, false)
}

func (t *GilgameshBehavior) OnSpawn(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	t.marks = make(map[int]*gilMark)
	t.syncCooldownSlots(self)
	applyBuffIDs(a, self, self, nowMS, 362101, 362102)
}

func (t *GilgameshBehavior) CCImmune(a *arena.Arena, self *arena.TankActor, slow bool, nowMS int64) bool {
	return t.sweep != nil && nowMS < t.sweep.begin.AtMS
}

func (t *GilgameshBehavior) endSweep(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	t.sweep = nil
	for _, tmpl := range gilgameshSpaceBuffs {
		if self.HasBuff(tmpl, nowMS) {
			self.RemoveBuffByTemplate(a, tmpl, nowMS)
		}
	}
}

func (t *GilgameshBehavior) Interrupt(a *arena.Arena, self *arena.TankActor, _ string, nowMS int64) {
	if !self.Alive || (t.sweep != nil && nowMS >= t.sweep.begin.AtMS) {
		t.endSweep(a, self, nowMS)
	}
}

func (t *GilgameshBehavior) Update(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	if t.sweep != nil && nowMS >= t.sweep.begin.AtMS && self.SkillSealed(a, 2, nowMS) {
		t.endSweep(a, self, nowMS)
	}
}

func (t *GilgameshBehavior) OnTargetDeath(a *arena.Arena, self, target *arena.TankActor, nowMS int64) {
	if target != nil {
		delete(t.marks, target.ID)
	}
}

func (t *GilgameshBehavior) hit(a *arena.Arena, self, target *arena.TankActor, raw *apd.Decimal, gen int, periodic bool, nowMS int64) {
	out, _ := self.Damage(a, target, raw, arena.DamageOptions{
		School:   combatmath.SchoolEnergy,
		Periodic: periodic,
	}, nowMS)
	if !out.Applied || out.Result.HPLoss == nil || out.Result.HPLoss.Sign() <= 0 || !target.Alive || !self.Alive || self.Generation != gen {
		return
	}
	mark := t.marks[target.ID]
	valid := mark != nil && mark.targetGeneration == target.Generation && target.HasBuff(362103, nowMS) && target.BuffVersion(362103) == mark.version
	var hits []arena.Deadline
	if valid {
		for _, dl := range mark.hits {
			if dl.Active && dl.AtMS >= nowMS-2000 {
				hits = append(hits, dl)
			}
		}
	}
	var curHit arena.Deadline
	curHit.Set(nowMS)
	hits = append(hits, curHit)
	if len(hits) >= 7 {
		delete(t.marks, target.ID)
		target.RemoveBuffByTemplate(a, 362103, nowMS)
		applyBuffDur(a, self, target, 362107, 2000, nowMS)
		objID := a.AddObject(362403, self.Camp, self.ID, intPoint(target.PositionAt(nowMS)))
		a.Queue(nowMS+500, func(ar *arena.Arena, _ int64) {
			ar.RemoveObject(objID, false)
		})
		return
	}
	applyBuffIDs(a, self, target, nowMS, 362103)
	if target.HasBuff(362103, nowMS) {
		t.marks[target.ID] = &gilMark{
			hits:             hits,
			targetGeneration: target.Generation,
			version:          target.BuffVersion(362103),
		}
	}
}

func (t *GilgameshBehavior) HandleFlight(a *arena.Arena, self *arena.TankActor, proj *arena.FlightProjectile, nowMS int64) bool {
	if proj.SkillTemplate != 362501 {
		return false
	}
	piercingStep(a, self, proj, nowMS, false, 36.0, func(tgt *arena.TankActor) {
		t.hit(a, self, tgt, proj.Raw, proj.SourceGeneration, false, nowMS)
	})
	return true
}

func (t *GilgameshBehavior) stepField(a *arena.Arena, ownerID int, f *gilField, idx int, atMS int64) {
	a.Queue(atMS, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(ownerID)
		if !ok || t.fields[f.id] != f {
			return
		}
		var targets []*arena.TankActor
		for _, tgt := range ar.ActorsInOrder() {
			if tgt.Alive && tgt.Camp != cur.Camp && tgt.IsAreaTargetable(ar, dueMS) {
				targets = append(targets, tgt)
			}
		}
		for _, tgt := range targets {
			if geometry.Dist(f.pos, tgt.PositionAt(dueMS)) > 144 {
				continue
			}
			t.hit(ar, cur, tgt, decMulStr(ar.DecCtx, f.power, "0.6"), f.generation, true, dueMS)
			applyBuffIDs(ar, cur, tgt, dueMS, 362203)
		}
		if idx == 10 {
			delete(t.fields, f.id)
			ar.RemoveObject(f.id, false)
		} else {
			t.stepField(ar, ownerID, f, idx+1, dueMS+300)
		}
	})
}

func (t *GilgameshBehavior) stepWeapon(a *arena.Arena, ownerID int, cast *gilSweep, idx int, atMS int64) {
	a.Queue(atMS, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(ownerID)
		if !ok || t.sweep != cast || !cur.Alive || cur.Generation != cast.generation {
			return
		}
		if cur.SkillSealed(ar, 2, dueMS) {
			t.endSweep(ar, cur, dueMS)
			return
		}
		pos := cur.PositionAt(dueMS)
		dx, dy := cast.direction.X, cast.direction.Y
		offset := -48.0 + 96.0*ar.RNG.Float64()
		start := geometry.Point{X: float64(pycompat.Round(pos.X - dy*offset)), Y: float64(pycompat.Round(pos.Y + dx*offset))}
		dest := geometry.Point{X: float64(pycompat.Round(start.X + dx*840)), Y: float64(pycompat.Round(start.Y + dy*840))}
		cur.Shoot(ar, dest, arena.ShootOptions{
			SkillTemplate: 362501,
			School:        combatmath.SchoolEnergy,
			Raw:           decMulStr(ar.DecCtx, cur.CombatStat(ar, "iEgAtk", dueMS), "0.72"),
			Start:         &start,
			ThroughWalls:  true,
		}, dueMS)
		if idx < 39 {
			t.stepWeapon(ar, ownerID, cast, idx+1, dueMS+100)
		} else {
			t.endSweep(ar, cur, dueMS)
		}
	})
}

func (t *GilgameshBehavior) Cast(a *arena.Arena, self *arena.TankActor, req arena.CastRequest, nowMS int64) bool {
	slot := req.Slot
	skillID, ok := gilgameshSlots[slot]
	if !ok || self.Blocked(a, "attack", nowMS) || self.SkillSealed(a, slot, nowMS) || nowMS < self.CooldownEnd(slot) {
		return false
	}
	start := ptFromInt(req.Start)
	dest := ptFromInt(req.Dest)
	if ((slot == 0 || slot == 2) && start == dest) || (slot == 1 && (!a.Map.Inside(dest) || geometry.Dist(start, dest) > 600)) {
		return false
	}
	baseCD := map[int]int64{0: self.FireIntervalMS(a, nowMS), 1: 8000, 2: 25000, 10: 8000}[slot]
	self.SetCooldown(slot, skillID, nowMS+self.SkillCooldown(a, baseCD, slot))
	switch slot {
	case 0:
		self.Shoot(a, dest, arena.ShootOptions{
			SkillTemplate: 362100,
			School:        combatmath.SchoolEnergy,
			Basic:         true,
			Raw:           self.CombatStat(a, "iEgAtk", nowMS),
			Start:         &start,
		}, nowMS)
	case 1:
		id := a.AddObject(362201, self.Camp, self.ID, intPoint(dest))
		f := &gilField{id: id, pos: dest, power: self.CombatStat(a, "iEgAtk", nowMS), generation: self.Generation}
		f.end.Set(nowMS + 3000)
		a.RegisterDeadline(&f.end)
		t.fields[id] = f
		t.stepField(a, self.ID, f, 1, nowMS+300)
		emitSkillScene(a, self, 362201, start, dest, 0)
	case 2:
		d := geometry.Dist(start, dest)
		cast := &gilSweep{
			generation: self.Generation,
			direction:  geometry.Point{X: (dest.X - start.X) / d, Y: (dest.Y - start.Y) / d},
		}
		cast.begin.Set(nowMS + 300)
		cast.end.Set(nowMS + 4300)
		a.RegisterDeadline(&cast.begin, &cast.end)
		t.sweep = cast
		t.stepWeapon(a, self.ID, cast, 0, nowMS+400)
		emitSkillReadyScene(a, self, 362301, start, dest, 0)
		applyBuffIDs(a, self, self, nowMS, gilgameshSpaceBuffs...)
	case 10:
		emitSkillScene(a, self, 362401, start, start, 0)
		applyBuffIDs(a, self, self, nowMS, 362401, 362403)
		self.AddBuffShield(a, 362402, decMulStr(a.DecCtx, self.MaxHP, "0.2"), self, -1, false, nowMS)
	}
	if a.ActiveCaster != self {
		t.emitCD(a, self, slot)
	}
	return true
}
