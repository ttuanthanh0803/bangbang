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

var thachSanhSlots = map[int]int{0: 338100, 1: 338201, 2: 338301, 10: 338101}
var thachSanhSpace = []int{338302, 338303, 338304, 338305, 338306}

type thachRoll struct {
	generation int
}

// ThachSanhBehavior implements tank 10000063 (Thach Sanh).
type ThachSanhBehavior struct {
	arena.BaseBehavior
	roll     *thachRoll
	borrowed bool
}

// NewThachSanhBehavior constructs a ThachSanh tank behavior.
func NewThachSanhBehavior() arena.TankBehavior {
	return &ThachSanhBehavior{}
}

// SetBorrowedMode suppresses ThachSanh's passive kill reward when piloted by Kakashi's borrowed E.
func (t *ThachSanhBehavior) SetBorrowedMode(borrowed bool) {
	t.borrowed = borrowed
}

func (t *ThachSanhBehavior) HandlesSlot0Cast() bool { return true }

func (t *ThachSanhBehavior) CooldownPacket(_ *arena.Arena, self *arena.TankActor, slot int, nowMS int64) *arena.Packet {
	skill, ok := thachSanhSlots[slot]
	if !ok {
		return nil
	}
	if slot == 0 && self.HasBuff(338302, nowMS) {
		skill = 338311
	}
	pkt := arena.EncodeCooldown(uint32(skill), uint8(slot), -1, uint64(self.CooldownEnd(slot)), 0, uint32(self.ID))
	return &pkt
}

func (t *ThachSanhBehavior) emitCD(a *arena.Arena, self *arena.TankActor, slot int, changed bool, nowMS int64) {
	skill := thachSanhSlots[slot]
	if slot == 0 && self.HasBuff(338302, nowMS) {
		skill = 338311
	}
	emitCooldownSlot(a, self, skill, slot, -1, self.CooldownEnd(slot), 0, changed)
}

func (t *ThachSanhBehavior) emitBasicSlot(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	if self.ID == 1 {
		t.emitCD(a, self, 0, true, nowMS)
	}
	t.emitCD(a, self, 0, false, nowMS)
}

func (t *ThachSanhBehavior) OnSpawn(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	t.roll = nil
	applyBuffIDs(a, self, self, nowMS, 338411, 338412, 338413)
	t.emitBasicSlot(a, self, nowMS)
}

func (t *ThachSanhBehavior) RemoveBuff(a *arena.Arena, self *arena.TankActor, buff *arena.BuffInstance, nowMS int64) {
	if buff != nil && buff.TemplateID == 338302 {
		t.emitBasicSlot(a, self, nowMS)
	}
}

func (t *ThachSanhBehavior) Blocked(a *arena.Arena, self *arena.TankActor, action string, nowMS int64) bool {
	return t.BaseBehavior.Blocked(a, self, action, nowMS) || t.roll != nil
}

func (t *ThachSanhBehavior) Interrupt(a *arena.Arena, self *arena.TankActor, _ string, nowMS int64) {
	if t.roll == nil {
		return
	}
	t.roll = nil
	self.Position = intPoint(self.PositionAt(nowMS))
	self.Motion = nil
	self.ForcedUntil.Set(nowMS)
	a.QueueSceneUpdate().Moves = append(a.QueueSceneUpdate().Moves, arena.MoveEvent{
		Owner:     uint32(self.ID),
		X:         int16(self.Position.X),
		Y:         int16(self.Position.Y),
		Speed:     0,
		Direction: 8,
		Kind:      5,
	})
	removeBuffIDs(a, self, nowMS, 338106)
}

func (t *ThachSanhBehavior) reward(a *arena.Arena, self *arena.TankActor, gen int, nowMS int64) {
	if t.borrowed || !self.Alive || self.Generation != gen {
		return
	}
	applyBuffIDs(a, self, self, nowMS, 338421)
	if self.HasBuff(338305, nowMS) {
		for _, tmpl := range thachSanhSpace {
			if b, ok := self.BuffByTemplate(tmpl, nowMS); ok && b.End.Active && b.End.AtMS > nowMS {
				applyBuffDur(a, self, self, tmpl, b.End.AtMS-nowMS+5000, nowMS)
			}
		}
		applyBuffIDs(a, self, self, nowMS, 338405, 338406)
		self.SetCooldown(10, 338101, 0)
		t.emitCD(a, self, 10, false, nowMS)
	}
}

func (t *ThachSanhBehavior) hitTarget(a *arena.Arena, self, target *arena.TankActor, proj *arena.FlightProjectile, nowMS int64) {
	raw := proj.Raw
	if proj.SkillTemplate == 338201 {
		if budget, ok := proj.Context.(map[arena.ActorGenKey]*apd.Decimal); ok && budget != nil {
			key := arena.ActorGenKey{ID: target.ID, Generation: target.Generation}
			used := budget[key]
			if used == nil {
				used = pycompat.DecimalFromInt(0)
			}
			capAmt := decSub(a.DecCtx, decMulStr(a.DecCtx, proj.Power, "2.25"), used)
			if capAmt.Sign() < 0 {
				capAmt = pycompat.DecimalFromInt(0)
			}
			if raw.Cmp(capAmt) > 0 {
				raw = capAmt
			}
			budget[key] = decAdd(a.DecCtx, used, raw)
		}
	}
	if raw.Sign() > 0 {
		wasAlive := target.Alive
		var ls *apd.Decimal
		if proj.SourceGeneration == self.Generation {
			ls = proj.Lifesteal
		}
		_, _ = self.Damage(a, target, raw, arena.DamageOptions{
			School:             combatmath.SchoolPhysical,
			SkillID:            proj.SkillTemplate,
			Basic:              proj.Basic,
			BulletID:           proj.ID,
			Lifesteal:          ls,
			CriticalHandled:    proj.Basic,
			DisableCrystalVamp: proj.Basic,
			CriticalDisplay:    proj.CriticalDisplay,
		}, nowMS)
		if wasAlive && !target.Alive && !t.borrowed &&
			target.NPCTemplateID == 0 && !target.IsNPC && !target.IsSummon && !target.IsMapObject {
			t.reward(a, self, proj.SourceGeneration, nowMS)
		}
	}
	if proj.SkillTemplate == 338201 {
		applyBuffIDs(a, self, target, nowMS, 338202)
	}
}

func (t *ThachSanhBehavior) HandleFlight(a *arena.Arena, self *arena.TankActor, proj *arena.FlightProjectile, nowMS int64) bool {
	switch proj.SkillTemplate {
	case 338100, 338311, 338201:
	default:
		return false
	}
	prevMS := proj.Previous.AtMS
	beginMS := proj.Begin.AtMS
	finishMS := proj.Finish.AtMS
	total := float64(max64(1, finishMS-beginMS))
	start := geometry.PointAt(proj.Start, proj.End, float64(prevMS-beginMS)/total)
	end := geometry.PointAt(proj.Start, proj.End, math.Min(1.0, float64(nowMS-beginMS)/total))
	if a.CheckAbsorbed(self, proj, start, end, prevMS, nowMS) {
		a.UnregisterProjectile(proj.ID)
		a.QueueSceneUpdate().ExpiredBullets = append(a.QueueSceneUpdate().ExpiredBullets, proj.ID)
		return true
	}
	stepMS := nowMS
	waterBlocked := false
	if water := a.WaterWallRects(nowMS); len(water) > 0 {
		if wh, okW := geometry.RectContact(start, end, water, 0); okW {
			waterBlocked = true
			stepMS = max64(prevMS, min64(finishMS-1, prevMS+int64(math.Floor(float64(nowMS-prevMS)*wh))))
			end = geometry.PointAt(proj.Start, proj.End, math.Min(1.0, float64(stepMS-beginMS)/total))
		}
	}
	type contact struct {
		f float64
		a *arena.TankActor
	}
	var contacts []contact
	for _, tgt := range a.ActorsInOrder() {
		if tgt.Alive && tgt.Camp != self.Camp && !hasGenKey(proj.HitsGen, tgt.ID, tgt.Generation) {
			if f, ok := arena.ActorContact(start, end, tgt, prevMS, stepMS, geometry.TankContactRadius); ok {
				contacts = append(contacts, contact{f: f, a: tgt})
			}
		}
	}
	for i := 0; i < len(contacts); i++ {
		for j := i + 1; j < len(contacts); j++ {
			if contacts[j].f < contacts[i].f || (contacts[j].f == contacts[i].f && contacts[j].a.ID < contacts[i].a.ID) {
				contacts[i], contacts[j] = contacts[j], contacts[i]
			}
		}
	}
	var wallFrac float64
	var hasWall bool
	if !proj.ThroughWalls && proj.SkillTemplate != 338311 {
		wallFrac, hasWall = a.Map.WallContact(start, end, 0, nil, true)
	}
	for _, c := range contacts {
		if hasWall && c.f >= wallFrac {
			break
		}
		proj.HitsGen = append(proj.HitsGen, arena.ActorGenKey{ID: c.a.ID, Generation: c.a.Generation})
		if self.ProjectileBlockedInArena(a, c.a, proj.Basic, stepMS) {
			a.UnregisterProjectile(proj.ID)
			a.QueueSceneUpdate().ExpiredBullets = append(a.QueueSceneUpdate().ExpiredBullets, proj.ID)
			return true
		}
		t.hitTarget(a, self, c.a, proj, stepMS)
		if proj.SkillTemplate != 338311 {
			a.UnregisterProjectile(proj.ID)
			a.QueueSceneUpdate().BlownBullets = append(a.QueueSceneUpdate().BlownBullets, proj.ID)
			return true
		}
	}
	if waterBlocked || stepMS >= finishMS || hasWall {
		a.UnregisterProjectile(proj.ID)
		if hasWall {
			a.QueueSceneUpdate().BlownBullets = append(a.QueueSceneUpdate().BlownBullets, proj.ID)
		} else {
			a.QueueSceneUpdate().ExpiredBullets = append(a.QueueSceneUpdate().ExpiredBullets, proj.ID)
		}
		return true
	}
	proj.Previous.Set(stepMS)
	ownerID := self.ID
	a.Queue(min64(stepMS+20, finishMS), func(ar *arena.Arena, dueMS int64) {
		if owner, ok := ar.Actor(ownerID); ok {
			owner.FlightStep(ar, proj, dueMS)
		} else {
			ar.UnregisterProjectile(proj.ID)
		}
	})
	return true
}

func (t *ThachSanhBehavior) Cast(a *arena.Arena, self *arena.TankActor, req arena.CastRequest, nowMS int64) bool {
	slot := req.Slot
	skillID, ok := thachSanhSlots[slot]
	if !ok || !self.Alive || t.roll != nil || self.SkillSealed(a, slot, nowMS) || nowMS < self.CooldownEnd(slot) {
		return false
	}
	if slot != 10 && self.Blocked(a, "attack", nowMS) {
		return false
	}
	start := ptFromInt(req.Start)
	dest := ptFromInt(req.Dest)
	if slot != 2 && (!a.Map.Inside(dest) || start == dest) {
		return false
	}
	baseCD := int64(8000)
	switch slot {
	case 0:
		baseCD = self.FireIntervalMS(a, nowMS)
	case 2:
		baseCD = 30000
	}
	self.SetCooldown(slot, skillID, nowMS+self.SkillCooldown(a, baseCD, slot))
	if !t.borrowed && !(a != nil && a.ActiveCaster == self && a.CurrentSlot == slot && a.DamageContextID != 0) {
		t.emitCD(a, self, slot, false, nowMS)
	}
	power := self.CombatStat(a, "iAttack", nowMS)
	switch slot {
	case 0:
		critChance, _ := self.AttrBonus(a, []int{27}, nowMS).Float64()
		if critChance > 1 {
			critChance = 1
		}
		critical := a.RNG.Float64() < critChance
		ratio := pycompat.DecimalFromInt(1)
		if critical {
			ratio = decAdd(a.DecCtx, pycompat.DecimalFromInt(2), self.AttrBonus(a, []int{31}, nowMS))
			if ratio.Cmp(pycompat.DecimalFromInt(1)) < 0 {
				ratio = pycompat.DecimalFromInt(1)
			}
		}
		tmpl := 338100
		if self.HasBuff(338302, nowMS) {
			tmpl = 338311
		}
		self.Shoot(a, dest, arena.ShootOptions{
			SkillTemplate:   tmpl,
			School:          combatmath.SchoolPhysical,
			Basic:           true,
			ThroughWalls:    tmpl == 338311,
			Raw:             decMul(a.DecCtx, decMulStr(a.DecCtx, power, "1.5"), ratio),
			Start:           &start,
			Power:           power,
			SpeedMultiplier: 1.5,
			Lifesteal:       self.AttrBonus(a, []int{28}, nowMS),
			CriticalDisplay: critical,
		}, nowMS)
	case 1:
		budget := make(map[arena.ActorGenKey]*apd.Decimal)
		for _, off := range []float64{-15, -7.5, 0, 7.5, 15} {
			aim := angleStepDest(start, dest, off, 600)
			self.Shoot(a, aim, arena.ShootOptions{
				SkillTemplate: 338201,
				School:        combatmath.SchoolPhysical,
				Raw:           decMulStr(a.DecCtx, power, "1.5"),
				Start:         &start,
				Power:         power,
				Context:       budget,
			}, nowMS)
		}
	case 2:
		_, _ = self.RestoreHP(a, decMulStr(a.DecCtx, self.MaxHP, "0.25"), self, nowMS)
		applyBuffIDs(a, self, self, nowMS, thachSanhSpace...)
		t.emitBasicSlot(a, self, nowMS)
	case 10:
		body := ptFromInt(self.PrepareDisplacement(a, nowMS, false, false))
		for _, b := range self.Buffs.Values() {
			row := buffRow(a.Catalog, b.TemplateID)
			et := rowInt(row, "nEffectType", 0)
			if strings.TrimSpace(row["iAspect"]) == "-1" && (et == 30 || et == 35 || et == 36 || et == 66 || (et == 201 && strings.TrimSpace(row["nTypeParam"]) == "11" && rowDec(row, "fEffectValA", "0").Sign() < 0)) {
				self.RemoveBuffByTemplate(a, b.TemplateID, nowMS)
			}
		}
		self.SetCooldown(1, 338201, 0)
		t.emitCD(a, self, 1, false, nowMS)
		applyBuffIDs(a, self, self, nowMS, 338103, 338104, 338105, 338106)
		rollDest := geometry.PointAt(start, dest, 264.0/geometry.Dist(start, dest))
		dur := self.SetMotion(a, body, rollDest, 720, 8, 4, nowMS)
		if self.Motion != nil {
			self.ForcedUntil.Set(self.Motion.End.AtMS)
			destInt := intPoint(self.Motion.Dest)
			a.QueueSceneUpdate().Moves = append(a.QueueSceneUpdate().Moves, arena.MoveEvent{
				Owner:     uint32(self.ID),
				X:         int16(destInt.X),
				Y:         int16(destInt.Y),
				Speed:     720,
				Direction: 8,
				Kind:      4,
			})
			emitSkillScene(a, self, 338101, start, self.Motion.Dest, 0)
		}
		roll := &thachRoll{generation: self.Generation}
		t.roll = roll
		ownerID := self.ID
		a.Queue(nowMS+dur, func(ar *arena.Arena, dueMS int64) {
			cur, ok := ar.Actor(ownerID)
			if ok && cur.Alive && cur.Generation == roll.generation && t.roll == roll {
				cur.PrepareDisplacement(ar, dueMS, false, false)
				t.Interrupt(ar, cur, "roll_end", dueMS)
			}
		})
	}
	return true
}
