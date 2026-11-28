package lobby

import (
	"context"

	"github.com/bangbang/server-go/internal/app/economy"
	"github.com/bangbang/server-go/internal/protocol"
	"github.com/bangbang/server-go/internal/session"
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
			return true, 4, 0 // PLAYER_STATE.PS_BATTLE
		}
	}
	if s.roomHub != nil {
		if _, inRoom := s.roomHub.ChatRecipients(profileID, false); inRoom {
			return true, 2, 0 // PLAYER_STATE.PS_ROOM
		}
	}
	return true, 1, 0 // PLAYER_STATE.PS_IDLE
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

func (s *Service) deliverFriendResult(callerCS *session.ClientSession, callerID int64, res economy.FriendOpResult) {
	for pid, frames := range res.GateFrames {
		if len(frames) == 0 {
			continue
		}
		if pid == callerID && callerCS != nil {
			_ = s.sendFrames(callerCS, frames)
			continue
		}
		s.connMu.Lock()
		peerCS := s.peerSessions[pid]
		s.connMu.Unlock()
		if peerCS != nil {
			_ = s.sendFrames(peerCS, frames)
		}
	}
	if s.chatSvc != nil {
		for pid, frames := range res.ChatFrames {
			if len(frames) > 0 {
				s.chatSvc.SendToProfile(pid, frames)
			}
		}
	}
}

func (s *Service) handleFriendFrame(ctx context.Context, cs *session.ClientSession, profileID int64, f protocol.Frame) error {
	if s.friendSvc == nil {
		return nil
	}
	switch f.MsgID {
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
		if s.chatSvc != nil {
			s.chatSvc.SendToProfile(profileID, frames)
		}
		return nil

	case protocol.MsgCRequestRefreshFriendData:
		frames, err := s.friendSvc.RefreshFriends(ctx, profileID)
		if err != nil {
			return err
		}
		if s.chatSvc != nil {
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
