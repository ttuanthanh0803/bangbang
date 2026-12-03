package tanks

import (
	"math"

	"github.com/cockroachdb/apd/v3"

	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/combatmath"
	"github.com/bangbang/server-go/internal/domain/geometry"
)

var kurumiSlots = map[int]int{0: 370100, 1: 370201, 2: 370301, 10: 370401}

type kurumiReady struct {
	dest geometry.Point
}

type kurumiCloneBehavior struct {
	arena.BaseBehavior
	selfID         int
	ownerID        int
	ownerGen       int
	host           *KurumiBehavior
	stats          map[string]string
	maxHP          *apd.Decimal
	hp             *apd.Decimal
	passiveReadyAt arena.Deadline
}

func kurumiCloneDec(d *apd.Decimal) *apd.Decimal {
	if d == nil {
		return nil
	}
	var out apd.Decimal
	out.Set(d)
	return &out
}

func (c *kurumiCloneBehavior) TauntMobile() bool {
	return true
}

func (c *kurumiCloneBehavior) OnSpawn(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	c.selfID = self.ID
	self.NPCTemplateID = 370402
	a.RegisterDeadline(&c.passiveReadyAt)
	if c.stats != nil {
		self.Stats = c.stats
		self.LastSpeed = int64(rowInt(c.stats, "iSpeed", 150))
		self.LastInterval = int64(rowInt(c.stats, "iFireInterv", 1000))
	}
	if c.maxHP != nil {
		self.MaxHP = kurumiCloneDec(c.maxHP)
	}
	if c.hp != nil {
		self.HP = kurumiCloneDec(c.hp)
		if self.HP.Cmp(self.MaxHP) > 0 {
			self.HP = kurumiCloneDec(self.MaxHP)
		}
	}
	for _, s := range []int{0, 1, 2, 10} {
		self.Cooldowns.Delete(s)
	}
	hpCeil, _ := a.DecCtx.CeilInt64(self.HP)
	maxHPCeil, _ := a.DecCtx.CeilInt64(self.MaxHP)
	a.EmitPacket(arena.EncodeSpawnObject(
		a.SceneID,
		uint32(self.ID),
		370402,
		int16(self.Position.X),
		int16(self.Position.Y),
		int32(hpCeil),
		uint8(self.Camp),
		int32(maxHPCeil),
		uint32(c.ownerID),
	))
	applyBuffIDs(a, self, self, nowMS, 370404)
	id := self.ID
	a.Queue(nowMS+8000, func(ar *arena.Arena, dueMS int64) {
		if cl, ok := ar.Actor(id); ok && cl.Alive {
			cl.CommitHP(ar, zeroDecimal(), cl, false, dueMS)
		}
	})
	c.stepAI(a, self.ID, nowMS+100)
}

func (c *kurumiCloneBehavior) LimitHit(a *arena.Arena, _ *arena.TankActor, amount *apd.Decimal, _ *arena.TankActor, _ arena.DamageOptions, _ int64) *apd.Decimal {
	doubled := decMulStr(a.DecCtx, amount, "2")
	var q apd.Decimal
	if err := a.DecCtx.QuantizeMilli(&q, doubled); err == nil {
		return &q
	}
	return doubled
}

func (c *kurumiCloneBehavior) OnDeath(a *arena.Arena, self, _ *arena.TankActor, nowMS int64) {
	pos := self.PositionAt(nowMS)
	power := self.CombatStat(a, "iAttack", nowMS)
	sPos := intPoint(pos)
	// EffectLayer resolves live caster; emit explosion visual before HP=0 / removal.
	a.EmitPacket(arena.EncodeSceneUpdate(arena.SceneUpdate{
		Skills: []arena.SkillEvent{{
			Owner:   uint32(self.ID),
			SkillID: 370411,
			SX:      int16(sPos.X),
			SY:      int16(sPos.Y),
			DX:      int16(sPos.X),
			DY:      int16(sPos.Y),
		}},
	}))
	cloneID := self.ID
	a.Queue(nowMS, func(ar *arena.Arena, dueMS int64) {
		cl, ok := ar.Actor(cloneID)
		if !ok {
			cl = self
		}
		for _, tgt := range areaEnemyTargets(ar, cl, pos, 144, dueMS) {
			dealSchoolDamage(ar, cl, tgt, decMulStr(ar.DecCtx, power, "2.07"), combatmath.SchoolPhysical, 370411, dueMS)
		}
	})
	a.QueueSceneUpdate().Removed = append(a.QueueSceneUpdate().Removed, uint32(self.ID))
}

func kurumiCloneObservable(ar *arena.Arena, cand *arena.TankActor, pos geometry.Point, dist float64, nowMS int64) bool {
	maxR := 960.0
	if ar.MapID == 40 {
		maxR = 600.0
	}
	if dist > maxR {
		return false
	}
	types := cand.BuffTypes(ar, nowMS)
	_, inv := types[26]
	_, rev := types[32]
	if inv && !rev {
		return false
	}
	var exclude []geometry.Rect
	if mr, ok := cand.Behavior.(arena.MapActorRect); ok {
		if rect, hasRect := mr.CollisionRect(); hasRect {
			exclude = []geometry.Rect{rect}
		}
	}
	_, blocked := ar.Map.WallContact(pos, cand.PositionAt(nowMS), 0, exclude, false)
	return !blocked
}

func (c *kurumiCloneBehavior) TauntAttack(a *arena.Arena, target *arena.TankActor, nowMS int64) {
	self, ok := a.Actor(c.selfID)
	if !ok || target == nil || !self.Alive || !target.Alive || target.IsUntargetable(a, nowMS) ||
		self.Blocked(a, "attack", nowMS) || self.SkillSealed(a, 0, nowMS) ||
		(c.passiveReadyAt.Active && nowMS < c.passiveReadyAt.AtMS) {
		return
	}
	pos := self.PositionAt(nowMS)
	dest := target.PositionAt(nowMS)
	if geometry.Dist(pos, dest) > 432 {
		return
	}
	c.passiveReadyAt.Set(nowMS + self.FireIntervalMS(a, nowMS))
	if c.host != nil && c.host.basicID(self, nowMS) == 370211 {
		c.host.beam(a, self, pos, dest, 370211, nowMS)
		return
	}
	if pos != dest {
		self.Shoot(a, dest, arena.ShootOptions{
			SkillTemplate:   370100,
			School:          combatmath.SchoolPhysical,
			Basic:           true,
			Raw:             decMulStr(a.DecCtx, self.CombatStat(a, "iAttack", nowMS), "1.5"),
			Start:           &pos,
			SpeedMultiplier: 1.5,
		}, nowMS)
	}
}

func (c *kurumiCloneBehavior) stepAI(a *arena.Arena, cloneID int, atMS int64) {
	a.Queue(atMS, func(ar *arena.Arena, dueMS int64) {
		cl, ok := ar.Actor(cloneID)
		if !ok || !cl.Alive {
			return
		}
		c.stepAI(ar, cloneID, dueMS+100)
		pos := cl.PositionAt(dueMS)
		var best *arena.TankActor
		bestD := math.Inf(1)
		for _, cand := range ar.ActorsInOrder() {
			if !cand.Alive || cand.Camp == cl.Camp || cand.IsUntargetable(ar, dueMS) {
				continue
			}
			if cand.IsMapObject && !cand.IsMapTurret && !cand.IsBase {
				continue
			}
			d := geometry.Dist(pos, cand.PositionAt(dueMS))
			if d > 960 || (!kurumiCloneObservable(ar, cand, pos, d, dueMS) && !ar.TeamVisible(cl, cand, dueMS)) {
				continue
			}
			if best == nil || d < bestD || (d == bestD && cand.ID < best.ID) {
				best = cand
				bestD = d
			}
		}
		if best != nil && bestD > 432 {
			if !cl.Blocked(ar, "move", dueMS) {
				spd := cl.Speed(ar, dueMS)
				if spd > 0 {
					end := aimedPoint(pos, best.PositionAt(dueMS), bestD-432, false)
					cl.SetMotion(ar, pos, end, spd, 8, 3, dueMS)
					if cl.Motion != nil {
						mDest := intPoint(cl.Motion.Dest)
						ar.QueueSceneUpdate().Moves = append(ar.QueueSceneUpdate().Moves, arena.MoveEvent{
							Owner:     uint32(cl.ID),
							X:         int16(mDest.X),
							Y:         int16(mDest.Y),
							Speed:     int16(spd),
							Direction: 8,
							Kind:      3,
						})
					}
				}
			}
		} else if cl.Motion != nil && (!cl.ForcedUntil.Active || dueMS >= cl.ForcedUntil.AtMS) {
			cl.Position = intPoint(pos)
			cl.Motion = nil
			ar.QueueSceneUpdate().Moves = append(ar.QueueSceneUpdate().Moves, arena.MoveEvent{
				Owner:     uint32(cl.ID),
				X:         int16(cl.Position.X),
				Y:         int16(cl.Position.Y),
				Speed:     0,
				Direction: 8,
				Kind:      5,
			})
		}
		if best != nil && bestD <= 432 && !cl.Blocked(ar, "attack", dueMS) && !cl.SkillSealed(ar, 0, dueMS) && (!c.passiveReadyAt.Active || dueMS >= c.passiveReadyAt.AtMS) {
			c.TauntAttack(ar, best, dueMS)
		}
	})
}

func (c *kurumiCloneBehavior) OnBulletHit(a *arena.Arena, self, target *arena.TankActor, proj *arena.FlightProjectile, _ arena.HitOutcome, nowMS int64) {
	if proj.SkillTemplate == 370100 && c.host != nil {
		if owner, ok := a.Actor(c.ownerID); ok {
			c.host.refund(a, owner, c.ownerGen, nowMS)
		}
	}
}

// KurumiBehavior implements tank 10000095 (Kurumi).
type KurumiBehavior struct {
	arena.BaseBehavior
	ready      *kurumiReady
	comboCount int
	comboUntil arena.Deadline
}

// NewKurumiBehavior constructs a Kurumi tank behavior.
func NewKurumiBehavior() arena.TankBehavior {
	return &KurumiBehavior{}
}

func (t *KurumiBehavior) HandlesSlot0Cast() bool {
	return true
}

func (t *KurumiBehavior) IsReady() bool {
	return t.ready != nil
}

func (t *KurumiBehavior) CooldownPacket(_ *arena.Arena, self *arena.TankActor, slot int, nowMS int64) *arena.Packet {
	skill, ok := kurumiSlots[slot]
	if !ok {
		return nil
	}
	if slot == 0 {
		skill = t.basicID(self, nowMS)
	}
	pkt := arena.EncodeCooldown(uint32(skill), uint8(slot), -1, uint64(max64(0, self.CooldownEnd(slot))), 0, uint32(self.ID))
	return &pkt
}

func (t *KurumiBehavior) syncCooldownSlots(self *arena.TankActor) {
	if self == nil || self.Cooldowns == nil {
		return
	}
	for _, slot := range []int{0, 1, 2, 10} {
		skillID := kurumiSlots[slot]
		cs, ok := self.Cooldowns.Get(slot)
		if !ok {
			self.Cooldowns.Set(slot, &arena.CooldownSlot{Slot: slot, SkillID: skillID})
		} else if cs.SkillID == 0 {
			cs.SkillID = skillID
		}
	}
}

func (t *KurumiBehavior) basicID(self *arena.TankActor, nowMS int64) int {
	if self.HasBuff(370207, nowMS) {
		return 370220
	}
	if self.HasBuff(370203, nowMS) {
		return 370210
	}
	if self.HasBuff(370204, nowMS) {
		return 370211
	}
	return 370100
}

func (t *KurumiBehavior) emitCD(a *arena.Arena, self *arena.TankActor, slot int, changed bool, nowMS int64) {
	skill := kurumiSlots[slot]
	if slot == 0 {
		skill = t.basicID(self, nowMS)
	}
	emitCooldownSlot(a, self, skill, slot, -1, self.CooldownEnd(slot), 0, changed)
}

func (t *KurumiBehavior) OnSpawn(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	a.RegisterDeadline(&t.comboUntil)
	t.ready = nil
	t.comboCount = 0
	t.comboUntil.Clear()
	t.syncCooldownSlots(self)
	t.emitCD(a, self, 0, true, nowMS)
}

func (t *KurumiBehavior) RemoveBuff(a *arena.Arena, self *arena.TankActor, buff *arena.BuffInstance, nowMS int64) {
	if buff != nil && (buff.TemplateID == 370203 || buff.TemplateID == 370207) && !self.IsNPC {
		t.emitCD(a, self, 0, true, nowMS)
	}
}

func (t *KurumiBehavior) SpeedOverride(a *arena.Arena, self *arena.TankActor, nowMS int64) (float64, bool) {
	if t.ready != nil {
		return 0, true
	}
	return 0, false
}

func (t *KurumiBehavior) Blocked(a *arena.Arena, self *arena.TankActor, action string, nowMS int64) bool {
	return t.ready != nil || t.BaseBehavior.Blocked(a, self, action, nowMS)
}

func (t *KurumiBehavior) Interrupt(a *arena.Arena, self *arena.TankActor, _ string, nowMS int64) {
	if t.ready == nil {
		return
	}
	t.ready = nil
	a.EmitPacket(arena.EncodeInterrupt(uint32(self.ID), 370301))
	self.SyncSpeed(a, nowMS)
}

func (t *KurumiBehavior) OnControl(a *arena.Arena, self, source *arena.TankActor, buff *arena.BuffInstance, nowMS int64) {
	if t.ready == nil || buff == nil {
		return
	}
	et := rowInt(buffRow(a.Catalog, buff.TemplateID), "nEffectType", 0)
	if et == 30 || et == 35 || et == 66 {
		t.Interrupt(a, self, "control", nowMS)
	}
}

func (t *KurumiBehavior) refund(a *arena.Arena, self *arena.TankActor, gen int, nowMS int64) {
	if !self.Alive || self.Generation != gen || self.CooldownEnd(1) <= nowMS {
		return
	}
	self.SetCooldown(1, 370201, max64(nowMS, self.CooldownEnd(1)-500))
	t.emitCD(a, self, 1, false, nowMS)
}

func (t *KurumiBehavior) OnBulletHit(a *arena.Arena, self, target *arena.TankActor, proj *arena.FlightProjectile, _ arena.HitOutcome, nowMS int64) {
	if proj.SkillTemplate == 370100 {
		t.refund(a, self, proj.SourceGeneration, nowMS)
	}
}

func (t *KurumiBehavior) beam(a *arena.Arena, self *arena.TankActor, start, dest geometry.Point, template int, nowMS int64) {
	end := aimedPoint(start, dest, 600, true)
	if f, hw := geometry.RectContact(start, end, a.WaterWallRects(nowMS), 0); hw {
		end = ptFromInt(intPoint(geometry.PointAt(start, end, math.Max(0, f-0.001))))
	}
	emitSkillScene(a, self, template, start, end, 0)
	power := self.CombatStat(a, "iAttack", nowMS)
	gen := self.Generation
	hit := false
	raw := decMulStr(a.DecCtx, power, "2.25")
	if template == 370220 {
		raw = decMulStr(a.DecCtx, raw, "2")
	}
	beamLen := geometry.Dist(start, end)
	for _, tgt := range areaEnemyTargets(a, self, start, -1, nowMS) {
		if !geometry.InStrip(tgt.PositionAt(nowMS), start, end, beamLen, 48) {
			continue
		}
		_, _ = self.Damage(a, tgt, raw, arena.DamageOptions{
			School:          combatmath.SchoolPhysical,
			Basic:           true,
			SkillID:         template,
			CriticalDisplay: template == 370220,
		}, nowMS)
		if cb, isClone := self.Behavior.(*kurumiCloneBehavior); isClone {
			if owner, ok := a.Actor(cb.ownerID); ok {
				t.refund(a, owner, cb.ownerGen, nowMS)
			}
		} else {
			t.refund(a, self, gen, nowMS)
		}
		if template == 370220 {
			applyBuffIDs(a, self, tgt, nowMS, 370221)
		}
		hit = true
	}
	if hit && self.Alive && self.Generation == gen && template != 370211 {
		if template == 370220 {
			_, _ = self.RestoreHP(a, decMulStr(a.DecCtx, power, "2.09"), self, nowMS)
		} else {
			base := 0
			if t.comboUntil.Active && nowMS < t.comboUntil.AtMS {
				base = t.comboCount
			}
			t.comboCount = min(2, base+1)
			t.comboUntil.Set(nowMS + 10000)
			removeBuffIDs(a, self, nowMS, 370205, 370206)
			applyBuffIDs(a, self, self, nowMS, 370204+t.comboCount)
		}
	}
	removeBuffIDs(a, self, nowMS, 370203, 370204, 370207, 370209, 370231)
}

func (t *KurumiBehavior) HandleFlight(a *arena.Arena, self *arena.TankActor, proj *arena.FlightProjectile, nowMS int64) bool {
	if proj.SkillTemplate != 370301 {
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
	id := a.AddObject(370301, self.Camp, self.ID, intPoint(pos))
	vis := a.AddObject(370307, self.Camp, self.ID, intPoint(pos))
	a.Queue(nowMS+3000, func(ar *arena.Arena, _ int64) {
		ar.RemoveObject(vis, true)
	})
	fieldEnd := &arena.Deadline{}
	fieldEnd.Set(nowMS + 3000)
	a.RegisterDeadline(fieldEnd)
	t.stepField(a, self.ID, id, pos, fieldEnd, nowMS)
	for _, tgt := range areaEnemyTargets(a, self, pos, 192, nowMS) {
		applyBuffIDs(a, self, tgt, nowMS, 370306)
	}
	return true
}

func (t *KurumiBehavior) stepField(a *arena.Arena, ownerID int, id uint32, pos geometry.Point, fieldEnd *arena.Deadline, atMS int64) {
	a.Queue(atMS, func(ar *arena.Arena, dueMS int64) {
		if dueMS >= fieldEnd.AtMS {
			ar.RemoveObject(id, false)
			return
		}
		cur, ok := ar.Actor(ownerID)
		if ok {
			for _, tgt := range areaEnemyTargets(ar, cur, pos, 192, dueMS) {
				applyBuffIDs(ar, cur, tgt, dueMS, 370302, 370303, 370304, 370308)
			}
		}
		t.stepField(ar, ownerID, id, pos, fieldEnd, min64(dueMS+150, fieldEnd.AtMS))
	})
}

func (t *KurumiBehavior) Cast(a *arena.Arena, self *arena.TankActor, req arena.CastRequest, nowMS int64) bool {
	slot := req.Slot
	skillID, ok := kurumiSlots[slot]
	if !ok || !self.Alive || self.Blocked(a, "attack", nowMS) || self.SkillSealed(a, slot, nowMS) || nowMS < self.CooldownEnd(slot) {
		return false
	}
	start := ptFromInt(req.Start)
	dest := ptFromInt(req.Dest)
	if !a.Map.Inside(dest) || ((slot == 0 || slot == 1) && start == dest) {
		return false
	}
	if slot == 2 && geometry.Dist(start, dest) > 600 {
		return false
	}
	if slot == 10 {
		if geometry.Dist(start, dest) > 336 || a.Map.ClampTankPosition(dest) != intPoint(dest) {
			return false
		}
		if _, hw := a.Map.WallContact(dest, dest, 35.999, nil, false); hw {
			return false
		}
		if _, hw := geometry.RectContact(dest, dest, a.WaterWallRects(nowMS), 35.999); hw {
			return false
		}
	}
	baseCD := map[int]int64{0: self.FireIntervalMS(a, nowMS), 1: 6000, 2: 30000, 10: 8000}[slot]
	self.SetCooldown(slot, skillID, nowMS+self.SkillCooldown(a, baseCD, slot))
	if slot == 0 {
		tmpl := t.basicID(self, nowMS)
		if tmpl != 370100 {
			t.beam(a, self, start, dest, tmpl, nowMS)
		} else {
			self.Shoot(a, dest, arena.ShootOptions{
				SkillTemplate:   370100,
				School:          combatmath.SchoolPhysical,
				Basic:           true,
				Raw:             decMulStr(a.DecCtx, self.CombatStat(a, "iAttack", nowMS), "1.5"),
				Start:           &start,
				SpeedMultiplier: 1.5,
			}, nowMS)
		}
		if a.ActiveCaster != self {
			t.emitCD(a, self, 0, false, nowMS)
		}
		return true
	}
	ownerID := self.ID
	if slot == 1 {
		intended := aimedPoint(start, dest, 300, false)
		body := ptFromInt(self.PrepareDisplacement(a, nowMS, false, false))
		removeBuffIDs(a, self, nowMS, 370203, 370207, 370209)
		third := t.comboCount >= 2 && t.comboUntil.Active && t.comboUntil.AtMS > nowMS
		if third {
			t.comboCount = 0
			t.comboUntil.Clear()
			removeBuffIDs(a, self, nowMS, 370205, 370206)
			applyBuffIDs(a, self, self, nowMS, 370209)
			applyBuffIDs(a, self, self, nowMS, 370207)
		} else {
			applyBuffIDs(a, self, self, nowMS, 370203)
		}
		applyBuffIDs(a, self, self, nowMS, 370202, 370231)
		dur := self.SetMotion(a, body, intended, 960, 8, 4, nowMS)
		self.ForcedUntil.Set(nowMS + dur)
		if self.Motion != nil {
			mDest := intPoint(self.Motion.Dest)
			a.QueueSceneUpdate().Moves = append(a.QueueSceneUpdate().Moves, arena.MoveEvent{
				Owner:     uint32(self.ID),
				X:         int16(mDest.X),
				Y:         int16(mDest.Y),
				Speed:     960,
				Direction: 8,
				Kind:      4,
			})
		}
		for _, cl := range a.ActorsInOrder() {
			if cl.Alive {
				if cb, ok := cl.Behavior.(*kurumiCloneBehavior); ok && cb.ownerID == self.ID && cb.ownerGen == self.Generation {
					applyBuffIDs(a, self, cl, nowMS, 370204)
				}
			}
		}
		t.emitCD(a, self, 0, true, nowMS)
		if a.ActiveCaster != self {
			t.emitCD(a, self, 1, false, nowMS)
		}
		return true
	}
	if slot == 10 {
		stats := make(map[string]string, len(self.Stats)+4)
		for k, v := range self.Stats {
			stats[k] = v
		}
		for _, k := range []string{"iAttack", "iEgAtk", "iArmor", "iEgArmor", "iCentesis", "iEgCtsis"} {
			v := self.CombatStat(a, k, nowMS)
			if k == "iAttack" || k == "iEgAtk" {
				v = decMulStr(a.DecCtx, v, "0.5")
			}
			stats[k] = v.String()
		}
		stats["iHp"] = self.MaxHP.String()
		stats["iSpeed"] = "150"
		stats["iFireInterv"] = "1000"
		stats["nFireRange"] = "432"
		maxHPSnap := kurumiCloneDec(self.MaxHP)
		hpSnap := kurumiCloneDec(self.HP)
		gen := self.Generation
		a.Queue(nowMS+500, func(ar *arena.Arena, dueMS int64) {
			cur, ok := ar.Actor(ownerID)
			if !ok {
				return
			}
			freePos, ok := ar.FreePosition(dest, dueMS, nil)
			if !ok {
				return
			}
			_, _ = ar.SpawnSummon(cur, arena.SummonConfig{
				TankID:   10000095,
				Level:    cur.TankLevel,
				Camp:     cur.Camp,
				Name:     cur.Name,
				Position: freePos,
				IsNPC:    true,
				Behavior: &kurumiCloneBehavior{
					ownerID:  ownerID,
					ownerGen: gen,
					host:     t,
					stats:    stats,
					maxHP:    maxHPSnap,
					hp:       hpSnap,
				},
			}, dueMS)
		})
		emitSkillReadyScene(a, self, 370401, start, dest, 0)
		if a.ActiveCaster != self {
			t.emitCD(a, self, 10, false, nowMS)
		}
		id1 := a.AddObject(370401, self.Camp, self.ID, intPoint(dest))
		id2 := a.AddObject(370403, self.Camp, self.ID, intPoint(dest))
		a.Queue(nowMS+1300, func(ar *arena.Arena, _ int64) { ar.RemoveObject(id1, false) })
		a.Queue(nowMS+500, func(ar *arena.Arena, _ int64) { ar.RemoveObject(id2, false) })
		return true
	}
	ready := &kurumiReady{dest: dest}
	t.ready = ready
	self.PrepareDisplacement(a, nowMS, false, false)
	self.Position = intPoint(self.PositionAt(nowMS))
	self.Motion = nil
	a.Queue(nowMS+50, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(ownerID)
		if !ok || t.ready != ready || !cur.Alive {
			return
		}
		t.ready = nil
		cStart := cur.PositionAt(dueMS)
		cur.Shoot(ar, ready.dest, arena.ShootOptions{
			SkillTemplate: 370301,
			School:        combatmath.SchoolPhysical,
			Raw:           zeroDecimal(),
			Start:         &cStart,
			ThroughWalls:  true,
			FixedDest:     true,
		}, dueMS)
		cur.SyncSpeed(ar, dueMS)
	})
	wID := a.AddObject(370305, self.Camp, self.ID, intPoint(dest))
	a.Queue(nowMS+1000, func(ar *arena.Arena, _ int64) { ar.RemoveObject(wID, false) })
	emitSkillReadyScene(a, self, 370301, start, dest, 0)
	if a.ActiveCaster != self {
		t.emitCD(a, self, 2, false, nowMS)
	}
	self.SyncSpeed(a, nowMS)
	return true
}

var _ *apd.Decimal
