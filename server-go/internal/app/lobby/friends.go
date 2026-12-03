package lobby

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"strings"

	"github.com/bangbang/server-go/internal/app/economy"
	"github.com/bangbang/server-go/internal/domain/ranked"
	"github.com/bangbang/server-go/internal/protocol"
	"github.com/bangbang/server-go/internal/session"
	"github.com/bangbang/server-go/internal/store/postgres/sqlcdb"
)

func (s *Service) friendPresence(profileID int64) (bool, uint8, uint8) {
	s.connMu.Lock()
	online := s.peerSessions[profileID] != nil
	s.connMu.Unlock()
	if !online {
		return false, 0, 0
	}
	if s.battleMgr != nil {
		if _, inBattle := s.battleMgr.ChatRecipients(profileID, false); inBattle {
			if s.roomHub != nil {
				if rd, inRoom := s.roomHub.RoomFor(profileID); inRoom {
					return true, 4, uint8(rd.View.RoomType)
				}
			}
			if _, inSoloPvE := s.getSoloPvERoom(profileID); inSoloPvE {
				return true, 4, 4
			}
			if sc, hasSolo := s.battleMgr.SoloSceneForProfile(profileID); hasSolo && sc != 0 {
				return true, 4, 7
			}
			return true, 4, 0 // PLAYER_STATE.PS_BATTLE
		}
	}
	if s.roomHub != nil {
		if rd, inRoom := s.roomHub.RoomFor(profileID); inRoom {
			return true, 2, uint8(rd.View.RoomType) // PLAYER_STATE.PS_ROOM
		}
	}
	if _, inSoloPvE := s.getSoloPvERoom(profileID); inSoloPvE {
		return true, 2, 4
	}
	return true, 1, 0 // PLAYER_STATE.PS_IDLE
}

func (s *Service) charLiveState(profileID int64) (state uint8, roomID uint32, roomType uint8, sceneID uint32) {
	s.connMu.Lock()
	online := s.peerSessions[profileID] != nil
	s.connMu.Unlock()
	if !online {
		return 0, 0, 0, 0
	}
	if s.roomHub != nil {
		if rd, inRoom := s.roomHub.RoomFor(profileID); inRoom {
			if s.battleMgr != nil {
				if _, inBattle := s.battleMgr.ChatRecipients(profileID, false); inBattle {
					return 4, rd.View.RoomID, uint8(rd.View.RoomType), rd.SceneID
				}
			}
			return 2, rd.View.RoomID, uint8(rd.View.RoomType), rd.SceneID
		}
	}
	if s.battleMgr != nil {
		if sc, hasSolo := s.battleMgr.SoloSceneForProfile(profileID); hasSolo {
			rt := uint8(7)
			if _, inSoloPvE := s.getSoloPvERoom(profileID); inSoloPvE {
				rt = 4
			}
			return 4, 0, rt, sc
		}
	}
	if _, inSoloPvE := s.getSoloPvERoom(profileID); inSoloPvE {
		return 2, 0, 4, 0
	}
	return 1, 0, 0, 0
}

func boolToU8(v bool) uint8 {
	if v {
		return 1
	}
	return 0
}

func (s *Service) broadcastFriendPresenceIfChanged(ctx context.Context, profileID int64) {
	if s.friendSvc == nil || s.chatSvc == nil || profileID <= 0 {
		return
	}
	online, st, rt := s.friendPresence(profileID)
	key := [3]uint8{boolToU8(online), st, rt}
	s.connMu.Lock()
	if s.peerSessions[profileID] == nil {
		s.connMu.Unlock()
		return
	}
	if s.lastPresence == nil {
		s.lastPresence = make(map[int64][3]uint8)
	}
	if prev, ok := s.lastPresence[profileID]; ok && prev == key {
		s.connMu.Unlock()
		return
	}
	s.lastPresence[profileID] = key
	s.connMu.Unlock()
	s.broadcastFriendPresence(ctx, profileID)
}

func (s *Service) broadcastFriendPresence(ctx context.Context, profileID int64) {
	if s.friendSvc == nil {
		return
	}
	chatFrames, gateFrames, err := s.friendSvc.NotifyPresenceChangeDual(ctx, profileID)
	if err != nil {
		return
	}
	if s.chatSvc != nil {
		for fid, frames := range chatFrames {
			s.chatSvc.SendToProfile(fid, frames)
		}
	}
	for fid, frames := range gateFrames {
		s.sendGateFramesToProfile(nil, 0, fid, frames)
	}
}

func (s *Service) sendGateFramesToProfile(callerCS *session.ClientSession, callerID, pid int64, frames [][]byte) {
	if len(frames) == 0 {
		return
	}
	if pid == callerID && callerCS != nil {
		_ = s.sendFrames(callerCS, frames)
		return
	}
	s.connMu.Lock()
	peerCS := s.peerSessions[pid]
	s.connMu.Unlock()
	if peerCS != nil {
		_ = s.sendFrames(peerCS, frames)
	}
}

func (s *Service) deliverFriendResult(callerCS *session.ClientSession, callerID int64, res economy.FriendOpResult) {
	for pid, frames := range res.GateFrames {
		s.sendGateFramesToProfile(callerCS, callerID, pid, frames)
	}
	for pid, frames := range res.ChatFrames {
		if len(frames) == 0 {
			continue
		}
		if s.chatSvc != nil && s.chatSvc.HasSession(pid) {
			s.chatSvc.SendToProfile(pid, frames)
			continue
		}
		if tips := res.ChatFallbackGateTips[pid]; len(tips) > 0 {
			s.sendGateFramesToProfile(callerCS, callerID, pid, tips)
		}
	}
}

func (s *Service) buildQuickAddPlayerBrief(ctx context.Context, p sqlcdb.Profile) []byte {
	var eloSec uint8
	var elo int16
	var boosterAtk uint32
	if s.pool != nil {
		q := sqlcdb.New(s.pool)
		if rating, err := q.GetProfileRankRating(ctx, p.ProfileID); err == nil && rating > 0 {
			elo = int16(rating)
			eloSec = uint8(ranked.SectionForRating(int(rating)).ID)
		}
		if s.catalog != nil {
			if score, err := economy.GetActiveBoosterScore(ctx, q, s.catalog, p.ProfileID); err == nil && score > 0 {
				boosterAtk = uint32(score)
			}
		}
	}
	return protocol.SerializePlayerBrief(protocol.PlayerBrief{
		AcctID:        uint32(p.ProfileID),
		CharUUID:      p.CharUuid,
		Name:          p.Name,
		Level:         uint8(p.Level),
		Sex:           uint8(p.Sex),
		VIPLevel:      uint8(p.VipLevel),
		ELOSection:    eloSec,
		PreELOSection: eloSec,
		Avatar:        uint32(p.Avatar),
		DecorateID:    uint32(p.DecorateID),
		ELO:           elo,
		BoosterAttack: boosterAtk,
	})
}

func (s *Service) handleFriendFrame(ctx context.Context, cs *session.ClientSession, profileID int64, f protocol.Frame) error {
	if s.friendSvc == nil {
		return nil
	}
	switch f.MsgID {
	case protocol.MsgCRequestCharState:
		targetUUID, err := protocol.DecodeRequestCharState(f.Payload)
		if err != nil {
			return nil
		}
		frame, err := s.friendSvc.BuildCharStateFrame(ctx, targetUUID, s.charLiveState)
		if err != nil {
			return err
		}
		if len(frame) > 0 {
			return cs.Send(frame)
		}
		return nil

	case protocol.MsgCRequestQuickAddFriend:
		count, err := protocol.DecodeRequestQuickAddFriend(f.Payload)
		if err != nil {
			return nil
		}
		onlineSet := s.onlineProfileSet()
		var onlineIDs []int64
		seen := make(map[int64]bool, len(onlineSet))
		idleBriefByID := make(map[int64][]byte)
		if s.roomHub != nil {
			for _, peer := range s.roomHub.ListIdlePeers(profileID) {
				if peer.ProfileID != profileID && !seen[peer.ProfileID] {
					seen[peer.ProfileID] = true
					onlineIDs = append(onlineIDs, peer.ProfileID)
					idleBriefByID[peer.ProfileID] = serializePeerPlayerBrief(peer)
				}
			}
		}
		var extraOnline []int64
		for pid := range onlineSet {
			if pid != profileID && !seen[pid] {
				extraOnline = append(extraOnline, pid)
			}
		}
		slices.Sort(extraOnline)
		onlineIDs = append(onlineIDs, extraOnline...)

		cands, err := s.friendSvc.QuickAddCandidates(ctx, profileID, onlineIDs, int(count))
		if err != nil {
			return err
		}
		briefs := make([][]byte, 0, len(cands))
		for _, cand := range cands {
			if pb, ok := idleBriefByID[cand.ProfileID]; ok {
				briefs = append(briefs, pb)
			} else {
				briefs = append(briefs, s.buildQuickAddPlayerBrief(ctx, cand))
			}
		}
		return cs.Send(protocol.EncodeNotifyPlayerList(protocol.PlayerListTypeQuickFriendAdd, 1, briefs))

	case protocol.MsgCRequestAddFriend:
		targetName, origin, err := protocol.DecodeRequestAddFriend(f.Payload)
		if err != nil {
			if s.logger != nil {
				s.logger.Warn("friend decode C750 failed", slog.Int("mid", int(f.MsgID)), slog.Int64("profile_id", profileID), slog.Any("err", err))
			}
			return nil
		}
		if s.logger != nil {
			s.logger.Info("friend C750 request add", slog.Int64("profile_id", profileID), slog.String("target", targetName), slog.Int("origin", int(origin)))
		}
		res, err := s.friendSvc.RequestAddFriend(ctx, profileID, targetName, origin)
		if err != nil {
			return err
		}
		s.deliverFriendResult(cs, profileID, res)
		return nil

	case protocol.MsgCApproveFriendApply:
		approveUUID, err := protocol.DecodeApproveFriendApply(f.Payload)
		if err != nil {
			if s.logger != nil {
				s.logger.Warn("friend decode C751 failed", slog.Int("mid", int(f.MsgID)), slog.Int64("profile_id", profileID), slog.Any("err", err))
			}
			return nil
		}
		if s.logger != nil {
			s.logger.Info("friend C751 approve apply", slog.Int64("profile_id", profileID), slog.String("uuid", approveUUID))
		}
		res, err := s.friendSvc.ApproveFriendApply(ctx, profileID, approveUUID)
		if err != nil {
			return err
		}
		s.deliverFriendResult(cs, profileID, res)
		return nil

	case protocol.MsgCApproveAllFriendApply:
		if s.logger != nil {
			s.logger.Info("friend C752 approve all", slog.Int64("profile_id", profileID))
		}
		res, err := s.friendSvc.ApproveAllFriendApply(ctx, profileID)
		if err != nil {
			return err
		}
		s.deliverFriendResult(cs, profileID, res)
		return nil

	case protocol.MsgCIgnoreFriendApply:
		ignoreUUID, err := protocol.DecodeIgnoreFriendApply(f.Payload)
		if err != nil {
			if s.logger != nil {
				s.logger.Warn("friend decode C753 failed", slog.Int("mid", int(f.MsgID)), slog.Int64("profile_id", profileID), slog.Any("err", err))
			}
			return nil
		}
		if s.logger != nil {
			s.logger.Info("friend C753 ignore apply", slog.Int64("profile_id", profileID), slog.String("uuid", ignoreUUID))
		}
		res, err := s.friendSvc.IgnoreFriendApply(ctx, profileID, ignoreUUID)
		if err != nil {
			return err
		}
		s.deliverFriendResult(cs, profileID, res)
		return nil

	case protocol.MsgCIgnoreAllFriendApply:
		if s.logger != nil {
			s.logger.Info("friend C754 ignore all", slog.Int64("profile_id", profileID))
		}
		res, err := s.friendSvc.IgnoreAllFriendApply(ctx, profileID)
		if err != nil {
			return err
		}
		s.deliverFriendResult(cs, profileID, res)
		return nil

	case protocol.MsgCRequestFriendApplyList:
		frames, err := s.friendSvc.GetFriendApplyList(ctx, profileID)
		if err != nil {
			return err
		}
		if s.chatSvc != nil && s.chatSvc.HasSession(profileID) {
			s.chatSvc.SendToProfile(profileID, frames)
		}
		return nil

	case protocol.MsgCRequestRefreshFriendData:
		frames, err := s.friendSvc.RefreshFriends(ctx, profileID)
		if err != nil {
			return err
		}
		if s.chatSvc != nil && s.chatSvc.HasSession(profileID) {
			s.chatSvc.SendToProfile(profileID, frames)
		}
		return nil

	case protocol.MsgCDeleteSocialRelation:
		relType, targetUUID, err := protocol.DecodeDeleteSocialRelation(f.Payload)
		if err != nil {
			if s.logger != nil {
				s.logger.Warn("friend decode C712 failed", slog.Int("mid", int(f.MsgID)), slog.Int64("profile_id", profileID), slog.Any("err", err))
			}
			return nil
		}
		if relType != protocol.SocialRelTypeFriend {
			return nil
		}
		if s.logger != nil {
			s.logger.Info("friend C712 delete friend", slog.Int64("profile_id", profileID), slog.String("target_uuid", targetUUID))
		}
		res, err := s.friendSvc.DeleteFriend(ctx, profileID, targetUUID)
		if err != nil {
			return err
		}
		s.deliverFriendResult(cs, profileID, res)
		return nil

	case protocol.MsgCRelationAdd:
		targetName, relType, err := protocol.DecodeRequestAddRelation(f.Payload)
		if err != nil {
			if s.logger != nil {
				s.logger.Warn("friend decode C701 failed", slog.Int("mid", int(f.MsgID)), slog.Int64("profile_id", profileID), slog.Any("err", err))
			}
			return nil
		}
		if s.logger != nil {
			s.logger.Info("friend C701 add relation", slog.Int64("profile_id", profileID), slog.String("target", targetName), slog.Int("rel_type", int(relType)))
		}
		res, err := s.friendSvc.AddRelation(ctx, profileID, targetName, relType)
		if err != nil {
			return err
		}
		s.deliverFriendResult(cs, profileID, res)
		return nil

	case protocol.MsgCRelationDelete:
		targetUUID, relType, err := protocol.DecodeRequestDeleteRelation(f.Payload)
		if err != nil {
			if s.logger != nil {
				s.logger.Warn("friend decode C702 failed", slog.Int("mid", int(f.MsgID)), slog.Int64("profile_id", profileID), slog.Any("err", err))
			}
			return nil
		}
		if s.logger != nil {
			s.logger.Info("friend C702 delete relation", slog.Int64("profile_id", profileID), slog.String("target_uuid", targetUUID), slog.Int("rel_type", int(relType)))
		}
		res, err := s.friendSvc.DeleteRelation(ctx, profileID, targetUUID, relType)
		if err != nil {
			return err
		}
		s.deliverFriendResult(cs, profileID, res)
		return nil

	default:
		return nil
	}
}

func (s *Service) handleFriendChatCommand(ctx context.Context, profileID int64, rawContent string) bool {
	if s.friendSvc == nil {
		return false
	}
	trimmed := strings.TrimSpace(rawContent)
	if !strings.HasPrefix(trimmed, "/") {
		return false
	}
	cmd := trimmed
	arg := ""
	if idx := strings.IndexAny(trimmed, " \t"); idx >= 0 {
		cmd = trimmed[:idx]
		arg = strings.TrimSpace(trimmed[idx+1:])
	}
	switch strings.ToLower(cmd) {
	case "/loimoi", "/applies":
		names, err := s.friendSvc.ListPendingApplyNames(ctx, profileID)
		if err != nil {
			if s.logger != nil {
				s.logger.Warn("friend chat /loimoi failed", slog.Int64("profile_id", profileID), slog.Any("err", err))
			}
			return true
		}
		msg := "Hiện không có lời mời kết bạn nào."
		if len(names) > 0 {
			msg = fmt.Sprintf("Lời mời kết bạn (%d): %s. Gõ /dongy [tên] để đồng ý hoặc /tuchoi [tên] để từ chối.", len(names), strings.Join(names, ", "))
		}
		s.sendGateFramesToProfile(nil, 0, profileID, [][]byte{
			protocol.EncodeTip(uint32(protocol.MsgCRequestFriendApplyList), msg),
		})
		return true

	case "/dongy", "/accept", "/kb":
		res, ok, err := s.friendSvc.ApproveFriendApplyByName(ctx, profileID, arg)
		if err != nil {
			if s.logger != nil {
				s.logger.Warn("friend chat /dongy failed", slog.Int64("profile_id", profileID), slog.String("arg", arg), slog.Any("err", err))
			}
			return true
		}
		if !ok {
			s.sendGateFramesToProfile(nil, 0, profileID, [][]byte{
				protocol.EncodeTip(uint32(protocol.MsgCApproveFriendApply), "Hiện không có lời mời kết bạn nào để đồng ý."),
			})
			return true
		}
		s.deliverFriendResult(nil, 0, res)
		return true

	case "/tuchoi", "/ignore":
		res, ok, err := s.friendSvc.IgnoreFriendApplyByName(ctx, profileID, arg)
		if err != nil {
			if s.logger != nil {
				s.logger.Warn("friend chat /tuchoi failed", slog.Int64("profile_id", profileID), slog.String("arg", arg), slog.Any("err", err))
			}
			return true
		}
		if !ok {
			s.sendGateFramesToProfile(nil, 0, profileID, [][]byte{
				protocol.EncodeTip(uint32(protocol.MsgCIgnoreFriendApply), "Hiện không có lời mời kết bạn nào để từ chối."),
			})
			return true
		}
		s.deliverFriendResult(nil, 0, res)
		s.sendGateFramesToProfile(nil, 0, profileID, [][]byte{
			protocol.EncodeTip(uint32(protocol.MsgCIgnoreFriendApply), "Đã từ chối lời mời kết bạn."),
		})
		return true

	default:
		return false
	}
}
