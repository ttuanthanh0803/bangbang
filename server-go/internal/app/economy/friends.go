package economy

import (
	"context"
	"errors"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/protocol"
	"github.com/bangbang/server-go/internal/store/postgres/sqlcdb"
)

const (
	// MaxFriends caps the number of friends a player can have.
	MaxFriends = 100
	// MaxFriendApplies caps pending incoming friend requests per player.
	MaxFriendApplies = 50
	// MaxBlacklist caps the number of blacklisted players per player.
	MaxBlacklist = 100
)

// PresenceFunc resolves live online/room/battle state for a profile.
type PresenceFunc func(profileID int64) (online bool, state uint8, roomType uint8)

// FriendOpResult holds outbound frames routed by connection role and recipient profile ID.
type FriendOpResult struct {
	GateFrames map[int64][][]byte
	ChatFrames map[int64][][]byte
}

func (r *FriendOpResult) addGate(profileID int64, frames ...[]byte) {
	if r.GateFrames == nil {
		r.GateFrames = make(map[int64][][]byte)
	}
	r.GateFrames[profileID] = append(r.GateFrames[profileID], frames...)
}

func (r *FriendOpResult) addChat(profileID int64, frames ...[]byte) {
	if r.ChatFrames == nil {
		r.ChatFrames = make(map[int64][][]byte)
	}
	r.ChatFrames[profileID] = append(r.ChatFrames[profileID], frames...)
}

// FriendService manages friendships, pending friend requests, and player blacklists.
type FriendService struct {
	pool     *pgxpool.Pool
	clk      clock.Clock
	presence PresenceFunc
}

// NewFriendService constructs a FriendService.
func NewFriendService(pool *pgxpool.Pool, clk clock.Clock, presence PresenceFunc) *FriendService {
	if clk == nil {
		clk = clock.NewReal()
	}
	return &FriendService{
		pool:     pool,
		clk:      clk,
		presence: presence,
	}
}

// IsBlocked implements chat.BlockChecker: reports whether receiverID has blacklisted senderID.
func (s *FriendService) IsBlocked(ctx context.Context, senderID, receiverID int64) bool {
	if s == nil || s.pool == nil || senderID <= 0 || receiverID <= 0 {
		return false
	}
	blocked, err := sqlcdb.New(s.pool).HasRelation(ctx, sqlcdb.HasRelationParams{
		ProfileID:       receiverID,
		TargetProfileID: senderID,
		RelationType:    protocol.RelationTypeBlack,
	})
	return err == nil && blocked
}

func (s *FriendService) resolvePresence(profileID int64) (bool, uint8, uint8) {
	if s.presence == nil {
		return false, 0, 0
	}
	return s.presence(profileID)
}

func (s *FriendService) buddyFromProfile(p sqlcdb.Profile, lastSeen int64) protocol.GuildBuddyWire {
	online, state, roomType := s.resolvePresence(p.ProfileID)
	return protocol.GuildBuddyWire{
		ProfileID:  uint32(p.ProfileID),
		CharUUID:   p.CharUuid,
		Name:       p.Name,
		Level:      uint8(p.Level),
		Sex:        uint8(p.Sex),
		Connected:  online,
		State:      state,
		RoomType:   roomType,
		VIPLevel:   uint8(p.VipLevel),
		LastSeen:   uint32(max(0, lastSeen)),
		Avatar:     uint32(p.Avatar),
		DecorateID: uint32(p.DecorateID),
	}
}

func (s *FriendService) loadBuddyWire(ctx context.Context, q *sqlcdb.Queries, profileID int64) (protocol.GuildBuddyWire, error) {
	p, err := q.GetProfileByID(ctx, profileID)
	if err != nil {
		return protocol.GuildBuddyWire{}, err
	}
	return s.buddyFromProfile(p, 0), nil
}

func (s *FriendService) listFriendBuddies(ctx context.Context, q *sqlcdb.Queries, profileID int64) ([]protocol.GuildBuddyWire, error) {
	rows, err := q.ListFriendProfiles(ctx, profileID)
	if err != nil {
		return nil, err
	}
	out := make([]protocol.GuildBuddyWire, 0, len(rows))
	for _, r := range rows {
		online, state, roomType := s.resolvePresence(r.ProfileID)
		out = append(out, protocol.GuildBuddyWire{
			ProfileID:  uint32(r.ProfileID),
			CharUUID:   r.CharUuid,
			Name:       r.Name,
			Level:      uint8(r.Level),
			Sex:        uint8(r.Sex),
			Connected:  online,
			State:      state,
			RoomType:   roomType,
			VIPLevel:   uint8(r.VipLevel),
			LastSeen:   uint32(max(0, r.LastSeenSec)),
			Avatar:     uint32(r.Avatar),
			DecorateID: uint32(r.DecorateID),
		})
	}
	return out, nil
}

func listApplyWires(ctx context.Context, q *sqlcdb.Queries, targetID int64) ([]protocol.FriendApplyWire, error) {
	rows, err := q.ListFriendApplies(ctx, targetID)
	if err != nil {
		return nil, err
	}
	out := make([]protocol.FriendApplyWire, 0, len(rows))
	for _, r := range rows {
		out = append(out, protocol.FriendApplyWire{
			CharUUID:    r.CharUuid,
			Name:        r.Name,
			AvatarID:    uint32(r.Avatar),
			Level:       uint8(r.Level),
			VIPLevel:    uint8(r.VipLevel),
			Sex:         uint8(r.Sex),
			ApplyOrigin: uint8(r.ApplyOrigin),
		})
	}
	return out, nil
}

func clampApplyCount(n int) uint8 {
	if n < 0 {
		return 0
	}
	if n > 255 {
		return 255
	}
	return uint8(n)
}

// InitChatFrames returns S10005 (friend list) and S10003 (pending apply count) for CHAT bind.
func (s *FriendService) InitChatFrames(ctx context.Context, profileID int64) ([][]byte, error) {
	if s.pool == nil {
		return nil, nil
	}
	q := sqlcdb.New(s.pool)
	friends, err := s.listFriendBuddies(ctx, q, profileID)
	if err != nil {
		return nil, err
	}
	applyCount, err := q.CountFriendApplies(ctx, profileID)
	if err != nil {
		return nil, err
	}
	return [][]byte{
		protocol.EncodeNotifyInitFriendData(friends),
		protocol.EncodeNotifyFriendApplyCount(clampApplyCount(int(applyCount))),
	}, nil
}

// InitRelationFrames returns S1508 (blacklisted buddy briefs) and S1900 (relation init) for GATE final sync.
func (s *FriendService) InitRelationFrames(ctx context.Context, profileID int64) ([][]byte, error) {
	if s.pool == nil {
		return nil, nil
	}
	q := sqlcdb.New(s.pool)
	rows, err := q.ListRelationsByProfile(ctx, profileID)
	if err != nil {
		return nil, err
	}
	var attentions []protocol.RelationFriendWire
	var blacks []string
	var blackBuddies []protocol.GuildBuddyWire
	for _, r := range rows {
		switch r.RelationType {
		case protocol.RelationTypeAttention:
			attentions = append(attentions, protocol.RelationFriendWire{
				FriendUUID: r.CharUuid,
				FriendFlag: 0,
			})
		case protocol.RelationTypeBlack:
			blacks = append(blacks, r.CharUuid)
			online, state, roomType := s.resolvePresence(r.ProfileID)
			blackBuddies = append(blackBuddies, protocol.GuildBuddyWire{
				ProfileID:  uint32(r.ProfileID),
				CharUUID:   r.CharUuid,
				Name:       r.Name,
				Level:      uint8(r.Level),
				Sex:        uint8(r.Sex),
				Connected:  online,
				State:      state,
				RoomType:   roomType,
				VIPLevel:   uint8(r.VipLevel),
				LastSeen:   uint32(max(0, r.LastSeenSec)),
				Avatar:     uint32(r.Avatar),
				DecorateID: uint32(r.DecorateID),
			})
		}
	}
	var frames [][]byte
	if len(blackBuddies) > 0 {
		frames = append(frames, protocol.EncodeGuildBuddyList(blackBuddies))
	}
	frames = append(frames, protocol.EncodeNotifyRelationInit(attentions, blacks))
	return frames, nil
}

// RefreshFriends returns S10006 with up-to-date status for all friends of profileID.
func (s *FriendService) RefreshFriends(ctx context.Context, profileID int64) ([][]byte, error) {
	if s.pool == nil {
		return nil, nil
	}
	friends, err := s.listFriendBuddies(ctx, sqlcdb.New(s.pool), profileID)
	if err != nil {
		return nil, err
	}
	return [][]byte{protocol.EncodeNotifyRefreshFriendData(friends)}, nil
}

// GetFriendApplyList returns S10002 and S10003 for profileID.
func (s *FriendService) GetFriendApplyList(ctx context.Context, profileID int64) ([][]byte, error) {
	if s.pool == nil {
		return nil, nil
	}
	applies, err := listApplyWires(ctx, sqlcdb.New(s.pool), profileID)
	if err != nil {
		return nil, err
	}
	return [][]byte{
		protocol.EncodeNotifyFriendApplyList(applies),
		protocol.EncodeNotifyFriendApplyCount(clampApplyCount(len(applies))),
	}, nil
}

// NotifyPresenceChange builds S10006 frames for all friends of profileID when profileID connects or disconnects.
func (s *FriendService) NotifyPresenceChange(ctx context.Context, profileID int64) (map[int64][][]byte, error) {
	if s.pool == nil {
		return nil, nil
	}
	q := sqlcdb.New(s.pool)
	selfBuddy, err := s.loadBuddyWire(ctx, q, profileID)
	if err != nil {
		return nil, err
	}
	if !selfBuddy.Connected {
		selfBuddy.LastSeen = uint32(max(0, s.clk.Now().Unix()))
	}
	friends, err := q.ListFriendProfiles(ctx, profileID)
	if err != nil {
		return nil, err
	}
	if len(friends) == 0 {
		return nil, nil
	}
	frame := protocol.EncodeNotifyRefreshFriendData([]protocol.GuildBuddyWire{selfBuddy})
	out := make(map[int64][][]byte, len(friends))
	for _, f := range friends {
		out[f.ProfileID] = [][]byte{frame}
	}
	return out, nil
}

// RequestAddFriend handles C750.
func (s *FriendService) RequestAddFriend(ctx context.Context, callerID int64, targetName string, applyOrigin uint8) (FriendOpResult, error) {
	var res FriendOpResult
	targetName = strings.TrimSpace(targetName)
	if s.pool == nil || targetName == "" {
		return res, nil
	}
	q := sqlcdb.New(s.pool)
	target, err := q.GetProfileByNameLower(ctx, targetName)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			res.addGate(callerID, protocol.EncodeTip(uint32(protocol.MsgCRequestAddFriend), "Không tìm thấy người chơi này."))
			return res, nil
		}
		return res, err
	}
	if target.ProfileID == callerID {
		res.addChat(callerID, protocol.EncodeNotifyApplyFriendResult(protocol.ApplyFriendErrCannotAddSelf))
		return res, nil
	}
	isFriend, err := q.IsFriend(ctx, sqlcdb.IsFriendParams{ProfileID: callerID, FriendProfileID: target.ProfileID})
	if err != nil {
		return res, err
	}
	if isFriend {
		res.addChat(callerID, protocol.EncodeNotifyApplyFriendResult(protocol.ApplyFriendErrAlreadyFriend))
		return res, nil
	}
	inSelfBlack, err := q.HasRelation(ctx, sqlcdb.HasRelationParams{
		ProfileID: callerID, TargetProfileID: target.ProfileID, RelationType: protocol.RelationTypeBlack,
	})
	if err != nil {
		return res, err
	}
	if inSelfBlack {
		res.addChat(callerID, protocol.EncodeNotifyApplyFriendResult(protocol.ApplyFriendErrInSelfBlack))
		return res, nil
	}
	inTargetBlack, err := q.HasRelation(ctx, sqlcdb.HasRelationParams{
		ProfileID: target.ProfileID, TargetProfileID: callerID, RelationType: protocol.RelationTypeBlack,
	})
	if err != nil {
		return res, err
	}
	if inTargetBlack {
		res.addChat(callerID, protocol.EncodeNotifyApplyFriendResult(protocol.ApplyFriendErrInBlacklist))
		return res, nil
	}
	if valStr, sErr := q.GetProfileSetting(ctx, sqlcdb.GetProfileSettingParams{
		ProfileID: target.ProfileID, SettingKey: int32(protocol.MsgCSaveSettingFlags),
	}); sErr == nil {
		if flags, pErr := strconv.ParseUint(valStr, 10, 32); pErr == nil {
			if uint32(flags)&protocol.SettingFlagRejectFriendApply != 0 {
				res.addChat(callerID, protocol.EncodeNotifyApplyFriendResult(protocol.ApplyFriendErrClosed))
				return res, nil
			}
		}
	}
	selfCount, err := q.CountFriends(ctx, callerID)
	if err != nil {
		return res, err
	}
	if selfCount >= MaxFriends {
		res.addChat(callerID, protocol.EncodeNotifyApplyFriendResult(protocol.ApplyFriendErrSelfFull))
		return res, nil
	}
	alreadyApplied, err := q.HasFriendApply(ctx, sqlcdb.HasFriendApplyParams{
		TargetProfileID: target.ProfileID, ApplicantProfileID: callerID,
	})
	if err != nil {
		return res, err
	}
	if alreadyApplied {
		res.addChat(callerID, protocol.EncodeNotifyApplyFriendResult(protocol.ApplyFriendErrAlreadyApply))
		return res, nil
	}

	// If target already has a pending request to caller, auto-accept both into friends.
	reverseApplied, err := q.HasFriendApply(ctx, sqlcdb.HasFriendApplyParams{
		TargetProfileID: callerID, ApplicantProfileID: target.ProfileID,
	})
	if err != nil {
		return res, err
	}
	if reverseApplied {
		targetCount, cErr := q.CountFriends(ctx, target.ProfileID)
		if cErr != nil {
			return res, cErr
		}
		if targetCount < MaxFriends {
			if err := s.acceptPairTx(ctx, callerID, target.ProfileID); err != nil {
				return res, err
			}
			callerBuddy, err := s.loadBuddyWire(ctx, q, callerID)
			if err != nil {
				return res, err
			}
			targetBuddy := s.buddyFromProfile(target, 0)
			callerApplies, err := listApplyWires(ctx, q, callerID)
			if err != nil {
				return res, err
			}
			res.addChat(callerID,
				protocol.EncodeNotifyApplyFriendResult(protocol.ApplyFriendOK),
				protocol.EncodeNotifyAddFriend([]protocol.GuildBuddyWire{targetBuddy}),
				protocol.EncodeNotifyFriendApplyList(callerApplies),
				protocol.EncodeNotifyFriendApplyCount(clampApplyCount(len(callerApplies))),
			)
			res.addChat(target.ProfileID, protocol.EncodeNotifyAddFriend([]protocol.GuildBuddyWire{callerBuddy}))
			return res, nil
		}
	}

	targetApplyCount, err := q.CountFriendApplies(ctx, target.ProfileID)
	if err != nil {
		return res, err
	}
	if targetApplyCount >= MaxFriendApplies {
		res.addChat(callerID, protocol.EncodeNotifyApplyFriendResult(protocol.ApplyFriendErrApplyListFull))
		return res, nil
	}
	if err := q.UpsertFriendApply(ctx, sqlcdb.UpsertFriendApplyParams{
		TargetProfileID:    target.ProfileID,
		ApplicantProfileID: callerID,
		ApplyOrigin:        int16(applyOrigin),
		CreatedAtSec:       s.clk.Now().Unix(),
	}); err != nil {
		return res, err
	}
	targetApplies, err := listApplyWires(ctx, q, target.ProfileID)
	if err != nil {
		return res, err
	}
	res.addChat(callerID, protocol.EncodeNotifyApplyFriendResult(protocol.ApplyFriendOK))
	res.addChat(target.ProfileID,
		protocol.EncodeNotifyFriendApplyList(targetApplies),
		protocol.EncodeNotifyFriendApplyCount(clampApplyCount(len(targetApplies))),
	)
	return res, nil
}

func (s *FriendService) acceptPairTx(ctx context.Context, a, b int64) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := sqlcdb.New(tx)
		if err := q.InsertFriendshipPair(ctx, sqlcdb.InsertFriendshipPairParams{
			ProfileID:       a,
			FriendProfileID: b,
			CreatedAtSec:    s.clk.Now().Unix(),
		}); err != nil {
			return err
		}
		return q.DeleteFriendAppliesBetween(ctx, sqlcdb.DeleteFriendAppliesBetweenParams{
			TargetProfileID:    a,
			ApplicantProfileID: b,
		})
	})
}

// ApproveFriendApply handles C751.
func (s *FriendService) ApproveFriendApply(ctx context.Context, callerID int64, approveUUID string) (FriendOpResult, error) {
	var res FriendOpResult
	if s.pool == nil {
		return res, nil
	}
	q := sqlcdb.New(s.pool)
	applicant, err := q.GetProfileByUUID(ctx, approveUUID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return res, nil
		}
		return res, err
	}
	hasApply, err := q.HasFriendApply(ctx, sqlcdb.HasFriendApplyParams{
		TargetProfileID: callerID, ApplicantProfileID: applicant.ProfileID,
	})
	if err != nil || !hasApply {
		return res, err
	}
	inSelfBlack, err := q.HasRelation(ctx, sqlcdb.HasRelationParams{
		ProfileID: callerID, TargetProfileID: applicant.ProfileID, RelationType: protocol.RelationTypeBlack,
	})
	if err != nil {
		return res, err
	}
	if inSelfBlack {
		_ = q.DeleteFriendApply(ctx, sqlcdb.DeleteFriendApplyParams{
			TargetProfileID: callerID, ApplicantProfileID: applicant.ProfileID,
		})
		res.addChat(callerID, protocol.EncodeNotifyApplyFriendResult(protocol.ApplyFriendErrInSelfBlack))
		return res, nil
	}
	inApplicantBlack, err := q.HasRelation(ctx, sqlcdb.HasRelationParams{
		ProfileID: applicant.ProfileID, TargetProfileID: callerID, RelationType: protocol.RelationTypeBlack,
	})
	if err != nil {
		return res, err
	}
	if inApplicantBlack {
		_ = q.DeleteFriendApply(ctx, sqlcdb.DeleteFriendApplyParams{
			TargetProfileID: callerID, ApplicantProfileID: applicant.ProfileID,
		})
		res.addChat(callerID, protocol.EncodeNotifyApplyFriendResult(protocol.ApplyFriendErrInBlacklist))
		return res, nil
	}
	selfCount, err := q.CountFriends(ctx, callerID)
	if err != nil {
		return res, err
	}
	if selfCount >= MaxFriends {
		res.addChat(callerID, protocol.EncodeNotifyApplyFriendResult(protocol.ApplyFriendErrSelfFull))
		return res, nil
	}
	applicantCount, err := q.CountFriends(ctx, applicant.ProfileID)
	if err != nil {
		return res, err
	}
	if applicantCount >= MaxFriends {
		res.addGate(callerID, protocol.EncodeTip(uint32(protocol.MsgCApproveFriendApply), "Danh sách bạn bè của đối phương đã đầy."))
		return res, nil
	}
	if err := s.acceptPairTx(ctx, callerID, applicant.ProfileID); err != nil {
		return res, err
	}
	callerBuddy, err := s.loadBuddyWire(ctx, q, callerID)
	if err != nil {
		return res, err
	}
	applicantBuddy := s.buddyFromProfile(applicant, 0)
	applies, err := listApplyWires(ctx, q, callerID)
	if err != nil {
		return res, err
	}
	res.addChat(callerID,
		protocol.EncodeNotifyAddFriend([]protocol.GuildBuddyWire{applicantBuddy}),
		protocol.EncodeNotifyFriendApplyList(applies),
		protocol.EncodeNotifyFriendApplyCount(clampApplyCount(len(applies))),
	)
	res.addChat(applicant.ProfileID, protocol.EncodeNotifyAddFriend([]protocol.GuildBuddyWire{callerBuddy}))
	return res, nil
}

// ApproveAllFriendApply handles C752.
func (s *FriendService) ApproveAllFriendApply(ctx context.Context, callerID int64) (FriendOpResult, error) {
	var res FriendOpResult
	if s.pool == nil {
		return res, nil
	}
	q := sqlcdb.New(s.pool)
	applies, err := q.ListFriendApplies(ctx, callerID)
	if err != nil || len(applies) == 0 {
		return res, err
	}
	selfCount, err := q.CountFriends(ctx, callerID)
	if err != nil {
		return res, err
	}
	callerBuddy, err := s.loadBuddyWire(ctx, q, callerID)
	if err != nil {
		return res, err
	}
	var addedForCaller []protocol.GuildBuddyWire
	for _, a := range applies {
		if selfCount >= MaxFriends {
			break
		}
		blacked, bErr := q.HasRelation(ctx, sqlcdb.HasRelationParams{
			ProfileID: callerID, TargetProfileID: a.ApplicantProfileID, RelationType: protocol.RelationTypeBlack,
		})
		if bErr != nil {
			return res, bErr
		}
		if blacked {
			continue
		}
		inAppBlack, bErr := q.HasRelation(ctx, sqlcdb.HasRelationParams{
			ProfileID: a.ApplicantProfileID, TargetProfileID: callerID, RelationType: protocol.RelationTypeBlack,
		})
		if bErr != nil {
			return res, bErr
		}
		if inAppBlack {
			continue
		}
		appCount, cErr := q.CountFriends(ctx, a.ApplicantProfileID)
		if cErr != nil {
			return res, cErr
		}
		if appCount >= MaxFriends {
			continue
		}
		if err := s.acceptPairTx(ctx, callerID, a.ApplicantProfileID); err != nil {
			return res, err
		}
		selfCount++
		appBuddy, lErr := s.loadBuddyWire(ctx, q, a.ApplicantProfileID)
		if lErr == nil {
			addedForCaller = append(addedForCaller, appBuddy)
		}
		res.addChat(a.ApplicantProfileID, protocol.EncodeNotifyAddFriend([]protocol.GuildBuddyWire{callerBuddy}))
	}
	remaining, err := listApplyWires(ctx, q, callerID)
	if err != nil {
		return res, err
	}
	if len(addedForCaller) > 0 {
		res.addChat(callerID, protocol.EncodeNotifyAddFriend(addedForCaller))
	}
	res.addChat(callerID,
		protocol.EncodeNotifyFriendApplyList(remaining),
		protocol.EncodeNotifyFriendApplyCount(clampApplyCount(len(remaining))),
	)
	return res, nil
}

// IgnoreFriendApply handles C753.
func (s *FriendService) IgnoreFriendApply(ctx context.Context, callerID int64, ignoreUUID string) (FriendOpResult, error) {
	var res FriendOpResult
	if s.pool == nil {
		return res, nil
	}
	q := sqlcdb.New(s.pool)
	applicant, err := q.GetProfileByUUID(ctx, ignoreUUID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return res, nil
		}
		return res, err
	}
	if err := q.DeleteFriendApply(ctx, sqlcdb.DeleteFriendApplyParams{
		TargetProfileID: callerID, ApplicantProfileID: applicant.ProfileID,
	}); err != nil {
		return res, err
	}
	applies, err := listApplyWires(ctx, q, callerID)
	if err != nil {
		return res, err
	}
	res.addChat(callerID,
		protocol.EncodeNotifyFriendApplyList(applies),
		protocol.EncodeNotifyFriendApplyCount(clampApplyCount(len(applies))),
	)
	return res, nil
}

// IgnoreAllFriendApply handles C754.
func (s *FriendService) IgnoreAllFriendApply(ctx context.Context, callerID int64) (FriendOpResult, error) {
	var res FriendOpResult
	if s.pool == nil {
		return res, nil
	}
	if err := sqlcdb.New(s.pool).DeleteAllFriendAppliesForTarget(ctx, callerID); err != nil {
		return res, err
	}
	res.addChat(callerID,
		protocol.EncodeNotifyFriendApplyList(nil),
		protocol.EncodeNotifyFriendApplyCount(0),
	)
	return res, nil
}

// DeleteFriend handles C712 when relType == CSOT_FRIEND.
func (s *FriendService) DeleteFriend(ctx context.Context, callerID int64, targetUUID string) (FriendOpResult, error) {
	var res FriendOpResult
	if s.pool == nil {
		return res, nil
	}
	q := sqlcdb.New(s.pool)
	caller, err := q.GetProfileByID(ctx, callerID)
	if err != nil {
		return res, err
	}
	target, err := q.GetProfileByUUID(ctx, targetUUID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return res, nil
		}
		return res, err
	}
	if err := q.DeleteFriendshipPair(ctx, sqlcdb.DeleteFriendshipPairParams{
		ProfileID: callerID, FriendProfileID: target.ProfileID,
	}); err != nil {
		return res, err
	}
	res.addGate(callerID, protocol.EncodeNotifyRemoveSocialRelation(protocol.SocialRelTypeFriend, target.CharUuid))
	res.addGate(target.ProfileID, protocol.EncodeNotifyRemoveSocialRelation(protocol.SocialRelTypeFriend, caller.CharUuid))
	return res, nil
}

// AddRelation handles C701 (primarily RELATION_TYPE_BLACK = 2).
func (s *FriendService) AddRelation(ctx context.Context, callerID int64, targetName string, relType int32) (FriendOpResult, error) {
	var res FriendOpResult
	targetName = strings.TrimSpace(targetName)
	if s.pool == nil || relType != protocol.RelationTypeBlack || targetName == "" {
		return res, nil
	}
	q := sqlcdb.New(s.pool)
	caller, err := q.GetProfileByID(ctx, callerID)
	if err != nil {
		return res, err
	}
	target, err := q.GetProfileByNameLower(ctx, targetName)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			res.addGate(callerID, protocol.EncodeTip(uint32(protocol.MsgCRelationAdd), "Không tìm thấy người chơi này."))
			return res, nil
		}
		return res, err
	}
	if target.ProfileID == callerID {
		return res, nil
	}
	cnt, err := q.CountRelationsByType(ctx, sqlcdb.CountRelationsByTypeParams{
		ProfileID: callerID, RelationType: relType,
	})
	if err != nil {
		return res, err
	}
	if cnt >= MaxBlacklist {
		res.addGate(callerID, protocol.EncodeTip(uint32(protocol.MsgCRelationAdd), "Danh sách đen đã đầy."))
		return res, nil
	}
	wasFriend, err := q.IsFriend(ctx, sqlcdb.IsFriendParams{
		ProfileID: callerID, FriendProfileID: target.ProfileID,
	})
	if err != nil {
		return res, err
	}
	if err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		tq := sqlcdb.New(tx)
		if err := tq.UpsertRelation(ctx, sqlcdb.UpsertRelationParams{
			ProfileID:       callerID,
			TargetProfileID: target.ProfileID,
			RelationType:    relType,
			CreatedAtSec:    s.clk.Now().Unix(),
		}); err != nil {
			return err
		}
		if err := tq.DeleteFriendshipPair(ctx, sqlcdb.DeleteFriendshipPairParams{
			ProfileID: callerID, FriendProfileID: target.ProfileID,
		}); err != nil {
			return err
		}
		return tq.DeleteFriendAppliesBetween(ctx, sqlcdb.DeleteFriendAppliesBetweenParams{
			TargetProfileID: callerID, ApplicantProfileID: target.ProfileID,
		})
	}); err != nil {
		return res, err
	}
	if wasFriend {
		res.addGate(callerID, protocol.EncodeNotifyRemoveSocialRelation(protocol.SocialRelTypeFriend, target.CharUuid))
		res.addGate(target.ProfileID, protocol.EncodeNotifyRemoveSocialRelation(protocol.SocialRelTypeFriend, caller.CharUuid))
	}
	targetBuddy := s.buddyFromProfile(target, 0)
	res.addGate(callerID,
		protocol.EncodeGuildBuddyList([]protocol.GuildBuddyWire{targetBuddy}),
		protocol.EncodeNotifyAddRelationInfo(relType, targetBuddy),
	)
	return res, nil
}

// DeleteRelation handles C702.
func (s *FriendService) DeleteRelation(ctx context.Context, callerID int64, targetUUID string, relType int32) (FriendOpResult, error) {
	var res FriendOpResult
	if s.pool == nil {
		return res, nil
	}
	q := sqlcdb.New(s.pool)
	target, err := q.GetProfileByUUID(ctx, targetUUID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return res, nil
		}
		return res, err
	}
	if err := q.DeleteRelation(ctx, sqlcdb.DeleteRelationParams{
		ProfileID: callerID, TargetProfileID: target.ProfileID, RelationType: relType,
	}); err != nil {
		return res, err
	}
	res.addGate(callerID, protocol.EncodeNotifyDeleteRelation(target.CharUuid, relType))
	return res, nil
}
