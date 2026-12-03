package tanks

import (
	"math"

	"github.com/cockroachdb/apd/v3"

	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/combatmath"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/gamedata"
	"github.com/bangbang/server-go/internal/protocol"
	"github.com/bangbang/server-go/internal/pycompat"
)

var (
	peaSlots        = map[int]int{0: 307100, 1: 307201, 2: 307301, 10: 307401}
	peaGatlingBuffs = []int{307301, 307302, 307303, 307304, 307305, 307306}
	peaPhotoBuffs   = []int{307131, 307132, 307133}
	peaMoveDirs     = [8]geometry.IntPoint{
		{X: -1, Y: -1},
		{X: 0, Y: -1},
		{X: 1, Y: -1},
		{X: 1, Y: 0},
		{X: 1, Y: 1},
		{X: 0, Y: 1},
		{X: -1, Y: 1},
		{X: -1, Y: 0},
	}
)

type peaTrap struct {
	id       uint32
	pos      geometry.Point
	power    *apd.Decimal
	armed    bool
	previous arena.Deadline
	end      arena.Deadline
}

type peaBomb struct {
	targetID   int
	generation int
	power      *apd.Decimal
	buffID     uint32
}

// PeaBehavior ports server/domain/actions/pea_actions.py (10000033).
type PeaBehavior struct {
	arena.BaseBehavior
	eCount            int
	eNextCharge       arena.Deadline
	gatling           bool
	photoEpoch        int
	photosynth        bool
	untargetable      bool
	lastMotionBeginMS arena.Deadline
	traps             map[uint32]*peaTrap
	trapOrder         []uint32
	bombs             map[uint32]*peaBomb
	bombOrder         []uint32
}

func newPeaBehavior(_ *gamedata.Catalog) *PeaBehavior {
	return &PeaBehavior{
		eCount: 2,
		traps:  make(map[uint32]*peaTrap),
		bombs:  make(map[uint32]*peaBomb),
	}
}

func (p *PeaBehavior) HandlesSlot0Cast() bool {
	return true
}

func (p *PeaBehavior) syncECharge(self *arena.TankActor) {
	if self == nil || self.Cooldowns == nil {
		return
	}
	for s, sk := range peaSlots {
		cs, ok := self.Cooldowns.Get(s)
		if !ok {
			cs = &arena.CooldownSlot{Slot: s, SkillID: sk}
			self.Cooldowns.Set(s, cs)
		} else if cs.SkillID == 0 {
			cs.SkillID = sk
		}
	}
	cs, ok := self.Cooldowns.Get(1)
	if !ok {
		return
	}
	if cs.Charges == nil {
		cs.Charges = &combatmath.Charges{Maximum: 2}
	}
	cs.Charges.Available = p.eCount
	if p.eNextCharge.Active {
		cs.NextCharge.Set(p.eNextCharge.AtMS)
	} else {
		cs.NextCharge.Clear()
	}
}

func (p *PeaBehavior) emitCD(a *arena.Arena, self *arena.TankActor, slot int, changed bool) {
	skill := peaSlots[slot]
	if p.gatling && (slot == 0 || slot == 2) {
		if slot == 0 {
			skill = 307321
		} else {
			skill = 307311
		}
	}
	end := self.CooldownEnd(slot)
	if p.gatling && slot == 2 {
		end = 0
	}
	cnt := int8(-1)
	var nextCharge int64
	if slot == 1 {
		cnt = int8(p.eCount)
		if p.eNextCharge.Active {
			nextCharge = p.eNextCharge.AtMS
		}
	}
	emitCooldownSlot(a, self, skill, slot, cnt, end, nextCharge, changed)
}

func (p *PeaBehavior) CooldownPacket(a *arena.Arena, self *arena.TankActor, slot int, _ int64) *arena.Packet {
	if _, ok := peaSlots[slot]; !ok {
		return nil
	}
	skill := peaSlots[slot]
	if p.gatling && (slot == 0 || slot == 2) {
		if slot == 0 {
			skill = 307321
		} else {
			skill = 307311
		}
	}
	end := self.CooldownEnd(slot)
	if p.gatling && slot == 2 {
		end = 0
	}
	cnt := int8(-1)
	var nextCharge int64
	if slot == 1 {
		cnt = int8(p.eCount)
		if p.eNextCharge.Active {
			nextCharge = p.eNextCharge.AtMS
		}
	}
	pkt := arena.EncodeCooldown(uint32(skill), uint8(slot), cnt, uint64(end), uint64(nextCharge), uint32(self.ID))
	return &pkt
}

func (p *PeaBehavior) addMP(a *arena.Arena, self *arena.TankActor, delta int, nowMS int64) {
	if self.NoelBoxID != 0 {
		return
	}
	self.AddMP(a, delta, false)
	if p.gatling && self.MP == 0 {
		p.endGatling(a, self, nowMS)
	}
}

func (p *PeaBehavior) resetPhoto(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	stationary := nowMS
	if self.Motion != nil && self.Motion.End.AtMS > stationary {
		stationary = self.Motion.End.AtMS
	}
	p.resetPhotoAt(a, self, nowMS, stationary)
}

func (p *PeaBehavior) resetPhotoAt(a *arena.Arena, self *arena.TankActor, nowMS, stationary int64) {
	p.photoEpoch++
	p.photosynth = false
	p.untargetable = false
	removeBuffIDs(a, self, nowMS, peaPhotoBuffs...)
	gen := self.Generation
	epoch := p.photoEpoch
	id := self.ID
	a.Queue(stationary+2500, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(id)
		if !ok || !cur.Alive || cur.Generation != gen || p.photoEpoch != epoch {
			return
		}
		if cur.Motion != nil && cur.Motion.End.AtMS > dueMS {
			p.resetPhoto(ar, cur, dueMS)
			return
		}
		p.photosynth = true
		p.untargetable = true
		applyBuffIDs(ar, cur, cur, dueMS, peaPhotoBuffs...)
		p.queuePhotoTick(ar, cur, gen, epoch, dueMS+500)
	})
}

func (p *PeaBehavior) queuePhotoTick(a *arena.Arena, self *arena.TankActor, gen, epoch int, atMS int64) {
	id := self.ID
	a.Queue(atMS, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(id)
		if !ok || !cur.Alive || cur.Generation != gen || p.photoEpoch != epoch {
			return
		}
		if cur.Motion != nil && cur.Motion.End.AtMS > dueMS {
			p.resetPhoto(ar, cur, dueMS)
			return
		}
		_, _ = cur.RestoreHP(ar, decMulStr(ar.DecCtx, cur.MaxHP, "0.025"), cur, dueMS)
		p.addMP(ar, cur, 5, dueMS)
		p.queuePhotoTick(ar, cur, gen, epoch, dueMS+500)
	})
}

func (p *PeaBehavior) endGatling(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	p.gatling = false
	removeBuffIDs(a, self, nowMS, peaGatlingBuffs...)
	for _, slot := range []int{0, 2} {
		p.emitCD(a, self, slot, true)
		if slot == 2 && a.ActiveCaster == self && a.CurrentSlot == 2 {
			continue
		}
		p.emitCD(a, self, slot, false)
	}
	a.EmitPacket(arena.EncodeAttrSync(self.AcctID, 4, int32(self.FireIntervalMS(a, nowMS))))
}

func (p *PeaBehavior) OnSpawn(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	a.RegisterDeadline(&p.eNextCharge)
	if self.MaxMP == 0 {
		self.MaxMP = rowInt(self.Stats, "iMp", 0)
	}
	self.MP = self.MaxMP
	p.gatling = false
	p.lastMotionBeginMS.Clear()
	a.RegisterDeadline(&p.lastMotionBeginMS)
	p.syncECharge(self)
	p.resetPhoto(a, self, nowMS)
	p.queueMPRegen(a, self, self.Generation, nowMS+int64(rowInt(self.Stats, "iMpRecInterv", 1000)))
	a.EmitPacket(arena.EncodeAttrSync(self.AcctID, 4, int32(self.FireIntervalMS(a, nowMS))))
	a.QueueSceneUpdate().MP = append(a.QueueSceneUpdate().MP, arena.ValueEvent{
		Owner: uint32(self.ID),
		Value: int32(self.MP),
	})
}

func (p *PeaBehavior) queueMPRegen(a *arena.Arena, self *arena.TankActor, gen int, atMS int64) {
	id := self.ID
	interv := int64(max(100, rowInt(self.Stats, "iMpRecInterv", 1000)))
	rec := rowInt(self.Stats, "iMpRecover", 0)
	a.Queue(atMS, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(id)
		if !ok || !cur.Alive || cur.Generation != gen {
			return
		}
		p.queueMPRegen(ar, cur, gen, dueMS+interv)
		p.addMP(ar, cur, rec, dueMS)
	})
}

func (p *PeaBehavior) IsUntargetable(a *arena.Arena, self *arena.TankActor, nowMS int64) bool {
	if !p.untargetable {
		return false
	}
	types := self.BuffTypes(a, nowMS)
	_, hasReveal := types[32]
	return !hasReveal
}

func (p *PeaBehavior) Update(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	if self.Motion != nil && (!p.lastMotionBeginMS.Active || self.Motion.Begin.AtMS > p.lastMotionBeginMS.AtMS) && self.Motion.Kind == 0 && self.Motion.Start != self.Motion.Dest {
		p.lastMotionBeginMS.Set(self.Motion.Begin.AtMS)
		p.resetPhoto(a, self, nowMS)
	}
	if p.gatling && self.MP == 0 {
		p.endGatling(a, self, nowMS)
	}
	if p.eNextCharge.Due(nowMS) {
		cd := self.SkillCooldown(a, 8000, -1)
		for p.eCount < 2 && p.eNextCharge.Due(nowMS) {
			p.eCount++
			p.eNextCharge.Set(p.eNextCharge.AtMS + cd)
		}
		if p.eCount >= 2 {
			p.eNextCharge.Clear()
		}
		p.syncECharge(self)
		p.emitCD(a, self, 1, false)
	}
}

func (p *PeaBehavior) Interrupt(a *arena.Arena, self *arena.TankActor, _ string, nowMS int64) {
	if p.photosynth {
		p.resetPhoto(a, self, nowMS)
	}
	if !self.Alive {
		if p.gatling {
			p.endGatling(a, self, nowMS)
		}
		for _, id := range p.trapOrder {
			if tr, ok := p.traps[id]; ok {
				a.RemoveObject(tr.id, false)
			}
		}
		p.traps = make(map[uint32]*peaTrap)
		p.trapOrder = nil
		for _, bid := range p.bombOrder {
			if b, ok := p.bombs[bid]; ok {
				if tgt, ok2 := a.Actor(b.targetID); ok2 {
					if inst, ok3 := tgt.BuffByTemplate(307401, nowMS); ok3 && inst.InstID == b.buffID {
						tgt.RemoveBuffByTemplate(a, 307401, nowMS)
					}
				}
			}
		}
		p.bombs = make(map[uint32]*peaBomb)
		p.bombOrder = nil
	}
}

func (p *PeaBehavior) OnDeath(_ *arena.Arena, _ *arena.TankActor, _ *arena.TankActor, _ int64) {
	p.gatling = false
	p.photosynth = false
	p.untargetable = false
	p.photoEpoch++
}

func (p *PeaBehavior) OnTargetDeath(_ *arena.Arena, _ *arena.TankActor, victim *arena.TankActor, _ int64) {
	for _, bid := range p.bombOrder {
		if b, ok := p.bombs[bid]; ok && b.targetID == victim.ID {
			delete(p.bombs, bid)
		}
	}
}

func (p *PeaBehavior) DamageBonus(a *arena.Arena, self, target *arena.TankActor, opts arena.DamageOptions, nowMS int64) *apd.Decimal {
	if opts.Basic && target != nil {
		if inst, ok := target.BuffByTemplate(307121, nowMS); ok && inst.SourceID == self.ID {
			bonus := decMulStr(a.DecCtx, apd.New(int64(inst.Stacks), 0), "0.05")
			return decAdd(a.DecCtx, pycompat.DecimalFromInt(1), bonus)
		}
	}
	return nil
}

func (p *PeaBehavior) OnBulletHit(a *arena.Arena, self, target *arena.TankActor, proj *arena.FlightProjectile, _ arena.HitOutcome, nowMS int64) {
	if !self.Alive || self.Generation != proj.SourceGeneration {
		return
	}
	p.addMP(a, self, 5, nowMS)
	applyBuffIDs(a, self, target, nowMS, 307121, 307122)
}

func (p *PeaBehavior) HandleInput(a *arena.Arena, self *arena.TankActor, msgID uint16, payload []byte, nowMS int64) bool {
	if msgID == protocol.MsgCBattleMove {
		// actor.go invokes Behavior.HandleInput before processing MsgCBattleMove;
		// mirror super().handle(501) motion-begin checks so only unobstructed steps reset photosynthesis.
		if in, err := arena.DecodeMoveInput(payload); err == nil && in.SceneID == a.SceneID && in.Direction < 8 && !self.Blocked(a, "move", nowMS) {
			if speed := self.Speed(a, nowMS); speed > 0 {
				startPt := geometry.Point{X: float64(in.X), Y: float64(in.Y)}
				water := a.WaterWallRects(nowMS)
				_, inWater := geometry.RectContact(startPt, startPt, water, geometry.WalkBodyPadding)
				if a.Map.Inside(startPt) && a.Map.CanWalkTo(startPt) && !inWater {
					dir := peaMoveDirs[in.Direction]
					dest := geometry.Point{
						X: startPt.X + geometry.WalkGridStep*float64(dir.X),
						Y: startPt.Y + geometry.WalkGridStep*float64(dir.Y),
					}
					endInt := a.Map.WalkEnd(startPt, dest, water)
					destInt := geometry.IntPoint{X: int(dest.X), Y: int(dest.Y)}
					if endInt == destInt {
						duration := max64(1, pycompat.Round(geometry.Dist(startPt, dest)*1000.0/math.Max(1.0, speed)))
						p.lastMotionBeginMS.Set(nowMS)
						p.resetPhotoAt(a, self, nowMS, nowMS+duration)
					}
				}
			}
		}
	}
	return false
}

func (p *PeaBehavior) Cast(a *arena.Arena, self *arena.TankActor, req arena.CastRequest, nowMS int64) bool {
	slot := req.Slot
	skillID, ok := peaSlots[slot]
	if !ok || self.Blocked(a, "attack", nowMS) || self.SkillSealed(a, slot, nowMS) {
		return false
	}
	if slot == 2 && p.gatling {
		p.endGatling(a, self, nowMS)
		return true
	}
	if self.CooldownEnd(slot) > nowMS || (slot == 1 && p.eCount == 0) {
		return false
	}
	start := ptFromInt(req.Start)
	dest := ptFromInt(req.Dest)
	if (slot == 0 || slot == 1) && !a.Map.Inside(dest) {
		return false
	}
	if slot == 0 && (start == dest || (p.gatling && self.MP < 10)) {
		return false
	}
	if slot == 1 && geometry.Dist(start, dest) > 360 {
		return false
	}
	var target *arena.TankActor
	if slot == 10 {
		t, ok := a.Actor(req.TargetID)
		if !ok || !t.Alive || (t.Camp != self.Camp && (t.IsUntargetable(a, nowMS) || !a.TeamVisible(self, t, nowMS))) || geometry.Dist(start, t.PositionAt(nowMS)) > 480 {
			return false
		}
		target = t
	}
	if slot == 2 && self.MP < 10 {
		return false
	}
	p.resetPhoto(a, self, nowMS)
	power := self.CombatStat(a, "iEgAtk", nowMS)
	switch slot {
	case 0:
		gatling := p.gatling
		tmpl := 307100
		spdMult := 1.5
		if gatling {
			tmpl = 307321
			spdMult = 1.0
		}
		self.SetCooldown(0, tmpl, nowMS+self.FireIntervalMS(a, nowMS))
		self.Shoot(a, dest, arena.ShootOptions{
			SkillTemplate:   tmpl,
			School:          combatmath.SchoolEnergy,
			Basic:           true,
			Raw:             decMulStr(a.DecCtx, power, "1.5"),
			Start:           &start,
			SpeedMultiplier: spdMult,
			ThroughWalls:    gatling,
		}, nowMS)
		if gatling {
			p.addMP(a, self, -10, nowMS)
		}
	case 1:
		self.SetCooldown(1, skillID, nowMS+self.SkillCooldown(a, 1000, 1))
		p.eCount--
		if !p.eNextCharge.Active {
			p.eNextCharge.Set(nowMS + self.SkillCooldown(a, 8000, -1))
		}
		p.syncECharge(self)
		emitSkillScene(a, self, 307201, start, dest, 0)
		ident := a.AddObjectWithType(4, 307201, self.Camp, self.ID, intPoint(dest))
		tr := &peaTrap{id: ident, pos: dest, power: power}
		a.RegisterDeadline(&tr.previous, &tr.end)
		p.traps[ident] = tr
		p.trapOrder = append(p.trapOrder, ident)
		ownerID := self.ID
		a.Queue(nowMS+1000, func(ar *arena.Arena, dueMS int64) {
			if _, ok := p.traps[ident]; !ok {
				return
			}
			ar.RemoveObject(tr.id, false)
			delete(p.traps, ident)
			armedID := ar.AddFriendlyObjectWithType(4, 307211, self.Camp, ownerID, intPoint(tr.pos))
			tr.id = armedID
			tr.armed = true
			tr.previous.Set(dueMS)
			tr.end.Set(dueMS + 45000)
			p.traps[armedID] = tr
			p.trapOrder = append(p.trapOrder, armedID)
			p.checkTrap(ar, armedID, dueMS)
		})
	case 2:
		self.SetCooldown(2, skillID, nowMS+self.SkillCooldown(a, 20000, 2))
		p.gatling = true
		applyBuffIDs(a, self, self, nowMS, peaGatlingBuffs...)
		for _, ch := range []int{0, 2} {
			p.emitCD(a, self, ch, true)
			p.emitCD(a, self, ch, false)
		}
		a.EmitPacket(arena.EncodeAttrSync(self.AcctID, 4, int32(self.FireIntervalMS(a, nowMS))))
	case 10:
		self.SetCooldown(10, skillID, nowMS+self.SkillCooldown(a, 10000, 10))
		inst, ok := target.ApplyBuff(a, arena.BuffSpec{TemplateID: 307401, SourceID: self.ID}, nowMS)
		if ok && inst != nil {
			b := &peaBomb{targetID: target.ID, generation: target.Generation, power: power, buffID: inst.InstID}
			p.bombs[inst.InstID] = b
			p.bombOrder = append(p.bombOrder, inst.InstID)
			ownerID := self.ID
			bid := inst.InstID
			a.Queue(nowMS+2000, func(ar *arena.Arena, dueMS int64) {
				bomb, ok := p.bombs[bid]
				if !ok {
					return
				}
				delete(p.bombs, bid)
				cur, ok1 := ar.Actor(ownerID)
				carrier, ok2 := ar.Actor(bomb.targetID)
				if !ok1 || !cur.Alive || !ok2 || !carrier.Alive || carrier.Generation != bomb.generation {
					return
				}
				center := carrier.PositionAt(dueMS)
				applyBuffIDs(ar, cur, carrier, dueMS, 307403)
				for _, tgt := range ar.ActorsInOrder() {
					if tgt.Alive && tgt.Camp != cur.Camp && geometry.Dist(center, tgt.PositionAt(dueMS)) <= 144 {
						out, _ := cur.Damage(ar, tgt, decMulStr(ar.DecCtx, bomb.power, "2.78"), arena.DamageOptions{
							School:    combatmath.SchoolEnergy,
							Lifesteal: pycompat.MustDecimal("0.5"),
							SkillID:   307401,
						}, dueMS)
						if out.Applied && out.Result.HPLoss != nil && out.Result.HPLoss.Sign() > 0 {
							p.addMP(ar, cur, 25, dueMS)
						}
					}
				}
			})
		}
	}
	if a.ActiveCaster != self || a.CurrentSlot != slot {
		p.emitCD(a, self, slot, false)
	}
	return true
}

// ClearHiddenTraps destroys armed enemy traps within radius without triggering damage (Falcon radar).
func (p *PeaBehavior) ClearHiddenTraps(a *arena.Arena, center geometry.Point, radius float64) {
	for _, id := range p.trapOrder {
		tr, ok := p.traps[id]
		if !ok || !tr.armed {
			continue
		}
		if geometry.Dist(center, tr.pos) <= radius {
			delete(p.traps, id)
			a.RemoveObject(tr.id, false)
		}
	}
}

func (p *PeaBehavior) checkTrap(a *arena.Arena, trapID uint32, nowMS int64) {
	tr, ok := p.traps[trapID]
	if !ok {
		return
	}
	if tr.end.Due(nowMS) {
		delete(p.traps, trapID)
		a.RemoveObject(tr.id, false)
		return
	}
	var caster *arena.TankActor
	for _, ac := range a.ActorsInOrder() {
		if ac.Behavior == p {
			caster = ac
			break
		}
	}
	if caster == nil {
		delete(p.traps, trapID)
		a.RemoveObject(tr.id, false)
		return
	}
	for _, tgt := range a.ActorsInOrder() {
		if !tgt.Alive || tgt.Camp == caster.Camp {
			continue
		}
		if _, hit := arena.ActorContact(tr.pos, tr.pos, tgt, tr.previous.AtMS, nowMS, 72); !hit {
			continue
		}
		delete(p.traps, trapID)
		a.RemoveObject(tr.id, true)
		out, _ := caster.Damage(a, tgt, decMulStr(a.DecCtx, tr.power, "1.57"), arena.DamageOptions{
			School:    combatmath.SchoolEnergy,
			Lifesteal: pycompat.MustDecimal("0.5"),
			SkillID:   307211,
		}, nowMS)
		if out.Applied && out.Result.HPLoss != nil && out.Result.HPLoss.Sign() > 0 {
			p.addMP(a, caster, 25, nowMS)
		}
		applyBuffDur(a, caster, tgt, 307231, 1500, nowMS)
		applyBuffIDs(a, caster, tgt, nowMS, 307232)
		return
	}
	tr.previous.Set(nowMS)
	a.Queue(min64(nowMS+20, tr.end.AtMS), func(ar *arena.Arena, dueMS int64) {
		p.checkTrap(ar, trapID, dueMS)
	})
}
