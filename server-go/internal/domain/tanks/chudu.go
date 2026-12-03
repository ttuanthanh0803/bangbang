package tanks

import (
	"encoding/binary"
	"math"
	"slices"
	"strconv"

	"github.com/cockroachdb/apd/v3"

	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/combatmath"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/gamedata"
	"github.com/bangbang/server-go/internal/protocol"
	"github.com/bangbang/server-go/internal/pycompat"
)

var (
	chuDuSlots        = map[int]int{0: 388100, 1: 388201, 2: 388301, 10: 388401}
	chuDuChannelBuffs = []int{388401, 388402, 388403, 388404, 388405, 388406, 388421}
)

type chuDuMark struct {
	version   int
	end       arena.Deadline
	power     *apd.Decimal
	srcGen    int
	targetGen int
}

type chuDuOrb struct {
	id         uint32
	propID     uint32
	pos        geometry.Point
	power      *apd.Decimal
	generation int
	ignited    bool
}

type chuDuCast struct {
	slot       int
	dest       geometry.Point
	power      *apd.Decimal
	generation int
}

// ChuDuBehavior ports server/domain/actions/chudu_actions.py (10000112).
type ChuDuBehavior struct {
	arena.BaseBehavior
	cat         *gamedata.Catalog
	borrowed    bool
	eCount      int
	eNextCharge arena.Deadline
	ready       *chuDuCast
	channel     *chuDuCast
	marks       map[int]*chuDuMark
	orbs        map[uint32]*chuDuOrb
	rewarded    map[arena.ActorGenKey]bool
}

func newChuDuBehavior(cat *gamedata.Catalog) *ChuDuBehavior {
	return &ChuDuBehavior{
		cat:      cat,
		eCount:   3,
		marks:    make(map[int]*chuDuMark),
		orbs:     make(map[uint32]*chuDuOrb),
		rewarded: make(map[arena.ActorGenKey]bool),
	}
}

// HandlesSlot0Cast prevents TankActor.executeCast from falling back to generic physical shots on rejected slot-0 casts.
func (c *ChuDuBehavior) HandlesSlot0Cast() bool { return true }

// IsReady reports whether ChuDu is in Space/R ready windup.
func (c *ChuDuBehavior) IsReady() bool { return c.ready != nil }

// IsChanneling reports whether ChuDu is actively channeling R (388401).
func (c *ChuDuBehavior) IsChanneling() bool { return c.channel != nil }

// SetBorrowedMode suppresses independent passive burn/reward hooks when piloted by Kakashi's borrowed E.
func (c *ChuDuBehavior) SetBorrowedMode(borrowed bool) { c.borrowed = borrowed }

// AddResource implements arena.ResourceProvider for external MP grants/drains.
func (c *ChuDuBehavior) AddResource(a *arena.Arena, self *arena.TankActor, delta int, nowMS int64) {
	c.addMP(a, self, delta, nowMS)
}

func (c *ChuDuBehavior) syncESlot(self *arena.TankActor) {
	if self == nil || self.Cooldowns == nil || c.borrowed {
		return
	}
	cs, ok := self.Cooldowns.Get(1)
	if !ok {
		cs = &arena.CooldownSlot{Slot: 1, SkillID: chuDuSlots[1]}
		self.Cooldowns.Set(1, cs)
	}
	if cs.SkillID == 0 {
		cs.SkillID = chuDuSlots[1]
	}
	if cs.Charges == nil {
		cs.Charges = &combatmath.Charges{Maximum: 3}
	}
	cs.Charges.Maximum = 3
	cs.Charges.Available = c.eCount
	if c.eNextCharge.Active {
		cs.NextCharge.Set(c.eNextCharge.AtMS)
	} else {
		cs.NextCharge.Clear()
	}
}

func (c *ChuDuBehavior) syncCooldownSlots(self *arena.TankActor) {
	if self == nil || self.Cooldowns == nil || c.borrowed {
		return
	}
	for slot, skillID := range chuDuSlots {
		cs, ok := self.Cooldowns.Get(slot)
		if !ok {
			self.Cooldowns.Set(slot, &arena.CooldownSlot{Slot: slot, SkillID: skillID})
		} else if cs.SkillID == 0 {
			cs.SkillID = skillID
		}
	}
	c.syncESlot(self)
}

func (c *ChuDuBehavior) emitCD(a *arena.Arena, self *arena.TankActor, slot int, changed bool) {
	if c.borrowed {
		return
	}
	skill := chuDuSlots[slot]
	end := self.CooldownEnd(slot)
	if slot == 10 && c.channel != nil {
		skill = 388431
		end = 0
	}
	cnt := int8(-1)
	var nextCharge int64
	if slot == 1 {
		cnt = int8(c.eCount)
		if c.eNextCharge.Active {
			nextCharge = c.eNextCharge.AtMS
		}
	}
	emitCooldownSlot(a, self, skill, slot, cnt, end, nextCharge, changed)
}

func (c *ChuDuBehavior) CooldownPacket(_ *arena.Arena, self *arena.TankActor, slot int, _ int64) *arena.Packet {
	skill, ok := chuDuSlots[slot]
	if !ok {
		return nil
	}
	end := self.CooldownEnd(slot)
	if slot == 10 && c.channel != nil {
		skill = 388431
		end = 0
	}
	cnt := int8(-1)
	var nextCharge int64
	if slot == 1 {
		cnt = int8(c.eCount)
		if c.eNextCharge.Active {
			nextCharge = c.eNextCharge.AtMS
		}
	}
	pkt := arena.EncodeCooldown(uint32(skill), uint8(slot), cnt, uint64(end), uint64(nextCharge), uint32(self.ID))
	return &pkt
}

func (c *ChuDuBehavior) addMP(a *arena.Arena, self *arena.TankActor, delta int, nowMS int64) {
	if self.InStasis(nowMS) {
		return
	}
	self.AddMP(a, delta, false)
}

func (c *ChuDuBehavior) OnSpawn(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	if c.borrowed {
		return
	}
	a.RegisterDeadline(&c.eNextCharge)
	c.syncCooldownSlots(self)
	if self.MaxMP == 0 {
		self.MaxMP = rowInt(self.Stats, "iMp", 0)
	}
	self.MP = self.MaxMP
	c.rewarded = make(map[arena.ActorGenKey]bool)
	a.QueueSceneUpdate().MP = append(a.QueueSceneUpdate().MP, arena.ValueEvent{
		Owner: uint32(self.ID),
		Value: int32(self.MP),
	})
	applyBuffIDs(a, self, self, nowMS, 388101, 388102, 388103, 388104, 388141)
	c.emitCD(a, self, 10, true)
	c.emitCD(a, self, 10, false)
	c.queueRegen(a, self.ID, self.Generation, nowMS+3000)
}

func (c *ChuDuBehavior) queueRegen(a *arena.Arena, ownerID, gen int, atMS int64) {
	a.Queue(atMS, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(ownerID)
		if !ok || !cur.Alive || cur.Generation != gen {
			return
		}
		c.queueRegen(ar, ownerID, gen, dueMS+3000)
		c.addMP(ar, cur, 10, dueMS)
	})
}

func (c *ChuDuBehavior) Speed(_ *arena.Arena, _ *arena.TankActor, base float64, _ int64) float64 {
	if c.ready != nil {
		return 0
	}
	return base
}

func (c *ChuDuBehavior) Blocked(_ *arena.Arena, _ *arena.TankActor, _ string, _ int64) bool {
	return c.ready != nil
}

func (c *ChuDuBehavior) CCImmune(_ *arena.Arena, _ *arena.TankActor, _ bool, _ int64) bool {
	return c.channel != nil
}

func (c *ChuDuBehavior) silenced(self *arena.TankActor, nowMS int64) bool {
	for _, bk := range self.Buffs.Keys() {
		b, ok := self.Buffs.Get(bk)
		if !ok || b.End.AtMS <= nowMS || b.SourceID == self.ID {
			continue
		}
		row := buffRow(c.cat, b.TemplateID)
		eff := rowInt(row, "nEffectType", 0)
		bits := rowInt(row, "fEffectValB", 0)
		if (eff == 35 || eff == 66) && (bits == 0 || (bits&8) != 0) {
			return true
		}
	}
	return false
}

func (c *ChuDuBehavior) endChannel(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	if c.channel == nil {
		return
	}
	c.channel = nil
	self.SetCooldown(10, 388401, nowMS+self.SkillCooldown(a, 6000, 10))
	removeBuffIDs(a, self, nowMS, chuDuChannelBuffs...)
	applyBuffIDs(a, self, self, nowMS, 388435)
	c.emitCD(a, self, 10, true)
	c.emitCD(a, self, 10, false)
	self.SyncSpeed(a, nowMS)
}

func (c *ChuDuBehavior) Interrupt(a *arena.Arena, self *arena.TankActor, _ string, nowMS int64) {
	if c.ready != nil {
		slot := c.ready.slot
		c.ready = nil
		if slot == 10 {
			self.SetCooldown(10, 388401, nowMS+self.SkillCooldown(a, 6000, 10))
		}
		a.EmitPacket(arena.EncodeInterrupt(uint32(self.ID), uint32(chuDuSlots[slot])))
		c.emitCD(a, self, slot, false)
	}
	c.endChannel(a, self, nowMS)
	self.SyncSpeed(a, nowMS)
}

func (c *ChuDuBehavior) Update(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	if c.ready != nil && self.SkillSealed(a, c.ready.slot, nowMS) {
		c.Interrupt(a, self, "sealed", nowMS)
	}
	if c.channel != nil && c.silenced(self, nowMS) {
		c.endChannel(a, self, nowMS)
	}
	for c.eNextCharge.Active && c.eNextCharge.AtMS <= nowMS {
		c.eCount = min(3, c.eCount+1)
		if c.eCount < 3 {
			c.eNextCharge.Set(c.eNextCharge.AtMS + self.SkillCooldown(a, 8000, -1))
		} else {
			c.eNextCharge.Clear()
		}
		c.syncESlot(self)
		c.emitCD(a, self, 1, false)
	}
}

func (c *ChuDuBehavior) HandleInput(a *arena.Arena, self *arena.TankActor, msgID uint16, payload []byte, nowMS int64) bool {
	if msgID == protocol.MsgCBattleAim && len(payload) == 8 && c.channel != nil && self.Alive {
		sceneID := binary.LittleEndian.Uint32(payload[0:4])
		x := int(int16(binary.LittleEndian.Uint16(payload[4:6])))
		y := int(int16(binary.LittleEndian.Uint16(payload[6:8])))
		if sceneID == a.SceneID {
			cur := self.PositionAt(nowMS)
			if float64(x) != cur.X || float64(y) != cur.Y {
				c.channel.dest = geometry.Point{X: float64(x), Y: float64(y)}
			}
		}
		return true
	}
	return false
}

func (c *ChuDuBehavior) validMark(target *arena.TankActor, mark *chuDuMark, nowMS int64, final bool) bool {
	if c.marks[target.ID] != mark || !target.Alive || target.Generation != mark.targetGen || target.BuffVersion(388113) != mark.version {
		return false
	}
	if final {
		return nowMS <= mark.end.AtMS
	}
	return nowMS < mark.end.AtMS && target.HasBuff(388113, nowMS)
}

func (c *ChuDuBehavior) burn(a *arena.Arena, self, target *arena.TankActor, power *apd.Decimal, gen int, chain map[arena.ActorGenKey]bool, nowMS int64) {
	if c.borrowed {
		return
	}
	if !target.Alive || (target.Behavior != nil && target.Behavior.RejectBuff(a, target, arena.BuffSpec{EffectType: 201, SourceID: self.ID, Harmful: target.Camp != self.Camp}, nowMS)) {
		return
	}
	direct := chain == nil
	key := arena.ActorGenKey{ID: target.ID, Generation: target.Generation}
	if chain != nil && chain[key] {
		return
	}
	if direct {
		chain = map[arena.ActorGenKey]bool{key: true}
	} else {
		chain[key] = true
	}
	old := c.marks[target.ID]
	valid := old != nil && old.srcGen == gen && c.validMark(target, old, nowMS, false)
	mark := old
	if !valid {
		mark = &chuDuMark{}
		a.RegisterDeadline(&mark.end)
	}
	applyBuffDur(a, self, target, 388113, 3000, nowMS)
	mark.version = target.BuffVersion(388113)
	mark.end.Set(nowMS + 3000)
	mark.power = power
	mark.srcGen = gen
	mark.targetGen = target.Generation
	c.marks[target.ID] = mark
	if direct {
		applyBuffDur(a, self, target, 388111, 3000, nowMS)
		applyBuffDur(a, self, target, 388112, 3000, nowMS)
		stacks := 1
		if inst, ok := target.BuffByTemplate(388111, nowMS); ok {
			stacks = inst.Stacks
		}
		for tmpl := 388115; tmpl <= 388119; tmpl++ {
			if target.HasBuff(tmpl, nowMS) {
				target.RemoveBuffByTemplate(a, tmpl, nowMS)
			}
		}
		applyBuffDur(a, self, target, 388114+stacks, 3000, nowMS)
	}
	if !valid {
		c.queueDot(a, self.ID, target.ID, mark, nowMS+1000)
	}
	ownerID, tgtID := self.ID, target.ID
	a.Queue(nowMS+1000, func(ar *arena.Arena, dueMS int64) {
		t2, ok1 := ar.Actor(tgtID)
		cur, ok2 := ar.Actor(ownerID)
		if !ok1 || !ok2 || !c.validMark(t2, mark, dueMS, false) {
			return
		}
		for _, v := range areaEnemyTargets(ar, cur, t2.PositionAt(dueMS), 120, dueMS) {
			c.burn(ar, cur, v, mark.power, mark.srcGen, chain, dueMS)
		}
	})
}

func (c *ChuDuBehavior) queueDot(a *arena.Arena, ownerID, tgtID int, mark *chuDuMark, atMS int64) {
	a.Queue(atMS, func(ar *arena.Arena, dueMS int64) {
		tgt, ok := ar.Actor(tgtID)
		if !ok {
			return
		}
		if !c.validMark(tgt, mark, dueMS, true) {
			if c.marks[tgtID] == mark {
				delete(c.marks, tgtID)
			}
			return
		}
		owner, ok2 := ar.Actor(ownerID)
		if !ok2 {
			return
		}
		missing := decSub(ar.DecCtx, tgt.MaxHP, tgt.HP)
		c.hurt(ar, owner, tgt, decMulStr(ar.DecCtx, missing, "0.025"), mark.power, mark.srcGen, false, true, false, "", dueMS)
		if c.marks[tgtID] == mark {
			if dueMS < mark.end.AtMS {
				c.queueDot(ar, ownerID, tgtID, mark, dueMS+1000)
			} else {
				delete(c.marks, tgtID)
			}
		}
	})
}

func (c *ChuDuBehavior) reward(a *arena.Arena, self, target *arena.TankActor, gen int, nowMS int64) {
	if c.borrowed {
		return
	}
	key := arena.ActorGenKey{ID: target.ID, Generation: target.Generation}
	if !self.Alive || self.Generation != gen || c.rewarded[key] {
		return
	}
	c.rewarded[key] = true
	c.addMP(a, self, 15, nowMS)
	applyBuffIDs(a, self, self, nowMS, 388121)
	if c.eNextCharge.Active {
		c.eNextCharge.Set(max64(nowMS, c.eNextCharge.AtMS-400))
		c.syncESlot(self)
	}
	self.SetCooldown(2, 388301, max64(nowMS, self.CooldownEnd(2)-1500))
	if c.channel == nil {
		self.SetCooldown(10, 388401, max64(nowMS, self.CooldownEnd(10)-300))
	}
	for _, sl := range []int{1, 2, 10} {
		c.emitCD(a, self, sl, false)
	}
}

func (c *ChuDuBehavior) OnTargetDeath(a *arena.Arena, self *arena.TankActor, victim *arena.TankActor, nowMS int64) {
	mark, ok := c.marks[victim.ID]
	delete(c.marks, victim.ID)
	if ok && victim.Generation == mark.targetGen && nowMS <= mark.end.AtMS && victim.BuffVersion(388113) == mark.version {
		c.reward(a, self, victim, mark.srcGen, nowMS)
	}
}

func (c *ChuDuBehavior) hurt(a *arena.Arena, self, target *arena.TankActor, raw, power *apd.Decimal, gen int, burn, periodic, basic bool, steal string, nowMS int64) bool {
	beforeAlive := target.Alive
	var ls *apd.Decimal
	if steal != "" && gen == self.Generation {
		ls = pycompat.MustDecimal(steal)
	}
	out, _ := self.Damage(a, target, raw, arena.DamageOptions{
		School:           combatmath.SchoolEnergy,
		Periodic:         periodic,
		Basic:            basic,
		Lifesteal:        ls,
		SourceGeneration: gen,
		HasSourceGen:     true,
	}, nowMS)
	if beforeAlive && !target.Alive {
		c.reward(a, self, target, gen, nowMS)
	}
	lost := out.Applied && out.Result.HPLoss != nil && out.Result.HPLoss.Sign() > 0
	if lost && burn {
		c.burn(a, self, target, power, gen, nil, nowMS)
	}
	return lost
}

func (c *ChuDuBehavior) OnBulletHit(a *arena.Arena, self, target *arena.TankActor, proj *arena.FlightProjectile, _ arena.HitOutcome, nowMS int64) {
	if proj.SourceGeneration == self.Generation {
		self.RemoveBuffByTemplate(a, 388141, nowMS)
	}
	if !target.Alive {
		c.reward(a, self, target, proj.SourceGeneration, nowMS)
	}
}

func (c *ChuDuBehavior) spawnOrb(a *arena.Arena, self *arena.TankActor, pos geometry.Point, power *apd.Decimal, gen int, nowMS int64) {
	id := a.AddObjectWithType(5, 388201, self.Camp, self.ID, intPoint(pos))
	prop := a.AddObject(388206, self.Camp, self.ID, intPoint(pos))
	orb := &chuDuOrb{id: id, propID: prop, pos: pos, power: power, generation: gen}
	c.orbs[id] = orb
	ownerID := self.ID
	a.Queue(nowMS+8000, func(ar *arena.Arena, dueMS int64) {
		c.explodeOrb(ar, ownerID, orb, dueMS)
	})
}

func (c *ChuDuBehavior) explodeOrb(a *arena.Arena, ownerID int, orb *chuDuOrb, nowMS int64) {
	if c.orbs[orb.id] != orb {
		return
	}
	delete(c.orbs, orb.id)
	a.RemoveObject(orb.id, true)
	a.RemoveObject(orb.propID, false)
	cur, ok := a.Actor(ownerID)
	if !ok {
		return
	}
	emitSkillScene(a, cur, 388211, orb.pos, orb.pos, cur.ID)
	hit := false
	for _, tgt := range areaEnemyTargets(a, cur, orb.pos, 168, nowMS) {
		lost := c.hurt(a, cur, tgt, decMulStr(a.DecCtx, orb.power, "1.26"), orb.power, orb.generation, true, false, false, "", nowMS)
		applyBuffIDs(a, cur, tgt, nowMS, 388212)
		hit = hit || lost
	}
	if hit && cur.Alive && orb.generation == cur.Generation && c.eNextCharge.Active {
		rem := max64(0, c.eNextCharge.AtMS-nowMS)
		c.eNextCharge.Set(nowMS + pycompat.Round(float64(rem)*0.75))
		c.syncESlot(cur)
		c.emitCD(a, cur, 1, false)
	}
	gID := a.AddObject(388213, cur.Camp, cur.ID, intPoint(orb.pos))
	c.queueGround(a, ownerID, gID, orb.pos, orb.power, orb.generation, 1, nowMS+1000)
}

func (c *ChuDuBehavior) queueGround(a *arena.Arena, ownerID int, objID uint32, pos geometry.Point, power *apd.Decimal, gen, idx int, atMS int64) {
	a.Queue(atMS, func(ar *arena.Arena, dueMS int64) {
		if cur, ok := ar.Actor(ownerID); ok {
			for _, tgt := range areaEnemyTargets(ar, cur, pos, 168, dueMS) {
				c.hurt(ar, cur, tgt, decMulStr(ar.DecCtx, power, "0.3"), power, gen, true, false, false, "", dueMS)
			}
		}
		if idx < 3 {
			c.queueGround(ar, ownerID, objID, pos, power, gen, idx+1, dueMS+1000)
		} else {
			ar.RemoveObject(objID, false)
		}
	})
}

func (c *ChuDuBehavior) HandleFlight(a *arena.Arena, self *arena.TankActor, proj *arena.FlightProjectile, nowMS int64) bool {
	if proj.SkillTemplate == 388100 {
		return false
	}
	if proj.SkillTemplate != 388201 {
		return false
	}
	if nowMS < proj.Finish.AtMS {
		ownerID := self.ID
		a.Queue(proj.Finish.AtMS, func(ar *arena.Arena, dueMS int64) {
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
	pos := proj.End
	hit := false
	for _, tgt := range areaEnemyTargets(a, self, pos, 168, nowMS) {
		lost := c.hurt(a, self, tgt, decMulStr(a.DecCtx, proj.Power, "1.47"), proj.Power, proj.SourceGeneration, true, false, false, "", nowMS)
		if a.Finished() {
			return true
		}
		applyBuffIDs(a, self, tgt, nowMS, 388203)
		hit = hit || lost
	}
	if self.Alive && proj.SourceGeneration == self.Generation {
		if hit {
			applyBuffIDs(a, self, self, nowMS, 388202)
			ownerID, gen := self.ID, self.Generation
			for idx := 1; idx <= 5; idx++ {
				a.Queue(nowMS+int64(idx*400), func(ar *arena.Arena, dueMS int64) {
					if cur, ok := ar.Actor(ownerID); ok && cur.Alive && cur.Generation == gen {
						c.addMP(ar, cur, 5, dueMS)
					}
				})
			}
		}
		start := self.PositionAt(nowMS)
		dist := geometry.Dist(start, pos)
		if dist > 0 && dist <= 168 && !self.CCImmune(a, false, nowMS) {
			dest := geometry.PointAt(pos, start, 1.0+240.0/dist)
			dur := self.SetMotion(a, start, dest, 720, 8, 1, nowMS)
			self.ForcedUntil.Set(nowMS + dur)
			if self.Motion != nil {
				dPt := intPoint(self.Motion.Dest)
				a.QueueSceneUpdate().Moves = append(a.QueueSceneUpdate().Moves, arena.MoveEvent{
					Owner:     uint32(self.ID),
					X:         int16(dPt.X),
					Y:         int16(dPt.Y),
					Speed:     720,
					Direction: 8,
					Kind:      1,
				})
			}
		}
	}
	c.spawnOrb(a, self, pos, proj.Power, proj.SourceGeneration, nowMS)
	return true
}

func (c *ChuDuBehavior) orderedOrbs() []*chuDuOrb {
	if len(c.orbs) == 0 {
		return nil
	}
	ids := make([]uint32, 0, len(c.orbs))
	for id := range c.orbs {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	out := make([]*chuDuOrb, len(ids))
	for i, id := range ids {
		out[i] = c.orbs[id]
	}
	return out
}

func chuDuInCone(start, dest, pos geometry.Point) bool {
	dist := geometry.Dist(start, pos)
	if dist == 0 {
		return true
	}
	length := geometry.Dist(start, dest)
	if dist > 456 || length <= 0 {
		return false
	}
	dot := (dest.X-start.X)*(pos.X-start.X) + (dest.Y-start.Y)*(pos.Y-start.Y)
	return dot/(length*dist) >= math.Cos(7.5*math.Pi/180.0)
}

func (c *ChuDuBehavior) Cast(a *arena.Arena, self *arena.TankActor, req arena.CastRequest, nowMS int64) bool {
	slot := req.Slot
	if slot == 10 && c.channel != nil && self.Alive && !self.SkillSealed(a, slot, nowMS) {
		c.endChannel(a, self, nowMS)
		return true
	}
	skillID, ok := chuDuSlots[slot]
	if !ok || self.Blocked(a, "attack", nowMS) || self.SkillSealed(a, slot, nowMS) || self.CooldownEnd(slot) > nowMS {
		return false
	}
	if (slot == 1 && c.eCount == 0) || (slot == 10 && self.MP < 10) {
		return false
	}
	start := ptFromInt(req.Start)
	dest := ptFromInt(req.Dest)
	if slot != 2 && (!a.Map.Inside(dest) || start == dest) {
		return false
	}
	power := self.CombatStat(a, "iEgAtk", nowMS)
	baseCD := map[int]int64{0: self.FireIntervalMS(a, nowMS), 1: 2000, 2: 30000, 10: 6000}[slot]
	self.SetCooldown(slot, skillID, nowMS+self.SkillCooldown(a, baseCD, slot))
	ownerID := self.ID
	switch slot {
	case 0:
		self.Shoot(a, dest, arena.ShootOptions{
			SkillTemplate: 388100,
			School:        combatmath.SchoolEnergy,
			Basic:         true,
			Raw:           power,
			Start:         &start,
		}, nowMS)
	case 1:
		if !c.borrowed {
			c.eCount--
			if !c.eNextCharge.Active {
				c.eNextCharge.Set(nowMS + self.SkillCooldown(a, 8000, -1))
			}
			c.syncESlot(self)
		}
		dist := math.Min(480.0, geometry.Dist(start, dest))
		self.Shoot(a, dest, arena.ShootOptions{
			SkillTemplate:   388201,
			School:          combatmath.SchoolEnergy,
			Raw:             decMulStr(a.DecCtx, power, "1.47"),
			Start:           &start,
			Power:           power,
			RangeMultiplier: dist / 480.0,
			ThroughWalls:    true,
		}, nowMS)
	default:
		cast := &chuDuCast{slot: slot, dest: dest, power: power, generation: self.Generation}
		c.ready = cast
		body := self.PrepareDisplacement(a, nowMS, false, false)
		self.Position = body
		self.Motion = nil
		delay := int64(300)
		if slot == 2 {
			delay = 100
		}
		a.Queue(nowMS+delay, func(ar *arena.Arena, dueMS int64) {
			cur, ok := ar.Actor(ownerID)
			if !ok || c.ready != cast || !cur.Alive || cur.Generation != cast.generation {
				return
			}
			if cur.SkillSealed(ar, cast.slot, dueMS) {
				c.Interrupt(ar, cur, "sealed", dueMS)
				return
			}
			c.ready = nil
			pos := cur.PositionAt(dueMS)
			cur.SyncSpeed(ar, dueMS)
			emitSkillScene(ar, cur, chuDuSlots[cast.slot], pos, cast.dest, 0)
			if cast.slot == 10 {
				c.channel = cast
				for _, tmpl := range chuDuChannelBuffs[:len(chuDuChannelBuffs)-1] {
					applyBuffIDs(ar, cur, cur, dueMS, tmpl)
				}
				c.queueBeam(ar, ownerID, cast, dueMS+300)
				c.queueCost(ar, ownerID, cast, dueMS+400)
				c.emitCD(ar, cur, 10, true)
				c.emitCD(ar, cur, 10, false)
				return
			}
			applyBuffIDs(ar, cur, cur, dueMS, 388302)
			for _, tgt := range areaEnemyTargets(ar, cur, pos, 10000, dueMS) {
				if tgt.NPCTemplateID != 0 || tgt.IsNPC || tgt.IsSummon || tgt.IsMapObject || !ar.TeamVisible(cur, tgt, dueMS) {
					continue
				}
				applyBuffIDs(ar, cur, tgt, dueMS, 388301)
				tPos := tgt.PositionAt(dueMS)
				ar.Queue(dueMS+100, func(ar2 *arena.Arena, wMS int64) {
					wID := ar2.AddObject(388311, cur.Camp, cur.ID, intPoint(tPos))
					ar2.Queue(wMS+1000, func(ar3 *arena.Arena, sMS int64) {
						ar3.RemoveObject(wID, true)
						cur3, ok3 := ar3.Actor(ownerID)
						if !ok3 {
							return
						}
						for _, v := range areaEnemyTargets(ar3, cur3, tPos, 120, sMS) {
							c.hurt(ar3, cur3, v, decMulStr(ar3.DecCtx, cast.power, "3.23"), cast.power, cast.generation, true, false, false, "", sMS)
							applyBuffIDs(ar3, cur3, v, sMS, 388322)
						}
						for _, orb := range c.orderedOrbs() {
							if geometry.Dist(tPos, orb.pos) <= 120 {
								c.explodeOrb(ar3, ownerID, orb, sMS)
							}
						}
					})
				})
			}
		})
		emitSkillReadyScene(a, self, skillID, start, dest, 0)
		self.SyncSpeed(a, nowMS)
	}
	if a.ActiveCaster != self {
		c.emitCD(a, self, slot, false)
	}
	return true
}

func (c *ChuDuBehavior) queueBeam(a *arena.Arena, ownerID int, cast *chuDuCast, atMS int64) {
	a.Queue(atMS, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(ownerID)
		if !ok || c.channel != cast || !cur.Alive || cur.Generation != cast.generation {
			return
		}
		if c.silenced(cur, dueMS) {
			c.endChannel(ar, cur, dueMS)
			return
		}
		start := cur.PositionAt(dueMS)
		emitSkillScene(ar, cur, 388411, start, cast.dest, 0)
		for _, tgt := range areaEnemyTargets(ar, cur, start, 456, dueMS) {
			if !chuDuInCone(start, cast.dest, tgt.PositionAt(dueMS)) {
				continue
			}
			scale := "0.375"
			if geometry.Dist(start, tgt.PositionAt(dueMS)) > 408 {
				scale = "0.5625"
			}
			applyBuffIDs(ar, cur, tgt, dueMS, 388411)
			c.hurt(ar, cur, tgt, decMulStr(ar.DecCtx, cast.power, scale), cast.power, cast.generation, true, false, false, "0.25", dueMS)
		}
		for _, orb := range c.orderedOrbs() {
			if chuDuInCone(start, cast.dest, orb.pos) && !orb.ignited {
				orb.ignited = true
				o := orb
				ar.Queue(dueMS+1000, func(ar2 *arena.Arena, eMS int64) {
					c.explodeOrb(ar2, ownerID, o, eMS)
				})
			}
		}
		c.queueBeam(ar, ownerID, cast, dueMS+300)
	})
}

func (c *ChuDuBehavior) queueCost(a *arena.Arena, ownerID int, cast *chuDuCast, atMS int64) {
	a.Queue(atMS, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(ownerID)
		if !ok || c.channel != cast || !cur.Alive || cur.Generation != cast.generation {
			return
		}
		if c.silenced(cur, dueMS) || cur.MP < 10 {
			c.endChannel(ar, cur, dueMS)
			return
		}
		c.addMP(ar, cur, -10, dueMS)
		applyBuffIDs(ar, cur, cur, dueMS, 388421)
		if cur.MP == 0 {
			c.endChannel(ar, cur, dueMS)
			return
		}
		c.queueCost(ar, ownerID, cast, dueMS+400)
	})
}

var _ = strconv.Itoa
