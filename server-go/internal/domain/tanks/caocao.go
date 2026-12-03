package tanks

import (
	"github.com/cockroachdb/apd/v3"

	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/combatmath"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/pycompat"
)

var caoCaoSlots = map[int]int{0: 366100, 1: 366201, 2: 366301, 10: 366401}
var caoCaoSlotOrder = []int{0, 1, 2, 10}

func caoEmitMoveScene(a *arena.Arena, self *arena.TankActor, dest geometry.IntPoint, speed int16, kind uint8) {
	a.QueueSceneUpdate().Moves = append(a.QueueSceneUpdate().Moves, arena.MoveEvent{
		Owner:     uint32(self.ID),
		X:         int16(dest.X),
		Y:         int16(dest.Y),
		Speed:     speed,
		Direction: 8,
		Kind:      kind,
	})
}

func isCaoCaoNonTank(t *arena.TankActor) bool {
	return t.NPCTemplateID != 0 || t.IsNPC || t.IsSummon || t.IsMapObject || t.IsBase || t.IsRobo
}

type caoAura struct {
	end        arena.Deadline
	generation int
}

type caoCast struct {
	slot             int
	targetID         int
	targetGeneration int
	generation       int
	power            *apd.Decimal
	dest             geometry.Point
	end              arena.Deadline
}

// CaoCaoBehavior implements tank 10000091 (CaoCao).
type CaoCaoBehavior struct {
	arena.BaseBehavior
	ready          *caoCast
	dash           *caoCast
	aura           *caoAura
	hostage        *caoCast
	passiveDamage  *apd.Decimal
	passiveReadyAt arena.Deadline
}

// NewCaoCaoBehavior constructs a CaoCao tank behavior.
func NewCaoCaoBehavior() arena.TankBehavior {
	return &CaoCaoBehavior{passiveDamage: pycompat.DecimalFromInt(0)}
}

// HandlesSlot0Cast prevents TankActor.executeCast from falling back to generic physical shots on rejected slot-0 casts.
func (t *CaoCaoBehavior) HandlesSlot0Cast() bool { return true }

// IsReady reports whether CaoCao is winding up, dashing, or holding a hostage.
func (t *CaoCaoBehavior) IsReady() bool {
	return t.ready != nil || t.dash != nil || t.hostage != nil
}

func (t *CaoCaoBehavior) syncCooldownSlots(self *arena.TankActor) {
	if self == nil || self.Cooldowns == nil {
		return
	}
	for _, slot := range caoCaoSlotOrder {
		skillID := caoCaoSlots[slot]
		cs, ok := self.Cooldowns.Get(slot)
		if !ok {
			self.Cooldowns.Set(slot, &arena.CooldownSlot{Slot: slot, SkillID: skillID})
		} else if cs.SkillID == 0 {
			cs.SkillID = skillID
		}
	}
}

// CooldownPacket returns the MsgSBattleCooldown (1572) packet for slot.
func (t *CaoCaoBehavior) CooldownPacket(_ *arena.Arena, self *arena.TankActor, slot int, _ int64) *arena.Packet {
	skillID, ok := caoCaoSlots[slot]
	if !ok {
		return nil
	}
	pkt := arena.EncodeCooldown(uint32(skillID), uint8(slot), -1, uint64(max64(0, self.CooldownEnd(slot))), 0, uint32(self.ID))
	return &pkt
}

func (t *CaoCaoBehavior) emitCD(a *arena.Arena, self *arena.TankActor, slot int) {
	emitCooldownSlot(a, self, caoCaoSlots[slot], slot, -1, self.CooldownEnd(slot), 0, false)
}

func (t *CaoCaoBehavior) OnSpawn(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	a.RegisterDeadline(&t.passiveReadyAt)
	t.ready, t.dash, t.aura, t.hostage = nil, nil, nil, nil
	t.passiveDamage = pycompat.DecimalFromInt(0)
	t.passiveReadyAt.Clear()
	t.syncCooldownSlots(self)
	applyBuffIDs(a, self, self, nowMS, 366101, 366102)
}

func (t *CaoCaoBehavior) SpeedOverride(a *arena.Arena, self *arena.TankActor, nowMS int64) (float64, bool) {
	if t.ready != nil || t.dash != nil || t.hostage != nil {
		return 0, true
	}
	return 0, false
}

func (t *CaoCaoBehavior) Blocked(a *arena.Arena, self *arena.TankActor, action string, nowMS int64) bool {
	return t.ready != nil || t.dash != nil || t.hostage != nil || t.BaseBehavior.Blocked(a, self, action, nowMS)
}

func (t *CaoCaoBehavior) startAura(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	if !self.Alive {
		return
	}
	if t.aura != nil && t.aura.end.AtMS >= nowMS {
		t.aura.end.Set(nowMS + 5000)
	} else {
		aura := &caoAura{generation: self.Generation}
		aura.end.Set(nowMS + 5000)
		a.RegisterDeadline(&aura.end)
		t.aura = aura
		t.stepAura(a, self.ID, aura, nowMS+500)
	}
	applyBuffIDs(a, self, self, nowMS, 366401, 366402, 366403, 366404)
}

func (t *CaoCaoBehavior) stepAura(a *arena.Arena, ownerID int, aura *caoAura, atMS int64) {
	a.Queue(atMS, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(ownerID)
		if !ok || t.aura != aura || !cur.Alive || aura.generation != cur.Generation {
			return
		}
		if dueMS > aura.end.AtMS {
			t.aura = nil
			return
		}
		power := cur.CombatStat(ar, "iAttack", dueMS)
		for _, tgt := range ar.ActorsInOrder() {
			if !tgt.Alive || tgt.Camp == cur.Camp || !tgt.IsAreaTargetable(ar, dueMS) || geometry.Dist(cur.PositionAt(dueMS), tgt.PositionAt(dueMS)) > 240 {
				continue
			}
			out := dealSchoolDamage(ar, cur, tgt, decMulStr(ar.DecCtx, power, "0.5"), combatmath.SchoolPhysical, 366401, dueMS)
			if out.Applied && out.Result.HPLoss != nil && out.Result.HPLoss.Sign() > 0 && !isCaoCaoNonTank(tgt) {
				_, _ = cur.RestoreHP(ar, decMulStr(ar.DecCtx, cur.MaxHP, "0.02"), cur, dueMS)
			}
		}
		if dueMS < aura.end.AtMS {
			t.stepAura(ar, ownerID, aura, dueMS+500)
		} else {
			t.aura = nil
		}
	})
}

func (t *CaoCaoBehavior) OnDamage(a *arena.Arena, self, source *arena.TankActor, hit arena.HitOutcome, opts arena.DamageOptions, nowMS int64) {
	if !self.Alive || !hit.Applied || hit.Result.HPLoss == nil || hit.Result.HPLoss.Sign() <= 0 {
		return
	}
	if !t.passiveReadyAt.Active || nowMS >= t.passiveReadyAt.AtMS {
		t.passiveDamage = decAdd(a.DecCtx, t.passiveDamage, hit.Result.HPLoss)
		thresh := decMulStr(a.DecCtx, self.MaxHP, "0.3")
		if t.passiveDamage.Cmp(thresh) >= 0 {
			t.passiveDamage = pycompat.DecimalFromInt(0)
			t.passiveReadyAt.Set(nowMS + 15000)
			applyBuffIDs(a, self, self, nowMS, 366103, 366104)
		}
	}
}

func (t *CaoCaoBehavior) OnSkillDamage(a *arena.Arena, self, source *arena.TankActor, hit arena.HitOutcome, _ arena.DamageOptions, nowMS int64) {
	if self.Alive && hit.Applied && hit.Result.HPLoss != nil && hit.Result.HPLoss.Sign() > 0 && self.HasBuff(366103, nowMS) {
		_, _ = self.RestoreHP(a, decMulStr(a.DecCtx, self.MaxHP, "0.03"), self, nowMS)
	}
}

func (t *CaoCaoBehavior) release(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	cast := t.hostage
	if cast == nil {
		return
	}
	t.hostage = nil
	removeBuffIDs(a, self, nowMS, 366806, 366807, 366808, 366809, 366810, 366811)
	if self.Alive {
		applyBuffIDs(a, self, self, nowMS, 366901)
	}
	self.SyncSpeed(a, nowMS)
	if tgt, ok := a.Actor(cast.targetID); ok {
		if tgt.CaoCaoHostageOwnerID == self.ID && tgt.CaoCaoHostageGen == cast.generation {
			tgt.CaoCaoHostageOwnerID = 0
			tgt.CaoCaoHostageGen = 0
			tgt.CaoCaoHostageEnd.Clear()
		}
		removeBuffIDs(a, tgt, nowMS, 366301, 366601, 366801, 366802, 366803, 366804, 366805)
		if tgt.Alive {
			applyBuffIDs(a, self, tgt, nowMS, 366901)
		}
		tgt.SyncSpeed(a, nowMS)
	}
	self.SyncSpeed(a, nowMS)
}

func (t *CaoCaoBehavior) RedirectDamage(a *arena.Arena, self *arena.TankActor, amount *apd.Decimal, school combatmath.School, nowMS int64) *apd.Decimal {
	cast := t.hostage
	if cast == nil {
		return amount
	}
	tgt, ok := a.Actor(cast.targetID)
	if !ok || !tgt.Alive || cast.end.AtMS <= nowMS || tgt.Generation != cast.targetGeneration {
		t.release(a, self, nowMS)
		return amount
	}
	var half, rem apd.Decimal
	_ = a.DecCtx.Quo(&half, amount, pycompat.DecimalFromInt(2))
	_ = a.DecCtx.Sub(&rem, amount, &half)
	_, _ = self.Damage(a, tgt, &half, arena.DamageOptions{
		School:         school,
		Reflected:      true,
		ResolvedDamage: &half,
	}, nowMS)
	return &rem
}

func (t *CaoCaoBehavior) OnTargetDeath(a *arena.Arena, self, target *arena.TankActor, nowMS int64) {
	if t.hostage != nil && t.hostage.targetID == target.ID {
		t.release(a, self, nowMS)
	}
	if t.dash != nil && t.dash.targetID == target.ID {
		t.Interrupt(a, self, "death", nowMS)
	}
	if self.Alive && target.Camp != self.Camp && !isCaoCaoNonTank(target) &&
		target.HasDamageCredit && target.DamageCreditID == self.ID && target.DamageCreditGen == self.Generation {
		t.startAura(a, self, nowMS)
	}
}

func (t *CaoCaoBehavior) Interrupt(a *arena.Arena, self *arena.TankActor, _ string, nowMS int64) {
	if t.ready != nil {
		a.EmitPacket(arena.EncodeInterrupt(uint32(self.ID), 366301))
		t.ready = nil
	}
	if t.dash != nil {
		self.Position = self.StopPosition(a, nowMS, false)
		self.Motion = nil
		self.ForcedUntil.Clear()
		t.dash = nil
		removeBuffIDs(a, self, nowMS, 366302)
		caoEmitMoveScene(a, self, self.Position, 0, 5)
	}
	if !self.Alive {
		t.aura = nil
		t.release(a, self, nowMS)
	}
	self.SyncSpeed(a, nowMS)
}

func (t *CaoCaoBehavior) OnControl(a *arena.Arena, self, source *arena.TankActor, buff *arena.BuffInstance, nowMS int64) {
	if buff == nil || (t.ready == nil && t.dash == nil) {
		return
	}
	row := buffRow(a.Catalog, buff.TemplateID)
	et := buff.EffectType
	if et == 0 {
		et = rowInt(row, "nEffectType", 0)
	}
	mask := rowInt(row, "fEffectValB", 0)
	if (et == 30 || et == 35 || et == 66) && (mask == 0 || (mask&4) != 0) {
		t.Interrupt(a, self, "control", nowMS)
	}
}

func (t *CaoCaoBehavior) HandleFlight(a *arena.Arena, self *arena.TankActor, proj *arena.FlightProjectile, nowMS int64) bool {
	if proj.SkillTemplate != 366201 {
		return false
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
	pos := proj.End
	for _, tgt := range a.ActorsInOrder() {
		if !tgt.Alive || tgt.Camp == self.Camp || !tgt.IsAreaTargetable(a, nowMS) || geometry.Dist(pos, tgt.PositionAt(nowMS)) > 144 {
			continue
		}
		_, _ = self.Damage(a, tgt, proj.Raw, arena.DamageOptions{
			School:           combatmath.SchoolPhysical,
			SkillID:          366201,
			SourceGeneration: proj.SourceGeneration,
			HasSourceGen:     true,
		}, nowMS)
		if a.Finished() {
			return true
		}
		applyBuffIDs(a, self, tgt, nowMS, 366202)
		if tgt.Alive && !tgt.CCImmune(a, false, nowMS) {
			old := ptFromInt(tgt.PrepareDisplacement(a, nowMS, false, false))
			dest := aimedPoint(old, pos, 72, false)
			tgt.SetMotion(a, old, dest, 300, 8, 1, nowMS)
			if tgt.Motion != nil {
				tgt.ForcedUntil.Set(tgt.Motion.End.AtMS)
				caoEmitMoveScene(a, tgt, intPoint(tgt.Motion.Dest), 300, 1)
			}
		}
	}
	return true
}

func (t *CaoCaoBehavior) stepDash(a *arena.Arena, ownerID int, cast *caoCast, atMS int64) {
	a.Queue(atMS, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(ownerID)
		if !ok || t.dash != cast {
			return
		}
		tgt, okT := ar.Actor(cast.targetID)
		if !cur.Alive || !okT || !tgt.Alive || tgt.Generation != cast.targetGeneration {
			t.Interrupt(ar, cur, "abort", dueMS)
			return
		}
		if geometry.Dist(cur.PositionAt(dueMS), tgt.PositionAt(dueMS)) <= 72 {
			t.hold(ar, cur, cast, tgt, dueMS)
			return
		}
		if cur.Motion == nil || dueMS >= min64(cast.end.AtMS, cur.Motion.End.AtMS) {
			t.Interrupt(ar, cur, "end", dueMS)
			return
		}
		t.stepDash(ar, ownerID, cast, min64(dueMS+20, cast.end.AtMS))
	})
}

func (t *CaoCaoBehavior) hold(a *arena.Arena, self *arena.TankActor, cast *caoCast, tgt *arena.TankActor, nowMS int64) {
	t.dash = nil
	self.Position = self.StopPosition(a, nowMS, false)
	self.Motion = nil
	self.ForcedUntil.Clear()
	removeBuffIDs(a, self, nowMS, 366302)
	if !tgt.Alive || tgt.IsUntargetable(a, nowMS) || tgt.Generation != cast.targetGeneration {
		self.SyncSpeed(a, nowMS)
		return
	}
	// Remove all CC-immunity buffs (nEffectType == 54) held by tgt.
	for _, b := range tgt.Buffs.Values() {
		et := b.EffectType
		if et == 0 {
			et = rowInt(buffRow(a.Catalog, b.TemplateID), "nEffectType", 0)
		}
		if et == 54 {
			tgt.RemoveBuff(a, b.InstID, nowMS)
		}
	}
	tgt.Position = tgt.StopPosition(a, nowMS, false)
	tgt.Motion = nil
	tgt.ForcedUntil.Clear()
	if tgt.Behavior != nil {
		tgt.Behavior.Interrupt(a, tgt, "hold", nowMS)
	}
	applyBuffIDs(a, self, tgt, nowMS, 366801, 366802, 366803, 366804, 366805)
	applyBuffIDs(a, self, self, nowMS, 366806, 366807, 366808, 366809, 366810, 366811)
	cast.end.Set(nowMS + 3000)
	t.hostage = cast
	tgt.CaoCaoHostageOwnerID = self.ID
	tgt.CaoCaoHostageGen = cast.generation
	tgt.CaoCaoHostageEnd.Set(nowMS + 3000)
	caoEmitMoveScene(a, self, self.Position, 0, 5)
	caoEmitMoveScene(a, tgt, tgt.Position, 0, 5)
	self.SyncSpeed(a, nowMS)
	tgt.SyncSpeed(a, nowMS)
	t.stepHostage(a, self.ID, cast, 1, nowMS+250)
}

func (t *CaoCaoBehavior) stepHostage(a *arena.Arena, ownerID int, cast *caoCast, tick int, atMS int64) {
	a.Queue(atMS, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(ownerID)
		if !ok || t.hostage != cast {
			return
		}
		tgt, okT := ar.Actor(cast.targetID)
		if !cur.Alive || !okT || !tgt.Alive || tgt.Generation != cast.targetGeneration {
			t.release(ar, cur, dueMS)
			return
		}
		_, _ = cur.Damage(ar, tgt, decMulStr(ar.DecCtx, cast.power, "0.2"), arena.DamageOptions{
			School:   combatmath.SchoolPhysical,
			SkillID:  366301,
			Periodic: true,
		}, dueMS)
		if t.hostage == cast {
			if tick < 12 {
				t.stepHostage(ar, ownerID, cast, tick+1, dueMS+250)
			} else {
				t.release(ar, cur, dueMS)
			}
		}
	})
}

func (t *CaoCaoBehavior) Cast(a *arena.Arena, self *arena.TankActor, req arena.CastRequest, nowMS int64) bool {
	slot := req.Slot
	skillID, ok := caoCaoSlots[slot]
	if !ok || self.Blocked(a, "attack", nowMS) || self.SkillSealed(a, slot, nowMS) || nowMS < self.CooldownEnd(slot) {
		return false
	}
	start := ptFromInt(req.Start)
	dest := ptFromInt(req.Dest)
	var enemy *arena.TankActor
	if slot == 2 {
		cand, okC := a.Actor(req.TargetID)
		if !okC || !cand.Alive || cand.Camp == self.Camp || isCaoCaoNonTank(cand) || cand.IsUntargetable(a, nowMS) ||
			cand.HasBuff(366806, nowMS) ||
			(cand.CaoCaoHostageOwnerID != 0 && cand.CaoCaoHostageEnd.Active && cand.CaoCaoHostageEnd.AtMS > nowMS) ||
			geometry.Dist(start, cand.PositionAt(nowMS)) > 264 || !a.TeamVisible(self, cand, nowMS) {
			return false
		}
		enemy = cand
	} else if (slot == 0 || slot == 1) && (start == dest || !a.Map.Inside(dest)) {
		return false
	}
	if slot == 0 {
		self.SetCooldown(0, 366100, nowMS+self.FireIntervalMS(a, nowMS))
		self.Shoot(a, dest, arena.ShootOptions{
			SkillTemplate: 366100,
			School:        combatmath.SchoolPhysical,
			Basic:         true,
			Raw:           self.CombatStat(a, "iAttack", nowMS),
			Start:         &start,
		}, nowMS)
		if a.ActiveCaster != self {
			t.emitCD(a, self, 0)
		}
		return true
	}
	baseCD := map[int]int64{1: 6000, 2: 30000, 10: 10000}[slot]
	self.SetCooldown(slot, skillID, nowMS+self.SkillCooldown(a, baseCD, slot))
	if slot == 1 {
		self.Shoot(a, aimedPoint(start, dest, 480, false), arena.ShootOptions{
			SkillTemplate: 366201,
			School:        combatmath.SchoolPhysical,
			Raw:           decMulStr(a.DecCtx, self.CombatStat(a, "iAttack", nowMS), "1.83"),
			Start:         &start,
			ThroughWalls:  true,
			FixedDest:     true,
		}, nowMS)
		if a.ActiveCaster != self {
			t.emitCD(a, self, 1)
		}
		return true
	}
	if slot == 10 {
		t.startAura(a, self, nowMS)
		emitSkillScene(a, self, 366401, start, start, 0)
		if a.ActiveCaster != self {
			t.emitCD(a, self, 10)
		}
		return true
	}
	cast := &caoCast{
		slot:             2,
		targetID:         enemy.ID,
		targetGeneration: enemy.Generation,
		generation:       self.Generation,
		power:            self.CombatStat(a, "iAttack", nowMS),
		dest:             enemy.PositionAt(nowMS),
	}
	a.RegisterDeadline(&cast.end)
	t.ready = cast
	ownerID := self.ID
	a.Queue(nowMS+10, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(ownerID)
		if !ok || t.ready != cast || cast.generation != cur.Generation {
			return
		}
		t.ready = nil
		tgt, okT := ar.Actor(cast.targetID)
		if !cur.Alive || !okT || !tgt.Alive || tgt.IsUntargetable(ar, dueMS) || tgt.Generation != cast.targetGeneration {
			cur.SyncSpeed(ar, dueMS)
			return
		}
		cStart := cur.PositionAt(dueMS)
		cDest := tgt.PositionAt(dueMS)
		dur := cur.SetMotion(ar, cStart, cDest, 960, 8, 3, dueMS)
		cast.end.Set(dueMS + dur)
		t.dash = cast
		t.stepDash(ar, ownerID, cast, dueMS+min64(20, dur))
		t.startAura(ar, cur, dueMS)
		applyBuffIDs(ar, cur, cur, dueMS, 366302)
		if cur.Motion != nil {
			caoEmitMoveScene(ar, cur, intPoint(cur.Motion.Dest), 960, 3)
		}
		emitSkillScene(ar, cur, 366301, cStart, cDest, tgt.ID)
		cur.SyncSpeed(ar, dueMS)
	})
	applyBuffIDs(a, self, enemy, nowMS, 366301)
	emitSkillReadyScene(a, self, 366301, start, cast.dest, enemy.ID)
	if a.ActiveCaster != self {
		t.emitCD(a, self, 2)
	}
	self.SyncSpeed(a, nowMS)
	return true
}
