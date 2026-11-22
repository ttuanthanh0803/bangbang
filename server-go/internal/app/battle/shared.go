package battle

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"sync"
	"time"

	"github.com/cockroachdb/apd/v3"

	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/bots"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/domain/modes"
	"github.com/bangbang/server-go/internal/domain/ranked"
	"github.com/bangbang/server-go/internal/domain/tanks"
)

// SharedHumanSpec defines one human participant starting in a shared Arena match.
type SharedHumanSpec struct {
	ProfileID    int64
	AcctID       uint32
	ActorID      int
	Name         string
	Camp         int
	TankID       int
	TankLevel    int
	TankStrength int
	Behavior     arena.TankBehavior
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
	Behavior       arena.TankBehavior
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

	req        SharedBattleRequest
	stop       func()
	commitDone chan struct{}

	mu             sync.Mutex
	actors         map[int64]int
	camps          map[int64]int
	connected      map[int64]bool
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
		pkts = modes.BuildEntrySnapshot(a, h.PK, viewer, a.Clock.NowMillis(), h.MatchUUID, h.Ranked, rr)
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
	bmap, err := geometry.LoadBattleMap(m.catalog, mapID)
	if err != nil {
		return nil, fmt.Errorf("load battle map %d: %w", mapID, err)
	}
	sceneID := req.SceneID
	if sceneID == 0 {
		sceneID = req.RoomID
	}
	if sceneID == 0 {
		sceneID = m.nextScene.Add(1)
	}
	killTarget := req.KillTarget
	if killTarget <= 0 {
		killTarget = modes.StandardPKTargetScore
	}
	maxDur := req.MaxDurationMS
	if maxDur <= 0 {
		maxDur = modes.DurationSeconds(mapID) * 1000
	}

	type actorBuild struct {
		cfg arena.TankActorConfig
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
		pos := bmap.Spawn(c, campIdx[c], false)
		campIdx[c]++
		beh := h.Behavior
		if beh == nil {
			beh = tanks.NewBehavior(tankID, m.catalog)
		}
		builds = append(builds, actorBuild{cfg: arena.TankActorConfig{
			ID:           h.ActorID,
			AcctID:       h.AcctID,
			Name:         h.Name,
			TankID:       tankID,
			TankLevel:    lvl,
			TankStrength: h.TankStrength,
			Camp:         c,
			Human:        true,
			Position:     pos,
			Stats:        stats,
			Behavior:     beh,
		}})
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
		pos := bmap.Spawn(c, campIdx[c], false)
		campIdx[c]++
		beh := b.Behavior
		if beh == nil {
			beh = tanks.NewBehavior(tankID, m.catalog)
		}
		builds = append(builds, actorBuild{cfg: arena.TankActorConfig{
			ID:           b.ActorID,
			AcctID:       b.AcctID,
			Name:         b.Name,
			TankID:       tankID,
			TankLevel:    lvl,
			TankStrength: b.TankStrength,
			Camp:         c,
			Human:        false,
			Position:     pos,
			Stats:        stats,
			Behavior:     beh,
		}})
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
		commitDone:     make(chan struct{}),
		actors:         make(map[int64]int, len(req.Humans)),
		camps:          make(map[int64]int, len(req.Humans)),
		connected:      make(map[int64]bool, len(req.Humans)),
		left:           make(map[int64]bool, len(req.Humans)),
		disconnectedAt: make(map[int64]time.Time),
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
	ar, err := arena.NewArena(arena.ArenaConfig{
		MatchID:       req.MatchUUID,
		SceneID:       sceneID,
		Mode:          mode,
		MapID:         mapID,
		Map:           bmap,
		Catalog:       m.catalog,
		Clock:         m.clk,
		KillTarget:    killTarget,
		MaxDurationMS: maxDur,
		TickInterval:  req.TickInterval,
		OnPackets: func(sid uint32, pkts []arena.Packet) {
			if m.sink == nil || len(pkts) == 0 {
				return
			}
			frames := EncodePackets(pkts)
			targets := sh.connectedHumans()
			for _, pid := range targets {
				m.sink(pid, sid, frames)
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
	for _, b := range builds {
		ar.AddActor(arena.NewTankActor(b.cfg), nowMS)
	}
	sh.Arena = ar
	sh.PK = modes.NewPKState(ar, nowMS)
	ar.SetHPHook(func(a *arena.Arena, target *arena.TankActor, beforeHP *apd.Decimal, src *arena.TankActor, ts int64) {
		creditID, creditGen := target.ID, target.Generation
		if src != nil {
			creditID, creditGen = src.ID, src.Generation
		}
		sh.PK.RecordHP(a, target, beforeHP, creditID, creditGen, ts)
	})
	ar.SetDeathHook(func(a *arena.Arena, victim, killer *arena.TankActor, ts int64) {
		for _, p := range sh.PK.OnDeath(a, victim, killer, 0, false, ts) {
			a.EmitPacket(p)
		}
	})
	if req.EnableBotAI && len(req.Bots) > 0 {
		ctrl := bots.NewController(ar, bots.PolicyLegacy, req.BotAICamps)
		ar.SetTickHook(ctrl.Tick)
	}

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
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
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

	var settled *SharedMatchOutcome
	var settleErr error
	var rankResults map[uint32]modes.RankDeltaInfo

	if !res.Abandoned && !res.Panicked && !sh.req.SkipDBCommit && m.pool != nil {
		commitCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()

		statByActor := make(map[int]arena.ActorMatchStat, len(res.ActorStats))
		for _, st := range res.ActorStats {
			statByActor[st.ActorID] = st
		}

		participants := make([]SharedParticipant, 0, len(sh.req.Humans)+len(sh.req.Bots))
		for _, h := range sh.req.Humans {
			st := statByActor[h.ActorID]
			reward := m.rewardPolicy(res, arena.ActorMatchStat{
				ProfileID: h.ProfileID,
				ActorID:   h.ActorID,
				Camp:      h.Camp,
				TankID:    h.TankID,
				Kills:     st.Kills,
				Deaths:    st.Deaths,
				Assists:   st.Assists,
				Won:       res.WinnerCamp != 0 && h.Camp == res.WinnerCamp,
			})
			participants = append(participants, SharedParticipant{
				ProfileID:    h.ProfileID,
				AcctID:       h.AcctID,
				Name:         h.Name,
				Camp:         h.Camp,
				TankID:       h.TankID,
				Bot:          false,
				Kills:        st.Kills,
				Deaths:       st.Deaths,
				Assists:      st.Assists,
				SilverReward: reward.Silver,
				GoldReward:   reward.Gold,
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
			WinnerCamp:   res.WinnerCamp,
			ElapsedSec:   elapsedSec,
			EndedMS:      m.clk.NowMillis(),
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
		}
		sh.commitMu.Unlock()
	}

	if settleErr != nil && m.onCommitErr != nil {
		m.onCommitErr(sh.MatchUUID, settleErr)
	}

	if !res.Abandoned && m.sink != nil {
		sh.PK.Winner = res.WinnerCamp
		settlePkt := sh.PK.Finish(sh.Arena, sh.MatchUUID, sh.Ranked, rankResults, m.clk.NowMillis())
		baseFrames := EncodePackets([]arena.Packet{settlePkt})
		targets := sh.connectedHumans()
		for _, pid := range targets {
			m.sink(pid, sh.SceneID, baseFrames)
			if settled != nil {
				if hu, ok := settled.HumanUpdates[pid]; ok && sh.Ranked {
					rPkts := ranked.EncodeRankUpdatePackets(hu.NewRating, hu.Section.ID)
					m.sink(pid, sh.SceneID, EncodePackets(rPkts))
				}
			}
		}
	}

	if m.onSharedFinish != nil {
		m.onSharedFinish(sh.RoomID, res, settled)
	}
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
		m.mu.RUnlock()
		return solo.handle.Arena.SubmitInput(arena.InputCommand{
			ActorID: solo.actorID,
			MsgID:   msgID,
			Payload: payload,
		})
	}
	sh := m.sharedMatches[matchID]
	m.mu.RUnlock()
	if sh == nil {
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
			pkts := modes.BuildEntrySnapshot(a, sh.PK, viewer, a.Clock.NowMillis(), sh.MatchUUID, sh.Ranked, nil)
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
			continue
		}
		sort.Slice(expired, func(i, j int) bool { return expired[i] < expired[j] })
		for _, pid := range expired {
			if left, _ := m.LeaveMatch(pid, true); left {
				processed++
			}
		}
	}
	return processed
}
