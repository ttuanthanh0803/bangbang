package protocol

import (
	"encoding/binary"
	"errors"
	"fmt"
)

// GarageTank mirrors all 22 native Sixcube NotifyTankList record fields in wire order.
type GarageTank struct {
	UUID            string `json:"uuid"`
	TankID          uint32 `json:"tank_id"`
	Level           uint8  `json:"level"`
	Exp             uint32 `json:"n_exp"`
	ExtFlag         uint32 `json:"ext_flag"`
	StthLevel       uint8  `json:"stth_level"`
	ExternalID      uint32 `json:"external_id"`
	WarCount        uint32 `json:"war_count"`
	WeekWarCount    uint32 `json:"week_war_count"`
	ContType        uint8  `json:"cont_type"`
	CashHire        uint8  `json:"cash_hire"`
	CoinHire        uint8  `json:"coin_hire"`
	ExistTime       uint32 `json:"exist_time"`
	HaloID          uint32 `json:"halo_id"`
	SkinFrameType   uint8  `json:"skin_frame_type"`
	OwnTime         uint32 `json:"own_time"`
	StthCount       uint8  `json:"stth_count"`
	ComSkillID      uint32 `json:"com_skill_id"`
	CrystalSchemeID uint8  `json:"crystal_scheme_id"`
	TalPageUUID     string `json:"tal_page_uuid"`
	ProfVal         uint32 `json:"prof_val"`
	BattleGains     int32  `json:"battle_gains"`
}

// InventoryItem mirrors the wire schema of one container item in S1100.
type InventoryItem struct {
	UUID       string `json:"uuid"`
	TemplateID uint32 `json:"template_id"`
	LifeTime   uint32 `json:"life_time"`
	ExtFlag    uint32 `json:"ext_flag"`
	Count      int32  `json:"count"`
	Level      uint8  `json:"level"`
	UpLevel    uint8  `json:"up_level"`
	Exp        int32  `json:"exp"`
	Rank       uint8  `json:"rank"`
	UpCost     int32  `json:"up_cost"`
	RankCost   int32  `json:"rank_cost"`
	CreateTime uint32 `json:"create_time"`
	SlotNo     int16  `json:"slot_no"`
}

// EncodeVersionOK builds S903 (0x0387) with 0x0000 payload.
func EncodeVersionOK() []byte {
	return EncodeFrame(MsgSVersionOK, []byte{0x00, 0x00})
}

// EncodeAuthOK builds S901 (<4I: gameToken, expiresSec, flag, charID).
func EncodeAuthOK(gameToken, expiresSec, flag, charID uint32) []byte {
	w := NewWriter(16)
	w.WriteU32(gameToken)
	w.WriteU32(expiresSec)
	w.WriteU32(flag)
	w.WriteU32(charID)
	return EncodeFrame(MsgSAuthOK, w.Bytes())
}

// EncodeAuthError builds S902 (<iI code, openTime + pstr message) matching sixcube_server.py:920.
func EncodeAuthError(code uint32, message string) []byte {
	w := NewWriter(10 + len(message))
	w.WriteI32(int32(code))
	w.WriteU32(0)
	w.WritePString(message)
	return EncodeFrame(MsgSAuthError, w.Bytes())
}

// EncodeServerList builds S906 (0x038A) matching sixcube_packets.py::build_server_list.
func EncodeServerList(host string, port uint16, nowSec uint32) []byte {
	w := NewWriter(64)
	w.WriteU16(1)
	w.WriteU32(299001)
	w.WritePString("Private-01")
	w.WritePString(host)
	w.WriteU16(port)
	w.WritePString(host)
	w.WriteU16(port)
	w.WriteU16(0)
	w.WriteU32(nowSec)
	w.WriteU32(0)
	return EncodeFrame(MsgSServerList, w.Bytes())
}

// EncodeTick builds S1003 (<QI: UTC ms, UTC sec).
func EncodeTick(nowMS uint64) []byte {
	w := NewWriter(12)
	w.WriteU64(nowMS)
	w.WriteU32(uint32(nowMS / 1000))
	return EncodeFrame(MsgSPingReply, w.Bytes())
}

// EncodeCharPickApproved builds S1008 (_pstr(charUUID)).
func EncodeCharPickApproved(charUUID string) []byte {
	w := NewWriter(2 + len(charUUID))
	w.WritePString(charUUID)
	return EncodeFrame(MsgSCharPickApproved, w.Bytes())
}

// EncodeNotifyAddLevel builds S1019 (<IIB: charID, level, levelType).
func EncodeNotifyAddLevel(charID, level uint32, levelType uint8) []byte {
	w := NewWriter(9)
	w.WriteU32(charID)
	w.WriteU32(level)
	w.WriteU8(levelType)
	return EncodeFrame(MsgSNotifyAddLevel, w.Bytes())
}

// EncodeNotifyCharExp builds S1020 (<IiB: totalExp, addExp, levelType).
func EncodeNotifyCharExp(totalExp uint32, addExp int32, levelType uint8) []byte {
	w := NewWriter(9)
	w.WriteU32(totalExp)
	w.WriteI32(addExp)
	w.WriteU8(levelType)
	return EncodeFrame(MsgSNotifyCharExp, w.Bytes())
}

// EncodeChatConnected builds S3500 (0x0DAC) confirming CHAT connection.
func EncodeChatConnected() []byte {
	return EncodeFrame(MsgSChatConnected, []byte{0x01, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00})
}

// EncodeTip builds S1501 notification toast matching cosmetic_shop.tip.
func EncodeTip(reqMsgID uint32, message string) []byte {
	w := NewWriter(12 + len(message))
	w.WriteU32(reqMsgID)
	w.WriteI32(3997)
	w.WriteU16(1)
	w.WritePString(message)
	return EncodeFrame(MsgSTip, w.Bytes())
}

// EncodeHallDisplayList builds S1724 (0x06BC) hall room/scene display list.
func EncodeHallDisplayList(rooms, scenes [][]byte, site int32, roomType uint8) []byte {
	frame, err := EncodeHallDisplayListSafe(rooms, scenes, site, roomType)
	if err != nil {
		panic(fmt.Sprintf("sixcube frame too large: %v", err))
	}
	return frame
}

// EncodeHallDisplayListSafe builds S1724 (0x06BC) hall room/scene display list, returning
// ErrFrameTooLarge instead of panicking if the encoded frame exceeds MaxFrameSize.
func EncodeHallDisplayListSafe(rooms, scenes [][]byte, site int32, roomType uint8) ([]byte, error) {
	w := NewWriter(32)
	w.WriteU16(uint16(len(rooms)))
	for _, r := range rooms {
		w.WriteBytes(r)
	}
	w.WriteU16(uint16(len(scenes)))
	for _, s := range scenes {
		w.WriteBytes(s)
	}
	w.WriteI32(site)
	w.WriteU8(roomType)
	return EncodeFrameSafe(MsgSHallDisplayList, w.Bytes())
}

// EncodeGaragePayload encodes S1150 NotifyTankList body from tank records and trailer bytes.
func EncodeGaragePayload(tanks []GarageTank, trailer []byte) []byte {
	w := NewWriter(2 + len(tanks)*72 + len(trailer))
	w.WriteU16(uint16(len(tanks)))
	for _, t := range tanks {
		w.WritePString(t.UUID)
		w.WriteU32(t.TankID)
		w.WriteU8(t.Level)
		w.WriteU32(t.Exp)
		w.WriteU32(t.ExtFlag)
		w.WriteU8(t.StthLevel)
		w.WriteU32(t.ExternalID)
		w.WriteU32(t.WarCount)
		w.WriteU32(t.WeekWarCount)
		w.WriteU8(t.ContType)
		w.WriteU8(t.CashHire)
		w.WriteU8(t.CoinHire)
		w.WriteU32(t.ExistTime)
		w.WriteU32(t.HaloID)
		w.WriteU8(t.SkinFrameType)
		w.WriteU32(t.OwnTime)
		w.WriteU8(t.StthCount)
		w.WriteU32(t.ComSkillID)
		w.WriteU8(t.CrystalSchemeID)
		w.WritePString(t.TalPageUUID)
		w.WriteU32(t.ProfVal)
		w.WriteI32(t.BattleGains)
	}
	w.WriteBytes(trailer)
	return w.Bytes()
}

// ParseGaragePayload decodes an S1150 NotifyTankList body into tank records and trailer suffix.
func ParseGaragePayload(payload []byte) ([]GarageTank, []byte, error) {
	r := NewReader(payload)
	count, err := r.ReadU16()
	if err != nil {
		return nil, nil, err
	}
	tanks := make([]GarageTank, 0, count)
	for i := 0; i < int(count); i++ {
		var t GarageTank
		if t.UUID, err = r.ReadPString(); err != nil {
			return nil, nil, err
		}
		if t.TankID, err = r.ReadU32(); err != nil {
			return nil, nil, err
		}
		if t.Level, err = r.ReadU8(); err != nil {
			return nil, nil, err
		}
		if t.Exp, err = r.ReadU32(); err != nil {
			return nil, nil, err
		}
		if t.ExtFlag, err = r.ReadU32(); err != nil {
			return nil, nil, err
		}
		if t.StthLevel, err = r.ReadU8(); err != nil {
			return nil, nil, err
		}
		if t.ExternalID, err = r.ReadU32(); err != nil {
			return nil, nil, err
		}
		if t.WarCount, err = r.ReadU32(); err != nil {
			return nil, nil, err
		}
		if t.WeekWarCount, err = r.ReadU32(); err != nil {
			return nil, nil, err
		}
		if t.ContType, err = r.ReadU8(); err != nil {
			return nil, nil, err
		}
		if t.CashHire, err = r.ReadU8(); err != nil {
			return nil, nil, err
		}
		if t.CoinHire, err = r.ReadU8(); err != nil {
			return nil, nil, err
		}
		if t.ExistTime, err = r.ReadU32(); err != nil {
			return nil, nil, err
		}
		if t.HaloID, err = r.ReadU32(); err != nil {
			return nil, nil, err
		}
		if t.SkinFrameType, err = r.ReadU8(); err != nil {
			return nil, nil, err
		}
		if t.OwnTime, err = r.ReadU32(); err != nil {
			return nil, nil, err
		}
		if t.StthCount, err = r.ReadU8(); err != nil {
			return nil, nil, err
		}
		if t.ComSkillID, err = r.ReadU32(); err != nil {
			return nil, nil, err
		}
		if t.CrystalSchemeID, err = r.ReadU8(); err != nil {
			return nil, nil, err
		}
		if t.TalPageUUID, err = r.ReadPString(); err != nil {
			return nil, nil, err
		}
		if t.ProfVal, err = r.ReadU32(); err != nil {
			return nil, nil, err
		}
		if t.BattleGains, err = r.ReadI32(); err != nil {
			return nil, nil, err
		}
		tanks = append(tanks, t)
	}
	trailer, err := r.ReadBytes(r.Remaining())
	if err != nil {
		return nil, nil, err
	}
	if len(trailer) < 2 {
		return nil, nil, fmt.Errorf("invalid NotifyTankList trailer length: %d", len(trailer))
	}
	return tanks, trailer, nil
}

// WriteInventoryItem writes a single ITEM_INSTANCE record to w.
func WriteInventoryItem(w *Writer, it InventoryItem) {
	w.WritePString(it.UUID)
	w.WriteU32(it.TemplateID)
	w.WriteU32(it.LifeTime)
	w.WriteU32(it.ExtFlag)
	w.WriteI32(it.Count)
	w.WriteU8(it.Level)
	w.WriteU8(it.UpLevel)
	w.WriteI32(it.Exp)
	w.WriteU8(it.Rank)
	w.WriteI32(it.UpCost)
	w.WriteI32(it.RankCost)
	w.WriteU32(it.CreateTime)
	w.WriteI16(it.SlotNo)
}

// EncodeInventoryList encodes S1100 body (<IH container, count + items + u8 notifyType).
func EncodeInventoryList(container uint32, items []InventoryItem, notifyType uint8) []byte {
	w := NewWriter(7 + len(items)*48)
	w.WriteU32(container)
	w.WriteU16(uint16(len(items)))
	for _, it := range items {
		WriteInventoryItem(w, it)
	}
	w.WriteU8(notifyType)
	return w.Bytes()
}

// ParseInventoryList decodes an S1100 payload into container ID, items, and notifyType.
func ParseInventoryList(payload []byte) (uint32, []InventoryItem, uint8, error) {
	r := NewReader(payload)
	container, err := r.ReadU32()
	if err != nil {
		return 0, nil, 0, err
	}
	count, err := r.ReadU16()
	if err != nil {
		return 0, nil, 0, err
	}
	items := make([]InventoryItem, 0, count)
	for i := 0; i < int(count); i++ {
		var it InventoryItem
		if it.UUID, err = r.ReadPString(); err != nil {
			return 0, nil, 0, err
		}
		if it.TemplateID, err = r.ReadU32(); err != nil {
			return 0, nil, 0, err
		}
		if it.LifeTime, err = r.ReadU32(); err != nil {
			return 0, nil, 0, err
		}
		if it.ExtFlag, err = r.ReadU32(); err != nil {
			return 0, nil, 0, err
		}
		if it.Count, err = r.ReadI32(); err != nil {
			return 0, nil, 0, err
		}
		if it.Level, err = r.ReadU8(); err != nil {
			return 0, nil, 0, err
		}
		if it.UpLevel, err = r.ReadU8(); err != nil {
			return 0, nil, 0, err
		}
		if it.Exp, err = r.ReadI32(); err != nil {
			return 0, nil, 0, err
		}
		if it.Rank, err = r.ReadU8(); err != nil {
			return 0, nil, 0, err
		}
		if it.UpCost, err = r.ReadI32(); err != nil {
			return 0, nil, 0, err
		}
		if it.RankCost, err = r.ReadI32(); err != nil {
			return 0, nil, 0, err
		}
		if it.CreateTime, err = r.ReadU32(); err != nil {
			return 0, nil, 0, err
		}
		if it.SlotNo, err = r.ReadI16(); err != nil {
			return 0, nil, 0, err
		}
		items = append(items, it)
	}
	notifyType, err := r.ReadU8()
	if err != nil {
		return 0, nil, 0, err
	}
	if r.Remaining() != 0 {
		return 0, nil, 0, errors.New("unexpected trailing bytes in S1100 payload")
	}
	return container, items, notifyType, nil
}

// FrameMsgID extracts msgID from a complete Sixcube wire frame or returns 0 if invalid.
func FrameMsgID(frame []byte) uint16 {
	if len(frame) < HeaderSize {
		return 0
	}
	return binary.LittleEndian.Uint16(frame[2:4])
}
