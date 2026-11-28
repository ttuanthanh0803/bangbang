// Package modes implements PvP map modes (Death, Escort, Occupy, Base),
// map-specific mechanics (Maya, Quicksand, Lightning, Fastfood, Cow, Totem, Portals),
// PvE chapters 1-9, and World Boss domain rules.
package modes

import (
	"encoding/binary"
	"math"
	"math/big"
	"sort"

	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/pycompat"
)

// intDist computes Euclidean distance between two integer map coordinates.
func intDist(a, b geometry.IntPoint) float64 {
	return math.Hypot(float64(a.X-b.X), float64(a.Y-b.Y))
}

// MapModeActor represents a lightweight deterministic actor view used by pure map-mode ticks.
type MapModeActor struct {
	ID           int
	Camp         int
	Position     geometry.IntPoint
	HP           int64
	MaxHP        int64
	Alive        bool
	IsNPC        bool
	Untargetable bool
	InStasis     bool
	CCImmune     bool
	Stealthed    bool
	AntiStealth  bool
	PortalExitID int
}

// =============================================================================
// Death Mode (server/domain/modes/death_mode.py & death_city.py)
// =============================================================================

const (
	DeathRadius          = 250.0
	DeathZoneTemplate    = 9000030
	DeathDurationMS      = int64(150000)
	DeathCollapseDelayMS = int64(60000)
	DeathResetDelayMS    = int64(5000)
	DeathCityVentRadius  = 120.0
	DeathCityVentFirstMS = int64(30000)
	DeathCityVentEveryMS = int64(20000)
	DeathCityVentBurstMS = int64(2000)
	DeathCityVentEndMS   = int64(7000)
)

// DeathCenter returns the safe-zone center for Death mode (Map 30 vs Map 40).
func DeathCenter(mapID int) geometry.IntPoint {
	if mapID == 40 {
		return geometry.IntPoint{X: 1092, Y: 840}
	}
	return geometry.IntPoint{X: 1092, Y: 852}
}

// DeathVent tracks an active Map 40 fire vent hazard.
type DeathVent struct {
	ID      int
	Pos     geometry.IntPoint
	BurstAt arena.Deadline
	EndAt   arena.Deadline
	TickAt  arena.Deadline
	Active  bool
}

// DeathDamageEvent records environmental hazard damage applied by Death/DeathCity ticks.
type DeathDamageEvent struct {
	ActorID int
	Damage  int64
	Source  string // "collapse", "vent_burst", "vent_tick", "radiation"
}

// DeathState holds authoritative Death-mode round and hazard state.
type DeathState struct {
	MapID           int
	RoundPhase      string // "playing" | "result"
	RoundNumber     int
	RoundWinner     int
	Scores          [3]int
	Finished        bool
	Winner          int
	CollapseWarned  bool
	CollapseStarted bool
	Vents           []DeathVent
	RadiationSteps  map[int]int

	Begin          arena.Deadline
	End            arena.Deadline
	IntroUntil     arena.Deadline
	CollapseAt     arena.Deadline
	CollapseTickAt arena.Deadline
	RoundResetAt   arena.Deadline
	AirDropDueAt   arena.Deadline
	VentDueAt      arena.Deadline

	lastBeginMS     int64 `arena:"non_deadline"`
	ventsRegistered bool
}

// InstallDeath initializes a DeathState for mapID at nowMS.
func InstallDeath(mapID int, introUntilMS int64) *DeathState {
	collapseAt := introUntilMS + DeathCollapseDelayMS
	collapseTick := introUntilMS + 60500
	if mapID == 40 {
		collapseTick = collapseAt + 1000
	}
	st := &DeathState{
		MapID:          mapID,
		RoundPhase:     "playing",
		RoundNumber:    1,
		RadiationSteps: make(map[int]int),
	}
	st.IntroUntil.Set(introUntilMS)
	st.Begin.Set(introUntilMS)
	st.lastBeginMS = introUntilMS
	st.End.Set(introUntilMS + DeathDurationMS)
	st.CollapseAt.Set(collapseAt)
	st.CollapseTickAt.Set(collapseTick)
	st.AirDropDueAt.Set(introUntilMS + DeathCollapseDelayMS)
	if mapID == 40 {
		st.VentDueAt.Set(introUntilMS + DeathCityVentFirstMS)
	}
	return st
}

// RegisterDeadlines registers all DeathState deadlines with an Arena registry.
func (d *DeathState) RegisterDeadlines(reg *arena.DeadlineRegistry) {
	if d == nil || reg == nil {
		return
	}
	reg.Register(
		&d.Begin,
		&d.End,
		&d.IntroUntil,
		&d.CollapseAt,
		&d.CollapseTickAt,
		&d.RoundResetAt,
		&d.AirDropDueAt,
		&d.VentDueAt,
	)
	d.lastBeginMS = d.Begin.AtMS
	if len(d.Vents) > 0 {
		d.ventsRegistered = true
	}
	for i := range d.Vents {
		reg.Register(&d.Vents[i].BurstAt, &d.Vents[i].EndAt, &d.Vents[i].TickAt)
	}
}

// SyncShiftedVents propagates any ShiftAll delta applied to d.Begin onto dynamically spawned Vents.
func (d *DeathState) SyncShiftedVents() {
	if d == nil || !d.Begin.Active {
		return
	}
	if d.ventsRegistered {
		d.lastBeginMS = d.Begin.AtMS
		return
	}
	delta := d.Begin.AtMS - d.lastBeginMS
	if delta == 0 {
		return
	}
	for i := range d.Vents {
		d.Vents[i].BurstAt.Shift(delta)
		d.Vents[i].EndAt.Shift(delta)
		d.Vents[i].TickAt.Shift(delta)
	}
	d.lastBeginMS = d.Begin.AtMS
}

// CheckDeathRound evaluates whether the current Death round has ended and updates scores/phase.
// Returns (roundEnded, matchFinished).
func CheckDeathRound(d *DeathState, actors []MapModeActor, nowMS int64) (bool, bool) {
	if d.Finished || d.RoundPhase != "playing" || nowMS < d.IntroUntil.AtMS {
		return false, false
	}
	var aliveCount [3]int
	hpRatioSum := [3]*big.Rat{nil, new(big.Rat), new(big.Rat)}
	for _, a := range actors {
		if !a.Alive || a.IsNPC || (a.Camp != 1 && a.Camp != 2) || a.MaxHP <= 0 {
			continue
		}
		aliveCount[a.Camp]++
		hpRatioSum[a.Camp].Add(hpRatioSum[a.Camp], big.NewRat(a.HP, a.MaxHP))
	}
	if aliveCount[1] > 0 && aliveCount[2] > 0 && !d.End.Due(nowMS) {
		return false, false
	}
	winner := 0
	ratioCmp := hpRatioSum[1].Cmp(hpRatioSum[2])
	switch {
	case aliveCount[1] > aliveCount[2]:
		winner = 1
	case aliveCount[2] > aliveCount[1]:
		winner = 2
	case ratioCmp > 0:
		winner = 1
	case ratioCmp < 0:
		winner = 2
	}
	d.RoundPhase = "result"
	d.RoundWinner = winner
	d.RoundResetAt.Set(nowMS + DeathResetDelayMS)
	if winner != 0 {
		d.Scores[winner]++
	}
	return true, false
}

// TransitionDeathRound advances from result phase to either match finish (best of 3) or next round.
func TransitionDeathRound(d *DeathState, nowMS int64) (resetRound bool, matchFinished bool) {
	if d.Finished || d.RoundPhase != "result" || !d.RoundResetAt.Due(nowMS) {
		return false, false
	}
	if d.Scores[1] >= 2 || d.Scores[2] >= 2 {
		d.Finished = true
		if d.Scores[1] >= 2 {
			d.Winner = 1
		} else {
			d.Winner = 2
		}
		return false, true
	}
	d.RoundPhase = "playing"
	d.RoundWinner = 0
	d.RoundNumber = d.Scores[1] + d.Scores[2] + 1
	d.RoundResetAt.Clear()
	d.CollapseWarned = false
	d.CollapseStarted = false
	d.Vents = nil
	d.RadiationSteps = make(map[int]int)
	d.Begin.Set(nowMS)
	d.lastBeginMS = nowMS
	d.ventsRegistered = false
	d.IntroUntil.Set(nowMS)
	d.End.Set(nowMS + DeathDurationMS)
	d.CollapseAt.Set(nowMS + DeathCollapseDelayMS)
	if d.MapID == 40 {
		d.CollapseTickAt.Set(nowMS + DeathCollapseDelayMS + 1000)
		d.VentDueAt.Set(nowMS + DeathCityVentFirstMS)
	} else {
		d.CollapseTickAt.Set(nowMS + 60500)
	}
	d.AirDropDueAt.Set(nowMS + DeathCollapseDelayMS)
	return true, false
}

// SpawnVent adds a new fire vent hazard on Map 40.
func (d *DeathState) SpawnVent(id int, pos geometry.IntPoint, nowMS int64) {
	d.SyncShiftedVents()
	var v DeathVent
	v.ID = id
	v.Pos = pos
	v.BurstAt.Set(nowMS + DeathCityVentBurstMS)
	v.EndAt.Set(nowMS + DeathCityVentEndMS)
	v.TickAt.Set(nowMS + DeathCityVentBurstMS + 500)
	d.Vents = append(d.Vents, v)
}

// TickDeathHazards advances collapse circle / Map 40 fire vents & radiation and returns damage events.
func TickDeathHazards(d *DeathState, actors []MapModeActor, nowMS int64) []DeathDamageEvent {
	d.SyncShiftedVents()
	if d.Finished || d.RoundPhase != "playing" || nowMS < d.IntroUntil.AtMS {
		return nil
	}
	var events []DeathDamageEvent
	c := DeathCenter(d.MapID)

	if d.MapID == 40 {
		for i := len(d.Vents) - 1; i >= 0; i-- {
			v := &d.Vents[i]
			if nowMS > v.EndAt.AtMS {
				d.Vents = append(d.Vents[:i], d.Vents[i+1:]...)
				continue
			}
			if !v.BurstAt.Due(nowMS) {
				continue
			}
			if !v.Active {
				v.Active = true
				for _, a := range actors {
					if a.Alive && !a.IsNPC && !a.InStasis && !a.Untargetable && intDist(a.Position, v.Pos) <= DeathCityVentRadius {
						events = append(events, DeathDamageEvent{ActorID: a.ID, Damage: 50, Source: "vent_burst"})
					}
				}
			}
			if v.TickAt.Due(nowMS) {
				v.TickAt.Set(v.TickAt.AtMS + 500)
				for _, a := range actors {
					if a.Alive && !a.IsNPC && !a.InStasis && !a.Untargetable && intDist(a.Position, v.Pos) <= DeathCityVentRadius {
						events = append(events, DeathDamageEvent{ActorID: a.ID, Damage: 25, Source: "vent_tick"})
					}
				}
			}
			if nowMS == v.EndAt.AtMS {
				d.Vents = append(d.Vents[:i], d.Vents[i+1:]...)
			}
		}
	}

	if nowMS >= d.CollapseAt.AtMS-5000 && !d.CollapseWarned {
		d.CollapseWarned = true
	}
	if !d.CollapseAt.Due(nowMS) {
		return events
	}
	if !d.CollapseStarted {
		d.CollapseStarted = true
	}
	due := d.CollapseTickAt.Due(nowMS)
	if due {
		tickStep := int64(500)
		if d.MapID == 40 {
			tickStep = 1000
		}
		d.CollapseTickAt.Set(d.CollapseTickAt.AtMS + tickStep)
	}
	if !due {
		return events
	}
	for _, a := range actors {
		if !a.Alive || a.IsNPC || a.MaxHP <= 0 {
			continue
		}
		safe := intDist(a.Position, c) <= DeathRadius
		if safe {
			if d.MapID == 40 {
				d.RadiationSteps[a.ID] = 0
			}
			continue
		}
		if a.InStasis {
			continue
		}
		if d.MapID == 40 {
			step := d.RadiationSteps[a.ID]
			pct := 5 + step
			if pct > 10 {
				pct = 10
			}
			dmg := (a.MaxHP * int64(pct)) / 100
			if dmg < 1 {
				dmg = 1
			}
			events = append(events, DeathDamageEvent{ActorID: a.ID, Damage: dmg, Source: "radiation"})
			if step < 5 {
				d.RadiationSteps[a.ID] = step + 1
			}
		} else {
			dmg := (a.MaxHP * 2) / 100
			if dmg < 1 {
				dmg = 1
			}
			events = append(events, DeathDamageEvent{ActorID: a.ID, Damage: dmg, Source: "collapse"})
		}
	}
	return events
}

// DeathAlivePacket encodes S1736 alive-count per camp.
func DeathAlivePacket(actors []MapModeActor) (uint16, []byte) {
	var c1, c2 uint32
	for _, a := range actors {
		if !a.Alive || a.IsNPC {
			continue
		}
		switch a.Camp {
		case 1:
			c1++
		case 2:
			c2++
		}
	}
	buf := make([]byte, 8)
	binary.LittleEndian.PutUint32(buf[0:4], c1)
	binary.LittleEndian.PutUint32(buf[4:8], c2)
	return 1736, buf
}

// DeathRoundPacket encodes S1734 round-start packet.
func DeathRoundPacket(d *DeathState, sceneID uint32) (uint16, []byte) {
	buf := make([]byte, 12)
	binary.LittleEndian.PutUint32(buf[0:4], uint32(d.Begin.AtMS/1000))
	binary.LittleEndian.PutUint32(buf[4:8], uint32(d.RoundNumber))
	binary.LittleEndian.PutUint32(buf[8:12], sceneID)
	return 1734, buf
}

// =============================================================================
// Escort Mode (server/domain/modes/escort_mode.py)
// =============================================================================

const (
	EscortRadius     = 200.0
	BombCartMaxHP    = int64(7500)
	BombCartTemplate = 1601
)

// EscortSpeeds maps herder count (0..5) to cart movement speed.
var EscortSpeeds = [6]int{0, 50, 60, 70, 75, 80}

// BombCartState tracks one camp's escort bomb cart.
type BombCartState struct {
	ID            int
	Camp          int
	Position      geometry.IntPoint
	Spawn         geometry.IntPoint
	HP            int64
	MaxHP         int64
	Alive         bool
	Route             []geometry.IntPoint
	RouteLengths      []float64
	RouteIndex        int
	CheckpointReached bool
	CartSpeed         int
	Herders       []int
	Moving        bool
	MotionStart   geometry.IntPoint
	MotionDest    geometry.IntPoint
	MotionStartAt arena.Deadline
	MotionEndAt   arena.Deadline
	RespawnAt     arena.Deadline
}

// EscortState tracks all bomb carts in an Escort match.
type EscortState struct {
	Carts     map[int]*BombCartState
	CartOrder []int
	BasePct   [3]int
	Finished  bool
	Winner    int
}

// NewBombCart constructs a BombCartState with simplified corner route.
func NewBombCart(id, camp int, spawn geometry.IntPoint, rawRoute []geometry.IntPoint) *BombCartState {
	route := simplifyRoute(rawRoute)
	lengths := make([]float64, 0, max(0, len(route)-1))
	for i := 0; i+1 < len(route); i++ {
		lengths = append(lengths, intDist(route[i], route[i+1]))
	}
	return &BombCartState{
		ID:           id,
		Camp:         camp,
		Position:     spawn,
		Spawn:        spawn,
		HP:           BombCartMaxHP,
		MaxHP:        BombCartMaxHP,
		Alive:        true,
		Route:        route,
		RouteLengths: lengths,
		RouteIndex:   1,
	}
}

func simplifyRoute(points []geometry.IntPoint) []geometry.IntPoint {
	if len(points) <= 2 {
		out := make([]geometry.IntPoint, len(points))
		copy(out, points)
		return out
	}
	out := []geometry.IntPoint{points[0]}
	for i := 1; i < len(points)-1; i++ {
		a, p, b := points[i-1], points[i], points[i+1]
		if (p.X-a.X)*(b.Y-p.Y) != (p.Y-a.Y)*(b.X-p.X) {
			out = append(out, p)
		}
	}
	out = append(out, points[len(points)-1])
	return out
}

// PositionAt returns the interpolated cart position at nowMS.
func (c *BombCartState) PositionAt(nowMS int64) geometry.IntPoint {
	if !c.Moving || nowMS <= c.MotionStartAt.AtMS {
		return c.Position
	}
	if c.MotionEndAt.Due(nowMS) || c.MotionEndAt.AtMS <= c.MotionStartAt.AtMS {
		return c.MotionDest
	}
	frac := float64(nowMS-c.MotionStartAt.AtMS) / float64(c.MotionEndAt.AtMS-c.MotionStartAt.AtMS)
	return geometry.IntPoint{
		X: int(pycompat.Round(float64(c.MotionStart.X) + float64(c.MotionDest.X-c.MotionStart.X)*frac)),
		Y: int(pycompat.Round(float64(c.MotionStart.Y) + float64(c.MotionDest.Y-c.MotionStart.Y)*frac)),
	}
}

// Progress returns the normalized route completion [0.0, 1.0].
func (c *BombCartState) Progress(nowMS int64) float64 {
	if !c.Alive || len(c.RouteLengths) == 0 {
		return 0
	}
	if c.RouteIndex >= len(c.Route) {
		return 1.0
	}
	total := 0.0
	for _, l := range c.RouteLengths {
		total += l
	}
	if total <= 0 {
		return 0
	}
	travelled := 0.0
	for i := 0; i < c.RouteIndex-1 && i < len(c.RouteLengths); i++ {
		travelled += c.RouteLengths[i]
	}
	travelled += intDist(c.Route[c.RouteIndex-1], c.PositionAt(nowMS))
	p := travelled / total
	if p > 1.0 {
		p = 1.0
	}
	return float64(pycompat.Round(p*1e8)) / 1e8
}

// InstallEscort initializes an EscortState from carts.
func InstallEscort(carts []*BombCartState) *EscortState {
	st := &EscortState{
		Carts:     make(map[int]*BombCartState, len(carts)),
		CartOrder: make([]int, 0, len(carts)),
		BasePct:   [3]int{0, 100, 100},
	}
	for _, c := range carts {
		st.Carts[c.ID] = c
		st.CartOrder = append(st.CartOrder, c.ID)
	}
	sort.Ints(st.CartOrder)
	return st
}

// RegisterDeadlines registers all cart deadlines with an Arena registry.
func (e *EscortState) RegisterDeadlines(reg *arena.DeadlineRegistry) {
	if e == nil || reg == nil {
		return
	}
	for _, id := range e.CartOrder {
		c := e.Carts[id]
		reg.Register(&c.MotionStartAt, &c.MotionEndAt, &c.RespawnAt)
	}
}

// RespawnPoint returns the cart's respawn position (route[1] once the first
// checkpoint tower is reached, otherwise Spawn).
func (c *BombCartState) RespawnPoint() geometry.IntPoint {
	if c.CheckpointReached && len(c.Route) > 2 {
		return c.Route[1]
	}
	return c.Spawn
}

// RespawnRouteIndex returns the route segment index to resume from on respawn.
func (c *BombCartState) RespawnRouteIndex() int {
	if c.CheckpointReached && len(c.Route) > 2 {
		return 2
	}
	return 1
}

// DestroyCart marks a bomb cart destroyed and schedules its 10-second respawn.
func (e *EscortState) DestroyCart(cartID int, nowMS int64) {
	cart, ok := e.Carts[cartID]
	if !ok {
		return
	}
	cart.Alive = false
	cart.HP = 0
	cart.Moving = false
	cart.CartSpeed = 0
	cart.Position = cart.RespawnPoint()
	cart.RouteIndex = cart.RespawnRouteIndex()
	cart.Herders = nil
	cart.MotionStartAt.Clear()
	cart.MotionEndAt.Clear()
	cart.RespawnAt.Set(nowMS + 10000)
}

// TickEscort advances all carts and checks for destination victory.
func TickEscort(e *EscortState, actors []MapModeActor, nowMS int64) bool {
	if e.Finished {
		return false
	}
	for _, id := range e.CartOrder {
		cart := e.Carts[id]
		if !cart.Alive {
			if cart.RespawnAt.Due(nowMS) {
				cart.Alive = true
				cart.HP = cart.MaxHP
				cart.Position = cart.RespawnPoint()
				cart.RouteIndex = cart.RespawnRouteIndex()
				cart.Moving = false
				cart.CartSpeed = 0
				cart.RespawnAt.Clear()
			}
			continue
		}
		if cart.Moving && cart.MotionEndAt.Due(nowMS) {
			cart.Position = cart.MotionDest
			cart.Moving = false
			cart.MotionStartAt.Clear()
			cart.MotionEndAt.Clear()
			cart.RouteIndex++
			if cart.RouteIndex >= 2 {
				cart.CheckpointReached = true
			}
		}
		if cart.RouteIndex >= len(cart.Route) {
			e.Finished = true
			e.Winner = cart.Camp
			return true
		}
		pos := cart.PositionAt(nowMS)
		var friends []int
		opponents := 0
		for _, a := range actors {
			if !a.Alive || a.IsNPC || a.Untargetable || a.InStasis || a.Stealthed {
				continue
			}
			if intDist(pos, a.Position) <= EscortRadius {
				if a.Camp == cart.Camp {
					friends = append(friends, a.ID)
				} else {
					opponents++
				}
			}
		}
		sort.Ints(friends)
		cart.Herders = friends
		speed := 0
		if len(friends) > opponents {
			idx := len(friends)
			if idx > 5 {
				idx = 5
			}
			speed = EscortSpeeds[idx]
		}
		if speed != cart.CartSpeed && cart.Moving {
			cart.Position = pos
			cart.Moving = false
			cart.MotionStartAt.Clear()
			cart.MotionEndAt.Clear()
		}
		cart.CartSpeed = speed
		if speed > 0 && !cart.Moving {
			start := pos
			dest := cart.Route[cart.RouteIndex]
			durMS := pycompat.Round(intDist(start, dest) * 1000.0 / float64(speed))
			if durMS < 1 {
				durMS = 1
			}
			cart.Moving = true
			cart.MotionStart = start
			cart.MotionDest = dest
			cart.MotionStartAt.Set(nowMS)
			cart.MotionEndAt.Set(nowMS + durMS)
		}
		if cart.Progress(nowMS) >= 1.0 {
			e.Finished = true
			e.Winner = cart.Camp
			return true
		}
	}
	return false
}

// =============================================================================
// Occupy Mode (server/domain/modes/occupy_rules.py)
// =============================================================================

const (
	OccupyRadius          = 60.0
	OccupyScoreIntervalMS = int64(3000)
	OccupyWinScore        = 1000
)

// FlagState tracks a single capture point in Occupy mode.
type FlagState struct {
	Index            int
	Position         geometry.IntPoint
	Camp             int
	Locked           bool
	CaptureMS        int64 `arena:"non_deadline"`
	Score            int
	CaptureCamp      int
	CaptureStartedAt arena.Deadline
	ScoreDueAt       arena.Deadline
}

// FlagWireState represents the 5-integer wire tuple for S1565.
type FlagWireState struct {
	Index     int32
	Camp      int32
	Locked    int32
	Progress  int32
	ScoreTime uint32
}

// OccupyScoreEvent records a score tick emitted by Occupy mode (S1732).
type OccupyScoreEvent struct {
	FlagIndex int
	Camp      int
	Gain      int
}

// OccupyState tracks all flags and team scores for Occupy mode.
type OccupyState struct {
	Flags      []*FlagState
	Scores     [3]int
	Finished   bool
	Winner     int
	IntroUntil arena.Deadline
}

// InstallOccupy constructs an OccupyState from flag definitions.
func InstallOccupy(flags []*FlagState, introUntilMS int64) *OccupyState {
	st := &OccupyState{
		Flags: make([]*FlagState, len(flags)),
	}
	copy(st.Flags, flags)
	sort.SliceStable(st.Flags, func(i, j int) bool {
		return st.Flags[i].Index < st.Flags[j].Index
	})
	st.IntroUntil.Set(introUntilMS)
	return st
}

// RegisterDeadlines registers all OccupyState deadlines with an Arena registry.
func (o *OccupyState) RegisterDeadlines(reg *arena.DeadlineRegistry) {
	if o == nil || reg == nil {
		return
	}
	reg.Register(&o.IntroUntil)
	for _, f := range o.Flags {
		reg.Register(&f.CaptureStartedAt, &f.ScoreDueAt)
	}
}

// FlagWire computes the native wire tuple matching occupy_rules.wire.
func FlagWire(f *FlagState, nowMS int64) FlagWireState {
	seconds := int32(0)
	if f.CaptureCamp != 0 && f.CaptureStartedAt.Active {
		elapsed := int32((nowMS - f.CaptureStartedAt.AtMS) / 1000)
		if elapsed < 0 {
			elapsed = 0
		}
		maxSec := int32(f.CaptureMS / 1000)
		if elapsed > maxSec {
			elapsed = maxSec
		}
		seconds = elapsed
	}
	prog := seconds
	if f.CaptureCamp == 1 {
		prog = -seconds
	}
	locked := int32(0)
	if f.Locked {
		locked = 1
	}
	return FlagWireState{
		Index:     int32(f.Index),
		Camp:      int32(f.Camp),
		Locked:    locked,
		Progress:  prog,
		ScoreTime: 0,
	}
}

// TickOccupy advances flag captures and scoring ticks.
func TickOccupy(o *OccupyState, actors []MapModeActor, nowMS int64) ([]OccupyScoreEvent, bool) {
	if o.Finished || nowMS < o.IntroUntil.AtMS {
		return nil, false
	}
	for _, f := range o.Flags {
		var c1, c2 int
		for _, a := range actors {
			if !a.Alive || a.IsNPC || a.Untargetable || a.InStasis || a.Stealthed {
				continue
			}
			if intDist(a.Position, f.Position) <= OccupyRadius {
				switch a.Camp {
				case 1:
					c1++
				case 2:
					c2++
				}
			}
		}
		leading := 0
		if c1 > c2 {
			leading = 1
		} else if c2 > c1 {
			leading = 2
		}
		if f.Locked || leading == 0 || leading == f.Camp {
			f.CaptureCamp = 0
			f.CaptureStartedAt.Clear()
		} else if leading != f.CaptureCamp {
			f.CaptureCamp = leading
			f.CaptureStartedAt.Set(nowMS)
		} else if nowMS-f.CaptureStartedAt.AtMS >= f.CaptureMS {
			f.Camp = leading
			f.CaptureCamp = 0
			f.CaptureStartedAt.Clear()
			f.ScoreDueAt.Set(nowMS + OccupyScoreIntervalMS)
		}
	}

	doubleBonus := false
	if len(o.Flags) == 3 {
		owner := o.Flags[0].Camp
		if owner != 0 && o.Flags[1].Camp == owner && o.Flags[2].Camp == owner {
			doubleBonus = true
		}
	}

	var scoreEvents []OccupyScoreEvent
	for _, f := range o.Flags {
		if f.Camp != 0 && f.ScoreDueAt.Due(nowMS) {
			mult := 1
			if doubleBonus {
				mult = 2
			}
			gain := f.Score * mult
			rem := OccupyWinScore - o.Scores[f.Camp]
			if gain > rem {
				gain = rem
			}
			o.Scores[f.Camp] += gain
			f.ScoreDueAt.Set(nowMS + OccupyScoreIntervalMS)
			scoreEvents = append(scoreEvents, OccupyScoreEvent{
				FlagIndex: f.Index,
				Camp:      f.Camp,
				Gain:      gain,
			})
		}
	}

	if o.Scores[1] >= OccupyWinScore || o.Scores[2] >= OccupyWinScore {
		o.Finished = true
		switch {
		case o.Scores[1] > o.Scores[2]:
			o.Winner = 1
		case o.Scores[2] > o.Scores[1]:
			o.Winner = 2
		default:
			o.Winner = 0
		}
	}
	return scoreEvents, o.Finished
}

// OccupySnapshotPacket encodes S1565 packet for all flags.
func OccupySnapshotPacket(o *OccupyState, nowMS int64) (uint16, []byte) {
	buf := make([]byte, 2+len(o.Flags)*20)
	binary.LittleEndian.PutUint16(buf[0:2], uint16(len(o.Flags)))
	off := 2
	for _, f := range o.Flags {
		w := FlagWire(f, nowMS)
		binary.LittleEndian.PutUint32(buf[off:off+4], uint32(w.Index))
		binary.LittleEndian.PutUint32(buf[off+4:off+8], uint32(w.Camp))
		binary.LittleEndian.PutUint32(buf[off+8:off+12], uint32(w.Locked))
		binary.LittleEndian.PutUint32(buf[off+12:off+16], uint32(w.Progress))
		binary.LittleEndian.PutUint32(buf[off+16:off+20], w.ScoreTime)
		off += 20
	}
	return 1565, buf
}

// OccupyScorePacket encodes S1732 score tick packet.
func OccupyScorePacket(flagIndex, camp, gain int) (uint16, []byte) {
	buf := make([]byte, 12)
	binary.LittleEndian.PutUint32(buf[0:4], uint32(flagIndex))
	binary.LittleEndian.PutUint32(buf[4:8], uint32(camp))
	binary.LittleEndian.PutUint32(buf[8:12], uint32(gain))
	return 1732, buf
}

// =============================================================================
// Base Mode (server/domain/modes/base_mode.py)
// =============================================================================

// BaseRespawnDelayMS returns the escalating respawn delay in milliseconds for Base mode.
func BaseRespawnDelayMS(beginMS, nowMS int64) int64 {
	elapsed := nowMS - beginMS
	if elapsed < 0 {
		elapsed = 0
	}
	delay := 5000 * (1 + elapsed/120000)
	if delay > 30000 {
		delay = 30000
	}
	return delay
}

// BaseWaveState tracks a periodic BaseRobot wave spawner.
type BaseWaveState struct {
	WaveIndex       int
	Camp            int
	Position        geometry.IntPoint
	BeginSeconds    int64 `arena:"non_deadline"`
	IntervalSeconds int64 `arena:"non_deadline"`
	WaveDueAt       arena.Deadline
}

// BaseTurretState tracks a turret or main base in Base mode.
type BaseTurretState struct {
	ID         int
	Camp       int
	Position   geometry.IntPoint
	IsBase     bool
	UnlockedBy []int
	Alive      bool
	HP         int64
	MaxHP      int64
}

// BaseState tracks Base mode waves, turret unlock chain, and base destruction victory.
type BaseState struct {
	Begin       arena.Deadline
	Waves       []BaseWaveState
	Turrets     map[int]*BaseTurretState
	TurretOrder []int
	Finished    bool
	Winner      int
}

// InstallBase initializes a BaseState with waves and turrets.
func InstallBase(beginMS int64, waves []BaseWaveState, turrets []*BaseTurretState) *BaseState {
	st := &BaseState{
		Waves:       make([]BaseWaveState, len(waves)),
		Turrets:     make(map[int]*BaseTurretState, len(turrets)),
		TurretOrder: make([]int, 0, len(turrets)),
	}
	st.Begin.Set(beginMS)
	for i, w := range waves {
		w.WaveDueAt.Set(beginMS + w.BeginSeconds*1000)
		st.Waves[i] = w
	}
	for _, t := range turrets {
		st.Turrets[t.ID] = t
		st.TurretOrder = append(st.TurretOrder, t.ID)
	}
	sort.Ints(st.TurretOrder)
	return st
}

// RegisterDeadlines registers all BaseState deadlines with an Arena registry.
func (b *BaseState) RegisterDeadlines(reg *arena.DeadlineRegistry) {
	if b == nil || reg == nil {
		return
	}
	reg.Register(&b.Begin)
	for i := range b.Waves {
		reg.Register(&b.Waves[i].WaveDueAt)
	}
}

// IsTurretLocked reports whether a turret or base is still protected by alive prerequisite turrets.
func (b *BaseState) IsTurretLocked(turretID int) bool {
	t, ok := b.Turrets[turretID]
	if !ok {
		return false
	}
	for _, prereqID := range t.UnlockedBy {
		if pre, exists := b.Turrets[prereqID]; exists && pre.Alive {
			return true
		}
	}
	return false
}

// TickBase advances wave spawn schedules and returns indices of waves due at nowMS.
func TickBase(b *BaseState, nowMS int64) []int {
	if b.Finished {
		return nil
	}
	var dueWaves []int
	for i := range b.Waves {
		w := &b.Waves[i]
		if w.WaveDueAt.Due(nowMS) {
			dueWaves = append(dueWaves, w.WaveIndex)
			w.WaveDueAt.Set(w.WaveDueAt.AtMS + w.IntervalSeconds*1000)
		}
	}
	return dueWaves
}

// OnBaseDestroyed marks a base destroyed and sets the opposing camp as winner.
func (b *BaseState) OnBaseDestroyed(turretID int) bool {
	t, ok := b.Turrets[turretID]
	if !ok {
		return false
	}
	t.Alive = false
	t.HP = 0
	if t.IsBase && !b.Finished {
		b.Finished = true
		b.Winner = 3 - t.Camp
		return true
	}
	return false
}

// =============================================================================
// Map Mechanics: Maya, Quicksand, Lightning, Fastfood, Cow, Totem, Portals
// =============================================================================

// MayaQuest tracks the 90-second chieftain hunt objective on Map 1.
type MayaQuest struct {
	HunterCamp int
	Kills      int
	Finished   bool
	Announced  bool
	Winner     int
	QuestDueAt arena.Deadline
}

// MayaState tracks Maya map quest, air drop, and spider nests.
type MayaState struct {
	Quest        MayaQuest
	AirDropDueAt arena.Deadline
	OpenedNests  map[int]bool
	NestOrder    []int
}

// InstallMaya initializes Maya map state with deterministic hunter camp choice.
func InstallMaya(beginMS, introUntilMS int64, hunterCamp int) *MayaState {
	if hunterCamp != 1 && hunterCamp != 2 {
		hunterCamp = 1
	}
	st := &MayaState{
		Quest: MayaQuest{
			HunterCamp: hunterCamp,
		},
		OpenedNests: make(map[int]bool),
	}
	st.Quest.QuestDueAt.Set(introUntilMS + 90000)
	st.AirDropDueAt.Set(beginMS + 60000)
	return st
}

// RegisterDeadlines registers MayaState deadlines.
func (m *MayaState) RegisterDeadlines(reg *arena.DeadlineRegistry) {
	if m == nil || reg == nil {
		return
	}
	reg.Register(&m.Quest.QuestDueAt, &m.AirDropDueAt)
}

// OnChieftainDeath updates MayaQuest progress and returns (rewardedCamp, points).
func (m *MayaState) OnChieftainDeath(victimCamp int, nowMS int64) (int, int) {
	q := &m.Quest
	if q.Finished {
		return 0, 0
	}
	if nowMS > q.QuestDueAt.AtMS {
		q.Finished = true
		q.Winner = 3 - q.HunterCamp
		return q.Winner, 3
	}
	if victimCamp == q.HunterCamp {
		return 0, 0
	}
	q.Kills++
	if q.Kills >= 2 {
		q.Finished = true
		q.Winner = q.HunterCamp
		return q.Winner, 3
	}
	return 0, 0
}

// TickMaya checks quest expiration and returns (rewardedCamp, points).
func TickMaya(m *MayaState, nowMS int64) (int, int) {
	q := &m.Quest
	if !q.Finished && q.QuestDueAt.Due(nowMS) {
		q.Finished = true
		q.Winner = 3 - q.HunterCamp
		return q.Winner, 3
	}
	return 0, 0
}

// TornadoState tracks a Map 170 Quicksand tornado hazard.
type TornadoState struct {
	ID            int
	Route         []geometry.IntPoint
	RouteIndex    int
	Position      geometry.IntPoint
	Alive         bool
	Warned        bool
	SpawnDueAt    arena.Deadline
	NextTickAt    arena.Deadline
	Moving        bool
	MotionStart   geometry.IntPoint
	MotionDest    geometry.IntPoint
	MotionStartAt arena.Deadline
	MotionEndAt   arena.Deadline
}

// QuicksandState tracks all tornadoes on Map 170.
type QuicksandState struct {
	Tornadoes []*TornadoState
}

// InstallQuicksand initializes tornadoes from route definitions.
func InstallQuicksand(tornadoes []*TornadoState) *QuicksandState {
	return &QuicksandState{Tornadoes: tornadoes}
}

// RegisterDeadlines registers all tornado deadlines.
func (q *QuicksandState) RegisterDeadlines(reg *arena.DeadlineRegistry) {
	if q == nil || reg == nil {
		return
	}
	for _, t := range q.Tornadoes {
		reg.Register(&t.SpawnDueAt, &t.NextTickAt, &t.MotionStartAt, &t.MotionEndAt)
	}
}

// TornadoHitEvent records a tank caught in a tornado's 120px radius.
type TornadoHitEvent struct {
	TornadoID int
	ActorID   int
}

// TickQuicksand advances all tornadoes and returns newly hit actors.
func TickQuicksand(q *QuicksandState, actors []MapModeActor, nowMS int64) []TornadoHitEvent {
	var hits []TornadoHitEvent
	for _, t := range q.Tornadoes {
		if !t.Alive {
			if !t.SpawnDueAt.Due(nowMS) {
				if !t.Warned && nowMS >= t.SpawnDueAt.AtMS-3000 {
					t.Warned = true
				}
				continue
			}
			t.Alive = true
			t.Warned = true
		}
		if t.Moving && t.MotionEndAt.Due(nowMS) {
			t.Position = t.MotionDest
			t.Moving = false
			t.RouteIndex++
			if t.RouteIndex >= len(t.Route) {
				t.RouteIndex = 1
			}
		}
		if !t.Moving && len(t.Route) > 1 {
			start := t.Position
			dest := t.Route[t.RouteIndex]
			dur := pycompat.Round(intDist(start, dest) * 10.0)
			if dur < 1 {
				dur = 1
			}
			t.Moving = true
			t.MotionStart = start
			t.MotionDest = dest
			t.MotionStartAt.Set(nowMS)
			t.MotionEndAt.Set(nowMS + dur)
		}
		if t.NextTickAt.Due(nowMS) {
			t.NextTickAt.Set(nowMS + 200)
			pos := t.Position
			if t.Moving && t.MotionEndAt.AtMS > t.MotionStartAt.AtMS {
				frac := float64(nowMS-t.MotionStartAt.AtMS) / float64(t.MotionEndAt.AtMS-t.MotionStartAt.AtMS)
				pos = geometry.IntPoint{
					X: int(pycompat.Round(float64(t.MotionStart.X) + float64(t.MotionDest.X-t.MotionStart.X)*frac)),
					Y: int(pycompat.Round(float64(t.MotionStart.Y) + float64(t.MotionDest.Y-t.MotionStart.Y)*frac)),
				}
			}
			for _, a := range actors {
				if a.IsNPC || !a.Alive || a.Untargetable || a.CCImmune {
					continue
				}
				if intDist(pos, a.Position) <= 120.0 {
					hits = append(hits, TornadoHitEvent{TornadoID: t.ID, ActorID: a.ID})
				}
			}
		}
	}
	return hits
}

// EnergyTowerState tracks a Map 21 Energy Tower.
type EnergyTowerState struct {
	ID            int
	Camp          int
	Position      geometry.IntPoint
	Alive         bool
	EnergyReadyAt arena.Deadline
	NextTickAt    arena.Deadline
}

// ElectricTowerState tracks a Map 21 Electric Tower.
type ElectricTowerState struct {
	ID              int
	Camp            int
	Position        geometry.IntPoint
	ElectricReadyAt arena.Deadline
	NextTickAt      arena.Deadline
}

// LightningState tracks Map 21 energy and electric towers.
type LightningState struct {
	EnergyTowers   []*EnergyTowerState
	ElectricTowers []*ElectricTowerState
}

// RegisterDeadlines registers LightningState deadlines.
func (l *LightningState) RegisterDeadlines(reg *arena.DeadlineRegistry) {
	if l == nil || reg == nil {
		return
	}
	for _, et := range l.EnergyTowers {
		reg.Register(&et.EnergyReadyAt, &et.NextTickAt)
	}
	for _, el := range l.ElectricTowers {
		reg.Register(&el.ElectricReadyAt, &el.NextTickAt)
	}
}

// LightningEnergyEvent records energy tower activation on friendly tanks.
type LightningEnergyEvent struct {
	TowerID int
	Targets []int
}

// LightningDamageEvent records electric tower chain lightning damage.
type LightningDamageEvent struct {
	TowerID int
	ActorID int
	Damage  int64
	Chain   int
}

// TickLightning advances energy towers and electric defenses on Map 21.
func TickLightning(l *LightningState, actors []MapModeActor, nowMS int64) ([]LightningEnergyEvent, []LightningDamageEvent) {
	if l == nil {
		return nil, nil
	}
	var energyEvents []LightningEnergyEvent
	var dmgEvents []LightningDamageEvent

	for _, et := range l.EnergyTowers {
		if !et.Alive || !et.NextTickAt.Due(nowMS) || !et.EnergyReadyAt.Due(nowMS) {
			continue
		}
		et.NextTickAt.Set(nowMS + 200)
		var targets []int
		for _, a := range actors {
			if !a.Alive || a.IsNPC || a.Camp != et.Camp || a.Untargetable || a.InStasis {
				continue
			}
			if intDist(et.Position, a.Position) <= 300.0 {
				targets = append(targets, a.ID)
			}
		}
		if len(targets) > 0 {
			sort.Ints(targets)
			et.EnergyReadyAt.Set(nowMS + 30000)
			energyEvents = append(energyEvents, LightningEnergyEvent{
				TowerID: et.ID,
				Targets: targets,
			})
		}
	}

	for _, el := range l.ElectricTowers {
		if !el.NextTickAt.Due(nowMS) || !el.ElectricReadyAt.Due(nowMS) {
			continue
		}
		el.NextTickAt.Set(nowMS + 200)

		type candidate struct {
			dist  float64
			actor MapModeActor
		}
		var cands []candidate
		for _, a := range actors {
			if !a.Alive || a.IsNPC || a.Camp == el.Camp || a.Untargetable || a.InStasis {
				continue
			}
			if a.Stealthed && !a.AntiStealth {
				continue
			}
			d := intDist(el.Position, a.Position)
			if d <= 450.0 {
				cands = append(cands, candidate{dist: d, actor: a})
			}
		}
		if len(cands) == 0 {
			continue
		}
		sort.SliceStable(cands, func(i, j int) bool {
			if cands[i].dist != cands[j].dist {
				return cands[i].dist < cands[j].dist
			}
			return cands[i].actor.ID < cands[j].actor.ID
		})

		el.ElectricReadyAt.Set(nowMS + 5000)
		visited := make(map[int]bool)
		curr := cands[0].actor
		visited[curr.ID] = true
		dmgEvents = append(dmgEvents, LightningDamageEvent{
			TowerID: el.ID,
			ActorID: curr.ID,
			Damage:  150,
			Chain:   1,
		})

		for chain := 2; chain <= 5; chain++ {
			var nextCands []candidate
			for _, a := range actors {
				if visited[a.ID] || !a.Alive || a.IsNPC || a.Camp == el.Camp || a.Untargetable || a.InStasis {
					continue
				}
				if a.Stealthed && !a.AntiStealth {
					continue
				}
				d := intDist(curr.Position, a.Position)
				if d <= 360.0 {
					nextCands = append(nextCands, candidate{dist: d, actor: a})
				}
			}
			if len(nextCands) == 0 {
				break
			}
			sort.SliceStable(nextCands, func(i, j int) bool {
				if nextCands[i].dist != nextCands[j].dist {
					return nextCands[i].dist < nextCands[j].dist
				}
				return nextCands[i].actor.ID < nextCands[j].actor.ID
			})
			curr = nextCands[0].actor
			visited[curr.ID] = true
			dmgEvents = append(dmgEvents, LightningDamageEvent{
				TowerID: el.ID,
				ActorID: curr.ID,
				Damage:  150,
				Chain:   chain,
			})
		}
	}

	return energyEvents, dmgEvents
}

// MascotState tracks a Map 17 KFC Mascot healer.
type MascotState struct {
	ID             int
	Camp           int
	Position       geometry.IntPoint
	Alive          bool
	HealIntervalMS int64 `arena:"non_deadline"`
	NextHealAt     arena.Deadline
}

// FastfoodState tracks Map 17 mascots.
type FastfoodState struct {
	Mascots []*MascotState
}

// InstallFastfood initializes a FastfoodState.
func InstallFastfood(mascots []*MascotState, introUntilMS int64) *FastfoodState {
	for _, m := range mascots {
		if m.HealIntervalMS <= 0 {
			m.HealIntervalMS = 10000
		}
		m.NextHealAt.Set(introUntilMS + m.HealIntervalMS)
	}
	return &FastfoodState{Mascots: mascots}
}

// RegisterDeadlines registers FastfoodState deadlines.
func (f *FastfoodState) RegisterDeadlines(reg *arena.DeadlineRegistry) {
	if f == nil || reg == nil {
		return
	}
	for _, m := range f.Mascots {
		reg.Register(&m.NextHealAt)
	}
}

// MascotHealEvent records healing applied by a Map 17 KFC Mascot.
type MascotHealEvent struct {
	MascotID int
	TargetID int
	HealedHP int64
}

// TickFastfood advances KFC mascots and delivers periodic 10s heals to nearby damaged allies.
func TickFastfood(f *FastfoodState, actors []MapModeActor, nowMS int64) []MascotHealEvent {
	if f == nil {
		return nil
	}
	var events []MascotHealEvent
	for _, m := range f.Mascots {
		if !m.Alive || !m.NextHealAt.Due(nowMS) {
			continue
		}
		interval := m.HealIntervalMS
		if interval <= 0 {
			interval = 10000
		}
		m.NextHealAt.Set(nowMS + interval)

		for _, a := range actors {
			if !a.Alive || a.IsNPC || a.Camp != m.Camp || a.Untargetable || a.InStasis || a.HP >= a.MaxHP {
				continue
			}
			if intDist(m.Position, a.Position) > 216.0 {
				continue
			}
			heal := 300 + (a.MaxHP*5)/100
			if a.HP+heal > a.MaxHP {
				heal = a.MaxHP - a.HP
			}
			if heal > 0 {
				events = append(events, MascotHealEvent{
					MascotID: m.ID,
					TargetID: a.ID,
					HealedHP: heal,
				})
			}
		}
	}
	return events
}

// CowObjective tracks a Map 20/36 escort cow/mine-cart.
type CowObjective struct {
	ID            int
	Camp          int
	BarnCamp      int
	Position      geometry.IntPoint
	Spawn         geometry.IntPoint
	Route         []geometry.IntPoint
	RouteIndex    int
	Alive         bool
	CowSpeed      int
	Herders       []int
	Moving        bool
	MotionStart   geometry.IntPoint
	MotionDest    geometry.IntPoint
	MotionStartAt arena.Deadline
	MotionEndAt   arena.Deadline
	RespawnAt     arena.Deadline
}

// CowState tracks all cows/barns on Map 20/36.
type CowState struct {
	Cows   []*CowObjective
	Scores [3]int
}

// RegisterDeadlines registers CowState deadlines.
func (c *CowState) RegisterDeadlines(reg *arena.DeadlineRegistry) {
	if c == nil || reg == nil {
		return
	}
	for _, cow := range c.Cows {
		reg.Register(&cow.MotionStartAt, &cow.MotionEndAt, &cow.RespawnAt)
	}
}

// CowScoreEvent records a cow reaching the barn.
type CowScoreEvent struct {
	CowID    int
	BarnCamp int
	Score    int
}

// TickCow advances cows and mine carts on Map 20/36.
// Returns score events, matchFinished, and winner camp if finished.
func TickCow(c *CowState, actors []MapModeActor, nowMS int64) ([]CowScoreEvent, bool, int) {
	if c == nil {
		return nil, false, 0
	}
	var scoreEvents []CowScoreEvent

	for _, cow := range c.Cows {
		if len(cow.Route) == 0 {
			continue // Barns are stationary scenery
		}
		if !cow.Alive {
			if cow.RespawnAt.Due(nowMS) {
				cow.Alive = true
				cow.Position = cow.Spawn
				cow.RouteIndex = 1
				cow.Moving = false
				cow.CowSpeed = 0
				cow.RespawnAt.Clear()
			}
			continue
		}
		if cow.Moving && cow.MotionEndAt.Due(nowMS) {
			cow.Position = cow.MotionDest
			cow.Moving = false
			cow.MotionStartAt.Clear()
			cow.MotionEndAt.Clear()
			cow.RouteIndex++
			if cow.RouteIndex >= len(cow.Route) {
				cow.Alive = false
				cow.CowSpeed = 0
				cow.Herders = nil
				cow.RespawnAt.Set(nowMS + 3000)
				camp := cow.BarnCamp
				if camp == 1 || camp == 2 {
					c.Scores[camp]++
					scoreEvents = append(scoreEvents, CowScoreEvent{
						CowID:    cow.ID,
						BarnCamp: camp,
						Score:    c.Scores[camp],
					})
					if c.Scores[camp] >= 25 {
						return scoreEvents, true, camp
					}
				}
				continue
			}
		}

		pos := cow.Position
		if cow.Moving && cow.MotionEndAt.AtMS > cow.MotionStartAt.AtMS && nowMS > cow.MotionStartAt.AtMS {
			frac := float64(nowMS-cow.MotionStartAt.AtMS) / float64(cow.MotionEndAt.AtMS-cow.MotionStartAt.AtMS)
			if frac > 1.0 {
				frac = 1.0
			}
			pos = geometry.IntPoint{
				X: int(pycompat.Round(float64(cow.MotionStart.X) + float64(cow.MotionDest.X-cow.MotionStart.X)*frac)),
				Y: int(pycompat.Round(float64(cow.MotionStart.Y) + float64(cow.MotionDest.Y-cow.MotionStart.Y)*frac)),
			}
		}

		var herders []int
		for _, a := range actors {
			if !a.Alive || a.IsNPC || a.Untargetable || a.InStasis || a.Stealthed || a.Camp == cow.Camp {
				continue
			}
			if intDist(pos, a.Position) <= 240.0 {
				herders = append(herders, a.ID)
			}
		}
		sort.Ints(herders)
		cow.Herders = herders

		speed := 0
		if len(herders) > 0 {
			speed = 100 + 12*(len(herders)-1)
		}

		if speed != cow.CowSpeed && cow.Moving {
			cow.Position = pos
			cow.Moving = false
			cow.MotionStartAt.Clear()
			cow.MotionEndAt.Clear()
		}
		cow.CowSpeed = speed
		if speed > 0 && !cow.Moving && cow.RouteIndex < len(cow.Route) {
			start := pos
			dest := cow.Route[cow.RouteIndex]
			durMS := pycompat.Round(intDist(start, dest) * 1000.0 / float64(speed))
			if durMS < 1 {
				durMS = 1
			}
			cow.Moving = true
			cow.MotionStart = start
			cow.MotionDest = dest
			cow.MotionStartAt.Set(nowMS)
			cow.MotionEndAt.Set(nowMS + durMS)
		}
	}

	return scoreEvents, false, 0
}

// TotemObjective tracks a Map 18 stationary totem.
type TotemObjective struct {
	ID         int
	TemplateID int
	Camp       int
	Position   geometry.IntPoint
	HP         int64
	MaxHP      int64
	ColorBuff  int
	Alive      bool
	RespawnAt  arena.Deadline
}

// TotemState tracks all totems on Map 18.
type TotemState struct {
	Totems []*TotemObjective
}

// RegisterDeadlines registers TotemState deadlines.
func (t *TotemState) RegisterDeadlines(reg *arena.DeadlineRegistry) {
	if t == nil || reg == nil {
		return
	}
	for _, tot := range t.Totems {
		reg.Register(&tot.RespawnAt)
	}
}

// DestroyTotem marks a totem destroyed and schedules 30s respawn.
func (t *TotemState) DestroyTotem(totemID int, nowMS int64) {
	for _, tot := range t.Totems {
		if tot.ID == totemID {
			tot.Alive = false
			tot.HP = 0
			tot.RespawnAt.Set(nowMS + 30000)
			break
		}
	}
}

// TickTotems handles periodic respawn of destroyed totems.
func TickTotems(t *TotemState, nowMS int64) []int {
	if t == nil {
		return nil
	}
	var respawned []int
	for _, tot := range t.Totems {
		if !tot.Alive && tot.RespawnAt.Due(nowMS) {
			tot.Alive = true
			tot.HP = tot.MaxHP
			tot.RespawnAt.Clear()
			respawned = append(respawned, tot.ID)
		}
	}
	return respawned
}

// PortalState tracks a one-way portal on Map 35 / Map 40.
type PortalState struct {
	Index        int
	Position     geometry.IntPoint
	Radius       float64
	State        int   // 1 = ready, 2 = cooldown
	CooldownMS   int64 `arena:"non_deadline"`
	Destinations []int
	ReadyAt      arena.Deadline
}

// PortalsState tracks all portals in a match.
type PortalsState struct {
	MapID       int
	Portals     map[int]*PortalState
	PortalOrder []int
}

// InstallPortals constructs a PortalsState with deterministic index ordering.
func InstallPortals(mapID int, portals []*PortalState) *PortalsState {
	st := &PortalsState{
		MapID:       mapID,
		Portals:     make(map[int]*PortalState, len(portals)),
		PortalOrder: make([]int, 0, len(portals)),
	}
	for _, p := range portals {
		st.Portals[p.Index] = p
		st.PortalOrder = append(st.PortalOrder, p.Index)
	}
	sort.Ints(st.PortalOrder)
	return st
}

// RegisterDeadlines registers all portal deadlines.
func (p *PortalsState) RegisterDeadlines(reg *arena.DeadlineRegistry) {
	if p == nil || reg == nil {
		return
	}
	for _, idx := range p.PortalOrder {
		reg.Register(&p.Portals[idx].ReadyAt)
	}
}

// PortalTeleportEvent records a tank teleported by a portal.
type PortalTeleportEvent struct {
	ActorID    int
	FromPortal int
	ToPortal   int
	Dest       geometry.IntPoint
}

// TickPortals advances portal cooldowns and teleports eligible actors.
func TickPortals(p *PortalsState, actors []MapModeActor, nowMS int64) ([]PortalTeleportEvent, bool) {
	var events []PortalTeleportEvent
	changed := false
	moved := make(map[int]bool)

	// Clear PortalExitID when actor leaves exit portal radius (Map 40 rules)
	for i := range actors {
		a := &actors[i]
		if a.PortalExitID != 0 {
			exitPortal, ok := p.Portals[a.PortalExitID]
			if ok && intDist(a.Position, exitPortal.Position) > exitPortal.Radius {
				a.PortalExitID = 0
			}
		}
	}

	// Deterministic actor sorting by ID
	sortedActors := make([]MapModeActor, len(actors))
	copy(sortedActors, actors)
	sort.SliceStable(sortedActors, func(i, j int) bool {
		return sortedActors[i].ID < sortedActors[j].ID
	})

	for _, idx := range p.PortalOrder {
		portal := p.Portals[idx]
		if len(portal.Destinations) == 0 {
			continue
		}
		if portal.State == 2 && portal.ReadyAt.Due(nowMS) {
			portal.State = 1
			portal.ReadyAt.Clear()
			changed = true
		}
		if portal.State != 1 {
			continue
		}
		for _, a := range sortedActors {
			if moved[a.ID] || !a.Alive || a.IsNPC || a.Untargetable || a.PortalExitID != 0 {
				continue
			}
			if intDist(a.Position, portal.Position) > portal.Radius {
				continue
			}
			destPortal, ok := p.Portals[portal.Destinations[0]]
			if !ok {
				continue
			}
			moved[a.ID] = true
			portal.State = 2
			portal.ReadyAt.Set(nowMS + portal.CooldownMS)
			changed = true
			events = append(events, PortalTeleportEvent{
				ActorID:    a.ID,
				FromPortal: portal.Index,
				ToPortal:   destPortal.Index,
				Dest:       destPortal.Position,
			})
			break
		}
	}
	return events, changed
}

// PortalsSnapshotPacket encodes S1589 portal states.
func PortalsSnapshotPacket(p *PortalsState) (uint16, []byte) {
	buf := make([]byte, 2+len(p.PortalOrder)*8)
	binary.LittleEndian.PutUint16(buf[0:2], uint16(len(p.PortalOrder)))
	off := 2
	for _, idx := range p.PortalOrder {
		portal := p.Portals[idx]
		binary.LittleEndian.PutUint32(buf[off:off+4], uint32(portal.Index))
		binary.LittleEndian.PutUint32(buf[off+4:off+8], uint32(portal.State))
		off += 8
	}
	return 1589, buf
}
