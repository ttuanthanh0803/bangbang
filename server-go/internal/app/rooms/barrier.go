package rooms

import (
	"sort"
	"time"
)

// ReportLoadProgress records C605 load progress (0..100) for one connected human in PhaseLoading.
func (h *Hub) ReportLoadProgress(profileID int64, sceneID, progress uint32) (RoomData, error) {
	if progress > 100 {
		return RoomData{}, newRoomError("invalid_progress", "Tiến trình tải phòng không hợp lệ.")
	}

	h.mu.Lock()
	defer h.mu.Unlock()

	room, err := h.requireRoomForLocked(profileID)
	if err != nil {
		return RoomData{}, err
	}
	if (room.phase != PhaseLoading && room.phase != PhaseBattle) || sceneID != room.sceneID {
		return RoomData{}, newRoomError("invalid_scene", "Tiến trình tải không thuộc trận hiện tại.")
	}
	if room.loadedProgress == nil {
		room.loadedProgress = make(map[int64]int)
	}
	room.loadedProgress[profileID] = int(progress)
	h.broadcastRoomLocked(room, PeerEvent{
		Kind:      "loading_progress",
		RoomID:    room.roomID,
		AccountID: profileID,
		Progress:  int(progress),
	})
	return h.roomDataLocked(room), nil
}

// MarkSceneReady handles C552 scene-ready from one client and opens the battle barrier
// atomically once all connected humans are ready. Never invokes OnBarrierOpen under h.mu.
func (h *Hub) MarkSceneReady(profileID int64, sceneID uint32) (BarrierResult, bool, error) {
	var cb func(uint32, BarrierResult)
	var barrierRes BarrierResult
	openedNow := false

	h.mu.Lock()
	room, err := h.requireRoomForLocked(profileID)
	if err != nil {
		h.mu.Unlock()
		return BarrierResult{}, false, err
	}
	if (room.phase != PhaseLoading && room.phase != PhaseBattle) || sceneID != room.sceneID {
		h.mu.Unlock()
		return BarrierResult{}, false, newRoomError("invalid_scene", "Trận không còn hợp lệ.")
	}
	if room.loadedProgress == nil {
		room.loadedProgress = make(map[int64]int)
	}
	if room.readyHumans == nil {
		room.readyHumans = make(map[int64]bool)
	}
	room.loadedProgress[profileID] = 100
	room.readyHumans[profileID] = true

	if room.barrierOpened {
		barrierRes = h.buildBarrierResultLocked(room)
		h.mu.Unlock()
		return barrierRes, true, nil
	}

	allReady := true
	for _, s := range humanSeats(room) {
		if s.connected && !room.readyHumans[s.accountID] {
			allReady = false
			break
		}
	}
	if allReady {
		barrierRes = h.openBarrierLocked(room)
		openedNow = true
		cb = h.onBarrierOpen
	} else {
		h.broadcastRoomLocked(room, PeerEvent{
			Kind:      "loading_progress",
			RoomID:    room.roomID,
			AccountID: profileID,
			Progress:  100,
		})
	}
	h.mu.Unlock()

	if openedNow && cb != nil {
		cb(barrierRes.RoomID, barrierRes)
	}
	return barrierRes, openedNow || barrierRes.RoomID != 0 && barrierRes.Room.BarrierOpened, nil
}

func (h *Hub) openBarrierLocked(room *roomRecord) BarrierResult {
	room.barrierOpened = true
	room.phase = PhaseBattle
	for _, s := range humanSeats(room) {
		if s.connected {
			room.loadedProgress[s.accountID] = 100
			room.readyHumans[s.accountID] = true
		}
	}
	res := h.buildBarrierResultLocked(room)
	h.changedLocked(room, "battle_started", 0, false)
	copyRes := res
	h.broadcastRoomLocked(room, PeerEvent{
		Kind:    "battle_started",
		RoomID:  room.roomID,
		Barrier: &copyRes,
	})
	return res
}

func (h *Hub) buildBarrierResultLocked(room *roomRecord) BarrierResult {
	data := h.roomDataLocked(room)
	var humanIDs []int64
	for _, m := range data.Members {
		humanIDs = append(humanIDs, m.ProfileID)
	}
	sort.SliceStable(humanIDs, func(i, j int) bool { return humanIDs[i] < humanIDs[j] })

	rates := make([]LoadedRate, 0, len(data.Members)+len(data.Bots))
	for _, pid := range humanIDs {
		pct := data.LoadedProgress[pid]
		rates = append(rates, LoadedRate{AcctID: uint32(pid), Delay: 15, Loaded: uint32(pct)})
	}
	for _, b := range data.Bots {
		rates = append(rates, LoadedRate{AcctID: uint32(b.AccountID), Delay: 10, Loaded: 100})
	}
	return BarrierResult{
		RoomID:      room.roomID,
		SceneID:     room.sceneID,
		MatchUUID:   room.matchUUID,
		Ranked:      room.ranked,
		Room:        data,
		HumanIDs:    humanIDs,
		LoadedRates: rates,
	}
}

// EndBattle transitions an active battle room back to waiting phase and drops disconnected members.
func (h *Hub) EndBattle(roomID uint32) (*RoomView, error) {
	h.mu.Lock()
	defer h.mu.Unlock()

	room := h.rooms[roomID]
	if room == nil {
		return nil, nil
	}
	room.phase = PhaseWaiting
	room.selectionDeadline = time.Time{}
	room.selectionID = ""
	room.locked = make(map[int64]bool)
	room.runtimeIDs = nil
	room.sceneID = 0
	room.matchUUID = ""
	room.barrierOpened = false
	room.loadedProgress = nil
	room.readyHumans = nil

	for _, s := range humanSeats(room) {
		if s.ephemeralGuest {
			h.detachEphemeralSeatLocked(s, room)
			continue
		}
		if !s.connected {
			h.leaveLocked(s.accountID, room, "disconnected", s.accountID)
			if h.rooms[roomID] == nil {
				return nil, nil
			}
		} else {
			h.restorePeerPrimaryLocked(s.accountID)
		}
	}
	h.restoreRoomAfterMatchLocked(room)
	h.changedLocked(room, "battle_ended", 0, true)
	h.broadcastRoomLocked(room, PeerEvent{Kind: "battle_ended", RoomID: roomID})
	h.collectDisconnectedPeersLocked()
	view := h.publicRoomLocked(room)
	return &view, nil
}
