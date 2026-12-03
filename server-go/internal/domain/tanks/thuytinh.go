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

var (
	thuyTinhSlots = map[int]int{0: 353100, 1: 353201, 2: 353301, 10: 353101}
	thuyTinhMarks = []int{353200, 353201, 353202, 353204}
	thuyTinhIce   = []int{353121, 353122, 353123, 353125}
)

type thuyWallBlock struct {
	id   uint32
	rect geometry.Rect
}

type thuyWaterWall struct {
	blocks []thuyWallBlock
	prop   uint32
	end    arena.Deadline
}

type thuyIceState struct {
	end        arena.Deadline
	generation int
}

type thuyReadyState struct {
	dest       geometry.Point
	power      *apd.Decimal
	generation int
}

// ThuyTinhBehavior ports server/domain/actions/thuytinh_actions.py (10000079) with WaterWallProvider.
type ThuyTinhBehavior struct {
	arena.BaseBehavior

	ice            *thuyIceState
	ready          *thuyReadyState
	waterWall      *thuyWaterWall
	passiveReadyAt arena.Deadline
	freezeConsumed map[int]int
	borrowed       bool
}

func newThuyTinhBehavior(_ *gamedata.Catalog) *ThuyTinhBehavior {
	return &ThuyTinhBehavior{
		freezeConsumed: make(map[int]int),
	}
}

func (t *ThuyTinhBehavior) HandlesSlot0Cast() bool { return true }

func (t *ThuyTinhBehavior) IsReady() bool { return t.ready != nil }

// SetBorrowedMode suppresses independent passive mark triggers when borrowed by Kakashi.
func (t *ThuyTinhBehavior) SetBorrowedMode(borrowed bool) {
	t.borrowed = borrowed
}

// WaterWallRects returns active 72x72 collision rects for ThuyTinh's temporary water wall.
func (t *ThuyTinhBehavior) WaterWallRects(nowMS int64) []geometry.Rect {
	if t.waterWall == nil || !t.waterWall.end.Active || t.waterWall.end.AtMS <= nowMS {
		return nil
	}
	rects := make([]geometry.Rect, len(t.waterWall.blocks))
	for i, b := range t.waterWall.blocks {
		rects[i] = b.rect
	}
	return rects
}

// CooldownPacket returns the active cooldown packet for slot, overriding slot 1
// with 353501 (end=0) while water-wall cancel is available.
func (t *ThuyTinhBehavior) CooldownPacket(_ *arena.Arena, self *arena.TankActor, slot int, nowMS int64) *arena.Packet {
	skill, ok := thuyTinhSlots[slot]
	if !ok {
		return nil
	}
	end := self.CooldownEnd(slot)
	if slot == 1 && t.waterWall != nil && self.HasBuff(353501, nowMS) {
		skill = 353501
		end = 0
	}
	pkt := arena.EncodeCooldown(uint32(skill), uint8(slot), -1, uint64(end), 0, uint32(self.ID))
	return &pkt
}

func (t *ThuyTinhBehavior) emitCD(a *arena.Arena, self *arena.TankActor, slot int, changed bool, nowMS int64) {
	cancel := slot == 1 && t.waterWall != nil && self.HasBuff(353501, nowMS)
	skill := thuyTinhSlots[slot]
	end := self.CooldownEnd(slot)
	if cancel {
		skill = 353501
		end = 0
	}
	emitCooldownSlot(a, self, skill, slot, -1, end, 0, changed)
}

func (t *ThuyTinhBehavior) OnSpawn(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	a.RegisterDeadline(&t.passiveReadyAt)
	self.ApplyBuff(a, arena.BuffSpec{TemplateID: 353111, SourceID: self.ID}, nowMS)
	t.emitCD(a, self, 1, true, nowMS)
}

func (t *ThuyTinhBehavior) Speed(_ *arena.Arena, _ *arena.TankActor, base float64, _ int64) float64 {
	if t.ready != nil || t.ice != nil {
		return 0
	}
	return base
}

func (t *ThuyTinhBehavior) Blocked(_ *arena.Arena, _ *arena.TankActor, _ string, _ int64) bool {
	return t.ready != nil
}

func (t *ThuyTinhBehavior) CCImmune(_ *arena.Arena, _ *arena.TankActor, _ bool, _ int64) bool {
	return t.ice != nil
}

func (t *ThuyTinhBehavior) RejectBuff(a *arena.Arena, self *arena.TankActor, spec arena.BuffSpec, _ int64) bool {
	if t.ice == nil {
		return false
	}
	if src, ok := a.Actor(spec.SourceID); ok && src.Camp != self.Camp {
		return true
	}
	return false
}

func (t *ThuyTinhBehavior) endIce(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	if t.ice == nil {
		return
	}
	t.ice = nil
	for _, tmpl := range thuyTinhIce {
		self.RemoveBuffByTemplate(a, tmpl, nowMS)
	}
	self.ApplyBuff(a, arena.BuffSpec{TemplateID: 353131, SourceID: self.ID}, nowMS)
	self.SyncSpeed(a, nowMS)
}

func (t *ThuyTinhBehavior) OnBeforeCommitHP(a *arena.Arena, self *arena.TankActor, hp *apd.Decimal, nowMS int64) (*apd.Decimal, bool) {
	if t.borrowed || self.HP == nil || self.HP.Sign() <= 0 || hp == nil {
		return nil, false
	}
	qNext := hp
	if a.Calc != nil {
		if q, err := a.Calc.Quantize(hp); err == nil {
			qNext = q
		}
	}
	if qNext.Sign() > 0 || t.ice != nil || (t.passiveReadyAt.Active && nowMS < t.passiveReadyAt.AtMS) {
		return nil, false
	}
	t.Interrupt(a, self, "ice", nowMS)
	self.Cleanse(a, nowMS)
	t.passiveReadyAt.Set(nowMS + 15000)
	ice := &thuyIceState{generation: self.Generation}
	ice.end.Set(nowMS + 2000)
	a.RegisterDeadline(&ice.end)
	t.ice = ice
	id := self.ID
	for idx := 1; idx <= 4; idx++ {
		step := idx
		a.Queue(nowMS+int64(idx)*500, func(ar *arena.Arena, dueMS int64) {
			cur, ok := ar.Actor(id)
			if !ok || t.ice != ice || !cur.Alive || cur.Generation != ice.generation {
				return
			}
			_, _ = cur.RestoreHP(ar, decMulStr(ar.DecCtx, cur.MaxHP, "0.0375"), cur, dueMS)
			if step == 4 {
				t.endIce(ar, cur, dueMS)
			}
		})
	}
	for _, tmpl := range thuyTinhIce {
		self.ApplyBuff(a, arena.BuffSpec{TemplateID: tmpl, SourceID: self.ID, DurationMS: 2000, HasDuration: true}, nowMS)
	}
	self.ApplyBuff(a, arena.BuffSpec{TemplateID: 353124, SourceID: self.ID, DurationMS: 15000, HasDuration: true}, nowMS)
	self.SyncSpeed(a, nowMS)
	return pycompat.DecimalFromInt(1), true
}

func (t *ThuyTinhBehavior) Interrupt(a *arena.Arena, self *arena.TankActor, _ string, nowMS int64) {
	if t.ready != nil {
		t.ready = nil
		a.EmitPacket(arena.EncodeInterrupt(uint32(self.ID), 353301))
	}
	if !self.Alive {
		t.endIce(a, self, nowMS)
	}
	self.SyncSpeed(a, nowMS)
}

func (t *ThuyTinhBehavior) Update(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	if t.ready != nil && self.SkillSealed(a, 2, nowMS) {
		t.Interrupt(a, self, "seal", nowMS)
	}
}

func (t *ThuyTinhBehavior) mark(a *arena.Arena, self, target *arena.TankActor, count int, nowMS int64) {
	if t.borrowed || !target.Alive || target.HasBuff(353403, nowMS) || (target.Behavior != nil && target.Behavior.RejectBuff(a, target, arena.BuffSpec{SourceID: self.ID, EffectType: 201}, nowMS)) {
		return
	}
	stage := 0
	for i, tmpl := range thuyTinhMarks {
		if target.HasBuff(tmpl, nowMS) {
			stage = i + 1
		}
	}
	for _, tmpl := range thuyTinhMarks {
		target.RemoveBuffByTemplate(a, tmpl, nowMS)
	}
	if stage+count < 5 {
		target.ApplyBuff(a, arena.BuffSpec{TemplateID: thuyTinhMarks[stage+count-1], SourceID: self.ID}, nowMS)
		return
	}
	for _, tmpl := range []int{353401, 353403, 353205} {
		target.ApplyBuff(a, arena.BuffSpec{TemplateID: tmpl, SourceID: self.ID}, nowMS)
	}
}

func (t *ThuyTinhBehavior) OnBulletHit(a *arena.Arena, self, target *arena.TankActor, proj *arena.FlightProjectile, _ arena.HitOutcome, nowMS int64) {
	if !t.borrowed && proj.SkillTemplate == 353100 {
		t.mark(a, self, target, 1, nowMS)
	}
}

func (t *ThuyTinhBehavior) removeWall(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	wall := t.waterWall
	t.waterWall = nil
	if wall == nil {
		return
	}
	for _, b := range wall.blocks {
		a.RemoveObject(b.id, true)
	}
	a.RemoveObject(wall.prop, false)
	self.RemoveBuffByTemplate(a, 353501, nowMS)
	t.emitCD(a, self, 1, true, nowMS)
	t.emitCD(a, self, 1, false, nowMS)
}

func (t *ThuyTinhBehavior) createWall(a *arena.Arena, self *arena.TankActor, start, center geometry.Point, power *apd.Decimal, nowMS int64) {
	length := geometry.Dist(start, center)
	if length == 0 {
		return
	}
	normalX, normalY := (center.X-start.X)/length, (center.Y-start.Y)/length
	axisX, axisY := -normalY, normalX

	raw := decMulStr(a.DecCtx, power, "2.21")
	for _, target := range a.ActorsInOrder() {
		if !target.Alive || target.Camp == self.Camp {
			continue
		}
		pos := target.PositionAt(nowMS)
		ox, oy := pos.X-center.X, pos.Y-center.Y
		alongAxis := math.Abs(ox*axisX + oy*axisY)
		alongNorm := math.Abs(ox*normalX + oy*normalY)
		if alongAxis <= 108.0 && alongNorm <= 36.0 {
			_, _ = self.Damage(a, target, raw, arena.DamageOptions{School: combatmath.SchoolEnergy}, nowMS)
			if a.Finished() {
				return
			}
			t.mark(a, self, target, 2, nowMS)
		}
	}

	type plannedBlock struct {
		pos  geometry.IntPoint
		rect geometry.Rect
	}
	var planned []plannedBlock
	var extraRects []geometry.Rect
	for idx := -4; idx <= 4; idx++ {
		cand := geometry.Point{
			X: center.X + axisX*float64(idx*72),
			Y: center.Y + axisY*float64(idx*72),
		}
		rInt := geometry.IntPoint{X: int(pycompat.Round(cand.X)), Y: int(pycompat.Round(cand.Y))}
		if a.Map.ClampTankPositionInt(rInt) == rInt {
			rect := geometry.Rect{
				Left: float64(rInt.X - 36), Top: float64(rInt.Y - 36),
				Right: float64(rInt.X + 36), Bottom: float64(rInt.Y + 36),
			}
			planned = append(planned, plannedBlock{pos: rInt, rect: rect})
			extraRects = append(extraRects, rect)
		}
	}

	propID := a.AddObject(353205, self.Camp, self.ID, intPoint(center))
	wall := &thuyWaterWall{prop: propID}
	wall.end.Set(nowMS + 4000)
	a.RegisterDeadline(&wall.end)
	t.waterWall = wall

	for _, blk := range planned {
		pushes := make(map[int]geometry.IntPoint)
		okBlock := true
		for _, target := range a.ActorsInOrder() {
			if !target.Alive {
				continue
			}
			cur := target.PositionAt(nowMS)
			if _, hit := geometry.RectContact(cur, cur, []geometry.Rect{blk.rect}, geometry.WalkBodyPadding); !hit {
				continue
			}
			if target.IsNPC || target.IsSummon || target.NPCTemplateID != 0 {
				okBlock = false
				break
			}
			var occupied []geometry.Point
			for _, other := range a.ActorsInOrder() {
				if !other.Alive || other.ID == target.ID {
					continue
				}
				if pushed, has := pushes[other.ID]; has {
					occupied = append(occupied, ptFromInt(pushed))
				} else {
					occupied = append(occupied, other.PositionAt(nowMS))
				}
			}
			dest, found := a.FreePositionWithExtra(cur, nowMS, extraRects, occupied)
			if !found {
				okBlock = false
				break
			}
			pushes[target.ID] = dest
		}
		if !okBlock {
			continue
		}
		for _, target := range a.ActorsInOrder() {
			if dest, has := pushes[target.ID]; has {
				target.Behavior.Interrupt(a, target, "water_push", nowMS)
				target.Position = dest
				target.Motion = nil
				target.ForcedUntil.Set(nowMS)
				a.QueueSceneUpdate().Moves = append(a.QueueSceneUpdate().Moves, arena.MoveEvent{
					Owner: uint32(target.ID), X: int16(dest.X), Y: int16(dest.Y), Speed: 0, Direction: 8, Kind: 5,
				})
			}
		}
		blockID := a.AddObjectWithType(arena.ObjectTypeWaterWall, 353201, self.Camp, self.ID, blk.pos)
		wall.blocks = append(wall.blocks, thuyWallBlock{id: blockID, rect: blk.rect})
	}

	waterRects := a.WaterWallRects(nowMS)
	for _, target := range a.ActorsInOrder() {
		if !target.Alive || target.Motion == nil || target.Motion.End.AtMS <= nowMS {
			continue
		}
		origin := target.PositionAt(nowMS)
		dest := target.Motion.Dest
		if target.Motion.Kind == 0 && (!target.ForcedUntil.Active || target.ForcedUntil.AtMS <= nowMS) {
			if _, hit := geometry.RectContact(origin, dest, waterRects, geometry.WalkBodyPadding); !hit {
				continue
			}
		}
		clipped := a.ClipMotion(origin, dest, nowMS)
		if ptFromInt(clipped) != dest {
			spd := math.Max(1, float64(pycompat.Round(geometry.Dist(origin, dest)*1000.0/float64(target.Motion.End.AtMS-nowMS))))
			kind := target.Motion.Kind
			body := target.PrepareDisplacement(a, nowMS, false, false)
			bodyPt := ptFromInt(body)
			clipped2 := a.ClipMotion(bodyPt, dest, nowMS)
			dur := target.SetMotion(a, bodyPt, ptFromInt(clipped2), spd, 8, kind, nowMS)
			if target.ForcedUntil.Active && nowMS+dur < target.ForcedUntil.AtMS {
				target.ForcedUntil.Set(nowMS + dur)
			}
			a.QueueSceneUpdate().Moves = append(a.QueueSceneUpdate().Moves, arena.MoveEvent{
				Owner: uint32(target.ID), X: int16(clipped2.X), Y: int16(clipped2.Y),
				Speed: int16(spd), Direction: 8, Kind: kind,
			})
		}
	}

	ownerID := self.ID
	a.Queue(nowMS+4000, func(ar *arena.Arena, dueMS int64) {
		if t.waterWall != wall {
			return
		}
		if cur, ok := ar.Actor(ownerID); ok {
			t.removeWall(ar, cur, dueMS)
		} else {
			for _, b := range wall.blocks {
				ar.RemoveObject(b.id, true)
			}
			ar.RemoveObject(wall.prop, false)
			t.waterWall = nil
		}
	})
	self.ApplyBuff(a, arena.BuffSpec{TemplateID: 353501, SourceID: self.ID}, nowMS)
	t.emitCD(a, self, 1, true, nowMS)
}

func (t *ThuyTinhBehavior) HandleFlight(a *arena.Arena, self *arena.TankActor, proj *arena.FlightProjectile, nowMS int64) bool {
	if proj.SkillTemplate != 353301 {
		return false
	}
	if nowMS < proj.Finish.AtMS {
		proj.Previous.Set(nowMS)
		ownerID := self.ID
		a.Queue(min64(nowMS+20, proj.Finish.AtMS), func(ar *arena.Arena, dueMS int64) {
			if cur, ok := ar.Actor(ownerID); ok {
				cur.FlightStep(ar, proj, dueMS)
			} else {
				ar.UnregisterProjectile(proj.ID)
			}
		})
		return true
	}
	a.UnregisterProjectile(proj.ID)
	a.QueueSceneUpdate().BlownBullets = append(a.QueueSceneUpdate().BlownBullets, proj.ID)
	areaID := a.AddObject(353301, self.Camp, self.ID, intPoint(proj.End))
	ownerID := self.ID
	var stepArea func(idx int) func(*arena.Arena, int64)
	stepArea = func(idx int) func(*arena.Arena, int64) {
		return func(ar *arena.Arena, dueMS int64) {
			cur, ok := ar.Actor(ownerID)
			if ok {
				dmg := decMulStr(ar.DecCtx, proj.Power, "0.81")
				for _, tgt := range ar.ActorsInOrder() {
					if tgt.Alive && tgt.Camp != cur.Camp && geometry.Dist(proj.End, tgt.PositionAt(dueMS)) <= 288.0 {
						_, _ = cur.Damage(ar, tgt, dmg, arena.DamageOptions{School: combatmath.SchoolEnergy, Periodic: true}, dueMS)
						t.mark(ar, cur, tgt, 1, dueMS)
						tgt.ApplyBuff(ar, arena.BuffSpec{TemplateID: 353304, SourceID: cur.ID}, dueMS)
					}
				}
				if cur.Alive && cur.Generation == proj.SourceGeneration && geometry.Dist(proj.End, cur.PositionAt(dueMS)) <= 288.0 {
					_, _ = cur.RestoreHP(ar, decMulStr(ar.DecCtx, proj.Power, "0.5"), cur, dueMS)
				}
			}
			if idx == 8 {
				ar.RemoveObject(areaID, false)
			} else {
				ar.Queue(dueMS+500, stepArea(idx+1))
			}
		}
	}
	a.Queue(nowMS+500, stepArea(1))
	return true
}

func (t *ThuyTinhBehavior) Cast(a *arena.Arena, self *arena.TankActor, req arena.CastRequest, nowMS int64) bool {
	skillID, ok := thuyTinhSlots[req.Slot]
	if !ok {
		return false
	}
	if self.Blocked(a, "attack", nowMS) || self.SkillSealed(a, req.Slot, nowMS) {
		return false
	}
	cancel := req.Slot == 1 && t.waterWall != nil && self.HasBuff(353501, nowMS)
	if !cancel && self.CooldownEnd(req.Slot) > nowMS {
		return false
	}
	start := ptFromInt(req.Start)
	dest := ptFromInt(req.Dest)
	if !cancel && (!a.Map.Inside(dest) || ((req.Slot == 0 || req.Slot == 1) && start == dest) || (req.Slot != 0 && geometry.Dist(start, dest) > 600.0)) {
		return false
	}
	if cancel {
		t.endIce(a, self, nowMS)
		a.QueueSceneUpdate().Skills = append(a.QueueSceneUpdate().Skills, arena.SkillEvent{
			Owner: uint32(self.ID), Target: uint32(self.ID), SkillID: 353501,
			SX: int16(start.X), SY: int16(start.Y), DX: int16(start.X), DY: int16(start.Y),
		})
		t.removeWall(a, self, nowMS)
		return true
	}

	power := self.CombatStat(a, "iEgAtk", nowMS)
	var cdMS int64
	switch req.Slot {
	case 0:
		cdMS = self.FireIntervalMS(a, nowMS)
	case 1:
		cdMS = self.SkillCooldown(a, 10000, 1)
	case 2:
		cdMS = self.SkillCooldown(a, 25000, 2)
	case 10:
		cdMS = self.SkillCooldown(a, 6000, 10)
	}
	self.SetCooldown(req.Slot, skillID, nowMS+cdMS)

	if req.Slot == 0 {
		self.Shoot(a, dest, arena.ShootOptions{
			SkillTemplate: 353100,
			School:        combatmath.SchoolEnergy,
			Basic:         true,
			Start:         &start,
			Raw:           power,
		}, nowMS)
		t.emitCD(a, self, 0, false, nowMS)
		return true
	}

	t.endIce(a, self, nowMS)
	var readyFlag uint8
	if req.Slot == 2 {
		readyFlag = 1
	}
	a.QueueSceneUpdate().Skills = append(a.QueueSceneUpdate().Skills, arena.SkillEvent{
		Owner: uint32(self.ID), SkillID: uint32(skillID),
		SX: int16(start.X), SY: int16(start.Y), DX: int16(dest.X), DY: int16(dest.Y), Ready: readyFlag,
	})

	switch req.Slot {
	case 10:
		baseDmg := decMulStr(a.DecCtx, power, "1.75")
		bonusBase := decMulStr(a.DecCtx, power, "2.25")
		for _, target := range a.ActorsInOrder() {
			if !target.Alive || target.Camp == self.Camp || geometry.Dist(dest, target.PositionAt(nowMS)) > 192.0 {
				continue
			}
			missing := decSub(a.DecCtx, target.MaxHP, target.HP)
			target.ApplyBuff(a, arena.BuffSpec{TemplateID: 353300, SourceID: self.ID}, nowMS)
			t.mark(a, self, target, 1, nowMS)
			ver := target.BuffVersion(353205)
			extra := target.HasBuff(353205, nowMS) && t.freezeConsumed[target.ID] != ver
			if extra {
				t.freezeConsumed[target.ID] = ver
			}
			_, _ = self.Damage(a, target, baseDmg, arena.DamageOptions{School: combatmath.SchoolEnergy}, nowMS)
			if extra {
				extraDmg := decAdd(a.DecCtx, bonusBase, decMulStr(a.DecCtx, missing, "0.15"))
				_, _ = self.Damage(a, target, extraDmg, arena.DamageOptions{School: combatmath.SchoolEnergy}, nowMS)
				target.ApplyBuff(a, arena.BuffSpec{TemplateID: 353601, SourceID: self.ID}, nowMS)
				self.SetCooldown(10, skillID, nowMS)
			}
		}
	case 1:
		t.createWall(a, self, start, dest, power, nowMS)
	case 2:
		self.PrepareDisplacement(a, nowMS, false, false)
		warnObj := a.AddObject(353801, self.Camp, self.ID, intPoint(dest))
		a.Queue(nowMS+50, func(ar *arena.Arena, _ int64) {
			ar.RemoveObject(warnObj, false)
		})
		cast := &thuyReadyState{dest: dest, power: power, generation: self.Generation}
		t.ready = cast
		ownerID := self.ID
		a.Queue(nowMS+50, func(ar *arena.Arena, dueMS int64) {
			cur, ok2 := ar.Actor(ownerID)
			if !ok2 || t.ready != cast || !cur.Alive || cur.SkillSealed(ar, 2, dueMS) {
				if ok2 && t.ready == cast {
					t.Interrupt(ar, cur, "ready", dueMS)
				}
				return
			}
			t.ready = nil
			cStart := cur.PositionAt(dueMS)
			cur.Shoot(ar, cast.dest, arena.ShootOptions{
				SkillTemplate: 353301,
				School:        combatmath.SchoolEnergy,
				Start:         &cStart,
				Raw:           pycompat.DecimalFromInt(0),
				Power:         cast.power,
				ThroughWalls:  true,
				FixedDest:     true,
			}, dueMS)
			cur.SyncSpeed(ar, dueMS)
		})
	}
	t.emitCD(a, self, req.Slot, false, nowMS)
	self.SyncSpeed(a, nowMS)
	return true
}
