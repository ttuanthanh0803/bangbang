package rooms

import (
	"encoding/binary"
	"errors"
	"fmt"
	"sort"

	"github.com/bangbang/server-go/internal/protocol"
)

// ParsePrebattleSelect decodes C215 (<IIIB: sceneID, tankID, container, roomType),
// rejecting any trailing non-zero bytes matching prebattle_selection.select.
func ParsePrebattleSelect(payload []byte) (sceneID, tankID, container uint32, roomType uint8, err error) {
	if len(payload) < 13 {
		return 0, 0, 0, 0, errors.New("invalid C215 select-tank packet")
	}
	for _, b := range payload[13:] {
		if b != 0 {
			return 0, 0, 0, 0, errors.New("invalid C215 trailing non-zero byte")
		}
	}
	sceneID = binary.LittleEndian.Uint32(payload[0:4])
	tankID = binary.LittleEndian.Uint32(payload[4:8])
	container = binary.LittleEndian.Uint32(payload[8:12])
	roomType = payload[12]
	return sceneID, tankID, container, roomType, nil
}

// BeginSelection validates that all human seats are ready and transitions room from waiting to selecting.
func (h *Hub) BeginSelection(profileID int64, generation string) (RoomData, error) {
	h.mu.Lock()
	defer h.mu.Unlock()

	if _, err := h.requirePeerLocked(profileID, generation, true); err != nil {
		return RoomData{}, err
	}
	room, err := h.requireRoomForLocked(profileID)
	if err != nil {
		return RoomData{}, err
	}
	if room.ownerID != profileID {
		return RoomData{}, newRoomError("owner_required", "Chỉ chủ phòng được thực hiện thao tác này.")
	}
	if room.phase != PhaseWaiting {
		return RoomData{}, newRoomError("room_started", "Phòng đang chọn xe hoặc đang trong trận.")
	}
	if room.config.PartyRoom {
		return RoomData{}, newRoomError("pvp_match_required", "Hãy bấm Bắt đầu để ghép trận ngẫu nhiên.")
	}
	if err := h.startSelectionLocked(room, profileID); err != nil {
		return RoomData{}, err
	}
	return h.roomDataLocked(room), nil
}

func (h *Hub) startSelectionLocked(room *roomRecord, actorID int64) error {
	humans := humanSeats(room)
	hasCamp1, hasCamp2 := false, false
	for i := 0; i < 5; i++ {
		if room.seats[i] != nil {
			hasCamp1 = true
			break
		}
	}
	for i := 5; i < 10; i++ {
		if room.seats[i] != nil {
			hasCamp2 = true
			break
		}
	}
	if !hasCamp1 || (!hasCamp2 && room.config.RoomType != 3) {
		return newRoomError("empty_team", "Mỗi phe cần ít nhất một người hoặc bot để bắt đầu.")
	}
	if room.config.RoomType == 3 && room.config.MinPlayers > 0 && len(humans) < room.config.MinPlayers {
		return newRoomError("not_enough_players", fmt.Sprintf("Cần ít nhất %d người chơi để bắt đầu phụ bản team.", room.config.MinPlayers))
	}
	for _, s := range humans {
		if !s.connected || (s.accountID != room.ownerID && !s.ready) {
			return newRoomError("players_not_ready", "Hãy chờ tất cả người chơi sẵn sàng.")
		}
	}
	if room.config.RoomType != 3 && (room.config.RandomMap || room.config.MapID == 0) {
		rolled := PickRandomPvPMap(0)
		room.config.MapID = rolled.MapID
		room.config.ModeKey = rolled.ModeKey
	}
	now := h.clk.Now()
	room.phase = PhaseSelecting
	room.selectionDeadline = now.Add(h.selectTimeout)
	room.selectionID = randomHex(12)
	room.locked = make(map[int64]bool)
	room.runtimeIDs = assignRuntimeIDs(room)
	room.loadedProgress = make(map[int64]int, len(humans))
	room.readyHumans = make(map[int64]bool, len(humans))
	room.barrierOpened = false
	room.sceneID = 0
	room.matchUUID = ""

	for _, s := range humans {
		s.ready = false
		h.restorePeerPrimaryLocked(s.accountID)
		if peer := h.peers[s.accountID]; peer != nil {
			peer.profile.MatchTankUUID = peer.profile.SelectedTankUUID
			peer.public = peer.profile.Public()
			s.public = peer.public
			s.profile = peer.profile.Clone()
		}
	}
	h.changedLocked(room, "selection_started", actorID, false)
	h.broadcastRoomLocked(room, PeerEvent{Kind: "selection_started", RoomID: room.roomID})
	return nil
}

// SelectTank validates C215 selection for a match without mutating the persistent garage SelectedTankUUID.
func (h *Hub) SelectTank(
	profileID int64,
	generation string,
	payload []byte,
	garage []protocol.GarageTank,
	supported map[int]bool,
	externalForTank func(tankID int, level int) int,
) (RoomData, protocol.GarageTank, error) {
	sceneID, tankID, container, roomType, err := ParsePrebattleSelect(payload)
	if err != nil {
		return RoomData{}, protocol.GarageTank{}, err
	}

	h.mu.Lock()
	defer h.mu.Unlock()

	peer, err := h.requirePeerLocked(profileID, generation, true)
	if err != nil {
		return RoomData{}, protocol.GarageTank{}, err
	}
	room, err := h.requireRoomForLocked(profileID)
	if err != nil {
		return RoomData{}, protocol.GarageTank{}, err
	}
	now := h.clk.Now()
	if room.phase != PhaseSelecting || room.locked[profileID] || !now.Before(room.selectionDeadline) {
		return RoomData{}, protocol.GarageTank{}, newRoomError("selection_locked", "Lượt chọn xe đã được khóa.")
	}
	if sceneID != room.roomID || int(roomType) != room.config.RoomType {
		return RoomData{}, protocol.GarageTank{}, newRoomError("invalid_scene", "Select-tank scene/type mismatch")
	}
	if container != 0 || !supported[int(tankID)] {
		return RoomData{}, protocol.GarageTank{}, newRoomError("invalid_tank", "Select-tank requires an owned, supported tank")
	}
	var chosen *protocol.GarageTank
	for i := range garage {
		if garage[i].TankID == tankID && garage[i].ContType == 0 {
			chosen = &garage[i]
			break
		}
	}
	if chosen == nil {
		return RoomData{}, protocol.GarageTank{}, newRoomError("invalid_tank", "Select-tank requires an owned, supported tank")
	}

	// Update ONLY match-scoped tank fields; NEVER overwrite peer.profile.SelectedTankUUID!
	extID := int(chosen.ExternalID)
	if extID == 0 && externalForTank != nil {
		extID = externalForTank(int(chosen.TankID), int(chosen.Level))
	}
	peer.profile.TankID = int(chosen.TankID)
	peer.profile.TankLevel = int(chosen.Level)
	peer.profile.TankStrength = int(chosen.StthLevel)
	peer.profile.ExternalID = extID
	peer.profile.HaloID = int(chosen.HaloID)
	peer.profile.SkinFrameType = int(chosen.SkinFrameType)
	peer.profile.MatchTankUUID = chosen.UUID
	peer.public = peer.profile.Public()

	for _, s := range humanSeats(room) {
		if s.accountID == profileID {
			s.public = peer.public
			s.profile = peer.profile.Clone()
			break
		}
	}
	h.changedLocked(room, "selection_changed", profileID, false)
	h.broadcastRoomLocked(room, PeerEvent{
		Kind:      "selection_changed",
		RoomID:    room.roomID,
		AccountID: profileID,
		Locked:    false,
	})
	return h.roomDataLocked(room), *chosen, nil
}

// RefreshSelectingTank refreshes a peer's match-selected tank stats/cosmetics in PhaseSelecting
// after an in-selection upgrade/strengthen/skin/halo change without overwriting MatchTankUUID.
func (h *Hub) RefreshSelectingTank(
	profileID int64,
	generation string,
	garage []protocol.GarageTank,
	externalForTank func(tankID int, level int) int,
) (RoomData, protocol.GarageTank, bool, error) {
	h.mu.Lock()
	defer h.mu.Unlock()

	peer, err := h.requirePeerLocked(profileID, generation, true)
	if err != nil {
		return RoomData{}, protocol.GarageTank{}, false, err
	}
	room, err := h.requireRoomForLocked(profileID)
	if err != nil {
		return RoomData{}, protocol.GarageTank{}, false, err
	}
	now := h.clk.Now()
	if room.phase != PhaseSelecting || room.locked[profileID] || !now.Before(room.selectionDeadline) {
		return RoomData{}, protocol.GarageTank{}, false, nil
	}
	targetUUID := peer.profile.MatchTankUUID
	if targetUUID == "" {
		targetUUID = peer.profile.SelectedTankUUID
	}
	var chosen *protocol.GarageTank
	for i := range garage {
		if garage[i].UUID == targetUUID && garage[i].ContType == 0 {
			chosen = &garage[i]
			break
		}
	}
	if chosen == nil {
		return RoomData{}, protocol.GarageTank{}, false, nil
	}
	extID := int(chosen.ExternalID)
	if extID == 0 && externalForTank != nil {
		extID = externalForTank(int(chosen.TankID), int(chosen.Level))
	}
	peer.profile.TankID = int(chosen.TankID)
	peer.profile.TankLevel = int(chosen.Level)
	peer.profile.TankStrength = int(chosen.StthLevel)
	peer.profile.ExternalID = extID
	peer.profile.HaloID = int(chosen.HaloID)
	peer.profile.SkinFrameType = int(chosen.SkinFrameType)
	peer.public = peer.profile.Public()

	for _, s := range humanSeats(room) {
		if s.accountID == profileID {
			s.public = peer.public
			s.profile = peer.profile.Clone()
			break
		}
	}
	h.changedLocked(room, "selection_changed", profileID, false)
	h.broadcastRoomLocked(room, PeerEvent{
		Kind:      "selection_changed",
		RoomID:    room.roomID,
		AccountID: profileID,
		Locked:    false,
	})
	return h.roomDataLocked(room), *chosen, true, nil
}

// LockSelection marks a player locked in prebattle; when all human seats are locked,
// the room transitions into PhaseLoading and returns startedLoading=true.
func (h *Hub) LockSelection(profileID int64, generation string, roomID uint32) (RoomData, bool, error) {
	h.mu.Lock()
	defer h.mu.Unlock()

	if _, err := h.requirePeerLocked(profileID, generation, true); err != nil {
		return RoomData{}, false, err
	}
	room, err := h.requireRoomForLocked(profileID)
	if err != nil {
		return RoomData{}, false, err
	}
	if roomID != room.roomID {
		return RoomData{}, false, newRoomError("invalid_scene", "Mã phòng chọn xe không khớp.")
	}
	if room.phase != PhaseSelecting {
		if room.phase == PhaseLoading || room.phase == PhaseBattle {
			return h.roomDataLocked(room), true, nil
		}
		return RoomData{}, false, newRoomError("selection_locked", "Phòng đã khóa chọn xe.")
	}
	if !room.locked[profileID] {
		room.locked[profileID] = true
		for _, s := range humanSeats(room) {
			if s.accountID == profileID {
				s.ready = true
				break
			}
		}
		h.changedLocked(room, "selection_locked", profileID, false)
		h.broadcastRoomLocked(room, PeerEvent{
			Kind:      "selection_changed",
			RoomID:    room.roomID,
			AccountID: profileID,
			Locked:    true,
		})
	}
	startedLoading := false
	if h.selectionDoneLocked(room) {
		h.enterLoadingLocked(room)
		startedLoading = true
	}
	return h.roomDataLocked(room), startedLoading, nil
}

func (h *Hub) selectionDoneLocked(room *roomRecord) bool {
	if room.phase != PhaseSelecting {
		return false
	}
	if !h.clk.Now().Before(room.selectionDeadline) {
		return true
	}
	for _, s := range humanSeats(room) {
		if !room.locked[s.accountID] {
			return false
		}
	}
	return true
}

func (h *Hub) enterLoadingLocked(room *roomRecord) {
	if room.phase == PhaseLoading || room.phase == PhaseBattle {
		return
	}
	humans := humanSeats(room)
	room.phase = PhaseLoading
	room.sceneID = room.roomID
	room.matchUUID = randomHex(16)
	room.loadingStartedAt = h.clk.Now()
	room.barrierOpened = false
	room.loadedProgress = make(map[int64]int, len(humans))
	room.readyHumans = make(map[int64]bool, len(humans))
	for _, s := range humans {
		room.loadedProgress[s.accountID] = 0
		room.readyHumans[s.accountID] = false
		s.ready = true
	}
	h.changedLocked(room, "loading_started", 0, false)
	h.broadcastRoomLocked(room, PeerEvent{Kind: "loading_started", RoomID: room.roomID})
}

// RestorePrimaryTank restores peer's match tank back to SelectedTankUUID if changed during prebattle.
func RestorePrimaryTank(p *PeerProfile, garage []protocol.GarageTank, externalForTank func(tankID int, level int) int) {
	if p == nil || p.MatchTankUUID == "" {
		return
	}
	p.MatchTankUUID = ""
	for _, g := range garage {
		if g.UUID == p.SelectedTankUUID && g.ContType == 0 {
			p.TankID = int(g.TankID)
			p.TankLevel = int(g.Level)
			p.TankStrength = int(g.StthLevel)
			extID := int(g.ExternalID)
			if extID == 0 && externalForTank != nil {
				extID = externalForTank(int(g.TankID), int(g.Level))
			}
			p.ExternalID = extID
			p.HaloID = int(g.HaloID)
			p.SkinFrameType = int(g.SkinFrameType)
			return
		}
	}
}

func assignRuntimeIDs(room *roomRecord) map[int64]int {
	var occupied []*seatRecord
	for _, s := range room.seats {
		if s != nil {
			occupied = append(occupied, s)
		}
	}
	sort.SliceStable(occupied, func(i, j int) bool {
		iNotOwner := occupied[i].accountID != room.ownerID
		jNotOwner := occupied[j].accountID != room.ownerID
		if iNotOwner != jNotOwner {
			return !iNotOwner
		}
		return occupied[i].slot < occupied[j].slot
	})
	out := make(map[int64]int, len(occupied))
	for idx, s := range occupied {
		out[s.accountID] = idx + 1
	}
	return out
}

func ceilRemainingMS(deadline, nowMS int64) int64 {
	diff := deadline - nowMS
	if diff <= 0 {
		return 0
	}
	return diff
}
