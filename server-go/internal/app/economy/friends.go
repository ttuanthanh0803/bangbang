package economy

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/domain/ranked"
	"github.com/bangbang/server-go/internal/gamedata"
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

// CharLiveStateFunc resolves live state, room ID, room type, and scene ID for C606 NotifyCharState.
type CharLiveStateFunc func(profileID int64) (state uint8, roomID uint32, roomType uint8, sceneID uint32)

// FriendOpResult holds outbound frames routed by connection role and recipient profile ID.
type FriendOpResult struct {
	GateFrames           map[int64][][]byte
	ChatFrames           map[int64][][]byte
	ChatFallbackGateTips map[int64][][]byte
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

func (r *FriendOpResult) addChatFallbackTip(profileID int64, reqMsgID uint16, msg string) {
	if msg == "" {
		return
	}
	if r.ChatFallbackGateTips == nil {
		r.ChatFallbackGateTips = make(map[int64][][]byte)
	}
	r.ChatFallbackGateTips[profileID] = append(r.ChatFallbackGateTips[profileID], protocol.EncodeTip(uint32(reqMsgID), msg))
}

func applyResultFallbackTip(code uint8) string {
	switch code {
	case protocol.ApplyFriendOK:
		return "Đã gửi lời mời kết bạn."
	case protocol.ApplyFriendErrApplyListFull:
		return "Danh sách lời mời kết bạn của đối phương đã đầy."
	case protocol.ApplyFriendErrInBlacklist:
		return "Bạn đang nằm trong danh sách đen của đối phương."
	case protocol.ApplyFriendErrClosed:
		return "Đối phương đã tắt nhận lời mời kết bạn."
	case protocol.ApplyFriendErrAlreadyApply:
		return "Bạn đã gửi lời mời kết bạn tới người chơi này rồi."
	case protocol.ApplyFriendErrAlreadyFriend:
		return "Người chơi này đã là bạn bè của bạn."
	case protocol.ApplyFriendErrCannotAddSelf:
		return "Không thể tự kết bạn với chính mình."
	case protocol.ApplyFriendErrInSelfBlack:
		return "Người chơi này đang nằm trong danh sách đen của bạn."
	case protocol.ApplyFriendErrSelfFull:
		return "Danh sách bạn bè của bạn đã đầy."
	default:
		return ""
	}
}

// FriendService manages friendships, pending friend requests, and player blacklists.
type FriendService struct {
	pool     *pgxpool.Pool
	clk      clock.Clock
	presence PresenceFunc
	catalog  *gamedata.Catalog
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

// SetCatalog attaches the gamedata catalog used to compute BoosterAttack in BUDDY_BRIEF.
func (s *FriendService) SetCatalog(cat *gamedata.Catalog) {
	s.catalog = cat
}

func lockProfilesTx(ctx context.Context, q *sqlcdb.Queries, ids ...int64) error {
	unique := make([]int64, 0, len(ids))
	for _, id := range ids {
		if id <= 0 {
			continue
		}
		if !slices.Contains(unique, id) {
			unique = append(unique, id)
		}
	}
	slices.Sort(unique)
	for _, id := range unique {
		if err := q.AdvisoryLockProfile(ctx, id); err != nil {
			return err
		}
	}
	return nil
}

func (s *FriendService) hasSettingFlag(ctx context.Context, q *sqlcdb.Queries, profileID int64, flag uint32) bool {
	valStr, err := q.GetProfileSetting(ctx, sqlcdb.GetProfileSettingParams{
		ProfileID:  profileID,
		SettingKey: int32(protocol.MsgCSaveSettingFlags),
	})
	if err != nil {
		return false
	}
	flags, err := strconv.ParseUint(valStr, 10, 32)
	if err != nil {
		return false
	}
	return uint32(flags)&flag != 0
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

// IsFriend reports whether profile a and profile b are friends.
func (s *FriendService) IsFriend(ctx context.Context, a, b int64) bool {
	if s == nil || s.pool == nil || a <= 0 || b <= 0 {
		return false
	}
	ok, err := sqlcdb.New(s.pool).IsFriend(ctx, sqlcdb.IsFriendParams{
		ProfileID:       a,
		FriendProfileID: b,
	})
	return err == nil && ok
}

// RejectsStrangers reports whether targetID has CSFB_REJECT_STRANGER enabled.
func (s *FriendService) RejectsStrangers(ctx context.Context, targetID int64) bool {
	if s == nil || s.pool == nil || targetID <= 0 {
		return false
	}
	return s.hasSettingFlag(ctx, sqlcdb.New(s.pool), targetID, protocol.SettingFlagRejectStranger)
}

// IsWhisperBlocked reports whether senderID is blocked from whispering/inviting receiverID
// due to receiverID's blacklist or CSFB_REJECT_STRANGER setting.
func (s *FriendService) IsWhisperBlocked(ctx context.Context, senderID, receiverID int64) bool {
	if s.IsBlocked(ctx, senderID, receiverID) {
		return true
	}
	if s.RejectsStrangers(ctx, receiverID) && !s.IsFriend(ctx, senderID, receiverID) {
		return true
	}
	return false
}

// TouchLastSeen updates profiles.last_seen_sec to the current clock unix timestamp.
func (s *FriendService) TouchLastSeen(ctx context.Context, profileID int64) {
	if s == nil || s.pool == nil || profileID <= 0 {
		return
	}
	_ = sqlcdb.New(s.pool).UpdateProfileLastSeen(ctx, sqlcdb.UpdateProfileLastSeenParams{
		ProfileID:   profileID,
		LastSeenSec: s.clk.Now().Unix(),
	})
}

func (s *FriendService) resolvePresence(profileID int64) (bool, uint8, uint8) {
	if s.presence == nil {
		return false, 0, 0
	}
	return s.presence(profileID)
}

func eloFieldsForRating(rating int32) (uint8, int16) {
	if rating <= 0 {
		return 0, 0
	}
	sec := ranked.SectionForRating(int(rating))
	return uint8(sec.ID), int16(rating)
}

func (s *FriendService) boosterScore(ctx context.Context, q *sqlcdb.Queries, profileID int64) uint32 {
	if s.catalog == nil || profileID <= 0 {
		return 0
	}
	score, err := GetActiveBoosterScore(ctx, q, s.catalog, profileID)
	if err != nil || score <= 0 {
		return 0
	}
	return uint32(score)
}

func (s *FriendService) boosterScoresBatch(ctx context.Context, q *sqlcdb.Queries, profileIDs []int64) map[int64]uint32 {
	if s.catalog == nil || len(profileIDs) == 0 {
		return nil
	}
	unique := make([]int64, 0, len(profileIDs))
	seen := make(map[int64]bool, len(profileIDs))
	for _, id := range profileIDs {
		if id > 0 && !seen[id] {
			seen[id] = true
			unique = append(unique, id)
		}
	}
	if len(unique) == 0 {
		return nil
	}
	items, err := q.ListActiveBoosterItemsForProfiles(ctx, unique)
	if err != nil || len(items) == 0 {
		return nil
	}
	scores := make(map[int64]uint32, len(items))
	for _, it := range items {
		attrs, aErr := ComputeBoosterAttributes(s.catalog, it)
		if aErr == nil && attrs.Score > 0 {
			scores[it.ProfileID] = uint32(attrs.Score)
		}
	}
	return scores
}

func (s *FriendService) buddyFromProfile(ctx context.Context, q *sqlcdb.Queries, p sqlcdb.Profile, lastSeen int64) protocol.GuildBuddyWire {
	online, state, roomType := s.resolvePresence(p.ProfileID)
	if lastSeen <= 0 {
		lastSeen = p.LastSeenSec
	}
	rankRating, _ := q.GetProfileRankRating(ctx, p.ProfileID)
	eloSec, elo := eloFieldsForRating(rankRating)
	boosterAtk := s.boosterScore(ctx, q, p.ProfileID)
	return protocol.GuildBuddyWire{
		ProfileID:     uint32(p.ProfileID),
		CharUUID:      p.CharUuid,
		Name:          p.Name,
		Level:         uint8(p.Level),
		Sex:           uint8(p.Sex),
		Connected:     online,
		State:         state,
		RoomType:      roomType,
		VIPLevel:      uint8(p.VipLevel),
		ELOSectionID:  eloSec,
		ELO:           elo,
		LastSeen:      uint32(max(0, lastSeen)),
		Avatar:        uint32(p.Avatar),
		DecorateID:    uint32(p.DecorateID),
		BoosterAttack: boosterAtk,
	}
}

func (s *FriendService) loadBuddyWire(ctx context.Context, q *sqlcdb.Queries, profileID int64) (protocol.GuildBuddyWire, error) {
	p, err := q.GetProfileByID(ctx, profileID)
	if err != nil {
		return protocol.GuildBuddyWire{}, err
	}
	return s.buddyFromProfile(ctx, q, p, p.LastSeenSec), nil
}

func (s *FriendService) listFriendBuddies(ctx context.Context, q *sqlcdb.Queries, profileID int64) ([]protocol.GuildBuddyWire, error) {
	rows, err := q.ListFriendProfiles(ctx, profileID)
	if err != nil {
		return nil, err
	}
	pids := make([]int64, len(rows))
	for i, r := range rows {
		pids[i] = r.ProfileID
	}
	boosterScores := s.boosterScoresBatch(ctx, q, pids)
	out := make([]protocol.GuildBuddyWire, 0, len(rows))
	for _, r := range rows {
		online, state, roomType := s.resolvePresence(r.ProfileID)
		eloSec, elo := eloFieldsForRating(r.RankRating)
		out = append(out, protocol.GuildBuddyWire{
			ProfileID:     uint32(r.ProfileID),
			CharUUID:      r.CharUuid,
			Name:          r.Name,
			Level:         uint8(r.Level),
			Sex:           uint8(r.Sex),
			Connected:     online,
			State:         state,
			RoomType:      roomType,
			VIPLevel:      uint8(r.VipLevel),
			ELOSectionID:  eloSec,
			ELO:           elo,
			LastSeen:      uint32(max(0, r.LastSeenSec)),
			Avatar:        uint32(r.Avatar),
			DecorateID:    uint32(r.DecorateID),
			BoosterAttack: boosterScores[r.ProfileID],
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
		eloSec, _ := eloFieldsForRating(r.RankRating)
		out = append(out, protocol.FriendApplyWire{
			CharUUID:     r.CharUuid,
			Name:         r.Name,
			AvatarID:     uint32(r.Avatar),
			Level:        uint8(r.Level),
			VIPLevel:     uint8(r.VipLevel),
			Sex:          uint8(r.Sex),
			ELOSectionID: eloSec,
			ApplyOrigin:  uint8(r.ApplyOrigin),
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

// InitRelationFrames returns S1508 (friend & blacklisted buddy briefs), S1900 (relation init),
// and an optional pending-apply notification tip for GATE final sync.
func (s *FriendService) InitRelationFrames(ctx context.Context, profileID int64) ([][]byte, error) {
	if s.pool == nil {
		return nil, nil
	}
	q := sqlcdb.New(s.pool)
	rows, err := q.ListRelationsByProfile(ctx, profileID)
	if err != nil {
		return nil, err
	}
	friendBuddies, err := s.listFriendBuddies(ctx, q, profileID)
	if err != nil {
		return nil, err
	}
	applyCount, err := q.CountFriendApplies(ctx, profileID)
	if err != nil {
		return nil, err
	}

	var attentions []protocol.RelationFriendWire
	seenAttention := make(map[string]bool)
	var blacks []string
	var blackPIDs []int64
	for _, r := range rows {
		if r.RelationType == protocol.RelationTypeBlack {
			blackPIDs = append(blackPIDs, r.ProfileID)
		}
	}
	boosterScores := s.boosterScoresBatch(ctx, q, blackPIDs)
	var allBuddies []protocol.GuildBuddyWire
	seenBuddy := make(map[string]bool, len(friendBuddies)+len(blackPIDs))
	for _, fb := range friendBuddies {
		if !seenBuddy[fb.CharUUID] {
			seenBuddy[fb.CharUUID] = true
			allBuddies = append(allBuddies, fb)
		}
		if !seenAttention[fb.CharUUID] {
			seenAttention[fb.CharUUID] = true
			attentions = append(attentions, protocol.RelationFriendWire{
				FriendUUID: fb.CharUUID,
				FriendFlag: 0,
			})
		}
	}
	for _, r := range rows {
		switch r.RelationType {
		case protocol.RelationTypeAttention:
			if !seenAttention[r.CharUuid] {
				seenAttention[r.CharUuid] = true
				attentions = append(attentions, protocol.RelationFriendWire{
					FriendUUID: r.CharUuid,
					FriendFlag: 0,
				})
			}
		case protocol.RelationTypeBlack:
			blacks = append(blacks, r.CharUuid)
			if !seenBuddy[r.CharUuid] {
				seenBuddy[r.CharUuid] = true
				online, state, roomType := s.resolvePresence(r.ProfileID)
				eloSec, elo := eloFieldsForRating(r.RankRating)
				allBuddies = append(allBuddies, protocol.GuildBuddyWire{
					ProfileID:     uint32(r.ProfileID),
					CharUUID:      r.CharUuid,
					Name:          r.Name,
					Level:         uint8(r.Level),
					Sex:           uint8(r.Sex),
					Connected:     online,
					State:         state,
					RoomType:      roomType,
					VIPLevel:      uint8(r.VipLevel),
					ELOSectionID:  eloSec,
					ELO:           elo,
					LastSeen:      uint32(max(0, r.LastSeenSec)),
					Avatar:        uint32(r.Avatar),
					DecorateID:    uint32(r.DecorateID),
					BoosterAttack: boosterScores[r.ProfileID],
				})
			}
		}
	}
	var frames [][]byte
	if len(allBuddies) > 0 {
		frames = append(frames, protocol.EncodeGuildBuddyList(allBuddies))
	}
	frames = append(frames, protocol.EncodeNotifyRelationInit(attentions, blacks))
	if applyCount > 0 {
		frames = append(frames, protocol.EncodeTip(
			uint32(protocol.MsgCRequestFriendApplyList),
			fmt.Sprintf("Bạn có %d lời mời kết bạn đang chờ. Gõ /loimoi để xem, /dongy để đồng ý hoặc /tuchoi để từ chối.", applyCount),
		))
	}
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

// NotifyPresenceChange builds S10006 frames for all friends of profileID when profileID changes state or renames.
func (s *FriendService) NotifyPresenceChange(ctx context.Context, profileID int64) (map[int64][][]byte, error) {
	chatFrames, _, err := s.NotifyPresenceChangeDual(ctx, profileID)
	return chatFrames, err
}

// NotifyPresenceChangeDual builds S10006 (CHAT) and S1509 (GATE) frames for all friends of profileID.
func (s *FriendService) NotifyPresenceChangeDual(ctx context.Context, profileID int64) (chatFrames map[int64][][]byte, gateFrames map[int64][][]byte, err error) {
	if s.pool == nil {
		return nil, nil, nil
	}
	q := sqlcdb.New(s.pool)
	selfBuddy, err := s.loadBuddyWire(ctx, q, profileID)
	if err != nil {
		return nil, nil, err
	}
	if !selfBuddy.Connected {
		selfBuddy.LastSeen = uint32(max(0, s.clk.Now().Unix()))
	}
	friends, err := q.ListFriendProfiles(ctx, profileID)
	if err != nil {
		return nil, nil, err
	}
	if len(friends) == 0 {
		return nil, nil, nil
	}
	s10006 := protocol.EncodeNotifyRefreshFriendData([]protocol.GuildBuddyWire{selfBuddy})
	s1509 := protocol.EncodeUpdateBuddyBrief(selfBuddy)
	chatFrames = make(map[int64][][]byte, len(friends))
	gateFrames = make(map[int64][][]byte, len(friends))
	for _, f := range friends {
		chatFrames[f.ProfileID] = [][]byte{s10006}
		gateFrames[f.ProfileID] = [][]byte{s1509}
	}
	return chatFrames, gateFrames, nil
}

// BuildCharStateFrame resolves targetUUID and builds S1716 NotifyCharState for C606.
func (s *FriendService) BuildCharStateFrame(ctx context.Context, targetUUID string, liveState CharLiveStateFunc) ([]byte, error) {
	if s.pool == nil || strings.TrimSpace(targetUUID) == "" {
		return nil, nil
	}
	q := sqlcdb.New(s.pool)
	target, err := q.GetProfileByUUID(ctx, targetUUID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	var st uint8
	var roomID uint32
	var roomType uint8
	var sceneID uint32
	if liveState != nil {
		st, roomID, roomType, sceneID = liveState(target.ProfileID)
	}
	wire := protocol.CharStateWire{
		TargetUUID: target.CharUuid,
		State:      st,
		RoomID:     roomID,
		RoomType:   roomType,
		SceneID:    sceneID,
	}
	if gt, gErr := q.GetProfileGuildTeamInfo(ctx, target.ProfileID); gErr == nil {
		wire.GuildID = uint32(gt.GuildID)
		wire.GuildLevel = uint8(gt.GuildLevel)
		wire.GuildName = gt.GuildName
		wire.TeamID = uint32(gt.TeamID)
		wire.TeamLevel = uint8(gt.TeamLevel)
		wire.TeamName = gt.TeamName
	} else if !errors.Is(gErr, pgx.ErrNoRows) {
		return nil, gErr
	}
	return protocol.EncodeNotifyCharState(wire), nil
}

// QuickAddCandidates returns up to limit candidate profiles for C707 QuickAddFriend,
// prioritizing onlineIDs and backfilling from recent profiles in DB.
func (s *FriendService) QuickAddCandidates(ctx context.Context, callerID int64, onlineIDs []int64, limit int) ([]sqlcdb.Profile, error) {
	if s.pool == nil || callerID <= 0 {
		return nil, nil
	}
	if limit <= 0 {
		limit = 4
	}
	if limit > 20 {
		limit = 20
	}
	q := sqlcdb.New(s.pool)
	seen := map[int64]bool{callerID: true}
	out := make([]sqlcdb.Profile, 0, limit)

	uniqueOnline := make([]int64, 0, len(onlineIDs))
	orderIndex := make(map[int64]int, len(onlineIDs))
	for _, oid := range onlineIDs {
		if oid <= 0 || oid == callerID {
			continue
		}
		if _, ok := orderIndex[oid]; ok {
			continue
		}
		orderIndex[oid] = len(uniqueOnline)
		uniqueOnline = append(uniqueOnline, oid)
	}

	if len(uniqueOnline) > 0 {
		onlineRows, err := q.ListQuickAddOnlineCandidates(ctx, sqlcdb.ListQuickAddOnlineCandidatesParams{
			ProfileID: callerID,
			Column2:   uniqueOnline,
			Limit:     int32(len(uniqueOnline)),
		})
		if err != nil {
			return nil, err
		}
		slices.SortFunc(onlineRows, func(a, b sqlcdb.Profile) int {
			return orderIndex[a.ProfileID] - orderIndex[b.ProfileID]
		})
		for _, prof := range onlineRows {
			if len(out) >= limit {
				break
			}
			if seen[prof.ProfileID] {
				continue
			}
			seen[prof.ProfileID] = true
			out = append(out, prof)
		}
	}

	if len(out) < limit {
		rows, err := q.ListQuickAddCandidates(ctx, sqlcdb.ListQuickAddCandidatesParams{
			ProfileID: callerID,
			Limit:     int32(limit + len(out)),
		})
		if err != nil {
			return nil, err
		}
		for _, prof := range rows {
			if len(out) >= limit {
				break
			}
			if seen[prof.ProfileID] {
				continue
			}
			seen[prof.ProfileID] = true
			out = append(out, prof)
		}
	}

	return out, nil
}

// RequestAddFriend handles C750 (and C701 when relType == RELATION_TYPE_ATTENTION).
func (s *FriendService) RequestAddFriend(ctx context.Context, callerID int64, targetName string, applyOrigin uint8) (FriendOpResult, error) {
	var res FriendOpResult
	targetName = strings.TrimSpace(targetName)
	if s.pool == nil || targetName == "" {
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
			res.addGate(callerID, protocol.EncodeTip(uint32(protocol.MsgCRequestAddFriend), "Không tìm thấy người chơi này."))
			return res, nil
		}
		return res, err
	}
	if target.ProfileID == callerID {
		res.addChat(callerID, protocol.EncodeNotifyApplyFriendResult(protocol.ApplyFriendErrCannotAddSelf))
		res.addChatFallbackTip(callerID, protocol.MsgCRequestAddFriend, applyResultFallbackTip(protocol.ApplyFriendErrCannotAddSelf))
		return res, nil
	}

	var resultCode uint8
	var mutualAccepted bool
	var applyCreated bool
	var targetFullTip bool

	if err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		tq := sqlcdb.New(tx)
		if err := lockProfilesTx(ctx, tq, callerID, target.ProfileID); err != nil {
			return err
		}
		isFriend, err := tq.IsFriend(ctx, sqlcdb.IsFriendParams{ProfileID: callerID, FriendProfileID: target.ProfileID})
		if err != nil {
			return err
		}
		if isFriend {
			resultCode = protocol.ApplyFriendErrAlreadyFriend
			return nil
		}
		inSelfBlack, err := tq.HasRelation(ctx, sqlcdb.HasRelationParams{
			ProfileID: callerID, TargetProfileID: target.ProfileID, RelationType: protocol.RelationTypeBlack,
		})
		if err != nil {
			return err
		}
		if inSelfBlack {
			resultCode = protocol.ApplyFriendErrInSelfBlack
			return nil
		}
		inTargetBlack, err := tq.HasRelation(ctx, sqlcdb.HasRelationParams{
			ProfileID: target.ProfileID, TargetProfileID: callerID, RelationType: protocol.RelationTypeBlack,
		})
		if err != nil {
			return err
		}
		if inTargetBlack {
			resultCode = protocol.ApplyFriendErrInBlacklist
			return nil
		}
		selfCount, err := tq.CountFriends(ctx, callerID)
		if err != nil {
			return err
		}
		if selfCount >= MaxFriends {
			resultCode = protocol.ApplyFriendErrSelfFull
			return nil
		}
		alreadyApplied, err := tq.HasFriendApply(ctx, sqlcdb.HasFriendApplyParams{
			TargetProfileID: target.ProfileID, ApplicantProfileID: callerID,
		})
		if err != nil {
			return err
		}
		if alreadyApplied {
			resultCode = protocol.ApplyFriendErrAlreadyApply
			return nil
		}

		// If target already has a pending request to caller, auto-accept both into friends
		// even if target has CSFB_REJECT_FRIEND_APPLY enabled.
		reverseApplied, err := tq.HasFriendApply(ctx, sqlcdb.HasFriendApplyParams{
			TargetProfileID: callerID, ApplicantProfileID: target.ProfileID,
		})
		if err != nil {
			return err
		}
		if reverseApplied {
			targetCount, cErr := tq.CountFriends(ctx, target.ProfileID)
			if cErr != nil {
				return cErr
			}
			if targetCount >= MaxFriends {
				targetFullTip = true
				return nil
			}
			if err := tq.InsertFriendshipPair(ctx, sqlcdb.InsertFriendshipPairParams{
				ProfileID:       callerID,
				FriendProfileID: target.ProfileID,
				CreatedAtSec:    s.clk.Now().Unix(),
			}); err != nil {
				return err
			}
			if err := tq.DeleteFriendAppliesBetween(ctx, sqlcdb.DeleteFriendAppliesBetweenParams{
				TargetProfileID:    callerID,
				ApplicantProfileID: target.ProfileID,
			}); err != nil {
				return err
			}
			resultCode = protocol.ApplyFriendOK
			mutualAccepted = true
			return nil
		}

		if s.hasSettingFlag(ctx, tq, target.ProfileID, protocol.SettingFlagRejectFriendApply) {
			resultCode = protocol.ApplyFriendErrClosed
			return nil
		}

		targetApplyCount, err := tq.CountFriendApplies(ctx, target.ProfileID)
		if err != nil {
			return err
		}
		if targetApplyCount >= MaxFriendApplies {
			resultCode = protocol.ApplyFriendErrApplyListFull
			return nil
		}
		if err := tq.UpsertFriendApply(ctx, sqlcdb.UpsertFriendApplyParams{
			TargetProfileID:    target.ProfileID,
			ApplicantProfileID: callerID,
			ApplyOrigin:        int16(applyOrigin),
			CreatedAtSec:       s.clk.Now().Unix(),
		}); err != nil {
			return err
		}
		resultCode = protocol.ApplyFriendOK
		applyCreated = true
		return nil
	}); err != nil {
		return res, err
	}

	if targetFullTip {
		res.addGate(callerID, protocol.EncodeTip(uint32(protocol.MsgCRequestAddFriend), "Danh sách bạn bè của đối phương đã đầy."))
		return res, nil
	}
	if mutualAccepted {
		callerBuddy, err := s.loadBuddyWire(ctx, q, callerID)
		if err != nil {
			return res, err
		}
		targetBuddy := s.buddyFromProfile(ctx, q, target, target.LastSeenSec)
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
		res.addChatFallbackTip(callerID, protocol.MsgCRequestAddFriend, "Đã trở thành bạn bè.")
		res.addChat(target.ProfileID, protocol.EncodeNotifyAddFriend([]protocol.GuildBuddyWire{callerBuddy}))
		res.addGate(callerID,
			protocol.EncodeGuildBuddyList([]protocol.GuildBuddyWire{targetBuddy}),
			protocol.EncodeNotifyAddRelationInfo(protocol.RelationTypeAttention, targetBuddy),
		)
		res.addGate(target.ProfileID,
			protocol.EncodeGuildBuddyList([]protocol.GuildBuddyWire{callerBuddy}),
			protocol.EncodeNotifyAddRelationInfo(protocol.RelationTypeAttention, callerBuddy),
		)
		return res, nil
	}
	if applyCreated {
		targetApplies, err := listApplyWires(ctx, q, target.ProfileID)
		if err != nil {
			return res, err
		}
		res.addChat(callerID, protocol.EncodeNotifyApplyFriendResult(protocol.ApplyFriendOK))
		res.addChatFallbackTip(callerID, protocol.MsgCRequestAddFriend, applyResultFallbackTip(protocol.ApplyFriendOK))
		res.addChat(target.ProfileID,
			protocol.EncodeNotifyFriendApplyList(targetApplies),
			protocol.EncodeNotifyFriendApplyCount(clampApplyCount(len(targetApplies))),
		)
		res.addGate(target.ProfileID, protocol.EncodeTip(
			uint32(protocol.MsgCRequestAddFriend),
			fmt.Sprintf("%s muốn kết bạn với bạn! Gõ /dongy để đồng ý, /tuchoi để từ chối (hoặc thêm lại %s).", caller.Name, caller.Name),
		))
		return res, nil
	}

	res.addChat(callerID, protocol.EncodeNotifyApplyFriendResult(resultCode))
	res.addChatFallbackTip(callerID, protocol.MsgCRequestAddFriend, applyResultFallbackTip(resultCode))
	return res, nil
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

	var approved bool
	var blackResult uint8
	var errCode uint8
	var targetFullTip bool

	if err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		tq := sqlcdb.New(tx)
		if err := lockProfilesTx(ctx, tq, callerID, applicant.ProfileID); err != nil {
			return err
		}
		hasApply, err := tq.HasFriendApply(ctx, sqlcdb.HasFriendApplyParams{
			TargetProfileID: callerID, ApplicantProfileID: applicant.ProfileID,
		})
		if err != nil || !hasApply {
			return err
		}
		inSelfBlack, err := tq.HasRelation(ctx, sqlcdb.HasRelationParams{
			ProfileID: callerID, TargetProfileID: applicant.ProfileID, RelationType: protocol.RelationTypeBlack,
		})
		if err != nil {
			return err
		}
		if inSelfBlack {
			if err := tq.DeleteFriendApply(ctx, sqlcdb.DeleteFriendApplyParams{
				TargetProfileID: callerID, ApplicantProfileID: applicant.ProfileID,
			}); err != nil {
				return err
			}
			blackResult = protocol.ApplyFriendErrInSelfBlack
			return nil
		}
		inApplicantBlack, err := tq.HasRelation(ctx, sqlcdb.HasRelationParams{
			ProfileID: applicant.ProfileID, TargetProfileID: callerID, RelationType: protocol.RelationTypeBlack,
		})
		if err != nil {
			return err
		}
		if inApplicantBlack {
			if err := tq.DeleteFriendApply(ctx, sqlcdb.DeleteFriendApplyParams{
				TargetProfileID: callerID, ApplicantProfileID: applicant.ProfileID,
			}); err != nil {
				return err
			}
			blackResult = protocol.ApplyFriendErrInBlacklist
			return nil
		}
		selfCount, err := tq.CountFriends(ctx, callerID)
		if err != nil {
			return err
		}
		if selfCount >= MaxFriends {
			errCode = protocol.ApplyFriendErrSelfFull
			return nil
		}
		applicantCount, err := tq.CountFriends(ctx, applicant.ProfileID)
		if err != nil {
			return err
		}
		if applicantCount >= MaxFriends {
			targetFullTip = true
			return nil
		}
		if err := tq.InsertFriendshipPair(ctx, sqlcdb.InsertFriendshipPairParams{
			ProfileID:       callerID,
			FriendProfileID: applicant.ProfileID,
			CreatedAtSec:    s.clk.Now().Unix(),
		}); err != nil {
			return err
		}
		if err := tq.DeleteFriendAppliesBetween(ctx, sqlcdb.DeleteFriendAppliesBetweenParams{
			TargetProfileID:    callerID,
			ApplicantProfileID: applicant.ProfileID,
		}); err != nil {
			return err
		}
		approved = true
		return nil
	}); err != nil {
		return res, err
	}

	if blackResult != 0 {
		applies, err := listApplyWires(ctx, q, callerID)
		if err != nil {
			return res, err
		}
		res.addChat(callerID,
			protocol.EncodeNotifyApplyFriendResult(blackResult),
			protocol.EncodeNotifyFriendApplyList(applies),
			protocol.EncodeNotifyFriendApplyCount(clampApplyCount(len(applies))),
		)
		res.addChatFallbackTip(callerID, protocol.MsgCApproveFriendApply, applyResultFallbackTip(blackResult))
		return res, nil
	}
	if errCode != 0 {
		res.addChat(callerID, protocol.EncodeNotifyApplyFriendResult(errCode))
		res.addChatFallbackTip(callerID, protocol.MsgCApproveFriendApply, applyResultFallbackTip(errCode))
		return res, nil
	}
	if targetFullTip {
		res.addGate(callerID, protocol.EncodeTip(uint32(protocol.MsgCApproveFriendApply), "Danh sách bạn bè của đối phương đã đầy."))
		return res, nil
	}
	if !approved {
		return res, nil
	}

	callerBuddy, err := s.loadBuddyWire(ctx, q, callerID)
	if err != nil {
		return res, err
	}
	applicantBuddy := s.buddyFromProfile(ctx, q, applicant, applicant.LastSeenSec)
	applies, err := listApplyWires(ctx, q, callerID)
	if err != nil {
		return res, err
	}
	res.addChat(callerID,
		protocol.EncodeNotifyAddFriend([]protocol.GuildBuddyWire{applicantBuddy}),
		protocol.EncodeNotifyFriendApplyList(applies),
		protocol.EncodeNotifyFriendApplyCount(clampApplyCount(len(applies))),
	)
	res.addChatFallbackTip(callerID, protocol.MsgCApproveFriendApply, "Đã đồng ý kết bạn.")
	res.addChat(applicant.ProfileID, protocol.EncodeNotifyAddFriend([]protocol.GuildBuddyWire{callerBuddy}))
	res.addGate(callerID,
		protocol.EncodeGuildBuddyList([]protocol.GuildBuddyWire{applicantBuddy}),
		protocol.EncodeNotifyAddRelationInfo(protocol.RelationTypeAttention, applicantBuddy),
	)
	res.addGate(applicant.ProfileID,
		protocol.EncodeGuildBuddyList([]protocol.GuildBuddyWire{callerBuddy}),
		protocol.EncodeNotifyAddRelationInfo(protocol.RelationTypeAttention, callerBuddy),
	)
	return res, nil
}

// ApproveAllFriendApply handles C752.
func (s *FriendService) ApproveAllFriendApply(ctx context.Context, callerID int64) (FriendOpResult, error) {
	var res FriendOpResult
	if s.pool == nil {
		return res, nil
	}
	q := sqlcdb.New(s.pool)

	initialApplies, err := q.ListFriendApplies(ctx, callerID)
	if err != nil || len(initialApplies) == 0 {
		return res, err
	}
	lockIDs := make([]int64, 0, len(initialApplies)+1)
	lockIDs = append(lockIDs, callerID)
	lockedApplicants := make(map[int64]bool, len(initialApplies))
	for _, a := range initialApplies {
		lockIDs = append(lockIDs, a.ApplicantProfileID)
		lockedApplicants[a.ApplicantProfileID] = true
	}

	var approvedIDs []int64
	var hitSelfFull bool
	var hitOtherFull bool
	var deletedStale bool

	if err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		tq := sqlcdb.New(tx)
		// Acquire all locks in strictly ascending ID order in one pass to prevent AB-BA deadlocks.
		if err := lockProfilesTx(ctx, tq, lockIDs...); err != nil {
			return err
		}
		applies, err := tq.ListFriendApplies(ctx, callerID)
		if err != nil || len(applies) == 0 {
			return err
		}
		selfCount, err := tq.CountFriends(ctx, callerID)
		if err != nil {
			return err
		}
		for _, a := range applies {
			if !lockedApplicants[a.ApplicantProfileID] {
				continue
			}
			blacked, bErr := tq.HasRelation(ctx, sqlcdb.HasRelationParams{
				ProfileID: callerID, TargetProfileID: a.ApplicantProfileID, RelationType: protocol.RelationTypeBlack,
			})
			if bErr != nil {
				return bErr
			}
			inAppBlack, bErr := tq.HasRelation(ctx, sqlcdb.HasRelationParams{
				ProfileID: a.ApplicantProfileID, TargetProfileID: callerID, RelationType: protocol.RelationTypeBlack,
			})
			if bErr != nil {
				return bErr
			}
			if blacked || inAppBlack {
				if err := tq.DeleteFriendApply(ctx, sqlcdb.DeleteFriendApplyParams{
					TargetProfileID: callerID, ApplicantProfileID: a.ApplicantProfileID,
				}); err != nil {
					return err
				}
				deletedStale = true
				continue
			}
			if selfCount >= MaxFriends {
				hitSelfFull = true
				break
			}
			appCount, cErr := tq.CountFriends(ctx, a.ApplicantProfileID)
			if cErr != nil {
				return cErr
			}
			if appCount >= MaxFriends {
				hitOtherFull = true
				continue
			}
			if err := tq.InsertFriendshipPair(ctx, sqlcdb.InsertFriendshipPairParams{
				ProfileID:       callerID,
				FriendProfileID: a.ApplicantProfileID,
				CreatedAtSec:    s.clk.Now().Unix(),
			}); err != nil {
				return err
			}
			if err := tq.DeleteFriendAppliesBetween(ctx, sqlcdb.DeleteFriendAppliesBetweenParams{
				TargetProfileID:    callerID,
				ApplicantProfileID: a.ApplicantProfileID,
			}); err != nil {
				return err
			}
			selfCount++
			approvedIDs = append(approvedIDs, a.ApplicantProfileID)
		}
		return nil
	}); err != nil {
		return res, err
	}

	if len(approvedIDs) == 0 && !hitSelfFull && !hitOtherFull && !deletedStale {
		return res, nil
	}

	if len(approvedIDs) > 0 {
		callerBuddy, err := s.loadBuddyWire(ctx, q, callerID)
		if err != nil {
			return res, err
		}
		addedForCaller := make([]protocol.GuildBuddyWire, 0, len(approvedIDs))
		for _, appID := range approvedIDs {
			if appBuddy, lErr := s.loadBuddyWire(ctx, q, appID); lErr == nil {
				addedForCaller = append(addedForCaller, appBuddy)
			}
			res.addChat(appID, protocol.EncodeNotifyAddFriend([]protocol.GuildBuddyWire{callerBuddy}))
			res.addGate(appID,
				protocol.EncodeGuildBuddyList([]protocol.GuildBuddyWire{callerBuddy}),
				protocol.EncodeNotifyAddRelationInfo(protocol.RelationTypeAttention, callerBuddy),
			)
		}
		if len(addedForCaller) > 0 {
			res.addChat(callerID, protocol.EncodeNotifyAddFriend(addedForCaller))
			res.addGate(callerID, protocol.EncodeGuildBuddyList(addedForCaller))
			for _, b := range addedForCaller {
				res.addGate(callerID, protocol.EncodeNotifyAddRelationInfo(protocol.RelationTypeAttention, b))
			}
		}
	}

	if hitSelfFull {
		res.addChat(callerID, protocol.EncodeNotifyApplyFriendResult(protocol.ApplyFriendErrSelfFull))
		res.addChatFallbackTip(callerID, protocol.MsgCApproveAllFriendApply, applyResultFallbackTip(protocol.ApplyFriendErrSelfFull))
	} else if len(approvedIDs) == 0 && hitOtherFull {
		res.addGate(callerID, protocol.EncodeTip(uint32(protocol.MsgCApproveAllFriendApply), "Danh sách bạn bè của đối phương đã đầy."))
	} else if len(approvedIDs) > 0 {
		res.addChatFallbackTip(callerID, protocol.MsgCApproveAllFriendApply, "Đã đồng ý kết bạn.")
	}

	if len(approvedIDs) > 0 || deletedStale {
		remaining, err := listApplyWires(ctx, q, callerID)
		if err != nil {
			return res, err
		}
		res.addChat(callerID,
			protocol.EncodeNotifyFriendApplyList(remaining),
			protocol.EncodeNotifyFriendApplyCount(clampApplyCount(len(remaining))),
		)
	}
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
	if target.ProfileID == callerID {
		return res, nil
	}
	var wasFriend bool
	if err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		tq := sqlcdb.New(tx)
		if err := lockProfilesTx(ctx, tq, callerID, target.ProfileID); err != nil {
			return err
		}
		var fErr error
		wasFriend, fErr = tq.IsFriend(ctx, sqlcdb.IsFriendParams{
			ProfileID: callerID, FriendProfileID: target.ProfileID,
		})
		if fErr != nil || !wasFriend {
			return fErr
		}
		return tq.DeleteFriendshipPair(ctx, sqlcdb.DeleteFriendshipPairParams{
			ProfileID: callerID, FriendProfileID: target.ProfileID,
		})
	}); err != nil {
		return res, err
	}
	if !wasFriend {
		return res, nil
	}
	res.addGate(callerID,
		protocol.EncodeNotifyRemoveSocialRelation(protocol.SocialRelTypeFriend, target.CharUuid),
		protocol.EncodeNotifyDeleteRelation(target.CharUuid, protocol.RelationTypeAttention),
	)
	res.addGate(target.ProfileID,
		protocol.EncodeNotifyRemoveSocialRelation(protocol.SocialRelTypeFriend, caller.CharUuid),
		protocol.EncodeNotifyDeleteRelation(caller.CharUuid, protocol.RelationTypeAttention),
	)
	return res, nil
}

// AddRelation handles C701 (RELATION_TYPE_ATTENTION = 1 and RELATION_TYPE_BLACK = 2).
func (s *FriendService) AddRelation(ctx context.Context, callerID int64, targetName string, relType int32) (FriendOpResult, error) {
	if relType == protocol.RelationTypeAttention {
		return s.RequestAddFriend(ctx, callerID, targetName, 0)
	}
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

	var alreadyBlack bool
	var blackFull bool
	var wasFriend bool
	var hadCallerApply bool
	var hadTargetApply bool

	if err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		tq := sqlcdb.New(tx)
		if err := lockProfilesTx(ctx, tq, callerID, target.ProfileID); err != nil {
			return err
		}
		var err error
		alreadyBlack, err = tq.HasRelation(ctx, sqlcdb.HasRelationParams{
			ProfileID: callerID, TargetProfileID: target.ProfileID, RelationType: relType,
		})
		if err != nil {
			return err
		}
		if alreadyBlack {
			return nil
		}
		cnt, err := tq.CountRelationsByType(ctx, sqlcdb.CountRelationsByTypeParams{
			ProfileID: callerID, RelationType: relType,
		})
		if err != nil {
			return err
		}
		if cnt >= MaxBlacklist {
			blackFull = true
			return nil
		}
		wasFriend, err = tq.IsFriend(ctx, sqlcdb.IsFriendParams{
			ProfileID: callerID, FriendProfileID: target.ProfileID,
		})
		if err != nil {
			return err
		}
		hadCallerApply, err = tq.HasFriendApply(ctx, sqlcdb.HasFriendApplyParams{
			TargetProfileID: callerID, ApplicantProfileID: target.ProfileID,
		})
		if err != nil {
			return err
		}
		hadTargetApply, err = tq.HasFriendApply(ctx, sqlcdb.HasFriendApplyParams{
			TargetProfileID: target.ProfileID, ApplicantProfileID: callerID,
		})
		if err != nil {
			return err
		}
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

	if alreadyBlack {
		res.addGate(callerID, protocol.EncodeTip(uint32(protocol.MsgCRelationAdd), "Người chơi đã có trong danh sách đen."))
		return res, nil
	}
	if blackFull {
		res.addGate(callerID, protocol.EncodeTip(uint32(protocol.MsgCRelationAdd), "Danh sách đen đã đầy."))
		return res, nil
	}
	if wasFriend {
		res.addGate(callerID,
			protocol.EncodeNotifyRemoveSocialRelation(protocol.SocialRelTypeFriend, target.CharUuid),
			protocol.EncodeNotifyDeleteRelation(target.CharUuid, protocol.RelationTypeAttention),
		)
		res.addGate(target.ProfileID,
			protocol.EncodeNotifyRemoveSocialRelation(protocol.SocialRelTypeFriend, caller.CharUuid),
			protocol.EncodeNotifyDeleteRelation(caller.CharUuid, protocol.RelationTypeAttention),
		)
	}
	if hadCallerApply {
		if applies, aErr := listApplyWires(ctx, q, callerID); aErr == nil {
			res.addChat(callerID,
				protocol.EncodeNotifyFriendApplyList(applies),
				protocol.EncodeNotifyFriendApplyCount(clampApplyCount(len(applies))),
			)
		}
	}
	if hadTargetApply {
		if applies, aErr := listApplyWires(ctx, q, target.ProfileID); aErr == nil {
			res.addChat(target.ProfileID,
				protocol.EncodeNotifyFriendApplyList(applies),
				protocol.EncodeNotifyFriendApplyCount(clampApplyCount(len(applies))),
			)
		}
	}
	targetBuddy := s.buddyFromProfile(ctx, q, target, target.LastSeenSec)
	res.addGate(callerID,
		protocol.EncodeGuildBuddyList([]protocol.GuildBuddyWire{targetBuddy}),
		protocol.EncodeNotifyAddRelationInfo(relType, targetBuddy),
	)
	return res, nil
}

// DeleteRelation handles C702.
func (s *FriendService) DeleteRelation(ctx context.Context, callerID int64, targetUUID string, relType int32) (FriendOpResult, error) {
	var res FriendOpResult
	if s.pool == nil || (relType != protocol.RelationTypeBlack && relType != protocol.RelationTypeAttention) {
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
	if relType == protocol.RelationTypeAttention {
		if target.ProfileID == callerID {
			if err := q.DeleteRelation(ctx, sqlcdb.DeleteRelationParams{
				ProfileID: callerID, TargetProfileID: target.ProfileID, RelationType: relType,
			}); err != nil {
				return res, err
			}
			res.addGate(callerID, protocol.EncodeNotifyDeleteRelation(target.CharUuid, relType))
			return res, nil
		}
		caller, err := q.GetProfileByID(ctx, callerID)
		if err != nil {
			return res, err
		}
		var wasFriend bool
		if err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
			tq := sqlcdb.New(tx)
			if err := lockProfilesTx(ctx, tq, callerID, target.ProfileID); err != nil {
				return err
			}
			if err := tq.DeleteRelation(ctx, sqlcdb.DeleteRelationParams{
				ProfileID: callerID, TargetProfileID: target.ProfileID, RelationType: relType,
			}); err != nil {
				return err
			}
			var fErr error
			wasFriend, fErr = tq.IsFriend(ctx, sqlcdb.IsFriendParams{
				ProfileID: callerID, FriendProfileID: target.ProfileID,
			})
			if fErr != nil || !wasFriend {
				return fErr
			}
			return tq.DeleteFriendshipPair(ctx, sqlcdb.DeleteFriendshipPairParams{
				ProfileID: callerID, FriendProfileID: target.ProfileID,
			})
		}); err != nil {
			return res, err
		}
		if wasFriend {
			res.addGate(callerID,
				protocol.EncodeNotifyRemoveSocialRelation(protocol.SocialRelTypeFriend, target.CharUuid),
				protocol.EncodeNotifyDeleteRelation(target.CharUuid, protocol.RelationTypeAttention),
			)
			res.addGate(target.ProfileID,
				protocol.EncodeNotifyRemoveSocialRelation(protocol.SocialRelTypeFriend, caller.CharUuid),
				protocol.EncodeNotifyDeleteRelation(caller.CharUuid, protocol.RelationTypeAttention),
			)
		} else {
			res.addGate(callerID, protocol.EncodeNotifyDeleteRelation(target.CharUuid, relType))
		}
		return res, nil
	}

	if err := q.DeleteRelation(ctx, sqlcdb.DeleteRelationParams{
		ProfileID: callerID, TargetProfileID: target.ProfileID, RelationType: relType,
	}); err != nil {
		return res, err
	}
	res.addGate(callerID, protocol.EncodeNotifyDeleteRelation(target.CharUuid, relType))
	return res, nil
}

// ListPendingApplyNames returns pending incoming friend request sender names ordered newest-first.
func (s *FriendService) ListPendingApplyNames(ctx context.Context, profileID int64) ([]string, error) {
	if s.pool == nil {
		return nil, nil
	}
	rows, err := sqlcdb.New(s.pool).ListFriendApplies(ctx, profileID)
	if err != nil {
		return nil, err
	}
	slices.SortFunc(rows, func(a, b sqlcdb.ListFriendAppliesRow) int {
		if a.CreatedAtSec != b.CreatedAtSec {
			if b.CreatedAtSec > a.CreatedAtSec {
				return 1
			}
			return -1
		}
		if b.ApplicantProfileID > a.ApplicantProfileID {
			return 1
		}
		if b.ApplicantProfileID < a.ApplicantProfileID {
			return -1
		}
		return 0
	})
	names := make([]string, 0, len(rows))
	for _, r := range rows {
		names = append(names, r.Name)
	}
	return names, nil
}

// ApproveFriendApplyByName approves all pending requests (if applicantName is blank) or a named applicant.
func (s *FriendService) ApproveFriendApplyByName(ctx context.Context, callerID int64, applicantName string) (FriendOpResult, bool, error) {
	var res FriendOpResult
	if s.pool == nil {
		return res, false, nil
	}
	q := sqlcdb.New(s.pool)
	name := strings.TrimSpace(applicantName)
	if name == "" {
		cnt, err := q.CountFriendApplies(ctx, callerID)
		if err != nil || cnt == 0 {
			return res, false, err
		}
		res, err = s.ApproveAllFriendApply(ctx, callerID)
		return res, true, err
	}
	applicant, err := q.GetProfileByNameLower(ctx, name)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return res, false, nil
		}
		return res, false, err
	}
	hasApply, err := q.HasFriendApply(ctx, sqlcdb.HasFriendApplyParams{
		TargetProfileID: callerID, ApplicantProfileID: applicant.ProfileID,
	})
	if err != nil || !hasApply {
		return res, false, err
	}
	res, err = s.ApproveFriendApply(ctx, callerID, applicant.CharUuid)
	return res, true, err
}

// IgnoreFriendApplyByName ignores all pending requests (if applicantName is blank) or a named applicant.
func (s *FriendService) IgnoreFriendApplyByName(ctx context.Context, callerID int64, applicantName string) (FriendOpResult, bool, error) {
	var res FriendOpResult
	if s.pool == nil {
		return res, false, nil
	}
	q := sqlcdb.New(s.pool)
	name := strings.TrimSpace(applicantName)
	if name == "" {
		cnt, err := q.CountFriendApplies(ctx, callerID)
		if err != nil || cnt == 0 {
			return res, false, err
		}
		res, err = s.IgnoreAllFriendApply(ctx, callerID)
		return res, true, err
	}
	applicant, err := q.GetProfileByNameLower(ctx, name)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return res, false, nil
		}
		return res, false, err
	}
	hasApply, err := q.HasFriendApply(ctx, sqlcdb.HasFriendApplyParams{
		TargetProfileID: callerID, ApplicantProfileID: applicant.ProfileID,
	})
	if err != nil || !hasApply {
		return res, false, err
	}
	res, err = s.IgnoreFriendApply(ctx, callerID, applicant.CharUuid)
	return res, true, err
}
