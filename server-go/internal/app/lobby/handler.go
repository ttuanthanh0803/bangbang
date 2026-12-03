package lobby

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/coder/websocket"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/text/unicode/norm"

	"github.com/bangbang/server-go/internal/app/auth"
	"github.com/bangbang/server-go/internal/app/battle"
	"github.com/bangbang/server-go/internal/app/chat"
	"github.com/bangbang/server-go/internal/app/economy"
	"github.com/bangbang/server-go/internal/app/quest"
	"github.com/bangbang/server-go/internal/app/rooms"
	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/domain/modes"
	"github.com/bangbang/server-go/internal/domain/ranked"
	"github.com/bangbang/server-go/internal/domain/tanks"
	"github.com/bangbang/server-go/internal/domain/vip"
	"github.com/bangbang/server-go/internal/gamedata"
	"github.com/bangbang/server-go/internal/protocol"
	"github.com/bangbang/server-go/internal/session"
	pgstore "github.com/bangbang/server-go/internal/store/postgres"
	"github.com/bangbang/server-go/internal/store/postgres/sqlcdb"
	"github.com/bangbang/server-go/internal/transport/wsbridge"
)

// Service handles AUTH, GATE, and CHAT lobby protocol messages and provides
// SessionLookup for wsbridge.NativeGuard.
type Service struct {
	pool              *pgxpool.Pool
	catalog           *gamedata.Catalog
	authSvc           *auth.Service
	cache             *session.Cache
	registry          *session.OnlineRegistry
	clk               clock.Clock
	logger            *slog.Logger
	advertiseHost     string
	advertisePort     uint16
	queryURL          string
	cleanupReg        func(cs *session.ClientSession, fn func())
	roomHub           *rooms.Hub
	battleMgr         *battle.Manager
	supportedTanks    map[int]bool
	onBarrierOpenHook func(roomID uint32, res rooms.BarrierResult)
	connMu            sync.Mutex
	connTokens        map[*session.ClientSession]uint32
	finalSyncs        map[*session.ClientSession]bool
	loginSnaps        map[*session.ClientSession]loginSnapEntry
	shopSessions      map[*session.ClientSession]*economy.ShopSession
	roomsV1Subs       map[*session.ClientSession]bool
	rouletteSubsMu    sync.RWMutex
	rouletteSubs      map[uint32]map[*session.ClientSession]struct{}
	peerSessions      map[int64]*session.ClientSession
	peerGens          map[int64]string
	hallWatchers      map[int64]bool
	lastHallIdle      map[int64]bool
	chatSvc           *chat.Service
	friendSvc         *economy.FriendService
	soloPvERooms      map[int64]int
	postBattleRooms   map[int64]postBattleInfo
	lastPresence      map[int64][3]uint8
	c602Seq           atomic.Uint64
}

const loginSnapTTL = 15 * time.Second

type loginSnapEntry struct {
	profileID int64
	snap      LobbySnapshot
	expiresAt time.Time
}

type postBattleInfo struct {
	sceneID  uint32
	roomType uint8
}

// NewService constructs a lobby Service.
func NewService(
	pool *pgxpool.Pool,
	catalog *gamedata.Catalog,
	authSvc *auth.Service,
	cache *session.Cache,
	registry *session.OnlineRegistry,
	clk clock.Clock,
	logger *slog.Logger,
	advertiseHost string,
	advertisePort uint16,
) *Service {
	if clk == nil {
		clk = clock.NewReal()
	}
	if logger == nil {
		logger = slog.Default()
	}
	if advertiseHost == "" {
		advertiseHost = "127.0.0.1"
	}
	if advertisePort == 0 {
		advertisePort = 19083
	}
	supported := make(map[int]bool, len(tanks.PlayableTanks))
	for _, spec := range tanks.PlayableTanks {
		supported[spec.ID] = true
	}
	svc := &Service{
		pool:           pool,
		catalog:        catalog,
		authSvc:        authSvc,
		cache:          cache,
		registry:       registry,
		clk:            clk,
		logger:         logger,
		advertiseHost:  advertiseHost,
		advertisePort:  advertisePort,
		supportedTanks: supported,
		connTokens:     make(map[*session.ClientSession]uint32),
		finalSyncs:     make(map[*session.ClientSession]bool),
		loginSnaps:     make(map[*session.ClientSession]loginSnapEntry),
		shopSessions:   make(map[*session.ClientSession]*economy.ShopSession),
		roomsV1Subs:    make(map[*session.ClientSession]bool),
		rouletteSubs:   make(map[uint32]map[*session.ClientSession]struct{}),
		peerSessions:     make(map[int64]*session.ClientSession),
		peerGens:         make(map[int64]string),
		postBattleRooms:  make(map[int64]postBattleInfo),
		lastPresence:     make(map[int64][3]uint8),
	}
	svc.roomHub = rooms.NewHub(rooms.HubConfig{
		Clock:         clk,
		OnBarrierOpen: svc.handleBarrierOpen,
	})
	svc.battleMgr = battle.NewManager(battle.ManagerConfig{
		Catalog:        catalog,
		Pool:           pool,
		Clock:          clk,
		Sink:           svc.deliverBattleFrames,
		OnSharedFinish: svc.handleSharedMatchFinish,
	})
	svc.chatSvc = chat.NewService(chat.Config{
		Pool:    pool,
		Clock:   clk,
		Logger:  logger,
		Rooms:   &roomChatDirectory{svc: svc, hub: svc.roomHub},
		Battles: svc.battleMgr,
		SendGateFrames: func(profileID int64, frames [][]byte) {
			svc.connMu.Lock()
			peerCS := svc.peerSessions[profileID]
			svc.connMu.Unlock()
			if peerCS != nil {
				_ = svc.sendFrames(peerCS, frames)
			}
		},
		OnBugleUsed: func(ctx context.Context, profileID int64, channel int32) {
			_ = quest.RecordEvent(ctx, svc.pool, svc.catalog, svc.clk, profileID, quest.Event{
				Kind:  quest.CheckBugleUse,
				Param: int(channel),
				Delta: 1,
			})
			svc.connMu.Lock()
			peerCS := svc.peerSessions[profileID]
			svc.connMu.Unlock()
			svc.pushQuestChanged(ctx, peerCS, profileID)
		},
	})
	svc.friendSvc = economy.NewFriendService(pool, clk, svc.friendPresence)
	svc.friendSvc.SetCatalog(catalog)
	svc.chatSvc.SetBlocks(svc.friendSvc)
	return svc
}

// SetQueryURL sets the HTTP base URL advertised in S1016 (NotifyCharData.m_queryUrl) for Flash .php queries.
func (s *Service) SetQueryURL(u string) {
	s.queryURL = strings.TrimRight(strings.TrimSpace(u), "/")
}

// ChatService returns the service's chat coordinator.
func (s *Service) ChatService() *chat.Service {
	return s.chatSvc
}

// SetSessionCleanupRegistrar injects wsbridge.Handler.RegisterCleanup without circular imports.
func (s *Service) SetSessionCleanupRegistrar(fn func(cs *session.ClientSession, cb func())) {
	s.cleanupReg = fn
	if s.chatSvc != nil {
		s.chatSvc.SetCleanupRegistrar(fn)
	}
}

// TokenOwner implements wsbridge.SessionLookup.
func (s *Service) TokenOwner(ctx context.Context, token string) (string, error) {
	if s.authSvc == nil {
		return "", nil
	}
	entry, ok, err := s.authSvc.ResolveToken(ctx, token)
	if err != nil || !ok {
		return "", err
	}
	return entry.Username, nil
}

// ProfileOwner implements wsbridge.SessionLookup.
func (s *Service) ProfileOwner(ctx context.Context, profileID int64) (string, error) {
	q := sqlcdb.New(s.pool)
	p, err := q.GetProfileByID(ctx, profileID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return "", nil
		}
		return "", err
	}
	return p.Username, nil
}

// HandleFrame dispatches one validated Sixcube frame for AUTH, GATE, or CHAT.
func (s *Service) HandleFrame(
	ctx context.Context,
	cs *session.ClientSession,
	role string,
	username string,
	boundProfile int64,
	bound bool,
	f protocol.Frame,
) error {
	switch role {
	case protocol.RoleAUTH:
		return s.handleAUTH(ctx, cs, username, f)
	case protocol.RoleGATE:
		return s.handleGATE(ctx, cs, username, boundProfile, bound, f)
	case protocol.RoleCHAT:
		return s.handleCHAT(ctx, cs, username, boundProfile, bound, f)
	default:
		return &wsbridge.GuardError{Code: websocket.StatusPolicyViolation, Message: "Unsupported role"}
	}
}

func (s *Service) handleAUTH(ctx context.Context, cs *session.ClientSession, _ string, f protocol.Frame) error {
	switch f.MsgID {
	case protocol.MsgCVersionCheck:
		return cs.Send(protocol.EncodeVersionOK())
	case protocol.MsgCLogin:
		r := protocol.NewReader(f.Payload)
		if _, err := r.ReadU8(); err != nil {
			return cs.Send(protocol.EncodeAuthError(1, "Yêu cầu đăng nhập không hợp lệ."))
		}
		vals := make([]string, 8)
		for i := 0; i < 8; i++ {
			v, err := r.ReadPString()
			if err != nil {
				return cs.Send(protocol.EncodeAuthError(1, "Yêu cầu đăng nhập không hợp lệ."))
			}
			vals[i] = v
		}
		reqUser, reqToken := vals[0], vals[1]

		entry, ok, err := s.authSvc.ResolveToken(ctx, reqToken)
		if err != nil || !ok || entry.Username != reqUser {
			return cs.Send(protocol.EncodeAuthError(1, "Phiên đăng nhập hết hạn. Hãy đăng nhập lại trên web."))
		}

		profile, err := EnsureProfile(ctx, s.pool, s.catalog, s.clk, reqUser)
		if err != nil {
			return fmt.Errorf("ensure starter profile: %w", err)
		}

		now := s.clk.Now()
		expires := now.Add(time.Hour)
		gameToken, err := s.cache.MintGameToken(profile.ProfileID, reqUser, entry.LinkedCookieOrSelf(), expires, now)
		if err != nil {
			return fmt.Errorf("mint game token: %w", err)
		}

		if err := cs.Send(protocol.EncodeVersionOK()); err != nil {
			return err
		}
		if err := cs.Send(protocol.EncodeAuthOK(gameToken, uint32(expires.Unix()), 1, uint32(profile.ProfileID))); err != nil {
			return err
		}
		return cs.Send(protocol.EncodeServerList(s.advertiseHost, s.advertisePort, uint32(now.Unix())))
	default:
		return nil
	}
}

func (s *Service) handleGATE(
	ctx context.Context,
	cs *session.ClientSession,
	username string,
	boundProfile int64,
	bound bool,
	f protocol.Frame,
) error {
	switch f.MsgID {
	case protocol.MsgCVersionCheck,
		protocol.MsgCPing,
		protocol.MsgCBind,
		protocol.MsgCEnterWorld,
		protocol.MsgCClientReady,
		protocol.MsgCFinalSync:
	default:
		s.clearLoginSnapshot(cs)
	}
	switch f.MsgID {
	case protocol.MsgCVersionCheck:
		return cs.Send(protocol.EncodeVersionOK())
	case protocol.MsgCPing:
		return cs.Send(protocol.EncodeTick(uint64(s.clk.Now().UnixMilli())))
	case protocol.MsgCBind:
		if s.getConnToken(cs) != 0 {
			return nil
		}
		r := protocol.NewReader(f.Payload)
		gameToken, err := r.ReadU32()
		if err != nil {
			return err
		}
		ident32, err := r.ReadU32()
		if err != nil {
			return err
		}
		profileID := int64(ident32)
		gt, ok := s.cache.GetGameToken(gameToken, s.clk.Now())
		if !ok || gt.ProfileID != profileID || gt.Username != username {
			return &wsbridge.GuardError{
				Code:    websocket.StatusPolicyViolation,
				Message: "Phiên game không hợp lệ. Hãy đăng nhập lại.",
			}
		}
		release, acquired := s.registry.Acquire(profileID)
		if !acquired {
			return &wsbridge.GuardError{
				Code:    websocket.StatusPolicyViolation,
				Message: "Nhân vật đang mở ở phiên khác. Hãy đóng phiên cũ trước.",
			}
		}
		s.setConnToken(cs, gameToken)
		releaseWrap := func() {
			s.unregisterPeerSession(profileID, cs)
			s.clearConnToken(cs)
			release()
		}
		if s.cleanupReg != nil {
			s.cleanupReg(cs, releaseWrap)
		} else {
			go func() {
				<-cs.Context().Done()
				releaseWrap()
			}()
		}

		q := sqlcdb.New(s.pool)
		profile, err := q.GetProfileByID(ctx, profileID)
		if err != nil {
			return err
		}
		return cs.Send(protocol.EncodeCharPickApproved(profile.CharUuid))

	case protocol.MsgCEnterWorld:
		if !bound {
			return errors.New("missing bound profile")
		}
		snap, err := s.loadSnapshot(ctx, boundProfile)
		if err != nil {
			return err
		}
		snap.GameToken = s.getConnToken(cs)
		if err := validateEnterWorld(f.Payload, snap.Profile); err != nil {
			return &wsbridge.GuardError{Code: websocket.StatusPolicyViolation, Message: err.Error()}
		}
		s.putLoginSnapshot(cs, boundProfile, snap)
		batch, err := BuildC56Batch(s.catalog, snap)
		if err != nil {
			return err
		}
		batch = append(batch, s.questChangedBytes(ctx, boundProfile)...)
		return cs.Send(batch)

	case protocol.MsgCClientReady:
		if !bound {
			return errors.New("missing bound profile")
		}
		snap, ok := s.getLoginSnapshot(cs, boundProfile)
		if !ok {
			var err error
			snap, err = s.loadSnapshot(ctx, boundProfile)
			if err != nil {
				return err
			}
		}
		if s.pool != nil && needsLoginSkinCleanup(snap, s.clk.Now().Unix()) {
			if _, err := economy.CleanupExpiredSkins(ctx, s.pool, s.catalog, boundProfile, s.clk.Now().Unix()); err == nil {
				if reloaded, rErr := s.loadSnapshot(ctx, boundProfile); rErr == nil {
					snap = reloaded
				}
			}
		}
		s.putLoginSnapshot(cs, boundProfile, snap)
		snap.C72ExtraFrames = nil
		if s.pool != nil {
			q := sqlcdb.New(s.pool)
			if cf, cErr := economy.CrystalLoginFrames(ctx, q, boundProfile); cErr == nil {
				snap.C72ExtraFrames = append(snap.C72ExtraFrames, cf...)
			}
			if bf, bErr := economy.BoosterLoginFrames(ctx, q, boundProfile); bErr == nil {
				snap.C72ExtraFrames = append(snap.C72ExtraFrames, bf...)
			}
			if sf, sErr := economy.BuildSkinChipLoginFrame(ctx, q, boundProfile); sErr == nil && len(sf) > 0 {
				snap.C72ExtraFrames = append(snap.C72ExtraFrames, sf)
			}
			snap.C72ExtraFrames = append(snap.C72ExtraFrames, economy.BuildCashbackLoginFrame(snap.Profile))
		}
		batch, err := BuildC72Batch(s.catalog, snap)
		if err != nil {
			return err
		}
		var pveProg modes.PvEProgress
		if snap.PvEProgress != nil {
			pveProg = *snap.PvEProgress
		}
		s.logger.Info("C72 login S1303 pve progress",
			slog.Int64("profile_id", boundProfile),
			slog.Int("clears_201", pveProg.Clears),
			slog.Bool("unlocked_201", modes.IsPvEMapUnlocked(pveProg, 201)),
			slog.Bool("unlocked_204", modes.IsPvEMapUnlocked(pveProg, 204)),
			slog.Bool("unlocked_211", modes.IsPvEMapUnlocked(pveProg, 211)),
		)
		batch = append(batch, s.questChangedBytes(ctx, boundProfile)...)
		return cs.Send(batch)

	case protocol.MsgCFinalSync:
		if !bound {
			return errors.New("missing bound profile")
		}
		snap, ok := s.takeLoginSnapshot(cs, boundProfile)
		if !ok {
			var err error
			snap, err = s.loadSnapshot(ctx, boundProfile)
			if err != nil {
				return err
			}
		}
		batch, err := BuildC165Batch(s.catalog, snap)
		if err != nil {
			return err
		}
		if err := cs.Send(batch); err != nil {
			return err
		}
		s.setFinalSynced(cs)
		_, _ = s.registerPeerSession(ctx, boundProfile, cs, snap)
		economy.UpdateGuildLastSeen(ctx, s.pool, boundProfile, s.clk.Now().Unix())
		_ = cs.Send(protocol.EncodeMailUnreadCount(economy.MailUnreadCount(ctx, s.pool, boundProfile)))
		if qFrame, qErr := quest.BuildNativeQuestListFrame(ctx, s.pool, s.catalog, s.clk, boundProfile); qErr == nil && len(qFrame) > 0 {
			_ = cs.Send(qFrame)
		}
		if guildSnap, gErr := economy.BuildGuildSnapshotWithCatalog(ctx, sqlcdb.New(s.pool), s.catalog, boundProfile, s.clk.Now().Format("2006-01-02"), s.onlineProfileSet()); gErr == nil {
			_ = s.sendFrames(cs, guildSnap)
		}
		if s.friendSvc != nil {
			s.friendSvc.TouchLastSeen(ctx, boundProfile)
			if relFrames, rErr := s.friendSvc.InitRelationFrames(ctx, boundProfile); rErr == nil && len(relFrames) > 0 {
				_ = s.sendFrames(cs, relFrames)
			}
			s.broadcastFriendPresenceIfChanged(ctx, boundProfile)
		}
		s.maybeSendReconnectSnapshot(cs, boundProfile)
		s.flushRoomEvents(boundProfile)
		if wbFrames, wbErr := battle.DeliverWorldBossRewards(ctx, s.pool, s.catalog, boundProfile, s.clk.NowMillis()); wbErr == nil && len(wbFrames) > 0 {
			_ = s.sendFrames(cs, wbFrames)
		}
		if pveFrames, pveErr := battle.DeliverPendingPvERewards(ctx, s.pool, s.catalog, boundProfile, s.clk.NowMillis()); pveErr == nil && len(pveFrames) > 0 {
			_ = s.sendFrames(cs, pveFrames)
		}
		if vipFrames := economy.BuildVIPStageRewardFrames(s.catalog, snap.Profile, vip.DateKey(s.clk.Now())); len(vipFrames) > 0 {
			_ = s.sendFrames(cs, vipFrames)
		}
		if rlteFrames, rlteErr := economy.GetRouletteLoginFrames(ctx, s.pool, boundProfile); rlteErr == nil && len(rlteFrames) > 0 {
			_ = s.sendFrames(cs, rlteFrames)
		}
		return nil

	case protocol.MsgCRenameCharacter:
		if !bound {
			return errors.New("missing bound profile")
		}
		return s.handleCharacterRename(ctx, cs, boundProfile, f.Payload)

	case protocol.MsgCSaveSettingFlags:
		if !bound {
			return errors.New("missing bound profile")
		}
		r := protocol.NewReader(f.Payload)
		flags, err := r.ReadU32()
		if err != nil {
			s.logger.Warn("invalid C79 setting flags", slog.Int64("profile_id", boundProfile), slog.Any("err", err))
			return nil
		}
		q := sqlcdb.New(s.pool)
		if err := q.UpsertProfileSetting(ctx, sqlcdb.UpsertProfileSettingParams{
			ProfileID:  boundProfile,
			SettingKey: int32(protocol.MsgCSaveSettingFlags),
			Value:      strconv.FormatUint(uint64(flags), 10),
		}); err != nil {
			return err
		}
		w := protocol.NewWriter(4)
		w.WriteU32(flags)
		return cs.Send(protocol.EncodeFrame(protocol.MsgSSettingFlags, w.Bytes()))

	case protocol.MsgCSaveCharOptions:
		if !bound {
			return errors.New("missing bound profile")
		}
		r := protocol.NewReader(f.Payload)
		rawJSON, err := r.ReadString(16384, false)
		if err != nil {
			s.logger.Warn("invalid C88 character options payload", slog.Int64("profile_id", boundProfile), slog.Any("err", err))
			return nil
		}
		var opts map[string]json.RawMessage
		if err := json.Unmarshal([]byte(rawJSON), &opts); err != nil || opts == nil {
			s.logger.Warn("invalid C88 character options object", slog.Int64("profile_id", boundProfile))
			return nil
		}
		for _, field := range []string{"skillSlot", "keyBoardSet"} {
			if val, ok := opts[field]; ok {
				var arr []any
				if err := json.Unmarshal(val, &arr); err != nil || arr == nil {
					s.logger.Warn("invalid C88 character option array", slog.Int64("profile_id", boundProfile), slog.String("field", field))
					return nil
				}
			}
		}
		encoded, err := json.Marshal(rawJSON)
		if err != nil {
			return err
		}
		q := sqlcdb.New(s.pool)
		if err := q.UpsertProfileSetting(ctx, sqlcdb.UpsertProfileSettingParams{
			ProfileID:  boundProfile,
			SettingKey: int32(protocol.MsgCSaveCharOptions),
			Value:      string(encoded),
		}); err != nil {
			return err
		}
		w := protocol.NewWriter(2 + len(rawJSON))
		w.WritePString(rawJSON)
		return cs.Send(protocol.EncodeFrame(protocol.MsgSCharOptions, w.Bytes()))

	case protocol.MsgCBattleMove,
		protocol.MsgCBattleSkill,
		protocol.MsgCBattleAttack,
		protocol.MsgCBattleAim:
		if !bound {
			return errors.New("missing bound profile")
		}
		if s.battleMgr != nil {
			s.battleMgr.SubmitPlayerInput(boundProfile, f.MsgID, f.Payload)
		}
		return nil

	case protocol.MsgCHallDisplay:
		if err := s.handleHallDisplayForProfile(ctx, cs, boundProfile, f.Payload); err != nil {
			return err
		}
		if bound && s.isFinalSynced(cs) {
			s.maybeSendInitialHallPlayerList(ctx, cs, boundProfile)
		}
		return nil

	case protocol.MsgCPrimaryTank,
		protocol.MsgCHallListLegacy,
		protocol.MsgCSetBattleMode,
		protocol.MsgCRoomsV1Request,
		protocol.MsgCRoomCreate,
		protocol.MsgCRoomJoin,
		protocol.MsgCRoomOp,
		protocol.MsgCRoomMap,
		protocol.MsgCPlayerList,
		protocol.MsgCOutHall,
		protocol.MsgCRejectRoomInvite,
		protocol.MsgCRoomInvite,
		protocol.MsgCPrebattleSelect,
		protocol.MsgCPrebattleLock,
		protocol.MsgCPrebattleCancel,
		protocol.MsgCLookScene,
		protocol.MsgCRoomLoadProgress,
		protocol.MsgCBattleSceneReady,
		protocol.MsgCBattleLeave,
		protocol.MsgCBattleForfeit,
		protocol.MsgCBattleExitAfterEnd,
		protocol.MsgCLookRoom:
		if !bound {
			return errors.New("missing bound profile")
		}
		if !s.isFinalSynced(cs) {
			return nil
		}
		return s.handleRoomFrame(ctx, cs, boundProfile, f)

	case protocol.MsgCBuyCosmetic:
		if !bound {
			return errors.New("missing bound profile")
		}
		if economy.IsGuildPurchase(f.Payload) {
			return s.handleGuildFrame(ctx, cs, boundProfile, f)
		}
		res := economy.ApplyCosmeticBuy(ctx, s.pool, s.catalog, s.clk, boundProfile, f.Payload, s.isProfileRestrictedForShop(boundProfile))
		if err := s.sendFrames(cs, res.Frames); err != nil {
			return err
		}
		if res.ErrorMsg == "" {
			_ = quest.RecordEvent(ctx, s.pool, s.catalog, s.clk, boundProfile, quest.Event{Kind: quest.CheckShopBuy, Delta: 1})
			s.pushQuestChanged(ctx, cs, boundProfile)
			if res.VIPChanged {
				s.notifyRoomProfileChanged(ctx, cs, boundProfile, true)
			}
		}
		return nil

	case protocol.MsgCSaleItem:
		if !bound {
			return errors.New("missing bound profile")
		}
		res := economy.ApplySaleItem(ctx, s.pool, s.catalog, boundProfile, f.Payload, s.isProfileRestrictedForShop(boundProfile))
		return s.sendFrames(cs, res.Frames)

	case protocol.MsgCCleanUpCont:
		if !bound {
			return errors.New("missing bound profile")
		}
		res := economy.ApplyCleanUpCont(ctx, s.pool, s.catalog, boundProfile, f.Payload, s.isProfileRestrictedForShop(boundProfile))
		return s.sendFrames(cs, res.Frames)

	case protocol.MsgCUseItem:
		if !bound {
			return errors.New("missing bound profile")
		}
		snap, err := s.loadSnapshot(ctx, boundProfile)
		if err != nil {
			return err
		}
		res := economy.ApplyCosmeticUse(ctx, s.pool, s.catalog, boundProfile, snap.Profile.CharUuid, f.Payload, s.isProfileRestrictedForShop(boundProfile))
		if err := s.sendFrames(cs, res.Frames); err != nil {
			return err
		}
		if res.ErrorMsg == "" {
			s.notifyRoomProfileChanged(ctx, cs, boundProfile, true)
		}
		return nil

	case economy.MsgCEconomyV1Request:
		if !bound {
			return errors.New("missing bound profile")
		}
		if !s.isFinalSynced(cs) {
			return nil
		}
		shopSess := s.getOrCreateShopSession(cs)
		res := economy.HandleEconomyV1(ctx, s.pool, s.catalog, s.clk, shopSess, boundProfile, s.isProfileRestrictedForEconomy(boundProfile), f.Payload)
		if res.Mutated && res.BoosterScore != nil {
			s.notifyRoomProfileChanged(ctx, cs, boundProfile, false)
		}
		if err := s.sendFrames(cs, res.Frames); err != nil {
			return err
		}
		if res.Mutated {
			s.pushQuestChanged(ctx, cs, boundProfile)
		}
		return nil

	case protocol.MsgCShopV1Request:
		if !bound {
			return errors.New("missing bound profile")
		}
		if !s.isFinalSynced(cs) {
			return nil
		}
		shopSess := s.getOrCreateShopSession(cs)
		res := economy.HandleShopV1(ctx, s.pool, s.catalog, s.clk, shopSess, boundProfile, s.isProfileRestrictedForShop(boundProfile), f.Payload)
		if err := s.sendFrames(cs, res.Frames); err != nil {
			return err
		}
		if res.Mutated {
			_ = quest.RecordEvent(ctx, s.pool, s.catalog, s.clk, boundProfile, quest.Event{Kind: quest.CheckShopBuy, Delta: 1})
			s.pushQuestChanged(ctx, cs, boundProfile)
			s.notifyRoomProfileChanged(ctx, cs, boundProfile, true)
		}
		return nil

	case protocol.MsgCTankUpgrade, protocol.MsgCTankStrengthen:
		if !bound {
			return errors.New("missing bound profile")
		}
		if s.isSelectionLockedOrExpired(boundProfile) {
			return cs.Send(protocol.EncodeTip(uint32(f.MsgID), "Đã chốt xe; hãy đợi trận tiếp theo để thay trang bị."))
		}
		_, inBattle := s.battleMgr.ActiveMatchForProfile(boundProfile)
		res := economy.ApplyTankUpgradeOrStrengthen(ctx, s.pool, s.catalog, s.clk, boundProfile, f.MsgID, f.Payload, inBattle)
		if err := s.sendFrames(cs, res.Frames); err != nil {
			return err
		}
		if res.ErrorMsg == "" {
			s.notifyRoomProfileChanged(ctx, cs, boundProfile, false)
			s.pushQuestChanged(ctx, cs, boundProfile)
		}
		return nil

	case protocol.MsgCTankSkin:
		if !bound {
			return errors.New("missing bound profile")
		}
		if s.isSelectionLockedOrExpired(boundProfile) {
			return cs.Send(protocol.EncodeTip(uint32(f.MsgID), "Đã chốt xe; hãy đợi trận tiếp theo để thay trang bị."))
		}
		_, inBattle := s.battleMgr.ActiveMatchForProfile(boundProfile)
		res := economy.ApplyTankSkin(ctx, s.pool, s.catalog, s.clk, boundProfile, f.Payload, inBattle)
		if err := s.sendFrames(cs, res.Frames); err != nil {
			return err
		}
		if res.ErrorMsg == "" {
			s.notifyRoomProfileChanged(ctx, cs, boundProfile, false)
			s.pushQuestChanged(ctx, cs, boundProfile)
		}
		return nil

	case protocol.MsgCBuyTankSkinChip:
		if !bound {
			return errors.New("missing bound profile")
		}
		_, inBattle := s.battleMgr.ActiveMatchForProfile(boundProfile)
		res := economy.BuyTankSkinChip(ctx, s.pool, s.catalog, s.clk, boundProfile, f.Payload, inBattle, nil)
		if err := s.sendFrames(cs, res.Frames); err != nil {
			return err
		}
		return nil

	case protocol.MsgCGetTankSkin:
		if !bound {
			return errors.New("missing bound profile")
		}
		_, inBattle := s.battleMgr.ActiveMatchForProfile(boundProfile)
		res := economy.GetTankSkin(ctx, s.pool, s.catalog, s.clk, boundProfile, f.Payload, inBattle)
		if err := s.sendFrames(cs, res.Frames); err != nil {
			return err
		}
		if res.ErrorMsg == "" {
			s.notifyRoomProfileChanged(ctx, cs, boundProfile, false)
		}
		return nil

	case protocol.MsgCTankHalo:
		if !bound {
			return errors.New("missing bound profile")
		}
		if s.isSelectionLockedOrExpired(boundProfile) {
			return cs.Send(protocol.EncodeTip(uint32(f.MsgID), "Đã chốt xe; hãy đợi trận tiếp theo để thay trang bị."))
		}
		_, inBattle := s.battleMgr.ActiveMatchForProfile(boundProfile)
		res := economy.ApplyTankHalo(ctx, s.pool, s.catalog, boundProfile, f.Payload, inBattle)
		if err := s.sendFrames(cs, res.Frames); err != nil {
			return err
		}
		if res.ErrorMsg == "" {
			s.notifyRoomProfileChanged(ctx, cs, boundProfile, false)
			s.pushQuestChanged(ctx, cs, boundProfile)
		}
		return nil

	case protocol.MsgCBoosterFeed,
		protocol.MsgCBoosterStrengthen,
		protocol.MsgCBoosterRankUp,
		protocol.MsgCBoosterTransfer,
		protocol.MsgCSplitItem,
		protocol.MsgCBoosterEquip:
		if !bound {
			return errors.New("missing bound profile")
		}
		_, inBattle := s.battleMgr.ActiveMatchForProfile(boundProfile)
		res := economy.ApplyBoosterOp(ctx, s.pool, s.catalog, s.clk, boundProfile, f.MsgID, f.Payload, inBattle, nil)
		if err := s.sendFrames(cs, res.Frames); err != nil {
			return err
		}
		if res.ErrorMsg == "" {
			s.notifyRoomProfileChanged(ctx, cs, boundProfile, false)
			s.pushQuestChanged(ctx, cs, boundProfile)
		}
		return nil

	case modes.MsgCBuyThew:
		if !bound {
			return errors.New("missing bound profile")
		}
		frames := battle.BuyPvEStamina(ctx, s.pool, boundProfile, f.Payload, s.isProfileRestrictedForEconomy(boundProfile))
		if err := s.sendFrames(cs, frames); err != nil {
			return err
		}
		if len(frames) > 1 {
			if vf := economy.BuildVIPChangeFrameForProfile(ctx, s.pool, s.catalog, s.clk, boundProfile); len(vf) > 0 {
				_ = s.sendFrames(cs, vf)
			}
			_ = quest.RecordEvent(ctx, s.pool, s.catalog, s.clk, boundProfile, quest.Event{Kind: quest.CheckStaminaBuy, Delta: 1})
			s.pushQuestChanged(ctx, cs, boundProfile)
			s.notifyRoomProfileChanged(ctx, cs, boundProfile, true)
		}
		return nil

	case modes.WorldBossMetaRequest:
		if !bound {
			return errors.New("missing bound profile")
		}
		if !s.isFinalSynced(cs) {
			return nil
		}
		if err := modes.ValidateWorldBossMetaRequest(f.Payload); err != nil {
			return nil
		}
		frames, _, err := battle.SyncWorldBoss(ctx, s.pool, boundProfile, s.clk.NowMillis(), true, true)
		if err != nil {
			return err
		}
		return s.sendFrames(cs, frames)

	case 556, 557:
		if !bound {
			return errors.New("missing bound profile")
		}
		if !s.isFinalSynced(cs) || !protocol.AllZeroBytes(f.Payload) {
			return nil
		}
		if f.MsgID == 556 {
			nowMS := s.clk.NowMillis()
			frames, _, err := battle.SyncWorldBoss(ctx, s.pool, boundProfile, nowMS, true, false)
			if err != nil {
				return err
			}
			if deliv, dErr := battle.DeliverWorldBossRewards(ctx, s.pool, s.catalog, boundProfile, nowMS); dErr == nil && len(deliv) > 0 {
				frames = append(frames, deliv...)
			}
			return s.sendFrames(cs, frames)
		}
		return nil

	case 350:
		if !bound {
			return errors.New("missing bound profile")
		}
		if !s.isFinalSynced(cs) || !protocol.AllZeroBytes(f.Payload) {
			return nil
		}
		if s.roomHub != nil {
			if s.roomHub.IsInQueue(boundProfile) {
				return cs.Send(protocol.EncodeTip(350, "Hủy tìm rank trước khi vào phòng khác."))
			}
			if _, inRoom := s.roomHub.RoomFor(boundProfile); inRoom {
				return cs.Send(protocol.EncodeTip(350, "Hãy rời phòng hiện tại trước khi chọn chế độ khác."))
			}
		}
		if s.isProfileRestrictedForShop(boundProfile) {
			return nil
		}
		snap, err := s.loadSnapshot(ctx, boundProfile)
		if err != nil {
			return err
		}
		tankID := 10000001
		tankLvl := uint8(1)
		tankStrength := 0
		tankExt := 0
		haloID := int(snap.Profile.HaloID)
		skinFrameType := int(snap.Profile.SkinFrameType)
		for _, tk := range snap.Tanks {
			if tk.Uuid == snap.Profile.SelectedTankUuid {
				tankID = int(tk.TankID)
				tankLvl = uint8(tk.Level)
				tankStrength = int(tk.StthLevel)
				tankExt = int(tk.ExternalID)
				haloID = int(tk.HaloID)
				skinFrameType = int(tk.SkinFrameType)
				break
			}
		}
		tankExt = s.effectiveTankExternal(tankID, int(tankLvl), tankExt)
		peer := s.buildPeerProfile(ctx, boundProfile, snap)
		peer.TankID = tankID
		peer.TankLevel = int(tankLvl)
		peer.TankStrength = tankStrength
		peer.ExternalID = tankExt
		peer.HaloID = haloID
		peer.SkinFrameType = skinFrameType
		guildBuild := s.buildGuildBuild(peer.CommandSkill, peer.GuildBuffs)
		playerLoadout := s.buildPlayerLoadout(ctx, boundProfile, snap.Profile.SelectedTankUuid, tankID, int(snap.MilitaryStar))
		matchID := fmt.Sprintf("wb-%d-%d", boundProfile, s.clk.NowMillis())
		handle, _, err := s.battleMgr.StartWorldBossMatch(ctx, battle.WorldBossMatchRequest{
			MatchID:        matchID,
			ProfileID:      boundProfile,
			UUID:           snap.Profile.CharUuid,
			PlayerName:     snap.Profile.Name,
			PlayerTankID:   tankID,
			PlayerTankExt:  tankExt,
			PlayerLevel:    int(tankLvl),
			PlayerStrength: tankStrength,
			PlayerLoadout:  playerLoadout,
			PlayerGuild:    guildBuild,
			TicketCost:     1,
		})
		if err != nil {
			return cs.Send(protocol.EncodeTip(350, "Boss đang nghỉ. Đợt tiếp theo mở sau tối đa 60 giây."))
		}
		s.setHallWatcher(boundProfile, false)
		pb, ob := serializeMemberBriefs(rooms.MemberData{ProfileID: boundProfile, Profile: peer})
		cb := protocol.SerializeCharBrief(pb, ob, 299001, 0, 1, peer.GuildBuffs)
		if err := cs.Send(protocol.EncodeStartGame(handle.SceneID, uint32(modes.WorldBossMapID), 7, [][]byte{cb}, nil, 0)); err != nil {
			return err
		}
		s.broadcastFriendPresenceIfChanged(ctx, boundProfile)
		return nil

	case 304:
		if !bound {
			return errors.New("missing bound profile")
		}
		if !s.isFinalSynced(cs) {
			return nil
		}
		if s.roomHub != nil {
			if s.roomHub.IsInQueue(boundProfile) {
				return cs.Send(protocol.EncodeTip(304, "Hủy tìm rank trước khi vào phòng khác."))
			}
			if _, inRoom := s.roomHub.RoomFor(boundProfile); inRoom {
				return cs.Send(protocol.EncodeTip(304, "Hãy rời phòng hiện tại trước khi chọn chế độ khác."))
			}
		}
		if len(f.Payload) < 4 {
			return cs.Send(protocol.EncodeTip(304, "Yêu cầu vào màn PvE không hợp lệ."))
		}
		reqMapID := int(binary.LittleEndian.Uint32(f.Payload[:4]))
		s.logger.Info("C304 solo pve enter request",
			slog.Int64("profile_id", boundProfile),
			slog.Int("req_map_id", reqMapID),
			slog.String("payload_hex", fmt.Sprintf("%x", f.Payload)),
		)
		return s.enterSoloPvE(ctx, cs, boundProfile, reqMapID, f.MsgID, true)

	case 558:
		if !bound {
			return errors.New("missing bound profile")
		}
		if len(f.Payload) < 4 {
			return nil
		}
		mapID := binary.LittleEndian.Uint32(f.Payload[:4])
		if mapID == 0 {
			return nil
		}
		canonical, diff, rErr := modes.ResolvePvERequest(int(mapID))
		validCatalogPvE := false
		var mapType string
		var rowErr error
		if rErr != nil && s.catalog != nil {
			var row map[string]string
			row, rowErr = s.catalog.TableRow("MapTemplate_table.xml", map[string]string{"nMapId": strconv.Itoa(int(mapID))})
			if rowErr == nil {
				mapType = row["iMapType"]
				if mapType == "2" || mapType == "6" || mapType == "10" {
					validCatalogPvE = true
				}
			}
		}
		s.logger.Info("C558 pve record query",
			slog.Int64("profile_id", boundProfile),
			slog.Uint64("map_id", uint64(mapID)),
			slog.Int("canonical", canonical),
			slog.Int("diff", diff),
			slog.Any("resolve_err", rErr),
			slog.Bool("valid_catalog_pve", validCatalogPvE),
			slog.String("map_type", mapType),
			slog.Any("row_err", rowErr),
			slog.String("payload_hex", fmt.Sprintf("%x", f.Payload)),
		)
		if rErr != nil && !validCatalogPvE {
			return cs.Send(protocol.EncodeTip(558, "Màn PvE không hợp lệ."))
		}
		nowSec := int64(0)
		if s.clk != nil {
			nowSec = s.clk.Now().Unix()
		}
		rec, recErr := battle.GetPvERecord(ctx, s.pool, mapID, nowSec)
		if recErr != nil {
			s.logger.Warn("GetPvERecord failed", slog.Uint64("map_id", uint64(mapID)), slog.Any("err", recErr))
			rec = battle.PvERecord{MapID: mapID}
		}
		return cs.Send(battle.EncodeNotifyPvERecord(rec, battle.PvERecordNotifyNormal))

	case protocol.MsgCExchangeCrystal,
		protocol.MsgCCrystalList,
		protocol.MsgCCrystalSaveBoard,
		protocol.MsgCCrystalRenameBoard,
		protocol.MsgCCrystalSell,
		protocol.MsgCCrystalEquipBoard,
		protocol.MsgCCrystalCraft,
		protocol.MsgCCrystalQueryLimit:
		if !bound {
			return errors.New("missing bound profile")
		}
		_, inBattle := s.battleMgr.ActiveMatchForProfile(boundProfile)
		res := economy.ApplyCrystalOp(ctx, s.pool, s.catalog, s.clk, boundProfile, f.MsgID, f.Payload, inBattle, nil)
		return s.sendFrames(cs, res.Frames)

	case protocol.MsgCMailV1Request:
		if !bound {
			return errors.New("missing bound profile")
		}
		res := economy.HandleMailV1(ctx, s.pool, s.catalog, s.clk, boundProfile, f.Payload, s.isProfileRestrictedForShop(boundProfile))
		return s.sendFrames(cs, res.Frames)

	case protocol.MsgCMailSend, protocol.MsgCMailOperate, protocol.MsgCMailPickUpItem:
		if !bound {
			return errors.New("missing bound profile")
		}
		return s.handleFlashMailFrame(ctx, cs, boundProfile, f)

	case protocol.MsgCOpenFuncNotifyUI:
		if !bound {
			return errors.New("missing bound profile")
		}
		uiType, err := protocol.DecodeFuncNotifyUI(f.Payload)
		if err != nil {
			return nil
		}
		s.subscribeRouletteUI(uiType, cs)
		if uiType == protocol.FuncNotifyUIRollDragonBoat {
			if giftPool, err := economy.GetRouletteGiftPool(ctx, s.pool, economy.RouletteTypeDragonBoat); err == nil {
				_ = cs.Send(protocol.EncodeNotifyGlobalRouletteGiftNum(uint32(giftPool)))
			}
		}
		if rlteType := rouletteTypeForUI(uiType); rlteType > 0 {
			if frames, err := economy.GetRouletteLoginFrames(ctx, s.pool, boundProfile); err == nil {
				_ = s.sendFrames(cs, frames)
			}
		}
		return nil

	case protocol.MsgCCloseFuncNotifyUI:
		if !bound {
			return errors.New("missing bound profile")
		}
		uiType, err := protocol.DecodeFuncNotifyUI(f.Payload)
		if err != nil {
			return nil
		}
		s.unsubscribeRouletteUI(uiType, cs)
		return nil

	case protocol.MsgCRequestRouletteAwardList:
		if !bound {
			return errors.New("missing bound profile")
		}
		rlteType, err := protocol.DecodeRequestRouletteAwardList(f.Payload)
		if err != nil {
			return cs.Send(protocol.EncodeTip(uint32(f.MsgID), "Yêu cầu lịch sử vòng quay không hợp lệ."))
		}
		if _, frame, err := economy.GetRouletteAwardList(ctx, s.pool, int(rlteType), economy.RouletteDefaultAwardListLimit); err == nil && len(frame) > 0 {
			return cs.Send(frame)
		}
		return nil

	case protocol.MsgCRequestRoulette:
		if !bound {
			return errors.New("missing bound profile")
		}
		if !s.isFinalSynced(cs) {
			return nil
		}
		rollType, batch, err := protocol.DecodeRequestRoulette(f.Payload)
		if err != nil {
			return cs.Send(protocol.EncodeTip(uint32(f.MsgID), "Yêu cầu vòng quay không hợp lệ."))
		}
		res := economy.SpinRoulette(ctx, s.pool, s.catalog, s.clk, boundProfile, int(rollType), batch, s.isProfileRestrictedForShop(boundProfile), nil)
		if err := s.sendFrames(cs, res.Frames); err != nil {
			return err
		}
		if res.ErrorMsg == "" {
			if res.RouletteType == economy.RouletteTypeDragonBoat {
				s.broadcastRouletteFrame(protocol.FuncNotifyUIRollDragonBoat, protocol.EncodeNotifyGlobalRouletteGiftNum(uint32(res.NewGiftPool)), cs)
			}
			if len(res.RareHits) > 0 {
				if _, listFrame, err := economy.GetRouletteAwardList(ctx, s.pool, res.RouletteType, economy.RouletteDefaultAwardListLimit); err == nil && len(listFrame) > 0 {
					s.broadcastRouletteFrame(uiTypeForRoulette(res.RouletteType), listFrame, nil)
				}
			}
			if s.chatSvc != nil {
				for _, b := range res.BroadcastMessages {
					s.chatSvc.BroadcastBulletin(protocol.BulletinPosChat|protocol.BulletinPosRoll, "#FFD700", b.Message, b.PlayItemID)
				}
			}
		}
		return nil

	case protocol.MsgCQuestV1Request:
		if !bound {
			return errors.New("missing bound profile")
		}
		_, inBattle := s.battleMgr.ActiveMatchForProfile(boundProfile)
		res := quest.HandleQuestV1(ctx, s.pool, s.catalog, s.clk, boundProfile, f.Payload, inBattle)
		return s.sendFrames(cs, res.Frames)

	case protocol.MsgCCompleteQuest:
		if !bound {
			return errors.New("missing bound profile")
		}
		qid, _, err := protocol.DecodeRequestCompleteQuest(f.Payload)
		if err != nil {
			return cs.Send(protocol.EncodeTip(uint32(f.MsgID), "Yêu cầu hoàn thành nhiệm vụ không hợp lệ."))
		}
		_, inBattle := s.battleMgr.ActiveMatchForProfile(boundProfile)
		frames := quest.ClaimNativeQuest(ctx, s.pool, s.catalog, s.clk, boundProfile, int(qid), inBattle)
		if err := s.sendFrames(cs, frames); err != nil {
			return err
		}
		if qFrame, qErr := quest.NotifyQuestChangedFrame(ctx, s.pool, s.catalog, s.clk, boundProfile); qErr == nil && len(qFrame) > 0 {
			_ = cs.Send(qFrame)
		}
		return nil

	case protocol.MsgCGuildCreateTeam,
		protocol.MsgCGuildCreate,
		70,
		71,
		protocol.MsgCGuildRenameTeam,
		protocol.MsgCGuildRename,
		protocol.MsgCGuildSkillLearn,
		protocol.MsgCGuildSkillUnlockSlot,
		protocol.MsgCGuildSkillEquipSlot,
		protocol.MsgCGuildJoinByInvite,
		protocol.MsgCGuildLeave,
		protocol.MsgCGuildKick,
		protocol.MsgCGuildSetPost,
		protocol.MsgCGuildSetConfig,
		protocol.MsgCGuildApply,
		protocol.MsgCGuildQueryApply,
		protocol.MsgCGuildAcceptApply,
		protocol.MsgCGuildRejectApply,
		protocol.MsgCGuildUpgrade,
		protocol.MsgCGuildSetChannel,
		protocol.MsgCGuildSetNotice,
		protocol.MsgCGuildSetRecruit,
		protocol.MsgCGuildViewTeam,
		protocol.MsgCGuildDisbandTeam,
		protocol.MsgCGuildQuerySnapshot,
		protocol.MsgCGuildView,
		protocol.MsgCGuildMoveMember,
		protocol.MsgCGuildInviteTeam,
		protocol.MsgCGuildAcceptTeamInvite,
		671,
		protocol.MsgCGuildResearchSkill,
		673, 674, 675, 676,
		protocol.MsgCGuildInvite:
		if !bound {
			return errors.New("missing bound profile")
		}
		return s.handleGuildFrame(ctx, cs, boundProfile, f)

	case protocol.MsgCRequestCharState,
		protocol.MsgCRequestQuickAddFriend,
		protocol.MsgCRequestAddFriend,
		protocol.MsgCApproveFriendApply,
		protocol.MsgCApproveAllFriendApply,
		protocol.MsgCIgnoreFriendApply,
		protocol.MsgCIgnoreAllFriendApply,
		protocol.MsgCRequestFriendApplyList,
		protocol.MsgCRequestRefreshFriendData,
		protocol.MsgCDeleteSocialRelation,
		protocol.MsgCRelationAdd,
		protocol.MsgCRelationDelete:
		if !bound {
			return errors.New("missing bound profile")
		}
		return s.handleFriendFrame(ctx, cs, boundProfile, f)

	case protocol.MsgCStageReapReward:
		if !bound {
			return errors.New("missing bound profile")
		}
		if !s.isFinalSynced(cs) {
			return nil
		}
		frames := economy.ClaimVIPStageReward(ctx, s.pool, s.catalog, s.clk, boundProfile, f.Payload, s.isProfileRestrictedForShop(boundProfile))
		return s.sendFrames(cs, frames)

	case protocol.MsgCRequestPickCashback:
		if !bound {
			return errors.New("missing bound profile")
		}
		if !s.isFinalSynced(cs) {
			return nil
		}
		frames := economy.ClaimCashback(ctx, s.pool, s.catalog, s.clk, boundProfile, s.isProfileRestrictedForShop(boundProfile))
		return s.sendFrames(cs, frames)

	case protocol.MsgCDrawGoldenPool:
		if !bound {
			return errors.New("missing bound profile")
		}
		if !s.isFinalSynced(cs) {
			return nil
		}
		frames := economy.DrawGoldenPool(ctx, s.pool, s.catalog, s.clk, boundProfile, s.isProfileRestrictedForShop(boundProfile))
		return s.sendFrames(cs, frames)

	case protocol.MsgCSuperVipChargeInfo:
		if !bound {
			return errors.New("missing bound profile")
		}
		return cs.Send(protocol.EncodeSuperVipChargeInfoEmpty())

	case protocol.MsgCDrawSuperVipChargeBack, protocol.MsgCVipDoubleAward:
		return nil

	case protocol.MsgCDrawGift:
		if !bound {
			return errors.New("missing bound profile")
		}
		giftType, _, err := protocol.DecodeDrawGift(f.Payload)
		if err != nil {
			return nil
		}
		return cs.Send(protocol.EncodeDrawGiftResult(giftType, 8, "Chưa có phần thưởng này."))

	case 781:
		// Client polls MSG_REQUEST_DRAW_ONLINE_PEAK_AWARD every 1s; silence until implemented.
		return nil

	default:
		if s.logger != nil {
			s.logger.Debug("unhandled GATE frame",
				slog.Int64("profile_id", boundProfile),
				slog.Uint64("msg_id", uint64(f.MsgID)),
				slog.Int("payload_len", len(f.Payload)),
			)
		}
		return nil
	}
}

func (s *Service) handleCHAT(
	ctx context.Context,
	cs *session.ClientSession,
	username string,
	boundProfile int64,
	bound bool,
	f protocol.Frame,
) error {
	switch f.MsgID {
	case protocol.MsgCBind:
		r := protocol.NewReader(f.Payload)
		gameToken, err := r.ReadU32()
		if err != nil {
			return err
		}
		ident32, err := r.ReadU32()
		if err != nil {
			return err
		}
		gt, ok := s.cache.GetGameToken(gameToken, s.clk.Now())
		if !ok || gt.ProfileID != int64(ident32) || gt.Username != username {
			_ = cs.Send(protocol.EncodeChatErrorInfo(protocol.ChatErrAuthInvalidKey, ""))
			return &wsbridge.GuardError{
				Code:    websocket.StatusPolicyViolation,
				Message: "Phiên game không hợp lệ. Hãy đăng nhập lại.",
			}
		}
		s.chatSvc.RegisterSession(int64(ident32), cs)
		batch := append([]byte(nil), protocol.EncodeChatConnected()...)
		if s.friendSvc != nil {
			if frames, fErr := s.friendSvc.InitChatFrames(ctx, int64(ident32)); fErr == nil {
				for _, fr := range frames {
					batch = append(batch, fr...)
				}
			}
		}
		return cs.Send(batch)
	case protocol.MsgCChatHeartbeat:
		return nil
	case protocol.MsgCChatMessage:
		if !bound {
			return errors.New("missing bound profile")
		}
		if msg, dErr := protocol.DecodeChatMessage(f.Payload); dErr == nil {
			if s.handleFriendChatCommand(ctx, boundProfile, msg.Contents.Content) {
				return nil
			}
		}
		return s.chatSvc.HandleMessage(ctx, boundProfile, f.Payload)
	default:
		return nil
	}
}

func (s *Service) setConnToken(cs *session.ClientSession, tok uint32) {
	s.connMu.Lock()
	s.connTokens[cs] = tok
	s.connMu.Unlock()
}

func (s *Service) getConnToken(cs *session.ClientSession) uint32 {
	s.connMu.Lock()
	tok := s.connTokens[cs]
	s.connMu.Unlock()
	return tok
}

func (s *Service) clearConnToken(cs *session.ClientSession) {
	s.connMu.Lock()
	delete(s.connTokens, cs)
	delete(s.finalSyncs, cs)
	delete(s.loginSnaps, cs)
	delete(s.shopSessions, cs)
	delete(s.roomsV1Subs, cs)
	s.connMu.Unlock()
	s.removeRouletteSubscriber(cs)
}

func rouletteTypeForUI(uiType uint32) int {
	switch uiType {
	case protocol.FuncNotifyUIRollDragonBoat:
		return economy.RouletteTypeDragonBoat
	default:
		return 0
	}
}

func uiTypeForRoulette(rlteType int) uint32 {
	switch rlteType {
	case economy.RouletteTypeDragonBoat:
		return protocol.FuncNotifyUIRollDragonBoat
	default:
		return 0
	}
}

func (s *Service) subscribeRouletteUI(uiType uint32, cs *session.ClientSession) {
	if cs == nil || uiType == 0 {
		return
	}
	s.rouletteSubsMu.Lock()
	if s.rouletteSubs[uiType] == nil {
		s.rouletteSubs[uiType] = make(map[*session.ClientSession]struct{})
	}
	s.rouletteSubs[uiType][cs] = struct{}{}
	s.rouletteSubsMu.Unlock()
}

func (s *Service) unsubscribeRouletteUI(uiType uint32, cs *session.ClientSession) {
	if cs == nil {
		return
	}
	s.rouletteSubsMu.Lock()
	if subs := s.rouletteSubs[uiType]; subs != nil {
		delete(subs, cs)
	}
	s.rouletteSubsMu.Unlock()
}

func (s *Service) removeRouletteSubscriber(cs *session.ClientSession) {
	if cs == nil {
		return
	}
	s.rouletteSubsMu.Lock()
	for _, subs := range s.rouletteSubs {
		delete(subs, cs)
	}
	s.rouletteSubsMu.Unlock()
}

func (s *Service) broadcastRouletteFrame(uiType uint32, frame []byte, exclude *session.ClientSession) {
	if uiType == 0 || len(frame) == 0 {
		return
	}
	s.rouletteSubsMu.RLock()
	subs := s.rouletteSubs[uiType]
	targets := make([]*session.ClientSession, 0, len(subs))
	for cs := range subs {
		if cs == exclude {
			continue
		}
		targets = append(targets, cs)
	}
	s.rouletteSubsMu.RUnlock()
	for _, cs := range targets {
		_ = cs.Send(frame)
	}
}

func cloneSnapshotForHandshake(snap LobbySnapshot) LobbySnapshot {
	out := snap
	out.C72ExtraFrames = nil
	return out
}

func needsLoginSkinCleanup(snap LobbySnapshot, nowUnix int64) bool {
	for _, it := range snap.Items[6] {
		if it.Count > 0 && it.LifeTime > 0 && int64(it.LifeTime) <= nowUnix {
			return true
		}
	}
	for _, tk := range snap.Tanks {
		if economy.IsSkinBlocked(int(tk.TankID), int(tk.ExternalID)) {
			return true
		}
	}
	return false
}

func (s *Service) putLoginSnapshot(cs *session.ClientSession, profileID int64, snap LobbySnapshot) {
	if cs == nil || profileID <= 0 {
		return
	}
	now := s.clk.Now()
	s.connMu.Lock()
	s.loginSnaps[cs] = loginSnapEntry{
		profileID: profileID,
		snap:      cloneSnapshotForHandshake(snap),
		expiresAt: now.Add(loginSnapTTL),
	}
	s.connMu.Unlock()
}

func (s *Service) getLoginSnapshot(cs *session.ClientSession, profileID int64) (LobbySnapshot, bool) {
	if cs == nil || profileID <= 0 {
		return LobbySnapshot{}, false
	}
	now := s.clk.Now()
	s.connMu.Lock()
	defer s.connMu.Unlock()
	entry, ok := s.loginSnaps[cs]
	if !ok || entry.profileID != profileID || !now.Before(entry.expiresAt) {
		delete(s.loginSnaps, cs)
		return LobbySnapshot{}, false
	}
	return cloneSnapshotForHandshake(entry.snap), true
}

func (s *Service) takeLoginSnapshot(cs *session.ClientSession, profileID int64) (LobbySnapshot, bool) {
	if cs == nil || profileID <= 0 {
		return LobbySnapshot{}, false
	}
	now := s.clk.Now()
	s.connMu.Lock()
	defer s.connMu.Unlock()
	entry, ok := s.loginSnaps[cs]
	delete(s.loginSnaps, cs)
	if !ok || entry.profileID != profileID || !now.Before(entry.expiresAt) {
		return LobbySnapshot{}, false
	}
	return cloneSnapshotForHandshake(entry.snap), true
}

func (s *Service) clearLoginSnapshot(cs *session.ClientSession) {
	if cs == nil {
		return
	}
	s.connMu.Lock()
	delete(s.loginSnaps, cs)
	s.connMu.Unlock()
}

func (s *Service) markRoomsV1Subscribed(cs *session.ClientSession) {
	if cs == nil {
		return
	}
	s.connMu.Lock()
	s.roomsV1Subs[cs] = true
	s.connMu.Unlock()
}

func (s *Service) isRoomsV1Subscribed(cs *session.ClientSession) bool {
	if cs == nil {
		return false
	}
	s.connMu.Lock()
	ok := s.roomsV1Subs[cs]
	s.connMu.Unlock()
	return ok
}

func (s *Service) setFinalSynced(cs *session.ClientSession) {
	s.connMu.Lock()
	s.finalSyncs[cs] = true
	s.connMu.Unlock()
}

func (s *Service) isFinalSynced(cs *session.ClientSession) bool {
	s.connMu.Lock()
	ok := s.finalSyncs[cs]
	s.connMu.Unlock()
	return ok
}

func (s *Service) getOrCreateShopSession(cs *session.ClientSession) *economy.ShopSession {
	s.connMu.Lock()
	defer s.connMu.Unlock()
	sess, ok := s.shopSessions[cs]
	if !ok {
		sess = economy.NewShopSession()
		s.shopSessions[cs] = sess
	}
	return sess
}

func (s *Service) isProfileRestrictedForShop(profileID int64) bool {
	if s.battleMgr != nil {
		if _, active := s.battleMgr.ActiveMatchForProfile(profileID); active {
			return true
		}
	}
	if s.roomHub != nil {
		if _, inRoom := s.roomHub.RoomFor(profileID); inRoom {
			return true
		}
	}
	return false
}

func (s *Service) isProfileRestrictedForEconomy(profileID int64) bool {
	if s.battleMgr != nil {
		if _, active := s.battleMgr.ActiveMatchForProfile(profileID); active {
			return true
		}
	}
	if s.roomHub != nil {
		if rd, inRoom := s.roomHub.RoomFor(profileID); inRoom && rd.View.Phase != rooms.PhaseWaiting {
			return true
		}
	}
	return false
}

func (s *Service) sendFrames(cs *session.ClientSession, frames [][]byte) error {
	for _, raw := range frames {
		if err := cs.Send(raw); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) loadSnapshot(ctx context.Context, profileID int64) (LobbySnapshot, error) {
	if s.pool == nil {
		return LobbySnapshot{}, errors.New("load snapshot: nil pool")
	}
	nowUnix := s.clk.Now().Unix()

	var batch pgx.Batch
	qQueue := sqlcdb.New(&batchQueueDBTX{batch: &batch})
	_, _ = qQueue.GetProfileByID(ctx, profileID)
	_, _ = qQueue.ListGarageTanksByProfile(ctx, profileID)
	_, _ = qQueue.ListInventoryItemsByProfile(ctx, profileID)
	_, _ = qQueue.ListProfileSettingsByProfile(ctx, profileID)
	_, _ = qQueue.GetPvEStamina(ctx, profileID)
	_, _ = qQueue.GetPvEProgress(ctx, profileID)
	const snapshotRankRatingSQL = `SELECT rating FROM rank_entries
WHERE season_id = GREATEST($1::integer, COALESCE((SELECT MAX(season_id) FROM rank_seasons), 0))
  AND entry_key = $2`
	batch.Queue(snapshotRankRatingSQL, ranked.SeasonNumber(nowUnix), fmt.Sprintf("human:%d", profileID))

	br := s.pool.SendBatch(ctx, &batch)
	qReplay := sqlcdb.New(&batchReplayDBTX{br: br})
	profile, profErr := qReplay.GetProfileByID(ctx, profileID)
	tanks, tanksErr := qReplay.ListGarageTanksByProfile(ctx, profileID)
	rawItems, itemsErr := qReplay.ListInventoryItemsByProfile(ctx, profileID)
	rawSettings, settingsErr := qReplay.ListProfileSettingsByProfile(ctx, profileID)
	stam, stamErr := qReplay.GetPvEStamina(ctx, profileID)
	pveRow, pveErr := qReplay.GetPvEProgress(ctx, profileID)
	var rankRating int32
	rankErr := br.QueryRow().Scan(&rankRating)
	_ = br.Close()

	if profErr != nil {
		return LobbySnapshot{}, profErr
	}
	if tanksErr != nil {
		return LobbySnapshot{}, tanksErr
	}
	if itemsErr != nil {
		return LobbySnapshot{}, itemsErr
	}
	if settingsErr != nil {
		return LobbySnapshot{}, settingsErr
	}

	if s.catalog != nil {
		if economy.NeedsDailyVIPSync(s.catalog, s.clk, profile) {
			if synced, sErr := economy.SyncProfileVIPState(ctx, s.pool, s.catalog, s.clk, profileID); sErr == nil {
				profile = synced
				if refreshedStam, stErr := sqlcdb.New(s.pool).GetPvEStamina(ctx, profileID); stErr == nil {
					stam = refreshedStam
					stamErr = nil
				}
			} else {
				effectiveVIP := vip.EffectiveLevel(profile.VipExpiresAt, 0, profile.VipPoints, nowUnix, s.catalog.VIPTiers())
				if effectiveVIP != profile.VipLevel {
					profile.VipLevel = effectiveVIP
				}
			}
		} else {
			effectiveVIP := vip.EffectiveLevel(profile.VipExpiresAt, 0, profile.VipPoints, nowUnix, s.catalog.VIPTiers())
			if effectiveVIP != profile.VipLevel {
				profile.VipLevel = effectiveVIP
			}
		}
	}

	items := make(map[uint32][]protocol.InventoryItem)
	for _, it := range rawItems {
		cont := uint32(it.Container)
		items[cont] = append(items[cont], protocol.InventoryItem{
			UUID:       it.Uuid,
			TemplateID: uint32(it.TemplateID),
			LifeTime:   uint32(it.LifeTime),
			ExtFlag:    uint32(it.ExtFlag),
			Count:      it.Count,
			Level:      uint8(it.Level),
			UpLevel:    uint8(it.UpLevel),
			Exp:        it.Exp,
			Rank:       uint8(it.Rank),
			UpCost:     it.UpCost,
			RankCost:   it.RankCost,
			CreateTime: uint32(it.CreateTime),
			SlotNo:     it.SlotNo,
		})
	}
	settings := make(map[int32]string, len(rawSettings))
	for _, st := range rawSettings {
		settings[st.SettingKey] = st.Value
	}

	elo := ranked.InitialRating
	if rankErr == nil && int(rankRating) >= ranked.InitialRating {
		elo = int(rankRating)
	}
	eloSection := ranked.SectionForRating(elo).ID

	var staminaPtr *sqlcdb.PveStamina
	if stamErr == nil {
		staminaPtr = &stam
	}
	var pvePtr *modes.PvEProgress
	if pveErr == nil {
		prog := decodePvEProgressRow(pveRow)
		pvePtr = &prog
	}
	_, teamLevel, teamPvEOpen, _ := economy.LoadProfileTeamPvEStatus(ctx, s.pool, s.catalog, s.clk, profileID)
	return LobbySnapshot{
		Profile:      profile,
		Tanks:        tanks,
		Items:        items,
		Settings:     settings,
		Stamina:      staminaPtr,
		PvEProgress:  pvePtr,
		TeamPvEOpen:  teamPvEOpen,
		TeamLevel:    teamLevel,
		MilitaryStar: uint32(economy.CountMilitaryStars(tanks)),
		ELO:          elo,
		ELOSection:   eloSection,
		QueryURL:     s.queryURL,
		NowUnix:      nowUnix,
	}, nil
}

func decodePvEProgressRow(pveRow sqlcdb.PveProgress) modes.PvEProgress {
	prog := modes.PvEProgress{
		Clears:           int(pveRow.Clears),
		BestGrade:        int(pveRow.BestGrade),
		SecondPetEarned:  pveRow.SecondPetEarned,
		SecondPetPending: pveRow.SecondPetPending,
		PendingV3:        int(pveRow.PendingV3),
		LastRun:          pveRow.LastRun,
		Maps:             make(map[int]modes.PvEMapProgress),
		HardMaps:         make(map[int]modes.PvEMapProgress),
	}
	_ = json.Unmarshal([]byte(pveRow.MapsJson), &prog.Maps)
	_ = json.Unmarshal([]byte(pveRow.HardMapsJson), &prog.HardMaps)
	return prog
}

func (s *Service) cityUpdateFrameForProfile(ctx context.Context, profileID int64, teamOpen bool, teamLevel int) []byte {
	var prog modes.PvEProgress
	if s.pool != nil {
		if row, err := sqlcdb.New(s.pool).GetPvEProgress(ctx, profileID); err == nil {
			prog = decodePvEProgressRow(row)
		}
	}
	id1304, b1304 := modes.CityUpdatePacketWithTeamPvE(prog, teamOpen, teamLevel)
	return protocol.EncodeFrame(id1304, b1304)
}

func validateEnterWorld(payload []byte, profile sqlcdb.Profile) error {
	r := protocol.NewReader(payload)
	charUUID, err := r.ReadPString()
	if err != nil {
		return err
	}
	if _, err := r.ReadPString(); err != nil {
		return err
	}
	acctID, err := r.ReadU32()
	if err != nil {
		return err
	}
	if _, err := r.ReadPString(); err != nil { // enterKey
		return err
	}
	if _, err := r.ReadI16(); err != nil { // isFirstLogin
		return err
	}
	if charUUID != profile.CharUuid || (acctID != 0 && int64(acctID) != profile.ProfileID) {
		return errors.New("nhân vật không thuộc phiên đăng nhập")
	}
	return nil
}

func (s *Service) onlineProfileSet() map[int64]bool {
	s.connMu.Lock()
	out := make(map[int64]bool, len(s.peerSessions))
	for pid := range s.peerSessions {
		out[pid] = true
	}
	s.connMu.Unlock()
	if s.chatSvc != nil {
		for _, pid := range s.chatSvc.OnlineProfileIDs() {
			out[pid] = true
		}
	}
	return out
}

func (s *Service) handleFlashMailFrame(ctx context.Context, cs *session.ClientSession, profileID int64, f protocol.Frame) error {
	restricted := s.isProfileRestrictedForShop(profileID)
	var res economy.FlashMailResult
	switch f.MsgID {
	case protocol.MsgCMailSend:
		res = economy.HandleFlashMailSend(ctx, s.pool, s.catalog, s.clk, profileID, f.Payload, restricted)
	case protocol.MsgCMailOperate:
		res = economy.HandleFlashMailOperate(ctx, s.pool, s.catalog, s.clk, profileID, f.Payload, restricted)
	case protocol.MsgCMailPickUpItem:
		res = economy.HandleFlashMailPickUpItem(ctx, s.pool, s.catalog, s.clk, profileID, f.Payload, restricted)
	}
	if err := s.sendFrames(cs, res.Frames); err != nil {
		return err
	}
	if res.NotifyProfileID > 0 && len(res.NotifyFrames) > 0 {
		s.connMu.Lock()
		peerCS := s.peerSessions[res.NotifyProfileID]
		s.connMu.Unlock()
		if peerCS != nil && peerCS != cs {
			_ = s.sendFrames(peerCS, res.NotifyFrames)
		}
	}
	return nil
}

func (s *Service) handleGuildFrame(ctx context.Context, cs *session.ClientSession, profileID int64, f protocol.Frame) error {
	_, inBattle := s.battleMgr.ActiveMatchForProfile(profileID)
	res := economy.ApplyGuildOp(ctx, s.pool, s.catalog, s.clk, profileID, f.MsgID, f.Payload, inBattle, s.onlineProfileSet())
	if len(res.TeamPvEUpdates) > 0 {
		for _, upd := range res.TeamPvEUpdates {
			for _, pid := range upd.MemberIDs {
				frame := s.cityUpdateFrameForProfile(ctx, pid, upd.Open, upd.Level)
				if pid == profileID {
					res.CallerFrames = append(res.CallerFrames, frame)
				} else {
					if res.Events == nil {
						res.Events = make(map[int64][][]byte)
					}
					res.Events[pid] = append(res.Events[pid], frame)
				}
			}
		}
	}
	if err := s.sendFrames(cs, res.CallerFrames); err != nil {
		return err
	}
	if len(res.Events) > 0 {
		uids := make([]int64, 0, len(res.Events))
		for uid := range res.Events {
			if uid != profileID {
				uids = append(uids, uid)
			}
		}
		slices.Sort(uids)

		s.connMu.Lock()
		targets := make([]struct {
			uid  int64
			conn *session.ClientSession
		}, 0, len(uids))
		for _, uid := range uids {
			if peerCS := s.peerSessions[uid]; peerCS != nil && peerCS != cs {
				targets = append(targets, struct {
					uid  int64
					conn *session.ClientSession
				}{uid: uid, conn: peerCS})
			}
		}
		s.connMu.Unlock()
		for _, target := range targets {
			_ = s.sendFrames(target.conn, res.Events[target.uid])
		}
	}
	if res.ErrorMsg == "" {
		s.notifyRoomProfileChanged(ctx, cs, profileID, true)
	}
	return nil
}

const renameCardTemplateID = 2600002

func (s *Service) handleCharacterRename(ctx context.Context, cs *session.ClientSession, profileID int64, payload []byte) error {
	// 1. Validate payload length and header
	if len(payload) < 6 {
		return cs.Send(protocol.EncodeTip(75, "Yêu cầu đổi tên không hợp lệ."))
	}
	size := binary.LittleEndian.Uint16(payload[:2])
	if size < 1 || size > 96 || len(payload) < 6+int(size) {
		return cs.Send(protocol.EncodeTip(75, "Tên nhân vật không hợp lệ."))
	}

	nameBytes := payload[2 : 2+size]
	if !utf8.Valid(nameBytes) {
		return cs.Send(protocol.EncodeTip(75, "Tên nhân vật không hợp lệ."))
	}
	rawName := string(nameBytes)
	name := strings.TrimSpace(norm.NFC.String(rawName))
	if name == "" {
		return cs.Send(protocol.EncodeTip(75, "Tên nhân vật không hợp lệ."))
	}

	sex := int32(binary.LittleEndian.Uint32(payload[2+size : 6+size]))
	if sex != 0 {
		return cs.Send(protocol.EncodeTip(75, "Yêu cầu đổi tên không hợp lệ."))
	}

	end := 6 + int(size)
	leftover := len(payload) - end
	expectedPad := (8 - ((6 + end) % 8)) % 8
	if (leftover != 0 && leftover != expectedPad) || !allZeroBytes(payload[end:]) {
		return cs.Send(protocol.EncodeTip(75, "Yêu cầu đổi tên không hợp lệ."))
	}

	runeCount := utf8.RuneCountInString(name)
	if runeCount < 1 || runeCount > 12 {
		return cs.Send(protocol.EncodeTip(75, "Tên cần từ 1–12 ký tự, không chứa ký tự điều khiển hoặc < > &."))
	}
	for _, r := range name {
		if unicode.Is(unicode.C, r) || r == '<' || r == '>' || r == '&' {
			return cs.Send(protocol.EncodeTip(75, "Tên cần từ 1–12 ký tự, không chứa ký tự điều khiển hoặc < > &."))
		}
	}

	// 2. Battle and room phase checks
	if s.battleMgr != nil {
		if _, inBattle := s.battleMgr.ActiveMatchForProfile(profileID); inBattle {
			return cs.Send(protocol.EncodeTip(75, "Hãy về sảnh để đổi tên nhân vật."))
		}
	}
	if s.roomHub != nil {
		if rd, inRoom := s.roomHub.RoomFor(profileID); inRoom {
			if rd.View.Phase == rooms.PhaseSelecting || rd.View.Phase == rooms.PhaseLoading || rd.View.Phase == rooms.PhaseBattle {
				return cs.Send(protocol.EncodeTip(75, "Hãy về sảnh để đổi tên nhân vật."))
			}
		}
	}

	// 3. Current name check (retry without consuming card)
	snap, err := s.loadSnapshot(ctx, profileID)
	if err != nil {
		return err
	}
	if snap.Profile.Name == name {
		frame1016, err := BuildS1016Frame(s.catalog, snap)
		if err != nil {
			return err
		}
		return cs.Send(frame1016)
	}

	// 4. Database transaction: uniqueness check, card spend, update name
	foundCard := false
	sameNameInTx := false
	var cardItem sqlcdb.InventoryItem
	err = pgstore.WithTx(ctx, s.pool, func(txCtx context.Context, q *sqlcdb.Queries) error {
		lockedProf, err := q.GetProfileForUpdate(txCtx, profileID)
		if err != nil {
			return err
		}
		if lockedProf.Name == name {
			sameNameInTx = true
			return nil
		}
		exists, err := q.CheckProfileNameExists(txCtx, sqlcdb.CheckProfileNameExistsParams{
			ProfileID: profileID,
			Lower:     name,
		})
		if err != nil {
			return err
		}
		if exists {
			return errors.New("Tên này đã có nhân vật khác sử dụng.")
		}

		items, err := q.ListInventoryItemsByProfileAndContainer(txCtx, sqlcdb.ListInventoryItemsByProfileAndContainerParams{
			ProfileID: profileID,
			Container: 2,
		})
		if err != nil {
			return err
		}
		for _, it := range items {
			if it.TemplateID == renameCardTemplateID && it.LifeTime == 0 && it.Count > 0 {
				cardItem = it
				foundCard = true
				break
			}
		}
		if !foundCard {
			return errors.New("Cần 1 Thẻ Đổi Tên để đổi tên nhân vật.")
		}

		if cardItem.Count <= 1 {
			if err := q.DeleteInventoryItem(txCtx, sqlcdb.DeleteInventoryItemParams{
				ProfileID: profileID,
				Container: 2,
				Uuid:      cardItem.Uuid,
			}); err != nil {
				return err
			}
		} else {
			if err := q.UpdateInventoryItemCountAndFlags(txCtx, sqlcdb.UpdateInventoryItemCountAndFlagsParams{
				ProfileID: profileID,
				Container: 2,
				Uuid:      cardItem.Uuid,
				Count:     cardItem.Count - 1,
				ExtFlag:   cardItem.ExtFlag,
			}); err != nil {
				return err
			}
		}

		return q.UpdateProfileName(txCtx, sqlcdb.UpdateProfileNameParams{
			ProfileID: profileID,
			Name:      name,
		})
	})

	if err != nil {
		return cs.Send(protocol.EncodeTip(75, err.Error()))
	}
	s.clearLoginSnapshot(cs)
	if !sameNameInTx {
		if s.chatSvc != nil {
			s.chatSvc.InvalidateProfile(profileID)
		}
		s.broadcastFriendPresence(ctx, profileID)
	}
	if sameNameInTx {
		updatedSnap, err := s.loadSnapshot(ctx, profileID)
		if err != nil {
			return err
		}
		frame1016, err := BuildS1016Frame(s.catalog, updatedSnap)
		if err != nil {
			return err
		}
		return cs.Send(frame1016)
	}

	// 5. Reload snapshot to build reply frames
	updatedSnap, err := s.loadSnapshot(ctx, profileID)
	if err != nil {
		return err
	}

	frame1100 := protocol.EncodeFrame(protocol.MsgSInventoryList, protocol.EncodeInventoryList(2, updatedSnap.Items[2], 1))
	frame1016, err := BuildS1016Frame(s.catalog, updatedSnap)
	if err != nil {
		return err
	}

	if err := s.sendFrames(cs, [][]byte{frame1100, frame1016}); err != nil {
		return err
	}

	// 6. Update peer in room hub if active
	if s.roomHub != nil {
		s.connMu.Lock()
		gen := s.peerGens[profileID]
		s.connMu.Unlock()
		if gen != "" {
			prof := s.buildPeerProfile(ctx, profileID, updatedSnap)
			_ = s.roomHub.UpdatePeer(profileID, gen, prof)
			if rd, inRoom := s.roomHub.RoomFor(profileID); inRoom && rd.View.Phase == rooms.PhaseWaiting {
				_, _ = s.roomHub.UpdateWaitingPlayer(profileID, gen, prof)
			}
			s.flushRoomEvents(0)
		}
	}

	return nil
}

func (s *Service) enterSoloPvE(ctx context.Context, cs *session.ClientSession, boundProfile int64, reqMapID int, reqMsgID uint16, startNow bool) error {
	canonical, diff, err := modes.ResolvePvERequest(reqMapID)
	if err != nil {
		return cs.Send(protocol.EncodeTip(uint32(reqMsgID), err.Error()))
	}
	if _, err := modes.ProfileForRoom(s.catalog, canonical, diff, reqMapID, nil); err != nil {
		return cs.Send(protocol.EncodeTip(uint32(reqMsgID), err.Error()))
	}
	if matchID, inBattle := s.battleMgr.ActiveMatchForProfile(boundProfile); inBattle {
		if s.battleMgr.IsMatchFinishedForProfile(boundProfile) {
			_, _ = s.battleMgr.LeaveMatch(boundProfile, false)
		} else {
			s.logger.Warn("enterSoloPvE blocked by active battle",
				slog.Int64("profile_id", boundProfile),
				slog.String("match_id", matchID),
				slog.Int("req_map_id", reqMapID),
			)
			return nil
		}
	}
	snap, err := s.loadSnapshot(ctx, boundProfile)
	if err != nil {
		return err
	}
	tankID := 10000001
	tankLvl := uint8(1)
	tankStrength := 0
	tankExt := 0
	haloID := int(snap.Profile.HaloID)
	skinFrameType := int(snap.Profile.SkinFrameType)
	for _, tk := range snap.Tanks {
		if tk.Uuid == snap.Profile.SelectedTankUuid {
			tankID = int(tk.TankID)
			tankLvl = uint8(tk.Level)
			tankStrength = int(tk.StthLevel)
			tankExt = int(tk.ExternalID)
			haloID = int(tk.HaloID)
			skinFrameType = int(tk.SkinFrameType)
			break
		}
	}
	tankExt = s.effectiveTankExternal(tankID, int(tankLvl), tankExt)
	peer := s.buildPeerProfile(ctx, boundProfile, snap)
	peer.TankID = tankID
	peer.TankLevel = int(tankLvl)
	peer.TankStrength = tankStrength
	peer.ExternalID = tankExt
	peer.HaloID = haloID
	peer.SkinFrameType = skinFrameType
	guildBuild := s.buildGuildBuild(peer.CommandSkill, peer.GuildBuffs)
	playerLoadout := s.buildPlayerLoadout(ctx, boundProfile, snap.Profile.SelectedTankUuid, tankID, int(snap.MilitaryStar))
	pb, ob := serializeMemberBriefs(rooms.MemberData{ProfileID: boundProfile, Profile: peer})
	cb := protocol.SerializeCharBrief(pb, ob, 299001, 0, 1, peer.GuildBuffs)
	rcb := protocol.SerializeRoomCharBrief(cb, 0, 0)
	enterPkt := protocol.EncodeEnterRoomOK(protocol.EnterRoomOKParams{
		RoomID:     1001,
		CreateID:   uint32(snap.Profile.ProfileID),
		MaxNum:     1,
		MinNum:     1,
		ObNum:      0,
		Name:       fmt.Sprintf("PvE %d", canonical),
		RoomType:   4,
		Mode:       1,
		RoomConfig: protocol.SerializeRoomConfig(uint32(reqMapID), 0, 0, 0, 0),
		CharVec:    [][]byte{rcb},
	})
	if !startNow {
		s.clearPostBattleScene(boundProfile)
		s.setSoloPvERoom(boundProfile, reqMapID)
		s.setHallWatcher(boundProfile, false)
		if err := cs.Send(enterPkt); err != nil {
			return err
		}
		s.broadcastFriendPresenceIfChanged(ctx, boundProfile)
		return nil
	}
	s.clearPostBattleScene(boundProfile)
	s.setSoloPvERoom(boundProfile, reqMapID)
	s.setHallWatcher(boundProfile, false)
	matchID := fmt.Sprintf("pve-%d-%d-%d", boundProfile, canonical, s.clk.NowMillis())
	handle, _, err := s.battleMgr.StartPvEMatch(ctx, battle.PvEMatchRequest{
		MatchID:        matchID,
		ProfileID:      boundProfile,
		UUID:           snap.Profile.CharUuid,
		PlayerName:     snap.Profile.Name,
		RequestedMapID: reqMapID,
		PlayerTankID:   tankID,
		PlayerTankExt:  tankExt,
		PlayerLevel:    int(tankLvl),
		PlayerStrength: tankStrength,
		PlayerLoadout:  playerLoadout,
		PlayerGuild:    guildBuild,
	})
	if err != nil {
		msg := err.Error()
		if strings.Contains(msg, "is locked") {
			if diff != 0 {
				msg = "Hãy hoàn thành bản thường của màn này để mở bản khó."
			} else {
				msg = "Hãy hoàn thành màn trước để mở màn này."
			}
		}
		return cs.Send(protocol.EncodeTip(uint32(reqMsgID), msg))
	}
	startPkt := protocol.EncodeStartGame(handle.SceneID, uint32(canonical), 4, [][]byte{cb}, nil, 0)
	if err := s.sendFrames(cs, [][]byte{enterPkt, startPkt}); err != nil {
		return err
	}
	s.broadcastFriendPresenceIfChanged(ctx, boundProfile)
	return nil
}

func (s *Service) questChangedBytes(ctx context.Context, profileID int64) []byte {
	if s.pool == nil || s.catalog == nil || profileID <= 0 {
		return nil
	}
	var out []byte
	if frame, err := quest.NotifyQuestChangedFrame(ctx, s.pool, s.catalog, s.clk, profileID); err == nil && len(frame) > 0 {
		out = append(out, frame...)
	}
	if nFrame, err := quest.BuildNativeQuestListFrame(ctx, s.pool, s.catalog, s.clk, profileID); err == nil && len(nFrame) > 0 {
		out = append(out, nFrame...)
	}
	return out
}

func (s *Service) pushQuestChanged(ctx context.Context, cs *session.ClientSession, profileID int64) {
	if cs == nil {
		return
	}
	if data := s.questChangedBytes(ctx, profileID); len(data) > 0 {
		_ = cs.Send(data)
	}
}

func (s *Service) setSoloPvERoom(profileID int64, mapID int) {
	s.connMu.Lock()
	if s.soloPvERooms == nil {
		s.soloPvERooms = make(map[int64]int)
	}
	s.soloPvERooms[profileID] = mapID
	s.connMu.Unlock()
	s.syncHallIdleState(profileID)
}

func (s *Service) getSoloPvERoom(profileID int64) (int, bool) {
	s.connMu.Lock()
	defer s.connMu.Unlock()
	if s.soloPvERooms == nil {
		return 0, false
	}
	m, ok := s.soloPvERooms[profileID]
	return m, ok
}

func (s *Service) clearSoloPvERoom(profileID int64) {
	s.connMu.Lock()
	if s.soloPvERooms != nil {
		delete(s.soloPvERooms, profileID)
	}
	s.connMu.Unlock()
	s.syncHallIdleState(profileID)
}

type roomChatDirectory struct {
	svc *Service
	hub *rooms.Hub
}

func (d *roomChatDirectory) ChatRecipients(profileID int64, sameCampOnly bool) ([]int64, bool) {
	if d.hub != nil {
		if ids, ok := d.hub.ChatRecipients(profileID, sameCampOnly); ok {
			return ids, true
		}
	}
	if d.svc != nil {
		if _, ok := d.svc.getSoloPvERoom(profileID); ok {
			return []int64{profileID}, true
		}
	}
	return nil, false
}

func (s *Service) handleSoloPvERoomMap(_ context.Context, cs *session.ClientSession, profileID int64, curMapID int, payload []byte, _ uint16) error {
	mapID := curMapID
	if len(payload) >= 4 {
		if req := int(binary.LittleEndian.Uint32(payload[:4])); req >= 200 {
			mapID = req
			s.setSoloPvERoom(profileID, mapID)
		}
	}
	return cs.Send(protocol.EncodeRoomMap(uint32(mapID)))
}
