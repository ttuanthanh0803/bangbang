package protocol

import "errors"

// SettleTypeRoulette is SETTLE_TYPE.ST_ROULETTE (9) dispatched by ItemManager.onNotifySettleAward.
const SettleTypeRoulette uint32 = 9

// FuncNotifyUIType constants for C354 / C355.
const (
	FuncNotifyUIRollDragonBoat uint32 = 4
)

// RouletteAwardEntry represents one record in S1515 NotifyRouletteAwardList.OneSvrAward.
type RouletteAwardEntry struct {
	Name    string
	RollID  uint32
	Count   int32
	TimeSec uint32
}

// DecodeRequestRoulette parses C161 RequestRoulette (<IB, 5 bytes + optional zero padding).
func DecodeRequestRoulette(payload []byte) (rollType uint32, batch uint8, err error) {
	r := NewReader(payload)
	rollType, err = r.ReadU32()
	if err != nil {
		return 0, 0, errors.New("invalid C161 rollType")
	}
	batch, err = r.ReadU8()
	if err != nil {
		return 0, 0, errors.New("invalid C161 batch")
	}
	if !AllZeroBytes(r.RemainingBytes()) {
		return 0, 0, errors.New("invalid C161 trailing bytes")
	}
	if batch > 1 {
		return 0, 0, errors.New("invalid C161 batch flag")
	}
	return rollType, batch, nil
}

// DecodeRequestRouletteAwardList parses C554 RequestRouletteAwardList (<I, 4 bytes + optional zero padding).
func DecodeRequestRouletteAwardList(payload []byte) (uint32, error) {
	r := NewReader(payload)
	rollType, err := r.ReadU32()
	if err != nil {
		return 0, errors.New("invalid C554 rollType")
	}
	if !AllZeroBytes(r.RemainingBytes()) {
		return 0, errors.New("invalid C554 trailing bytes")
	}
	return rollType, nil
}

// DecodeFuncNotifyUI parses C354/C355 Open/CloseFuncNotifyUIMessage (<I, 4 bytes + optional zero padding).
func DecodeFuncNotifyUI(payload []byte) (uint32, error) {
	r := NewReader(payload)
	uiType, err := r.ReadU32()
	if err != nil {
		return 0, errors.New("invalid func notify UI type")
	}
	if !AllZeroBytes(r.RemainingBytes()) {
		return 0, errors.New("invalid func notify UI trailing bytes")
	}
	return uiType, nil
}

// EncodeNotifyRouletteRet encodes S1107 NotifyRouletteRet (<II).
func EncodeNotifyRouletteRet(outID, inID uint32) []byte {
	w := NewWriter(8)
	w.WriteU32(outID)
	w.WriteU32(inID)
	return EncodeFrame(MsgSNotifyRouletteRet, w.Bytes())
}

// EncodeNotifyRouletteCount encodes S1030 NotifyRouletteCount (<III).
func EncodeNotifyRouletteCount(rlteType, count, stageCount uint32) []byte {
	w := NewWriter(12)
	w.WriteU32(rlteType)
	w.WriteU32(count)
	w.WriteU32(stageCount)
	return EncodeFrame(MsgSNotifyRouletteCount, w.Bytes())
}

// EncodeNotifyRouletteAwardList encodes S1515 NotifyRouletteAwardList.
func EncodeNotifyRouletteAwardList(rlteType uint32, entries []RouletteAwardEntry) []byte {
	w := NewWriter(8 + len(entries)*32)
	w.WriteU32(rlteType)
	w.WriteU16(uint16(len(entries)))
	for _, e := range entries {
		w.WritePString(e.Name)
		w.WriteU32(e.RollID)
		w.WriteI32(e.Count)
		w.WriteU32(e.TimeSec)
	}
	return EncodeFrame(MsgSNotifyRouletteAwardList, w.Bytes())
}

// EncodeNotifyGlobalRouletteGiftNum encodes S4223 NotifyGlobalRouletteGiftNum (<I).
func EncodeNotifyGlobalRouletteGiftNum(gift uint32) []byte {
	w := NewWriter(4)
	w.WriteU32(gift)
	return EncodeFrame(MsgSNotifyGlobalRouletteGiftNum, w.Bytes())
}
