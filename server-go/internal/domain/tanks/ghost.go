package tanks

import (
	"math"
	"strings"

	"github.com/cockroachdb/apd/v3"

	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/combatmath"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/pycompat"
)

var ghostSlots = map[int]int{0: 312100, 1: 312201, 2: 312301, 10: 312401}
var ghostFormBuffs = []int{312111, 312114, 312115, 312116, 312117, 312118, 312121}

type ghostSoul struct {
	power      *apd.Decimal
	generation int
}

type ghostChannel struct {
	targetID         int
	targetGeneration int
	power            *apd.Decimal
	end              arena.Deadline
}

type ghostDeathFlame struct {
	pos   geometry.Point
	power *apd.Decimal
	gen   int
}

// GhostBehavior implements tank 10000038 (Ghost Rider).
type GhostBehavior struct {
	arena.BaseBehavior
	soul              *ghostSoul
	channel           *ghostChannel
	passiveReadyAt    arena.Deadline
	pendingDeathFlame *ghostDeathFlame
}

// ShiftDeadlines shifts active channel deadlines during Arena.ShiftAll (passiveReadyAt is registered in a.Deadlines).
func (t *GhostBehavior) ShiftDeadlines(deltaMS int64) {
	if t.channel != nil {
		t.channel.end.Shift(deltaMS)
	}
}

// NewGhostBehavior constructs a GhostRider tank behavior.
func NewGhostBehavior() arena.TankBehavior {
	return &GhostBehavior{}
}

// HandlesSlot0Cast prevents TankActor.executeCast from falling back to generic physical shots on rejected slot-0 casts.
func (t *GhostBehavior) HandlesSlot0Cast() bool { return true }

// IsReady reports whether Ghost Rider is channeling Judgment (312301).
func (t *GhostBehavior) IsReady() bool { return t.channel != nil }

func (t *GhostBehavior) syncCooldownSlots(self *arena.TankActor) {
	if self == nil || self.Cooldowns == nil {
		return
	}
	for _, slot := range []int{0, 1, 2, 10} {
		skillID := ghostSlots[slot]
		cs, ok := self.Cooldowns.Get(slot)
		if !ok {
			self.Cooldowns.Set(slot, &arena.CooldownSlot{Slot: slot, SkillID: skillID})
		} else if cs.SkillID == 0 {
			cs.SkillID = skillID
		}
	}
}

// CooldownPacket returns the MsgSBattleCooldown (1572) packet for slot.
func (t *GhostBehavior) CooldownPacket(_ *arena.Arena, self *arena.TankActor, slot int, _ int64) *arena.Packet {
	skillID, ok := ghostSlots[slot]
	if !ok {
		return nil
	}
	pkt := arena.EncodeCooldown(uint32(skillID), uint8(slot), -1, uint64(max64(0, self.CooldownEnd(slot))), 0, uint32(self.ID))
	return &pkt
}

func (t *GhostBehavior) emitCD(a *arena.Arena, self *arena.TankActor, slot int) {
	emitCooldownSlot(a, self, ghostSlots[slot], slot, -1, max64(0, self.CooldownEnd(slot)), 0, false)
}

func (t *GhostBehavior) OnSpawn(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	a.RegisterDeadline(&t.passiveReadyAt)
	t.syncCooldownSlots(self)
	applyBuffIDs(a, self, self, nowMS, 312101)
}

func (t *GhostBehavior) Blocked(a *arena.Arena, self *arena.TankActor, action string, nowMS int64) bool {
	return t.BaseBehavior.Blocked(a, self, action, nowMS) || (action == "attack" && t.soul != nil) || t.channel != nil
}

func (t *GhostBehavior) SpeedOverride(a *arena.Arena, self *arena.TankActor, nowMS int64) (float64, bool) {
	if t.channel != nil {
		return 0, true
	}
	return 0, false
}

func (t *GhostBehavior) CCImmune(a *arena.Arena, self *arena.TankActor, slow bool, nowMS int64) bool {
	return t.channel != nil || t.soul != nil
}

func (t *GhostBehavior) Interrupt(a *arena.Arena, self *arena.TankActor, _ string, nowMS int64) {
	cast := t.channel
	t.channel = nil
	if cast == nil {
		return
	}
	a.EmitPacket(arena.EncodeInterrupt(uint32(self.ID), 312301))
	for _, tmpl := range []int{312331, 312341} {
		if self.BuffSource(tmpl) == self.ID {
			self.RemoveBuffByTemplate(a, tmpl, nowMS)
		}
	}
	if tgt, ok := a.Actor(cast.targetID); ok {
		for _, tmpl := range []int{312311, 312321} {
			if tgt.BuffSource(tmpl) == self.ID {
				tgt.RemoveBuffByTemplate(a, tmpl, nowMS)
			}
		}
	}
	self.SyncSpeed(a, nowMS)
}

func (t *GhostBehavior) clearForm(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	t.soul = nil
	for _, tmpl := range ghostFormBuffs {
		if self.HasBuff(tmpl, nowMS) {
			self.RemoveBuffByTemplate(a, tmpl, nowMS)
		}
	}
	for tmpl := 312151; tmpl <= 312159; tmpl++ {
		if self.HasBuff(tmpl, nowMS) {
			self.RemoveBuffByTemplate(a, tmpl, nowMS)
		}
	}
	self.MaxHP = rowDec(self.Stats, "iHp", "1000")
	ceilHP, _ := a.DecCtx.CeilInt64(self.MaxHP)
	a.EmitPacket(arena.EncodeAttrSync(uint32(self.AcctID), 3, int32(ceilHP)))
}

func (t *GhostBehavior) OnBeforeCommitHP(a *arena.Arena, self *arena.TankActor, hp *apd.Decimal, nowMS int64) (*apd.Decimal, bool) {
	if self.HP.Sign() > 0 && hp.Sign() == 0 {
		if t.soul == nil && (!t.passiveReadyAt.Active || nowMS >= t.passiveReadyAt.AtMS) {
			self.PrepareDisplacement(a, nowMS, false, false)
			t.Interrupt(a, self, "lethal", nowMS)
			self.Position = intPoint(self.PositionAt(nowMS))
			self.Motion = nil
			self.ForcedUntil.Clear()
			t.passiveReadyAt.Set(nowMS + 10000)
			soul := &ghostSoul{
				generation: self.Generation,
				power:      self.CombatStat(a, "iEgAtk", nowMS),
			}
			t.soul = soul
			self.MaxHP = decMulStr(a.DecCtx, rowDec(self.Stats, "iHp", "1000"), "1.5")
			self.HP = new(apd.Decimal)
			self.HP.Set(self.MaxHP)
			for _, b := range self.Buffs.Values() {
				row := buffRow(a.Catalog, b.TemplateID)
				et := rowInt(row, "nEffectType", 0)
				cc := et == 30 || et == 35 || et == 36 || et == 66 || (et == 201 && strings.TrimSpace(row["nTypeParam"]) == "11" && rowDec(row, "fEffectValA", "0").Sign() < 0)
				if strings.TrimSpace(row["iAspect"]) == "-1" && cc {
					self.RemoveBuffByTemplate(a, b.TemplateID, nowMS)
				}
			}
			ceilHP, _ := a.DecCtx.CeilInt64(self.MaxHP)
			a.EmitPacket(arena.EncodeAttrSync(uint32(self.AcctID), 3, int32(ceilHP)))
			applyBuffIDs(a, self, self, nowMS, ghostFormBuffs...)
			t.stepHellfire(a, self.ID, soul, nowMS+300)
			ret := new(apd.Decimal)
			ret.Set(self.MaxHP)
			return ret, true
		}
		if t.soul != nil {
			pos := self.PositionAt(nowMS)
			power := self.CombatStat(a, "iEgAtk", nowMS)
			gen := self.Generation
			t.clearForm(a, self, nowMS)
			t.pendingDeathFlame = &ghostDeathFlame{pos: pos, power: power, gen: gen}
			return hp, false
		}
	}
	return hp, false
}

func (t *GhostBehavior) OnDeath(a *arena.Arena, self, _ *arena.TankActor, nowMS int64) {
	t.soul = nil
	df := t.pendingDeathFlame
	t.pendingDeathFlame = nil
	if df == nil {
		return
	}
	id := a.AddObject(312411, self.Camp, self.ID, intPoint(df.pos))
	ownerID := self.ID
	a.Queue(nowMS+410, func(ar *arena.Arena, dueMS int64) {
		ar.RemoveObject(id, true)
		cur, ok := ar.Actor(ownerID)
		if ok && cur.Generation == df.gen {
			t.flame(ar, cur, df.pos, df.power, true, dueMS)
		}
	})
}

func (t *GhostBehavior) stepHellfire(a *arena.Arena, ownerID int, soul *ghostSoul, atMS int64) {
	a.Queue(atMS, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(ownerID)
		if !ok || t.soul != soul || !cur.Alive || cur.Generation != soul.generation {
			return
		}
		for _, tgt := range ar.ActorsInOrder() {
			if !tgt.Alive || tgt.Camp == cur.Camp || geometry.Dist(cur.PositionAt(dueMS), tgt.PositionAt(dueMS)) > 168 {
				continue
			}
			out, _ := cur.Damage(ar, tgt, decMulStr(ar.DecCtx, soul.power, "0.75"), arena.DamageOptions{
				School:   combatmath.SchoolEnergy,
				SkillID:  312111,
				Periodic: true,
			}, dueMS)
			applyBuffIDs(ar, cur, tgt, dueMS, 312122)
			if out.Applied && out.Result.HPLoss != nil && out.Result.HPLoss.Sign() > 0 {
				applyBuffIDs(ar, cur, tgt, dueMS, 312124)
				t.ember(ar, cur, dueMS)
				if t.soul != soul {
					break
				}
			}
		}
		if t.soul == soul {
			t.stepHellfire(ar, ownerID, soul, dueMS+300)
		}
	})
}

func (t *GhostBehavior) ember(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	stage := 0
	for i := 0; i < 9; i++ {
		if self.HasBuff(312151+i, nowMS) {
			stage = i + 1
		}
	}
	for tmpl := 312151; tmpl <= 312159; tmpl++ {
		if self.HasBuff(tmpl, nowMS) {
			self.RemoveBuffByTemplate(a, tmpl, nowMS)
		}
	}
	if stage < 9 {
		applyBuffDur(a, self, self, 312151+stage, 4000, nowMS)
		return
	}
	hp := decAdd(a.DecCtx, self.HP, decMulStr(a.DecCtx, rowDec(self.Stats, "iHp", "1000"), "0.5"))
	t.clearForm(a, self, nowMS)
	if hp.Cmp(self.MaxHP) > 0 {
		hp = self.MaxHP
	}
	self.CommitHP(a, hp, self, false, nowMS)
	applyBuffIDs(a, self, self, nowMS, 312161)
}

func (t *GhostBehavior) flame(a *arena.Arena, self *arena.TankActor, pos geometry.Point, power *apd.Decimal, death bool, nowMS int64) {
	lostAny := false
	skillID := 312401
	if death {
		skillID = 312411
	}
	for _, tgt := range a.ActorsInOrder() {
		if !tgt.Alive || tgt.Camp == self.Camp || geometry.Dist(pos, tgt.PositionAt(nowMS)) > 192 {
			continue
		}
		missing := decSub(a.DecCtx, tgt.MaxHP, tgt.HP)
		factor := pycompat.DecimalFromInt(1)
		if death {
			if inst, ok := tgt.BuffByTemplate(312124, nowMS); ok {
				factor = decAdd(a.DecCtx, factor, decMulStr(a.DecCtx, pycompat.DecimalFromInt(int64(inst.Stacks)), "0.1"))
			}
		}
		raw1 := decMul(a.DecCtx, decMulStr(a.DecCtx, power, "2.21"), factor)
		out1 := dealSchoolDamage(a, self, tgt, raw1, combatmath.SchoolEnergy, skillID, nowMS)
		raw2 := decMul(a.DecCtx, decMulStr(a.DecCtx, missing, "0.15"), factor)
		out2 := dealSchoolDamage(a, self, tgt, raw2, combatmath.SchoolTrue, skillID, nowMS)
		if (out1.Applied && out1.Result.HPLoss != nil && out1.Result.HPLoss.Sign() > 0) || (out2.Applied && out2.Result.HPLoss != nil && out2.Result.HPLoss.Sign() > 0) {
			lostAny = true
		}
		applyBuffIDs(a, self, tgt, nowMS, 312403)
	}
	if lostAny && !death {
		self.SetCooldown(10, 312401, max64(nowMS, self.CooldownEnd(10)-2000))
		t.emitCD(a, self, 10)
	}
}

func (t *GhostBehavior) OnTargetDeath(a *arena.Arena, self, target *arena.TankActor, nowMS int64) {
	if t.channel != nil && t.channel.targetID == target.ID {
		t.Interrupt(a, self, "lethal", nowMS)
	}
}

func (t *GhostBehavior) HandleFlight(a *arena.Arena, self *arena.TankActor, proj *arena.FlightProjectile, nowMS int64) bool {
	if proj.SkillTemplate != 312201 {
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
	effNowMS := nowMS
	waterBlocked := false
	if water := a.WaterWallRects(nowMS); len(water) > 0 {
		if waterFrac, hasWater := geometry.RectContact(start, end, water, 0); hasWater {
			waterBlocked = true
			effNowMS = max64(proj.Previous.AtMS, min64(proj.Finish.AtMS-1, proj.Previous.AtMS+int64(math.Floor(float64(nowMS-proj.Previous.AtMS)*waterFrac))))
			end = geometry.PointAt(proj.Start, proj.End, math.Min(1.0, float64(effNowMS-proj.Begin.AtMS)/total))
		}
	}
	var best *arena.TankActor
	bestF := math.Inf(1)
	for _, tgt := range a.ActorsInOrder() {
		if !tgt.Alive || tgt.Camp == self.Camp || tgt.IsUntargetable(a, effNowMS) || tgt.InStasis(effNowMS) {
			continue
		}
		if f, ok := arena.ActorContact(start, end, tgt, proj.Previous.AtMS, effNowMS, 54.0); ok {
			if best == nil || f < bestF || (f == bestF && tgt.ID < best.ID) {
				bestF = f
				best = tgt
			}
		}
	}
	if best != nil {
		if self.ProjectileBlockedInArena(a, best, proj.Basic, effNowMS) {
			a.UnregisterProjectile(proj.ID)
			a.QueueSceneUpdate().ExpiredBullets = append(a.QueueSceneUpdate().ExpiredBullets, proj.ID)
			return true
		}
		center := self.PositionAt(effNowMS)
		origin := best.PositionAt(effNowMS)
		dist := geometry.Dist(center, origin)
		if self.Alive && self.Generation == proj.SourceGeneration && dist > 72 && !best.CCImmune(a, false, effNowMS) {
			body := ptFromInt(best.PrepareDisplacement(a, effNowMS, false, false))
			best.Position = best.MoveDestination(a, body, geometry.PointAt(center, origin, 72.0/dist), effNowMS)
			best.Motion = nil
			if best.Behavior != nil {
				best.Behavior.Interrupt(a, best, "pull", effNowMS)
			}
			a.QueueSceneUpdate().Moves = append(a.QueueSceneUpdate().Moves, arena.MoveEvent{
				Owner:     uint32(best.ID),
				X:         int16(best.Position.X),
				Y:         int16(best.Position.Y),
				Speed:     0,
				Direction: 8,
				Kind:      5,
			})
		}
		dealSchoolDamage(a, self, best, proj.Raw, combatmath.SchoolEnergy, 312201, effNowMS)
		applyBuffIDs(a, self, best, effNowMS, 312212)
		proj.Pos = geometry.PointAt(start, end, bestF)
		a.UnregisterProjectile(proj.ID)
		a.QueueSceneUpdate().BlownBullets = append(a.QueueSceneUpdate().BlownBullets, proj.ID)
		return true
	}
	if waterBlocked || nowMS >= proj.Finish.AtMS {
		a.UnregisterProjectile(proj.ID)
		a.QueueSceneUpdate().ExpiredBullets = append(a.QueueSceneUpdate().ExpiredBullets, proj.ID)
		return true
	}
	proj.Pos = end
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

func (t *GhostBehavior) Cast(a *arena.Arena, self *arena.TankActor, req arena.CastRequest, nowMS int64) bool {
	slot := req.Slot
	skillID, ok := ghostSlots[slot]
	if !ok || self.Blocked(a, "attack", nowMS) || self.SkillSealed(a, slot, nowMS) || nowMS < self.CooldownEnd(slot) {
		return false
	}
	start := ptFromInt(req.Start)
	dest := ptFromInt(req.Dest)
	if (slot == 0 || slot == 1) && (!a.Map.Inside(dest) || start == dest) {
		return false
	}
	var target *arena.TankActor
	if slot == 2 {
		tgt, okT := a.Actor(req.TargetID)
		if !okT || !tgt.Alive || tgt.Camp == self.Camp || tgt.IsUntargetable(a, nowMS) ||
			geometry.Dist(start, tgt.PositionAt(nowMS)) > 264 || !a.TeamVisible(self, tgt, nowMS) {
			return false
		}
		target = tgt
	}
	power := self.CombatStat(a, "iEgAtk", nowMS)
	baseCD := map[int]int64{0: self.FireIntervalMS(a, nowMS), 1: 8000, 2: 25000, 10: 6000}[slot]
	self.SetCooldown(slot, skillID, nowMS+self.SkillCooldown(a, baseCD, slot))
	switch slot {
	case 0, 1:
		raw := power
		if slot == 1 {
			raw = decMulStr(a.DecCtx, power, "2.35")
		}
		self.Shoot(a, dest, arena.ShootOptions{
			SkillTemplate: skillID,
			School:        combatmath.SchoolEnergy,
			Basic:         slot == 0,
			Raw:           raw,
			Start:         &start,
		}, nowMS)
	case 10:
		emitSkillScene(a, self, 312401, start, start, self.ID)
		t.flame(a, self, start, power, false, nowMS)
	case 2:
		ch := &ghostChannel{
			targetID:         target.ID,
			targetGeneration: target.Generation,
			power:            power,
		}
		ch.end.Set(nowMS + 2500)
		t.channel = ch
		self.Position = req.Start
		self.Motion = nil
		emitSkillScene(a, self, 312301, start, target.PositionAt(nowMS), target.ID)
		a.QueueSceneUpdate().Moves = append(a.QueueSceneUpdate().Moves, arena.MoveEvent{
			Owner:     uint32(self.ID),
			X:         int16(req.Start.X),
			Y:         int16(req.Start.Y),
			Speed:     0,
			Direction: 8,
			Kind:      5,
		})
		applyBuffDur(a, self, target, 312311, 2500, nowMS)
		applyBuffDur(a, self, target, 312321, 2500, nowMS)
		applyBuffDur(a, self, self, 312331, 2500, nowMS)
		applyBuffDur(a, self, self, 312341, 2500, nowMS)
		t.stepJudgment(a, self.ID, ch, nowMS+500)
		self.SyncSpeed(a, nowMS)
	}
	if a.ActiveCaster != self {
		t.emitCD(a, self, slot)
	}
	return true
}

func (t *GhostBehavior) stepJudgment(a *arena.Arena, ownerID int, ch *ghostChannel, atMS int64) {
	a.Queue(atMS, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(ownerID)
		if !ok || t.channel != ch || !cur.Alive {
			return
		}
		tgt, okT := ar.Actor(ch.targetID)
		if !okT || !tgt.Alive || tgt.Generation != ch.targetGeneration || geometry.Dist(cur.PositionAt(dueMS), tgt.PositionAt(dueMS)) > 264 {
			t.Interrupt(ar, cur, "range", dueMS)
			return
		}
		_, _ = cur.Damage(ar, tgt, decMulStr(ar.DecCtx, ch.power, "1.5"), arena.DamageOptions{
			School:   combatmath.SchoolEnergy,
			SkillID:  312301,
			Periodic: true,
		}, dueMS)
		if dueMS >= ch.end.AtMS || !tgt.Alive {
			t.Interrupt(ar, cur, "end", dueMS)
			return
		}
		t.stepJudgment(ar, ownerID, ch, dueMS+500)
	})
}
