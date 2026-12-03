// Package chat implements Sixcube Flash chat routing, rate limiting, mutes,
// bugle item consumption, and system bulletin broadcasts.
package chat

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/coder/websocket"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/protocol"
	"github.com/bangbang/server-go/internal/session"
	"github.com/bangbang/server-go/internal/store/postgres/sqlcdb"
)

const (
	// BugleContainer is inventory container 2 (consumables/grocery).
	BugleContainer uint32 = 2
	// ItemSmallBugle is consumed by CHANNEL_WORLD (128).
	ItemSmallBugle int32 = 2100001
	// ItemLargeBugle is consumed by CHANNEL_BUGLE (256).
	ItemLargeBugle int32 = 2100002
	// ItemGlobalBugle is consumed by CHANNEL_GLOBAL (2048).
	ItemGlobalBugle int32 = 2100007

	// MaxContentRunes caps decoded message rune count.
	MaxContentRunes = 200
	// MaxContentBytes caps UTF-8 byte length of message content.
	MaxContentBytes = 512
	// MaxParamVecBytes caps JSON paramVec length.
	MaxParamVecBytes = 1024

	defaultNormalCooldown = 30 * time.Second
	defaultOtherCooldown  = 2 * time.Second
	defaultBugleCooldown  = 500 * time.Millisecond

	defaultSenderCacheTTL = 30 * time.Second
	maxSenderCacheEntries = 4096
)

type senderCacheEntry struct {
	prof          sqlcdb.Profile
	exists        bool
	mutedUntilSec int64
	expiresAt     time.Time
}

// RoomDirectory resolves chat recipients in the same room or room camp.
type RoomDirectory interface {
	ChatRecipients(profileID int64, sameCampOnly bool) ([]int64, bool)
}

// BattleDirectory resolves chat recipients in the same active battle or battle camp.
type BattleDirectory interface {
	ChatRecipients(profileID int64, sameCampOnly bool) ([]int64, bool)
}

// BlockChecker reports whether receiverID has blocked senderID.
type BlockChecker interface {
	IsBlocked(ctx context.Context, senderID, receiverID int64) bool
}

// WhisperBlockChecker extends BlockChecker to also enforce stranger-rejection settings.
type WhisperBlockChecker interface {
	IsWhisperBlocked(ctx context.Context, senderID, receiverID int64) bool
}

// Config injects explicit dependencies into Service.
type Config struct {
	Pool             *pgxpool.Pool
	Clock            clock.Clock
	Logger           *slog.Logger
	Rooms            RoomDirectory
	Battles          BattleDirectory
	Blocks           BlockChecker
	SendGateFrames   func(profileID int64, frames [][]byte)
	OnBugleUsed      func(ctx context.Context, profileID int64, channel int32)
	NormalCooldown   time.Duration
	OtherCooldown    time.Duration
	BugleCooldown    time.Duration
	CleanupRegistrar func(cs *session.ClientSession, fn func())
}

type rateState struct {
	lastNormal time.Time
	lastOther  time.Time
	lastBugle  time.Time
}

// Service manages active CHAT socket sessions, channel routing, mutes, and bugles.
type Service struct {
	pool           *pgxpool.Pool
	clk            clock.Clock
	logger         *slog.Logger
	rooms          RoomDirectory
	battles        BattleDirectory
	blocks         BlockChecker
	sendGateFrames func(profileID int64, frames [][]byte)
	onBugleUsed    func(ctx context.Context, profileID int64, channel int32)
	normalCooldown time.Duration
	otherCooldown  time.Duration
	bugleCooldown  time.Duration

	mu          sync.RWMutex
	sessions    map[int64]*session.ClientSession
	rates       map[int64]*rateState
	senderCache map[int64]senderCacheEntry
	cleanupReg  func(cs *session.ClientSession, fn func())
}

// NewService constructs a chat Service.
func NewService(cfg Config) *Service {
	clk := cfg.Clock
	if clk == nil {
		clk = clock.NewReal()
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.Default()
	}
	normalCD := cfg.NormalCooldown
	if normalCD <= 0 {
		normalCD = defaultNormalCooldown
	}
	otherCD := cfg.OtherCooldown
	if otherCD <= 0 {
		otherCD = defaultOtherCooldown
	}
	bugleCD := cfg.BugleCooldown
	if bugleCD <= 0 {
		bugleCD = defaultBugleCooldown
	}
	return &Service{
		pool:           cfg.Pool,
		clk:            clk,
		logger:         logger,
		rooms:          cfg.Rooms,
		battles:        cfg.Battles,
		blocks:         cfg.Blocks,
		sendGateFrames: cfg.SendGateFrames,
		onBugleUsed:    cfg.OnBugleUsed,
		normalCooldown: normalCD,
		otherCooldown:  otherCD,
		bugleCooldown:  bugleCD,
		sessions:       make(map[int64]*session.ClientSession),
		rates:          make(map[int64]*rateState),
		senderCache:    make(map[int64]senderCacheEntry),
		cleanupReg:     cfg.CleanupRegistrar,
	}
}

// InvalidateProfile drops any cached profile or mute entry for profileID.
func (s *Service) InvalidateProfile(profileID int64) {
	if s == nil || profileID <= 0 {
		return
	}
	s.mu.Lock()
	delete(s.senderCache, profileID)
	s.mu.Unlock()
}

func (s *Service) resolveSender(ctx context.Context, q *sqlcdb.Queries, senderID int64, now time.Time) (sqlcdb.Profile, bool, int64, error) {
	s.mu.RLock()
	if entry, ok := s.senderCache[senderID]; ok && now.Before(entry.expiresAt) {
		s.mu.RUnlock()
		return entry.prof, entry.exists, entry.mutedUntilSec, nil
	}
	s.mu.RUnlock()

	senderProf, err := q.GetProfileByID(ctx, senderID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			s.storeSenderCache(senderID, senderCacheEntry{
				exists:    false,
				expiresAt: now.Add(defaultSenderCacheTTL),
			}, now)
			return sqlcdb.Profile{}, false, 0, nil
		}
		return sqlcdb.Profile{}, false, 0, err
	}

	var mutedUntilSec int64
	if mute, mErr := q.GetChatMute(ctx, senderID); mErr == nil {
		mutedUntilSec = mute.MutedUntilSec
	} else if !errors.Is(mErr, pgx.ErrNoRows) {
		return sqlcdb.Profile{}, false, 0, mErr
	}

	s.storeSenderCache(senderID, senderCacheEntry{
		prof:          senderProf,
		exists:        true,
		mutedUntilSec: mutedUntilSec,
		expiresAt:     now.Add(defaultSenderCacheTTL),
	}, now)
	return senderProf, true, mutedUntilSec, nil
}

func (s *Service) storeSenderCache(profileID int64, entry senderCacheEntry, now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.senderCache) >= maxSenderCacheEntries {
		for pid, prev := range s.senderCache {
			if !now.Before(prev.expiresAt) {
				delete(s.senderCache, pid)
			}
		}
		if len(s.senderCache) >= maxSenderCacheEntries {
			for pid := range s.senderCache {
				delete(s.senderCache, pid)
				if len(s.senderCache) < maxSenderCacheEntries/2 {
					break
				}
			}
		}
	}
	s.senderCache[profileID] = entry
}

// SetCleanupRegistrar sets the session disconnect cleanup registrar.
func (s *Service) SetCleanupRegistrar(fn func(cs *session.ClientSession, cb func())) {
	s.mu.Lock()
	s.cleanupReg = fn
	s.mu.Unlock()
}

// SetRooms updates the RoomDirectory used for room/prebattle chat routing.
func (s *Service) SetRooms(r RoomDirectory) {
	s.mu.Lock()
	s.rooms = r
	s.mu.Unlock()
}

// SetBattles updates the BattleDirectory used for in-battle chat routing.
func (s *Service) SetBattles(b BattleDirectory) {
	s.mu.Lock()
	s.battles = b
	s.mu.Unlock()
}

// SetBlocks updates the BlockChecker used for whisper blacklist checks.
func (s *Service) SetBlocks(b BlockChecker) {
	s.mu.Lock()
	s.blocks = b
	s.mu.Unlock()
}

// RegisterSession binds cs as the active CHAT socket for profileID.
func (s *Service) RegisterSession(profileID int64, cs *session.ClientSession) {
	if profileID <= 0 || cs == nil {
		return
	}
	s.mu.Lock()
	prev := s.sessions[profileID]
	s.sessions[profileID] = cs
	reg := s.cleanupReg
	s.mu.Unlock()

	if prev != nil && prev != cs {
		prev.Close(websocket.StatusNormalClosure, "replaced by new chat session")
	}

	cleanup := func() {
		s.mu.Lock()
		if s.sessions[profileID] == cs {
			delete(s.sessions, profileID)
		}
		s.mu.Unlock()
	}
	if reg != nil {
		reg(cs, cleanup)
	} else {
		go func() {
			<-cs.Context().Done()
			cleanup()
		}()
	}
}

// HasSession reports whether profileID currently has an active CHAT socket.
func (s *Service) HasSession(profileID int64) bool {
	s.mu.RLock()
	_, ok := s.sessions[profileID]
	s.mu.RUnlock()
	return ok
}

// SendToProfile sends frames to profileID's active CHAT socket if connected.
func (s *Service) SendToProfile(profileID int64, frames [][]byte) {
	if s == nil || len(frames) == 0 {
		return
	}
	s.mu.RLock()
	cs := s.sessions[profileID]
	s.mu.RUnlock()
	if cs == nil {
		return
	}
	for _, f := range frames {
		if len(f) > 0 {
			_ = cs.Send(f)
		}
	}
}

// OnlineProfileIDs returns all profile IDs with an active CHAT socket.
func (s *Service) OnlineProfileIDs() []int64 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]int64, 0, len(s.sessions))
	for pid := range s.sessions {
		out = append(out, pid)
	}
	return out
}

// HandleMessage processes one C450 ChatMessage payload from senderID.
func (s *Service) HandleMessage(ctx context.Context, senderID int64, payload []byte) error {
	if s.pool == nil || senderID <= 0 {
		return nil
	}
	msg, err := protocol.DecodeChatMessage(payload)
	if err != nil {
		s.logger.Warn("invalid C450 chat payload", slog.Int64("profile_id", senderID), slog.Any("err", err))
		return nil
	}

	content, ok := sanitizeContent(msg.Contents.Content)
	if !ok {
		return nil
	}
	paramVec := sanitizeParamVec(msg.Contents.ParamVec)

	ch := msg.Contents.Channel
	if !isSupportedChannel(ch) {
		return nil
	}

	now := s.clk.Now()
	nowSec := now.Unix()
	q := sqlcdb.New(s.pool)
	senderProf, exists, mutedUntilSec, err := s.resolveSender(ctx, q, senderID, now)
	if err != nil {
		return err
	}
	if !exists {
		s.sendError(senderID, protocol.ChatErrAuthNoPlayer, "")
		return nil
	}
	if mutedUntilSec > nowSec {
		s.sendError(senderID, protocol.ChatErrBanChat, strconv.FormatInt(mutedUntilSec, 10))
		return nil
	}

	// Currently profiles have no GM column; GM channel requires senderGmLv > 0.
	const senderGmLv uint8 = 0
	if ch == protocol.ChatChannelGM && senderGmLv == 0 {
		return nil
	}

	if s.isRateLimited(senderID, ch, now) {
		if !isBugleChannel(ch) {
			s.sendError(senderID, protocol.ChatErrNormalChannelLimit, "")
		}
		return nil
	}

	outMsg := protocol.ChatMessage{
		Contents: protocol.ChatContents{
			Channel:      ch,
			SenderVipLvl: clampU8(senderProf.VipLevel),
			SenderGmLv:   senderGmLv,
			SenderOid:    uint32(senderProf.ProfileID),
			SenderUUID:   senderProf.CharUuid,
			Sender:       senderProf.Name,
			SenderGid:    uint32(senderProf.ProfileID),
			Content:      content,
			ParamVec:     paramVec,
		},
		RecvClientTime: msg.RecvClientTime,
		RecvChatTime:   now.UnixMilli(),
	}

	return s.routeMessage(ctx, q, senderProf, msg.Contents.Receiver, outMsg, now)
}

func (s *Service) isRateLimited(senderID int64, channel int32, now time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.rates[senderID]
	if st == nil {
		return false
	}
	switch {
	case channel == protocol.ChatChannelNormal:
		return !st.lastNormal.IsZero() && now.Sub(st.lastNormal) < s.normalCooldown
	case isBugleChannel(channel):
		return !st.lastBugle.IsZero() && now.Sub(st.lastBugle) < s.bugleCooldown
	default:
		return !st.lastOther.IsZero() && now.Sub(st.lastOther) < s.otherCooldown
	}
}

func (s *Service) stampRateLimit(senderID int64, channel int32, now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.rates) > 4096 {
		maxTTL := s.normalCooldown
		if s.otherCooldown > maxTTL {
			maxTTL = s.otherCooldown
		}
		if s.bugleCooldown > maxTTL {
			maxTTL = s.bugleCooldown
		}
		for pid, r := range s.rates {
			if (r.lastNormal.IsZero() || now.Sub(r.lastNormal) >= maxTTL) &&
				(r.lastOther.IsZero() || now.Sub(r.lastOther) >= maxTTL) &&
				(r.lastBugle.IsZero() || now.Sub(r.lastBugle) >= maxTTL) {
				delete(s.rates, pid)
			}
		}
	}
	st := s.rates[senderID]
	if st == nil {
		st = &rateState{}
		s.rates[senderID] = st
	}
	switch {
	case channel == protocol.ChatChannelNormal:
		st.lastNormal = now
	case isBugleChannel(channel):
		st.lastBugle = now
	default:
		st.lastOther = now
	}
}

func (s *Service) sendError(profileID int64, errNo int32, errDesc string) {
	s.sendToProfiles([]int64{profileID}, protocol.EncodeChatErrorInfo(errNo, errDesc))
}

func (s *Service) sendToProfiles(profileIDs []int64, frame []byte) {
	if len(profileIDs) == 0 || len(frame) == 0 {
		return
	}
	s.mu.RLock()
	targets := make([]*session.ClientSession, 0, len(profileIDs))
	seen := make(map[int64]struct{}, len(profileIDs))
	for _, pid := range profileIDs {
		if _, dup := seen[pid]; dup {
			continue
		}
		seen[pid] = struct{}{}
		if cs := s.sessions[pid]; cs != nil {
			targets = append(targets, cs)
		}
	}
	s.mu.RUnlock()

	for _, cs := range targets {
		_ = cs.Send(frame)
	}
}

func (s *Service) sendToAll(frame []byte) {
	if len(frame) == 0 {
		return
	}
	s.mu.RLock()
	targets := make([]*session.ClientSession, 0, len(s.sessions))
	for _, cs := range s.sessions {
		if cs != nil {
			targets = append(targets, cs)
		}
	}
	s.mu.RUnlock()

	for _, cs := range targets {
		_ = cs.Send(frame)
	}
}

func sanitizeContent(raw string) (string, bool) {
	if !utf8.ValidString(raw) {
		return "", false
	}
	var b strings.Builder
	b.Grow(len(raw))
	for _, r := range raw {
		if r < 0x20 || r == 0x7f {
			continue
		}
		b.WriteRune(r)
	}
	cleaned := b.String()
	if strings.TrimSpace(cleaned) == "" {
		return "", false
	}
	if utf8.RuneCountInString(cleaned) > MaxContentRunes || len(cleaned) > MaxContentBytes {
		cleaned = truncateRunesAndBytes(cleaned, MaxContentRunes, MaxContentBytes)
	}
	// Escape '<' so BugleInputView / raw TCP packets cannot inject Flash htmlText tags.
	escaped := strings.ReplaceAll(cleaned, "<", "&lt;")
	if len(escaped) > MaxContentBytes {
		// Re-truncate original before escaping if '&lt;' expansion exceeded MaxContentBytes.
		runes := []rune(cleaned)
		for len(runes) > 0 && len(escaped) > MaxContentBytes {
			runes = runes[:len(runes)-1]
			escaped = strings.ReplaceAll(string(runes), "<", "&lt;")
		}
	}
	if strings.TrimSpace(escaped) == "" {
		return "", false
	}
	return escaped, true
}

func truncateRunesAndBytes(s string, maxRunes, maxBytes int) string {
	var trunc strings.Builder
	count := 0
	for _, r := range s {
		rl := utf8.RuneLen(r)
		if count >= maxRunes || trunc.Len()+rl > maxBytes {
			break
		}
		trunc.WriteRune(r)
		count++
	}
	return trunc.String()
}

func sanitizeParamVec(raw string) string {
	if raw == "" || len(raw) > MaxParamVecBytes || !utf8.ValidString(raw) {
		return ""
	}
	var parsed map[string]any
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil || len(parsed) == 0 {
		return ""
	}
	allowed := make(map[string]string, 3)
	for _, key := range []string{"subLineName", "talentCode", "talentName"} {
		if val, ok := parsed[key]; ok {
			if str, ok := val.(string); ok && str != "" {
				allowed[key] = strings.ReplaceAll(str, "<", "&lt;")
			}
		}
	}
	if len(allowed) == 0 {
		return ""
	}
	out, err := json.Marshal(allowed)
	if err != nil || len(out) > MaxParamVecBytes {
		return ""
	}
	return string(out)
}

func clampU8(v int16) uint8 {
	if v < 0 {
		return 0
	}
	if v > 255 {
		return 255
	}
	return uint8(v)
}

func isSupportedChannel(ch int32) bool {
	switch ch {
	case protocol.ChatChannelPrivate,
		protocol.ChatChannelNormal,
		protocol.ChatChannelTeam,
		protocol.ChatChannelRoom,
		protocol.ChatChannelRoomCamp,
		protocol.ChatChannelScene,
		protocol.ChatChannelSceneCamp,
		protocol.ChatChannelWorld,
		protocol.ChatChannelBugle,
		protocol.ChatChannelGM,
		protocol.ChatChannelGuild,
		protocol.ChatChannelGlobal:
		return true
	default:
		return false
	}
}

func isBugleChannel(ch int32) bool {
	return ch == protocol.ChatChannelWorld ||
		ch == protocol.ChatChannelBugle ||
		ch == protocol.ChatChannelGlobal
}
