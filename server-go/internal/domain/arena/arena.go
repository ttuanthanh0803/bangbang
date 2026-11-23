package arena

import (
	"container/heap"
	"context"
	"errors"
	"fmt"
	"math"
	"math/rand"
	"runtime/debug"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/cockroachdb/apd/v3"

	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/domain/combatmath"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/gamedata"
	"github.com/bangbang/server-go/internal/pycompat"
)

const (
	// ObjectTypeBullet identifies projectile & damage-key IDs ((2 << 26) | serial).
	ObjectTypeBullet = 2
	// ObjectTypeWaterWall identifies temporary water wall blocks ((3 << 26) | serial).
	ObjectTypeWaterWall = 3
	// ObjectTypeMapObject identifies dynamic spawned map objects ((4 << 26) | serial).
	ObjectTypeMapObject = 4
	// ObjectTypeRobo identifies summons and Robo NPCs ((5 << 26) | serial).
	ObjectTypeRobo = 5
	// ObjectTypeBuff identifies buff instances ((6 << 26) | serial).
	ObjectTypeBuff = 6

	defaultTickInterval   = 20 * time.Millisecond
	defaultInputBuffer    = 256
	defaultMaxDurationMS  = 5 * 60 * 1000
)

// Directions8 lists the 8 compass directions matching server/domain/bots/bot_ai.py DIRECTIONS.
var Directions8 = [8]geometry.IntPoint{
	{X: -1, Y: -1},
	{X: 0, Y: -1},
	{X: 1, Y: -1},
	{X: 1, Y: 0},
	{X: 1, Y: 1},
	{X: 0, Y: 1},
	{X: -1, Y: 1},
	{X: -1, Y: 0},
}

// HazardObject tracks an active ground hazard / trap / warning zone for Bot AI evasion.
type HazardObject struct {
	ID         uint32
	TemplateID int
	Pos        geometry.IntPoint
	Camp       int
	Radius     float64
}

// InputCommand delivers a client battle packet to an Arena's single-goroutine loop.
type InputCommand struct {
	ActorID int
	MsgID   uint16
	Payload []byte
}

// ActorMatchStat summarizes one participant's score when an Arena finishes.
type ActorMatchStat struct {
	ProfileID int64
	ActorID   int
	Camp      int
	TankID    int
	Kills     int
	Deaths    int
	Assists   int
	Won       bool
}

// MatchResult describes the terminal outcome of an Arena match (never touches DB directly).
type MatchResult struct {
	MatchID    string
	SceneID    uint32
	Mode       string
	MapID      int
	WinnerCamp int
	DurationMS int64
	Panicked   bool
	Abandoned  bool
	ActorStats []ActorMatchStat
}

// RNG abstracts deterministic random number generation (standard rand.Rand or pycompat.PythonRandom).
type RNG interface {
	Float64() float64
	Intn(n int) int
}

// ObservableShield captures one active shield entry matching observable_state.schema.json.
type ObservableShield struct {
	ShieldID  string `json:"shield_id"`
	Remaining string `json:"remaining"`
	School    string `json:"school"`
	ExpiresMS int64  `json:"expires_ms"`
}

// ObservableActor matches observable_state.schema.json for deterministic Python/Go diffing.
type ObservableActor struct {
	ObjectID  int                `json:"object_id"`
	TankID    int                `json:"tank_id"`
	Camp      int                `json:"camp"`
	Alive     bool               `json:"alive"`
	HP        string             `json:"hp"`
	MaxHP     string             `json:"max_hp"`
	Position  [2]int             `json:"position"`
	Shields   []ObservableShield `json:"shields"`
	Buffs     []ObservableBuff   `json:"buffs"`
	Cooldowns map[string]int64   `json:"cooldowns"`
}

// ObservableBuff captures one active buff inside ObservableActor.
type ObservableBuff struct {
	TemplateID int   `json:"template_id"`
	EndMS      int64 `json:"end_ms"`
	Stacks     int   `json:"stacks"`
}

// ObservableFrame captures the deterministic actor state snapshot at tick_ms.
type ObservableFrame struct {
	TickMS int64             `json:"tick_ms"`
	Actors []ObservableActor `json:"actors"`
}

type scheduledEvent struct {
	dueMS int64
	seq   uint64
	fn    func(a *Arena, nowMS int64)
}

type eventHeap []scheduledEvent

func (h eventHeap) Len() int { return len(h) }

func (h eventHeap) Less(i, j int) bool {
	if h[i].dueMS != h[j].dueMS {
		return h[i].dueMS < h[j].dueMS
	}
	return h[i].seq < h[j].seq
}

func (h eventHeap) Swap(i, j int) { h[i], h[j] = h[j], h[i] }

func (h *eventHeap) Push(x any) {
	*h = append(*h, x.(scheduledEvent))
}

func (h *eventHeap) Pop() any {
	old := *h
	n := len(old)
	item := old[n-1]
	old[n-1].fn = nil
	*h = old[:n-1]
	return item
}

// SummonConfig configures spawning a summon or temporary combat unit into an Arena.
type SummonConfig struct {
	TankID     int
	Level      int
	Strength   int
	Camp       int
	Position   geometry.IntPoint
	DurationMS int64 `arena:"non_deadline"`
	Behavior   TankBehavior
	Name       string
	IsNPC      bool
}

// ArenaConfig parameterizes creating a standalone Arena instance.
type ArenaConfig struct {
	MatchID       string
	SceneID       uint32
	Mode          string
	MapID         int
	Map           *geometry.BattleMap
	Catalog       *gamedata.Catalog
	Clock         clock.Clock
	RNG           RNG
	SerialStart   int
	InputBuffer   int
	TickInterval  time.Duration
	KillTarget    int
	MaxDurationMS int64
	OnPackets     func(sceneID uint32, pkts []Packet)
	OnFinish      func(result MatchResult)
	OnPanic       func(matchID string, recovered any, stack []byte)
	OnTick        func(a *Arena, nowMS int64)
	OnActorHP     func(a *Arena, target *TankActor, beforeHP *apd.Decimal, src *TankActor, nowMS int64)
	OnActorDeath  func(a *Arena, victim, killer *TankActor, nowMS int64)
}

// Arena runs a deterministic single-goroutine combat simulation room.
type Arena struct {
	MatchID       string
	SceneID       uint32
	Mode          string
	MapID         int
	Map           *geometry.BattleMap
	Catalog       *gamedata.Catalog
	Clock         clock.Clock
	DecCtx        *pycompat.DecimalContext
	ForcedBasicActor int
	Calc          *combatmath.Calculator
	RNG           RNG
	Deadlines     *DeadlineRegistry
	KillTarget    int
	MaxDurationMS int64

	serial            int
	eventSeq          uint64
	startMS           int64
	pending           eventHeap
	actors            *pycompat.OrderedMap[int, *TankActor]
	activeProjectiles *pycompat.OrderedMap[uint32, *FlightProjectile]
	objects           *pycompat.OrderedMap[uint32, geometry.Rect]
	hazards           *pycompat.OrderedMap[uint32, HazardObject]
	matchEndDeadline  Deadline

	scene   SceneUpdate
	packets []Packet

	finished   bool
	abandoned  bool
	paused     bool
	pausedAtMS int64
	started    atomic.Bool
	pausedFlag atomic.Bool
	resultMu   sync.RWMutex
	result     *MatchResult
	onPackets    func(sceneID uint32, pkts []Packet)
	onFinish     func(result MatchResult)
	onPanic      func(matchID string, recovered any, stack []byte)
	onTick       func(a *Arena, nowMS int64)
	onActorHP    func(a *Arena, target *TankActor, beforeHP *apd.Decimal, src *TankActor, nowMS int64)
	onActorDeath func(a *Arena, victim, killer *TankActor, nowMS int64)

	tickInterval time.Duration
	inputCh      chan InputCommand
	controlCh    chan func(*Arena)
	stopOnce     sync.Once
	stopCh       chan struct{}
	doneOnce     sync.Once
	doneCh       chan struct{}
}

// NewArena constructs an initialized Arena ready for synchronous Step() or Start(ctx).
func NewArena(cfg ArenaConfig) (*Arena, error) {
	if cfg.Map == nil {
		return nil, errors.New("arena requires non-nil BattleMap")
	}
	if cfg.Clock == nil {
		cfg.Clock = clock.NewReal()
	}
	if cfg.RNG == nil {
		cfg.RNG = rand.New(rand.NewSource(1)) //nolint:gosec // deterministic seeded fallback for tests/replays
	}
	if cfg.InputBuffer <= 0 {
		cfg.InputBuffer = defaultInputBuffer
	}
	if cfg.TickInterval <= 0 {
		cfg.TickInterval = defaultTickInterval
	}
	if cfg.MaxDurationMS <= 0 {
		cfg.MaxDurationMS = defaultMaxDurationMS
	}
	dc := pycompat.NewDecimalContext()
	nowMS := cfg.Clock.NowMillis()
	a := &Arena{
		MatchID:           cfg.MatchID,
		SceneID:           cfg.SceneID,
		Mode:              cfg.Mode,
		MapID:             cfg.MapID,
		Map:               cfg.Map,
		Catalog:           cfg.Catalog,
		Clock:             cfg.Clock,
		DecCtx:            dc,
		Calc:              combatmath.NewCalculator(dc),
		RNG:               cfg.RNG,
		Deadlines:         NewDeadlineRegistry(),
		KillTarget:        cfg.KillTarget,
		MaxDurationMS:     cfg.MaxDurationMS,
		serial:            cfg.SerialStart,
		startMS:           nowMS,
		actors:            pycompat.NewOrderedMap[int, *TankActor](16),
		activeProjectiles: pycompat.NewOrderedMap[uint32, *FlightProjectile](32),
		objects:           pycompat.NewOrderedMap[uint32, geometry.Rect](16),
		hazards:           pycompat.NewOrderedMap[uint32, HazardObject](8),
		onPackets:         cfg.OnPackets,
		onFinish:          cfg.OnFinish,
		onPanic:           cfg.OnPanic,
		onTick:            cfg.OnTick,
		onActorHP:         cfg.OnActorHP,
		onActorDeath:      cfg.OnActorDeath,
		tickInterval:      cfg.TickInterval,
		inputCh:           make(chan InputCommand, cfg.InputBuffer),
		controlCh:         make(chan func(*Arena), 32),
		stopCh:            make(chan struct{}),
		doneCh:            make(chan struct{}),
	}
	a.matchEndDeadline.Set(nowMS + cfg.MaxDurationMS)
	a.Deadlines.Register(&a.matchEndDeadline)
	heap.Init(&a.pending)
	return a, nil
}

// NewObjectID allocates a monotonic ID encoded as ((objectType << 26) | serial).
func (a *Arena) NewObjectID(objectType int) uint32 {
	a.serial++
	return uint32((objectType << 26) | a.serial)
}

// Queue schedules callback fn at dueMS preserving FIFO order for equal timestamps.
func (a *Arena) Queue(dueMS int64, fn func(a *Arena, nowMS int64)) {
	if fn == nil || a.finished {
		return
	}
	a.eventSeq++
	heap.Push(&a.pending, scheduledEvent{
		dueMS: dueMS,
		seq:   a.eventSeq,
		fn:    fn,
	})
}

// RegisterDeadline delegates registration of external deadlines into the Arena's ShiftAll registry.
func (a *Arena) RegisterDeadline(deadlines ...*Deadline) {
	a.Deadlines.Register(deadlines...)
}

// AddActor inserts an actor into deterministic actor order and triggers OnSpawn.
func (a *Arena) AddActor(actor *TankActor, nowMS int64) {
	a.registerActor(actor)
	if actor != nil {
		actor.Behavior.OnSpawn(a, actor, nowMS)
	}
}

// AddActorQueued inserts an actor and schedules OnSpawn on the event heap at spawnAtMS.
// Matches BattleArena.__init__ for deterministic golden trace replay.
func (a *Arena) AddActorQueued(actor *TankActor, spawnAtMS int64) {
	a.registerActor(actor)
	if actor != nil {
		id := actor.ID
		a.Queue(spawnAtMS, func(ar *Arena, dueMS int64) {
			if cur, ok := ar.Actor(id); ok {
				cur.Behavior.OnSpawn(ar, cur, dueMS)
			}
		})
	}
}

func (a *Arena) registerActor(actor *TankActor) {
	if actor == nil {
		return
	}
	if actor.Behavior == nil {
		actor.Behavior = &BaseBehavior{}
	}
	if actor.Cooldowns == nil {
		actor.Cooldowns = pycompat.NewOrderedMap[int, *CooldownSlot](5)
	}
	if actor.Buffs == nil {
		actor.Buffs = pycompat.NewOrderedMap[uint32, *BuffInstance](8)
	}
	a.Deadlines.Register(&actor.ForcedUntil, &actor.RespawnAt)
	a.actors.Set(actor.ID, actor)
}

// AddObject allocates an ObjectTypeMapObject ID, registers it, and emits S1556.
func (a *Arena) AddObject(templateID, camp, ownerID int, pos geometry.IntPoint) uint32 {
	return a.AddObjectWithType(ObjectTypeMapObject, templateID, camp, ownerID, pos)
}

// AddObjectWithType allocates a dynamic object ID of objectType, registers it, and emits S1556.
func (a *Arena) AddObjectWithType(objectType, templateID, camp, ownerID int, pos geometry.IntPoint) uint32 {
	id := a.NewObjectID(objectType)
	a.objects.Set(id, geometry.Rect{
		Left:   float64(pos.X),
		Top:    float64(pos.Y),
		Right:  float64(pos.X),
		Bottom: float64(pos.Y),
	})
	a.EmitPacket(EncodeSpawnObject(a.SceneID, id, uint32(templateID), int16(pos.X), int16(pos.Y), 0, uint8(camp), 0, uint32(ownerID)))
	return id
}

// RemoveObject deletes a dynamic map object and emits Removed or ExpiredBullets scene vector.
func (a *Arena) RemoveObject(id uint32, destroyed bool) {
	if !a.objects.Has(id) {
		return
	}
	a.objects.Delete(id)
	if destroyed {
		a.scene.Removed = append(a.scene.Removed, id)
	} else {
		a.scene.ExpiredBullets = append(a.scene.ExpiredBullets, id)
	}
}

// TeamVisible reports whether actor's camp has line-of-sight visibility to target within 960px.
func (a *Arena) TeamVisible(actor, target *TankActor, nowMS int64) bool {
	if actor == nil || target == nil || !target.Alive {
		return false
	}
	targetPos := target.PositionAt(nowMS)
	targetTypes := target.BuffTypes(a, nowMS)
	_, invisible := targetTypes[26]
	_, revealed := targetTypes[32]
	if invisible && !revealed {
		return false
	}
	for _, scout := range a.actors.Values() {
		if !scout.Alive || scout.Camp != actor.Camp || scout.IsNPC {
			continue
		}
		scoutPos := scout.PositionAt(nowMS)
		if geometry.Dist(scoutPos, targetPos) > 960.0 {
			continue
		}
		var exclude []geometry.Rect
		if mr, ok := target.Behavior.(MapActorRect); ok {
			if rect, hasRect := mr.CollisionRect(); hasRect {
				exclude = []geometry.Rect{rect}
			}
		}
		if _, blocked := a.Map.WallContact(scoutPos, targetPos, 0, exclude, false); !blocked {
			return true
		}
	}
	return false
}

// RemoveActor marks an actor out-of-room and emits a Removed scene event.
func (a *Arena) RemoveActor(actorID int) {
	actor, ok := a.actors.Get(actorID)
	if !ok {
		return
	}
	actor.InRoom = false
	actor.Alive = false
	actor.Motion = nil
	a.scene.Removed = append(a.scene.Removed, uint32(actorID))
	a.actors.Delete(actorID)
}

// Actor looks up an actor by ID.
func (a *Arena) Actor(actorID int) (*TankActor, bool) {
	return a.actors.Get(actorID)
}

// ActorsInOrder returns all actors in deterministic insertion order.
func (a *Arena) ActorsInOrder() []*TankActor {
	return a.actors.Values()
}

// SpawnSummon creates a temporary summon or NPC actor with an ObjectTypeRobo ID.
func (a *Arena) SpawnSummon(owner *TankActor, cfg SummonConfig, nowMS int64) (*TankActor, error) {
	if a.Catalog == nil {
		return nil, errors.New("cannot spawn summon without catalog")
	}
	level := cfg.Level
	if level <= 0 && owner != nil {
		level = owner.TankLevel
	}
	if level <= 0 {
		level = 1
	}
	stats, err := a.Catalog.TankStats(cfg.TankID, level, cfg.Strength)
	if err != nil {
		return nil, fmt.Errorf("summon tank stats %d: %w", cfg.TankID, err)
	}
	id := int(a.NewObjectID(ObjectTypeRobo))
	camp := cfg.Camp
	if camp == 0 && owner != nil {
		camp = owner.Camp
	}
	ownerID := 0
	if owner != nil {
		ownerID = owner.ID
	}
	actor := NewTankActor(TankActorConfig{
		ID:           id,
		Name:         cfg.Name,
		TankID:       cfg.TankID,
		TankLevel:    level,
		TankStrength: cfg.Strength,
		Camp:         camp,
		IsSummon:     !cfg.IsNPC,
		IsNPC:        cfg.IsNPC,
		OwnerID:      ownerID,
		Position:     cfg.Position,
		Stats:        stats,
		Behavior:     cfg.Behavior,
	})
	a.AddActor(actor, nowMS)
	if cfg.DurationMS > 0 {
		gen := actor.Generation
		a.Queue(nowMS+cfg.DurationMS, func(ar *Arena, _ int64) {
			cur, ok := ar.actors.Get(id)
			if ok && cur.Generation == gen {
				ar.RemoveActor(id)
			}
		})
	}
	return actor, nil
}

// WaterWallRects returns all active temporary water wall rects across arena actors in deterministic order.
func (a *Arena) WaterWallRects(nowMS int64) []geometry.Rect {
	var rects []geometry.Rect
	for _, actor := range a.actors.Values() {
		if provider, ok := actor.Behavior.(WaterWallProvider); ok {
			rects = append(rects, provider.WaterWallRects(nowMS)...)
		}
	}
	return rects
}

// ClipMotion constrains dest inside map bounds, temporary water walls, and static obstacle clearances.
func (a *Arena) ClipMotion(start, dest geometry.Point, nowMS int64) geometry.IntPoint {
	clipped := a.Map.ClipTankMotion(start, dest)
	water := a.WaterWallRects(nowMS)
	if hit, ok := geometry.RectContact(start, geometry.Point{X: float64(clipped.X), Y: float64(clipped.Y)}, water, geometry.TankMoveHalf-0.001); ok {
		frac := math.Max(0, hit-0.0001)
		p := geometry.PointAt(start, geometry.Point{X: float64(clipped.X), Y: float64(clipped.Y)}, frac)
		clipped = geometry.IntPoint{X: int(pycompat.Round(p.X)), Y: int(pycompat.Round(p.Y))}
	}
	clampedStart := a.Map.ClampTankPosition(start)
	return a.Map.ClearTankLanding(
		geometry.Point{X: float64(clampedStart.X), Y: float64(clampedStart.Y)},
		geometry.Point{X: float64(clipped.X), Y: float64(clipped.Y)},
		water,
	)
}

// FreePosition finds the nearest unblocked walkable position around pos outside water/walls/occupied actors.
func (a *Arena) FreePosition(pos geometry.Point, nowMS int64, occupied []geometry.Point) (geometry.IntPoint, bool) {
	return a.FreePositionWithExtra(pos, nowMS, nil, occupied)
}

// FreePositionWithExtra finds the nearest unblocked walkable position around pos excluding extra rects and occupied actors.
func (a *Arena) FreePositionWithExtra(pos geometry.Point, nowMS int64, extra []geometry.Rect, occupied []geometry.Point) (geometry.IntPoint, bool) {
	clamped := a.Map.ClampTankPosition(pos)
	rects := a.WaterWallRects(nowMS)
	if len(extra) > 0 {
		combined := make([]geometry.Rect, 0, len(rects)+len(extra))
		combined = append(combined, rects...)
		combined = append(combined, extra...)
		rects = combined
	}
	candidates := make([]geometry.IntPoint, 0, 1+len(rects)*4)
	seen := make(map[geometry.IntPoint]struct{}, 1+len(rects)*4)
	addCand := func(p geometry.IntPoint) {
		if _, ok := seen[p]; !ok {
			seen[p] = struct{}{}
			candidates = append(candidates, p)
		}
	}
	addCand(clamped)
	for _, r := range rects {
		addCand(geometry.IntPoint{X: int(pycompat.Round(r.Left - geometry.TankMoveHalf)), Y: clamped.Y})
		addCand(geometry.IntPoint{X: int(pycompat.Round(r.Right + geometry.TankMoveHalf)), Y: clamped.Y})
		addCand(geometry.IntPoint{X: clamped.X, Y: int(pycompat.Round(r.Top - geometry.TankMoveHalf))})
		addCand(geometry.IntPoint{X: clamped.X, Y: int(pycompat.Round(r.Bottom + geometry.TankMoveHalf))})
	}
	var best geometry.IntPoint
	bestDist := math.Inf(1)
	found := false
	for _, c := range candidates {
		pt := geometry.Point{X: float64(c.X), Y: float64(c.Y)}
		if a.Map.ClampTankPosition(pt) != c || !a.Map.InPlayableRegion(pt) {
			continue
		}
		if _, hit := geometry.RectContact(pt, pt, rects, geometry.TankMoveHalf-0.001); hit {
			continue
		}
		if _, hit := a.Map.WallContact(pt, pt, geometry.TankMoveHalf-0.001, nil, false); hit {
			continue
		}
		blocked := false
		for _, occ := range occupied {
			if geometry.Dist(pt, occ) < geometry.TankMoveHalf*2 {
				blocked = true
				break
			}
		}
		if blocked {
			continue
		}
		d := geometry.Dist(geometry.Point{X: float64(clamped.X), Y: float64(clamped.Y)}, pt)
		if !found || d < bestDist || (d == bestDist && (c.X < best.X || (c.X == best.X && c.Y < best.Y))) {
			best = c
			bestDist = d
			found = true
		}
	}
	return best, found
}

// EmitPacket queues a non-scene Packet to be flushed at the end of the current Step/HandleInput.
func (a *Arena) EmitPacket(pkt Packet) {
	a.packets = append(a.packets, pkt)
}

// QueueSceneUpdate exposes the current step's SceneUpdate accumulator so actor methods append to it.
func (a *Arena) QueueSceneUpdate() *SceneUpdate {
	return &a.scene
}

// RegisterProjectile records an active projectile so ShiftAll shifts its deadlines.
func (a *Arena) RegisterProjectile(proj *FlightProjectile) {
	if proj != nil {
		a.activeProjectiles.Set(proj.ID, proj)
	}
}

// UnregisterProjectile stops tracking a finished projectile.
func (a *Arena) UnregisterProjectile(id uint32) {
	a.activeProjectiles.Delete(id)
}

// ActiveProjectiles returns all in-flight projectiles in deterministic order.
func (a *Arena) ActiveProjectiles() []*FlightProjectile {
	return a.activeProjectiles.Values()
}

// RegisterHazard records an active ground hazard or warning zone for Bot AI evasion.
func (a *Arena) RegisterHazard(h HazardObject) {
	a.hazards.Set(h.ID, h)
}

// RemoveHazard deletes a hazard from active Bot AI tracking.
func (a *Arena) RemoveHazard(id uint32) {
	a.hazards.Delete(id)
}

// ActiveHazards returns active hazards in deterministic insertion order.
func (a *Arena) ActiveHazards() []HazardObject {
	return a.hazards.Values()
}

// SetTickHook installs an external per-tick callback (e.g. Bot AI controller).
func (a *Arena) SetTickHook(fn func(a *Arena, nowMS int64)) {
	a.onTick = fn
}

// SetHPHook installs an external callback invoked after each CommitHP transition.
func (a *Arena) SetHPHook(fn func(a *Arena, target *TankActor, beforeHP *apd.Decimal, src *TankActor, nowMS int64)) {
	a.onActorHP = fn
}

// SetDeathHook installs an external callback invoked on each actor death before match evaluation.
func (a *Arena) SetDeathHook(fn func(a *Arena, victim, killer *TankActor, nowMS int64)) {
	a.onActorDeath = fn
}

// HandleInput processes one client command synchronously at nowMS and returns emitted packets.
func (a *Arena) HandleInput(actorID int, msgID uint16, payload []byte, nowMS int64) []Packet {
	pkts := a.Step(nowMS)
	if a.finished {
		return pkts
	}
	actor, ok := a.actors.Get(actorID)
	if ok && actor.InRoom {
		actor.HandleInput(a, msgID, payload, nowMS)
	}
	pkts = append(pkts, a.flushPackets()...)
	return pkts
}

// Step advances simulation events and actor updates up to nowMS and returns emitted packets.
func (a *Arena) Step(nowMS int64) []Packet {
	if a.finished {
		return nil
	}
	for a.pending.Len() > 0 && a.pending[0].dueMS <= nowMS {
		ev := heap.Pop(&a.pending).(scheduledEvent)
		ev.fn(a, ev.dueMS)
		if a.finished {
			break
		}
	}
	if !a.finished {
		for _, actor := range a.actors.Values() {
			if actor.InRoom {
				if actor.NoelBoxID != 0 {
					if box, ok := a.actors.Get(actor.NoelBoxID); ok {
						if hp, ok2 := box.Behavior.(StasisHoldProvider); ok2 {
							hp.HoldTarget(a, actor, nowMS)
						}
					}
				}
				actor.Update(a, nowMS)
			}
		}
		if a.onTick != nil && !a.finished {
			a.onTick(a, nowMS)
		}
		a.evaluateMatchEnd(nowMS)
	}
	return a.flushPackets()
}

func (a *Arena) flushPackets() []Packet {
	var out []Packet
	if !a.scene.IsEmpty() {
		out = append(out, EncodeSceneUpdate(a.scene))
		a.scene = SceneUpdate{}
	}
	if len(a.packets) > 0 {
		out = append(out, a.packets...)
		a.packets = nil
	}
	return out
}

// ShiftAll shifts every registered Deadline, queued event timestamp, projectile, motion, buff,
// and shield timestamp by deltaMS for deterministic pause/resume without drift (spec §5).
func (a *Arena) ShiftAll(deltaMS int64) {
	if deltaMS == 0 {
		return
	}
	a.Deadlines.ShiftAll(deltaMS)
	for i := range a.pending {
		a.pending[i].dueMS += deltaMS
	}
	for _, proj := range a.activeProjectiles.Values() {
		proj.Shift(deltaMS)
	}
	for _, actor := range a.actors.Values() {
		actor.ShiftDeadlines(deltaMS)
	}
}

// Snapshot returns an observable state frame matching observable_state.schema.json.
func (a *Arena) Snapshot(nowMS int64) ObservableFrame {
	actors := a.actors.Values()
	sort.Slice(actors, func(i, j int) bool {
		return actors[i].ID < actors[j].ID
	})
	frame := ObservableFrame{
		TickMS: nowMS,
		Actors: make([]ObservableActor, 0, len(actors)),
	}
	for _, actor := range actors {
		pos := actor.PositionAt(nowMS)
		var shields []combatmath.Shield
		for _, s := range actor.Shields {
			if s.ExpiresMS > nowMS {
				shields = append(shields, s)
			}
		}
		sort.Slice(shields, func(i, j int) bool {
			if shields[i].ExpiresMS != shields[j].ExpiresMS {
				return shields[i].ExpiresMS < shields[j].ExpiresMS
			}
			return shields[i].ShieldID < shields[j].ShieldID
		})
		obsShields := make([]ObservableShield, 0, len(shields))
		for _, s := range shields {
			obsShields = append(obsShields, ObservableShield{
				ShieldID:  s.ShieldID,
				Remaining: pycompat.FormatString(s.Remaining),
				School:    string(s.School),
				ExpiresMS: s.ExpiresMS,
			})
		}
		var buffs []ObservableBuff
		for _, b := range actor.Buffs.Values() {
			if b.End.Active && b.End.AtMS > nowMS {
				buffs = append(buffs, ObservableBuff{
					TemplateID: b.TemplateID,
					EndMS:      b.End.AtMS,
					Stacks:     b.Stacks,
				})
			}
		}
		sort.Slice(buffs, func(i, j int) bool {
			if buffs[i].TemplateID != buffs[j].TemplateID {
				return buffs[i].TemplateID < buffs[j].TemplateID
			}
			return buffs[i].EndMS < buffs[j].EndMS
		})
		cooldowns := make(map[string]int64, actor.Cooldowns.Len())
		for _, slot := range actor.Cooldowns.Values() {
			key := fmt.Sprintf("%d", slot.Slot)
			cooldowns[key] = slot.End.AtMS
		}
		frame.Actors = append(frame.Actors, ObservableActor{
			ObjectID:  actor.ID,
			TankID:    actor.TankID,
			Camp:      actor.Camp,
			Alive:     actor.Alive,
			HP:        pycompat.FormatString(actor.HP),
			MaxHP:     pycompat.FormatString(actor.MaxHP),
			Position:  [2]int{int(pycompat.Round(pos.X)), int(pycompat.Round(pos.Y))},
			Shields:   obsShields,
			Buffs:     buffs,
			Cooldowns: cooldowns,
		})
	}
	return frame
}

func (a *Arena) evaluateMatchEnd(nowMS int64) {
	if a.finished {
		return
	}
	winnerCamp := 0
	if a.KillTarget > 0 {
		campKills := [3]int{}
		for _, actor := range a.actors.Values() {
			if actor.Camp == 1 || actor.Camp == 2 {
				campKills[actor.Camp] += actor.Kills
			}
		}
		switch {
		case campKills[1] >= a.KillTarget:
			winnerCamp = 1
		case campKills[2] >= a.KillTarget:
			winnerCamp = 2
		}
	}
	if winnerCamp == 0 && a.matchEndDeadline.Due(nowMS) {
		winnerCamp = a.leadingCampByKills()
	}
	if winnerCamp != 0 || a.matchEndDeadline.Due(nowMS) {
		a.finishMatch(winnerCamp, nowMS, false)
	}
}

func (a *Arena) leadingCampByKills() int {
	campKills := [3]int{}
	for _, actor := range a.actors.Values() {
		if actor.Camp == 1 || actor.Camp == 2 {
			campKills[actor.Camp] += actor.Kills
		}
	}
	if campKills[1] > campKills[2] {
		return 1
	}
	if campKills[2] > campKills[1] {
		return 2
	}
	return 1
}

func (a *Arena) finishMatch(winnerCamp int, nowMS int64, panicked bool) {
	if a.finished {
		return
	}
	a.finished = true
	actors := a.actors.Values()
	stats := make([]ActorMatchStat, 0, len(actors))
	for _, actor := range actors {
		if actor.IsSummon {
			continue
		}
		stats = append(stats, ActorMatchStat{
			ProfileID: int64(actor.AcctID),
			ActorID:   actor.ID,
			Camp:      actor.Camp,
			TankID:    actor.TankID,
			Kills:     actor.Kills,
			Deaths:    actor.Deaths,
			Assists:   actor.Assists,
			Won:       winnerCamp != 0 && actor.Camp == winnerCamp,
		})
	}
	res := MatchResult{
		MatchID:    a.MatchID,
		SceneID:    a.SceneID,
		Mode:       a.Mode,
		MapID:      a.MapID,
		WinnerCamp: winnerCamp,
		DurationMS: nowMS - a.startMS,
		Panicked:   panicked,
		Abandoned:  a.abandoned,
		ActorStats: stats,
	}
	a.resultMu.Lock()
	a.result = &res
	a.resultMu.Unlock()
	if a.onPackets != nil {
		if pkts := a.flushPackets(); len(pkts) > 0 {
			a.onPackets(a.SceneID, pkts)
		}
	}
	if a.onFinish != nil {
		a.onFinish(res)
	}
}

// Finished reports whether the match has terminated.
func (a *Arena) Finished() bool {
	return a.finished
}

// Done closes when the Arena goroutine exits (or Finish runs synchronously).
func (a *Arena) Done() <-chan struct{} {
	return a.doneCh
}

// Result returns a copy of the terminal MatchResult if the Arena has finished.
func (a *Arena) Result() (MatchResult, bool) {
	a.resultMu.RLock()
	defer a.resultMu.RUnlock()
	if a.result == nil {
		return MatchResult{}, false
	}
	return *a.result, true
}

// SubmitInput enqueues an InputCommand onto the bounded Arena channel without blocking.
func (a *Arena) SubmitInput(cmd InputCommand) bool {
	select {
	case <-a.stopCh:
		return false
	case <-a.doneCh:
		return false
	default:
	}
	select {
	case a.inputCh <- cmd:
		return true
	default:
		return false
	}
}

// StartMS returns the arena's effective start timestamp in milliseconds (shifted on resume).
func (a *Arena) StartMS() int64 {
	return a.startMS
}

// IsPaused reports whether the arena simulation clock is currently paused.
func (a *Arena) IsPaused() bool {
	return a.pausedFlag.Load()
}

// Do executes fn on the Arena's simulation goroutine (or directly if not yet started).
// Returns false if the Arena has already terminated. Never call Do from OnPackets/OnFinish.
func (a *Arena) Do(fn func(a *Arena)) bool {
	if fn == nil {
		return false
	}
	if !a.started.Load() {
		fn(a)
		return true
	}
	done := make(chan struct{})
	wrapped := func(ar *Arena) {
		defer close(done)
		fn(ar)
	}
	select {
	case <-a.doneCh:
		return false
	case a.controlCh <- wrapped:
	}
	select {
	case <-done:
		return true
	case <-a.doneCh:
		return false
	}
}

// SetPaused pauses or resumes the arena simulation, shifting all registered deadlines on resume
// so pause duration causes zero cooldown/buff/match-timer drift.
func (a *Arena) SetPaused(paused bool) bool {
	return a.Do(func(ar *Arena) {
		if ar.finished || ar.paused == paused {
			return
		}
		nowMS := ar.Clock.NowMillis()
		if paused {
			ar.paused = true
			ar.pausedAtMS = nowMS
			ar.pausedFlag.Store(true)
			return
		}
		ar.paused = false
		ar.pausedFlag.Store(false)
		delta := nowMS - ar.pausedAtMS
		if delta > 0 {
			ar.ShiftAll(delta)
			ar.startMS += delta
		}
	})
}

// ForceFinish terminates an unfinished Arena with an explicit winnerCamp or Abandoned marker.
func (a *Arena) ForceFinish(winnerCamp int, abandoned bool) bool {
	return a.Do(func(ar *Arena) {
		if ar.finished {
			return
		}
		ar.abandoned = abandoned
		ar.finishMatch(winnerCamp, ar.Clock.NowMillis(), false)
	})
}

// Start launches the Arena's dedicated simulation goroutine (1 goroutine / Arena).
// Any panic inside a tick, input handler, or tank behavior is isolated by defer recover().
func (a *Arena) Start(ctx context.Context) (stop func()) {
	a.started.Store(true)
	stopFn := func() {
		a.stopOnce.Do(func() {
			close(a.stopCh)
		})
	}

	go func() {
		ticker := time.NewTicker(a.tickInterval)
		defer ticker.Stop()
		defer a.doneOnce.Do(func() {
			close(a.doneCh)
		})
		defer func() {
			if r := recover(); r != nil {
				stack := debug.Stack()
				nowMS := a.Clock.NowMillis()
				a.finishMatch(0, nowMS, true)
				if a.onPanic != nil {
					a.onPanic(a.MatchID, r, stack)
				}
			}
		}()

		for !a.finished {
			select {
			case <-ctx.Done():
				a.finishMatch(a.leadingCampByKills(), a.Clock.NowMillis(), false)
				return
			case <-a.stopCh:
				a.finishMatch(a.leadingCampByKills(), a.Clock.NowMillis(), false)
				return
			case fn := <-a.controlCh:
				fn(a)
			case cmd := <-a.inputCh:
				if a.paused {
					continue
				}
				pkts := a.HandleInput(cmd.ActorID, cmd.MsgID, cmd.Payload, a.Clock.NowMillis())
				if len(pkts) > 0 && a.onPackets != nil {
					a.onPackets(a.SceneID, pkts)
				}
			case <-ticker.C:
				if a.paused {
					continue
				}
				pkts := a.Step(a.Clock.NowMillis())
				if len(pkts) > 0 && a.onPackets != nil {
					a.onPackets(a.SceneID, pkts)
				}
			}
		}
	}()

	return stopFn
}

// ZeroDecimal returns a fresh 0 decimal.
func ZeroDecimal() *apd.Decimal {
	return pycompat.DecimalFromInt(0)
}
