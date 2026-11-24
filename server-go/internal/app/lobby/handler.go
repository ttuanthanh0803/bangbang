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
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/coder/websocket"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/text/unicode/norm"

	"github.com/bangbang/server-go/internal/app/auth"
	"github.com/bangbang/server-go/internal/app/battle"
	"github.com/bangbang/server-go/internal/app/economy"
	"github.com/bangbang/server-go/internal/app/rooms"
	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/domain/modes"
	"github.com/bangbang/server-go/internal/domain/tanks"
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
	cleanupReg        func(cs *session.ClientSession, fn func())
	roomHub           *rooms.Hub
	battleMgr         *battle.Manager
	supportedTanks    map[int]bool
	onBarrierOpenHook func(roomID uint32, res rooms.BarrierResult)
	connMu            sync.Mutex
	connTokens        map[*session.ClientSession]uint32
	finalSyncs        map[*session.ClientSession]bool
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
		finalSyncs:     make(map[*session.ClientSession]bool),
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
		if s.pool != nil {
			q := sqlcdb.New(s.pool)
			if cf, cErr := economy.CrystalLoginFrames(ctx, q, boundProfile); cErr == nil {
				snap.C72ExtraFrames = append(snap.C72ExtraFrames, cf...)
			}
			if bf, bErr := economy.BoosterLoginFrames(ctx, q, boundProfile); bErr == nil {
				snap.C72ExtraFrames = append(snap.C72ExtraFrames, bf...)
			}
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
		s.setFinalSynced(cs)
		_, _ = s.registerPeerSession(ctx, boundProfile, cs, snap)
		economy.UpdateGuildLastSeen(ctx, s.pool, boundProfile, s.clk.Now().Unix())
		_ = cs.Send(protocol.EncodeMailUnreadCount(economy.MailUnreadCount(ctx, s.pool, boundProfile)))
		if guildSnap, gErr := economy.BuildGuildSnapshot(ctx, sqlcdb.New(s.pool), boundProfile, s.clk.Now().Format("2006-01-02"), s.onlineProfileSet()); gErr == nil {
			_ = s.sendFrames(cs, guildSnap)
		}
		s.maybeSendReconnectSnapshot(cs, boundProfile)
		s.flushRoomEvents(boundProfile)
		if wbFrames, wbErr := battle.DeliverWorldBossRewards(ctx, s.pool, s.catalog, boundProfile, s.clk.NowMillis()); wbErr == nil && len(wbFrames) > 0 {
			_ = s.sendFrames(cs, wbFrames)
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
		return s.handleHallDisplay(cs)

	case protocol.MsgCPrimaryTank,
		protocol.MsgCHallListLegacy,
		protocol.MsgCRoomsV1Request,
		protocol.MsgCRoomCreate,
		protocol.MsgCRoomJoin,
		protocol.MsgCRoomOp,
		protocol.MsgCRoomMap,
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
		return s.sendFrames(cs, res.Frames)

	case protocol.MsgCShopV1Request:
		if !bound {
			return errors.New("missing bound profile")
		}
		if !s.isFinalSynced(cs) {
			return nil
		}
		shopSess := s.getOrCreateShopSession(cs)
		res := economy.HandleShopV1(ctx, s.pool, s.catalog, s.clk, shopSess, boundProfile, s.isProfileRestrictedForShop(boundProfile), f.Payload)
		return s.sendFrames(cs, res.Frames)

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
		res := economy.ApplyTankSkin(ctx, s.pool, s.catalog, boundProfile, f.Payload, inBattle)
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
		}
		return nil

	case protocol.MsgCBoosterFeed,
		protocol.MsgCBoosterStrengthen,
		protocol.MsgCBoosterRankUp,
		protocol.MsgCBoosterTransfer,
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
		}
		return nil

	case modes.MsgCBuyThew:
		if !bound {
			return errors.New("missing bound profile")
		}
		frames := battle.BuyPvEStamina(ctx, s.pool, boundProfile, f.Payload, s.isProfileRestrictedForEconomy(boundProfile))
		return s.sendFrames(cs, frames)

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
		for _, tk := range snap.Tanks {
			if tk.Uuid == snap.Profile.SelectedTankUuid {
				tankID = int(tk.TankID)
				tankLvl = uint8(tk.Level)
				break
			}
		}
		matchID := fmt.Sprintf("wb-%d-%d", boundProfile, s.clk.NowMillis())
		handle, _, err := s.battleMgr.StartWorldBossMatch(ctx, battle.WorldBossMatchRequest{
			MatchID:      matchID,
			ProfileID:    boundProfile,
			UUID:         snap.Profile.CharUuid,
			PlayerName:   snap.Profile.Name,
			PlayerTankID: tankID,
			PlayerLevel:  int(tankLvl),
			TicketCost:   1,
		})
		if err != nil {
			return cs.Send(protocol.EncodeTip(350, "Boss đang nghỉ. Đợt tiếp theo mở sau tối đa 60 giây."))
		}
		pb := protocol.SerializePlayerBrief(protocol.PlayerBrief{
			AcctID:     uint32(snap.Profile.ProfileID),
			CharUUID:   snap.Profile.CharUuid,
			Name:       snap.Profile.Name,
			Level:      uint8(snap.Profile.Level),
			Avatar:     uint32(snap.Profile.Avatar),
			DecorateID: uint32(snap.Profile.DecorateID),
		})
		ob := protocol.SerializeOtherBrief(protocol.OtherBrief{
			TankID:    uint32(tankID),
			TankLevel: tankLvl,
		})
		cb := protocol.SerializeCharBrief(pb, ob, 299001, 0, 1, nil)
		return cs.Send(protocol.EncodeStartGame(handle.SceneID, uint32(modes.WorldBossMapID), 7, [][]byte{cb}, nil, 0))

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
		return s.enterSoloPvE(ctx, cs, boundProfile, reqMapID, f.MsgID, true)

	case 558:
		if !bound {
			return errors.New("missing bound profile")
		}
		if len(f.Payload) < 4 {
			return nil
		}
		mapID := binary.LittleEndian.Uint32(f.Payload[:4])
		if _, _, err := modes.ResolvePvERequest(int(mapID)); err != nil {
			return cs.Send(protocol.EncodeTip(558, "Màn PvE không hợp lệ."))
		}
		w := protocol.NewWriter(15)
		w.WriteU32(mapID)
		w.WriteU32(0)
		w.WriteU32(0)
		w.WriteU16(0)
		w.WriteU8(1)
		return cs.Send(protocol.EncodeFrame(1516, w.Bytes()))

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
	delete(s.finalSyncs, cs)
	delete(s.shopSessions, cs)
	s.connMu.Unlock()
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
	elo := 1000
	eloSection := 1
	if s.pool != nil {
		if brief, bErr := battle.GetRankBrief(ctx, s.pool, profileID, s.clk.Now().Unix()); bErr == nil {
			elo = brief.Rating
			eloSection = brief.Section.ID
		}
	}
	var staminaPtr *sqlcdb.PveStamina
	if stam, sErr := q.GetPvEStamina(ctx, profileID); sErr == nil {
		staminaPtr = &stam
	}
	var pvePtr *modes.PvEProgress
	if pveRow, pErr := q.GetPvEProgress(ctx, profileID); pErr == nil {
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
		pvePtr = &prog
	}
	return LobbySnapshot{
		Profile:      profile,
		Tanks:        tanks,
		Items:        items,
		Settings:     settings,
		Stamina:      staminaPtr,
		PvEProgress:  pvePtr,
		MilitaryStar: uint32(economy.CountMilitaryStars(tanks)),
		ELO:          elo,
		ELOSection:   eloSection,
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
	if _, inBattle := s.battleMgr.ActiveMatchForProfile(boundProfile); inBattle {
		return nil
	}
	snap, err := s.loadSnapshot(ctx, boundProfile)
	if err != nil {
		return err
	}
	tankID := 10000001
	tankLvl := uint8(1)
	for _, tk := range snap.Tanks {
		if tk.Uuid == snap.Profile.SelectedTankUuid {
			tankID = int(tk.TankID)
			tankLvl = uint8(tk.Level)
			break
		}
	}
	pb := protocol.SerializePlayerBrief(protocol.PlayerBrief{
		AcctID:     uint32(snap.Profile.ProfileID),
		CharUUID:   snap.Profile.CharUuid,
		Name:       snap.Profile.Name,
		Level:      uint8(snap.Profile.Level),
		Avatar:     uint32(snap.Profile.Avatar),
		DecorateID: uint32(snap.Profile.DecorateID),
	})
	ob := protocol.SerializeOtherBrief(protocol.OtherBrief{
		TankID:    uint32(tankID),
		TankLevel: tankLvl,
	})
	cb := protocol.SerializeCharBrief(pb, ob, 299001, 0, 1, nil)
	enterPkt := protocol.EncodeEnterRoomOK(protocol.EnterRoomOKParams{
		RoomID:     1001,
		CreateID:   uint32(snap.Profile.ProfileID),
		MaxNum:     1,
		MinNum:     1,
		ObNum:      0,
		Name:       fmt.Sprintf("PvE %d", canonical),
		RoomType:   4,
		Mode:       1,
		RoomConfig: protocol.SerializeRoomConfig(uint32(canonical), 0, 0, 0, 0),
		CharVec:    [][]byte{cb},
	})
	if !startNow {
		return cs.Send(enterPkt)
	}
	matchID := fmt.Sprintf("pve-%d-%d-%d", boundProfile, canonical, s.clk.NowMillis())
	handle, _, err := s.battleMgr.StartPvEMatch(ctx, battle.PvEMatchRequest{
		MatchID:        matchID,
		ProfileID:      boundProfile,
		UUID:           snap.Profile.CharUuid,
		PlayerName:     snap.Profile.Name,
		RequestedMapID: reqMapID,
		PlayerTankID:   tankID,
		PlayerLevel:    int(tankLvl),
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
	return s.sendFrames(cs, [][]byte{enterPkt, startPkt})
}
