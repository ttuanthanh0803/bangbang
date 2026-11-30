package chat

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/bangbang/server-go/internal/protocol"
	"github.com/bangbang/server-go/internal/store/postgres/sqlcdb"
)

func (s *Service) routeMessage(
	ctx context.Context,
	q *sqlcdb.Queries,
	senderProf sqlcdb.Profile,
	receiverName string,
	outMsg protocol.ChatMessage,
	now time.Time,
) error {
	ch := outMsg.Contents.Channel
	switch ch {
	case protocol.ChatChannelPrivate:
		return s.routePrivate(ctx, q, senderProf, receiverName, outMsg, now)

	case protocol.ChatChannelNormal:
		s.stampRateLimit(senderProf.ProfileID, ch, now)
		s.sendToAll(protocol.EncodeChatMessage(outMsg))
		return nil

	case protocol.ChatChannelRoom, protocol.ChatChannelRoomCamp:
		s.mu.RLock()
		rooms := s.rooms
		s.mu.RUnlock()
		if rooms == nil {
			return nil
		}
		ids, ok := rooms.ChatRecipients(senderProf.ProfileID, ch == protocol.ChatChannelRoomCamp)
		if !ok || len(ids) == 0 {
			return nil
		}
		s.stampRateLimit(senderProf.ProfileID, ch, now)
		s.sendToProfiles(ids, protocol.EncodeChatMessage(outMsg))
		return nil

	case protocol.ChatChannelScene, protocol.ChatChannelSceneCamp:
		sameCamp := ch == protocol.ChatChannelSceneCamp
		s.mu.RLock()
		battles := s.battles
		rooms := s.rooms
		s.mu.RUnlock()

		var ids []int64
		var ok bool
		if battles != nil {
			ids, ok = battles.ChatRecipients(senderProf.ProfileID, sameCamp)
		}
		// PvpChatProxy sends CHANNEL_SCENE_CAMP during prebattle tank selection before Arena starts.
		if (!ok || len(ids) == 0) && rooms != nil {
			ids, ok = rooms.ChatRecipients(senderProf.ProfileID, sameCamp)
		}
		if !ok || len(ids) == 0 {
			return nil
		}
		s.stampRateLimit(senderProf.ProfileID, ch, now)
		s.sendToProfiles(ids, protocol.EncodeChatMessage(outMsg))
		return nil

	case protocol.ChatChannelGuild:
		member, err := q.GetGuildMemberByProfile(ctx, senderProf.ProfileID)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return nil
			}
			return err
		}
		members, err := q.ListGuildMembersByGuild(ctx, member.GuildID)
		if err != nil {
			return err
		}
		ids := make([]int64, 0, len(members))
		for _, m := range members {
			ids = append(ids, m.ProfileID)
		}
		s.stampRateLimit(senderProf.ProfileID, ch, now)
		s.sendToProfiles(ids, protocol.EncodeChatMessage(outMsg))
		return nil

	case protocol.ChatChannelTeam:
		member, err := q.GetGuildMemberByProfile(ctx, senderProf.ProfileID)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return nil
			}
			return err
		}
		if member.TeamID <= 0 {
			return nil
		}
		members, err := q.ListGuildMembersByTeam(ctx, member.TeamID)
		if err != nil {
			return err
		}
		ids := make([]int64, 0, len(members))
		for _, m := range members {
			ids = append(ids, m.ProfileID)
		}
		s.stampRateLimit(senderProf.ProfileID, ch, now)
		s.sendToProfiles(ids, protocol.EncodeChatMessage(outMsg))
		return nil

	case protocol.ChatChannelWorld, protocol.ChatChannelBugle, protocol.ChatChannelGlobal:
		return s.handleBugle(ctx, senderProf.ProfileID, outMsg, now)

	case protocol.ChatChannelGM:
		s.stampRateLimit(senderProf.ProfileID, ch, now)
		s.sendToAll(protocol.EncodeChatMessage(outMsg))
		return nil

	default:
		return nil
	}
}

func (s *Service) routePrivate(
	ctx context.Context,
	q *sqlcdb.Queries,
	senderProf sqlcdb.Profile,
	receiverName string,
	outMsg protocol.ChatMessage,
	now time.Time,
) error {
	targetName := strings.TrimSpace(receiverName)
	if targetName == "" || strings.EqualFold(targetName, senderProf.Name) {
		s.sendError(senderProf.ProfileID, protocol.ChatErrPrivateNoPlayer, "")
		return nil
	}
	targetProf, err := q.GetProfileByNameCI(ctx, targetName)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			s.sendError(senderProf.ProfileID, protocol.ChatErrPrivateNoPlayer, "")
			return nil
		}
		return err
	}
	if !s.HasSession(targetProf.ProfileID) {
		s.sendError(senderProf.ProfileID, protocol.ChatErrPrivateNoPlayer, "")
		return nil
	}

	s.mu.RLock()
	blocks := s.blocks
	s.mu.RUnlock()
	if blocks != nil {
		blocked := false
		if wb, ok := blocks.(WhisperBlockChecker); ok {
			blocked = wb.IsWhisperBlocked(ctx, senderProf.ProfileID, targetProf.ProfileID)
		} else {
			blocked = blocks.IsBlocked(ctx, senderProf.ProfileID, targetProf.ProfileID)
		}
		if blocked {
			s.sendError(senderProf.ProfileID, protocol.ChatErrBeenBlocked, "")
			return nil
		}
	}

	outMsg.Contents.ReceiverOid = uint32(targetProf.ProfileID)
	outMsg.Contents.ReceiverUUID = targetProf.CharUuid
	outMsg.Contents.Receiver = targetProf.Name
	outMsg.Contents.ReceiverVipLvl = clampU8(targetProf.VipLevel)

	s.stampRateLimit(senderProf.ProfileID, protocol.ChatChannelPrivate, now)
	s.sendToProfiles([]int64{targetProf.ProfileID, senderProf.ProfileID}, protocol.EncodeChatMessage(outMsg))
	return nil
}
