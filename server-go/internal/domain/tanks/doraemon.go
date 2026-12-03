package tanks

import (
	"fmt"
	"math"

	"github.com/cockroachdb/apd/v3"

	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/combatmath"
	"github.com/bangbang/server-go/internal/domain/geometry"
)

var doraemonSlots = map[int]int{0: 354100, 1: 354201, 2: 354301, 10: 354401}

type doraCast struct {
	slot       int
	pos        geometry.Point
	dest       geometry.Point
	power      *apd.Decimal
	generation int
	token      uint32
	warning    uint32
	objects    []uint32
}

type doraMark struct {
	castToken uint32
	end       arena.Deadline
	version   int
}

type doraPortal struct {
	id         uint32
	pos        geometry.Point
	power      *apd.Decimal
	end        arena.Deadline
	previous   arena.Deadline
	generation int
}

type doraReactionKey struct {
	p1        uint32
	p2        uint32
	targetID  int
	targetGen int
}

// DoraemonBehavior implements tank 10000080 (Doraemon).
type DoraemonBehavior struct {
	arena.BaseBehavior
	ready          *doraCast
	portals        map[uint32]*doraPortal
	marks          map[string]*doraMark
	reactions      map[doraReactionKey]bool
	passiveReadyAt arena.Deadline
	nextTick       map[arena.ActorGenKey]*arena.Deadline
}

// NewDoraemonBehavior constructs a Doraemon tank behavior.
func NewDoraemonBehavior() arena.TankBehavior {
	return &DoraemonBehavior{
		portals:   make(map[uint32]*doraPortal),
		marks:     make(map[string]*doraMark),
		reactions: make(map[doraReactionKey]bool),
		nextTick:  make(map[arena.ActorGenKey]*arena.Deadline),
	}
}

// ShiftDeadlines shifts active per-cast/mark/portal/tick deadlines during Arena.ShiftAll.
// passiveReadyAt is registered with Arena.RegisterDeadline in OnSpawn and shifted there.
func (t *DoraemonBehavior) ShiftDeadlines(deltaMS int64) {
	for _, mk := range t.marks {
		mk.end.Shift(deltaMS)
	}
	for _, p := range t.portals {
		p.end.Shift(deltaMS)
		p.previous.Shift(deltaMS)
	}
	for _, dl := range t.nextTick {
		dl.Shift(deltaMS)
	}
}

func doraEmitMoveScene(a *arena.Arena, actor *arena.TankActor, dest geometry.IntPoint, speed int16, kind uint8) {
	a.QueueSceneUpdate().Moves = append(a.QueueSceneUpdate().Moves, arena.MoveEvent{
		Owner:     uint32(actor.ID),
		X:         int16(dest.X),
		Y:         int16(dest.Y),
		Speed:     speed,
		Direction: 8,
		Kind:      kind,
	})
}

func doraEffectBlocked(a *arena.Arena, tgt *arena.TankActor, nowMS int64) bool {
	if tgt.InStasis(nowMS) {
		return true
	}
	if eb, ok := tgt.Behavior.(interface {
		EffectBlocked(*arena.Arena, *arena.TankActor, int64) bool
	}); ok && eb.EffectBlocked(a, tgt, nowMS) {
		return true
	}
	return false
}

// HandlesSlot0Cast prevents TankActor.executeCast from falling back to generic physical shots on rejected slot-0 casts.
func (t *DoraemonBehavior) HandlesSlot0Cast() bool { return true }

// IsReady reports whether Doraemon is in 50ms Space ready windup (354301).
func (t *DoraemonBehavior) IsReady() bool { return t.ready != nil }

func (t *DoraemonBehavior) syncCooldownSlots(self *arena.TankActor) {
	if self == nil || self.Cooldowns == nil {
		return
	}
	for slot, skillID := range doraemonSlots {
		cs, ok := self.Cooldowns.Get(slot)
		if !ok {
			self.Cooldowns.Set(slot, &arena.CooldownSlot{Slot: slot, SkillID: skillID})
		} else if cs.SkillID == 0 {
			cs.SkillID = skillID
		}
	}
}

// CooldownPacket returns the MsgSBattleCooldown (1572) packet for slot.
func (t *DoraemonBehavior) CooldownPacket(_ *arena.Arena, self *arena.TankActor, slot int, _ int64) *arena.Packet {
	skillID, ok := doraemonSlots[slot]
	if !ok {
		return nil
	}
	pkt := arena.EncodeCooldown(uint32(skillID), uint8(slot), -1, uint64(max64(0, self.CooldownEnd(slot))), 0, uint32(self.ID))
	return &pkt
}

func (t *DoraemonBehavior) emitCD(a *arena.Arena, self *arena.TankActor, slot int) {
	emitCooldownSlot(a, self, doraemonSlots[slot], slot, -1, self.CooldownEnd(slot), 0, false)
}

func (t *DoraemonBehavior) OnSpawn(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	a.RegisterDeadline(&t.passiveReadyAt)
	t.ready = nil
	t.syncCooldownSlots(self)
	applyBuffIDs(a, self, self, nowMS, 354101)
}

func (t *DoraemonBehavior) IsUntargetable(a *arena.Arena, self *arena.TankActor, nowMS int64) bool {
	return self.HasBuff(354121, nowMS)
}

func (t *DoraemonBehavior) AreaTargetableWhileUntargetable(a *arena.Arena, self *arena.TankActor, nowMS int64) bool {
	return true
}

func (t *DoraemonBehavior) OnDamage(a *arena.Arena, self, source *arena.TankActor, hit arena.HitOutcome, opts arena.DamageOptions, nowMS int64) {
	if !self.Alive || !hit.Applied || hit.Result.HPLoss == nil || hit.Result.HPLoss.Sign() <= 0 {
		return
	}
	applyBuffIDs(a, self, self, nowMS, 354111)
	if self.HP.Cmp(decMulStr(a.DecCtx, self.MaxHP, "0.3")) < 0 && (!t.passiveReadyAt.Active || nowMS >= t.passiveReadyAt.AtMS) {
		t.passiveReadyAt.Set(nowMS + 30000)
		for tmpl := 354121; tmpl <= 354126; tmpl++ {
			applyBuffIDs(a, self, self, nowMS, tmpl)
		}
	}
}

func (t *DoraemonBehavior) endFlight(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	if self.HasBuff(354121, nowMS) {
		removeBuffIDs(a, self, nowMS, 354121, 354122, 354124, 354125, 354126)
		applyBuffIDs(a, self, self, nowMS, 354131)
	}
}

func (t *DoraemonBehavior) SpeedOverride(a *arena.Arena, self *arena.TankActor, nowMS int64) (float64, bool) {
	if t.ready != nil {
		return 0, true
	}
	return 0, false
}

func (t *DoraemonBehavior) Blocked(a *arena.Arena, self *arena.TankActor, action string, nowMS int64) bool {
	return t.ready != nil || t.BaseBehavior.Blocked(a, self, action, nowMS)
}

func (t *DoraemonBehavior) Interrupt(a *arena.Arena, self *arena.TankActor, _ string, nowMS int64) {
	if t.ready != nil {
		a.EmitPacket(arena.EncodeInterrupt(uint32(self.ID), 354301))
		t.ready = nil
	}
	if !self.Alive {
		for _, id := range sortedUint32KeysDora(t.portals) {
			a.RemoveObject(id, false)
		}
		t.portals = make(map[uint32]*doraPortal)
	}
	self.SyncSpeed(a, nowMS)
}

func sortedUint32KeysDora(m map[uint32]*doraPortal) []uint32 {
	out := make([]uint32, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	for i := 0; i < len(out); i++ {
		for j := i + 1; j < len(out); j++ {
			if out[j] < out[i] {
				out[i], out[j] = out[j], out[i]
			}
		}
	}
	return out
}

func (t *DoraemonBehavior) OnControl(a *arena.Arena, self, source *arena.TankActor, buff *arena.BuffInstance, nowMS int64) {
	if t.ready == nil || buff == nil {
		return
	}
	row := buffRow(a.Catalog, buff.TemplateID)
	et := rowInt(row, "nEffectType", 0)
	mask := rowInt(row, "fEffectValB", 0)
	if (et == 35 || et == 66) && (mask == 0 || (mask&4) != 0) {
		t.Interrupt(a, self, "control", nowMS)
	}
}

func (t *DoraemonBehavior) Update(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	active := make(map[uint32]bool)
	for k, v := range t.marks {
		if v.end.AtMS <= nowMS {
			delete(t.marks, k)
		} else {
			active[v.castToken] = true
		}
	}
	for rk := range t.reactions {
		if !active[rk.p1] && !active[rk.p2] {
			delete(t.reactions, rk)
		}
	}
	for k, dl := range t.nextTick {
		if !dl.Active || dl.AtMS <= nowMS {
			delete(t.nextTick, k)
		}
	}
	if t.ready != nil && self.SkillSealed(a, 2, nowMS) {
		t.Interrupt(a, self, "sealed", nowMS)
	}
}

func (t *DoraemonBehavior) mark(a *arena.Arena, self, target *arena.TankActor, cast *doraCast, kind string, nowMS int64) {
	tmpl := 354303
	otherKind := "e"
	otherTmpl := 354208
	if kind == "e" {
		tmpl = 354208
		otherKind = "space"
		otherTmpl = 354303
	}
	applyBuffIDs(a, self, target, nowMS, tmpl)
	if !target.Alive || !target.HasBuff(tmpl, nowMS) {
		return
	}
	key := fmt.Sprintf("%d:%d:%s", target.ID, target.Generation, kind)
	mk := &doraMark{castToken: cast.token, version: target.BuffVersion(tmpl)}
	mk.end.Set(nowMS + 3000)
	t.marks[key] = mk
	otherKey := fmt.Sprintf("%d:%d:%s", target.ID, target.Generation, otherKind)
	other := t.marks[otherKey]
	if other != nil && other.end.AtMS > nowMS && target.HasBuff(otherTmpl, nowMS) && target.BuffVersion(otherTmpl) == other.version {
		p1, p2 := cast.token, other.castToken
		if kind != "e" {
			p1, p2 = other.castToken, cast.token
		}
		idKey := doraReactionKey{p1: p1, p2: p2, targetID: target.ID, targetGen: target.Generation}
		if !t.reactions[idKey] {
			t.reactions[idKey] = true
			dealSchoolDamage(a, self, target, decMulStr(a.DecCtx, target.MaxHP, "0.1"), combatmath.SchoolTrue, 354304, nowMS)
			applyBuffIDs(a, self, target, nowMS, 354304)
		}
	}
}

func (t *DoraemonBehavior) trapTick(a *arena.Arena, ownerID int, cast *doraCast, idx int, nowMS int64) {
	cur, ok := a.Actor(ownerID)
	if !ok {
		return
	}
	for _, tgt := range a.ActorsInOrder() {
		if !tgt.Alive || !tgt.IsAreaTargetable(a, nowMS) || geometry.Dist(tgt.PositionAt(nowMS), cast.pos) > 84 {
			continue
		}
		if tgt.Camp == cur.Camp {
			if tgt.ID == cur.ID && cast.generation != cur.Generation {
				continue
			}
			if tgt.HasBuff(354209, nowMS) || doraEffectBlocked(a, tgt, nowMS) {
				continue
			}
			tgt.Cleanse(a, nowMS)
			_, _ = tgt.RestoreHP(a, decMulStr(a.DecCtx, cast.power, "2.09"), cur, nowMS)
			if rp, ok := tgt.Behavior.(arena.ResourceProvider); ok {
				rp.AddResource(a, tgt, 30, nowMS)
			}
			applyBuffDur(a, cur, tgt, 354209, 3500, nowMS)
			applyBuffDur(a, cur, tgt, 354210, 3500, nowMS)
		} else {
			applyBuffIDs(a, cur, tgt, nowMS, 354203, 354204)
			tKey := arena.ActorGenKey{ID: tgt.ID, Generation: tgt.Generation}
			dl := t.nextTick[tKey]
			if idx > 0 && idx%2 == 0 && (dl == nil || !dl.Active || dl.AtMS <= nowMS) {
				if dl == nil {
					dl = &arena.Deadline{}
					t.nextTick[tKey] = dl
				}
				dl.Set(nowMS + 500)
				out, _ := cur.Damage(a, tgt, decMulStr(a.DecCtx, cast.power, "0.5"), arena.DamageOptions{
					School:   combatmath.SchoolEnergy,
					SkillID:  354201,
					Periodic: true,
				}, nowMS)
				if out.Applied && out.Result.HPLoss != nil && out.Result.HPLoss.Sign() > 0 {
					t.mark(a, cur, tgt, cast, "e", nowMS)
				}
			}
		}
	}
	if idx == 12 {
		for _, id := range cast.objects {
			a.RemoveObject(id, false)
		}
	} else {
		a.Queue(nowMS+250, func(ar *arena.Arena, dueMS int64) {
			t.trapTick(ar, ownerID, cast, idx+1, dueMS)
		})
	}
}

func (t *DoraemonBehavior) HandleFlight(a *arena.Arena, self *arena.TankActor, proj *arena.FlightProjectile, nowMS int64) bool {
	if proj.SkillTemplate != 354301 && proj.SkillTemplate != 354401 {
		return false
	}
	if proj.SkillTemplate == 354301 {
		total := float64(max64(1, proj.Finish.AtMS-proj.Begin.AtMS))
		pA := geometry.PointAt(proj.Start, proj.End, float64(proj.Previous.AtMS-proj.Begin.AtMS)/total)
		pB := geometry.PointAt(proj.Start, proj.End, math.Min(1.0, float64(nowMS-proj.Begin.AtMS)/total))
		for _, tgt := range a.ActorsInOrder() {
			if tgt.Alive && tgt.Camp != self.Camp && !tgt.IsUntargetable(a, nowMS) {
				if _, okC := arena.ActorContact(pA, pB, tgt, proj.Previous.AtMS, nowMS, geometry.TankContactRadius); okC {
					if a.CheckAbsorbed(self, proj, pA, pB, proj.Previous.AtMS, nowMS) || self.ProjectileBlockedInArena(a, tgt, proj.Basic, nowMS) {
						if cast, okC2 := proj.Context.(*doraCast); okC2 {
							a.RemoveObject(cast.warning, false)
						}
						a.UnregisterProjectile(proj.ID)
						a.QueueSceneUpdate().ExpiredBullets = append(a.QueueSceneUpdate().ExpiredBullets, proj.ID)
						return true
					}
				}
			}
		}
	}
	if nowMS < proj.Finish.AtMS {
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
	a.UnregisterProjectile(proj.ID)
	a.QueueSceneUpdate().BlownBullets = append(a.QueueSceneUpdate().BlownBullets, proj.ID)
	if proj.SkillTemplate == 354401 {
		if !self.Alive || self.Generation != proj.SourceGeneration {
			return true
		}
		id := a.AddObject(354401, self.Camp, self.ID, intPoint(proj.End))
		p := &doraPortal{id: id, pos: proj.End, power: proj.Power, generation: self.Generation}
		p.end.Set(nowMS + 4000)
		p.previous.Set(nowMS)
		t.portals[id] = p
		t.stepPortal(a, self.ID, p, nowMS+50)
		return true
	}
	cast, _ := proj.Context.(*doraCast)
	if cast != nil {
		a.RemoveObject(cast.warning, false)
	}
	power := proj.Power
	if cast != nil && cast.power != nil {
		power = cast.power
	}
	for _, tgt := range a.ActorsInOrder() {
		if !tgt.Alive || tgt.Camp == self.Camp || !tgt.IsAreaTargetable(a, nowMS) || geometry.Dist(proj.End, tgt.PositionAt(nowMS)) > 168 {
			continue
		}
		dealSchoolDamage(a, self, tgt, decMulStr(a.DecCtx, power, "3.35"), combatmath.SchoolEnergy, 354301, nowMS)
		if a.Finished() {
			return true
		}
		if tgt.Alive && !tgt.CCImmune(a, false, nowMS) {
			origin := ptFromInt(tgt.PrepareDisplacement(a, nowMS, false, false))
			pDest := tgt.MoveDestination(a, origin, proj.End, nowMS)
			tgt.Position = pDest
			tgt.Motion = nil
			doraEmitMoveScene(a, tgt, pDest, 0, 5)
		}
		t.mark(a, self, tgt, cast, "space", nowMS)
	}
	return true
}

func (t *DoraemonBehavior) stepPortal(a *arena.Arena, ownerID int, p *doraPortal, atMS int64) {
	a.Queue(atMS, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(ownerID)
		if !ok || t.portals[p.id] != p {
			return
		}
		var best *arena.TankActor
		bestF := math.Inf(1)
		for _, tgt := range ar.ActorsInOrder() {
			if !tgt.Alive || tgt.Camp != cur.Camp || tgt.NPCTemplateID != 0 || tgt.IsNPC || tgt.IsSummon || tgt.IsMapObject || tgt.IsUntargetable(ar, dueMS) {
				continue
			}
			if f, okC := geometry.CircleContact(tgt.PositionAt(p.previous.AtMS), tgt.PositionAt(dueMS), p.pos, p.pos, 72); okC {
				if best == nil || f < bestF || (f == bestF && tgt.ID < best.ID) {
					bestF = f
					best = tgt
				}
			}
		}
		if best != nil {
			delete(t.portals, p.id)
			ar.RemoveObject(p.id, true)
			best.PrepareDisplacement(ar, dueMS, false, false)
			if best.Behavior != nil {
				best.Behavior.Interrupt(ar, best, "portal", dueMS)
			}
			best.Position = intPoint(best.PositionAt(dueMS))
			best.Motion = nil
			applyBuffIDs(ar, cur, best, dueMS, 354404)
			best.DoraTravel = p.id
			tID := best.ID
			tGen := best.Generation
			savedPos := ptFromInt(best.Position)
			doraEmitMoveScene(ar, best, best.Position, 0, 5)
			best.SyncSpeed(ar, dueMS)
			ar.Queue(dueMS+1000, func(a2 *arena.Arena, eMS int64) {
				tgt2, ok2 := a2.Actor(tID)
				if !ok2 || !tgt2.Alive || tgt2.Generation != tGen || tgt2.DoraTravel != p.id {
					return
				}
				tgt2.DoraTravel = 0
				dest := savedPos
				c2, okC := a2.Actor(ownerID)
				if okC && c2.Alive && c2.Generation == p.generation {
					dest = c2.PositionAt(eMS)
				}
				bDest := tgt2.BlinkDestination(a2, tgt2.PositionAt(eMS), dest, eMS)
				tgt2.Position = bDest
				tgt2.Motion = nil
				tgt2.PortalSafeUntil.Set(eMS + 500)
				removeBuffIDs(a2, tgt2, eMS, 354404)
				doraEmitMoveScene(a2, tgt2, bDest, 0, 5)
				_, _ = tgt2.RestoreHP(a2, decMulStr(a2.DecCtx, p.power, "2.13"), c2, eMS)
				tgt2.SyncSpeed(a2, eMS)
			})
			return
		}
		if dueMS >= p.end.AtMS {
			delete(t.portals, p.id)
			ar.RemoveObject(p.id, false)
			return
		}
		p.previous.Set(dueMS)
		t.stepPortal(ar, ownerID, p, min64(dueMS+50, p.end.AtMS))
	})
}

func (t *DoraemonBehavior) Cast(a *arena.Arena, self *arena.TankActor, req arena.CastRequest, nowMS int64) bool {
	slot := req.Slot
	skillID, ok := doraemonSlots[slot]
	if !ok || self.Blocked(a, "attack", nowMS) || self.SkillSealed(a, slot, nowMS) || nowMS < self.CooldownEnd(slot) {
		return false
	}
	start := ptFromInt(req.Start)
	dest := ptFromInt(req.Dest)
	if slot == 0 && start == dest {
		return false
	}
	power := self.CombatStat(a, "iEgAtk", nowMS)
	baseCD := map[int]int64{0: self.FireIntervalMS(a, nowMS), 1: 8000, 2: 25000, 10: 8000}[slot]
	self.SetCooldown(slot, skillID, nowMS+self.SkillCooldown(a, baseCD, slot))
	if a.ActiveCaster != self {
		t.emitCD(a, self, slot)
	}
	if slot != 0 {
		t.endFlight(a, self, nowMS)
	}
	if slot == 0 {
		self.Shoot(a, dest, arena.ShootOptions{
			SkillTemplate: 354100,
			School:        combatmath.SchoolEnergy,
			Basic:         true,
			Raw:           power,
			Start:         &start,
		}, nowMS)
		return true
	}
	maxD := 480.0
	if slot == 10 {
		maxD = 600.0
	}
	dest = aimedPoint(start, dest, maxD, false)
	if slot == 10 {
		if fp, ok := a.FreePosition(dest, nowMS, nil); ok {
			dest = ptFromInt(fp)
		} else {
			dest = start
		}
		self.Shoot(a, dest, arena.ShootOptions{
			SkillTemplate: 354401,
			School:        combatmath.SchoolEnergy,
			Raw:           zeroDecimal(),
			Start:         &start,
			Power:         power,
			FixedDest:     true,
			ThroughWalls:  true,
		}, nowMS)
		return true
	}
	cast := &doraCast{
		slot:       slot,
		pos:        dest,
		dest:       dest,
		power:      power,
		generation: self.Generation,
		token:      a.NewObjectID(2),
	}
	ownerID := self.ID
	if slot == 1 {
		id1 := a.AddObject(354201, self.Camp, self.ID, intPoint(dest))
		id2 := a.AddObject(354202, self.Camp, self.ID, intPoint(dest))
		cast.objects = append(cast.objects, id1)
		cast.warning = id2
		a.Queue(nowMS+500, func(ar *arena.Arena, dueMS int64) {
			ar.RemoveObject(cast.warning, false)
			cur, ok := ar.Actor(ownerID)
			if !ok {
				return
			}
			id3 := ar.AddObject(354203, cur.Camp, cur.ID, intPoint(cast.pos))
			cast.objects = append(cast.objects, id3)
			t.trapTick(ar, ownerID, cast, 0, dueMS)
		})
		self.SyncSpeed(a, nowMS)
	} else {
		self.Position = self.PrepareDisplacement(a, nowMS, false, false)
		self.Motion = nil
		t.ready = cast
		wID := a.AddObject(354305, self.Camp, self.ID, intPoint(dest))
		cast.warning = wID
		a.Queue(nowMS+700, func(ar *arena.Arena, dueMS int64) {
			ar.RemoveObject(wID, false)
		})
		a.Queue(nowMS+50, func(ar *arena.Arena, dueMS int64) {
			cur, ok := ar.Actor(ownerID)
			if !ok || t.ready != cast || !cur.Alive || cur.Generation != cast.generation {
				return
			}
			t.ready = nil
			cur.SyncSpeed(ar, dueMS)
			cStart := cur.PositionAt(dueMS)
			cur.Shoot(ar, cast.dest, arena.ShootOptions{
				SkillTemplate: 354301,
				School:        combatmath.SchoolEnergy,
				Raw:           zeroDecimal(),
				Start:         &cStart,
				Power:         cast.power,
				FixedDest:     true,
				ThroughWalls:  true,
				Context:       cast,
			}, dueMS)
		})
		emitSkillReadyScene(a, self, 354301, start, dest, 0)
		self.SyncSpeed(a, nowMS)
	}
	return true
}
