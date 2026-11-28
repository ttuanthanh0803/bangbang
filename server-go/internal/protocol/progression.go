package protocol

import (
	"errors"
	"fmt"
)

// AwardEntry describes one rewarded item row inside S1104 NotifySettleAward.
type AwardEntry struct {
	TemplateID uint32
	Count      int32
}

// CrystalBoardView describes one 30-slot crystal page for S1455/S1454.
type CrystalBoardView struct {
	ID    uint32
	Name  string
	Items [30]uint32
}

// EncodeTankInstancePayload encodes a single 22-field GarageTank binary record
// matching storage_import.tank_instance_payload and EncodeGaragePayload.
func EncodeTankInstancePayload(t GarageTank) []byte {
	w := NewWriter(72)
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
	return w.Bytes()
}

// EncodeTankUpdate builds S1151 (tank_instance_payload + u8 op).
func EncodeTankUpdate(t GarageTank, op uint8) []byte {
	body := EncodeTankInstancePayload(t)
	out := make([]byte, len(body)+1)
	copy(out, body)
	out[len(body)] = op
	return EncodeFrame(MsgSTankUpdate, out)
}

// EncodeTankUpgradeFail builds S1153 (pstr(tankUUID) + <I code).
func EncodeTankUpgradeFail(tankUUID string, code uint32) []byte {
	w := NewWriter(6 + len(tankUUID))
	w.WritePString(tankUUID)
	w.WriteU32(code)
	return EncodeFrame(MsgSTankUpgradeFail, w.Bytes())
}

// EncodeTankHaloResult builds S1160 (<B ok + pstr(tankUUID) + <I haloID).
func EncodeTankHaloResult(ok bool, tankUUID string, haloID uint32) []byte {
	w := NewWriter(7 + len(tankUUID))
	if ok {
		w.WriteU8(1)
	} else {
		w.WriteU8(0)
	}
	w.WritePString(tankUUID)
	w.WriteU32(haloID)
	return EncodeFrame(MsgSTankHaloResult, w.Bytes())
}

// EncodeMilitaryStarUpdate builds S85 (<BIH: 27, stars, 0) matching military_rank.update_packet.
func EncodeMilitaryStarUpdate(stars uint32) []byte {
	w := NewWriter(7)
	w.WriteU8(27)
	w.WriteU32(stars)
	w.WriteU16(0)
	return EncodeFrame(MsgSRankAttrUpdate, w.Bytes())
}

// EncodeInventoryDelete builds S1103 (<IH container,count + slots + <H count + pstr uuids).
func EncodeInventoryDelete(container uint32, slots []int16, uuids []string) []byte {
	w := NewWriter(8 + len(slots)*2 + len(uuids)*32)
	w.WriteU32(container)
	w.WriteU16(uint16(len(slots)))
	for _, s := range slots {
		w.WriteI16(s)
	}
	w.WriteU16(uint16(len(uuids)))
	for _, u := range uuids {
		w.WritePString(u)
	}
	return EncodeFrame(MsgSInventoryDelete, w.Bytes())
}

// SettleAwardInfo represents full S1104 settle award details.
type SettleAwardInfo struct {
	OpType   uint32
	Cash     int32
	Gift     int32
	Golden   int32
	Glory    int32
	Entries  []AwardEntry
	TankIDs  []uint32
	Exp      int32
	Fizz     uint16
	IsShow   uint8
	ExtInfo  uint32
}

// EncodeSettleAwardFull builds S1104 NotifySettleAward with all supported fields.
func EncodeSettleAwardFull(info SettleAwardInfo) []byte {
	itemVecCount := uint16(0)
	if len(info.Entries) > 0 {
		itemVecCount = 1
	}
	w := NewWriter(36 + len(info.Entries)*8 + len(info.TankIDs)*4)
	w.WriteU32(info.OpType)
	w.WriteI32(info.Cash)
	w.WriteI32(info.Gift)
	w.WriteI32(info.Golden)
	w.WriteI32(info.Glory)
	w.WriteU16(itemVecCount)
	if itemVecCount > 0 {
		w.WriteU32(0) // m_nType = 0 (BATTLE_ST_BASE)
		w.WriteU16(uint16(len(info.Entries)))
		for _, e := range info.Entries {
			w.WriteU32(e.TemplateID)
			w.WriteI32(e.Count)
		}
	}
	w.WriteU16(uint16(len(info.TankIDs)))
	for _, tid := range info.TankIDs {
		w.WriteU32(tid)
	}
	w.WriteI32(info.Exp)
	w.WriteU16(info.Fizz)
	w.WriteU8(info.IsShow)
	w.WriteU32(info.ExtInfo)
	return EncodeFrame(MsgSSettleAward, w.Bytes())
}

// EncodeSettleAward builds S1104 NotifySettleAward matching crystals.award_packet.
func EncodeSettleAward(kind uint32, entries []AwardEntry) []byte {
	return EncodeSettleAwardFull(SettleAwardInfo{
		OpType:  kind,
		Entries: entries,
		IsShow:  1,
	})
}

// EncodeBoosterActive builds S1056 (pstr(activeUUID)).
func EncodeBoosterActive(uuid string) []byte {
	w := NewWriter(2 + len(uuid))
	w.WritePString(uuid)
	return EncodeFrame(MsgSBoosterActive, w.Bytes())
}

// EncodeBoosterResult builds S1106 (<IBI + pstr(uuid) + <ii).
func EncodeBoosterResult(action uint32, success bool, uuid string, oldVal, newVal int32) []byte {
	w := NewWriter(19 + len(uuid))
	w.WriteU32(action)
	if success {
		w.WriteU8(1)
	} else {
		w.WriteU8(0)
	}
	w.WriteU32(0)
	w.WritePString(uuid)
	w.WriteI32(oldVal)
	w.WriteI32(newVal)
	return EncodeFrame(MsgSBoosterResult, w.Bytes())
}

// EncodeCrystalLimit builds S1045 (<HIiIi: 2, 284, r0%5, 285, r1%5).
func EncodeCrystalLimit(rolls0, rolls1 int32) []byte {
	w := NewWriter(18)
	w.WriteU16(2)
	w.WriteU32(284)
	w.WriteI32(((rolls0 % 5) + 5) % 5)
	w.WriteU32(285)
	w.WriteI32(((rolls1 % 5) + 5) % 5)
	return EncodeFrame(MsgSCrystalLimit, w.Bytes())
}

// EncodeCrystalBoardNames builds S1455 (<H count + each (<I id + pstr(name))).
func EncodeCrystalBoardNames(boards []CrystalBoardView) []byte {
	w := NewWriter(2 + len(boards)*24)
	w.WriteU16(uint16(len(boards)))
	for _, b := range boards {
		w.WriteU32(b.ID)
		w.WritePString(b.Name)
	}
	return EncodeFrame(MsgSCrystalBoardNames, w.Bytes())
}

// EncodeCrystalBoardDetails builds S1454 (<H count + each (<I id + 30*<I items)).
func EncodeCrystalBoardDetails(boards []CrystalBoardView) []byte {
	w := NewWriter(2 + len(boards)*124)
	w.WriteU16(uint16(len(boards)))
	for _, b := range boards {
		w.WriteU32(b.ID)
		for _, itemID := range b.Items {
			w.WriteU32(itemID)
		}
	}
	return EncodeFrame(MsgSCrystalBoardDetails, w.Bytes())
}

// EncodeStatusU32 builds a 4-byte <I response frame (e.g. S1456, S1457, S1459).
func EncodeStatusU32(msgID uint16, status uint32) []byte {
	w := NewWriter(4)
	w.WriteU32(status)
	return EncodeFrame(msgID, w.Bytes())
}

// DecodePStringChecked decodes a <H+utf8 string within maxLen bytes, checking bounds cleanly.
func DecodePStringChecked(r *Reader, maxLen int) (string, int, error) {
	n, err := r.ReadU16()
	if err != nil {
		return "", 0, err
	}
	if int(n) > maxLen {
		return "", 0, fmt.Errorf("string length %d exceeds max %d", n, maxLen)
	}
	b, err := r.ReadBytes(int(n))
	if err != nil {
		return "", 0, err
	}
	return string(b), 2 + int(n), nil
}

// CheckTrailingZeroPadding validates Sixcube's 8-byte trailer alignment invariant.
func CheckTrailingZeroPadding(payload []byte, consumed int) error {
	if len(payload) < consumed {
		return errors.New("truncated payload")
	}
	return checkTrailerPadding(payload, consumed)
}

// Skin chip & claim result codes matching Sixcube NotifySkinChipResult / NotifyGetTankSkinResult.
const (
	BuySkinChipOK          uint32 = 1
	BuySkinChipErr         uint32 = 5
	BuySkinChipOwned       uint32 = 6
	BuySkinChipLackCoin    uint32 = 7
	BuySkinChipNotOpen     uint32 = 8
	BuySkinChipCoinTypeErr uint32 = 9

	GetTankSkinOK          uint32 = 1
	GetTankSkinErr         uint32 = 5
	GetTankSkinNotComplete uint32 = 6
	GetTankSkinOwned       uint32 = 7
)

// TankSkinChipInfo represents one entry in S1163 NotifyTankSkinChipInfo.
type TankSkinChipInfo struct {
	SkinID   uint32
	Schedule uint32
}

// EncodeTankSkinChipInfo builds S1163 (<H count + each (<I skinID + <I schedule)).
func EncodeTankSkinChipInfo(chips []TankSkinChipInfo) []byte {
	w := NewWriter(2 + len(chips)*8)
	w.WriteU16(uint16(len(chips)))
	for _, c := range chips {
		w.WriteU32(c.SkinID)
		w.WriteU32(c.Schedule)
	}
	return EncodeFrame(MsgSTankSkinChipInfo, w.Bytes())
}

// EncodeSkinChipResult builds S1164 (<I result + <I skinID + <I schedule).
func EncodeSkinChipResult(result, skinID, schedule uint32) []byte {
	w := NewWriter(12)
	w.WriteU32(result)
	w.WriteU32(skinID)
	w.WriteU32(schedule)
	return EncodeFrame(MsgSSkinChipResult, w.Bytes())
}

// EncodeGetTankSkinResult builds S1165 (<I result + <I skinID).
func EncodeGetTankSkinResult(result, skinID uint32) []byte {
	w := NewWriter(8)
	w.WriteU32(result)
	w.WriteU32(skinID)
	return EncodeFrame(MsgSGetTankSkinResult, w.Bytes())
}

// EncodeRepeatGiveTankSkin builds S1185 (<I repeatItemID).
func EncodeRepeatGiveTankSkin(itemID uint32) []byte {
	w := NewWriter(4)
	w.WriteU32(itemID)
	return EncodeFrame(MsgSRepeatGiveTankSkin, w.Bytes())
}
