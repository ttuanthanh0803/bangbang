package arena

import (
	"container/heap"
	"context"
	"errors"
	"fmt"
	"log"
	"log/slog"
	"math"
	"math/rand"
	"runtime/debug"
	"sort"
	"strconv"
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

	defaultTickInterval  = 20 * time.Millisecond
	defaultInputBuffer   = 256
	defaultMaxDurationMS = 5 * 60 * 1000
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
	IsPK          bool
	IntroUntilMS  int64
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
	MatchID          string
	SceneID          uint32
	Mode             string
	MapID            int
	IsPK             bool
	Map              *geometry.BattleMap
	Catalog          *gamedata.Catalog
	Clock            clock.Clock
	DecCtx           *pycompat.DecimalContext
	ForcedBasicActor int
	Calc             *combatmath.Calculator
	RNG              RNG
	Deadlines        *DeadlineRegistry
	KillTarget       int
	MaxDurationMS    int64
	MapObjects       *MapObjectsState
	ActiveCaster     *TankActor
	CurrentSlot      int
	DamageContextID  uint32
	QueueWrapper     func(func(*Arena, int64)) func(*Arena, int64)
	damageSeq        uint32

	serial            int
	eventSeq          uint64
	startMS           int64
	lastStepMS        int64
	pending           eventHeap
	actors            *pycompat.OrderedMap[int, *TankActor]
	activeProjectiles *pycompat.OrderedMap[uint32, *FlightProjectile]
	objects           *pycompat.OrderedMap[uint32, geometry.Rect]
	hazards           *pycompat.OrderedMap[uint32, HazardObject]
	matchEndDeadline  Deadline
	introUntil        Deadline

	CurrentFlight   *FlightProjectile
	lastDamageSkill uint32

	scene   SceneUpdate
	packets []Packet

	finished         bool
	abandoned        bool
	paused           bool
	pausedAtMS       int64
	started          atomic.Bool
	pausedFlag       atomic.Bool
	finishedFlag     atomic.Bool
	resultMu         sync.RWMutex
	result           *MatchResult
	onPackets        func(sceneID uint32, pkts []Packet)
	onFinish         func(result MatchResult)
	onPanic          func(matchID string, recovered any, stack []byte)
	onTick           func(a *Arena, nowMS int64)
	onActorHP        func(a *Arena, target *TankActor, beforeHP *apd.Decimal, src *TankActor, nowMS int64)
	onActorDeath     func(a *Arena, victim, killer *TankActor, nowMS int64)
	onActorRespawn   func(a *Arena, actor *TankActor, nowMS int64)
	respawnDelayFn   func(a *Arena, actor *TankActor, nowMS int64) int64
	onGeometryChange func(a *Arena)
	onMapObjectDeath func(a *Arena, obj, killer *TankActor, nowMS int64)
	matchEndHook     func(a *Arena, nowMS int64) (int, bool)
	inputGate        func(a *Arena, nowMS int64) bool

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
		IsPK:              cfg.IsPK,
		Map:               cfg.Map,
		Catalog:           cfg.Catalog,
		Clock:             cfg.Clock,
		DecCtx:            dc,
		Calc:              combatmath.NewCalculator(dc),
		RNG:               cfg.RNG,
		Deadlines:         NewDeadlineRegistry(),
		KillTarget:        cfg.KillTarget,
		MaxDurationMS:     cfg.MaxDurationMS,
		MapObjects:        NewMapObjectsState(),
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
	if cfg.IntroUntilMS > 0 {
		a.introUntil.Set(cfg.IntroUntilMS)
	}
	a.Deadlines.Register(&a.matchEndDeadline, &a.introUntil)
	a.MapObjects.RegisterDeadlines(a.Deadlines)
	a.MapObjects.OnGrantXP = func(ar *Arena, tank *TankActor, amount int, pos geometry.IntPoint, ts int64) bool {
		if tank == nil || tank.BattleLevel == nil || !BattleLevelsEnabledForActor(ar, tank) {
			return false
		}
		pt := geometry.Point{X: float64(pos.X), Y: float64(pos.Y)}
		pkts := GrantBattleExp(ar, tank, tank.BattleLevel, amount, ts, &pt, false, tank.RefreshStatsOpts(ar))
		for _, p := range pkts {
			ar.EmitPacket(p)
		}
		return true
	}
	heap.Init(&a.pending)
	return a, nil
}

func (a *Arena) nextDamageKeyID() uint32 {
	a.damageSeq++
	return a.damageSeq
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
	if a.QueueWrapper != nil {
		fn = a.QueueWrapper(fn)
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
	if actor != nil && !actor.IsNPC && actor.TankID > 0 && a.Catalog != nil && (actor.BasicSkillID == 0 || actor.BasicSkillID == 1000001) {
		if row, err := a.Catalog.TableRowRef("TankBaseTemplate_table.xml", map[string]string{"nTankId": strconv.Itoa(actor.TankID)}); err == nil {
			if nb, convErr := strconv.Atoi(row["nBullet"]); convErr == nil && nb > 0 {
				actor.BasicSkillID = nb
			}
		}
	}
	a.registerActor(actor)
	if actor != nil {
		if actor.Crystal != nil && !actor.Crystal.HealAt.Active {
			actor.Crystal.HealAt.Set(nowMS + 5000)
		}
		if actor.Guild != nil && actor.Guild.Eligible {
			if a.Catalog != nil {
				wasFullHP := actor.HP != nil && actor.MaxHP != nil && actor.HP.Cmp(actor.MaxHP) == 0
				ApplyGuildPassives(a.Catalog, a.DecCtx, actor.Stats, actor.Guild.Build)
				if wasFullHP {
					hp := statDecimalOrDefault(actor.Stats, "iHp", "1000")
					actor.HP = cloneDecimal(hp)
					actor.MaxHP = cloneDecimal(hp)
				}
				actor.LastSpeed = statIntOrDefault(actor.Stats, "iSpeed", 180)
				actor.LastInterval = statIntOrDefault(actor.Stats, "iFireInterv", 1000)
			}
			SpawnGuildPassives(a, actor.Guild, actor, nowMS)
		}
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
	a.Deadlines.Register(&actor.ForcedUntil, &actor.RespawnAt, &actor.CaoCaoHostageEnd, &actor.PortalSafeUntil, &actor.PKSafeUntil, &actor.RepairReadyAt)
	if actor.Crystal != nil {
		a.Deadlines.Register(&actor.Crystal.HealAt)
	}
	if actor.Guild != nil {
		actor.Guild.RegisterDeadlines(a.Deadlines)
	}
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

// AddFriendlyObjectWithType registers a dynamic map object whose S1556 spawn packet is visible only to camp allies.
func (a *Arena) AddFriendlyObjectWithType(objectType, templateID, camp, ownerID int, pos geometry.IntPoint) uint32 {
	id := a.NewObjectID(objectType)
	a.objects.Set(id, geometry.Rect{
		Left:   float64(pos.X),
		Top:    float64(pos.Y),
		Right:  float64(pos.X),
		Bottom: float64(pos.Y),
	})
	pkt := EncodeSpawnObject(a.SceneID, id, uint32(templateID), int16(pos.X), int16(pos.Y), 0, uint8(camp), 0, uint32(ownerID))
	for _, act := range a.ActorsInOrder() {
		if act.Camp == camp {
			p := pkt
			p.ViewerID = act.ID
			a.EmitPacket(p)
		}
	}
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
	for _, scout := range a.actors.ValuesView() {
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

// ActorsView returns the internal actor slice directly without cloning for read-only iteration.
// Callers MUST NOT mutate the slice or spawn/remove actors during iteration.
func (a *Arena) ActorsView() []*TankActor {
	return a.actors.ValuesView()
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
		ID:             id,
		Name:           cfg.Name,
		TankID:         cfg.TankID,
		TankLevel:      level,
		TankStrength:   cfg.Strength,
		Camp:           camp,
		IsSummon:       true,
		IsNPC:          cfg.IsNPC,
		OwnerID:        ownerID,
		Position:       cfg.Position,
		RespawnDelayMS: -1,
		Stats:          stats,
		Behavior:       cfg.Behavior,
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
	return a.clipMotionWithWaterMode(start, dest, nowMS, false)
}

// ClipDashMotion allows dashes that ignore obstacles to pass through temporary water walls
// while still preventing the endpoint from landing inside walls or water walls.
func (a *Arena) ClipDashMotion(start, dest geometry.Point, nowMS int64) geometry.IntPoint {
	return a.clipMotionWithWaterMode(start, dest, nowMS, true)
}

func (a *Arena) clipMotionWithWaterMode(start, dest geometry.Point, nowMS int64, allowPassWater bool) geometry.IntPoint {
	clipped := a.Map.ClipTankMotion(start, dest)
	water := a.WaterWallRects(nowMS)
	if len(water) > 0 {
		clippedPt := geometry.Point{X: float64(clipped.X), Y: float64(clipped.Y)}
		hitStart := start
		if allowPassWater {
			hitStart = clippedPt
		}
		if hit, ok := geometry.RectContact(hitStart, clippedPt, water, geometry.TankMoveHalf-0.001); ok {
			if allowPassWater {
				if rayHit, ok2 := geometry.RectContact(start, clippedPt, water, geometry.TankMoveHalf-0.001); ok2 {
					hit = rayHit
				}
			}
			frac := math.Max(0, hit-0.0001)
			p := geometry.PointAt(start, clippedPt, frac)
			clipped = geometry.IntPoint{X: int(pycompat.Round(p.X)), Y: int(pycompat.Round(p.Y))}
		}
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
	if !a.scene.IsEmpty() {
		a.packets = append(a.packets, EncodeSceneUpdate(a.scene))
		a.scene = SceneUpdate{}
	}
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
	if a == nil || a.activeProjectiles == nil {
		return nil
	}
	return a.activeProjectiles.Values()
}

// CurrentFlightTemplate returns the SkillTemplate of the projectile currently stepping, or 0.
func (a *Arena) CurrentFlightTemplate() uint32 {
	if a != nil && a.CurrentFlight != nil && a.CurrentFlight.SkillTemplate > 0 {
		return uint32(a.CurrentFlight.SkillTemplate)
	}
	return 0
}

// LastDamageSkill returns the most recent non-zero SkillID passed through Damage.
func (a *Arena) LastDamageSkill() uint32 {
	if a != nil {
		return a.lastDamageSkill
	}
	return 0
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

// SetRespawnHook installs an external callback invoked when an actor respawns.
func (a *Arena) SetRespawnHook(fn func(a *Arena, actor *TankActor, nowMS int64)) {
	a.onActorRespawn = fn
}

// SetRespawnDelayFn installs a callback computing respawn delay in ms (<=0 suppresses respawn).
func (a *Arena) SetRespawnDelayFn(fn func(a *Arena, actor *TankActor, nowMS int64) int64) {
	a.respawnDelayFn = fn
}

// SetGeometryChangeHook installs an external callback invoked when destructible map geometry changes.
func (a *Arena) SetGeometryChangeHook(fn func(a *Arena)) {
	a.onGeometryChange = fn
}

// SetMapObjectDeathHook installs an external callback invoked when a MapObject is destroyed.
func (a *Arena) SetMapObjectDeathHook(fn func(a *Arena, obj, killer *TankActor, nowMS int64)) {
	a.onMapObjectDeath = fn
}

// SetMatchEndHook installs an external evaluator for mode-specific victory conditions.
func (a *Arena) SetMatchEndHook(fn func(a *Arena, nowMS int64) (int, bool)) {
	a.matchEndHook = fn
}

// SetIntroUntil configures the pre-match lock timestamp in ms.
func (a *Arena) SetIntroUntil(ms int64) {
	if ms > 0 {
		a.introUntil.Set(ms)
	} else {
		a.introUntil.Clear()
	}
}

// IntroUntilMS returns the pre-match lock timestamp in ms (0 if inactive).
func (a *Arena) IntroUntilMS() int64 {
	if !a.introUntil.Active {
		return 0
	}
	return a.introUntil.AtMS
}

// SetInputGate installs a predicate controlling InputOpen.
func (a *Arena) SetInputGate(gate func(a *Arena, nowMS int64) bool) {
	a.inputGate = gate
}

// InputOpen reports whether client combat inputs are currently accepted at nowMS.
func (a *Arena) InputOpen(nowMS int64) bool {
	if a.finished {
		return false
	}
	if a.introUntil.Active && nowMS < a.introUntil.AtMS {
		return false
	}
	if a.inputGate != nil && !a.inputGate(a, nowMS) {
		return false
	}
	return true
}

// FinishWithWinner terminates an unfinished match with the specified winnerCamp.
func (a *Arena) FinishWithWinner(winnerCamp int, nowMS int64) {
	a.finishMatch(winnerCamp, nowMS, false)
}

// HandleInput processes one client command synchronously at nowMS and returns emitted packets.
func (a *Arena) HandleInput(actorID int, msgID uint16, payload []byte, nowMS int64) []Packet {
	pkts := a.Step(nowMS)
	if !a.InputOpen(nowMS) {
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
	a.lastStepMS = nowMS
	if a.introUntil.Active && nowMS < a.introUntil.AtMS {
		return nil
	}
	if a.matchEndDeadline.Active && nowMS > a.matchEndDeadline.AtMS {
		nowMS = a.matchEndDeadline.AtMS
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
				prevCaster, prevSlot := a.ActiveCaster, a.CurrentSlot
				a.ActiveCaster = actor
				a.CurrentSlot = -1
				actor.Update(a, nowMS)
				a.ActiveCaster, a.CurrentSlot = prevCaster, prevSlot
			}
		}
		if a.MapObjects != nil && a.MapObjects.Installed && !a.finished {
			TickMapObjects(a, a.MapObjects, nowMS)
			AirDropTick(a, a.MapObjects, nowMS)
		}
		if a.onTick != nil && !a.finished {
			a.onTick(a, nowMS)
		}
		a.evaluateMatchEnd(nowMS)
	}
	return a.flushPackets()
}

func (a *Arena) sceneCounts() [9]int {
	return [9]int{
		len(a.scene.Moves),
		len(a.scene.Fires),
		len(a.scene.Skills),
		len(a.scene.HP),
		len(a.scene.MP),
		len(a.scene.BlownBullets),
		len(a.scene.Removed),
		len(a.scene.ExpiredBullets),
		len(a.scene.Shields),
	}
}

func (a *Arena) flushPackets() []Packet {
	if !a.scene.IsEmpty() {
		a.packets = append(a.packets, EncodeSceneUpdate(a.scene))
		a.scene = SceneUpdate{}
	}
	if len(a.packets) == 0 {
		return nil
	}
	out := a.packets
	a.packets = nil
	return out
}

// FlushPackets drains and returns accumulated packets and pending scene updates.
func (a *Arena) FlushPackets() []Packet {
	return a.flushPackets()
}

// ShiftAll shifts every registered Deadline, queued event timestamp, projectile, motion, buff,
// and shield timestamp by deltaMS for deterministic pause/resume without drift (spec §5).
func (a *Arena) ShiftAll(deltaMS int64) {
	if deltaMS == 0 {
		return
	}
	a.Deadlines.ShiftAll(deltaMS)
	for i := range a.pending {
		a.pending[i].dueMS = shiftTimestamp(a.pending[i].dueMS, deltaMS)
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
	sort.SliceStable(actors, func(i, j int) bool {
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
		sort.SliceStable(shields, func(i, j int) bool {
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
		sort.SliceStable(buffs, func(i, j int) bool {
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
	if a.matchEndHook != nil {
		if winner, done := a.matchEndHook(a, nowMS); done {
			slog.Debug("arena matchEndHook finished match", slog.String("match_id", a.MatchID), slog.Int("winner", winner))
			a.finishMatch(winner, nowMS, false)
			return
		}
	}
	winnerCamp := 0
	if a.KillTarget > 0 && a.matchEndHook == nil {
		campKills := [3]int{}
		for _, actor := range a.actors.ValuesView() {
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
		if winnerCamp != 0 {
			slog.Debug("arena kill target reached", slog.String("match_id", a.MatchID), slog.Int("winner_camp", winnerCamp))
		}
	}
	if winnerCamp == 0 && a.matchEndDeadline.Due(nowMS) {
		winnerCamp = a.leadingCampByKills()
		slog.Debug("arena matchEndDeadline reached", slog.String("match_id", a.MatchID), slog.Int("leading_camp", winnerCamp))
	}
	if winnerCamp != 0 || a.matchEndDeadline.Due(nowMS) {
		a.finishMatch(winnerCamp, nowMS, false)
	}
}

func (a *Arena) leadingCampByKills() int {
	campKills := [3]int{}
	for _, actor := range a.actors.ValuesView() {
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
	return 0
}

func (a *Arena) finishMatch(winnerCamp int, nowMS int64, panicked bool) {
	if a.finished {
		return
	}
	slog.Info("arena finishMatch",
		slog.String("match_id", a.MatchID),
		slog.Int("winner_camp", winnerCamp),
		slog.Bool("panicked", panicked),
		slog.Bool("abandoned", a.abandoned),
		slog.Int64("duration_ms", nowMS-a.startMS),
	)
	a.finished = true
	a.finishedFlag.Store(true)
	actors := a.actors.Values()
	for _, actor := range actors {
		pt := actor.PositionAt(nowMS)
		actor.Position = geometry.IntPoint{X: int(pycompat.Round(pt.X)), Y: int(pycompat.Round(pt.Y))}
		actor.Motion = nil
	}
	a.pending = nil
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
	durationMS := nowMS - a.startMS
	if durationMS < 0 {
		durationMS = 0
	}
	if a.MaxDurationMS > 0 && durationMS > a.MaxDurationMS && !panicked && !a.abandoned {
		durationMS = a.MaxDurationMS
	}
	res := MatchResult{
		MatchID:    a.MatchID,
		SceneID:    a.SceneID,
		Mode:       a.Mode,
		MapID:      a.MapID,
		WinnerCamp: winnerCamp,
		DurationMS: durationMS,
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
	return a.finishedFlag.Load() || a.finished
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
	if a.finishedFlag.Load() {
		return false
	}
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

// NowMS returns the current arena clock timestamp in milliseconds (or 0 if Clock is nil).
func (a *Arena) NowMS() int64 {
	if a == nil || a.Clock == nil {
		return 0
	}
	return a.Clock.NowMillis()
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
			ar.startMS = shiftTimestamp(ar.startMS, delta)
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
		nowMS := ar.lastStepMS
		if ar.Clock != nil {
			clkMS := ar.Clock.NowMillis()
			if clkMS > nowMS {
				nowMS = clkMS
			}
		}
		ar.finishMatch(winnerCamp, nowMS, false)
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
				log.Printf("❌ [ARENA PANIC] Match %s panicked: %v\n%s", a.MatchID, r, string(stack))
				slog.Error("arena goroutine panicked",
					slog.String("match_id", a.MatchID),
					slog.Any("error", r),
					slog.String("stack", string(stack)),
				)
				if a.onPanic != nil {
					a.onPanic(a.MatchID, r, stack)
				}
				a.finishMatch(0, nowMS, true)
			} else if !a.finished {
				nowMS := a.lastStepMS
				if a.Clock != nil {
					if clkMS := a.Clock.NowMillis(); clkMS > nowMS {
						nowMS = clkMS
					}
				}
				a.finishMatch(0, nowMS, false)
			}
		}()

		for !a.finished {
			select {
			case <-ctx.Done():
				slog.Debug("arena stopped by context cancellation", slog.String("match_id", a.MatchID), slog.Any("err", ctx.Err()))
				a.finishMatch(a.leadingCampByKills(), a.Clock.NowMillis(), false)
				return
			case <-a.stopCh:
				slog.Debug("arena stopped by stopCh", slog.String("match_id", a.MatchID))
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
