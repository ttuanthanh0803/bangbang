package tanks

import (
	"github.com/cockroachdb/apd/v3"

	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/combatmath"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/pycompat"
)

var phoenixSlots = map[int]int{0: 334010, 1: 334021, 2: 334031, 10: 334041}

type phoenixDash struct {
	previous      arena.Deadline
	end           arena.Deadline
	power         *apd.Decimal
	hits          map[arena.ActorGenKey]bool
	second        bool
	recastGranted bool
}

type phoenixEgg struct {
	id    uint32
	pos   geometry.Point
	power *apd.Decimal
	end   arena.Deadline
}

type phoenixBurn struct {
	targetID         int
	targetGeneration int
	end              arena.Deadline
	version          int
}

type phoenixTrail struct {
	id    uint32
	pos   geometry.Point
	power *apd.Decimal
	end   arena.Deadline
}

// PhoenixBehavior implements tank 10000059 (Phoenix).
type PhoenixBehavior struct {
	arena.BaseBehavior
	borrowed     bool
	dash         *phoenixDash
	egg          *phoenixEgg
	eSecondUntil arena.Deadline
	burns        map[arena.ActorGenKey]*phoenixBurn
	trails       map[uint32]*phoenixTrail
	trailHits    map[arena.ActorGenKey]*arena.Deadline
}

// NewPhoenixBehavior constructs a Phoenix tank behavior.
func NewPhoenixBehavior() arena.TankBehavior {
	return &PhoenixBehavior{
		burns:     make(map[arena.ActorGenKey]*phoenixBurn),
		trails:    make(map[uint32]*phoenixTrail),
		trailHits: make(map[arena.ActorGenKey]*arena.Deadline),
	}
}

func (t *PhoenixBehavior) HandlesSlot0Cast() bool {
	return true
}

// SetBorrowedMode isolates Kakashi's borrowed E from Phoenix's passive burn and direct slot-1 CD packets.
func (t *PhoenixBehavior) SetBorrowedMode(borrowed bool) {
	t.borrowed = borrowed
}

// ShiftDeadlines shifts active trail deadlines, trail hit throttles, and borrowed recast windows on Arena.ShiftAll.
// Fields registered via a.RegisterDeadline (eSecondUntil when not borrowed, dash, egg, burns) are shifted by Arena.Deadlines.
func (t *PhoenixBehavior) ShiftDeadlines(deltaMS int64) {
	if deltaMS == 0 {
		return
	}
	if t.borrowed {
		t.eSecondUntil.Shift(deltaMS)
	}
	for _, tr := range t.trails {
		if tr != nil {
			tr.end.Shift(deltaMS)
		}
	}
	for _, hit := range t.trailHits {
		if hit != nil {
			hit.Shift(deltaMS)
		}
	}
}

func (t *PhoenixBehavior) Init(a *arena.Arena, self *arena.TankActor) {
	if t.borrowed {
		return
	}
	a.RegisterDeadline(&t.eSecondUntil)
}

func (t *PhoenixBehavior) CooldownPacket(_ *arena.Arena, self *arena.TankActor, slot int, nowMS int64) *arena.Packet {
	skill, ok := phoenixSlots[slot]
	if !ok {
		return nil
	}
	end := self.CooldownEnd(slot)
	if slot == 1 && t.eSecondUntil.Active && t.eSecondUntil.AtMS > nowMS {
		skill = 334023
		end = 0
	}
	pkt := arena.EncodeCooldown(uint32(skill), uint8(slot), -1, uint64(max64(0, end)), 0, uint32(self.ID))
	return &pkt
}

func (t *PhoenixBehavior) emitCD(a *arena.Arena, self *arena.TankActor, slot int, changed bool, nowMS int64) {
	if t.borrowed {
		return
	}
	if a.ActiveCaster == self && !changed && a.CurrentSlot == slot && a.DamageContextID != 0 {
		return
	}
	second := slot == 1 && t.eSecondUntil.Active && t.eSecondUntil.AtMS > nowMS
	skill := phoenixSlots[slot]
	end := self.CooldownEnd(slot)
	if second {
		skill = 334023
		end = 0
	}
	emitCooldownSlot(a, self, skill, slot, -1, end, 0, changed)
}

func (t *PhoenixBehavior) OnSpawn(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	if t.borrowed {
		return
	}
	a.RegisterDeadline(&t.eSecondUntil)
	if self.Cooldowns != nil {
		for _, s := range []int{0, 1, 2, 10} {
			sk := phoenixSlots[s]
			cs, ok := self.Cooldowns.Get(s)
			if !ok {
				self.Cooldowns.Set(s, &arena.CooldownSlot{Slot: s, SkillID: sk})
			} else if cs.SkillID == 0 {
				cs.SkillID = sk
			}
		}
	}
	applyBuffIDs(a, self, self, nowMS, 334101)
	t.emitCD(a, self, 1, true, nowMS)
}

func (t *PhoenixBehavior) SpeedOverride(a *arena.Arena, self *arena.TankActor, nowMS int64) (float64, bool) {
	if t.egg != nil || t.dash != nil {
		return 0, true
	}
	return 0, false
}

func (t *PhoenixBehavior) Blocked(a *arena.Arena, self *arena.TankActor, action string, nowMS int64) bool {
	if action == "skill:2" {
		return t.egg != nil || t.BaseBehavior.Blocked(a, self, action, nowMS)
	}
	return t.egg != nil || t.dash != nil || t.BaseBehavior.Blocked(a, self, action, nowMS)
}

func (t *PhoenixBehavior) burn(a *arena.Arena, self, target *arena.TankActor, nowMS int64) {
	if t.borrowed || !target.Alive || (target.Behavior != nil && target.Behavior.RejectBuff(a, target, arena.BuffSpec{TemplateID: 334111, EffectType: 201, SourceID: self.ID}, nowMS)) {
		return
	}
	key := arena.ActorGenKey{ID: target.ID, Generation: target.Generation}
	mark := t.burns[key]
	fresh := mark == nil || mark.end.AtMS < nowMS || target.BuffVersion(334111) != mark.version
	applyBuffIDs(a, self, target, nowMS, 334111, 334112)
	if !target.HasBuff(334111, nowMS) {
		return
	}
	if fresh {
		mark = &phoenixBurn{
			targetID:         target.ID,
			targetGeneration: target.Generation,
			version:          target.BuffVersion(334111),
		}
		mark.end.Set(nowMS + 2000)
		a.RegisterDeadline(&mark.end)
		t.burns[key] = mark
		t.stepBurn(a, self.ID, mark, nowMS+1000)
	} else {
		mark.end.Set(nowMS + 2000)
		mark.version = target.BuffVersion(334111)
	}
}

func (t *PhoenixBehavior) stepBurn(a *arena.Arena, ownerID int, mark *phoenixBurn, atMS int64) {
	a.Queue(atMS, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(ownerID)
		if !ok {
			return
		}
		tgt, okT := ar.Actor(mark.targetID)
		if !okT || !tgt.Alive || tgt.Generation != mark.targetGeneration || tgt.BuffVersion(334111) != mark.version {
			return
		}
		_, _ = cur.Damage(ar, tgt, decMulStr(ar.DecCtx, tgt.MaxHP, "0.03"), arena.DamageOptions{
			School:   combatmath.SchoolEnergy,
			SkillID:  334111,
			Periodic: true,
		}, dueMS)
		if dueMS+1000 <= mark.end.AtMS {
			t.stepBurn(ar, ownerID, mark, dueMS+1000)
		}
	})
}

func (t *PhoenixBehavior) hurt(a *arena.Arena, self, target *arena.TankActor, raw *apd.Decimal, periodic bool, nowMS int64) {
	_, _ = self.Damage(a, target, raw, arena.DamageOptions{
		School:   combatmath.SchoolEnergy,
		Periodic: periodic,
	}, nowMS)
	if target.Alive {
		t.burn(a, self, target, nowMS)
	}
}

func (t *PhoenixBehavior) endDash(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	if t.dash == nil {
		return
	}
	t.dash = nil
	self.Position = intPoint(self.PositionAt(nowMS))
	self.Motion = nil
	self.ForcedUntil.Set(nowMS)
	a.QueueSceneUpdate().Moves = append(a.QueueSceneUpdate().Moves, arena.MoveEvent{
		Owner:     uint32(self.ID),
		X:         int16(self.Position.X),
		Y:         int16(self.Position.Y),
		Speed:     0,
		Direction: 8,
		Kind:      5,
	})
	removeBuffIDs(a, self, nowMS, 334210, 334211, 334212, 334252, 334261)
	self.SyncSpeed(a, nowMS)
}

func (t *PhoenixBehavior) endEgg(a *arena.Arena, self *arena.TankActor, success bool, nowMS int64) {
	cast := t.egg
	t.egg = nil
	if cast == nil {
		return
	}
	a.RemoveObject(cast.id, false)
	removeBuffIDs(a, self, nowMS, 334301, 334303, 334304, 334305, 334307)
	if success && self.Alive {
		_, _ = self.RestoreHP(a, decMulStr(a.DecCtx, self.MaxHP, "5"), self, nowMS)
		applyBuffIDs(a, self, self, nowMS, 334333)
		self.SetCooldown(1, 334021, nowMS)
		self.SetCooldown(10, 334041, nowMS)
		t.emitCD(a, self, 1, false, nowMS)
		t.emitCD(a, self, 10, false, nowMS)
		for _, tgt := range a.ActorsInOrder() {
			if tgt.Alive && tgt.Camp != self.Camp && geometry.Dist(cast.pos, tgt.PositionAt(nowMS)) <= 288 {
				applyBuffIDs(a, self, tgt, nowMS, 334332)
			}
		}
	} else {
		applyBuffIDs(a, self, self, nowMS, 334321)
	}
	self.SyncSpeed(a, nowMS)
}

func (t *PhoenixBehavior) OnShieldBreak(a *arena.Arena, self *arena.TankActor, shieldID string, nowMS int64) {
	if shieldID == "334304" {
		t.endEgg(a, self, false, nowMS)
	}
}

func (t *PhoenixBehavior) Interrupt(a *arena.Arena, self *arena.TankActor, _ string, nowMS int64) {
	t.endDash(a, self, nowMS)
	if !self.Alive {
		t.endEgg(a, self, false, nowMS)
		t.eSecondUntil.Clear()
	}
}

func (t *PhoenixBehavior) Update(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	if t.eSecondUntil.Active && nowMS >= t.eSecondUntil.AtMS {
		t.eSecondUntil.Clear()
		removeBuffIDs(a, self, nowMS, 334232)
		t.emitCD(a, self, 1, true, nowMS)
		t.emitCD(a, self, 1, false, nowMS)
	}
	for key, hit := range t.trailHits {
		if hit == nil || !hit.Active || hit.AtMS <= nowMS {
			delete(t.trailHits, key)
		}
	}
}

func (t *PhoenixBehavior) Cast(a *arena.Arena, self *arena.TankActor, req arena.CastRequest, nowMS int64) bool {
	slot := req.Slot
	skillID, ok := phoenixSlots[slot]
	if !ok || !self.Alive || self.SkillSealed(a, slot, nowMS) || t.egg != nil {
		return false
	}
	if slot != 2 && self.Blocked(a, "attack", nowMS) {
		return false
	}
	second := slot == 1 && t.eSecondUntil.Active && t.eSecondUntil.AtMS > nowMS
	if !second && nowMS < self.CooldownEnd(slot) {
		return false
	}
	start := ptFromInt(req.Start)
	dest := ptFromInt(req.Dest)
	if (slot == 0 || slot == 1) && (!a.Map.Inside(dest) || dest == start) {
		return false
	}
	power := self.CombatStat(a, "iEgAtk", nowMS)
	if !second {
		baseCD := map[int]int64{0: self.FireIntervalMS(a, nowMS), 1: 6000, 2: 25000, 10: 8000}[slot]
		self.SetCooldown(slot, skillID, nowMS+self.SkillCooldown(a, baseCD, slot))
	}
	if slot == 0 {
		self.Shoot(a, dest, arena.ShootOptions{
			SkillTemplate: 334010,
			School:        combatmath.SchoolEnergy,
			Basic:         true,
			Raw:           power,
			Start:         &start,
		}, nowMS)
		t.emitCD(a, self, 0, false, nowMS)
		return true
	}
	ownerID := self.ID
	switch slot {
	case 1:
		if second {
			t.eSecondUntil.Clear()
			removeBuffIDs(a, self, nowMS, 334232)
			t.emitCD(a, self, 1, true, nowMS)
		}
		d := geometry.Dist(start, dest)
		dashDest := geometry.PointAt(start, dest, 432.0/d)
		origin := ptFromInt(self.PrepareDisplacement(a, nowMS, false, false))
		dur := self.SetMotion(a, origin, dashDest, 600, 8, 3, nowMS)
		self.ForcedUntil.Set(nowMS + dur)
		dash := &phoenixDash{
			power:  power,
			hits:   make(map[arena.ActorGenKey]bool),
			second: second,
		}
		dash.previous.Set(nowMS)
		dash.end.Set(nowMS + dur)
		a.RegisterDeadline(&dash.previous, &dash.end)
		t.dash = dash
		for offset := int64(144); offset <= dur; offset += 144 {
			a.Queue(nowMS+offset, func(ar *arena.Arena, dueMS int64) {
				cur, ok := ar.Actor(ownerID)
				if !ok || t.dash != dash || !cur.Alive {
					return
				}
				pos := cur.PositionAt(dueMS)
				id := ar.AddObject(334241, cur.Camp, cur.ID, intPoint(pos))
				emitSkillScene(ar, cur, 334022, pos, pos, cur.ID)
				tr := &phoenixTrail{id: id, pos: pos, power: dash.power}
				tr.end.Set(dueMS + 3000)
				if t.trails == nil {
					t.trails = make(map[uint32]*phoenixTrail)
				}
				t.trails[id] = tr
				t.stepTrail(ar, ownerID, tr, dueMS+1000)
			})
		}
		t.stepDash(a, ownerID, dash, nowMS+min64(20, dur))
		tmpl2 := 334211
		sSkill := 334021
		if second {
			tmpl2 = 334261
			sSkill = 334023
		}
		for _, tmpl := range []int{334210, tmpl2, 334212, 334252} {
			applyBuffDur(a, self, self, tmpl, dur, nowMS)
		}
		if self.Motion != nil {
			emitSkillScene(a, self, sSkill, start, self.Motion.Dest, 0)
			destInt := intPoint(self.Motion.Dest)
			a.QueueSceneUpdate().Moves = append(a.QueueSceneUpdate().Moves, arena.MoveEvent{
				Owner:     uint32(self.ID),
				X:         int16(destInt.X),
				Y:         int16(destInt.Y),
				Speed:     600,
				Direction: 8,
				Kind:      3,
			})
		}
	case 10:
		emitSkillScene(a, self, 334041, start, start, self.ID)
		for _, tgt := range a.ActorsInOrder() {
			if tgt.Alive && tgt.Camp != self.Camp && geometry.Dist(start, tgt.PositionAt(nowMS)) <= 192 {
				t.hurt(a, self, tgt, decMulStr(a.DecCtx, power, "2.14"), false, nowMS)
				applyBuffIDs(a, self, tgt, nowMS, 334411, 334412)
			}
		}
	case 2:
		t.endDash(a, self, nowMS)
		applyBuffIDs(a, self, self, nowMS, 334301)
		newHP := decSub(a.DecCtx, self.HP, decMulStr(a.DecCtx, self.MaxHP, "0.5"))
		one := pycompat.DecimalFromInt(1)
		if newHP.Cmp(one) < 0 {
			newHP = one
		}
		self.CommitHP(a, newHP, self, false, nowMS)
		id := a.AddObject(334306, self.Camp, self.ID, intPoint(start))
		egg := &phoenixEgg{id: id, pos: start, power: power}
		egg.end.Set(nowMS + 2500)
		a.RegisterDeadline(&egg.end)
		t.egg = egg
		for idx := 1; idx <= 5; idx++ {
			eggIdx := idx
			a.Queue(nowMS+int64(idx)*500, func(ar *arena.Arena, dueMS int64) {
				cur, ok := ar.Actor(ownerID)
				if !ok || t.egg != egg || !cur.Alive {
					return
				}
				for _, tgt := range ar.ActorsInOrder() {
					if tgt.Alive && tgt.Camp != cur.Camp && geometry.Dist(egg.pos, tgt.PositionAt(dueMS)) <= 288 {
						t.hurt(ar, cur, tgt, decMulStr(ar.DecCtx, egg.power, "0.88"), true, dueMS)
						applyBuffIDs(ar, cur, tgt, dueMS, 334312, 334313)
					}
				}
				if eggIdx == 5 {
					survived := false
					for _, s := range cur.Shields {
						if s.ShieldID == "334304" && s.Remaining.Sign() > 0 {
							survived = true
							break
						}
					}
					t.endEgg(ar, cur, survived, dueMS)
				}
			})
		}
		applyBuffIDs(a, self, self, nowMS, 334303, 334305, 334307)
		self.AddBuffShield(a, 334304, decMulStr(a.DecCtx, self.MaxHP, "0.5"), self, 2500, true, nowMS)
		emitSkillScene(a, self, 334031, start, start, self.ID)
	}
	t.emitCD(a, self, slot, false, nowMS)
	self.SyncSpeed(a, nowMS)
	return true
}

func (t *PhoenixBehavior) stepDash(a *arena.Arena, ownerID int, dash *phoenixDash, atMS int64) {
	a.Queue(atMS, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(ownerID)
		if !ok || t.dash != dash || !cur.Alive {
			return
		}
		if cur.Motion == nil {
			t.endDash(ar, cur, dueMS)
			return
		}
		start := cur.PositionAt(dash.previous.AtMS)
		end := cur.PositionAt(dueMS)
		for _, tgt := range ar.ActorsInOrder() {
			if !tgt.Alive || tgt.Camp == cur.Camp {
				continue
			}
			key := arena.ActorGenKey{ID: tgt.ID, Generation: tgt.Generation}
			if dash.hits[key] || tgt.IsUntargetable(ar, dueMS) {
				continue
			}
			if _, okC := arena.ActorContact(start, end, tgt, dash.previous.AtMS, dueMS, 60.0); okC {
				dash.hits[key] = true
				t.hurt(ar, cur, tgt, decMulStr(ar.DecCtx, dash.power, "1.38"), false, dueMS)
				if !dash.second && !dash.recastGranted {
					dash.recastGranted = true
					t.eSecondUntil.Set(dueMS + 3000)
					applyBuffIDs(ar, cur, cur, dueMS, 334232)
					t.emitCD(ar, cur, 1, true, dueMS)
					t.emitCD(ar, cur, 1, false, dueMS)
				}
			}
		}
		if dueMS >= dash.end.AtMS {
			t.endDash(ar, cur, dueMS)
			return
		}
		dash.previous.Set(dueMS)
		t.stepDash(ar, ownerID, dash, min64(dueMS+20, dash.end.AtMS))
	})
}

func (t *PhoenixBehavior) stepTrail(a *arena.Arena, ownerID int, tr *phoenixTrail, atMS int64) {
	a.Queue(atMS, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(ownerID)
		if !ok {
			delete(t.trails, tr.id)
			ar.RemoveObject(tr.id, false)
			return
		}
		for _, tgt := range ar.ActorsInOrder() {
			if !tgt.Alive || tgt.Camp == cur.Camp || geometry.Dist(tr.pos, tgt.PositionAt(dueMS)) > 72 {
				continue
			}
			key := arena.ActorGenKey{ID: tgt.ID, Generation: tgt.Generation}
			if hit := t.trailHits[key]; hit != nil && hit.Active && hit.AtMS > dueMS {
				continue
			}
			if t.trailHits == nil {
				t.trailHits = make(map[arena.ActorGenKey]*arena.Deadline)
			}
			dl := t.trailHits[key]
			if dl == nil {
				dl = &arena.Deadline{}
				t.trailHits[key] = dl
			}
			dl.Set(dueMS + 1000)
			applyBuffIDs(ar, cur, tgt, dueMS, 334251)
			t.hurt(ar, cur, tgt, decMulStr(ar.DecCtx, tr.power, "0.91"), true, dueMS)
		}
		if dueMS < tr.end.AtMS {
			t.stepTrail(ar, ownerID, tr, dueMS+1000)
		} else {
			delete(t.trails, tr.id)
			ar.RemoveObject(tr.id, false)
		}
	})
}
