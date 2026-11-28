package bots

import (
	"encoding/binary"
	"math"
	"sort"
	"strconv"

	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/combatmath"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/domain/modes"
	"github.com/bangbang/server-go/internal/protocol"
	"github.com/bangbang/server-go/internal/pycompat"
)

// Policy identifies the frozen per-camp or per-match Bot AI controller variant.
type Policy = string

var localLegacyMapSet = map[int]bool{
	1: true, 4: true, 17: true, 18: true, 19: true, 20: true, 21: true, 34: true, 35: true, 36: true,
}

func localLegacyMap(mapID int) bool {
	return localLegacyMapSet[mapID]
}

// ContactSample stores a delayed enemy observation with velocity & elite metadata.
type ContactSample struct {
	ID                 int
	Generation         int
	Pos                geometry.Point
	VelX               float64
	VelY               float64
	HP                 float64
	ObservedAt         arena.Deadline
	Robo               bool
	Objective          bool
	Barrier            bool
	Structure          bool
	IsSummon           bool
	BombCart           bool
	TurretRect         geometry.Rect
	EliteGuarded       bool
	EliteShield        float64
	ControlRemainingMS int64 `arena:"non_deadline"`
	ProjectileGuardMS  int64 `arena:"non_deadline"`
	TrackStability     float64

	// Per-tank delayed observation fields (bot_ai03..20.observation)
	Marks            int
	Controlled       bool
	CCImmune         bool
	NPCTarget        bool
	HPRaw            float64
	CopyTankID       int
	MarkMatch        bool
	Frozen           bool
	Airborne         bool
	TransformerE     bool
	TransformerR     bool
	TransformerCombo bool
	DoraE            bool
	DoraSpace        bool
	CaoHeld          bool
	ZhugeLift        bool
	ZhugeWind        bool
	TimeSleep        bool
	MagnetoLift      bool

	EliteTankID int
	EliteRange  int
}

// Brain holds per-actor delayed memory, pathing state, and PRO execution state.
type Brain struct {
	controller *Controller

	Generation            int
	NoticeAt              arena.Deadline
	RepathAt              arena.Deadline
	AvoidUntil            arena.Deadline
	AvoidRepathAt         arena.Deadline
	RepairCheck           arena.Deadline
	EliteRetreatUntil     arena.Deadline
	EliteTargetUntil      arena.Deadline
	EliteTargetGeneration int
	EliteMicroPolicy      string

	HasGoal bool
	Goal    geometry.Point

	HasRepairGoal bool
	RepairBoxID   int
	RepairGoal    geometry.Point

	HasTarget bool
	TargetID  int

	Path []geometry.IntPoint

	Observations []ContactSample
	Bullets      []BulletSample
	Hazards      []HazardSample

	LastPos   map[int]geometry.Point
	LastObsAt arena.Deadline

	RouteBlocker    *RouteBlocker
	FirePlan        FirePlan
	EliteNativeGoal bool
	IsolatedContact bool
	EliteTask       string
	HasHoldCenter   bool
	HoldCenter      geometry.Point
	HoldRadius      float64
	AdvanceIndex    int
}

// SetGoal updates Brain's current movement goal.
func (b *Brain) SetGoal(pt geometry.Point) {
	if !b.HasGoal || geometry.Dist(b.Goal, pt) > 96 {
		b.RepathAt.Set(0)
	}
	b.HasGoal = true
	b.Goal = pt
}

// Controller manages Bot AI decision ticks across all non-human actors in an Arena.
type Controller struct {
	arena        *arena.Arena
	nav          *Navigation
	teamwork     TeamDirector
	campPolicy   map[int]Policy
	defPolicy    Policy
	brains       map[int]*Brain
	shiftAnchor  arena.Deadline
	lastAnchorMS int64 `arena:"non_deadline"`
}

// NewController creates a deterministic Bot AI controller for Arena a.
func NewController(a *arena.Arena, defPolicy Policy, campPolicy map[int]Policy) *Controller {
	if defPolicy != PolicyElite {
		defPolicy = PolicyLegacy
	}
	cp := make(map[int]Policy, len(campPolicy))
	for k, v := range campPolicy {
		if v == PolicyElite {
			cp[k] = PolicyElite
		} else {
			cp[k] = PolicyLegacy
		}
	}
	var nav *Navigation
	if a != nil && a.Map != nil {
		nav = NewNavigation(a.Map)
	}
	c := &Controller{
		arena:      a,
		nav:        nav,
		campPolicy: cp,
		defPolicy:  defPolicy,
		brains:     make(map[int]*Brain, 10),
	}
	if a != nil {
		a.SetGeometryChangeHook(func(_ *arena.Arena) {
			if c.nav != nil {
				c.nav.RemoveObstacles()
			}
			for _, br := range c.brains {
				br.RepathAt.Set(0)
				br.Path = nil
			}
		})
	}
	c.shiftAnchor.Set(0)
	c.lastAnchorMS = 0
	if a != nil {
		a.RegisterDeadline(
			&c.shiftAnchor,
			&c.teamwork.camps[1].PlanAt,
			&c.teamwork.camps[1].OrderUntil,
			&c.teamwork.camps[2].PlanAt,
			&c.teamwork.camps[2].OrderUntil,
		)
	}
	return c
}

// PolicyFor resolves the frozen AI policy for actor.
func (c *Controller) PolicyFor(actor *arena.TankActor) Policy {
	if actor == nil || actor.Human || actor.IsNPC || actor.IsSummon {
		return PolicyLegacy
	}
	if c.campPolicy != nil {
		if p, ok := c.campPolicy[actor.Camp]; ok {
			return p
		}
	}
	return c.defPolicy
}

// BrainOf returns the Brain associated with actorID if initialized.
func (c *Controller) BrainOf(actorID int) (*Brain, bool) {
	b, ok := c.brains[actorID]
	return b, ok
}

func (c *Controller) ensureBrain(a *arena.Arena, actor *arena.TankActor, nowMS int64) *Brain {
	b, ok := c.brains[actor.ID]
	if !ok {
		b = &Brain{
			controller: c,
			Generation: actor.Generation,
			LastPos:    make(map[int]geometry.Point, 8),
		}
		b.NoticeAt.Set(nowMS + int64(180+a.RNG.Intn(171)))
		a.RegisterDeadline(&b.NoticeAt, &b.RepathAt, &b.AvoidUntil, &b.AvoidRepathAt, &b.RepairCheck, &b.EliteRetreatUntil, &b.EliteTargetUntil, &b.LastObsAt, &b.FirePlan.ObservedAt, &b.FirePlan.Contact.ObservedAt)
		c.brains[actor.ID] = b
		return b
	}
	if b.Generation != actor.Generation {
		b.Generation = actor.Generation
		b.NoticeAt.Set(nowMS + 250)
		b.RepathAt.Set(0)
		b.AvoidUntil.Set(0)
		b.AvoidRepathAt.Set(0)
		b.RepairCheck.Set(0)
		b.EliteRetreatUntil.Set(0)
		b.EliteTargetUntil.Set(0)
		b.EliteTargetGeneration = 0
		b.EliteMicroPolicy = ""
		b.LastObsAt.Set(0)
		b.HasGoal = false
		b.HasRepairGoal = false
		b.RepairBoxID = 0
		b.HasTarget = false
		b.Path = nil
		b.Observations = nil
		b.Bullets = nil
		b.Hazards = nil
		clear(b.LastPos)
		b.RouteBlocker = nil
		b.FirePlan.Active = false
		b.FirePlan.Generation = 0
		b.FirePlan.Contacts = nil
		b.FirePlan.ObservedAt.Clear()
		b.FirePlan.Contact.ObservedAt.Clear()
		b.EliteNativeGoal = false
		b.IsolatedContact = false
		b.EliteTask = ""
		b.HasHoldCenter = false
		b.HoldRadius = 0
		b.AdvanceIndex = 0
	}
	return b
}

func (c *Controller) syncDeadlineShift() {
	delta := c.shiftAnchor.AtMS - c.lastAnchorMS
	if delta == 0 {
		return
	}
	for _, b := range c.brains {
		for i := range b.Observations {
			b.Observations[i].ObservedAt.Shift(delta)
		}
		for i := range b.Bullets {
			b.Bullets[i].ObservedAt.Shift(delta)
		}
		for i := range b.Hazards {
			b.Hazards[i].ObservedAt.Shift(delta)
		}
		for i := range b.FirePlan.Contacts {
			b.FirePlan.Contacts[i].ObservedAt.Shift(delta)
		}
	}
	for camp := 1; camp <= 2; camp++ {
		pl := &c.teamwork.camps[camp]
		for i := range pl.Contacts {
			pl.Contacts[i].ObservedAt.Shift(delta)
		}
		for i := range pl.Orders {
			pl.Orders[i].FocusObservedAt.Shift(delta)
		}
	}
	c.lastAnchorMS = c.shiftAnchor.AtMS
}

// SetModeStates updates live game mode states for TeamDirector coordination.
func (c *Controller) SetModeStates(occupy *modes.OccupyState, base *modes.BaseState, escort *modes.EscortState, cow *modes.CowState, scores [3]int) {
	if c != nil {
		c.teamwork.Occupy = occupy
		c.teamwork.Base = base
		c.teamwork.Escort = escort
		c.teamwork.Cow = cow
		c.teamwork.PKScores = scores
	}
}

// SetMayaQuest sets the active MayaQuest instance on TeamDirector for Map 1 chieftain planning.
func (c *Controller) SetMayaQuest(mq *modes.MayaQuest) {
	if c != nil {
		c.teamwork.MayaQuest = mq
	}
}

// Tick executes one simulation-tick pass over all AI-controlled actors in Arena order.
func (c *Controller) Tick(a *arena.Arena, nowMS int64) {
	if a == nil || c.nav == nil {
		return
	}
	c.syncDeadlineShift()
	actors := a.ActorsInOrder()
	for _, actor := range actors {
		if !actor.InRoom || actor.Human || !actor.Alive || actor.IsSummon {
			continue
		}
		if actor.IsNPC {
			if rp, ok := actor.Behavior.(interface{ RoboState() *arena.RoboBehavior }); ok && rp.RoboState() != nil {
				c.tickRobo(a, actor, rp.RoboState(), nowMS)
			}
			continue
		}
		brain := c.ensureBrain(a, actor, nowMS)
		policy := c.PolicyFor(actor)

		if nowMS >= brain.NoticeAt.AtMS {
			seen := brain.Observations
			if policy == PolicyElite {
				c.eliteDecide(a, actor, brain, seen, nowMS)
				if a.Finished() {
					break
				}
				PrepareHeldFire(a, actor, brain, seen, nowMS)
			} else {
				c.legacyDecide(a, actor, brain, seen, nowMS)
			}
			_ = GuildDecide(a, actor, brain, seen, nowMS)
			if policy == PolicyElite {
				if a.Finished() {
					break
				}
				c.eliteEvade(a, actor, brain, nowMS)
			} else {
				c.legacyEvade(a, actor, brain, nowMS)
			}
			// Sample new observations strictly AFTER acting on old observations.
			if policy == PolicyElite {
				brain.Observations = c.ObserveElite(a, actor, brain, nowMS)
				brain.Hazards = ObserveHazardsWithPrior(a, actor, brain.Hazards, nowMS)
			} else {
				brain.Observations = c.Observe(a, actor, brain, nowMS)
			}
			brain.Bullets = c.ObserveBullets(a, actor, nowMS)
			maxDelay := 171 // 180..350 inclusive
			if policy == PolicyElite {
				maxDelay = 41 // 180..220 inclusive
			}
			brain.NoticeAt.Set(nowMS + int64(180+a.RNG.Intn(maxDelay)))
		}

		if policy == PolicyElite && brain.FirePlan.Active {
			TickHeldFire(a, actor, brain, nowMS, policy)
		}
		if brain.HasGoal {
			c.walk(a, actor, brain, brain.Goal, nowMS)
		}
	}
}

func findRoboRouteDef(a *arena.Arena, actor *arena.TankActor, robo *arena.RoboBehavior, isMascot, isBaseRobot, isMapSpider bool) ([]geometry.MapRoboLogic, []geometry.MapRoboPath, bool) {
	if a == nil || a.Map == nil || a.Map.Data == nil || robo == nil {
		return nil, nil, false
	}
	if isBaseRobot {
		if actor.Stats != nil {
			if idxStr := actor.Stats["wave_index"]; idxStr != "" {
				if wi, err := strconv.Atoi(idxStr); err == nil && wi >= 0 && wi < len(a.Map.Data.BaseWaves) {
					w := a.Map.Data.BaseWaves[wi]
					return w.Logic, w.Paths, true
				}
			}
		}
		for _, w := range a.Map.Data.BaseWaves {
			if w.Point == robo.InitialRoutePoint {
				return w.Logic, w.Paths, true
			}
		}
		return nil, nil, false
	}
	defs := a.Map.Data.Robos
	if isMascot {
		defs = a.Map.Data.Mascots
	} else if isMapSpider {
		defs = a.Map.Data.SpiderNests
	}
	for _, d := range defs {
		if d.Point == robo.InitialRoutePoint && d.Camp == actor.Camp && d.Template == robo.TemplateID {
			return d.Logic, d.Paths, true
		}
	}
	for _, d := range defs {
		if d.Point == robo.InitialRoutePoint {
			return d.Logic, d.Paths, true
		}
	}
	return nil, nil, false
}

func (c *Controller) tickRobo(a *arena.Arena, actor *arena.TankActor, robo *arena.RoboBehavior, nowMS int64) {
	brain := c.ensureBrain(a, actor, nowMS)
	if nowMS >= brain.NoticeAt.AtMS {
		pos := actor.PositionAt(nowMS)
		isMascot := actor.Stats != nil && actor.Stats["mascot"] == "1"
		isBaseRobot := actor.Stats != nil && actor.Stats["base_robot"] == "1"
		isMapSpider := actor.Stats != nil && actor.Stats["map_spider"] == "1"

		var best *ContactSample
		bestDist := 0.0
		if !isMascot {
			maxDist := 600.0
			if isBaseRobot {
				maxDist = 650.0
			}
			bestDist = maxDist + 1.0
			for i := range brain.Observations {
				s := &brain.Observations[i]
				if s.Barrier {
					continue
				}
				if !isBaseRobot && s.Objective {
					continue
				}
				if d := geometry.Dist(pos, s.Pos); d <= maxDist && d < bestDist {
					bestDist = d
					best = s
				}
			}
		}

		if best != nil {
			reach := BasicRange(actor, nowMS)
			if isBaseRobot || bestDist <= reach-60 {
				brain.SetGoal(pos)
			} else {
				brain.SetGoal(best.Pos)
			}
			if bestDist <= reach {
				aimPt := Aim(a, actor, *best, nowMS)
				Perform(a, actor, 0, aimPt, best.ID, nowMS)
			}
		} else {
			if len(robo.RouteQueue) == 0 {
				if logic, paths, ok := findRoboRouteDef(a, actor, robo, isMascot, isBaseRobot, isMapSpider); ok {
					var nextIDs []int
					for _, n := range logic {
						if n.ID == robo.RoutePoint {
							nextIDs = n.Next
							break
						}
					}
					if len(nextIDs) > 0 {
						var options []int
						for _, id := range nextIDs {
							if id != robo.RoutePrevious {
								options = append(options, id)
							}
						}
						if len(options) == 0 {
							options = nextIDs
						}
						end := options[a.RNG.Intn(len(options))]
						for _, edge := range paths {
							if (edge.Ends[0] == robo.RoutePoint && edge.Ends[1] == end) ||
								(edge.Ends[1] == robo.RoutePoint && edge.Ends[0] == end) {
								if edge.Ends[0] == robo.RoutePoint {
									robo.RouteQueue = append(robo.RouteQueue, edge.Points...)
								} else {
									for i := len(edge.Points) - 1; i >= 0; i-- {
										robo.RouteQueue = append(robo.RouteQueue, edge.Points[i])
									}
								}
								robo.RoutePrevious = robo.RoutePoint
								robo.RoutePoint = end
								break
							}
						}
					}
				}
			}
			for len(robo.RouteQueue) > 0 && geometry.Dist(pos, ptF(robo.RouteQueue[0])) < 24 {
				robo.RouteQueue = robo.RouteQueue[1:]
			}
			if len(robo.RouteQueue) > 0 {
				brain.SetGoal(ptF(robo.RouteQueue[0]))
			} else {
				brain.SetGoal(pos)
			}
		}

		if !isMascot {
			brain.Observations = c.Observe(a, actor, brain, nowMS)
		}
		brain.NoticeAt.Set(nowMS + int64(180+a.RNG.Intn(171)))
	}
	if brain.HasGoal {
		c.walk(a, actor, brain, brain.Goal, nowMS)
	}
}

// MatureContacts filters samples to those within [180ms, 1000ms] observation age.
func MatureContacts(seen []ContactSample, nowMS int64) []ContactSample {
	var out []ContactSample
	for _, s := range seen {
		age := nowMS - s.ObservedAt.AtMS
		if age >= ReactionDelayMS && age <= TeamMemoryMS {
			out = append(out, s)
		}
	}
	return out
}

// Observe collects hostile actors visible to actor's camp within 960px of any allied scout
// (or within 600px of actor alone when actor is an NPC/robo).
func (c *Controller) Observe(
	a *arena.Arena,
	actor *arena.TankActor,
	brain *Brain,
	nowMS int64,
) []ContactSample {
	prevObsAt := make(map[int]int64, len(brain.Observations))
	prevGen := make(map[int]int, len(brain.Observations))
	for _, old := range brain.Observations {
		prevGen[old.ID] = old.Generation
		prevObsAt[old.ID] = old.ObservedAt.AtMS
	}
	nextLast := make(map[int]geometry.Point, 8)
	var out []ContactSample
	actorPos := actor.PositionAt(nowMS)
	for _, other := range a.ActorsInOrder() {
		if other.Camp == actor.Camp || !other.Alive || other.IsUntargetable(a, nowMS) {
			continue
		}
		types := other.BuffTypes(a, nowMS)
		if _, invis := types[26]; invis {
			if _, rev := types[32]; !rev {
				continue
			}
		}
		var turret, barrier bool
		var turretRect geometry.Rect
		if tb, ok := other.Behavior.(*arena.TurretBehavior); ok {
			if tb.IsLocked(a) {
				continue
			}
			turret = true
			if r, has := tb.CollisionRect(); has {
				turretRect = r
			}
		} else if mo, ok := other.Behavior.(*arena.MapObjectBehavior); ok {
			if mo.Base && baseMapSet(a.MapID) {
				turret = true
				if r, has := mo.CollisionRect(); has {
					turretRect = r
				}
			} else {
				if !mo.OrdinaryObstacle && actor.IsNPC {
					continue
				}
				if !mo.OrdinaryObstacle && !baseMapSet(a.MapID) {
					continue
				}
				if mo.IsLocked(a) {
					continue
				}
				barrier = true
				if r, has := mo.CollisionRect(); has {
					turretRect = r
				}
			}
		}
		if actor.Stats != nil && actor.Stats["base_robot"] == "1" && other.IsNPC {
			otherIsBaseRobot := other.Stats != nil && other.Stats["base_robot"] == "1"
			if !otherIsBaseRobot && !turret {
				continue
			}
		}
		tp := other.PositionAt(nowMS)
		if actor.IsNPC {
			obsRange := 600.0
			if actor.Stats != nil && actor.Stats["base_robot"] == "1" {
				obsRange = 650.0
			}
			if geometry.Dist(actorPos, tp) > obsRange {
				continue
			}
			var exclude []geometry.Rect
			if turretRect != (geometry.Rect{}) {
				exclude = []geometry.Rect{turretRect}
			}
			if _, blocked := a.Map.WallContact(actorPos, tp, 0, exclude, false); blocked {
				continue
			}
		} else if !a.TeamVisible(actor, other, nowMS) {
			continue
		}
		vx, vy := 0.0, 0.0
		if prev, ok := brain.LastPos[other.ID]; ok && prevGen[other.ID] == other.Generation {
			dtMS := nowMS - prevObsAt[other.ID]
			if dtMS < 1 {
				dtMS = nowMS - brain.LastObsAt.AtMS
			}
			if dtMS < 1 {
				dtMS = 1
			}
			dtSec := float64(dtMS) / 1000.0
			vx = (tp.X - prev.X) / dtSec
			vy = (tp.Y - prev.Y) / dtSec
			if sp := math.Hypot(vx, vy); sp > 400 {
				vx = vx * 400 / sp
				vy = vy * 400 / sp
			}
		}
		nextLast[other.ID] = tp
		var obs arena.Deadline
		obs.Set(nowMS)
		sample := ContactSample{
			ID:         other.ID,
			Generation: other.Generation,
			Pos:        tp,
			VelX:       vx,
			VelY:       vy,
			HP:         ActorHPRatio(other),
			ObservedAt: obs,
			Robo:       other.IsNPC || other.IsSummon,
			Objective:  other.IsNPC || other.IsSummon || turret || barrier,
			Barrier:    barrier,
			Structure:  turret,
			TurretRect: turretRect,
		}
		AIObserveContact(a, actor, other, &sample, nowMS)
		out = append(out, sample)
	}
	brain.LastPos = nextLast
	brain.LastObsAt.Set(nowMS)
	return out
}

func baseMapSet(mapID int) bool {
	return mapID == 12 || mapID == 14 || mapID == 50 || mapID == 169
}

var eliteProjectileGuards = []int{332206, 386111, 351401, 323401, 382121, 334212, 341401, 318402}

// ObserveElite enriches delayed observations with shield/guard/CC/stability metadata.
func (c *Controller) ObserveElite(
	a *arena.Arena,
	actor *arena.TankActor,
	brain *Brain,
	nowMS int64,
) []ContactSample {
	prevByID := make(map[int]ContactSample, len(brain.Observations))
	for _, old := range brain.Observations {
		prevByID[old.ID] = old
	}
	samples := c.Observe(a, actor, brain, nowMS)
	for i := range samples {
		s := &samples[i]
		target, ok := a.Actor(s.ID)
		if !ok {
			continue
		}
		s.EliteTankID = target.TankID
		if target.IsNPC {
			s.EliteTankID = 0
		}
		if r := atoiSafe(target.Stats["nFireRange"]); r > 0 {
			s.EliteRange = r
		} else {
			s.EliteRange = 420
		}
		if maxHP := decimalFloat(target.MaxHP); maxHP > 0 {
			s.EliteShield = math.Min(2.0, float64(target.ActiveShieldCeil(nowMS))/maxHP)
		}
		s.EliteGuarded = target.DamageImmune(a, actor, arena.DamageOptions{School: combatmath.SchoolPhysical}, nowMS) &&
			target.DamageImmune(a, actor, arena.DamageOptions{School: combatmath.SchoolEnergy}, nowMS)
		var controlMS int64
		if target.Buffs != nil {
			for _, b := range target.Buffs.Values() {
				if b.SourceID == 0 || !b.End.Active || b.End.AtMS <= nowMS {
					continue
				}
				rem := b.End.AtMS - nowMS
				if rem > 3000 {
					rem = 3000
				}
				isCC := b.EffectType == 30 || b.EffectType == 36 || b.EffectType == 62
				if !isCC {
					for _, et := range b.EffectTypes {
						if et == 30 || et == 36 || et == 62 {
							isCC = true
							break
						}
					}
				}
				if isCC && rem > controlMS {
					controlMS = rem
				}
			}
		}
		if controlMS == 0 && target.Blocked(a, "attack", nowMS) && target.Blocked(a, "move", nowMS) {
			controlMS = 250
		}
		s.ControlRemainingMS = controlMS
		var projGuardMS int64
		for _, tmpl := range eliteProjectileGuards {
			if tmpl == 386111 && target.TankID != 10000111 && target.TankID != 10000055 {
				continue
			}
			if b, has := target.BuffByTemplate(tmpl, nowMS); has && b.End.AtMS > nowMS {
				rem := b.End.AtMS - nowMS
				if rem > 10000 {
					rem = 10000
				}
				if rem > projGuardMS {
					projGuardMS = rem
				}
			}
		}
		s.ProjectileGuardMS = projGuardMS
		stability := 0.85
		if old, ok := prevByID[s.ID]; ok && old.Generation == s.Generation {
			sp := math.Hypot(s.VelX, s.VelY)
			priorSp := math.Hypot(old.VelX, old.VelY)
			if sp > 20 && priorSp > 20 {
				align := (s.VelX*old.VelX + s.VelY*old.VelY) / (sp * priorSp)
				align = math.Max(-1.0, math.Min(1.0, align))
				stability = 0.65 + 0.35*math.Max(0, align)
			} else if sp <= 20 && priorSp <= 20 {
				stability = 1.0
			}
		}
		s.TrackStability = stability
	}
	return samples
}

// ObserveBullets snapshots in-flight hostile projectiles approaching actor.
func (c *Controller) ObserveBullets(a *arena.Arena, actor *arena.TankActor, nowMS int64) []BulletSample {
	if a == nil || actor == nil || actor.IsNPC || actor.IsSummon {
		return nil
	}
	pos := actor.PositionAt(nowMS)
	projs := a.ActiveProjectiles()
	var out []BulletSample
	for _, p := range projs {
		if p == nil || p.Kind != "bullet" || p.OwnerID == actor.ID {
			continue
		}
		if owner, ok := a.Actor(p.OwnerID); ok && owner.Camp == actor.Camp {
			continue
		}
		if geometry.Dist(pos, p.Pos) > 600 {
			continue
		}
		if a.Map != nil {
			if _, blocked := a.Map.WallContact(pos, p.Pos, 0, nil, false); blocked {
				continue
			}
		}
		dx, dy := p.End.X-p.Pos.X, p.End.Y-p.Pos.Y
		d := math.Hypot(dx, dy)
		if d <= 0 {
			dx, dy = p.End.X-p.Start.X, p.End.Y-p.Start.Y
			d = math.Hypot(dx, dy)
		}
		if d <= 0 {
			continue
		}
		vx := dx / d * p.Speed
		vy := dy / d * p.Speed
		var obs arena.Deadline
		obs.Set(nowMS)
		out = append(out, BulletSample{
			ID:         p.ID,
			OwnerID:    p.OwnerID,
			Pos:        p.Pos,
			VelX:       vx,
			VelY:       vy,
			Radius:     14,
			ObservedAt: obs,
		})
	}
	return out
}

func (c *Controller) legacyDecide(
	a *arena.Arena,
	actor *arena.TankActor,
	brain *Brain,
	seen []ContactSample,
	nowMS int64,
) {
	pos := actor.PositionAt(nowMS)
	var rawNearby []ContactSample
	var tanks []ContactSample
	for _, s := range seen {
		if geometry.Dist(pos, s.Pos) < 960 {
			rawNearby = append(rawNearby, s)
			if !s.Objective && !s.Robo && !s.Barrier {
				tanks = append(tanks, s)
			}
		}
	}
	allies := c.nearbyAllies(a, actor, 600, nowMS)
	ratio := ActorHPRatio(actor)
	commit := ratio < 0.4 && usefulLastStand(a, actor, allies, tanks, nowMS)
	canRecover := CanRecover(a, actor, nowMS)
	recovering := canRecover && ratio < 0.4 && !commit && brain.HasRepairGoal

	if !recovering {
		brain.HasRepairGoal = false
		brain.RepairBoxID = 0
	}

	var goalPtr *geometry.Point
	if brain.HasGoal {
		g := brain.Goal
		goalPtr = &g
	}
	blocker := SelectedBlocker(brain, rawNearby, goalPtr, pos)
	nearby := filterRelevantBarriers(a.MapID, rawNearby, tanks, blocker, recovering)

	if len(nearby) == 0 {
		brain.HasTarget = false
		if !recovering {
			brain.SetGoal(advanceGoal(a, actor, brain, nowMS))
		}
		AIAdjustGoal(a, actor, brain, seen, nowMS, recovering)
		for _, ch := range SupportChoices(a, actor, allies, seen, nowMS, brain, recovering) {
			if Perform(a, actor, ch.Slot, ch.Point, ch.TargetID, nowMS) {
				return
			}
		}
		return
	}

	cands := tanks
	if len(cands) == 0 {
		cands = nearby
	}
	target := pickLegacyTarget(pos, cands, c, actor.ID, actor.Camp, goalPtr)
	brain.HasTarget = true
	brain.TargetID = target.ID

	dest := Aim(a, actor, target, nowMS)
	if brain != nil && brain.EliteMicroPolicy == "legacy_contact" && localLegacyMap(a.MapID) {
		dest = eliteAim(a, actor, target, nowMS)
	}
	var exclude []geometry.Rect
	if target.TurretRect != (geometry.Rect{}) {
		exclude = []geometry.Rect{target.TurretRect}
	}
	_, blocked := a.Map.WallContact(pos, target.Pos, 0, exclude, false)

	outnumbered := len(tanks) > len(allies)+1
	retreat := recovering || (!commit && (ratio < 0.28 || (outnumbered && ratio < 0.55)))

	desired := DesiredRange(a, actor, nowMS)
	if !recovering {
		if retreat {
			brain.SetGoal(RetreatGoal(a, actor, pos, seen, nowMS))
		} else {
			brain.SetGoal(engagementGoal(a, pos, target.Pos, desired, blocked))
		}
	}
	AIAdjustGoal(a, actor, brain, seen, nowMS, recovering)

	c.executeNativeCombat(a, actor, brain, allies, target, nearby, dest, retreat, blocked, recovering, nowMS)
}

func (c *Controller) eliteDecide(
	a *arena.Arena,
	actor *arena.TankActor,
	brain *Brain,
	seen []ContactSample,
	nowMS int64,
) {
	brain.EliteMicroPolicy = "elite"
	brain.EliteNativeGoal = false
	pos := actor.PositionAt(nowMS)
	mature := MatureContacts(seen, nowMS)
	if localLegacyMap(a.MapID) {
		hasNearbyNonBarrier := false
		for _, s := range mature {
			if !s.Barrier && geometry.Dist(pos, s.Pos) < 960 {
				hasNearbyNonBarrier = true
				break
			}
		}
		if hasNearbyNonBarrier {
			brain.EliteMicroPolicy = "legacy_contact"
			brain.EliteTask = ""
			brain.HasHoldCenter = false
			brain.HoldCenter = geometry.Point{}
			brain.HoldRadius = 0
			c.legacyDecide(a, actor, brain, mature, nowMS)
			brain.EliteTask = "combat"
			if brain.HasRepairGoal {
				brain.EliteTask = "repair"
			}
			return
		}
	}
	var rawNearby []ContactSample
	var tanks []ContactSample
	for _, s := range mature {
		if geometry.Dist(pos, s.Pos) < 960 {
			rawNearby = append(rawNearby, s)
			if !s.Objective && !s.Robo && !s.Barrier {
				tanks = append(tanks, s)
			}
		}
	}

	orders := c.teamwork.Orders(a, c, actor.Camp, nowMS)
	order := orders[actor.ID]
	if order != nil {
		brain.EliteTask = order.Task
		brain.HasHoldCenter = order.HasObjCenter
		brain.HoldCenter = order.ObjCenter
		brain.HoldRadius = order.HoldRadius
	}

	allies := c.nearbyAllies(a, actor, 600, nowMS)
	ratio := ActorHPRatio(actor)
	commit := ratio < 0.4 && usefulLastStand(a, actor, allies, tanks, nowMS)
	canRecover := CanRecover(a, actor, nowMS)
	recovering := canRecover && ratio < 0.4 && !commit && brain.HasRepairGoal
	if !recovering {
		brain.HasRepairGoal = false
		brain.RepairBoxID = 0
	}
	var goalPtr *geometry.Point
	if order != nil {
		g := order.Goal
		goalPtr = &g
	} else if brain.HasGoal {
		g := brain.Goal
		goalPtr = &g
	}
	blocker := SelectedBlocker(brain, rawNearby, goalPtr, pos)
	nearby := filterRelevantBarriers(a.MapID, rawNearby, tanks, blocker, recovering)

	if len(nearby) == 0 {
		brain.HasTarget = false
		if !recovering {
			if order != nil {
				brain.SetGoal(order.Goal)
			} else {
				brain.SetGoal(advanceGoal(a, actor, brain, nowMS))
			}
		}
		beforeGoal := brain.Goal
		for _, ch := range SupportChoices(a, actor, allies, mature, nowMS, brain, recovering) {
			if Perform(a, actor, ch.Slot, ch.Point, ch.TargetID, nowMS) {
				brain.EliteNativeGoal = brain.Goal != beforeGoal
				return
			}
		}
		brain.EliteNativeGoal = brain.Goal != beforeGoal
		return
	}

	cands := tanks
	if len(cands) == 0 {
		cands = nearby
	}
	target := selectEliteTarget(a, actor, brain, cands, allies, order, nowMS)
	if !brain.HasTarget {
		return
	}

	dest := BasicAim(a, actor, target, nowMS)
	var exclude []geometry.Rect
	if target.TurretRect != (geometry.Rect{}) {
		exclude = []geometry.Rect{target.TurretRect}
	}
	_, blocked := a.Map.WallContact(pos, target.Pos, 0, exclude, false)

	outnumbered := len(tanks) > len(allies)+1
	retreatNow := !commit && len(tanks) > 0 && (ratio < 0.28 || (outnumbered && ratio < 0.55))
	if retreatNow {
		brain.EliteRetreatUntil.Set(nowMS + 700)
	}
	retreat := recovering || retreatNow || (!commit && len(tanks) > 0 && nowMS < brain.EliteRetreatUntil.AtMS)
	retreat = PrepareEngagement(a, actor, brain, mature, &target, retreat, recovering, nowMS, PolicyElite)

	desired := DesiredRange(a, actor, nowMS)
	desired = SpacingRange(a, actor, target, order, desired, nowMS, PolicyElite)
	if !recovering && !brain.IsolatedContact {
		if retreat {
			brain.SetGoal(eliteRetreatGoal(a, actor, allies, tanks, order, nowMS))
		} else if order != nil && order.Task == "regroup" {
			brain.SetGoal(order.Goal)
		} else {
			brain.SetGoal(engagementGoal(a, pos, target.Pos, desired, blocked))
		}
	}
	AIAdjustGoal(a, actor, brain, mature, nowMS, recovering)

	beforeGoal := brain.Goal
	c.executeNativeCombat(a, actor, brain, allies, target, nearby, dest, retreat, blocked, recovering, nowMS)
	brain.EliteNativeGoal = brain.Goal != beforeGoal
}

type botChannelAimer interface {
	AimBotChannel(a *arena.Arena, self *arena.TankActor, dest geometry.IntPoint, nowMS int64)
}

func encodeAimInput(sceneID uint32, dest geometry.Point) []byte {
	var buf [8]byte
	binary.LittleEndian.PutUint32(buf[0:4], sceneID)
	binary.LittleEndian.PutUint16(buf[4:6], uint16(int16(pycompat.Round(dest.X))))
	binary.LittleEndian.PutUint16(buf[6:8], uint16(int16(pycompat.Round(dest.Y))))
	return buf[:]
}

func filterRelevantBarriers(mapID int, raw []ContactSample, tanks []ContactSample, blocker *ContactSample, recovering bool) []ContactSample {
	if len(raw) == 0 {
		return raw
	}
	out := make([]ContactSample, 0, len(raw))
	for _, s := range raw {
		if !s.Barrier {
			out = append(out, s)
			continue
		}
		if (len(tanks) == 0 || baseMapSet(mapID)) && !recovering && blocker != nil && s.ID == blocker.ID && s.Generation == blocker.Generation {
			out = append(out, s)
		}
	}
	return out
}

func (c *Controller) executeNativeCombat(
	a *arena.Arena,
	actor *arena.TankActor,
	brain *Brain,
	allies []*arena.TankActor,
	target ContactSample,
	nearby []ContactSample,
	dest geometry.Point,
	retreat bool,
	blocked bool,
	recovering bool,
	nowMS int64,
) {
	pos := actor.PositionAt(nowMS)

	// Steer active channels / dashes / combos matching bot_ai05/07/08.steer & bot_ai.py:1550-1569.
	switch actor.TankID {
	case 10000001: // IronMan Space beam channel
		if actor.HasBuff(363301, nowMS) {
			if aimer, ok := actor.Behavior.(botChannelAimer); ok {
				aimer.AimBotChannel(a, actor, geometry.IntPoint{
					X: int(pycompat.Round(dest.X)),
					Y: int(pycompat.Round(dest.Y)),
				}, nowMS)
				return
			}
		}
	case 10000058: // Medusa Space channel
		if actor.Behavior != nil && actor.Behavior.HandleInput(a, actor, protocol.MsgCBattleAim, encodeAimInput(a.SceneID, dest), nowMS) {
			return
		}
	case 10000112: // ChuDu R channel
		if actor.Behavior != nil {
			_ = actor.Behavior.HandleInput(a, actor, protocol.MsgCBattleAim, encodeAimInput(a.SceneID, dest), nowMS)
		}
	case 10000096, 10000100, 10000111: // Kirito vanish / Panther R combo / Tsubasa E dash
		steerDest := dest
		if actor.TankID == 10000111 && retreat && brain != nil && brain.HasGoal {
			steerDest = brain.Goal
		}
		if actor.Behavior != nil {
			_ = actor.Behavior.HandleInput(a, actor, protocol.MsgCBattleAim, encodeAimInput(a.SceneID, steerDest), nowMS)
		}
	case 10000077: // Zoro Space reflect reply
		if actor.HasBuff(351401, nowMS) {
			payload := arena.EncodeAttackInput(arena.AttackInput{
				SceneID: a.SceneID,
				SX:      int16(pycompat.Round(pos.X)),
				SY:      int16(pycompat.Round(pos.Y)),
				DX:      int16(pycompat.Round(dest.X)),
				DY:      int16(pycompat.Round(dest.Y)),
			})
			actor.HandleInput(a, protocol.MsgCBattleAttack, payload, nowMS)
		}
	case 10000109: // TimeHunter channel skips steering (bot_ai.py:1557-1558)
		if chk, ok := actor.Behavior.(channelChecker); ok && chk.IsChanneling() {
			return
		}
	default:
		// General channel dest steering (bot_ai.py:1561-1569) for tanks outside 04/06/07/09/10.
		switch ProfileForTank(actor.TankID) {
		case ProfileAI04, ProfileAI06, ProfileAI07, ProfileAI09, ProfileAI10:
		default:
			if actor.Behavior != nil && actor.Behavior.HandleInput(a, actor, protocol.MsgCBattleAim, encodeAimInput(a.SceneID, dest), nowMS) {
				return
			}
		}
	}

	for _, ch := range SupportChoices(a, actor, allies, nearby, nowMS, brain, recovering) {
		if Perform(a, actor, ch.Slot, ch.Point, ch.TargetID, nowMS) {
			return
		}
	}
	if actor.Blocked(a, "attack", nowMS) {
		for _, ch := range blockedAttackSkillChoices(a, actor, allies, target, nearby, dest, retreat, nowMS) {
			if Perform(a, actor, ch.Slot, ch.Point, ch.TargetID, nowMS) {
				return
			}
		}
		return
	}
	if HoldSuppressed(a, actor, target, retreat, nowMS) {
		return
	}
	var exclude []geometry.Rect
	if target.TurretRect != (geometry.Rect{}) {
		exclude = []geometry.Rect{target.TurretRect}
	}
	if target.Barrier || target.Structure {
		if geometry.Dist(pos, target.Pos) <= BasicRange(actor, nowMS) {
			if _, wallHit := a.Map.WallContact(pos, dest, 0, exclude, false); !wallHit {
				for _, ch := range StructureChoicesWithContext(a, actor, brain, target, nearby, dest, nowMS) {
					if Perform(a, actor, ch.Slot, ch.Point, ch.TargetID, nowMS) {
						return
					}
				}
				Perform(a, actor, 0, dest, target.ID, nowMS)
			}
		}
		return
	}
	for _, ch := range CombatChoices(a, actor, brain, allies, target, nearby, dest, retreat, blocked, nowMS) {
		if Perform(a, actor, ch.Slot, ch.Point, ch.TargetID, nowMS) {
			return
		}
	}
	if geometry.Dist(pos, target.Pos) <= BasicRange(actor, nowMS) {
		if _, wallHit := a.Map.WallContact(pos, dest, 0, exclude, false); !wallHit {
			Perform(a, actor, 0, dest, target.ID, nowMS)
		}
	}
}

func (c *Controller) legacyEvade(a *arena.Arena, actor *arena.TankActor, brain *Brain, nowMS int64) {
	if len(brain.Bullets) == 0 || actor.Blocked(a, "move", nowMS) || actor.InStasis(nowMS) || nowMS < actor.ForcedUntil.AtMS {
		return
	}
	if actor.Motion != nil && actor.Motion.Kind != 0 && actor.Motion.End.AtMS > nowMS {
		return
	}
	pos := actor.PositionAt(nowMS)
	water := a.WaterWallRects(nowMS)
	speed := actor.Speed(a, nowMS)
	if speed <= 0 {
		return
	}
	curRisk := ProjectileRisk(pos, pos, brain.Bullets, nowMS, speed)
	if curRisk < 18 {
		return
	}
	goal := pos
	if brain.HasGoal {
		goal = brain.Goal
	}
	var bestPt geometry.Point
	bestScore := math.Inf(1)
	found := false
	for _, d := range dirs8 {
		norm := math.Max(1.0, math.Hypot(float64(d.X), float64(d.Y)))
		pt := geometry.IntPoint{
			X: int(pycompat.Round(pos.X + float64(d.X)*96/norm)),
			Y: int(pycompat.Round(pos.Y + float64(d.Y)*96/norm)),
		}
		if a.Map.WalkEnd(pos, ptF(pt), water) != pt {
			continue
		}
		risk := ProjectileRisk(pos, ptF(pt), brain.Bullets, nowMS, speed)
		if risk >= curRisk-12 {
			continue
		}
		sc := risk + geometry.Dist(ptF(pt), goal)*0.025
		if !found || sc < bestScore {
			found = true
			bestScore = sc
			bestPt = ptF(pt)
		}
	}
	if found {
		brain.SetGoal(bestPt)
		brain.RepathAt.Set(0)
	}
}

func (c *Controller) eliteEvade(a *arena.Arena, actor *arena.TankActor, brain *Brain, nowMS int64) {
	if actor.Blocked(a, "move", nowMS) || actor.InStasis(nowMS) || nowMS < actor.ForcedUntil.AtMS || brain.EliteNativeGoal || brain.HasRepairGoal {
		return
	}
	if actor.Motion != nil && actor.Motion.Kind != 0 && actor.Motion.End.AtMS > nowMS {
		return
	}
	friends := c.livingAllyPositions(a, actor, nowMS)
	goal := actor.PositionAt(nowMS)
	if brain.HasGoal {
		goal = brain.Goal
	}
	if hz := MatureHazards(brain.Hazards, nowMS); len(hz) > 0 {
		if step, ok := EvadeHazards(a, actor, goal, hz, friends, nowMS); ok {
			brain.SetGoal(ptF(step))
			brain.RepathAt.Set(0)
			return
		}
	}
	if brain.EliteMicroPolicy == "legacy_contact" {
		if localLegacyMap(a.MapID) && actor.Alive && brain.Generation == actor.Generation && !actor.IsNPC &&
			!actor.Blocked(a, "move", nowMS) && !actor.IsChannelingOrReady() && !brain.EliteNativeGoal {
			c.legacyEvade(a, actor, brain, nowMS)
		}
		return
	}
	c.proEvadeBullets(a, actor, brain, nowMS)
}

func stopActor(a *arena.Arena, actor *arena.TankActor, nowMS int64) {
	if actor.Motion == nil || actor.Motion.Kind != 0 {
		return
	}
	actor.StopPosition(a, nowMS, true)
}

func (c *Controller) walk(
	a *arena.Arena,
	actor *arena.TankActor,
	brain *Brain,
	goal geometry.Point,
	nowMS int64,
) {
	if actor.Blocked(a, "move", nowMS) || actor.Speed(a, nowMS) <= 0 || actor.InStasis(nowMS) || nowMS < actor.ForcedUntil.AtMS {
		return
	}
	if actor.Motion != nil && actor.Motion.End.AtMS > nowMS {
		return
	}
	pos := actor.PositionAt(nowMS)
	if geometry.Dist(pos, goal) < 20 {
		brain.Path = nil
		stopActor(a, actor, nowMS)
		return
	}
	friends := c.livingAllyPositions(a, actor, nowMS)
	var nearby []geometry.Point
	for _, p := range friends {
		if geometry.Dist(pos, p) < 240 {
			nearby = append(nearby, p)
		}
	}

	if a.Map != nil && a.Map.ID == 70 && len(brain.Path) > 0 &&
		brain.RepathAt.Active && brain.RepathAt.AtMS > 0 && brain.RepathAt.AtMS <= nowMS &&
		nowMS >= brain.AvoidUntil.AtMS && !brain.HasRepairGoal &&
		geometry.Dist(pos, ptF(brain.Path[0])) <= 48 &&
		geometry.Dist(goal, ptF(brain.Path[len(brain.Path)-1])) <= 72 {
		brain.RepathAt.Set(nowMS + 500)
	}

	if nowMS >= brain.RepathAt.AtMS || len(brain.Path) == 0 {
		var danger []geometry.Point
		for _, s := range brain.Observations {
			if !s.Objective && !s.Barrier {
				danger = append(danger, s.Pos)
			}
		}
		var avoid []geometry.Point
		if nowMS < brain.AvoidUntil.AtMS {
			avoid = nearby
		}
		if c.PolicyFor(actor) == PolicyElite {
			brain.Path = ProPath(a, actor, c.nav, goal, danger, avoid, nowMS)
		} else {
			brain.Path = c.nav.Path(pos, goal, danger, avoid)
		}
		if a.Map != nil && (a.Map.ID == 35 || a.Map.ID == 40) && !actor.IsNPC && len(brain.Path) > 0 {
			brain.Path = portalRoute(a, actor, brain, goal, brain.Path, nowMS, c.nav)
		}
		brain.RepathAt.Set(nowMS + 1000)
	}

	for len(brain.Path) > 0 && geometry.Dist(pos, ptF(brain.Path[0])) < 18 {
		brain.Path = brain.Path[1:]
	}
	if len(brain.Path) == 0 {
		NoteBlockage(a, actor, brain, goal, goal, nowMS)
		return
	}

	water := a.WaterWallRects(nowMS)

	type candStep struct {
		dist float64
		dir  int
		dest geometry.Point
	}

	forwardStep := func(waypoint geometry.Point) (candStep, bool) {
		var candidates [8]candStep
		for i, d := range dirs8 {
			destPt := geometry.Point{
				X: pos.X + 24.0*float64(d.X),
				Y: pos.Y + 24.0*float64(d.Y),
			}
			candidates[i] = candStep{
				dist: geometry.Dist(destPt, waypoint),
				dir:  i,
				dest: destPt,
			}
		}
		sort.SliceStable(candidates[:], func(i, j int) bool {
			if candidates[i].dist != candidates[j].dist {
				return candidates[i].dist < candidates[j].dist
			}
			return candidates[i].dir < candidates[j].dir
		})
		curDist := geometry.Dist(pos, waypoint)
		for _, s := range candidates {
			if s.dist < curDist {
				destInt := geometry.IntPoint{X: int(pycompat.Round(s.dest.X)), Y: int(pycompat.Round(s.dest.Y))}
				if a.Map.WalkEnd(pos, s.dest, water) == destInt {
					return s, true
				}
			}
		}
		return candStep{}, false
	}

	step, ok := forwardStep(ptF(brain.Path[0]))
	if !ok && len(brain.Path) > 1 && geometry.Dist(pos, ptF(brain.Path[0])) < 24 {
		step, ok = forwardStep(ptF(brain.Path[1]))
		if ok {
			brain.Path = brain.Path[1:]
		}
	}
	if !ok {
		NoteBlockage(a, actor, brain, ptF(brain.Path[0]), goal, nowMS)
		brain.Path = nil
		brain.RepathAt.Set(nowMS + 500)
		stopActor(a, actor, nowMS)
		return
	}

	dest := step.dest
	direction := uint8(step.dir)
	distToFriends := false
	for _, p := range friends {
		if geometry.Dist(dest, p) < 64 && geometry.Dist(dest, p) < geometry.Dist(pos, p)-1 {
			distToFriends = true
			break
		}
	}
	if distToFriends {
		brain.AvoidUntil.Set(nowMS + 2000)
		if nowMS >= brain.AvoidRepathAt.AtMS {
			var danger []geometry.Point
			for _, s := range brain.Observations {
				if !s.Objective && !s.Barrier {
					danger = append(danger, s.Pos)
				}
			}
			brain.Path = c.nav.Path(pos, goal, danger, nearby)
			brain.RepathAt.Set(nowMS + 1000)
			brain.AvoidRepathAt.Set(nowMS + 1000)
		}
		stopActor(a, actor, nowMS)
		return
	}

	speed := actor.Speed(a, nowMS)
	if speed <= 0 {
		return
	}
	actor.SetMotion(a, pos, dest, speed, direction, 0, nowMS)
	if actor.TankID == 10000033 && actor.Behavior != nil {
		actor.Behavior.Update(a, actor, nowMS)
	}
}

func (c *Controller) nearbyAllies(a *arena.Arena, actor *arena.TankActor, radius float64, nowMS int64) []*arena.TankActor {
	pos := actor.PositionAt(nowMS)
	var out []*arena.TankActor
	for _, other := range a.ActorsInOrder() {
		if other.Alive && other.Camp == actor.Camp && !other.IsNPC && !other.IsSummon && !other.IsMapObject {
			if geometry.Dist(pos, other.PositionAt(nowMS)) < radius {
				out = append(out, other)
			}
		}
	}
	return out
}

func (c *Controller) livingAllyPositions(a *arena.Arena, actor *arena.TankActor, nowMS int64) []geometry.Point {
	var out []geometry.Point
	for _, other := range a.ActorsInOrder() {
		if other.ID != actor.ID && other.Alive && other.Camp == actor.Camp && !other.IsNPC && !other.IsSummon && !other.IsMapObject {
			out = append(out, other.PositionAt(nowMS))
		}
	}
	return out
}

// Perform dispatches a legal basic attack or skill cast through TankActor.HandleInput.
func Perform(
	a *arena.Arena,
	actor *arena.TankActor,
	slot int,
	dest geometry.Point,
	targetID int,
	nowMS int64,
) bool {
	if a == nil || actor == nil || !actor.Alive || actor.InStasis(nowMS) {
		return false
	}
	if slot == 0 {
		if actor.Blocked(a, "attack", nowMS) || actor.SkillSealed(a, 0, nowMS) || actor.CooldownEnd(0) > nowMS {
			return false
		}
		pos := actor.PositionAt(nowMS)
		payload := arena.EncodeAttackInput(arena.AttackInput{
			SceneID: a.SceneID,
			SX:      int16(pycompat.Round(pos.X)),
			SY:      int16(pycompat.Round(pos.Y)),
			DX:      int16(pycompat.Round(dest.X)),
			DY:      int16(pycompat.Round(dest.Y)),
		})
		actor.HandleInput(a, protocol.MsgCBattleAttack, payload, nowMS)
		return true
	}
	recast := IsRecastSlot(a, actor, slot, nowMS)
	if !recast && (actor.SkillSealed(a, slot, nowMS) || actor.CooldownEnd(slot) > nowMS) {
		return false
	}
	payload := arena.EncodeSkillInput(arena.SkillInput{
		SceneID:  a.SceneID,
		TargetID: uint32(targetID),
		Slot:     uint8(slot),
		DX:       int16(pycompat.Round(dest.X)),
		DY:       int16(pycompat.Round(dest.Y)),
	})
	actor.HandleInput(a, protocol.MsgCBattleSkill, payload, nowMS)
	return true
}

func rngGauss(rng arena.RNG, mu, sigma float64) float64 {
	if rng == nil || sigma <= 0 {
		return mu
	}
	u1 := math.Max(1e-12, rng.Float64())
	u2 := rng.Float64()
	z := math.Sqrt(-2.0*math.Log(u1)) * math.Cos(2.0*math.Pi*u2)
	return mu + z*sigma
}

func rngUniform(rng arena.RNG, min, max float64) float64 {
	if rng == nil {
		return (min + max) / 2.0
	}
	return min + (max-min)*rng.Float64()
}

func eliteAim(a *arena.Arena, actor *arena.TankActor, sample ContactSample, nowMS int64) geometry.Point {
	pos := actor.PositionAt(nowMS)
	distance := geometry.Dist(pos, sample.Pos)
	age := math.Max(0.0, math.Min(0.5, float64(nowMS-sample.ObservedAt.AtMS)/1000.0))
	travel := math.Min(0.40, distance/1100.0)
	var rngMult float64 = 0.85
	if a != nil && a.RNG != nil {
		rngMult = rngUniform(a.RNG, 0.75, 0.95)
	}
	horizon := math.Min(0.55, age+travel) * rngMult
	vx, vy := sample.VelX, sample.VelY
	if spd := math.Hypot(vx, vy); spd > 400 {
		vx, vy = vx*400/spd, vy*400/spd
	}
	if sample.ControlRemainingMS > (nowMS-sample.ObservedAt.AtMS)+120 {
		horizon *= 0.15
	}
	var errAmt float64 = 0
	if a != nil && a.RNG != nil {
		errAmt = rngGauss(a.RNG, 0, 5.0+distance*0.014)
	}
	angle := math.Atan2(sample.Pos.Y-pos.Y, sample.Pos.X-pos.X)
	dest := geometry.Point{
		X: sample.Pos.X + vx*horizon - math.Sin(angle)*errAmt,
		Y: sample.Pos.Y + vy*horizon + math.Cos(angle)*errAmt,
	}
	if a != nil && a.Map != nil {
		return ptF(a.Map.ClampTankPosition(dest))
	}
	return dest
}

func legacyAim(a *arena.Arena, actor *arena.TankActor, sample ContactSample, nowMS int64) geometry.Point {
	pos := actor.PositionAt(nowMS)
	distance := geometry.Dist(pos, sample.Pos)
	travel := math.Min(0.65, distance/850.0)
	var lead float64 = 0.725
	if a != nil && a.RNG != nil {
		lead = rngUniform(a.RNG, 0.5, 0.95)
	}
	var errAmt float64 = 0
	if a != nil && a.RNG != nil {
		errAmt = rngGauss(a.RNG, 0, 8.0+distance*0.025)
	}
	angle := math.Atan2(sample.Pos.Y-pos.Y, sample.Pos.X-pos.X)
	dest := geometry.Point{
		X: sample.Pos.X + sample.VelX*travel*lead - math.Sin(angle)*errAmt,
		Y: sample.Pos.Y + sample.VelY*travel*lead + math.Cos(angle)*errAmt,
	}
	if a != nil && a.Map != nil {
		return ptF(a.Map.ClampTankPosition(dest))
	}
	return dest
}

// Aim projects delayed sample position with velocity lead and error (bot_ai._legacy_aim / bot_elite.aim).
func Aim(a *arena.Arena, actor *arena.TankActor, sample ContactSample, nowMS int64) geometry.Point {
	return legacyAim(a, actor, sample, nowMS)
}

// BasicAim computes discounted intercept cursor for PRO V3 basic attacks (bot_elite.basic_aim).
func BasicAim(a *arena.Arena, actor *arena.TankActor, sample ContactSample, nowMS int64) geometry.Point {
	pos := actor.PositionAt(nowMS)
	ageSec := math.Max(0, math.Min(0.8, float64(nowMS-sample.ObservedAt.AtMS)/1000.0))
	stab := sample.TrackStability
	if stab < 0.65 || stab > 1.0 {
		stab = 0.85
	}
	vx, vy := sample.VelX, sample.VelY
	if spd := math.Hypot(vx, vy); spd > 400 {
		vx, vy = vx*400/spd, vy*400/spd
	}
	vx, vy = vx*stab, vy*stab
	horizon := math.Min(1.0, ageSec+0.22)
	if ctrlSec := float64(sample.ControlRemainingMS) / 1000.0; ctrlSec > 0 {
		horizon = math.Max(0, horizon-ctrlSec) * 0.5
	}
	scale := 0.5
	if a != nil && a.RNG != nil {
		scale *= rngUniform(a.RNG, 0.92, 1.02)
	}
	horizon *= scale
	pt := geometry.Point{
		X: sample.Pos.X + vx*horizon,
		Y: sample.Pos.Y + vy*horizon,
	}
	if a != nil && a.RNG != nil {
		dist := geometry.Dist(pos, sample.Pos)
		errAmt := rngGauss(a.RNG, 0, 4.0+dist*0.008)
		angle := math.Atan2(pt.Y-pos.Y, pt.X-pos.X)
		pt.X -= math.Sin(angle) * errAmt
		pt.Y += math.Cos(angle) * errAmt
	}
	if a != nil && a.Map != nil {
		return ptF(a.Map.ClampTankPosition(pt))
	}
	return pt
}

// BasicTargetOpen checks if target sample is not visibly invulnerable/in-stasis.
func BasicTargetOpen(sample ContactSample, nowMS int64) bool {
	return basicTargetOpenForActor(nil, sample, nowMS)
}

func basicTargetOpenForActor(actor *arena.TankActor, sample ContactSample, nowMS int64) bool {
	if sample.ObservedAt.Active {
		age := nowMS - sample.ObservedAt.AtMS
		if age < 180 || age > 1000 {
			return false
		}
		if sample.ProjectileGuardMS > 0 && projectileBasicActor(actor, nowMS) {
			return sample.ProjectileGuardMS <= age
		}
	}
	return !sample.EliteGuarded
}

func projectileBasicActor(actor *arena.TankActor, nowMS int64) bool {
	if actor == nil {
		return true
	}
	switch actor.TankID {
	case 10000019, 10000001, 10000031, 10000065, 10000003, 10000029, 10000032,
		10000041, 10000039, 10000037, 10000085, 10000088, 10000107, 10000106,
		10000079, 10000081, 10000054, 10000091, 10000111, 10000077, 10000030,
		10000109, 10000099, 10000063, 10000008, 10000101, 10000058:
		return true
	case 10000095:
		return !(actor.HasBuff(370203, nowMS) || actor.HasBuff(370207, nowMS) || actor.HasBuff(370209, nowMS))
	}
	return false
}

func safeEndpoint(a *arena.Arena, actor *arena.TankActor, seen []ContactSample, end geometry.Point, nowMS int64) bool {
	if actor == nil {
		return false
	}
	if ActorHPRatio(actor) < 0.45 {
		return false
	}
	friends := 0
	if a != nil {
		for _, other := range a.ActorsInOrder() {
			if other.Alive && other.Camp == actor.Camp && !other.IsNPC && !other.IsSummon {
				if geometry.Dist(end, other.PositionAt(nowMS)) <= 480 {
					friends++
				}
			}
		}
	}
	threats := 0
	for _, s := range seen {
		if !s.Barrier && geometry.Dist(end, s.Pos) <= 360 {
			threats++
		}
	}
	return threats <= friends+1
}

func eliteRetreatGoal(
	a *arena.Arena,
	actor *arena.TankActor,
	allies []*arena.TankActor,
	tanks []ContactSample,
	order *TeamOrder,
	nowMS int64,
) geometry.Point {
	pos := actor.PositionAt(nowMS)
	var healthy []*arena.TankActor
	for _, ally := range allies {
		if ally.ID != actor.ID && ally.Alive && ActorHPRatio(ally) > 0.38 {
			healthy = append(healthy, ally)
		}
	}
	if len(healthy) > 0 {
		bestAlly := healthy[0]
		bestScore := math.Inf(1)
		for _, ally := range healthy {
			pt := ally.PositionAt(nowMS)
			danger := 0.0
			for _, t := range tanks {
				if d := 360.0 - geometry.Dist(pt, t.Pos); d > 0 {
					danger += d
				}
			}
			sc := geometry.Dist(pos, pt) + danger*1.3 - ActorHPRatio(ally)*180.0
			if sc < bestScore || (sc == bestScore && ally.ID < bestAlly.ID) {
				bestScore = sc
				bestAlly = ally
			}
		}
		goal := bestAlly.PositionAt(nowMS)
		if len(tanks) > 0 {
			nearest := tanks[0]
			nearDist := geometry.Dist(goal, nearest.Pos)
			for _, t := range tanks[1:] {
				if d := geometry.Dist(goal, t.Pos); d < nearDist || (d == nearDist && t.ID < nearest.ID) {
					nearDist = d
					nearest = t
				}
			}
			dist := math.Max(1.0, nearDist)
			goal = geometry.PointAt(goal, nearest.Pos, -144.0/dist)
		}
		if a != nil && a.Map != nil {
			clamped := ptF(a.Map.ClampTankPosition(goal))
			if a.Map.CanWalkTo(clamped) {
				return clamped
			}
		}
		return bestAlly.PositionAt(nowMS)
	}
	if len(tanks) > 0 {
		threat := tanks[0]
		threatDist := geometry.Dist(pos, threat.Pos)
		for _, t := range tanks[1:] {
			if d := geometry.Dist(pos, t.Pos); d < threatDist || (d == threatDist && t.ID < threat.ID) {
				threatDist = d
				threat = t
			}
		}
		dist := math.Max(1.0, threatDist)
		pt := geometry.PointAt(pos, threat.Pos, -216.0/dist)
		if a != nil && a.Map != nil {
			clamped := ptF(a.Map.ClampTankPosition(pt))
			if a.Map.CanWalkTo(clamped) {
				return clamped
			}
		}
	}
	if order != nil {
		return order.Goal
	}
	if a != nil && a.Map != nil {
		return ptF(a.Map.Spawn(actor.Camp, 0, true))
	}
	return pos
}

// ActorHPRatio safely converts actor.HP / actor.MaxHP to [0, 1].
func ActorHPRatio(actor *arena.TankActor) float64 {
	if actor == nil {
		return 0
	}
	maxHP := decimalFloat(actor.MaxHP)
	if maxHP <= 0 {
		return 0
	}
	cur := decimalFloat(actor.HP)
	if cur < 0 {
		return 0
	}
	if cur > maxHP {
		return 1
	}
	return cur / maxHP
}

func decimalFloat(d interface{ String() string }) float64 {
	if d == nil {
		return 0
	}
	v, err := strconv.ParseFloat(d.String(), 64)
	if err != nil {
		return 0
	}
	return v
}

func atoiSafe(s string) int {
	v, err := strconv.Atoi(s)
	if err != nil {
		return 0
	}
	return v
}

func dir8ForDelta(dx, dy float64) uint8 {
	if dx == 0 && dy == 0 {
		return 0
	}
	bestDir := uint8(0)
	bestDot := math.Inf(-1)
	for i, d := range dirs8 {
		norm := math.Hypot(float64(d.X), float64(d.Y))
		dot := (dx*float64(d.X) + dy*float64(d.Y)) / norm
		if dot > bestDot {
			bestDot = dot
			bestDir = uint8(i)
		}
	}
	return bestDir
}

func usefulLastStand(a *arena.Arena, actor *arena.TankActor, allies []*arena.TankActor, tanks []ContactSample, nowMS int64) bool {
	pos := actor.PositionAt(nowMS)
	closeCount := 0
	lowEnemy := false
	for _, s := range tanks {
		if geometry.Dist(pos, s.Pos) <= 360 {
			closeCount++
			if s.HP < 0.25 {
				lowEnemy = true
			}
		}
	}
	supportCount := 0
	for _, ally := range allies {
		if ally.ID != actor.ID && geometry.Dist(pos, ally.PositionAt(nowMS)) <= 450 {
			supportCount++
		}
	}
	if closeCount == 0 || supportCount == 0 || closeCount > supportCount+1 {
		return false
	}
	if lowEnemy {
		return true
	}
	for _, slot := range LastStandSlots(actor.TankID) {
		if actor.CooldownEnd(slot) <= nowMS && !actor.SkillSealed(a, slot, nowMS) {
			return true
		}
	}
	return false
}

func advanceGoal(a *arena.Arena, actor *arena.TankActor, brain *Brain, nowMS int64) geometry.Point {
	start := ptF(a.Map.Spawn(actor.Camp, 0, false))
	end := ptF(a.Map.Spawn(3-actor.Camp, 0, false))
	stage := 0
	if brain != nil && brain.AdvanceIndex == 1 {
		stage = 1
	}
	fraction := 0.5
	if stage == 1 {
		fraction = 0.7
	}
	x := start.X + (end.X-start.X)*fraction
	y := start.Y + (end.Y-start.Y)*fraction
	dx, dy := end.X-start.X, end.Y-start.Y
	length := math.Max(1.0, math.Hypot(dx, dy))
	lane := float64(actor.ID%3-1) * 96.0
	goal := ptF(a.Map.ClampTankPosition(geometry.Point{
		X: x - dy/length*lane,
		Y: y + dx/length*lane,
	}))
	if brain != nil && geometry.Dist(actor.PositionAt(nowMS), goal) < 120 {
		brain.AdvanceIndex = 1 - stage
	}
	return goal
}

// RetreatGoal picks a fallback position away from hostile threats toward home spawn.
func RetreatGoal(a *arena.Arena, actor *arena.TankActor, pos geometry.Point, seen []ContactSample, nowMS int64) geometry.Point {
	home := ptF(a.Map.Spawn(actor.Camp, 0, false))
	if len(seen) == 0 {
		return home
	}
	var cx, cy float64
	count := 0.0
	for _, s := range seen {
		if !s.Objective && !s.Barrier {
			cx += s.Pos.X
			cy += s.Pos.Y
			count++
		}
	}
	if count == 0 {
		return home
	}
	cx /= count
	cy /= count
	fx, fy := unitVec(geometry.Point{X: cx, Y: cy}, pos)
	dest := geometry.Point{
		X: (pos.X+fx*280)*0.6 + home.X*0.4,
		Y: (pos.Y+fy*280)*0.6 + home.Y*0.4,
	}
	return ptF(a.Map.ClampTankPosition(dest))
}

func engagementGoal(a *arena.Arena, pos, target geometry.Point, desired float64, blocked bool) geometry.Point {
	if blocked {
		return target
	}
	dist := geometry.Dist(pos, target)
	if dist < desired && desired <= 200 {
		return pos
	}
	if math.Abs(dist-desired) <= 45 {
		return pos
	}
	fx, fy := unitVec(target, pos)
	pt := geometry.Point{
		X: target.X + fx*desired,
		Y: target.Y + fy*desired,
	}
	return ptF(a.Map.ClampTankPosition(pt))
}

func pickLegacyTarget(pos geometry.Point, cands []ContactSample, c *Controller, selfID, camp int, objective *geometry.Point) ContactSample {
	focusCounts := make(map[int]int, len(cands))
	for _, actor := range c.arena.ActorsInOrder() {
		if actor.ID == selfID || actor.Camp != camp {
			continue
		}
		if ob, ok := c.brains[actor.ID]; ok && ob.HasTarget {
			focusCounts[ob.TargetID]++
		}
	}
	best := cands[0]
	bestScore := math.Inf(1)
	for _, s := range cands {
		sc := geometry.Dist(pos, s.Pos) + s.HP*180 - 40*float64(focusCounts[s.ID])
		if objective != nil {
			sc += geometry.Dist(*objective, s.Pos) * 0.4
		}
		if sc < bestScore || (sc == bestScore && s.ID < best.ID) {
			best = s
			bestScore = sc
		}
	}
	return best
}

type candidateGuardKey struct {
	id         int
	generation int
}

func guardPreferenceContext(a *arena.Arena, actor *arena.TankActor, candidates []ContactSample, nowMS int64) map[candidateGuardKey]bool {
	if a == nil || actor == nil || !projectileBasicActor(actor, nowMS) {
		return nil
	}
	if actor.IsChannelingOrReady() || actor.DashID != 0 || actor.NoelBoxID != 0 ||
		actor.CaoCaoHostageOwnerID != 0 || actor.DraculaRitualActive || actor.DoraTravel != 0 ||
		actor.InStasis(nowMS) || nowMS < actor.ForcedUntil.AtMS {
		return nil
	}
	if actor.Motion != nil && actor.Motion.Kind != 0 && actor.Motion.End.AtMS > nowMS {
		return nil
	}
	contacts := MatureContacts(candidates, nowMS)
	guarded := make(map[candidateGuardKey]bool)
	for _, s := range contacts {
		if !s.EliteGuarded && s.ObservedAt.Active {
			age := nowMS - s.ObservedAt.AtMS
			if s.ProjectileGuardMS-age > 180 {
				guarded[candidateGuardKey{id: s.ID, generation: s.Generation}] = true
			}
		}
	}
	if len(guarded) == 0 {
		return nil
	}
	reach := BasicRange(actor, nowMS)
	pos := actor.PositionAt(nowMS)
	for _, s := range contacts {
		k := candidateGuardKey{id: s.ID, generation: s.Generation}
		if guarded[k] || s.EliteGuarded {
			continue
		}
		if s.ObservedAt.Active && s.ProjectileGuardMS > nowMS-s.ObservedAt.AtMS {
			continue
		}
		if geometry.Dist(pos, s.Pos) > reach {
			continue
		}
		var exclude []geometry.Rect
		if s.TurretRect != (geometry.Rect{}) {
			exclude = []geometry.Rect{s.TurretRect}
		}
		if a.Map != nil {
			if _, hit := a.Map.WallContact(pos, s.Pos, 0, exclude, false); !hit {
				return guarded
			}
		}
	}
	return nil
}

func eliteTargetScore(
	pos geometry.Point,
	actor *arena.TankActor,
	brain *Brain,
	s ContactSample,
	allies []*arena.TankActor,
	order *TeamOrder,
	guarded map[candidateGuardKey]bool,
	nowMS int64,
) float64 {
	dist := geometry.Dist(pos, s.Pos)
	score := dist*0.72 + s.HP*240.0 + s.EliteShield*150.0
	if s.EliteGuarded {
		score += 560
	}
	if guarded != nil && guarded[candidateGuardKey{id: s.ID, generation: s.Generation}] {
		score += 360
	}
	if order != nil && order.HasFocus && order.FocusID == s.ID && order.FocusGeneration == s.Generation {
		score -= 240
	}
	if brain != nil && brain.HasTarget && brain.TargetID == s.ID && brain.EliteTargetGeneration == s.Generation &&
		brain.EliteTargetUntil.Active && nowMS < brain.EliteTargetUntil.AtMS {
		score -= 85
	}
	if s.HP <= 0.23 {
		score -= 140
	}
	if s.ObservedAt.Active && s.ControlRemainingMS > (nowMS-s.ObservedAt.AtMS)+120 {
		score -= 90
	}
	if !s.Objective && !s.Robo {
		maxPeel := 0.0
		if actor != nil {
			for _, ally := range allies {
				if ally != nil && ally.ID != actor.ID {
					r := ActorHPRatio(ally)
					if r < 0.55 && geometry.Dist(ally.PositionAt(nowMS), s.Pos) < 264 {
						peel := (1.0 - r) * 250.0
						if peel > maxPeel {
							maxPeel = peel
						}
					}
				}
			}
		}
		if maxPeel > 0 {
			score -= maxPeel
		}
		nearbyFriends := 0
		for _, ally := range allies {
			if ally != nil && geometry.Dist(ally.PositionAt(nowMS), s.Pos) <= 420 {
				nearbyFriends++
			}
		}
		if nearbyFriends > 3 {
			nearbyFriends = 3
		}
		score -= float64(nearbyFriends) * 30.0

		eliteRange := s.EliteRange
		if eliteRange <= 0 {
			eliteRange = 420
		}
		if order != nil && order.Role == "skirmisher" && eliteRange >= 450 {
			score -= 45
		}
	}
	if order != nil && order.Goal != (geometry.Point{}) && order.Task != "skirmish" && order.Task != "regroup" {
		distGoal := geometry.Dist(order.Goal, s.Pos)
		if distGoal > 200 {
			score += (distGoal - 200.0) * 0.28
		}
	}
	return score
}

func selectEliteTarget(
	a *arena.Arena,
	actor *arena.TankActor,
	brain *Brain,
	cands []ContactSample,
	allies []*arena.TankActor,
	order *TeamOrder,
	nowMS int64,
) ContactSample {
	if len(cands) == 0 {
		if brain != nil {
			brain.HasTarget = false
			brain.TargetID = 0
			brain.EliteTargetGeneration = 0
			brain.EliteTargetUntil.Clear()
		}
		return ContactSample{}
	}
	guarded := guardPreferenceContext(a, actor, cands, nowMS)
	pos := actor.PositionAt(nowMS)
	best := cands[0]
	bestScore := eliteTargetScore(pos, actor, brain, best, allies, order, guarded, nowMS)
	for i := 1; i < len(cands); i++ {
		s := cands[i]
		sc := eliteTargetScore(pos, actor, brain, s, allies, order, guarded, nowMS)
		if sc < bestScore || (sc == bestScore && s.ID < best.ID) {
			best = s
			bestScore = sc
		}
	}
	if brain != nil {
		if !brain.HasTarget || brain.TargetID != best.ID || brain.EliteTargetGeneration != best.Generation {
			brain.EliteTargetUntil.Set(nowMS + 650)
		}
		brain.HasTarget = true
		brain.TargetID = best.ID
		brain.EliteTargetGeneration = best.Generation
	}
	return best
}

func pickEliteTarget(pos geometry.Point, cands []ContactSample, order *TeamOrder, nowMS int64) ContactSample {
	best := cands[0]
	bestScore := math.Inf(1)
	for _, s := range cands {
		sc := geometry.Dist(pos, s.Pos)*0.72 + s.HP*240 + s.EliteShield*150
		if s.EliteGuarded {
			sc += 450
		}
		if order != nil && order.HasFocus && order.FocusID == s.ID && order.FocusGeneration == s.Generation {
			sc -= 140
		}
		if sc < bestScore || (sc == bestScore && s.ID < best.ID) {
			best = s
			bestScore = sc
		}
	}
	return best
}

func (c *Controller) proEvadeBullets(a *arena.Arena, actor *arena.TankActor, brain *Brain, nowMS int64) {
	if actor.IsNPC || actor.Blocked(a, "move", nowMS) || actor.IsChannelingOrReady() || brain.EliteNativeGoal {
		return
	}
	if len(brain.Bullets) == 0 {
		return
	}
	pos := actor.PositionAt(nowMS)
	speed := actor.Speed(a, nowMS)
	if speed <= 0 {
		return
	}
	stayRisk := ProjectileRisk(pos, pos, brain.Bullets, nowMS, speed)
	if stayRisk < 18 {
		return
	}
	goal := pos
	if brain.HasGoal {
		goal = brain.Goal
	}
	friends := c.livingAllyPositions(a, actor, nowMS)
	water := a.WaterWallRects(nowMS)

	holdFlag := (a.MapID == 7 || a.MapID == 9 || a.MapID == 10 || a.MapID == 37 || a.MapID == 170) &&
		brain.Generation == actor.Generation &&
		brain.EliteTask == "flag_hold" &&
		brain.HasHoldCenter &&
		brain.HoldRadius > 0 && brain.HoldRadius <= 60 &&
		geometry.Dist(pos, brain.HoldCenter) <= brain.HoldRadius &&
		ActorHPRatio(actor) >= 0.4 &&
		!brain.HasRepairGoal

	type candEvade struct {
		totalCost float64
		distGoal  float64
		pt        geometry.Point
	}
	var candidates []candEvade

	type dirStep struct {
		dx, dy float64
		radius float64
	}
	var steps []dirStep
	if holdFlag {
		for _, d := range dirs8 {
			steps = append(steps, dirStep{dx: float64(d.X), dy: float64(d.Y), radius: 48})
		}
	}
	for _, d := range dirs8 {
		steps = append(steps, dirStep{dx: float64(d.X), dy: float64(d.Y), radius: 96})
	}

	for _, st := range steps {
		norm := math.Max(1.0, math.Hypot(st.dx, st.dy))
		pointInt := geometry.IntPoint{
			X: int(pycompat.Round(pos.X + st.dx*st.radius/norm)),
			Y: int(pycompat.Round(pos.Y + st.dy*st.radius/norm)),
		}
		pt := ptF(pointInt)
		if a.Map.WalkEnd(pos, pt, water) != pointInt {
			continue
		}
		allyBlocked := false
		for _, p := range friends {
			if geometry.Dist(pt, p) < math.Min(68, geometry.Dist(pos, p)) {
				allyBlocked = true
				break
			}
		}
		if allyBlocked {
			continue
		}
		if holdFlag && brain.HasHoldCenter && brain.HoldRadius > 0 {
			curDist := geometry.Dist(pos, brain.HoldCenter)
			nextDist := geometry.Dist(pt, brain.HoldCenter)
			if nextDist > brain.HoldRadius && (curDist <= brain.HoldRadius || nextDist >= curDist) {
				continue
			}
		}
		risk := ProjectileRisk(pos, pt, brain.Bullets, nowMS, speed)
		if risk >= stayRisk-12 {
			continue
		}
		penalty := geometry.Dist(pt, goal) * 0.025
		if brain.HasHoldCenter && brain.HoldRadius > 0 {
			if dHold := geometry.Dist(pt, brain.HoldCenter); dHold > brain.HoldRadius {
				penalty += (dHold - brain.HoldRadius) * 0.35
			}
		}
		candidates = append(candidates, candEvade{
			totalCost: risk + penalty,
			distGoal:  geometry.Dist(pt, goal),
			pt:        pt,
		})
	}

	if len(candidates) > 0 {
		sort.SliceStable(candidates, func(i, j int) bool {
			if candidates[i].totalCost != candidates[j].totalCost {
				return candidates[i].totalCost < candidates[j].totalCost
			}
			return candidates[i].distGoal < candidates[j].distGoal
		})
		brain.SetGoal(candidates[0].pt)
		brain.RepathAt.Set(0)
	}
}

func pathCost(start geometry.Point, path []geometry.IntPoint, end geometry.Point) float64 {
	if len(path) == 0 || geometry.Dist(ptF(path[len(path)-1]), end) > 72 {
		return math.Inf(1)
	}
	cost := 0.0
	cur := start
	for _, wp := range path {
		next := ptF(wp)
		cost += geometry.Dist(cur, next)
		cur = next
	}
	return cost
}

func portalRoute(
	a *arena.Arena,
	actor *arena.TankActor,
	brain *Brain,
	goal geometry.Point,
	direct []geometry.IntPoint,
	nowMS int64,
	nav *Navigation,
) []geometry.IntPoint {
	if a == nil || a.Map == nil || nav == nil || (a.Map.ID != 35 && a.Map.ID != 40) || actor.IsNPC {
		return direct
	}
	if actor.Blocked(a, "move", nowMS) || actor.IsChannelingOrReady() {
		return direct
	}
	pos := actor.PositionAt(nowMS)
	best := pathCost(pos, direct, goal)
	chosen := direct

	portalIndices := make([]int, 0, len(a.Map.Portals))
	for idx := range a.Map.Portals {
		portalIndices = append(portalIndices, idx)
	}
	sort.Ints(portalIndices)

	for _, idx := range portalIndices {
		p := a.Map.Portals[idx]
		if len(p.Destinations) == 0 {
			continue
		}
		destPortal, ok := a.Map.Portal(p.Destinations[0])
		if !ok {
			continue
		}
		enterPt := ptF(p.Position)
		leavePt := ptF(destPortal.Position)
		if geometry.Dist(pos, enterPt)+geometry.Dist(leavePt, goal)+96 >= best {
			continue
		}
		danger := 0.0
		for _, s := range brain.Observations {
			if !s.Barrier && s.ObservedAt.Active && nowMS-s.ObservedAt.AtMS <= 2000 {
				if d := geometry.Dist(leavePt, s.Pos); d < 480 {
					danger += (480.0 - d)
				}
			}
		}
		if geometry.Dist(pos, enterPt)+geometry.Dist(leavePt, goal)+danger+96 >= best {
			continue
		}
		first := nav.Path(pos, enterPt, nil, nil)
		second := nav.Path(leavePt, goal, nil, nil)
		c1 := pathCost(pos, first, enterPt)
		c2 := pathCost(leavePt, second, goal)
		total := c1 + c2 + danger + 96.0
		if total < best {
			chosen = first
			best = total
		}
	}
	return chosen
}
