package tanks

import (
	"encoding/binary"
	"math"

	"github.com/cockroachdb/apd/v3"

	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/combatmath"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/protocol"
	"github.com/bangbang/server-go/internal/pycompat"
)

var zhaoYunSlots = map[int]int{0: 342100, 1: 342201, 2: 342301, 10: 342401}

type zhaoDash struct {
	start      geometry.Point
	previous   arena.Deadline
	end        arena.Deadline
	power      *apd.Decimal
	hits       map[arena.ActorGenKey]bool
	dragged    []arena.ActorGenKey
	generation int
}

type zhaoCast struct {
	slot       int
	start      geometry.Point
	dest       geometry.Point
	generation int
	end        arena.Deadline
	aimPending bool
	targets    []arena.ActorGenKey
}

// ZhaoYunBehavior implements tank 10000067 (Zhao Yun).
type ZhaoYunBehavior struct {
	arena.BaseBehavior
	eCount      int
	rCount      int
	eNextCharge arena.Deadline
	rNextCharge arena.Deadline
	rageDamage  *apd.Decimal
	ready       *zhaoCast
	channel     *zhaoCast
	dash        *zhaoDash
	rVisual     *zhaoCast
}

// NewZhaoYunBehavior constructs a ZhaoYun tank behavior.
func NewZhaoYunBehavior() arena.TankBehavior {
	return &ZhaoYunBehavior{
		eCount:     2,
		rCount:     2,
		rageDamage: pycompat.DecimalFromInt(0),
	}
}

func (t *ZhaoYunBehavior) Init(a *arena.Arena, self *arena.TankActor) {
	a.RegisterDeadline(&t.eNextCharge, &t.rNextCharge)
}

func (t *ZhaoYunBehavior) HandlesSlot0Cast() bool { return true }

func (t *ZhaoYunBehavior) IsReady() bool { return t.ready != nil }

func (t *ZhaoYunBehavior) syncCharges(self *arena.TankActor) {
	if self == nil || self.Cooldowns == nil {
		return
	}
	for _, spec := range []struct {
		slot int
		cnt  int
		next arena.Deadline
	}{
		{1, t.eCount, t.eNextCharge},
		{10, t.rCount, t.rNextCharge},
	} {
		if cs, ok := self.Cooldowns.Get(spec.slot); ok && cs != nil {
			cs.Charges = &combatmath.Charges{Maximum: 2, Available: spec.cnt}
			cs.NextCharge = spec.next
		}
	}
}

func (t *ZhaoYunBehavior) CooldownPacket(_ *arena.Arena, self *arena.TankActor, slot int, _ int64) *arena.Packet {
	skillID, ok := zhaoYunSlots[slot]
	if !ok {
		return nil
	}
	cnt := int8(-1)
	var next int64
	switch slot {
	case 1:
		cnt = int8(t.eCount)
		next = t.eNextCharge.AtMS
	case 10:
		cnt = int8(t.rCount)
		next = t.rNextCharge.AtMS
	}
	pkt := arena.EncodeCooldown(uint32(skillID), uint8(slot), cnt, uint64(self.CooldownEnd(slot)), uint64(next), uint32(self.ID))
	return &pkt
}

func (t *ZhaoYunBehavior) ShiftDeadlines(deltaMS int64) {
	if deltaMS == 0 {
		return
	}
	if t.dash != nil {
		t.dash.previous.Shift(deltaMS)
		t.dash.end.Shift(deltaMS)
	}
	if t.channel != nil {
		t.channel.end.Shift(deltaMS)
	}
}

func (t *ZhaoYunBehavior) emitCD(a *arena.Arena, self *arena.TankActor, slot int) {
	cnt := int8(-1)
	var next int64
	switch slot {
	case 1:
		cnt = int8(t.eCount)
		next = t.eNextCharge.AtMS
	case 10:
		cnt = int8(t.rCount)
		next = t.rNextCharge.AtMS
	}
	emitCooldownSlot(a, self, zhaoYunSlots[slot], slot, cnt, self.CooldownEnd(slot), next, false)
}

func (t *ZhaoYunBehavior) OnSpawn(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	a.RegisterDeadline(&t.eNextCharge, &t.rNextCharge)
	t.rageDamage = pycompat.DecimalFromInt(0)
	t.ready = nil
	t.channel = nil
	t.dash = nil
	t.rVisual = nil
	t.syncCharges(self)
	applyBuffIDs(a, self, self, nowMS, 342101)
}

func (t *ZhaoYunBehavior) AttrBonus(a *arena.Arena, self *arena.TankActor, attr int, nowMS int64) *apd.Decimal {
	return pycompat.DecimalFromInt(0)
}

func (t *ZhaoYunBehavior) lifesteal(a *arena.Arena, self *arena.TankActor, basic bool, nowMS int64) *apd.Decimal {
	cnt := 0
	if self.HasBuff(342103, nowMS) {
		for _, b := range self.Buffs.Values() {
			if b.TemplateID == 342103 {
				cnt = b.Stacks
			}
		}
	}
	base := pycompat.MustDecimal("0.5")
	if basic {
		base = pycompat.MustDecimal("0.25")
	}
	return decAdd(a.DecCtx, base, decMulStr(a.DecCtx, pycompat.DecimalFromInt(int64(cnt)), "0.1"))
}

// DamageLifesteal computes Zhao Yun's passive lifesteal at hit time (25% basic / 50% skill + 10% per stack).
func (t *ZhaoYunBehavior) DamageLifesteal(a *arena.Arena, self, _ *arena.TankActor, opts arena.DamageOptions, nowMS int64) *apd.Decimal {
	if !self.Alive {
		return pycompat.DecimalFromInt(0)
	}
	if opts.Reflected || opts.ResolvedDamage != nil {
		return nil
	}
	return t.lifesteal(a, self, opts.Basic, nowMS)
}

func (t *ZhaoYunBehavior) OnBulletHit(a *arena.Arena, self, target *arena.TankActor, proj *arena.FlightProjectile, _ arena.HitOutcome, nowMS int64) {
	// Lifesteal is evaluated at hit time via DamageLifesteal.
}

func (t *ZhaoYunBehavior) applyChargeCDR(a *arena.Arena, self *arena.TankActor, slot int, countPtr *int, nextDL *arena.Deadline, reduceMS, nowMS int64) {
	if reduceMS <= 0 || *countPtr >= 2 || !nextDL.Active {
		return
	}
	rem := nextDL.AtMS - nowMS
	if rem > reduceMS {
		nextDL.Set(nextDL.AtMS - reduceMS)
	} else {
		leftover := reduceMS - max64(0, rem)
		*countPtr++
		if *countPtr < 2 {
			chargeDur := self.SkillCooldown(a, 8000, -1)
			if leftover >= chargeDur {
				*countPtr++
				nextDL.Clear()
			} else {
				nextDL.Set(nowMS + chargeDur - leftover)
			}
		} else {
			nextDL.Clear()
		}
	}
	t.syncCharges(self)
	t.emitCD(a, self, slot)
}

func (t *ZhaoYunBehavior) OnDamage(a *arena.Arena, self, source *arena.TankActor, hit arena.HitOutcome, opts arena.DamageOptions, nowMS int64) {
	if !self.Alive || !hit.Applied || hit.Result.HPLoss == nil || hit.Result.HPLoss.Sign() <= 0 {
		return
	}
	prev := 0
	if self.HasBuff(342102, nowMS) {
		for _, b := range self.Buffs.Values() {
			if b.TemplateID == 342102 {
				prev = b.Stacks
			}
		}
	}
	next := prev + 1
	if next > 10 {
		next = 10
	}
	for _, tmpl := range []int{342102, 342103} {
		self.ApplyBuff(a, arena.BuffSpec{TemplateID: tmpl, SourceID: self.ID, Stacks: next, HasStacks: true}, nowMS)
	}
	t.rageDamage = decAdd(a.DecCtx, t.rageDamage, hit.Result.HPLoss)
	step := decMulStr(a.DecCtx, self.MaxHP, "0.05")
	if step.Sign() > 0 {
		q := new(apd.Decimal)
		_, _ = apd.BaseContext.WithPrecision(28).QuoInteger(q, t.rageDamage, step)
		cnt, _ := q.Int64()
		if cnt > 0 {
			t.rageDamage = decSub(a.DecCtx, t.rageDamage, decMul(a.DecCtx, pycompat.DecimalFromInt(cnt), step))
			reduceMS := 500 * cnt
			t.applyChargeCDR(a, self, 1, &t.eCount, &t.eNextCharge, reduceMS, nowMS)
			t.applyChargeCDR(a, self, 10, &t.rCount, &t.rNextCharge, reduceMS, nowMS)
		}
	}
}

func (t *ZhaoYunBehavior) SpeedOverride(a *arena.Arena, self *arena.TankActor, nowMS int64) (float64, bool) {
	if t.ready != nil || t.channel != nil {
		return 0, true
	}
	return 0, false
}

func (t *ZhaoYunBehavior) Blocked(a *arena.Arena, self *arena.TankActor, action string, nowMS int64) bool {
	return t.ready != nil || t.channel != nil || t.dash != nil || t.BaseBehavior.Blocked(a, self, action, nowMS)
}

func (t *ZhaoYunBehavior) Interrupt(a *arena.Arena, self *arena.TankActor, _ string, nowMS int64) {
	if t.ready != nil || t.channel != nil || t.dash != nil {
		pos := ptFromInt(intPoint(self.PositionAt(nowMS)))
		if t.dash != nil {
			origin := t.dash.start
			if self.Motion != nil {
				origin = self.Motion.Start
			}
			pos = ptFromInt(self.MoveDestination(a, origin, pos, nowMS))
			for _, k := range t.dash.dragged {
				tgt, ok := a.Actor(k.ID)
				if !ok || !tgt.Alive || tgt.Generation != k.Generation || tgt.Motion == nil || tgt.Motion.Kind != 1 {
					continue
				}
				motionEnd := tgt.Motion.End.AtMS
				stopPos := tgt.StopPosition(a, nowMS, false)
				if tgt.ForcedUntil.Active && tgt.ForcedUntil.AtMS == motionEnd {
					tgt.ForcedUntil.Set(nowMS)
				}
				tgt.Position = stopPos
				tgt.Motion = nil
				a.EmitPacket(arena.EncodeStopMove(a.SceneID, uint32(tgt.ID), int16(stopPos.X), int16(stopPos.Y)))
			}
		}
		self.Position = intPoint(pos)
		self.Motion = nil
		a.EmitPacket(arena.EncodeStopMove(a.SceneID, uint32(self.ID), int16(self.Position.X), int16(self.Position.Y)))
	}
	if t.ready != nil {
		a.EmitPacket(arena.EncodeInterrupt(uint32(self.ID), 342301))
	}
	if t.channel != nil || t.rVisual != nil {
		a.EmitPacket(arena.EncodeInterrupt(uint32(self.ID), 342401))
	}
	controlled := t.channel != nil || t.dash != nil
	t.rVisual = nil
	t.ready = nil
	t.channel = nil
	t.dash = nil
	self.ForcedUntil.Set(nowMS)
	if controlled {
		removeBuffIDs(a, self, nowMS, 342211, 342402, 342403, 50353)
	}
	self.SyncSpeed(a, nowMS)
}

func (t *ZhaoYunBehavior) Update(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	if t.eNextCharge.Active && nowMS >= t.eNextCharge.AtMS {
		for t.eCount < 2 && nowMS >= t.eNextCharge.AtMS {
			t.eCount++
			if t.eCount < 2 {
				t.eNextCharge.Set(t.eNextCharge.AtMS + self.SkillCooldown(a, 8000, -1))
			} else {
				t.eNextCharge.Clear()
			}
			t.syncCharges(self)
			t.emitCD(a, self, 1)
		}
	}
	if t.rNextCharge.Active && nowMS >= t.rNextCharge.AtMS {
		for t.rCount < 2 && nowMS >= t.rNextCharge.AtMS {
			t.rCount++
			if t.rCount < 2 {
				t.rNextCharge.Set(t.rNextCharge.AtMS + self.SkillCooldown(a, 8000, -1))
			} else {
				t.rNextCharge.Clear()
			}
			t.syncCharges(self)
			t.emitCD(a, self, 10)
		}
	}
	if t.ready != nil && self.SkillSealed(a, 2, nowMS) {
		t.Interrupt(a, self, "sealed", nowMS)
	}
}

func (t *ZhaoYunBehavior) HandleInput(a *arena.Arena, self *arena.TankActor, msgID uint16, payload []byte, _ int64) bool {
	switch msgID {
	case protocol.MsgCBattleAttack:
		if t.channel != nil && t.channel.aimPending && len(payload) >= 12 {
			sceneID := binary.LittleEndian.Uint32(payload[0:4])
			if sceneID == a.SceneID {
				x := int16(binary.LittleEndian.Uint16(payload[8:10]))
				y := int16(binary.LittleEndian.Uint16(payload[10:12]))
				t.channel.dest = geometry.Point{X: float64(x), Y: float64(y)}
				t.channel.aimPending = false
			}
		}
		return true
	case protocol.MsgCBattleAim:
		if t.channel != nil && len(payload) == 8 {
			sceneID := binary.LittleEndian.Uint32(payload[0:4])
			if sceneID == a.SceneID {
				x := int16(binary.LittleEndian.Uint16(payload[4:6]))
				y := int16(binary.LittleEndian.Uint16(payload[6:8]))
				t.channel.dest = geometry.Point{X: float64(x), Y: float64(y)}
			}
		}
		return true
	}
	return false
}

func (t *ZhaoYunBehavior) Cast(a *arena.Arena, self *arena.TankActor, req arena.CastRequest, nowMS int64) bool {
	slot := req.Slot
	skillID, ok := zhaoYunSlots[slot]
	if !ok || self.Blocked(a, "attack", nowMS) || self.SkillSealed(a, slot, nowMS) || nowMS < self.CooldownEnd(slot) {
		return false
	}
	start := ptFromInt(req.Start)
	dest := ptFromInt(req.Dest)
	if start == dest || !a.Map.Inside(dest) || (slot == 1 && t.eCount == 0) || (slot == 10 && t.rCount == 0) {
		return false
	}
	power := self.CombatStat(a, "iAttack", nowMS)
	baseCD := map[int]int64{0: self.FireIntervalMS(a, nowMS), 1: 1500, 2: 25000, 10: 1500}[slot]
	self.SetCooldown(slot, skillID, nowMS+self.SkillCooldown(a, baseCD, slot))
	switch slot {
	case 1:
		t.eCount--
		if !t.eNextCharge.Active {
			t.eNextCharge.Set(nowMS + self.SkillCooldown(a, 8000, -1))
		}
		t.syncCharges(self)
	case 10:
		t.rCount--
		if !t.rNextCharge.Active {
			t.rNextCharge.Set(nowMS + self.SkillCooldown(a, 8000, -1))
		}
		t.syncCharges(self)
	}
	if a.ActiveCaster != self {
		t.emitCD(a, self, slot)
	}
	if slot == 0 {
		self.Shoot(a, dest, arena.ShootOptions{
			SkillTemplate: 342100,
			School:        combatmath.SchoolPhysical,
			Basic:         true,
			Raw:           power,
			Start:         &start,
		}, nowMS)
		return true
	}
	ownerID := self.ID
	if slot == 1 {
		intended := aimedPoint(start, dest, 360, true)
		body := ptFromInt(self.PrepareDisplacement(a, nowMS, false, false))
		dur := self.SetMotion(a, body, intended, 600, 8, 3, nowMS)
		self.ForcedUntil.Set(nowMS + dur)
		dash := &zhaoDash{
			start:      start,
			power:      power,
			hits:       make(map[arena.ActorGenKey]bool),
			generation: self.Generation,
		}
		dash.previous.Set(nowMS)
		dash.end.Set(nowMS + dur)
		t.dash = dash
		applyBuffIDs(a, self, self, nowMS, 50353)
		applyBuffDur(a, self, self, 342211, dur, nowMS)
		a.EmitPacket(arena.EncodeStopMove(a.SceneID, uint32(self.ID), int16(pycompat.Round(body.X)), int16(pycompat.Round(body.Y))))
		if self.Motion != nil {
			a.QueueSceneUpdate().Moves = append(a.QueueSceneUpdate().Moves, arena.MoveEvent{
				Owner:     uint32(self.ID),
				X:         int16(pycompat.Round(self.Motion.Dest.X)),
				Y:         int16(pycompat.Round(self.Motion.Dest.Y)),
				Speed:     600,
				Direction: 8,
				Kind:      3,
			})
		}
		t.stepDash(a, ownerID, dash, nowMS+min64(20, dur))
		return true
	}
	body := self.PrepareDisplacement(a, nowMS, false, false)
	self.Position = body
	self.Motion = nil
	a.EmitPacket(arena.EncodeStopMove(a.SceneID, uint32(self.ID), int16(body.X), int16(body.Y)))
	if slot == 10 {
		ch := &zhaoCast{
			slot:       10,
			dest:       dest,
			generation: self.Generation,
			aimPending: self.Human,
		}
		ch.end.Set(nowMS + 1000)
		t.channel = ch
		for idx := 1; idx <= 5; idx++ {
			sIdx := idx
			a.Queue(nowMS+int64(idx)*200, func(ar *arena.Arena, dueMS int64) {
				cur, ok := ar.Actor(ownerID)
				if !ok || t.channel != ch || !cur.Alive || cur.Generation != ch.generation {
					return
				}
				cStart := cur.PositionAt(dueMS)
				if t.rVisual != nil {
					ar.EmitPacket(arena.EncodeInterrupt(uint32(cur.ID), 342401))
				}
				t.rVisual = ch
				emitSkillScene(ar, cur, 342401, cStart, ch.dest, 0)
				livePower := cur.CombatStat(ar, "iAttack", dueMS)
				for _, tgt := range coneEnemyTargets(ar, cur, cStart, ch.dest, 240, 90, dueMS) {
					raw := decMulStr(ar.DecCtx, livePower, "0.5")
					if tgt.HasBuff(342208, dueMS) && tgt.BuffSource(342208) == cur.ID {
						raw = decMulStr(ar.DecCtx, raw, "1.25")
					}
					_, _ = cur.Damage(ar, tgt, raw, arena.DamageOptions{
						School:  combatmath.SchoolPhysical,
						SkillID: 342401,
					}, dueMS)
				}
				if sIdx == 5 {
					t.channel = nil
					ar.Queue(dueMS+200, func(a2 *arena.Arena, vMS int64) {
						if t.rVisual == ch {
							t.rVisual = nil
							a2.EmitPacket(arena.EncodeInterrupt(uint32(ownerID), 342401))
						}
					})
					ar.EmitPacket(arena.EncodeStopMove(ar.SceneID, uint32(cur.ID), int16(pycompat.Round(cStart.X)), int16(pycompat.Round(cStart.Y))))
					removeBuffIDs(ar, cur, dueMS, 342402, 342403, 50353)
					cur.SyncSpeed(ar, dueMS)
				} else if cur.Human && !ch.aimPending {
					ch.aimPending = true
					ar.EmitPacket(arena.Packet{MsgID: 1590, ViewerID: cur.ID})
				}
			})
		}
		applyBuffIDs(a, self, self, nowMS, 50353)
		applyBuffDur(a, self, self, 342402, 1000, nowMS)
		applyBuffDur(a, self, self, 342403, 1000, nowMS)
		if self.Human {
			a.EmitPacket(arena.Packet{MsgID: 1590, ViewerID: self.ID})
		}
		self.SyncSpeed(a, nowMS)
		return true
	}
	cast := &zhaoCast{
		slot:       2,
		start:      start,
		dest:       aimedPoint(start, dest, 480, true),
		generation: self.Generation,
	}
	t.ready = cast
	a.Queue(nowMS+100, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(ownerID)
		if !ok || t.ready != cast || !cur.Alive || cur.Generation != cast.generation {
			return
		}
		t.ready = nil
		fieldPower := cur.CombatStat(ar, "iAttack", dueMS)
		rawField := decMulStr(ar.DecCtx, fieldPower, "2.57")
		for _, tgt := range ar.ActorsInOrder() {
			if !tgt.Alive || tgt.Camp == cur.Camp || !tgt.IsAreaTargetable(ar, dueMS) {
				continue
			}
			if !geometry.InStrip(tgt.PositionAt(dueMS), cast.start, cast.dest, 480, 192) {
				continue
			}
			_, _ = cur.Damage(ar, tgt, rawField, arena.DamageOptions{
				School:  combatmath.SchoolPhysical,
				SkillID: 342301,
			}, dueMS)
			if tgt.Alive {
				applyBuffIDs(ar, cur, tgt, dueMS, 342304)
				cast.targets = append(cast.targets, arena.ActorGenKey{ID: tgt.ID, Generation: tgt.Generation})
			}
		}
		ar.Queue(dueMS+1000, func(a2 *arena.Arena, pMS int64) {
			c2, ok2 := a2.Actor(ownerID)
			if !ok2 {
				return
			}
			center := geometry.PointAt(cast.start, cast.dest, 0.5)
			seen := make(map[arena.ActorGenKey]bool, len(cast.targets))
			var pullTargets []*arena.TankActor
			for _, k := range cast.targets {
				if seen[k] {
					continue
				}
				seen[k] = true
				if tgt, okT := a2.Actor(k.ID); okT && tgt.Alive && tgt.Generation == k.Generation && tgt.IsAreaTargetable(a2, pMS) {
					pullTargets = append(pullTargets, tgt)
				}
			}
			for _, tgt := range a2.ActorsInOrder() {
				if !tgt.Alive || tgt.Camp == c2.Camp || !tgt.IsAreaTargetable(a2, pMS) {
					continue
				}
				if !geometry.InStrip(tgt.PositionAt(pMS), cast.start, cast.dest, 480, 192) {
					continue
				}
				k := arena.ActorGenKey{ID: tgt.ID, Generation: tgt.Generation}
				if !seen[k] {
					seen[k] = true
					pullTargets = append(pullTargets, tgt)
				}
			}
			for _, tgt := range pullTargets {
				if !tgt.Alive || !tgt.IsAreaTargetable(a2, pMS) || tgt.IsMapObject || tgt.CCImmune(a2, false, pMS) {
					continue
				}
				pos := ptFromInt(tgt.StopPosition(a2, pMS, false))
				estDur := max64(0, pycompat.Round(geometry.Dist(pos, center)*1000.0/1200.0))
				if estDur <= 1 {
					estDur = 0
				}
				ver := tgt.BuffVersion(342304)
				applyBuffDur(a2, c2, tgt, 342304, 1000+estDur, pMS)
				if tgt.BuffVersion(342304) == ver || !tgt.Alive || !tgt.IsAreaTargetable(a2, pMS) || tgt.CCImmune(a2, false, pMS) {
					continue
				}
				if tgt.Behavior != nil {
					tgt.Behavior.Interrupt(a2, tgt, "pull", pMS)
				}
				pos = ptFromInt(tgt.StopPosition(a2, pMS, false))
				dur := tgt.SetMotion(a2, pos, center, 1200, 8, 1, pMS)
				tgt.ForcedUntil.Set(pMS + dur)
				if tgt.Motion != nil {
					a2.QueueSceneUpdate().Moves = append(a2.QueueSceneUpdate().Moves, arena.MoveEvent{
						Owner:     uint32(tgt.ID),
						X:         int16(pycompat.Round(tgt.Motion.Dest.X)),
						Y:         int16(pycompat.Round(tgt.Motion.Dest.Y)),
						Speed:     1200,
						Direction: 8,
						Kind:      1,
					})
				}
			}
		})
		cur.SyncSpeed(ar, dueMS)
	})
	emitSkillReadyScene(a, self, 342301, start, cast.dest, 0)
	self.SyncSpeed(a, nowMS)
	return true
}

func (t *ZhaoYunBehavior) stepDash(a *arena.Arena, ownerID int, dash *zhaoDash, atMS int64) {
	a.Queue(atMS, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(ownerID)
		if !ok || t.dash != dash || !cur.Alive || cur.Generation != dash.generation {
			return
		}
		start := cur.PositionAt(dash.previous.AtMS)
		end := cur.PositionAt(dueMS)
		for _, tgt := range ar.ActorsInOrder() {
			if !tgt.Alive || tgt.Camp == cur.Camp || tgt.IsUntargetable(ar, dueMS) || tgt.IsMapObject {
				continue
			}
			key := arena.ActorGenKey{ID: tgt.ID, Generation: tgt.Generation}
			if dash.hits[key] {
				continue
			}
			if _, okC := arena.ActorContact(start, end, tgt, dash.previous.AtMS, dueMS, geometry.TankContactRadius); !okC {
				continue
			}
			dash.hits[key] = true
			_, _ = cur.Damage(ar, tgt, decMulStr(ar.DecCtx, dash.power, "2.06"), arena.DamageOptions{
				School:  combatmath.SchoolPhysical,
				SkillID: 342201,
			}, dueMS)
			applyBuffIDs(ar, cur, tgt, dueMS, 342205, 342206, 342208)
			applyBuffDur(ar, cur, cur, 342207, 3000, dueMS)
			if tgt.Alive && !tgt.CCImmune(ar, false, dueMS) && cur.Motion != nil {
				if tgt.Behavior != nil {
					tgt.Behavior.Interrupt(ar, tgt, "pull", dueMS)
				}
				dur := tgt.SetMotion(ar, tgt.PositionAt(dueMS), cur.Motion.Dest, 600, 8, 1, dueMS)
				tgt.ForcedUntil.Set(dueMS + dur)
				dash.dragged = append(dash.dragged, key)
				if tgt.Motion != nil {
					ar.QueueSceneUpdate().Moves = append(ar.QueueSceneUpdate().Moves, arena.MoveEvent{
						Owner:     uint32(tgt.ID),
						X:         int16(pycompat.Round(tgt.Motion.Dest.X)),
						Y:         int16(pycompat.Round(tgt.Motion.Dest.Y)),
						Speed:     600,
						Direction: 8,
						Kind:      1,
					})
				}
			}
		}
		if cur.Motion == nil || dueMS >= min64(dash.end.AtMS, cur.Motion.End.AtMS) {
			cur.Position = intPoint(end)
			cur.Motion = nil
			ar.EmitPacket(arena.EncodeStopMove(ar.SceneID, uint32(cur.ID), int16(cur.Position.X), int16(cur.Position.Y)))
			t.dash = nil
			cur.ForcedUntil.Set(dueMS)
			for _, tgt := range ar.ActorsInOrder() {
				key := arena.ActorGenKey{ID: tgt.ID, Generation: tgt.Generation}
				if dash.hits[key] && tgt.Alive {
					applyBuffDur(ar, cur, tgt, 342208, 1500, dueMS)
				}
			}
			removeBuffIDs(ar, cur, dueMS, 342211, 50353)
			return
		}
		dash.previous.Set(dueMS)
		t.stepDash(ar, ownerID, dash, min64(dueMS+20, cur.Motion.End.AtMS))
	})
}

var _ = math.Abs
