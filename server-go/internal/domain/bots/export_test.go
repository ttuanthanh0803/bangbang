package bots

import (
	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/geometry"
)

// BrainOfOrDefault returns the brain for actorID, creating one if missing (for test whitebox verification).
func (c *Controller) BrainOfOrDefault(actorID int) *Brain {
	b, ok := c.brains[actorID]
	if !ok {
		b = &Brain{
			controller: c,
			Path:       make([]geometry.IntPoint, 0, 16),
			LastPos:    make(map[int]geometry.Point, 8),
		}
		c.brains[actorID] = b
	}
	return b
}

// WalkForTest runs c.walk directly for test verification.
func (c *Controller) WalkForTest(a *arena.Arena, actor *arena.TankActor, brain *Brain, dest geometry.Point, nowMS int64) {
	c.walk(a, actor, brain, dest, nowMS)
}

// SelectEliteTargetForTest runs selectEliteTarget directly for test verification.
func SelectEliteTargetForTest(
	a *arena.Arena,
	actor *arena.TankActor,
	brain *Brain,
	cands []ContactSample,
	allies []*arena.TankActor,
	order *TeamOrder,
	nowMS int64,
) ContactSample {
	return selectEliteTarget(a, actor, brain, cands, allies, order, nowMS)
}
