package lobby

import (
	"cmp"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"

	"github.com/jackc/pgx/v5"

	"github.com/bangbang/server-go/internal/app/battle"
	"github.com/bangbang/server-go/internal/app/economy"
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
	ext := int(p.TankExt)
	if ext == 0 {
		ext = s.lookupTankExternal(int(p.TankID), int(p.TankLevel))
	}
	elo := ranked.InitialRating
	eloSection := 1
	boosterAtk := 0
	var guildBuffs []uint32
	var commandSkill uint32
	if s.pool != nil {
		if brief, err := battle.GetRankBrief(ctx, s.pool, profileID, s.clk.Now().Unix()); err == nil {
			elo = brief.Rating
			eloSection = brief.Section.ID
		}
		if s.catalog != nil {
			if score, err := economy.GetActiveBoosterScore(ctx, sqlcdb.New(s.pool), s.catalog, profileID); err == nil {
				boosterAtk = score
			}
		}
		if grp, lvl, buffs, err := economy.GetActiveGuildBuild(ctx, sqlcdb.New(s.pool), profileID); err == nil {
			guildBuffs = buffs
			commandSkill = uint32((grp << 4) | lvl)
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
	if s.roomHub == nil {
		return cs.Send(protocol.EncodeHallDisplayList(nil, nil, 0, 1))
	}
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
		if !ok || rd.View.Phase != rooms.PhaseWaiting {
			return cs.Send(protocol.EncodeTip(uint32(f.MsgID), "Hãy chọn xe trong màn chọn trước trận."))
		}
		garageRows, err := sqlcdb.New(s.pool).ListGarageTanksByProfile(ctx, profileID)
		if err != nil {
			return cs.Send(protocol.EncodeTip(uint32(f.MsgID), "Không tải được kho xe."))
		}
		var prevTank *sqlcdb.GarageTank
		var chosenTank *sqlcdb.GarageTank
		for i := range garageRows {
			if garageRows[i].Uuid == tankUUID && garageRows[i].ContType == 0 {
				chosenTank = &garageRows[i]
			}
			if garageRows[i].ExtFlag&2 != 0 && garageRows[i].Uuid != tankUUID {
				prevTank = &garageRows[i]
			}
		}
		if chosenTank == nil || !s.supportedTanks[int(chosenTank.TankID)] {
			return cs.Send(protocol.EncodeTip(uint32(f.MsgID), "Hãy chọn xe đang sở hữu trong kho."))
		}
		ext := int(chosenTank.ExternalID)
		if ext == 0 {
			ext = s.lookupTankExternal(int(chosenTank.TankID), int(chosenTank.Level))
		}
		q := sqlcdb.New(s.pool)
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
		snap, err := s.loadSnapshot(ctx, profileID)
		if err != nil {
			return err
		}
		prof := s.buildPeerProfile(ctx, profileID, snap)
		if _, err := s.roomHub.UpdateWaitingPlayer(profileID, gen, prof); err != nil {
			return cs.Send(protocol.EncodeTip(uint32(f.MsgID), err.Error()))
		}
		if prevTank != nil {
			pt := toProtocolGarage([]sqlcdb.GarageTank{*prevTank})[0]
			pt.ExtFlag &^= 2
			_ = cs.Send(protocol.EncodeTankUpdate(pt, 8))
		}
		ct := toProtocolGarage([]sqlcdb.GarageTank{*chosenTank})[0]
		ct.ExtFlag |= 2
		_ = cs.Send(protocol.EncodeTankUpdate(ct, 8))
		s.flushRoomEvents(0)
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
		if s.roomHub != nil {
			if s.roomHub.IsInQueue(profileID) {
				return cs.Send(protocol.EncodeTip(uint32(f.MsgID), "Hủy tìm rank trước khi vào phòng khác."))
			}
			if _, inRoom := s.roomHub.RoomFor(profileID); inRoom {
				return cs.Send(protocol.EncodeTip(uint32(f.MsgID), "Hãy rời phòng hiện tại trước khi tạo phòng mới."))
			}
		}
		if len(f.Payload) < 6 {
			return cs.Send(protocol.EncodeTip(uint32(f.MsgID), "Yêu cầu tạo phòng không hợp lệ."))
		}
		if f.Payload[0] == 4 || binary.LittleEndian.Uint32(f.Payload[2:6]) >= 200 {
			reqMapID := int(binary.LittleEndian.Uint32(f.Payload[2:6]))
			if f.Payload[0] != 4 && reqMapID == 0 {
				reqMapID = 201
			}
			return s.enterSoloPvE(ctx, cs, profileID, reqMapID, f.MsgID, false)
		}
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
		if len(f.Payload) < 18 || !allZeroBytes(f.Payload[18:]) {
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
				} else {
					var re *rooms.RoomError
					if errors.As(err, &re) && re.Code != "room_full" && re.Code != "room_missing" && re.Code != "room_started" {
						return cs.Send(protocol.EncodeTip(uint32(f.MsgID), err.Error()))
					}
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
		if len(f.Payload) < 1 {
			return cs.Send(protocol.EncodeTip(uint32(f.MsgID), "Thao tác phòng không hợp lệ."))
		}
		op := f.Payload[0]
		target := profileID
		if len(f.Payload) >= 5 {
			target = int64(binary.LittleEndian.Uint32(f.Payload[1:5]))
		}
		if op != 20 && target != 0 && uint32(target) != 0xFFFFFFFF && target != profileID {
			return cs.Send(protocol.EncodeTip(uint32(f.MsgID), "Thao tác không thuộc nhân vật hiện tại."))
		}
		switch op {
		case 1: // Leave room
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
			if sceneID == 0 {
				sceneID = rd.View.RoomID
			}
			if wasBattle {
				if s.battleMgr != nil {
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
				RequestID:         fmt.Sprintf("c602-kick-%d-%d", profileID, s.clk.NowMillis()),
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
			s.refreshPeerProfile(ctx, profileID, gen)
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

	case protocol.MsgCRoomMap:
		rd, ok := s.roomHub.RoomFor(profileID)
		if !ok {
			return nil
		}
		return cs.Send(protocol.EncodeRoomMap(uint32(rd.View.MapID)))

	case protocol.MsgCPrebattleCancel:
		rd, ok := s.roomHub.RoomFor(profileID)
		if !ok || rd.View.Phase != rooms.PhaseSelecting {
			return nil
		}
		s.roomHub.Detach(profileID, gen, "left")
		s.flushRoomEvents(0)
		return nil

	case protocol.MsgCBattleLeave, protocol.MsgCBattleForfeit, protocol.MsgCBattleExitAfterEnd:
		activeBattle := false
		if s.battleMgr != nil {
			_, activeBattle = s.battleMgr.ActiveMatchForProfile(profileID)
		}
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
					_, _ = s.battleMgr.LeaveMatch(profileID, f.MsgID == protocol.MsgCBattleForfeit)
					_ = cs.Send(protocol.EncodeLeaveBattle(soloScene, uint32(profileID)))
					return cs.Send(protocol.EncodeReturnLobby())
				}
			}
			if !activeBattle && (f.MsgID == protocol.MsgCBattleExitAfterEnd || len(f.Payload) >= 4) {
				return cs.Send(protocol.EncodeReturnLobby())
			}
			return nil
		}

		sceneID := rd.SceneID
		if sceneID == 0 {
			sceneID = rd.View.RoomID
		}

		if f.MsgID == protocol.MsgCBattleExitAfterEnd {
			// C613 post-battle exit
			if activeBattle && !s.battleMgr.IsMatchFinishedForProfile(profileID) {
				return nil
			}
			exitType := uint8(2) // BE_T_BACK default
			if len(f.Payload) >= 1 && f.Payload[0] != 0 {
				exitType = f.Payload[0]
			}
			if exitType == 3 {
				// BE_T_EXIT_HALL: player explicitly clicked "Về sảnh" to leave the room
				if s.battleMgr != nil && activeBattle {
					_, _ = s.battleMgr.LeaveMatch(profileID, false)
				}
				s.roomHub.Detach(profileID, gen, "left")
				_ = cs.Send(protocol.EncodeLeaveBattle(sceneID, uint32(profileID)))
				_ = cs.Send(protocol.EncodeReturnLobby())
				s.flushRoomEventsWithOpts(0, profileID)
				return nil
			}
			// BE_T_BACK (2) or rematch: player clicked "Quay lại" to return to waiting room
			if s.battleMgr != nil && activeBattle {
				_, _ = s.battleMgr.LeaveMatch(profileID, false)
			}
			_ = cs.Send(protocol.EncodeLeaveBattle(sceneID, uint32(profileID)))
			if rd.View.Phase == rooms.PhaseWaiting {
				s.sendEnterRoomOK(cs, rd)
			}
			s.flushRoomEvents(0)
			return nil
		}

		// MsgCBattleLeave (509) or MsgCBattleForfeit (512)
		inBattlePhase := rd.View.Phase == rooms.PhaseBattle || rd.View.Phase == rooms.PhaseLoading || activeBattle
		if inBattlePhase {
			if len(f.Payload) < 4 || binary.LittleEndian.Uint32(f.Payload[:4]) != rd.SceneID {
				return cs.Send(protocol.EncodeTip(uint32(f.MsgID), "Mã trận cần rời không khớp."))
			}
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
			return cs.Send(protocol.EncodeTip(uint32(f.MsgID), "Tiến trình tải không hợp lệ."))
		}
		sceneID := binary.LittleEndian.Uint32(f.Payload[0:4])
		acctID := int64(binary.LittleEndian.Uint32(f.Payload[4:8]))
		progress := binary.LittleEndian.Uint32(f.Payload[12:16])
		if acctID != profileID {
			return cs.Send(protocol.EncodeTip(uint32(f.MsgID), "Tiến trình tải không thuộc trận hiện tại."))
		}
		if _, inRoom := s.roomHub.RoomFor(profileID); !inRoom && s.battleMgr != nil {
			if soloScene, ok := s.battleMgr.SoloSceneForProfile(profileID); ok && soloScene == sceneID {
				return cs.Send(protocol.EncodeLoadedRate(uint32(profileID), 15, progress))
			}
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
		if _, inRoom := s.roomHub.RoomFor(profileID); !inRoom && s.battleMgr != nil {
			if snapFrames, ok := s.battleMgr.SoloInitialSnapshotFor(profileID, sceneID); ok {
				frames := make([][]byte, 0, 1+len(snapFrames))
				frames = append(frames, protocol.EncodeLoadedRate(uint32(profileID), 15, 100))
				frames = append(frames, snapFrames...)
				return s.sendFrames(cs, frames)
			}
		}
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
			var gBuild *arena.GuildBuild
			if b.CommandSkill > 0 || len(b.GuildBuffs) > 0 {
				slots := make(map[string]arena.GuildSkillItem)
				if b.CommandSkill > 0 {
					grp := int(b.CommandSkill >> 4)
					lvl := int(b.CommandSkill & 0x0F)
					slots["1"] = arena.GuildSkillItem{Group: grp, Level: lvl}
				}
				for idx, buffID := range b.GuildBuffs {
					slots[strconv.Itoa(idx+2)] = arena.GuildSkillItem{Skill: int(buffID)}
				}
				gBuild = &arena.GuildBuild{Slots: slots}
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
				Guild:          gBuild,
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
	var memberIDs []int64
	sceneID := uint32(0)
	if rd, ok := s.roomHub.RoomData(roomID); ok {
		sceneID = rd.SceneID
		for _, m := range rd.Members {
			if m.Connected {
				memberIDs = append(memberIDs, m.ProfileID)
			}
		}
	}
	if sceneID == 0 {
		sceneID = roomID
	}
	if res.Abandoned {
		s.roomHub.CloseRoom(roomID, "abandoned")
	} else {
		_, _ = s.roomHub.EndBattle(roomID)
	}
	for _, pid := range memberIDs {
		if _, gen := s.peerSessionAndGen(pid); gen != "" {
			s.refreshPeerProfile(context.Background(), pid, gen)
		}
		// S1707 clears battle state (BattleModel.getInstance().isInBattle = false) on Flash client
		s.sendRawToPeer(pid, protocol.EncodeLeaveBattle(sceneID, uint32(pid)))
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
	s.flushRoomEventsWithOpts(skipDirectJSONFor, 0)
}

func (s *Service) flushRoomEventsWithOpts(skipDirectJSONFor int64, skipRoomLeftFor int64) {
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
		sentReturnLobby := false

		for _, ev := range events {
			switch ev.Kind {
			case "presence_changed", "invitation_changed", "queue_changed", "peer_disconnected", "battle_ended", "selection_changed":
				sendV1Snapshot = true
			case "resync_required":
				sendV1Snapshot = true
				if rd, ok := s.roomHub.RoomFor(p.profileID); ok {
					switch rd.View.Phase {
					case rooms.PhaseWaiting:
						if !sentEnterRoom {
							s.sendEnterRoomOK(p.cs, rd)
							sentEnterRoom = true
						}
					case rooms.PhaseSelecting:
						if !sentSelectionPair {
							s.sendPrebattlePair(p.cs, rd)
							sentSelectionPair = true
						}
					case rooms.PhaseLoading, rooms.PhaseBattle:
						if !sentStartGame {
							s.sendStartGame(p.cs, rd)
							sentStartGame = true
						}
					}
				}
			case "room_changed":
				sendV1Snapshot = true
				if rd, ok := s.roomHub.RoomFor(p.profileID); ok && rd.View.Phase == rooms.PhaseWaiting && !sentEnterRoom {
					s.sendEnterRoomOK(p.cs, rd)
					sentEnterRoom = true
				}
			case "peer_reconnected":
				sendV1Snapshot = true
				if ev.AccountID == p.profileID {
					if rd, ok := s.roomHub.RoomFor(p.profileID); ok {
						if rd.View.Phase == rooms.PhaseSelecting && !sentSelectionPair {
							s.sendPrebattlePair(p.cs, rd)
							sentSelectionPair = true
						} else if rd.View.Phase == rooms.PhaseLoading && !sentStartGame {
							s.sendStartGame(p.cs, rd)
							sentStartGame = true
						}
					}
				}
			case "selection_cancelled":
				sendV1Snapshot = true
				if !sentReturnLobby {
					_ = p.cs.Send(protocol.EncodeReturnLobby())
					sentReturnLobby = true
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
				if p.profileID == skipRoomLeftFor {
					continue
				}
				op := uint8(1)
				if ev.Reason == "kicked" {
					op = 20
				}
				actor := ev.AccountID
				if actor == 0 {
					actor = p.profileID
				}
				_ = p.cs.Send(protocol.EncodeLeaveBattle(ev.RoomID, uint32(p.profileID)))
				_ = p.cs.Send(protocol.EncodeRoomOp(op, uint32(actor), uint32(p.profileID)))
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
	var remSec uint32
	if rd.SelectionRemainingMS > 0 {
		remSec = uint32((rd.SelectionRemainingMS + 999) / 1000)
	}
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

func allZeroBytes(b []byte) bool {
	for _, v := range b {
		if v != 0 {
			return false
		}
	}
	return true
}
