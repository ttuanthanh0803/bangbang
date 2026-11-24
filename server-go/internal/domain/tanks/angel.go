package tanks

import (
	"math"

	"github.com/cockroachdb/apd/v3"

	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/combatmath"
	"github.com/bangbang/server-go/internal/domain/geometry"
)

var angelSlots = map[int]int{0: 336100, 1: 336201, 2: 336301, 10: 336101}
var angelFallen = map[int]int{0: 336500, 1: 336601, 2: 336701, 10: 336501}

type angelBounce struct {
	power      *apd.Decimal
	generation int
	index      int
	visited    map[int]bool
}

type angelCast struct {
	dest  geometry.Point
	power *apd.Decimal
}

// AngelBehavior implements tank 10000061 (Angel).
type AngelBehavior struct {
	arena.BaseBehavior
	fallen    bool
	ready     *angelCast
	sanctuary *angelCast
}

// NewAngelBehavior constructs an Angel tank behavior.
func NewAngelBehavior() arena.TankBehavior {
	return &AngelBehavior{}
}

func (t *AngelBehavior) skill(slot int) int {
	if t.fallen {
		return angelFallen[slot]
	}
	return angelSlots[slot]
}

func (t *AngelBehavior) HandlesSlot0Cast() bool { return true }

// CooldownPacket returns the active form's MsgSBattleCooldown (1572) packet for slot.
func (t *AngelBehavior) CooldownPacket(_ *arena.Arena, self *arena.TankActor, slot int, _ int64) *arena.Packet {
	if _, ok := angelSlots[slot]; !ok {
		return nil
	}
	pkt := arena.EncodeCooldown(uint32(t.skill(slot)), uint8(slot), -1, uint64(self.CooldownEnd(slot)), 0, uint32(self.ID))
	return &pkt
}

func emitAngelMove(a *arena.Arena, actor *arena.TankActor, dest geometry.IntPoint, speed int16, kind uint8) {
	a.QueueSceneUpdate().Moves = append(a.QueueSceneUpdate().Moves, arena.MoveEvent{
		Owner:     uint32(actor.ID),
		X:         int16(dest.X),
		Y:         int16(dest.Y),
		Speed:     speed,
		Direction: 8,
		Kind:      kind,
	})
}

func (t *AngelBehavior) emitCD(a *arena.Arena, self *arena.TankActor, slot int, changed bool) {
	emitCooldownSlot(a, self, t.skill(slot), slot, -1, self.CooldownEnd(slot), 0, changed)
}

func (t *AngelBehavior) OnSpawn(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	t.fallen = false
	t.ready = nil
	t.sanctuary = nil
	applyBuffIDs(a, self, self, nowMS, 336401)
	for _, s := range []int{0, 1, 2, 10} {
		self.SetCooldown(s, t.skill(s), self.CooldownEnd(s))
		t.emitCD(a, self, s, true)
	}
}

func (t *AngelBehavior) SpeedOverride(a *arena.Arena, self *arena.TankActor, nowMS int64) (float64, bool) {
	if t.ready != nil {
		return 0, true
	}
	return 0, false
}

func (t *AngelBehavior) Blocked(a *arena.Arena, self *arena.TankActor, action string, nowMS int64) bool {
	return t.ready != nil || (action == "attack" && t.sanctuary != nil) || t.BaseBehavior.Blocked(a, self, action, nowMS)
}

func (t *AngelBehavior) Interrupt(a *arena.Arena, self *arena.TankActor, _ string, nowMS int64) {
	if t.ready != nil {
		t.ready = nil
		a.EmitPacket(arena.EncodeInterrupt(uint32(self.ID), 336601))
	}
	if !self.Alive {
		t.sanctuary = nil
	}
	self.SyncSpeed(a, nowMS)
}

func (t *AngelBehavior) Update(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	if t.ready != nil && self.SkillSealed(a, 1, nowMS) {
		t.Interrupt(a, self, "sealed", nowMS)
	}
}

func (t *AngelBehavior) OnControl(a *arena.Arena, self, source *arena.TankActor, buff *arena.BuffInstance, nowMS int64) {
	if t.ready != nil && buff != nil {
		et := buff.EffectType
		if et == 0 {
			et = rowInt(buffRow(a.Catalog, buff.TemplateID), "nEffectType", 0)
		}
		if et == 30 || et == 35 || et == 66 {
			t.Interrupt(a, self, "control", nowMS)
		}
	}
}

func (t *AngelBehavior) switchForm(a *arena.Arena, self *arena.TankActor, start, dest geometry.Point, nowMS int64) {
	hadMotion := self.Motion != nil
	origin := ptFromInt(self.PrepareDisplacement(a, nowMS, false, false))
	if !(hadMotion && self.Motion == nil) {
		origin = start
	}
	old := t.fallen
	t.fallen = !old
	if old {
		for tmpl := 336101; tmpl <= 336106; tmpl++ {
			removeBuffIDs(a, self, nowMS, tmpl)
		}
		applyBuffIDs(a, self, self, nowMS, 336501, 336502, 336503, 336507)
	} else {
		removeBuffIDs(a, self, nowMS, 336401, 336501, 336503)
		for tmpl := 336101; tmpl <= 336108; tmpl++ {
			applyBuffIDs(a, self, self, nowMS, tmpl)
		}
	}
	applyBuffIDs(a, self, self, nowMS, 336109)
	end := aimedPoint(start, dest, 360, true)
	dur := self.SetMotion(a, origin, end, 720, 8, 4, nowMS)
	self.ForcedUntil.Set(nowMS + dur)
	self.SetCooldown(1, t.skill(1), 0)
	if self.Motion != nil {
		emitAngelMove(a, self, intPoint(self.Motion.Dest), 720, 4)
	}
	for _, s := range []int{0, 1, 2, 10} {
		self.SetCooldown(s, t.skill(s), self.CooldownEnd(s))
		t.emitCD(a, self, s, true)
	}
}

func (t *AngelBehavior) nextBounce(a *arena.Arena, self *arena.TankActor, cast *angelBounce, pos geometry.Point, nowMS int64) {
	if cast.index >= 4 {
		return
	}
	var choices []*arena.TankActor
	for _, ac := range a.ActorsInOrder() {
		if ac.Alive && !ac.IsUntargetable(a, nowMS) && (ac.Camp == self.Camp || a.TeamVisible(self, ac, nowMS)) && !cast.visited[ac.ID] && geometry.Dist(pos, ac.PositionAt(nowMS)) <= 336 {
			choices = append(choices, ac)
		}
	}
	if len(choices) == 0 {
		return
	}
	tgt := choices[a.RNG.Intn(len(choices))]
	cast.visited[tgt.ID] = true
	raw := decMulStr(a.DecCtx, cast.power, "1.78")
	for i := 0; i < cast.index; i++ {
		raw = decMulStr(a.DecCtx, raw, "0.8")
	}
	cast.index++
	self.Shoot(a, tgt.PositionAt(nowMS), arena.ShootOptions{
		SkillTemplate: 336211,
		School:        combatmath.SchoolEnergy,
		Raw:           raw,
		Start:         &pos,
		Target:        tgt,
		ThroughWalls:  true,
		Context:       cast,
	}, nowMS)
}

func (t *AngelBehavior) HandleFlight(a *arena.Arena, self *arena.TankActor, proj *arena.FlightProjectile, nowMS int64) bool {
	if proj.SkillTemplate != 336211 {
		return false
	}
	tgt, ok := a.Actor(proj.TargetID)
	if !ok || !tgt.Alive || tgt.Generation != proj.TargetGeneration || tgt.IsUntargetable(a, nowMS) {
		a.UnregisterProjectile(proj.ID)
		a.QueueSceneUpdate().ExpiredBullets = append(a.QueueSceneUpdate().ExpiredBullets, proj.ID)
		return true
	}
	start := proj.Pos
	dest := tgt.PositionAt(nowMS)
	dist := math.Max(1.0, geometry.Dist(start, dest))
	frac := math.Min(1.0, proj.Speed*float64(nowMS-proj.Previous.AtMS)/1000.0/dist)
	end := geometry.PointAt(start, dest, frac)
	if dest != proj.End {
		sp, dp := intPoint(start), intPoint(dest)
		a.EmitPacket(arena.EncodeRetarget(proj.ID, int16(sp.X), int16(sp.Y), int16(dp.X), int16(dp.Y)))
		proj.End = dest
	}
	if _, okC := geometry.CircleContact(start, end, tgt.PositionAt(proj.Previous.AtMS), dest, geometry.TankContactRadius); okC {
		if tgt.Camp != self.Camp && (self.ProjectileBlockedInArena(a, tgt, proj.Basic, nowMS) || a.CheckAbsorbed(self, proj, start, end, proj.Previous.AtMS, nowMS)) {
			a.UnregisterProjectile(proj.ID)
			a.QueueSceneUpdate().ExpiredBullets = append(a.QueueSceneUpdate().ExpiredBullets, proj.ID)
			return true
		}
		a.UnregisterProjectile(proj.ID)
		a.QueueSceneUpdate().BlownBullets = append(a.QueueSceneUpdate().BlownBullets, proj.ID)
		if tgt.Camp == self.Camp {
			_, _ = tgt.RestoreHP(a, proj.Raw, self, nowMS)
		} else {
			dealSchoolDamage(a, self, tgt, proj.Raw, combatmath.SchoolEnergy, 336211, nowMS)
		}
		if cast, okB := proj.Context.(*angelBounce); okB {
			t.nextBounce(a, self, cast, dest, nowMS)
		}
		return true
	}
	if nowMS >= proj.Finish.AtMS {
		a.UnregisterProjectile(proj.ID)
		a.QueueSceneUpdate().ExpiredBullets = append(a.QueueSceneUpdate().ExpiredBullets, proj.ID)
		return true
	}
	proj.Pos = end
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

func (t *AngelBehavior) Cast(a *arena.Arena, self *arena.TankActor, req arena.CastRequest, nowMS int64) bool {
	slot := req.Slot
	if _, ok := angelSlots[slot]; !ok || self.Blocked(a, "attack", nowMS) || self.SkillSealed(a, slot, nowMS) || nowMS < self.CooldownEnd(slot) {
		return false
	}
	start := ptFromInt(req.Start)
	dest := ptFromInt(req.Dest)
	if !a.Map.Inside(dest) || ((slot == 0 || slot == 10) && start == dest) || (slot == 1 && t.fallen && start == dest) {
		return false
	}
	skill := t.skill(slot)
	fallen := t.fallen
	var power *apd.Decimal
	if fallen {
		power = apPower(a, self, "1.25", nowMS)
	} else {
		power = self.CombatStat(a, "iEgAtk", nowMS)
	}
	baseCD := map[int]int64{0: self.FireIntervalMS(a, nowMS), 1: 6000, 2: 25000, 10: 8000}[slot]
	self.SetCooldown(slot, skill, nowMS+self.SkillCooldown(a, baseCD, slot))
	ownerID := self.ID
	switch {
	case slot == 0:
		school := combatmath.SchoolEnergy
		if fallen {
			school = combatmath.SchoolPhysical
		}
		self.Shoot(a, dest, arena.ShootOptions{
			SkillTemplate: skill,
			School:        school,
			Basic:         true,
			Raw:           power,
			Start:         &start,
		}, nowMS)
	case slot == 10:
		emitSkillScene(a, self, skill, start, dest, 0)
		t.switchForm(a, self, start, dest, nowMS)
	case slot == 1 && !fallen:
		_, _ = self.RestoreHP(a, decMulStr(a.DecCtx, power, "2.23"), self, nowMS)
		id := a.NewObjectID(2)
		emitFireScene(a, id, self, start, start, 408, 336201)
		a.QueueSceneUpdate().BlownBullets = append(a.QueueSceneUpdate().BlownBullets, id)
		t.nextBounce(a, self, &angelBounce{
			power:      power,
			generation: self.Generation,
			visited:    map[int]bool{self.ID: true},
		}, start, nowMS)
	case slot == 1:
		self.Position = intPoint(start)
		self.Motion = nil
		cast := &angelCast{dest: dest, power: power}
		t.ready = cast
		a.Queue(nowMS+500, func(ar *arena.Arena, dueMS int64) {
			cur, ok := ar.Actor(ownerID)
			if !ok || t.ready != cast || !cur.Alive {
				return
			}
			t.ready = nil
			cStart := cur.PositionAt(dueMS)
			emitSkillScene(ar, cur, 336601, cStart, cast.dest, 0)
			cur.SyncSpeed(ar, dueMS)
			for _, tgt := range areaEnemyTargets(ar, cur, cStart, -1, dueMS) {
				if !inCone(tgt.PositionAt(dueMS), cStart, cast.dest, 408, 20) {
					continue
				}
				dealSchoolDamage(ar, cur, tgt, decMulStr(ar.DecCtx, cast.power, "1.95"), combatmath.SchoolPhysical, 336601, dueMS)
				if ar.Finished() {
					break
				}
				if !tgt.Alive || tgt.CCImmune(ar, false, dueMS) {
					continue
				}
				pos := tgt.PositionAt(dueMS)
				dist := geometry.Dist(cStart, pos)
				if dist <= 72 {
					continue
				}
				desired := geometry.PointAt(cStart, pos, 72.0/dist)
				p0 := ptFromInt(tgt.PrepareDisplacement(ar, dueMS, true, false))
				tgt.Position = tgt.MoveDestination(ar, p0, desired, dueMS)
				tgt.Motion = nil
				tgt.ForcedUntil.Set(dueMS)
				emitAngelMove(ar, tgt, tgt.Position, 0, 5)
			}
		})
		emitSkillReadyScene(a, self, skill, start, dest, 0)
	case !fallen:
		sanc := &angelCast{power: power}
		t.sanctuary = sanc
		a.Queue(nowMS+1000, func(ar *arena.Arena, dueMS int64) {
			cur, ok := ar.Actor(ownerID)
			if !ok || t.sanctuary != sanc || !cur.Alive {
				return
			}
			t.sanctuary = nil
			pos := cur.PositionAt(dueMS)
			for _, tgt := range ar.ActorsInOrder() {
				if !tgt.Alive || geometry.Dist(pos, tgt.PositionAt(dueMS)) > 240 {
					continue
				}
				if tgt.Camp == cur.Camp {
					applyBuffIDs(ar, cur, tgt, dueMS, 336311)
					_, _ = tgt.RestoreHP(ar, decMulStr(ar.DecCtx, sanc.power, "2.96"), cur, dueMS)
					tgt.Cleanse(ar, dueMS)
				} else if !tgt.IsUntargetable(ar, dueMS) && !tgt.CCImmune(ar, false, dueMS) {
					s0 := ptFromInt(tgt.PrepareDisplacement(ar, dueMS, true, false))
					pDest := aimedPoint(pos, s0, geometry.Dist(pos, s0)+240, true)
					dur := tgt.SetMotion(ar, s0, pDest, 480, 8, 1, dueMS)
					tgt.ForcedUntil.Set(dueMS + dur)
					if tgt.Motion != nil {
						emitAngelMove(ar, tgt, intPoint(tgt.Motion.Dest), 480, 1)
					}
				}
			}
			applyBuffIDs(ar, cur, cur, dueMS, 336314)
		})
		applyBuffIDs(a, self, self, nowMS, 336301, 336302)
		emitSkillScene(a, self, skill, start, dest, 0)
	default:
		emitSkillScene(a, self, skill, start, dest, 0)
		for _, tgt := range areaEnemyTargets(a, self, start, -1, nowMS) {
			if geometry.Dist(start, tgt.PositionAt(nowMS)) > 216 {
				continue
			}
			dealSchoolDamage(a, self, tgt, decMulStr(a.DecCtx, power, "4.55"), combatmath.SchoolPhysical, 336701, nowMS)
			applyBuffIDs(a, self, tgt, nowMS, 336702)
		}
	}
	if a.ActiveCaster != self {
		t.emitCD(a, self, slot, false)
	}
	self.SyncSpeed(a, nowMS)
	return true
}
