package lobby

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/bangbang/server-go/internal/app/auth"
	"github.com/bangbang/server-go/internal/app/battle"
	"github.com/bangbang/server-go/internal/app/economy"
	"github.com/bangbang/server-go/internal/app/rooms"
	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/domain/tanks"
	"github.com/bangbang/server-go/internal/gamedata"
	"github.com/bangbang/server-go/internal/protocol"
	"github.com/bangbang/server-go/internal/session"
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
	cleanupReg        func(cs *session.ClientSession, fn func())
	roomHub           *rooms.Hub
	battleMgr         *battle.Manager
	supportedTanks    map[int]bool
	onBarrierOpenHook func(roomID uint32, res rooms.BarrierResult)
	connMu            sync.Mutex
	connTokens        map[*session.ClientSession]uint32
	shopSessions      map[*session.ClientSession]*economy.ShopSession
	peerSessions      map[int64]*session.ClientSession
	peerGens          map[int64]string
	chatSessions      map[int64]*session.ClientSession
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
		shopSessions:   make(map[*session.ClientSession]*economy.ShopSession),
		peerSessions:   make(map[int64]*session.ClientSession),
		peerGens:       make(map[int64]string),
		chatSessions:   make(map[int64]*session.ClientSession),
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
	return svc
}

// SetSessionCleanupRegistrar injects wsbridge.Handler.RegisterCleanup without circular imports.
func (s *Service) SetSessionCleanupRegistrar(fn func(cs *session.ClientSession, cb func())) {
	s.cleanupReg = fn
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
	case protocol.MsgCVersionCheck:
		return cs.Send(protocol.EncodeVersionOK())
	case protocol.MsgCPing:
		return cs.Send(protocol.EncodeTick(uint64(s.clk.Now().UnixMilli())))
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
		batch, err := BuildC56Batch(s.catalog, snap)
		if err != nil {
			return err
		}
		return cs.Send(batch)

	case protocol.MsgCClientReady:
		if !bound {
			return errors.New("missing bound profile")
		}
		snap, err := s.loadSnapshot(ctx, boundProfile)
		if err != nil {
			return err
		}
		batch, err := BuildC72Batch(s.catalog, snap)
		if err != nil {
			return err
		}
		return cs.Send(batch)

	case protocol.MsgCFinalSync:
		if !bound {
			return errors.New("missing bound profile")
		}
		snap, err := s.loadSnapshot(ctx, boundProfile)
		if err != nil {
			return err
		}
		batch, err := BuildC165Batch(s.catalog, snap)
		if err != nil {
			return err
		}
		if err := cs.Send(batch); err != nil {
			return err
		}
		_, _ = s.registerPeerSession(ctx, boundProfile, cs, snap)
		economy.UpdateGuildLastSeen(ctx, s.pool, boundProfile, s.clk.Now().Unix())
		_ = cs.Send(protocol.EncodeMailUnreadCount(economy.MailUnreadCount(ctx, s.pool, boundProfile)))
		if guildSnap, gErr := economy.BuildGuildSnapshot(ctx, sqlcdb.New(s.pool), boundProfile, s.clk.Now().Format("2006-01-02"), s.onlineProfileSet()); gErr == nil {
			_ = s.sendFrames(cs, guildSnap)
		}
		s.maybeSendReconnectSnapshot(cs, boundProfile)
		s.flushRoomEvents(boundProfile)
		return nil

	case protocol.MsgCSaveSettingFlags:
		if !bound {
			return errors.New("missing bound profile")
		}
		r := protocol.NewReader(f.Payload)
		flags, err := r.ReadU32()
		if err != nil {
			return err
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
			return err
		}
		var opts map[string]json.RawMessage
		if err := json.Unmarshal([]byte(rawJSON), &opts); err != nil || opts == nil {
			return errors.New("character options must be JSON object")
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
		return s.handleHallDisplay(cs)

	case protocol.MsgCHallListLegacy,
		protocol.MsgCRoomsV1Request,
		protocol.MsgCRoomCreate,
		protocol.MsgCRoomJoin,
		protocol.MsgCRoomOp,
		protocol.MsgCPrebattleSelect,
		protocol.MsgCPrebattleLock,
		protocol.MsgCPrebattleCancel,
		protocol.MsgCRoomLoadProgress,
		protocol.MsgCBattleSceneReady,
		protocol.MsgCBattleLeave,
		protocol.MsgCBattleForfeit,
		protocol.MsgCBattleExitAfterEnd:
		if !bound {
			return errors.New("missing bound profile")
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
		return s.sendFrames(cs, res.Frames)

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
		return s.sendFrames(cs, res.Frames)

	case protocol.MsgCShopV1Request:
		if !bound {
			return errors.New("missing bound profile")
		}
		shopSess := s.getOrCreateShopSession(cs)
		res := economy.HandleShopV1(ctx, s.pool, s.catalog, s.clk, shopSess, boundProfile, s.isProfileRestrictedForShop(boundProfile), f.Payload)
		return s.sendFrames(cs, res.Frames)

	case protocol.MsgCTankUpgrade, protocol.MsgCTankStrengthen:
		if !bound {
			return errors.New("missing bound profile")
		}
		_, inBattle := s.battleMgr.ActiveMatchForProfile(boundProfile)
		res := economy.ApplyTankUpgradeOrStrengthen(ctx, s.pool, s.catalog, s.clk, boundProfile, f.MsgID, f.Payload, inBattle)
		return s.sendFrames(cs, res.Frames)

	case protocol.MsgCTankSkin:
		if !bound {
			return errors.New("missing bound profile")
		}
		_, inBattle := s.battleMgr.ActiveMatchForProfile(boundProfile)
		res := economy.ApplyTankSkin(ctx, s.pool, s.catalog, boundProfile, f.Payload, inBattle)
		return s.sendFrames(cs, res.Frames)

	case protocol.MsgCTankHalo:
		if !bound {
			return errors.New("missing bound profile")
		}
		_, inBattle := s.battleMgr.ActiveMatchForProfile(boundProfile)
		res := economy.ApplyTankHalo(ctx, s.pool, s.catalog, boundProfile, f.Payload, inBattle)
		return s.sendFrames(cs, res.Frames)

	case protocol.MsgCBoosterFeed,
		protocol.MsgCBoosterStrengthen,
		protocol.MsgCBoosterRankUp,
		protocol.MsgCBoosterTransfer,
		protocol.MsgCBoosterEquip:
		if !bound {
			return errors.New("missing bound profile")
		}
		res := economy.ApplyBoosterOp(ctx, s.pool, s.catalog, s.clk, boundProfile, f.MsgID, f.Payload, s.isProfileRestrictedForShop(boundProfile), nil)
		return s.sendFrames(cs, res.Frames)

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

	case protocol.MsgCGuildCreateTeam,
		protocol.MsgCGuildCreate,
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
		protocol.MsgCGuildResearchSkill,
		protocol.MsgCGuildInvite:
		if !bound {
			return errors.New("missing bound profile")
		}
		return s.handleGuildFrame(ctx, cs, boundProfile, f)

	default:
		return nil
	}
}

func (s *Service) handleCHAT(
	_ context.Context,
	cs *session.ClientSession,
	username string,
	boundProfile int64,
	_ bool,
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
			return &wsbridge.GuardError{
				Code:    websocket.StatusPolicyViolation,
				Message: "Phiên game không hợp lệ. Hãy đăng nhập lại.",
			}
		}
		s.registerChatSession(int64(ident32), cs)
		return cs.Send(protocol.EncodeChatConnected())
	case protocol.MsgCChatHeartbeat:
		_ = boundProfile
		return nil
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
	delete(s.shopSessions, cs)
	s.connMu.Unlock()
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

func (s *Service) sendFrames(cs *session.ClientSession, frames [][]byte) error {
	for _, raw := range frames {
		if err := cs.Send(raw); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) loadSnapshot(ctx context.Context, profileID int64) (LobbySnapshot, error) {
	q := sqlcdb.New(s.pool)
	profile, err := q.GetProfileByID(ctx, profileID)
	if err != nil {
		return LobbySnapshot{}, err
	}
	tanks, err := q.ListGarageTanksByProfile(ctx, profileID)
	if err != nil {
		return LobbySnapshot{}, err
	}
	rawItems, err := q.ListInventoryItemsByProfile(ctx, profileID)
	if err != nil {
		return LobbySnapshot{}, err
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
	rawSettings, err := q.ListProfileSettingsByProfile(ctx, profileID)
	if err != nil {
		return LobbySnapshot{}, err
	}
	settings := make(map[int32]string, len(rawSettings))
	for _, st := range rawSettings {
		settings[st.SettingKey] = st.Value
	}
	return LobbySnapshot{
		Profile:      profile,
		Tanks:        tanks,
		Items:        items,
		Settings:     settings,
		MilitaryStar: uint32(economy.CountMilitaryStars(tanks)),
	}, nil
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

func (s *Service) registerChatSession(profileID int64, cs *session.ClientSession) {
	s.connMu.Lock()
	s.chatSessions[profileID] = cs
	s.connMu.Unlock()

	cleanup := func() {
		s.connMu.Lock()
		if s.chatSessions[profileID] == cs {
			delete(s.chatSessions, profileID)
		}
		s.connMu.Unlock()
	}
	if s.cleanupReg != nil {
		s.cleanupReg(cs, cleanup)
	} else {
		go func() {
			<-cs.Context().Done()
			cleanup()
		}()
	}
}

func (s *Service) onlineProfileSet() map[int64]bool {
	s.connMu.Lock()
	defer s.connMu.Unlock()
	out := make(map[int64]bool, len(s.peerSessions)+len(s.chatSessions))
	for pid := range s.peerSessions {
		out[pid] = true
	}
	for pid := range s.chatSessions {
		out[pid] = true
	}
	return out
}

func (s *Service) handleGuildFrame(ctx context.Context, cs *session.ClientSession, profileID int64, f protocol.Frame) error {
	_, inBattle := s.battleMgr.ActiveMatchForProfile(profileID)
	res := economy.ApplyGuildOp(ctx, s.pool, s.catalog, s.clk, profileID, f.MsgID, f.Payload, inBattle, s.onlineProfileSet())
	if err := s.sendFrames(cs, res.CallerFrames); err != nil {
		return err
	}
	if len(res.Events) > 0 {
		s.connMu.Lock()
		targets := make(map[int64][]*session.ClientSession, len(res.Events))
		for uid := range res.Events {
			if uid == profileID {
				continue
			}
			if peerCS := s.peerSessions[uid]; peerCS != nil && peerCS != cs {
				targets[uid] = append(targets[uid], peerCS)
			}
			if chatCS := s.chatSessions[uid]; chatCS != nil && chatCS != cs {
				targets[uid] = append(targets[uid], chatCS)
			}
		}
		s.connMu.Unlock()
		for uid, conns := range targets {
			frames := res.Events[uid]
			for _, targetCS := range conns {
				_ = s.sendFrames(targetCS, frames)
			}
		}
	}
	return nil
}
