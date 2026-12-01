package rooms

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"math/big"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/domain/bots"
	"github.com/bangbang/server-go/internal/domain/ranked"
	"github.com/bangbang/server-go/internal/gamedata"
)

// HubConfig injects clock, timers, code generation, and barrier completion hook into Hub.
type HubConfig struct {
	Clock          clock.Clock
	CodeFactory    func() int
	RankWait       time.Duration
	PvPWait        time.Duration
	SelectTimeout  time.Duration
	LoadingTimeout time.Duration
	ReconnectGrace time.Duration
	InviteTTL      time.Duration
	ReservationTTL time.Duration
	OnBarrierOpen  func(roomID uint32, res BarrierResult)
}

type peerRecord struct {
	profileID      int64
	generation     string
	public         PeerPublic
	profile        PeerProfile
	primaryProfile PeerProfile
	connected      bool
	sequence       int64
	events         []PeerEvent
	needsResync    bool
	reqOrder       []string
	requests       map[string]cachedCommandReply
}

type cachedCommandReply struct {
	digest string
	ok     bool
	err    *RoomError
}

type seatRecord struct {
	kind           SeatKind
	slot           int
	camp           int
	accountID      int64
	public         PeerPublic
	profile        PeerProfile
	bot            BotSpec
	ready          bool
	connected      bool
	ephemeralGuest bool
	ephemeralBot   bool
	joined         time.Time
	disconnectedAt *time.Time
	graceReported  bool
}

type roomRecord struct {
	roomID            uint32
	code              string
	ownerID           int64
	revision          int
	phase             Phase
	ranked            bool
	config            RoomConfig
	seats             [10]*seatRecord
	observers         []*seatRecord
	maxObservers      int
	locked            map[int64]bool
	selectionDeadline time.Time
	selectionID       string
	loadingStartedAt  time.Time
	runtimeIDs        map[int64]int
	sceneID           uint32
	matchUUID         string
	loadedProgress    map[int64]int
	readyHumans       map[int64]bool
	barrierOpened     bool
}

type inviteRecord struct {
	inviteID     string
	roomID       uint32
	code         string
	fromID       int64
	fromName     string
	toID         int64
	toGeneration string
	camp         int
	expiresAt    time.Time
	expiresAtMS  int64
}

type queueEntry struct {
	profileID  int64
	generation string
	queuedAt   time.Time
}

type rankReservationRecord struct {
	reservationID string
	accountIDs    []int64
	coordinatorID int64
	entries       []queueEntry
	createdAt     time.Time
}

type pvpQueueEntry struct {
	key        string
	roomID     uint32
	memberIDs  []int64
	memberGens map[int64]string
	modeMask   uint32
	queuedAt   time.Time
}

type pvpReservationRecord struct {
	reservationID string
	entries       []pvpQueueEntry
	team1IDs      []int64
	team2IDs      []int64
	hostRoomID    uint32
	coordinatorID int64
	modeMask      uint32
	createdAt     time.Time
}

// SweepAction summarizes background deadline transitions triggered by Hub.Sweep.
type SweepAction struct {
	Kind      string
	RoomID    uint32
	AccountID int64
	Barrier   *BarrierResult
}

// Hub is the process-local authoritative coordinator for multiplayer rooms, invitations,
// matchmaking queues, prebattle selection, and loading barriers.
type Hub struct {
	mu             sync.Mutex
	clk            clock.Clock
	codeFactory    func() int
	rankWait       time.Duration
	pvpWait        time.Duration
	selectTimeout  time.Duration
	loadingTimeout time.Duration
	reconnectGrace time.Duration
	inviteTTL      time.Duration
	reservationTTL time.Duration
	onBarrierOpen  func(roomID uint32, res BarrierResult)

	peers           map[int64]*peerRecord
	dirtyPeers      map[int64]struct{}
	rooms           map[uint32]*roomRecord
	membership      map[int64]uint32
	invites         map[string]*inviteRecord
	queue           map[int64]*queueEntry
	reservations    map[string]*rankReservationRecord
	reserved        map[int64]string
	pvpQueue        map[string]*pvpQueueEntry
	pvpQueueByPeer  map[int64]string
	pvpReservations map[string]*pvpReservationRecord
	pvpReserved     map[int64]string
	sequence        int64
	nextBotID       int64
}

// NewHub constructs an initialized Hub with explicit defaults.
func NewHub(cfg HubConfig) *Hub {
	clk := cfg.Clock
	if clk == nil {
		clk = clock.NewReal()
	}
	cf := cfg.CodeFactory
	if cf == nil {
		cf = defaultRoomCode
	}
	rw := cfg.RankWait
	if rw <= 0 {
		rw = DefaultRankWait
	}
	pw := cfg.PvPWait
	if pw <= 0 {
		pw = DefaultPvPWait
	}
	st := cfg.SelectTimeout
	if st <= 0 {
		st = DefaultSelectTimeout
	}
	lt := cfg.LoadingTimeout
	if lt <= 0 {
		lt = DefaultLoadingTimeout
	}
	rg := cfg.ReconnectGrace
	if rg <= 0 {
		rg = DefaultReconnectGrace
	}
	it := cfg.InviteTTL
	if it <= 0 {
		it = DefaultInviteTTL
	}
	rt := cfg.ReservationTTL
	if rt <= 0 {
		rt = DefaultReservationTTL
	}
	return &Hub{
		clk:             clk,
		codeFactory:     cf,
		rankWait:        rw,
		pvpWait:         pw,
		selectTimeout:   st,
		loadingTimeout:  lt,
		reconnectGrace:  rg,
		inviteTTL:       it,
		reservationTTL:  rt,
		onBarrierOpen:   cfg.OnBarrierOpen,
		peers:           make(map[int64]*peerRecord),
		dirtyPeers:      make(map[int64]struct{}),
		rooms:           make(map[uint32]*roomRecord),
		membership:      make(map[int64]uint32),
		invites:         make(map[string]*inviteRecord),
		queue:           make(map[int64]*queueEntry),
		reservations:    make(map[string]*rankReservationRecord),
		reserved:        make(map[int64]string),
		pvpQueue:        make(map[string]*pvpQueueEntry),
		pvpQueueByPeer:  make(map[int64]string),
		pvpReservations: make(map[string]*pvpReservationRecord),
		pvpReserved:     make(map[int64]string),
		nextBotID:       1900000000,
	}
}

// SetOnBarrierOpen configures or replaces the callback fired outside Hub mutex once a loading barrier opens.
func (h *Hub) SetOnBarrierOpen(cb func(roomID uint32, res BarrierResult)) {
	h.mu.Lock()
	h.onBarrierOpen = cb
	h.mu.Unlock()
}

// Register creates or reconnects an authenticated peer session on the Hub and returns its session generation token.
func (h *Hub) Register(profile PeerProfile) (string, error) {
	if profile.ProfileID <= 0 {
		return "", newRoomError("invalid_profile", "Nhân vật không hợp lệ.")
	}
	h.mu.Lock()
	defer h.mu.Unlock()

	if old := h.peers[profile.ProfileID]; old != nil && old.connected {
		return "", newRoomError("already_online", "Nhân vật đang mở trong phiên khác.")
	}
	gen := randomHex(12)
	h.sequence++
	if profile.Status == "" {
		profile.Status = "lobby"
	}
	peer := &peerRecord{
		profileID:      profile.ProfileID,
		generation:     gen,
		public:         profile.Public(),
		profile:        profile.Clone(),
		primaryProfile: profile.Clone(),
		connected:      true,
		sequence:       h.sequence,
		requests:       make(map[string]cachedCommandReply),
	}
	h.peers[profile.ProfileID] = peer

	if roomID, ok := h.membership[profile.ProfileID]; ok {
		if room := h.rooms[roomID]; room != nil {
			now := h.clk.Now()
			for _, s := range humanSeats(room) {
				if s.accountID == profile.ProfileID {
					s.connected = true
					s.disconnectedAt = nil
					s.graceReported = false
					if room.phase == PhaseWaiting {
						s.public = peer.public
						s.profile = peer.profile.Clone()
					} else {
						// Preserve match-selected tank on reconnect during Selecting/Loading/Battle.
						peer.profile.TankID = s.profile.TankID
						peer.profile.TankLevel = s.profile.TankLevel
						peer.profile.TankStrength = s.profile.TankStrength
						peer.profile.ExternalID = s.profile.ExternalID
						peer.profile.HaloID = s.profile.HaloID
						peer.profile.SkinFrameType = s.profile.SkinFrameType
						peer.profile.MatchTankUUID = s.profile.MatchTankUUID
						peer.public = peer.profile.Public()
						s.public = peer.public
						s.profile = peer.profile.Clone()
					}
				} else if !s.connected && s.graceReported && s.disconnectedAt != nil && !now.Before(s.disconnectedAt.Add(h.reconnectGrace)) {
					// Re-enable Sweep emission for any offline peer whose grace was skipped while all humans were disconnected.
					s.graceReported = false
				}
			}
			h.broadcastRoomLocked(room, PeerEvent{
				Kind:      "peer_reconnected",
				RoomID:    room.roomID,
				AccountID: profile.ProfileID,
			})
			h.changedLocked(room, "reconnected", profile.ProfileID, false)
		}
	}
	return gen, nil
}

// UpdatePeer refreshes a connected peer's public/profile metadata while connected.
func (h *Hub) UpdatePeer(profileID int64, generation string, prof PeerProfile) error {
	h.mu.Lock()
	defer h.mu.Unlock()

	peer, err := h.requirePeerLocked(profileID, generation, true)
	if err != nil {
		return err
	}
	if prof.Status == "" {
		prof.Status = "lobby"
	}
	oldPublic := peer.public
	peer.primaryProfile = prof.Clone()

	roomID, inRoom := h.membership[profileID]
	var room *roomRecord
	if inRoom {
		room = h.rooms[roomID]
	}
	if room == nil || room.phase == PhaseWaiting {
		peer.profile = prof.Clone()
		peer.public = prof.Public()
		if room != nil {
			changed := oldPublic != peer.public
			for _, s := range humanSeats(room) {
				if s.accountID == profileID {
					s.public = peer.public
					s.profile = peer.profile.Clone()
					break
				}
			}
			if changed {
				h.changedLocked(room, "member_changed", profileID, false)
			}
		}
	} else {
		// Preserve active match tank selection/UUID while refreshing non-tank metadata (ELO, BoosterAttack, Name, etc.).
		updated := prof.Clone()
		updated.TankID = peer.profile.TankID
		updated.TankLevel = peer.profile.TankLevel
		updated.TankStrength = peer.profile.TankStrength
		updated.ExternalID = peer.profile.ExternalID
		updated.HaloID = peer.profile.HaloID
		updated.SkinFrameType = peer.profile.SkinFrameType
		updated.MatchTankUUID = peer.profile.MatchTankUUID
		peer.profile = updated
		peer.public = updated.Public()
	}
	return nil
}

// UpdateWaitingPlayer commits an owned garage/loadout update inside PhaseWaiting and resets readiness.
func (h *Hub) UpdateWaitingPlayer(profileID int64, generation string, prof PeerProfile) (RoomView, error) {
	h.mu.Lock()
	defer h.mu.Unlock()

	peer, err := h.requirePeerLocked(profileID, generation, true)
	if err != nil {
		return RoomView{}, err
	}
	room, err := h.requireRoomForLocked(profileID)
	if err != nil {
		return RoomView{}, err
	}
	if err := requireWaitingLocked(room, true); err != nil {
		return RoomView{}, err
	}
	if prof.Status == "" {
		prof.Status = peer.profile.Status
	}
	oldPublic := peer.public
	peer.profile = prof.Clone()
	peer.primaryProfile = prof.Clone()
	peer.public = prof.Public()
	for _, s := range humanSeats(room) {
		if s.accountID == profileID {
			s.public = peer.public
			s.profile = peer.profile.Clone()
			break
		}
	}
	if oldPublic != peer.public {
		h.changedLocked(room, "member_changed", profileID, true)
	}
	return h.publicRoomLocked(room), nil
}

// Unregister disconnects a peer session; waiting rooms drop the player, while active selection/battle preserve grace.
func (h *Hub) Unregister(profileID int64, generation string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()

	peer := h.peers[profileID]
	if peer == nil || peer.generation != generation || !peer.connected {
		return false
	}
	peer.connected = false
	h.cancelRankLocked(profileID)
	h.cancelPvPLocked(profileID, true)

	if roomID, ok := h.membership[profileID]; ok {
		if room := h.rooms[roomID]; room != nil {
			if room.phase == PhaseWaiting {
				h.leaveWaitingLocked(profileID, room, "disconnected")
			} else {
				now := h.clk.Now()
				for _, s := range humanSeats(room) {
					if s.accountID == profileID {
						s.connected = false
						t := now
						s.disconnectedAt = &t
						s.graceReported = false
						break
					}
				}
				h.broadcastRoomLocked(room, PeerEvent{
					Kind:      "peer_disconnected",
					RoomID:    room.roomID,
					AccountID: profileID,
				})
				h.changedLocked(room, "disconnected", profileID, false)
			}
		}
	}

	for id, inv := range h.invites {
		if inv.fromID == profileID || inv.toID == profileID {
			delete(h.invites, id)
			h.emitLocked(inv.toID, PeerEvent{Kind: "invitation_changed"})
		}
	}
	h.maybeCollectPeerLocked(profileID)
	return true
}

// Create creates a new casual shared room owned by profileID and populates optional bot specs.
func (h *Hub) Create(profileID int64, generation string, cfg RoomConfig, botList []BotSpec) (RoomView, error) {
	h.mu.Lock()
	defer h.mu.Unlock()

	peer, err := h.requirePeerLocked(profileID, generation, true)
	if err != nil {
		return RoomView{}, err
	}
	if !h.availableLocked(peer) {
		return RoomView{}, newRoomError("player_busy", "Hãy rời phòng hoặc hàng chờ hiện tại trước.")
	}
	return h.createLocked(peer, cfg, botList)
}

func (h *Hub) createLocked(peer *peerRecord, cfg RoomConfig, botList []BotSpec) (RoomView, error) {
	room, err := h.newRoomLocked(cfg, false)
	if err != nil {
		return RoomView{}, err
	}
	camp := cfg.Camp
	if camp == 0 {
		camp = 1
	}
	if camp != 1 && camp != 2 {
		return RoomView{}, newRoomError("invalid_camp", "Phe chủ phòng không hợp lệ.")
	}
	slot := 0
	if camp == 2 {
		slot = 5
	}
	room.ownerID = peer.profileID
	room.seats[slot] = h.newHumanSeatLocked(peer, slot, true)
	if err := h.fillBotsLocked(room, botList); err != nil {
		return RoomView{}, err
	}
	h.rooms[room.roomID] = room
	h.membership[peer.profileID] = room.roomID
	h.changedLocked(room, "created", peer.profileID, false)
	return h.publicRoomLocked(room), nil
}

// Join places profileID into an existing waiting casual room identified by its 6-digit code.
func (h *Hub) Join(profileID int64, generation, code string, camp *int) (RoomView, error) {
	h.mu.Lock()
	defer h.mu.Unlock()

	peer, err := h.requirePeerLocked(profileID, generation, true)
	if err != nil {
		return RoomView{}, err
	}
	return h.joinLocked(peer, code, camp)
}

func (h *Hub) joinLocked(peer *peerRecord, code string, camp *int) (RoomView, error) {
	if !h.availableLocked(peer) {
		return RoomView{}, newRoomError("player_busy", "Bạn đang ở trong phòng, trận hoặc hàng chờ.")
	}
	if !codeRegexp.MatchString(code) {
		return RoomView{}, newRoomError("invalid_code", "Mã phòng phải gồm 6 chữ số.")
	}
	rid64, _ := strconv.ParseUint(code, 10, 32)
	room := h.rooms[uint32(rid64)]
	if room == nil || room.ranked || room.config.EphemeralMatch {
		return RoomView{}, newRoomError("room_missing", "Không tìm thấy phòng chơi thường này.")
	}
	if h.isRoomInPvPQueueLocked(room.roomID) {
		return RoomView{}, newRoomError("room_matching", "Phòng đang ghép trận ngẫu nhiên.")
	}
	if err := requireWaitingLocked(room, true); err != nil {
		return RoomView{}, err
	}
	slot, err := h.joinSlotLocked(room, camp)
	if err != nil {
		return RoomView{}, err
	}
	room.seats[slot] = h.newHumanSeatLocked(peer, slot, false)
	h.membership[peer.profileID] = room.roomID
	h.changedLocked(room, "joined", peer.profileID, true)
	return h.publicRoomLocked(room), nil
}

// Leave removes a player from a waiting room (closing waiting ranked rooms cleanly).
func (h *Hub) Leave(profileID int64, generation string) error {
	h.mu.Lock()
	defer h.mu.Unlock()

	if _, err := h.requirePeerLocked(profileID, generation, true); err != nil {
		return err
	}
	room, err := h.requireRoomForLocked(profileID)
	if err != nil {
		return err
	}
	if err := requireWaitingLocked(room, false); err != nil {
		return err
	}
	h.leaveWaitingLocked(profileID, room, "left")
	return nil
}

// Detach removes profileID from any phase (dissolving prebattle selection or ranked pre-battle).
func (h *Hub) Detach(profileID int64, generation, reason string) *RoomView {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.detachLocked(profileID, generation, reason, false)
}

// DetachIfDisconnected removes profileID only if their room seat is still disconnected,
// preventing a race between Sweep() grace-expiry and a concurrent WS reconnect.
func (h *Hub) DetachIfDisconnected(profileID int64, reason string) *RoomView {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.detachLocked(profileID, "", reason, true)
}

func (h *Hub) detachLocked(profileID int64, generation, reason string, onlyIfDisconnected bool) *RoomView {
	if _, err := h.requirePeerLocked(profileID, generation, false); err != nil {
		return nil
	}
	roomID, ok := h.membership[profileID]
	if !ok {
		return nil
	}
	room := h.rooms[roomID]
	if room == nil {
		delete(h.membership, profileID)
		return nil
	}
	if onlyIfDisconnected {
		stillDisconnected := false
		for _, s := range humanSeats(room) {
			if s.accountID == profileID {
				stillDisconnected = !s.connected
				break
			}
		}
		if !stillDisconnected {
			return nil
		}
	}
	if reason == "" {
		reason = "left"
	}
	if (room.ranked || room.config.EphemeralMatch) && (room.phase == PhaseWaiting || room.phase == PhaseSelecting) {
		h.closeRoomLocked(roomID, "rank_"+string(room.phase)+"_cancelled")
		return nil
	}
	if room.phase == PhaseSelecting {
		room.phase = PhaseWaiting
		room.selectionDeadline = time.Time{}
		room.selectionID = ""
		room.locked = make(map[int64]bool)
		room.runtimeIDs = nil
		for _, s := range humanSeats(room) {
			if s.ephemeralGuest && s.accountID != profileID {
				h.emitLocked(s.accountID, PeerEvent{
					Kind:      "selection_cancelled",
					RoomID:    room.roomID,
					AccountID: profileID,
					Reason:    reason,
				})
				h.detachEphemeralSeatLocked(s, room)
				continue
			}
			h.restorePeerPrimaryLocked(s.accountID)
		}
		h.restoreRoomAfterMatchLocked(room)
		h.broadcastRoomLocked(room, PeerEvent{
			Kind:      "selection_cancelled",
			RoomID:    room.roomID,
			AccountID: profileID,
			Reason:    reason,
		})
	}
	h.leaveLocked(profileID, room, reason, profileID)
	h.maybeCollectPeerLocked(profileID)
	if h.rooms[roomID] == nil {
		return nil
	}
	v := h.publicRoomLocked(h.rooms[roomID])
	return &v
}

// CloseRoom forcibly closes a room and clears membership/invites.
func (h *Hub) CloseRoom(roomID uint32, reason string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.closeRoomLocked(roomID, reason)
}

func (h *Hub) closeRoomLocked(roomID uint32, reason string) bool {
	room := h.rooms[roomID]
	if room == nil {
		return false
	}
	if reason == "" {
		reason = "closed"
	}
	if room.phase == PhaseSelecting {
		h.broadcastRoomLocked(room, PeerEvent{Kind: "selection_cancelled", RoomID: roomID, Reason: reason})
	}
	h.broadcastRoomLocked(room, PeerEvent{Kind: "room_left", RoomID: roomID, Reason: reason, AccountID: 0})
	h.deleteRoomLocked(room)
	return true
}

// ListRooms returns sorted waiting casual rooms visible in the hall browser.
func (h *Hub) ListRooms() []RoomView {
	h.mu.Lock()
	defer h.mu.Unlock()

	ids := make([]uint32, 0, len(h.rooms))
	for id, r := range h.rooms {
		if r.phase == PhaseWaiting && !r.ranked && !r.config.EphemeralMatch && !h.isRoomInPvPQueueLocked(id) {
			ids = append(ids, id)
		}
	}
	sort.SliceStable(ids, func(i, j int) bool { return ids[i] < ids[j] })
	out := make([]RoomView, 0, len(ids))
	for _, id := range ids {
		out = append(out, h.publicRoomLocked(h.rooms[id]))
	}
	return out
}

// RoomData returns an authoritative deep snapshot of roomID if present.
func (h *Hub) RoomData(roomID uint32) (RoomData, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	r := h.rooms[roomID]
	if r == nil {
		return RoomData{}, false
	}
	return h.roomDataLocked(r), true
}

// RoomViewByCode returns the public RoomView for a room identified by its 6-digit code.
func (h *Hub) RoomViewByCode(code string) (RoomView, bool) {
	if !codeRegexp.MatchString(code) {
		return RoomView{}, false
	}
	rid64, _ := strconv.ParseUint(code, 10, 32)
	h.mu.Lock()
	defer h.mu.Unlock()
	r := h.rooms[uint32(rid64)]
	if r == nil {
		return RoomView{}, false
	}
	return h.publicRoomLocked(r), true
}

// RoomFor returns the room containing profileID if any.
func (h *Hub) RoomFor(profileID int64) (RoomData, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	rid, ok := h.membership[profileID]
	if !ok {
		return RoomData{}, false
	}
	r := h.rooms[rid]
	if r == nil {
		return RoomData{}, false
	}
	return h.roomDataLocked(r), true
}

// Snapshot builds a rooms-v1 snapshot reply for profileID.
func (h *Hub) Snapshot(profileID int64, generation, requestID, action string) (RoomsV1Reply, error) {
	h.mu.Lock()
	defer h.mu.Unlock()

	h.sweepLocked(false)
	peer, err := h.requirePeerLocked(profileID, generation, true)
	if err != nil {
		return RoomsV1Reply{}, err
	}
	return h.snapshotLocked(peer, requestID, action, true, nil), nil
}

// DrainEvents drains up to limit queued PeerEvents for profileID.
func (h *Hub) DrainEvents(profileID int64, generation string, limit int) ([]PeerEvent, error) {
	h.mu.Lock()
	defer h.mu.Unlock()

	peer, err := h.requirePeerLocked(profileID, generation, false)
	if err != nil {
		return nil, err
	}
	var out []PeerEvent
	if peer.needsResync {
		out = append(out, PeerEvent{Kind: "resync_required"})
		peer.needsResync = false
	}
	if limit <= 0 || limit > MaxPeerEvents {
		limit = MaxPeerEvents
	}
	if len(peer.events) > 0 {
		n := limit
		if len(peer.events) < n {
			n = len(peer.events)
		}
		out = append(out, peer.events[:n]...)
		peer.events = append([]PeerEvent(nil), peer.events[n:]...)
	}
	return out, nil
}

// PeerEventBatch holds drained events for one dirty peer.
type PeerEventBatch struct {
	ProfileID  int64
	Generation string
	Events     []PeerEvent
}

// DrainDirtyEvents drains queued events only for peers marked dirty by emitLocked, in deterministic PID order.
func (h *Hub) DrainDirtyEvents(limit int) []PeerEventBatch {
	h.mu.Lock()
	defer h.mu.Unlock()

	if len(h.dirtyPeers) == 0 {
		return nil
	}
	if limit <= 0 || limit > MaxPeerEvents {
		limit = MaxPeerEvents
	}
	pids := make([]int64, 0, len(h.dirtyPeers))
	for pid := range h.dirtyPeers {
		pids = append(pids, pid)
	}
	clear(h.dirtyPeers)
	sort.Slice(pids, func(i, j int) bool { return pids[i] < pids[j] })

	batches := make([]PeerEventBatch, 0, len(pids))
	for _, pid := range pids {
		peer := h.peers[pid]
		if peer == nil {
			continue
		}
		var out []PeerEvent
		if peer.needsResync {
			out = append(out, PeerEvent{Kind: "resync_required"})
			peer.needsResync = false
		}
		if len(peer.events) > 0 {
			n := limit
			if len(peer.events) < n {
				n = len(peer.events)
			}
			out = append(out, peer.events[:n]...)
			peer.events = append([]PeerEvent(nil), peer.events[n:]...)
			if len(peer.events) > 0 {
				h.dirtyPeers[pid] = struct{}{}
			}
		}
		if len(out) > 0 {
			batches = append(batches, PeerEventBatch{
				ProfileID:  pid,
				Generation: peer.generation,
				Events:     out,
			})
		}
	}
	return batches
}

// PeerCount returns the number of peer records currently held in memory (connected or in grace).
func (h *Hub) PeerCount() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.peers)
}

// Command executes one validated RoomsV1Request atomically with per-peer request_id idempotency.
func (h *Hub) Command(
	profileID int64,
	generation string,
	req RoomsV1Request,
	createCfg *RoomConfig,
	createBots []BotSpec,
	addBotSpec *BotSpec,
) (RoomsV1Reply, error) {
	h.mu.Lock()
	defer h.mu.Unlock()

	h.sweepLocked(false)
	peer, err := h.requirePeerLocked(profileID, generation, true)
	if err != nil {
		return RoomsV1Reply{}, err
	}

	if prev, seen := peer.requests[req.RequestID]; seen {
		if prev.digest != req.Digest {
			return h.snapshotLocked(
				peer,
				req.RequestID,
				req.Action,
				false,
				newRoomError("request_id_reused", "Mã yêu cầu đã dùng cho thao tác khác."),
			), nil
		}
		return h.snapshotLocked(peer, req.RequestID, req.Action, prev.ok, prev.err), nil
	}

	var cmdErr *RoomError
	execErr := func() error {
		switch req.Action {
		case "status", "subscribe", "online":
			return nil
		case "create":
			cfg := RoomConfig{Name: "Phòng chơi cùng", MapID: 19, Mode: 3, RoomType: 2, Camp: 1}
			if createCfg != nil {
				cfg = *createCfg
			}
			_, err := h.createLocked(peer, cfg, createBots)
			return err
		case "join":
			_, err := h.joinLocked(peer, req.Code, req.Camp)
			return err
		case "leave", "ready", "team", "kick", "remove_bot", "add_bot", "bot_policy":
			return h.roomActionLocked(profileID, req, addBotSpec)
		case "invite":
			return h.inviteLocked(profileID, req)
		case "accept", "decline":
			return h.invitationActionLocked(profileID, generation, req)
		case "rank_queue":
			return h.enqueueRankLocked(profileID, generation)
		case "rank_cancel":
			h.cancelRankLocked(profileID)
			return nil
		default:
			return newRoomError("invalid_action", "Thao tác không được hỗ trợ.")
		}
	}()
	if execErr != nil {
		if re, ok := execErr.(*RoomError); ok {
			cmdErr = re
		} else {
			return RoomsV1Reply{}, execErr
		}
	}

	reply := h.snapshotLocked(peer, req.RequestID, req.Action, cmdErr == nil, cmdErr)
	peer.requests[req.RequestID] = cachedCommandReply{
		digest: req.Digest,
		ok:     reply.OK,
		err:    cmdErr,
	}
	peer.reqOrder = append(peer.reqOrder, req.RequestID)
	for len(peer.reqOrder) > RequestCacheSize {
		evict := peer.reqOrder[0]
		peer.reqOrder = peer.reqOrder[1:]
		delete(peer.requests, evict)
	}
	return reply, nil
}

// EnqueueRank enters a connected, free peer into the FIFO ranked matchmaking queue.
func (h *Hub) EnqueueRank(profileID int64, generation string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, err := h.requirePeerLocked(profileID, generation, true); err != nil {
		return err
	}
	return h.enqueueRankLocked(profileID, generation)
}

func (h *Hub) enqueueRankLocked(profileID int64, generation string) error {
	peer := h.peers[profileID]
	if h.queue[profileID] != nil || h.reserved[profileID] != "" {
		return nil
	}
	if !h.availableLocked(peer) {
		return newRoomError("player_busy", "Hãy rời phòng hoặc trận hiện tại trước khi tìm rank.")
	}
	h.queue[profileID] = &queueEntry{
		profileID:  profileID,
		generation: generation,
		queuedAt:   h.clk.Now(),
	}
	h.emitLocked(profileID, PeerEvent{Kind: "queue_changed"})
	return nil
}

// CancelRank removes a peer from queue or cancels their pending rank reservation (re-queueing partner).
func (h *Hub) CancelRank(profileID int64, generation string) (bool, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, err := h.requirePeerLocked(profileID, generation, true); err != nil {
		return false, err
	}
	return h.cancelRankLocked(profileID), nil
}

func (h *Hub) cancelRankLocked(profileID int64) bool {
	changed := false
	if _, ok := h.queue[profileID]; ok {
		delete(h.queue, profileID)
		changed = true
	}
	if resID, ok := h.reserved[profileID]; ok {
		delete(h.reserved, profileID)
		if res := h.reservations[resID]; res != nil {
			delete(h.reservations, resID)
			for _, item := range res.entries {
				delete(h.reserved, item.profileID)
				if item.profileID != profileID {
					if peer := h.peers[item.profileID]; peer != nil && peer.connected && peer.generation == item.generation {
						cp := item
						h.queue[item.profileID] = &cp
						h.emitLocked(item.profileID, PeerEvent{Kind: "queue_changed"})
					}
				}
			}
			changed = true
		}
	}
	if changed {
		h.emitLocked(profileID, PeerEvent{Kind: "queue_changed"})
	}
	return changed
}

// ClaimRankGroups atomically reserves FIFO human pairs immediately, or solo-with-bots after RankWait.
func (h *Hub) ClaimRankGroups() []RankReservation {
	h.mu.Lock()
	defer h.mu.Unlock()

	h.sweepLocked(false)
	if len(h.queue) == 0 {
		return nil
	}
	pending := make([]queueEntry, 0, len(h.queue))
	for _, e := range h.queue {
		pending = append(pending, *e)
	}
	sort.SliceStable(pending, func(i, j int) bool {
		if !pending[i].queuedAt.Equal(pending[j].queuedAt) {
			return pending[i].queuedAt.Before(pending[j].queuedAt)
		}
		return pending[i].profileID < pending[j].profileID
	})

	now := h.clk.Now()
	var groups [][]queueEntry
	for i := 0; i+1 < len(pending); i += 2 {
		groups = append(groups, pending[i:i+2])
	}
	if len(pending)%2 == 1 {
		last := pending[len(pending)-1]
		if !now.Before(last.queuedAt.Add(h.rankWait)) {
			groups = append(groups, []queueEntry{last})
		}
	}

	out := make([]RankReservation, 0, len(groups))
	for _, entries := range groups {
		ident := "rank-" + randomHex(12)
		acctIDs := make([]int64, len(entries))
		for i, e := range entries {
			acctIDs[i] = e.profileID
		}
		resRec := &rankReservationRecord{
			reservationID: ident,
			accountIDs:    acctIDs,
			coordinatorID: entries[0].profileID,
			entries:       append([]queueEntry(nil), entries...),
			createdAt:     now,
		}
		h.reservations[ident] = resRec
		for _, e := range entries {
			delete(h.queue, e.profileID)
			h.reserved[e.profileID] = ident
			h.emitLocked(e.profileID, PeerEvent{Kind: "queue_changed"})
		}
		out = append(out, RankReservation{
			ReservationID: ident,
			AccountIDs:    acctIDs,
			CoordinatorID: entries[0].profileID,
			Solo:          len(entries) == 1,
		})
	}
	return out
}

// CreateRanked materializes a matched rank reservation into a ranked room with ELO-derived AI policies
// and starts prebattle selection immediately.
func (h *Hub) CreateRanked(reservationID string, cfg RoomConfig, botList []BotSpec) (RoomData, error) {
	h.mu.Lock()
	defer h.mu.Unlock()

	res := h.reservations[reservationID]
	if res == nil {
		return RoomData{}, newRoomError("reservation_expired", "Lượt ghép rank đã thay đổi.")
	}
	peers := make([]*peerRecord, 0, len(res.entries))
	for _, e := range res.entries {
		peer, err := h.requirePeerLocked(e.profileID, e.generation, true)
		if err != nil {
			return RoomData{}, newRoomError("reservation_expired", "Người chơi đã mất kết nối.")
		}
		if h.reserved[peer.profileID] != reservationID || h.membership[peer.profileID] != 0 {
			return RoomData{}, newRoomError("reservation_expired", "Người chơi đã đổi trạng thái ghép rank.")
		}
		peers = append(peers, peer)
	}

	room, err := h.newRoomLocked(cfg, true)
	if err != nil {
		return RoomData{}, err
	}
	room.ownerID = peers[0].profileID
	campHumans := [3]int{}
	for idx, p := range peers {
		slot := 0
		if idx == 1 {
			slot = 5
		}
		seat := h.newHumanSeatLocked(p, slot, true)
		room.seats[slot] = seat
		campHumans[seat.camp]++
	}
	trimmedBots := make([]BotSpec, 0, len(botList))
	campBotCounts := [3]int{}
	for _, b := range botList {
		c := b.Camp
		if c == 0 {
			if b.Side == "allies" {
				c = 1
			} else {
				c = 2
			}
		}
		if c == 1 || c == 2 {
			if campHumans[c]+campBotCounts[c] >= 5 {
				continue
			}
			campBotCounts[c]++
		}
		trimmedBots = append(trimmedBots, b)
	}
	if err := h.fillBotsLocked(room, trimmedBots); err != nil {
		return RoomData{}, err
	}

	// Enforce ELO-based PRO V3 invariant per camp on every ranked room (ADR-0008).
	allRatings := make([]int, 0, len(peers))
	byCamp := map[int][]int{}
	for _, s := range humanSeats(room) {
		r := s.profile.ELO
		if r < ranked.InitialRating {
			r = ranked.InitialRating
		}
		allRatings = append(allRatings, r)
		byCamp[s.camp] = append(byCamp[s.camp], r)
	}
	room.config.BotAICamps = make(map[int]string, 2)
	for _, camp := range []int{1, 2} {
		poolRatings := byCamp[camp]
		if len(poolRatings) == 0 {
			poolRatings = allRatings
		}
		maxELO := ranked.InitialRating
		for _, r := range poolRatings {
			if r > maxELO {
				maxELO = r
			}
		}
		room.config.BotAICamps[camp] = ranked.AIPolicyForRating(maxELO)
	}

	h.rooms[room.roomID] = room
	for _, p := range peers {
		h.membership[p.profileID] = room.roomID
	}
	// Transition immediately into prebattle tank selection before releasing reservation.
	if err := h.startSelectionLocked(room, room.ownerID); err != nil {
		delete(h.rooms, room.roomID)
		for _, p := range peers {
			delete(h.membership, p.profileID)
		}
		return RoomData{}, err
	}
	for _, p := range peers {
		delete(h.reserved, p.profileID)
		h.emitLocked(p.profileID, PeerEvent{Kind: "queue_changed"})
	}
	delete(h.reservations, reservationID)
	h.changedLocked(room, "rank_matched", room.ownerID, false)
	return h.roomDataLocked(room), nil
}

// ReleaseRankGroup returns reserved players back into the queue if ranked room creation failed.
func (h *Hub) ReleaseRankGroup(reservationID string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.releaseRankGroupLocked(reservationID)
}

func (h *Hub) releaseRankGroupLocked(reservationID string) bool {
	res := h.reservations[reservationID]
	if res == nil {
		return false
	}
	delete(h.reservations, reservationID)
	for _, e := range res.entries {
		delete(h.reserved, e.profileID)
		if peer := h.peers[e.profileID]; peer != nil && peer.connected && peer.generation == e.generation {
			cp := e
			h.queue[e.profileID] = &cp
			h.emitLocked(e.profileID, PeerEvent{Kind: "queue_changed"})
		}
	}
	return true
}

// Sweep advances invite expiration, selection timeout -> loading, loading barrier timeout -> battle,
// and reconnect grace expiry. Fires OnBarrierOpen callbacks cleanly outside Hub.mu.
func (h *Hub) Sweep() []SweepAction {
	h.mu.Lock()
	actions, callbacks := h.sweepLocked(true)
	cb := h.onBarrierOpen
	h.mu.Unlock()

	if cb != nil {
		for _, res := range callbacks {
			cb(res.RoomID, res)
		}
	}
	return actions
}

func (h *Hub) sweepLocked(advanceBarriers bool) ([]SweepAction, []BarrierResult) {
	now := h.clk.Now()
	var actions []SweepAction
	var openedBarriers []BarrierResult

	for id, inv := range h.invites {
		if !now.Before(inv.expiresAt) || h.rooms[inv.roomID] == nil {
			delete(h.invites, id)
			h.emitLocked(inv.toID, PeerEvent{Kind: "invitation_changed"})
		}
	}
	for pid, qe := range h.queue {
		peer := h.peers[pid]
		if peer == nil || !peer.connected || peer.generation != qe.generation {
			delete(h.queue, pid)
		}
	}
	for id, res := range h.reservations {
		if !now.Before(res.createdAt.Add(h.reservationTTL)) {
			h.releaseRankGroupLocked(id)
		}
	}
	h.sweepPvPQueueLocked(now)

	roomIDs := make([]uint32, 0, len(h.rooms))
	for id := range h.rooms {
		roomIDs = append(roomIDs, id)
	}
	sort.SliceStable(roomIDs, func(i, j int) bool { return roomIDs[i] < roomIDs[j] })

	for _, id := range roomIDs {
		room := h.rooms[id]
		if room == nil {
			continue
		}
		if advanceBarriers && room.phase == PhaseSelecting && !now.Before(room.selectionDeadline) {
			h.enterLoadingLocked(room)
			actions = append(actions, SweepAction{Kind: "loading_started", RoomID: room.roomID})
		}
		if advanceBarriers && room.phase == PhaseLoading && !room.barrierOpened {
			hasConnected := false
			allReady := true
			for _, s := range humanSeats(room) {
				if s.connected {
					hasConnected = true
					if !room.readyHumans[s.accountID] {
						allReady = false
					}
				}
			}
			if hasConnected && (allReady || !now.Before(room.loadingStartedAt.Add(h.loadingTimeout))) {
				res := h.openBarrierLocked(room)
				openedBarriers = append(openedBarriers, res)
				cp := res
				actions = append(actions, SweepAction{Kind: "battle_started", RoomID: room.roomID, Barrier: &cp})
			}
		}
		if room.phase == PhaseSelecting || room.phase == PhaseBattle || room.phase == PhaseLoading {
			for _, s := range humanSeats(room) {
				if !s.connected && s.disconnectedAt != nil && !s.graceReported &&
					!now.Before(s.disconnectedAt.Add(h.reconnectGrace)) {
					s.graceReported = true
					h.broadcastRoomLocked(room, PeerEvent{
						Kind:      "peer_grace_expired",
						RoomID:    room.roomID,
						AccountID: s.accountID,
					})
					actions = append(actions, SweepAction{
						Kind:      "peer_grace_expired",
						RoomID:    room.roomID,
						AccountID: s.accountID,
					})
				}
			}
		}
	}
	h.collectDisconnectedPeersLocked()
	return actions, openedBarriers
}

// BuildBotSpecs resolves effective room configuration & initial bot roster enforcing ADR-0008.
func BuildBotSpecs(
	scope bots.RoomScope,
	ownerRating int,
	saved bots.Setup,
	catalog *gamedata.Catalog,
	roomName string,
) (RoomConfig, []BotSpec) {
	eff := bots.EffectiveRoomSetup(scope, ownerRating, saved)
	mapID := bots.ModeMaps[eff.Mode]
	if mapID == 0 {
		mapID = 19
	}
	roomType := 2
	isRanked := scope == bots.RoomScopeRanked
	if isRanked {
		roomType = 9
		mapID = 19
	}
	modeInt := 3
	if eff.Mode != "pk_robo" && !isRanked {
		modeInt = 1
	}
	if roomName == "" {
		roomName = "Phòng chơi cùng"
	}
	cfg := RoomConfig{
		Name:     roomName,
		MapID:    mapID,
		Mode:     modeInt,
		ModeKey:  eff.Mode,
		RoomType: roomType,
		Ranked:   isRanked,
		Camp:     1,
		BotAICamps: map[int]string{
			1: eff.BotAIAllies,
			2: eff.BotAIEnemies,
		},
		BotGuild:    eff.BotGuild,
		BotCrystals: eff.BotCrystals,
		BotMilitary: eff.BotMilitary,
	}

	aiTanks := bots.AITanks()
	var specs []BotSpec
	idx := 0
	makeSpec := func(level int, camp int, side string) BotSpec {
		desc := aiTanks[idx%len(aiTanks)]
		idx++
		ext := resolveTankExternal(catalog, desc.ID, level)
		elo := ranked.InitialRating
		if isRanked {
			elo = ranked.BotSeedRating(ownerRating)
		}
		sec := ranked.SectionForRating(elo)
		spec := BotSpec{
			TankID:        desc.ID,
			Name:          desc.Name,
			Level:         36,
			VIPLevel:      6,
			ELO:           elo,
			ELOSection:    sec.ID,
			PreELOSection: sec.ID,
			TankLevel:     level,
			TankExternal:  ext,
			Camp:          camp,
			Side:          side,
		}
		if cosCat, err := bots.DefaultCosmeticCatalog(); err == nil && cosCat != nil {
			botState := &bots.BotCosmeticState{
				TankID: desc.ID,
			}
			rng := bots.NewCosmeticSeededRNG(int64(desc.ID*1000 + idx*37))
			if err := bots.Roll(cosCat, botState, rng, false); err == nil {
				if botState.Avatar > 0 {
					spec.AvatarID = botState.Avatar
				}
				if botState.TankExt > 0 {
					spec.TankExternal = botState.TankExt
				}
				spec.HaloID = botState.HaloID
				spec.DecorateID = botState.DecorateID
			}
		}
		return spec
	}
	for _, lvl := range eff.Allies {
		specs = append(specs, makeSpec(lvl, 1, "allies"))
	}
	for _, lvl := range eff.Enemies {
		specs = append(specs, makeSpec(lvl, 2, "enemies"))
	}
	return cfg, specs
}

// BuildSingleBotSpec constructs one AI bot spec for room add_bot requests.
func BuildSingleBotSpec(level, camp, seq int, catalog *gamedata.Catalog) BotSpec {
	aiTanks := bots.AITanks()
	desc := aiTanks[seq%len(aiTanks)]
	ext := resolveTankExternal(catalog, desc.ID, level)
	side := "enemies"
	if camp == 1 {
		side = "allies"
	}
	spec := BotSpec{
		TankID:        desc.ID,
		Name:          desc.Name,
		Level:         36,
		VIPLevel:      6,
		ELO:           ranked.InitialRating,
		ELOSection:    1,
		PreELOSection: 1,
		TankLevel:     level,
		TankExternal:  ext,
		Camp:          camp,
		Side:          side,
	}
	if cosCat, err := bots.DefaultCosmeticCatalog(); err == nil && cosCat != nil {
		botState := &bots.BotCosmeticState{
			TankID: desc.ID,
		}
		rng := bots.NewCosmeticSeededRNG(int64(desc.ID*1000 + seq*37))
		if err := bots.Roll(cosCat, botState, rng, false); err == nil {
			if botState.Avatar > 0 {
				spec.AvatarID = botState.Avatar
			}
			if botState.TankExt > 0 {
				spec.TankExternal = botState.TankExt
			}
			spec.HaloID = botState.HaloID
			spec.DecorateID = botState.DecorateID
		}
	}
	return spec
}

func resolveTankExternal(catalog *gamedata.Catalog, tankID, level int) int {
	if catalog == nil {
		return 0
	}
	row, err := catalog.TableRow("TankUpTemplate_table.xml", map[string]string{
		"nTankId": strconv.Itoa(tankID),
		"nLevel":  strconv.Itoa(level),
	})
	if err != nil {
		return 0
	}
	if v, convErr := strconv.Atoi(row["nExternal"]); convErr == nil {
		return v
	}
	return 0
}

func (h *Hub) requirePeerLocked(profileID int64, generation string, requireConnected bool) (*peerRecord, error) {
	p := h.peers[profileID]
	if p == nil || (requireConnected && !p.connected) || (generation != "" && p.generation != generation) {
		return nil, newRoomError("session_changed", "Phiên game đã thay đổi. Hãy tải lại trang.")
	}
	return p, nil
}

func (h *Hub) requireRoomForLocked(profileID int64) (*roomRecord, error) {
	rid, ok := h.membership[profileID]
	if !ok {
		return nil, newRoomError("not_in_room", "Bạn chưa ở trong phòng.")
	}
	room := h.rooms[rid]
	if room == nil {
		return nil, newRoomError("not_in_room", "Bạn chưa ở trong phòng.")
	}
	return room, nil
}

func requireWaitingLocked(room *roomRecord, casual bool) error {
	if room.phase != PhaseWaiting {
		return newRoomError("room_started", "Phòng đang chọn xe hoặc đang trong trận.")
	}
	if casual && room.ranked {
		return newRoomError("ranked_locked", "Đội hình đấu rank do server ghép.")
	}
	return nil
}

func (h *Hub) availableLocked(p *peerRecord) bool {
	return p.connected &&
		h.membership[p.profileID] == 0 &&
		h.queue[p.profileID] == nil &&
		h.reserved[p.profileID] == "" &&
		h.pvpQueueByPeer[p.profileID] == "" &&
		h.pvpReserved[p.profileID] == "" &&
		p.profile.Status == "lobby"
}

func (h *Hub) newRoomLocked(cfg RoomConfig, isRanked bool) (*roomRecord, error) {
	if cfg.MapID <= 0 && !cfg.RandomMap {
		cfg.MapID = 19
	}
	if !cfg.RandomMap && (cfg.Mode <= 0 || cfg.Mode > 255) {
		cfg.Mode = 3
	}
	if cfg.Name == "" {
		cfg.Name = "Phòng chơi cùng"
	}
	if cfg.RoomType == 0 {
		cfg.RoomType = 2
	}
	if cfg.MaxPlayers <= 0 {
		if cfg.PartyRoom || cfg.RoomType == 3 {
			cfg.MaxPlayers = 5
		} else {
			cfg.MaxPlayers = 10
		}
	}
	if cfg.MinPlayers <= 0 {
		if cfg.RoomType == 3 {
			cfg.MinPlayers = 4
		} else if cfg.PartyRoom {
			cfg.MinPlayers = 1
		} else {
			cfg.MinPlayers = 2
		}
	}
	if isRanked {
		cfg.RoomType = 9
		cfg.Ranked = true
		cfg.MaxPlayers = 10
		cfg.MinPlayers = 2
	}
	policies := map[int]string{1: bots.PolicyLegacy, 2: bots.PolicyLegacy}
	for _, camp := range []int{1, 2} {
		if v, ok := cfg.BotAICamps[camp]; ok {
			if v != bots.PolicyLegacy && v != bots.PolicyElite {
				return nil, newRoomError("invalid_policy", "AI bot không hợp lệ.")
			}
			policies[camp] = v
		}
	}
	cfg.BotAICamps = policies

	var code uint32
	for i := 0; i < 100; i++ {
		c := uint32(h.codeFactory())
		if c >= 100000 && c <= 999999 && h.rooms[c] == nil {
			code = c
			break
		}
	}
	if code == 0 {
		return nil, newRoomError("room_codes_busy", "Chưa tạo được mã phòng. Hãy thử lại.")
	}
	return &roomRecord{
		roomID:   code,
		code:     fmt.Sprintf("%06d", code),
		revision: 1,
		phase:    PhaseWaiting,
		ranked:   isRanked,
		config:   cfg,
		locked:   make(map[int64]bool),
	}, nil
}

func (h *Hub) newHumanSeatLocked(peer *peerRecord, slot int, ready bool) *seatRecord {
	camp := 1
	if slot >= 5 {
		camp = 2
	}
	return &seatRecord{
		kind:      SeatHuman,
		slot:      slot,
		camp:      camp,
		accountID: peer.profileID,
		public:    peer.public,
		profile:   peer.profile.Clone(),
		ready:     ready,
		connected: peer.connected,
		joined:    h.clk.Now(),
	}
}

func (h *Hub) newBotSeatLocked(room *roomRecord, spec BotSpec, slot int) (*seatRecord, error) {
	if spec.TankID <= 0 || spec.TankLevel < 1 || spec.TankLevel > 6 {
		return nil, newRoomError("invalid_bot", "Bot chưa có cấu hình hợp lệ.")
	}
	used := make(map[int64]bool)
	for _, s := range room.seats {
		if s != nil {
			used[s.accountID] = true
		}
	}
	acct := spec.AccountID
	if acct <= 0 || used[acct] || h.peers[acct] != nil {
		for used[h.nextBotID] || h.peers[h.nextBotID] != nil {
			h.nextBotID++
		}
		acct = h.nextBotID
		h.nextBotID++
	}
	camp := 1
	if slot >= 5 {
		camp = 2
	}
	spec.AccountID = acct
	spec.Camp = camp
	if spec.CharUUID == "" {
		spec.CharUUID = fmt.Sprintf("room-bot-%d", acct)
	}
	if spec.Level <= 0 {
		spec.Level = 36
	}
	if spec.VIPLevel <= 0 {
		spec.VIPLevel = 6
	}
	if spec.Name == "" {
		spec.Name = "Bot"
	}
	if spec.ELOSection <= 0 {
		spec.ELOSection = 1
	}
	if spec.PreELOSection <= 0 {
		spec.PreELOSection = spec.ELOSection
	}
	pub := PeerPublic{
		AccountID:  acct,
		Name:       spec.Name,
		Level:      spec.Level,
		AvatarID:   spec.AvatarID,
		TankID:     spec.TankID,
		TankLevel:  spec.TankLevel,
		ExternalID: spec.TankExternal,
	}
	return &seatRecord{
		kind:      SeatBot,
		slot:      slot,
		camp:      camp,
		accountID: acct,
		public:    pub,
		bot:       spec,
		ready:     true,
		connected: true,
	}, nil
}

func (h *Hub) fillBotsLocked(room *roomRecord, botList []BotSpec) error {
	for _, b := range botList {
		camp := b.Camp
		if camp == 0 {
			if b.Side == "allies" {
				camp = 1
			} else {
				camp = 2
			}
		}
		if camp != 1 && camp != 2 {
			return newRoomError("invalid_camp", "Phe bot không hợp lệ.")
		}
		slot, ok := emptySlotLocked(room, camp, false)
		if !ok {
			return newRoomError("room_full", "Mỗi phe chỉ có tối đa 5 vị trí.")
		}
		seat, err := h.newBotSeatLocked(room, b, slot)
		if err != nil {
			return err
		}
		room.seats[slot] = seat
	}
	return nil
}

func emptySlotLocked(room *roomRecord, camp int, replaceBot bool) (int, bool) {
	start, end := 0, 5
	if camp == 2 {
		start, end = 5, 10
	}
	perCamp := 5
	if room.config.MaxPlayers > 0 {
		if room.config.PartyRoom || room.config.RoomType == 3 {
			perCamp = room.config.MaxPlayers
		} else {
			perCamp = room.config.MaxPlayers / 2
		}
		if perCamp < 1 {
			perCamp = 1
		}
		if perCamp > 5 {
			perCamp = 5
		}
	}
	end = start + perCamp
	for slot := start; slot < end; slot++ {
		if room.seats[slot] == nil {
			return slot, true
		}
	}
	if replaceBot {
		for slot := end - 1; slot >= start; slot-- {
			if room.seats[slot] != nil && room.seats[slot].kind == SeatBot {
				return slot, true
			}
		}
	}
	return -1, false
}

func (h *Hub) joinSlotLocked(room *roomRecord, camp *int) (int, error) {
	if (room.config.PartyRoom || room.config.RoomType == 3) && room.phase == PhaseWaiting {
		if camp != nil && *camp != 1 {
			return -1, newRoomError("invalid_camp", "Phòng tổ đội chỉ gồm 1 đội 5 người.")
		}
		if slot, ok := emptySlotLocked(room, 1, false); ok {
			return slot, nil
		}
		return -1, newRoomError("room_full", "Đội này đã đủ 5 người.")
	}
	var sides []int
	if camp == nil {
		countSide := func(side int) (int, int) {
			start, end := 0, 5
			if side == 2 {
				start, end = 5, 10
			}
			humans, occupied := 0, 0
			for i := start; i < end; i++ {
				if room.seats[i] != nil {
					occupied++
					if room.seats[i].kind == SeatHuman {
						humans++
					}
				}
			}
			return humans, occupied
		}
		h1, o1 := countSide(1)
		h2, o2 := countSide(2)
		if h2 < h1 || (h2 == h1 && o2 < o1) {
			sides = []int{2, 1}
		} else {
			sides = []int{1, 2}
		}
	} else {
		if *camp != 1 && *camp != 2 {
			return -1, newRoomError("invalid_camp", "Phe không hợp lệ.")
		}
		sides = []int{*camp}
	}
	for _, s := range sides {
		if slot, ok := emptySlotLocked(room, s, true); ok {
			return slot, nil
		}
	}
	return -1, newRoomError("room_full", "Phe này đã đủ 5 người hoặc phòng đã đầy.")
}

func (h *Hub) roomActionLocked(profileID int64, req RoomsV1Request, addBotSpec *BotSpec) error {
	room, err := h.requireRoomForLocked(profileID)
	if err != nil {
		return err
	}
	if err := requireWaitingLocked(room, req.Action != "leave"); err != nil {
		return err
	}
	if req.Action == "leave" {
		h.leaveWaitingLocked(profileID, room, "left")
		return nil
	}
	if req.Revision != nil && *req.Revision != room.revision {
		return newRoomError("room_changed", "Phòng vừa thay đổi. Hãy kiểm tra lại đội hình.")
	}
	switch req.Action {
	case "ready":
		readyVal := true
		if req.Ready != nil {
			readyVal = *req.Ready
		}
		for _, s := range humanSeats(room) {
			if s.accountID == profileID {
				s.ready = readyVal
				break
			}
		}
		if !readyVal {
			h.cancelPvPForRoomLocked(room.roomID, true)
		}
		h.changedLocked(room, "ready", profileID, false)
		return nil
	case "team":
		if room.config.PartyRoom {
			return newRoomError("party_room_locked", "Phòng đấu ngẫu nhiên chỉ gồm 1 đội 5 người.")
		}
		if req.Camp == nil {
			return newRoomError("invalid_camp", "Phe không hợp lệ.")
		}
		target := profileID
		if req.AccountID != nil {
			target = *req.AccountID
		}
		if target != profileID && room.ownerID != profileID {
			return newRoomError("owner_required", "Chỉ chủ phòng được thực hiện thao tác này.")
		}
		var targetSeat *seatRecord
		for _, s := range humanSeats(room) {
			if s.accountID == target {
				targetSeat = s
				break
			}
		}
		if targetSeat == nil {
			return newRoomError("member_missing", "Người chơi không còn trong phòng.")
		}
		if targetSeat.camp == *req.Camp {
			return nil
		}
		newSlot, err := h.joinSlotLocked(room, req.Camp)
		if err != nil {
			return err
		}
		oldSlot := targetSeat.slot
		oldCamp := targetSeat.camp
		displaced := room.seats[newSlot]
		if displaced != nil && displaced.kind == SeatBot {
			displaced.slot = oldSlot
			displaced.camp = oldCamp
			displaced.bot.Camp = oldCamp
			room.seats[oldSlot] = displaced
		} else {
			room.seats[oldSlot] = nil
		}
		targetSeat.slot = newSlot
		targetSeat.camp = *req.Camp
		room.seats[newSlot] = targetSeat
		h.changedLocked(room, "team", target, true)
		return nil
	}

	if room.ownerID != profileID && req.Action != "kick" {
		return newRoomError("owner_required", "Chỉ chủ phòng được thực hiện thao tác này.")
	}
	switch req.Action {
	case "kick", "remove_bot":
		var actorSeat *seatRecord
		for _, s := range room.seats {
			if s != nil && s.accountID == profileID {
				actorSeat = s
				break
			}
		}
		isOwner := room.ownerID == profileID
		if !isOwner {
			if req.Action != "kick" || actorSeat == nil || actorSeat.profile.VIPLevel <= 0 {
				return newRoomError("owner_required", "Chỉ chủ phòng được thực hiện thao tác này.")
			}
		}
		var seat *seatRecord
		if req.Slot != nil {
			if *req.Slot >= 0 && *req.Slot < len(room.seats) {
				seat = room.seats[*req.Slot]
			}
		} else if req.ExpectedAccountID != nil {
			for _, s := range room.seats {
				if s != nil && s.accountID == *req.ExpectedAccountID {
					seat = s
					break
				}
			}
		}
		if seat == nil || (req.ExpectedAccountID != nil && seat.accountID != *req.ExpectedAccountID) {
			return newRoomError("occupant_changed", "Vị trí này đã đổi người. Hãy kiểm tra lại.")
		}
		if req.Action == "remove_bot" || seat.kind == SeatBot {
			if seat.kind != SeatBot {
				return newRoomError("not_a_bot", "Vị trí này đang có người chơi.")
			}
			botID := seat.accountID
			room.seats[seat.slot] = nil
			h.changedLocked(room, "bot_removed", botID, true)
			return nil
		}
		if seat.kind != SeatHuman || seat.accountID == profileID {
			return newRoomError("invalid_kick", "Chỉ có thể mời người chơi khác ra khỏi phòng.")
		}
		if !isOwner && (seat.accountID == room.ownerID || seat.profile.VIPLevel >= actorSeat.profile.VIPLevel) {
			return newRoomError("owner_required", "Không thể mời chủ phòng hoặc người chơi có cấp VIP cao hơn hoặc bằng bạn.")
		}
		h.leaveLocked(seat.accountID, room, "kicked", profileID)
		return nil
	case "add_bot":
		if req.Camp == nil {
			return newRoomError("invalid_camp", "Phe không hợp lệ.")
		}
		slot, ok := emptySlotLocked(room, *req.Camp, false)
		if !ok {
			return newRoomError("room_full", "Phe này đã đủ 5 vị trí.")
		}
		if req.Level == nil || addBotSpec == nil || addBotSpec.TankLevel != *req.Level {
			return newRoomError("bot_not_prepared", "Server chưa chuẩn bị cấu hình bot.")
		}
		cp := *addBotSpec
		cp.Camp = *req.Camp
		seat, err := h.newBotSeatLocked(room, cp, slot)
		if err != nil {
			return err
		}
		room.seats[slot] = seat
		h.changedLocked(room, "bot_added", seat.accountID, true)
		return nil
	case "bot_policy":
		if req.Camp == nil {
			return newRoomError("invalid_camp", "Phe không hợp lệ.")
		}
		room.config.BotAICamps[*req.Camp] = req.BotAI
		h.changedLocked(room, "bot_policy", profileID, true)
		return nil
	}
	return nil
}

func (h *Hub) inviteLocked(profileID int64, req RoomsV1Request) error {
	room, err := h.requireRoomForLocked(profileID)
	if err != nil {
		return err
	}
	if err := requireWaitingLocked(room, true); err != nil {
		return err
	}
	if room.ownerID != profileID {
		return newRoomError("owner_required", "Chỉ chủ phòng được thực hiện thao tác này.")
	}
	if req.Revision != nil && *req.Revision != room.revision {
		return newRoomError("room_changed", "Phòng vừa thay đổi. Hãy kiểm tra lại đội hình.")
	}
	target, err := h.requirePeerLocked(*req.AccountID, "", true)
	if err != nil {
		return err
	}
	if target.profileID == profileID || !h.availableLocked(target) {
		return newRoomError("player_busy", "Người chơi đang bận hoặc không thể nhận lời mời.")
	}
	if _, err := h.joinSlotLocked(room, req.Camp); err != nil {
		return err
	}
	for _, existing := range h.invites {
		if existing.roomID == room.roomID && existing.toID == target.profileID {
			return nil
		}
	}
	pendingForTarget := 0
	for _, inv := range h.invites {
		if inv.toID == target.profileID {
			pendingForTarget++
		}
	}
	if pendingForTarget >= 10 {
		return newRoomError("invite_limit", "Người chơi đang có nhiều lời mời. Hãy thử lại sau.")
	}
	camp := 0
	if req.Camp != nil {
		camp = *req.Camp
	}
	exp := h.clk.Now().Add(h.inviteTTL)
	invID := "inv-" + randomHex(12)
	h.invites[invID] = &inviteRecord{
		inviteID:     invID,
		roomID:       room.roomID,
		code:         room.code,
		fromID:       profileID,
		fromName:     h.peers[profileID].public.Name,
		toID:         target.profileID,
		toGeneration: target.generation,
		camp:         camp,
		expiresAt:    exp,
		expiresAtMS:  exp.UnixMilli(),
	}
	h.emitLocked(target.profileID, PeerEvent{Kind: "invitation_changed"})
	return nil
}

func (h *Hub) invitationActionLocked(profileID int64, generation string, req RoomsV1Request) error {
	inv := h.invites[req.InviteID]
	now := h.clk.Now()
	if inv == nil || inv.toID != profileID || inv.toGeneration != generation || !now.Before(inv.expiresAt) {
		return newRoomError("invite_expired", "Lời mời đã hết hạn hoặc không thuộc phiên này.")
	}
	if req.Action == "accept" {
		peer := h.peers[profileID]
		var campPtr *int
		if inv.camp != 0 {
			c := inv.camp
			campPtr = &c
		}
		if _, err := h.joinLocked(peer, inv.code, campPtr); err != nil {
			return err
		}
	}
	delete(h.invites, inv.inviteID)
	h.emitLocked(profileID, PeerEvent{Kind: "invitation_changed"})
	return nil
}

func (h *Hub) leaveWaitingLocked(profileID int64, room *roomRecord, reason string) {
	if room.ranked {
		h.closeRoomLocked(room.roomID, "rank_waiting_cancelled")
		return
	}
	h.leaveLocked(profileID, room, reason, profileID)
}

func (h *Hub) leaveLocked(profileID int64, room *roomRecord, reason string, actorID int64) {
	h.cancelPvPForRoomLocked(room.roomID, true)
	slot := -1
	for _, s := range humanSeats(room) {
		if s.accountID == profileID {
			slot = s.slot
			break
		}
	}
	if slot < 0 {
		for idx, obs := range room.observers {
			if obs != nil && obs.accountID == profileID {
				room.observers = append(room.observers[:idx], room.observers[idx+1:]...)
				delete(h.membership, profileID)
				h.restorePeerPrimaryLocked(profileID)
				h.emitLocked(profileID, PeerEvent{
					Kind:      "room_left",
					RoomID:    room.roomID,
					Reason:    reason,
					AccountID: actorID,
				})
				h.changedLocked(room, "ob_left", profileID, false)
				return
			}
		}
		return
	}
	room.seats[slot] = nil
	delete(room.locked, profileID)
	delete(h.membership, profileID)
	h.restorePeerPrimaryLocked(profileID)
	h.emitLocked(profileID, PeerEvent{
		Kind:      "room_left",
		RoomID:    room.roomID,
		Reason:    reason,
		AccountID: actorID,
	})
	rem := humanSeats(room)
	if len(rem) == 0 {
		h.deleteRoomLocked(room)
		return
	}
	if room.ownerID == profileID {
		sort.SliceStable(rem, func(i, j int) bool {
			if !rem[i].joined.Equal(rem[j].joined) {
				return rem[i].joined.Before(rem[j].joined)
			}
			return rem[i].slot < rem[j].slot
		})
		room.ownerID = rem[0].accountID
	}
	h.changedLocked(room, reason, profileID, true)
}

func (h *Hub) deleteRoomLocked(room *roomRecord) {
	delete(h.rooms, room.roomID)
	var former []int64
	for _, s := range humanSeats(room) {
		if h.membership[s.accountID] == room.roomID {
			delete(h.membership, s.accountID)
		}
		h.restorePeerPrimaryLocked(s.accountID)
		former = append(former, s.accountID)
	}
	for _, obs := range room.observers {
		if obs != nil {
			if h.membership[obs.accountID] == room.roomID {
				delete(h.membership, obs.accountID)
			}
			h.restorePeerPrimaryLocked(obs.accountID)
			former = append(former, obs.accountID)
		}
	}
	for id, inv := range h.invites {
		if inv.roomID == room.roomID {
			delete(h.invites, id)
			h.emitLocked(inv.toID, PeerEvent{Kind: "invitation_changed"})
		}
	}
	for _, pid := range former {
		h.maybeCollectPeerLocked(pid)
	}
}

func (h *Hub) restorePeerPrimaryLocked(profileID int64) {
	peer := h.peers[profileID]
	if peer == nil {
		return
	}
	if peer.primaryProfile.ProfileID != 0 {
		status := peer.profile.Status
		peer.profile = peer.primaryProfile.Clone()
		peer.profile.MatchTankUUID = ""
		if status != "" {
			peer.profile.Status = status
		}
		peer.public = peer.profile.Public()
	}
	if rid, ok := h.membership[profileID]; ok {
		if room := h.rooms[rid]; room != nil && room.phase == PhaseWaiting {
			for _, s := range humanSeats(room) {
				if s.accountID == profileID {
					s.public = peer.public
					s.profile = peer.profile.Clone()
					break
				}
			}
		}
	}
}

func (h *Hub) changedLocked(room *roomRecord, reason string, actorID int64, resetReady bool) {
	if resetReady && room.phase == PhaseWaiting {
		for _, s := range humanSeats(room) {
			s.ready = s.accountID == room.ownerID
		}
	}
	room.revision++
	h.broadcastRoomLocked(room, PeerEvent{
		Kind:      "room_changed",
		RoomID:    room.roomID,
		Revision:  room.revision,
		Reason:    reason,
		AccountID: actorID,
	})
}

func (h *Hub) broadcastRoomLocked(room *roomRecord, ev PeerEvent) {
	for _, s := range humanSeats(room) {
		if h.membership[s.accountID] == room.roomID {
			h.emitLocked(s.accountID, ev)
		}
	}
	for _, obs := range room.observers {
		if obs != nil && h.membership[obs.accountID] == room.roomID {
			h.emitLocked(obs.accountID, ev)
		}
	}
}

const maxSnapshotOnlinePeers = 100

func (h *Hub) maybeCollectPeerLocked(pid int64) {
	p := h.peers[pid]
	if p == nil || p.connected {
		return
	}
	if h.membership[pid] != 0 || h.queue[pid] != nil || h.reserved[pid] != "" ||
		h.pvpQueueByPeer[pid] != "" || h.pvpReserved[pid] != "" {
		return
	}
	for _, inv := range h.invites {
		if inv.fromID == pid || inv.toID == pid {
			return
		}
	}
	delete(h.peers, pid)
	delete(h.dirtyPeers, pid)
}

func (h *Hub) collectDisconnectedPeersLocked() {
	hasDisconnected := false
	for _, p := range h.peers {
		if p != nil && !p.connected {
			hasDisconnected = true
			break
		}
	}
	if !hasDisconnected {
		return
	}
	var invPeers map[int64]struct{}
	if len(h.invites) > 0 {
		invPeers = make(map[int64]struct{}, len(h.invites)*2)
		for _, inv := range h.invites {
			invPeers[inv.fromID] = struct{}{}
			invPeers[inv.toID] = struct{}{}
		}
	}
	for pid, p := range h.peers {
		if p == nil || p.connected {
			continue
		}
		if h.membership[pid] != 0 || h.queue[pid] != nil || h.reserved[pid] != "" ||
			h.pvpQueueByPeer[pid] != "" || h.pvpReserved[pid] != "" {
			continue
		}
		if invPeers != nil {
			if _, busy := invPeers[pid]; busy {
				continue
			}
		}
		delete(h.peers, pid)
		delete(h.dirtyPeers, pid)
	}
}

func (h *Hub) emitLocked(profileID int64, ev PeerEvent) {
	peer := h.peers[profileID]
	if peer == nil || !peer.connected {
		return
	}
	if ev.Kind == "presence_changed" || ev.Kind == "room_changed" ||
		ev.Kind == "invitation_changed" || ev.Kind == "queue_changed" {
		filtered := peer.events[:0]
		for _, prev := range peer.events {
			if prev.Kind == ev.Kind && (ev.Kind != "room_changed" || prev.RoomID == ev.RoomID) {
				continue
			}
			filtered = append(filtered, prev)
		}
		peer.events = filtered
	}
	if len(peer.events) >= MaxPeerEvents {
		peer.events = peer.events[1:]
		peer.needsResync = true
	}
	peer.events = append(peer.events, ev)
	h.dirtyPeers[profileID] = struct{}{}
}

func (h *Hub) statusLocked(p *peerRecord) string {
	if h.reserved[p.profileID] != "" {
		return "rank_reserved"
	}
	if h.queue[p.profileID] != nil {
		return "rank_queue"
	}
	if rid, ok := h.membership[p.profileID]; ok {
		if r := h.rooms[rid]; r != nil {
			return string(r.phase)
		}
	}
	return p.profile.Status
}

func (h *Hub) snapshotLocked(p *peerRecord, requestID, action string, ok bool, err *RoomError) RoomsV1Reply {
	type onlineCand struct {
		pid    int64
		peer   *peerRecord
		status string
	}
	cands := make([]onlineCand, 0, len(h.peers))
	for pid, other := range h.peers {
		if other.connected {
			cands = append(cands, onlineCand{
				pid:    pid,
				peer:   other,
				status: h.statusLocked(other),
			})
		}
	}
	sort.Slice(cands, func(i, j int) bool {
		iLobby := cands[i].status == "lobby"
		jLobby := cands[j].status == "lobby"
		if iLobby != jLobby {
			return iLobby
		}
		return cands[i].pid < cands[j].pid
	})
	if len(cands) > maxSnapshotOnlinePeers {
		cands = cands[:maxSnapshotOnlinePeers]
	}
	online := make([]OnlinePeerView, 0, len(cands))
	for _, c := range cands {
		online = append(online, OnlinePeerView{
			AccountID: c.pid,
			Name:      c.peer.public.Name,
			Level:     c.peer.public.Level,
			AvatarID:  c.peer.public.AvatarID,
			Status:    c.status,
			RoomID:    h.membership[c.pid],
			CanInvite: h.availableLocked(c.peer) && c.pid != p.profileID,
		})
	}

	var invKeys []string
	for id, inv := range h.invites {
		if inv.toID == p.profileID && inv.toGeneration == p.generation {
			invKeys = append(invKeys, id)
		}
	}
	sort.Strings(invKeys)
	invites := make([]InviteView, 0, len(invKeys))
	for _, id := range invKeys {
		inv := h.invites[id]
		invites = append(invites, InviteView{
			InviteID:    inv.inviteID,
			RoomID:      inv.roomID,
			Code:        inv.code,
			FromID:      inv.fromID,
			FromName:    inv.fromName,
			Camp:        inv.camp,
			ExpiresAtMS: inv.expiresAtMS,
		})
	}

	now := h.clk.Now()
	qs := QueueStatus{Status: "idle"}
	if h.reserved[p.profileID] != "" {
		qs.Active = true
		qs.Status = "reserved"
	} else if qe := h.queue[p.profileID]; qe != nil {
		qs.Active = true
		qs.Status = "waiting"
		rem := qe.queuedAt.Add(h.rankWait).Sub(now).Milliseconds()
		if rem < 0 {
			rem = 0
		}
		qs.WaitRemainingMS = rem
	}

	var roomPtr *RoomView
	if rid, inRoom := h.membership[p.profileID]; inRoom {
		if r := h.rooms[rid]; r != nil {
			v := h.publicRoomLocked(r)
			roomPtr = &v
		}
	}

	return RoomsV1Reply{
		V:            RoomsV1Version,
		RequestID:    requestID,
		Action:       action,
		OK:           ok,
		Room:         roomPtr,
		Online:       online,
		Invites:      invites,
		Queue:        qs,
		ServerTimeMS: now.UnixMilli(),
		Error:        err,
	}
}

// IsInQueue reports whether profileID is currently in a ranked or PvP matchmaking queue or reservation.
func (h *Hub) IsInQueue(profileID int64) bool {
	if h == nil {
		return false
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.reserved[profileID] != "" || h.queue[profileID] != nil ||
		h.pvpReserved[profileID] != "" || h.pvpQueueByPeer[profileID] != ""
}

func (h *Hub) publicRoomLocked(room *roomRecord) RoomView {
	seats := make([]SeatView, 10)
	humans, botCnt := 0, 0
	for slot := 0; slot < 10; slot++ {
		camp := 1
		if slot >= 5 {
			camp = 2
		}
		sv := SeatView{Slot: slot, Camp: camp, Kind: SeatEmpty}
		if s := room.seats[slot]; s != nil {
			sv.Kind = s.kind
			sv.AccountID = s.accountID
			sv.Name = s.public.Name
			sv.Level = s.public.Level
			sv.AvatarID = s.public.AvatarID
			sv.TankID = s.public.TankID
			sv.TankLevel = s.public.TankLevel
			sv.ExternalID = s.public.ExternalID
			sv.Ready = s.ready
			sv.Connected = s.connected
			switch s.kind {
			case SeatHuman:
				humans++
			case SeatBot:
				botCnt++
			}
		}
		seats[slot] = sv
	}
	maxPlayers := room.config.MaxPlayers
	if maxPlayers <= 0 {
		maxPlayers = 10
	}
	minPlayers := room.config.MinPlayers
	if minPlayers <= 0 {
		minPlayers = 2
	}
	return RoomView{
		RoomID:      room.roomID,
		Code:        room.code,
		OwnerID:     room.ownerID,
		Revision:    room.revision,
		Phase:       room.phase,
		Ranked:      room.ranked,
		MapID:       room.config.MapID,
		Mode:        room.config.Mode,
		Name:        room.config.Name,
		RoomType:    room.config.RoomType,
		MaxPlayers:  maxPlayers,
		MinPlayers:  minPlayers,
		HasPassword: room.config.Password != 0,
		GuildTeamID: room.config.GuildTeamID,
		BotAICamps:  map[string]string{"1": room.config.BotAICamps[1], "2": room.config.BotAICamps[2]},
		Seats:       seats,
		HumanCount:  humans,
		BotCount:    botCnt,
	}
}

func (h *Hub) roomDataLocked(room *roomRecord) RoomData {
	ids := room.runtimeIDs
	if len(ids) == 0 {
		ids = assignRuntimeIDs(room)
	}
	idsCopy := make(map[int64]int, len(ids))
	for k, v := range ids {
		idsCopy[k] = v
	}
	ownerCamp := 1
	for _, s := range humanSeats(room) {
		if s.accountID == room.ownerID {
			ownerCamp = s.camp
			break
		}
	}

	var members []MemberData
	var botList []BotSpec
	for _, s := range room.seats {
		if s == nil {
			continue
		}
		switch s.kind {
		case SeatHuman:
			members = append(members, MemberData{
				ProfileID:      s.accountID,
				AccountID:      s.accountID,
				ObjectID:       ids[s.accountID],
				Camp:           s.camp,
				Slot:           s.slot,
				Ready:          s.ready,
				Connected:      s.connected,
				EphemeralGuest: s.ephemeralGuest,
				Public:         s.public,
				Profile:        s.profile.Clone(),
			})
		case SeatBot:
			b := s.bot
			b.ObjectID = ids[s.accountID]
			b.Camp = s.camp
			if s.camp == ownerCamp {
				b.Side = "allies"
			} else {
				b.Side = "enemies"
			}
			botList = append(botList, b)
		}
	}

	var lockedIDs []int64
	for id, yes := range room.locked {
		if yes {
			lockedIDs = append(lockedIDs, id)
		}
	}
	sort.SliceStable(lockedIDs, func(i, j int) bool { return lockedIDs[i] < lockedIDs[j] })

	var remMS int64
	if !room.selectionDeadline.IsZero() {
		remMS = ceilRemainingMS(room.selectionDeadline.UnixMilli(), h.clk.NowMillis())
	}

	progCopy := make(map[int64]int, len(room.loadedProgress))
	for k, v := range room.loadedProgress {
		progCopy[k] = v
	}
	readyCopy := make(map[int64]bool, len(room.readyHumans))
	for k, v := range room.readyHumans {
		readyCopy[k] = v
	}
	cfg := room.config
	cfg.Camp = ownerCamp
	cfg.BotAICamps = map[int]string{1: room.config.BotAICamps[1], 2: room.config.BotAICamps[2]}

	maxObs := room.maxObservers
	if maxObs == 0 && !room.ranked && !room.config.PartyRoom {
		maxObs = 5
	}
	observers := make([]MemberData, 0, len(room.observers))
	for _, obs := range room.observers {
		if obs == nil {
			continue
		}
		observers = append(observers, MemberData{
			ProfileID:      obs.accountID,
			AccountID:      obs.accountID,
			ObjectID:       obs.slot,
			Camp:           0,
			Slot:           obs.slot,
			Ready:          false,
			Connected:      obs.connected,
			EphemeralGuest: obs.ephemeralGuest,
			Public:         obs.public,
			Profile:        obs.profile.Clone(),
		})
	}

	return RoomData{
		View:                 h.publicRoomLocked(room),
		Config:               cfg,
		Members:              members,
		Observers:            observers,
		MaxObservers:         maxObs,
		Bots:                 botList,
		RuntimeIDs:           idsCopy,
		LockedIDs:            lockedIDs,
		SelectionID:          room.selectionID,
		SelectionRemainingMS: remMS,
		SceneID:              room.sceneID,
		MatchUUID:            room.matchUUID,
		LoadedProgress:       progCopy,
		ReadyHumans:          readyCopy,
		BarrierOpened:        room.barrierOpened,
	}
}

// GetPeer returns a connected peer's profile snapshot if currently connected.
func (h *Hub) GetPeer(profileID int64) (PeerProfile, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	p := h.peers[profileID]
	if p == nil || !p.connected {
		return PeerProfile{}, false
	}
	return p.profile.Clone(), true
}

// IsIdle reports whether profileID is connected and currently idle in the lobby.
func (h *Hub) IsIdle(profileID int64) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	p := h.peers[profileID]
	return p != nil && p.connected && h.statusLocked(p) == "lobby"
}

// ListIdlePeers returns connected peers currently in the lobby (not in a room, queue, or battle),
// excluding excludeProfileID, sorted by ProfileID.
func (h *Hub) ListIdlePeers(excludeProfileID int64) []PeerProfile {
	h.mu.Lock()
	defer h.mu.Unlock()

	var out []PeerProfile
	for pid, p := range h.peers {
		if !p.connected || pid == excludeProfileID {
			continue
		}
		if h.statusLocked(p) == "lobby" {
			out = append(out, p.profile.Clone())
		}
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].ProfileID < out[j].ProfileID
	})
	return out
}

// ListConnectedPeers returns all connected peers (including peers in rooms, queues, or battles),
// excluding excludeProfileID if excludeProfileID > 0, sorted by ProfileID.
func (h *Hub) ListConnectedPeers(excludeProfileID int64) []PeerProfile {
	h.mu.Lock()
	defer h.mu.Unlock()

	var out []PeerProfile
	for pid, p := range h.peers {
		if !p.connected || (excludeProfileID > 0 && pid == excludeProfileID) {
			continue
		}
		out = append(out, p.profile.Clone())
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].ProfileID < out[j].ProfileID
	})
	return out
}

// FindPeerByName returns a connected peer matching name (case-insensitive) and its hub status.
func (h *Hub) FindPeerByName(name string) (PeerProfile, string, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()

	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return PeerProfile{}, "", false
	}
	for _, p := range h.peers {
		if p.connected && strings.EqualFold(p.profile.Name, trimmed) {
			return p.profile.Clone(), h.statusLocked(p), true
		}
	}
	return PeerProfile{}, "", false
}

// PeerName returns the current name for profileID if registered.
func (h *Hub) PeerName(profileID int64) string {
	h.mu.Lock()
	defer h.mu.Unlock()
	if p := h.peers[profileID]; p != nil {
		return p.profile.Name
	}
	return ""
}

// ChatRecipients returns human profile IDs in the same room as profileID.
// When sameCampOnly is true, only humans with the same camp as profileID are returned.
// Returns (nil, false) if profileID is not currently in a room.
func (h *Hub) ChatRecipients(profileID int64, sameCampOnly bool) ([]int64, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()

	roomID, ok := h.membership[profileID]
	if !ok {
		return nil, false
	}
	room := h.rooms[roomID]
	if room == nil {
		return nil, false
	}
	seats := humanSeats(room)
	senderCamp := 0
	found := false
	for _, s := range seats {
		if s.accountID == profileID {
			senderCamp = s.camp
			found = true
			break
		}
	}
	if !found {
		return nil, false
	}
	ids := make([]int64, 0, len(seats))
	for _, s := range seats {
		if !sameCampOnly || s.camp == senderCamp {
			ids = append(ids, s.accountID)
		}
	}
	return ids, true
}

func humanSeats(room *roomRecord) []*seatRecord {
	var out []*seatRecord
	for _, s := range room.seats {
		if s != nil && s.kind == SeatHuman {
			out = append(out, s)
		}
	}
	return out
}

func defaultRoomCode() int {
	n, err := rand.Int(rand.Reader, big.NewInt(900000))
	if err != nil {
		return 100000
	}
	return 100000 + int(n.Int64())
}

func randomHex(numBytes int) string {
	b := make([]byte, numBytes)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
