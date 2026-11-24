package tanks

import (
	"github.com/cockroachdb/apd/v3"

	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/combatmath"
	"github.com/bangbang/server-go/internal/gamedata"
	"github.com/bangbang/server-go/internal/pycompat"
)

var kanekiSlots = map[int]int{0: 350100, 1: 350201, 2: 350301, 10: 350401}

// KanekiBehavior ports server/domain/actions/kaneki_actions.py (10000076).
type KanekiBehavior struct {
	arena.BaseBehavior
	rCount         int
	rNextCharge    arena.Deadline
	passiveReadyAt arena.Deadline
	hitCaps        map[uint32]*apd.Decimal
}

func newKanekiBehavior(_ *gamedata.Catalog) *KanekiBehavior {
	return &KanekiBehavior{
		rCount:  2,
		hitCaps: make(map[uint32]*apd.Decimal),
	}
}

func (k *KanekiBehavior) HandlesSlot0Cast() bool {
	return true
}

func (k *KanekiBehavior) syncRCharge(self *arena.TankActor) {
	if self == nil || self.Cooldowns == nil {
		return
	}
	cs, ok := self.Cooldowns.Get(10)
	if !ok {
		cs = &arena.CooldownSlot{Slot: 10, SkillID: kanekiSlots[10]}
		self.Cooldowns.Set(10, cs)
	}
	if cs.Charges == nil {
		cs.Charges = &combatmath.Charges{Maximum: 2}
	}
	cs.Charges.Maximum = 2
	cs.Charges.Available = k.rCount
	if k.rNextCharge.Active {
		cs.NextCharge.Set(k.rNextCharge.AtMS)
	} else {
		cs.NextCharge.Clear()
	}
}

func (k *KanekiBehavior) syncCooldownSlots(self *arena.TankActor) {
	if self == nil || self.Cooldowns == nil {
		return
	}
	for slot, skillID := range kanekiSlots {
		cs, ok := self.Cooldowns.Get(slot)
		if !ok {
			self.Cooldowns.Set(slot, &arena.CooldownSlot{Slot: slot, SkillID: skillID})
		} else if cs.SkillID == 0 {
			cs.SkillID = skillID
		}
	}
	k.syncRCharge(self)
}

func (k *KanekiBehavior) emitCD(a *arena.Arena, self *arena.TankActor, slot int) {
	cnt := int8(-1)
	var nextCharge int64
	if slot == 10 {
		cnt = int8(k.rCount)
		if k.rNextCharge.Active {
			nextCharge = k.rNextCharge.AtMS
		}
	}
	emitCooldownSlot(a, self, kanekiSlots[slot], slot, cnt, self.CooldownEnd(slot), nextCharge, false)
}

func (k *KanekiBehavior) CooldownPacket(_ *arena.Arena, self *arena.TankActor, slot int, _ int64) *arena.Packet {
	sid, ok := kanekiSlots[slot]
	if !ok {
		return nil
	}
	cnt := int8(-1)
	var nextCharge int64
	if slot == 10 {
		cnt = int8(k.rCount)
		if k.rNextCharge.Active {
			nextCharge = k.rNextCharge.AtMS
		}
	}
	pkt := arena.EncodeCooldown(uint32(sid), uint8(slot), cnt, uint64(self.CooldownEnd(slot)), uint64(nextCharge), uint32(self.ID))
	return &pkt
}

func (k *KanekiBehavior) OnSpawn(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	a.RegisterDeadline(&k.rNextCharge, &k.passiveReadyAt)
	k.hitCaps = make(map[uint32]*apd.Decimal)
	k.passiveReadyAt.Clear()
	k.syncCooldownSlots(self)
	self.ApplyBuff(a, arena.BuffSpec{TemplateID: 350101, SourceID: self.ID}, nowMS)
}

func (k *KanekiBehavior) LimitHit(a *arena.Arena, self *arena.TankActor, amount *apd.Decimal, _ *arena.TankActor, opts arena.DamageOptions, nowMS int64) *apd.Decimal {
	if !self.HasBuff(350302, nowMS) {
		return amount
	}
	cap := decMulStr(a.DecCtx, self.MaxHP, "0.05")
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
	rem, ok := k.hitCaps[opts.BulletID]
	if !ok {
		rem = cap
	}
	allowed := amount
	if rem.Cmp(allowed) < 0 {
		allowed = rem
	}
	k.hitCaps[opts.BulletID] = decSub(a.DecCtx, rem, allowed)
	return allowed
}

func (k *KanekiBehavior) proc(a *arena.Arena, self *arena.TankActor, gen int, nowMS int64) {
	if !self.Alive || gen != self.Generation || (k.passiveReadyAt.Active && nowMS < k.passiveReadyAt.AtMS) {
		return
	}
	k.passiveReadyAt.Set(nowMS + 100)
	applyBuffIDs(a, self, self, nowMS, 350111, 350112)
}

func (k *KanekiBehavior) Update(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	for k.rNextCharge.Active && k.rNextCharge.AtMS <= nowMS {
		k.rCount = min(2, k.rCount+1)
		if k.rCount < 2 {
			k.rNextCharge.Set(k.rNextCharge.AtMS + self.SkillCooldown(a, 10000, -1))
		} else {
			k.rNextCharge.Clear()
		}
		k.syncRCharge(self)
		k.emitCD(a, self, 10)
	}
}

func (k *KanekiBehavior) HandleFlight(a *arena.Arena, self *arena.TankActor, proj *arena.FlightProjectile, nowMS int64) bool {
	if proj.SkillTemplate != 350211 {
		return false
	}
	if !self.Alive || self.Generation != proj.SourceGeneration {
		a.UnregisterProjectile(proj.ID)
		a.QueueSceneUpdate().ExpiredBullets = append(a.QueueSceneUpdate().ExpiredBullets, proj.ID)
		return true
	}
	piercingStep(a, self, proj, nowMS, false, 36.0, func(target *arena.TankActor) {
		current := self.Alive && self.Generation == proj.SourceGeneration
		missing := decSub(a.DecCtx, self.MaxHP, self.HP)
		raw := decAdd(a.DecCtx, decMulStr(a.DecCtx, proj.Power, "1.47"), decMulStr(a.DecCtx, missing, "0.1"))
		out := dealSchoolDamage(a, self, target, raw, combatmath.SchoolPhysical, 350211, nowMS)
		if out.Applied && out.Result.HPLoss != nil && out.Result.HPLoss.Sign() > 0 {
			k.proc(a, self, proj.SourceGeneration, nowMS)
		}
		if current {
			_, _ = self.RestoreHP(a, decMulStr(a.DecCtx, self.MaxHP, "0.1"), self, nowMS)
			self.SetCooldown(1, 350201, nowMS+self.SkillCooldown(a, 1500, 1))
			k.emitCD(a, self, 1)
		}
		applyBuffIDs(a, self, target, nowMS, 350215)
	})
	return true
}

func (k *KanekiBehavior) queueRegen(a *arena.Arena, self *arena.TankActor, gen, ver, idx int, atMS int64) {
	id := self.ID
	a.Queue(atMS, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(id)
		if !ok || !cur.Alive || cur.Generation != gen || cur.BuffVersion(350301) != ver {
			return
		}
		missing := decSub(ar.DecCtx, cur.MaxHP, cur.HP)
		_, _ = cur.RestoreHP(ar, decMulStr(ar.DecCtx, missing, "0.05"), cur, dueMS)
		if idx < 10 {
			k.queueRegen(ar, cur, gen, ver, idx+1, dueMS+500)
		}
	})
}

func (k *KanekiBehavior) Cast(a *arena.Arena, self *arena.TankActor, req arena.CastRequest, nowMS int64) bool {
	slot := req.Slot
	skillID, ok := kanekiSlots[slot]
	if !ok || !self.Alive || self.SkillSealed(a, slot, nowMS) || self.CooldownEnd(slot) > nowMS {
		return false
	}
	if (slot != 2 && self.Blocked(a, "attack", nowMS)) || (slot == 10 && k.rCount == 0) {
		return false
	}
	start := ptFromInt(req.Start)
	dest := ptFromInt(req.Dest)
	if (slot == 0 || slot == 1 || slot == 10) && start == dest {
		return false
	}
	power := self.CombatStat(a, "iAttack", nowMS)
	baseCD := map[int]int64{0: self.FireIntervalMS(a, nowMS), 1: 6000, 2: 20000, 10: 5000}[slot]
	self.SetCooldown(slot, skillID, nowMS+self.SkillCooldown(a, baseCD, slot))
	if slot == 0 {
		self.Shoot(a, dest, arena.ShootOptions{
			SkillTemplate: 350100,
			School:        combatmath.SchoolPhysical,
			Basic:         true,
			Raw:           power,
			Start:         &start,
		}, nowMS)
		if a.ActiveCaster != self {
			k.emitCD(a, self, 0)
		}
		return true
	}
	emitSkillScene(a, self, skillID, start, dest, 0)
	if slot == 1 || slot == 10 {
		mult := "0.85"
		if slot == 10 {
			mult = "0.8"
		}
		nextHP := decMulStr(a.DecCtx, self.HP, mult)
		one := pycompat.DecimalFromInt(1)
		if nextHP.Cmp(one) < 0 {
			nextHP = one
		}
		if self.HP.Cmp(nextHP) < 0 {
			nextHP = self.HP
		}
		self.CommitHP(a, nextHP, self, false, nowMS)
	}
	switch slot {
	case 1:
		self.Shoot(a, dest, arena.ShootOptions{
			SkillTemplate: 350211,
			School:        combatmath.SchoolPhysical,
			Raw:           pycompat.DecimalFromInt(0),
			Start:         &start,
			ThroughWalls:  true,
			Power:         power,
		}, nowMS)
	case 10:
		k.rCount--
		if !k.rNextCharge.Active {
			k.rNextCharge.Set(nowMS + self.SkillCooldown(a, 10000, -1))
		}
		k.syncRCharge(self)
		missing := decSub(a.DecCtx, self.MaxHP, self.HP)
		raw := decAdd(a.DecCtx, decMulStr(a.DecCtx, power, "1.64"), decMulStr(a.DecCtx, missing, "0.1"))
		for _, tgt := range coneEnemyTargets(a, self, start, dest, 408, 60, nowMS) {
			out := dealSchoolDamage(a, self, tgt, raw, combatmath.SchoolPhysical, 350401, nowMS)
			if out.Applied && out.Result.HPLoss != nil && out.Result.HPLoss.Sign() > 0 {
				k.proc(a, self, self.Generation, nowMS)
			}
			_, _ = self.RestoreHP(a, decMulStr(a.DecCtx, self.MaxHP, "0.1"), self, nowMS)
			applyBuffIDs(a, self, tgt, nowMS, 350405)
		}
	case 2:
		k.hitCaps = make(map[uint32]*apd.Decimal)
		applyBuffIDs(a, self, self, nowMS, 350301, 350302, 350303)
		k.queueRegen(a, self, self.Generation, self.BuffVersion(350301), 1, nowMS+500)
	}
	if a.ActiveCaster != self {
		k.emitCD(a, self, slot)
	}
	return true
}
