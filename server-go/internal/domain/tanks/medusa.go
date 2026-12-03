package tanks

import (
	"encoding/binary"
	"math"

	"github.com/cockroachdb/apd/v3"

	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/combatmath"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/gamedata"
	"github.com/bangbang/server-go/internal/protocol"
	"github.com/bangbang/server-go/internal/pycompat"
)

var medusaSlots = map[int]int{0: 333100, 1: 333201, 2: 333301, 10: 333401}

type medusaChannel struct {
	dest       geometry.Point
	generation int
}

type medusaReady struct {
	dest       geometry.Point
	power      *apd.Decimal
	generation int
}

type medusaEContext struct {
	hits       map[arena.ActorGenKey]bool
	power      *apd.Decimal
	generation int
}

// MedusaBehavior ports server/domain/actions/medusa_actions.py (10000058).
type MedusaBehavior struct {
	arena.BaseBehavior
	cat         *gamedata.Catalog
	borrowed    bool
	ready       *medusaReady
	channel     *medusaChannel
	eCount      int
	eNextCharge arena.Deadline
}

func newMedusaBehavior(cat *gamedata.Catalog) *MedusaBehavior {
	return &MedusaBehavior{cat: cat, eCount: 2}
}

// SetBorrowedMode isolates Kakashi's borrowed E from Medusa's passive curse and slot-1 charge sync.
func (m *MedusaBehavior) SetBorrowedMode(borrowed bool) {
	m.borrowed = borrowed
}

func (m *MedusaBehavior) HandlesSlot0Cast() bool {
	return true
}

func (m *MedusaBehavior) IsReady() bool {
	return m.ready != nil
}

// IsChanneling reports whether Medusa is actively channeling Space (333301).
func (m *MedusaBehavior) IsChanneling() bool {
	return m.channel != nil
}

func (m *MedusaBehavior) syncECharge(self *arena.TankActor) {
	if m.borrowed || self == nil || self.Cooldowns == nil {
		return
	}
	cs, ok := self.Cooldowns.Get(1)
	if !ok {
		cs = &arena.CooldownSlot{Slot: 1, SkillID: medusaSlots[1]}
		self.Cooldowns.Set(1, cs)
	}
	if cs.Charges == nil {
		cs.Charges = &combatmath.Charges{Maximum: 2}
	}
	cs.Charges.Maximum = 2
	cs.Charges.Available = m.eCount
	if m.eNextCharge.Active {
		cs.NextCharge.Set(m.eNextCharge.AtMS)
	} else {
		cs.NextCharge.Clear()
	}
}

func (m *MedusaBehavior) syncCooldownSlots(self *arena.TankActor) {
	if m.borrowed || self == nil || self.Cooldowns == nil {
		return
	}
	for slot, skillID := range medusaSlots {
		cs, ok := self.Cooldowns.Get(slot)
		if !ok {
			self.Cooldowns.Set(slot, &arena.CooldownSlot{Slot: slot, SkillID: skillID})
		} else if cs.SkillID == 0 {
			cs.SkillID = skillID
		}
	}
	m.syncECharge(self)
}

func (m *MedusaBehavior) emitCD(a *arena.Arena, self *arena.TankActor, slot int) {
	if m.borrowed {
		return
	}
	cnt := int8(-1)
	var nextCharge int64
	if slot == 1 {
		cnt = int8(m.eCount)
		if m.eNextCharge.Active {
			nextCharge = m.eNextCharge.AtMS
		}
	}
	emitCooldownSlot(a, self, medusaSlots[slot], slot, cnt, self.CooldownEnd(slot), nextCharge, false)
}

func (m *MedusaBehavior) CooldownPacket(_ *arena.Arena, self *arena.TankActor, slot int, _ int64) *arena.Packet {
	if m.borrowed {
		return nil
	}
	sid, ok := medusaSlots[slot]
	if !ok {
		return nil
	}
	cnt := int8(-1)
	var nextCharge int64
	if slot == 1 {
		cnt = int8(m.eCount)
		if m.eNextCharge.Active {
			nextCharge = m.eNextCharge.AtMS
		}
	}
	pkt := arena.EncodeCooldown(uint32(sid), uint8(slot), cnt, uint64(self.CooldownEnd(slot)), uint64(nextCharge), uint32(self.ID))
	return &pkt
}

// AddResource implements arena.ResourceProvider matching MedusaActions._resource (only NoelBoxID suppresses).
func (m *MedusaBehavior) AddResource(a *arena.Arena, self *arena.TankActor, delta int, _ int64) {
	if self.NoelBoxID != 0 {
		return
	}
	if self.MaxMP == 0 {
		self.MaxMP = rowInt(self.Stats, "iMp", 0)
	}
	old := self.MP
	next := max(0, min(self.MaxMP, old+delta))
	self.MP = next
	if next != old {
		a.QueueSceneUpdate().MP = append(a.QueueSceneUpdate().MP, arena.ValueEvent{
			Owner: uint32(self.ID),
			Value: int32(next),
		})
	}
}

func (m *MedusaBehavior) addMP(a *arena.Arena, self *arena.TankActor, delta int, nowMS int64) {
	m.AddResource(a, self, delta, nowMS)
}

func (m *MedusaBehavior) OnSpawn(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	a.RegisterDeadline(&m.eNextCharge)
	m.syncCooldownSlots(self)
	if self.MaxMP == 0 {
		self.MaxMP = rowInt(self.Stats, "iMp", 0)
	}
	self.MP = self.MaxMP
	applyBuffIDs(a, self, self, nowMS, 333101, 333102)
	a.QueueSceneUpdate().MP = append(a.QueueSceneUpdate().MP, arena.ValueEvent{
		Owner: uint32(self.ID),
		Value: int32(self.MP),
	})
	m.queueRegen(a, self.ID, self.Generation, nowMS+3000)
}

func (m *MedusaBehavior) queueRegen(a *arena.Arena, ownerID, gen int, atMS int64) {
	a.Queue(atMS, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(ownerID)
		if !ok || !cur.Alive || cur.Generation != gen {
			return
		}
		m.queueRegen(ar, ownerID, gen, dueMS+3000)
		m.addMP(ar, cur, 10, dueMS)
	})
}

func (m *MedusaBehavior) SpeedOverride(_ *arena.Arena, _ *arena.TankActor, _ int64) (float64, bool) {
	if m.ready != nil {
		return 0, true
	}
	return 0, false
}

func (m *MedusaBehavior) Blocked(_ *arena.Arena, _ *arena.TankActor, _ string, _ int64) bool {
	return m.ready != nil
}

func (m *MedusaBehavior) endChannel(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	if m.channel == nil {
		return
	}
	m.channel = nil
	self.SetCooldown(2, 333301, nowMS+self.SkillCooldown(a, 15000, 2))
	removeBuffIDs(a, self, nowMS, 333302, 333303, 333304, 333305)
	if inst, ok := self.BuffByTemplate(333301, nowMS); ok {
		rem := min64(500, inst.End.AtMS-nowMS)
		if rem > 0 {
			applyBuffDur(a, self, self, 333301, rem, nowMS)
		}
	}
	m.emitCD(a, self, 2)
	self.SyncSpeed(a, nowMS)
}

func (m *MedusaBehavior) Interrupt(a *arena.Arena, self *arena.TankActor, _ string, nowMS int64) {
	m.endChannel(a, self, nowMS)
	if m.ready != nil {
		m.ready = nil
		a.EmitPacket(arena.EncodeInterrupt(uint32(self.ID), 333401))
	}
	self.SyncSpeed(a, nowMS)
}

func (m *MedusaBehavior) Update(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	if m.ready != nil && self.SkillSealed(a, 10, nowMS) {
		m.Interrupt(a, self, "sealed", nowMS)
	}
	if m.channel != nil {
		cat := m.cat
		if cat == nil && a != nil {
			cat = a.Catalog
		}
		for _, bk := range self.Buffs.Keys() {
			b, ok := self.Buffs.Get(bk)
			if !ok || !b.End.Active || b.End.AtMS <= nowMS || b.TemplateID == 333304 {
				continue
			}
			row := buffRow(cat, b.TemplateID)
			eff := rowInt(row, "nEffectType", 0)
			mask := rowInt(row, "fEffectValB", 0)
			if (eff == 35 || eff == 66) && (mask == 0 || (mask&4) != 0) {
				m.endChannel(a, self, nowMS)
				break
			}
		}
	}
	for m.eNextCharge.Active && m.eNextCharge.AtMS <= nowMS {
		m.eCount = min(2, m.eCount+1)
		if m.eCount < 2 {
			m.eNextCharge.Set(m.eNextCharge.AtMS + self.SkillCooldown(a, 8000, -1))
		} else {
			m.eNextCharge.Clear()
		}
		m.syncECharge(self)
		m.emitCD(a, self, 1)
	}
}

func drainMP(a *arena.Arena, target *arena.TankActor, amount int, nowMS int64) {
	if rp, ok := target.Behavior.(arena.ResourceProvider); ok {
		rp.AddResource(a, target, -amount, nowMS)
		return
	}
	if target.MaxMP > 0 {
		target.AddMP(a, -amount, false)
	}
}

func (m *MedusaBehavior) curse(a *arena.Arena, self, target *arena.TankActor, nowMS int64) {
	if target.Behavior != nil && target.Behavior.RejectBuff(a, target, arena.BuffSpec{EffectType: 49, SourceID: self.ID}, nowMS) {
		return
	}
	count := 0
	for t := 333121; t <= 333124; t++ {
		if target.HasBuff(t, nowMS) && target.BuffSource(t) == self.ID {
			count = t - 333120
		}
	}
	penalty := 0
	if inst, ok := target.BuffByTemplate(333112, nowMS); ok && inst.SourceID == self.ID {
		penalty = inst.Stacks
	}
	for t := 333121; t <= 333124; t++ {
		if target.BuffSource(t) == self.ID {
			target.RemoveBuffByTemplate(a, t, nowMS)
		}
	}
	count++
	target.ApplyBuff(a, arena.BuffSpec{
		TemplateID:  333112,
		SourceID:    self.ID,
		DurationMS:  2000,
		HasDuration: true,
		Stacks:      min(5, penalty+1),
		HasStacks:   true,
	}, nowMS)
	if count >= 5 {
		applyBuffIDs(a, self, target, nowMS, 333125)
	} else {
		applyBuffDur(a, self, target, 333120+count, 2000, nowMS)
	}
	drainMP(a, target, 5, nowMS)
	m.addMP(a, self, 5, nowMS)
}

func (m *MedusaBehavior) OnBulletHit(a *arena.Arena, self, target *arena.TankActor, proj *arena.FlightProjectile, _ arena.HitOutcome, nowMS int64) {
	current := self.Alive && proj.SourceGeneration == self.Generation
	if current && !m.borrowed {
		m.curse(a, self, target, nowMS)
	}
	if proj.SkillTemplate != 333201 && proj.SkillTemplate != 333211 {
		return
	}
	drainMP(a, target, 10, nowMS)
	if current && m.eNextCharge.Active {
		m.eNextCharge.Set(max64(nowMS, m.eNextCharge.AtMS-800))
		m.syncECharge(self)
		m.emitCD(a, self, 1)
	}
	ctx, ok := proj.Context.(*medusaEContext)
	if !ok {
		return
	}
	ctx.hits[arena.ActorGenKey{ID: target.ID, Generation: target.Generation}] = true
	if len(ctx.hits) >= 5 {
		return
	}
	pos := target.PositionAt(nowMS)
	var nextTgt *arena.TankActor
	bestD := math.Inf(1)
	for _, ac := range a.ActorsInOrder() {
		if !ac.Alive || ac.Camp == self.Camp || ac.IsUntargetable(a, nowMS) {
			continue
		}
		if ctx.hits[arena.ActorGenKey{ID: ac.ID, Generation: ac.Generation}] {
			continue
		}
		d := geometry.Dist(pos, ac.PositionAt(nowMS))
		if d <= 336 && a.TeamVisible(self, ac, nowMS) {
			if d < bestD || (d == bestD && (nextTgt == nil || ac.ID < nextTgt.ID)) {
				bestD = d
				nextTgt = ac
			}
		}
	}
	if nextTgt != nil {
		multStr := "1.1"
		switch len(ctx.hits) {
		case 2:
			multStr = "1.2"
		case 3:
			multStr = "1.3"
		case 4:
			multStr = "1.4"
		}
		raw := decMul(a.DecCtx, decMulStr(a.DecCtx, ctx.power, "1.51"), pycompat.MustDecimal(multStr))
		bounced := self.Shoot(a, nextTgt.PositionAt(nowMS), arena.ShootOptions{
			SkillTemplate: 333211,
			School:        combatmath.SchoolEnergy,
			Raw:           raw,
			Start:         &pos,
			Target:        nextTgt,
			ThroughWalls:  true,
			Context:       ctx,
		}, nowMS)
		if bounced != nil {
			bounced.SourceGeneration = ctx.generation
		}
	}
}

func (m *MedusaBehavior) HandleFlight(a *arena.Arena, self *arena.TankActor, proj *arena.FlightProjectile, nowMS int64) bool {
	if proj.SkillTemplate != 333311 {
		if ctx, ok := proj.Context.(*medusaEContext); ok {
			proj.SourceGeneration = ctx.generation
		}
		return false
	}
	piercingStep(a, self, proj, nowMS, true, 36.0, func(target *arena.TankActor) {
		counts, _ := proj.Context.(map[arena.ActorGenKey]int)
		key := arena.ActorGenKey{ID: target.ID, Generation: target.Generation}
		cnt := counts[key]
		counts[key] = cnt + 1
		raw := proj.Raw
		for i := 0; i < cnt; i++ {
			raw = decMulStr(a.DecCtx, raw, "0.75")
		}
		dealSchoolDamage(a, self, target, raw, combatmath.SchoolEnergy, 333311, nowMS)
		if self.Alive && proj.SourceGeneration == self.Generation {
			m.curse(a, self, target, nowMS)
		}
	})
	return true
}

func (m *MedusaBehavior) HandleInput(a *arena.Arena, self *arena.TankActor, msgID uint16, payload []byte, nowMS int64) bool {
	if msgID == protocol.MsgCBattleAim && m.channel != nil && len(payload) == 8 {
		sceneID := binary.LittleEndian.Uint32(payload[0:4])
		x := int(int16(binary.LittleEndian.Uint16(payload[4:6])))
		y := int(int16(binary.LittleEndian.Uint16(payload[6:8])))
		if sceneID == a.SceneID {
			cur := self.PositionAt(nowMS)
			if float64(x) != cur.X || float64(y) != cur.Y {
				m.channel.dest = geometry.Point{X: float64(x), Y: float64(y)}
			}
		}
		return true
	}
	return false
}

func (m *MedusaBehavior) Cast(a *arena.Arena, self *arena.TankActor, req arena.CastRequest, nowMS int64) bool {
	slot := req.Slot
	skillID, ok := medusaSlots[slot]
	if !ok || self.Blocked(a, "attack", nowMS) || self.SkillSealed(a, slot, nowMS) || self.CooldownEnd(slot) > nowMS {
		return false
	}
	start := ptFromInt(req.Start)
	dest := ptFromInt(req.Dest)
	if (slot == 0 || slot == 10) && (!a.Map.Inside(dest) || start == dest) {
		return false
	}
	var target *arena.TankActor
	if slot == 1 {
		if m.eCount == 0 {
			return false
		}
		target = findTargetActor(a, self, req.TargetID, 600, nowMS)
		if target == nil || !a.TeamVisible(self, target, nowMS) {
			return false
		}
	}
	power := self.CombatStat(a, "iEgAtk", nowMS)
	baseCD := map[int]int64{0: self.FireIntervalMS(a, nowMS), 1: 3000, 2: 0, 10: 10000}[slot]
	self.SetCooldown(slot, skillID, nowMS+self.SkillCooldown(a, baseCD, slot))
	ownerID := self.ID
	switch slot {
	case 0:
		self.Shoot(a, dest, arena.ShootOptions{
			SkillTemplate: 333100,
			School:        combatmath.SchoolEnergy,
			Basic:         true,
			Raw:           power,
			Start:         &start,
		}, nowMS)
	case 1:
		m.eCount--
		if !m.eNextCharge.Active {
			m.eNextCharge.Set(nowMS + self.SkillCooldown(a, 8000, -1))
		}
		m.syncECharge(self)
		ctx := &medusaEContext{hits: make(map[arena.ActorGenKey]bool), power: power, generation: self.Generation}
		self.Shoot(a, target.PositionAt(nowMS), arena.ShootOptions{
			SkillTemplate: 333201,
			School:        combatmath.SchoolEnergy,
			Raw:           decMulStr(a.DecCtx, power, "1.51"),
			Start:         &start,
			Target:        target,
			ThroughWalls:  true,
			Context:       ctx,
		}, nowMS)
	case 2:
		chDest := dest
		if chDest == start {
			chDest = geometry.Point{X: start.X + 600, Y: start.Y}
		}
		ch := &medusaChannel{dest: chDest, generation: self.Generation}
		m.channel = ch
		m.queueChannel(a, self.ID, ch, nowMS+500)
		emitSkillScene(a, self, 333301, start, start, self.ID)
		applyBuffIDs(a, self, self, nowMS, 333301, 333302, 333303, 333304, 333305)
		self.SyncSpeed(a, nowMS)
	case 10:
		origin := self.PrepareDisplacement(a, nowMS, false, false)
		self.Position = origin
		self.Motion = nil
		cast := &medusaReady{dest: dest, power: power, generation: self.Generation}
		m.ready = cast
		a.Queue(nowMS+500, func(ar *arena.Arena, dueMS int64) {
			cur, ok := ar.Actor(ownerID)
			if !ok || m.ready != cast || !cur.Alive {
				return
			}
			m.ready = nil
			curStart := cur.PositionAt(dueMS)
			emitSkillScene(ar, cur, 333401, curStart, cast.dest, 0)
			for _, tgt := range ar.ActorsInOrder() {
				if !tgt.Alive || tgt.Camp == cur.Camp || !geometry.InCone(tgt.PositionAt(dueMS), curStart, cast.dest, 480, 60) {
					continue
				}
				dealSchoolDamage(ar, cur, tgt, decMulStr(ar.DecCtx, cast.power, "1.87"), combatmath.SchoolEnergy, 333401, dueMS)
				applyBuffIDs(ar, cur, tgt, dueMS, 333402)
				m.curse(ar, cur, tgt, dueMS)
			}
			cur.SyncSpeed(ar, dueMS)
		})
		emitSkillReadyScene(a, self, 333401, start, dest, 0)
		self.SyncSpeed(a, nowMS)
	}
	if a.ActiveCaster != self && !m.borrowed {
		m.emitCD(a, self, slot)
	}
	return true
}

func (m *MedusaBehavior) queueChannel(a *arena.Arena, ownerID int, ch *medusaChannel, atMS int64) {
	a.Queue(atMS, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(ownerID)
		if !ok || m.channel != ch || !cur.Alive {
			return
		}
		if cur.MP < 25 {
			m.endChannel(ar, cur, dueMS)
			return
		}
		m.addMP(ar, cur, -25, dueMS)
		applyBuffDur(ar, cur, cur, 333301, 500, dueMS)
		start := cur.PositionAt(dueMS)
		theta := math.Atan2(ch.dest.Y-start.Y, ch.dest.X-start.X)
		volley := make(map[arena.ActorGenKey]int)
		power := cur.CombatStat(ar, "iEgAtk", dueMS)
		for _, off := range []float64{-15, 0, 15} {
			rad := theta + off*(math.Pi/180.0)
			end := geometry.Point{
				X: start.X + float64(pycompat.Round(600*math.Cos(rad))),
				Y: start.Y + float64(pycompat.Round(600*math.Sin(rad))),
			}
			cur.Shoot(ar, end, arena.ShootOptions{
				SkillTemplate: 333311,
				School:        combatmath.SchoolEnergy,
				Raw:           power,
				Start:         &start,
				ThroughWalls:  true,
				Context:       volley,
			}, dueMS)
		}
		m.queueChannel(ar, ownerID, ch, dueMS+500)
	})
}
