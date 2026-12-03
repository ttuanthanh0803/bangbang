package modes

import (
	"encoding/binary"
	"errors"

	"github.com/bangbang/server-go/internal/protocol"
)

const (
	// MsgCBuyThew is the native Sixcube request opcode for buying PvE stamina (C78).
	MsgCBuyThew uint16 = 78
	// MsgSNotifyThew is the native Sixcube notification opcode for PvE stamina (S1027).
	MsgSNotifyThew uint16 = 1027

	PvEStaminaCashCoin = 1 // CurrencyTool: COIN_CASH (Xu)
	PvEStaminaPrice    = 1 // 1 Xu per purchase
	PvEStaminaGain     = 100
	PvEStaminaMaxThew  = 32767
)

var (
	// ErrInvalidBuyThewPayload indicates malformed or non-standard C78 coin vector.
	ErrInvalidBuyThewPayload = errors.New("Mỗi lần mua 100 thể lực giá 1 xu vàng.")
	// ErrBuyThewInRestrictedState indicates player is in battle, tank selection, or active room.
	ErrBuyThewInRestrictedState = errors.New("Chỉ mua thể lực ở sảnh hoặc phòng chờ.")
	// ErrInsufficientXuForThew indicates player has less than 1 Xu.
	ErrInsufficientXuForThew = errors.New("Bạn không đủ 1 xu vàng để mua 100 thể lực.")
	// ErrThewNearNativeLimit indicates thew or thew_buy would exceed int16 max (32767).
	ErrThewNearNativeLimit = errors.New("Thể lực đã gần giới hạn native (32767); chưa trừ xu.")
)

// ParseBuyThewPayload validates the 10-byte C78 payload (<HIi: count=1, coinType=1, price=1).
func ParseBuyThewPayload(payload []byte) error {
	if len(payload) != 10 {
		return ErrInvalidBuyThewPayload
	}
	count := binary.LittleEndian.Uint16(payload[0:2])
	coinType := int32(binary.LittleEndian.Uint32(payload[2:6]))
	price := int32(binary.LittleEndian.Uint32(payload[6:10]))
	if count != 1 || coinType != PvEStaminaCashCoin || price != PvEStaminaPrice {
		return ErrInvalidBuyThewPayload
	}
	return nil
}

// EncodeNotifyThew encodes S1027 (<iii: thew, thew_buy, thew_vip) as a standalone Sixcube frame.
func EncodeNotifyThew(thew, thewBuy, thewVIP int32) []byte {
	w := protocol.NewWriter(12)
	w.WriteI32(thew)
	w.WriteI32(thewBuy)
	w.WriteI32(thewVIP)
	return protocol.EncodeFrame(MsgSNotifyThew, w.Bytes())
}
