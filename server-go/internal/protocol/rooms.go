package protocol

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
)

// RoomsV1MaxRequestBytes caps client-to-server C60006 JSON size matching multiplayer_rooms.MAX_REQUEST_BYTES.
const RoomsV1MaxRequestBytes = 4096

// RoomsV1MaxReplyBytes caps server-to-client S60007 JSON size matching multiplayer_rooms.MAX_REPLY_BYTES.
const RoomsV1MaxReplyBytes = 60000

// Matchmaking pool types for S1719 NotifyStartMatch (PVP_PAIR_POOL_TYPE).
const (
	PoolTypeCommon uint8 = 2 // PVP_PAIR_POOL_TYPE.PPP_T_COMMON
	PoolTypeLadder uint8 = 4 // PVP_PAIR_POOL_TYPE.PPP_T_LADDER
)

// PlayerBrief mirrors Sixcube serialize_player_brief fields in wire order.
type PlayerBrief struct {
	AcctID        uint32
	CharUUID      string
	Name          string
	Level         uint8
	Sex           uint8
	VIPLevel      uint8
	ELOSection    uint8
	PreELOSection uint8
	Avatar        uint32
	DecorateID    uint32
	Graduate      uint16
	ELO           int16
	HonorID       uint32
	BoosterAttack uint32
	MilitaryStar  uint32
	TeamPlace     uint32
	TeamName      string
}

// OtherBrief mirrors Sixcube serialize_other_brief fields in wire order (50 bytes total, tankExternal at offset 25).
type OtherBrief struct {
	TankID        uint32
	TankLevel     uint8
	TryTank       uint8
	BTItemID      uint32
	BTRank        uint8
	BTLevel       uint8
	BTUpLevel     uint8
	BTUpCost      uint32
	BTRankCost    uint32
	HonorID       uint32
	TankExternal  uint32
	HaloID        uint32
	SkinFrameType uint8
	BTAtk         uint32
	TankPartScore uint32
	CommandSkill  uint32
	SprayID       uint32
}

// RoomInfo mirrors Sixcube serialize_room_info fields for S1724 hall lists.
type RoomInfo struct {
	RoomID     uint32
	Num        uint32
	MaxNum     uint32
	MapID      uint32
	Mode       uint32
	State      uint8
	IsValidate uint8
	RoomType   uint8
	Name       string
	TeamID     uint32
}

// SerializePlayerBrief packs PlayerBrief using exact Sixcube little-endian layout.
func SerializePlayerBrief(p PlayerBrief) []byte {
	w := NewWriter(64 + len(p.CharUUID) + len(p.Name) + len(p.TeamName))
	w.WriteU32(p.AcctID)
	w.WritePString(p.CharUUID)
	w.WritePString(p.Name)
	w.WriteU8(p.Level)
	w.WriteU8(p.Sex)
	w.WriteU8(p.VIPLevel)
	w.WriteU8(p.ELOSection)
	w.WriteU8(p.PreELOSection)
	w.WriteU32(p.Avatar)
	w.WriteU32(p.DecorateID)
	w.WriteU16(p.Graduate)
	w.WriteI16(p.ELO)
	w.WriteU32(p.HonorID)
	w.WriteU32(p.BoosterAttack)
	w.WriteU32(p.MilitaryStar)
	w.WriteU32(p.TeamPlace)
	w.WritePString(p.TeamName)
	return w.Bytes()
}

// SerializeOtherBrief packs OtherBrief using exact 50-byte Sixcube little-endian layout.
func SerializeOtherBrief(o OtherBrief) []byte {
	w := NewWriter(50)
	w.WriteU32(o.TankID)        // [0..4)
	w.WriteU8(o.TankLevel)      // [4]
	w.WriteU8(o.TryTank)        // [5]
	w.WriteU32(o.BTItemID)      // [6..10)
	w.WriteU8(o.BTRank)         // [10]
	w.WriteU8(o.BTLevel)        // [11]
	w.WriteU8(o.BTUpLevel)      // [12]
	w.WriteU32(o.BTUpCost)      // [13..17)
	w.WriteU32(o.BTRankCost)    // [17..21)
	w.WriteU32(o.HonorID)       // [21..25)
	w.WriteU32(o.TankExternal)  // [25..29)
	w.WriteU32(o.HaloID)        // [29..33)
	w.WriteU8(o.SkinFrameType)  // [33]
	w.WriteU32(o.BTAtk)         // [34..38)
	w.WriteU32(o.TankPartScore) // [38..42)
	w.WriteU32(o.CommandSkill)  // [42..46)
	w.WriteU32(o.SprayID)       // [46..50)
	return w.Bytes()
}

// SerializeCharBrief packs a member/bot CHAR_BRIEF matching sixcube_packets.serialize_char_brief.
func SerializeCharBrief(playerBrief, otherBrief []byte, regionUID, ip uint32, camp uint8, buffVec []uint32) []byte {
	if regionUID == 0 {
		regionUID = 299001
	}
	w := NewWriter(len(playerBrief) + len(otherBrief) + 11 + len(buffVec)*4)
	w.WriteBytes(playerBrief)
	w.WriteBytes(otherBrief)
	w.WriteU32(regionUID)
	w.WriteU32(ip)
	w.WriteU8(camp)
	w.WriteU16(uint16(len(buffVec)))
	for _, b := range buffVec {
		w.WriteU32(b)
	}
	return w.Bytes()
}

// SerializeRoomCharBrief prepends (<BB: ready, battle) to charBrief.
func SerializeRoomCharBrief(charBrief []byte, ready, battle uint8) []byte {
	w := NewWriter(2 + len(charBrief))
	w.WriteU8(ready)
	w.WriteU8(battle)
	w.WriteBytes(charBrief)
	return w.Bytes()
}

// SerializeRoomConfig encodes (<IBBBB: mapID, banRobot, tankAvailLevel, ladderMin, ladderMax).
func SerializeRoomConfig(mapID uint32, banRobot, tankAvailLevel, ladderMin, ladderMax uint8) []byte {
	w := NewWriter(8)
	w.WriteU32(mapID)
	w.WriteU8(banRobot)
	w.WriteU8(tankAvailLevel)
	w.WriteU8(ladderMin)
	w.WriteU8(ladderMax)
	return w.Bytes()
}

// SerializeRoomInfo encodes one hall room summary entry for S1724.
func SerializeRoomInfo(r RoomInfo) []byte {
	w := NewWriter(32 + len(r.Name))
	w.WriteU32(r.RoomID)
	w.WriteU32(r.Num)
	w.WriteU32(r.MaxNum)
	w.WriteU32(r.MapID)
	w.WriteU32(r.Mode)
	w.WriteU8(r.State)
	w.WriteU8(r.IsValidate)
	w.WriteU8(r.RoomType)
	w.WritePString(r.Name)
	w.WriteU32(r.TeamID)
	return w.Bytes()
}

// EnterRoomOKParams carries fields for EncodeEnterRoomOK (S1700).
type EnterRoomOKParams struct {
	RoomID      uint32
	CreateID    uint32
	MaxNum      uint8
	MinNum      uint8
	ObNum       uint8
	Password    uint32
	Name        string
	State       uint8
	RoomType    uint8
	Mode        uint32
	RoomConfig  []byte
	CharVec     [][]byte
	ObserverVec [][]byte
}

// EncodeEnterRoomOK builds S1700 (0x06A4) matching sixcube_packets.make_enter_room_ok.
func EncodeEnterRoomOK(p EnterRoomOKParams) []byte {
	cfg := p.RoomConfig
	if len(cfg) == 0 {
		cfg = SerializeRoomConfig(101, 0, 0, 0, 0)
	}
	maxNum := p.MaxNum
	if maxNum == 0 {
		maxNum = 10
	}
	minNum := p.MinNum
	if minNum == 0 {
		minNum = 2
	}
	w := NewWriter(64 + len(p.Name) + len(cfg) + len(p.CharVec)*140)
	w.WriteU32(p.RoomID)
	w.WriteU32(p.CreateID)
	w.WriteU8(maxNum)
	w.WriteU8(minNum)
	w.WriteU8(p.ObNum)
	w.WriteU32(p.Password)
	w.WritePString(p.Name)
	w.WriteU8(p.State)
	w.WriteU8(p.RoomType)
	w.WriteU32(p.Mode)
	w.WriteBytes(cfg)
	w.WriteU16(uint16(len(p.CharVec)))
	for _, c := range p.CharVec {
		w.WriteBytes(c)
	}
	w.WriteU16(uint16(len(p.ObserverVec)))
	for _, o := range p.ObserverVec {
		w.WriteBytes(o)
	}
	return EncodeFrame(MsgSEnterRoomOK, w.Bytes())
}

// EncodeRoomOp builds S1701 (0x06A5): <BII (op, startOID, target).
func EncodeRoomOp(op uint8, startOID, target uint32) []byte {
	w := NewWriter(9)
	w.WriteU8(op)
	w.WriteU32(startOID)
	w.WriteU32(target)
	return EncodeFrame(MsgSRoomOp, w.Bytes())
}

// EncodeNotifyRoomAdd builds S1702 (0x06A6) NotifyRoomAdd: CHAR_BRIEF + isObserver (u8).
func EncodeNotifyRoomAdd(charBrief []byte, isObserver uint8) []byte {
	w := NewWriter(len(charBrief) + 1)
	w.WriteBytes(charBrief)
	w.WriteU8(isObserver)
	return EncodeFrame(MsgSNotifyRoomAdd, w.Bytes())
}

// DecodeRequestPlayerList decodes C604 RequestPlayerList: listType(u8) + site(i32).
func DecodeRequestPlayerList(payload []byte) (listType uint8, site int32, err error) {
	r := NewReader(payload)
	listType, err = r.ReadU8()
	if err != nil {
		return 0, 0, err
	}
	site, err = r.ReadI32()
	if err != nil {
		return 0, 0, err
	}
	return listType, site, nil
}

// DecodeRequestRoomInvite decodes C717 RequestRoomInvite: targetName(PString).
func DecodeRequestRoomInvite(payload []byte) (string, error) {
	r := NewReader(payload)
	return r.ReadString(256, false)
}

// DecodeRejectRoomInvite decodes C609 RejectRoomInvite: startID(u32).
func DecodeRejectRoomInvite(payload []byte) (uint32, error) {
	r := NewReader(payload)
	return r.ReadU32()
}

// DecodeLookRoom decodes C615 RequestLookRoom: roomID(u32) + roomType(u8) + contestID(u32).
func DecodeLookRoom(payload []byte) (roomID uint32, roomType uint8, contestID uint32, err error) {
	r := NewReader(payload)
	if roomID, err = r.ReadU32(); err != nil {
		return 0, 0, 0, err
	}
	if roomType, err = r.ReadU8(); err != nil {
		return 0, 0, 0, err
	}
	if contestID, err = r.ReadU32(); err != nil {
		return 0, 0, 0, err
	}
	return roomID, roomType, contestID, nil
}

// DecodeLookScene decodes C612 RequestLookScene: sceneID(u32).
func DecodeLookScene(payload []byte) (uint32, error) {
	r := NewReader(payload)
	return r.ReadU32()
}

// EncodeNotifyPlayerList builds S1703 NotifyPlayerList: listType(u8) + pageNumber(u8) + count(u16) + []PLAYER_BRIEF.
func EncodeNotifyPlayerList(listType, pageNumber uint8, playerBriefs [][]byte) []byte {
	w := NewWriter(4 + len(playerBriefs)*80)
	w.WriteU8(listType)
	w.WriteU8(pageNumber)
	w.WriteU16(uint16(len(playerBriefs)))
	for _, pb := range playerBriefs {
		w.WriteBytes(pb)
	}
	return EncodeFrame(MsgSNotifyPlayerList, w.Bytes())
}

// EncodeAddPlayerList builds S1712 AddPlayerList: PLAYER_BRIEF.
func EncodeAddPlayerList(playerBrief []byte) []byte {
	w := NewWriter(len(playerBrief))
	w.WriteBytes(playerBrief)
	return EncodeFrame(MsgSAddPlayerList, w.Bytes())
}

// EncodeDelPlayerList builds S1713 DelPlayerList: acctID(u32).
func EncodeDelPlayerList(acctID uint32) []byte {
	w := NewWriter(4)
	w.WriteU32(acctID)
	return EncodeFrame(MsgSDelPlayerList, w.Bytes())
}

// EncodeUpdatePlayerList builds S1714 UpdatePlayerList: acctID(u32) + elo(i32) + vipLevel(u8).
func EncodeUpdatePlayerList(acctID uint32, elo int32, vipLevel uint8) []byte {
	w := NewWriter(9)
	w.WriteU32(acctID)
	w.WriteI32(elo)
	w.WriteU8(vipLevel)
	return EncodeFrame(MsgSUpdatePlayerList, w.Bytes())
}

// NotifyRoomInviteParams carries fields for EncodeNotifyRoomInvite (S1715).
type NotifyRoomInviteParams struct {
	StartName  string
	RoomID     uint32
	RoomType   uint8
	Password   uint32
	StartID    uint32
	MapID      uint32
	BattleMode uint32
}

// EncodeNotifyRoomInvite builds S1715 NotifyRoomInvite.
func EncodeNotifyRoomInvite(p NotifyRoomInviteParams) []byte {
	w := NewWriter(28 + len(p.StartName))
	w.WritePString(p.StartName)
	w.WriteU32(p.RoomID)
	w.WriteU8(p.RoomType)
	w.WriteU32(p.Password)
	w.WriteU32(p.StartID)
	w.WriteU32(p.MapID)
	w.WriteU32(p.BattleMode)
	return EncodeFrame(MsgSNotifyRoomInvite, w.Bytes())
}

// EncodeRoomMap builds S1704 (0x06A8): <I (mapID).
func EncodeRoomMap(mapID uint32) []byte {
	w := NewWriter(4)
	w.WriteU32(mapID)
	return EncodeFrame(MsgSRoomMap, w.Bytes())
}

// EncodeStartGame builds S1705 (0x06A9) NotifyStartGame matching sixcube_packets.make_start_game.
func EncodeStartGame(sceneID, mapID uint32, roomType uint8, charData [][]byte, backData []uint32, enterType uint8) []byte {
	w := NewWriter(16 + len(charData)*140 + len(backData)*4)
	w.WriteU32(sceneID)
	w.WriteU32(mapID)
	w.WriteU8(roomType)
	w.WriteU16(uint16(len(charData)))
	for _, c := range charData {
		w.WriteBytes(c)
	}
	w.WriteU16(uint16(len(backData)))
	for _, b := range backData {
		w.WriteU32(b)
	}
	w.WriteU8(enterType)
	return EncodeFrame(MsgSStartGame, w.Bytes())
}

// EncodeLeaveBattlePayload serializes the 20-byte payload for MsgSLeaveBattle (S1707).
func EncodeLeaveBattlePayload(sceneID, profileID, exitType uint32) []byte {
	w := NewWriter(20)
	w.WriteU32(0)
	w.WriteU32(sceneID)
	w.WriteU32(profileID)
	w.WriteU32(exitType)
	w.WriteU32(0)
	return w.Bytes()
}

// EncodeLeaveBattle builds S1707: <5I (0, sceneID, profileID, 2, 0).
func EncodeLeaveBattle(sceneID, profileID uint32) []byte {
	return EncodeFrame(MsgSLeaveBattle, EncodeLeaveBattlePayload(sceneID, profileID, 2))
}

// EncodeLoadedRate builds S1709 (0x06AD): <III (acctID, delay, loaded).
func EncodeLoadedRate(acctID, delay, loaded uint32) []byte {
	w := NewWriter(12)
	w.WriteU32(acctID)
	w.WriteU32(delay)
	w.WriteU32(loaded)
	return EncodeFrame(MsgSLoadedRate, w.Bytes())
}

// EncodeRoomCharChange builds S1711 (0x06AF): playerBrief + otherBrief.
func EncodeRoomCharChange(playerBrief, otherBrief []byte) []byte {
	w := NewWriter(len(playerBrief) + len(otherBrief))
	w.WriteBytes(playerBrief)
	w.WriteBytes(otherBrief)
	return EncodeFrame(MsgSRoomCharChange, w.Bytes())
}

// EncodePrebattlePair builds S1721 matching prebattle_selection.pair_payload.
func EncodePrebattlePair(roomID, mapID uint32, roomType uint8, charData [][]byte, lockedIDs []uint32, remainingSec uint32) []byte {
	w := NewWriter(17 + len(charData)*140 + len(lockedIDs)*4)
	w.WriteU32(roomID)
	w.WriteU32(mapID)
	w.WriteU8(roomType)
	w.WriteU16(uint16(len(charData)))
	for _, c := range charData {
		w.WriteBytes(c)
	}
	w.WriteU16(uint16(len(lockedIDs)))
	for _, id := range lockedIDs {
		w.WriteU32(id)
	}
	w.WriteU32(remainingSec)
	return EncodeFrame(MsgSPrebattlePair, w.Bytes())
}

// EncodePrebattleSelected builds S1727 matching prebattle_selection.selected_payload (<6I).
func EncodePrebattleSelected(acctID, tankID, externalID, skinFrameType, commandSkill uint32) []byte {
	w := NewWriter(24)
	w.WriteU32(acctID)
	w.WriteU32(tankID)
	w.WriteU32(0)
	w.WriteU32(externalID)
	w.WriteU32(skinFrameType)
	w.WriteU32(commandSkill)
	return EncodeFrame(MsgSPrebattleSelected, w.Bytes())
}

// EncodePrebattleLocked builds S1728: <III (acctID, tankID, 0).
func EncodePrebattleLocked(acctID, tankID uint32) []byte {
	w := NewWriter(12)
	w.WriteU32(acctID)
	w.WriteU32(tankID)
	w.WriteU32(0)
	return EncodeFrame(MsgSPrebattleLocked, w.Bytes())
}

// EncodeSetBattleMode builds S1521 (<I: modeMask).
func EncodeSetBattleMode(modeMask uint32) []byte {
	w := NewWriter(4)
	w.WriteU32(modeMask)
	return EncodeFrame(MsgSSetBattleMode, w.Bytes())
}

// EncodeStartMatch builds S1719 (<IBII: pairTime, roomType, avgTime, count).
func EncodeStartMatch(pairTime uint32, roomType uint8, avgTime, count uint32) []byte {
	w := NewWriter(13)
	w.WriteU32(pairTime)
	w.WriteU8(roomType)
	w.WriteU32(avgTime)
	w.WriteU32(count)
	return EncodeFrame(MsgSStartMatch, w.Bytes())
}

// EncodeStopMatch builds S1720 with an empty payload.
func EncodeStopMatch() []byte {
	return EncodeFrame(MsgSStopMatch, nil)
}

// EncodeNeedRoomPassword builds S1729 (<IBB: roomID, roomType, mode).
func EncodeNeedRoomPassword(roomID uint32, roomType, mode uint8) []byte {
	w := NewWriter(6)
	w.WriteU32(roomID)
	w.WriteU8(roomType)
	w.WriteU8(mode)
	return EncodeFrame(MsgSNeedRoomPassword, w.Bytes())
}

// EncodeReturnLobby builds S1017 with an empty payload.
func EncodeReturnLobby() []byte {
	return EncodeFrame(MsgSReturnLobby, nil)
}

// EncodeRoomsV1Frame marshals v as UTF-8 JSON prefixed by <H byte length inside a msgID frame.
func EncodeRoomsV1Frame(msgID uint16, v any) ([]byte, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, fmt.Errorf("marshal rooms-v1 JSON: %w", err)
	}
	maxLen := RoomsV1MaxReplyBytes
	if msgID == MsgCRoomsV1Request {
		maxLen = RoomsV1MaxRequestBytes
	}
	if len(raw) == 0 || len(raw) > maxLen {
		return nil, fmt.Errorf("rooms-v1 JSON length %d out of range (1..%d)", len(raw), maxLen)
	}
	payload := make([]byte, 2+len(raw))
	binary.LittleEndian.PutUint16(payload[:2], uint16(len(raw)))
	copy(payload[2:], raw)
	return EncodeFrame(msgID, payload), nil
}

// DecodeRoomsV1Payload validates <H length prefix and returns the raw JSON body slice.
func DecodeRoomsV1Payload(payload []byte, maxBytes int) ([]byte, error) {
	if len(payload) < 2 {
		return nil, errors.New("truncated rooms-v1 payload")
	}
	size := int(binary.LittleEndian.Uint16(payload[:2]))
	if size <= 0 || size > maxBytes || len(payload) < size+2 || !AllZeroBytes(payload[size+2:]) {
		return nil, fmt.Errorf("rooms-v1 length mismatch: declared=%d actual=%d max=%d", size, len(payload)-2, maxBytes)
	}
	body := payload[2 : size+2]
	if !json.Valid(body) {
		return nil, errors.New("invalid JSON in rooms-v1 payload")
	}
	return body, nil
}
