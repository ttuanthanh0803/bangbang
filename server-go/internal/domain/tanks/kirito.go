package tanks

import (
	"math"

	"github.com/cockroachdb/apd/v3"

	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/combatmath"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/protocol"
	"github.com/bangbang/server-go/internal/pycompat"
)

var kiritoSlots = map[int]int{0: 371100, 1: 371201, 2: 371301, 10: 371401}

type kiritoCast struct {
	slot       int
	skill      int
	start      geometry.Point
	dest       geometry.Point
	power      *apd.Decimal
	end        arena.Deadline
	previous   arena.Deadline
	hits       map[arena.ActorGenKey]bool
	wall       bool
	objects    []uint32
	visObj     uint32
	generation int
}

type kiritoCarry struct {
	ownerID int
	tID     int
	tGen    int
	srcGen  int
	power   *apd.Decimal
	mRef    *arena.MotionState
	end     arena.Deadline
	wall    bool
}

// KiritoBehavior implements tank 10000096 (Kirito).
type KiritoBehavior struct {
	arena.BaseBehavior
	borrowed       bool
	ready          *kiritoCast
	dash           *kiritoCast
	vanish         *kiritoCast
	passiveReadyAt arena.Deadline
}

// NewKiritoBehavior constructs a Kirito tank behavior.
func NewKiritoBehavior() arena.TankBehavior {
	return &KiritoBehavior{}
}

func (t *KiritoBehavior) HandlesSlot0Cast() bool {
	return true
}

func (t *KiritoBehavior) IsReady() bool {
	return t.ready != nil
}

// SetBorrowedMode suppresses Kirito's independent passives and slot overwrites when piloted by Kakashi's borrowed E.
func (t *KiritoBehavior) SetBorrowedMode(borrowed bool) {
	t.borrowed = borrowed
}

func (t *KiritoBehavior) CooldownPacket(_ *arena.Arena, self *arena.TankActor, slot int, nowMS int64) *arena.Packet {
	if t.borrowed {
		return nil
	}
	skill, ok := kiritoSlots[slot]
	if !ok {
		return nil
	}
	if slot == 0 && self.HasBuff(371121, nowMS) {
		skill = 371131
	}
	pkt := arena.EncodeCooldown(uint32(skill), uint8(slot), -1, uint64(max64(0, self.CooldownEnd(slot))), 0, uint32(self.ID))
	return &pkt
}

func (t *KiritoBehavior) syncCooldownSlots(self *arena.TankActor) {
	if self == nil || self.Cooldowns == nil {
		return
	}
	for _, slot := range []int{0, 1, 2, 10} {
		skillID := kiritoSlots[slot]
		cs, ok := self.Cooldowns.Get(slot)
		if !ok {
			self.Cooldowns.Set(slot, &arena.CooldownSlot{Slot: slot, SkillID: skillID})
		} else if cs.SkillID == 0 {
			cs.SkillID = skillID
		}
	}
}

func (t *KiritoBehavior) emitCD(a *arena.Arena, self *arena.TankActor, slot int, changed bool, nowMS int64) {
	if t.borrowed {
		return
	}
	skill := kiritoSlots[slot]
	if slot == 0 && self.HasBuff(371121, nowMS) {
		skill = 371131
	}
	emitCooldownSlot(a, self, skill, slot, -1, self.CooldownEnd(slot), 0, changed)
}

func (t *KiritoBehavior) OnSpawn(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	a.RegisterDeadline(&t.passiveReadyAt)
	t.ready, t.dash, t.vanish = nil, nil, nil
	if t.borrowed {
		return
	}
	t.syncCooldownSlots(self)
	applyBuffIDs(a, self, self, nowMS, 371101, 371102)
	t.emitCD(a, self, 0, true, nowMS)
}

func (t *KiritoBehavior) rescue(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	t.passiveReadyAt.Set(nowMS + 30000)
	self.SetCooldown(1, 371201, 0)
	self.SetCooldown(10, 371401, 0)
	applyBuffIDs(a, self, self, nowMS, 371111, 371113)
	t.emitCD(a, self, 1, false, nowMS)
	t.emitCD(a, self, 10, false, nowMS)
}

func (t *KiritoBehavior) PreventLethalHit(a *arena.Arena, self *arena.TankActor, _ combatmath.HitResult, _ *arena.TankActor, _ arena.DamageOptions, nowMS int64) (*apd.Decimal, bool) {
	if t.borrowed {
		return nil, false
	}
	if self.Alive && (!t.passiveReadyAt.Active || nowMS >= t.passiveReadyAt.AtMS) {
		t.rescue(a, self, nowMS)
		return self.HP, true
	}
	return nil, false
}

func (t *KiritoBehavior) OnBeforeCommitHP(a *arena.Arena, self *arena.TankActor, nextHP *apd.Decimal, nowMS int64) (*apd.Decimal, bool) {
	if t.borrowed {
		return nil, false
	}
	if self.Alive && nextHP != nil && nextHP.IsZero() && (!t.passiveReadyAt.Active || nowMS >= t.passiveReadyAt.AtMS) {
		t.rescue(a, self, nowMS)
		return self.HP, true
	}
	return nil, false
}

func (t *KiritoBehavior) empower(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	if t.borrowed {
		return
	}
	applyBuffIDs(a, self, self, nowMS, 371121, 371122, 371123, 371124)
	t.emitCD(a, self, 0, true, nowMS)
}

func (t *KiritoBehavior) RemoveBuff(a *arena.Arena, self *arena.TankActor, buff *arena.BuffInstance, nowMS int64) {
	if t.borrowed || buff == nil {
		return
	}
	if buff.TemplateID == 371121 {
		self.RemoveBuffByTemplate(a, 371122, nowMS)
		t.emitCD(a, self, 0, true, nowMS)
	}
	if buff.TemplateID == 371111 && buff.End.Active && nowMS >= buff.End.AtMS && self.Alive {
		applyBuffIDs(a, self, self, nowMS, 371114)
	}
}

func (t *KiritoBehavior) hit(a *arena.Arena, self, target *arena.TankActor, raw *apd.Decimal, school combatmath.School, skillID int, nowMS int64) {
	out := dealSchoolDamage(a, self, target, raw, school, skillID, nowMS)
	if out.Applied && out.Result.HPLoss != nil && out.Result.HPLoss.Sign() > 0 && self.Alive {
		t.empower(a, self, nowMS)
	}
}

func (t *KiritoBehavior) SpeedOverride(a *arena.Arena, self *arena.TankActor, nowMS int64) (float64, bool) {
	if t.ready != nil || t.vanish != nil {
		return 0, true
	}
	return 0, false
}

func (t *KiritoBehavior) Blocked(a *arena.Arena, self *arena.TankActor, action string, nowMS int64) bool {
	return t.ready != nil || t.vanish != nil || t.dash != nil || t.BaseBehavior.Blocked(a, self, action, nowMS)
}

func (t *KiritoBehavior) RejectBuff(a *arena.Arena, self *arena.TankActor, spec arena.BuffSpec, nowMS int64) bool {
	if t.vanish == nil {
		return false
	}
	src, ok := a.Actor(spec.SourceID)
	return ok && src.Camp != self.Camp
}

func (t *KiritoBehavior) CCImmune(a *arena.Arena, self *arena.TankActor, slow bool, nowMS int64) bool {
	return t.vanish != nil
}

func (t *KiritoBehavior) IsUntargetable(a *arena.Arena, self *arena.TankActor, nowMS int64) bool {
	return t.vanish != nil
}

func (t *KiritoBehavior) DamageImmune(a *arena.Arena, self, src *arena.TankActor, opts arena.DamageOptions, nowMS int64) bool {
	return t.vanish != nil
}

func (t *KiritoBehavior) endVanish(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	cast := t.vanish
	t.vanish = nil
	if cast == nil {
		return
	}
	removeBuffIDs(a, self, nowMS, 371306, 371401, 371302)
	for _, id := range cast.objects {
		a.RemoveObject(id, true)
	}
	self.SyncSpeed(a, nowMS)
}

func (t *KiritoBehavior) Interrupt(a *arena.Arena, self *arena.TankActor, _ string, nowMS int64) {
	if t.vanish != nil && self.Alive {
		return
	}
	if t.ready != nil {
		a.EmitPacket(arena.EncodeInterrupt(uint32(self.ID), uint32(t.ready.skill)))
		t.ready = nil
	}
	if t.dash != nil {
		t.dash = nil
		self.Position = intPoint(self.PositionAt(nowMS))
		self.Motion = nil
		self.ForcedUntil.Clear()
		removeBuffIDs(a, self, nowMS, 371201)
	}
	if !self.Alive {
		t.endVanish(a, self, nowMS)
	}
	self.SyncSpeed(a, nowMS)
}

func (t *KiritoBehavior) Update(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	if t.ready != nil && self.SkillSealed(a, t.ready.slot, nowMS) {
		t.Interrupt(a, self, "sealed", nowMS)
	}
}

func (t *KiritoBehavior) HandleInput(a *arena.Arena, self *arena.TankActor, msgID uint16, payload []byte, nowMS int64) bool {
	if msgID == protocol.MsgCBattleAim && len(payload) >= 8 && t.vanish != nil && t.vanish.slot == 2 {
		in, err := arena.DecodeAimInput(payload)
		if err == nil && in.SceneID == a.SceneID {
			t.vanish.dest = geometry.Point{X: float64(in.X), Y: float64(in.Y)}
		}
		return true
	}
	return false
}

func (t *KiritoBehavior) HandleFlight(a *arena.Arena, self *arena.TankActor, proj *arena.FlightProjectile, nowMS int64) bool {
	if proj.SkillTemplate != 371100 && proj.SkillTemplate != 371131 {
		return false
	}
	piercingStep(a, self, proj, nowMS, false, 36.0, func(tgt *arena.TankActor) {
		current := self.Alive && proj.SourceGeneration == self.Generation
		var ls *apd.Decimal
		if proj.SkillTemplate == 371131 && current {
			ls = pycompat.MustDecimal("0.25")
		}
		out, _ := self.Damage(a, tgt, proj.Raw, arena.DamageOptions{
			School:    combatmath.SchoolPhysical,
			Basic:     true,
			SkillID:   proj.SkillTemplate,
			Lifesteal: ls,
		}, nowMS)
		if out.Applied && out.Result.HPLoss != nil && out.Result.HPLoss.Sign() > 0 && current && proj.SkillTemplate == 371131 {
			applyBuffIDs(a, self, self, nowMS, 371132)
		}
	})
	return true
}

func (t *KiritoBehavior) carry(a *arena.Arena, self, tgt *arena.TankActor, cast *kiritoCast, nowMS int64) {
	if !tgt.Alive || tgt.CCImmune(a, false, nowMS) {
		return
	}
	curPos := intPoint(tgt.PositionAt(nowMS))
	startInt := tgt.PeekStopPosition(a, nowMS)
	start := ptFromInt(startInt)
	dest := cast.dest
	hitWall := cast.wall
	if frac, hw := a.Map.WallContact(start, dest, 36, nil, false); hw {
		dest = geometry.PointAt(start, dest, math.Max(0, frac-0.0001))
		hitWall = true
	}
	if startInt != curPos {
		tgt.Position = startInt
		tgt.Motion = nil
	}
	if tgt.Behavior != nil {
		tgt.Behavior.Interrupt(a, tgt, "carry", nowMS)
	}
	if startInt != curPos {
		a.EmitPacket(arena.EncodeStopMove(a.SceneID, uint32(tgt.ID), int16(startInt.X), int16(startInt.Y)))
	}
	dur := tgt.SetMotion(a, start, dest, 1200, 8, 1, nowMS)
	tgt.ForcedUntil.Set(nowMS + dur)
	applyBuffIDs(a, self, tgt, nowMS, 371221)
	if tgt.Motion != nil {
		emitMoveScene(a, tgt, intPoint(tgt.Motion.Dest), 1200, 1)
	}
	carried := &kiritoCarry{
		ownerID: self.ID,
		tID:     tgt.ID,
		tGen:    tgt.Generation,
		srcGen:  cast.generation,
		power:   cast.power,
		mRef:    tgt.Motion,
		wall:    hitWall,
	}
	carried.end.Set(nowMS + dur)
	a.RegisterDeadline(&carried.end)
	t.stepWall(a, carried, nowMS+min64(20, dur))
}

func (t *KiritoBehavior) stepWall(a *arena.Arena, carried *kiritoCarry, atMS int64) {
	a.Queue(atMS, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(carried.ownerID)
		tgt, okT := ar.Actor(carried.tID)
		if !ok || !okT || !tgt.Alive || tgt.Generation != carried.tGen {
			return
		}
		if tgt.Motion != carried.mRef {
			tgt.RemoveBuffByTemplate(ar, 371221, dueMS)
			return
		}
		if dueMS < carried.end.AtMS {
			t.stepWall(ar, carried, min64(dueMS+20, carried.end.AtMS))
			return
		}
		tgt.RemoveBuffByTemplate(ar, 371221, dueMS)
		if carried.wall {
			dealSchoolDamage(ar, cur, tgt, decMulStr(ar.DecCtx, carried.power, "1.45"), combatmath.SchoolPhysical, 371201, dueMS)
			applyBuffIDs(ar, cur, tgt, dueMS, 371232)
			if cur.Alive && cur.Generation == carried.srcGen {
				_, _ = cur.RestoreHP(ar, carried.power, cur, dueMS)
				t.empower(ar, cur, dueMS)
			}
		}
	})
}

func (t *KiritoBehavior) stepDash(a *arena.Arena, ownerID int, cast *kiritoCast, atMS int64) {
	a.Queue(atMS, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(ownerID)
		if !ok || t.dash != cast || !cur.Alive {
			return
		}
		start := cur.PositionAt(cast.previous.AtMS)
		end := cur.PositionAt(dueMS)
		if cur.Motion != nil && cur.Motion.Dest != cast.dest {
			cast.dest = cur.Motion.Dest
			cast.wall = true
		}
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
			t.hit(ar, cur, tgt, cast.power, combatmath.SchoolPhysical, 371201, dueMS)
			if ar.Finished() {
				break
			}
			t.carry(ar, cur, tgt, cast, dueMS)
		}
		if cur.Motion == nil || dueMS >= cur.Motion.End.AtMS || dueMS >= cast.end.AtMS {
			t.dash = nil
			removeBuffIDs(ar, cur, dueMS, 371201)
		} else {
			cast.previous.Set(dueMS)
			t.stepDash(ar, ownerID, cast, min64(dueMS+20, cast.end.AtMS))
		}
	})
}

func kiritoPrepareDisplacement(a *arena.Arena, self *arena.TankActor, reqStart geometry.IntPoint, nowMS int64) geometry.IntPoint {
	hadForced := self.Motion != nil && (self.Motion.Kind != 0 || (self.ForcedUntil.Active && self.ForcedUntil.AtMS > nowMS)) && self.Motion.End.AtMS > nowMS
	body := self.PrepareDisplacement(a, nowMS, false, false)
	if !hadForced || self.Motion != nil {
		return reqStart
	}
	return body
}

func (t *KiritoBehavior) Cast(a *arena.Arena, self *arena.TankActor, req arena.CastRequest, nowMS int64) bool {
	slot := req.Slot
	skillID, ok := kiritoSlots[slot]
	if !ok || self.Blocked(a, "attack", nowMS) || self.SkillSealed(a, slot, nowMS) || nowMS < self.CooldownEnd(slot) {
		return false
	}
	start := ptFromInt(req.Start)
	dest := ptFromInt(req.Dest)
	if ((slot == 0 || slot == 1) && start == dest) || (slot == 10 && (!a.Map.Inside(dest) || geometry.Dist(start, dest) > 360)) {
		return false
	}
	power := self.CombatStat(a, "iAttack", nowMS)
	baseCD := map[int]int64{0: self.FireIntervalMS(a, nowMS), 1: 6000, 2: 25000, 10: 8000}[slot]
	self.SetCooldown(slot, skillID, nowMS+self.SkillCooldown(a, baseCD, slot))
	if slot == 0 {
		enh := self.HasBuff(371121, nowMS)
		self.Shoot(a, dest, arena.ShootOptions{
			SkillTemplate: 371100,
			School:        combatmath.SchoolPhysical,
			Basic:         true,
			Raw:           power,
			Start:         &start,
		}, nowMS)
		if enh {
			ang := math.Atan2(dest.Y-start.Y, dest.X-start.X)
			for _, deg := range []float64{-144, -72, 72, 144} {
				rad := ang + deg*math.Pi/180.0
				aim := geometry.Point{X: float64(pycompat.Round(start.X + 480*math.Cos(rad))), Y: float64(pycompat.Round(start.Y + 480*math.Sin(rad)))}
				self.Shoot(a, aim, arena.ShootOptions{
					SkillTemplate: 371131,
					School:        combatmath.SchoolPhysical,
					Basic:         true,
					Raw:           decMulStr(a.DecCtx, power, "0.75"),
					Start:         &start,
				}, nowMS)
			}
			self.RemoveBuffByTemplate(a, 371121, nowMS)
		}
		if a.ActiveCaster != self {
			t.emitCD(a, self, 0, false, nowMS)
		}
		return true
	}
	ownerID := self.ID
	if slot == 1 {
		dDest := aimedPoint(start, dest, 336, true)
		body := ptFromInt(kiritoPrepareDisplacement(a, self, req.Start, nowMS))
		wHit := false
		if frac, hw := a.Map.WallContact(body, dDest, 36, nil, false); hw {
			dDest = geometry.PointAt(body, dDest, math.Max(0, frac-0.0001))
			wHit = true
		}
		dur := self.SetMotion(a, body, dDest, 1200, 8, 3, nowMS)
		self.ForcedUntil.Set(nowMS + dur)
		fDest := dDest
		if self.Motion != nil {
			fDest = self.Motion.Dest
		}
		cast := &kiritoCast{
			slot:       1,
			dest:       fDest,
			hits:       make(map[arena.ActorGenKey]bool),
			power:      power,
			wall:       wHit || geometry.Dist(dDest, fDest) > 0.1,
			generation: self.Generation,
		}
		cast.previous.Set(nowMS)
		cast.end.Set(nowMS + dur)
		a.RegisterDeadline(&cast.previous, &cast.end)
		t.dash = cast
		t.stepDash(a, ownerID, cast, nowMS+min64(20, dur))
		applyBuffDur(a, self, self, 371201, dur, nowMS)
		emitMoveScene(a, self, intPoint(fDest), 1200, 3)
		if a.ActiveCaster != self {
			t.emitCD(a, self, 1, false, nowMS)
		}
		return true
	}
	if slot == 2 {
		self.Position = kiritoPrepareDisplacement(a, self, req.Start, nowMS)
		self.Motion = nil
		cDest := dest
		if dest == start || (dest.X == 0 && dest.Y == 0) {
			cDest = geometry.Point{X: start.X + 224, Y: start.Y}
		}
		cast := &kiritoCast{slot: 2, start: start, dest: cDest, power: power}
		t.vanish = cast
		applyBuffIDs(a, self, self, nowMS, 371306)
		applyBuffDur(a, self, self, 371302, 1500, nowMS)
		id := a.AddObject(371301, self.Camp, self.ID, intPoint(start))
		cast.objects = append(cast.objects, id)
		for idx := 0; idx < 15; idx++ {
			cIdx := idx
			a.Queue(nowMS+int64(idx*100), func(ar *arena.Arena, dueMS int64) {
				cur, ok := ar.Actor(ownerID)
				if !ok || t.vanish != cast || !cur.Alive {
					return
				}
				tgts := areaEnemyTargets(ar, cur, cast.start, 216, dueMS)
				if len(tgts) > 0 {
					raw := new(apd.Decimal)
					_ = ar.DecCtx.Quo(raw, decMulStr(ar.DecCtx, cast.power, "0.4"), pycompat.DecimalFromInt(int64(len(tgts))))
					for _, tgt := range tgts {
						t.hit(ar, cur, tgt, raw, combatmath.SchoolPhysical, 371301, dueMS)
						applyBuffIDs(ar, cur, tgt, dueMS, 371312, 371313, 371314)
					}
				}
				if cIdx == 14 {
					emitSkillReadyScene(ar, cur, 371321, cast.start, cast.dest, 0)
				}
			})
		}
		a.Queue(nowMS+1500, func(ar *arena.Arena, dueMS int64) {
			cur, ok := ar.Actor(ownerID)
			if !ok || t.vanish != cast || !cur.Alive {
				return
			}
			t.endVanish(ar, cur, dueMS)
			emitSkillScene(ar, cur, 371321, cast.start, cast.dest, 0)
			tgts := inStripEnemyTargets(ar, cur, cast.start, cast.dest, 224, 300, dueMS)
			if len(tgts) > 0 {
				n := pycompat.DecimalFromInt(int64(len(tgts)))
				for _, tgt := range tgts {
					missing := decSub(ar.DecCtx, tgt.MaxHP, tgt.HP)
					raw1 := new(apd.Decimal)
					_ = ar.DecCtx.Quo(raw1, decMulStr(ar.DecCtx, cast.power, "1.75"), n)
					raw2 := new(apd.Decimal)
					_ = ar.DecCtx.Quo(raw2, decMulStr(ar.DecCtx, missing, "0.2"), n)
					t.hit(ar, cur, tgt, raw1, combatmath.SchoolPhysical, 371321, dueMS)
					t.hit(ar, cur, tgt, raw2, combatmath.SchoolTrue, 371321, dueMS)
					applyBuffIDs(ar, cur, tgt, dueMS, 371305, 371307)
				}
			}
			obj := ar.AddObject(371308, cur.Camp, cur.ID, intPoint(cast.start))
			ar.Queue(dueMS+100, func(a2 *arena.Arena, _ int64) { a2.RemoveObject(obj, false) })
		})
		if a.ActiveCaster != self {
			t.emitCD(a, self, 2, false, nowMS)
		}
		self.SyncSpeed(a, nowMS)
		return true
	}
	self.Position = kiritoPrepareDisplacement(a, self, req.Start, nowMS)
	self.Motion = nil
	cast := &kiritoCast{slot: 10, skill: 371401, dest: dest, power: power}
	vID := a.AddObject(371411, self.Camp, self.ID, intPoint(dest))
	cast.visObj = vID
	t.ready = cast
	a.Queue(nowMS+450, func(ar *arena.Arena, _ int64) {
		cur, ok := ar.Actor(ownerID)
		ar.RemoveObject(cast.visObj, ok && t.vanish == cast && cur.Alive)
	})
	a.Queue(nowMS+50, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(ownerID)
		if !ok || t.ready != cast || !cur.Alive {
			return
		}
		t.ready = nil
		bStart := cur.PositionAt(dueMS)
		bDest := cur.BlinkDestination(ar, bStart, cast.dest, dueMS)
		cur.Position = bDest
		cur.Motion = nil
		cur.ForcedUntil.Set(dueMS)
		cast.dest = ptFromInt(bDest)
		t.vanish = cast
		applyBuffIDs(ar, cur, cur, dueMS, 371401)
		emitMoveScene(ar, cur, bDest, 0, 5)
		id1 := ar.AddObject(371402, cur.Camp, cur.ID, intPoint(bStart))
		ar.Queue(dueMS+700, func(a2 *arena.Arena, _ int64) { a2.RemoveObject(id1, false) })
		id2 := ar.AddObject(371404, cur.Camp, cur.ID, bDest)
		cast.objects = append(cast.objects, id2)
		cur.SyncSpeed(ar, dueMS)
		ar.Queue(dueMS+500, func(a2 *arena.Arena, lMS int64) {
			c2, ok2 := a2.Actor(ownerID)
			if !ok2 || t.vanish != cast || !c2.Alive {
				return
			}
			t.endVanish(a2, c2, lMS)
			for _, tgt := range areaEnemyTargets(a2, c2, cast.dest, 144, lMS) {
				applyBuffIDs(a2, c2, tgt, lMS, 371405)
				t.hit(a2, c2, tgt, decMulStr(a2.DecCtx, cast.power, "1.27"), combatmath.SchoolPhysical, 371401, lMS)
			}
		})
	})
	emitSkillReadyScene(a, self, 371401, start, dest, 0)
	if a.ActiveCaster != self {
		t.emitCD(a, self, 10, false, nowMS)
	}
	self.SyncSpeed(a, nowMS)
	return true
}
