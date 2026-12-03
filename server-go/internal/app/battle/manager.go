package battle

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/cockroachdb/apd/v3"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/bots"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/domain/modes"
	"github.com/bangbang/server-go/internal/domain/tanks"
	"github.com/bangbang/server-go/internal/gamedata"
	"github.com/bangbang/server-go/internal/protocol"
)

const (
	// DefaultReconnectGrace is the 120-second disconnect grace period before forfeit/abandonment.
	DefaultReconnectGrace = 120 * time.Second
)

// ErrAlreadyInMatch indicates a profile is already bound to an active solo or multiplayer match.
var ErrAlreadyInMatch = errors.New("profile already in an active match")

// PacketSink receives encoded Sixcube wire frames emitted by a match's Arena.
type PacketSink func(profileID int64, sceneID uint32, frames [][]byte)

// RewardPolicy computes match rewards for a completed player stat entry.
type RewardPolicy func(res arena.MatchResult, stat arena.ActorMatchStat) MatchReward

// DefaultRewardPolicy grants standard solo win/loss currency rewards.
func DefaultRewardPolicy(_ arena.MatchResult, stat arena.ActorMatchStat) MatchReward {
	if stat.Won {
		return MatchReward{Gold: 10, Silver: 120}
	}
	return MatchReward{Gold: 0, Silver: 50}
}

// ManagerConfig injects explicit dependencies for the battle Manager (zero globals).
type ManagerConfig struct {
	Catalog        *gamedata.Catalog
	Pool           *pgxpool.Pool
	Clock          clock.Clock
	Sink           PacketSink
	RewardPolicy   RewardPolicy
	ReconnectGrace time.Duration
	OnCommitErr    func(matchID string, err error)
	OnSharedFinish func(roomID uint32, res arena.MatchResult, settled *SharedMatchOutcome)
}

// SoloMatchRequest specifies parameters for launching a 1v1 solo match against a bot/NPC.
type SoloMatchRequest struct {
	MatchID        string
	SceneID        uint32
	MapID          int
	ProfileID      int64
	PlayerName     string
	PlayerTankID   int
	PlayerLevel    int
	PlayerStrength int
	PlayerTankExt  int
	BotTankID      int
	BotLevel       int
	BotTankExt     int
	KillTarget     int
	MaxDurationMS  int64
	TickInterval   time.Duration
	PlayerBehavior arena.TankBehavior
	BotBehavior    arena.TankBehavior
	PlayerLoadout  *arena.LoadoutInfo
	PlayerGuild    *arena.GuildBuild
	BotLoadout     *arena.LoadoutInfo
	BotGuild       *arena.GuildBuild
	EnableBotAI    bool
	BotPolicy      string
	SkipDBCommit   bool
}

// SoloMatchHandle tracks an active or finished solo match and its idempotent commit state.
type SoloMatchHandle struct {
	MatchID   string
	SceneID   uint32
	ProfileID int64
	Arena     *arena.Arena

	stop       func()
	commitDone chan struct{}
	commitMu   sync.RWMutex
	commitOut  *CommitOutcome
	commitErr  error
}

// Done returns a channel that closes when the Arena goroutine finishes (after commit completes if enabled).
func (h *SoloMatchHandle) Done() <-chan struct{} {
	return h.commitDone
}

// CommitResult returns the Postgres CommitOutcome and any commit error after Done() closes.
func (h *SoloMatchHandle) CommitResult() (CommitOutcome, error) {
	h.commitMu.RLock()
	defer h.commitMu.RUnlock()
	if h.commitOut == nil {
		return CommitOutcome{}, h.commitErr
	}
	return *h.commitOut, h.commitErr
}

type managedMatch struct {
	handle         *SoloMatchHandle
	pk             *modes.PKState
	mapID          int
	actorID        int
	skinFighters   map[int]arena.SkinFighter
	connected      bool
	left           bool
	disconnectedAt *time.Time
}

// Manager orchestrates active Arena goroutines and posts idempotent match commits on completion.
type Manager struct {
	catalog        *gamedata.Catalog
	pool           *pgxpool.Pool
	clk            clock.Clock
	sink           PacketSink
	rewardPolicy   RewardPolicy
	reconnectGrace time.Duration
	onCommitErr    func(matchID string, err error)
	onSharedFinish func(roomID uint32, res arena.MatchResult, settled *SharedMatchOutcome)

	nextScene     atomic.Uint32
	mu            sync.RWMutex
	matches       map[string]*managedMatch
	sharedMatches map[string]*SharedMatchHandle
	profileActive map[int64]string
}

// NewManager constructs a battle Manager with explicit dependencies.
func NewManager(cfg ManagerConfig) *Manager {
	clk := cfg.Clock
	if clk == nil {
		clk = clock.NewReal()
	}
	policy := cfg.RewardPolicy
	if policy == nil {
		policy = DefaultRewardPolicy
	}
	grace := cfg.ReconnectGrace
	if grace <= 0 {
		grace = DefaultReconnectGrace
	}
	m := &Manager{
		catalog:        cfg.Catalog,
		pool:           cfg.Pool,
		clk:            clk,
		sink:           cfg.Sink,
		rewardPolicy:   policy,
		reconnectGrace: grace,
		onCommitErr:    cfg.OnCommitErr,
		onSharedFinish: cfg.OnSharedFinish,
		matches:        make(map[string]*managedMatch),
		sharedMatches:  make(map[string]*SharedMatchHandle),
		profileActive:  make(map[int64]string),
	}
	m.nextScene.Store(1000)
	return m
}

// EncodePackets converts domain arena.Packets into standalone Sixcube wire frames.
func EncodePackets(pkts []arena.Packet) [][]byte {
	if len(pkts) == 0 {
		return nil
	}
	frames := make([][]byte, 0, len(pkts))
	for _, p := range pkts {
		frames = append(frames, protocol.EncodeFrame(p.MsgID, p.Payload))
	}
	return frames
}

// StartSoloMatch builds a BattleMap + 2 TankActors, starts a single Arena goroutine, and wires idempotent commit.
func (m *Manager) StartSoloMatch(ctx context.Context, req SoloMatchRequest) (*SoloMatchHandle, error) {
	if m.catalog == nil {
		return nil, errors.New("catalog is required to start match")
	}
	if req.MatchID == "" {
		return nil, errors.New("match_id is required")
	}
	if req.ProfileID <= 0 {
		return nil, errors.New("profile_id must be positive")
	}
	mapID := req.MapID
	if mapID == 0 {
		mapID = 101
	}
	bmap, err := geometry.LoadBattleMap(m.catalog, mapID)
	if err != nil {
		return nil, fmt.Errorf("load battle map %d: %w", mapID, err)
	}
	playerTankID := req.PlayerTankID
	if playerTankID == 0 {
		playerTankID = 10000001
	}
	playerLvl := req.PlayerLevel
	if playerLvl <= 0 {
		playerLvl = 1
	}
	playerStats, err := m.catalog.TankStats(playerTankID, playerLvl, req.PlayerStrength)
	if err != nil {
		return nil, fmt.Errorf("load player tank stats %d: %w", playerTankID, err)
	}
	botTankID := req.BotTankID
	if botTankID == 0 {
		botTankID = 10000001
	}
	botLvl := req.BotLevel
	if botLvl <= 0 {
		botLvl = 1
	}
	botStats, err := m.catalog.TankStats(botTankID, botLvl, 0)
	if err != nil {
		return nil, fmt.Errorf("load bot tank stats %d: %w", botTankID, err)
	}

	sceneID := req.SceneID
	if sceneID == 0 {
		sceneID = m.nextScene.Add(1)
	}
	killTarget := req.KillTarget
	if killTarget <= 0 {
		killTarget = 1
	}

	m.mu.Lock()
	if _, active := m.profileActive[req.ProfileID]; active {
		m.mu.Unlock()
		return nil, ErrAlreadyInMatch
	}
	if _, exists := m.matches[req.MatchID]; exists {
		m.mu.Unlock()
		return nil, fmt.Errorf("match %q already active", req.MatchID)
	}
	if _, exists := m.sharedMatches[req.MatchID]; exists {
		m.mu.Unlock()
		return nil, fmt.Errorf("match %q already active", req.MatchID)
	}

	handle := &SoloMatchHandle{
		MatchID:    req.MatchID,
		SceneID:    sceneID,
		ProfileID:  req.ProfileID,
		commitDone: make(chan struct{}),
	}
	managed := &managedMatch{
		handle:  handle,
		mapID:   mapID,
		actorID: 1,
		skinFighters: map[int]arena.SkinFighter{
			1: {TankID: playerTankID, TankExt: req.PlayerTankExt},
			2: {TankID: botTankID, TankExt: req.BotTankExt},
		},
		connected: true,
	}

	var player *arena.TankActor
	var ar *arena.Arena
	ar, err = arena.NewArena(arena.ArenaConfig{
		MatchID:       req.MatchID,
		SceneID:       sceneID,
		Mode:          "solo",
		MapID:         mapID,
		Map:           bmap,
		Catalog:       m.catalog,
		Clock:         m.clk,
		KillTarget:    killTarget,
		MaxDurationMS: req.MaxDurationMS,
		TickInterval:  req.TickInterval,
		OnPanic: func(matchID string, recovered any, stack []byte) {
			slog.Error("solo arena panicked",
				slog.String("match_id", matchID),
				slog.Any("error", recovered),
				slog.String("stack", string(stack)),
			)
		},
		OnPackets: func(sid uint32, pkts []arena.Packet) {
			if m.sink != nil && len(pkts) > 0 {
				m.mu.RLock()
				connected := managed.connected && !managed.left
				m.mu.RUnlock()
				if connected {
					pkts = arena.ForViewer(pkts, player)
					pkts = arena.PresentPackets(pkts, managed.skinFighters, ar, player)
					if len(pkts) > 0 {
						m.sink(req.ProfileID, sid, EncodePackets(pkts))
					}
				}
			}
		},
		OnFinish: func(res arena.MatchResult) {
			m.finishAndCommit(req, handle, res)
		},
	})
	if err != nil {
		m.mu.Unlock()
		return nil, err
	}

	nowMS := m.clk.NowMillis()
	spawn1 := bmap.Spawn(1, 0, false)
	spawn2 := bmap.Spawn(2, 0, false)
	player = arena.NewTankActor(arena.TankActorConfig{
		ID:           1,
		AcctID:       uint32(req.ProfileID),
		Name:         req.PlayerName,
		TankID:       playerTankID,
		TankLevel:    playerLvl,
		TankStrength: req.PlayerStrength,
		Camp:         1,
		Human:        true,
		Position:     spawn1,
		Stats:        playerStats,
		Behavior:     req.PlayerBehavior,
		Loadout:      req.PlayerLoadout,
		Guild:        req.PlayerGuild,
	})
	bot := arena.NewTankActor(arena.TankActorConfig{
		ID:        2,
		Name:      "Bot",
		TankID:    botTankID,
		TankLevel: botLvl,
		Camp:      2,
		Human:     false,
		Position:  spawn2,
		Stats:     botStats,
		Behavior:  req.BotBehavior,
		Loadout:   req.BotLoadout,
		Guild:     req.BotGuild,
	})
	ar.AddActor(player, nowMS)
	ar.AddActor(bot, nowMS)
	ar.SetBehaviorFactory(func(tankID int) arena.TankBehavior {
		return tanks.NewBehavior(tankID, m.catalog)
	})
	arena.InstallMapObjects(ar, nowMS)
	pk := modes.NewPKState(ar, nowMS)
	managed.pk = pk
	ar.SetHPHook(func(a *arena.Arena, target *arena.TankActor, beforeHP *apd.Decimal, src *arena.TankActor, ts int64) {
		creditID, creditGen := target.ID, target.Generation
		if src != nil {
			creditID, creditGen = src.ID, src.Generation
		}
		pk.RecordHP(a, target, beforeHP, creditID, creditGen, ts)
	})
	ar.SetDeathHook(func(a *arena.Arena, victim, killer *arena.TankActor, ts int64) {
		for _, p := range pk.OnDeath(a, victim, killer, 0, false, ts) {
			a.EmitPacket(p)
		}
	})
	if req.EnableBotAI {
		ctrl := bots.NewController(ar, req.BotPolicy, nil)
		ar.SetTickHook(ctrl.Tick)
	}

	handle.Arena = ar
	m.matches[req.MatchID] = managed
	m.profileActive[req.ProfileID] = req.MatchID
	m.mu.Unlock()

	handle.stop = ar.Start(ctx)
	return handle, nil
}

func (m *Manager) finishAndCommit(req SoloMatchRequest, handle *SoloMatchHandle, res arena.MatchResult) {
	defer close(handle.commitDone)
	defer func() {
		m.mu.Lock()
		delete(m.matches, req.MatchID)
		if m.profileActive[req.ProfileID] == req.MatchID {
			delete(m.profileActive, req.ProfileID)
		}
		m.mu.Unlock()
	}()

	slog.Info("finishAndCommit",
		slog.String("match_id", req.MatchID),
		slog.Int64("profile_id", req.ProfileID),
		slog.Int("winner_camp", res.WinnerCamp),
		slog.Bool("panicked", res.Panicked),
		slog.Bool("abandoned", res.Abandoned),
		slog.Int64("duration_ms", res.DurationMS),
	)

	if req.SkipDBCommit || m.pool == nil || res.Panicked || res.Abandoned {
		return
	}
	var playerStat arena.ActorMatchStat
	for _, st := range res.ActorStats {
		if st.ActorID == 1 {
			playerStat = st
			break
		}
	}
	reward := m.rewardPolicy(res, playerStat)
	commitCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	out, err := CommitMatchResult(commitCtx, m.pool, CommitRequest{
		MatchID:    req.MatchID,
		ProfileID:  req.ProfileID,
		Mode:       res.Mode,
		MapID:      res.MapID,
		WinnerCamp: res.WinnerCamp,
		Kills:      playerStat.Kills,
		Deaths:     playerStat.Deaths,
		Assists:    playerStat.Assists,
		Reward:     reward,
	})
	handle.commitMu.Lock()
	if err != nil {
		handle.commitErr = err
	} else {
		handle.commitOut = &out
	}
	handle.commitMu.Unlock()
	if err != nil && m.onCommitErr != nil {
		m.onCommitErr(req.MatchID, err)
	}
}

// SubmitInput forwards a client battle input command to the active match's bounded channel.
func (m *Manager) SubmitInput(matchID string, actorID int, msgID uint16, payload []byte) bool {
	m.mu.RLock()
	entry, ok := m.matches[matchID]
	m.mu.RUnlock()
	if !ok || entry.handle.Arena == nil {
		return false
	}
	return entry.handle.Arena.SubmitInput(arena.InputCommand{
		ActorID: actorID,
		MsgID:   msgID,
		Payload: payload,
	})
}

// StopMatch requests graceful termination of matchID if active.
func (m *Manager) StopMatch(matchID string) {
	m.mu.RLock()
	entry, ok := m.matches[matchID]
	m.mu.RUnlock()
	if ok && entry.handle.stop != nil {
		entry.handle.stop()
	}
}

// ActiveCount returns the number of currently registered active solo and shared matches.
func (m *Manager) ActiveCount() int {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return len(m.matches) + len(m.sharedMatches)
}

// Close stops all active solo and shared matches and waits for their commit callbacks to finish.
func (m *Manager) Close() {
	m.mu.RLock()
	handles := make([]*SoloMatchHandle, 0, len(m.matches))
	for _, entry := range m.matches {
		handles = append(handles, entry.handle)
	}
	shared := make([]*SharedMatchHandle, 0, len(m.sharedMatches))
	for _, sh := range m.sharedMatches {
		shared = append(shared, sh)
	}
	m.mu.RUnlock()

	for _, h := range handles {
		if h.stop != nil {
			h.stop()
		}
	}
	for _, sh := range shared {
		if sh.stop != nil {
			sh.stop()
		}
	}
	for _, h := range handles {
		<-h.Done()
	}
	for _, sh := range shared {
		<-sh.Done()
	}
}
