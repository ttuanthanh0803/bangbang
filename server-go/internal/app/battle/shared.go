package battle

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"sort"
	"sync"
	"time"

	"github.com/cockroachdb/apd/v3"

	"github.com/bangbang/server-go/internal/app/quest"
	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/bots"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/domain/modes"
	"github.com/bangbang/server-go/internal/domain/ranked"
	"github.com/bangbang/server-go/internal/domain/tanks"
	"github.com/bangbang/server-go/internal/domain/vip"
	"github.com/bangbang/server-go/internal/gamedata"
	"github.com/bangbang/server-go/internal/protocol"
	"github.com/bangbang/server-go/internal/store/postgres/sqlcdb"
)

// SharedHumanSpec defines one human participant starting in a shared Arena match.
type SharedHumanSpec struct {
	ProfileID    int64
	AcctID       uint32
	ActorID      int
	Name         string
	Camp         int
	TankUUID     string
	TankID       int
	TankLevel    int
	TankStrength int
	TankExt      int
	Behavior     arena.TankBehavior
	Loadout      *arena.LoadoutInfo
	Guild        *arena.GuildBuild
}

// SharedBotSpec defines one AI participant starting in a shared Arena match.
type SharedBotSpec struct {
	OwnerProfileID int64
	AcctID         uint32
	ActorID        int
	Name           string
	Camp           int
	TankID         int
	TankLevel      int
	TankStrength   int
	TankExt        int
	Behavior       arena.TankBehavior
	Loadout        *arena.LoadoutInfo
	Guild          *arena.GuildBuild
}

// SharedBattleRequest configures starting one authoritative shared Arena for a multiplayer room.
type SharedBattleRequest struct {
	MatchUUID     string
	RoomID        uint32
	SceneID       uint32
	MapID         int
	RoomType      uint8
	Mode          string
	Ranked        bool
	KillTarget    int
	MaxDurationMS int64
	TickInterval  time.Duration
	Humans        []SharedHumanSpec
	Bots          []SharedBotSpec
	EnableBotAI   bool
	BotAICamps    map[int]string
	SkipDBCommit  bool
}

// ReconnectSnapshot bundles all metadata and encoded packets needed to re-enter an active battle.
type ReconnectSnapshot struct {
	MatchID  string
	RoomID   uint32
	SceneID  uint32
	MapID    int
	RoomType uint8
	Ranked   bool
	ActorID  int
	Frames   [][]byte
}

// SharedMatchHandle tracks an active or finished shared multiplayer Arena match.
type SharedMatchHandle struct {
	MatchUUID string
	RoomID    uint32
	SceneID   uint32
	MapID     int
	RoomType  uint8
	Ranked    bool
	Arena     *arena.Arena
	PK        *modes.PKState
	PKRuntime *modes.PKRuntime
	modeCtrl  *modes.ModeController

	req          SharedBattleRequest
	skinFighters map[int]arena.SkinFighter
	stop         func()
	commitDone   chan struct{}

	mu             sync.Mutex
	actors         map[int64]int
	camps          map[int64]int
	connected      map[int64]bool
	spectators     map[int64]bool
	left           map[int64]bool
	disconnectedAt map[int64]time.Time
	finished       bool

	commitMu  sync.RWMutex
	commitOut *SharedMatchOutcome
	commitErr error
}

// Done closes when the shared Arena terminates and any atomic Postgres settlement completes.
func (h *SharedMatchHandle) Done() <-chan struct{} {
	return h.commitDone
}

// CommitResult returns the SharedMatchOutcome and any settlement error after Done() closes.
func (h *SharedMatchHandle) CommitResult() (SharedMatchOutcome, error) {
	h.commitMu.RLock()
	defer h.commitMu.RUnlock()
	if h.commitOut == nil {
		return SharedMatchOutcome{}, h.commitErr
	}
	return *h.commitOut, h.commitErr
}

// InitialSnapshotFor returns the initial S1586/S1550/S1551/scoreboards wire frames for profileID.
func (h *SharedMatchHandle) InitialSnapshotFor(profileID int64) [][]byte {
	var pkts []arena.Packet
	ok := h.Arena.Do(func(a *arena.Arena) {
		actorID := h.actors[profileID]
		viewer, exists := a.Actor(actorID)
		if !exists {
			return
		}
		var rr map[uint32]modes.RankDeltaInfo
		h.commitMu.RLock()
		if h.commitOut != nil {
			rr = h.commitOut.RankResults
		}
		h.commitMu.RUnlock()
		pkts = modes.BuildEntrySnapshotWithRuntime(a, h.PK, h.PKRuntime, viewer, a.Clock.NowMillis(), h.MatchUUID, h.Ranked, rr)
		pkts = arena.ForViewer(pkts, viewer)
		pkts = arena.PresentPackets(pkts, h.skinFighters, a, viewer)
	})
	if !ok {
		return nil
	}
	return EncodePackets(pkts)
}

// ActiveMatchForProfile returns the active matchID (solo or shared) bound to profileID if any.
func (m *Manager) ActiveMatchForProfile(profileID int64) (string, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	id, ok := m.profileActive[profileID]
	return id, ok && id != ""
}

// IsMatchFinishedForProfile returns true if the profile's active match has concluded its arena.
func (m *Manager) IsMatchFinishedForProfile(profileID int64) bool {
	if m == nil {
		return false
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	matchID, ok := m.profileActive[profileID]
	if !ok || matchID == "" {
		return false
	}
	if solo, ok := m.matches[matchID]; ok && solo != nil && solo.handle != nil && solo.handle.Arena != nil {
		return solo.handle.Arena.Finished()
	}
	if sh, ok := m.sharedMatches[matchID]; ok && sh != nil && sh.Arena != nil {
		return sh.Arena.Finished()
	}
	return false
}

// StartSharedMatch atomically reserves every human profileID (enforcing max 1 active match/profile)
// and launches a single shared Arena goroutine.
func (m *Manager) StartSharedMatch(ctx context.Context, req SharedBattleRequest) (*SharedMatchHandle, error) {
	if m.catalog == nil {
		return nil, errors.New("catalog is required to start shared match")
	}
	if req.MatchUUID == "" {
		return nil, errors.New("match_uuid is required")
	}
	if len(req.Humans) == 0 {
		return nil, errors.New("at least one human participant required")
	}
	mapID := req.MapID
	if mapID == 0 {
		mapID = 19
	}
	isTeamPvE := req.RoomType == 3
	canonicalMapID := mapID
	if isTeamPvE {
		cID, _, pErr := modes.ResolvePvERequest(mapID)
		if pErr != nil {
			return nil, pErr
		}
		canonicalMapID = cID
	}
	bmap, err := geometry.LoadBattleMap(m.catalog, canonicalMapID)
	if err != nil {
		return nil, fmt.Errorf("load battle map %d: %w", canonicalMapID, err)
	}
	sceneID := req.SceneID
	if sceneID == 0 {
		sceneID = req.RoomID
	}
	if sceneID == 0 {
		sceneID = m.nextScene.Add(1)
	}
	killTarget := req.KillTarget
	if killTarget <= 0 && modes.IsStandardPKMap(mapID) {
		killTarget = modes.StandardPKTargetScore
	}
	maxDur := req.MaxDurationMS
	if maxDur <= 0 {
		maxDur = modes.DurationSeconds(mapID) * 1000
	}

	type actorBuild struct {
		cfg     arena.TankActorConfig
		tankExt int
	}
	builds := make([]actorBuild, 0, len(req.Humans)+len(req.Bots))
	campIdx := [3]int{}
	for _, h := range req.Humans {
		tankID := h.TankID
		if tankID == 0 {
			tankID = 10000001
		}
		lvl := h.TankLevel
		if lvl <= 0 {
			lvl = 1
		}
		stats, sErr := m.catalog.TankStats(tankID, lvl, h.TankStrength)
		if sErr != nil {
			return nil, fmt.Errorf("load human tank stats %d: %w", tankID, sErr)
		}
		c := h.Camp
		if c != 1 && c != 2 {
			c = 1
		}
		spawnIdx := campIdx[c]
		pos := bmap.Spawn(c, spawnIdx, false)
		campIdx[c]++
		beh := h.Behavior
		if beh == nil {
			beh = tanks.NewBehavior(tankID, m.catalog)
		}
		builds = append(builds, actorBuild{
			cfg: arena.TankActorConfig{
				ID:           h.ActorID,
				AcctID:       h.AcctID,
				Name:         h.Name,
				TankID:       tankID,
				TankLevel:    lvl,
				TankStrength: h.TankStrength,
				Camp:         c,
				SpawnIndex:   spawnIdx,
				Human:        true,
				Position:     pos,
				Stats:        stats,
				Behavior:     beh,
				Loadout:      h.Loadout,
				Guild:        h.Guild,
			},
			tankExt: h.TankExt,
		})
	}
	for _, b := range req.Bots {
		tankID := b.TankID
		if tankID == 0 {
			tankID = 10000001
		}
		lvl := b.TankLevel
		if lvl <= 0 {
			lvl = 1
		}
		stats, sErr := m.catalog.TankStats(tankID, lvl, b.TankStrength)
		if sErr != nil {
			return nil, fmt.Errorf("load bot tank stats %d: %w", tankID, sErr)
		}
		c := b.Camp
		if c != 1 && c != 2 {
			c = 2
		}
		spawnIdx := campIdx[c]
		pos := bmap.Spawn(c, spawnIdx, false)
		campIdx[c]++
		beh := b.Behavior
		if beh == nil {
			beh = tanks.NewBehavior(tankID, m.catalog)
		}
		builds = append(builds, actorBuild{
			cfg: arena.TankActorConfig{
				ID:           b.ActorID,
				AcctID:       b.AcctID,
				Name:         b.Name,
				TankID:       tankID,
				TankLevel:    lvl,
				TankStrength: b.TankStrength,
				Camp:         c,
				SpawnIndex:   spawnIdx,
				Human:        false,
				Position:     pos,
				Stats:        stats,
				Behavior:     beh,
				Loadout:      b.Loadout,
				Guild:        b.Guild,
			},
			tankExt: b.TankExt,
		})
	}

	m.mu.Lock()
	for _, h := range req.Humans {
		if _, active := m.profileActive[h.ProfileID]; active {
			m.mu.Unlock()
			return nil, ErrAlreadyInMatch
		}
	}
	if _, exists := m.sharedMatches[req.MatchUUID]; exists {
		m.mu.Unlock()
		return nil, fmt.Errorf("shared match %q already active", req.MatchUUID)
	}
	if _, exists := m.matches[req.MatchUUID]; exists {
		m.mu.Unlock()
		return nil, fmt.Errorf("match %q already active", req.MatchUUID)
	}

	sh := &SharedMatchHandle{
		MatchUUID:      req.MatchUUID,
		RoomID:         req.RoomID,
		SceneID:        sceneID,
		MapID:          mapID,
		RoomType:       req.RoomType,
		Ranked:         req.Ranked,
		req:            req,
		skinFighters:   make(map[int]arena.SkinFighter, len(builds)),
		commitDone:     make(chan struct{}),
		actors:         make(map[int64]int, len(req.Humans)),
		camps:          make(map[int64]int, len(req.Humans)),
		connected:      make(map[int64]bool, len(req.Humans)),
		spectators:     make(map[int64]bool),
		left:           make(map[int64]bool, len(req.Humans)),
		disconnectedAt: make(map[int64]time.Time),
	}
	for _, b := range builds {
		sh.skinFighters[b.cfg.ID] = arena.SkinFighter{TankID: b.cfg.TankID, TankExt: b.tankExt}
	}
	for _, h := range req.Humans {
		sh.actors[h.ProfileID] = h.ActorID
		sh.camps[h.ProfileID] = h.Camp
		sh.connected[h.ProfileID] = true
	}

	mode := req.Mode
	if mode == "" {
		mode = "pk_robo"
	}
	var ar *arena.Arena
	ar, err = arena.NewArena(arena.ArenaConfig{
		MatchID:       req.MatchUUID,
		SceneID:       sceneID,
		Mode:          mode,
		MapID:         canonicalMapID,
		IsPK:          !isTeamPvE,
		Map:           bmap,
		Catalog:       m.catalog,
		Clock:         m.clk,
		KillTarget:    killTarget,
		MaxDurationMS: maxDur,
		TickInterval:  req.TickInterval,
		OnPanic: func(matchID string, recovered any, stack []byte) {
			slog.Error("shared arena panicked",
				slog.String("match_id", matchID),
				slog.Any("error", recovered),
				slog.String("stack", string(stack)),
			)
		},
		OnPackets: func(sid uint32, pkts []arena.Packet) {
			if m.sink == nil || len(pkts) == 0 {
				return
			}
			targets := sh.connectedHumans()
			for _, pid := range targets {
				viewer, _ := ar.Actor(sh.actors[pid])
				viewerPkts := arena.ForViewer(pkts, viewer)
				viewerPkts = arena.PresentPackets(viewerPkts, sh.skinFighters, ar, viewer)
				if len(viewerPkts) > 0 {
					m.sink(pid, sid, EncodePackets(viewerPkts))
				}
			}
			if specs := sh.connectedSpectators(); len(specs) > 0 {
				var broadcast []arena.Packet
				for _, pkt := range pkts {
					if pkt.ViewerID == 0 {
						broadcast = append(broadcast, pkt)
					}
				}
				if len(broadcast) > 0 {
					specPkts := arena.PresentPackets(broadcast, sh.skinFighters, ar, nil)
					encoded := EncodePackets(specPkts)
					for _, sidPid := range specs {
						m.sink(sidPid, sid, encoded)
					}
				}
			}
		},
		OnFinish: func(res arena.MatchResult) {
			m.finishSharedMatch(sh, res)
		},
	})
	if err != nil {
		m.mu.Unlock()
		return nil, err
	}

	nowMS := m.clk.NowMillis()
	var firstHuman *arena.TankActor
	for _, b := range builds {
		actor := arena.NewTankActor(b.cfg)
		if firstHuman == nil && b.cfg.Human {
			firstHuman = actor
		}
		ar.AddActor(actor, nowMS)
	}
	sh.Arena = ar
	ar.SetBehaviorFactory(func(tankID int) arena.TankBehavior {
		return tanks.NewBehavior(tankID, m.catalog)
	})
	vipTierByActor := make(map[int]gamedata.VIPTier)
	if m.pool != nil && m.catalog != nil {
		for _, h := range req.Humans {
			if tier, ok := m.activeVIPTier(ctx, h.ProfileID); ok {
				vipTierByActor[h.ActorID] = tier
			}
		}
	}
	if isTeamPvE {
		pveState := modes.InstallPvE(canonicalMapID, nowMS)
		ctrl, pErr := modes.AttachPvEArena(ar, pveState, mapID, firstHuman, nil, nowMS)
		if pErr != nil {
			m.mu.Unlock()
			return nil, fmt.Errorf("attach team pve arena: %w", pErr)
		}
		if ctrl.Ch1To5 != nil {
			arena.InstallMapObjectsWithBombGuard(ar, ctrl.Ch1To5.BombGuard(ar), nowMS)
		} else {
			arena.InstallMapObjects(ar, nowMS)
		}
		sh.PK = modes.NewPKState(ar, nowMS)
		sh.PK.PvE = pveState
		if pveState.Begin.Active {
			sh.PK.Begin.Set(pveState.Begin.AtMS)
		}
		if pveState.End.Active {
			sh.PK.End.Set(pveState.End.AtMS)
		}
	} else {
		arena.InstallMapObjects(ar, nowMS)
		sh.PK = modes.NewPKState(ar, nowMS)
		sh.PKRuntime = modes.InstallPKRuntime(ar, sh.PK, nowMS)
		if len(vipTierByActor) > 0 {
			pk := sh.PK
			ar.SetRespawnDelayFn(func(a *arena.Arena, actor *arena.TankActor, ts int64) int64 {
				if actor.IsRobo {
					return 30000
				}
				if actor.IsMapObject || actor.IsMapTurret || actor.IsSummon || actor.OwnerID != 0 {
					return -1
				}
				if actor.IsNPC {
					return actor.RespawnDelayMS
				}
				if modes.IsDeathModeMap(a.MapID) {
					if actor.Human {
						a.EmitPacket(arena.Packet{MsgID: 1588, ViewerID: actor.ID})
					}
					return -1
				}
				baseDelay := int64(5000)
				if modes.IsBaseMap(a.MapID) || a.MapID == 70 {
					baseDelay = modes.BaseRespawnDelayMS(pk.Begin.AtMS, ts)
				}
				if actor.Human {
					if tier, ok := vipTierByActor[actor.ID]; ok {
						return vip.RespawnDelayMS(baseDelay, tier, true)
					}
				}
				return baseDelay
			})
		}
		sh.modeCtrl = modes.InstallModeActors(ar, sh.PK, sh.PKRuntime, nowMS)
	}
	ar.SetHPHook(func(a *arena.Arena, target *arena.TankActor, beforeHP *apd.Decimal, src *arena.TankActor, ts int64) {
		creditID, creditGen := target.ID, target.Generation
		if src != nil {
			creditID, creditGen = src.ID, src.Generation
		}
		sh.PK.RecordHP(a, target, beforeHP, creditID, creditGen, ts)
		sh.PK.RecordStructureHP(a, target, beforeHP, creditID, creditGen)
	})
	ar.SetDeathHook(func(a *arena.Arena, victim, killer *arena.TankActor, ts int64) {
		for _, p := range sh.PK.OnDeath(a, victim, killer, 0, false, ts) {
			a.EmitPacket(p)
		}
		modes.OnModeActorDeath(a, sh.PK, sh.PKRuntime, victim, killer, ts)
	})
	var botCtrl *bots.Controller
	if (req.EnableBotAI && len(req.Bots) > 0) ||
		(bmap.Data != nil && (len(bmap.Data.Robos) > 0 || len(bmap.Data.Mascots) > 0 || len(bmap.Data.BaseWaves) > 0 || len(bmap.Data.SpiderNests) > 0)) {
		botCtrl = bots.NewController(ar, bots.PolicyLegacy, req.BotAICamps)
	}
	ar.SetTickHook(func(a *arena.Arena, ts int64) {
		if sh.modeCtrl != nil {
			sh.modeCtrl.Tick(a, ts)
		}
		if botCtrl != nil && (sh.PKRuntime == nil || !sh.PKRuntime.IntroUntil.Active || ts >= sh.PKRuntime.IntroUntil.AtMS) {
			botCtrl.Tick(a, ts)
		}
	})

	m.sharedMatches[req.MatchUUID] = sh
	for _, h := range req.Humans {
		m.profileActive[h.ProfileID] = req.MatchUUID
	}
	m.mu.Unlock()

	sh.stop = ar.Start(ctx)
	return sh, nil
}

func (h *SharedMatchHandle) connectedHumans() []int64 {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make([]int64, 0, len(h.connected))
	for pid, conn := range h.connected {
		if conn && !h.left[pid] {
			out = append(out, pid)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

func (h *SharedMatchHandle) connectedSpectators() []int64 {
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.spectators) == 0 {
		return nil
	}
	out := make([]int64, 0, len(h.spectators))
	for pid, yes := range h.spectators {
		if yes {
			out = append(out, pid)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

// AddSpectator attaches profileID as a read-only spectator to an active shared battle matching sceneID.
func (m *Manager) AddSpectator(sceneID uint32, profileID int64) (ReconnectSnapshot, bool) {
	m.mu.Lock()
	var sh *SharedMatchHandle
	for _, cand := range m.sharedMatches {
		if cand != nil && cand.SceneID == sceneID {
			sh = cand
			break
		}
	}
	m.mu.Unlock()
	if sh == nil {
		return ReconnectSnapshot{}, false
	}
	sh.mu.Lock()
	if sh.finished {
		sh.mu.Unlock()
		return ReconnectSnapshot{}, false
	}
	if sh.spectators == nil {
		sh.spectators = make(map[int64]bool)
	}
	sh.spectators[profileID] = true
	var anyActorID int
	for _, aid := range sh.actors {
		if anyActorID == 0 || aid < anyActorID {
			anyActorID = aid
		}
	}
	sh.mu.Unlock()

	var frames [][]byte
	ok := sh.Arena.Do(func(a *arena.Arena) {
		if viewer, exists := a.Actor(anyActorID); exists {
			pkts := modes.BuildEntrySnapshotWithRuntime(a, sh.PK, sh.PKRuntime, viewer, a.Clock.NowMillis(), sh.MatchUUID, sh.Ranked, nil)
			pkts = arena.ForViewer(pkts, viewer)
			pkts = arena.PresentPackets(pkts, sh.skinFighters, a, viewer)
			frames = EncodePackets(pkts)
		}
	})
	if !ok || len(frames) == 0 {
		return ReconnectSnapshot{}, false
	}
	return ReconnectSnapshot{
		MatchID:  sh.MatchUUID,
		RoomID:   sh.RoomID,
		SceneID:  sh.SceneID,
		MapID:    sh.MapID,
		RoomType: sh.RoomType,
		Ranked:   sh.Ranked,
		ActorID:  0,
		Frames:   frames,
	}, true
}

// RemoveSpectator detaches profileID from any active shared match spectator list.
func (m *Manager) RemoveSpectator(profileID int64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, sh := range m.sharedMatches {
		if sh == nil {
			continue
		}
		sh.mu.Lock()
		delete(sh.spectators, profileID)
		sh.mu.Unlock()
	}
}

func (m *Manager) finishSharedMatch(sh *SharedMatchHandle, res arena.MatchResult) {
	defer close(sh.commitDone)

	sh.mu.Lock()
	sh.finished = true
	sh.mu.Unlock()

	m.mu.Lock()
	delete(m.sharedMatches, sh.MatchUUID)
	for pid := range sh.actors {
		if m.profileActive[pid] == sh.MatchUUID {
			delete(m.profileActive, pid)
		}
	}
	m.mu.Unlock()

	endedMS := m.clk.NowMillis()
	winnerCamp := res.WinnerCamp
	slog.Info("finishSharedMatch",
		slog.String("match_uuid", sh.MatchUUID),
		slog.Uint64("scene_id", uint64(sh.SceneID)),
		slog.Int("winner_camp", winnerCamp),
		slog.Bool("panicked", res.Panicked),
		slog.Bool("abandoned", res.Abandoned),
		slog.Int64("duration_ms", res.DurationMS),
	)
	if sh.PK != nil {
		var escort *modes.EscortState
		if sh.PKRuntime != nil && sh.PKRuntime.Escort != nil {
			escort = sh.PKRuntime.Escort
		} else {
			escort = sh.PK.Escort
		}
		if winnerCamp == 0 {
			winnerCamp = sh.PK.ResolveWinner(sh.Arena, escort, endedMS)
		} else if sh.PK.Winner == 0 {
			sh.PK.Winner = winnerCamp
		}
	}

	var settled *SharedMatchOutcome
	var settleErr error
	var rankResults map[uint32]modes.RankDeltaInfo
	var pveSettled map[int64]PvESettleOutcome
	var pveWon bool
	var pveReward modes.PvESettlementReward
	var pveNewRecordFrame []byte
	rewardByActor := make(map[int]MatchReward, len(sh.req.Humans))
	rewardByProfile := make(map[int64]MatchReward, len(sh.req.Humans))

	roomType := sh.RoomType
	if roomType == 0 {
		roomType = 2
		if sh.Ranked {
			roomType = 9
		}
	}

	if roomType == 3 {
		canonical, diff, _ := modes.ResolvePvERequest(sh.MapID)
		pveWon = winnerCamp == 1 && !res.Abandoned
		stars := 0
		bestGrade := 0
		pveElapsedSec := 0
		if sh.PK != nil && sh.PK.PvE != nil {
			scoring := buildPvEScoringProfile(m.catalog, canonical, diff, sh.MapID, 0)
			elapsedSec := int((endedMS - sh.PK.PvE.Begin.AtMS) / 1000)
			if elapsedSec < 0 {
				elapsedSec = 0
			}
			pveElapsedSec = elapsedSec
			metrics := modes.EvaluatePvEMetrics(scoring, modes.PvEMetricsInput{
				Won:            pveWon,
				Damage:         sh.PK.PvE.Damage,
				DamageTotal:    sh.PK.PvE.DamageTotal,
				Deaths:         3 - sh.PK.PvE.Lives,
				ElapsedSeconds: elapsedSec,
			})
			grades := modes.CapPvEGradesForDifficulty(metrics.Grades, diff)
			if pveWon {
				bestGrade = grades[0]
				if (diff == 0 && grades[0] >= 5) || grades[0] >= 6 {
					stars = 3
				} else if grades[0] >= 4 {
					stars = 2
				} else {
					stars = 1
				}
			}
		} else if pveWon {
			stars = 1
			bestGrade = 3
		}
		pveReward = modes.CalculatePvESettlement(canonical, pveWon, stars, true, false)
		if !res.Abandoned && !res.Panicked && !sh.req.SkipDBCommit && m.pool != nil {
			commitCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			pveSettled = make(map[int64]PvESettleOutcome, len(sh.req.Humans))
			for _, h := range sh.req.Humans {
				if out, sErr := m.SettlePvEMatch(commitCtx, PvESettleRequest{
					MatchID:        fmt.Sprintf("%s-%d", sh.MatchUUID, h.ProfileID),
					ProfileID:      h.ProfileID,
					CanonicalMapID: canonical,
					Difficulty:     diff,
					Won:            pveWon,
					Grade:          bestGrade,
					StaminaCost:    0,
					Exp:            pveReward.Exp,
					Reward: MatchReward{
						Gold:   int64(pveReward.Gold),
						Silver: int64(pveReward.Silver),
					},
				}); sErr == nil {
					pveSettled[h.ProfileID] = out
					if pveWon {
						_ = quest.RecordEvent(commitCtx, m.pool, m.catalog, m.clk, h.ProfileID, quest.Event{Kind: quest.CheckPvEWinCount, Delta: 1})
					}
				}
			}
			if pveWon && len(sh.req.Humans) > 0 {
				q := sqlcdb.New(m.pool)
				recPlayers := make([]PvERecordPlayer, 0, len(sh.req.Humans))
				for _, h := range sh.req.Humans {
					charUUID := ""
					if profRow, pErr := q.GetProfileByID(commitCtx, h.ProfileID); pErr == nil {
						charUUID = profRow.CharUuid
					}
					recPlayers = append(recPlayers, PvERecordPlayer{
						AcctID:   uint32(h.ProfileID),
						CharUUID: charUUID,
						Name:     h.Name,
					})
				}
				if rec, isNew, rErr := RecordPvEClear(commitCtx, m.pool, uint32(sh.MapID), pveElapsedSec, endedMS/1000, recPlayers); rErr == nil && isNew {
					pveNewRecordFrame = EncodeNotifyPvERecord(rec, PvERecordNotifyNew)
				}
			}
		}
	}

	statByActor := make(map[int]arena.ActorMatchStat, len(res.ActorStats))
	for _, st := range res.ActorStats {
		statByActor[st.ActorID] = st
	}

	computeReward := func(h SharedHumanSpec, st arena.ActorMatchStat) MatchReward {
		if roomType == 1 {
			// ROOM_FREELY (Đấu Tự Do): custom sparring room with zero rewards.
			return MatchReward{}
		}
		won := winnerCamp != 0 && h.Camp == winnerCamp
		base := m.rewardPolicy(res, arena.ActorMatchStat{
			ProfileID: h.ProfileID,
			ActorID:   h.ActorID,
			Camp:      h.Camp,
			TankID:    h.TankID,
			Kills:     st.Kills,
			Deaths:    st.Deaths,
			Assists:   st.Assists,
			Won:       won,
		})
		return populatePvPRewards(roomType, sh.Ranked, won, st.Kills, st.Assists, base)
	}

	for _, h := range sh.req.Humans {
		st := statByActor[h.ActorID]
		reward := computeReward(h, st)
		if roomType != 1 {
			if tier, hasVIP := m.activeVIPTier(context.Background(), h.ProfileID); hasVIP {
				reward.Silver = vip.ApplyPercentBonus(reward.Silver, tier.AddCoin)
				reward.CharExp = int(vip.ApplyPercentBonus(int64(reward.CharExp), tier.AddExp))
				reward.TankExp = int(vip.ApplyPercentBonus(int64(reward.TankExp), tier.AddExp))
				if reward.PvPCoin > 0 {
					reward.PvPCoin = int(vip.ApplyPercentBonus(int64(reward.PvPCoin), tier.AddToken))
				}
			}
		}
		rewardByActor[h.ActorID] = reward
		rewardByProfile[h.ProfileID] = reward
	}

	if !res.Abandoned && !res.Panicked && !sh.req.SkipDBCommit && m.pool != nil && roomType != 3 {
		commitCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()

		participants := make([]SharedParticipant, 0, len(sh.req.Humans)+len(sh.req.Bots))
		for _, h := range sh.req.Humans {
			st := statByActor[h.ActorID]
			reward := rewardByActor[h.ActorID]
			participants = append(participants, SharedParticipant{
				ProfileID:     h.ProfileID,
				AcctID:        h.AcctID,
				Name:          h.Name,
				Camp:          h.Camp,
				TankUUID:      h.TankUUID,
				TankID:        h.TankID,
				Bot:           false,
				Kills:         st.Kills,
				Deaths:        st.Deaths,
				Assists:       st.Assists,
				SilverReward:  reward.Silver,
				GoldReward:    reward.Gold,
				CharExpReward: reward.CharExp,
				TankExpReward: reward.TankExp,
				VIPBoosted:    true,
				NoGoldenPool:  roomType == 1,
				AwardItems:    buildSettleAwardEntries(reward),
			})
		}
		for _, b := range sh.req.Bots {
			st := statByActor[b.ActorID]
			participants = append(participants, SharedParticipant{
				OwnerProfileID: b.OwnerProfileID,
				AcctID:         b.AcctID,
				Name:           b.Name,
				Camp:           b.Camp,
				TankID:         b.TankID,
				Bot:            true,
				Kills:          st.Kills,
				Deaths:         st.Deaths,
				Assists:        st.Assists,
			})
		}

		elapsedSec := int(res.DurationMS / 1000)
		if elapsedSec < 0 {
			elapsedSec = 0
		}
		out, err := SettleSharedMatch(commitCtx, m.pool, SharedMatchRequest{
			MatchUUID:    sh.MatchUUID,
			Ranked:       sh.Ranked,
			Mode:         res.Mode,
			MapID:        res.MapID,
			WinnerCamp:   winnerCamp,
			ElapsedSec:   elapsedSec,
			EndedMS:      endedMS,
			Catalog:      m.catalog,
			Participants: participants,
		})
		sh.commitMu.Lock()
		if err != nil {
			sh.commitErr = err
			settleErr = err
		} else {
			sh.commitOut = &out
			settled = &out
			rankResults = out.RankResults
			if roomType != 1 && roomType != 3 {
				for _, part := range participants {
					if part.Bot || part.ProfileID <= 0 {
						continue
					}
					if sh.Ranked {
						_ = quest.RecordEvent(commitCtx, m.pool, m.catalog, m.clk, part.ProfileID, quest.Event{Kind: quest.CheckRankedPlay, Delta: 1})
					} else {
						_ = quest.RecordEvent(commitCtx, m.pool, m.catalog, m.clk, part.ProfileID, quest.Event{Kind: quest.CheckPvPPlay, Delta: 1})
						if winnerCamp != 0 && part.Camp == winnerCamp {
							_ = quest.RecordEvent(commitCtx, m.pool, m.catalog, m.clk, part.ProfileID, quest.Event{Kind: quest.CheckPvPWin, Delta: 1})
						}
					}
				}
			}
		}
		sh.commitMu.Unlock()
	}

	if settleErr != nil {
		slog.Error("finishSharedMatch SettleSharedMatch failed",
			slog.String("match_uuid", sh.MatchUUID),
			slog.Any("err", settleErr),
		)
		if m.onCommitErr != nil {
			m.onCommitErr(sh.MatchUUID, settleErr)
		}
	}

	if !res.Abandoned && m.sink != nil {
		var escort *modes.EscortState
		if sh.PKRuntime != nil && sh.PKRuntime.Escort != nil {
			escort = sh.PKRuntime.Escort
		} else if sh.PK != nil {
			escort = sh.PK.Escort
		}
		sh.PK.Winner = winnerCamp
		var awardsByAcct map[uint32]modes.PlayerSettleAwards
		if roomType != 1 && roomType != 3 {
			awardsByAcct = make(map[uint32]modes.PlayerSettleAwards, len(sh.req.Humans))
		}
		for _, h := range sh.req.Humans {
			reward := rewardByActor[h.ActorID]
			if st := sh.PK.Stats[h.ActorID]; st != nil {
				st[modes.StatExp] = int32(reward.CharExp)
				st[modes.StatCoins] = int32(reward.Silver)
			}
			if awardsByAcct != nil {
				entries := buildSettleAwardEntries(reward)
				aw := modes.PlayerSettleAwards{
					HasAward: len(entries) > 0 || reward.CharExp > 0 || reward.Silver > 0,
				}
				if reward.CharExp > 0 {
					aw.Exp = []modes.SettleGroup{{Type: 0, Value: int32(reward.CharExp)}}
				}
				if reward.Silver > 0 {
					aw.Coin = []modes.SettleGroup{{Type: 0, Value: int32(reward.Silver)}}
				}
				if reward.TankExp > 0 {
					aw.TankExp = []modes.SettleGroup{{Type: 0, Value: int32(reward.TankExp)}}
				}
				awardsByAcct[h.AcctID] = aw
			}
		}
		settlePkt := sh.PK.FinishWithEscortAndAwards(sh.Arena, escort, sh.MatchUUID, roomType, rankResults, awardsByAcct, endedMS)
		baseFrames := EncodePackets([]arena.Packet{settlePkt})
		targets := sh.connectedHumans()
		slog.Info("finishSharedMatch sending S1708",
			slog.String("match_uuid", sh.MatchUUID),
			slog.Uint64("scene_id", uint64(sh.SceneID)),
			slog.Int("map_id", sh.MapID),
			slog.Int("winner_camp", winnerCamp),
			slog.Int("score_1", sh.PK.Scores[1]),
			slog.Int("score_2", sh.PK.Scores[2]),
			slog.Uint64("mvp_acct", uint64(sh.PK.ComputeMVPAcctID(sh.Arena))),
			slog.Bool("ranked", sh.Ranked),
			slog.Int("settle_msg_id", int(settlePkt.MsgID)),
			slog.Int("settle_payload_len", len(settlePkt.Payload)),
			slog.Any("targets", targets),
		)
		for _, pid := range targets {
			reward := rewardByProfile[pid]
			entries := buildSettleAwardEntries(reward)
			var playerFrames [][]byte
			if roomType == 3 && pveWon {
				id1104, b1104 := modes.EncodePvERewardPacket(true, true, pveReward.SecondPet)
				playerFrames = append(playerFrames, protocol.EncodeFrame(id1104, b1104))
			}
			// Send S1104 (OpType=7 ST_PVP_AWARD) strictly BEFORE S1708 so BattleResultModel.pvpReward
			// is populated when GateManager.onNotifyBattleEnd opens PvpBattleResultWindow.
			if roomType != 1 && roomType != 3 && (len(entries) > 0 || reward.CharExp > 0 || reward.Silver > 0) {
				playerFrames = append(playerFrames, protocol.EncodeSettleAwardFull(protocol.SettleAwardInfo{
					OpType:  7,
					Cash:    int32(reward.Silver),
					Exp:     int32(reward.CharExp),
					Entries: entries,
					IsShow:  1,
				}))
			}
			playerFrames = append(playerFrames, baseFrames...)
			if roomType == 3 {
				if out, ok := pveSettled[pid]; ok {
					playerFrames = append(playerFrames, out.SyncFrames...)
					if len(out.GoldenPoolFrame) > 0 {
						playerFrames = append(playerFrames, out.GoldenPoolFrame)
					}
					playerFrames = append(playerFrames, m.cityUpdateFrame(pid, out.Progress))
				}
				if len(pveNewRecordFrame) > 0 {
					playerFrames = append(playerFrames, pveNewRecordFrame)
				}
			}
			if settled != nil {
				if hu, ok := settled.HumanUpdates[pid]; ok {
					if len(hu.SyncFrames) > 0 {
						playerFrames = append(playerFrames, hu.SyncFrames...)
					}
					if sh.Ranked {
						rPkts := ranked.EncodeRankUpdatePackets(hu.NewRating, hu.Section.ID)
						playerFrames = append(playerFrames, EncodePackets(rPkts)...)
					}
				}
			}
			m.sink(pid, sh.SceneID, playerFrames)
			if !res.Abandoned && !res.Panicked && !sh.req.SkipDBCommit && m.pool != nil && roomType != 1 {
				qCtx, qCancel := context.WithTimeout(context.Background(), 5*time.Second)
				if qFrames := m.questSyncFrames(qCtx, pid); len(qFrames) > 0 {
					m.sink(pid, sh.SceneID, qFrames)
				}
				qCancel()
			}
		}
		for _, specPID := range sh.connectedSpectators() {
			m.sink(specPID, sh.SceneID, baseFrames)
		}
	} else {
		slog.Warn("finishSharedMatch skipped S1708",
			slog.String("match_uuid", sh.MatchUUID),
			slog.Bool("abandoned", res.Abandoned),
			slog.Bool("sink_nil", m.sink == nil),
		)
	}

	if m.onSharedFinish != nil {
		m.onSharedFinish(sh.RoomID, res, settled)
	}
}

func populatePvPRewards(roomType uint8, rankedMatch, won bool, kills, assists int, base MatchReward) MatchReward {
	if roomType == 1 {
		return MatchReward{}
	}
	out := base
	if out.CharExp == 0 && out.TankExp == 0 && out.PvPCoin == 0 && len(out.Items) == 0 {
		out.Gold = 0
		out.TankExp = 0
		out.PvPCoin = 0
		if won {
			out.Silver = 5000
			out.CharExp = 360 + kills*20 + assists*10
			out.Items = []protocol.AwardEntry{
				{TemplateID: 3000051, Count: 100},
				{TemplateID: 3000001, Count: 100},
			}
			if drop, ok := rollPvPCrystalDrop(rand.IntN); ok {
				out.Items = append(out.Items, drop)
			}
		} else {
			out.Silver = 2500
			out.CharExp = 180 + kills*10 + assists*5
			out.Items = []protocol.AwardEntry{
				{TemplateID: 3000051, Count: 50},
				{TemplateID: 3000001, Count: 50},
			}
		}
	}
	return out
}

// rollPvPCrystalDrop rolls the 20% bonus crystal drop on a PvP win:
// 50% Sun Quartz (3000148) / 50% Moonlight Crystal (3000147), with 70% count=1 and 30% count=2.
func rollPvPCrystalDrop(intN func(int) int) (protocol.AwardEntry, bool) {
	if intN(100) >= 20 {
		return protocol.AwardEntry{}, false
	}
	tid := uint32(3000148)
	if intN(2) == 1 {
		tid = 3000147
	}
	count := int32(1)
	if intN(100) < 30 {
		count = 2
	}
	return protocol.AwardEntry{TemplateID: tid, Count: count}, true
}

func buildSettleAwardEntries(r MatchReward) []protocol.AwardEntry {
	entries := make([]protocol.AwardEntry, 0, 1+len(r.Items))
	if r.PvPCoin > 0 {
		entries = append(entries, protocol.AwardEntry{
			TemplateID: PvPCoinItemID,
			Count:      int32(r.PvPCoin),
		})
	}
	for _, it := range r.Items {
		if it.TemplateID != 0 && it.Count > 0 {
			entries = append(entries, it)
		}
	}
	return entries
}

// SubmitPlayerInput forwards a battle packet from profileID to their currently active Arena.
func (m *Manager) SubmitPlayerInput(profileID int64, msgID uint16, payload []byte) bool {
	m.mu.RLock()
	matchID := m.profileActive[profileID]
	if matchID == "" {
		m.mu.RUnlock()
		return false
	}
	if solo := m.matches[matchID]; solo != nil {
		allowed := solo.connected && !solo.left
		m.mu.RUnlock()
		if !allowed || solo.handle == nil || solo.handle.Arena == nil {
			return false
		}
		return solo.handle.Arena.SubmitInput(arena.InputCommand{
			ActorID: solo.actorID,
			MsgID:   msgID,
			Payload: payload,
		})
	}
	sh := m.sharedMatches[matchID]
	m.mu.RUnlock()
	if sh == nil || sh.Arena == nil {
		return false
	}
	sh.mu.Lock()
	actorID := sh.actors[profileID]
	allowed := sh.connected[profileID] && !sh.left[profileID] && !sh.finished
	sh.mu.Unlock()
	if !allowed || actorID == 0 {
		return false
	}
	return sh.Arena.SubmitInput(arena.InputCommand{
		ActorID: actorID,
		MsgID:   msgID,
		Payload: payload,
	})
}

// DisconnectPlayer marks profileID temporarily disconnected with a 120s reconnect grace timer,
// halts their actor motion, and pauses the Arena if zero connected humans remain.
func (m *Manager) DisconnectPlayer(profileID int64) (string, bool) {
	m.mu.Lock()
	matchID := m.profileActive[profileID]
	if matchID == "" {
		m.mu.Unlock()
		return "", false
	}
	if solo := m.matches[matchID]; solo != nil {
		if solo.left || !solo.connected {
			m.mu.Unlock()
			return matchID, false
		}
		solo.connected = false
		now := m.clk.Now()
		solo.disconnectedAt = &now
		ar := solo.handle.Arena
		actorID := solo.actorID
		m.mu.Unlock()

		ar.Do(func(a *arena.Arena) {
			if actor, ok := a.Actor(actorID); ok {
				actor.StopPosition(a, a.Clock.NowMillis(), true)
			}
		})
		ar.SetPaused(true)
		return matchID, true
	}
	sh := m.sharedMatches[matchID]
	m.mu.Unlock()
	if sh == nil {
		return "", false
	}

	sh.mu.Lock()
	if sh.finished || sh.left[profileID] || !sh.connected[profileID] {
		sh.mu.Unlock()
		return matchID, false
	}
	sh.connected[profileID] = false
	sh.disconnectedAt[profileID] = m.clk.Now()
	actorID := sh.actors[profileID]
	anyConnected := false
	for pid, conn := range sh.connected {
		if conn && !sh.left[pid] {
			anyConnected = true
			break
		}
	}
	sh.mu.Unlock()

	var stopFrames [][]byte
	sh.Arena.Do(func(a *arena.Arena) {
		if actor, ok := a.Actor(actorID); ok {
			pos := actor.StopPosition(a, a.Clock.NowMillis(), true)
			stopPkt := arena.EncodeStopMove(sh.SceneID, uint32(actor.ID), int16(pos.X), int16(pos.Y))
			stopFrames = EncodePackets([]arena.Packet{stopPkt})
		}
	})
	if len(stopFrames) > 0 && m.sink != nil {
		for _, pid := range sh.connectedHumans() {
			m.sink(pid, sh.SceneID, stopFrames)
		}
	}
	if !anyConnected {
		sh.Arena.SetPaused(true)
	}
	return matchID, true
}

// ReconnectPlayer re-attaches profileID to their active match if within ReconnectGrace (120s),
// resumes the Arena if paused (shifting deadlines), and returns a complete scene/PK snapshot.
func (m *Manager) ReconnectPlayer(profileID int64) (ReconnectSnapshot, bool) {
	m.mu.Lock()
	matchID := m.profileActive[profileID]
	if matchID == "" {
		m.mu.Unlock()
		return ReconnectSnapshot{}, false
	}
	now := m.clk.Now()
	if solo := m.matches[matchID]; solo != nil {
		if solo.left || (solo.disconnectedAt != nil && !now.Before(solo.disconnectedAt.Add(m.reconnectGrace))) {
			m.mu.Unlock()
			return ReconnectSnapshot{}, false
		}
		solo.connected = true
		solo.disconnectedAt = nil
		ar := solo.handle.Arena
		pk := solo.pk
		sceneID := solo.handle.SceneID
		mapID := solo.mapID
		actorID := solo.actorID
		m.mu.Unlock()

		ar.SetPaused(false)
		var frames [][]byte
		ok := ar.Do(func(a *arena.Arena) {
			if viewer, exists := a.Actor(actorID); exists {
				pkts := modes.BuildEntrySnapshot(a, pk, viewer, a.Clock.NowMillis(), matchID, false, nil)
				pkts = arena.ForViewer(pkts, viewer)
				pkts = arena.PresentPackets(pkts, solo.skinFighters, a, viewer)
				frames = EncodePackets(pkts)
			}
		})
		if !ok || len(frames) == 0 {
			return ReconnectSnapshot{}, false
		}
		return ReconnectSnapshot{
			MatchID:  matchID,
			SceneID:  sceneID,
			MapID:    mapID,
			RoomType: 2,
			ActorID:  actorID,
			Frames:   frames,
		}, true
	}
	sh := m.sharedMatches[matchID]
	m.mu.Unlock()
	if sh == nil {
		return ReconnectSnapshot{}, false
	}

	sh.mu.Lock()
	if sh.finished || sh.left[profileID] {
		sh.mu.Unlock()
		return ReconnectSnapshot{}, false
	}
	if disAt, ok := sh.disconnectedAt[profileID]; ok && !now.Before(disAt.Add(m.reconnectGrace)) {
		sh.mu.Unlock()
		return ReconnectSnapshot{}, false
	}
	sh.connected[profileID] = true
	delete(sh.disconnectedAt, profileID)
	actorID := sh.actors[profileID]
	sh.mu.Unlock()

	if sh.Arena.IsPaused() {
		sh.Arena.SetPaused(false)
	}
	var frames [][]byte
	ok := sh.Arena.Do(func(a *arena.Arena) {
		if viewer, exists := a.Actor(actorID); exists {
			pkts := modes.BuildEntrySnapshotWithRuntime(a, sh.PK, sh.PKRuntime, viewer, a.Clock.NowMillis(), sh.MatchUUID, sh.Ranked, nil)
			pkts = arena.ForViewer(pkts, viewer)
			pkts = arena.PresentPackets(pkts, sh.skinFighters, a, viewer)
			frames = EncodePackets(pkts)
		}
	})
	if !ok || len(frames) == 0 {
		return ReconnectSnapshot{}, false
	}
	return ReconnectSnapshot{
		MatchID:  sh.MatchUUID,
		RoomID:   sh.RoomID,
		SceneID:  sh.SceneID,
		MapID:    sh.MapID,
		RoomType: sh.RoomType,
		Ranked:   sh.Ranked,
		ActorID:  actorID,
		Frames:   frames,
	}, true
}

// LeaveMatch cleanly removes profileID from their active match (processing forfeit or casual removal).
func (m *Manager) LeaveMatch(profileID int64, forfeit bool) (bool, error) {
	m.mu.Lock()
	matchID := m.profileActive[profileID]
	if matchID == "" {
		m.mu.Unlock()
		return false, nil
	}
	if solo := m.matches[matchID]; solo != nil {
		solo.left = true
		solo.connected = false
		delete(m.profileActive, profileID)
		ar := solo.handle.Arena
		m.mu.Unlock()

		ar.ForceFinish(0, true)
		<-solo.handle.Done()
		return true, nil
	}
	sh := m.sharedMatches[matchID]
	if sh != nil {
		delete(m.profileActive, profileID)
	}
	m.mu.Unlock()
	if sh == nil {
		return false, nil
	}

	sh.mu.Lock()
	if sh.left[profileID] {
		sh.mu.Unlock()
		return false, nil
	}
	sh.left[profileID] = true
	sh.connected[profileID] = false
	delete(sh.disconnectedAt, profileID)
	actorID := sh.actors[profileID]
	camp := sh.camps[profileID]
	finished := sh.finished
	remainingHumans := 0
	for pid := range sh.actors {
		if !sh.left[pid] {
			remainingHumans++
		}
	}
	sh.mu.Unlock()

	if !finished {
		if forfeit && sh.Ranked {
			winnerCamp := 3 - camp
			if winnerCamp != 1 && winnerCamp != 2 {
				winnerCamp = 1
			}
			sh.Arena.ForceFinish(winnerCamp, false)
			<-sh.Done()
			return true, nil
		}
		if remainingHumans == 0 {
			sh.Arena.ForceFinish(0, true)
			<-sh.Done()
			return true, nil
		}
		var removeFrames [][]byte
		sh.Arena.Do(func(a *arena.Arena) {
			if actor, ok := a.Actor(actorID); ok {
				actor.StopPosition(a, a.Clock.NowMillis(), true)
				actor.Generation++
				actor.InRoom = false
				pkt := arena.EncodeSceneUpdate(arena.SceneUpdate{
					Removed: []uint32{uint32(actor.ID)},
				})
				removeFrames = EncodePackets([]arena.Packet{pkt})
			}
		})
		if len(removeFrames) > 0 && m.sink != nil {
			for _, pid := range sh.connectedHumans() {
				m.sink(pid, sh.SceneID, removeFrames)
			}
		}
	}
	return true, nil
}

// SweepDisconnects expires solo and shared matches whose disconnected participants passed ReconnectGrace (120s).
func (m *Manager) SweepDisconnects(ctx context.Context) int {
	_ = ctx
	now := m.clk.Now()

	m.mu.RLock()
	var soloExpired []*managedMatch
	for _, solo := range m.matches {
		if !solo.left && !solo.connected && solo.disconnectedAt != nil &&
			!now.Before(solo.disconnectedAt.Add(m.reconnectGrace)) {
			soloExpired = append(soloExpired, solo)
		}
	}
	sharedList := make([]*SharedMatchHandle, 0, len(m.sharedMatches))
	for _, sh := range m.sharedMatches {
		sharedList = append(sharedList, sh)
	}
	m.mu.RUnlock()

	processed := 0
	for _, solo := range soloExpired {
		if left, _ := m.LeaveMatch(solo.handle.ProfileID, true); left {
			processed++
		}
	}

	for _, sh := range sharedList {
		sh.mu.Lock()
		if sh.finished {
			sh.mu.Unlock()
			continue
		}
		var nonLeft []int64
		var expired []int64
		anyConnected := false
		for pid := range sh.actors {
			if sh.left[pid] {
				continue
			}
			nonLeft = append(nonLeft, pid)
			if sh.connected[pid] {
				anyConnected = true
			} else if disAt, ok := sh.disconnectedAt[pid]; ok && !now.Before(disAt.Add(m.reconnectGrace)) {
				expired = append(expired, pid)
			}
		}
		allOfflineExpired := !anyConnected && len(nonLeft) > 0 && len(expired) == len(nonLeft)
		sh.mu.Unlock()

		if len(expired) == 0 {
			continue
		}
		if !anyConnected {
			// With nobody present, an earlier disconnect must not award another offline
			// participant a win; wait until every remaining human's grace expires, then abandon.
			if allOfflineExpired {
				m.mu.Lock()
				for _, pid := range nonLeft {
					if m.profileActive[pid] == sh.MatchUUID {
						delete(m.profileActive, pid)
					}
				}
				m.mu.Unlock()
				sh.Arena.ForceFinish(0, true)
				<-sh.Done()
				processed += len(expired)
			}
			continue
		}
		sort.SliceStable(expired, func(i, j int) bool { return expired[i] < expired[j] })
		for _, pid := range expired {
			if left, _ := m.LeaveMatch(pid, true); left {
				processed++
			}
		}
	}
	return processed
}

// ChatRecipients returns human profile IDs in the active match containing profileID.
// When sameCampOnly is true, only humans with the same camp as profileID are returned.
// For solo matches, returns ([]int64{profileID}, true).
// Returns (nil, false) if profileID is not in an active match.
func (m *Manager) ChatRecipients(profileID int64, sameCampOnly bool) ([]int64, bool) {
	m.mu.RLock()
	matchID, ok := m.profileActive[profileID]
	if !ok {
		m.mu.RUnlock()
		return nil, false
	}
	sh := m.sharedMatches[matchID]
	mm := m.matches[matchID]
	m.mu.RUnlock()

	if sh != nil {
		sh.mu.Lock()
		defer sh.mu.Unlock()
		if sh.left[profileID] {
			return nil, false
		}
		senderCamp, exists := sh.camps[profileID]
		if !exists {
			return nil, false
		}
		ids := make([]int64, 0, len(sh.camps))
		for pid, camp := range sh.camps {
			if sh.left[pid] {
				continue
			}
			if !sameCampOnly || camp == senderCamp {
				ids = append(ids, pid)
			}
		}
		return ids, true
	}
	if mm != nil && !mm.left {
		return []int64{profileID}, true
	}
	return nil, false
}
