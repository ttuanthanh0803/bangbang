package tanks

import (
	"math"
	"strconv"
	"strings"

	"github.com/cockroachdb/apd/v3"

	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/combatmath"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/gamedata"
	"github.com/bangbang/server-go/internal/pycompat"
)

var jokerSlots = map[int]int{0: 451100, 1: 451201, 2: 451301, 10: 451401}

type jokerMark struct {
	targetID   int
	targetGen  int
	generation int
	power      *apd.Decimal
	version    int
	distance   float64
	pos        geometry.Point
	end        arena.Deadline
}

// JokerBehavior ports server/domain/actions/joker_actions.py (10000071).
type JokerBehavior struct {
	arena.BaseBehavior
	eCount         int
	eNextCharge    arena.Deadline
	passiveReadyAt arena.Deadline
	untargetable   bool
	borrowed       bool
	marks          map[int]*jokerMark
}

func newJokerBehavior(_ *gamedata.Catalog) *JokerBehavior {
	return &JokerBehavior{
		eCount: 3,
		marks:  make(map[int]*jokerMark),
	}
}

func (j *JokerBehavior) HandlesSlot0Cast() bool {
	return true
}

// SetBorrowedMode suppresses Joker's passive _proc and host slot overwrites when piloted by Kakashi's borrowed E.
func (j *JokerBehavior) SetBorrowedMode(borrowed bool) {
	j.borrowed = borrowed
}

// ReduceENextCharge implements arena.ENextChargeReducer for Guild skill 3300.
func (j *JokerBehavior) ReduceENextCharge(_ *arena.Arena, self *arena.TankActor, deltaMS, nowMS int64) bool {
	if j.eNextCharge.Active {
		j.eNextCharge.Set(max64(nowMS, j.eNextCharge.AtMS-deltaMS))
	}
	j.syncECharge(self)
	return true
}

func (j *JokerBehavior) syncECharge(self *arena.TankActor) {
	if j.borrowed || self == nil || self.Cooldowns == nil {
		return
	}
	cs, ok := self.Cooldowns.Get(1)
	if !ok {
		cs = &arena.CooldownSlot{Slot: 1, SkillID: jokerSlots[1]}
		self.Cooldowns.Set(1, cs)
	}
	if cs.Charges == nil {
		cs.Charges = &combatmath.Charges{Maximum: 3}
	}
	cs.Charges.Maximum = 3
	cs.Charges.Available = j.eCount
	if j.eNextCharge.Active {
		cs.NextCharge.Set(j.eNextCharge.AtMS)
	} else {
		cs.NextCharge.Clear()
	}
}

func (j *JokerBehavior) syncCooldownSlots(self *arena.TankActor) {
	if j.borrowed || self == nil || self.Cooldowns == nil {
		return
	}
	for _, slot := range []int{0, 1, 2, 10} {
		skillID := jokerSlots[slot]
		cs, ok := self.Cooldowns.Get(slot)
		if !ok {
			self.Cooldowns.Set(slot, &arena.CooldownSlot{Slot: slot, SkillID: skillID})
		} else if cs.SkillID == 0 {
			cs.SkillID = skillID
		}
	}
	j.syncECharge(self)
}

func (j *JokerBehavior) emitCD(a *arena.Arena, self *arena.TankActor, slot int) {
	if j.borrowed {
		return
	}
	cnt := int8(-1)
	var nextCharge int64
	if slot == 1 {
		cnt = int8(j.eCount)
		if j.eNextCharge.Active {
			nextCharge = j.eNextCharge.AtMS
		}
	}
	emitCooldownSlot(a, self, jokerSlots[slot], slot, cnt, self.CooldownEnd(slot), nextCharge, false)
}

func (j *JokerBehavior) CooldownPacket(_ *arena.Arena, self *arena.TankActor, slot int, _ int64) *arena.Packet {
	sid, ok := jokerSlots[slot]
	if !ok {
		return nil
	}
	cnt := int8(-1)
	var nextCharge int64
	if slot == 1 {
		cnt = int8(j.eCount)
		if j.eNextCharge.Active {
			nextCharge = j.eNextCharge.AtMS
		}
	}
	pkt := arena.EncodeCooldown(uint32(sid), uint8(slot), cnt, uint64(self.CooldownEnd(slot)), uint64(nextCharge), uint32(self.ID))
	return &pkt
}

func (j *JokerBehavior) OnSpawn(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	a.RegisterDeadline(&j.eNextCharge, &j.passiveReadyAt)
	j.untargetable = false
	j.syncCooldownSlots(self)
	applyBuffIDs(a, self, self, nowMS, 451101, 451102)
}

func (j *JokerBehavior) updateVis(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	_, revealed := self.BuffTypes(a, nowMS)[32]
	j.untargetable = self.HasBuff(451403, nowMS) && !revealed
}

func (j *JokerBehavior) IsUntargetable(a *arena.Arena, self *arena.TankActor, nowMS int64) bool {
	j.updateVis(a, self, nowMS)
	return j.untargetable
}

func (j *JokerBehavior) RemoveBuff(a *arena.Arena, self *arena.TankActor, buff *arena.BuffInstance, nowMS int64) {
	if buff != nil && buff.TemplateID == 451403 {
		j.updateVis(a, self, nowMS)
	}
}

func (j *JokerBehavior) Update(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	j.updateVis(a, self, nowMS)
	for j.eNextCharge.Active && j.eNextCharge.AtMS <= nowMS {
		j.eCount = min(3, j.eCount+1)
		if j.eCount < 3 {
			j.eNextCharge.Set(j.eNextCharge.AtMS + self.SkillCooldown(a, 8000, -1))
		} else {
			j.eNextCharge.Clear()
		}
		j.syncECharge(self)
		j.emitCD(a, self, 1)
	}
}

func (j *JokerBehavior) proc(a *arena.Arena, self *arena.TankActor, gen int, nowMS int64) {
	if j.borrowed || !self.Alive || gen != self.Generation || (j.passiveReadyAt.Active && nowMS < j.passiveReadyAt.AtMS) {
		return
	}
	j.passiveReadyAt.Set(nowMS + 250)
	_, _ = self.RestoreHP(a, decMulStr(a.DecCtx, self.MaxHP, "0.08"), self, nowMS)
	if j.eNextCharge.Active {
		rem := max64(0, j.eNextCharge.AtMS-nowMS)
		j.eNextCharge.Set(nowMS + pycompat.Round(float64(rem)*0.92))
		j.syncECharge(self)
	}
	for _, slot := range []int{2, 10} {
		rem := max64(0, self.CooldownEnd(slot)-nowMS)
		self.SetCooldown(slot, jokerSlots[slot], nowMS+pycompat.Round(float64(rem)*0.92))
	}
	for _, slot := range []int{1, 2, 10} {
		j.emitCD(a, self, slot)
	}
}

func (j *JokerBehavior) area(a *arena.Arena, self *arena.TankActor, pos geometry.Point, power *apd.Decimal, ratio string, gen int, slow bool, nowMS int64) {
	raw := decMulStr(a.DecCtx, power, ratio)
	for _, tgt := range a.ActorsInOrder() {
		if tgt.Alive && tgt.Camp != self.Camp && geometry.Dist(pos, tgt.PositionAt(nowMS)) <= 144 {
			dealSchoolDamage(a, self, tgt, raw, combatmath.SchoolPhysical, 0, nowMS)
			if slow {
				applyBuffIDs(a, self, tgt, nowMS, 451204)
			}
			j.proc(a, self, gen, nowMS)
		}
	}
}

func (j *JokerBehavior) OnBulletHit(a *arena.Arena, self, target *arena.TankActor, proj *arena.FlightProjectile, _ arena.HitOutcome, nowMS int64) {
	if proj.SkillTemplate != 451301 {
		return
	}
	j.proc(a, self, proj.SourceGeneration, nowMS)
	applyBuffIDs(a, self, target, nowMS, 451302)
	if !target.HasBuff(451302, nowMS) || target.BuffSource(451302) != self.ID {
		return
	}
	mark := &jokerMark{
		targetID:   target.ID,
		targetGen:  target.Generation,
		generation: proj.SourceGeneration,
		power:      proj.Power,
		version:    target.BuffVersion(451302),
		pos:        target.PositionAt(nowMS),
	}
	a.RegisterDeadline(&mark.end)
	j.marks[target.ID] = mark
	ownerID := self.ID
	a.Queue(nowMS+500, func(ar *arena.Arena, dueMS int64) {
		j.tearStart(ar, ownerID, mark, dueMS)
	})
}

func (j *JokerBehavior) tearStart(a *arena.Arena, ownerID int, mark *jokerMark, nowMS int64) {
	target, ok := a.Actor(mark.targetID)
	if !ok || !target.Alive || target.Generation != mark.targetGen || j.marks[target.ID] != mark {
		return
	}
	if target.BuffVersion(451302) != mark.version {
		return
	}
	owner, ok := a.Actor(ownerID)
	if !ok {
		return
	}
	applyBuffIDs(a, owner, target, nowMS, 345303)
	if !target.HasBuff(345303, nowMS) {
		return
	}
	mark.version = target.BuffVersion(345303)
	mark.pos = target.PositionAt(nowMS)
	mark.end.Set(nowMS + 3000)
	a.Queue(min64(nowMS+20, mark.end.AtMS), func(ar *arena.Arena, dueMS int64) {
		j.tearTick(ar, ownerID, mark, dueMS)
	})
}

func (j *JokerBehavior) tearTick(a *arena.Arena, ownerID int, mark *jokerMark, nowMS int64) {
	target, ok := a.Actor(mark.targetID)
	if !ok || !target.Alive || target.Generation != mark.targetGen || j.marks[target.ID] != mark {
		return
	}
	if target.BuffVersion(345303) != mark.version || nowMS > mark.end.AtMS {
		return
	}
	owner, ok := a.Actor(ownerID)
	if !ok {
		return
	}
	pos := target.PositionAt(nowMS)
	mark.distance += geometry.Dist(mark.pos, pos)
	mark.pos = pos
	count := int(math.Floor(mark.distance / 24.0))
	mark.distance -= float64(count) * 24.0
	for i := 0; i < count && target.Alive; i++ {
		_, _ = owner.Damage(a, target, decMulStr(a.DecCtx, mark.power, "0.36"), arena.DamageOptions{
			School:   combatmath.SchoolTrue,
			Periodic: true,
		}, nowMS)
		j.proc(a, owner, mark.generation, nowMS)
	}
	if nowMS < mark.end.AtMS {
		a.Queue(min64(nowMS+20, mark.end.AtMS), func(ar *arena.Arena, dueMS int64) {
			j.tearTick(ar, ownerID, mark, dueMS)
		})
	} else {
		delete(j.marks, target.ID)
	}
}

func (j *JokerBehavior) OnTargetDeath(_ *arena.Arena, _ *arena.TankActor, victim *arena.TankActor, _ int64) {
	delete(j.marks, victim.ID)
}

func (j *JokerBehavior) Cast(a *arena.Arena, self *arena.TankActor, req arena.CastRequest, nowMS int64) bool {
	slot := req.Slot
	skillID, ok := jokerSlots[slot]
	if !ok || self.Blocked(a, "attack", nowMS) || self.SkillSealed(a, slot, nowMS) || self.CooldownEnd(slot) > nowMS {
		return false
	}
	start := ptFromInt(req.Start)
	dest := ptFromInt(req.Dest)
	if !a.Map.Inside(dest) || ((slot == 0 || slot == 2 || slot == 10) && start == dest) || (slot == 1 && (j.eCount == 0 || geometry.Dist(start, dest) > 600)) {
		return false
	}
	power := self.CombatStat(a, "iAttack", nowMS)
	baseCD := map[int]int64{0: self.FireIntervalMS(a, nowMS), 1: 1000, 2: 25000, 10: 8000}[slot]
	self.SetCooldown(slot, skillID, nowMS+self.SkillCooldown(a, baseCD, slot))
	self.RemoveBuffByTemplate(a, 451403, nowMS)
	if slot == 0 || slot == 2 {
		raw := power
		if slot == 2 {
			raw = decMulStr(a.DecCtx, power, "4.12")
		}
		self.Shoot(a, dest, arena.ShootOptions{
			SkillTemplate: skillID,
			School:        combatmath.SchoolPhysical,
			Basic:         slot == 0,
			Raw:           raw,
			Start:         &start,
			ThroughWalls:  slot == 2,
			Power:         power,
		}, nowMS)
		if a.ActiveCaster != self {
			j.emitCD(a, self, slot)
		}
		return true
	}
	emitSkillScene(a, self, skillID, start, dest, 0)
	if slot == 1 {
		j.eCount--
		if !j.eNextCharge.Active {
			j.eNextCharge.Set(nowMS + self.SkillCooldown(a, 8000, -1))
		}
		j.syncECharge(self)
		ident := a.AddObject(451201, self.Camp, self.ID, intPoint(dest))
		ownerID, gen := self.ID, self.Generation
		a.Queue(nowMS+1000, func(ar *arena.Arena, dueMS int64) {
			ar.RemoveObject(ident, true)
			if cur, ok := ar.Actor(ownerID); ok {
				j.area(ar, cur, dest, power, "3.54", gen, true, dueMS)
			}
		})
	} else {
		cloneBeh := &jokerCloneBehavior{
			owner:   j,
			ownerID: self.ID,
			srcGen:  self.Generation,
			power:   power,
		}
		clone, err := a.SpawnSummon(self, arena.SummonConfig{
			TankID:   self.TankID,
			Level:    self.TankLevel,
			Camp:     self.Camp,
			Name:     self.Name,
			Position: intPoint(start),
			IsNPC:    true,
			Behavior: cloneBeh,
		}, nowMS)
		if err == nil && clone != nil {
			clone.NPCTemplateID = 451401
			clone.MaxHP = cloneDec(self.MaxHP)
			clone.HP = cloneDec(self.MaxHP)
			if clone.Stats == nil {
				clone.Stats = make(gamedata.Row, len(self.Stats)+7)
			}
			for k, v := range self.Stats {
				clone.Stats[k] = v
			}
			clone.Stats["iHp"] = self.MaxHP.String()
			for _, k := range []string{"iAttack", "iEgAtk", "iArmor", "iEgArmor", "iCentesis", "iEgCtsis"} {
				clone.Stats[k] = self.CombatStat(a, k, nowMS).String()
			}
			if sp, convErr := strconv.ParseInt(strings.TrimSpace(clone.Stats["iSpeed"]), 10, 64); convErr == nil {
				clone.LastSpeed = sp
			}
			if iv, convErr := strconv.ParseInt(strings.TrimSpace(clone.Stats["iFireInterv"]), 10, 64); convErr == nil {
				clone.LastInterval = iv
			}
			hpCeil, _ := a.DecCtx.CeilInt64(clone.HP)
			maxHPCeil, _ := a.DecCtx.CeilInt64(clone.MaxHP)
			a.EmitPacket(arena.EncodeSpawnObject(
				a.SceneID,
				uint32(clone.ID),
				451401,
				int16(clone.Position.X),
				int16(clone.Position.Y),
				int32(hpCeil),
				uint8(clone.Camp),
				int32(maxHPCeil),
				uint32(self.ID),
			))
		}
		dist := geometry.Dist(start, dest)
		frac := math.Min(1.0, 336.0/math.Max(1.0, dist))
		blinkDest := self.BlinkDestination(a, start, geometry.PointAt(start, dest, frac), nowMS)
		self.Position = blinkDest
		self.Motion = nil
		a.QueueSceneUpdate().Moves = append(a.QueueSceneUpdate().Moves, arena.MoveEvent{
			Owner:     uint32(self.ID),
			X:         int16(blinkDest.X),
			Y:         int16(blinkDest.Y),
			Speed:     0,
			Direction: 8,
			Kind:      5,
		})
		applyBuffIDs(a, self, self, nowMS, 451403)
		j.updateVis(a, self, nowMS)
	}
	if a.ActiveCaster != self {
		j.emitCD(a, self, slot)
	}
	return true
}

type jokerCloneBehavior struct {
	arena.BaseBehavior
	owner    *JokerBehavior
	ownerID  int
	srcGen   int
	power    *apd.Decimal
	received *apd.Decimal
	exploded bool
}

func (c *jokerCloneBehavior) OnSpawn(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	for _, k := range self.Cooldowns.Keys() {
		self.Cooldowns.Delete(k)
	}
	id := self.ID
	a.Queue(nowMS+2000, func(ar *arena.Arena, dueMS int64) {
		if cur, ok := ar.Actor(id); ok && cur.Alive {
			cur.CommitHP(ar, pycompat.MustDecimal("0"), cur, false, dueMS)
		}
	})
}

func (c *jokerCloneBehavior) OnDamage(a *arena.Arena, self *arena.TankActor, _ *arena.TankActor, out arena.HitOutcome, _ arena.DamageOptions, nowMS int64) {
	if out.Result.HPLoss == nil {
		return
	}
	if c.received == nil {
		c.received = pycompat.MustDecimal("0")
	}
	c.received = decAdd(a.DecCtx, c.received, out.Result.HPLoss)
	owner, ok := a.Actor(c.ownerID)
	step := decMulStr(a.DecCtx, self.MaxHP, "0.08")
	if ok && owner.Alive && owner.Generation == c.srcGen && (!c.owner.passiveReadyAt.Active || nowMS >= c.owner.passiveReadyAt.AtMS) && c.received.Cmp(step) >= 0 {
		c.received = decSub(a.DecCtx, c.received, step)
		c.owner.proc(a, owner, c.srcGen, nowMS)
	}
}

func (c *jokerCloneBehavior) OnDeath(a *arena.Arena, self *arena.TankActor, _ *arena.TankActor, nowMS int64) {
	if !c.exploded {
		c.exploded = true
		if owner, ok := a.Actor(c.ownerID); ok {
			pos := self.PositionAt(nowMS)
			emitSkillScene(a, self, 451411, pos, pos, 0)
			c.owner.area(a, owner, pos, c.power, "2.7", c.srcGen, false, nowMS)
		}
		a.QueueSceneUpdate().Removed = append(a.QueueSceneUpdate().Removed, uint32(self.ID))
	}
}
