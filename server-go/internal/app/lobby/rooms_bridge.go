package lobby

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"

	"github.com/jackc/pgx/v5"

	"github.com/bangbang/server-go/internal/app/battle"
	"github.com/bangbang/server-go/internal/app/rooms"
	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/bots"
	"github.com/bangbang/server-go/internal/domain/ranked"
	"github.com/bangbang/server-go/internal/protocol"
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
	s.roomHub.Sweep()
	s.tryMatchRankGroups(ctx)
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
	s.connMu.Unlock()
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
	s.connMu.Unlock()

	if gen != "" && s.roomHub != nil {
		if s.battleMgr != nil {
			s.battleMgr.DisconnectPlayer(profileID)
		}
		s.roomHub.Unregister(profileID, gen)
		s.flushRoomEvents(0)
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
	ext := int(p.TankExt)
	if ext == 0 {
		ext = s.lookupTankExternal(int(p.TankID), int(p.TankLevel))
	}
	elo := ranked.InitialRating
	eloSection := 1
	if s.pool != nil {
		if brief, err := battle.GetRankBrief(ctx, s.pool, profileID, s.clk.Now().Unix()); err == nil {
			elo = brief.Rating
			eloSection = brief.Section.ID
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
		TankID:           int(p.TankID),
		TankLevel:        int(p.TankLevel),
		TankStrength:     int(p.TankStrength),
		ExternalID:       ext,
		HaloID:           int(p.HaloID),
		SkinFrameType:    int(p.SkinFrameType),
		SelectedTankUUID: p.SelectedTankUuid,
		MatchTankUUID:    p.SelectedTankUuid,
		Status:           "lobby",
	}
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

func (s *Service) handleHallDisplay(cs *session.ClientSession) error {
	waiting := s.roomHub.ListRooms()
	items := make([][]byte, 0, len(waiting))
	for _, r := range waiting {
		items = append(items, protocol.SerializeRoomInfo(protocol.RoomInfo{
			RoomID:     r.RoomID,
			Num:        uint32(r.HumanCount),
			MaxNum:     10,
			MapID:      uint32(r.MapID),
			Mode:       uint32(r.Mode),
			State:      0,
			IsValidate: 1,
			RoomType:   uint8(r.RoomType),
			Name:       r.Name,
		}))
	}
	return cs.Send(protocol.EncodeHallDisplayList(items, nil, 0, 1))
}

func (s *Service) handleRoomFrame(ctx context.Context, cs *session.ClientSession, profileID int64, f protocol.Frame) error {
	gen, err := s.ensureRegistered(ctx, profileID, cs)
	if err != nil {
		return cs.Send(protocol.EncodeTip(uint32(f.MsgID), err.Error()))
	}

	switch f.MsgID {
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
		}
		reply, cmdErr := s.roomHub.Command(profileID, gen, req, createCfg, createBots, addBot)
		if cmdErr != nil {
			return cs.Send(protocol.EncodeTip(uint32(f.MsgID), cmdErr.Error()))
		}
		frame, encErr := rooms.EncodeRoomsV1Reply(reply)
		if encErr != nil {
			return encErr
		}
		if err := cs.Send(frame); err != nil {
			return err
		}
		if req.Action == "rank_queue" {
			s.tryMatchRankGroups(ctx)
		}
		s.flushRoomEvents(profileID)
		return nil

	case protocol.MsgCRoomCreate:
		roomName := ""
		if len(f.Payload) >= 12 {
			r := protocol.NewReader(f.Payload[10:])
			if parsed, rErr := r.ReadPString(); rErr == nil {
				roomName = parsed
			}
		}
		cfg, specs := s.buildCustomRoomConfig(ctx, profileID, roomName)
		if _, err := s.roomHub.Create(profileID, gen, cfg, specs); err != nil {
			return cs.Send(protocol.EncodeTip(uint32(f.MsgID), err.Error()))
		}
		s.flushRoomEvents(0)
		return nil

	case protocol.MsgCRoomJoin:
		if len(f.Payload) != 18 {
			return cs.Send(protocol.EncodeTip(uint32(f.MsgID), "Yêu cầu vào phòng không hợp lệ."))
		}
		codeNum := binary.LittleEndian.Uint32(f.Payload[:4])
		if codeNum != 0 {
			if _, err := s.roomHub.Join(profileID, gen, fmt.Sprintf("%06d", codeNum), nil); err != nil {
				return cs.Send(protocol.EncodeTip(uint32(f.MsgID), err.Error()))
			}
		} else {
			joined := false
			for _, candidate := range s.roomHub.ListRooms() {
				if candidate.HumanCount >= 10 {
					continue
				}
				if _, err := s.roomHub.Join(profileID, gen, candidate.Code, nil); err == nil {
					joined = true
					break
				}
			}
			if !joined {
				cfg, specs := s.buildCustomRoomConfig(ctx, profileID, "")
				if _, err := s.roomHub.Create(profileID, gen, cfg, specs); err != nil {
					return cs.Send(protocol.EncodeTip(uint32(f.MsgID), err.Error()))
				}
			}
		}
		s.flushRoomEvents(0)
		return nil

	case protocol.MsgCRoomOp:
		if len(f.Payload) != 5 {
			return cs.Send(protocol.EncodeTip(uint32(f.MsgID), "Thao tác phòng không hợp lệ."))
		}
		op := f.Payload[0]
		target := int64(binary.LittleEndian.Uint32(f.Payload[1:5]))
		if target != 0 && target != profileID {
			return cs.Send(protocol.EncodeTip(uint32(f.MsgID), "Thao tác không thuộc nhân vật hiện tại."))
		}
		switch op {
		case 1: // Leave room
			s.roomHub.Detach(profileID, gen, "left")
			_ = cs.Send(protocol.EncodeRoomOp(1, uint32(profileID), uint32(profileID)))
			_ = cs.Send(protocol.EncodeReturnLobby())
			s.flushRoomEvents(0)
		case 2, 3: // Ready / Unready
			ready := op == 2
			req := rooms.RoomsV1Request{
				V:         rooms.RoomsV1Version,
				RequestID: fmt.Sprintf("c602-%d-%d", profileID, s.clk.NowMillis()),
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
				RequestID: fmt.Sprintf("c602-team-%d-%d", profileID, s.clk.NowMillis()),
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
		case 24: // Begin prebattle selection
			if _, bErr := s.roomHub.BeginSelection(profileID, gen); bErr != nil {
				return cs.Send(protocol.EncodeTip(uint32(f.MsgID), bErr.Error()))
			}
			s.flushRoomEvents(0)
		default:
			return cs.Send(protocol.EncodeTip(uint32(f.MsgID), "Thao tác phòng chưa được hỗ trợ."))
		}
		return nil

	case protocol.MsgCHallListLegacy:
		if len(f.Payload) >= 1 && f.Payload[0] == 9 && allZeroBytes(f.Payload[1:]) {
			if err := s.roomHub.EnqueueRank(profileID, gen); err != nil {
				return cs.Send(protocol.EncodeTip(uint32(f.MsgID), err.Error()))
			}
			s.tryMatchRankGroups(ctx)
			s.flushRoomEvents(0)
			return nil
		}
		if _, inRoom := s.roomHub.RoomFor(profileID); !inRoom {
			cfg, specs := s.buildCustomRoomConfig(ctx, profileID, "")
			if _, err := s.roomHub.Create(profileID, gen, cfg, specs); err != nil {
				return cs.Send(protocol.EncodeTip(uint32(f.MsgID), err.Error()))
			}
		}
		if _, bErr := s.roomHub.BeginSelection(profileID, gen); bErr != nil {
			return cs.Send(protocol.EncodeTip(uint32(f.MsgID), bErr.Error()))
		}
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

	case protocol.MsgCPrebattleCancel, protocol.MsgCBattleLeave, protocol.MsgCBattleForfeit, protocol.MsgCBattleExitAfterEnd:
		var oldScene uint32
		if rd, ok := s.roomHub.RoomFor(profileID); ok {
			oldScene = rd.SceneID
		}
		if s.battleMgr != nil && f.MsgID != protocol.MsgCPrebattleCancel {
			forfeit := f.MsgID == protocol.MsgCBattleLeave || f.MsgID == protocol.MsgCBattleForfeit
			_, _ = s.battleMgr.LeaveMatch(profileID, forfeit)
		}
		s.roomHub.Detach(profileID, gen, "left")
		if oldScene != 0 {
			_ = cs.Send(protocol.EncodeLeaveBattle(oldScene, uint32(profileID)))
		}
		_ = cs.Send(protocol.EncodeReturnLobby())
		s.flushRoomEvents(0)
		return nil

	case protocol.MsgCRoomLoadProgress:
		if len(f.Payload) < 16 || !allZeroBytes(f.Payload[16:]) {
			return cs.Send(protocol.EncodeTip(uint32(f.MsgID), "Tiến trình tải không hợp lệ."))
		}
		sceneID := binary.LittleEndian.Uint32(f.Payload[0:4])
		acctID := int64(binary.LittleEndian.Uint32(f.Payload[4:8]))
		progress := binary.LittleEndian.Uint32(f.Payload[12:16])
		if acctID != profileID {
			return cs.Send(protocol.EncodeTip(uint32(f.MsgID), "Tiến trình tải không thuộc trận hiện tại."))
		}
		rd, pErr := s.roomHub.ReportLoadProgress(profileID, sceneID, progress)
		if pErr != nil {
			return cs.Send(protocol.EncodeTip(uint32(f.MsgID), pErr.Error()))
		}
		ratePkt := protocol.EncodeLoadedRate(uint32(profileID), 15, progress)
		for _, m := range rd.Members {
			if m.Connected {
				s.sendRawToPeer(m.ProfileID, ratePkt)
			}
		}
		s.flushRoomEvents(0)
		return nil

	case protocol.MsgCBattleSceneReady:
		if len(f.Payload) < 4 || !allZeroBytes(f.Payload[4:]) {
			return cs.Send(protocol.EncodeTip(uint32(f.MsgID), "Yêu cầu vào trận không hợp lệ."))
		}
		sceneID := binary.LittleEndian.Uint32(f.Payload[:4])
		_, opened, rErr := s.roomHub.MarkSceneReady(profileID, sceneID)
		if rErr != nil {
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
			humans = append(humans, battle.SharedHumanSpec{
				ProfileID:    m.ProfileID,
				AcctID:       uint32(m.ProfileID),
				ActorID:      m.ObjectID,
				Name:         m.Profile.Name,
				Camp:         m.Camp,
				TankID:       m.Profile.TankID,
				TankLevel:    m.Profile.TankLevel,
				TankStrength: m.Profile.TankStrength,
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
			})
		}
		botAICamps := map[int]string{}
		if pol, ok := res.Room.View.BotAICamps["1"]; ok {
			botAICamps[1] = pol
		}
		if pol, ok := res.Room.View.BotAICamps["2"]; ok {
			botAICamps[2] = pol
		}
		sh, err := s.battleMgr.StartSharedMatch(context.Background(), battle.SharedBattleRequest{
			MatchUUID:   res.MatchUUID,
			RoomID:      res.RoomID,
			SceneID:     res.SceneID,
			MapID:       res.Room.View.MapID,
			RoomType:    uint8(res.Room.View.RoomType),
			Mode:        "pk_robo",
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
		}
	}

	scenePkt := arena.EncodeSceneUpdate(arena.SceneUpdate{})
	sceneFrame := protocol.EncodeFrame(scenePkt.MsgID, scenePkt.Payload)
	for _, pid := range res.HumanIDs {
		var batch []byte
		batch = append(batch, ratePrefix...)
		if sharedHandle != nil {
			for _, f := range sharedHandle.InitialSnapshotFor(pid) {
				batch = append(batch, f...)
			}
		}
		batch = append(batch, sceneFrame...)
		s.sendRawToPeer(pid, batch)
	}

	s.connMu.Lock()
	hook := s.onBarrierOpenHook
	s.connMu.Unlock()
	if hook != nil {
		hook(roomID, res)
	}
}

func (s *Service) deliverBattleFrames(profileID int64, _ uint32, frames [][]byte) {
	if len(frames) == 0 {
		return
	}
	var raw []byte
	for _, f := range frames {
		raw = append(raw, f...)
	}
	s.sendRawToPeer(profileID, raw)
}

func (s *Service) handleSharedMatchFinish(roomID uint32, res arena.MatchResult, _ *battle.SharedMatchOutcome) {
	if s.roomHub == nil {
		return
	}
	if res.Abandoned {
		s.roomHub.CloseRoom(roomID, "abandoned")
	} else {
		_, _ = s.roomHub.EndBattle(roomID)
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

func (s *Service) buildCustomRoomConfig(ctx context.Context, ownerProfileID int64, customName string) (rooms.RoomConfig, []rooms.BotSpec) {
	saved := bots.DefaultSetup()
	if s.pool != nil {
		if row, err := sqlcdb.New(s.pool).GetCustomBotSetup(ctx, ownerProfileID); err == nil {
			var parsed bots.Setup
			if json.Unmarshal(row.Setup, &parsed) == nil {
				if valid, vErr := bots.ValidateSetup(parsed); vErr == nil {
					saved = valid
				}
			}
		} else if !errors.Is(err, pgx.ErrNoRows) {
			s.logger.Warn("load custom bot setup failed", slog.Int64("profile_id", ownerProfileID), slog.Any("err", err))
		}
	}
	return rooms.BuildBotSpecs(bots.RoomScopeCustom, ranked.InitialRating, saved, s.catalog, customName)
}

func (s *Service) flushRoomEvents(skipDirectJSONFor int64) {
	peers := s.allPeerSessions()
	for _, p := range peers {
		events, err := s.roomHub.DrainEvents(p.profileID, p.gen, rooms.MaxPeerEvents)
		if err != nil || len(events) == 0 {
			continue
		}
		sendV1Snapshot := false
		sentEnterRoom := false
		sentSelectionPair := false
		sentStartGame := false

		for _, ev := range events {
			switch ev.Kind {
			case "presence_changed", "invitation_changed", "queue_changed":
				sendV1Snapshot = true
			case "room_changed":
				sendV1Snapshot = true
				if rd, ok := s.roomHub.RoomFor(p.profileID); ok && rd.View.Phase == rooms.PhaseWaiting && !sentEnterRoom {
					s.sendEnterRoomOK(p.cs, rd)
					sentEnterRoom = true
				}
			case "selection_started":
				sendV1Snapshot = true
				if rd, ok := s.roomHub.RoomFor(p.profileID); ok && rd.View.Phase == rooms.PhaseSelecting && !sentSelectionPair {
					s.sendPrebattlePair(p.cs, rd)
					sentSelectionPair = true
				}
			case "loading_started":
				sendV1Snapshot = true
				if rd, ok := s.roomHub.RoomFor(p.profileID); ok && (rd.View.Phase == rooms.PhaseLoading || rd.View.Phase == rooms.PhaseBattle) && !sentStartGame {
					s.sendStartGame(p.cs, rd)
					sentStartGame = true
				}
			case "room_left":
				sendV1Snapshot = true
				_ = p.cs.Send(protocol.EncodeReturnLobby())
			}
		}

		if sendV1Snapshot && p.profileID != skipDirectJSONFor {
			if snap, sErr := s.roomHub.Snapshot(p.profileID, p.gen, "", "changed"); sErr == nil {
				if frame, eErr := rooms.EncodeRoomsV1Reply(snap); eErr == nil {
					_ = p.cs.Send(frame)
				}
			}
		}
	}
}

func (s *Service) sendRawToPeer(profileID int64, data []byte) {
	if len(data) == 0 {
		return
	}
	cs, _ := s.peerSessionAndGen(profileID)
	if cs != nil {
		_ = cs.Send(data)
	}
}

func (s *Service) sendEnterRoomOK(cs *session.ClientSession, rd rooms.RoomData) {
	_, rcbs := s.buildBriefSlices(rd)
	stateFlag := uint8(0)
	if rd.View.Phase != rooms.PhaseWaiting {
		stateFlag = 1
	}
	frame := protocol.EncodeEnterRoomOK(protocol.EnterRoomOKParams{
		RoomID:     rd.View.RoomID,
		CreateID:   uint32(rd.View.OwnerID),
		MaxNum:     10,
		MinNum:     2,
		ObNum:      0,
		Name:       rd.View.Name,
		State:      stateFlag,
		RoomType:   uint8(rd.View.RoomType),
		Mode:       uint32(rd.View.Mode),
		RoomConfig: protocol.SerializeRoomConfig(uint32(rd.View.MapID), 0, 0, 0, 0),
		CharVec:    rcbs,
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
	remSec := uint32((rd.SelectionRemainingMS + 999) / 1000)
	frame := protocol.EncodePrebattlePair(rd.View.RoomID, uint32(rd.View.MapID), uint8(rd.View.RoomType), cbs, lockedU32, remSec)
	_ = cs.Send(frame)
}

func (s *Service) sendStartGame(cs *session.ClientSession, rd rooms.RoomData) {
	cbs, _ := s.buildBriefSlices(rd)
	frame := protocol.EncodeStartGame(rd.SceneID, uint32(rd.View.MapID), uint8(rd.View.RoomType), cbs, nil, 0)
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
		if m.Ready {
			readyFlag = 1
		}
		rows = append(rows, row{
			objID: m.ObjectID,
			cb:    cb,
			rcb:   protocol.SerializeRoomCharBrief(cb, readyFlag, 0),
		})
	}
	for _, b := range rd.Bots {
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
		cb := protocol.SerializeCharBrief(pb, ob, 299001, 0, uint8(b.Camp), b.GuildBuffs)
		rows = append(rows, row{
			objID: b.ObjectID,
			cb:    cb,
			rcb:   protocol.SerializeRoomCharBrief(cb, 1, 0),
		})
	}
	// Sort strictly by deterministic 1-based ObjectID (zero map-iteration jitter).
	for i := 0; i < len(rows); i++ {
		for j := i + 1; j < len(rows); j++ {
			if rows[j].objID < rows[i].objID {
				rows[i], rows[j] = rows[j], rows[i]
			}
		}
	}
	charBriefs = make([][]byte, len(rows))
	roomCharBriefs = make([][]byte, len(rows))
	for i, r := range rows {
		charBriefs[i] = r.cb
		roomCharBriefs[i] = r.rcb
	}
	return charBriefs, roomCharBriefs
}

func serializeMemberBriefs(m rooms.MemberData) (pb, ob []byte) {
	p := m.Profile
	pb = protocol.SerializePlayerBrief(protocol.PlayerBrief{
		AcctID:        uint32(m.ProfileID),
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
	ob = protocol.SerializeOtherBrief(protocol.OtherBrief{
		TankID:        uint32(p.TankID),
		TankLevel:     uint8(p.TankLevel),
		TankExternal:  uint32(p.ExternalID),
		HaloID:        uint32(p.HaloID),
		SkinFrameType: uint8(p.SkinFrameType),
		CommandSkill:  p.CommandSkill,
	})
	return pb, ob
}

func toProtocolGarage(rows []sqlcdb.GarageTank) []protocol.GarageTank {
	out := make([]protocol.GarageTank, 0, len(rows))
	for _, r := range rows {
		out = append(out, protocol.GarageTank{
			UUID:          r.Uuid,
			TankID:        uint32(r.TankID),
			Level:         uint8(r.Level),
			ExtFlag:       uint32(r.ExtFlag),
			StthLevel:     uint8(r.StthLevel),
			ExternalID:    uint32(r.ExternalID),
			ContType:      uint8(r.ContType),
			HaloID:        uint32(r.HaloID),
			SkinFrameType: uint8(r.SkinFrameType),
		})
	}
	return out
}

func allZeroBytes(b []byte) bool {
	for _, v := range b {
		if v != 0 {
			return false
		}
	}
	return true
}
