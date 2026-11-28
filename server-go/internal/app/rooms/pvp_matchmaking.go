package rooms

import (
	"fmt"
	"sort"
	"strconv"
	"time"

	"github.com/bangbang/server-go/internal/domain/bots"
	"github.com/bangbang/server-go/internal/domain/modes"
	"github.com/bangbang/server-go/internal/domain/ranked"
	"github.com/bangbang/server-go/internal/gamedata"
)

// CheckJoinAccess verifies password access for a waiting casual room identified by its 6-digit code.
func (h *Hub) CheckJoinAccess(code string, password uint32) (needPrompt bool, roomID uint32, roomType, mode uint8, err error) {
	h.mu.Lock()
	defer h.mu.Unlock()

	if !codeRegexp.MatchString(code) {
		return false, 0, 0, 0, newRoomError("invalid_code", "Mã phòng phải gồm 6 chữ số.")
	}
	rid64, _ := strconv.ParseUint(code, 10, 32)
	room := h.rooms[uint32(rid64)]
	if room == nil || room.ranked || room.config.EphemeralMatch {
		return false, 0, 0, 0, newRoomError("room_missing", "Không tìm thấy phòng chơi thường này.")
	}
	if h.isRoomInPvPQueueLocked(room.roomID) {
		return false, room.roomID, uint8(room.config.RoomType), uint8(room.config.Mode), newRoomError("room_matching", "Phòng đang ghép trận ngẫu nhiên.")
	}
	if room.phase != PhaseWaiting {
		return false, 0, 0, 0, newRoomError("room_started", "Phòng đang chọn xe hoặc đang trong trận.")
	}
	if room.config.Password != 0 && room.config.Password != password {
		if password == 0 {
			return true, room.roomID, uint8(room.config.RoomType), uint8(room.config.Mode), nil
		}
		return false, room.roomID, uint8(room.config.RoomType), uint8(room.config.Mode), newRoomError("wrong_password", "Mật khẩu phòng không đúng.")
	}
	return false, room.roomID, uint8(room.config.RoomType), uint8(room.config.Mode), nil
}

// SetMap updates the map in a waiting ROOM_FREELY/custom room (0 = Random PvP Map).
func (h *Hub) SetMap(profileID int64, generation string, mapID int) (RoomData, error) {
	h.mu.Lock()
	defer h.mu.Unlock()

	if _, err := h.requirePeerLocked(profileID, generation, true); err != nil {
		return RoomData{}, err
	}
	room, err := h.requireRoomForLocked(profileID)
	if err != nil {
		return RoomData{}, err
	}
	if err := requireWaitingLocked(room, true); err != nil {
		return RoomData{}, err
	}
	if room.ownerID != profileID {
		return RoomData{}, newRoomError("owner_required", "Chỉ chủ phòng được thực hiện thao tác này.")
	}
	if room.config.PartyRoom {
		return RoomData{}, newRoomError("party_map_locked", "Chế độ đấu ngẫu nhiên không thể tự chọn bản đồ.")
	}

	if room.config.RoomType == 3 {
		if _, _, pErr := modes.ResolvePvERequest(mapID); pErr != nil {
			return RoomData{}, newRoomError("invalid_map", pErr.Error())
		}
		room.config.MapID = mapID
		room.config.RandomMap = false
		room.config.Mode = 1
		room.config.ModeKey = "pve"
		h.changedLocked(room, "map_changed", profileID, true)
		return h.roomDataLocked(room), nil
	}

	if mapID == 0 {
		room.config.MapID = 0
		room.config.RandomMap = true
		room.config.Mode = 0
		room.config.ModeKey = "pk_robo"
	} else {
		info, ok := LookupCustomOrPvPMap(mapID)
		if !ok {
			return RoomData{}, newRoomError("invalid_map", "Bản đồ không được hỗ trợ.")
		}
		room.config.MapID = info.MapID
		room.config.RandomMap = false
		room.config.Mode = info.BattleMode
		room.config.ModeKey = info.ModeKey
	}
	h.changedLocked(room, "map_changed", profileID, true)
	return h.roomDataLocked(room), nil
}

// SetPassword updates the room password in a waiting casual room (0 clears password).
func (h *Hub) SetPassword(profileID int64, generation string, password uint32) (RoomData, error) {
	h.mu.Lock()
	defer h.mu.Unlock()

	if _, err := h.requirePeerLocked(profileID, generation, true); err != nil {
		return RoomData{}, err
	}
	room, err := h.requireRoomForLocked(profileID)
	if err != nil {
		return RoomData{}, err
	}
	if err := requireWaitingLocked(room, true); err != nil {
		return RoomData{}, err
	}
	if room.ownerID != profileID {
		return RoomData{}, newRoomError("owner_required", "Chỉ chủ phòng được thực hiện thao tác này.")
	}
	room.config.Password = password
	h.changedLocked(room, "password_changed", profileID, false)
	return h.roomDataLocked(room), nil
}

// AdjustMaxPlayers handles Flash ROPT_CLOSE (21) / ROPT_OPEN (22) by shrinking or expanding MaxPlayers.
func (h *Hub) AdjustMaxPlayers(profileID int64, generation string, closeSite bool) (RoomData, error) {
	h.mu.Lock()
	defer h.mu.Unlock()

	if _, err := h.requirePeerLocked(profileID, generation, true); err != nil {
		return RoomData{}, err
	}
	room, err := h.requireRoomForLocked(profileID)
	if err != nil {
		return RoomData{}, err
	}
	if err := requireWaitingLocked(room, true); err != nil {
		return RoomData{}, err
	}
	if room.ownerID != profileID {
		return RoomData{}, newRoomError("owner_required", "Chỉ chủ phòng được thực hiện thao tác này.")
	}
	step := 2
	maxCap := 10
	minCap := 2
	if room.config.PartyRoom || room.config.RoomType == 3 {
		step = 1
		maxCap = 5
		minCap = 1
	}
	if room.config.MinPlayers > minCap {
		minCap = room.config.MinPlayers
	}
	cur := room.config.MaxPlayers
	if cur <= 0 {
		cur = maxCap
	}
	if closeSite {
		next := cur - step
		if next < minCap {
			return RoomData{}, newRoomError("min_slots_reached", "Không thể đóng thêm vị trí trong phòng.")
		}
		if room.config.PartyRoom {
			if len(humanSeats(room)) > next {
				return RoomData{}, newRoomError("slot_occupied", "Vị trí đang có người chơi, không thể đóng.")
			}
		} else {
			perCamp := next / 2
			c1, c2 := 0, 0
			for _, s := range humanSeats(room) {
				if s.camp == 1 {
					c1++
				} else {
					c2++
				}
			}
			if c1 > perCamp || c2 > perCamp {
				return RoomData{}, newRoomError("slot_occupied", "Vị trí đang có người chơi, không thể đóng.")
			}
		}
		room.config.MaxPlayers = next
	} else {
		next := cur + step
		if next > maxCap {
			next = maxCap
		}
		room.config.MaxPlayers = next
	}
	h.changedLocked(room, "slots_changed", profileID, false)
	return h.roomDataLocked(room), nil
}

// JoinAsObserver joins an existing waiting/active custom room as an observer.
func (h *Hub) JoinAsObserver(profileID int64, generation string, roomID uint32) (RoomData, error) {
	h.mu.Lock()
	defer h.mu.Unlock()

	peer, err := h.requirePeerLocked(profileID, generation, true)
	if err != nil {
		return RoomData{}, err
	}
	if !h.availableLocked(peer) {
		return RoomData{}, newRoomError("player_busy", "Bạn đang ở trong phòng, trận hoặc hàng chờ.")
	}
	room := h.rooms[roomID]
	if room == nil || room.ranked || room.config.EphemeralMatch || room.config.PartyRoom {
		return RoomData{}, newRoomError("room_missing", "Phòng này không hỗ trợ chế độ khán giả.")
	}
	if room.phase != PhaseWaiting && room.phase != PhaseBattle {
		return RoomData{}, newRoomError("room_loading", "Phòng đang chọn xe hoặc đang tải trận, hãy thử lại sau.")
	}
	maxObs := room.maxObservers
	if maxObs == 0 {
		maxObs = 5
	}
	if len(room.observers) >= maxObs {
		return RoomData{}, newRoomError("observer_full", "Số lượng khán giả đã đầy.")
	}
	obs := h.newHumanSeatLocked(peer, 100+len(room.observers), false)
	obs.camp = 0
	obs.ready = false
	room.observers = append(room.observers, obs)
	h.membership[peer.profileID] = room.roomID
	h.changedLocked(room, "ob_joined", peer.profileID, false)
	return h.roomDataLocked(room), nil
}

// SwitchToObserver moves a waiting-room player into the room's observer list (ROPT_CHANGE_TO_OB=9).
func (h *Hub) SwitchToObserver(profileID int64, generation string) (RoomData, error) {
	h.mu.Lock()
	defer h.mu.Unlock()

	if _, err := h.requirePeerLocked(profileID, generation, true); err != nil {
		return RoomData{}, err
	}
	room, err := h.requireRoomForLocked(profileID)
	if err != nil {
		return RoomData{}, err
	}
	if err := requireWaitingLocked(room, true); err != nil {
		return RoomData{}, err
	}
	if room.ranked || room.config.PartyRoom {
		return RoomData{}, newRoomError("observer_unsupported", "Phòng này không hỗ trợ chế độ khán giả.")
	}
	maxObs := room.maxObservers
	if maxObs == 0 {
		maxObs = 5
	}
	if len(room.observers) >= maxObs {
		return RoomData{}, newRoomError("observer_full", "Số lượng khán giả đã đầy.")
	}
	var seat *seatRecord
	for _, s := range humanSeats(room) {
		if s.accountID == profileID {
			seat = s
			break
		}
	}
	if seat == nil {
		return RoomData{}, newRoomError("already_observer", "Bạn đang ở chế độ khán giả.")
	}
	if room.ownerID == profileID && len(humanSeats(room)) <= 1 {
		return RoomData{}, newRoomError("last_player", "Cần ít nhất một người chơi trong phòng.")
	}
	room.seats[seat.slot] = nil
	seat.slot = 100 + len(room.observers)
	seat.camp = 0
	seat.ready = false
	room.observers = append(room.observers, seat)
	if room.ownerID == profileID {
		rem := humanSeats(room)
		if len(rem) > 0 {
			room.ownerID = rem[0].accountID
			rem[0].ready = true
		}
	}
	h.changedLocked(room, "to_ob", profileID, false)
	return h.roomDataLocked(room), nil
}

// SwitchToNormal moves an observer into a player slot in PhaseWaiting (ROPT_CHANGE_TO_NORMAL=10).
func (h *Hub) SwitchToNormal(profileID int64, generation string) (RoomData, int, error) {
	h.mu.Lock()
	defer h.mu.Unlock()

	if _, err := h.requirePeerLocked(profileID, generation, true); err != nil {
		return RoomData{}, 0, err
	}
	room, err := h.requireRoomForLocked(profileID)
	if err != nil {
		return RoomData{}, 0, err
	}
	if err := requireWaitingLocked(room, true); err != nil {
		return RoomData{}, 0, err
	}
	obsIdx := -1
	var obs *seatRecord
	for i, o := range room.observers {
		if o != nil && o.accountID == profileID {
			obsIdx = i
			obs = o
			break
		}
	}
	if obs == nil {
		return RoomData{}, 0, newRoomError("not_observer", "Bạn đang ở vị trí người chơi.")
	}
	slot, err := h.joinSlotLocked(room, nil)
	if err != nil {
		return RoomData{}, 0, err
	}
	room.observers = append(room.observers[:obsIdx], room.observers[obsIdx+1:]...)
	camp := 1
	if slot >= 5 {
		camp = 2
	}
	obs.slot = slot
	obs.camp = camp
	obs.ready = profileID == room.ownerID
	room.seats[slot] = obs
	h.changedLocked(room, "to_normal", profileID, false)
	return h.roomDataLocked(room), camp, nil
}

// TransferOwner transfers room host ownership to another connected human member in PhaseWaiting.
func (h *Hub) TransferOwner(profileID int64, generation string, targetID int64) (RoomData, error) {
	h.mu.Lock()
	defer h.mu.Unlock()

	if _, err := h.requirePeerLocked(profileID, generation, true); err != nil {
		return RoomData{}, err
	}
	room, err := h.requireRoomForLocked(profileID)
	if err != nil {
		return RoomData{}, err
	}
	if err := requireWaitingLocked(room, true); err != nil {
		return RoomData{}, err
	}
	if room.ownerID != profileID {
		return RoomData{}, newRoomError("owner_required", "Chỉ chủ phòng được thực hiện thao tác này.")
	}
	if targetID == profileID {
		return h.roomDataLocked(room), nil
	}
	var targetSeat *seatRecord
	for _, s := range humanSeats(room) {
		if s.accountID == targetID && s.connected {
			targetSeat = s
			break
		}
	}
	if targetSeat == nil {
		return RoomData{}, newRoomError("member_missing", "Người chơi không còn trong phòng.")
	}
	room.ownerID = targetID
	targetSeat.ready = true
	h.cancelPvPForRoomLocked(room.roomID, true)
	h.changedLocked(room, "owner_changed", profileID, false)
	return h.roomDataLocked(room), nil
}

// SetRoomBattleMode updates the battle mode filter for a waiting ROOM_PVP party room if actor is owner.
func (h *Hub) SetRoomBattleMode(profileID int64, generation string, modeMask uint32) (RoomData, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()

	if _, err := h.requirePeerLocked(profileID, generation, true); err != nil {
		return RoomData{}, false
	}
	room, err := h.requireRoomForLocked(profileID)
	if err != nil || room.phase != PhaseWaiting || !room.config.PartyRoom || room.ownerID != profileID {
		return RoomData{}, false
	}
	room.config.Mode = int(modeMask)
	h.changedLocked(room, "mode_changed", profileID, false)
	return h.roomDataLocked(room), true
}

func (h *Hub) detachEphemeralSeatLocked(s *seatRecord, room *roomRecord) {
	if s == nil {
		return
	}
	room.seats[s.slot] = nil
	delete(room.locked, s.accountID)
	if h.membership[s.accountID] == room.roomID {
		delete(h.membership, s.accountID)
	}
	h.restorePeerPrimaryLocked(s.accountID)
}

func (h *Hub) restoreRoomAfterMatchLocked(room *roomRecord) {
	if room == nil {
		return
	}
	if room.config.PartyRoom || room.config.EphemeralMatch {
		for slot, s := range room.seats {
			if s != nil && s.kind == SeatBot && s.ephemeralBot {
				room.seats[slot] = nil
			}
		}
		if room.config.PartyRoom {
			room.config.MapID = 0
			room.config.RandomMap = true
			room.config.ModeKey = "pk_robo"
		}
		return
	}
	if room.config.RandomMap {
		room.config.MapID = 0
		room.config.Mode = 0
		room.config.ModeKey = "pk_robo"
	}
}

func (h *Hub) isRoomInPvPQueueLocked(roomID uint32) bool {
	if roomID == 0 {
		return false
	}
	if h.pvpQueue[fmt.Sprintf("room:%d", roomID)] != nil {
		return true
	}
	for _, res := range h.pvpReservations {
		for _, entry := range res.entries {
			if entry.roomID == roomID {
				return true
			}
		}
	}
	return false
}

// IsInRankQueue reports whether profileID is currently in the ranked matchmaking queue or reservation.
func (h *Hub) IsInRankQueue(profileID int64) bool {
	if h == nil {
		return false
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.reserved[profileID] != "" || h.queue[profileID] != nil
}

// IsInPvPQueue reports whether profileID is currently in the ROOM_PVP matchmaking queue or reservation.
func (h *Hub) IsInPvPQueue(profileID int64) bool {
	if h == nil {
		return false
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.pvpReserved[profileID] != "" || h.pvpQueueByPeer[profileID] != ""
}

// EnqueuePvP enters either a solo Hall player or a ready 1..5 player ROOM_PVP party room into PvP matchmaking.
// Returns all member profile IDs included in the queued entry.
func (h *Hub) EnqueuePvP(profileID int64, generation string) ([]int64, error) {
	h.mu.Lock()
	defer h.mu.Unlock()

	peer, err := h.requirePeerLocked(profileID, generation, true)
	if err != nil {
		return nil, err
	}
	if key := h.pvpQueueByPeer[profileID]; key != "" {
		if existing := h.pvpQueue[key]; existing != nil {
			return append([]int64(nil), existing.memberIDs...), nil
		}
	}
	if resID := h.pvpReserved[profileID]; resID != "" {
		if res := h.pvpReservations[resID]; res != nil {
			return []int64{profileID}, nil
		}
	}

	rid, inRoom := h.membership[profileID]
	if !inRoom || rid == 0 {
		if !h.availableLocked(peer) {
			return nil, newRoomError("player_busy", "Hãy rời phòng hoặc hàng chờ hiện tại trước khi ghép trận.")
		}
		key := fmt.Sprintf("solo:%d", profileID)
		h.pvpQueue[key] = &pvpQueueEntry{
			key:        key,
			roomID:     0,
			memberIDs:  []int64{profileID},
			memberGens: map[int64]string{profileID: peer.generation},
			modeMask:   peer.profile.BattleMode,
			queuedAt:   h.clk.Now(),
		}
		h.pvpQueueByPeer[profileID] = key
		h.emitLocked(profileID, PeerEvent{Kind: "queue_changed"})
		h.broadcastPresenceLocked()
		return []int64{profileID}, nil
	}

	room := h.rooms[rid]
	if room == nil || room.ranked || !room.config.PartyRoom {
		return nil, newRoomError("invalid_room_type", "Phòng hiện tại không hỗ trợ ghép trận ngẫu nhiên.")
	}
	if room.phase != PhaseWaiting {
		return nil, newRoomError("room_started", "Phòng đang chọn xe hoặc đang trong trận.")
	}
	if room.ownerID != profileID {
		return nil, newRoomError("owner_required", "Chỉ chủ phòng được bắt đầu ghép trận.")
	}
	humans := humanSeats(room)
	if len(humans) == 0 || len(humans) > 5 {
		return nil, newRoomError("invalid_party_size", "Đội hình ghép trận phải từ 1 đến 5 người.")
	}
	memberIDs := make([]int64, 0, len(humans))
	memberGens := make(map[int64]string, len(humans))
	for _, s := range humans {
		if !s.connected || (s.accountID != room.ownerID && !s.ready) {
			return nil, newRoomError("players_not_ready", "Hãy chờ tất cả người chơi sẵn sàng.")
		}
		p := h.peers[s.accountID]
		if p == nil || !p.connected {
			return nil, newRoomError("players_not_ready", "Hãy chờ tất cả người chơi kết nối.")
		}
		memberIDs = append(memberIDs, s.accountID)
		memberGens[s.accountID] = p.generation
	}
	modeMask := uint32(0)
	if room.config.Mode > 0 {
		modeMask = uint32(room.config.Mode)
	} else {
		modeMask = peer.profile.BattleMode
	}
	key := fmt.Sprintf("room:%d", room.roomID)
	h.pvpQueue[key] = &pvpQueueEntry{
		key:        key,
		roomID:     room.roomID,
		memberIDs:  memberIDs,
		memberGens: memberGens,
		modeMask:   modeMask,
		queuedAt:   h.clk.Now(),
	}
	for _, pid := range memberIDs {
		h.pvpQueueByPeer[pid] = key
		h.emitLocked(pid, PeerEvent{Kind: "queue_changed"})
	}
	h.broadcastPresenceLocked()
	return memberIDs, nil
}

// CancelPvP removes a peer (and their party room if any) from the PvP queue or pending reservation.
// Returns all affected member IDs of the cancelled entry and whether anything was cancelled.
func (h *Hub) CancelPvP(profileID int64, generation string) ([]int64, bool, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, err := h.requirePeerLocked(profileID, generation, true); err != nil {
		return nil, false, err
	}
	ids, changed := h.cancelPvPLocked(profileID, false)
	return ids, changed, nil
}

func (h *Hub) cancelPvPForRoomLocked(roomID uint32, emitNotify bool) []int64 {
	key := fmt.Sprintf("room:%d", roomID)
	if entry := h.pvpQueue[key]; entry != nil {
		delete(h.pvpQueue, key)
		for _, pid := range entry.memberIDs {
			delete(h.pvpQueueByPeer, pid)
			h.emitLocked(pid, PeerEvent{Kind: "queue_changed"})
			if emitNotify {
				h.emitLocked(pid, PeerEvent{Kind: "pvp_queue_cancelled", RoomID: roomID})
			}
		}
		h.broadcastPresenceLocked()
		return append([]int64(nil), entry.memberIDs...)
	}
	for resID, res := range h.pvpReservations {
		for _, entry := range res.entries {
			if entry.roomID == roomID {
				return h.cancelPvPReservationLocked(resID, entry.key, emitNotify)
			}
		}
	}
	return nil
}

func (h *Hub) cancelPvPLocked(profileID int64, emitNotify bool) ([]int64, bool) {
	if key := h.pvpQueueByPeer[profileID]; key != "" {
		if entry := h.pvpQueue[key]; entry != nil {
			delete(h.pvpQueue, key)
			for _, pid := range entry.memberIDs {
				delete(h.pvpQueueByPeer, pid)
				h.emitLocked(pid, PeerEvent{Kind: "queue_changed"})
				if emitNotify && pid != profileID {
					h.emitLocked(pid, PeerEvent{Kind: "pvp_queue_cancelled", RoomID: entry.roomID})
				}
			}
			h.broadcastPresenceLocked()
			return append([]int64(nil), entry.memberIDs...), true
		}
		delete(h.pvpQueueByPeer, profileID)
	}
	if resID := h.pvpReserved[profileID]; resID != "" {
		if res := h.pvpReservations[resID]; res != nil {
			var targetKey string
			for _, entry := range res.entries {
				for _, pid := range entry.memberIDs {
					if pid == profileID {
						targetKey = entry.key
						break
					}
				}
				if targetKey != "" {
					break
				}
			}
			ids := h.cancelPvPReservationLocked(resID, targetKey, emitNotify)
			return ids, true
		}
		delete(h.pvpReserved, profileID)
	}
	return nil, false
}

func (h *Hub) cancelPvPReservationLocked(resID, cancelKey string, emitNotify bool) []int64 {
	res := h.pvpReservations[resID]
	if res == nil {
		return nil
	}
	delete(h.pvpReservations, resID)
	var cancelledIDs []int64
	for _, entry := range res.entries {
		for _, pid := range entry.memberIDs {
			delete(h.pvpReserved, pid)
		}
		if entry.key == cancelKey {
			cancelledIDs = append(cancelledIDs, entry.memberIDs...)
			for _, pid := range entry.memberIDs {
				h.emitLocked(pid, PeerEvent{Kind: "queue_changed"})
				if emitNotify {
					h.emitLocked(pid, PeerEvent{Kind: "pvp_queue_cancelled", RoomID: entry.roomID})
				}
			}
			continue
		}
		// Re-queue the unaffected opposing entry.
		if h.isPvPEntryValidLocked(&entry) {
			cp := entry
			h.pvpQueue[entry.key] = &cp
			for _, pid := range entry.memberIDs {
				h.pvpQueueByPeer[pid] = entry.key
				h.emitLocked(pid, PeerEvent{Kind: "queue_changed"})
			}
		}
	}
	h.broadcastPresenceLocked()
	return cancelledIDs
}

func (h *Hub) sweepPvPQueueLocked(now time.Time) {
	for key, entry := range h.pvpQueue {
		if !h.isPvPEntryValidLocked(entry) {
			delete(h.pvpQueue, key)
			for _, pid := range entry.memberIDs {
				delete(h.pvpQueueByPeer, pid)
				h.emitLocked(pid, PeerEvent{Kind: "pvp_queue_cancelled", RoomID: entry.roomID})
			}
		}
	}
	for id, res := range h.pvpReservations {
		if !now.Before(res.createdAt.Add(h.reservationTTL)) {
			h.releasePvPGroupLocked(id)
		}
	}
}

func (h *Hub) isPvPEntryValidLocked(entry *pvpQueueEntry) bool {
	if entry == nil || len(entry.memberIDs) == 0 {
		return false
	}
	if entry.roomID == 0 {
		pid := entry.memberIDs[0]
		p := h.peers[pid]
		return p != nil && p.connected && p.generation == entry.memberGens[pid] && h.membership[pid] == 0
	}
	room := h.rooms[entry.roomID]
	if room == nil || room.phase != PhaseWaiting || !room.config.PartyRoom {
		return false
	}
	for _, pid := range entry.memberIDs {
		p := h.peers[pid]
		if p == nil || !p.connected || p.generation != entry.memberGens[pid] || h.membership[pid] != room.roomID {
			return false
		}
	}
	return true
}

// ClaimPvPGroups atomically reserves compatible ROOM_PVP pairs immediately, or solo/party vs bots after PvPWait.
func (h *Hub) ClaimPvPGroups() []PvPReservation {
	h.mu.Lock()
	defer h.mu.Unlock()

	now := h.clk.Now()
	h.sweepPvPQueueLocked(now)
	if len(h.pvpQueue) == 0 {
		return nil
	}

	pending := make([]pvpQueueEntry, 0, len(h.pvpQueue))
	for _, e := range h.pvpQueue {
		pending = append(pending, *e)
	}
	sort.SliceStable(pending, func(i, j int) bool {
		if !pending[i].queuedAt.Equal(pending[j].queuedAt) {
			return pending[i].queuedAt.Before(pending[j].queuedAt)
		}
		return pending[i].key < pending[j].key
	})

	used := make([]bool, len(pending))
	var out []PvPReservation
	for i := 0; i < len(pending); i++ {
		if used[i] {
			continue
		}
		a := pending[i]
		partnerIdx := -1
		var commonMask uint32
		for j := i + 1; j < len(pending); j++ {
			if used[j] {
				continue
			}
			if mask, ok := CompatibleModeMasks(a.modeMask, pending[j].modeMask); ok {
				partnerIdx = j
				commonMask = mask
				break
			}
		}

		var entries []pvpQueueEntry
		if partnerIdx >= 0 {
			used[i] = true
			used[partnerIdx] = true
			b := pending[partnerIdx]
			if a.roomID == 0 && b.roomID != 0 {
				a, b = b, a
			}
			entries = []pvpQueueEntry{a, b}
		} else if !now.Before(a.queuedAt.Add(h.pvpWait)) {
			used[i] = true
			commonMask = EffectiveModeBits(a.modeMask)
			entries = []pvpQueueEntry{a}
		} else {
			continue
		}

		ident := "pvp-" + randomHex(12)
		team1IDs := append([]int64(nil), entries[0].memberIDs...)
		var team2IDs []int64
		if len(entries) > 1 {
			team2IDs = append([]int64(nil), entries[1].memberIDs...)
		}
		acctIDs := make([]int64, 0, len(team1IDs)+len(team2IDs))
		acctIDs = append(acctIDs, team1IDs...)
		acctIDs = append(acctIDs, team2IDs...)

		resRec := &pvpReservationRecord{
			reservationID: ident,
			entries:       entries,
			team1IDs:      team1IDs,
			team2IDs:      team2IDs,
			hostRoomID:    entries[0].roomID,
			coordinatorID: team1IDs[0],
			modeMask:      commonMask,
			createdAt:     now,
		}
		h.pvpReservations[ident] = resRec
		for _, e := range entries {
			delete(h.pvpQueue, e.key)
			for _, pid := range e.memberIDs {
				delete(h.pvpQueueByPeer, pid)
				h.pvpReserved[pid] = ident
				h.emitLocked(pid, PeerEvent{Kind: "queue_changed"})
			}
		}
		out = append(out, PvPReservation{
			ReservationID: ident,
			AccountIDs:    acctIDs,
			Team1IDs:      team1IDs,
			Team2IDs:      team2IDs,
			HostRoomID:    entries[0].roomID,
			CoordinatorID: team1IDs[0],
			ModeMask:      commonMask,
		})
	}
	if len(out) > 0 {
		h.broadcastPresenceLocked()
	}
	return out
}

// CreatePvPMatch materializes a PvPReservation into a 5v5 ROOM_PVP match using RoomScopePublicPvP bots
// and starts prebattle tank selection immediately.
func (h *Hub) CreatePvPMatch(reservationID string, botPool []BotSpec) (RoomData, error) {
	h.mu.Lock()
	defer h.mu.Unlock()

	res := h.pvpReservations[reservationID]
	if res == nil {
		return RoomData{}, newRoomError("reservation_expired", "Lượt ghép trận đã thay đổi.")
	}
	for _, e := range res.entries {
		if !h.isPvPEntryValidLocked(&e) {
			return RoomData{}, newRoomError("reservation_expired", "Người chơi đã đổi trạng thái ghép trận.")
		}
	}

	mapInfo := PickRandomPvPMap(res.modeMask)
	var room *roomRecord
	var guestRoomID uint32
	if len(res.entries) > 1 {
		guestRoomID = res.entries[1].roomID
	}
	if res.hostRoomID != 0 {
		room = h.rooms[res.hostRoomID]
		if room == nil || room.phase != PhaseWaiting {
			return RoomData{}, newRoomError("reservation_expired", "Phòng ghép trận không còn khả dụng.")
		}
		room.config.MapID = mapInfo.MapID
		room.config.ModeKey = mapInfo.ModeKey
		room.config.RandomMap = false
		for idx, pid := range res.team2IDs {
			if idx >= 5 {
				break
			}
			peer := h.peers[pid]
			slot := 5 + idx
			seat := h.newHumanSeatLocked(peer, slot, true)
			seat.ephemeralGuest = true
			room.seats[slot] = seat
			h.membership[pid] = room.roomID
		}
	} else {
		cfg := RoomConfig{
			Name:           "Đấu Ngẫu Nhiên",
			MapID:          mapInfo.MapID,
			Mode:           mapInfo.BattleMode,
			ModeKey:        mapInfo.ModeKey,
			RoomType:       2,
			MaxPlayers:     10,
			MinPlayers:     2,
			EphemeralMatch: true,
			BotAICamps:     map[int]string{1: bots.PolicyLegacy, 2: bots.PolicyLegacy},
		}
		var err error
		room, err = h.newRoomLocked(cfg, false)
		if err != nil {
			return RoomData{}, err
		}
		room.ownerID = res.team1IDs[0]
		for idx, pid := range res.team1IDs {
			if idx >= 5 {
				break
			}
			peer := h.peers[pid]
			room.seats[idx] = h.newHumanSeatLocked(peer, idx, true)
		}
		for idx, pid := range res.team2IDs {
			if idx >= 5 {
				break
			}
			peer := h.peers[pid]
			room.seats[5+idx] = h.newHumanSeatLocked(peer, 5+idx, true)
		}
		h.rooms[room.roomID] = room
		for _, pid := range append(append([]int64(nil), res.team1IDs...), res.team2IDs...) {
			h.membership[pid] = room.roomID
		}
	}

	// Fill remaining empty slots up to 5v5 with standard public PvP bots (ADR-0008).
	botIdx := 0
	for slot := 0; slot < 10; slot++ {
		if room.seats[slot] != nil {
			continue
		}
		if botIdx >= len(botPool) {
			break
		}
		b := botPool[botIdx]
		botIdx++
		if slot < 5 {
			b.Camp = 1
			b.Side = "allies"
		} else {
			b.Camp = 2
			b.Side = "enemies"
		}
		seat, err := h.newBotSeatLocked(room, b, slot)
		if err != nil {
			return RoomData{}, err
		}
		seat.ephemeralBot = true
		room.seats[slot] = seat
	}

	if err := h.startSelectionLocked(room, room.ownerID); err != nil {
		if room.config.EphemeralMatch {
			delete(h.rooms, room.roomID)
			for _, pid := range res.team1IDs {
				delete(h.membership, pid)
			}
			for _, pid := range res.team2IDs {
				delete(h.membership, pid)
			}
		} else {
			for _, s := range humanSeats(room) {
				if s.ephemeralGuest {
					room.seats[s.slot] = nil
					if guestRoomID != 0 {
						h.membership[s.accountID] = guestRoomID
					} else {
						delete(h.membership, s.accountID)
					}
				}
			}
			h.restoreRoomAfterMatchLocked(room)
		}
		return RoomData{}, err
	}
	if res.hostRoomID != 0 && guestRoomID != 0 {
		if guestRoom := h.rooms[guestRoomID]; guestRoom != nil {
			delete(h.rooms, guestRoom.roomID)
			for id, inv := range h.invites {
				if inv.roomID == guestRoom.roomID {
					delete(h.invites, id)
					h.emitLocked(inv.toID, PeerEvent{Kind: "invitation_changed"})
				}
			}
		}
	}
	for _, e := range res.entries {
		for _, pid := range e.memberIDs {
			delete(h.pvpReserved, pid)
			h.emitLocked(pid, PeerEvent{Kind: "queue_changed"})
		}
	}
	delete(h.pvpReservations, reservationID)
	h.changedLocked(room, "pvp_matched", room.ownerID, false)
	return h.roomDataLocked(room), nil
}

// ReleasePvPGroup returns reserved PvP entries back to the queue if match creation failed.
func (h *Hub) ReleasePvPGroup(reservationID string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.releasePvPGroupLocked(reservationID)
}

func (h *Hub) releasePvPGroupLocked(reservationID string) bool {
	res := h.pvpReservations[reservationID]
	if res == nil {
		return false
	}
	delete(h.pvpReservations, reservationID)
	for _, e := range res.entries {
		for _, pid := range e.memberIDs {
			delete(h.pvpReserved, pid)
		}
		if h.isPvPEntryValidLocked(&e) {
			cp := e
			h.pvpQueue[e.key] = &cp
			for _, pid := range e.memberIDs {
				h.pvpQueueByPeer[pid] = e.key
				h.emitLocked(pid, PeerEvent{Kind: "queue_changed"})
			}
		}
	}
	h.broadcastPresenceLocked()
	return true
}

// BuildPvPMatchBotSpecs constructs up to 10 RoomScopePublicPvP bots with varied AI tanks (ADR-0008).
func BuildPvPMatchBotSpecs(catalog *gamedata.Catalog, seed int64) []BotSpec {
	aiTanks := bots.AITanks()
	offset := 0
	if len(aiTanks) > 0 && seed > 0 {
		offset = int(seed % int64(len(aiTanks)))
	}
	specs := make([]BotSpec, 0, 10)
	for i := 0; i < 10; i++ {
		desc := aiTanks[(offset+i*7)%len(aiTanks)]
		ext := resolveTankExternal(catalog, desc.ID, 5)
		camp := 1
		side := "allies"
		if i >= 5 {
			camp = 2
			side = "enemies"
		}
		spec := BotSpec{
			TankID:        desc.ID,
			Name:          desc.Name,
			Level:         36,
			VIPLevel:      6,
			ELO:           ranked.InitialRating,
			ELOSection:    1,
			PreELOSection: 1,
			TankLevel:     5,
			TankExternal:  ext,
			Camp:          camp,
			Side:          side,
		}
		if cosCat, err := bots.DefaultCosmeticCatalog(); err == nil && cosCat != nil {
			botState := &bots.BotCosmeticState{TankID: desc.ID}
			rng := bots.NewCosmeticSeededRNG(int64(desc.ID*1000 + i*37))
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
		specs = append(specs, spec)
	}
	return specs
}
