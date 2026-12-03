package tanks

import (
	"math"

	"github.com/cockroachdb/apd/v3"

	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/combatmath"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/gamedata"
	"github.com/bangbang/server-go/internal/pycompat"
)

var draculaSlots = map[int]int{0: 332100, 1: 332201, 2: 332301, 10: 332401}

type draculaCast struct {
	slot        int
	skill       int
	dest        geometry.Point
	power       *apd.Decimal
	generation  int
	begin       arena.Deadline
	targetID    int
	targetGen   int
	end         arena.Deadline
	nextTickAt  arena.Deadline
	hasLoans    bool
	atkLoan     *apd.Decimal
	armLoan     *apd.Decimal
	hasVersions bool
	loanVers    [4]int
}

type draculaDot struct {
	targetID  int
	targetGen int
	gen       int
	end       arena.Deadline
	version   int
}

type draculaRegen struct {
	end arena.Deadline
	gen int
}

// DraculaBehavior ports server/domain/actions/dracula_actions.py (10000057).
type DraculaBehavior struct {
	arena.BaseBehavior
	cat           *gamedata.Catalog
	self          *arena.TankActor
	ready         *draculaCast
	bat           *draculaCast
	link          *draculaCast
	regen         *draculaRegen
	dots          map[arena.ActorGenKey]*draculaDot
	loanEnd       arena.Deadline
	loanAtk       *apd.Decimal
	loanArm       *apd.Decimal
	loanTargetID  int
	loanTargetGen int
}

func newDraculaBehavior(cat *gamedata.Catalog) *DraculaBehavior {
	return &DraculaBehavior{
		cat:  cat,
		dots: make(map[arena.ActorGenKey]*draculaDot),
	}
}

// HandlesSlot0Cast prevents TankActor.executeCast from falling back to generic physical shots on rejected slot-0 casts.
func (d *DraculaBehavior) HandlesSlot0Cast() bool { return true }

// IsReady reports whether Dracula is in Space ritual windup (332301).
func (d *DraculaBehavior) IsReady() bool { return d.ready != nil }

func (d *DraculaBehavior) syncCooldownSlots(self *arena.TankActor) {
	if self == nil || self.Cooldowns == nil {
		return
	}
	for slot, skillID := range draculaSlots {
		cs, ok := self.Cooldowns.Get(slot)
		if !ok {
			self.Cooldowns.Set(slot, &arena.CooldownSlot{Slot: slot, SkillID: skillID})
		} else if cs.SkillID == 0 {
			cs.SkillID = skillID
		}
	}
}

func (d *DraculaBehavior) emitCD(a *arena.Arena, self *arena.TankActor, slot int, changed bool) {
	skill := draculaSlots[slot]
	end := self.CooldownEnd(slot)
	if slot == 1 && d.bat != nil {
		skill = 332221
		end = d.bat.begin.AtMS + 500
	}
	emitCooldownSlot(a, self, skill, slot, -1, end, 0, changed)
}

func (d *DraculaBehavior) CooldownPacket(_ *arena.Arena, self *arena.TankActor, slot int, _ int64) *arena.Packet {
	skill, ok := draculaSlots[slot]
	if !ok {
		return nil
	}
	end := self.CooldownEnd(slot)
	if slot == 1 && d.bat != nil {
		skill = 332221
		end = d.bat.begin.AtMS + 500
	}
	pkt := arena.EncodeCooldown(uint32(skill), uint8(slot), -1, uint64(end), 0, uint32(self.ID))
	return &pkt
}

func (d *DraculaBehavior) StatLoanDelta(statKey string, nowMS int64) *apd.Decimal {
	if !d.loanEnd.Active || nowMS >= d.loanEnd.AtMS || d.self == nil || !d.self.Alive {
		return nil
	}
	if statKey == "iAttack" && d.self.HasBuff(332413, nowMS) {
		return d.loanAtk
	}
	if statKey == "iArmor" && d.self.HasBuff(332415, nowMS) {
		return d.loanArm
	}
	return nil
}

func (d *DraculaBehavior) TargetStatLoanDelta(target *arena.TankActor, statKey string, nowMS int64) *apd.Decimal {
	if target == nil || !d.loanEnd.Active || nowMS >= d.loanEnd.AtMS {
		return nil
	}
	if target.ID != d.loanTargetID || target.Generation != d.loanTargetGen {
		return nil
	}
	var val *apd.Decimal
	if statKey == "iAttack" && target.HasBuff(332414, nowMS) {
		val = d.loanAtk
	} else if statKey == "iArmor" && target.HasBuff(332416, nowMS) {
		val = d.loanArm
	}
	if val == nil {
		return nil
	}
	neg := new(apd.Decimal)
	neg.Neg(val)
	return neg
}

func (d *DraculaBehavior) OnSpawn(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	d.self = self
	a.RegisterDeadline(&d.loanEnd)
	d.ready = nil
	d.bat = nil
	d.link = nil
	d.regen = nil
	d.loanEnd.Clear()
	d.loanAtk = nil
	d.loanArm = nil
	d.loanTargetID = 0
	d.loanTargetGen = 0
	d.syncCooldownSlots(self)
	d.emitCD(a, self, 1, true)
	applyBuffIDs(a, self, self, nowMS, 332101, 332102, 332103)
}

func (d *DraculaBehavior) Speed(_ *arena.Arena, _ *arena.TankActor, base float64, _ int64) float64 {
	if d.ready != nil {
		return 0
	}
	return base
}

func (d *DraculaBehavior) Blocked(_ *arena.Arena, _ *arena.TankActor, _ string, _ int64) bool {
	return d.ready != nil
}

func (d *DraculaBehavior) applyDot(a *arena.Arena, self, target *arena.TankActor, nowMS int64) {
	if a.Finished() {
		return
	}
	applyBuffIDs(a, self, target, nowMS, 332111)
	applyBuffIDs(a, self, self, nowMS, 332112)
	if d.regen != nil && d.regen.gen == self.Generation && d.regen.end.AtMS > nowMS {
		d.regen.end.Set(nowMS + 3000)
	} else {
		reg := &draculaRegen{gen: self.Generation}
		reg.end.Set(nowMS + 3000)
		a.RegisterDeadline(&reg.end)
		d.regen = reg
		d.queueRegen(a, self.ID, reg, nowMS+1000)
	}
	if !target.Alive || !target.HasBuff(332111, nowMS) {
		return
	}
	key := arena.ActorGenKey{ID: target.ID, Generation: target.Generation}
	ver := target.BuffVersion(332111)
	if mark, ok := d.dots[key]; ok && mark.gen == self.Generation && mark.end.AtMS > nowMS && mark.version == ver-1 {
		mark.end.Set(nowMS + 3000)
		mark.version = ver
		return
	}
	mark := &draculaDot{targetID: target.ID, targetGen: target.Generation, gen: self.Generation, version: ver}
	mark.end.Set(nowMS + 3000)
	a.RegisterDeadline(&mark.end)
	d.dots[key] = mark
	d.queueDot(a, self.ID, mark, nowMS+1000)
}

func (d *DraculaBehavior) queueDot(a *arena.Arena, ownerID int, mark *draculaDot, atMS int64) {
	a.Queue(atMS, func(ar *arena.Arena, dueMS int64) {
		tgt, ok := ar.Actor(mark.targetID)
		owner, ok2 := ar.Actor(ownerID)
		if !ok || !ok2 || !tgt.Alive || tgt.Generation != mark.targetGen || tgt.BuffVersion(332111) != mark.version || dueMS > mark.end.AtMS {
			return
		}
		_, _ = owner.Damage(ar, tgt, decMulStr(ar.DecCtx, tgt.MaxHP, "0.01"), arena.DamageOptions{
			School:             combatmath.SchoolTrue,
			Periodic:           true,
			DisableCrystalVamp: true,
		}, dueMS)
		if dueMS+1000 <= mark.end.AtMS {
			d.queueDot(ar, ownerID, mark, dueMS+1000)
		}
	})
}

func (d *DraculaBehavior) queueRegen(a *arena.Arena, ownerID int, reg *draculaRegen, atMS int64) {
	a.Queue(atMS, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(ownerID)
		if !ok || d.regen != reg || !cur.Alive || cur.Generation != reg.gen || dueMS > reg.end.AtMS {
			return
		}
		_, _ = cur.RestoreHP(ar, decMulStr(ar.DecCtx, cur.MaxHP, "0.01"), cur, dueMS)
		if dueMS+1000 <= reg.end.AtMS {
			d.queueRegen(ar, ownerID, reg, dueMS+1000)
		}
	})
}

func (d *DraculaBehavior) vampireRatio(a *arena.Arena, self *arena.TankActor) *apd.Decimal {
	var frac apd.Decimal
	_ = a.DecCtx.Quo(&frac, self.HP, self.MaxHP)
	return decSub(a.DecCtx, pycompat.MustDecimal("1.25"), &frac)
}

func (d *DraculaBehavior) hit(a *arena.Arena, self, target *arena.TankActor, raw *apd.Decimal, gen int, basic bool, nowMS int64) {
	current := self.Alive && self.Generation == gen
	var steal *apd.Decimal
	if current && !basic {
		steal = d.vampireRatio(a, self)
	}
	out, _ := self.Damage(a, target, raw, arena.DamageOptions{
		School:    combatmath.SchoolPhysical,
		Basic:     basic,
		Lifesteal: steal,
	}, nowMS)
	if current && out.Applied && out.Result.HPLoss != nil && out.Result.HPLoss.Sign() > 0 {
		d.applyDot(a, self, target, nowMS)
	}
}

func (d *DraculaBehavior) endBat(a *arena.Arena, self *arena.TankActor, burst bool, nowMS int64) {
	cast := d.bat
	if cast == nil {
		return
	}
	d.bat = nil
	for tmpl := 332202; tmpl <= 332210; tmpl++ {
		self.RemoveBuffByTemplate(a, tmpl, nowMS)
	}
	if self.Alive && cast.generation == self.Generation {
		applyBuffIDs(a, self, self, nowMS, 332221)
		if burst {
			curPos := self.PositionAt(nowMS)
			for _, tgt := range a.ActorsInOrder() {
				if !tgt.Alive || tgt.Camp == self.Camp || !tgt.IsAreaTargetable(a, nowMS) || geometry.Dist(curPos, tgt.PositionAt(nowMS)) > 120 {
					continue
				}
				d.hit(a, self, tgt, decMulStr(a.DecCtx, cast.power, "0.95"), cast.generation, false, nowMS)
			}
		}
	}
	if a.ActiveCaster != self || self.ID == 1 {
		d.emitCD(a, self, 1, true)
	}
	self.SyncSpeed(a, nowMS)
}

func (d *DraculaBehavior) endLink(a *arena.Arena, self *arena.TankActor, immediate bool, nowMS int64) {
	link := d.link
	if link == nil {
		return
	}
	d.link = nil
	self.SetCooldown(10, 332401, nowMS+self.SkillCooldown(a, 6000, 10))
	if self.BuffSource(332401) == self.ID {
		self.RemoveBuffByTemplate(a, 332401, nowMS)
	}
	self.RemoveBuffByTemplate(a, 332402, nowMS)
	d.emitCD(a, self, 10, false)
	tgt, hasTgt := a.Actor(link.targetID)
	if hasTgt && tgt.BuffSource(332401) == self.ID {
		tgt.RemoveBuffByTemplate(a, 332401, nowMS)
	}
	if immediate {
		d.loanEnd.Clear()
		d.loanAtk = nil
		d.loanArm = nil
		d.loanTargetID = 0
		d.loanTargetGen = 0
		for _, tmpl := range []int{332413, 332415} {
			if self.BuffSource(tmpl) == self.ID {
				self.RemoveBuffByTemplate(a, tmpl, nowMS)
			}
		}
		if hasTgt {
			for _, tmpl := range []int{332414, 332416} {
				if tgt.BuffSource(tmpl) == self.ID {
					tgt.RemoveBuffByTemplate(a, tmpl, nowMS)
				}
			}
		}
	} else if link.hasLoans {
		d.loanEnd.Set(nowMS + 1500)
		for _, tmpl := range []int{332413, 332415} {
			if self.BuffSource(tmpl) == self.ID {
				applyBuffDur(a, self, self, tmpl, 1500, nowMS)
			}
		}
		if hasTgt {
			for _, tmpl := range []int{332414, 332416} {
				if tgt.BuffSource(tmpl) == self.ID {
					applyBuffDur(a, self, tgt, tmpl, 1500, nowMS)
				}
			}
		}
	}
}

// OnTargetCleanse breaks active link and clears temporary stat loans if target is self or Dracula's link victim.
func (d *DraculaBehavior) OnTargetCleanse(a *arena.Arena, self *arena.TankActor, target *arena.TankActor, nowMS int64) {
	if target == nil {
		return
	}
	if d.link != nil && (target.ID == self.ID || target.ID == d.link.targetID) {
		d.endLink(a, self, true, nowMS)
	}
	d.clearLoans(a, self, target, nowMS)
}

func (d *DraculaBehavior) clearLoans(a *arena.Arena, self, target *arena.TankActor, nowMS int64) {
	if d.loanTargetID == 0 {
		return
	}
	if target != nil && target.ID != self.ID && (target.ID != d.loanTargetID || target.Generation != d.loanTargetGen) {
		return
	}
	tgtID := d.loanTargetID
	d.loanEnd.Clear()
	d.loanAtk = nil
	d.loanArm = nil
	d.loanTargetID = 0
	d.loanTargetGen = 0
	for _, tmpl := range []int{332413, 332415} {
		if self.BuffSource(tmpl) == self.ID {
			self.RemoveBuffByTemplate(a, tmpl, nowMS)
		}
	}
	if tgt, ok := a.Actor(tgtID); ok {
		for _, tmpl := range []int{332414, 332416} {
			if tgt.BuffSource(tmpl) == self.ID {
				tgt.RemoveBuffByTemplate(a, tmpl, nowMS)
			}
		}
	}
}

func (d *DraculaBehavior) unlock(a *arena.Arena, self *arena.TankActor, cast *draculaCast, nowMS int64) {
	if cast == nil {
		return
	}
	for _, ident := range []int{self.ID, cast.targetID} {
		act, ok := a.Actor(ident)
		if !ok || !act.DraculaRitualActive {
			continue
		}
		act.DraculaRitualActive = false
		removeBuffIDs(a, act, nowMS, 332311, 332312, 332313)
		act.SyncSpeed(a, nowMS)
	}
}

func (d *DraculaBehavior) Interrupt(a *arena.Arena, self *arena.TankActor, _ string, nowMS int64) {
	if d.ready != nil {
		cast := d.ready
		d.ready = nil
		self.SetCooldown(2, 332301, nowMS+self.SkillCooldown(a, 6000, 2))
		d.unlock(a, self, cast, nowMS)
		a.EmitPacket(arena.EncodeInterrupt(uint32(self.ID), 332301))
		d.emitCD(a, self, 2, false)
	}
	if !self.Alive {
		d.endLink(a, self, true, nowMS)
		d.endBat(a, self, false, nowMS)
	}
	self.SyncSpeed(a, nowMS)
}

func (d *DraculaBehavior) OnControl(a *arena.Arena, self *arena.TankActor, _ *arena.TankActor, buff *arena.BuffInstance, nowMS int64) {
	if d.ready == nil || buff == nil {
		return
	}
	row := buffRow(d.cat, buff.TemplateID)
	eff := rowInt(row, "nEffectType", 0)
	mask := rowInt(row, "fEffectValB", 0)
	if (eff == 35 || eff == 66) && (mask == 0 || (mask&4) != 0) {
		d.Interrupt(a, self, "control", nowMS)
	}
}

func (d *DraculaBehavior) OnTargetDeath(a *arena.Arena, self *arena.TankActor, victim *arena.TankActor, nowMS int64) {
	d.clearLoans(a, self, victim, nowMS)
	if d.link != nil && d.link.targetID == victim.ID {
		d.endLink(a, self, true, nowMS)
	}
	if d.ready != nil && d.ready.targetID == victim.ID {
		d.Interrupt(a, self, "target_death", nowMS)
	}
}

// DamageLifesteal computes hit-time HP-ratio spell vamp for bat swarm projectiles (332211),
// mirroring Python DraculaActions._flight running before damage resolution.
func (d *DraculaBehavior) DamageLifesteal(a *arena.Arena, self, _ *arena.TankActor, opts arena.DamageOptions, _ int64) *apd.Decimal {
	if opts.SkillID == 332211 && !opts.Reflected {
		if self.Alive {
			return d.vampireRatio(a, self)
		}
		return pycompat.DecimalFromInt(0)
	}
	return nil
}

func (d *DraculaBehavior) OnBulletHit(a *arena.Arena, self, target *arena.TankActor, proj *arena.FlightProjectile, out arena.HitOutcome, nowMS int64) {
	if self.Alive && self.Generation == proj.SourceGeneration && out.Applied && out.Result.HPLoss != nil && out.Result.HPLoss.Sign() > 0 {
		d.applyDot(a, self, target, nowMS)
	}
}

func (d *DraculaBehavior) Cast(a *arena.Arena, self *arena.TankActor, req arena.CastRequest, nowMS int64) bool {
	slot := req.Slot
	if slot == 1 && d.bat != nil {
		if nowMS >= d.bat.begin.AtMS+500 && !self.Blocked(a, "attack", nowMS) && !self.SkillSealed(a, 1, nowMS) {
			d.endBat(a, self, true, nowMS)
			return true
		}
		return false
	}
	skillID, ok := draculaSlots[slot]
	if !ok || self.Blocked(a, "attack", nowMS) || self.SkillSealed(a, slot, nowMS) || self.CooldownEnd(slot) > nowMS {
		return false
	}
	start := ptFromInt(req.Start)
	dest := ptFromInt(req.Dest)
	var target *arena.TankActor
	if slot == 2 || slot == 10 {
		t, ok := a.Actor(req.TargetID)
		maxR := 264.0
		if slot == 10 {
			maxR = 360.0
		}
		if !ok || t == self || !t.Alive || t.IsUntargetable(a, nowMS) || t.NPCTemplateID != 0 || t.IsNPC || t.IsSummon || t.IsMapObject || geometry.Dist(start, t.PositionAt(nowMS)) > maxR || (slot == 10 && t.Camp == self.Camp) {
			return false
		}
		if t.Camp != self.Camp && !a.TeamVisible(self, t, nowMS) {
			return false
		}
		target = t
	}
	if (slot == 2 && d.link != nil) || (slot == 0 && start == dest) {
		return false
	}
	power := self.CombatStat(a, "iAttack", nowMS)
	baseCD := map[int]int64{0: self.FireIntervalMS(a, nowMS), 1: 8000, 2: 30000, 10: 5000}[slot]
	self.SetCooldown(slot, skillID, nowMS+self.SkillCooldown(a, baseCD, slot))
	if slot == 0 {
		self.Shoot(a, dest, arena.ShootOptions{
			SkillTemplate: 332100,
			School:        combatmath.SchoolPhysical,
			Basic:         true,
			Raw:           power,
			Start:         &start,
		}, nowMS)
		if a.ActiveCaster != self {
			d.emitCD(a, self, 0, false)
		}
		return true
	}
	cast := &draculaCast{
		slot:       slot,
		skill:      skillID,
		dest:       dest,
		power:      power,
		generation: self.Generation,
	}
	cast.begin.Set(nowMS)
	a.RegisterDeadline(&cast.begin, &cast.end, &cast.nextTickAt)
	if slot == 2 {
		emitSkillReadyScene(a, self, skillID, start, dest, req.TargetID)
	} else {
		emitSkillScene(a, self, skillID, start, dest, req.TargetID)
	}
	switch slot {
	case 1:
		d.bat = cast
		for _, tgt := range a.ActorsInOrder() {
			if !tgt.Alive || tgt.Camp == self.Camp || !tgt.IsAreaTargetable(a, nowMS) || geometry.Dist(start, tgt.PositionAt(nowMS)) > 120 {
				continue
			}
			d.hit(a, self, tgt, decMulStr(a.DecCtx, power, "0.68"), self.Generation, false, nowMS)
		}
		for tmpl := 332202; tmpl <= 332210; tmpl++ {
			applyBuffIDs(a, self, self, nowMS, tmpl)
		}
		d.queueBat(a, self.ID, cast, 1, nowMS+500)
	case 10:
		cast.targetID = target.ID
		cast.targetGen = target.Generation
		cast.end.Set(nowMS + 5000)
		cast.nextTickAt.Set(nowMS + 1000)
		d.link = cast
		applyBuffIDs(a, self, target, nowMS, 332401)
		applyBuffIDs(a, self, self, nowMS, 332402)
		d.queueLink(a, self.ID, cast, nowMS+50)
	case 2:
		cast.targetID = target.ID
		cast.targetGen = target.Generation
		cast.dest = target.PositionAt(nowMS)
		d.ready = cast
		for _, pair := range []struct {
			act  *arena.TankActor
			tmpl int
		}{{self, 332311}, {target, 332313}} {
			if pair.act.Camp != self.Camp && pair.act.CCImmune(a, false, nowMS) {
				continue
			}
			origin := pair.act.PrepareDisplacement(a, nowMS, false, false)
			pair.act.Position = origin
			pair.act.Motion = nil
			applyBuffIDs(a, self, pair.act, nowMS, pair.tmpl)
			pair.act.DraculaRitualActive = true
			pair.act.SyncSpeed(a, nowMS)
		}
		ownerID := self.ID
		a.Queue(nowMS+1500, func(ar *arena.Arena, dueMS int64) {
			cur, ok := ar.Actor(ownerID)
			if !ok || d.ready != cast {
				return
			}
			tgt, ok2 := ar.Actor(cast.targetID)
			if !ok2 || !cur.Alive || !tgt.Alive || tgt.Generation != cast.targetGen || tgt.IsUntargetable(ar, dueMS) {
				d.Interrupt(ar, cur, "invalid", dueMS)
				return
			}
			ch, th := cur.HP, tgt.HP
			cm, tm := cur.MaxHP, tgt.MaxHP
			vamp := d.vampireRatio(ar, cur)
			d.ready = nil
			d.unlock(ar, cur, cast, dueMS)
			emitSkillScene(ar, cur, 332301, cur.PositionAt(dueMS), tgt.PositionAt(dueMS), tgt.ID)
			var q1, q2 apd.Decimal
			_ = ar.DecCtx.Quo(&q1, ch, cm)
			_ = ar.DecCtx.Mul(&q1, &q1, tm)
			_ = ar.DecCtx.QuantizeMilli(&q1, &q1)
			_ = ar.DecCtx.Quo(&q2, th, tm)
			_ = ar.DecCtx.Mul(&q2, &q2, cm)
			_ = ar.DecCtx.QuantizeMilli(&q2, &q2)
			one := pycompat.DecimalFromInt(1)
			cand := &q1
			if tm.Cmp(one) < 0 {
				if cand.Cmp(tm) < 0 {
					cand = tm
				}
			} else if cand.Cmp(one) < 0 {
				cand = one
			}
			if cand.Cmp(tm) > 0 {
				cand = tm
			}
			after := &q2
			if cm.Cmp(one) < 0 {
				if after.Cmp(cm) < 0 {
					after = cm
				}
			} else if after.Cmp(one) < 0 {
				after = one
			}
			if after.Cmp(cm) > 0 {
				after = cm
			}
			if tgt.Camp == cur.Camp {
				tgt.CommitHP(ar, cand, cur, false, dueMS)
				cur.CommitHP(ar, after, cur, false, dueMS)
			} else {
				floorVal := int64(0)
				if tgt.DeathFloor > 0 {
					floorVal = tgt.DeathFloor
				}
				if tgt.HasBuff(359301, dueMS) && floorVal < 1 {
					floorVal = 1
				}
				floor := pycompat.DecimalFromInt(floorVal)
				if th.Cmp(floor) < 0 {
					floor = th
				}
				loss := decSub(ar.DecCtx, th, cand)
				maxLoss := decSub(ar.DecCtx, th, floor)
				if loss.Sign() < 0 {
					loss = pycompat.DecimalFromInt(0)
				}
				if maxLoss.Sign() < 0 {
					maxLoss = pycompat.DecimalFromInt(0)
				}
				if maxLoss.Cmp(loss) < 0 {
					loss = maxLoss
				}
				tgt.CommitHP(ar, decSub(ar.DecCtx, th, loss), cur, false, dueMS)
				curHP := after
				if ch.Cmp(curHP) > 0 {
					curHP = ch
				}
				cur.CommitHP(ar, curHP, cur, false, dueMS)
				out, _ := cur.Damage(ar, tgt, decMulStr(ar.DecCtx, cast.power, "3.58"), arena.DamageOptions{
					School:     combatmath.SchoolPhysical,
					Lifesteal:  vamp,
					HPSwapLoss: loss,
				}, dueMS)
				if out.Applied && out.Result.HPLoss != nil && out.Result.HPLoss.Sign() > 0 {
					d.applyDot(ar, cur, tgt, dueMS)
				}
			}
			cur.SyncSpeed(ar, dueMS)
		})
	}
	if a.ActiveCaster != self || (slot == 1 && self.ID == 1) {
		d.emitCD(a, self, slot, slot == 1)
	}
	self.SyncSpeed(a, nowMS)
	return true
}

func (d *DraculaBehavior) queueBat(a *arena.Arena, ownerID int, cast *draculaCast, idx int, atMS int64) {
	a.Queue(atMS, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(ownerID)
		if !ok || d.bat != cast || !cur.Alive || cur.Generation != cast.generation {
			return
		}
		start := cur.PositionAt(dueMS)
		var best *arena.TankActor
		bestD := math.Inf(1)
		for _, tgt := range ar.ActorsInOrder() {
			if !tgt.Alive || tgt.Camp == cur.Camp || isNonTankActor(tgt) || tgt.IsUntargetable(ar, dueMS) {
				continue
			}
			dist := geometry.Dist(start, tgt.PositionAt(dueMS))
			if dist <= 360 && ar.TeamVisible(cur, tgt, dueMS) {
				if dist < bestD || (dist == bestD && (best == nil || tgt.ID < best.ID)) {
					bestD = dist
					best = tgt
				}
			}
		}
		if best != nil {
			cur.Shoot(ar, best.PositionAt(dueMS), arena.ShootOptions{
				SkillTemplate: 332211,
				School:        combatmath.SchoolPhysical,
				Raw:           decMulStr(ar.DecCtx, cast.power, "0.66"),
				Start:         &start,
				Target:        best,
				ThroughWalls:  true,
			}, dueMS)
		}
		if idx == 6 {
			d.endBat(ar, cur, true, dueMS)
		} else {
			d.queueBat(ar, ownerID, cast, idx+1, dueMS+500)
		}
	})
}

func (d *DraculaBehavior) queueLink(a *arena.Arena, ownerID int, link *draculaCast, atMS int64) {
	a.Queue(atMS, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(ownerID)
		if !ok || d.link != link {
			return
		}
		tgt, ok2 := ar.Actor(link.targetID)
		if !cur.Alive || cur.Generation != link.generation || cur.InStasis(dueMS) || !ok2 || !tgt.Alive || tgt.Generation != link.targetGen {
			d.endLink(ar, cur, true, dueMS)
			return
		}
		if link.hasVersions {
			if cur.BuffVersion(332413) != link.loanVers[0] ||
				cur.BuffVersion(332415) != link.loanVers[1] ||
				tgt.BuffVersion(332414) != link.loanVers[2] ||
				tgt.BuffVersion(332416) != link.loanVers[3] {
				d.endLink(ar, cur, true, dueMS)
				return
			}
		}
		if tgt.IsUntargetable(ar, dueMS) || geometry.Dist(cur.PositionAt(dueMS), tgt.PositionAt(dueMS)) > 360 {
			d.endLink(ar, cur, false, dueMS)
			return
		}
		if dueMS >= link.nextTickAt.AtMS {
			raw := cur.CombatStat(ar, "iAttack", dueMS)
			if !link.hasLoans {
				atk := decMulStr(ar.DecCtx, tgt.CombatStat(ar, "iAttack", dueMS), "0.1")
				arm := decMulStr(ar.DecCtx, tgt.CombatStat(ar, "iArmor", dueMS), "0.1")
				if atk.Sign() < 0 {
					atk = pycompat.DecimalFromInt(0)
				}
				if arm.Sign() < 0 {
					arm = pycompat.DecimalFromInt(0)
				}
				link.atkLoan = atk
				link.armLoan = arm
			}
			before := [4]int{
				cur.BuffVersion(332413),
				cur.BuffVersion(332415),
				tgt.BuffVersion(332414),
				tgt.BuffVersion(332416),
			}
			applyBuffIDs(ar, cur, cur, dueMS, 332413, 332415)
			applyBuffIDs(ar, cur, tgt, dueMS, 332414, 332416)
			after := [4]int{
				cur.BuffVersion(332413),
				cur.BuffVersion(332415),
				tgt.BuffVersion(332414),
				tgt.BuffVersion(332416),
			}
			if after[0] == before[0] || !cur.HasBuff(332413, dueMS) || cur.BuffSource(332413) != cur.ID ||
				after[1] == before[1] || !cur.HasBuff(332415, dueMS) || cur.BuffSource(332415) != cur.ID ||
				after[2] == before[2] || !tgt.HasBuff(332414, dueMS) || tgt.BuffSource(332414) != cur.ID ||
				after[3] == before[3] || !tgt.HasBuff(332416, dueMS) || tgt.BuffSource(332416) != cur.ID {
				d.endLink(ar, cur, true, dueMS)
				return
			}
			link.hasLoans = true
			link.hasVersions = true
			link.loanVers = after
			d.loanAtk = link.atkLoan
			d.loanArm = link.armLoan
			d.loanTargetID = tgt.ID
			d.loanTargetGen = tgt.Generation
			d.loanEnd.Set(dueMS + 1500)
			d.hit(ar, cur, tgt, raw, link.generation, false, dueMS)
			link.nextTickAt.Set(link.nextTickAt.AtMS + 1000)
		}
		if d.link != link {
			return
		}
		if dueMS >= link.end.AtMS {
			d.endLink(ar, cur, false, dueMS)
			return
		}
		d.queueLink(ar, ownerID, link, min64(dueMS+50, link.end.AtMS))
	})
}
