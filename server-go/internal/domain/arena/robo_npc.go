package arena

import (
	"sort"

	"github.com/cockroachdb/apd/v3"

	"github.com/bangbang/server-go/internal/domain/combatmath"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/pycompat"
)

// RoboBehavior implements the NPC / static map object foundation (server/domain/actions/robo_actions.py)
// using BaseBehavior + MapActorRect capability.
type RoboBehavior struct {
	BaseBehavior
	TemplateID     int
	MapRect        geometry.Rect
	HasMapRect     bool
	RemoveWall     bool
	ShotSkillID    int
	ShotIntervalMS int64 `arena:"non_deadline"`
	ShotSchool     combatmath.School
	ShotDamage     *apd.Decimal
	FireRange      float64
	NextShot       Deadline
	AutoAttack     bool

	RoutePoint        int
	InitialRoutePoint int
	RoutePrevious     int
	RouteQueue        []geometry.IntPoint
	registered        bool
}

// NewRoboBehavior creates a default Robo NPC behavior matching server/domain/actions/robo_actions.py.
func NewRoboBehavior(templateID int) *RoboBehavior {
	return &RoboBehavior{
		TemplateID:     templateID,
		ShotSkillID:    1000006,
		ShotIntervalMS: 2250,
		ShotSchool:     combatmath.SchoolEnergy,
		ShotDamage:     pycompat.DecimalFromInt(100),
		FireRange:      480,
	}
}

// NewMayaChieftainBehavior creates a Maya Chieftain NPC behavior matching MayaChieftain in robo_actions.py.
func NewMayaChieftainBehavior(templateID int) *RoboBehavior {
	return &RoboBehavior{
		TemplateID:     templateID,
		ShotSkillID:    1000041,
		ShotIntervalMS: 4000,
		ShotSchool:     combatmath.SchoolPhysical,
		ShotDamage:     pycompat.DecimalFromInt(100),
		FireRange:      480,
	}
}

// CollisionRect returns the static axis-aligned footprint when HasMapRect is set.
func (r *RoboBehavior) CollisionRect() (geometry.Rect, bool) {
	return r.MapRect, r.HasMapRect
}

// RoboState returns the underlying RoboBehavior for behaviors that embed *RoboBehavior.
func (r *RoboBehavior) RoboState() *RoboBehavior {
	return r
}

// RegisterDeadlines registers RoboBehavior deadlines with an Arena registry.
func (r *RoboBehavior) RegisterDeadlines(reg *DeadlineRegistry) {
	if r == nil || reg == nil {
		return
	}
	reg.Register(&r.NextShot)
}

// OnSpawn registers RoboBehavior deadlines and emits S1556 spawn object packet when TemplateID is set.
func (r *RoboBehavior) OnSpawn(a *Arena, self *TankActor, nowMS int64) {
	if a == nil || self == nil {
		return
	}
	if !r.registered {
		a.RegisterDeadline(&r.NextShot)
		r.registered = true
	}
	if r.InitialRoutePoint != 0 {
		r.RoutePoint = r.InitialRoutePoint
	}
	r.RoutePrevious = 0
	r.RouteQueue = nil
	if r.TemplateID > 0 {
		pos := self.PositionAt(nowMS)
		hpCeil, _ := a.DecCtx.CeilInt64(self.HP)
		maxHPCeil, _ := a.DecCtx.CeilInt64(self.MaxHP)
		a.EmitPacket(EncodeSpawnObject(
			a.SceneID,
			uint32(self.ID),
			uint32(r.TemplateID),
			int16(pycompat.Round(pos.X)),
			int16(pycompat.Round(pos.Y)),
			int32(hpCeil),
			uint8(self.Camp),
			int32(maxHPCeil),
			uint32(self.OwnerID),
		))
	}
}

// Cast executes a Robo shot (3-shot burst: 1 immediate, +300ms, +600ms) matching RoboActions.cast.
func (r *RoboBehavior) Cast(a *Arena, self *TankActor, req CastRequest, nowMS int64) bool {
	if req.Slot != 0 || !self.Alive || self.Blocked(a, "attack", nowMS) {
		return false
	}
	cdSlot, ok := self.Cooldowns.Get(0)
	if ok && cdSlot.End.Active && cdSlot.End.AtMS > nowMS {
		return false
	}
	if r.NextShot.Active && !r.NextShot.Due(nowMS) {
		return false
	}
	start := self.PositionAt(nowMS)
	dest := geometry.Point{X: float64(req.Dest.X), Y: float64(req.Dest.Y)}
	if dest.X == start.X && dest.Y == start.Y {
		return false
	}

	interval := r.ShotIntervalMS
	if interval <= 0 {
		interval = 2250
	}
	if !ok {
		cdSlot = &CooldownSlot{Slot: 0}
		self.Cooldowns.Set(0, cdSlot)
	}
	cdSlot.End.Set(nowMS + interval)
	r.NextShot.Set(nowMS + interval)

	skillID := r.ShotSkillID
	if skillID <= 0 {
		skillID = 1000006
	}
	school := r.ShotSchool
	if school == "" {
		school = combatmath.SchoolEnergy
	}
	rawD := r.ShotDamage
	if rawD == nil {
		rawD = pycompat.DecimalFromInt(100)
	}

	// Shot 1: fired immediately
	self.Shoot(a, dest, ShootOptions{
		SkillTemplate: skillID,
		School:        school,
		Basic:         true,
		Raw:           rawD,
	}, nowMS)

	// Burst shots: 2 additional shots at offset +300ms and +600ms
	gen := self.Generation
	targetDest := dest
	selfID := self.ID
	for _, offset := range []int64{300, 600} {
		a.Queue(nowMS+offset, func(ar *Arena, curMS int64) {
			cur, exists := ar.Actor(selfID)
			if !exists || cur.Generation != gen || !cur.Alive || cur.Blocked(ar, "attack", curMS) {
				return
			}
			curStart := cur.PositionAt(curMS)
			if curStart.X == targetDest.X && curStart.Y == targetDest.Y {
				return
			}
			cur.Shoot(ar, targetDest, ShootOptions{
				SkillTemplate: skillID,
				School:        school,
				Basic:         true,
				Raw:           rawD,
			}, curMS)
		})
	}
	return true
}

// CooldownPacket returns nil so NPC robos do not emit player S1572 cooldown packets.
func (*RoboBehavior) CooldownPacket(*Arena, *TankActor, int, int64) *Packet {
	return nil
}

// Update periodically fires at the nearest visible enemy actor within FireRange when AutoAttack is enabled.
func (r *RoboBehavior) Update(a *Arena, self *TankActor, nowMS int64) {
	if !r.AutoAttack || !self.Alive || self.Blocked(a, "attack", nowMS) {
		return
	}
	if r.NextShot.Active && !r.NextShot.Due(nowMS) {
		return
	}
	fireRange := r.FireRange
	if fireRange <= 0 {
		fireRange = 480
	}
	var target *TankActor
	bestDist := fireRange + 0.001
	selfPos := self.PositionAt(nowMS)
	for _, cand := range a.ActorsInOrder() {
		if !cand.Alive || cand.Camp == self.Camp || cand.IsUntargetable(a, nowMS) {
			continue
		}
		// Stealth check: invisible buff (26) without revealed buff (32)
		types := cand.BuffTypes(a, nowMS)
		if _, invis := types[26]; invis {
			if _, revealed := types[32]; !revealed {
				continue
			}
		}
		d := geometry.Dist(selfPos, cand.PositionAt(nowMS))
		if d <= fireRange && (target == nil || d < bestDist || (d == bestDist && cand.ID < target.ID)) {
			target = cand
			bestDist = d
		}
	}
	if target == nil {
		return
	}
	targetPos := target.PositionAt(nowMS)
	if targetPos.X == selfPos.X && targetPos.Y == selfPos.Y {
		return
	}
	r.Cast(a, self, CastRequest{
		Slot:  0,
		Start: geometry.IntPoint{X: int(pycompat.Round(selfPos.X)), Y: int(pycompat.Round(selfPos.Y))},
		Dest:  geometry.IntPoint{X: int(pycompat.Round(targetPos.X)), Y: int(pycompat.Round(targetPos.Y))},
	}, nowMS)
}

// rebuildMapGeometry collects all dead map-object/turret/robo obstacle rects and updates BattleMap,
// matching map_objects.py::rebuild_geometry so later deaths never restore earlier destroyed walls.
func rebuildMapGeometry(a *Arena) {
	if a == nil || a.Map == nil {
		return
	}
	var removed []geometry.Rect
	for _, act := range a.ActorsInOrder() {
		if act == nil || act.Alive {
			continue
		}
		switch b := act.Behavior.(type) {
		case *RoboBehavior:
			if b.HasMapRect && b.RemoveWall {
				removed = append(removed, b.MapRect)
			}
		case *TurretBehavior:
			if b.HasMapRect && b.RemoveWall {
				removed = append(removed, b.MapRect)
			}
		case *MapObjectBehavior:
			if b.HasMapRect && b.RemoveWall {
				removed = append(removed, b.MapRect)
			}
		}
	}
	a.Map.RemoveObjects(removed)
	if a.onGeometryChange != nil {
		a.onGeometryChange(a)
	}
}

// OnDeath removes any associated static wall footprint from BattleMap and emits Removed scene event.
func (r *RoboBehavior) OnDeath(a *Arena, self *TankActor, _ *TankActor, _ int64) {
	if r.HasMapRect && r.RemoveWall {
		rebuildMapGeometry(a)
	}
	if a != nil {
		a.QueueSceneUpdate().Removed = append(a.QueueSceneUpdate().Removed, uint32(self.ID))
	}
}

// =============================================================================
// Turret & Static Map Object Behaviors (server/domain/battle/map_objects.py)
// =============================================================================

// TurretShotContext tracks consecutive hits and result timeouts for turret homing projectiles.
type TurretShotContext struct {
	Serial int
	Hit    bool
}

// TurretBehavior implements defensive structure / turret AI (server/domain/battle/map_objects.py).
type TurretBehavior struct {
	BaseBehavior
	TemplateID     int
	MapRect        geometry.Rect
	HasMapRect     bool
	RemoveWall     bool
	SkillID        int
	IntervalMS     int64 `arena:"non_deadline"`
	FireRange      float64
	AttackDamage   *apd.Decimal
	UnlockedBy     []int // Prerequisite structure IDs that must be destroyed to unlock damage
	NextShot       Deadline
	ShotLifetimeMS int64 `arena:"non_deadline"`

	TargetKey  ActorGenKey
	Hits       int
	ShotSerial int
	registered bool
}

// NewTurretBehavior creates a TurretBehavior with standard defaults.
func NewTurretBehavior(templateID, skillID int, intervalMS int64, fireRange float64, damage *apd.Decimal) *TurretBehavior {
	if skillID <= 0 {
		skillID = 301
	}
	if intervalMS <= 0 {
		intervalMS = 1500
	}
	if fireRange <= 0 {
		fireRange = 600
	}
	return &TurretBehavior{
		TemplateID:     templateID,
		SkillID:        skillID,
		IntervalMS:     intervalMS,
		FireRange:      fireRange,
		AttackDamage:   damage,
		ShotLifetimeMS: 480,
	}
}

// CollisionRect returns the static footprint.
func (t *TurretBehavior) CollisionRect() (geometry.Rect, bool) {
	return t.MapRect, t.HasMapRect
}

// CCImmune returns true (turrets are immune to all crowd control).
func (*TurretBehavior) CCImmune(*Arena, *TankActor, bool, int64) bool {
	return true
}

// RejectBuff returns true (turrets reject all incoming buffs).
func (*TurretBehavior) RejectBuff(*Arena, *TankActor, BuffSpec, int64) bool {
	return true
}

// IsLocked reports whether the turret is still shielded by alive prerequisite structures.
func (t *TurretBehavior) IsLocked(a *Arena) bool {
	if a == nil {
		return false
	}
	for _, id := range t.UnlockedBy {
		if actor, ok := a.Actor(id); ok && actor.Alive {
			return true
		}
	}
	return false
}

// DamageImmune protects the turret from damage while locked by prerequisites.
func (t *TurretBehavior) DamageImmune(a *Arena, self, src *TankActor, opts DamageOptions, nowMS int64) bool {
	return t.IsLocked(a)
}

// RegisterDeadlines registers TurretBehavior deadlines with an Arena registry.
func (t *TurretBehavior) RegisterDeadlines(reg *DeadlineRegistry) {
	if t == nil || reg == nil {
		return
	}
	reg.Register(&t.NextShot)
}

// OnSpawn registers TurretBehavior deadlines with the Arena's ShiftAll registry.
func (t *TurretBehavior) OnSpawn(a *Arena, _ *TankActor, _ int64) {
	if a == nil || t.registered {
		return
	}
	a.RegisterDeadline(&t.NextShot)
	t.registered = true
}

// Update scans for nearest enemy within FireRange, fires homing projectiles, and tracks 5 consecutive hit bonus.
func (t *TurretBehavior) Update(a *Arena, self *TankActor, nowMS int64) {
	if a == nil || self == nil || !self.Alive || self.Blocked(a, "attack", nowMS) {
		return
	}
	if t.NextShot.Active && !t.NextShot.Due(nowMS) {
		return
	}
	fireRange := t.FireRange
	if fireRange <= 0 {
		fireRange = 600
	}
	selfPos := self.PositionAt(nowMS)
	var target *TankActor
	bestDist := fireRange + 0.001
	for _, cand := range a.ActorsInOrder() {
		if !cand.Alive || cand.Camp == self.Camp || cand.Camp < 1 || cand.Camp > 2 || cand.IsUntargetable(a, nowMS) {
			continue
		}
		if _, ok := cand.Behavior.(*MapObjectBehavior); ok {
			continue
		}
		if _, ok := cand.Behavior.(*TurretBehavior); ok {
			continue
		}
		// Stealth check: buff 26 (invisible) without buff 32 (revealed)
		types := cand.BuffTypes(a, nowMS)
		if _, invis := types[26]; invis {
			if _, revealed := types[32]; !revealed {
				continue
			}
		}
		if a.MapID == 1 {
			visible := VisibleFrom(a, self, cand, nowMS)
			if !visible {
				for _, scout := range a.ActorsInOrder() {
					if scout.Alive && scout.Camp == self.Camp && !scout.IsNPC && VisibleFrom(a, scout, cand, nowMS) {
						visible = true
						break
					}
				}
			}
			if !visible {
				continue
			}
		}
		dest := cand.PositionAt(nowMS)
		d := geometry.Dist(selfPos, dest)
		if d <= 0 || d > fireRange {
			continue
		}
		if rects := a.WaterWallRects(nowMS); len(rects) > 0 {
			if _, hit := geometry.RectContact(selfPos, dest, rects, 0); hit {
				continue
			}
		}
		if target == nil || d < bestDist || (d == bestDist && cand.ID < target.ID) {
			target = cand
			bestDist = d
		}
	}
	if target == nil {
		return
	}
	targetPos := target.PositionAt(nowMS)
	key := ActorGenKey{ID: target.ID, Generation: target.Generation}
	if t.TargetKey != key {
		t.TargetKey = key
		t.Hits = 0
	}
	interval := t.IntervalMS
	if interval <= 0 {
		interval = 1500
	}
	t.NextShot.Set(nowMS + interval)
	t.ShotSerial++
	currentSerial := t.ShotSerial
	ctx := &TurretShotContext{Serial: currentSerial, Hit: false}

	raw := t.AttackDamage
	if raw == nil {
		raw = pycompat.DecimalFromInt(100)
	}
	if t.Hits >= 5 {
		var boosted apd.Decimal
		_ = a.DecCtx.Mul(&boosted, raw, pycompat.MustDecimal("1.2"))
		raw = &boosted
	}

	skillID := t.SkillID
	if skillID <= 0 {
		skillID = 301
	}
	var shootTarget *TankActor
	if skillID == 301 {
		shootTarget = target
	}
	self.Shoot(a, targetPos, ShootOptions{
		SkillTemplate: skillID,
		School:        combatmath.SchoolPhysical,
		Basic:         true,
		Raw:           raw,
		ThroughWalls:  true,
		Target:        shootTarget,
		Context:       ctx,
	}, nowMS)

	lifetime := t.ShotLifetimeMS
	if lifetime <= 0 {
		lifetime = 480
	}
	selfID := self.ID
	var checkResult func(ar *Arena, curMS int64)
	checkResult = func(ar *Arena, curMS int64) {
		cur, ok := ar.Actor(selfID)
		if !ok || !cur.Alive {
			return
		}
		tb, ok := cur.Behavior.(*TurretBehavior)
		if !ok || tb.ShotSerial != currentSerial || ctx.Hit {
			return
		}
		for _, p := range ar.ActiveProjectiles() {
			if p.TargetID != 0 && p.SkillTemplate == 301 && p.Context == ctx {
				ar.Queue(curMS+480, checkResult)
				return
			}
		}
		tb.Hits = 0
	}
	a.Queue(nowMS+lifetime, checkResult)
}

// HandleFlight extends homing turret missile (skill 301) lifetime while the target remains present,
// or expires the missile if the target dies/vanishes/enters stasis (map_objects.py::_flight).
func (t *TurretBehavior) HandleFlight(a *Arena, _ *TankActor, proj *FlightProjectile, nowMS int64) bool {
	if proj != nil && proj.TargetID != 0 && proj.SkillTemplate == 301 {
		target, ok := a.Actor(proj.TargetID)
		if !ok || target.Generation != proj.TargetGeneration || !MissileTargetPresent(a, target, nowMS) {
			a.UnregisterProjectile(proj.ID)
			a.QueueSceneUpdate().ExpiredBullets = append(a.QueueSceneUpdate().ExpiredBullets, proj.ID)
			return true
		}
		proj.Finish.Set(nowMS + 480)
	}
	return false
}

// ProjectileTargetable verifies whether target can be hit by turret projectiles (map_objects.py::projectile_targetable).
func (t *TurretBehavior) ProjectileTargetable(a *Arena, proj *FlightProjectile, target *TankActor, nowMS int64) bool {
	if _, ok := target.Behavior.(*MapObjectBehavior); ok {
		return false
	}
	if proj != nil && proj.TargetID != 0 && proj.SkillTemplate == 301 {
		return MissileTargetPresent(a, target, nowMS)
	}
	return !target.IsUntargetable(a, nowMS)
}

// OnBulletHit increments consecutive hits counter up to 5 on target hit.
func (t *TurretBehavior) OnBulletHit(a *Arena, self, target *TankActor, proj *FlightProjectile, out HitOutcome, nowMS int64) {
	if proj == nil {
		return
	}
	ctx, ok := proj.Context.(*TurretShotContext)
	if !ok || ctx == nil {
		return
	}
	ctx.Hit = true
	if self.Alive && ctx.Serial == t.ShotSerial {
		key := ActorGenKey{ID: target.ID, Generation: target.Generation}
		if t.TargetKey != key {
			t.TargetKey = key
			t.Hits = 0
		}
		if t.Hits < 5 {
			t.Hits++
		}
	}
}

// OnDeath removes collision rect and emits Removed scene packet.
func (t *TurretBehavior) OnDeath(a *Arena, self *TankActor, _ *TankActor, _ int64) {
	if t.HasMapRect && t.RemoveWall {
		rebuildMapGeometry(a)
	}
	if a != nil {
		a.QueueSceneUpdate().Removed = append(a.QueueSceneUpdate().Removed, uint32(self.ID))
	}
}

// MapObjectBehavior implements destructible scenery, crates, repair boxes, and barriers (server/domain/battle/map_objects.py).
type MapObjectBehavior struct {
	BaseBehavior
	TemplateID       int
	MapRect          geometry.Rect
	HasMapRect       bool
	RemoveWall       bool
	OrdinaryObstacle bool // Ordinary obstacles take 25% max HP per hit (4 hits to destroy)
	RepairBox        bool
	Base             bool
	Explosion        *geometry.MapNPCExplosion
	ScriptRemoves    []int
	SpiderNest       int
	UnlockedBy       []int
	PvEGate          bool
	PvEAmbush        bool
	PvEBombOnly      bool

	RepairActive    bool
	RepairSerial    int
	RepairTargetID  int
	RepairTargetGen int
	RepairAmount    *apd.Decimal
}

// NewMapObjectBehavior creates a MapObjectBehavior with specified collision rect.
func NewMapObjectBehavior(templateID int, rect geometry.Rect, ordinary bool) *MapObjectBehavior {
	return &MapObjectBehavior{
		TemplateID:       templateID,
		MapRect:          rect,
		HasMapRect:       true,
		RemoveWall:       true,
		OrdinaryObstacle: ordinary,
	}
}

// CollisionRect returns the static obstacle collision rect.
func (m *MapObjectBehavior) CollisionRect() (geometry.Rect, bool) {
	return m.MapRect, m.HasMapRect
}

// CCImmune returns true (static scenery is immune to crowd control).
func (*MapObjectBehavior) CCImmune(*Arena, *TankActor, bool, int64) bool {
	return true
}

// RejectBuff rejects all incoming buffs except self buff 40001 on repair boxes.
func (m *MapObjectBehavior) RejectBuff(_ *Arena, self *TankActor, spec BuffSpec, _ int64) bool {
	if m.RepairBox && self != nil && spec.SourceID == self.ID && spec.TemplateID == 40001 {
		return false
	}
	return true
}

// CancelRepair stops any active repair channel and clears buffs 40001 and 10.
func (m *MapObjectBehavior) CancelRepair(a *Arena, self *TankActor, nowMS int64) {
	if !m.RepairActive || a == nil || self == nil {
		return
	}
	targetID := m.RepairTargetID
	targetGen := m.RepairTargetGen
	m.RepairActive = false
	m.RepairTargetID = 0
	m.RepairTargetGen = 0
	m.RepairAmount = nil
	self.RemoveBuffByTemplate(a, 40001, nowMS)
	if target, ok := a.Actor(targetID); ok && target.Generation == targetGen {
		target.RemoveBuffByTemplate(a, 10, nowMS)
	}
}

// StartRepair begins a 5-second repair channel onto target restoring 10% MaxHP per second.
func (m *MapObjectBehavior) StartRepair(a *Arena, self, target *TankActor, nowMS int64) {
	if a == nil || self == nil || target == nil || !self.Alive || !target.Alive {
		return
	}
	m.RepairSerial++
	serial := m.RepairSerial
	m.RepairActive = true
	m.RepairTargetID = target.ID
	m.RepairTargetGen = target.Generation
	var amt apd.Decimal
	_ = a.DecCtx.Mul(&amt, target.MaxHP, pycompat.MustDecimal("0.1"))
	m.RepairAmount = &amt
	target.RepairReadyAt.Set(nowMS + 15000)

	self.ApplyBuff(a, BuffSpec{TemplateID: 40001, SourceID: self.ID, DurationMS: 5000, HasDuration: true}, nowMS)
	target.ApplyBuff(a, BuffSpec{TemplateID: 10, SourceID: self.ID, DurationMS: 5000, HasDuration: true}, nowMS)
	target.ApplyBuff(a, BuffSpec{TemplateID: 11, SourceID: self.ID, DurationMS: 15000, HasDuration: true}, nowMS)

	boxID := self.ID
	for count := 1; count <= 5; count++ {
		c := count
		a.Queue(nowMS+int64(count)*1000, func(ar *Arena, curMS int64) {
			box, ok := ar.Actor(boxID)
			if !ok {
				return
			}
			beh, ok := box.Behavior.(*MapObjectBehavior)
			if !ok || !beh.RepairActive || beh.RepairSerial != serial {
				return
			}
			tgt, ok := ar.Actor(beh.RepairTargetID)
			if !box.Alive || !ok || !tgt.Alive || tgt.Generation != beh.RepairTargetGen {
				beh.CancelRepair(ar, box, curMS)
				return
			}
			if beh.RepairAmount != nil {
				_, _ = tgt.RestoreHP(ar, beh.RepairAmount, box, curMS)
			}
			if c == 5 {
				beh.CancelRepair(ar, box, curMS)
			}
		})
	}
}

// IsLocked reports whether this object is still protected by prerequisite actors.
func (m *MapObjectBehavior) IsLocked(a *Arena) bool {
	if a == nil {
		return false
	}
	for _, id := range m.UnlockedBy {
		if actor, ok := a.Actor(id); ok && actor.Alive {
			return true
		}
	}
	return false
}

// DamageImmune protects the object if it is a PvE gate, bomb-only barrier, or locked by prerequisites.
func (m *MapObjectBehavior) DamageImmune(a *Arena, self, src *TankActor, opts DamageOptions, nowMS int64) bool {
	return m.PvEGate || m.PvEBombOnly || m.IsLocked(a)
}

// LimitHit ensures ordinary obstacles lose at most 25% of MaxHP per hit (server/domain/battle/map_objects.py:189).
func (m *MapObjectBehavior) LimitHit(a *Arena, self *TankActor, amount *apd.Decimal, src *TankActor, opts DamageOptions, nowMS int64) *apd.Decimal {
	if !m.OrdinaryObstacle || a == nil || self == nil || self.MaxHP == nil {
		return amount
	}
	quarter := cloneDecimal(self.MaxHP)
	var q apd.Decimal
	if err := a.DecCtx.Mul(&q, quarter, pycompat.MustDecimal("0.25")); err == nil {
		quarter = &q
	}
	if amount.Cmp(quarter) > 0 {
		return quarter
	}
	return amount
}

// OnDeath removes collision rect, clears repair/linked objects, triggers explosion, and emits Removed scene packet.
func (m *MapObjectBehavior) OnDeath(a *Arena, self *TankActor, killer *TankActor, nowMS int64) {
	if a == nil || self == nil {
		return
	}
	if m.Base {
		return
	}
	m.CancelRepair(a, self, nowMS)
	a.QueueSceneUpdate().Removed = append(a.QueueSceneUpdate().Removed, uint32(self.ID))
	for _, inst := range m.ScriptRemoves {
		linkedID := (3 << 26) | inst
		if obj, ok := a.Actor(linkedID); ok && obj.Alive {
			obj.HP = pycompat.DecimalFromInt(0)
			obj.Alive = false
			a.QueueSceneUpdate().Removed = append(a.QueueSceneUpdate().Removed, uint32(obj.ID))
		}
	}
	if m.HasMapRect && m.RemoveWall {
		rebuildMapGeometry(a)
	}
	if m.Explosion != nil && m.Explosion.Damage > 0 && m.Explosion.Radius > 0 {
		water := a.WaterWallRects(nowMS)
		var targets []*TankActor
		for _, target := range a.ActorsInOrder() {
			if target == nil || target.ID == self.ID || !target.Alive || !target.IsAreaTargetable(a, nowMS) {
				continue
			}
			dest := target.PositionAt(nowMS)
			if geometry.Dist(geometry.Point{X: float64(self.Position.X), Y: float64(self.Position.Y)}, dest) > float64(m.Explosion.Radius) {
				continue
			}
			var exclude []geometry.Rect
			if mr, ok := target.Behavior.(MapActorRect); ok {
				if r, has := mr.CollisionRect(); has {
					exclude = []geometry.Rect{r}
				}
			}
			selfPt := geometry.Point{X: float64(self.Position.X), Y: float64(self.Position.Y)}
			if _, hit := a.Map.WallContact(selfPt, dest, 0, exclude, false); hit {
				continue
			}
			if _, hit := geometry.RectContact(selfPt, dest, water, 0); hit {
				continue
			}
			targets = append(targets, target)
		}
		sort.SliceStable(targets, func(i, j int) bool {
			return targets[i].ID < targets[j].ID
		})
		breaker := killer
		if self.HasDamageCredit {
			if b, ok := a.Actor(self.DamageCreditID); ok {
				breaker = b
			}
		}
		rawDmg := pycompat.DecimalFromInt(int64(m.Explosion.Damage))
		for _, target := range targets {
			creditID := uint32(self.ID)
			if breaker != nil && (target.IsMapObject || breaker.Camp != target.Camp) {
				creditID = uint32(breaker.ID)
			}
			_, _ = self.Damage(a, target, rawDmg, DamageOptions{
				School:           combatmath.SchoolPhysical,
				AllowFriendly:    true,
				CreditOverrideID: creditID,
			}, nowMS)
		}
	}
}
