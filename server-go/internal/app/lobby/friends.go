package lobby

import (
	"context"
	"slices"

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
	if s.friendSvc == nil || s.chatSvc == nil {
		return
	}
	perFriend, err := s.friendSvc.NotifyPresenceChange(ctx, profileID)
	if err != nil || len(perFriend) == 0 {
		return
	}
	for fid, frames := range perFriend {
		s.chatSvc.SendToProfile(fid, frames)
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
			return nil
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
			return nil
		}
		res, err := s.friendSvc.ApproveFriendApply(ctx, profileID, approveUUID)
		if err != nil {
			return err
		}
		s.deliverFriendResult(cs, profileID, res)
		return nil

	case protocol.MsgCApproveAllFriendApply:
		res, err := s.friendSvc.ApproveAllFriendApply(ctx, profileID)
		if err != nil {
			return err
		}
		s.deliverFriendResult(cs, profileID, res)
		return nil

	case protocol.MsgCIgnoreFriendApply:
		ignoreUUID, err := protocol.DecodeIgnoreFriendApply(f.Payload)
		if err != nil {
			return nil
		}
		res, err := s.friendSvc.IgnoreFriendApply(ctx, profileID, ignoreUUID)
		if err != nil {
			return err
		}
		s.deliverFriendResult(cs, profileID, res)
		return nil

	case protocol.MsgCIgnoreAllFriendApply:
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
		if err != nil || relType != protocol.SocialRelTypeFriend {
			return nil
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
			return nil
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
			return nil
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
