package lobby

import (
	"cmp"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"time"

	"github.com/bangbang/server-go/internal/app/battle"
	"github.com/bangbang/server-go/internal/app/economy"
	"github.com/bangbang/server-go/internal/app/rooms"
	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/bots"
	"github.com/bangbang/server-go/internal/domain/modes"
	"github.com/bangbang/server-go/internal/domain/ranked"
	"github.com/bangbang/server-go/internal/protocol"
	"github.com/bangbang/server-go/internal/pycompat"
	"github.com/bangbang/server-go/internal/session"
	"github.com/bangbang/server-go/internal/store/postgres/sqlcdb"
)

// RoomHub returns the service's multiplayer room coordinator.
func (s *Service) RoomHub() *rooms.Hub {
	return s.roomHub
}

// BattleManager returns the service's active solo and shared battle manager.
func (s *Service) BattleManager() *battle.Manager {
	return s.battleMgr
}

// Close cleanly stops any active battle arenas started by lobby sessions.
func (s *Service) Close() {
	if s.battleMgr != nil {
		s.battleMgr.Close()
	}
}

// SetRoomHub installs a custom room hub (used by tests needing custom timers/code factories).
func (s *Service) SetRoomHub(hub *rooms.Hub) {
	if hub == nil {
		return
	}
	hub.SetOnBarrierOpen(s.handleBarrierOpen)
	s.roomHub = hub
	if s.chatSvc != nil {
		s.chatSvc.SetRooms(&roomChatDirectory{svc: s, hub: hub})
	}
}

// SetOnBarrierOpen registers an auxiliary callback invoked immediately after a loading barrier opens.
func (s *Service) SetOnBarrierOpen(fn func(roomID uint32, res rooms.BarrierResult)) {
	s.connMu.Lock()
	s.onBarrierOpenHook = fn
	s.connMu.Unlock()
}

// SweepRooms advances room/matchmaking/reconnect timers and pushes resulting frames to active WS clients.
func (s *Service) SweepRooms(ctx context.Context) {
	if s.battleMgr != nil {
		s.battleMgr.SweepDisconnects(ctx)
	}
	if s.roomHub == nil {
		return
	}
	actions := s.roomHub.Sweep()
	for _, act := range actions {
		if act.Kind == "peer_grace_expired" {
			activeBattle := false
			if s.battleMgr != nil {
				_, activeBattle = s.battleMgr.ActiveMatchForProfile(act.AccountID)
			}
			if activeBattle {
				if rd, ok := s.roomHub.RoomFor(act.AccountID); ok && !hasConnectedMember(rd) {
					// All humans are offline in an active shared battle; let SweepDisconnects
					// wait for every human's grace to expire and abandon without awarding a win.
					continue
				}
				if s.battleMgr != nil {
					_, _ = s.battleMgr.LeaveMatch(act.AccountID, true)
				}
			}
			s.roomHub.DetachIfDisconnected(act.AccountID, "disconnected")
		}
	}
	s.tryMatchRankGroups(ctx)
	s.tryMatchPvPGroups(ctx)
	s.flushRoomEvents(0)
}

func (s *Service) registerPeerSession(ctx context.Context, profileID int64, cs *session.ClientSession, snap LobbySnapshot) (string, error) {
	s.connMu.Lock()
	existingCS := s.peerSessions[profileID]
	existingGen := s.peerGens[profileID]
	s.connMu.Unlock()

	if existingCS == cs && existingGen != "" {
		return existingGen, nil
	}

	prof := s.buildPeerProfile(ctx, profileID, snap)
	gen, err := s.roomHub.Register(prof)
	if err != nil {
		return "", err
	}
	s.connMu.Lock()
	s.peerSessions[profileID] = cs
	s.peerGens[profileID] = gen
	if s.lastHallIdle == nil {
		s.lastHallIdle = make(map[int64]bool)
	}
	s.lastHallIdle[profileID] = true
	s.connMu.Unlock()
	s.broadcastHallDelta(profileID, protocol.EncodeAddPlayerList(serializePeerPlayerBrief(prof)))
	return gen, nil
}

func (s *Service) unregisterPeerSession(profileID int64, cs *session.ClientSession) {
	s.connMu.Lock()
	if s.peerSessions[profileID] != cs {
		s.connMu.Unlock()
		return
	}
	gen := s.peerGens[profileID]
	delete(s.peerSessions, profileID)
	delete(s.peerGens, profileID)
	delete(s.hallWatchers, profileID)
	delete(s.lastHallIdle, profileID)
	delete(s.lastPresence, profileID)
	s.connMu.Unlock()

	s.broadcastHallDelta(profileID, protocol.EncodeDelPlayerList(uint32(profileID)))

	if gen != "" && s.roomHub != nil {
		s.clearPostBattleScene(profileID)
		s.clearSoloPvERoom(profileID)
		if s.battleMgr != nil {
			s.battleMgr.DisconnectPlayer(profileID)
		}
		s.roomHub.Unregister(profileID, gen)
		s.flushRoomEvents(0)
	}
	if s.friendSvc != nil {
		ctxTimeout, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		s.friendSvc.TouchLastSeen(ctxTimeout, profileID)
		s.broadcastFriendPresence(ctxTimeout, profileID)
	}
}

func (s *Service) setPostBattleScene(profileID int64, sceneID uint32, roomType uint8) {
	s.connMu.Lock()
	defer s.connMu.Unlock()
	if s.postBattleRooms == nil {
		s.postBattleRooms = make(map[int64]postBattleInfo)
	}
	s.postBattleRooms[profileID] = postBattleInfo{sceneID: sceneID, roomType: roomType}
}

func (s *Service) getPostBattleScene(profileID int64) (uint32, bool) {
	info, ok := s.getPostBattleInfo(profileID)
	return info.sceneID, ok
}

func (s *Service) getPostBattleInfo(profileID int64) (postBattleInfo, bool) {
	s.connMu.Lock()
	defer s.connMu.Unlock()
	if s.postBattleRooms == nil {
		return postBattleInfo{}, false
	}
	info, ok := s.postBattleRooms[profileID]
	return info, ok
}

func (s *Service) popPostBattleInfo(profileID int64) (postBattleInfo, bool) {
	s.connMu.Lock()
	defer s.connMu.Unlock()
	if s.postBattleRooms == nil {
		return postBattleInfo{}, false
	}
	info, ok := s.postBattleRooms[profileID]
	if ok {
		delete(s.postBattleRooms, profileID)
	}
	return info, ok
}

func (s *Service) popPostBattleScene(profileID int64) (uint32, bool) {
	info, ok := s.popPostBattleInfo(profileID)
	return info.sceneID, ok
}

func (s *Service) clearPostBattleScene(profileID int64) {
	s.connMu.Lock()
	defer s.connMu.Unlock()
	if s.postBattleRooms != nil {
		delete(s.postBattleRooms, profileID)
	}
}

func (s *Service) peerSessionAndGen(profileID int64) (*session.ClientSession, string) {
	s.connMu.Lock()
	defer s.connMu.Unlock()
	return s.peerSessions[profileID], s.peerGens[profileID]
}

func (s *Service) allPeerSessions() []struct {
	profileID int64
	cs        *session.ClientSession
	gen       string
} {
	s.connMu.Lock()
	defer s.connMu.Unlock()
	out := make([]struct {
		profileID int64
		cs        *session.ClientSession
		gen       string
	}, 0, len(s.peerSessions))
	for pid, cs := range s.peerSessions {
		if cs != nil && s.peerGens[pid] != "" {
			out = append(out, struct {
				profileID int64
				cs        *session.ClientSession
				gen       string
			}{profileID: pid, cs: cs, gen: s.peerGens[pid]})
		}
	}
	slices.SortFunc(out, func(a, b struct {
		profileID int64
		cs        *session.ClientSession
		gen       string
	}) int {
		return cmp.Compare(a.profileID, b.profileID)
	})
	return out
}

func (s *Service) ensureRegistered(ctx context.Context, profileID int64, cs *session.ClientSession) (string, error) {
	curCS, gen := s.peerSessionAndGen(profileID)
	if curCS == cs && gen != "" {
		return gen, nil
	}
	snap, err := s.loadSnapshot(ctx, profileID)
	if err != nil {
		return "", err
	}
	return s.registerPeerSession(ctx, profileID, cs, snap)
}

func (s *Service) buildPeerProfile(ctx context.Context, profileID int64, snap LobbySnapshot) rooms.PeerProfile {
	p := snap.Profile
	ext := s.effectiveTankExternal(int(p.TankID), int(p.TankLevel), int(p.TankExt))
	elo := ranked.InitialRating
	eloSection := 1
	if snap.ELO > 0 && snap.ELOSection > 0 {
		elo = snap.ELO
		eloSection = snap.ELOSection
	}
	boosterAtk := 0
	var btBrief economy.ActiveBoosterBrief
	var guildBuffs []uint32
	var commandSkill uint32
	if s.pool != nil {
		if snap.ELO <= 0 || snap.ELOSection <= 0 {
			if brief, err := battle.GetRankBrief(ctx, s.pool, profileID, s.clk.Now().Unix()); err == nil {
				elo = brief.Rating
				eloSection = brief.Section.ID
			}
		}
		if b, err := economy.GetActiveBoosterBrief(ctx, sqlcdb.New(s.pool), s.catalog, profileID); err == nil {
			btBrief = b
			boosterAtk = b.Score
		}
		if grp, lvl, buffs, err := economy.GetActiveGuildBuild(ctx, sqlcdb.New(s.pool), s.catalog, profileID); err == nil {
			guildBuffs = buffs
			commandSkill = uint32((grp << 4) | lvl)
		}
	}
	battleMode := uint32(1)
	if rawMode, ok := snap.Settings[int32(protocol.MsgCSetBattleMode)]; ok && rawMode != "" {
		if parsed, pErr := strconv.ParseUint(rawMode, 10, 32); pErr == nil && parsed != 0 {
			battleMode = uint32(parsed)
		}
	}
	return rooms.PeerProfile{
		ProfileID:        p.ProfileID,
		CharUUID:         p.CharUuid,
		Name:             p.Name,
		Level:            int(p.Level),
		Sex:              int(p.Sex),
		VIPLevel:         int(p.VipLevel),
		Avatar:           int(p.Avatar),
		DecorateID:       int(p.DecorateID),
		ELO:              elo,
		ELOSection:       eloSection,
		PreELOSection:    eloSection,
		BoosterAttack:    boosterAtk,
		BTItemID:         btBrief.TemplateID,
		BTRank:           btBrief.Rank,
		BTLevel:          btBrief.Level,
		BTUpLevel:        btBrief.UpLevel,
		BTUpCost:         btBrief.UpCost,
		BTRankCost:       btBrief.RankCost,
		BTAtk:            btBrief.Score,
		MilitaryStar:     int(snap.MilitaryStar),
		TankID:           int(p.TankID),
		TankLevel:        int(p.TankLevel),
		TankStrength:     int(p.TankStrength),
		ExternalID:       ext,
		HaloID:           int(p.HaloID),
		SkinFrameType:    int(p.SkinFrameType),
		SelectedTankUUID: p.SelectedTankUuid,
		MatchTankUUID:    p.SelectedTankUuid,
		GuildBuffs:       guildBuffs,
		CommandSkill:     commandSkill,
		BattleMode:       battleMode,
		Status:           "lobby",
	}
}

func (s *Service) effectiveTankExternal(tankID, level, rawExt int) int {
	if rawExt == 0 || economy.IsSkinBlocked(tankID, rawExt) {
		return s.lookupTankExternal(tankID, level)
	}
	return rawExt
}

func (s *Service) lookupTankExternal(tankID, level int) int {
	if s.catalog == nil || tankID <= 0 {
		return 0
	}
	if level <= 0 {
		level = 1
	}
	row, err := s.catalog.TableRow("TankUpTemplate_table.xml", map[string]string{
		"nTankId": strconv.Itoa(tankID),
		"nLevel":  strconv.Itoa(level),
	})
	if err != nil {
		return 0
	}
	v, _ := strconv.Atoi(row["nExternal"])
	return v
}

const (
	maxHallDisplayRooms        = 300
	maxHallDisplayPayloadBytes = 60000
)

func (s *Service) handleHallDisplay(cs *session.ClientSession, payload []byte) error {
	return s.handleHallDisplayForProfile(cs.Context(), cs, 0, payload)
}

func (s *Service) handleHallDisplayForProfile(ctx context.Context, cs *session.ClientSession, profileID int64, payload []byte) error {
	reqType := uint8(0)
	site := int32(0)
	if len(payload) >= 1 {
		reqType = payload[0]
	}
	if len(payload) >= 5 {
		site = int32(binary.LittleEndian.Uint32(payload[1:5]))
	}
	respType := reqType
	if respType == 0 {
		respType = 1
	}
	if s.roomHub == nil {
		frame, err := protocol.EncodeHallDisplayListSafe(nil, nil, site, respType)
		if err != nil {
			return nil
		}
		return cs.Send(frame)
	}
	var callerTeamID int64
	var teamOpen bool
	if reqType == 3 && profileID > 0 && s.pool != nil {
		callerTeamID, _, teamOpen, _ = economy.LoadProfileTeamPvEStatus(ctx, s.pool, s.catalog, s.clk, profileID)
	}
	waiting := s.roomHub.ListRooms()
	filtered := make([]rooms.RoomView, 0, len(waiting))
	for _, r := range waiting {
		if reqType == 1 && r.RoomType != 1 {
			continue
		}
		if reqType == 2 && r.RoomType != 1 && r.RoomType != 2 {
			continue
		}
		if reqType == 3 && (r.RoomType != 3 || !teamOpen || callerTeamID <= 0 || r.GuildTeamID != callerTeamID) {
			continue
		}
		filtered = append(filtered, r)
	}
	slices.SortStableFunc(filtered, func(a, b rooms.RoomView) int {
		aOpen := a.HumanCount < a.MaxPlayers
		bOpen := b.HumanCount < b.MaxPlayers
		if aOpen != bOpen {
			if aOpen {
				return -1
			}
			return 1
		}
		if a.HasPassword != b.HasPassword {
			if !a.HasPassword {
				return -1
			}
			return 1
		}
		return cmp.Compare(a.RoomID, b.RoomID)
	})
	if len(filtered) > maxHallDisplayRooms {
		filtered = filtered[:maxHallDisplayRooms]
	}

	items := make([][]byte, 0, len(filtered))
	payloadBytes := 9 // 2B room count + 2B scene count + 4B site + 1B roomType
	for _, r := range filtered {
		maxNum := uint32(r.MaxPlayers)
		if maxNum == 0 {
			maxNum = 10
		}
		isValidate := uint8(0)
		if r.HasPassword {
			isValidate = 1
		}
		raw := protocol.SerializeRoomInfo(protocol.RoomInfo{
			RoomID:     r.RoomID,
			Num:        uint32(r.HumanCount),
			MaxNum:     maxNum,
			MapID:      uint32(r.MapID),
			Mode:       uint32(r.Mode),
			State:      0,
			IsValidate: isValidate,
			RoomType:   uint8(r.RoomType),
			Name:       r.Name,
		})
		if payloadBytes+len(raw) > maxHallDisplayPayloadBytes {
			break
		}
		payloadBytes += len(raw)
		items = append(items, raw)
	}
	frame, err := protocol.EncodeHallDisplayListSafe(items, nil, site, respType)
	if err != nil {
		s.logger.Warn("encode S1724 hall display failed", slog.Any("err", err), slog.Int("rooms", len(items)))
		return nil
	}
	return cs.Send(frame)
}

func (s *Service) handleRoomFrame(ctx context.Context, cs *session.ClientSession, profileID int64, f protocol.Frame) error {
	gen, err := s.ensureRegistered(ctx, profileID, cs)
	if err != nil {
		return cs.Send(protocol.EncodeTip(uint32(f.MsgID), err.Error()))
	}

	switch f.MsgID {
	case protocol.MsgCPrimaryTank:
		r := protocol.NewReader(f.Payload)
		tankUUID, err := r.ReadPString()
		if err != nil {
			return cs.Send(protocol.EncodeTip(uint32(f.MsgID), "Yêu cầu chọn xe không hợp lệ."))
		}
		if !allZeroBytes(f.Payload[r.Offset():]) {
			return cs.Send(protocol.EncodeTip(uint32(f.MsgID), "Yêu cầu chọn xe không hợp lệ."))
		}
		rd, ok := s.roomHub.RoomFor(profileID)
		if ok && rd.View.Phase != rooms.PhaseWaiting {
			return cs.Send(protocol.EncodeTip(uint32(f.MsgID), "Hãy chọn xe trong màn chọn trước trận."))
		}
		if !ok && s.battleMgr != nil {
			if _, inBattle := s.battleMgr.ActiveMatchForProfile(profileID); inBattle {
				return cs.Send(protocol.EncodeTip(uint32(f.MsgID), "Hãy chọn xe trong màn chọn trước trận."))
			}
		}
		q := sqlcdb.New(s.pool)
		profileRow, err := q.GetProfileByID(ctx, profileID)
		if err != nil {
			return cs.Send(protocol.EncodeTip(uint32(f.MsgID), "Không tìm thấy dữ liệu nhân vật."))
		}
		garageRows, err := q.ListGarageTanksByProfile(ctx, profileID)
		if err != nil {
			return cs.Send(protocol.EncodeTip(uint32(f.MsgID), "Không tải được kho xe."))
		}
		var prevTank *sqlcdb.GarageTank
		var chosenTank *sqlcdb.GarageTank
		for i := range garageRows {
			if garageRows[i].Uuid == tankUUID && garageRows[i].ContType == 0 {
				chosenTank = &garageRows[i]
			}
			if garageRows[i].Uuid != tankUUID && (garageRows[i].Uuid == profileRow.SelectedTankUuid || garageRows[i].ExtFlag&2 != 0) {
				prevTank = &garageRows[i]
			}
		}
		if chosenTank == nil || !s.supportedTanks[int(chosenTank.TankID)] {
			return cs.Send(protocol.EncodeTip(uint32(f.MsgID), "Hãy chọn xe đang sở hữu trong kho."))
		}
		ext := s.effectiveTankExternal(int(chosenTank.TankID), int(chosenTank.Level), int(chosenTank.ExternalID))
		if err := q.UpdateProfileSelectedTank(ctx, sqlcdb.UpdateProfileSelectedTankParams{
			ProfileID:        profileID,
			SelectedTankUuid: chosenTank.Uuid,
			TankID:           chosenTank.TankID,
			TankLevel:        chosenTank.Level,
			TankStrength:     chosenTank.StthLevel,
			TankExt:          int32(ext),
			HaloID:           chosenTank.HaloID,
			SkinFrameType:    chosenTank.SkinFrameType,
		}); err != nil {
			return cs.Send(protocol.EncodeTip(uint32(f.MsgID), "Không cập nhật được xe."))
		}
		if ok {
			snap, err := s.loadSnapshot(ctx, profileID)
			if err != nil {
				return err
			}
			prof := s.buildPeerProfile(ctx, profileID, snap)
			if _, err := s.roomHub.UpdateWaitingPlayer(profileID, gen, prof); err != nil {
				return cs.Send(protocol.EncodeTip(uint32(f.MsgID), err.Error()))
			}
			s.clearPostBattleScene(profileID)
		} else if _, inSoloPvE := s.getSoloPvERoom(profileID); inSoloPvE {
			if snap, err := s.loadSnapshot(ctx, profileID); err == nil {
				prof := s.buildPeerProfile(ctx, profileID, snap)
				pb, ob := serializeMemberBriefs(rooms.MemberData{ProfileID: profileID, Profile: prof})
				_ = cs.Send(protocol.EncodeRoomCharChange(pb, ob))
			}
		}
		if prevTank != nil {
			pt := toProtocolGarage([]sqlcdb.GarageTank{*prevTank})[0]
			pt.ExtFlag &^= 2
			_ = cs.Send(protocol.EncodeTankUpdate(pt, 8))
		}
		ct := toProtocolGarage([]sqlcdb.GarageTank{*chosenTank})[0]
		ct.ExtFlag |= 2
		_ = cs.Send(protocol.EncodeTankUpdate(ct, 8))
		if ok {
			s.flushRoomEvents(0)
		}
		return nil

	case protocol.MsgCRoomsV1Request:
		req, err := rooms.DecodeRoomsV1Request(f.Payload)
		if err != nil {
			return cs.Send(protocol.EncodeTip(uint32(f.MsgID), err.Error()))
		}
		var createCfg *rooms.RoomConfig
		var createBots []rooms.BotSpec
		var addBot *rooms.BotSpec
		if req.Action == "create" {
			cfg, specs := s.buildCustomRoomConfig(ctx, profileID, "")
			createCfg = &cfg
			createBots = specs
		} else if req.Action == "add_bot" && req.Level != nil && req.Camp != nil {
			b := rooms.BuildSingleBotSpec(*req.Level, *req.Camp, int(s.clk.NowMillis()%91), s.catalog)
			addBot = &b
		} else if req.Action == "rank_queue" {
			s.refreshPeerProfile(ctx, profileID, gen)
		}
		s.markRoomsV1Subscribed(cs)
		reply, cmdErr := s.roomHub.Command(profileID, gen, req, createCfg, createBots, addBot)
		if cmdErr != nil {
			return cs.Send(protocol.EncodeTip(uint32(f.MsgID), cmdErr.Error()))
		}
		frame, encErr := rooms.EncodeRoomsV1Reply(reply)
		if encErr != nil {
			s.logger.Warn("encode S60007 reply failed", slog.Int64("profile_id", profileID), slog.String("action", req.Action), slog.Any("err", encErr))
			fallback := rooms.RoomsV1Reply{
				V:            rooms.RoomsV1Version,
				RequestID:    req.RequestID,
				Action:       req.Action,
				OK:           false,
				ServerTimeMS: s.clk.NowMillis(),
				Error:        &rooms.RoomError{Code: "reply_too_large", Message: "Phản hồi phòng vượt giới hạn kích thước."},
			}
			if fbFrame, fbErr := rooms.EncodeRoomsV1Reply(fallback); fbErr == nil {
				_ = cs.Send(fbFrame)
			}
			return nil
		}
		if err := cs.Send(frame); err != nil {
			return err
		}
		switch req.Action {
		case "leave", "ready", "team", "rank_queue", "create", "join":
			s.clearPostBattleScene(profileID)
		}
		if reply.OK {
			switch req.Action {
			case "create", "join", "accept", "rank_queue":
				s.setHallWatcher(profileID, false)
			}
		}
		if req.Action == "rank_queue" {
			s.tryMatchRankGroups(ctx)
		}
		s.flushRoomEvents(profileID)
		return nil

	case protocol.MsgCSetBattleMode:
		if len(f.Payload) < 4 || !allZeroBytes(f.Payload[4:]) {
			return cs.Send(protocol.EncodeTip(uint32(f.MsgID), "Chế độ chiến đấu không hợp lệ."))
		}
		modeMask := binary.LittleEndian.Uint32(f.Payload[:4])
		if s.pool != nil {
			_ = sqlcdb.New(s.pool).UpsertProfileSetting(ctx, sqlcdb.UpsertProfileSettingParams{
				ProfileID:  profileID,
				SettingKey: int32(protocol.MsgCSetBattleMode),
				Value:      strconv.FormatUint(uint64(modeMask), 10),
			})
		}
		s.refreshPeerProfile(ctx, profileID, gen)
		pkt := protocol.EncodeSetBattleMode(modeMask)
		if rd, updated := s.roomHub.SetRoomBattleMode(profileID, gen, modeMask); updated {
			opPkt := protocol.EncodeRoomOp(27, uint32(profileID), modeMask)
			for _, m := range rd.Members {
				if m.Connected {
					s.sendRawToPeer(m.ProfileID, pkt)
					s.sendRawToPeer(m.ProfileID, opPkt)
				}
			}
			s.flushRoomEvents(0)
			return nil
		}
		return cs.Send(pkt)

	case protocol.MsgCRoomCreate:
		s.clearPostBattleScene(profileID)
		if s.roomHub != nil {
			if s.roomHub.IsInQueue(profileID) {
				return cs.Send(protocol.EncodeTip(uint32(f.MsgID), "Hủy ghép trận trước khi vào phòng khác."))
			}
			if _, inRoom := s.roomHub.RoomFor(profileID); inRoom {
				return cs.Send(protocol.EncodeTip(uint32(f.MsgID), "Hãy rời phòng hiện tại trước khi tạo phòng mới."))
			}
		}
		if len(f.Payload) < 6 {
			return cs.Send(protocol.EncodeTip(uint32(f.MsgID), "Yêu cầu tạo phòng không hợp lệ."))
		}
		reqType := f.Payload[0]
		reqMode := f.Payload[1]
		reqMapID := int(binary.LittleEndian.Uint32(f.Payload[2:6]))
		if reqType == 4 || (reqType != 3 && reqType != 1 && reqType != 2 && reqMapID >= 200) {
			if reqMapID == 0 {
				reqMapID = 201
			}
			s.logger.Info("C600 create pve room",
				slog.Int64("profile_id", profileID),
				slog.Int("room_type", int(reqType)),
				slog.Int("mode", int(reqMode)),
				slog.Int("req_map_id", reqMapID),
				slog.String("payload_hex", fmt.Sprintf("%x", f.Payload)),
			)
			return s.enterSoloPvE(ctx, cs, profileID, reqMapID, f.MsgID, false)
		}
		var reqPass uint32
		if len(f.Payload) >= 10 {
			reqPass = binary.LittleEndian.Uint32(f.Payload[6:10])
		}
		roomName := ""
		if len(f.Payload) >= 12 {
			r := protocol.NewReader(f.Payload[10:])
			if parsed, rErr := r.ReadPString(); rErr == nil {
				roomName = parsed
			}
		}
		var cfg rooms.RoomConfig
		var specs []rooms.BotSpec
		if reqType == 3 {
			// ROOM_TEAM_PVE (Phó bản tổ đội): 5-player co-op PvE waiting room bound to a guild team.
			teamID, teamLevel, open, tErr := economy.LoadProfileTeamPvEStatus(ctx, s.pool, s.catalog, s.clk, profileID)
			if tErr != nil {
				return cs.Send(protocol.EncodeTip(uint32(f.MsgID), "Không thể kiểm tra trạng thái phụ bản team."))
			}
			if teamID <= 0 || !open {
				return cs.Send(protocol.EncodeTip(uint32(f.MsgID), "Đội của bạn chưa mở phụ bản team."))
			}
			if reqMapID == 0 {
				reqMapID = 13101
			}
			if _, _, mErr := modes.ResolvePvERequest(reqMapID); mErr != nil {
				return cs.Send(protocol.EncodeTip(uint32(f.MsgID), mErr.Error()))
			}
			if reqLvl, isHero := modes.TeamPvEMinLevel(reqMapID); isHero && teamLevel < reqLvl {
				return cs.Send(protocol.EncodeTip(uint32(f.MsgID), "Cấp đội chưa đủ để chọn phụ bản này."))
			}
			if roomName == "" {
				roomName = "Phó Bản Tổ Đội"
			}
			cfg = rooms.RoomConfig{
				Name:        roomName,
				MapID:       reqMapID,
				Mode:        1,
				ModeKey:     "pve",
				RoomType:    3,
				MaxPlayers:  5,
				MinPlayers:  4,
				Password:    reqPass,
				GuildTeamID: teamID,
			}
		} else if reqType == 2 {
			// ROOM_PVP (Đấu Ngẫu Nhiên): 5-player party waiting room, 0 bots, random map.
			if roomName == "" {
				roomName = "Đấu Ngẫu Nhiên"
			}
			initMode := int(reqMode)
			if initMode == 0 {
				initMode = int(s.playerSavedBattleMode(ctx, profileID))
			}
			cfg = rooms.RoomConfig{
				Name:       roomName,
				MapID:      0,
				Mode:       initMode,
				ModeKey:    "pk_robo",
				RoomType:   2,
				MaxPlayers: 5,
				MinPlayers: 1,
				Password:   reqPass,
				RandomMap:  true,
				PartyRoom:  true,
			}
		} else {
			// ROOM_FREELY (Đấu Tự Do): 10-player custom sparring room, free camp & map selection, 0 rewards.
			var cErr error
			cfg, specs, cErr = s.buildFreelyRoomConfig(ctx, profileID, roomName, reqMapID, reqPass)
			if cErr != nil {
				return cs.Send(protocol.EncodeTip(uint32(f.MsgID), cErr.Error()))
			}
		}
		if _, err := s.roomHub.Create(profileID, gen, cfg, specs); err != nil {
			return cs.Send(protocol.EncodeTip(uint32(f.MsgID), err.Error()))
		}
		s.setHallWatcher(profileID, false)
		s.flushRoomEvents(0)
		return nil

	case protocol.MsgCRoomJoin:
		s.clearPostBattleScene(profileID)
		if s.roomHub != nil && s.roomHub.IsInQueue(profileID) {
			return cs.Send(protocol.EncodeTip(uint32(f.MsgID), "Hủy ghép trận trước khi vào phòng khác."))
		}
		if len(f.Payload) < 4 || (len(f.Payload) > 18 && !allZeroBytes(f.Payload[18:])) {
			return cs.Send(protocol.EncodeTip(uint32(f.MsgID), "Yêu cầu vào phòng không hợp lệ."))
		}
		codeNum := binary.LittleEndian.Uint32(f.Payload[:4])
		if len(f.Payload) >= 5 && f.Payload[4] == 4 {
			if s.roomHub != nil {
				if _, inRoom := s.roomHub.RoomFor(profileID); inRoom {
					return cs.Send(protocol.EncodeTip(uint32(f.MsgID), "Hãy rời phòng hiện tại trước khi tạo phòng mới."))
				}
			}
			reqMapID := 201
			if len(f.Payload) >= 10 {
				if mID := int(binary.LittleEndian.Uint32(f.Payload[6:10])); mID > 0 {
					reqMapID = mID
				}
			}
			s.logger.Info("C601 join pve room",
				slog.Int64("profile_id", profileID),
				slog.Uint64("code_num", uint64(codeNum)),
				slog.Int("req_map_id", reqMapID),
				slog.String("payload_hex", fmt.Sprintf("%x", f.Payload)),
			)
			return s.enterSoloPvE(ctx, cs, profileID, reqMapID, f.MsgID, false)
		}
		if codeNum != 0 {
			codeStr := fmt.Sprintf("%06d", codeNum)
			var reqPass uint32
			if len(f.Payload) >= 14 {
				reqPass = binary.LittleEndian.Uint32(f.Payload[10:14])
			}
			needPrompt, rID, rType, rMode, accErr := s.roomHub.CheckJoinAccess(codeStr, reqPass)
			if needPrompt {
				return cs.Send(protocol.EncodeNeedRoomPassword(rID, rType, rMode))
			}
			if accErr != nil {
				return cs.Send(protocol.EncodeTip(uint32(f.MsgID), accErr.Error()))
			}
			if rv, ok := s.roomHub.RoomViewByCode(codeStr); ok && rv.RoomType == 3 {
				teamID, _, open, tErr := economy.LoadProfileTeamPvEStatus(ctx, s.pool, s.catalog, s.clk, profileID)
				if tErr != nil {
					return cs.Send(protocol.EncodeTip(uint32(f.MsgID), "Không thể kiểm tra trạng thái phụ bản team."))
				}
				if teamID <= 0 || !open || teamID != rv.GuildTeamID {
					return cs.Send(protocol.EncodeTip(uint32(f.MsgID), "Chỉ thành viên cùng đội đã mở phụ bản team mới có thể vào phòng này."))
				}
			}
			if _, err := s.roomHub.Join(profileID, gen, codeStr, nil); err != nil {
				return cs.Send(protocol.EncodeTip(uint32(f.MsgID), err.Error()))
			}
		} else {
			reqType := uint8(1)
			if len(f.Payload) >= 5 && (f.Payload[4] == 1 || f.Payload[4] == 2 || f.Payload[4] == 3) {
				reqType = f.Payload[4]
			}
			var callerTeamID int64
			if reqType == 3 {
				var open bool
				var tErr error
				callerTeamID, _, open, tErr = economy.LoadProfileTeamPvEStatus(ctx, s.pool, s.catalog, s.clk, profileID)
				if tErr != nil {
					return cs.Send(protocol.EncodeTip(uint32(f.MsgID), "Không thể kiểm tra trạng thái phụ bản team."))
				}
				if callerTeamID <= 0 || !open {
					return cs.Send(protocol.EncodeTip(uint32(f.MsgID), "Đội của bạn chưa mở phụ bản team."))
				}
			}
			joined := false
			for _, candidate := range s.roomHub.ListRooms() {
				if candidate.HasPassword || candidate.RoomType != int(reqType) || candidate.HumanCount >= candidate.MaxPlayers {
					continue
				}
				if reqType == 3 && candidate.GuildTeamID != callerTeamID {
					continue
				}
				if _, err := s.roomHub.Join(profileID, gen, candidate.Code, nil); err == nil {
					joined = true
					break
				} else {
					var re *rooms.RoomError
					if errors.As(err, &re) && re.Code != "room_full" && re.Code != "room_missing" && re.Code != "room_started" {
						return cs.Send(protocol.EncodeTip(uint32(f.MsgID), err.Error()))
					}
				}
			}
			if !joined {
				if reqType == 3 {
					cfg := rooms.RoomConfig{
						Name:        "Phó Bản Tổ Đội",
						MapID:       13101,
						Mode:        1,
						ModeKey:     "pve",
						RoomType:    3,
						MaxPlayers:  5,
						MinPlayers:  4,
						GuildTeamID: callerTeamID,
					}
					if _, err := s.roomHub.Create(profileID, gen, cfg, nil); err != nil {
						return cs.Send(protocol.EncodeTip(uint32(f.MsgID), err.Error()))
					}
				} else if reqType == 2 {
					cfg := rooms.RoomConfig{
						Name:       "Đấu Ngẫu Nhiên",
						MapID:      0,
						Mode:       int(s.playerSavedBattleMode(ctx, profileID)),
						ModeKey:    "pk_robo",
						RoomType:   2,
						MaxPlayers: 5,
						MinPlayers: 1,
						RandomMap:  true,
						PartyRoom:  true,
					}
					if _, err := s.roomHub.Create(profileID, gen, cfg, nil); err != nil {
						return cs.Send(protocol.EncodeTip(uint32(f.MsgID), err.Error()))
					}
				} else {
					cfg, specs, cErr := s.buildFreelyRoomConfig(ctx, profileID, "", 0, 0)
					if cErr != nil {
						return cs.Send(protocol.EncodeTip(uint32(f.MsgID), cErr.Error()))
					}
					if _, err := s.roomHub.Create(profileID, gen, cfg, specs); err != nil {
						return cs.Send(protocol.EncodeTip(uint32(f.MsgID), err.Error()))
					}
				}
			}
		}
		s.setHallWatcher(profileID, false)
		s.flushRoomEvents(0)
		return nil

	case protocol.MsgCRoomOp:
		if len(f.Payload) < 1 {
			return cs.Send(protocol.EncodeTip(uint32(f.MsgID), "Thao tác phòng không hợp lệ."))
		}
		op := f.Payload[0]
		target := profileID
		if len(f.Payload) >= 5 {
			target = int64(binary.LittleEndian.Uint32(f.Payload[1:5]))
		}
		if op != 20 && op != 21 && op != 22 && op != 23 && op != 26 && target != 0 && uint32(target) != 0xFFFFFFFF && target != profileID {
			return cs.Send(protocol.EncodeTip(uint32(f.MsgID), "Thao tác không thuộc nhân vật hiện tại."))
		}
		switch op {
		case 1: // Leave room
			if _, inSoloPvE := s.getSoloPvERoom(profileID); inSoloPvE {
				s.clearSoloPvERoom(profileID)
				_ = cs.Send(protocol.EncodeRoomOp(1, uint32(profileID), uint32(profileID)))
				return nil
			}
			postScene, wasPost := s.popPostBattleScene(profileID)
			rd, inRoom := s.roomHub.RoomFor(profileID)
			if !inRoom {
				_ = cs.Send(protocol.EncodeRoomOp(1, uint32(profileID), uint32(profileID)))
				return nil
			}
			activeBattle := false
			if s.battleMgr != nil {
				_, activeBattle = s.battleMgr.ActiveMatchForProfile(profileID)
			}
			wasBattle := rd.View.Phase == rooms.PhaseBattle || rd.View.Phase == rooms.PhaseLoading || activeBattle
			sceneID := rd.SceneID
			if sceneID == 0 && wasPost && postScene != 0 {
				sceneID = postScene
			}
			if sceneID == 0 {
				sceneID = rd.View.RoomID
			}
			if wasBattle {
				if s.battleMgr != nil {
					s.battleMgr.RemoveSpectator(profileID)
					_, _ = s.battleMgr.LeaveMatch(profileID, true)
				}
				s.roomHub.Detach(profileID, gen, "left")
				_ = cs.Send(protocol.EncodeLeaveBattle(sceneID, uint32(profileID)))
				_ = cs.Send(protocol.EncodeReturnLobby())
				s.flushRoomEventsWithOpts(0, profileID)
			} else {
				// S1707 ensures Flash clears BattleModel.getInstance().isInBattle = false,
				// so selfExitRoomHandle() will not early return and will cleanly close the room window.
				_ = cs.Send(protocol.EncodeLeaveBattle(sceneID, uint32(profileID)))
				s.roomHub.Detach(profileID, gen, "left")
				s.flushRoomEvents(0)
			}
		case 2, 3: // Ready / Unready
			s.clearPostBattleScene(profileID)
			if _, inSoloPvE := s.getSoloPvERoom(profileID); inSoloPvE {
				return cs.Send(protocol.EncodeRoomOp(op, uint32(profileID), uint32(profileID)))
			}
			ready := op == 2
			req := rooms.RoomsV1Request{
				V:         rooms.RoomsV1Version,
				RequestID: fmt.Sprintf("c602-%d-%d-%d", profileID, s.clk.NowMillis(), s.c602Seq.Add(1)),
				Action:    "ready",
				Ready:     &ready,
			}
			reply, cErr := s.roomHub.Command(profileID, gen, req, nil, nil, nil)
			if cErr != nil {
				return cs.Send(protocol.EncodeTip(uint32(f.MsgID), cErr.Error()))
			}
			if !reply.OK && reply.Error != nil {
				return cs.Send(protocol.EncodeTip(uint32(f.MsgID), reply.Error.Message))
			}
			s.flushRoomEvents(0)
		case 4: // Switch camp
			s.clearPostBattleScene(profileID)
			rd, ok := s.roomHub.RoomFor(profileID)
			if !ok {
				return cs.Send(protocol.EncodeTip(uint32(f.MsgID), "Bạn chưa ở trong phòng."))
			}
			nextCamp := 1
			for _, m := range rd.Members {
				if m.ProfileID == profileID {
					nextCamp = 3 - m.Camp
					break
				}
			}
			rev := rd.View.Revision
			req := rooms.RoomsV1Request{
				V:         rooms.RoomsV1Version,
				RequestID: fmt.Sprintf("c602-team-%d-%d-%d", profileID, s.clk.NowMillis(), s.c602Seq.Add(1)),
				Action:    "team",
				Camp:      &nextCamp,
				Revision:  &rev,
			}
			reply, cErr := s.roomHub.Command(profileID, gen, req, nil, nil, nil)
			if cErr != nil {
				return cs.Send(protocol.EncodeTip(uint32(f.MsgID), cErr.Error()))
			}
			if !reply.OK && reply.Error != nil {
				return cs.Send(protocol.EncodeTip(uint32(f.MsgID), reply.Error.Message))
			}
			s.flushRoomEvents(0)
		case 6: // Spectate active battle (ROPT_LOOK_SCENE)
			rd, ok := s.roomHub.RoomFor(profileID)
			if !ok {
				return cs.Send(protocol.EncodeTip(uint32(f.MsgID), "Bạn chưa ở trong phòng."))
			}
			if rd.SceneID == 0 || rd.View.Phase != rooms.PhaseBattle {
				return cs.Send(protocol.EncodeTip(uint32(f.MsgID), "Trận đấu chưa bắt đầu."))
			}
			s.sendStartGameFor(cs, profileID, rd)
		case 9: // Switch to observer (ROPT_CHANGE_TO_OB)
			rd, oErr := s.roomHub.SwitchToObserver(profileID, gen)
			if oErr != nil {
				return cs.Send(protocol.EncodeTip(uint32(f.MsgID), oErr.Error()))
			}
			_ = rd
			s.flushRoomEvents(0)
		case 10: // Switch from observer to normal slot (ROPT_CHANGE_TO_NORMAL)
			_, _, nErr := s.roomHub.SwitchToNormal(profileID, gen)
			if nErr != nil {
				return cs.Send(protocol.EncodeTip(uint32(f.MsgID), nErr.Error()))
			}
			s.flushRoomEvents(0)
		case 20: // Kick player or bot
			if len(f.Payload) < 5 {
				return cs.Send(protocol.EncodeTip(uint32(f.MsgID), "Thao tác phòng không hợp lệ."))
			}
			rd, ok := s.roomHub.RoomFor(profileID)
			if !ok {
				return cs.Send(protocol.EncodeTip(uint32(f.MsgID), "Bạn chưa ở trong phòng."))
			}
			rev := rd.View.Revision
			var targetSlot *int
			for _, seat := range rd.View.Seats {
				if seat.AccountID == target {
					s := seat.Slot
					targetSlot = &s
					break
				}
			}
			req := rooms.RoomsV1Request{
				V:                 rooms.RoomsV1Version,
				RequestID:         fmt.Sprintf("c602-kick-%d-%d-%d", profileID, s.clk.NowMillis(), s.c602Seq.Add(1)),
				Action:            "kick",
				Slot:              targetSlot,
				ExpectedAccountID: &target,
				Revision:          &rev,
			}
			reply, cErr := s.roomHub.Command(profileID, gen, req, nil, nil, nil)
			if cErr != nil {
				return cs.Send(protocol.EncodeTip(uint32(f.MsgID), cErr.Error()))
			}
			if !reply.OK && reply.Error != nil {
				return cs.Send(protocol.EncodeTip(uint32(f.MsgID), reply.Error.Message))
			}
			s.flushRoomEvents(0)
		case 21, 22: // Close / Open room slot (ROPT_CLOSE / ROPT_OPEN)
			if _, inSoloPvE := s.getSoloPvERoom(profileID); inSoloPvE {
				return cs.Send(protocol.EncodeRoomOp(op, uint32(profileID), uint32(target)))
			}
			rd, sErr := s.roomHub.AdjustMaxPlayers(profileID, gen, op == 21)
			if sErr != nil {
				return cs.Send(protocol.EncodeTip(uint32(f.MsgID), sErr.Error()))
			}
			pkt := protocol.EncodeRoomOp(op, uint32(profileID), uint32(target))
			for _, m := range rd.Members {
				if m.Connected {
					s.sendRawToPeer(m.ProfileID, pkt)
				}
			}
			s.flushRoomEvents(0)
		case 23: // Set room password (ROPT_PASSWORD)
			newPass := uint32(target)
			rd, pErr := s.roomHub.SetPassword(profileID, gen, newPass)
			if pErr != nil {
				return cs.Send(protocol.EncodeTip(uint32(f.MsgID), pErr.Error()))
			}
			pkt := protocol.EncodeRoomOp(101, uint32(profileID), newPass)
			for _, m := range rd.Members {
				if m.Connected {
					s.sendRawToPeer(m.ProfileID, pkt)
				}
			}
			s.flushRoomEvents(0)
		case 24: // Begin prebattle selection
			s.clearPostBattleScene(profileID)
			if reqMapID, inSoloPvE := s.getSoloPvERoom(profileID); inSoloPvE {
				return s.enterSoloPvE(ctx, cs, profileID, reqMapID, f.MsgID, true)
			}
			if _, bErr := s.roomHub.BeginSelection(profileID, gen); bErr != nil {
				return cs.Send(protocol.EncodeTip(uint32(f.MsgID), bErr.Error()))
			}
			s.flushRoomEvents(0)
		case 26: // Transfer room leader (ROPT_REPLEADER)
			rd, tErr := s.roomHub.TransferOwner(profileID, gen, target)
			if tErr != nil {
				return cs.Send(protocol.EncodeTip(uint32(f.MsgID), tErr.Error()))
			}
			pkt := protocol.EncodeRoomOp(26, uint32(profileID), uint32(target))
			for _, m := range rd.Members {
				if m.Connected {
					s.sendRawToPeer(m.ProfileID, pkt)
				}
			}
			s.flushRoomEvents(0)
		default:
			return cs.Send(protocol.EncodeTip(uint32(f.MsgID), "Thao tác phòng chưa được hỗ trợ."))
		}
		return nil

	case protocol.MsgCHallListLegacy: // C610 RequestStartMatch
		s.clearPostBattleScene(profileID)
		if len(f.Payload) >= 1 && f.Payload[0] == 9 && allZeroBytes(f.Payload[1:]) {
			s.refreshPeerProfile(ctx, profileID, gen)
			if err := s.roomHub.EnqueueRank(profileID, gen); err != nil {
				return cs.Send(protocol.EncodeTip(uint32(f.MsgID), err.Error()))
			}
			s.setHallWatcher(profileID, false)
			_ = cs.Send(protocol.EncodeStartMatch(0, protocol.PoolTypeLadder, 5, 1))
			s.tryMatchRankGroups(ctx)
			s.flushRoomEvents(0)
			return nil
		}
		if len(f.Payload) >= 1 && f.Payload[0] == 2 && allZeroBytes(f.Payload[1:]) {
			if rd, inRoom := s.roomHub.RoomFor(profileID); inRoom {
				for _, m := range rd.Members {
					if m.Connected {
						if _, mGen := s.peerSessionAndGen(m.ProfileID); mGen != "" {
							s.refreshPeerProfile(ctx, m.ProfileID, mGen)
						}
					}
				}
			} else {
				s.refreshPeerProfile(ctx, profileID, gen)
			}
			memberIDs, err := s.roomHub.EnqueuePvP(profileID, gen)
			if err != nil {
				return cs.Send(protocol.EncodeTip(uint32(f.MsgID), err.Error()))
			}
			startPkt := protocol.EncodeStartMatch(0, protocol.PoolTypeCommon, 2, uint32(len(memberIDs)))
			for _, pid := range memberIDs {
				s.setHallWatcher(pid, false)
				s.sendRawToPeer(pid, startPkt)
			}
			s.tryMatchPvPGroups(ctx)
			s.flushRoomEvents(0)
			return nil
		}
		if _, inRoom := s.roomHub.RoomFor(profileID); !inRoom {
			cfg, specs, cErr := s.buildFreelyRoomConfig(ctx, profileID, "", 0, 0)
			if cErr != nil {
				return cs.Send(protocol.EncodeTip(uint32(f.MsgID), cErr.Error()))
			}
			if _, err := s.roomHub.Create(profileID, gen, cfg, specs); err != nil {
				return cs.Send(protocol.EncodeTip(uint32(f.MsgID), err.Error()))
			}
		}
		if _, bErr := s.roomHub.BeginSelection(profileID, gen); bErr != nil {
			return cs.Send(protocol.EncodeTip(uint32(f.MsgID), bErr.Error()))
		}
		s.setHallWatcher(profileID, false)
		s.flushRoomEvents(0)
		return nil

	case protocol.MsgCPrebattleSelect:
		garageRows, gErr := sqlcdb.New(s.pool).ListGarageTanksByProfile(ctx, profileID)
		if gErr != nil {
			return cs.Send(protocol.EncodeTip(uint32(f.MsgID), "Không tải được kho xe."))
		}
		garage := toProtocolGarage(garageRows)
		rd, chosen, selErr := s.roomHub.SelectTank(profileID, gen, f.Payload, garage, s.supportedTanks, s.lookupTankExternal)
		if selErr != nil {
			return cs.Send(protocol.EncodeTip(uint32(f.MsgID), selErr.Error()))
		}
		s.broadcastSelectionMember(rd, profileID, chosen, false)
		s.flushRoomEvents(0)
		return nil

	case protocol.MsgCPrebattleLock:
		if len(f.Payload) < 4 || !allZeroBytes(f.Payload[4:]) {
			s.logger.Warn("prebattle lock invalid payload", slog.Int64("profile_id", profileID), slog.Int("payload_len", len(f.Payload)))
			return cs.Send(protocol.EncodeTip(uint32(f.MsgID), "Mã phòng chọn xe không khớp."))
		}
		rid := binary.LittleEndian.Uint32(f.Payload[:4])
		rd, startedLoading, lockErr := s.roomHub.LockSelection(profileID, gen, rid)
		if lockErr != nil {
			var curRoomID uint32
			if cur, ok := s.roomHub.RoomFor(profileID); ok {
				curRoomID = cur.View.RoomID
			}
			s.logger.Warn("prebattle lock failed",
				slog.Int64("profile_id", profileID),
				slog.Uint64("req_room_id", uint64(rid)),
				slog.Uint64("cur_room_id", uint64(curRoomID)),
				slog.Any("err", lockErr),
			)
			return cs.Send(protocol.EncodeTip(uint32(f.MsgID), lockErr.Error()))
		}
		var lockedTankID uint32
		for _, m := range rd.Members {
			if m.ProfileID == profileID {
				lockedTankID = uint32(m.Profile.TankID)
				break
			}
		}
		lockPkt := protocol.EncodePrebattleLocked(uint32(profileID), lockedTankID)
		for _, m := range rd.Members {
			if m.Connected {
				s.sendRawToPeer(m.ProfileID, lockPkt)
			}
		}
		_ = startedLoading
		s.flushRoomEvents(0)
		return nil

	case protocol.MsgCRoomMap:
		if curMapID, inSoloPvE := s.getSoloPvERoom(profileID); inSoloPvE {
			return s.handleSoloPvERoomMap(ctx, cs, profileID, curMapID, f.Payload, f.MsgID)
		}
		if len(f.Payload) < 4 || !allZeroBytes(f.Payload[4:]) {
			return cs.Send(protocol.EncodeTip(uint32(f.MsgID), "Yêu cầu đổi bản đồ không hợp lệ."))
		}
		reqMapID := int(binary.LittleEndian.Uint32(f.Payload[:4]))
		if cur, ok := s.roomHub.RoomFor(profileID); ok && cur.View.RoomType == 3 {
			if reqLvl, isHero := modes.TeamPvEMinLevel(reqMapID); isHero {
				_, teamLevel, open, tErr := economy.LoadProfileTeamPvEStatus(ctx, s.pool, s.catalog, s.clk, profileID)
				if tErr != nil {
					return cs.Send(protocol.EncodeTip(uint32(f.MsgID), "Không thể kiểm tra trạng thái phụ bản team."))
				}
				if !open || teamLevel < reqLvl {
					return cs.Send(protocol.EncodeTip(uint32(f.MsgID), "Cấp đội chưa đủ để chọn phụ bản này."))
				}
			}
		}
		rd, mErr := s.roomHub.SetMap(profileID, gen, reqMapID)
		if mErr != nil {
			return cs.Send(protocol.EncodeTip(uint32(f.MsgID), mErr.Error()))
		}
		mapPkt := protocol.EncodeRoomMap(uint32(rd.View.MapID))
		for _, m := range rd.Members {
			if m.Connected {
				s.sendRawToPeer(m.ProfileID, mapPkt)
			}
		}
		s.flushRoomEvents(0)
		return nil

	case protocol.MsgCLookRoom:
		roomID, _, _, err := protocol.DecodeLookRoom(f.Payload)
		if err != nil {
			return cs.Send(protocol.EncodeTip(uint32(f.MsgID), "Yêu cầu vào xem phòng không hợp lệ."))
		}
		rd, oErr := s.roomHub.JoinAsObserver(profileID, gen, roomID)
		if oErr != nil {
			return cs.Send(protocol.EncodeTip(uint32(f.MsgID), oErr.Error()))
		}
		s.setHallWatcher(profileID, false)
		if rd.View.Phase == rooms.PhaseBattle && rd.SceneID != 0 {
			s.sendStartGameFor(cs, profileID, rd)
		}
		s.flushRoomEvents(0)
		return nil

	case protocol.MsgCLookScene:
		sceneID, err := protocol.DecodeLookScene(f.Payload)
		if err != nil || sceneID == 0 {
			return cs.Send(protocol.EncodeTip(uint32(f.MsgID), "Yêu cầu xem trận đấu không hợp lệ."))
		}
		if s.battleMgr == nil {
			return nil
		}
		snap, ok := s.battleMgr.AddSpectator(sceneID, profileID)
		if !ok {
			return cs.Send(protocol.EncodeTip(uint32(f.MsgID), "Trận đấu đã kết thúc hoặc không tồn tại."))
		}
		s.setHallWatcher(profileID, false)
		return s.sendFrames(cs, snap.Frames)

	case protocol.MsgCPlayerList:
		listType, site, err := protocol.DecodeRequestPlayerList(f.Payload)
		if err != nil {
			return nil
		}
		resolvedType, pkt := s.buildPlayerListFrame(ctx, profileID, listType, site)
		if resolvedType == 1 {
			s.setHallWatcher(profileID, true)
		}
		return cs.Send(pkt)

	case protocol.MsgCOutHall:
		s.setHallWatcher(profileID, false)
		return nil

	case protocol.MsgCRoomInvite:
		targetName, err := protocol.DecodeRequestRoomInvite(f.Payload)
		if err != nil {
			return cs.Send(protocol.EncodeTip(uint32(f.MsgID), "Yêu cầu mời vào phòng không hợp lệ."))
		}
		rd, inRoom := s.roomHub.RoomFor(profileID)
		if !inRoom || rd.View.Phase != rooms.PhaseWaiting {
			return cs.Send(protocol.EncodeTip(uint32(f.MsgID), "Bạn chưa ở trong phòng chờ."))
		}
		targetPeer, status, ok := s.roomHub.FindPeerByName(targetName)
		if !ok {
			return cs.Send(protocol.EncodeTip(uint32(f.MsgID), "Người chơi không trực tuyến."))
		}
		if targetPeer.ProfileID == profileID {
			return nil
		}
		if s.friendSvc != nil {
			if s.friendSvc.IsBlocked(ctx, profileID, targetPeer.ProfileID) {
				return cs.Send(protocol.EncodeTip(uint32(f.MsgID), "Bạn nằm trong danh sách đen của người chơi này."))
			}
			if s.friendSvc.RejectsStrangers(ctx, targetPeer.ProfileID) && !s.friendSvc.IsFriend(ctx, profileID, targetPeer.ProfileID) {
				return cs.Send(protocol.EncodeTip(uint32(f.MsgID), "Người chơi này đã bật từ chối người lạ."))
			}
		}
		if status != "lobby" {
			return cs.Send(protocol.EncodeTip(uint32(f.MsgID), "Người chơi đang ở trong phòng hoặc trận đấu khác."))
		}
		if rd.View.RoomType == 3 {
			targetTeamID, _, targetOpen, _ := economy.LoadProfileTeamPvEStatus(ctx, s.pool, s.catalog, s.clk, targetPeer.ProfileID)
			if !targetOpen || targetTeamID <= 0 || targetTeamID != rd.Config.GuildTeamID {
				return cs.Send(protocol.EncodeTip(uint32(f.MsgID), "Chỉ có thể mời thành viên cùng đội vào phụ bản team."))
			}
		}
		inviterName := s.roomHub.PeerName(profileID)
		if inviterName == "" {
			inviterName = "Người chơi"
		}
		invitePkt := protocol.EncodeNotifyRoomInvite(protocol.NotifyRoomInviteParams{
			StartName:  inviterName,
			RoomID:     rd.View.RoomID,
			RoomType:   uint8(rd.View.RoomType),
			Password:   rd.Config.Password,
			StartID:    uint32(profileID),
			MapID:      uint32(rd.View.MapID),
			BattleMode: uint32(rd.View.Mode),
		})
		s.sendRawToPeer(targetPeer.ProfileID, invitePkt)
		return nil

	case protocol.MsgCRejectRoomInvite:
		startID, err := protocol.DecodeRejectRoomInvite(f.Payload)
		if err != nil || startID == 0 {
			return nil
		}
		rejecterName := s.roomHub.PeerName(profileID)
		if rejecterName == "" {
			rejecterName = "Người chơi"
		}
		s.sendRawToPeer(int64(startID), protocol.EncodeTip(uint32(f.MsgID), fmt.Sprintf("%s đã từ chối lời mời vào phòng.", rejecterName)))
		return nil

	case protocol.MsgCPrebattleCancel: // C611 RequestStopMatch / prebattle cancel
		if s.roomHub.IsInRankQueue(profileID) {
			_, _ = s.roomHub.CancelRank(profileID, gen)
			_ = cs.Send(protocol.EncodeStopMatch())
			s.flushRoomEvents(0)
			return nil
		}
		if s.roomHub.IsInPvPQueue(profileID) {
			cancelledIDs, _, _ := s.roomHub.CancelPvP(profileID, gen)
			stopPkt := protocol.EncodeStopMatch()
			for _, pid := range cancelledIDs {
				s.sendRawToPeer(pid, stopPkt)
			}
			s.flushRoomEvents(0)
			return nil
		}
		rd, ok := s.roomHub.RoomFor(profileID)
		if !ok || rd.View.Phase != rooms.PhaseSelecting {
			return nil
		}
		s.roomHub.Detach(profileID, gen, "left")
		s.flushRoomEvents(0)
		return nil

	case protocol.MsgCBattleLeave, protocol.MsgCBattleForfeit, protocol.MsgCBattleExitAfterEnd:
		if s.battleMgr != nil {
			s.battleMgr.RemoveSpectator(profileID)
		}
		activeBattle := false
		if s.battleMgr != nil {
			_, activeBattle = s.battleMgr.ActiveMatchForProfile(profileID)
		}
		s.logger.Info("client battle exit packet",
			slog.Int64("profile_id", profileID),
			slog.Int("msg_id", int(f.MsgID)),
			slog.Bool("active_battle", activeBattle),
			slog.String("payload_hex", fmt.Sprintf("%x", f.Payload)),
		)
		rd, ok := s.roomHub.RoomFor(profileID)
		if !ok {
			if activeBattle && s.battleMgr != nil {
				if soloScene, hasSolo := s.battleMgr.SoloSceneForProfile(profileID); hasSolo {
					if f.MsgID == protocol.MsgCBattleExitAfterEnd && !s.battleMgr.IsMatchFinishedForProfile(profileID) {
						return nil
					}
					if f.MsgID != protocol.MsgCBattleExitAfterEnd {
						if len(f.Payload) < 4 || binary.LittleEndian.Uint32(f.Payload[:4]) != soloScene {
							return cs.Send(protocol.EncodeTip(uint32(f.MsgID), "Mã trận cần rời không khớp."))
						}
					}
					s.clearPostBattleScene(profileID)
					_, _ = s.battleMgr.LeaveMatch(profileID, f.MsgID == protocol.MsgCBattleForfeit)
					_ = cs.Send(protocol.EncodeLeaveBattle(soloScene, uint32(profileID)))
					if f.MsgID == protocol.MsgCBattleExitAfterEnd {
						exitType := uint8(2) // BE_T_BACK default
						if len(f.Payload) >= 1 && f.Payload[0] != 0 {
							exitType = f.Payload[0]
						}
						if exitType != 3 {
							if reqMapID, ok := s.getSoloPvERoom(profileID); ok {
								err := s.enterSoloPvE(ctx, cs, profileID, reqMapID, f.MsgID, false)
								s.broadcastFriendPresenceIfChanged(ctx, profileID)
								return err
							}
						}
					}
					s.clearSoloPvERoom(profileID)
					err := cs.Send(protocol.EncodeReturnLobby())
					s.broadcastFriendPresenceIfChanged(ctx, profileID)
					return err
				}
			}
			postInfo, wasPost := s.popPostBattleInfo(profileID)
			postScene := postInfo.sceneID
			if !activeBattle && (f.MsgID == protocol.MsgCBattleExitAfterEnd || len(f.Payload) >= 4) {
				if wasPost {
					if postScene == 0 && len(f.Payload) >= 4 {
						postScene = binary.LittleEndian.Uint32(f.Payload[:4])
					}
					_ = cs.Send(protocol.EncodeLeaveBattle(postScene, uint32(profileID)))
				}
				if err := cs.Send(protocol.EncodeReturnLobby()); err != nil {
					return err
				}
				if wasPost && f.MsgID == protocol.MsgCBattleExitAfterEnd && len(f.Payload) >= 1 && f.Payload[0] == 1 {
					if postInfo.roomType == 9 {
						s.refreshPeerProfile(ctx, profileID, gen)
						if err := s.roomHub.EnqueueRank(profileID, gen); err == nil {
							s.setHallWatcher(profileID, false)
							_ = cs.Send(protocol.EncodeStartMatch(0, protocol.PoolTypeLadder, 5, 1))
							s.tryMatchRankGroups(ctx)
							s.flushRoomEvents(0)
						}
					} else if postInfo.roomType == 2 {
						s.refreshPeerProfile(ctx, profileID, gen)
						if memberIDs, err := s.roomHub.EnqueuePvP(profileID, gen); err == nil {
							startPkt := protocol.EncodeStartMatch(0, protocol.PoolTypeCommon, 2, uint32(len(memberIDs)))
							for _, pid := range memberIDs {
								s.setHallWatcher(pid, false)
								s.sendRawToPeer(pid, startPkt)
							}
							s.tryMatchPvPGroups(ctx)
							s.flushRoomEvents(0)
						}
					}
				}
				return nil
			}
			return nil
		}

		postScene, inPostBattle := s.getPostBattleScene(profileID)
		sceneID := rd.SceneID
		if sceneID == 0 && inPostBattle && postScene != 0 {
			sceneID = postScene
		}
		if sceneID == 0 {
			sceneID = rd.View.RoomID
		}

		if f.MsgID == protocol.MsgCBattleExitAfterEnd {
			// C613 post-battle exit
			if activeBattle && !s.battleMgr.IsMatchFinishedForProfile(profileID) {
				return nil
			}
			s.clearPostBattleScene(profileID)
			exitType := uint8(2) // BE_T_BACK default
			if len(f.Payload) >= 1 && f.Payload[0] != 0 {
				exitType = f.Payload[0]
			}
			if exitType == 3 || rd.View.Ranked || rd.Config.EphemeralMatch {
				// BE_T_EXIT_HALL (or exiting a one-shot Ranked / solo ROOM_PVP match): detach from room and return to main lobby.
				wasRanked := rd.View.Ranked
				wasEphemeralPvP := rd.Config.EphemeralMatch
				if s.battleMgr != nil && activeBattle {
					_, _ = s.battleMgr.LeaveMatch(profileID, false)
				}
				s.roomHub.Detach(profileID, gen, "left")
				_ = cs.Send(protocol.EncodeLeaveBattle(sceneID, uint32(profileID)))
				_ = cs.Send(protocol.EncodeReturnLobby())
				s.flushRoomEventsWithOpts(0, profileID)
				if exitType == 1 && wasRanked {
					s.refreshPeerProfile(ctx, profileID, gen)
					if err := s.roomHub.EnqueueRank(profileID, gen); err == nil {
						s.setHallWatcher(profileID, false)
						_ = cs.Send(protocol.EncodeStartMatch(0, protocol.PoolTypeLadder, 5, 1))
						s.tryMatchRankGroups(ctx)
						s.flushRoomEvents(0)
					}
				} else if exitType == 1 && wasEphemeralPvP {
					s.refreshPeerProfile(ctx, profileID, gen)
					if memberIDs, err := s.roomHub.EnqueuePvP(profileID, gen); err == nil {
						startPkt := protocol.EncodeStartMatch(0, protocol.PoolTypeCommon, 2, uint32(len(memberIDs)))
						for _, pid := range memberIDs {
							s.setHallWatcher(pid, false)
							s.sendRawToPeer(pid, startPkt)
						}
						s.tryMatchPvPGroups(ctx)
						s.flushRoomEvents(0)
					}
				}
				return nil
			}
			// BE_T_BACK (2) or BE_T_PAIR (1) in persistent room: return to waiting room.
			if s.battleMgr != nil && activeBattle {
				_, _ = s.battleMgr.LeaveMatch(profileID, false)
			}
			_ = cs.Send(protocol.EncodeLeaveBattle(sceneID, uint32(profileID)))
			rdNow, stillInRoom := s.roomHub.RoomFor(profileID)
			if stillInRoom && rdNow.View.Phase == rooms.PhaseWaiting {
				s.sendEnterRoomOK(cs, rdNow)
			}
			s.flushRoomEvents(0)
			if exitType == 1 && stillInRoom && rdNow.View.Phase == rooms.PhaseWaiting && rdNow.Config.PartyRoom && rdNow.View.OwnerID == profileID {
				for _, m := range rdNow.Members {
					if m.Connected {
						if _, mGen := s.peerSessionAndGen(m.ProfileID); mGen != "" {
							s.refreshPeerProfile(ctx, m.ProfileID, mGen)
						}
					}
				}
				if memberIDs, err := s.roomHub.EnqueuePvP(profileID, gen); err == nil {
					startPkt := protocol.EncodeStartMatch(0, protocol.PoolTypeCommon, 2, uint32(len(memberIDs)))
					for _, pid := range memberIDs {
						s.sendRawToPeer(pid, startPkt)
					}
					s.tryMatchPvPGroups(ctx)
					s.flushRoomEvents(0)
				}
			}
			return nil
		}

		// MsgCBattleLeave (509) or MsgCBattleForfeit (512)
		inBattlePhase := rd.View.Phase == rooms.PhaseBattle || rd.View.Phase == rooms.PhaseLoading || activeBattle || inPostBattle
		if inBattlePhase {
			if len(f.Payload) < 4 || binary.LittleEndian.Uint32(f.Payload[:4]) != sceneID {
				return cs.Send(protocol.EncodeTip(uint32(f.MsgID), "Mã trận cần rời không khớp."))
			}
			s.clearPostBattleScene(profileID)
			if s.battleMgr != nil {
				_, _ = s.battleMgr.LeaveMatch(profileID, activeBattle)
			}
			s.roomHub.Detach(profileID, gen, "left")
			_ = cs.Send(protocol.EncodeLeaveBattle(sceneID, uint32(profileID)))
			_ = cs.Send(protocol.EncodeReturnLobby())
			s.flushRoomEventsWithOpts(0, profileID)
			return nil
		}
		if rd.View.Phase == rooms.PhaseSelecting {
			s.roomHub.Detach(profileID, gen, "left")
			s.flushRoomEvents(0)
		}
		return nil

	case protocol.MsgCRoomLoadProgress:
		if len(f.Payload) < 16 || !allZeroBytes(f.Payload[16:]) {
			s.logger.Warn("C605 invalid payload", slog.Int64("profile_id", profileID), slog.Int("len", len(f.Payload)), slog.String("hex", fmt.Sprintf("%x", f.Payload)))
			return cs.Send(protocol.EncodeTip(uint32(f.MsgID), "Tiến trình tải không hợp lệ."))
		}
		sceneID := binary.LittleEndian.Uint32(f.Payload[0:4])
		acctID := int64(binary.LittleEndian.Uint32(f.Payload[4:8]))
		delay := binary.LittleEndian.Uint32(f.Payload[8:12])
		progress := binary.LittleEndian.Uint32(f.Payload[12:16])
		if acctID != profileID {
			return cs.Send(protocol.EncodeTip(uint32(f.MsgID), "Tiến trình tải không thuộc trận hiện tại."))
		}
		if delay == 0 {
			delay = 15
		}
		if sceneID == 0 {
			// Waiting-room ping sync (RoomTool.syncRoomDelay sends m_nSceneId=0, m_nLoaded=0).
			if rd, ok := s.roomHub.RoomFor(profileID); ok {
				ratePkt := protocol.EncodeLoadedRate(uint32(profileID), delay, 0)
				for _, m := range rd.Members {
					if m.Connected {
						s.sendRawToPeer(m.ProfileID, ratePkt)
					}
				}
				return nil
			}
			if _, inSoloPvE := s.getSoloPvERoom(profileID); inSoloPvE {
				return cs.Send(protocol.EncodeLoadedRate(uint32(profileID), delay, 0))
			}
			return nil
		}
		if _, inRoom := s.roomHub.RoomFor(profileID); !inRoom && s.battleMgr != nil {
			if soloScene, ok := s.battleMgr.SoloSceneForProfile(profileID); ok && soloScene == sceneID {
				return cs.Send(protocol.EncodeLoadedRate(uint32(profileID), delay, progress))
			}
		}
		rd, pErr := s.roomHub.ReportLoadProgress(profileID, sceneID, progress)
		if pErr != nil {
			if postInfo, inPost := s.getPostBattleInfo(profileID); inPost && postInfo.sceneID == sceneID {
				return nil
			}
			s.logger.Warn("C605 ReportLoadProgress failed", slog.Int64("profile_id", profileID), slog.Uint64("scene_id", uint64(sceneID)), slog.Uint64("progress", uint64(progress)), slog.Any("err", pErr))
			return cs.Send(protocol.EncodeTip(uint32(f.MsgID), pErr.Error()))
		}
		s.logger.Debug("C605 load progress", slog.Int64("profile_id", profileID), slog.Uint64("scene_id", uint64(sceneID)), slog.Uint64("progress", uint64(progress)))
		ratePkt := protocol.EncodeLoadedRate(uint32(profileID), delay, progress)
		for _, b := range rd.Bots {
			ratePkt = append(ratePkt, protocol.EncodeLoadedRate(uint32(b.AccountID), 10, 100)...)
		}
		for _, m := range rd.Members {
			if m.Connected {
				s.sendRawToPeer(m.ProfileID, ratePkt)
			}
		}
		s.flushRoomEvents(0)
		return nil

	case protocol.MsgCBattleSceneReady:
		if len(f.Payload) < 4 || !allZeroBytes(f.Payload[4:]) {
			s.logger.Warn("C552 invalid payload", slog.Int64("profile_id", profileID), slog.Int("len", len(f.Payload)), slog.String("hex", fmt.Sprintf("%x", f.Payload)))
			return cs.Send(protocol.EncodeTip(uint32(f.MsgID), "Yêu cầu vào trận không hợp lệ."))
		}
		sceneID := binary.LittleEndian.Uint32(f.Payload[:4])
		s.logger.Debug("C552 scene ready", slog.Int64("profile_id", profileID), slog.Uint64("scene_id", uint64(sceneID)))
		if _, inRoom := s.roomHub.RoomFor(profileID); !inRoom && s.battleMgr != nil {
			if snapFrames, ok := s.battleMgr.SoloInitialSnapshotFor(profileID, sceneID); ok {
				frames := make([][]byte, 0, 1+len(snapFrames))
				frames = append(frames, protocol.EncodeLoadedRate(uint32(profileID), 15, 100))
				frames = append(frames, snapFrames...)
				return s.sendFrames(cs, frames)
			}
		}
		if rd, inRoom := s.roomHub.RoomFor(profileID); inRoom {
			for _, obs := range rd.Observers {
				if obs.ProfileID == profileID {
					if s.battleMgr != nil {
						if snap, ok := s.battleMgr.AddSpectator(sceneID, profileID); ok {
							frames := make([][]byte, 0, 1+len(snap.Frames))
							frames = append(frames, protocol.EncodeLoadedRate(uint32(profileID), 15, 100))
							frames = append(frames, snap.Frames...)
							return s.sendFrames(cs, frames)
						}
					}
					return nil
				}
			}
		}
		_, opened, rErr := s.roomHub.MarkSceneReady(profileID, sceneID)
		if rErr != nil {
			s.logger.Warn("C552 MarkSceneReady failed", slog.Int64("profile_id", profileID), slog.Uint64("scene_id", uint64(sceneID)), slog.Any("err", rErr))
			return cs.Send(protocol.EncodeTip(uint32(f.MsgID), rErr.Error()))
		}
		if !opened {
			if rd, ok := s.roomHub.RoomFor(profileID); ok {
				ratePkt := protocol.EncodeLoadedRate(uint32(profileID), 15, 100)
				for _, m := range rd.Members {
					if m.Connected {
						s.sendRawToPeer(m.ProfileID, ratePkt)
					}
				}
			}
		}
		s.flushRoomEvents(0)
		return nil
	}
	return nil
}

func (s *Service) handleBarrierOpen(roomID uint32, res rooms.BarrierResult) {
	var ratePrefix []byte
	for _, lr := range res.LoadedRates {
		ratePrefix = append(ratePrefix, protocol.EncodeLoadedRate(lr.AcctID, lr.Delay, lr.Loaded)...)
	}

	var sharedHandle *battle.SharedMatchHandle
	if s.battleMgr != nil && s.catalog != nil {
		humans := make([]battle.SharedHumanSpec, 0, len(res.Room.Members))
		for _, m := range res.Room.Members {
			tankUUID := m.Profile.MatchTankUUID
			if tankUUID == "" {
				tankUUID = m.Profile.SelectedTankUUID
			}
			humans = append(humans, battle.SharedHumanSpec{
				ProfileID:    m.ProfileID,
				AcctID:       uint32(m.ProfileID),
				ActorID:      m.ObjectID,
				Name:         m.Profile.Name,
				Camp:         m.Camp,
				TankUUID:     tankUUID,
				TankID:       m.Profile.TankID,
				TankLevel:    m.Profile.TankLevel,
				TankStrength: m.Profile.TankStrength,
				TankExt:      m.Profile.ExternalID,
				Loadout:      s.buildPlayerLoadout(context.Background(), m.ProfileID, tankUUID, m.Profile.TankID, m.Profile.MilitaryStar),
				Guild:        s.buildGuildBuild(m.Profile.CommandSkill, m.Profile.GuildBuffs),
			})
		}
		botSpecs := make([]battle.SharedBotSpec, 0, len(res.Room.Bots))
		for _, b := range res.Room.Bots {
			ownerPID := b.RankOwnerID
			if ownerPID == 0 && len(res.HumanIDs) > 0 {
				ownerPID = res.HumanIDs[0]
			}
			botSpecs = append(botSpecs, battle.SharedBotSpec{
				OwnerProfileID: ownerPID,
				AcctID:         uint32(b.AccountID),
				ActorID:        b.ObjectID,
				Name:           b.Name,
				Camp:           b.Camp,
				TankID:         b.TankID,
				TankLevel:      b.TankLevel,
				TankStrength:   b.TankStrength,
				TankExt:        b.TankExternal,
				Guild:          s.buildGuildBuild(b.CommandSkill, b.GuildBuffs),
			})
		}
		botAICamps := map[int]string{}
		if pol, ok := res.Room.View.BotAICamps["1"]; ok {
			botAICamps[1] = pol
		}
		if pol, ok := res.Room.View.BotAICamps["2"]; ok {
			botAICamps[2] = pol
		}
		modeKey := res.Room.Config.ModeKey
		if modeKey == "" {
			modeKey = "pk_robo"
		}
		sh, err := s.battleMgr.StartSharedMatch(context.Background(), battle.SharedBattleRequest{
			MatchUUID:   res.MatchUUID,
			RoomID:      res.RoomID,
			SceneID:     res.SceneID,
			MapID:       res.Room.View.MapID,
			RoomType:    uint8(res.Room.View.RoomType),
			Mode:        modeKey,
			Ranked:      res.Ranked,
			Humans:      humans,
			Bots:        botSpecs,
			EnableBotAI: true,
			BotAICamps:  botAICamps,
		})
		if err != nil {
			s.logger.Error("start shared match on barrier open failed", slog.Any("room_id", roomID), slog.Any("err", err))
		} else {
			sharedHandle = sh
			for _, m := range res.Room.Members {
				if !m.Connected {
					s.battleMgr.DisconnectPlayer(m.ProfileID)
				}
			}
			for _, obs := range res.Room.Observers {
				if !obs.Connected {
					continue
				}
				if snap, ok := s.battleMgr.AddSpectator(res.SceneID, obs.ProfileID); ok {
					frames := make([][]byte, 0, 1+len(snap.Frames))
					if len(ratePrefix) > 0 {
						frames = append(frames, ratePrefix)
					}
					frames = append(frames, snap.Frames...)
					s.deliverBattleFrames(obs.ProfileID, res.SceneID, frames)
				}
			}
		}
	}

	s.connMu.Lock()
	hook := s.onBarrierOpenHook
	s.connMu.Unlock()
	if hook != nil {
		hook(roomID, res)
	}

	scenePkt := arena.EncodeSceneUpdate(arena.SceneUpdate{})
	sceneFrame := protocol.EncodeFrame(scenePkt.MsgID, scenePkt.Payload)
	for _, pid := range res.HumanIDs {
		s.clearPostBattleScene(pid)
		var batch []byte
		batch = append(batch, ratePrefix...)
		snapCount := 0
		if sharedHandle != nil {
			snaps := sharedHandle.InitialSnapshotFor(pid)
			snapCount = len(snaps)
			for _, f := range snaps {
				batch = append(batch, f...)
			}
		}
		batch = append(batch, sceneFrame...)
		s.logger.Debug("barrier open deliver",
			slog.Int64("profile_id", pid),
			slog.Uint64("room_id", uint64(roomID)),
			slog.Uint64("scene_id", uint64(res.SceneID)),
			slog.Int("map_id", res.Room.View.MapID),
			slog.Int("snap_frames", snapCount),
			slog.Int("batch_bytes", len(batch)),
		)
		s.sendRawToPeer(pid, batch)
		ctxP, cancelP := context.WithTimeout(context.Background(), 3*time.Second)
		s.broadcastFriendPresenceIfChanged(ctxP, pid)
		cancelP()
	}
}

func (s *Service) deliverBattleFrames(profileID int64, sceneID uint32, frames [][]byte) {
	if len(frames) == 0 {
		return
	}
	var raw []byte
	var specialIDs []uint16
	for _, f := range frames {
		raw = append(raw, f...)
		if len(f) >= 4 {
			mid := binary.LittleEndian.Uint16(f[2:4])
			if mid == protocol.MsgSBattleSettlement || mid == protocol.MsgSSettleAward || mid == protocol.MsgSLeaveBattle || mid == protocol.MsgSRankAttrUpdate {
				specialIDs = append(specialIDs, mid)
			}
		}
	}
	err := s.sendRawToPeerErr(profileID, raw)
	if len(specialIDs) > 0 {
		s.logger.Info("deliverBattleFrames terminal/rank",
			slog.Int64("profile_id", profileID),
			slog.Uint64("scene_id", uint64(sceneID)),
			slog.Any("msg_ids", specialIDs),
			slog.Int("raw_bytes", len(raw)),
			slog.Any("send_err", err),
		)
	}
}

func (s *Service) handleSharedMatchFinish(roomID uint32, res arena.MatchResult, settled *battle.SharedMatchOutcome) {
	if s.roomHub == nil {
		return
	}
	var memberIDs []int64
	sceneID := uint32(0)
	roomType := 2
	if rd, ok := s.roomHub.RoomData(roomID); ok {
		sceneID = rd.SceneID
		roomType = rd.View.RoomType
		for _, m := range rd.Members {
			if m.Connected {
				memberIDs = append(memberIDs, m.ProfileID)
			}
		}
	}
	if sceneID == 0 {
		sceneID = roomID
	}
	for _, pid := range memberIDs {
		if !res.Abandoned && !res.Panicked {
			// Hold each participant in post-battle settlement state until they explicitly exit
			// (C613 / C509 / C512 / room leave) so S1700 does not tear down BattleResultMV.
			s.setPostBattleScene(pid, sceneID, uint8(roomType))
		} else {
			s.clearPostBattleScene(pid)
		}
	}
	if res.Abandoned {
		s.roomHub.CloseRoom(roomID, "abandoned")
	} else {
		_, _ = s.roomHub.EndBattle(roomID)
	}
	s.logger.Info("handleSharedMatchFinish",
		slog.Uint64("room_id", uint64(roomID)),
		slog.Uint64("scene_id", uint64(sceneID)),
		slog.Any("member_ids", memberIDs),
		slog.Bool("abandoned", res.Abandoned),
		slog.Bool("panicked", res.Panicked),
		slog.Bool("sending_s1707", res.Abandoned || res.Panicked),
	)
	for _, pid := range memberIDs {
		if _, gen := s.peerSessionAndGen(pid); gen != "" {
			s.refreshPeerProfile(context.Background(), pid, gen)
		}
		if settled != nil && s.pool != nil && roomType != 1 {
			if hu, ok := settled.HumanUpdates[pid]; ok && !hu.Duplicate {
				if prof, pErr := sqlcdb.New(s.pool).GetProfileByID(context.Background(), pid); pErr == nil {
					s.sendRawToPeer(pid, protocol.EncodeCurrencyUpdate([6]int32{
						int32(prof.Gold),
						int32(prof.Silver),
						int32(prof.Voucher),
						int32(prof.Honor),
						int32(prof.Crystal),
						int32(prof.PresentPoint),
					}))
				}
			}
		}
		if res.Abandoned || res.Panicked {
			// S1707 clears battle state (BattleModel.getInstance().isInBattle = false) on Flash client
			// when a match aborts/panics without a normal S1708 settlement screen.
			s.sendRawToPeer(pid, protocol.EncodeLeaveBattle(sceneID, uint32(pid)))
		}
	}
	s.flushRoomEvents(0)
}

func (s *Service) maybeSendReconnectSnapshot(cs *session.ClientSession, profileID int64) {
	if s.battleMgr == nil {
		return
	}
	rec, ok := s.battleMgr.ReconnectPlayer(profileID)
	if !ok {
		return
	}
	var batch []byte
	if rd, inRoom := s.roomHub.RoomFor(profileID); inRoom {
		cbs, _ := s.buildBriefSlices(rd)
		batch = append(batch, protocol.EncodeStartGame(rec.SceneID, uint32(rec.MapID), rec.RoomType, cbs, nil, 1)...)
		for _, m := range rd.Members {
			batch = append(batch, protocol.EncodeLoadedRate(uint32(m.ProfileID), 15, 100)...)
		}
		for _, b := range rd.Bots {
			batch = append(batch, protocol.EncodeLoadedRate(uint32(b.AccountID), 10, 100)...)
		}
	}
	for _, f := range rec.Frames {
		batch = append(batch, f...)
	}
	if len(batch) > 0 {
		_ = cs.Send(batch)
	}
}

func (s *Service) tryMatchRankGroups(ctx context.Context) {
	groups := s.roomHub.ClaimRankGroups()
	for _, g := range groups {
		ownerID := g.CoordinatorID
		ownerRating := ranked.InitialRating
		if s.pool != nil {
			if brief, err := battle.GetRankBrief(ctx, s.pool, ownerID, s.clk.Now().Unix()); err == nil {
				ownerRating = brief.Rating
			}
		}
		cfg, rankBots := rooms.BuildBotSpecs(bots.RoomScopeRanked, ownerRating, bots.DefaultSetup(), s.catalog, "Đấu Rank")
		if _, err := s.roomHub.CreateRanked(g.ReservationID, cfg, rankBots); err != nil {
			s.logger.Warn("create ranked room failed, releasing group", slog.String("reservation", g.ReservationID), slog.Any("err", err))
			s.roomHub.ReleaseRankGroup(g.ReservationID)
		}
	}
}

func (s *Service) tryMatchPvPGroups(ctx context.Context) {
	_ = ctx
	groups := s.roomHub.ClaimPvPGroups()
	for idx, g := range groups {
		botPool := rooms.BuildPvPMatchBotSpecs(s.catalog, s.clk.NowMillis()+int64(idx)*17)
		if _, err := s.roomHub.CreatePvPMatch(g.ReservationID, botPool); err != nil {
			s.logger.Warn("create pvp match failed, releasing group", slog.String("reservation", g.ReservationID), slog.Any("err", err))
			s.roomHub.ReleasePvPGroup(g.ReservationID)
		}
	}
}

func (s *Service) buildFreelyRoomConfig(
	_ context.Context,
	_ int64,
	customName string,
	reqMapID int,
	password uint32,
) (rooms.RoomConfig, []rooms.BotSpec, error) {
	if customName == "" {
		customName = "Đấu Tự Do"
	}
	cfg, specs := rooms.BuildBotSpecs(bots.RoomScopeCustom, ranked.InitialRating, bots.DefaultSetup(), s.catalog, customName)
	cfg.RoomType = 1
	cfg.MaxPlayers = 10
	cfg.MinPlayers = 2
	cfg.Password = password
	if reqMapID > 0 {
		info, ok := rooms.LookupCustomOrPvPMap(reqMapID)
		if !ok {
			return rooms.RoomConfig{}, nil, errors.New("Bản đồ không được hỗ trợ.")
		}
		cfg.MapID = info.MapID
		cfg.RandomMap = false
		cfg.Mode = info.BattleMode
		cfg.ModeKey = info.ModeKey
	} else {
		// Flash ROOM_FREELY defaults to m_mapId=0 ("Bản đồ ngẫu nhiên").
		cfg.MapID = 0
		cfg.RandomMap = true
		cfg.Mode = 0
		cfg.ModeKey = "pk_robo"
	}
	return cfg, specs, nil
}

func (s *Service) buildCustomRoomConfig(_ context.Context, _ int64, customName string) (rooms.RoomConfig, []rooms.BotSpec) {
	return rooms.BuildBotSpecs(bots.RoomScopeCustom, ranked.InitialRating, bots.DefaultSetup(), s.catalog, customName)
}

func (s *Service) flushRoomEvents(skipDirectJSONFor int64) {
	s.flushRoomEventsWithOpts(skipDirectJSONFor, 0)
}

func (s *Service) flushRoomEventsWithOpts(skipDirectJSONFor int64, skipRoomLeftFor int64) {
	if s.roomHub == nil {
		return
	}
	batches := s.roomHub.DrainDirtyEvents(rooms.MaxPeerEvents)
	for _, batch := range batches {
		cs, gen := s.peerSessionAndGen(batch.ProfileID)
		if cs == nil || gen != batch.Generation {
			continue
		}
		pid := batch.ProfileID
		events := batch.Events
		sendV1Snapshot := false
		sentEnterRoom := false
		sentSelectionPair := false
		sentStartGame := false
		sentReturnLobby := false
		presenceChanged := false

		for _, ev := range events {
			switch ev.Kind {
			case "presence_changed", "invitation_changed", "queue_changed", "peer_disconnected", "selection_changed":
				sendV1Snapshot = true
			case "battle_ended":
				sendV1Snapshot = true
				presenceChanged = true
			case "resync_required":
				sendV1Snapshot = true
				presenceChanged = true
				if rd, ok := s.roomHub.RoomFor(pid); ok {
					switch rd.View.Phase {
					case rooms.PhaseWaiting:
						if _, inPostBattle := s.getPostBattleScene(pid); !inPostBattle && !sentEnterRoom {
							s.sendEnterRoomOK(cs, rd)
							sentEnterRoom = true
						}
					case rooms.PhaseSelecting:
						if !sentSelectionPair {
							s.sendPrebattlePair(cs, rd)
							sentSelectionPair = true
						}
					case rooms.PhaseLoading, rooms.PhaseBattle:
						if !sentStartGame {
							s.sendStartGameFor(cs, pid, rd)
							sentStartGame = true
						}
					}
				}
			case "room_changed":
				sendV1Snapshot = true
				presenceChanged = true
				if _, inPostBattle := s.getPostBattleScene(pid); !inPostBattle {
					if rd, ok := s.roomHub.RoomFor(pid); ok && rd.View.Phase == rooms.PhaseWaiting {
						s.sendRoomDeltaNotify(cs, pid, rd, ev)
						if !sentEnterRoom {
							s.sendEnterRoomOK(cs, rd)
							sentEnterRoom = true
						}
					}
				}
			case "peer_reconnected":
				sendV1Snapshot = true
				if ev.AccountID == pid {
					if rd, ok := s.roomHub.RoomFor(pid); ok {
						if rd.View.Phase == rooms.PhaseSelecting && !sentSelectionPair {
							s.sendPrebattlePair(cs, rd)
							sentSelectionPair = true
						} else if rd.View.Phase == rooms.PhaseLoading && !sentStartGame {
							s.sendStartGameFor(cs, pid, rd)
							sentStartGame = true
						}
					}
				}
			case "selection_cancelled":
				sendV1Snapshot = true
				presenceChanged = true
				if !sentReturnLobby {
					_ = cs.Send(protocol.EncodeReturnLobby())
					sentReturnLobby = true
				}
			case "pvp_queue_cancelled":
				_ = cs.Send(protocol.EncodeStopMatch())
			case "selection_started":
				s.clearPostBattleScene(pid)
				s.setHallWatcher(pid, false)
				sendV1Snapshot = true
				presenceChanged = true
				if rd, ok := s.roomHub.RoomFor(pid); ok && rd.View.Phase == rooms.PhaseSelecting && !sentSelectionPair {
					if rd.View.Ranked || rd.View.RoomType == 2 {
						_ = cs.Send(protocol.EncodeStopMatch())
					}
					s.sendPrebattlePair(cs, rd)
					sentSelectionPair = true
				}
			case "loading_started":
				s.clearPostBattleScene(pid)
				s.setHallWatcher(pid, false)
				sendV1Snapshot = true
				presenceChanged = true
				if rd, ok := s.roomHub.RoomFor(pid); ok && (rd.View.Phase == rooms.PhaseLoading || rd.View.Phase == rooms.PhaseBattle) && !sentStartGame {
					s.sendStartGameFor(cs, pid, rd)
					sentStartGame = true
				}
			case "room_left":
				sendV1Snapshot = true
				presenceChanged = true
				postScene, wasPost := s.popPostBattleScene(pid)
				if pid == skipRoomLeftFor {
					continue
				}
				op := uint8(1)
				if ev.Reason == "kicked" {
					op = 20
				}
				actor := ev.AccountID
				if actor == 0 {
					actor = pid
				}
				leaveScene := ev.RoomID
				if wasPost && postScene != 0 {
					leaveScene = postScene
				}
				_ = cs.Send(protocol.EncodeLeaveBattle(leaveScene, uint32(pid)))
				_ = cs.Send(protocol.EncodeRoomOp(op, uint32(actor), uint32(pid)))
			}
		}

		if presenceChanged {
			s.syncHallIdleState(pid)
			ctxP, cancelP := context.WithTimeout(context.Background(), 3*time.Second)
			s.broadcastFriendPresenceIfChanged(ctxP, pid)
			cancelP()
		}

		if sendV1Snapshot && pid != skipDirectJSONFor && s.isRoomsV1Subscribed(cs) {
			if snap, sErr := s.roomHub.Snapshot(pid, gen, "", "changed"); sErr == nil {
				if frame, eErr := rooms.EncodeRoomsV1Reply(snap); eErr != nil {
					s.logger.Warn("encode S60007 push failed", slog.Int64("profile_id", pid), slog.Any("err", eErr))
				} else {
					_ = cs.Send(frame)
				}
			}
		}
	}
}

func (s *Service) sendRawToPeer(profileID int64, data []byte) {
	_ = s.sendRawToPeerErr(profileID, data)
}

func (s *Service) sendRawToPeerErr(profileID int64, data []byte) error {
	if len(data) == 0 {
		return nil
	}
	cs, _ := s.peerSessionAndGen(profileID)
	if cs == nil {
		s.logger.Warn("sendRawToPeer: peer session nil", slog.Int64("profile_id", profileID), slog.Int("bytes", len(data)))
		return errors.New("peer session nil")
	}
	if err := cs.Send(data); err != nil {
		s.logger.Warn("sendRawToPeer: cs.Send failed", slog.Int64("profile_id", profileID), slog.Int("bytes", len(data)), slog.Any("err", err))
		return err
	}
	return nil
}

// sendRoomDeltaNotify emits incremental Flash room notifications (S1702/S1701)
// for peers already in GameState.ROOM, because Flash ignores duplicate S1700
// state transitions and RoomCommonProxy only updates on PLAYER_ADD / ROOM_OP events.
func (s *Service) sendRoomDeltaNotify(cs *session.ClientSession, recipientID int64, rd rooms.RoomData, ev rooms.PeerEvent) {
	if ev.AccountID == 0 {
		return
	}
	actorU32 := uint32(ev.AccountID)
	switch ev.Reason {
	case "joined":
		if ev.AccountID == recipientID {
			return
		}
		for _, m := range rd.Members {
			if m.ProfileID == ev.AccountID {
				pb, ob := serializeMemberBriefs(m)
				cb := protocol.SerializeCharBrief(pb, ob, 299001, 0, uint8(m.Camp), m.Profile.GuildBuffs)
				_ = cs.Send(protocol.EncodeNotifyRoomAdd(cb, 0))
				return
			}
		}
	case "ready":
		for _, m := range rd.Members {
			if m.ProfileID == ev.AccountID {
				op := uint8(3)
				if m.Ready {
					op = 2
				}
				_ = cs.Send(protocol.EncodeRoomOp(op, actorU32, actorU32))
				return
			}
		}
	case "team":
		_ = cs.Send(protocol.EncodeRoomOp(4, actorU32, actorU32))
	case "left", "disconnected":
		if ev.AccountID != recipientID {
			_ = cs.Send(protocol.EncodeRoomOp(1, actorU32, actorU32))
		}
	case "kicked":
		if ev.AccountID != recipientID {
			_ = cs.Send(protocol.EncodeRoomOp(20, actorU32, actorU32))
		}
	case "bot_added":
		for _, b := range rd.Bots {
			if b.AccountID == ev.AccountID {
				_ = cs.Send(protocol.EncodeNotifyRoomAdd(serializeBotCharBrief(b), 0))
				return
			}
		}
	case "bot_removed":
		_ = cs.Send(protocol.EncodeRoomOp(1, actorU32, actorU32))
	case "ob_joined":
		if ev.AccountID != recipientID {
			for _, obs := range rd.Observers {
				if obs.ProfileID == ev.AccountID {
					pb, ob := serializeMemberBriefs(obs)
					cb := protocol.SerializeCharBrief(pb, ob, 299001, 0, 0, obs.Profile.GuildBuffs)
					_ = cs.Send(protocol.EncodeNotifyRoomAdd(cb, 1))
					return
				}
			}
		}
	case "ob_left":
		if ev.AccountID != recipientID {
			_ = cs.Send(protocol.EncodeRoomOp(1, actorU32, actorU32))
		}
	case "to_ob":
		_ = cs.Send(protocol.EncodeRoomOp(9, actorU32, actorU32))
	case "to_normal":
		for _, m := range rd.Members {
			if m.ProfileID == ev.AccountID {
				_ = cs.Send(protocol.EncodeRoomOp(10, actorU32, uint32(m.Camp)))
				return
			}
		}
	}
}

func (s *Service) sendEnterRoomOK(cs *session.ClientSession, rd rooms.RoomData) {
	_, rcbs := s.buildBriefSlices(rd)
	obsVec := make([][]byte, 0, len(rd.Observers))
	for _, obs := range rd.Observers {
		pb, ob := serializeMemberBriefs(obs)
		cb := protocol.SerializeCharBrief(pb, ob, 299001, 0, 0, obs.Profile.GuildBuffs)
		obsVec = append(obsVec, protocol.SerializeRoomCharBrief(cb, 0, 0))
	}
	stateFlag := uint8(0)
	if rd.View.Phase != rooms.PhaseWaiting {
		stateFlag = 1
	}
	maxNum := uint8(rd.View.MaxPlayers)
	if maxNum == 0 {
		maxNum = 10
	}
	minNum := uint8(rd.View.MinPlayers)
	if minNum == 0 {
		minNum = 2
	}
	frame := protocol.EncodeEnterRoomOK(protocol.EnterRoomOKParams{
		RoomID:      rd.View.RoomID,
		CreateID:    uint32(rd.View.OwnerID),
		MaxNum:      maxNum,
		MinNum:      minNum,
		ObNum:       uint8(rd.MaxObservers),
		Password:    rd.Config.Password,
		Name:        rd.View.Name,
		State:       stateFlag,
		RoomType:    uint8(rd.View.RoomType),
		Mode:        uint32(rd.View.Mode),
		RoomConfig:  protocol.SerializeRoomConfig(uint32(rd.View.MapID), 0, 0, 0, 0),
		CharVec:     rcbs,
		ObserverVec: obsVec,
	})
	_ = cs.Send(frame)
}

func (s *Service) sendPrebattlePair(cs *session.ClientSession, rd rooms.RoomData) {
	cbs, _ := s.buildBriefSlices(rd)
	lockedU32 := make([]uint32, 0, len(rd.LockedIDs)+len(rd.Bots))
	for _, id := range rd.LockedIDs {
		lockedU32 = append(lockedU32, uint32(id))
	}
	for _, b := range rd.Bots {
		lockedU32 = append(lockedU32, uint32(b.AccountID))
	}
	var remSec uint32
	if rd.SelectionRemainingMS > 0 {
		remSec = uint32((rd.SelectionRemainingMS + 999) / 1000)
	}
	frame := protocol.EncodePrebattlePair(rd.View.RoomID, uint32(rd.View.MapID), uint8(rd.View.RoomType), cbs, lockedU32, remSec)
	_ = cs.Send(frame)
}

func (s *Service) sendStartGame(cs *session.ClientSession, rd rooms.RoomData) {
	s.sendStartGameFor(cs, 0, rd)
}

func (s *Service) sendStartGameFor(cs *session.ClientSession, profileID int64, rd rooms.RoomData) {
	cbs, _ := s.buildBriefSlices(rd)
	enterType := uint8(0)
	if profileID != 0 {
		for _, obs := range rd.Observers {
			if obs.ProfileID == profileID {
				enterType = 2 // EST_LOOKER
				break
			}
		}
	}
	startMapID := rd.View.MapID
	if rd.View.RoomType == 3 {
		if canonical, _, err := modes.ResolvePvERequest(startMapID); err == nil {
			startMapID = canonical
		}
	}
	frame := protocol.EncodeStartGame(rd.SceneID, uint32(startMapID), uint8(rd.View.RoomType), cbs, nil, enterType)
	_ = cs.Send(frame)
}

func (s *Service) broadcastSelectionMember(rd rooms.RoomData, actorProfileID int64, chosen protocol.GarageTank, locked bool) {
	var member *rooms.MemberData
	for i := range rd.Members {
		if rd.Members[i].ProfileID == actorProfileID {
			member = &rd.Members[i]
			break
		}
	}
	if member == nil {
		return
	}
	pb, ob := serializeMemberBriefs(*member)
	var batch []byte
	batch = append(batch, protocol.EncodeRoomCharChange(pb, ob)...)
	batch = append(batch, protocol.EncodePrebattleSelected(
		uint32(actorProfileID),
		chosen.TankID,
		uint32(member.Profile.ExternalID),
		uint32(chosen.SkinFrameType),
		member.Profile.CommandSkill,
	)...)
	if locked {
		batch = append(batch, protocol.EncodePrebattleLocked(uint32(actorProfileID), chosen.TankID)...)
	}
	for _, m := range rd.Members {
		if m.Connected {
			s.sendRawToPeer(m.ProfileID, batch)
		}
	}
}

func serializeBotCharBrief(b rooms.BotSpec) []byte {
	pb := protocol.SerializePlayerBrief(protocol.PlayerBrief{
		AcctID:        uint32(b.AccountID),
		CharUUID:      b.CharUUID,
		Name:          b.Name,
		Level:         uint8(b.Level),
		Sex:           1,
		VIPLevel:      uint8(b.VIPLevel),
		ELOSection:    uint8(b.ELOSection),
		PreELOSection: uint8(b.PreELOSection),
		Avatar:        uint32(b.AvatarID),
		DecorateID:    uint32(b.DecorateID),
		ELO:           int16(b.ELO),
		MilitaryStar:  uint32(b.MilitaryStar),
	})
	ob := protocol.SerializeOtherBrief(protocol.OtherBrief{
		TankID:        uint32(b.TankID),
		TankLevel:     uint8(b.TankLevel),
		TankExternal:  uint32(b.TankExternal),
		HaloID:        uint32(b.HaloID),
		SkinFrameType: 1,
		CommandSkill:  b.CommandSkill,
	})
	return protocol.SerializeCharBrief(pb, ob, 299001, 0, uint8(b.Camp), b.GuildBuffs)
}

func (s *Service) buildBriefSlices(rd rooms.RoomData) (charBriefs, roomCharBriefs [][]byte) {
	type row struct {
		objID int
		cb    []byte
		rcb   []byte
	}
	rows := make([]row, 0, len(rd.Members)+len(rd.Bots))
	for _, m := range rd.Members {
		pb, ob := serializeMemberBriefs(m)
		cb := protocol.SerializeCharBrief(pb, ob, 299001, 0, uint8(m.Camp), m.Profile.GuildBuffs)
		readyFlag := uint8(0)
		if m.Ready && m.ProfileID != rd.View.OwnerID {
			readyFlag = 1
		}
		rows = append(rows, row{
			objID: m.ObjectID,
			cb:    cb,
			rcb:   protocol.SerializeRoomCharBrief(cb, readyFlag, 0),
		})
	}
	for _, b := range rd.Bots {
		cb := serializeBotCharBrief(b)
		rows = append(rows, row{
			objID: b.ObjectID,
			cb:    cb,
			rcb:   protocol.SerializeRoomCharBrief(cb, 1, 0),
		})
	}
	// Sort strictly by deterministic 1-based ObjectID (zero map-iteration jitter).
	slices.SortStableFunc(rows, func(a, b row) int {
		return cmp.Compare(a.objID, b.objID)
	})
	charBriefs = make([][]byte, len(rows))
	roomCharBriefs = make([][]byte, len(rows))
	for i, r := range rows {
		charBriefs[i] = r.cb
		roomCharBriefs[i] = r.rcb
	}
	return charBriefs, roomCharBriefs
}

func (s *Service) buildGuildBuild(commandSkill uint32, guildBuffs []uint32) *arena.GuildBuild {
	if commandSkill == 0 && len(guildBuffs) == 0 {
		return nil
	}
	slots := make(map[string]arena.GuildSkillItem, 1+len(guildBuffs))
	if commandSkill > 0 {
		group := int(commandSkill >> 4)
		level := int(commandSkill & 0x0F)
		skillID := 0
		if s != nil && s.catalog != nil && group > 0 && level > 0 {
			if row, err := s.catalog.TableRowRef("GuildSkillTemplate_table.xml", map[string]string{
				"nGuildSkillId": strconv.Itoa(group),
				"nLevel":        strconv.Itoa(level),
			}); err == nil {
				skillID, _ = strconv.Atoi(row["nSkillTpltPvpId"])
			}
		}
		slots["1"] = arena.GuildSkillItem{
			Group: group,
			Level: level,
			Skill: skillID,
		}
	}
	for idx, buffID := range guildBuffs {
		slots[strconv.Itoa(idx+2)] = arena.GuildSkillItem{Skill: int(buffID)}
	}
	return &arena.GuildBuild{Slots: slots}
}

func (s *Service) buildPlayerLoadout(ctx context.Context, profileID int64, tankUUID string, tankID int, militaryStars int) *arena.LoadoutInfo {
	loadout := &arena.LoadoutInfo{
		Human:              true,
		MilitaryStars:      militaryStars,
		MilitaryBuildStars: militaryStars,
	}
	if s.catalog == nil {
		return loadout
	}
	if s.pool != nil && profileID > 0 && tankUUID != "" {
		if attrs, err := economy.BuildCrystalBattleAttributes(ctx, sqlcdb.New(s.pool), s.catalog, profileID, tankUUID); err == nil && len(attrs) > 0 {
			crystals := make([]arena.CrystalAttr, 0, len(attrs))
			for _, a := range attrs {
				crystals = append(crystals, arena.CrystalAttr{
					AttrType:  a.AttrType,
					ValueType: a.ValueType,
					Value:     a.Value,
				})
			}
			loadout.Crystals = crystals
		}
	}
	if militaryStars > 0 {
		if mb, err := economy.BuildMilitaryRank(s.catalog, militaryStars); err == nil && len(mb.Attributes) > 0 {
			mAttrs := make([]arena.CrystalAttr, 0, len(mb.Attributes))
			for _, a := range mb.Attributes {
				mAttrs = append(mAttrs, arena.CrystalAttr{
					AttrType:  a.AttrType,
					ValueType: a.ValueType,
					Value:     a.Value,
				})
			}
			loadout.MilitaryAttrs = mAttrs
		}
	}
	if s.pool != nil && profileID > 0 && tankID > 0 {
		nowSec := time.Now().Unix()
		if s.clk != nil {
			nowSec = s.clk.Now().Unix()
		}
		if sb, err := economy.BuildSkinBattleBonuses(ctx, sqlcdb.New(s.pool), s.catalog, profileID, tankID, nowSec); err == nil {
			var skinAttrs []arena.CrystalAttr
			if len(sb.FlatPre) > 0 {
				keys := make([]int, 0, len(sb.FlatPre))
				for k := range sb.FlatPre {
					keys = append(keys, k)
				}
				slices.Sort(keys)
				for _, k := range keys {
					skinAttrs = append(skinAttrs, arena.CrystalAttr{
						AttrType:  k,
						ValueType: 1,
						Value:     pycompat.FormatString(sb.FlatPre[k]),
					})
				}
			}
			if len(sb.PercentAdd) > 0 {
				keys := make([]int, 0, len(sb.PercentAdd))
				for k := range sb.PercentAdd {
					keys = append(keys, k)
				}
				slices.Sort(keys)
				for _, k := range keys {
					skinAttrs = append(skinAttrs, arena.CrystalAttr{
						AttrType:  k,
						ValueType: 2,
						Value:     pycompat.FormatString(sb.PercentAdd[k]),
					})
				}
			}
			if len(skinAttrs) > 0 {
				loadout.SkinAttrs = skinAttrs
			}
			for _, idStr := range sb.BornBuffIDs {
				if id, aErr := strconv.Atoi(idStr); aErr == nil && id > 0 {
					loadout.SkinBornBuffs = append(loadout.SkinBornBuffs, id)
				}
			}
		}
	}
	return loadout
}

func (s *Service) setHallWatcher(profileID int64, watching bool) {
	s.connMu.Lock()
	if s.hallWatchers == nil {
		s.hallWatchers = make(map[int64]bool)
	}
	if watching {
		s.hallWatchers[profileID] = true
	} else {
		delete(s.hallWatchers, profileID)
	}
	s.connMu.Unlock()
}

func (s *Service) markHallWatcherIfUnset(profileID int64) bool {
	s.connMu.Lock()
	defer s.connMu.Unlock()
	if s.hallWatchers == nil {
		s.hallWatchers = make(map[int64]bool)
	}
	if s.hallWatchers[profileID] {
		return false
	}
	s.hallWatchers[profileID] = true
	return true
}

func (s *Service) isPeerIdleInLobby(profileID int64) bool {
	if s.roomHub == nil || !s.roomHub.IsIdle(profileID) {
		return false
	}
	if _, inSoloPvE := s.getSoloPvERoom(profileID); inSoloPvE {
		return false
	}
	return true
}

func (s *Service) syncHallIdleState(profileID int64) {
	if profileID <= 0 || s.roomHub == nil {
		return
	}
	nowIdle := s.isPeerIdleInLobby(profileID)
	s.connMu.Lock()
	if s.peerSessions[profileID] == nil {
		s.connMu.Unlock()
		return
	}
	if s.lastHallIdle == nil {
		s.lastHallIdle = make(map[int64]bool)
	}
	prevIdle, known := s.lastHallIdle[profileID]
	if known && prevIdle == nowIdle {
		s.connMu.Unlock()
		return
	}
	s.lastHallIdle[profileID] = nowIdle
	hasWatchers := len(s.hallWatchers) > 0
	s.connMu.Unlock()

	if !hasWatchers {
		return
	}
	if nowIdle {
		if prof, ok := s.roomHub.GetPeer(profileID); ok {
			s.broadcastHallDelta(profileID, protocol.EncodeAddPlayerList(serializePeerPlayerBrief(prof)))
		}
		return
	}
	s.broadcastHallDelta(profileID, protocol.EncodeDelPlayerList(uint32(profileID)))
}

func (s *Service) maybeSendInitialHallPlayerList(ctx context.Context, cs *session.ClientSession, profileID int64) {
	if cs == nil || profileID <= 0 {
		return
	}
	if _, err := s.ensureRegistered(ctx, profileID, cs); err != nil {
		return
	}
	if !s.markHallWatcherIfUnset(profileID) {
		return
	}
	_, pkt := s.buildPlayerListFrame(ctx, profileID, 1, 0)
	_ = cs.Send(pkt)
}

func (s *Service) listHallIdlePeers(excludeProfileID int64) []rooms.PeerProfile {
	if s.roomHub == nil {
		return nil
	}
	peers := s.roomHub.ListIdlePeers(excludeProfileID)
	s.connMu.Lock()
	hasSolo := len(s.soloPvERooms) > 0
	var soloMap map[int64]int
	if hasSolo {
		soloMap = make(map[int64]int, len(s.soloPvERooms))
		for k, v := range s.soloPvERooms {
			soloMap[k] = v
		}
	}
	s.connMu.Unlock()
	if !hasSolo {
		return peers
	}
	out := peers[:0]
	for _, p := range peers {
		if _, inSolo := soloMap[p.ProfileID]; !inSolo {
			out = append(out, p)
		}
	}
	return out
}

func (s *Service) buildPlayerListFrame(ctx context.Context, profileID int64, listType uint8, site int32) (uint8, []byte) {
	// RoomPlayerListProxy sends RequestPlayerList with default m_listType=0 and
	// GateManager only routes S1703 m_listType=4 (PLT_ROOMINVITE) to NOTIFY_ROOM_INVITE_LIST.
	if listType == 0 {
		listType = 4
	}
	var peers []rooms.PeerProfile
	switch listType {
	case 1, 4:
		peers = s.listHallIdlePeers(profileID)
	case 2:
		if s.pool != nil && s.roomHub != nil {
			if rows, fErr := sqlcdb.New(s.pool).ListFriendProfiles(ctx, profileID); fErr == nil {
				allowed := make(map[int64]bool, len(rows))
				for _, r := range rows {
					allowed[r.ProfileID] = true
				}
				peers = filterPeersByID(s.roomHub.ListConnectedPeers(profileID), allowed)
			}
		}
	case 3:
		if s.pool != nil && s.roomHub != nil {
			q := sqlcdb.New(s.pool)
			if gm, gErr := q.GetGuildMemberByProfile(ctx, profileID); gErr == nil {
				if members, mErr := q.ListGuildMembersByGuild(ctx, gm.GuildID); mErr == nil {
					allowed := make(map[int64]bool, len(members))
					for _, m := range members {
						allowed[m.ProfileID] = true
					}
					// CorpsModel.updateSelf() overwrites arrPlayerList[0] with self,
					// so keep self at index 0 followed by online guildmates.
					if selfPeer, ok := s.roomHub.GetPeer(profileID); ok {
						peers = append(peers, selfPeer)
					}
					peers = append(peers, filterPeersByID(s.roomHub.ListConnectedPeers(profileID), allowed)...)
				}
			}
		}
	default:
		peers = s.listHallIdlePeers(profileID)
	}

	const pageSize = 30 // HallPlayerModel.PAGE_PLAYER_NUM
	totalPages := (len(peers) + pageSize - 1) / pageSize
	if totalPages < 1 {
		totalPages = 1
	}
	start := int(site)
	if start < 0 {
		start = 0
	}
	var page []rooms.PeerProfile
	if start < len(peers) {
		end := start + pageSize
		if end > len(peers) {
			end = len(peers)
		}
		page = peers[start:end]
	}
	briefs := make([][]byte, len(page))
	for i, peer := range page {
		briefs[i] = serializePeerPlayerBrief(peer)
	}
	return listType, protocol.EncodeNotifyPlayerList(listType, uint8(totalPages), briefs)
}

func (s *Service) broadcastHallDelta(excludeID int64, pkt []byte) {
	if len(pkt) == 0 {
		return
	}
	s.connMu.Lock()
	var targets []*session.ClientSession
	for pid, watching := range s.hallWatchers {
		if !watching || pid == excludeID {
			continue
		}
		if cs := s.peerSessions[pid]; cs != nil {
			targets = append(targets, cs)
		}
	}
	s.connMu.Unlock()
	for _, cs := range targets {
		_ = cs.Send(pkt)
	}
}

func filterPeersByID(peers []rooms.PeerProfile, allowed map[int64]bool) []rooms.PeerProfile {
	var out []rooms.PeerProfile
	for _, p := range peers {
		if allowed[p.ProfileID] {
			out = append(out, p)
		}
	}
	return out
}

func serializePeerPlayerBrief(p rooms.PeerProfile) []byte {
	return protocol.SerializePlayerBrief(protocol.PlayerBrief{
		AcctID:        uint32(p.ProfileID),
		CharUUID:      p.CharUUID,
		Name:          p.Name,
		Level:         uint8(p.Level),
		Sex:           uint8(p.Sex),
		VIPLevel:      uint8(p.VIPLevel),
		ELOSection:    uint8(p.ELOSection),
		PreELOSection: uint8(p.PreELOSection),
		Avatar:        uint32(p.Avatar),
		DecorateID:    uint32(p.DecorateID),
		ELO:           int16(p.ELO),
		BoosterAttack: uint32(p.BoosterAttack),
		MilitaryStar:  uint32(p.MilitaryStar),
	})
}

func serializeMemberBriefs(m rooms.MemberData) (pb, ob []byte) {
	p := m.Profile
	pb = serializePeerPlayerBrief(p)
	ob = protocol.SerializeOtherBrief(protocol.OtherBrief{
		TankID:        uint32(p.TankID),
		TankLevel:     uint8(p.TankLevel),
		BTItemID:      uint32(p.BTItemID),
		BTRank:        uint8(p.BTRank),
		BTLevel:       uint8(p.BTLevel),
		BTUpLevel:     uint8(p.BTUpLevel),
		BTUpCost:      uint32(p.BTUpCost),
		BTRankCost:    uint32(p.BTRankCost),
		TankExternal:  uint32(p.ExternalID),
		HaloID:        uint32(p.HaloID),
		SkinFrameType: uint8(p.SkinFrameType),
		BTAtk:         uint32(p.BTAtk),
		CommandSkill:  p.CommandSkill,
	})
	return pb, ob
}

func toProtocolGarage(rows []sqlcdb.GarageTank) []protocol.GarageTank {
	out := make([]protocol.GarageTank, 0, len(rows))
	for _, r := range rows {
		ext := uint32(r.ExternalID)
		if economy.IsSkinBlocked(int(r.TankID), int(r.ExternalID)) {
			ext = 0
		}
		out = append(out, protocol.GarageTank{
			UUID:          r.Uuid,
			TankID:        uint32(r.TankID),
			Level:         uint8(r.Level),
			ExtFlag:       uint32(r.ExtFlag),
			StthLevel:     uint8(r.StthLevel),
			ExternalID:    ext,
			ContType:      uint8(r.ContType),
			HaloID:        uint32(r.HaloID),
			SkinFrameType: uint8(r.SkinFrameType),
		})
	}
	return out
}

func (s *Service) isSelectionLockedOrExpired(profileID int64) bool {
	if s.roomHub == nil {
		return false
	}
	rd, ok := s.roomHub.RoomFor(profileID)
	if !ok {
		return false
	}
	if rd.View.Phase == rooms.PhaseLoading || rd.View.Phase == rooms.PhaseBattle {
		return true
	}
	if rd.View.Phase != rooms.PhaseSelecting {
		return false
	}
	if rd.SelectionRemainingMS <= 0 {
		return true
	}
	for _, id := range rd.LockedIDs {
		if id == profileID {
			return true
		}
	}
	return false
}

func (s *Service) refreshPeerProfile(ctx context.Context, profileID int64, gen string) {
	if s.roomHub == nil || s.pool == nil || gen == "" {
		return
	}
	snap, err := s.loadSnapshot(ctx, profileID)
	if err != nil {
		return
	}
	prof := s.buildPeerProfile(ctx, profileID, snap)
	_ = s.roomHub.UpdatePeer(profileID, gen, prof)
}

func hasConnectedMember(rd rooms.RoomData) bool {
	for _, m := range rd.Members {
		if m.Connected {
			return true
		}
	}
	return false
}

func (s *Service) notifyRoomProfileChanged(ctx context.Context, cs *session.ClientSession, profileID int64, sendRoomCharChange bool) {
	if s.roomHub == nil {
		return
	}
	_, gen := s.peerSessionAndGen(profileID)
	if gen == "" {
		return
	}
	snap, err := s.loadSnapshot(ctx, profileID)
	if err != nil {
		return
	}
	prof := s.buildPeerProfile(ctx, profileID, snap)
	_ = s.roomHub.UpdatePeer(profileID, gen, prof)
	if rd, ok := s.roomHub.RoomFor(profileID); ok {
		if rd.View.Phase == rooms.PhaseSelecting && !s.isSelectionLockedOrExpired(profileID) {
			if rd2, chosen, updated, rErr := s.roomHub.RefreshSelectingTank(profileID, gen, toProtocolGarage(snap.Tanks), s.lookupTankExternal); rErr == nil && updated {
				s.broadcastSelectionMember(rd2, profileID, chosen, false)
			}
		} else if sendRoomCharChange && cs != nil {
			for _, m := range rd.Members {
				if m.ProfileID == profileID {
					pb, ob := serializeMemberBriefs(m)
					_ = cs.Send(protocol.EncodeRoomCharChange(pb, ob))
					break
				}
			}
		}
	}
	s.flushRoomEvents(0)
}

func (s *Service) playerSavedBattleMode(ctx context.Context, profileID int64) uint32 {
	if s.pool != nil {
		if rows, err := sqlcdb.New(s.pool).ListProfileSettingsByProfile(ctx, profileID); err == nil {
			for _, r := range rows {
				if r.SettingKey == int32(protocol.MsgCSetBattleMode) && r.Value != "" {
					if parsed, pErr := strconv.ParseUint(r.Value, 10, 32); pErr == nil && parsed != 0 {
						return uint32(parsed)
					}
				}
			}
		}
	}
	return 1
}

func allZeroBytes(b []byte) bool {
	for _, v := range b {
		if v != 0 {
			return false
		}
	}
	return true
}
