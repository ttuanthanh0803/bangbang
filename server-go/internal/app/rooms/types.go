// Package rooms implements multiplayer room coordination, prebattle tank selection,
// ranked matchmaking queues, and synchronized loading barriers for M3.
package rooms

import (
	"fmt"
	"time"
)

const (
	RoomsV1Version        = 1
	MaxRequestBytes       = 4096
	MaxReplyBytes         = 60000
	MaxPeerEvents         = 128
	RequestCacheSize      = 64
	DefaultInviteTTL      = 60 * time.Second
	DefaultRankWait       = 5 * time.Second
	DefaultPvPWait        = 1 * time.Second
	DefaultSelectTimeout  = 60 * time.Second
	DefaultLoadingTimeout = 60 * time.Second
	DefaultReconnectGrace = 120 * time.Second
	DefaultReservationTTL = 30 * time.Second
)

// Phase identifies the lifecycle stage of a multiplayer room.
type Phase string

const (
	PhaseWaiting   Phase = "waiting"
	PhaseSelecting Phase = "selecting"
	PhaseLoading   Phase = "loading"
	PhaseBattle    Phase = "battle"
)

// SeatKind distinguishes empty, human, and bot seats.
type SeatKind string

const (
	SeatEmpty SeatKind = "empty"
	SeatHuman SeatKind = "human"
	SeatBot   SeatKind = "bot"
)

// RoomError represents a deterministic domain/validation error with machine-readable Code.
type RoomError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (e *RoomError) Error() string {
	return fmt.Sprintf("%s: %s", e.Code, e.Message)
}

func newRoomError(code, message string) *RoomError {
	return &RoomError{Code: code, Message: message}
}

// PeerPublic stores public lobby/room display attributes exposed to other players.
type PeerPublic struct {
	AccountID  int64  `json:"account_id"`
	Name       string `json:"name"`
	Level      int    `json:"level"`
	AvatarID   int    `json:"avatar_id"`
	TankID     int    `json:"tank_id"`
	TankLevel  int    `json:"tank_level"`
	ExternalID int    `json:"external_id"`
}

// PeerProfile holds a connected player's trusted lobby/garage/rank build snapshot.
type PeerProfile struct {
	ProfileID        int64
	CharUUID         string
	Name             string
	Level            int
	Sex              int
	VIPLevel         int
	Avatar           int
	DecorateID       int
	MilitaryStar     int
	ELO              int
	ELOSection       int
	PreELOSection    int
	BoosterAttack    int
	BTItemID         int
	BTRank           int
	BTLevel          int
	BTUpLevel        int
	BTUpCost         int
	BTRankCost       int
	BTAtk            int
	TankID           int
	TankLevel        int
	TankStrength     int
	ExternalID       int
	HaloID           int
	SkinFrameType    int
	SelectedTankUUID string
	MatchTankUUID    string
	GuildBuffs       []uint32
	CommandSkill     uint32
	BattleMode       uint32
	Status           string // "lobby" or "busy" (legacy solo)
}

// Public derives a sanitized PeerPublic from PeerProfile.
func (p PeerProfile) Public() PeerPublic {
	lvl := p.Level
	if lvl <= 0 {
		lvl = 1
	}
	tLvl := p.TankLevel
	if tLvl <= 0 {
		tLvl = 1
	}
	name := p.Name
	if name == "" {
		name = "Người chơi"
	}
	return PeerPublic{
		AccountID:  p.ProfileID,
		Name:       name,
		Level:      lvl,
		AvatarID:   p.Avatar,
		TankID:     p.TankID,
		TankLevel:  tLvl,
		ExternalID: p.ExternalID,
	}
}

// Clone deep-copies slice fields of PeerProfile.
func (p PeerProfile) Clone() PeerProfile {
	out := p
	if len(p.GuildBuffs) > 0 {
		out.GuildBuffs = append([]uint32(nil), p.GuildBuffs...)
	}
	return out
}

// BotSpec describes one server-constructed AI participant in a room.
type BotSpec struct {
	AccountID     int64
	ObjectID      int
	CharUUID      string
	Name          string
	Level         int
	VIPLevel      int
	AvatarID      int
	DecorateID    int
	MilitaryStar  int
	ELO           int
	ELOSection    int
	PreELOSection int
	TankID        int
	TankLevel     int
	TankStrength  int
	TankExternal  int
	HaloID        int
	SkinFrameType int
	Camp          int
	Side          string // "allies" or "enemies"
	RankOwnerID   int64
	GuildBuffs    []uint32
	CommandSkill  uint32
}

// RoomConfig parameterizes map, mode, room_type, and per-camp bot AI policies.
type RoomConfig struct {
	Name           string
	MapID          int
	Mode           int
	ModeKey        string
	RoomType       int // 1=ROOM_FREELY (Đấu Tự Do), 2=ROOM_PVP (Đấu Ngẫu Nhiên / legacy rooms-v1), 9=ROOM_LADDER_PVP (Đấu Rank)
	MaxPlayers     int // 10 for ROOM_FREELY / battle, 5 for ROOM_PVP 1-team party waiting room
	MinPlayers     int // 2 for ROOM_FREELY, 1 for ROOM_PVP party waiting room, 4 for ROOM_TEAM_PVE
	Password       uint32
	GuildTeamID    int64 // non-zero for ROOM_TEAM_PVE rooms bound to a specific guild team
	RandomMap      bool // true when MapID==0 ("Bản đồ ngẫu nhiên") in waiting room
	PartyRoom      bool // true for 5-player ROOM_PVP party waiting rooms
	EphemeralMatch bool // true for solo-queued ROOM_PVP matches that detach after C613
	Ranked         bool
	Camp           int // Owner initial camp (1 or 2)
	BotAICamps     map[int]string
	BotGuild       bool
	BotCrystals    bool
	BotMilitary    bool
}

// SeatView represents one of the 10 room seats (0..4 camp 1, 5..9 camp 2) in public JSON snapshots.
type SeatView struct {
	Slot       int      `json:"slot"`
	Camp       int      `json:"camp"`
	Kind       SeatKind `json:"kind"`
	AccountID  int64    `json:"account_id"`
	Name       string   `json:"name"`
	Level      int      `json:"level"`
	AvatarID   int      `json:"avatar_id"`
	TankID     int      `json:"tank_id"`
	TankLevel  int      `json:"tank_level"`
	ExternalID int      `json:"external_id"`
	Ready      bool     `json:"ready"`
	Connected  bool     `json:"connected"`
}

// RoomView represents the public rooms-v1 room snapshot returned to clients.
type RoomView struct {
	RoomID     uint32            `json:"room_id"`
	Code       string            `json:"code"`
	OwnerID    int64             `json:"owner_id"`
	Revision   int               `json:"revision"`
	Phase      Phase             `json:"phase"`
	Ranked     bool              `json:"ranked"`
	MapID      int               `json:"map_id"`
	Mode       int               `json:"mode"`
	Name        string            `json:"name"`
	RoomType    int               `json:"room_type"`
	MaxPlayers  int               `json:"max_players"`
	MinPlayers  int               `json:"min_players"`
	HasPassword bool              `json:"has_password"`
	GuildTeamID int64             `json:"guild_team_id,omitempty"`
	BotAICamps  map[string]string `json:"bot_ai_camps"`
	Seats      []SeatView        `json:"seats"`
	HumanCount int               `json:"human_count"`
	BotCount   int               `json:"bot_count"`
}

// MemberData captures one human seat together with frozen PeerProfile and runtime object ID.
type MemberData struct {
	ProfileID      int64
	AccountID      int64
	ObjectID       int
	Camp           int
	Slot           int
	Ready          bool
	Connected      bool
	EphemeralGuest bool
	Public         PeerPublic
	Profile        PeerProfile
}

// RoomData provides the full authoritative server view of a room across waiting, selecting, loading, and battle.
type RoomData struct {
	View                 RoomView
	Config               RoomConfig
	Members              []MemberData
	Observers            []MemberData
	MaxObservers         int
	Bots                 []BotSpec
	RuntimeIDs           map[int64]int
	LockedIDs            []int64
	SelectionID          string
	SelectionRemainingMS int64
	SceneID              uint32
	MatchUUID            string
	LoadedProgress       map[int64]int
	ReadyHumans          map[int64]bool
	BarrierOpened        bool
}

// InviteView describes an active room invitation in snapshots.
type InviteView struct {
	InviteID    string `json:"invite_id"`
	RoomID      uint32 `json:"room_id"`
	Code        string `json:"code"`
	FromID      int64  `json:"from_id"`
	FromName    string `json:"from_name"`
	Camp        int    `json:"camp,omitempty"`
	ExpiresAtMS int64  `json:"expires_at_ms"`
}

// OnlinePeerView represents one connected peer on the rooms-v1 online list.
type OnlinePeerView struct {
	AccountID int64  `json:"account_id"`
	Name      string `json:"name"`
	Level     int    `json:"level"`
	AvatarID  int    `json:"avatar_id"`
	Status    string `json:"status"`
	RoomID    uint32 `json:"room_id,omitempty"`
	CanInvite bool   `json:"can_invite"`
}

// QueueStatus reports matchmaking state for one peer.
type QueueStatus struct {
	Active          bool   `json:"active"`
	Status          string `json:"status"` // "idle", "waiting", "reserved"
	WaitRemainingMS int64  `json:"wait_remaining_ms"`
}

// RoomsV1Reply is the structured payload emitted as S60007.
type RoomsV1Reply struct {
	V            int              `json:"v"`
	RequestID    string           `json:"request_id"`
	Action       string           `json:"action"`
	OK           bool             `json:"ok"`
	Room         *RoomView        `json:"room"`
	Online       []OnlinePeerView `json:"online"`
	Invites      []InviteView     `json:"invites"`
	Queue        QueueStatus      `json:"queue"`
	ServerTimeMS int64            `json:"server_time_ms"`
	Error        *RoomError       `json:"error,omitempty"`
}

// RankReservation represents an atomic claim of 1 (solo timeout) or 2 matched ranked players.
type RankReservation struct {
	ReservationID string
	AccountIDs    []int64
	CoordinatorID int64
	Solo          bool
}

// PvPReservation represents an atomic claim of 1 or 2 ROOM_PVP entries (solo or party).
type PvPReservation struct {
	ReservationID string
	AccountIDs    []int64
	Team1IDs      []int64
	Team2IDs      []int64
	HostRoomID    uint32
	CoordinatorID int64
	ModeMask      uint32
}

// LoadedRate captures one participant's initial S1709 load bar percentage.
type LoadedRate struct {
	AcctID uint32
	Delay  uint32
	Loaded uint32
}

// BarrierResult is produced exactly once when a room transitions from loading into active battle.
type BarrierResult struct {
	RoomID      uint32
	SceneID     uint32
	MatchUUID   string
	Ranked      bool
	Room        RoomData
	HumanIDs    []int64
	LoadedRates []LoadedRate
	OpenedNow   bool
}

// PeerEvent notifies the transport bridge of asynchronous control/phase updates for one peer.
type PeerEvent struct {
	Kind      string
	RoomID    uint32
	Revision  int
	Reason    string
	AccountID int64
	Locked    bool
	Progress  int
	Barrier   *BarrierResult
}
