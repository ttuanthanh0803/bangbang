package tanks

import (
	"encoding/binary"
	"math"

	"github.com/cockroachdb/apd/v3"

	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/combatmath"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/gamedata"
	"github.com/bangbang/server-go/internal/protocol"
	"github.com/bangbang/server-go/internal/pycompat"
)

var tsubasaSlots = map[int]int{0: 386100, 1: 386201, 2: 386301, 10: 386401}

type tsubasaReflect struct {
	generation int
	power      *apd.Decimal
	end        arena.Deadline
	reflected  bool
	version    int
}

type tsubasaCast struct {
	slot       int
	dest       geometry.Point
	power      *apd.Decimal
	generation int
	previous   arena.Deadline
	finish     arena.Deadline
	bounced    bool
}

type tsubasaBasicCtx struct {
	count      int
	visited    map[arena.ActorGenKey]bool
	generation int
}

// TsubasaBehavior ports server/domain/actions/tsubasa_actions.py (10000111).
type TsubasaBehavior struct {
	arena.BaseBehavior
	cat         *gamedata.Catalog
	borrowed    bool
	eCount      int
	eNextCharge arena.Deadline
	ready       *tsubasaCast
	dash        *tsubasaCast
	reflections []*tsubasaReflect
	reflectUsed int
	botAim      geometry.Point
	hasBotAim   bool
}

func newTsubasaBehavior(cat *gamedata.Catalog) *TsubasaBehavior {
	return &TsubasaBehavior{cat: cat, eCount: 2}
}

// HandlesSlot0Cast prevents TankActor.executeCast from falling back to default slot 0 shots when Tsubasa rejects Cast(0).
func (t *TsubasaBehavior) HandlesSlot0Cast() bool { return true }

func (t *TsubasaBehavior) IsReady() bool { return t.ready != nil }

// SetBorrowedMode marks whether this behavior runs as a borrowed Kakashi E executor.
func (t *TsubasaBehavior) SetBorrowedMode(borrowed bool) {
	t.borrowed = borrowed
}

// ShiftDeadlines shifts per-cast/reflection deadlines on pause/resume without double-shifting eNextCharge.
func (t *TsubasaBehavior) ShiftDeadlines(deltaMS int64) {
	if deltaMS == 0 {
		return
	}
	if t.dash != nil {
		t.dash.previous.Shift(deltaMS)
		t.dash.finish.Shift(deltaMS)
	}
	for _, r := range t.reflections {
		if r != nil {
			r.end.Shift(deltaMS)
		}
	}
}

func (t *TsubasaBehavior) syncESlot(self *arena.TankActor) {
	if self == nil || self.Cooldowns == nil || t.borrowed {
		return
	}
	cs, ok := self.Cooldowns.Get(1)
	if !ok {
		cs = &arena.CooldownSlot{Slot: 1, SkillID: tsubasaSlots[1]}
		self.Cooldowns.Set(1, cs)
	}
	if cs.Charges == nil {
		cs.Charges = &combatmath.Charges{Maximum: 2}
	}
	cs.Charges.Maximum = 2
	cs.Charges.Available = t.eCount
	if t.eNextCharge.Active {
		cs.NextCharge.Set(t.eNextCharge.AtMS)
	} else {
		cs.NextCharge.Clear()
	}
}

func (t *TsubasaBehavior) emitCD(a *arena.Arena, self *arena.TankActor, slot int) {
	cnt := int8(-1)
	var nextCharge int64
	if slot == 1 {
		cnt = int8(t.eCount)
		if t.eNextCharge.Active {
			nextCharge = t.eNextCharge.AtMS
		}
	}
	emitCooldownSlot(a, self, tsubasaSlots[slot], slot, cnt, self.CooldownEnd(slot), nextCharge, false)
}

func (t *TsubasaBehavior) CooldownPacket(_ *arena.Arena, self *arena.TankActor, slot int, _ int64) *arena.Packet {
	sid, ok := tsubasaSlots[slot]
	if !ok {
		return nil
	}
	cnt := int8(-1)
	var nextCharge int64
	if slot == 1 {
		cnt = int8(t.eCount)
		if t.eNextCharge.Active {
			nextCharge = t.eNextCharge.AtMS
		}
	}
	pkt := arena.EncodeCooldown(uint32(sid), uint8(slot), cnt, uint64(self.CooldownEnd(slot)), uint64(nextCharge), uint32(self.ID))
	return &pkt
}

// AddResource implements arena.ResourceProvider for external MP grants/drains.
func (t *TsubasaBehavior) AddResource(a *arena.Arena, self *arena.TankActor, delta int, nowMS int64) {
	t.addMP(a, self, delta, nowMS)
}

func (t *TsubasaBehavior) addMP(a *arena.Arena, self *arena.TankActor, delta int, _ int64) {
	self.AddMP(a, delta, false)
}

func (t *TsubasaBehavior) OnSpawn(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	a.RegisterDeadline(&t.eNextCharge)
	t.ready = nil
	t.dash = nil
	t.reflections = nil
	t.reflectUsed = 0
	t.hasBotAim = false
	self.MaxMP = 150
	self.MP = 150
	t.syncESlot(self)
	a.QueueSceneUpdate().MP = append(a.QueueSceneUpdate().MP, arena.ValueEvent{
		Owner: uint32(self.ID),
		Value: int32(self.MP),
	})
	applyBuffIDs(a, self, self, nowMS, 386101)
}

func (t *TsubasaBehavior) Blocked(_ *arena.Arena, _ *arena.TankActor, _ string, _ int64) bool {
	return t.ready != nil || t.dash != nil
}

func (t *TsubasaBehavior) Speed(_ *arena.Arena, _ *arena.TankActor, base float64, _ int64) float64 {
	if t.ready != nil || t.dash != nil {
		return 0
	}
	return base
}

func emitTsubasaMove(a *arena.Arena, actor *arena.TankActor, dest geometry.IntPoint, speed int16, kind uint8) {
	a.QueueSceneUpdate().Moves = append(a.QueueSceneUpdate().Moves, arena.MoveEvent{
		Owner:     uint32(actor.ID),
		X:         int16(dest.X),
		Y:         int16(dest.Y),
		Speed:     speed,
		Direction: 8,
		Kind:      kind,
	})
}

func (t *TsubasaBehavior) Interrupt(a *arena.Arena, self *arena.TankActor, _ string, nowMS int64) {
	if t.ready != nil {
		a.EmitPacket(arena.EncodeInterrupt(uint32(self.ID), 386301))
		t.ready = nil
		removeBuffIDs(a, self, nowMS, 386311, 386312)
	}
	if t.dash != nil {
		pos := self.StopPosition(a, nowMS, false)
		self.Position = pos
		self.Motion = nil
		self.ForcedUntil.Set(nowMS)
		t.dash = nil
		emitTsubasaMove(a, self, pos, 0, 5)
		removeBuffIDs(a, self, nowMS, 386202, 386221, 386231)
	}
	self.SyncSpeed(a, nowMS)
}

func (t *TsubasaBehavior) OnControl(a *arena.Arena, self *arena.TankActor, _ *arena.TankActor, buff *arena.BuffInstance, nowMS int64) {
	if buff == nil {
		return
	}
	row := buffRow(t.cat, buff.TemplateID)
	eff := rowInt(row, "nEffectType", 0)
	mask := rowInt(row, "fEffectValB", 0)
	sealed := (t.ready != nil && (mask == 0 || (mask&4) != 0)) || (t.dash != nil && (mask == 0 || (mask&2) != 0))
	if eff == 30 || ((eff == 35 || eff == 66) && sealed) {
		t.Interrupt(a, self, "control", nowMS)
	}
}

func (t *TsubasaBehavior) Update(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	for t.eNextCharge.Active && t.eNextCharge.AtMS <= nowMS {
		t.eCount = min(2, t.eCount+1)
		if t.eCount < 2 {
			t.eNextCharge.Set(t.eNextCharge.AtMS + self.SkillCooldown(a, 6000, -1))
		} else {
			t.eNextCharge.Clear()
		}
		if !t.borrowed {
			t.syncESlot(self)
			t.emitCD(a, self, 1)
		}
	}
	kept := t.reflections[:0]
	for _, r := range t.reflections {
		if r.end.AtMS > nowMS && r.generation == self.Generation {
			kept = append(kept, r)
		}
	}
	t.reflections = kept
}

func (t *TsubasaBehavior) reflectReply(a *arena.Arena, self *arena.TankActor, dest geometry.Point, nowMS int64) {
	if len(t.reflections) == 0 {
		return
	}
	req := t.reflections[0]
	t.reflections = t.reflections[1:]
	start := self.PositionAt(nowMS)
	if !self.Alive || req.generation != self.Generation || req.end.AtMS < nowMS || start == dest {
		return
	}
	power := req.power
	if power == nil {
		power = pycompat.DecimalFromInt(0)
	}
	self.Shoot(a, dest, arena.ShootOptions{
		SkillTemplate: 386121,
		School:        combatmath.SchoolPhysical,
		Raw:           power,
		Start:         &start,
		Reflected:     true,
		ThroughWalls:  true,
	}, nowMS)
}

func (t *TsubasaBehavior) AbsorbProjectile(a *arena.Arena, self *arena.TankActor, proj *arena.FlightProjectile, start, end geometry.Point, prevMS, nowMS int64) bool {
	ver := self.BuffVersion(386111)
	if !self.HasBuff(386111, nowMS) || t.reflectUsed == ver || self.IsUntargetable(a, nowMS) {
		return false
	}
	hitFrac, hit := arena.ActorContact(start, end, self, prevMS, nowMS, geometry.TankContactRadius)
	if !hit {
		return false
	}
	if !proj.ThroughWalls {
		if wf, ok := a.Map.WallContact(start, end, 0, nil, true); ok && wf <= hitFrac {
			return false
		}
	}
	if proj.SkillTemplate != 352501 {
		if water := a.WaterWallRects(nowMS); len(water) > 0 {
			if wf, ok := geometry.RectContact(start, end, water, 0); ok && wf <= hitFrac {
				return false
			}
		}
	}
	t.reflectUsed = ver
	req := &tsubasaReflect{
		generation: self.Generation,
		power:      proj.AttackerAP,
		reflected:  proj.Reflected,
		version:    ver,
	}
	req.end.Set(nowMS + 2000)
	ownerID := self.ID
	a.Queue(nowMS, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(ownerID)
		if !ok {
			return
		}
		if cur.BuffVersion(386111) == req.version {
			cur.RemoveBuffByTemplate(ar, 386111, dueMS)
		}
		if req.reflected || !cur.Alive || cur.Generation != req.generation {
			return
		}
		t.reflections = append(t.reflections, req)
		if cur.Human {
			ar.EmitPacket(arena.Packet{MsgID: 1590, ViewerID: cur.ID})
			return
		}
		dest := cur.PositionAt(dueMS)
		if t.hasBotAim {
			dest = t.botAim
		}
		t.reflectReply(ar, cur, dest, dueMS)
	})
	return true
}

func (t *TsubasaBehavior) HandleInput(a *arena.Arena, self *arena.TankActor, msgID uint16, payload []byte, nowMS int64) bool {
	if msgID == protocol.MsgCBattleAttack {
		if t.borrowed && len(t.reflections) == 0 {
			return false
		}
		if len(payload) >= 12 && binary.LittleEndian.Uint32(payload[0:4]) == a.SceneID {
			x := int(int16(binary.LittleEndian.Uint16(payload[8:10])))
			y := int(int16(binary.LittleEndian.Uint16(payload[10:12])))
			t.reflectReply(a, self, geometry.Point{X: float64(x), Y: float64(y)}, nowMS)
		}
		return true
	}
	if msgID == protocol.MsgCBattleAim && len(payload) >= 8 {
		sceneID := binary.LittleEndian.Uint32(payload[0:4])
		x := int(int16(binary.LittleEndian.Uint16(payload[4:6])))
		y := int(int16(binary.LittleEndian.Uint16(payload[6:8])))
		if sceneID == a.SceneID {
			if !self.Human {
				t.botAim = geometry.Point{X: float64(x), Y: float64(y)}
				t.hasBotAim = true
			}
			if t.dash != nil {
				t.dash.dest = geometry.Point{X: float64(x), Y: float64(y)}
			}
		}
		return t.dash != nil
	}
	return false
}

func (t *TsubasaBehavior) pushTarget(a *arena.Arena, target *arena.TankActor, origin geometry.Point, dist, speed float64, nowMS int64) {
	if a.Finished() || !target.Alive || target.CCImmune(a, false, nowMS) {
		return
	}
	cur := target.PositionAt(nowMS)
	sp := target.PeekStopPosition(a, nowMS)
	pos := ptFromInt(sp)
	end := aimedPoint(origin, pos, geometry.Dist(origin, pos)+dist, true)
	if pos != cur {
		target.Position = sp
		target.Motion = nil
		if target.Behavior != nil {
			target.Behavior.Interrupt(a, target, "push", nowMS)
		}
		a.EmitPacket(arena.EncodeStopMove(a.SceneID, uint32(target.ID), int16(sp.X), int16(sp.Y)))
	}
	dur := target.SetMotion(a, pos, end, speed, 8, 1, nowMS)
	target.ForcedUntil.Set(nowMS + dur)
	if target.Motion != nil {
		emitTsubasaMove(a, target, intPoint(target.Motion.Dest), int16(speed), 1)
	}
}

func (t *TsubasaBehavior) hitTarget(a *arena.Arena, self, target *arena.TankActor, proj *arena.FlightProjectile, nowMS int64) {
	gen := proj.SourceGeneration
	if ctx, ok := proj.Context.(*tsubasaBasicCtx); ok && ctx.generation != 0 {
		gen = ctx.generation
	}
	current := self.Alive && self.Generation == gen
	out, _ := self.Damage(a, target, proj.Raw, arena.DamageOptions{
		School:           combatmath.SchoolPhysical,
		SkillID:          proj.SkillTemplate,
		Basic:            proj.Basic,
		BulletID:         proj.ID,
		Reflected:        proj.Reflected,
		AttackerAP:       proj.AttackerAP,
		SourceGeneration: proj.SourceGeneration,
		HasSourceGen:     true,
	}, nowMS)
	if proj.Basic {
		if current {
			t.addMP(a, self, 5, nowMS)
		}
		if ctx, ok := proj.Context.(*tsubasaBasicCtx); ok {
			ctx.visited[arena.ActorGenKey{ID: target.ID, Generation: target.Generation}] = true
			if ctx.count < 3 {
				pos := target.PositionAt(nowMS)
				var best *arena.TankActor
				bestD := math.Inf(1)
				for _, ac := range a.ActorsInOrder() {
					if !ac.Alive || ac.Camp == self.Camp || ac.IsUntargetable(a, nowMS) || ctx.visited[arena.ActorGenKey{ID: ac.ID, Generation: ac.Generation}] {
						continue
					}
					d := geometry.Dist(pos, ac.PositionAt(nowMS))
					if d <= 300 && a.TeamVisible(self, ac, nowMS) {
						if d < bestD || (d == bestD && (best == nil || ac.ID < best.ID)) {
							bestD = d
							best = ac
						}
					}
				}
				if best != nil {
					ctx.count++
					self.Shoot(a, best.PositionAt(nowMS), arena.ShootOptions{
						SkillTemplate:   386110,
						School:          combatmath.SchoolPhysical,
						Basic:           true,
						Raw:             decMulStr(a.DecCtx, proj.Raw, "0.5"),
						Start:           &pos,
						SpeedMultiplier: 1.5,
						Target:          best,
						Context:         ctx,
					}, nowMS)
				}
			}
		}
		return
	}
	switch proj.SkillTemplate {
	case 386121:
		t.pushTarget(a, target, proj.Start, 72, 240, nowMS)
	case 386301:
		if current {
			t.addMP(a, self, 25, nowMS)
		}
		t.pushTarget(a, target, proj.Start, 240, 720, nowMS)
	case 386401:
		applyBuffIDs(a, self, target, nowMS, 386402)
		t.pushTarget(a, target, proj.Start, 120, 480, nowMS)
		if current {
			if out.Applied && out.Result.HPLoss != nil && out.Result.HPLoss.Sign() > 0 {
				applyBuffIDs(a, self, self, nowMS, 386403)
			}
			pos := target.PositionAt(nowMS)
			caught := false
			self.Shoot(a, self.PositionAt(nowMS), arena.ShootOptions{
				SkillTemplate: 386411,
				School:        combatmath.SchoolPhysical,
				Raw:           pycompat.DecimalFromInt(0),
				Start:         &pos,
				Target:        self,
				Power:         proj.AttackerAP,
				ThroughWalls:  true,
				Context:       &caught,
			}, nowMS)
		}
	}
}

func (t *TsubasaBehavior) HandleFlight(a *arena.Arena, self *arena.TankActor, proj *arena.FlightProjectile, nowMS int64) bool {
	if proj.SkillTemplate == 386411 {
		if !self.Alive || self.Generation != proj.SourceGeneration {
			a.UnregisterProjectile(proj.ID)
			a.QueueSceneUpdate().ExpiredBullets = append(a.QueueSceneUpdate().ExpiredBullets, proj.ID)
			return true
		}
		start := proj.Pos
		dest := self.PositionAt(nowMS)
		dist := math.Max(1, geometry.Dist(start, dest))
		frac := math.Min(1.0, proj.Speed*float64(nowMS-proj.Previous.AtMS)/1000.0/dist)
		end := geometry.PointAt(start, dest, frac)
		if dest != proj.End {
			sp, dp := intPoint(start), intPoint(dest)
			a.EmitPacket(arena.EncodeRetarget(proj.ID, int16(sp.X), int16(sp.Y), int16(dp.X), int16(dp.Y)))
		}
		proj.Pos = end
		proj.End = dest
		waterFrac := 2.0
		hasWater := false
		if water := a.WaterWallRects(nowMS); len(water) > 0 {
			if wf, ok := geometry.RectContact(start, end, water, 0); ok {
				waterFrac = wf
				hasWater = true
			}
		}
		hitFrac, caught := geometry.CircleContact(start, end, self.PositionAt(proj.Previous.AtMS), dest, 48)
		if hasWater && (!caught || hitFrac >= waterFrac) {
			a.UnregisterProjectile(proj.ID)
			a.QueueSceneUpdate().ExpiredBullets = append(a.QueueSceneUpdate().ExpiredBullets, proj.ID)
			return true
		}
		if caught || nowMS >= proj.Finish.AtMS {
			a.UnregisterProjectile(proj.ID)
			a.QueueSceneUpdate().ExpiredBullets = append(a.QueueSceneUpdate().ExpiredBullets, proj.ID)
			if caught {
				if cPtr, ok := proj.Context.(*bool); ok && !*cPtr {
					*cPtr = true
					rem := max64(0, self.CooldownEnd(10)-nowMS)
					self.SetCooldown(10, 386401, nowMS+pycompat.Round(float64(rem)*0.75))
					pwr := proj.Power
					if pwr == nil {
						pwr = pycompat.DecimalFromInt(0)
					}
					self.AddBuffShield(a, 386413, decMulStr(a.DecCtx, pwr, "1.5"), self, 0, false, nowMS)
					t.addMP(a, self, 50, nowMS)
					applyBuffIDs(a, self, self, nowMS, 386111)
					t.emitCD(a, self, 10)
				}
			}
			return true
		}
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
	if proj.SkillTemplate == 386110 {
		tgt, ok := a.Actor(proj.TargetID)
		if !ok || !tgt.Alive || tgt.Generation != proj.TargetGeneration {
			a.UnregisterProjectile(proj.ID)
			a.QueueSceneUpdate().ExpiredBullets = append(a.QueueSceneUpdate().ExpiredBullets, proj.ID)
			return true
		}
		start := proj.Pos
		dest := tgt.PositionAt(nowMS)
		dist := math.Max(1, geometry.Dist(start, dest))
		frac := math.Min(1.0, proj.Speed*float64(nowMS-proj.Previous.AtMS)/1000.0/dist)
		end := geometry.PointAt(start, dest, frac)
		if dest != proj.End {
			sp, dp := intPoint(start), intPoint(dest)
			a.EmitPacket(arena.EncodeRetarget(proj.ID, int16(sp.X), int16(sp.Y), int16(dp.X), int16(dp.Y)))
		}
		proj.Pos = end
		proj.End = dest
		wallFrac, hasWall := a.Map.WallContact(start, end, 0, nil, true)
		if water := a.WaterWallRects(nowMS); len(water) > 0 {
			if wf, ok := geometry.RectContact(start, end, water, 0); ok && (!hasWall || wf < wallFrac) {
				wallFrac = wf
				hasWall = true
			}
		}
		var best *arena.TankActor
		bestF := math.Inf(1)
		ctx, _ := proj.Context.(*tsubasaBasicCtx)
		for _, ac := range a.ActorsInOrder() {
			if !ac.Alive || ac.Camp == self.Camp || ac.IsUntargetable(a, nowMS) {
				continue
			}
			if ctx != nil && ctx.visited[arena.ActorGenKey{ID: ac.ID, Generation: ac.Generation}] {
				continue
			}
			if f, ok := arena.ActorContact(start, end, ac, proj.Previous.AtMS, nowMS, 36.0); ok && (!hasWall || f < wallFrac) {
				if best == nil || f < bestF || (f == bestF && ac.ID < best.ID) {
					bestF = f
					best = ac
				}
			}
		}
		if best != nil {
			if self.ProjectileBlockedInArena(a, best, proj.Basic, nowMS) || a.CheckAbsorbed(self, proj, start, end, proj.Previous.AtMS, nowMS) {
				a.UnregisterProjectile(proj.ID)
				a.QueueSceneUpdate().ExpiredBullets = append(a.QueueSceneUpdate().ExpiredBullets, proj.ID)
				return true
			}
			a.UnregisterProjectile(proj.ID)
			a.QueueSceneUpdate().BlownBullets = append(a.QueueSceneUpdate().BlownBullets, proj.ID)
			t.hitTarget(a, self, best, proj, nowMS)
			return true
		}
		if hasWall || nowMS >= proj.Finish.AtMS {
			a.UnregisterProjectile(proj.ID)
			a.QueueSceneUpdate().ExpiredBullets = append(a.QueueSceneUpdate().ExpiredBullets, proj.ID)
			return true
		}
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
	switch proj.SkillTemplate {
	case 386100, 386121, 386301, 386401:
	default:
		return false
	}
	rad := 36.0
	if proj.SkillTemplate == 386301 {
		rad = 132.0
	}
	piercingStep(a, self, proj, nowMS, proj.SkillTemplate == 386301, rad, func(target *arena.TankActor) {
		t.hitTarget(a, self, target, proj, nowMS)
	})
	return true
}

func (t *TsubasaBehavior) Cast(a *arena.Arena, self *arena.TankActor, req arena.CastRequest, nowMS int64) bool {
	slot := req.Slot
	skillID, ok := tsubasaSlots[slot]
	if !ok || self.Blocked(a, "attack", nowMS) || self.SkillSealed(a, slot, nowMS) || nowMS < self.CooldownEnd(slot) {
		return false
	}
	start := ptFromInt(req.Start)
	dest := ptFromInt(req.Dest)
	if start == dest {
		return false
	}
	cost := map[int]int{0: 0, 1: 50, 2: 50, 10: 25}[slot]
	if self.MP < cost || (slot == 1 && t.eCount == 0) {
		return false
	}
	baseCD := map[int]int64{0: self.FireIntervalMS(a, nowMS), 1: 3000, 2: 30000, 10: 8000}[slot]
	self.SetCooldown(slot, skillID, nowMS+self.SkillCooldown(a, baseCD, slot))
	t.addMP(a, self, -cost, nowMS)
	power := self.CombatStat(a, "iAttack", nowMS)
	ownerID := self.ID
	switch slot {
	case 0:
		ctx := &tsubasaBasicCtx{visited: make(map[arena.ActorGenKey]bool), generation: self.Generation}
		self.Shoot(a, dest, arena.ShootOptions{
			SkillTemplate:   386100,
			School:          combatmath.SchoolPhysical,
			Basic:           true,
			Raw:             decMulStr(a.DecCtx, power, "1.5"),
			Start:           &start,
			SpeedMultiplier: 1.5,
			Context:         ctx,
		}, nowMS)
	case 10:
		self.Shoot(a, dest, arena.ShootOptions{
			SkillTemplate: 386401,
			School:        combatmath.SchoolPhysical,
			Raw:           decMulStr(a.DecCtx, power, "1.58"),
			Start:         &start,
			ThroughWalls:  true,
		}, nowMS)
	case 2:
		body := self.PrepareDisplacement(a, nowMS, false, false)
		self.Position = body
		self.Motion = nil
		cast := &tsubasaCast{slot: 2, dest: dest, power: power, generation: self.Generation}
		t.ready = cast
		applyBuffDur(a, self, self, 386311, 500, nowMS)
		applyBuffDur(a, self, self, 386312, 500, nowMS)
		emitSkillReadyScene(a, self, 386301, start, dest, 0)
		a.Queue(nowMS+500, func(ar *arena.Arena, dueMS int64) {
			cur, ok := ar.Actor(ownerID)
			if !ok || t.ready != cast || !cur.Alive || cur.Generation != cast.generation {
				return
			}
			t.ready = nil
			removeBuffIDs(ar, cur, dueMS, 386311, 386312)
			cur.SyncSpeed(ar, dueMS)
			curStart := cur.PositionAt(dueMS)
			cur.Shoot(ar, cast.dest, arena.ShootOptions{
				SkillTemplate: 386301,
				School:        combatmath.SchoolPhysical,
				Raw:           decMulStr(ar.DecCtx, cast.power, "2.94"),
				Start:         &curStart,
				ThroughWalls:  true,
			}, dueMS)
		})
	case 1:
		t.eCount--
		if !t.eNextCharge.Active {
			t.eNextCharge.Set(nowMS + self.SkillCooldown(a, 6000, -1))
		}
		t.syncESlot(self)
		intended := aimedPoint(start, dest, 300, true)
		body := ptFromInt(self.PrepareDisplacement(a, nowMS, false, false))
		dur := self.SetMotion(a, body, intended, 720, 8, 3, nowMS)
		cast := &tsubasaCast{slot: 1, dest: dest, power: power, generation: self.Generation}
		cast.previous.Set(nowMS)
		cast.finish.Set(nowMS + dur)
		t.dash = cast
		self.ForcedUntil.Set(nowMS + dur)
		applyBuffIDs(a, self, self, nowMS, 386111, 386232, 386202)
		applyBuffDur(a, self, self, 386221, dur+500, nowMS)
		if self.Motion != nil {
			emitTsubasaMove(a, self, intPoint(self.Motion.Dest), 720, 3)
		}
		emitSkillScene(a, self, 386201, start, dest, 0)
		t.stepDash(a, ownerID, cast, nowMS+min64(20, dur))
	}
	if a.ActiveCaster != self {
		t.emitCD(a, self, slot)
	}
	self.SyncSpeed(a, nowMS)
	return true
}

func (t *TsubasaBehavior) stepDash(a *arena.Arena, ownerID int, cast *tsubasaCast, atMS int64) {
	a.Queue(atMS, func(ar *arena.Arena, dueMS int64) {
		cur, ok := ar.Actor(ownerID)
		if !ok || t.dash != cast || !cur.Alive || cur.Generation != cast.generation {
			return
		}
		start := cur.PositionAt(cast.previous.AtMS)
		end := cur.PositionAt(dueMS)
		if !cast.bounced {
			var best *arena.TankActor
			bestF := math.Inf(1)
			for _, ac := range ar.ActorsInOrder() {
				if ac.ID == cur.ID || !ac.Alive || ac.IsNPC || ac.NPCTemplateID != 0 || ac.IsUntargetable(ar, dueMS) {
					continue
				}
				if f, ok := arena.ActorContact(start, end, ac, cast.previous.AtMS, dueMS, 36.0); ok {
					if best == nil || f < bestF || (f == bestF && ac.ID < best.ID) {
						bestF = f
						best = ac
					}
				}
			}
			if best != nil {
				cast.bounced = true
				if best.Camp != cur.Camp {
					applyBuffIDs(ar, cur, best, dueMS, 386211)
				}
				cur.RemoveBuffByTemplate(ar, 386202, dueMS)
				applyBuffIDs(ar, cur, cur, dueMS, 386231)
				bounce := cur.StopPositionAt(ar, dueMS, end, false)
				if bounce != intPoint(end) {
					ar.EmitPacket(arena.EncodeStopMove(ar.SceneID, uint32(cur.ID), int16(bounce.X), int16(bounce.Y)))
				}
				bPt := ptFromInt(bounce)
				dur := cur.SetMotion(ar, bPt, aimedPoint(bPt, cast.dest, 300, true), 720, 8, 3, dueMS)
				cast.finish.Set(dueMS + dur)
				if cur.Motion != nil {
					emitTsubasaMove(ar, cur, intPoint(cur.Motion.Dest), 720, 3)
				}
			}
		}
		if dueMS >= cast.finish.AtMS {
			body := cur.PrepareDisplacement(ar, dueMS, false, false)
			cur.Position = body
			cur.Motion = nil
			t.dash = nil
			cur.ForcedUntil.Set(dueMS)
			removeBuffIDs(ar, cur, dueMS, 386202, 386221, 386231)
			cur.SyncSpeed(ar, dueMS)
			return
		}
		cast.previous.Set(dueMS)
		t.stepDash(ar, ownerID, cast, min64(dueMS+20, cast.finish.AtMS))
	})
}
