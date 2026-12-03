package tanks

import (
	"math"
	"sort"

	"github.com/cockroachdb/apd/v3"

	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/combatmath"
	"github.com/bangbang/server-go/internal/domain/geometry"
)

var spiderSlots = map[int]int{0: 303100, 1: 303201, 2: 303301, 10: 303401}

type spiderWeb struct {
	id    uint32
	pos   geometry.Point
	power *apd.Decimal
	end   arena.Deadline
}

type spiderDot struct {
	end     arena.Deadline
	power   *apd.Decimal
	version int
}

type spiderField struct {
	id       uint32
	pos      geometry.Point
	power    *apd.Decimal
	begin    arena.Deadline
	end      arena.Deadline
	previous arena.Deadline
}

type spiderDash struct {
	power    *apd.Decimal
	previous arena.Deadline
	end      arena.Deadline
	hits     map[arena.ActorGenKey]bool
}

type spiderPull struct {
	targetID  int
	targetGen int
	previous  arena.Deadline
	end       arena.Deadline
}

// SpiderBehavior implements tank 10000008 (Spider Man).
type SpiderBehavior struct {
	arena.BaseBehavior
	rCount       int
	rNextCharge  arena.Deadline
	webs         map[uint32]*spiderWeb
	fields       map[uint32]*spiderField
	webDots      map[arena.ActorGenKey]*spiderDot
	dash         *spiderDash
	inDealEnergy bool
}

// NewSpiderBehavior constructs a Spider tank behavior.
func NewSpiderBehavior() arena.TankBehavior {
	return &SpiderBehavior{
		rCount:  3,
		webs:    make(map[uint32]*spiderWeb),
		fields:  make(map[uint32]*spiderField),
		webDots: make(map[arena.ActorGenKey]*spiderDot),
	}
}

func (t *SpiderBehavior) HandlesSlot0Cast() bool {
	return true
}

func (t *SpiderBehavior) Init(a *arena.Arena, self *arena.TankActor) {
	a.RegisterDeadline(&t.rNextCharge)
}

func (t *SpiderBehavior) syncRCharge(self *arena.TankActor) {
	if self == nil || self.Cooldowns == nil {
		return
	}
	for _, s := range []int{0, 1, 2, 10} {
		sk := spiderSlots[s]
		cs, ok := self.Cooldowns.Get(s)
		if !ok {
			cs = &arena.CooldownSlot{Slot: s, SkillID: sk}
			self.Cooldowns.Set(s, cs)
		} else if cs.SkillID == 0 {
			cs.SkillID = sk
		}
	}
	cs, ok := self.Cooldowns.Get(10)
	if !ok {
		return
	}
	if cs.Charges == nil {
		cs.Charges = &combatmath.Charges{Maximum: 3}
	}
	cs.Charges.Available = t.rCount
	if t.rNextCharge.Active {
		cs.NextCharge.Set(t.rNextCharge.AtMS)
	} else {
		cs.NextCharge.Clear()
	}
}

func (t *SpiderBehavior) emitCD(a *arena.Arena, self *arena.TankActor, slot int, changed bool, nowMS int64) {
	if a.ActiveCaster == self && !changed && slot == a.CurrentSlot {
		return
	}
	sk := spiderSlots[slot]
	if slot == 0 && self.HasBuff(303113, nowMS) {
		sk = 303131
	}
	cnt := int8(-1)
	var next int64
	if slot == 10 {
		cnt = int8(t.rCount)
		next = t.rNextCharge.AtMS
	}
	emitCooldownSlot(a, self, sk, slot, cnt, self.CooldownEnd(slot), next, changed)
}

// CooldownPacket returns the active cooldown packet for slot, overriding slot 0
// with 303131 when buff 303113 is active and slot 10 with charge count/timer.
func (t *SpiderBehavior) CooldownPacket(_ *arena.Arena, self *arena.TankActor, slot int, nowMS int64) *arena.Packet {
	sk, ok := spiderSlots[slot]
	if !ok {
		return nil
	}
	if slot == 0 && self.HasBuff(303113, nowMS) {
		sk = 303131
	}
	cnt := int8(-1)
	var next int64
	if slot == 10 {
		cnt = int8(t.rCount)
		next = t.rNextCharge.AtMS
	}
	pkt := arena.EncodeCooldown(uint32(sk), uint8(slot), cnt, uint64(self.CooldownEnd(slot)), uint64(next), uint32(self.ID))
	return &pkt
}

func (t *SpiderBehavior) resource(a *arena.Arena, self *arena.TankActor, delta int, nowMS int64) {
	if self.InStasis(nowMS) {
		return
	}
	maxMP := rowInt(self.Stats, "iMp", 100)
	old := self.MP
	next := old + delta
	if next < 0 {
		next = 0
	} else if next > maxMP {
		next = maxMP
	}
	self.MP = next
	if next != old {
		a.QueueSceneUpdate().MP = append(a.QueueSceneUpdate().MP, arena.ValueEvent{Owner: uint32(self.ID), Value: int32(next)})
	}
}

func (t *SpiderBehavior) OnSpawn(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	a.RegisterDeadline(&t.rNextCharge)
	t.syncRCharge(self)
	self.MP = rowInt(self.Stats, "iMp", 100)
	a.QueueSceneUpdate().MP = append(a.QueueSceneUpdate().MP, arena.ValueEvent{Owner: uint32(self.ID), Value: int32(self.MP)})
	applyBuffIDs(a, self, self, nowMS, 303101, 303102)
	t.stepRegen(a, self.ID, self.Generation, nowMS+1000)
}

func (t *SpiderBehavior) stepRegen(a *arena.Arena, ownerID, gen int, atMS int64) {
	a.Queue(atMS, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(ownerID)
		if !ok || !cur.Alive || cur.Generation != gen {
			return
		}
		t.stepRegen(ar, ownerID, gen, dueMS+1000)
		t.resource(ar, cur, rowInt(cur.Stats, "iMpRecover", 10), dueMS)
	})
}

func (t *SpiderBehavior) RemoveBuff(a *arena.Arena, self *arena.TankActor, buff *arena.BuffInstance, nowMS int64) {
	if buff != nil && buff.TemplateID == 303113 {
		t.emitCD(a, self, 0, true, nowMS)
		t.emitCD(a, self, 0, false, nowMS)
	}
}

func (t *SpiderBehavior) Update(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	if t.rNextCharge.Active && nowMS >= t.rNextCharge.AtMS {
		for t.rCount < 3 && nowMS >= t.rNextCharge.AtMS {
			t.rCount++
			if t.rCount < 3 {
				t.rNextCharge.Set(t.rNextCharge.AtMS + self.SkillCooldown(a, 6000, -1))
			} else {
				t.rNextCharge.Clear()
			}
		}
		t.syncRCharge(self)
		t.emitCD(a, self, 10, false, nowMS)
	}
}

func (t *SpiderBehavior) Interrupt(a *arena.Arena, self *arena.TankActor, _ string, nowMS int64) {
	if t.dash != nil {
		t.dash = nil
		removeBuffIDs(a, self, nowMS, 303202, 303203)
	}
	if !self.Alive {
		wKeys := make([]uint32, 0, len(t.webs))
		for k := range t.webs {
			wKeys = append(wKeys, k)
		}
		sort.SliceStable(wKeys, func(i, j int) bool { return wKeys[i] < wKeys[j] })
		for _, k := range wKeys {
			a.RemoveObject(t.webs[k].id, false)
		}
		fKeys := make([]uint32, 0, len(t.fields))
		for k := range t.fields {
			fKeys = append(fKeys, k)
		}
		sort.SliceStable(fKeys, func(i, j int) bool { return fKeys[i] < fKeys[j] })
		for _, k := range fKeys {
			a.RemoveObject(t.fields[k].id, false)
		}
		t.webs = make(map[uint32]*spiderWeb)
		t.fields = make(map[uint32]*spiderField)
		t.webDots = make(map[arena.ActorGenKey]*spiderDot)
	}
}

func (t *SpiderBehavior) dealEnergy(a *arena.Arena, self, target *arena.TankActor, raw *apd.Decimal, periodic bool, nowMS int64) {
	prev := t.inDealEnergy
	t.inDealEnergy = true
	out, _ := self.Damage(a, target, raw, arena.DamageOptions{
		School:   combatmath.SchoolEnergy,
		Periodic: periodic,
	}, nowMS)
	t.inDealEnergy = prev
	if out.Applied && out.Result.HPLoss != nil && out.Result.HPLoss.Sign() > 0 && self.Alive {
		applyBuffIDs(a, self, self, nowMS, 303121, 303122)
	}
}

// OnDamageDealt grants passive penetration/speed stacks (303121/303122) for non-dealEnergy skill damage (e.g. guild skills).
func (t *SpiderBehavior) OnDamageDealt(a *arena.Arena, self, _ *arena.TankActor, out arena.HitOutcome, opts arena.DamageOptions, nowMS int64) {
	if !t.inDealEnergy && !opts.Basic && out.Applied && out.Result.HPLoss != nil && out.Result.HPLoss.Sign() > 0 && self.Alive {
		applyBuffIDs(a, self, self, nowMS, 303121, 303122)
	}
}

func (t *SpiderBehavior) spawnWeb(a *arena.Arena, self *arena.TankActor, pos geometry.Point, power *apd.Decimal, nowMS int64) {
	id := a.AddObject(303402, self.Camp, self.ID, intPoint(pos))
	w := &spiderWeb{id: id, pos: pos, power: power}
	w.end.Set(nowMS + 8000)
	a.RegisterDeadline(&w.end)
	t.webs[id] = w
	t.stepWebTick(a, self.ID, id, nowMS)
}

func (t *SpiderBehavior) stepWebTick(a *arena.Arena, ownerID int, tok uint32, atMS int64) {
	a.Queue(atMS, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(ownerID)
		w, okW := t.webs[tok]
		if !ok || !okW {
			return
		}
		if dueMS >= w.end.AtMS {
			delete(t.webs, tok)
			ar.RemoveObject(w.id, false)
			return
		}
		for _, tgt := range ar.ActorsInOrder() {
			if !tgt.Alive || tgt.Camp == cur.Camp || geometry.Dist(w.pos, tgt.PositionAt(dueMS)) > 72 {
				continue
			}
			t.webContact(ar, cur, tgt, w, dueMS)
		}
		t.stepWebTick(ar, ownerID, tok, min64(dueMS+100, w.end.AtMS))
	})
}

func (t *SpiderBehavior) webContact(a *arena.Arena, self, target *arena.TankActor, w *spiderWeb, nowMS int64) {
	if target.Behavior != nil && target.Behavior.RejectBuff(a, target, arena.BuffSpec{TemplateID: 303403, EffectType: 201, SourceID: self.ID}, nowMS) {
		return
	}
	key := arena.ActorGenKey{ID: target.ID, Generation: target.Generation}
	dot := t.webDots[key]
	valid := dot != nil && dot.end.AtMS >= nowMS && target.BuffVersion(303403) == dot.version
	applyBuffIDs(a, self, target, nowMS, 303403, 303404, 303405)
	applyBuffIDs(a, self, self, nowMS, 303406)
	if !target.HasBuff(303403, nowMS) || target.BuffSource(303403) != self.ID {
		return
	}
	if !valid {
		dot = &spiderDot{power: w.power, version: target.BuffVersion(303403)}
		dot.end.Set(nowMS + 2000)
		a.RegisterDeadline(&dot.end)
		t.webDots[key] = dot
		t.stepWebDot(a, self.ID, key, dot, nowMS+1000)
	}
	dot.end.Set(nowMS + 2000)
	dot.power = w.power
	dot.version = target.BuffVersion(303403)
}

func (t *SpiderBehavior) stepWebDot(a *arena.Arena, ownerID int, key arena.ActorGenKey, dot *spiderDot, atMS int64) {
	a.Queue(atMS, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(ownerID)
		tgt, okT := ar.Actor(key.ID)
		if !ok || t.webDots[key] != dot || !okT || !tgt.Alive || tgt.Generation != key.Generation || dueMS > dot.end.AtMS || tgt.BuffVersion(303403) != dot.version {
			return
		}
		t.stepWebDot(ar, ownerID, key, dot, dueMS+1000)
		t.dealEnergy(ar, cur, tgt, decMulStr(ar.DecCtx, dot.power, "0.5"), true, dueMS)
	})
}

func (t *SpiderBehavior) clipped(a *arena.Arena, start, dest geometry.Point) geometry.Point {
	d := ptFromInt(a.Map.ClampTankPosition(dest))
	if wf, ok := a.Map.WallContact(start, d, 36, nil, false); ok {
		d = geometry.PointAt(start, d, math.Max(0, wf-0.001))
	}
	return roundPoint(d)
}

func (t *SpiderBehavior) OnBulletHit(a *arena.Arena, self, target *arena.TankActor, proj *arena.FlightProjectile, _ arena.HitOutcome, nowMS int64) {
	if proj.SkillTemplate != 303131 || !self.Alive || !target.Alive || self.Generation != proj.SourceGeneration || a.Finished() {
		return
	}
	applyBuffIDs(a, self, self, nowMS, 303136)
	pA := self.PositionAt(nowMS)
	pB := target.PositionAt(nowMS)
	dist := geometry.Dist(pA, pB)
	if dist <= 72 || target.CCImmune(a, false, nowMS) {
		return
	}
	half := (dist - 72.0) / 2.0
	ends := []struct {
		actor *arena.TankActor
		dest  geometry.Point
	}{
		{self, t.clipped(a, pA, geometry.PointAt(pA, pB, half/dist))},
		{target, t.clipped(a, pB, geometry.PointAt(pB, pA, half/dist))},
	}
	for _, item := range ends {
		origin := item.actor.PositionAt(nowMS)
		dur := item.actor.SetMotion(a, origin, item.dest, 720, 8, 3, nowMS)
		item.actor.ForcedUntil.Set(nowMS + dur)
		if item.actor.Behavior != nil {
			item.actor.Behavior.Interrupt(a, item.actor, "pull", nowMS)
		}
		if item.actor.Motion != nil {
			emitMoveScene(a, item.actor, intPoint(item.actor.Motion.Dest), 720, 3)
		}
		if item.actor.ID == target.ID {
			for _, tmpl := range []int{303132, 303133, 303134, 303135} {
				applyBuffDur(a, self, target, tmpl, dur, nowMS)
			}
			pull := &spiderPull{targetID: target.ID, targetGen: target.Generation}
			pull.previous.Set(nowMS)
			pull.end.Set(nowMS + dur)
			a.RegisterDeadline(&pull.previous, &pull.end)
			t.stepPullWeb(a, self.ID, pull, nowMS+min64(20, dur))
		}
	}
}

func (t *SpiderBehavior) stepPullWeb(a *arena.Arena, ownerID int, pull *spiderPull, atMS int64) {
	a.Queue(atMS, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(ownerID)
		tgt, okT := ar.Actor(pull.targetID)
		if !ok || !okT || !tgt.Alive || tgt.Generation != pull.targetGen {
			return
		}
		start := tgt.PositionAt(pull.previous.AtMS)
		end := tgt.PositionAt(dueMS)
		for _, w := range t.webs {
			if _, okC := geometry.CircleContact(start, end, w.pos, w.pos, 72); okC {
				applyBuffIDs(ar, cur, tgt, dueMS, 303141)
				return
			}
		}
		pull.previous.Set(dueMS)
		if dueMS < pull.end.AtMS {
			t.stepPullWeb(ar, ownerID, pull, min64(dueMS+20, pull.end.AtMS))
		}
	})
}

func (t *SpiderBehavior) HandleFlight(a *arena.Arena, self *arena.TankActor, proj *arena.FlightProjectile, nowMS int64) bool {
	if proj.SkillTemplate != 303401 {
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
	wallFrac, hasWall := a.Map.WallContact(start, end, 0, nil, false)
	var best *arena.TankActor
	bestF := math.Inf(1)
	for _, tgt := range a.ActorsInOrder() {
		if !tgt.Alive || tgt.Camp == self.Camp {
			continue
		}
		if f, ok := arena.ActorContact(start, end, tgt, proj.Previous.AtMS, nowMS, geometry.TankContactRadius); ok && (!hasWall || f < wallFrac) {
			if best == nil || f < bestF || (f == bestF && tgt.ID < best.ID) {
				bestF = f
				best = tgt
			}
		}
	}
	if best != nil {
		if self.ProjectileBlockedInArena(a, best, proj.Basic, nowMS) {
			a.UnregisterProjectile(proj.ID)
			a.QueueSceneUpdate().ExpiredBullets = append(a.QueueSceneUpdate().ExpiredBullets, proj.ID)
			return true
		}
		t.dealEnergy(a, self, best, proj.Raw, false, nowMS)
	}
	if best != nil || hasWall || nowMS >= proj.Finish.AtMS {
		frac := 1.0
		if best != nil {
			frac = bestF
		} else if hasWall {
			frac = wallFrac
		}
		pos := roundPoint(geometry.PointAt(start, end, frac))
		a.UnregisterProjectile(proj.ID)
		a.QueueSceneUpdate().BlownBullets = append(a.QueueSceneUpdate().BlownBullets, proj.ID)
		if self.Alive && self.Generation == proj.SourceGeneration {
			t.spawnWeb(a, self, pos, proj.Power, nowMS)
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

func (t *SpiderBehavior) Cast(a *arena.Arena, self *arena.TankActor, req arena.CastRequest, nowMS int64) bool {
	slot := req.Slot
	skillID, ok := spiderSlots[slot]
	if !ok || self.Blocked(a, "attack", nowMS) || self.SkillSealed(a, slot, nowMS) || nowMS < self.CooldownEnd(slot) {
		return false
	}
	start := ptFromInt(req.Start)
	dest := ptFromInt(req.Dest)
	if slot != 2 && (!a.Map.Inside(dest) || start == dest) {
		return false
	}
	if (slot == 1 && (self.MP < 25 || t.dash != nil)) || (slot == 10 && t.rCount == 0) {
		return false
	}
	if slot == 0 && self.HasBuff(303112, nowMS) {
		return false
	}
	power := self.CombatStat(a, "iEgAtk", nowMS)
	baseCD := map[int]int64{0: self.FireIntervalMS(a, nowMS), 1: 8000, 2: 25000, 10: 1500}[slot]
	self.SetCooldown(slot, skillID, nowMS+self.SkillCooldown(a, baseCD, slot))
	if slot != 0 {
		applyBuffIDs(a, self, self, nowMS, 303111)
	}
	ownerID := self.ID
	gen := self.Generation
	switch slot {
	case 0:
		if self.HasBuff(303113, nowMS) {
			removeBuffIDs(a, self, nowMS, 303113)
			a.Queue(nowMS+100, func(ar *arena.Arena, dueMS int64) {
				cur, ok := ar.Actor(ownerID)
				if ok && cur.Alive && cur.Generation == gen && !cur.Blocked(ar, "attack", dueMS) {
					cur.Shoot(ar, dest, arena.ShootOptions{
						SkillTemplate: 303131,
						School:        combatmath.SchoolEnergy,
						Basic:         true,
						Raw:           decMulStr(ar.DecCtx, power, "1.5"),
						Start:         &start,
						Power:         power,
					}, dueMS)
				}
			})
		} else {
			self.Shoot(a, dest, arena.ShootOptions{
				SkillTemplate: 303100,
				School:        combatmath.SchoolEnergy,
				Basic:         true,
				Raw:           power,
				Start:         &start,
			}, nowMS)
		}
	case 10:
		t.rCount--
		if !t.rNextCharge.Active {
			t.rNextCharge.Set(nowMS + self.SkillCooldown(a, 6000, -1))
		}
		t.syncRCharge(self)
		applyBuffIDs(a, self, self, nowMS, 303112, 303113)
		t.emitCD(a, self, 0, true, nowMS)
		t.emitCD(a, self, 0, false, nowMS)
		a.Queue(nowMS+100, func(ar *arena.Arena, dueMS int64) {
			cur, ok := ar.Actor(ownerID)
			if ok && cur.Alive && cur.Generation == gen && !cur.Blocked(ar, "attack", dueMS) {
				cur.Shoot(ar, dest, arena.ShootOptions{
					SkillTemplate: 303401,
					School:        combatmath.SchoolEnergy,
					Raw:           decMulStr(ar.DecCtx, power, "1.05"),
					Start:         &start,
					Power:         power,
				}, dueMS)
			}
		})
	case 1:
		t.resource(a, self, -25, nowMS)
		dashDest := t.clipped(a, start, geometry.PointAt(start, dest, 360.0/geometry.Dist(start, dest)))
		dur := self.SetMotion(a, start, dashDest, 720, 8, 3, nowMS)
		finalDest := dashDest
		if self.Motion != nil {
			finalDest = self.Motion.Dest
		}
		self.ForcedUntil.Set(nowMS + dur)
		dash := &spiderDash{power: power, hits: make(map[arena.ActorGenKey]bool)}
		dash.previous.Set(nowMS)
		dash.end.Set(nowMS + dur)
		a.RegisterDeadline(&dash.previous, &dash.end)
		t.dash = dash
		applyBuffDur(a, self, self, 303202, dur, nowMS)
		applyBuffDur(a, self, self, 303203, dur, nowMS)
		emitMoveScene(a, self, intPoint(finalDest), 720, 3)
		emitSkillScene(a, self, 303201, start, finalDest, 0)
		t.stepDash(a, ownerID, dash, nowMS+min64(20, dur))
	case 2:
		id := a.AddObject(303311, self.Camp, self.ID, intPoint(start))
		f := &spiderField{id: id, pos: start, power: power}
		f.begin.Set(nowMS + 500)
		f.end.Set(nowMS + 6500)
		f.previous.Set(nowMS + 500)
		a.RegisterDeadline(&f.begin, &f.end, &f.previous)
		t.fields[id] = f
		tok := id
		a.Queue(nowMS+500, func(ar *arena.Arena, dueMS int64) {
			cur, ok := ar.Actor(ownerID)
			fld, okF := t.fields[tok]
			if !ok || !okF {
				return
			}
			ar.RemoveObject(fld.id, true)
			fld.id = ar.AddObject(303301, cur.Camp, cur.ID, intPoint(fld.pos))
			fld.previous.Set(dueMS)
			for off := int64(1000); off <= 6000; off += 1000 {
				ar.Queue(dueMS+off, func(a2 *arena.Arena, dMS int64) {
					c2, ok2 := a2.Actor(ownerID)
					f2, okF2 := t.fields[tok]
					if !ok2 || !okF2 {
						return
					}
					for _, tgt := range a2.ActorsInOrder() {
						if !tgt.Alive || tgt.Camp == c2.Camp || geometry.Dist(f2.pos, tgt.PositionAt(dMS)) > 300 {
							continue
						}
						t.dealEnergy(a2, c2, tgt, decMulStr(a2.DecCtx, f2.power, "0.6"), true, dMS)
					}
					if geometry.Dist(f2.pos, c2.PositionAt(dMS)) <= 300 {
						t.resource(a2, c2, 20, dMS)
					}
				})
			}
			t.stepFieldClock(ar, ownerID, tok, dueMS+20)
			t.stepFieldPresence(ar, ownerID, tok, dueMS)
			ar.Queue(dueMS+6000, func(a2 *arena.Arena, eMS int64) {
				if c2, ok2 := a2.Actor(ownerID); ok2 {
					t.fieldClock(a2, c2, tok, eMS)
				}
				if f2, okF2 := t.fields[tok]; okF2 {
					delete(t.fields, tok)
					a2.RemoveObject(f2.id, true)
				}
			})
		})
		emitSkillScene(a, self, 303301, start, start, self.ID)
	}
	t.emitCD(a, self, slot, false, nowMS)
	return true
}

func (t *SpiderBehavior) stepDash(a *arena.Arena, ownerID int, dash *spiderDash, atMS int64) {
	a.Queue(atMS, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(ownerID)
		if !ok || t.dash != dash || !cur.Alive {
			return
		}
		start := cur.PositionAt(dash.previous.AtMS)
		end := cur.PositionAt(dueMS)
		for _, tgt := range ar.ActorsInOrder() {
			if !tgt.Alive || tgt.Camp == cur.Camp {
				continue
			}
			key := arena.ActorGenKey{ID: tgt.ID, Generation: tgt.Generation}
			if dash.hits[key] {
				continue
			}
			if _, okC := arena.ActorContact(start, end, tgt, dash.previous.AtMS, dueMS, 72.0); !okC {
				continue
			}
			dash.hits[key] = true
			t.dealEnergy(ar, cur, tgt, decMulStr(ar.DecCtx, dash.power, "2.46"), false, dueMS)
			applyBuffIDs(ar, cur, tgt, dueMS, 303213, 303214, 303215)
			t.resource(ar, cur, 25, dueMS)
			_, _ = cur.RestoreHP(ar, decMulStr(ar.DecCtx, dash.power, "0.75"), cur, dueMS)
		}
		wKeys := make([]uint32, 0, len(t.webs))
		for k := range t.webs {
			wKeys = append(wKeys, k)
		}
		sort.SliceStable(wKeys, func(i, j int) bool { return wKeys[i] < wKeys[j] })
		for _, wTok := range wKeys {
			w := t.webs[wTok]
			if _, okC := geometry.CircleContact(start, end, w.pos, w.pos, 144); okC {
				delete(t.webs, wTok)
				ar.RemoveObject(w.id, true)
				cur.SetCooldown(1, 303201, dueMS)
				t.emitCD(ar, cur, 1, false, dueMS)
			}
		}
		if dueMS >= dash.end.AtMS {
			t.dash = nil
			removeBuffIDs(ar, cur, dueMS, 303202, 303203)
			return
		}
		dash.previous.Set(dueMS)
		t.stepDash(ar, ownerID, dash, min64(dueMS+20, dash.end.AtMS))
	})
}

func (t *SpiderBehavior) stepFieldPresence(a *arena.Arena, ownerID int, tok uint32, atMS int64) {
	a.Queue(atMS, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(ownerID)
		fld, okF := t.fields[tok]
		if !ok || !okF || dueMS >= fld.end.AtMS {
			return
		}
		for _, tgt := range ar.ActorsInOrder() {
			if !tgt.Alive || tgt.Camp == cur.Camp || geometry.Dist(fld.pos, tgt.PositionAt(dueMS)) > 300 {
				continue
			}
			applyBuffIDs(ar, cur, tgt, dueMS, 303303, 303305)
		}
		t.stepFieldPresence(ar, ownerID, tok, dueMS+500)
	})
}

func (t *SpiderBehavior) fieldClock(a *arena.Arena, self *arena.TankActor, tok uint32, nowMS int64) {
	fld, ok := t.fields[tok]
	if !ok {
		return
	}
	if geometry.Dist(fld.pos, self.PositionAt(nowMS)) <= 300 {
		extra := (nowMS - fld.previous.AtMS) * 2
		for _, slot := range []int{1, 10} {
			if self.CooldownEnd(slot) > nowMS {
				self.SetCooldown(slot, spiderSlots[slot], max64(nowMS, self.CooldownEnd(slot)-extra))
			}
		}
		if t.rNextCharge.Active {
			t.rNextCharge.Set(t.rNextCharge.AtMS - extra)
		}
		t.syncRCharge(self)
		self.Update(a, nowMS)
		if (nowMS-fld.begin.AtMS)%500 == 0 {
			t.emitCD(a, self, 1, false, nowMS)
			t.emitCD(a, self, 10, false, nowMS)
		}
	}
	fld.previous.Set(nowMS)
}

func (t *SpiderBehavior) stepFieldClock(a *arena.Arena, ownerID int, tok uint32, atMS int64) {
	a.Queue(atMS, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(ownerID)
		fld, okF := t.fields[tok]
		if !ok || !okF {
			return
		}
		t.fieldClock(ar, cur, tok, dueMS)
		if dueMS < fld.end.AtMS {
			t.stepFieldClock(ar, ownerID, tok, min64(dueMS+20, fld.end.AtMS))
		}
	})
}
