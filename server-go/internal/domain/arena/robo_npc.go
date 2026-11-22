package arena

import (
	"github.com/cockroachdb/apd/v3"

	"github.com/bangbang/server-go/internal/domain/combatmath"
	"github.com/bangbang/server-go/internal/domain/geometry"
)

// RoboBehavior implements the NPC / static map object foundation (server/domain/actions/robo_actions.py)
// using BaseBehavior + MapActorRect capability.
type RoboBehavior struct {
	BaseBehavior
	TemplateID    int
	MapRect       geometry.Rect
	HasMapRect    bool
	RemoveWall    bool
	ShotSkillID   int
	ShotIntervalMS int64 `arena:"non_deadline"`
	ShotSchool    combatmath.School
	ShotDamage    *apd.Decimal
	NextShot      Deadline
	AutoAttack    bool
}

// CollisionRect returns the static axis-aligned footprint when HasMapRect is set.
func (r *RoboBehavior) CollisionRect() (geometry.Rect, bool) {
	return r.MapRect, r.HasMapRect
}

// SyncSpeed disables player S1560 attribute sync packets for static NPCs/robos.
func (*RoboBehavior) OnSpawn(*Arena, *TankActor, int64) {}

// Update periodically fires at the nearest visible enemy actor when AutoAttack is enabled.
func (r *RoboBehavior) Update(a *Arena, self *TankActor, nowMS int64) {
	if !r.AutoAttack || !self.Alive || self.Blocked(a, "attack", nowMS) {
		return
	}
	if r.NextShot.Active && !r.NextShot.Due(nowMS) {
		return
	}
	var target *TankActor
	bestDist := 1e18
	selfPos := self.PositionAt(nowMS)
	for _, cand := range a.ActorsInOrder() {
		if !cand.Alive || cand.Camp == self.Camp || cand.IsUntargetable(a, nowMS) {
			continue
		}
		d := geometry.Dist(selfPos, cand.PositionAt(nowMS))
		if target == nil || d < bestDist || (d == bestDist && cand.ID < target.ID) {
			target = cand
			bestDist = d
		}
	}
	if target == nil {
		return
	}
	interval := r.ShotIntervalMS
	if interval <= 0 {
		interval = 2250
	}
	r.NextShot.Set(nowMS + interval)
	school := r.ShotSchool
	if school == "" {
		school = combatmath.SchoolEnergy
	}
	self.Shoot(a, target.PositionAt(nowMS), ShootOptions{
		SkillTemplate: r.ShotSkillID,
		School:        school,
		Basic:         true,
		Raw:           r.ShotDamage,
	}, nowMS)
}

// OnDeath removes any associated static wall footprint from BattleMap and emits Removed scene event.
func (r *RoboBehavior) OnDeath(a *Arena, self *TankActor, _ *TankActor, _ int64) {
	if r.HasMapRect && r.RemoveWall && a != nil && a.Map != nil {
		a.Map.RemoveObjects([]geometry.Rect{r.MapRect})
	}
	if a != nil {
		a.QueueSceneUpdate().Removed = append(a.QueueSceneUpdate().Removed, uint32(self.ID))
	}
}
