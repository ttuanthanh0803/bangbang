package modes

import (
	"encoding/binary"
	"math"
	"sort"
	"strconv"

	"github.com/cockroachdb/apd/v3"

	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/combatmath"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/gamedata"
	"github.com/bangbang/server-go/internal/protocol"
	"github.com/bangbang/server-go/internal/pycompat"
)

// ModeSnapshotProvider allows live mode actors (BombCart, CowObject, TotemObject, Tornado,
// EnergyTower, ElectricTower, MineSpider) to emit their authoritative S1556 snapshot on spawn/reconnect.
type ModeSnapshotProvider interface {
	SnapshotPacket(a *arena.Arena, self *arena.TankActor, nowMS int64) (arena.Packet, bool)
}

// StaticModePackets returns S1556 packets for static map NPCs, living robos, active drops,
// and all live mode objective/hazard actors (BombCart, CowObject, TotemObject, Tornado, Towers, Spiders).
func StaticModePackets(a *arena.Arena, rt *PKRuntime, nowMS int64) []arena.Packet {
	pkts := StaticPackets(a, rt, nowMS)
	if a == nil {
		return pkts
	}
	seen := make(map[uint32]bool, len(pkts))
	for _, p := range pkts {
		if p.MsgID == protocol.MsgSBattleSpawnObj && len(p.Payload) >= 8 {
			id := binary.LittleEndian.Uint32(p.Payload[4:8])
			seen[id] = true
		}
	}
	for _, act := range a.ActorsInOrder() {
		if act == nil || seen[uint32(act.ID)] {
			continue
		}
		if sp, ok := act.Behavior.(ModeSnapshotProvider); ok {
			if pkt, emit := sp.SnapshotPacket(a, act, nowMS); emit {
				pkts = append(pkts, pkt)
				seen[uint32(act.ID)] = true
			}
		}
	}
	return pkts
}

// PortalLanding finds the nearest obstacle-free 24px landing cell around point
// matching map_portals.landing.
func PortalLanding(a *arena.Arena, actor *arena.TankActor, point geometry.IntPoint, nowMS int64) (geometry.IntPoint, bool) {
	if a == nil {
		return geometry.IntPoint{}, false
	}
	var water []geometry.Rect
	for _, act := range a.ActorsInOrder() {
		if wp, ok := act.Behavior.(arena.WaterWallProvider); ok {
			water = append(water, wp.WaterWallRects(nowMS)...)
		}
	}
	return portalLanding(a, actor, point, water, nowMS)
}

func encodeNoticePacket(text string) arena.Packet {
	raw := []byte(text)
	buf := make([]byte, 12+len(raw))
	binary.LittleEndian.PutUint32(buf[0:4], 0)
	binary.LittleEndian.PutUint32(buf[4:8], 3996)
	binary.LittleEndian.PutUint16(buf[8:10], 1)
	binary.LittleEndian.PutUint16(buf[10:12], uint16(len(raw)))
	copy(buf[12:], raw)
	return arena.Packet{MsgID: protocol.MsgSTip, Payload: buf}
}

func encodeSceneRemoved(sceneID uint32, id uint32) arena.Packet {
	return arena.EncodeSceneUpdate(arena.SceneUpdate{
		Removed: []uint32{id},
	})
}

func clearLOS(a *arena.Arena, start, end geometry.Point, nowMS int64) bool {
	if a == nil || a.Map == nil {
		return true
	}
	if _, hit := a.Map.WallContact(start, end, 0, nil, false); hit {
		return false
	}
	var water []geometry.Rect
	for _, act := range a.ActorsInOrder() {
		if wp, ok := act.Behavior.(arena.WaterWallProvider); ok {
			water = append(water, wp.WaterWallRects(nowMS)...)
		}
	}
	_, waterHit := geometry.RectContact(start, end, water, 0)
	return !waterHit
}

func hasBuffType(a *arena.Arena, actor *arena.TankActor, buffType int, nowMS int64) bool {
	if actor == nil || actor.Buffs == nil || a == nil || a.Catalog == nil {
		return false
	}
	for _, b := range actor.Buffs.Values() {
		if !b.End.Active || b.End.AtMS <= nowMS {
			continue
		}
		if row, err := a.Catalog.TableRowRef("BuffTemplate_table.xml", map[string]string{"nBuffId": strconv.Itoa(b.TemplateID)}); err == nil {
			if t, convErr := strconv.Atoi(row["iType"]); convErr == nil && t == buffType {
				return true
			}
		}
	}
	return false
}

func isModeTankEligible(a *arena.Arena, actor *arena.TankActor, nowMS int64) bool {
	return actor != nil &&
		actor.Alive &&
		!actor.IsNPC &&
		!actor.IsSummon &&
		!actor.IsUntargetable(a, nowMS) &&
		!hasBuffType(a, actor, 26, nowMS)
}

func actorDistance(p1, p2 geometry.Point) float64 {
	return math.Hypot(p2.X-p1.X, p2.Y-p1.Y)
}

// ============================================================================
// 1. BaseRobotBehavior (base_mode.py::BaseRobot)
// ============================================================================

// BaseRobotBehavior implements Base mode wave robots (single fixed-aim 1000165 shot,
// speed 217, 90px AoE explosion, 1.5x structure damage on base/map_turret).
type BaseRobotBehavior struct {
	*arena.RoboBehavior
}

// NewBaseRobotBehavior constructs a BaseRobotBehavior with Base mode stats.
func NewBaseRobotBehavior(templateID int, routePoint int) *BaseRobotBehavior {
	rb := arena.NewRoboBehavior(templateID)
	rb.ShotSkillID = 1000165
	rb.ShotIntervalMS = 2400
	rb.ShotSchool = combatmath.SchoolPhysical
	rb.ShotDamage = pycompat.MustDecimal("730.8")
	rb.FireRange = 650
	rb.InitialRoutePoint = routePoint
	rb.RoutePoint = routePoint
	rb.AutoAttack = false
	return &BaseRobotBehavior{RoboBehavior: rb}
}

// Update is a no-op because BaseRobot combat/patrol is driven by bots.Controller.
func (*BaseRobotBehavior) Update(*arena.Arena, *arena.TankActor, int64) {}

// Cast fires a single fixed-aim 1000165 projectile at speed 217 (no 3-shot burst).
func (b *BaseRobotBehavior) Cast(a *arena.Arena, self *arena.TankActor, req arena.CastRequest, nowMS int64) bool {
	if req.Slot != 0 || !self.Alive || self.Blocked(a, "attack", nowMS) {
		return false
	}
	cdSlot, ok := self.Cooldowns.Get(0)
	if ok && cdSlot.End.Active && cdSlot.End.AtMS > nowMS {
		return false
	}
	if b.NextShot.Active && !b.NextShot.Due(nowMS) {
		return false
	}
	start := self.PositionAt(nowMS)
	dest := geometry.Point{X: float64(pycompat.Round(float64(req.Dest.X))), Y: float64(pycompat.Round(float64(req.Dest.Y)))}
	if dest.X == start.X && dest.Y == start.Y {
		return false
	}
	if !ok {
		cdSlot = &arena.CooldownSlot{Slot: 0}
		self.Cooldowns.Set(0, cdSlot)
	}
	cdSlot.End.Set(nowMS + 2400)
	b.NextShot.Set(nowMS + 2400)

	const speed = 217.0
	dist := actorDistance(start, dest)
	dur := max64(1, pycompat.Round(dist*1000.0/speed))
	id := a.NewObjectID(arena.ObjectTypeBullet)
	proj := &arena.FlightProjectile{
		ID:               id,
		Kind:             "bullet",
		SkillTemplate:    1000165,
		OwnerID:          self.ID,
		SourceGeneration: self.Generation,
		Start:            start,
		End:              dest,
		Pos:              start,
		Speed:            speed,
		School:           combatmath.SchoolPhysical,
		Basic:            true,
		Raw:              pycompat.MustDecimal("730.8"),
		AttackerAP:       pycompat.MustDecimal("730.8"),
		ThroughWalls:     false,
		Tag:              "base_robot_shot",
	}
	proj.Begin.Set(nowMS)
	proj.Finish.Set(nowMS + dur)
	proj.Previous.Set(nowMS)
	a.RegisterProjectile(proj)
	a.EmitPacket(arena.EncodeSceneUpdate(arena.SceneUpdate{
		Fires: []arena.FireEvent{{
			BulletID:      id,
			Owner:         uint32(self.ID),
			SX:            int16(pycompat.Round(start.X)),
			SY:            int16(pycompat.Round(start.Y)),
			DX:            int16(pycompat.Round(dest.X)),
			DY:            int16(pycompat.Round(dest.Y)),
			Speed:         int16(speed),
			SkillTemplate: 1000165,
		}},
	}))
	stepMS := min64(20, dur)
	selfID := self.ID
	a.Queue(nowMS+stepMS, func(ar *arena.Arena, curMS int64) {
		if actor, ok := ar.Actor(selfID); ok {
			actor.FlightStep(ar, proj, curMS)
		}
	})
	return true
}

// HandleFlight implements BaseRobot._flight: 90px AoE explosion with 1.5x damage on base/map_turret.
func (b *BaseRobotBehavior) HandleFlight(a *arena.Arena, self *arena.TankActor, proj *arena.FlightProjectile, nowMS int64) bool {
	if proj == nil || proj.Tag != "base_robot_shot" {
		return false
	}
	span := float64(proj.Finish.AtMS - proj.Begin.AtMS)
	if span <= 0 {
		span = 1
	}
	start := geometry.PointAt(proj.Start, proj.End, float64(proj.Previous.AtMS-proj.Begin.AtMS)/span)
	end := geometry.PointAt(proj.Start, proj.End, math.Min(1.0, float64(nowMS-proj.Begin.AtMS)/span))

	var targets []*arena.TankActor
	for _, cand := range a.ActorsInOrder() {
		if cand.Alive && cand.Camp != self.Camp && !cand.IsUntargetable(a, nowMS) {
			targets = append(targets, cand)
		}
	}
	var hitFrac *float64
	var hitTarget *arena.TankActor
	for _, cand := range targets {
		if h, ok := arena.ActorContact(start, end, cand, proj.Previous.AtMS, nowMS, geometry.TankContactRadius); ok {
			if hitFrac == nil || h < *hitFrac || (h == *hitFrac && cand.ID < hitTarget.ID) {
				v := h
				hitFrac = &v
				hitTarget = cand
			}
		}
	}
	var wallFrac *float64
	if a.Map != nil {
		if wf, hit := a.Map.WallContact(start, end, 0, nil, false); hit {
			wallFrac = &wf
		}
	}
	contact := hitFrac != nil && (wallFrac == nil || *hitFrac <= *wallFrac)
	if contact && self.ProjectileBlockedInArena(a, hitTarget, proj.Basic, nowMS) {
		a.UnregisterProjectile(proj.ID)
		a.EmitPacket(arena.EncodeSceneUpdate(arena.SceneUpdate{
			ExpiredBullets: []uint32{proj.ID},
		}))
		return true
	}
	if contact || wallFrac != nil || nowMS >= proj.Finish.AtMS {
		frac := 1.0
		if contact {
			frac = *hitFrac
		} else if wallFrac != nil {
			frac = *wallFrac
		}
		pos := geometry.PointAt(start, end, frac)
		var water []geometry.Rect
		for _, act := range a.ActorsInOrder() {
			if wp, ok := act.Behavior.(arena.WaterWallProvider); ok {
				water = append(water, wp.WaterWallRects(nowMS)...)
			}
		}
		mult15 := pycompat.MustDecimal("1.5")
		for _, t := range targets {
			if !t.IsAreaTargetable(a, nowMS) {
				continue
			}
			tPos := t.PositionAt(nowMS)
			if actorDistance(pos, tPos) > 90 {
				continue
			}
			var exclude []geometry.Rect
			if t.IsMapObject {
				if mp, ok := t.Behavior.(arena.MapActorRect); ok {
					if r, has := mp.CollisionRect(); has {
						exclude = []geometry.Rect{r}
					}
				}
			}
			if a.Map != nil {
				if _, wHit := a.Map.WallContact(pos, tPos, 0, exclude, false); wHit {
					continue
				}
			}
			if _, wtrHit := geometry.RectContact(pos, tPos, water, 0); wtrHit {
				continue
			}
			raw := proj.Raw
			if t.IsBase || t.IsMapTurret {
				scaled := new(apd.Decimal)
				_ = a.DecCtx.Mul(scaled, raw, mult15)
				raw = scaled
			}
			self.Damage(a, t, raw, arena.DamageOptions{
				School:           combatmath.SchoolPhysical,
				Basic:            true,
				SourceGeneration: proj.SourceGeneration,
				AttackerAP:       proj.Raw,
			}, nowMS)
		}
		a.UnregisterProjectile(proj.ID)
		a.EmitPacket(arena.EncodeSceneUpdate(arena.SceneUpdate{
			BlownBullets: []uint32{proj.ID},
		}))
		return true
	}
	proj.Previous.Set(nowMS)
	nextMS := min64(nowMS+20, proj.Finish.AtMS)
	selfID := self.ID
	a.Queue(nextMS, func(ar *arena.Arena, curMS int64) {
		if actor, ok := ar.Actor(selfID); ok {
			actor.FlightStep(ar, proj, curMS)
		}
	})
	return true
}

// ============================================================================
// 2. BombCartBehavior (escort_mode.py::BombCart)
// ============================================================================

// BombCartBehavior implements Map 70 Escort BombCart as a live arena.TankBehavior.
type BombCartBehavior struct {
	arena.BaseBehavior
	State      *BombCartState
	Herders    []int
	HerderBuff int
	CartBuffs  map[int]bool
}

// NewBombCartBehavior constructs a BombCartBehavior wrapping BombCartState.
func NewBombCartBehavior(st *BombCartState) *BombCartBehavior {
	return &BombCartBehavior{
		State:     st,
		CartBuffs: make(map[int]bool),
	}
}

// SnapshotPacket builds S1556 for the BombCart.
func (b *BombCartBehavior) SnapshotPacket(a *arena.Arena, self *arena.TankActor, nowMS int64) (arena.Packet, bool) {
	if b.State == nil || !self.Alive {
		return arena.Packet{}, false
	}
	pos := b.State.PositionAt(nowMS)
	hpCeil, _ := a.DecCtx.CeilInt64(self.HP)
	return arena.EncodeSpawnObject(
		a.SceneID,
		uint32(self.ID),
		BombCartTemplate,
		int16(pos.X),
		int16(pos.Y),
		int32(hpCeil),
		uint8(self.Camp),
		int32(BombCartMaxHP),
		0,
	), true
}

// OnSpawn emits S1556 for the BombCart.
func (b *BombCartBehavior) OnSpawn(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	if pkt, ok := b.SnapshotPacket(a, self, nowMS); ok {
		a.EmitPacket(pkt)
	}
}

// CCImmune returns true for BombCart.
func (*BombCartBehavior) CCImmune(*arena.Arena, *arena.TankActor, bool, int64) bool { return true }

// RejectBuff rejects allied buffs on BombCart unless self-applied.
func (*BombCartBehavior) RejectBuff(a *arena.Arena, self *arena.TankActor, spec arena.BuffSpec, _ int64) bool {
	if spec.SourceID == self.ID {
		return false
	}
	if src, ok := a.Actor(spec.SourceID); ok {
		return src.Camp == self.Camp
	}
	return false
}

// CommitHP handles BombCart destruction and route reset.
func (b *BombCartBehavior) CommitHP(a *arena.Arena, self *arena.TankActor, beforeHP, nextHP *apd.Decimal, src *arena.TankActor, nowMS int64) {
	if b.State == nil || !b.State.Alive || nextHP == nil || nextHP.Sign() > 0 {
		return
	}
	b.destroyAndScheduleRespawn(a, self, nowMS)
}

func (b *BombCartBehavior) destroyAndScheduleRespawn(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	for _, hid := range b.Herders {
		if h, ok := a.Actor(hid); ok && h.Alive {
			h.RemoveBuffByTemplate(a, b.HerderBuff, nowMS)
		}
	}
	b.Herders = nil
	b.HerderBuff = 0
	b.CartBuffs = make(map[int]bool)
	b.State.Alive = false
	b.State.HP = 0
	b.State.CartSpeed = 0
	b.State.Position = b.State.RespawnPoint()
	b.State.RouteIndex = b.State.RespawnRouteIndex()
	b.State.Moving = false
	b.State.MotionStartAt.Clear()
	b.State.MotionEndAt.Clear()
	b.State.RespawnAt.Set(nowMS + 10000)
	self.Alive = false
	self.HP = pycompat.DecimalFromInt(0)
	self.Position = b.State.Position
	self.Motion = nil
	a.EmitPacket(encodeSceneRemoved(a.SceneID, uint32(self.ID)))
}

// ShiftDeadlines is a no-op because BombCartState deadlines are registered on a.Deadlines via EscortState.RegisterDeadlines.
func (b *BombCartBehavior) ShiftDeadlines(deltaMS int64) {}

// Advance advances BombCart movement, herder/cart buffs, and emits S1553/S1554/S1556.
func (b *BombCartBehavior) Advance(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	c := b.State
	if c == nil {
		return
	}
	if !c.Alive {
		if c.RespawnAt.Active && c.RespawnAt.Due(nowMS) {
			c.Alive = true
			c.HP = BombCartMaxHP
			c.RespawnAt.Clear()
			c.Position = c.RespawnPoint()
			c.RouteIndex = c.RespawnRouteIndex()
			c.Moving = false
			c.MotionStartAt.Clear()
			c.MotionEndAt.Clear()
			self.Alive = true
			self.Generation++
			self.HP = pycompat.DecimalFromInt(BombCartMaxHP)
			self.MaxHP = pycompat.DecimalFromInt(BombCartMaxHP)
			self.Position = c.Position
			self.Motion = nil
			b.OnSpawn(a, self, nowMS)
		}
		return
	}
	if c.Moving && c.MotionEndAt.Due(nowMS) {
		c.Position = c.MotionDest
		c.Moving = false
		c.MotionStartAt.Clear()
		c.MotionEndAt.Clear()
		c.RouteIndex++
		if c.RouteIndex >= 2 {
			c.CheckpointReached = true
		}
		self.Position = c.Position
		self.Motion = nil
	}
	if c.RouteIndex >= len(c.Route) {
		return
	}
	pos := c.PositionAt(nowMS)
	var friends []*arena.TankActor
	opponents := 0
	for _, act := range a.ActorsInOrder() {
		if !isModeTankEligible(a, act, nowMS) {
			continue
		}
		if actorDistance(geometry.Point{X: float64(pos.X), Y: float64(pos.Y)}, act.PositionAt(nowMS)) <= EscortRadius {
			if act.Camp == self.Camp {
				friends = append(friends, act)
			} else {
				opponents++
			}
		}
	}
	contested := opponents > 0 && opponents >= len(friends)
	speed := 0
	if len(friends) > opponents {
		idx := len(friends)
		if idx > 5 {
			idx = 5
		}
		speed = EscortSpeeds[idx]
	}
	if speed != c.CartSpeed {
		c.CartSpeed = speed
		if c.Moving {
			c.Position = c.PositionAt(nowMS)
			c.Moving = false
			c.MotionStartAt.Clear()
			c.MotionEndAt.Clear()
			self.Position = c.Position
			self.Motion = nil
			a.EmitPacket(arena.EncodeStopMove(a.SceneID, uint32(self.ID), int16(c.Position.X), int16(c.Position.Y)))
		}
	}
	b.syncEffects(a, self, friends, contested, nowMS)
	if speed == 0 || c.Moving {
		return
	}
	start := c.PositionAt(nowMS)
	dest := c.Route[c.RouteIndex]
	c.CartSpeed = speed
	dist := math.Hypot(float64(dest.X-start.X), float64(dest.Y-start.Y))
	dur := max64(1, pycompat.Round(dist*1000.0/float64(speed)))
	c.Moving = true
	c.MotionStart = start
	c.MotionDest = dest
	c.MotionStartAt.Set(nowMS)
	c.MotionEndAt.Set(nowMS + dur)
	var mBegin, mEnd arena.Deadline
	mBegin.Set(nowMS)
	mEnd.Set(nowMS + dur)
	self.Motion = &arena.MotionState{
		Start: geometry.Point{X: float64(start.X), Y: float64(start.Y)},
		Dest:  geometry.Point{X: float64(dest.X), Y: float64(dest.Y)},
		Speed: float64(speed),
		Kind:  3,
		Begin: mBegin,
		End:   mEnd,
	}
	a.EmitPacket(arena.EncodeSceneUpdate(arena.SceneUpdate{
		Moves: []arena.MoveEvent{{
			Owner: uint32(self.ID),
			X:     int16(dest.X),
			Y:     int16(dest.Y),
			Speed: int16(speed),
			Kind:  3,
		}},
	}))
}

func (b *BombCartBehavior) syncEffects(a *arena.Arena, self *arena.TankActor, herders []*arena.TankActor, contested bool, nowMS int64) {
	count := len(herders)
	if count > 5 {
		count = 5
	}
	ids := make(map[int]bool, len(herders))
	for _, h := range herders {
		ids[h.ID] = true
	}
	buff := 0
	if count > 0 {
		buff = 7000000 + count*10 + 1
	}
	for _, hid := range b.Herders {
		if !ids[hid] || buff != b.HerderBuff {
			if h, ok := a.Actor(hid); ok && b.HerderBuff > 0 {
				h.RemoveBuffByTemplate(a, b.HerderBuff, nowMS)
			}
		}
	}
	if buff > 0 {
		for _, h := range herders {
			if !h.HasBuff(buff, nowMS) {
				h.ApplyBuff(a, arena.BuffSpec{
					TemplateID:  buff,
					SourceID:    self.ID,
					DurationMS:  -1,
					HasDuration: true,
					Stacks:      1,
					HasStacks:   true,
				}, nowMS)
			}
		}
	}
	newHerders := make([]int, 0, len(ids))
	for id := range ids {
		newHerders = append(newHerders, id)
	}
	sort.SliceStable(newHerders, func(i, j int) bool { return newHerders[i] < newHerders[j] })
	b.Herders = newHerders
	b.HerderBuff = buff

	desired := make(map[int]bool)
	if count > 0 {
		desired[7000000+count*10+3] = true
	}
	if count > 0 && !contested {
		desired[7000000+count*10+2] = true
		desired[7000000+count*10+4] = true
	} else if contested {
		desired[7000056] = true
	} else {
		desired[7000055] = true
	}
	var toRemove []int
	for tpl := range b.CartBuffs {
		if !desired[tpl] {
			toRemove = append(toRemove, tpl)
		}
	}
	sort.SliceStable(toRemove, func(i, j int) bool { return toRemove[i] < toRemove[j] })
	for _, tpl := range toRemove {
		self.RemoveBuffByTemplate(a, tpl, nowMS)
	}
	var toAdd []int
	for tpl := range desired {
		toAdd = append(toAdd, tpl)
	}
	sort.SliceStable(toAdd, func(i, j int) bool { return toAdd[i] < toAdd[j] })
	for _, tpl := range toAdd {
		if !self.HasBuff(tpl, nowMS) {
			self.ApplyBuff(a, arena.BuffSpec{
				TemplateID:  tpl,
				SourceID:    self.ID,
				DurationMS:  -1,
				HasDuration: true,
				Stacks:      1,
				HasStacks:   true,
			}, nowMS)
		}
	}
	b.CartBuffs = desired
}

// ============================================================================
// 3. CowObjectBehavior (cow_objectives.py::CowObject)
// ============================================================================

// CowObjectBehavior implements Map 20/36 Cows and Barns as a live arena.TankBehavior.
type CowObjectBehavior struct {
	arena.BaseBehavior
	State    *CowObjective
	Template int
	Herders  []int
}

// NewCowObjectBehavior constructs a CowObjectBehavior wrapping CowObjective.
func NewCowObjectBehavior(st *CowObjective, template int) *CowObjectBehavior {
	return &CowObjectBehavior{State: st, Template: template}
}

func cowPositionAt(cow *CowObjective, nowMS int64) geometry.IntPoint {
	if cow == nil {
		return geometry.IntPoint{}
	}
	if !cow.Moving || nowMS <= cow.MotionStartAt.AtMS {
		return cow.Position
	}
	if nowMS >= cow.MotionEndAt.AtMS || cow.MotionEndAt.AtMS <= cow.MotionStartAt.AtMS {
		return cow.MotionDest
	}
	frac := float64(nowMS-cow.MotionStartAt.AtMS) / float64(cow.MotionEndAt.AtMS-cow.MotionStartAt.AtMS)
	return geometry.IntPoint{
		X: int(pycompat.Round(float64(cow.MotionStart.X) + float64(cow.MotionDest.X-cow.MotionStart.X)*frac)),
		Y: int(pycompat.Round(float64(cow.MotionStart.Y) + float64(cow.MotionDest.Y-cow.MotionStart.Y)*frac)),
	}
}

// SnapshotPacket builds S1556 with native -1 HP sentinel.
func (c *CowObjectBehavior) SnapshotPacket(a *arena.Arena, self *arena.TankActor, nowMS int64) (arena.Packet, bool) {
	if c.State == nil || (!c.State.Alive && len(c.State.Route) > 0) {
		return arena.Packet{}, false
	}
	pos := cowPositionAt(c.State, nowMS)
	return arena.EncodeSpawnObject(
		a.SceneID,
		uint32(self.ID),
		uint32(c.Template),
		int16(pos.X),
		int16(pos.Y),
		-1,
		uint8(self.Camp),
		-1,
		0,
	), true
}

// OnSpawn emits S1556 for the CowObject/Barn.
func (c *CowObjectBehavior) OnSpawn(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	if pkt, ok := c.SnapshotPacket(a, self, nowMS); ok {
		a.EmitPacket(pkt)
	}
}

func (*CowObjectBehavior) CCImmune(*arena.Arena, *arena.TankActor, bool, int64) bool { return true }
func (*CowObjectBehavior) DamageImmune(*arena.Arena, *arena.TankActor, *arena.TankActor, arena.DamageOptions, int64) bool {
	return true
}
func (*CowObjectBehavior) IsUntargetable(*arena.Arena, *arena.TankActor, int64) bool { return true }
func (*CowObjectBehavior) RejectBuff(_ *arena.Arena, self *arena.TankActor, spec arena.BuffSpec, _ int64) bool {
	return !(spec.SourceID == self.ID && spec.TemplateID == 50315)
}

// ShiftDeadlines shifts CowObjective deadlines on pause/resume.
func (c *CowObjectBehavior) ShiftDeadlines(deltaMS int64) {
	if c.State == nil || deltaMS == 0 {
		return
	}
	c.State.RespawnAt.Shift(deltaMS)
	c.State.MotionStartAt.Shift(deltaMS)
	c.State.MotionEndAt.Shift(deltaMS)
}

// Advance advances CowObject herding, speed changes, buffs (50313/50315), and barn scoring.
func (c *CowObjectBehavior) Advance(a *arena.Arena, self *arena.TankActor, pk *PKState, nowMS int64) bool {
	cow := c.State
	if cow == nil || len(cow.Route) == 0 {
		return false
	}
	if !cow.Alive {
		if cow.RespawnAt.Active && cow.RespawnAt.Due(nowMS) {
			cow.Alive = true
			cow.RespawnAt.Clear()
			cow.Position = cow.Spawn
			cow.RouteIndex = 1
			cow.Moving = false
			cow.MotionStartAt.Clear()
			cow.MotionEndAt.Clear()
			self.Alive = true
			self.Generation++
			self.HP = pycompat.DecimalFromInt(1)
			self.Position = cow.Spawn
			self.Motion = nil
			c.OnSpawn(a, self, nowMS)
		}
		return false
	}
	if cow.Moving && cow.MotionEndAt.Due(nowMS) {
		cow.Position = cow.MotionDest
		cow.Moving = false
		cow.MotionStartAt.Clear()
		cow.MotionEndAt.Clear()
		cow.RouteIndex++
		self.Position = cow.Position
		self.Motion = nil
		if cow.RouteIndex == len(cow.Route) {
			c.syncHerders(a, self, nil, nowMS)
			self.RemoveBuffByTemplate(a, 50315, nowMS)
			cow.Alive = false
			cow.CowSpeed = 0
			cow.RespawnAt.Set(nowMS + 3000)
			self.Alive = false
			self.HP = pycompat.DecimalFromInt(0)
			a.EmitPacket(encodeSceneRemoved(a.SceneID, uint32(self.ID)))
			if pk != nil {
				pk.Scores[cow.BarnCamp]++
				for _, p := range pk.ScorePackets(a) {
					a.EmitPacket(p)
				}
				if pk.Scores[cow.BarnCamp] >= 25 {
					pk.Winner = cow.BarnCamp
					return true
				}
			}
			return false
		}
	}
	pos := cowPositionAt(cow, nowMS)
	var herders []*arena.TankActor
	for _, act := range a.ActorsInOrder() {
		if !isModeTankEligible(a, act, nowMS) || act.Camp == self.Camp {
			continue
		}
		if actorDistance(geometry.Point{X: float64(pos.X), Y: float64(pos.Y)}, act.PositionAt(nowMS)) <= 240.0 {
			herders = append(herders, act)
		}
	}
	c.syncHerders(a, self, herders, nowMS)
	speed := 0
	if len(herders) > 0 {
		speed = 100 + 12*(len(herders)-1)
	}
	if speed == 0 {
		if cow.Moving {
			cow.Position = cowPositionAt(cow, nowMS)
			cow.Moving = false
			cow.MotionStartAt.Clear()
			cow.MotionEndAt.Clear()
			self.Position = cow.Position
			self.Motion = nil
			a.EmitPacket(arena.EncodeStopMove(a.SceneID, uint32(self.ID), int16(cow.Position.X), int16(cow.Position.Y)))
		}
		cow.CowSpeed = 0
		self.RemoveBuffByTemplate(a, 50315, nowMS)
		return false
	}
	if cow.Moving && speed == cow.CowSpeed {
		return false
	}
	if cow.Moving {
		cow.Position = cowPositionAt(cow, nowMS)
		cow.Moving = false
		cow.MotionStartAt.Clear()
		cow.MotionEndAt.Clear()
		self.Position = cow.Position
		self.Motion = nil
		a.EmitPacket(arena.EncodeStopMove(a.SceneID, uint32(self.ID), int16(cow.Position.X), int16(cow.Position.Y)))
	}
	start := cowPositionAt(cow, nowMS)
	dest := cow.Route[cow.RouteIndex]
	cow.CowSpeed = speed
	dist := math.Hypot(float64(dest.X-start.X), float64(dest.Y-start.Y))
	dur := max64(1, pycompat.Round(dist*1000.0/float64(speed)))
	cow.Moving = true
	cow.MotionStart = start
	cow.MotionDest = dest
	cow.MotionStartAt.Set(nowMS)
	cow.MotionEndAt.Set(nowMS + dur)
	var mBegin, mEnd arena.Deadline
	mBegin.Set(nowMS)
	mEnd.Set(nowMS + dur)
	self.Motion = &arena.MotionState{
		Start: geometry.Point{X: float64(start.X), Y: float64(start.Y)},
		Dest:  geometry.Point{X: float64(dest.X), Y: float64(dest.Y)},
		Speed: float64(speed),
		Kind:  3,
		Begin: mBegin,
		End:   mEnd,
	}
	if !self.HasBuff(50315, nowMS) {
		self.ApplyBuff(a, arena.BuffSpec{
			TemplateID:  50315,
			SourceID:    self.ID,
			DurationMS:  -1,
			HasDuration: true,
			Stacks:      1,
			HasStacks:   true,
		}, nowMS)
	}
	a.EmitPacket(arena.EncodeSceneUpdate(arena.SceneUpdate{
		Moves: []arena.MoveEvent{{
			Owner: uint32(self.ID),
			X:     int16(dest.X),
			Y:     int16(dest.Y),
			Speed: int16(speed),
			Kind:  3,
		}},
	}))
	return false
}

func (c *CowObjectBehavior) syncHerders(a *arena.Arena, self *arena.TankActor, herders []*arena.TankActor, nowMS int64) {
	ids := make(map[int]bool, len(herders))
	for _, h := range herders {
		ids[h.ID] = true
	}
	for _, hid := range c.Herders {
		if !ids[hid] {
			if h, ok := a.Actor(hid); ok {
				h.RemoveBuffByTemplate(a, 50313, nowMS)
			}
		}
	}
	for _, h := range herders {
		if !h.HasBuff(50313, nowMS) {
			h.ApplyBuff(a, arena.BuffSpec{
				TemplateID:  50313,
				SourceID:    self.ID,
				DurationMS:  -1,
				HasDuration: true,
				Stacks:      1,
				HasStacks:   true,
			}, nowMS)
		}
	}
	newHerders := make([]int, 0, len(ids))
	for id := range ids {
		newHerders = append(newHerders, id)
	}
	sort.SliceStable(newHerders, func(i, j int) bool { return newHerders[i] < newHerders[j] })
	c.Herders = newHerders
}

// ============================================================================
// 4. MineSpiderBehavior (maya_map.py::MineSpider)
// ============================================================================

// MineSpiderBehavior implements Map 1 Maya spider-nest MineSpider.
type MineSpiderBehavior struct {
	*arena.RoboBehavior
	Activated bool
	NestPoint geometry.IntPoint
}

// NewMineSpiderBehavior constructs a dormant MineSpiderBehavior.
func NewMineSpiderBehavior(templateID int, nestPoint geometry.IntPoint) *MineSpiderBehavior {
	rb := arena.NewRoboBehavior(templateID)
	rb.ShotIntervalMS = 1000
	rb.ShotSchool = combatmath.SchoolPhysical
	rb.ShotDamage = pycompat.DecimalFromInt(500)
	rb.FireRange = 100
	return &MineSpiderBehavior{
		RoboBehavior: rb,
		NestPoint:    nestPoint,
	}
}

// SnapshotPacket builds S1556 only when activated and alive.
func (m *MineSpiderBehavior) SnapshotPacket(a *arena.Arena, self *arena.TankActor, nowMS int64) (arena.Packet, bool) {
	if !m.Activated || !self.Alive {
		return arena.Packet{}, false
	}
	pos := self.PositionAt(nowMS)
	hpCeil, _ := a.DecCtx.CeilInt64(self.HP)
	maxCeil, _ := a.DecCtx.CeilInt64(self.MaxHP)
	return arena.EncodeSpawnObject(
		a.SceneID,
		uint32(self.ID),
		uint32(m.TemplateID),
		int16(pycompat.Round(pos.X)),
		int16(pycompat.Round(pos.Y)),
		int32(hpCeil),
		uint8(self.Camp),
		int32(maxCeil),
		0,
	), true
}

// OnSpawn registers deadlines without emitting S1556 while dormant.
func (m *MineSpiderBehavior) OnSpawn(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	a.RegisterDeadline(&m.NextShot)
}

// Activate spawns the MineSpider into a clear cell around the broken nest crate.
func (m *MineSpiderBehavior) Activate(a *arena.Arena, self *arena.TankActor, pos geometry.IntPoint, nowMS int64) {
	m.Activated = true
	self.Alive = true
	self.HP = self.MaxHP
	self.Position = pos
	self.Spawn = pos
	self.Motion = nil
	if pkt, ok := m.SnapshotPacket(a, self, nowMS); ok {
		a.EmitPacket(pkt)
	}
}

// Cast executes MineSpider self-destruct AoE (500 physical damage within 144px) when target <= 100px.
func (m *MineSpiderBehavior) Cast(a *arena.Arena, self *arena.TankActor, req arena.CastRequest, nowMS int64) bool {
	if req.Slot != 0 || !self.Alive || !m.Activated || self.Blocked(a, "attack", nowMS) {
		return false
	}
	tank, ok := a.Actor(req.TargetID)
	if !ok || !tank.Alive || tank.IsNPC || tank.IsSummon || tank.IsUntargetable(a, nowMS) {
		return false
	}
	start := self.PositionAt(nowMS)
	tPos := tank.PositionAt(nowMS)
	if actorDistance(start, tPos) > 100 {
		return false
	}
	if hasBuffType(a, tank, 26, nowMS) && !hasBuffType(a, tank, 32, nowMS) {
		return false
	}
	if !clearLOS(a, start, tPos, nowMS) {
		return false
	}
	var targets []*arena.TankActor
	for _, cand := range a.ActorsInOrder() {
		if cand.IsNPC || cand.IsSummon || !cand.Alive || !cand.IsAreaTargetable(a, nowMS) {
			continue
		}
		cPos := cand.PositionAt(nowMS)
		if actorDistance(start, cPos) <= 144 && clearLOS(a, start, cPos, nowMS) {
			targets = append(targets, cand)
		}
	}
	self.Position = geometry.IntPoint{X: int(pycompat.Round(start.X)), Y: int(pycompat.Round(start.Y))}
	self.Motion = nil
	a.EmitPacket(arena.EncodeStopMove(a.SceneID, uint32(self.ID), int16(self.Position.X), int16(self.Position.Y)))
	dmg := pycompat.DecimalFromInt(500)
	for _, target := range targets {
		self.Damage(a, target, dmg, arena.DamageOptions{School: combatmath.SchoolPhysical}, nowMS)
		if a.Finished() {
			return true
		}
	}
	self.CommitHP(a, pycompat.DecimalFromInt(0), self, false, nowMS)
	return true
}

// ============================================================================
// 5. TornadoBehavior (quicksand_map.py::Tornado)
// ============================================================================

// TornadoBehavior implements Map 170 Quicksand Tornado as a live arena.TankBehavior.
type TornadoBehavior struct {
	arena.BaseBehavior
	State         *TornadoState
	SpawnOffsetMS int64 `arena:"non_deadline"`
}

// NewTornadoBehavior constructs a TornadoBehavior wrapping TornadoState.
func NewTornadoBehavior(st *TornadoState, spawnOffsetMS int64) *TornadoBehavior {
	return &TornadoBehavior{State: st, SpawnOffsetMS: spawnOffsetMS}
}

// SnapshotPacket builds S1556 for an alive Tornado.
func (t *TornadoBehavior) SnapshotPacket(a *arena.Arena, self *arena.TankActor, nowMS int64) (arena.Packet, bool) {
	if t.State == nil || !t.State.Alive {
		return arena.Packet{}, false
	}
	pos := t.positionAt(nowMS)
	return arena.EncodeSpawnObject(
		a.SceneID,
		uint32(self.ID),
		3260216,
		int16(pos.X),
		int16(pos.Y),
		-1,
		0,
		-1,
		0,
	), true
}

func (*TornadoBehavior) CCImmune(*arena.Arena, *arena.TankActor, bool, int64) bool { return true }
func (*TornadoBehavior) DamageImmune(*arena.Arena, *arena.TankActor, *arena.TankActor, arena.DamageOptions, int64) bool {
	return true
}
func (*TornadoBehavior) IsUntargetable(*arena.Arena, *arena.TankActor, int64) bool { return true }
func (*TornadoBehavior) RejectBuff(_ *arena.Arena, self *arena.TankActor, spec arena.BuffSpec, _ int64) bool {
	return !(spec.SourceID == self.ID && spec.TemplateID == 10400192)
}

// ShiftDeadlines shifts TornadoState deadlines on pause/resume.
func (t *TornadoBehavior) ShiftDeadlines(deltaMS int64) {
	if t.State == nil || deltaMS == 0 {
		return
	}
	t.State.SpawnDueAt.Shift(deltaMS)
	t.State.NextTickAt.Shift(deltaMS)
	t.State.MotionStartAt.Shift(deltaMS)
	t.State.MotionEndAt.Shift(deltaMS)
}

func (t *TornadoBehavior) positionAt(nowMS int64) geometry.IntPoint {
	st := t.State
	if !st.Moving || nowMS <= st.MotionStartAt.AtMS {
		return st.Position
	}
	if nowMS >= st.MotionEndAt.AtMS || st.MotionEndAt.AtMS <= st.MotionStartAt.AtMS {
		return st.MotionDest
	}
	frac := float64(nowMS-st.MotionStartAt.AtMS) / float64(st.MotionEndAt.AtMS-st.MotionStartAt.AtMS)
	return geometry.IntPoint{
		X: int(pycompat.Round(float64(st.MotionStart.X) + float64(st.MotionDest.X-st.MotionStart.X)*frac)),
		Y: int(pycompat.Round(float64(st.MotionStart.Y) + float64(st.MotionDest.Y-st.MotionStart.Y)*frac)),
	}
}

// Advance advances Tornado spawning, looping route, and 200ms hit ticks.
func (t *TornadoBehavior) Advance(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	st := t.State
	if st == nil || len(st.Route) == 0 {
		return
	}
	if !st.Alive {
		if !st.SpawnDueAt.Due(nowMS) {
			if !st.Warned && nowMS >= st.SpawnDueAt.AtMS-3000 {
				st.Warned = true
			}
			return
		}
		st.Alive = true
		st.Warned = true
		self.Alive = true
		self.HP = pycompat.DecimalFromInt(1)
		if pkt, ok := t.SnapshotPacket(a, self, nowMS); ok {
			a.EmitPacket(pkt)
		}
		self.ApplyBuff(a, arena.BuffSpec{
			TemplateID:  10400192,
			SourceID:    self.ID,
			DurationMS:  -1,
			HasDuration: true,
			Stacks:      1,
			HasStacks:   true,
		}, nowMS)
	}
	if st.Moving && st.MotionEndAt.Due(nowMS) {
		st.Position = st.MotionDest
		st.Moving = false
		st.MotionStartAt.Clear()
		st.MotionEndAt.Clear()
		st.RouteIndex++
		if st.RouteIndex >= len(st.Route) {
			st.RouteIndex = 1
		}
		self.Position = st.Position
		self.Motion = nil
	}
	if !st.Moving && st.RouteIndex < len(st.Route) {
		start := st.Position
		dest := st.Route[st.RouteIndex]
		dist := math.Hypot(float64(dest.X-start.X), float64(dest.Y-start.Y))
		dur := max64(1, pycompat.Round(dist*10.0))
		st.Moving = true
		st.MotionStart = start
		st.MotionDest = dest
		st.MotionStartAt.Set(nowMS)
		st.MotionEndAt.Set(nowMS + dur)
		var mBegin, mEnd arena.Deadline
		mBegin.Set(nowMS)
		mEnd.Set(nowMS + dur)
		self.Motion = &arena.MotionState{
			Start: geometry.Point{X: float64(start.X), Y: float64(start.Y)},
			Dest:  geometry.Point{X: float64(dest.X), Y: float64(dest.Y)},
			Speed: 100,
			Kind:  3,
			Begin: mBegin,
			End:   mEnd,
		}
		a.EmitPacket(arena.EncodeSceneUpdate(arena.SceneUpdate{
			Moves: []arena.MoveEvent{{
				Owner: uint32(self.ID),
				X:     int16(dest.X),
				Y:     int16(dest.Y),
				Speed: 100,
				Kind:  3,
			}},
		}))
	}
	if !st.NextTickAt.Active || st.NextTickAt.Due(nowMS) {
		st.NextTickAt.Set(nowMS + 200)
		pos := t.positionAt(nowMS)
		for _, act := range a.ActorsInOrder() {
			if act.IsNPC || act.IsSummon || !act.Alive || !act.IsAreaTargetable(a, nowMS) {
				continue
			}
			if act.HasBuff(10400196, nowMS) || act.CCImmune(a, false, nowMS) {
				continue
			}
			if actorDistance(geometry.Point{X: float64(pos.X), Y: float64(pos.Y)}, act.PositionAt(nowMS)) <= 120.0 {
				for _, bid := range []int{10400191, 10400193, 10400196} {
					act.ApplyBuff(a, arena.BuffSpec{
						TemplateID: bid,
						SourceID:   self.ID,
						Stacks:     1,
						HasStacks:  true,
					}, nowMS)
				}
			}
		}
	}
}

// ============================================================================
// 6. MascotBehavior (fastfood_map.py::Mascot)
// ============================================================================

// MascotBehavior implements Map 17 KFC Mascot as a live arena.TankBehavior.
type MascotBehavior struct {
	*arena.RoboBehavior
	HealAt arena.Deadline
}

// NewMascotBehavior constructs a MascotBehavior.
func NewMascotBehavior(templateID int, routePoint int) *MascotBehavior {
	rb := arena.NewRoboBehavior(templateID)
	rb.ShotIntervalMS = 10000
	rb.FireRange = 216
	rb.InitialRoutePoint = routePoint
	rb.RoutePoint = routePoint
	return &MascotBehavior{RoboBehavior: rb}
}

// SnapshotPacket builds S1556 for an alive Mascot on battle entry or reconnect.
func (m *MascotBehavior) SnapshotPacket(a *arena.Arena, self *arena.TankActor, nowMS int64) (arena.Packet, bool) {
	if a == nil || self == nil || !self.Alive || m.TemplateID <= 0 {
		return arena.Packet{}, false
	}
	pos := self.PositionAt(nowMS)
	hpCeil, _ := a.DecCtx.CeilInt64(self.HP)
	maxHPCeil, _ := a.DecCtx.CeilInt64(self.MaxHP)
	return arena.EncodeSpawnObject(
		a.SceneID,
		uint32(self.ID),
		uint32(m.TemplateID),
		int16(pycompat.Round(pos.X)),
		int16(pycompat.Round(pos.Y)),
		int32(hpCeil),
		uint8(self.Camp),
		int32(maxHPCeil),
		uint32(self.OwnerID),
	), true
}

// Cast returns false (Mascot never attacks).
func (*MascotBehavior) Cast(*arena.Arena, *arena.TankActor, arena.CastRequest, int64) bool {
	return false
}

// OnSpawn applies camp buff 249/250 and schedules 10s periodic heal.
func (m *MascotBehavior) OnSpawn(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	m.RoboBehavior.OnSpawn(a, self, nowMS)
	a.RegisterDeadline(&m.HealAt)
	m.HealAt.Set(nowMS + 10000)
	buffID := 249
	if self.Camp == 2 {
		buffID = 250
	}
	self.ApplyBuff(a, arena.BuffSpec{
		TemplateID:  buffID,
		SourceID:    self.ID,
		DurationMS:  -1,
		HasDuration: true,
		Stacks:      1,
		HasStacks:   true,
	}, nowMS)
}

// ShiftDeadlines is a no-op because Mascot deadlines (NextShot, HealAt) are registered on a.Deadlines in OnSpawn.
func (m *MascotBehavior) ShiftDeadlines(deltaMS int64) {}

// Update heals injured allied tanks within 216px every 10s by 300 + 5% MaxHP.
func (m *MascotBehavior) Update(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	if !self.Alive || a.Finished() || !m.HealAt.Due(nowMS) {
		return
	}
	m.HealAt.Set(nowMS + 10000)
	if self.Blocked(a, "skill", nowMS) || self.SkillSealed(a, 1, nowMS) {
		return
	}
	pos := self.PositionAt(nowMS)
	pct := pycompat.MustDecimal("0.05")
	flat := pycompat.DecimalFromInt(300)
	for _, target := range a.ActorsInOrder() {
		if target.IsNPC || target.IsSummon || target.Camp != self.Camp || !target.Alive || !target.IsAreaTargetable(a, nowMS) {
			continue
		}
		if target.HP.Cmp(target.MaxHP) >= 0 {
			continue
		}
		dest := target.PositionAt(nowMS)
		if actorDistance(pos, dest) > 216.0 || !clearLOS(a, pos, dest, nowMS) {
			continue
		}
		pctAmt := new(apd.Decimal)
		_ = a.DecCtx.Mul(pctAmt, target.MaxHP, pct)
		healAmt := new(apd.Decimal)
		_ = a.DecCtx.Add(healAmt, flat, pctAmt)
		target.RestoreHP(a, healAmt, self, nowMS)
		a.EmitPacket(arena.EncodeSceneUpdate(arena.SceneUpdate{
			Skills: []arena.SkillEvent{{
				SkillID: 1000058,
				Owner:   uint32(self.ID),
				Target:  uint32(target.ID),
				SX:      int16(pycompat.Round(pos.X)),
				SY:      int16(pycompat.Round(pos.Y)),
				DX:      int16(pycompat.Round(dest.X)),
				DY:      int16(pycompat.Round(dest.Y)),
			}},
		}))
	}
}

// ============================================================================
// 7. EnergyTowerBehavior (lightning_map.py::EnergyTower)
// ============================================================================

// EnergyTowerBehavior implements Map 21 Energy Tower as a live arena.TankBehavior.
type EnergyTowerBehavior struct {
	arena.BaseBehavior
	State     *EnergyTowerState
	Template  int
	ColorBuff int
}

// NewEnergyTowerBehavior constructs an EnergyTowerBehavior.
func NewEnergyTowerBehavior(st *EnergyTowerState, template, colorBuff int) *EnergyTowerBehavior {
	return &EnergyTowerBehavior{
		State:     st,
		Template:  template,
		ColorBuff: colorBuff,
	}
}

// SnapshotPacket builds S1556 for an alive EnergyTower.
func (e *EnergyTowerBehavior) SnapshotPacket(a *arena.Arena, self *arena.TankActor, nowMS int64) (arena.Packet, bool) {
	if e.State == nil || !self.Alive {
		return arena.Packet{}, false
	}
	hpCeil, _ := a.DecCtx.CeilInt64(self.HP)
	maxCeil, _ := a.DecCtx.CeilInt64(self.MaxHP)
	return arena.EncodeSpawnObject(
		a.SceneID,
		uint32(self.ID),
		uint32(e.Template),
		int16(e.State.Position.X),
		int16(e.State.Position.Y),
		int32(hpCeil),
		uint8(self.Camp),
		int32(maxCeil),
		0,
	), true
}

// OnSpawn emits S1556, applies ColorBuff, and initializes ReadyAt/NextTickAt.
func (e *EnergyTowerBehavior) OnSpawn(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	if e.State != nil {
		e.State.EnergyReadyAt.Set(nowMS)
		e.State.NextTickAt.Set(nowMS)
	}
	if pkt, ok := e.SnapshotPacket(a, self, nowMS); ok {
		a.EmitPacket(pkt)
	}
	if e.ColorBuff > 0 {
		self.ApplyBuff(a, arena.BuffSpec{
			TemplateID:  e.ColorBuff,
			SourceID:    self.ID,
			DurationMS:  -1,
			HasDuration: true,
			Stacks:      1,
			HasStacks:   true,
		}, nowMS)
	}
}

func (*EnergyTowerBehavior) CCImmune(*arena.Arena, *arena.TankActor, bool, int64) bool { return true }
func (e *EnergyTowerBehavior) RejectBuff(a *arena.Arena, self *arena.TankActor, spec arena.BuffSpec, _ int64) bool {
	if spec.SourceID == self.ID && (spec.TemplateID == 10001323 || spec.TemplateID == e.ColorBuff) {
		return false
	}
	if src, ok := a.Actor(spec.SourceID); ok {
		return src.Camp == self.Camp
	}
	return false
}

// CommitHP emits SceneUpdate Removed on EnergyTower destruction.
func (e *EnergyTowerBehavior) CommitHP(a *arena.Arena, self *arena.TankActor, beforeHP, nextHP *apd.Decimal, src *arena.TankActor, nowMS int64) {
	if !self.Alive && e.State != nil {
		e.State.Alive = false
		a.EmitPacket(encodeSceneRemoved(a.SceneID, uint32(self.ID)))
	}
}

// ShiftDeadlines shifts EnergyTowerState deadlines on pause/resume.
func (e *EnergyTowerBehavior) ShiftDeadlines(deltaMS int64) {
	if e.State != nil {
		e.State.EnergyReadyAt.Shift(deltaMS)
		e.State.NextTickAt.Shift(deltaMS)
	}
}

// Update pulses energy buffs (10001321/10001322) to allied tanks within 300px every 30s.
func (e *EnergyTowerBehavior) Update(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	st := e.State
	if st == nil || !self.Alive || !st.NextTickAt.Due(nowMS) || !st.EnergyReadyAt.Due(nowMS) {
		return
	}
	st.NextTickAt.Set(nowMS + 200)
	spawnPt := geometry.Point{X: float64(st.Position.X), Y: float64(st.Position.Y)}
	var targets []*arena.TankActor
	for _, act := range a.ActorsInOrder() {
		if act.IsNPC || act.IsSummon || !act.Alive || act.Camp != self.Camp || !act.IsAreaTargetable(a, nowMS) {
			continue
		}
		tPos := act.PositionAt(nowMS)
		if actorDistance(spawnPt, tPos) <= 300.0 && clearLOS(a, spawnPt, tPos, nowMS) {
			targets = append(targets, act)
		}
	}
	if len(targets) == 0 {
		return
	}
	st.EnergyReadyAt.Set(nowMS + 30000)
	self.ApplyBuff(a, arena.BuffSpec{
		TemplateID: 10001323,
		SourceID:   self.ID,
		Stacks:     1,
		HasStacks:  true,
	}, nowMS)
	a.EmitPacket(arena.EncodeSceneUpdate(arena.SceneUpdate{
		Skills: []arena.SkillEvent{{
			SkillID: 1000132,
			Owner:   uint32(self.ID),
			Target:  uint32(self.ID),
			SX:      int16(st.Position.X),
			SY:      int16(st.Position.Y),
			DX:      int16(st.Position.X),
			DY:      int16(st.Position.Y),
		}},
	}))
	for _, target := range targets {
		for _, bid := range []int{10001321, 10001322} {
			target.ApplyBuff(a, arena.BuffSpec{
				TemplateID: bid,
				SourceID:   self.ID,
				Stacks:     1,
				HasStacks:  true,
			}, nowMS)
		}
	}
}

// ============================================================================
// 8. ElectricTowerBehavior (lightning_map.py::ElectricTower)
// ============================================================================

// ElectricTowerBehavior implements Map 21 Electric Tower as a live arena.TankBehavior.
type ElectricTowerBehavior struct {
	arena.BaseBehavior
	State     *ElectricTowerState
	Template  int
	ColorBuff int
}

// NewElectricTowerBehavior constructs an ElectricTowerBehavior.
func NewElectricTowerBehavior(st *ElectricTowerState, template, colorBuff int) *ElectricTowerBehavior {
	return &ElectricTowerBehavior{
		State:     st,
		Template:  template,
		ColorBuff: colorBuff,
	}
}

// SnapshotPacket builds S1556 with -1 HP sentinel.
func (e *ElectricTowerBehavior) SnapshotPacket(a *arena.Arena, self *arena.TankActor, nowMS int64) (arena.Packet, bool) {
	if e.State == nil {
		return arena.Packet{}, false
	}
	return arena.EncodeSpawnObject(
		a.SceneID,
		uint32(self.ID),
		uint32(e.Template),
		int16(e.State.Position.X),
		int16(e.State.Position.Y),
		-1,
		uint8(self.Camp),
		-1,
		0,
	), true
}

// OnSpawn emits S1556 and applies ColorBuff.
func (e *ElectricTowerBehavior) OnSpawn(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	if pkt, ok := e.SnapshotPacket(a, self, nowMS); ok {
		a.EmitPacket(pkt)
	}
	if e.ColorBuff > 0 {
		self.ApplyBuff(a, arena.BuffSpec{
			TemplateID:  e.ColorBuff,
			SourceID:    self.ID,
			DurationMS:  -1,
			HasDuration: true,
			Stacks:      1,
			HasStacks:   true,
		}, nowMS)
	}
}

func (*ElectricTowerBehavior) CCImmune(*arena.Arena, *arena.TankActor, bool, int64) bool { return true }
func (*ElectricTowerBehavior) DamageImmune(*arena.Arena, *arena.TankActor, *arena.TankActor, arena.DamageOptions, int64) bool {
	return true
}
func (*ElectricTowerBehavior) IsUntargetable(*arena.Arena, *arena.TankActor, int64) bool { return true }
func (e *ElectricTowerBehavior) RejectBuff(_ *arena.Arena, self *arena.TankActor, spec arena.BuffSpec, _ int64) bool {
	return !(spec.SourceID == self.ID && spec.TemplateID == e.ColorBuff)
}

// ShiftDeadlines shifts ElectricTowerState deadlines on pause/resume.
func (e *ElectricTowerBehavior) ShiftDeadlines(deltaMS int64) {
	if e.State != nil {
		e.State.ElectricReadyAt.Shift(deltaMS)
		e.State.NextTickAt.Shift(deltaMS)
	}
}

func (e *ElectricTowerBehavior) candidates(a *arena.Arena, self *arena.TankActor, start geometry.Point, radius float64, visited map[arena.ActorGenKey]struct{}, nowMS int64) []*arena.TankActor {
	type candDist struct {
		dist  float64
		actor *arena.TankActor
	}
	var cands []candDist
	for _, act := range a.ActorsInOrder() {
		if act.IsNPC || act.IsSummon || !act.Alive || act.Camp == self.Camp || !act.IsAreaTargetable(a, nowMS) {
			continue
		}
		if _, seen := visited[arena.ActorGenKey{ID: act.ID, Generation: act.Generation}]; seen {
			continue
		}
		if hasBuffType(a, act, 26, nowMS) && !hasBuffType(a, act, 32, nowMS) {
			continue
		}
		tPos := act.PositionAt(nowMS)
		d := actorDistance(start, tPos)
		if d <= radius && clearLOS(a, start, tPos, nowMS) {
			cands = append(cands, candDist{dist: d, actor: act})
		}
	}
	sort.SliceStable(cands, func(i, j int) bool {
		if cands[i].dist != cands[j].dist {
			return cands[i].dist < cands[j].dist
		}
		return cands[i].actor.ID < cands[j].actor.ID
	})
	out := make([]*arena.TankActor, len(cands))
	for i := range cands {
		out[i] = cands[i].actor
	}
	return out
}

// Update fires homing 1000114 at nearest enemy within 450px every 5s.
func (e *ElectricTowerBehavior) Update(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	st := e.State
	if st == nil || (st.NextTickAt.Active && !st.NextTickAt.Due(nowMS)) || (st.ElectricReadyAt.Active && !st.ElectricReadyAt.Due(nowMS)) {
		return
	}
	st.NextTickAt.Set(nowMS + 200)
	start := geometry.Point{X: float64(st.Position.X), Y: float64(st.Position.Y)}
	cands := e.candidates(a, self, start, 450.0, nil, nowMS)
	if len(cands) == 0 {
		return
	}
	st.ElectricReadyAt.Set(nowMS + 5000)
	target := cands[0]
	visited := make(map[arena.ActorGenKey]struct{})
	self.Shoot(a, target.PositionAt(nowMS), arena.ShootOptions{
		SkillTemplate: 1000114,
		School:        combatmath.SchoolTrue,
		Raw:           pycompat.DecimalFromInt(0),
		Start:         &start,
		Target:        target,
		SharedHits:    visited,
		Tag:           "electric_tower_chain",
	}, nowMS)
}

// HandleFlight validates target visibility & water-wall intersection for homing 1000114/1001114.
func (e *ElectricTowerBehavior) HandleFlight(a *arena.Arena, self *arena.TankActor, proj *arena.FlightProjectile, nowMS int64) bool {
	if proj == nil || proj.Tag != "electric_tower_chain" {
		return false
	}
	target, ok := a.Actor(proj.TargetID)
	if !ok || !target.Alive || target.Generation != proj.TargetGeneration || !target.IsAreaTargetable(a, nowMS) ||
		(hasBuffType(a, target, 26, nowMS) && !hasBuffType(a, target, 32, nowMS)) {
		a.UnregisterProjectile(proj.ID)
		a.EmitPacket(arena.EncodeSceneUpdate(arena.SceneUpdate{
			ExpiredBullets: []uint32{proj.ID},
		}))
		return true
	}
	var water []geometry.Rect
	for _, act := range a.ActorsInOrder() {
		if wp, ok := act.Behavior.(arena.WaterWallProvider); ok {
			water = append(water, wp.WaterWallRects(nowMS)...)
		}
	}
	if _, hit := geometry.RectContact(proj.Pos, target.PositionAt(nowMS), water, 0); hit {
		a.UnregisterProjectile(proj.ID)
		a.EmitPacket(arena.EncodeSceneUpdate(arena.SceneUpdate{
			ExpiredBullets: []uint32{proj.ID},
		}))
		return true
	}
	return false
}

// OnBulletHit applies delayed 10001141 mark (150 true damage after 1s) and chains 1001114 up to 5 targets.
func (e *ElectricTowerBehavior) OnBulletHit(a *arena.Arena, self *arena.TankActor, target *arena.TankActor, proj *arena.FlightProjectile, _ arena.HitOutcome, nowMS int64) {
	if proj == nil || proj.Tag != "electric_tower_chain" || target == nil {
		return
	}
	if _, applied := target.ApplyBuff(a, arena.BuffSpec{
		TemplateID: 10001141,
		SourceID:   self.ID,
		Stacks:     1,
		HasStacks:  true,
	}, nowMS); applied {
		version := target.BuffVersion(10001141)
		targetID := target.ID
		targetGen := target.Generation
		selfID := self.ID
		a.Queue(nowMS+1000, func(ar *arena.Arena, curMS int64) {
			t, ok := ar.Actor(targetID)
			if !ok || !t.Alive || t.Generation != targetGen {
				return
			}
			if t.BuffVersion(10001141) != version {
				return
			}
			caster, ok := ar.Actor(selfID)
			if !ok {
				return
			}
			caster.Damage(ar, t, pycompat.DecimalFromInt(150), arena.DamageOptions{
				School:   combatmath.SchoolTrue,
				Periodic: true,
			}, curMS)
		})
	}
	if proj.SharedHits == nil {
		proj.SharedHits = make(map[arena.ActorGenKey]struct{})
	}
	proj.SharedHits[arena.ActorGenKey{ID: target.ID, Generation: target.Generation}] = struct{}{}
	if len(proj.SharedHits) < 5 {
		pos := target.PositionAt(nowMS)
		cands := e.candidates(a, self, pos, 360.0, proj.SharedHits, nowMS)
		if len(cands) > 0 {
			nxt := cands[0]
			self.Shoot(a, nxt.PositionAt(nowMS), arena.ShootOptions{
				SkillTemplate: 1001114,
				School:        combatmath.SchoolTrue,
				Raw:           pycompat.DecimalFromInt(0),
				Start:         &pos,
				Target:        nxt,
				SharedHits:    proj.SharedHits,
				Tag:           "electric_tower_chain",
			}, nowMS)
		}
	}
}

// ============================================================================
// 9. TotemObjectBehavior (totem_objectives.py::TotemObject)
// ============================================================================

// TotemObjectBehavior implements Map 18 Totem as a live arena.TankBehavior.
type TotemObjectBehavior struct {
	arena.BaseBehavior
	State     *TotemObjective
	Template  int
	ColorBuff int
}

// NewTotemObjectBehavior constructs a TotemObjectBehavior.
func NewTotemObjectBehavior(st *TotemObjective, template, colorBuff int) *TotemObjectBehavior {
	return &TotemObjectBehavior{
		State:     st,
		Template:  template,
		ColorBuff: colorBuff,
	}
}

// SnapshotPacket builds S1556 for an alive Totem.
func (t *TotemObjectBehavior) SnapshotPacket(a *arena.Arena, self *arena.TankActor, nowMS int64) (arena.Packet, bool) {
	if t.State == nil || !self.Alive {
		return arena.Packet{}, false
	}
	hpCeil, _ := a.DecCtx.CeilInt64(self.HP)
	maxCeil, _ := a.DecCtx.CeilInt64(self.MaxHP)
	return arena.EncodeSpawnObject(
		a.SceneID,
		uint32(self.ID),
		uint32(t.Template),
		int16(t.State.Position.X),
		int16(t.State.Position.Y),
		int32(hpCeil),
		uint8(self.Camp),
		int32(maxCeil),
		0,
	), true
}

// OnSpawn emits S1556 and applies permanent ColorBuff.
func (t *TotemObjectBehavior) OnSpawn(a *arena.Arena, self *arena.TankActor, nowMS int64) {
	if pkt, ok := t.SnapshotPacket(a, self, nowMS); ok {
		a.EmitPacket(pkt)
	}
	if t.ColorBuff > 0 {
		self.ApplyBuff(a, arena.BuffSpec{
			TemplateID:  t.ColorBuff,
			SourceID:    self.ID,
			DurationMS:  -1,
			HasDuration: true,
			Stacks:      1,
			HasStacks:   true,
		}, nowMS)
	}
}

func (*TotemObjectBehavior) CCImmune(*arena.Arena, *arena.TankActor, bool, int64) bool { return true }
func (t *TotemObjectBehavior) RejectBuff(a *arena.Arena, self *arena.TankActor, spec arena.BuffSpec, _ int64) bool {
	if spec.SourceID == self.ID && spec.TemplateID == t.ColorBuff {
		return false
	}
	if src, ok := a.Actor(spec.SourceID); ok {
		return src.Camp == self.Camp
	}
	return false
}

// CommitHP emits SceneUpdate Removed and updates TotemObjective on death.
func (t *TotemObjectBehavior) CommitHP(a *arena.Arena, self *arena.TankActor, beforeHP, nextHP *apd.Decimal, src *arena.TankActor, nowMS int64) {
	if (!self.Alive || nextHP.Sign() <= 0) && t.State != nil {
		t.State.Alive = false
		t.State.HP = 0
		t.State.RespawnAt.Set(nowMS + 30000)
		a.EmitPacket(encodeSceneRemoved(a.SceneID, uint32(self.ID)))
	}
}

// ============================================================================
// ModeController & InstallModeActors
// ============================================================================

// ModeController drives live PvP mode ticks (Escort, Cow, Totem, Maya, Quicksand, Death/DeathCity)
// and binds live TankBehavior mode actors to Arena and PKState.
type ModeController struct {
	PK      *PKState
	Runtime *PKRuntime

	BaseRobotActors []*arena.TankActor
	BombCartActors  []*arena.TankActor
	CowActors       []*arena.TankActor
	SpiderActors    []*arena.TankActor
	TornadoActors   []*arena.TankActor
	MascotActors    []*arena.TankActor
	EnergyActors    []*arena.TankActor
	ElectricActors  []*arena.TankActor
	TotemActors     []*arena.TankActor

	CollapseWarned  bool
	CollapseStarted bool
	ActiveVents     map[int]uint32
	ZoneObjectID    uint32
	ResultLockIDs   []introLockEntry
	EscortBaseIDs   [3]uint32
	EscortBaseHP    [3]int32
	initialBots     []arena.TankActorConfig
}

type introLockEntry struct {
	ActorID int
	InstID  uint32
}

// InstallModeActors spawns all live mode actors (BombCart, CowObject, MineSpider, Tornado, Mascot,
// EnergyTower, ElectricTower, TotemObject) onto a and initializes PKRuntime mode states.
func InstallModeActors(a *arena.Arena, pk *PKState, rt *PKRuntime, nowMS int64) *ModeController {
	mc := &ModeController{
		PK:          pk,
		Runtime:     rt,
		ActiveVents: make(map[int]uint32),
	}
	if a == nil {
		return mc
	}
	// Map 70: Escort BombCarts
	if a.MapID == 70 && a.Map != nil && a.Map.Data != nil && len(a.Map.Data.BombCarts) > 0 {
		carts := make([]*BombCartState, 0, len(a.Map.Data.BombCarts))
		for _, def := range a.Map.Data.BombCarts {
			id := int(a.NewObjectID(arena.ObjectTypeRobo))
			cartState := NewBombCart(id, def.Camp, def.Position, def.Route)
			carts = append(carts, cartState)
			beh := NewBombCartBehavior(cartState)
			act := arena.NewTankActor(arena.TankActorConfig{
				ID:             id,
				Name:           "Xe Bom",
				TankID:         10000019,
				TankLevel:      1,
				Camp:           def.Camp,
				IsNPC:          true,
				IsRobo:         false,
				Position:       def.Position,
				RespawnDelayMS: 15000,
				Stats: gamedata.Row{
					"iHp":       "7500",
					"iArmor":    "113",
					"iEgArmor":  "113",
					"iSpeed":    "20",
					"iAttack":   "0",
					"iEgAtk":    "0",
					"iMp":       "0",
					"iCentesis": "0",
					"iEgCtsis":  "0",
				},
				Behavior: beh,
			})
			a.AddActor(act, nowMS)
			mc.BombCartActors = append(mc.BombCartActors, act)
		}
		escort := InstallEscort(carts)
		escort.RegisterDeadlines(a.Deadlines)
		if rt != nil {
			rt.Escort = escort
		}
		if pk != nil {
			pk.Escort = escort
		}
		mc.EscortBaseHP = [3]int32{0, escortBaseMaxHP, escortBaseMaxHP}
		for _, npc := range a.Map.Data.NPCs {
			if (npc.Template == 4103 || npc.Template == 4104) && (npc.Camp == 1 || npc.Camp == 2) {
				mc.EscortBaseIDs[npc.Camp] = uint32((3 << 26) | npc.Instance)
			}
		}
	}

	// Maps 20, 36: Cow / Mine Cart Objectives
	if (a.MapID == 20 || a.MapID == 36) && a.Map != nil && a.Map.Data != nil {
		var cows []*CowObjective
		for _, def := range a.Map.Data.Barns {
			id := int(a.NewObjectID(arena.ObjectTypeRobo))
			st := &CowObjective{
				ID:       id,
				Camp:     def.Camp,
				Position: def.Position,
				Spawn:    def.Position,
				Alive:    true,
			}
			cows = append(cows, st)
			act := arena.NewTankActor(arena.TankActorConfig{
				ID:             id,
				Name:           "Chuồng Bò",
				TankID:         10000019,
				TankLevel:      1,
				Camp:           def.Camp,
				IsNPC:          true,
				Position:       def.Position,
				RespawnDelayMS: -1,
				Stats:          gamedata.Row{"iHp": "1", "iSpeed": "0", "iMp": "0"},
				Behavior:       NewCowObjectBehavior(st, def.Template),
			})
			a.AddActor(act, nowMS)
			mc.CowActors = append(mc.CowActors, act)
		}
		for _, def := range a.Map.Data.Cows {
			id := int(a.NewObjectID(arena.ObjectTypeRobo))
			barnCamp := 3 - def.Camp
			st := &CowObjective{
				ID:         id,
				Camp:       def.Camp,
				BarnCamp:   barnCamp,
				Position:   def.Position,
				Spawn:      def.Position,
				Route:      simplifyRoute(def.Route),
				RouteIndex: 1,
				Alive:      true,
			}
			cows = append(cows, st)
			act := arena.NewTankActor(arena.TankActorConfig{
				ID:             id,
				Name:           "Bò Sữa",
				TankID:         10000019,
				TankLevel:      1,
				Camp:           def.Camp,
				IsNPC:          true,
				Position:       def.Position,
				RespawnDelayMS: -1,
				Stats:          gamedata.Row{"iHp": "1", "iSpeed": "0", "iMp": "0"},
				Behavior:       NewCowObjectBehavior(st, def.Template),
			})
			a.AddActor(act, nowMS)
			mc.CowActors = append(mc.CowActors, act)
		}
		cs := &CowState{Cows: cows}
		cs.RegisterDeadlines(a.Deadlines)
		if rt != nil {
			rt.Cow = cs
		}
	}

	// Map 18: Totem Objectives
	if a.MapID == 18 && a.Map != nil && a.Map.Data != nil && len(a.Map.Data.Totems) > 0 {
		var totems []*TotemObjective
		for _, def := range a.Map.Data.Totems {
			id := int(a.NewObjectID(arena.ObjectTypeRobo))
			stats, name, hpDec, colorBuff := loadAINPCStats(a.DecCtx, a.Catalog, def.Template)
			hpInt, _ := a.DecCtx.CeilInt64(hpDec)
			st := &TotemObjective{
				ID:       id,
				Camp:     def.Camp,
				Position: def.Position,
				Alive:    true,
			}
			totems = append(totems, st)
			stats["totem"] = "1"
			act := arena.NewTankActor(arena.TankActorConfig{
				ID:             id,
				Name:           name,
				TankID:         10000019,
				TankLevel:      1,
				Camp:           def.Camp,
				IsNPC:          true,
				Position:       def.Position,
				RespawnDelayMS: 30000,
				Stats:          stats,
				Behavior:       NewTotemObjectBehavior(st, def.Template, colorBuff),
			})
			act.HP = hpDec
			act.MaxHP = hpDec
			_ = hpInt
			a.AddActor(act, nowMS)
			mc.TotemActors = append(mc.TotemActors, act)
		}
		ts := &TotemState{Totems: totems}
		ts.RegisterDeadlines(a.Deadlines)
		if rt != nil {
			rt.Totem = ts
		}
	}

	// Map 17: Fastfood Mascots
	if a.MapID == 17 && a.Map != nil && a.Map.Data != nil && len(a.Map.Data.Mascots) > 0 {
		var mascots []*MascotState
		for _, def := range a.Map.Data.Mascots {
			id := int(a.NewObjectID(arena.ObjectTypeRobo))
			name := "Ông Già KFC A (1 điểm)"
			if def.Camp == 2 {
				name = "Ông Già KFC B (1 điểm)"
			}
			act := arena.NewTankActor(arena.TankActorConfig{
				ID:             id,
				Name:           name,
				TankID:         10000019,
				TankLevel:      1,
				Camp:           def.Camp,
				IsNPC:          true,
				IsRobo:         false,
				NPCTemplateID:  def.Template,
				Position:       def.Position,
				RespawnDelayMS: 30000,
				Stats: gamedata.Row{
					"iHp":         "5000",
					"iArmor":      "25",
					"iEgArmor":    "25",
					"iSpeed":      "60",
					"iAttack":     "135",
					"iEgAtk":      "135",
					"iFireInterv": "10000",
					"nFireRange":  "216",
					"mascot":      "1",
				},
				Behavior: NewMascotBehavior(def.Template, def.Point),
			})
			a.AddActor(act, nowMS)
			mc.MascotActors = append(mc.MascotActors, act)
			ms := &MascotState{
				ID:             id,
				Camp:           def.Camp,
				Position:       def.Position,
				Alive:          true,
				HealIntervalMS: 10000,
			}
			ms.NextHealAt.Set(nowMS + 10000)
			mascots = append(mascots, ms)
		}
		introMS := nowMS
		if rt != nil && rt.IntroUntil.Active {
			introMS = rt.IntroUntil.AtMS
		}
		fs := InstallFastfood(mascots, introMS)
		fs.RegisterDeadlines(a.Deadlines)
		if rt != nil {
			rt.Fastfood = fs
		}
	}

	// Map 21: Lightning Energy & Electric Towers
	if a.MapID == 21 && a.Map != nil && a.Map.Data != nil {
		var energyTowers []*EnergyTowerState
		var electricTowers []*ElectricTowerState
		for _, def := range a.Map.Data.EnergyTowers {
			id := int(a.NewObjectID(arena.ObjectTypeRobo))
			stats, name, hpDec, colorBuff := loadAINPCStats(a.DecCtx, a.Catalog, def.Template)
			stats["energy_tower"] = "1"
			st := &EnergyTowerState{ID: id, Camp: def.Camp, Position: def.Position, Alive: true}
			energyTowers = append(energyTowers, st)
			act := arena.NewTankActor(arena.TankActorConfig{
				ID:             id,
				Name:           name,
				TankID:         10000019,
				TankLevel:      1,
				Camp:           def.Camp,
				IsNPC:          true,
				Position:       def.Position,
				RespawnDelayMS: -1,
				Stats:          stats,
				Behavior:       NewEnergyTowerBehavior(st, def.Template, colorBuff),
			})
			act.HP = hpDec
			act.MaxHP = hpDec
			a.AddActor(act, nowMS)
			mc.EnergyActors = append(mc.EnergyActors, act)
		}
		for _, def := range a.Map.Data.ElectricTowers {
			id := int(a.NewObjectID(arena.ObjectTypeRobo))
			stats, name, _, colorBuff := loadAINPCStats(a.DecCtx, a.Catalog, def.Template)
			stats["electric_tower"] = "1"
			st := &ElectricTowerState{ID: id, Camp: def.Camp, Position: def.Position}
			electricTowers = append(electricTowers, st)
			act := arena.NewTankActor(arena.TankActorConfig{
				ID:             id,
				Name:           name,
				TankID:         10000019,
				TankLevel:      1,
				Camp:           def.Camp,
				IsNPC:          true,
				Position:       def.Position,
				RespawnDelayMS: -1,
				Stats:          stats,
				Behavior:       NewElectricTowerBehavior(st, def.Template, colorBuff),
			})
			act.HP = pycompat.DecimalFromInt(1)
			act.MaxHP = pycompat.DecimalFromInt(1)
			a.AddActor(act, nowMS)
			mc.ElectricActors = append(mc.ElectricActors, act)
		}
		ls := &LightningState{EnergyTowers: energyTowers, ElectricTowers: electricTowers}
		ls.RegisterDeadlines(a.Deadlines)
		if rt != nil {
			rt.Lightning = ls
		}
	}

	// Map 170: Quicksand Tornadoes
	if a.MapID == 170 && a.Map != nil && a.Map.Data != nil && len(a.Map.Data.Tornadoes) > 0 {
		var tornadoes []*TornadoState
		introMS := nowMS
		if rt != nil && rt.IntroUntil.Active {
			introMS = rt.IntroUntil.AtMS
		}
		beginMS := nowMS
		if pk != nil && pk.Begin.Active {
			beginMS = pk.Begin.AtMS
		}
		for _, def := range a.Map.Data.Tornadoes {
			id := int(a.NewObjectID(arena.ObjectTypeRobo))
			due := beginMS + int64(def.SpawnMS)
			if introMS > due {
				due = introMS
			}
			st := &TornadoState{
				ID:         id,
				Position:   def.Position,
				Route:      simplifyRoute(def.Route),
				RouteIndex: 1,
			}
			st.SpawnDueAt.Set(due)
			tornadoes = append(tornadoes, st)
			act := arena.NewTankActor(arena.TankActorConfig{
				ID:             id,
				Name:           "Lốc Xoáy",
				TankID:         10000019,
				TankLevel:      1,
				Camp:           0,
				IsNPC:          true,
				Position:       def.Position,
				RespawnDelayMS: -1,
				Stats:          gamedata.Row{"iHp": "1", "iSpeed": "100", "iMp": "0"},
				Behavior:       NewTornadoBehavior(st, int64(def.SpawnMS)),
			})
			act.Alive = false
			act.HP = pycompat.DecimalFromInt(0)
			act.MaxHP = pycompat.DecimalFromInt(1)
			a.AddActor(act, nowMS)
			mc.TornadoActors = append(mc.TornadoActors, act)
		}
		qs := InstallQuicksand(tornadoes)
		qs.RegisterDeadlines(a.Deadlines)
		if rt != nil {
			rt.Quicksand = qs
		}
	}

	// Map 1: Maya Chieftain Quest & MineSpider Nests
	if a.MapID == 1 && a.Map != nil && a.Map.Data != nil {
		introMS := nowMS
		if rt != nil && rt.IntroUntil.Active {
			introMS = rt.IntroUntil.AtMS
		}
		beginMS := nowMS
		if pk != nil && pk.Begin.Active {
			beginMS = pk.Begin.AtMS
		}
		hunter := 1
		if a.RNG.Intn(2) == 1 {
			hunter = 2
		}
		maya := InstallMaya(beginMS, introMS, hunter)
		maya.RegisterDeadlines(a.Deadlines)
		if rt != nil {
			rt.Maya = maya
		}
		for _, nest := range a.Map.Data.SpiderNests {
			for idx := 0; idx < 2; idx++ {
				id := int(a.NewObjectID(arena.ObjectTypeRobo))
				beh := NewMineSpiderBehavior(nest.Template, nest.Position)
				beh.InitialRoutePoint = nest.Point
				beh.RoutePoint = nest.Point
				act := arena.NewTankActor(arena.TankActorConfig{
					ID:             id,
					Name:           "Nhện mìn",
					TankID:         10000019,
					TankLevel:      1,
					Camp:           0,
					IsNPC:          true,
					Position:       nest.Position,
					RespawnDelayMS: -1,
					Stats: gamedata.Row{
						"iHp":         "138.4",
						"iAttack":     "306",
						"iEgAtk":      "306",
						"iArmor":      "226",
						"iEgArmor":    "113",
						"iSpeed":      "140",
						"nFireRange":  "100",
						"iFireInterv": "1000",
						"map_spider":  "1",
					},
					Behavior: beh,
				})
				act.Alive = false
				act.HP = pycompat.DecimalFromInt(0)
				act.MaxHP = pycompat.MustDecimal("138.4")
				a.AddActor(act, nowMS)
				mc.SpiderActors = append(mc.SpiderActors, act)
			}
		}
	}

	return mc
}

// Tick advances live mode states (Escort, Cow, Quicksand, Maya, Death/DeathCity).
func (mc *ModeController) Tick(a *arena.Arena, nowMS int64) {
	if mc == nil || a == nil || a.Finished() || (mc.PK != nil && mc.PK.Finished) {
		return
	}
	rt := mc.Runtime
	if rt != nil && rt.IntroUntil.Active && nowMS < rt.IntroUntil.AtMS {
		return
	}
	// Map 70: Escort BombCarts
	if len(mc.BombCartActors) > 0 {
		var escort *EscortState
		if rt != nil && rt.Escort != nil {
			escort = rt.Escort
		} else if mc.PK != nil {
			escort = mc.PK.Escort
		}
		var hpUpdates []arena.ValueEvent
		winnerCamp := 0
		for _, act := range mc.BombCartActors {
			if bc, ok := act.Behavior.(*BombCartBehavior); ok {
				bc.Advance(a, act, nowMS)
				if bc.State != nil && bc.State.Progress(nowMS) >= 1.0 {
					enemyCamp := 3 - act.Camp
					if a.MapID == 70 && escort != nil && (enemyCamp == 1 || enemyCamp == 2) {
						nextPct := escort.BasePct[enemyCamp] - 50
						if nextPct < 0 {
							nextPct = 0
						}
						escort.BasePct[enemyCamp] = nextPct
						nextHP := escortBaseHPForPct(nextPct)
						if mc.EscortBaseIDs[enemyCamp] != 0 && nextHP != mc.EscortBaseHP[enemyCamp] {
							mc.EscortBaseHP[enemyCamp] = nextHP
							hpUpdates = append(hpUpdates, arena.ValueEvent{
								Owner: mc.EscortBaseIDs[enemyCamp],
								Value: nextHP,
							})
						}
						pos := bc.State.PositionAt(nowMS)
						a.EmitPacket(arena.EncodeSceneUpdate(arena.SceneUpdate{
							HP: []arena.ValueEvent{{
								Owner: uint32(act.ID),
								Value: 0,
							}},
							Skills: []arena.SkillEvent{{
								SkillID: 1000062,
								Owner:   uint32(act.ID),
								Target:  mc.EscortBaseIDs[enemyCamp],
								SX:      int16(pos.X),
								SY:      int16(pos.Y),
								DX:      int16(pos.X),
								DY:      int16(pos.Y),
							}},
						}))
						if nextPct <= 0 {
							if winnerCamp == 0 {
								winnerCamp = act.Camp
							}
						} else {
							bc.destroyAndScheduleRespawn(a, act, nowMS)
						}
					} else if winnerCamp == 0 {
						winnerCamp = act.Camp
					}
				}
			}
		}
		if len(hpUpdates) > 0 {
			a.EmitPacket(arena.EncodeSceneUpdate(arena.SceneUpdate{HP: hpUpdates}))
		}
		if winnerCamp != 0 {
			if escort != nil {
				escort.Finished = true
				escort.Winner = winnerCamp
			}
			if mc.PK != nil {
				mc.PK.Winner = winnerCamp
			}
			a.FinishWithWinner(winnerCamp, nowMS)
			return
		}
	}
	// Maps 20, 36: Cows
	if len(mc.CowActors) > 0 {
		for _, act := range mc.CowActors {
			if cb, ok := act.Behavior.(*CowObjectBehavior); ok {
				if cb.Advance(a, act, mc.PK, nowMS) {
					a.FinishWithWinner(mc.PK.Winner, nowMS)
					return
				}
			}
		}
	}
	// Map 170: Quicksand Tornadoes
	if len(mc.TornadoActors) > 0 {
		for _, act := range mc.TornadoActors {
			if tb, ok := act.Behavior.(*TornadoBehavior); ok {
				tb.Advance(a, act, nowMS)
			}
		}
	}
	// Map 1: Maya Quest
	if rt != nil && rt.Maya != nil {
		if !rt.Maya.Quest.Announced {
			rt.Maya.Quest.Announced = true
			side := "xanh"
			if rt.Maya.Quest.HunterCamp == 2 {
				side = "đỏ"
			}
			a.EmitPacket(encodeNoticePacket("Thử thách 90s: phe " + side + " hạ 2 Tù Trưởng địch; phe kia bảo vệ. Bên hoàn thành +3 điểm."))
		}
		if camp, pts := TickMaya(rt.Maya, nowMS); pts > 0 {
			mc.rewardMayaQuest(a, camp)
			if a.Finished() {
				return
			}
		}
	}
	// Maps 30, 40: Death Mode & Death City
	if rt != nil && rt.Death != nil {
		mc.tickDeath(a, rt.Death, nowMS)
	}
}

func (mc *ModeController) rewardMayaQuest(a *arena.Arena, camp int) {
	if mc.PK == nil {
		return
	}
	mc.PK.Scores[camp] += 3
	side := "xanh"
	if camp == 2 {
		side = "đỏ"
	}
	a.EmitPacket(encodeNoticePacket("Phe " + side + " hoàn thành thử thách Tù Trưởng: +3 điểm!"))
	for _, p := range mc.PK.ScorePackets(a) {
		a.EmitPacket(p)
	}
	if mc.PK.Scores[camp] >= StandardPKTargetScore {
		mc.PK.Winner = camp
		a.FinishWithWinner(camp, a.Clock.NowMillis())
	}
}

func (mc *ModeController) tickDeath(a *arena.Arena, d *DeathState, nowMS int64) {
	if d.Finished {
		return
	}
	if d.RoundPhase == "playing" {
		if d.MapID == 40 {
			for _, act := range a.ActorsInOrder() {
				if act.Alive && !act.IsNPC && !act.IsSummon {
					for _, bid := range []int{108001, 108002, 108003} {
						if !act.HasBuff(bid, nowMS) {
							act.ApplyBuff(a, arena.BuffSpec{
								TemplateID:  bid,
								SourceID:    act.ID,
								DurationMS:  -1,
								HasDuration: true,
								Stacks:      1,
								HasStacks:   true,
							}, nowMS)
						}
					}
				}
			}
			if d.VentDueAt.Active && d.VentDueAt.Due(nowMS) && a.Map != nil {
				var cells []geometry.IntPoint
				for x := 108; x < a.Map.Width-108; x += 48 {
					for y := 108; y < a.Map.Height-108; y += 48 {
						p := geometry.IntPoint{X: x, Y: y}
						if a.Map.CanWalkTo(geometry.Point{X: float64(p.X), Y: float64(p.Y)}) {
							cells = append(cells, p)
						}
					}
				}
				var chosen []geometry.IntPoint
				for k := 0; k < 2; k++ {
					var choices []geometry.IntPoint
					for _, p := range cells {
						ok := true
						for _, q := range chosen {
							if math.Hypot(float64(p.X-q.X), float64(p.Y-q.Y)) < 240 {
								ok = false
								break
							}
						}
						if ok {
							choices = append(choices, p)
						}
					}
					if len(choices) == 0 {
						break
					}
					pos := choices[a.RNG.Intn(len(choices))]
					chosen = append(chosen, pos)
					objID := a.NewObjectID(arena.ObjectTypeMapObject)
					d.SpawnVent(int(objID), pos, nowMS)
					mc.ActiveVents[int(objID)] = objID
					a.EmitPacket(arena.EncodeSpawnObject(a.SceneID, objID, 10301001, int16(pos.X), int16(pos.Y), 0, 0, 0, 0))
				}
				d.VentDueAt.Set(d.VentDueAt.AtMS + 20000)
			}
		}
		if d.CollapseAt.Active && nowMS >= d.CollapseAt.AtMS-5000 && !d.CollapseWarned {
			mc.ZoneObjectID = a.NewObjectID(arena.ObjectTypeMapObject)
			c := DeathCenter(d.MapID)
			a.EmitPacket(arena.EncodeSpawnObject(a.SceneID, mc.ZoneObjectID, DeathZoneTemplate, int16(c.X), int16(c.Y), 0, 0, 0, 0))
			if d.MapID == 40 {
				a.EmitPacket(encodeNoticePacket("Phóng xạ lan rộng sau 5 giây! Về vùng bảo vệ giữa bản đồ; vẫn phải né địa hỏa."))
			}
		}
		if d.CollapseAt.Active && nowMS >= d.CollapseAt.AtMS && !d.CollapseStarted && d.MapID == 40 {
			a.EmitPacket(encodeNoticePacket("Ngoài vùng bảo vệ: mất 5–10% HP tối đa mỗi giây. Vào vùng xóa mức tăng và làm lộ tàng hình."))
		}

		// Snapshot vent active state before TickDeathHazards to emit 10301002 & removal packets
		prevActive := make(map[int]bool, len(d.Vents))
		prevIDs := make(map[int]geometry.IntPoint, len(d.Vents))
		for _, v := range d.Vents {
			prevActive[v.ID] = v.Active
			prevIDs[v.ID] = v.Pos
		}

		var modeActors []MapModeActor
		actorByID := make(map[int]*arena.TankActor)
		for _, act := range a.ActorsInOrder() {
			if act.IsNPC || act.IsSummon {
				continue
			}
			actorByID[act.ID] = act
			pos := act.PositionAt(nowMS)
			hpCeil, _ := a.DecCtx.CeilInt64(act.HP)
			maxCeil, _ := a.DecCtx.CeilInt64(act.MaxHP)
			modeActors = append(modeActors, MapModeActor{
				ID:           act.ID,
				Camp:         act.Camp,
				Alive:        act.Alive,
				HP:           hpCeil,
				MaxHP:        maxCeil,
				Position:     geometry.IntPoint{X: int(pycompat.Round(pos.X)), Y: int(pycompat.Round(pos.Y))},
				InStasis:     act.InStasis(nowMS),
				Untargetable: act.IsUntargetable(a, nowMS),
			})
		}

		evts := TickDeathHazards(d, modeActors, nowMS)

		// Emit vent visual transitions (10301001 -> 10301002 -> removed)
		curVents := make(map[int]bool, len(d.Vents))
		for _, v := range d.Vents {
			curVents[v.ID] = true
			if v.Active && !prevActive[v.ID] {
				if objID, ok := mc.ActiveVents[v.ID]; ok {
					a.EmitPacket(encodeSceneRemoved(a.SceneID, objID))
				}
				newObjID := a.NewObjectID(arena.ObjectTypeMapObject)
				mc.ActiveVents[v.ID] = newObjID
				a.EmitPacket(arena.EncodeSpawnObject(a.SceneID, newObjID, 10301002, int16(v.Pos.X), int16(v.Pos.Y), 0, 0, 0, 0))
			}
		}
		for id := range prevIDs {
			if !curVents[id] {
				if objID, ok := mc.ActiveVents[id]; ok {
					a.EmitPacket(encodeSceneRemoved(a.SceneID, objID))
					delete(mc.ActiveVents, id)
				}
			}
		}

		// Apply environmental damage from TickDeathHazards
		for _, ev := range evts {
			if act, ok := actorByID[ev.ActorID]; ok && act.Alive && ev.Damage > 0 {
				raw := pycompat.DecimalFromInt(ev.Damage)
				act.Damage(a, act, raw, arena.DamageOptions{
					School:   combatmath.SchoolTrue,
					Periodic: true,
				}, nowMS)
			}
		}

		// Re-check round end
		modeActors = modeActors[:0]
		for _, act := range a.ActorsInOrder() {
			if act.IsNPC || act.IsSummon {
				continue
			}
			hpCeil, _ := a.DecCtx.CeilInt64(act.HP)
			maxCeil, _ := a.DecCtx.CeilInt64(act.MaxHP)
			modeActors = append(modeActors, MapModeActor{
				ID:       act.ID,
				Camp:     act.Camp,
				Alive:    act.Alive,
				HP:       hpCeil,
				MaxHP:    maxCeil,
				Position: act.Position,
			})
		}
		if roundEnded, _ := CheckDeathRound(d, modeActors, nowMS); roundEnded {
			for _, act := range a.ActorsInOrder() {
				if act.IsNPC || act.IsSummon {
					continue
				}
				pos := act.PositionAt(nowMS)
				act.Position = geometry.IntPoint{X: int(pycompat.Round(pos.X)), Y: int(pycompat.Round(pos.Y))}
				act.Motion = nil
				a.EmitPacket(arena.EncodeStopMove(a.SceneID, uint32(act.ID), int16(act.Position.X), int16(act.Position.Y)))
				for _, tmpl := range []uint32{50353, 336302, 4083} {
					instID := a.NewObjectID(arena.ObjectTypeBuff)
					mc.ResultLockIDs = append(mc.ResultLockIDs, introLockEntry{ActorID: act.ID, InstID: instID})
					a.EmitPacket(arena.EncodeBuffAdd(uint32(act.ID), tmpl, instID, 1, uint32(act.ID), 5000))
				}
			}
			if d.RoundWinner > 0 {
				if mc.PK != nil {
					mc.PK.Scores[d.RoundWinner] = d.Scores[d.RoundWinner]
				}
				buf := make([]byte, 4)
				binary.LittleEndian.PutUint32(buf, uint32(d.RoundWinner))
				a.EmitPacket(arena.Packet{MsgID: 1735, Payload: buf})
			} else {
				a.EmitPacket(encodeNoticePacket("Hòa vòng — không cộng cúp. Vòng này sẽ đấu lại sau 5 giây."))
			}
			aliveMsgID, alivePayload := DeathAlivePacket(modeActors)
			a.EmitPacket(arena.Packet{MsgID: aliveMsgID, Payload: alivePayload})
		}
	} else if d.RoundPhase == "result" {
		resetRound, matchFinished := TransitionDeathRound(d, nowMS)
		if matchFinished {
			if mc.PK != nil {
				mc.PK.Winner = d.Winner
			}
			a.FinishWithWinner(d.Winner, nowMS)
			return
		}
		if resetRound {
			mc.resetDeathRound(a, d, nowMS)
		}
	}
}

func (mc *ModeController) resetDeathRound(a *arena.Arena, d *DeathState, nowMS int64) {
	for _, lock := range mc.ResultLockIDs {
		a.EmitPacket(arena.EncodeBuffRemove(uint32(lock.ActorID), lock.InstID))
	}
	mc.ResultLockIDs = nil

	var extraRemoved []uint32
	for _, objID := range mc.ActiveVents {
		extraRemoved = append(extraRemoved, objID)
	}
	mc.ActiveVents = make(map[int]uint32)
	if mc.ZoneObjectID != 0 {
		extraRemoved = append(extraRemoved, mc.ZoneObjectID)
		mc.ZoneObjectID = 0
	}
	rt := mc.Runtime
	if rt != nil && len(rt.Drops) > 0 {
		for _, id := range rt.DropOrder {
			extraRemoved = append(extraRemoved, id)
		}
		for id := range rt.Drops {
			extraRemoved = append(extraRemoved, id)
		}
		rt.Drops = make(map[uint32]DropItem)
		rt.DropOrder = nil
	}

	a.ResetRoundState(extraRemoved, nowMS)
	a.SuppressPackets(func() {
		installMapObjectsAndRobos(a, nowMS)
	})

	a.SetIntroUntil(d.IntroUntil.AtMS)
	a.SetMatchEndDeadline(d.End.AtMS)

	if rt != nil {
		rt.IntroUntil.Set(d.IntroUntil.AtMS)
		rt.IntroBuffs = nil
		rt.IntroBuffsCleared = true
		if rt.Portals != nil {
			for _, p := range rt.Portals.Portals {
				if p != nil {
					p.State = 1
					p.ReadyAt.Clear()
				}
			}
		}
		if airDropMaps[a.MapID] && a.Map != nil && len(a.Map.AirDrops) > 0 {
			rt.AirDropDueAt.Set(d.Begin.AtMS + 60000)
			if a.MapObjects != nil {
				a.MapObjects.AirDropDueAt.Set(d.Begin.AtMS + 60000)
			}
		}
		nextTickMS := nowMS + 50
		rt.NextMapTick.Set(nextTickMS)
		scheduleNextMapTick(a, mc.PK, rt, nextTickMS)
	}

	if mc.PK != nil {
		mc.PK.Begin.Set(d.Begin.AtMS)
		mc.PK.End.Set(d.End.AtMS)
		mc.PK.Contributors = make(map[int]map[int]*DamageCredit)
		mc.PK.Streaks = make(map[int]int)
		mc.PK.Multi = make(map[int]*MultiKillRecord)
	}

	participants := make([]*arena.TankActor, 0, len(a.ActorsInOrder()))
	for _, act := range a.ActorsInOrder() {
		if act == nil || act.IsNPC || act.IsSummon || !act.InRoom {
			continue
		}
		participants = append(participants, act)
	}
	for _, act := range participants {
		for _, pkt := range BuildRespawnPackets(a, mc.PK, act, nowMS) {
			a.EmitPacket(pkt)
		}
	}
	for _, pkt := range StaticModePackets(a, rt, nowMS) {
		a.EmitPacket(pkt)
	}
	if mc.PK != nil {
		for _, p := range mc.PK.ScorePackets(a) {
			a.EmitPacket(p)
		}
	}
	if rt != nil && rt.Portals != nil {
		cmd, body := PortalsSnapshotPacket(rt.Portals)
		a.EmitPacket(arena.Packet{MsgID: cmd, Payload: body})
	}
	a.EmitPacket(encodeDeathRoundPacket(d, a.SceneID))

	for _, act := range participants {
		if act.Behavior != nil {
			act.Behavior.OnSpawn(a, act, nowMS)
		}
		if act.Guild != nil && act.Guild.Eligible {
			arena.SpawnGuildPassives(a, act.Guild, act, nowMS)
		}
		if mapBonusRespawnMaps[a.MapID] && act.Alive {
			applyMapBonusBuffs(a, act, nowMS)
		}
		act.ApplySpawnProtectionBuffs(a, nowMS)
	}
}

// OnModeActorDeath handles Map 1 Maya Chieftain deaths and spider-nest crate openings.
func OnModeActorDeath(a *arena.Arena, pk *PKState, rt *PKRuntime, victim, killer *arena.TankActor, nowMS int64) {
	if a == nil || victim == nil || rt == nil || rt.Maya == nil {
		return
	}
	isChieftain := (victim.Stats != nil && victim.Stats["chieftain"] == "1") || victim.Name == "Tù Trưởng (1 điểm)"
	if isChieftain {
		if camp, pts := rt.Maya.OnChieftainDeath(victim.Camp, nowMS); pts > 0 && pk != nil {
			pk.Scores[camp] += pts
			side := "xanh"
			if camp == 2 {
				side = "đỏ"
			}
			a.EmitPacket(encodeNoticePacket("Phe " + side + " hoàn thành thử thách Tù Trưởng: +3 điểm!"))
			for _, p := range pk.ScorePackets(a) {
				a.EmitPacket(p)
			}
			if pk.Scores[camp] >= StandardPKTargetScore {
				pk.Winner = camp
				a.FinishWithWinner(camp, nowMS)
			}
		}
		return
	}
	if victim.IsMapObject && a.Map != nil && a.Map.Data != nil {
		for _, nest := range a.Map.Data.SpiderNests {
			if victim.Position == nest.Position {
				openSpiderNest(a, nest.Position, nowMS)
				break
			}
		}
	}
}

func openSpiderNest(a *arena.Arena, point geometry.IntPoint, nowMS int64) {
	var occupied []geometry.Point
	for _, act := range a.ActorsInOrder() {
		if act.Alive && !act.IsMapObject {
			occupied = append(occupied, act.PositionAt(nowMS))
		}
	}
	for _, act := range a.ActorsInOrder() {
		mb, ok := act.Behavior.(*MineSpiderBehavior)
		if !ok || mb.Activated || mb.NestPoint != point {
			continue
		}
		var legal []geometry.IntPoint
		for dx := -6; dx <= 6; dx++ {
			for dy := -6; dy <= 6; dy++ {
				p := geometry.IntPoint{X: point.X + 24*dx, Y: point.Y + 24*dy}
				pt := geometry.Point{X: float64(p.X), Y: float64(p.Y)}
				if a.Map != nil {
					if _, hit := a.Map.WallContact(pt, pt, 35.999, nil, false); !a.Map.CanWalkTo(pt) || hit {
						continue
					}
				}
				if !clearLOS(a, pt, pt, nowMS) {
					continue
				}
				clear := true
				for _, q := range occupied {
					if actorDistance(pt, q) < 72 {
						clear = false
						break
					}
				}
				if clear {
					legal = append(legal, p)
				}
			}
		}
		if len(legal) == 0 {
			continue
		}
		sort.SliceStable(legal, func(i, j int) bool {
			di := math.Hypot(float64(legal[i].X-point.X), float64(legal[i].Y-point.Y))
			dj := math.Hypot(float64(legal[j].X-point.X), float64(legal[j].Y-point.Y))
			if di != dj {
				return di < dj
			}
			if legal[i].X != legal[j].X {
				return legal[i].X < legal[j].X
			}
			return legal[i].Y < legal[j].Y
		})
		chosen := legal[0]
		mb.Activate(a, act, chosen, nowMS)
		occupied = append(occupied, geometry.Point{X: float64(chosen.X), Y: float64(chosen.Y)})
	}
}

func loadAINPCStats(decCtx *pycompat.DecimalContext, cat *gamedata.Catalog, templateID int) (gamedata.Row, string, *apd.Decimal, int) {
	stats := gamedata.Row{
		"iHp":       "1000",
		"iArmor":    "0",
		"iEgArmor":  "0",
		"iAttack":   "0",
		"iEgAtk":    "0",
		"iCentesis": "0",
		"iEgCtsis":  "0",
		"iSpeed":    "0",
		"iMp":       "0",
	}
	name := "Objective"
	hpDec := pycompat.DecimalFromInt(1000)
	colorBuff := 0
	if cat == nil {
		return stats, name, hpDec, colorBuff
	}
	row, err := cat.TableRowRef("AINpcTemplate_table.xml", map[string]string{"nTemplateId": strconv.Itoa(templateID)})
	if err != nil {
		return stats, name, hpDec, colorBuff
	}
	if row["szName"] != "" {
		name = row["szName"]
	}
	if arms, aErr := cat.TableRowRef("AINpcArmsTemplate_table.xml", map[string]string{"nTemplateId": row["nArmsId"]}); aErr == nil {
		if cb, cErr := strconv.Atoi(arms["iBuffId1"]); cErr == nil {
			colorBuff = cb
		}
		if lvl, lErr := cat.TableRowRef("AINpcLevelTemplate_table.xml", map[string]string{"nLevelId": row["nLevelId"]}); lErr == nil {
			if lvl["iHp"] != "" {
				stats["iHp"] = lvl["iHp"]
			}
			if lvl["iBdArmor"] != "" {
				stats["iArmor"] = lvl["iBdArmor"]
			}
			if lvl["iEgArmor"] != "" {
				stats["iEgArmor"] = lvl["iEgArmor"]
			}
			if hpVal, _, err1 := apd.NewFromString(lvl["iHp"]); err1 == nil {
				if coef, _, err2 := apd.NewFromString(arms["fHpCoef"]); err2 == nil && decCtx != nil {
					hpDec = new(apd.Decimal)
					_ = decCtx.Mul(hpDec, hpVal, coef)
				} else {
					hpDec = hpVal
				}
			}
		}
	}
	return stats, name, hpDec, colorBuff
}
