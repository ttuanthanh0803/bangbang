package tanks

import (
	"math"

	"github.com/cockroachdb/apd/v3"

	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/combatmath"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/pycompat"
)

var sontinhSlots = map[int]int{0: 326100, 1: 326201, 2: 326301, 10: 326401}
var sontinhRage = []int{326201, 326202, 326203, 326204, 326205}
var sontinhFormBuffs = []int{326301, 326304, 326305, 326306, 326307, 326308, 326309, 326310, 326316, 326321, 326322}

type sontinhReady struct {
	slot       int
	dest       geometry.Point
	power      *apd.Decimal
	generation int
}

type sontinhForm struct {
	phase      string
	savedHP    *apd.Decimal
	generation int
}

type sontinhCurse struct {
	targetID         int
	targetGeneration int
	power            *apd.Decimal
	generation       int
	token            uint64
	version          int
}

// SonTinhBehavior implements tank 10000051 (Son Tinh).
type SonTinhBehavior struct {
	arena.BaseBehavior
	ready     *sontinhReady
	form      *sontinhForm
	formEnd   arena.Deadline
	rageUntil arena.Deadline
	curses    map[uint64]*sontinhCurse
}

// NewSonTinhBehavior constructs a SonTinh tank behavior.
func NewSonTinhBehavior() arena.TankBehavior {
	return &SonTinhBehavior{
		curses: make(map[uint64]*sontinhCurse),
	}
}

func (t *SonTinhBehavior) HandlesSlot0Cast() bool { return true }

func (t *SonTinhBehavior) IsReady() bool { return t.ready != nil }

// CooldownPacket returns the active cooldown packet for slot, overriding slot 0
// with 326331 during active form and slot 2 with 326371 while in form.
func (t *SonTinhBehavior) CooldownPacket(_ *arena.Arena, self *arena.TankActor, slot int, _ int64) *arena.Packet {
	baseSkill, ok := sontinhSlots[slot]
	if !ok {
		return nil
	}
	active := t.form != nil && t.form.phase == "active"
	skill := baseSkill
	if slot == 0 && active {
		skill = 326331
	} else if slot == 2 && t.form != nil {
		skill = 326371
	}
	pkt := arena.EncodeCooldown(uint32(skill), uint8(slot), -1, uint64(self.CooldownEnd(slot)), 0, uint32(self.ID))
	return &pkt
}

func (t *SonTinhBehavior) emitCD(a *arena.Arena, self *arena.TankActor, slot int, changed bool) {
	if a.ActiveCaster == self && !changed && slot == a.CurrentSlot && a.DamageContextID != 0 {
		return
	}
	active := t.form != nil && t.form.phase == "active"
	skill := sontinhSlots[slot]
	if slot == 0 && active {
		skill = 326331
	} else if slot == 2 && t.form != nil {
		skill = 326371
	}
	emitCooldownSlot(a, self, skill, slot, -1, self.CooldownEnd(slot), 0, changed)
}

func (t *SonTinhBehavior) emitSlots(a *arena.Arena, self *arena.TankActor) {
	for _, slot := range []int{0, 2} {
		t.emitCD(a, self, slot, true)
		t.emitCD(a, self, slot, false)
	}
}

func (t *SonTinhBehavior) OnSpawn(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	a.RegisterDeadline(&t.formEnd, &t.rageUntil)
	if self.Cooldowns != nil {
		for _, s := range []int{0, 1, 2, 10} {
			sk := sontinhSlots[s]
			cs, ok := self.Cooldowns.Get(s)
			if !ok {
				self.Cooldowns.Set(s, &arena.CooldownSlot{Slot: s, SkillID: sk})
			} else if cs.SkillID == 0 {
				cs.SkillID = sk
			}
		}
	}
	applyBuffIDs(a, self, self, nowMS, 326101)
}

func (t *SonTinhBehavior) Blocked(a *arena.Arena, self *arena.TankActor, action string, nowMS int64) bool {
	return t.BaseBehavior.Blocked(a, self, action, nowMS) || t.ready != nil || (t.form != nil && t.form.phase == "gathering")
}

func (t *SonTinhBehavior) SpeedOverride(a *arena.Arena, self *arena.TankActor, nowMS int64) (float64, bool) {
	if t.ready != nil || (t.form != nil && t.form.phase == "gathering") {
		return 0, true
	}
	return 0, false
}

func (t *SonTinhBehavior) endRage(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	if !t.rageUntil.Active {
		return
	}
	t.rageUntil.Clear()
	self.SetCooldown(1, 326201, nowMS+self.SkillCooldown(a, 8000, 1))
	removeBuffIDs(a, self, nowMS, sontinhRage...)
	applyBuffIDs(a, self, self, nowMS, 326211)
	t.emitCD(a, self, 1, false)
}

func (t *SonTinhBehavior) Interrupt(a *arena.Arena, self *arena.TankActor, _ string, nowMS int64) {
	if !self.Alive {
		t.endRage(a, self, nowMS)
	}
	if t.ready == nil {
		return
	}
	ready := t.ready
	t.ready = nil
	skill := 326331
	if ready.slot == 2 {
		skill = 326301
		self.SetCooldown(2, 326301, nowMS+self.SkillCooldown(a, 30000, 2))
	}
	a.EmitPacket(arena.EncodeInterrupt(uint32(self.ID), uint32(skill)))
	t.emitCD(a, self, ready.slot, false)
}

func (t *SonTinhBehavior) IsUntargetable(a *arena.Arena, self *arena.TankActor, nowMS int64) bool {
	return t.form != nil && t.form.phase == "gathering"
}

func (t *SonTinhBehavior) endForm(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	form := t.form
	t.form = nil
	t.formEnd.Clear()
	if form == nil {
		return
	}
	pos := self.PrepareDisplacement(a, nowMS, false, false)
	self.DeathFloor = 0
	self.Position = pos
	self.Motion = nil
	self.ForcedUntil.Set(nowMS)
	self.SetCooldown(2, 326301, nowMS+self.SkillCooldown(a, 30000, 2))
	a.EmitPacket(arena.EncodeStopMove(a.SceneID, uint32(self.ID), int16(pos.X), int16(pos.Y)))
	removeBuffIDs(a, self, nowMS, sontinhFormBuffs...)
	self.CommitHP(a, form.savedHP, self, false, nowMS)
	t.emitSlots(a, self)
	applyBuffIDs(a, self, self, nowMS, 326341, 326343, 326344)
	self.SyncSpeed(a, nowMS)
}

func (t *SonTinhBehavior) OnBeforeCommitHP(a *arena.Arena, self *arena.TankActor, hp *apd.Decimal, nowMS int64) (*apd.Decimal, bool) {
	if t.form != nil && t.form.phase == "active" && hp.Sign() <= 0 {
		t.endForm(a, self, nowMS)
		return self.HP, true
	}
	return hp, false
}

func (t *SonTinhBehavior) OnDeath(a *arena.Arena, self, killer *arena.TankActor, nowMS int64) {
	t.ready = nil
}

func (t *SonTinhBehavior) OnTargetDeath(a *arena.Arena, self, target *arena.TankActor, nowMS int64) {
	for tok, c := range t.curses {
		if c.targetID == target.ID {
			delete(t.curses, tok)
		}
	}
}

func (t *SonTinhBehavior) fire(a *arena.Arena, self *arena.TankActor, start, dest geometry.Point, power *apd.Decimal, nowMS int64) {
	stone := t.form != nil && t.form.phase == "active"
	tmpl := 326100
	raw := decMulStr(a.DecCtx, power, "1.5")
	if stone {
		tmpl = 326331
		raw = power
	}
	rage := t.rageUntil.Active && t.rageUntil.AtMS > nowMS
	ls := pycompat.MustDecimal("0.25")
	var shared map[arena.ActorGenKey]struct{}
	angles := []float64{0}
	if rage {
		ls = pycompat.MustDecimal("0.5")
		shared = make(map[arena.ActorGenKey]struct{})
		angles = []float64{0, -15, 15}
	}
	for _, off := range angles {
		aim := angleStepDest(start, dest, off, 600)
		self.Shoot(a, aim, arena.ShootOptions{
			SkillTemplate:   tmpl,
			School:          combatmath.SchoolPhysical,
			Basic:           true,
			Raw:             raw,
			Start:           &start,
			Power:           power,
			SpeedMultiplier: 1.5,
			Lifesteal:       ls,
			SharedHits:      shared,
		}, nowMS)
	}
}

func (t *SonTinhBehavior) hitTarget(a *arena.Arena, self, target *arena.TankActor, proj *arena.FlightProjectile, nowMS int64) {
	if !target.Alive {
		return
	}
	if proj.SharedHits != nil {
		key := arena.ActorGenKey{ID: target.ID, Generation: target.Generation}
		if _, hit := proj.SharedHits[key]; hit {
			return
		}
		proj.SharedHits[key] = struct{}{}
	} else {
		if proj.HasHit(target.ID) {
			return
		}
		proj.RecordHit(target.ID)
	}
	var ls *apd.Decimal
	if proj.SourceGeneration == self.Generation {
		ls = proj.Lifesteal
	}
	_, _ = self.Damage(a, target, proj.Raw, arena.DamageOptions{
		School:           combatmath.SchoolPhysical,
		SkillID:          proj.SkillTemplate,
		Basic:            true,
		BulletID:         proj.ID,
		Reflected:        proj.Reflected,
		IgnoreArmor:      proj.SkillTemplate == 326331,
		Lifesteal:        ls,
		AttackerAP:       proj.AttackerAP,
		SourceGeneration: proj.SourceGeneration,
		HasSourceGen:     true,
	}, nowMS)
	if target.Alive {
		bonus := decMulStr(a.DecCtx, decSub(a.DecCtx, target.MaxHP, target.HP), "0.03")
		_, _ = self.Damage(a, target, bonus, arena.DamageOptions{
			School:           combatmath.SchoolPhysical,
			SkillID:          proj.SkillTemplate,
			Basic:            true,
			BulletID:         proj.ID,
			Reflected:        proj.Reflected,
			IgnoreArmor:      true,
			Lifesteal:        ls,
			AttackerAP:       proj.AttackerAP,
			SourceGeneration: proj.SourceGeneration,
			HasSourceGen:     true,
		}, nowMS)
		applyBuffIDs(a, self, target, nowMS, 326112)
		if proj.SkillTemplate == 326331 {
			applyBuffIDs(a, self, target, nowMS, 326332)
		}
	}
}

func (t *SonTinhBehavior) HandleFlight(a *arena.Arena, self *arena.TankActor, proj *arena.FlightProjectile, nowMS int64) bool {
	if proj.SkillTemplate != 326100 && proj.SkillTemplate != 326331 {
		return false
	}
	total := float64(max64(1, proj.Finish.AtMS-proj.Begin.AtMS))
	start := geometry.PointAt(proj.Start, proj.End, float64(proj.Previous.AtMS-proj.Begin.AtMS)/total)
	end := geometry.PointAt(proj.Start, proj.End, math.Min(1.0, float64(nowMS-proj.Begin.AtMS)/total))
	if a.CheckAbsorbed(self, proj, start, end, proj.Previous.AtMS, nowMS) {
		a.UnregisterProjectile(proj.ID)
		a.QueueSceneUpdate().ExpiredBullets = append(a.QueueSceneUpdate().ExpiredBullets, proj.ID)
		return true
	}
	var best *arena.TankActor
	bestF := math.Inf(1)
	for _, tgt := range a.ActorsInOrder() {
		if !tgt.Alive || tgt.Camp == self.Camp {
			continue
		}
		if f, ok := arena.ActorContact(start, end, tgt, proj.Previous.AtMS, nowMS, geometry.TankContactRadius); ok {
			if best == nil || f < bestF || (f == bestF && tgt.ID < best.ID) {
				bestF = f
				best = tgt
			}
		}
	}
	wallFrac, hasWall := a.Map.WallContact(start, end, 0, nil, false)
	if best != nil && (!hasWall || bestF < wallFrac) {
		if self.ProjectileBlockedInArena(a, best, proj.Basic, nowMS) {
			a.UnregisterProjectile(proj.ID)
			a.QueueSceneUpdate().ExpiredBullets = append(a.QueueSceneUpdate().ExpiredBullets, proj.ID)
			return true
		}
		targets := []*arena.TankActor{best}
		if proj.SkillTemplate == 326331 {
			targets = nil
			bPos := best.PositionAt(nowMS)
			for _, cand := range a.ActorsInOrder() {
				if cand.Alive && cand.Camp != self.Camp && geometry.Dist(cand.PositionAt(nowMS), bPos) <= 120 {
					targets = append(targets, cand)
				}
			}
		}
		for _, v := range targets {
			t.hitTarget(a, self, v, proj, nowMS)
		}
		a.UnregisterProjectile(proj.ID)
		a.QueueSceneUpdate().BlownBullets = append(a.QueueSceneUpdate().BlownBullets, proj.ID)
		return true
	}
	if hasWall || nowMS >= proj.Finish.AtMS {
		a.UnregisterProjectile(proj.ID)
		if hasWall {
			a.QueueSceneUpdate().BlownBullets = append(a.QueueSceneUpdate().BlownBullets, proj.ID)
		} else {
			a.QueueSceneUpdate().ExpiredBullets = append(a.QueueSceneUpdate().ExpiredBullets, proj.ID)
		}
		return true
	}
	proj.Previous.Set(nowMS)
	ownerID := self.ID
	a.Queue(min64(nowMS+20, proj.Finish.AtMS), func(ar *arena.Arena, dueMS int64) {
		if owner, ok := ar.Actor(ownerID); ok {
			owner.FlightStep(ar, proj, dueMS)
		} else {
			ar.UnregisterProjectile(proj.ID)
		}
	})
	return true
}

func (t *SonTinhBehavior) Cast(a *arena.Arena, self *arena.TankActor, req arena.CastRequest, nowMS int64) bool {
	slot := req.Slot
	_, ok := sontinhSlots[slot]
	if !ok || self.Blocked(a, "attack", nowMS) || self.SkillSealed(a, slot, nowMS) || nowMS < self.CooldownEnd(slot) {
		return false
	}
	ownerID := self.ID
	if slot == 1 {
		if t.rageUntil.Active {
			return false
		}
		t.rageUntil.Set(nowMS + 4000)
		gen := self.Generation
		a.Queue(nowMS+4000, func(ar *arena.Arena, dueMS int64) {
			cur, ok := ar.Actor(ownerID)
			if ok && cur.Generation == gen && t.rageUntil.Active && t.rageUntil.AtMS == dueMS {
				t.endRage(ar, cur, dueMS)
			}
		})
		applyBuffIDs(a, self, self, nowMS, sontinhRage...)
		return true
	}
	start := ptFromInt(req.Start)
	dest := ptFromInt(req.Dest)
	if !a.Map.Inside(dest) || start == dest {
		return false
	}
	power := self.CombatStat(a, "iAttack", nowMS)
	if slot == 0 {
		self.SetCooldown(0, 326100, nowMS+self.FireIntervalMS(a, nowMS))
		if t.form == nil {
			t.fire(a, self, start, dest, power, nowMS)
			return true
		}
		ready := &sontinhReady{slot: 0, dest: dest, power: power, generation: self.Generation}
		t.ready = ready
		a.Queue(nowMS+100, func(ar *arena.Arena, dueMS int64) {
			cur, ok := ar.Actor(ownerID)
			if ok && t.ready == ready && cur.Alive && cur.Generation == ready.generation {
				t.ready = nil
				t.fire(ar, cur, cur.PositionAt(dueMS), ready.dest, ready.power, dueMS)
			}
		})
		id := a.AddObject(326351, self.Camp, self.ID, intPoint(dest))
		a.Queue(nowMS+500, func(ar *arena.Arena, dueMS int64) {
			ar.RemoveObject(id, false)
		})
		emitSkillReadyScene(a, self, 326331, start, dest, 0)
		self.SyncSpeed(a, nowMS)
		return true
	}
	if slot == 2 && t.form != nil {
		return false
	}
	dest = clampDistDest(start, dest, 480)
	if slot == 2 {
		bDest := ptFromInt(self.BlinkDestination(a, start, dest, nowMS))
		body := self.PrepareDisplacement(a, nowMS, false, false)
		self.Position = body
		self.Motion = nil
		ready := &sontinhReady{slot: 2, dest: bDest, power: power, generation: self.Generation}
		t.ready = ready
		a.Queue(nowMS+100, func(ar *arena.Arena, dueMS int64) {
			cur, ok := ar.Actor(ownerID)
			if !ok || t.ready != ready || !cur.Alive || cur.Generation != ready.generation {
				return
			}
			t.ready = nil
			form := &sontinhForm{phase: "gathering", savedHP: cur.HP, generation: cur.Generation}
			t.formEnd.Set(dueMS + 14600)
			t.form = form
			cur.CommitHP(ar, cur.MaxHP, cur, false, dueMS)
			cur.DeathFloor = 1
			curDest := ptFromInt(cur.BlinkDestination(ar, cur.PositionAt(dueMS), ready.dest, dueMS))
			cur.Position = intPoint(curDest)
			cur.Motion = nil
			ar.QueueSceneUpdate().Moves = append(ar.QueueSceneUpdate().Moves, arena.MoveEvent{
				Owner:     uint32(cur.ID),
				X:         int16(cur.Position.X),
				Y:         int16(cur.Position.Y),
				Speed:     0,
				Direction: 8,
				Kind:      5,
			})
			applyBuffIDs(ar, cur, cur, dueMS, 326301, 326304, 326305, 326306, 326307, 326308, 326316)
			objID := ar.AddObject(326309, cur.Camp, cur.ID, cur.Position)
			ar.Queue(dueMS+1000, func(a2 *arena.Arena, lMS int64) {
				a2.RemoveObject(objID, false)
				c2, ok2 := a2.Actor(ownerID)
				if !ok2 || t.form != form {
					return
				}
				for _, tgt := range a2.ActorsInOrder() {
					if !tgt.Alive || tgt.Camp == c2.Camp || geometry.Dist(curDest, tgt.PositionAt(lMS)) > 168 {
						continue
					}
					dealSchoolDamage(a2, c2, tgt, decMulStr(a2.DecCtx, ready.power, "3.51"), combatmath.SchoolPhysical, 326301, lMS)
					applyBuffIDs(a2, c2, tgt, lMS, 326312)
				}
				landID := a2.AddObject(326313, c2.Camp, c2.ID, intPoint(curDest))
				a2.Queue(lMS+1600, func(a3 *arena.Arena, fMS int64) {
					a3.RemoveObject(landID, false)
					c3, ok3 := a3.Actor(ownerID)
					if !ok3 || t.form != form {
						return
					}
					form.phase = "active"
					c3.DeathFloor = 0
					removeBuffIDs(a3, c3, fMS, 326304, 326305)
					for _, tmpl := range []int{326309, 326310, 326316, 326321, 326322} {
						applyBuffDur(a3, c3, c3, tmpl, 12000, fMS)
					}
					a3.Queue(fMS+12000, func(a4 *arena.Arena, eMS int64) {
						c4, ok4 := a4.Actor(ownerID)
						if ok4 && t.form == form {
							t.endForm(a4, c4, eMS)
						}
					})
					t.emitSlots(a3, c3)
					c3.SyncSpeed(a3, fMS)
				})
			})
			t.emitSlots(ar, cur)
			cur.SyncSpeed(ar, dueMS)
		})
		emitSkillReadyScene(a, self, 326301, start, bDest, 0)
		self.SyncSpeed(a, nowMS)
		return true
	}
	self.SetCooldown(10, 326401, nowMS+self.SkillCooldown(a, 10000, 10))
	objID := a.AddObject(326401, self.Camp, self.ID, intPoint(dest))
	gen := self.Generation
	a.Queue(nowMS+1000, func(ar *arena.Arena, dueMS int64) {
		ar.RemoveObject(objID, true)
		cur, ok := ar.Actor(ownerID)
		if !ok {
			return
		}
		for _, tgt := range ar.ActorsInOrder() {
			if !tgt.Alive || tgt.Camp == cur.Camp || geometry.Dist(dest, tgt.PositionAt(dueMS)) > 168 {
				continue
			}
			applyBuffIDs(ar, cur, tgt, dueMS, 326402, 326403, 326404)
			if !tgt.HasBuff(326403, dueMS) {
				continue
			}
			tok := uint64(tgt.ID)<<32 | uint64(tgt.BuffVersion(326403))
			c := &sontinhCurse{
				targetID:         tgt.ID,
				targetGeneration: tgt.Generation,
				power:            power,
				generation:       gen,
				token:            tok,
				version:          tgt.BuffVersion(326403),
			}
			t.curses[tok] = c
			ar.Queue(dueMS+2500, func(a2 *arena.Arena, pMS int64) {
				c2, ok2 := a2.Actor(ownerID)
				tgt2, okT := a2.Actor(c.targetID)
				if !ok2 || t.curses[c.token] != c || !okT || !tgt2.Alive || tgt2.Generation != c.targetGeneration || tgt2.BuffVersion(326403) != c.version {
					delete(t.curses, c.token)
					return
				}
				applyBuffIDs(a2, c2, tgt2, pMS, 326411)
			})
			ar.Queue(dueMS+3000, func(a2 *arena.Arena, eMS int64) {
				c2, ok2 := a2.Actor(ownerID)
				tgt2, okT := a2.Actor(c.targetID)
				if !ok2 || t.curses[c.token] != c || !okT || !tgt2.Alive || tgt2.Generation != c.targetGeneration || tgt2.BuffVersion(326403) != c.version {
					delete(t.curses, c.token)
					return
				}
				delete(t.curses, c.token)
				dealSchoolDamage(a2, c2, tgt2, decMulStr(a2.DecCtx, c.power, "2.23"), combatmath.SchoolPhysical, 326401, eMS)
				applyBuffIDs(a2, c2, tgt2, eMS, 326422)
			})
		}
	})
	t.emitCD(a, self, 10, false)
	return true
}
