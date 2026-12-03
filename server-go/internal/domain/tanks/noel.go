package tanks

import (
	"math"
	"sort"

	"github.com/cockroachdb/apd/v3"

	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/combatmath"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/gamedata"
	"github.com/bangbang/server-go/internal/pycompat"
)

var (
	noelSlots     = map[int]int{0: 329100, 1: 329201, 2: 329301, 10: 329401}
	noelGiftTmpls = []int{329103, 329104, 329105}
)

type noelReadyState struct {
	slot       int
	skill      int
	dest       geometry.Point
	power      *apd.Decimal
	generation int
}

// NoelBehavior ports server/domain/actions/noel_actions.py (10000054) + NoelBox StasisProvider.
type NoelBehavior struct {
	arena.BaseBehavior
	cat *gamedata.Catalog

	borrowed            bool
	deadlinesRegistered bool
	ready               *noelReadyState
	eCount              int
	rCount              int
	eNextCharge         arena.Deadline
	rNextCharge         arena.Deadline
}

func newNoelBehavior(cat *gamedata.Catalog) *NoelBehavior {
	return &NoelBehavior{
		cat:    cat,
		eCount: 3,
		rCount: 3,
	}
}

// SetBorrowedMode isolates Kakashi's borrowed E execution from Noel's passive _gift and host charge slots.
func (n *NoelBehavior) SetBorrowedMode(borrowed bool) {
	n.borrowed = borrowed
}

func (n *NoelBehavior) ensureDeadlines(a *arena.Arena) {
	if !n.deadlinesRegistered && a != nil {
		a.RegisterDeadline(&n.eNextCharge, &n.rNextCharge)
		n.deadlinesRegistered = true
	}
}

func (n *NoelBehavior) HandlesSlot0Cast() bool {
	return true
}

func (n *NoelBehavior) IsReady() bool {
	return n.ready != nil
}

func (n *NoelBehavior) syncCharges(self *arena.TankActor) {
	if n.borrowed || self == nil || self.Cooldowns == nil {
		return
	}
	for _, spec := range []struct {
		slot  int
		count int
		dl    arena.Deadline
	}{
		{1, n.eCount, n.eNextCharge},
		{10, n.rCount, n.rNextCharge},
	} {
		cs, ok := self.Cooldowns.Get(spec.slot)
		if !ok {
			cs = &arena.CooldownSlot{Slot: spec.slot, SkillID: noelSlots[spec.slot]}
			self.Cooldowns.Set(spec.slot, cs)
		}
		if cs.Charges == nil {
			cs.Charges = &combatmath.Charges{Maximum: 3}
		}
		cs.Charges.Available = spec.count
		if spec.dl.Active {
			cs.NextCharge.Set(spec.dl.AtMS)
		} else {
			cs.NextCharge.Clear()
		}
	}
}

func (n *NoelBehavior) CooldownPacket(_ *arena.Arena, self *arena.TankActor, slot int, _ int64) *arena.Packet {
	if n.borrowed {
		return nil
	}
	sid, ok := noelSlots[slot]
	if !ok {
		return nil
	}
	count := int8(-1)
	var nextCharge int64
	switch slot {
	case 1:
		count = int8(n.eCount)
		if n.eNextCharge.Active {
			nextCharge = n.eNextCharge.AtMS
		}
	case 10:
		count = int8(n.rCount)
		if n.rNextCharge.Active {
			nextCharge = n.rNextCharge.AtMS
		}
	}
	pkt := arena.EncodeCooldown(uint32(sid), uint8(slot), count, uint64(self.CooldownEnd(slot)), uint64(nextCharge), uint32(self.ID))
	return &pkt
}

func (n *NoelBehavior) emitCD(a *arena.Arena, self *arena.TankActor, slot int, changed bool) {
	if n.borrowed || (a.ActiveCaster == self && a.CurrentSlot == slot) {
		return
	}
	count := int8(-1)
	var nextCharge int64
	switch slot {
	case 1:
		count = int8(n.eCount)
		if n.eNextCharge.Active {
			nextCharge = n.eNextCharge.AtMS
		}
	case 10:
		count = int8(n.rCount)
		if n.rNextCharge.Active {
			nextCharge = n.rNextCharge.AtMS
		}
	}
	emitCooldownSlot(a, self, noelSlots[slot], slot, count, self.CooldownEnd(slot), nextCharge, changed)
}

func (n *NoelBehavior) OnSpawn(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	n.ensureDeadlines(a)
	n.ready = nil
	if self.Cooldowns != nil {
		for _, s := range []int{0, 1, 2, 10} {
			sk := noelSlots[s]
			cs, ok := self.Cooldowns.Get(s)
			if !ok {
				self.Cooldowns.Set(s, &arena.CooldownSlot{Slot: s, SkillID: sk})
			} else if cs.SkillID == 0 {
				cs.SkillID = sk
			}
		}
	}
	n.syncCharges(self)
	self.ApplyBuff(a, arena.BuffSpec{TemplateID: 329101, SourceID: self.ID}, nowMS)
}

func (n *NoelBehavior) Blocked(_ *arena.Arena, _ *arena.TankActor, _ string, _ int64) bool {
	return n.ready != nil
}

func (n *NoelBehavior) Speed(_ *arena.Arena, _ *arena.TankActor, base float64, _ int64) float64 {
	if n.ready != nil {
		return 0
	}
	return base
}

func (n *NoelBehavior) OnDeath(_ *arena.Arena, _ *arena.TankActor, _ *arena.TankActor, _ int64) {
	n.ready = nil
}

func (n *NoelBehavior) Interrupt(a *arena.Arena, self *arena.TankActor, _ string, nowMS int64) {
	if n.ready != nil {
		a.EmitPacket(arena.EncodeInterrupt(uint32(self.ID), uint32(n.ready.skill)))
		n.ready = nil
	}
	self.SyncSpeed(a, nowMS)
}

func (n *NoelBehavior) OnControl(a *arena.Arena, self *arena.TankActor, _ *arena.TankActor, buff *arena.BuffInstance, nowMS int64) {
	if n.ready == nil || buff == nil {
		return
	}
	row := buffRow(a.Catalog, buff.TemplateID)
	et := rowInt(row, "nEffectType", 0)
	mask := rowInt(row, "fEffectValB", 0)
	slotBit := 8
	if n.ready.slot == 1 {
		slotBit = 2
	}
	if (et == 35 || et == 66) && (mask == 0 || (mask&slotBit) != 0) {
		n.Interrupt(a, self, "cc", nowMS)
	}
}

func (n *NoelBehavior) Update(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	for n.eNextCharge.Active && n.eNextCharge.AtMS <= nowMS {
		n.eCount = min(3, n.eCount+1)
		if n.eCount < 3 {
			n.eNextCharge.Set(n.eNextCharge.AtMS + self.SkillCooldown(a, 6000, -1))
		} else {
			n.eNextCharge.Clear()
		}
		n.syncCharges(self)
		n.emitCD(a, self, 1, false)
	}
	for n.rNextCharge.Active && n.rNextCharge.AtMS <= nowMS {
		n.rCount = min(3, n.rCount+1)
		if n.rCount < 3 {
			n.rNextCharge.Set(n.rNextCharge.AtMS + self.SkillCooldown(a, 6000, -1))
		} else {
			n.rNextCharge.Clear()
		}
		n.syncCharges(self)
		n.emitCD(a, self, 10, false)
	}
	if n.ready != nil && self.SkillSealed(a, n.ready.slot, nowMS) {
		n.Interrupt(a, self, "seal", nowMS)
	}
}

func (n *NoelBehavior) dropGift(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	if n.borrowed {
		return
	}
	start := self.PositionAt(nowMS)
	var cands []geometry.Point
	for _, r := range []float64{72, 120, 168} {
		for i := 0; i < 16; i++ {
			angle := 2.0 * math.Pi * float64(i) / 16.0
			cand := roundPoint(geometry.Point{
				X: start.X + r*math.Cos(angle),
				Y: start.Y + r*math.Sin(angle),
			})
			cInt := intPoint(cand)
			if fp, ok := a.FreePosition(cand, nowMS, nil); ok && fp == cInt {
				cands = append(cands, cand)
			}
		}
	}
	if len(cands) == 0 {
		return
	}
	tmpl := noelGiftTmpls[a.RNG.Intn(len(noelGiftTmpls))]
	dest := cands[a.RNG.Intn(len(cands))]
	self.Shoot(a, dest, arena.ShootOptions{
		SkillTemplate: tmpl,
		School:        combatmath.SchoolEnergy,
		Start:         &start,
		Raw:           pycompat.DecimalFromInt(0),
		FixedDest:     true,
		ThroughWalls:  true,
	}, nowMS)
}

func (n *NoelBehavior) applyGiftReward(a *arena.Arena, self, target *arena.TankActor, tmpl, gen int, nowMS int64) {
	switch tmpl {
	case 329103:
		target.ApplyBuff(a, arena.BuffSpec{TemplateID: 329113, SourceID: self.ID}, nowMS)
	case 329104:
		target.AddBuffShield(a, 329114, decMulStr(a.DecCtx, target.MaxHP, "0.2"), self, 0, false, nowMS)
	}
	if self.Alive && self.Generation == gen && !self.InStasis(nowMS) {
		for _, pair := range []struct {
			slot int
			dl   *arena.Deadline
		}{
			{1, &n.eNextCharge},
			{10, &n.rNextCharge},
		} {
			if pair.dl.Active && pair.dl.AtMS > 0 {
				rem := max64(0, pair.dl.AtMS-nowMS-500)
				if tmpl == 329105 {
					rem = pycompat.Round(float64(rem) * 0.8)
				}
				pair.dl.Set(nowMS + rem)
				n.syncCharges(self)
				n.emitCD(a, self, pair.slot, false)
			}
		}
		if end := self.CooldownEnd(2); end > 0 {
			rem := max64(0, end-nowMS-500)
			if tmpl == 329105 {
				rem = pycompat.Round(float64(rem) * 0.8)
			}
			self.SetCooldown(2, 329301, nowMS+rem)
			n.emitCD(a, self, 2, false)
		}
	}
}

func (n *NoelBehavior) HandleFlight(a *arena.Arena, self *arena.TankActor, proj *arena.FlightProjectile, nowMS int64) bool {
	switch proj.SkillTemplate {
	case 329100:
		return false
	case 329301:
		piercingStep(a, self, proj, nowMS, false, 72.0, func(target *arena.TankActor) {
			if target.IsNPC || target.IsSummon || target.NPCTemplateID != 0 || target.IsMapObject || target.CCImmune(a, false, nowMS) {
				return
			}
			target.ApplyBuff(a, arena.BuffSpec{TemplateID: 329301, SourceID: self.ID}, nowMS)
			target.ApplyBuff(a, arena.BuffSpec{TemplateID: 329302, SourceID: self.ID}, nowMS)
			if target.HasBuff(329302, nowMS) {
				tID, tGen := target.ID, target.Generation
				ver := target.BuffVersion(329302)
				ownerID := self.ID
				a.Queue(nowMS+830, func(ar *arena.Arena, dueMS int64) {
					owner, ok1 := ar.Actor(ownerID)
					tgt, ok2 := ar.Actor(tID)
					if !ok1 || !ok2 || !tgt.Alive || tgt.Generation != tGen || tgt.IsUntargetable(ar, dueMS) || tgt.CCImmune(ar, false, dueMS) || tgt.BuffVersion(329302) != ver {
						return
					}
					n.spawnBox(ar, owner, tgt, dueMS)
				})
			}
		})
		return true
	case 329201:
		denom := float64(max64(1, proj.Finish.AtMS-proj.Begin.AtMS))
		start := geometry.PointAt(proj.Start, proj.End, float64(proj.Previous.AtMS-proj.Begin.AtMS)/denom)
		end := geometry.PointAt(proj.Start, proj.End, math.Min(1.0, float64(nowMS-proj.Begin.AtMS)/denom))
		if a.CheckAbsorbed(self, proj, start, end, proj.Previous.AtMS, nowMS) {
			a.UnregisterProjectile(proj.ID)
			a.QueueSceneUpdate().ExpiredBullets = append(a.QueueSceneUpdate().ExpiredBullets, proj.ID)
			return true
		}
		stepMS := nowMS
		waterBlocked := false
		if water := a.WaterWallRects(nowMS); len(water) > 0 {
			if wh, ok := geometry.RectContact(start, end, water, 0); ok {
				waterBlocked = true
				stepMS = max64(proj.Previous.AtMS, min64(proj.Finish.AtMS-1, proj.Previous.AtMS+int64(math.Floor(float64(nowMS-proj.Previous.AtMS)*wh))))
				end = geometry.PointAt(proj.Start, proj.End, math.Min(1.0, float64(stepMS-proj.Begin.AtMS)/denom))
			}
		}
		type hitCand struct {
			frac float64
			tgt  *arena.TankActor
		}
		var contacts []hitCand
		for _, tgt := range a.ActorsInOrder() {
			if !tgt.Alive || tgt.IsUntargetable(a, stepMS) || hasGenKey(proj.HitsGen, tgt.ID, tgt.Generation) {
				continue
			}
			if _, isNoelBox := tgt.Behavior.(*NoelBoxBehavior); isNoelBox ||
				tgt.NPCTemplateID == 20017 || tgt.NPCTemplateID == 20006 || tgt.NPCTemplateID == 329303 ||
				tgt.TankID == 20017 || tgt.TankID == 20006 || tgt.TankID == 329303 {
				continue
			}
			if h, ok := arena.ActorContact(start, end, tgt, proj.Previous.AtMS, stepMS, 84.0); ok {
				contacts = append(contacts, hitCand{frac: h, tgt: tgt})
			}
		}
		sort.SliceStable(contacts, func(i, j int) bool {
			if contacts[i].frac != contacts[j].frac {
				return contacts[i].frac < contacts[j].frac
			}
			return contacts[i].tgt.ID < contacts[j].tgt.ID
		})
		for _, c := range contacts {
			if c.tgt.Camp != self.Camp && self.ProjectileBlockedInArena(a, c.tgt, proj.Basic, stepMS) {
				a.UnregisterProjectile(proj.ID)
				a.QueueSceneUpdate().ExpiredBullets = append(a.QueueSceneUpdate().ExpiredBullets, proj.ID)
				return true
			}
			proj.HitsGen = append(proj.HitsGen, arena.ActorGenKey{ID: c.tgt.ID, Generation: c.tgt.Generation})
			if c.tgt.Camp == self.Camp {
				_, _ = c.tgt.RestoreHP(a, proj.Raw, self, stepMS)
			} else {
				_, _ = self.Damage(a, c.tgt, proj.Raw, arena.DamageOptions{School: combatmath.SchoolEnergy}, stepMS)
			}
		}
		if waterBlocked || stepMS >= proj.Finish.AtMS {
			a.UnregisterProjectile(proj.ID)
			a.QueueSceneUpdate().ExpiredBullets = append(a.QueueSceneUpdate().ExpiredBullets, proj.ID)
			return true
		}
		proj.Previous.Set(stepMS)
		ownerID := self.ID
		a.Queue(min64(stepMS+20, proj.Finish.AtMS), func(ar *arena.Arena, dueMS int64) {
			if cur, ok := ar.Actor(ownerID); ok {
				cur.FlightStep(ar, proj, dueMS)
			}
		})
		return true
	default:
		// 329401 R or gift pickup (329103/329104/329105)
		denom := float64(max64(1, proj.Finish.AtMS-proj.Begin.AtMS))
		start := geometry.PointAt(proj.Start, proj.End, float64(proj.Previous.AtMS-proj.Begin.AtMS)/denom)
		end := geometry.PointAt(proj.Start, proj.End, math.Min(1.0, float64(nowMS-proj.Begin.AtMS)/denom))
		if a.CheckAbsorbed(self, proj, start, end, proj.Previous.AtMS, nowMS) {
			a.UnregisterProjectile(proj.ID)
			a.QueueSceneUpdate().ExpiredBullets = append(a.QueueSceneUpdate().ExpiredBullets, proj.ID)
			return true
		}
		stepMS := nowMS
		waterBlocked := false
		if water := a.WaterWallRects(nowMS); len(water) > 0 {
			if wh, ok := geometry.RectContact(start, end, water, 0); ok {
				waterBlocked = true
				stepMS = max64(proj.Previous.AtMS, min64(proj.Finish.AtMS-1, proj.Previous.AtMS+int64(math.Floor(float64(nowMS-proj.Previous.AtMS)*wh))))
				end = geometry.PointAt(proj.Start, proj.End, math.Min(1.0, float64(stepMS-proj.Begin.AtMS)/denom))
			}
		}
		if proj.SkillTemplate == 329401 {
			for _, tgt := range a.ActorsInOrder() {
				if tgt.Alive && tgt.Camp != self.Camp && !tgt.IsUntargetable(a, stepMS) {
					if _, hit := arena.ActorContact(start, end, tgt, proj.Previous.AtMS, stepMS, geometry.TankContactRadius); hit && self.ProjectileBlockedInArena(a, tgt, proj.Basic, stepMS) {
						a.UnregisterProjectile(proj.ID)
						a.QueueSceneUpdate().ExpiredBullets = append(a.QueueSceneUpdate().ExpiredBullets, proj.ID)
						return true
					}
				}
			}
		}
		if waterBlocked {
			a.UnregisterProjectile(proj.ID)
			a.QueueSceneUpdate().ExpiredBullets = append(a.QueueSceneUpdate().ExpiredBullets, proj.ID)
			return true
		}
		if stepMS >= proj.Finish.AtMS {
			a.UnregisterProjectile(proj.ID)
			a.QueueSceneUpdate().BlownBullets = append(a.QueueSceneUpdate().BlownBullets, proj.ID)
			if proj.SkillTemplate == 329401 {
				for _, tgt := range a.ActorsInOrder() {
					if !tgt.Alive || !tgt.IsAreaTargetable(a, stepMS) || geometry.Dist(proj.End, tgt.PositionAt(stepMS)) > 120.0 {
						continue
					}
					if tgt.Camp == self.Camp {
						if tgt.ID != self.ID || proj.SourceGeneration == self.Generation {
							_, _ = tgt.RestoreHP(a, proj.Raw, self, stepMS)
						}
					} else {
						_, _ = self.Damage(a, tgt, proj.Raw, arena.DamageOptions{School: combatmath.SchoolEnergy}, stepMS)
						tgt.ApplyBuff(a, arena.BuffSpec{TemplateID: 329402, SourceID: self.ID}, stepMS)
					}
				}
				return true
			}
			// Gift landing
			giftID := a.AddObject(proj.SkillTemplate, self.Camp, self.ID, intPoint(proj.End))
			var giftPrev, giftEnd arena.Deadline
			giftPrev.Set(stepMS)
			giftEnd.Set(stepMS + 5000)
			a.RegisterDeadline(&giftPrev, &giftEnd)
			ownerID := self.ID
			var pollGift func(ar *arena.Arena, dueMS int64)
			pollGift = func(ar *arena.Arena, dueMS int64) {
				var best *arena.TankActor
				bestFrac := 2.0
				for _, tgt := range ar.ActorsInOrder() {
					if !tgt.Alive || tgt.Camp != self.Camp || tgt.IsNPC || tgt.IsSummon || tgt.NPCTemplateID != 0 || tgt.IsUntargetable(ar, dueMS) {
						continue
					}
					if h, ok := geometry.CircleContact(tgt.PositionAt(giftPrev.AtMS), tgt.PositionAt(dueMS), proj.End, proj.End, 72.0); ok {
						if best == nil || h < bestFrac || (h == bestFrac && tgt.ID < best.ID) {
							best = tgt
							bestFrac = h
						}
					}
				}
				if best != nil || dueMS >= giftEnd.AtMS {
					ar.RemoveObject(giftID, best != nil)
					if best != nil {
						if owner, ok := ar.Actor(ownerID); ok {
							n.applyGiftReward(ar, owner, best, proj.SkillTemplate, proj.SourceGeneration, dueMS)
						}
					}
					return
				}
				giftPrev.Set(dueMS)
				ar.Queue(min64(dueMS+50, giftEnd.AtMS), pollGift)
			}
			a.Queue(stepMS+50, pollGift)
			return true
		}
		proj.Previous.Set(stepMS)
		ownerID := self.ID
		a.Queue(min64(stepMS+20, proj.Finish.AtMS), func(ar *arena.Arena, dueMS int64) {
			if cur, ok := ar.Actor(ownerID); ok {
				cur.FlightStep(ar, proj, dueMS)
			}
		})
		return true
	}
}

func (n *NoelBehavior) spawnBox(a *arena.Arena, owner, target *arena.TankActor, nowMS int64) {
	target.PrepareDisplacement(a, nowMS, false, false)
	target.Update(a, nowMS)
	target.Behavior.Interrupt(a, target, "noel_box", nowMS)
	tPos := target.PositionAt(nowMS)
	target.Position = intPoint(tPos)
	target.Motion = nil

	boxBeh := &NoelBoxBehavior{
		targetID:  target.ID,
		targetGen: target.Generation,
		spawn:     target.Position,
	}
	box, err := a.SpawnSummon(owner, arena.SummonConfig{
		TankID:   owner.TankID,
		Level:    owner.TankLevel,
		Camp:     owner.Camp,
		Position: target.Position,
		IsNPC:    true,
		Behavior: boxBeh,
		Name:     "Hộp Quà Noel",
	}, nowMS)
	if err != nil {
		return
	}
	box.NPCTemplateID = 329303
	box.NoelBoxID = 0
	box.Stats["iHp"] = "6000"
	box.Stats["iArmor"] = "0"
	box.Stats["iEgArmor"] = "0"
	box.Stats["iSpeed"] = "0"
	box.MaxHP = pycompat.DecimalFromInt(6000)
	box.HP = pycompat.DecimalFromInt(6000)
	box.LastSpeed = 0
	box.LastInterval = box.FireIntervalMS(a, nowMS)
	for _, k := range box.Cooldowns.Keys() {
		box.Cooldowns.Delete(k)
	}
	boxBeh.lastHold.Set(nowMS)
	a.RegisterDeadline(&boxBeh.lastHold)

	boxID := box.ID
	a.Queue(nowMS+8000, func(ar *arena.Arena, dueMS int64) {
		if cur, ok := ar.Actor(boxID); ok && cur.Alive {
			cur.CommitHP(ar, pycompat.DecimalFromInt(0), cur, false, dueMS)
		}
	})
	a.EmitPacket(arena.EncodeSpawnObject(a.SceneID, uint32(box.ID), 329303, int16(target.Position.X), int16(target.Position.Y), 6000, uint8(box.Camp), 6000, uint32(owner.ID)))
	box.ApplyBuff(a, arena.BuffSpec{TemplateID: 329303, SourceID: box.ID}, nowMS)
	for _, tmpl := range []int{329305, 329306, 329304} {
		target.ApplyBuff(a, arena.BuffSpec{TemplateID: tmpl, SourceID: owner.ID, DurationMS: 8000, HasDuration: true}, nowMS)
	}
	target.NoelBoxID = box.ID
	a.QueueSceneUpdate().Moves = append(a.QueueSceneUpdate().Moves, arena.MoveEvent{
		Owner: uint32(target.ID), X: int16(target.Position.X), Y: int16(target.Position.Y), Speed: 0, Direction: 8, Kind: 5,
	})
	target.SyncSpeed(a, nowMS)
}

func (n *NoelBehavior) Cast(a *arena.Arena, self *arena.TankActor, req arena.CastRequest, nowMS int64) bool {
	skillID, ok := noelSlots[req.Slot]
	if !ok {
		return false
	}
	if self.Blocked(a, "attack", nowMS) || self.SkillSealed(a, req.Slot, nowMS) || self.CooldownEnd(req.Slot) > nowMS {
		return false
	}
	start := ptFromInt(req.Start)
	dest := ptFromInt(req.Dest)
	if start == dest {
		return false
	}
	if req.Slot == 1 && n.eCount == 0 {
		return false
	}
	if req.Slot == 10 && n.rCount == 0 {
		return false
	}

	power := self.CombatStat(a, "iEgAtk", nowMS)
	var cdMS int64
	switch req.Slot {
	case 0:
		cdMS = self.SkillCooldown(a, self.FireIntervalMS(a, nowMS), 0)
	case 1, 10:
		cdMS = self.SkillCooldown(a, 1500, req.Slot)
	case 2:
		cdMS = self.SkillCooldown(a, 25000, 2)
	}
	self.SetCooldown(req.Slot, skillID, nowMS+cdMS)

	if req.Slot == 0 {
		self.Shoot(a, dest, arena.ShootOptions{
			SkillTemplate: 329100,
			School:        combatmath.SchoolEnergy,
			Basic:         true,
			Start:         &start,
			Raw:           power,
		}, nowMS)
		n.emitCD(a, self, 0, false)
		return true
	}

	n.dropGift(a, self, nowMS)
	if req.Slot == 2 {
		n.emitCD(a, self, 2, false)
		self.Shoot(a, dest, arena.ShootOptions{
			SkillTemplate: 329301,
			School:        combatmath.SchoolEnergy,
			Start:         &start,
			Raw:           pycompat.DecimalFromInt(0),
			ThroughWalls:  true,
		}, nowMS)
		return true
	}

	if req.Slot == 1 {
		n.eCount--
		n.ensureDeadlines(a)
		if !n.eNextCharge.Active {
			n.eNextCharge.Set(nowMS + self.SkillCooldown(a, 6000, -1))
		}
	} else {
		n.rCount--
		n.ensureDeadlines(a)
		if !n.rNextCharge.Active {
			n.rNextCharge.Set(nowMS + self.SkillCooldown(a, 6000, -1))
		}
	}
	n.syncCharges(self)

	castDest := dest
	if req.Slot == 10 {
		castDest = aimedPoint(start, dest, 720.0, false)
	}
	cast := &noelReadyState{
		slot:       req.Slot,
		skill:      skillID,
		dest:       castDest,
		power:      power,
		generation: self.Generation,
	}
	n.ready = cast
	self.PrepareDisplacement(a, nowMS, false, false)
	self.Position = intPoint(self.PositionAt(nowMS))
	self.Motion = nil

	ownerID := self.ID
	a.Queue(nowMS+50, func(ar *arena.Arena, dueMS int64) {
		cur, ok2 := ar.Actor(ownerID)
		if !ok2 || n.ready != cast || !cur.Alive || cast.generation != cur.Generation {
			return
		}
		n.ready = nil
		cStart := cur.PositionAt(dueMS)
		cur.SyncSpeed(ar, dueMS)
		mult := "1.65"
		if cast.slot == 1 {
			mult = "2.25"
			_, _ = cur.RestoreHP(ar, decMulStr(ar.DecCtx, cast.power, mult), cur, dueMS)
		}
		proj := cur.Shoot(ar, cast.dest, arena.ShootOptions{
			SkillTemplate: cast.skill,
			School:        combatmath.SchoolEnergy,
			Start:         &cStart,
			Raw:           decMulStr(ar.DecCtx, cast.power, mult),
			Power:         cast.power,
			ThroughWalls:  true,
			FixedDest:     cast.slot == 10,
		}, dueMS)
		if proj != nil && cast.slot == 1 {
			proj.HitsGen = append(proj.HitsGen, arena.ActorGenKey{ID: cur.ID, Generation: cur.Generation})
		}
	})

	a.QueueSceneUpdate().Skills = append(a.QueueSceneUpdate().Skills, arena.SkillEvent{
		Owner: uint32(self.ID), SkillID: uint32(skillID),
		SX: int16(start.X), SY: int16(start.Y), DX: int16(castDest.X), DY: int16(castDest.Y), Ready: 1,
	})
	n.emitCD(a, self, req.Slot, false)
	self.SyncSpeed(a, nowMS)
	return true
}

// NoelBoxBehavior implements the rescue box summon for Noel Space (329303).
type NoelBoxBehavior struct {
	arena.BaseBehavior
	targetID  int
	targetGen int
	spawn     geometry.IntPoint
	lastHold  arena.Deadline
}

func (b *NoelBoxBehavior) PositionOverride(int64) (geometry.Point, bool) {
	return ptFromInt(b.spawn), true
}

func (b *NoelBoxBehavior) HoldTarget(_ *arena.Arena, target *arena.TankActor, nowMS int64) {
	if target.ID != b.targetID || target.Generation != b.targetGen {
		return
	}
	if b.lastHold.Active && nowMS > b.lastHold.AtMS {
		target.FreezeCooldowns(nowMS - b.lastHold.AtMS)
	}
	b.lastHold.Set(nowMS)
}

func (b *NoelBoxBehavior) CCImmune(_ *arena.Arena, _ *arena.TankActor, _ bool, _ int64) bool {
	return true
}

func (b *NoelBoxBehavior) RejectBuff(a *arena.Arena, self *arena.TankActor, spec arena.BuffSpec, _ int64) bool {
	if spec.TemplateID == 50353 || spec.TemplateID == 359201 {
		return true
	}
	if a != nil {
		if row := buffRow(a.Catalog, spec.TemplateID); rowInt(row, "nEffectType", 0) == 28 {
			return true
		}
		if src, ok := a.Actor(spec.SourceID); ok && src.Camp != self.Camp {
			return true
		}
	}
	return false
}

func (b *NoelBoxBehavior) HealBlocked(*arena.Arena, *arena.TankActor, int64) bool {
	return true
}

func (b *NoelBoxBehavior) Cast(*arena.Arena, *arena.TankActor, arena.CastRequest, int64) bool {
	return true
}

func (b *NoelBoxBehavior) CommitHP(a *arena.Arena, self *arena.TankActor, beforeHP, nextHP *apd.Decimal, _ *arena.TankActor, nowMS int64) {
	if nextHP.IsZero() && beforeHP.Sign() > 0 {
		a.QueueSceneUpdate().Removed = append(a.QueueSceneUpdate().Removed, uint32(self.ID))
		if tgt, ok := a.Actor(b.targetID); ok && tgt.Generation == b.targetGen && tgt.NoelBoxID == self.ID {
			if b.lastHold.Active && nowMS > b.lastHold.AtMS {
				tgt.FreezeCooldowns(nowMS - b.lastHold.AtMS)
			}
			tgt.NoelBoxID = 0
			for _, tmpl := range []int{329304, 329305, 329306} {
				tgt.RemoveBuffByTemplate(a, tmpl, nowMS)
			}
			for _, slot := range tgt.Cooldowns.Keys() {
				a.EmitPacket(tgt.CooldownPacket(a, slot, nowMS))
			}
			tgt.SyncSpeed(a, nowMS)
		}
	}
}
