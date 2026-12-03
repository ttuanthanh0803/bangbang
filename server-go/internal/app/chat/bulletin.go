package chat

import (
	"context"

	"github.com/bangbang/server-go/internal/protocol"
	"github.com/bangbang/server-go/internal/store/postgres/sqlcdb"
)

// MuteProfile bans profileID from sending chat messages until untilSec (Unix seconds).
func (s *Service) MuteProfile(ctx context.Context, profileID, untilSec int64, reason, mutedBy string) error {
	if s.pool == nil {
		return nil
	}
	q := sqlcdb.New(s.pool)
	err := q.UpsertChatMute(ctx, sqlcdb.UpsertChatMuteParams{
		ProfileID:     profileID,
		MutedUntilSec: untilSec,
		Reason:        reason,
		MutedBy:       mutedBy,
	})
	if err == nil {
		s.InvalidateProfile(profileID)
	}
	return err
}

// UnmuteProfile lifts any active chat mute for profileID.
func (s *Service) UnmuteProfile(ctx context.Context, profileID int64) error {
	if s.pool == nil {
		return nil
	}
	q := sqlcdb.New(s.pool)
	err := q.DeleteChatMute(ctx, profileID)
	if err == nil {
		s.InvalidateProfile(profileID)
	}
	return err
}

// BroadcastBulletin pushes an S3502 SystemBulletinNotify to all online CHAT sessions.
func (s *Service) BroadcastBulletin(pos uint32, color, content string, playItemID uint32) {
	frame := protocol.EncodeSystemBulletin(protocol.SystemBulletinNotify{
		Pos:        pos,
		Color:      color,
		Content:    content,
		Platform:   "",
		PlayItemID: playItemID,
	})
	s.sendToAll(frame)
}

// BroadcastGuildBulletin pushes an S3502 SystemBulletinNotify to online members of guildID.
func (s *Service) BroadcastGuildBulletin(ctx context.Context, guildID int64, color, content string, playItemID uint32) error {
	if s.pool == nil || guildID <= 0 {
		return nil
	}
	q := sqlcdb.New(s.pool)
	members, err := q.ListGuildMembersByGuild(ctx, guildID)
	if err != nil {
		return err
	}
	ids := make([]int64, 0, len(members))
	for _, m := range members {
		ids = append(ids, m.ProfileID)
	}
	frame := protocol.EncodeSystemBulletin(protocol.SystemBulletinNotify{
		Pos:        protocol.BulletinPosGuild,
		Color:      color,
		Content:    content,
		Platform:   "",
		PlayItemID: playItemID,
	})
	s.sendToProfiles(ids, frame)
	return nil
}

// BroadcastTemplateBulletin pushes an S3505 SystemTemplateBltNotify to all online CHAT sessions.
func (s *Service) BroadcastTemplateBulletin(bltID uint32, args []string, playItemID uint32) {
	frame := protocol.EncodeSystemTemplateBulletin(protocol.SystemTemplateBltNotify{
		BltID:      bltID,
		Args:       args,
		PlayItemID: playItemID,
	})
	s.sendToAll(frame)
}
