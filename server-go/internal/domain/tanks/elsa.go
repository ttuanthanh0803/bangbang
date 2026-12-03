package tanks

import (
	"github.com/cockroachdb/apd/v3"

	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/combatmath"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/gamedata"
)

var elsaSlots = map[int]int{0: 381100, 1: 381201, 2: 381301, 10: 381401}

type elsaCast struct {
	slot       int
	skill      int
	pos        geometry.Point
	dest       geometry.Point
	power      *apd.Decimal
	begin      arena.Deadline
	generation int
	objID      uint32
}

// ElsaBehavior ports server/domain/actions/elsa_actions.py (10000106).
type ElsaBehavior struct {
	arena.BaseBehavior
	cat         *gamedata.Catalog
	ready       *elsaCast
	channel     *elsaCast
	rCount      int
	rNextCharge arena.Deadline
	hitCaps     map[uint32]*apd.Decimal
}

func newElsaBehavior(cat *gamedata.Catalog) *ElsaBehavior {
	return &ElsaBehavior{
		cat:     cat,
		rCount:  2,
		hitCaps: make(map[uint32]*apd.Decimal),
	}
}

// HandlesSlot0Cast prevents TankActor.executeCast from falling back to generic physical shots on rejected slot-0 casts.
func (e *ElsaBehavior) HandlesSlot0Cast() bool { return true }

// IsReady reports whether Elsa is in E ready windup or Space channel.
func (e *ElsaBehavior) IsReady() bool { return e.ready != nil || e.channel != nil }

// ShiftDeadlines shifts active per-cast deadlines on pause/resume (Arena.ShiftAll)
// without double-shifting e.rNextCharge (which is registered with a.RegisterDeadline).
func (e *ElsaBehavior) ShiftDeadlines(deltaMS int64) {
	if deltaMS == 0 {
		return
	}
	if e.ready != nil {
		e.ready.begin.Shift(deltaMS)
	}
	if e.channel != nil {
		e.channel.begin.Shift(deltaMS)
	}
}

func (e *ElsaBehavior) syncRSlot(self *arena.TankActor) {
	if self == nil || self.Cooldowns == nil {
		return
	}
	cs, ok := self.Cooldowns.Get(10)
	if !ok {
		cs = &arena.CooldownSlot{Slot: 10, SkillID: elsaSlots[10]}
		self.Cooldowns.Set(10, cs)
	}
	if cs.SkillID == 0 {
		cs.SkillID = elsaSlots[10]
	}
	if cs.Charges == nil {
		cs.Charges = &combatmath.Charges{Maximum: 2}
	}
	cs.Charges.Maximum = 2
	cs.Charges.Available = e.rCount
	if e.rNextCharge.Active {
		cs.NextCharge.Set(e.rNextCharge.AtMS)
	} else {
		cs.NextCharge.Clear()
	}
}

func (e *ElsaBehavior) syncCooldownSlots(self *arena.TankActor) {
	if self == nil || self.Cooldowns == nil {
		return
	}
	for slot, skillID := range elsaSlots {
		cs, ok := self.Cooldowns.Get(slot)
		if !ok {
			self.Cooldowns.Set(slot, &arena.CooldownSlot{Slot: slot, SkillID: skillID})
		} else if cs.SkillID == 0 {
			cs.SkillID = skillID
		}
	}
	e.syncRSlot(self)
}

func (e *ElsaBehavior) emitCD(a *arena.Arena, self *arena.TankActor, slot int, changed bool) {
	skill := elsaSlots[slot]
	end := self.CooldownEnd(slot)
	if slot == 2 && e.channel != nil {
		skill = 381501
		end = e.channel.begin.AtMS + 1000
	}
	cnt := int8(-1)
	var nextCharge int64
	if slot == 10 {
		cnt = int8(e.rCount)
		if e.rNextCharge.Active {
			nextCharge = e.rNextCharge.AtMS
		}
	}
	emitCooldownSlot(a, self, skill, slot, cnt, end, nextCharge, changed)
}

func (e *ElsaBehavior) CooldownPacket(_ *arena.Arena, self *arena.TankActor, slot int, _ int64) *arena.Packet {
	skill, ok := elsaSlots[slot]
	if !ok {
		return nil
	}
	end := self.CooldownEnd(slot)
	if slot == 2 && e.channel != nil {
		skill = 381501
		end = e.channel.begin.AtMS + 1000
	}
	cnt := int8(-1)
	var nextCharge int64
	if slot == 10 {
		cnt = int8(e.rCount)
		if e.rNextCharge.Active {
			nextCharge = e.rNextCharge.AtMS
		}
	}
	pkt := arena.EncodeCooldown(uint32(skill), uint8(slot), cnt, uint64(end), uint64(nextCharge), uint32(self.ID))
	return &pkt
}

func (e *ElsaBehavior) OnSpawn(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	a.RegisterDeadline(&e.rNextCharge)
	e.ready = nil
	e.channel = nil
	e.hitCaps = make(map[uint32]*apd.Decimal)
	e.syncCooldownSlots(self)
	e.emitCD(a, self, 2, true)
	for tmpl := 381101; tmpl <= 381105; tmpl++ {
		applyBuffIDs(a, self, self, nowMS, tmpl)
	}
}

func (e *ElsaBehavior) LimitHit(a *arena.Arena, self *arena.TankActor, amount *apd.Decimal, _ *arena.TankActor, opts arena.DamageOptions, _ int64) *apd.Decimal {
	cap := decMulStr(a.DecCtx, self.MaxHP, "0.15")
	var q apd.Decimal
	if err := a.DecCtx.QuantizeMilli(&q, cap); err == nil {
		cap = &q
	}
	if opts.BulletID == 0 {
		if cap.Cmp(amount) < 0 {
			return cap
		}
		return amount
	}
	rem, ok := e.hitCaps[opts.BulletID]
	if !ok {
		rem = cap
	}
	allowed := amount
	if rem.Cmp(allowed) < 0 {
		allowed = rem
	}
	e.hitCaps[opts.BulletID] = decSub(a.DecCtx, rem, allowed)
	return allowed
}

func (e *ElsaBehavior) markTarget(a *arena.Arena, self, target *arena.TankActor, nowMS int64) {
	for tmpl := 381111; tmpl <= 381116; tmpl++ {
		applyBuffDur(a, self, target, tmpl, 2000, nowMS)
	}
}

func (e *ElsaBehavior) OnSkillDamage(a *arena.Arena, self, source *arena.TankActor, out arena.HitOutcome, _ arena.DamageOptions, nowMS int64) {
	if !self.Alive || out.Result.HPLoss == nil || out.Result.HPLoss.Sign() <= 0 {
		return
	}
	e.markTarget(a, self, source, nowMS)
	applyBuffIDs(a, self, self, nowMS, 381121, 381122)
}

func (e *ElsaBehavior) hit(a *arena.Arena, self, target *arena.TankActor, raw *apd.Decimal, nowMS int64) {
	marked := target.HasBuff(381114, nowMS) && target.BuffSource(381114) == self.ID
	dmg := raw
	if marked {
		dmg = decMulStr(a.DecCtx, raw, "1.5")
	}
	out := dealSchoolDamage(a, self, target, dmg, combatmath.SchoolEnergy, 0, nowMS)
	if out.Applied && out.Result.HPLoss != nil && out.Result.HPLoss.Sign() > 0 {
		e.markTarget(a, self, target, nowMS)
		if marked && a.RNG.Float64() < 0.25 {
			applyBuffIDs(a, self, target, nowMS, 381131)
			if target.HasBuff(381131, nowMS) {
				applyBuffDur(a, self, target, 381132, 500, nowMS)
			}
		}
	}
}

func (e *ElsaBehavior) Speed(_ *arena.Arena, _ *arena.TankActor, base float64, _ int64) float64 {
	if e.ready != nil || e.channel != nil {
		return 0
	}
	return base
}

func (e *ElsaBehavior) Blocked(_ *arena.Arena, _ *arena.TankActor, _ string, _ int64) bool {
	return e.ready != nil || e.channel != nil
}

func (e *ElsaBehavior) Interrupt(a *arena.Arena, self *arena.TankActor, _ string, nowMS int64) {
	if e.ready != nil {
		a.EmitPacket(arena.EncodeInterrupt(uint32(self.ID), 381201))
		e.ready = nil
	}
	if e.channel != nil {
		a.RemoveObject(e.channel.objID, false)
		e.channel = nil
		a.EmitPacket(arena.EncodeInterrupt(uint32(self.ID), 381301))
		removeBuffIDs(a, self, nowMS, 381303, 381305, 381306, 381307, 381308)
		if a.ActiveCaster != self || a.CurrentSlot != 2 || self.ID == 1 {
			e.emitCD(a, self, 2, true)
		}
	}
	self.SyncSpeed(a, nowMS)
}

func (e *ElsaBehavior) OnControl(a *arena.Arena, self *arena.TankActor, _ *arena.TankActor, buff *arena.BuffInstance, nowMS int64) {
	if buff == nil {
		return
	}
	row := buffRow(e.cat, buff.TemplateID)
	eff := rowInt(row, "nEffectType", 0)
	mask := rowInt(row, "fEffectValB", 0)
	blocked := (e.ready != nil && (mask == 0 || (mask&2) != 0)) ||
		(e.channel != nil && (mask == 0 || (mask&4) != 0))
	if (eff == 35 || eff == 66) && blocked {
		e.Interrupt(a, self, "control", nowMS)
	}
}

func (e *ElsaBehavior) Update(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	for e.rNextCharge.Active && e.rNextCharge.AtMS <= nowMS {
		e.rCount = min(2, e.rCount+1)
		if e.rCount < 2 {
			e.rNextCharge.Set(e.rNextCharge.AtMS + self.SkillCooldown(a, 8000, -1))
		} else {
			e.rNextCharge.Clear()
		}
		e.syncRSlot(self)
		e.emitCD(a, self, 10, false)
	}
	if e.ready != nil && self.SkillSealed(a, 1, nowMS) {
		e.Interrupt(a, self, "sealed", nowMS)
	}
	if e.channel != nil {
		for _, bk := range self.Buffs.Keys() {
			b, ok := self.Buffs.Get(bk)
			if !ok || !b.End.Active || b.End.AtMS <= nowMS || b.TemplateID == 381305 || b.TemplateID == 381308 {
				continue
			}
			row := buffRow(e.cat, b.TemplateID)
			eff := b.EffectType
			if eff == 0 {
				eff = rowInt(row, "nEffectType", 0)
			}
			mask := rowInt(row, "fEffectValB", 0)
			if (eff == 35 || eff == 66) && (mask == 0 || (mask&4) != 0) {
				e.Interrupt(a, self, "silenced", nowMS)
				break
			}
		}
	}
	if len(e.hitCaps) > 0 {
		projs := a.ActiveProjectiles()
		if len(projs) == 0 {
			clear(e.hitCaps)
		} else {
			live := make(map[uint32]struct{}, len(projs))
			for _, p := range projs {
				live[p.ID] = struct{}{}
			}
			for id := range e.hitCaps {
				if _, ok := live[id]; !ok {
					delete(e.hitCaps, id)
				}
			}
		}
	}
}

func (e *ElsaBehavior) Cast(a *arena.Arena, self *arena.TankActor, req arena.CastRequest, nowMS int64) bool {
	slot := req.Slot
	if slot == 2 && e.channel != nil {
		if nowMS >= e.channel.begin.AtMS+1000 {
			e.Interrupt(a, self, "cancel", nowMS)
			return true
		}
		return false
	}
	skillID, ok := elsaSlots[slot]
	if !ok || self.Blocked(a, "attack", nowMS) || self.SkillSealed(a, slot, nowMS) || nowMS < self.CooldownEnd(slot) {
		return false
	}
	start := ptFromInt(req.Start)
	dest := ptFromInt(req.Dest)
	if (slot == 10 && e.rCount == 0) || ((slot == 0 || slot == 1) && start == dest) {
		return false
	}
	power := self.CombatStat(a, "iEgAtk", nowMS)
	baseCD := map[int]int64{0: self.FireIntervalMS(a, nowMS), 1: 6000, 2: 25000, 10: 4000}[slot]
	self.SetCooldown(slot, skillID, nowMS+self.SkillCooldown(a, baseCD, slot))
	if slot == 0 {
		self.Shoot(a, dest, arena.ShootOptions{
			SkillTemplate: 381100,
			School:        combatmath.SchoolEnergy,
			Basic:         true,
			Raw:           power,
			Start:         &start,
		}, nowMS)
		if a.ActiveCaster != self {
			e.emitCD(a, self, 0, false)
		}
		return true
	}
	cast := &elsaCast{
		slot:       slot,
		skill:      skillID,
		pos:        aimedPoint(start, dest, 600, false),
		dest:       dest,
		power:      power,
		generation: self.Generation,
	}
	cast.begin.Set(nowMS)
	ownerID := self.ID
	if slot == 10 {
		e.rCount--
		if !e.rNextCharge.Active {
			e.rNextCharge.Set(nowMS + self.SkillCooldown(a, 8000, -1))
		}
		e.syncRSlot(self)
		cast.objID = a.AddObject(381401, self.Camp, self.ID, intPoint(cast.pos))
		a.Queue(nowMS+650, func(ar *arena.Arena, dueMS int64) {
			ar.RemoveObject(cast.objID, false)
			cur, ok := ar.Actor(ownerID)
			if !ok {
				return
			}
			expID := ar.AddObject(381403, cur.Camp, cur.ID, intPoint(cast.pos))
			ar.Queue(dueMS+1000, func(ar2 *arena.Arena, _ int64) {
				ar2.RemoveObject(expID, false)
			})
			for _, tgt := range ar.ActorsInOrder() {
				if !tgt.Alive || tgt.Camp == cur.Camp || !tgt.IsAreaTargetable(ar, dueMS) {
					continue
				}
				d := geometry.Dist(cast.pos, tgt.PositionAt(dueMS))
				if d > 168 {
					continue
				}
				if d > 72 {
					applyBuffIDs(ar, cur, tgt, dueMS, 381412)
				}
				e.hit(ar, cur, tgt, decMulStr(ar.DecCtx, cast.power, "2.37"), dueMS)
				if d > 72 && tgt.HasBuff(381412, dueMS) {
					applyBuffIDs(ar, cur, tgt, dueMS, 381415)
				}
			}
		})
		if a.ActiveCaster != self {
			e.emitCD(a, self, 10, false)
		}
		return true
	}
	body := self.PrepareDisplacement(a, nowMS, false, false)
	self.Position = body
	self.Motion = nil
	emitSkillReadyScene(a, self, skillID, start, dest, 0)
	if slot == 1 {
		e.ready = cast
		a.Queue(nowMS+200, func(ar *arena.Arena, dueMS int64) {
			cur, ok := ar.Actor(ownerID)
			if !ok || e.ready != cast || !cur.Alive || cur.Generation != cast.generation {
				return
			}
			e.ready = nil
			cur.SyncSpeed(ar, dueMS)
			curStart := cur.PositionAt(dueMS)
			emitSkillScene(ar, cur, 381201, curStart, cast.dest, 0)
			for _, tgt := range ar.ActorsInOrder() {
				if !tgt.Alive || tgt.Camp == cur.Camp || !tgt.IsAreaTargetable(ar, dueMS) || !geometry.InCone(tgt.PositionAt(dueMS), curStart, cast.dest, 360, 60) {
					continue
				}
				e.hit(ar, cur, tgt, decMulStr(ar.DecCtx, cast.power, "1.88"), dueMS)
				if ar.Finished() {
					return
				}
				if tgt.Alive {
					pos := tgt.PositionAt(dueMS)
					pushDest := aimedPoint(curStart, pos, geometry.Dist(curStart, pos)+216, true)
					if !tgt.CCImmune(ar, false, dueMS) {
						tgt.SetMotion(ar, pos, pushDest, 480, 8, 1, dueMS)
						if tgt.Motion != nil {
							tgt.ForcedUntil.Set(tgt.Motion.End.AtMS)
							destPt := intPoint(tgt.Motion.Dest)
							ar.QueueSceneUpdate().Moves = append(ar.QueueSceneUpdate().Moves, arena.MoveEvent{
								Owner:     uint32(tgt.ID),
								X:         int16(destPt.X),
								Y:         int16(destPt.Y),
								Speed:     480,
								Direction: 8,
								Kind:      1,
							})
						}
					}
					applyBuffIDs(ar, cur, tgt, dueMS, 381203, 381204)
				}
			}
		})
	} else {
		e.channel = cast
		cast.objID = a.AddObject(381301, self.Camp, self.ID, intPoint(cast.pos))
		applyBuffIDs(a, self, self, nowMS, 381303, 381305, 381306, 381307, 381308)
		e.queueWave(a, self, cast, 1, nowMS+750)
	}
	if a.ActiveCaster != self || (slot == 2 && self.ID == 1) {
		e.emitCD(a, self, slot, slot == 2)
	}
	self.SyncSpeed(a, nowMS)
	return true
}

func (e *ElsaBehavior) queueWave(a *arena.Arena, self *arena.TankActor, cast *elsaCast, idx int, atMS int64) {
	ownerID := self.ID
	a.Queue(atMS, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(ownerID)
		if !ok || e.channel != cast || !cur.Alive || cur.Generation != cast.generation {
			return
		}
		if idx == 1 {
			ar.RemoveObject(cast.objID, false)
			cast.objID = ar.AddObject(381302, cur.Camp, cur.ID, intPoint(cast.pos))
		}
		for _, tgt := range ar.ActorsInOrder() {
			if !tgt.Alive || tgt.Camp == cur.Camp || !tgt.IsAreaTargetable(ar, dueMS) || geometry.Dist(cast.pos, tgt.PositionAt(dueMS)) > 216 {
				continue
			}
			raw := decMulStr(ar.DecCtx, cast.power, "1.77")
			if tgt.NPCTemplateID == 20017 || tgt.NPCTemplateID == 20006 {
				raw = decMulStr(ar.DecCtx, raw, "0.25")
			}
			e.hit(ar, cur, tgt, raw, dueMS)
		}
		if idx == 5 {
			e.Interrupt(ar, cur, "done", dueMS)
		} else {
			e.queueWave(ar, cur, cast, idx+1, dueMS+750)
		}
	})
}
