package protocol

import (
	"encoding/binary"
	"fmt"
)

const (
	// CharAttrGoldenPool is NotifyUpdateCharData.CHAR_GOLDEN_POOL_COUNT (9).
	CharAttrGoldenPool uint8 = 9
	// CharAttrVipLevel is NotifyUpdateCharData.CHAR_VIP_LEVEL (12).
	CharAttrVipLevel uint8 = 12

	// DrawGoldenPoolOK indicates successful golden pool withdrawal.
	DrawGoldenPoolOK uint32 = 0
	// DrawGoldenPoolNoGolden indicates empty golden pool.
	DrawGoldenPoolNoGolden uint32 = 11
	// DrawGoldenPoolNotVIP indicates caller does not have active VIP.
	DrawGoldenPoolNotVIP uint32 = 12
)

// EncodeCharAttrUint builds MsgSRankAttrUpdate (85 / NotifyUpdateCharData) for a uint32 attribute.
func EncodeCharAttrUint(attrType uint8, val uint32) []byte {
	w := NewWriter(7)
	w.WriteU8(attrType)
	w.WriteU32(val)
	w.WriteU16(0)
	return EncodeFrame(MsgSRankAttrUpdate, w.Bytes())
}

// EncodeNotifyVipChange encodes MsgSNotifyVipChange (1049: <6I, 24 bytes).
// All timestamps (endedUTC, superVipEndUTC) are UTC Unix seconds; addTimeSec fields are deltas added in this operation.
func EncodeNotifyVipChange(points, endedUTC, addTimeSec, todayAddPoints, superVipEndUTC, superVipAddTimeSec uint32) []byte {
	w := NewWriter(24)
	w.WriteU32(points)
	w.WriteU32(endedUTC)
	w.WriteU32(addTimeSec)
	w.WriteU32(todayAddPoints)
	w.WriteU32(superVipEndUTC)
	w.WriteU32(superVipAddTimeSec)
	return EncodeFrame(MsgSNotifyVipChange, w.Bytes())
}

// DecodeStageReapReward decodes C74 (RequestReapStageReward: <I [B]).
func DecodeStageReapReward(payload []byte) (stageID uint32, isShow uint8, err error) {
	if len(payload) < 4 {
		return 0, 0, fmt.Errorf("short stage reap payload: %d", len(payload))
	}
	stageID = binary.LittleEndian.Uint32(payload[0:4])
	isShow = 1
	if len(payload) >= 5 {
		isShow = payload[4]
	}
	return stageID, isShow, nil
}

// EncodeNotifyStageReward encodes MsgSNotifyStageReward (1306: <7I, 28 bytes).
func EncodeNotifyStageReward(stage, bReward, reaped, nextTime, getFlag, startLv, curStageVal uint32) []byte {
	w := NewWriter(28)
	w.WriteU32(stage)
	w.WriteU32(bReward)
	w.WriteU32(reaped)
	w.WriteU32(nextTime)
	w.WriteU32(getFlag)
	w.WriteU32(startLv)
	w.WriteU32(curStageVal)
	return EncodeFrame(MsgSNotifyStageReward, w.Bytes())
}

// EncodeNotifyStageReapResult encodes MsgSNotifyStageReapResult (1307: <II, 8 bytes).
func EncodeNotifyStageReapResult(result, stage uint32) []byte {
	w := NewWriter(8)
	w.WriteU32(result)
	w.WriteU32(stage)
	return EncodeFrame(MsgSNotifyStageReapResult, w.Bytes())
}

// EncodeNotifyStageCleared encodes MsgSNotifyStageCleared (1308: <II, 8 bytes).
func EncodeNotifyStageCleared(stage, charLv uint32) []byte {
	w := NewWriter(8)
	w.WriteU32(stage)
	w.WriteU32(charLv)
	return EncodeFrame(MsgSNotifyStageCleared, w.Bytes())
}

// EncodeDrawGoldenPoolResult encodes MsgSDrawGoldenPoolResult (1522: <II, 8 bytes).
func EncodeDrawGoldenPoolResult(result, count uint32) []byte {
	w := NewWriter(8)
	w.WriteU32(result)
	w.WriteU32(count)
	return EncodeFrame(MsgSDrawGoldenPoolResult, w.Bytes())
}

// EncodeSuperVipChargeInfoEmpty encodes an empty MsgSSuperVipChargeInfo (1052: uint16 count = 0).
func EncodeSuperVipChargeInfoEmpty() []byte {
	w := NewWriter(2)
	w.WriteU16(0)
	return EncodeFrame(MsgSSuperVipChargeInfo, w.Bytes())
}

// DecodeDrawGift decodes C164 (RequestDrawGift: <BI).
func DecodeDrawGift(payload []byte) (giftType uint8, level uint32, err error) {
	if len(payload) < 5 {
		return 0, 0, fmt.Errorf("short draw gift payload: %d", len(payload))
	}
	return payload[0], binary.LittleEndian.Uint32(payload[1:5]), nil
}

// EncodeDrawGiftResult encodes MsgSDrawGiftResult (1038: <BB + PString).
func EncodeDrawGiftResult(giftType, res uint8, errMsg string) []byte {
	w := NewWriter(4 + len(errMsg))
	w.WriteU8(giftType)
	w.WriteU8(res)
	w.WritePString(errMsg)
	return EncodeFrame(MsgSDrawGiftResult, w.Bytes())
}

// EncodeNotifyCashbackInfo encodes MsgSNotifyCashbackInfo (81: <II, 8 bytes).
func EncodeNotifyCashbackInfo(cashbackTimes, cashbackPicked uint32) []byte {
	w := NewWriter(8)
	w.WriteU32(cashbackTimes)
	w.WriteU32(cashbackPicked)
	return EncodeFrame(MsgSNotifyCashbackInfo, w.Bytes())
}
