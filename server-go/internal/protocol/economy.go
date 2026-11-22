package protocol

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
)

const (
	// ShopV1MaxRequestBytes caps C60008 JSON body length matching normal_shop.py MAX_REQUEST_BYTES.
	ShopV1MaxRequestBytes = 32768
	// ShopV1MaxReplyBytes caps S60009 JSON body length matching normal_shop.py MAX_REPLY_BYTES.
	ShopV1MaxReplyBytes = 60000
	// CosmeticGoodsBase offsets template IDs in C250 / goodsshopquery.php.
	CosmeticGoodsBase = 70_000_000
	// CosmeticSilverCoin is Sixcube's COIN_GOLDEN (silver) ID = 2.
	CosmeticSilverCoin = 2
	// CosmeticFixedPrice is the permanent avatar/decorate purchase price in silver.
	CosmeticFixedPrice = 100
)

// EncodeCurrencyUpdate builds S1039 (<HH6i: 2, 0, gold, silver, voucher, honor, crystal, presentPoint).
func EncodeCurrencyUpdate(currencies [6]int32) []byte {
	w := NewWriter(28)
	w.WriteU16(2)
	w.WriteU16(0)
	for _, c := range currencies {
		w.WriteI32(c)
	}
	return EncodeFrame(MsgSCurrencyUpdate, w.Bytes())
}

// EncodeAvatarUpdate builds S1023 (<I: avatarID).
func EncodeAvatarUpdate(avatarID uint32) []byte {
	w := NewWriter(4)
	w.WriteU32(avatarID)
	return EncodeFrame(MsgSAvatarUpdate, w.Bytes())
}

// EncodeDecorateUpdate builds S85 (<BIH: 1, decorateID, 0) for background swap notifications.
func EncodeDecorateUpdate(decorateID uint32) []byte {
	w := NewWriter(7)
	w.WriteU8(1)
	w.WriteU32(decorateID)
	w.WriteU16(0)
	return EncodeFrame(MsgSRankAttrUpdate, w.Bytes())
}

// EncodeShopV1Reply serializes a JSON reply envelope as S60009 (<H length prefix + JSON).
func EncodeShopV1Reply(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	raw := bytes.TrimRight(buf.Bytes(), "\n")
	if len(raw) > ShopV1MaxReplyBytes {
		return nil, errors.New("kết quả vượt giới hạn gói tin; chưa thay đổi tiền hoặc vật phẩm")
	}
	body := make([]byte, 2+len(raw))
	binary.LittleEndian.PutUint16(body[:2], uint16(len(raw)))
	copy(body[2:], raw)
	return EncodeFrame(MsgSShopV1Reply, body), nil
}

// DecodeShopV1Payload validates a C60008 <H+JSON envelope matching normal_shop.decode_request.
func DecodeShopV1Payload(body []byte) ([]byte, error) {
	if len(body) < 2 || len(body) > ShopV1MaxRequestBytes+2 {
		return nil, errors.New("chiều dài gói shop không hợp lệ")
	}
	declared := int(binary.LittleEndian.Uint16(body[:2]))
	if declared != len(body)-2 {
		return nil, errors.New("chiều dài gói shop không khớp")
	}
	return body[2:], nil
}

// DecodeCosmeticBuy validates C250 payload matching server/app/economy/cosmetic_shop.py::_buy.
func DecodeCosmeticBuy(payload []byte) (uint32, error) {
	if len(payload) < 22 {
		return 0, errors.New("yêu cầu shop không hợp lệ")
	}
	r := NewReader(payload)
	kind, err := r.ReadI32()
	if err != nil {
		return 0, err
	}
	goods, err := r.ReadU32()
	if err != nil {
		return 0, err
	}
	coin, err := r.ReadU32()
	if err != nil {
		return 0, err
	}
	price, err := r.ReadI32()
	if err != nil {
		return 0, err
	}
	count, err := r.ReadI32()
	if err != nil {
		return 0, err
	}
	n, err := r.ReadU16()
	if err != nil || n > 6 {
		return 0, errors.New("yêu cầu mua không hợp lệ")
	}
	if err := checkTrailerPadding(payload, 22+int(n)*8); err != nil {
		return 0, err
	}
	coins := make(map[uint32]int32, n)
	for i := 0; i < int(n); i++ {
		key, err := r.ReadU32()
		if err != nil {
			return 0, err
		}
		val, err := r.ReadI32()
		if err != nil {
			return 0, err
		}
		if _, dup := coins[key]; dup || key < 1 || key > 6 || val < 0 {
			return 0, errors.New("yêu cầu thanh toán không hợp lệ")
		}
		coins[key] = val
	}
	otherPaid := false
	for k, v := range coins {
		if k != CosmeticSilverCoin && v != 0 {
			otherPaid = true
			break
		}
	}
	if kind != 1 || coin != CosmeticSilverCoin || price != CosmeticFixedPrice || count != 1 || coins[CosmeticSilverCoin] != CosmeticFixedPrice || otherPaid {
		return 0, errors.New("mỗi avatar/nền mua một lần, giá 100 bạc và sở hữu vĩnh viễn")
	}
	if goods <= CosmeticGoodsBase {
		return 0, errors.New("mã avatar/nền không hợp lệ")
	}
	return goods - CosmeticGoodsBase, nil
}

// DecodeCosmeticUse validates C153 payload matching server/app/economy/cosmetic_shop.py::_use.
func DecodeCosmeticUse(payload []byte, charUUID string) (uint32, int16, error) {
	r := NewReader(payload)
	container, err := r.ReadU32()
	if err != nil {
		return 0, 0, err
	}
	slot, err := r.ReadI16()
	if err != nil {
		return 0, 0, err
	}
	targetLen, err := r.ReadU16()
	if err != nil || targetLen > 200 {
		return 0, 0, errors.New("yêu cầu sử dụng không hợp lệ")
	}
	targetBytes, err := r.ReadBytes(int(targetLen))
	if err != nil {
		return 0, 0, errors.New("yêu cầu sử dụng không hợp lệ")
	}
	count, err := r.ReadI32()
	if err != nil {
		return 0, 0, err
	}
	autoUse, err := r.ReadU8()
	if err != nil {
		return 0, 0, err
	}
	end := 13 + int(targetLen)
	if err := checkTrailerPadding(payload, end); err != nil {
		return 0, 0, err
	}
	target := string(targetBytes)
	minSlot := int16(0)
	if container == 7 {
		minSlot = -1
	}
	if (container != 4 && container != 7) || slot < minSlot || (count != 0 && count != 1) || autoUse != 0 || (target != "" && target != charUUID) {
		return 0, 0, errors.New("chỉ hỗ trợ chọn avatar/nền đã sở hữu cho nhân vật của bạn")
	}
	return container, slot, nil
}

func checkTrailerPadding(payload []byte, end int) error {
	if len(payload) < end {
		return fmt.Errorf("truncated payload: got %d bytes, want >= %d", len(payload), end)
	}
	rem := len(payload) - end
	if rem != 0 && rem != ((-(6 + end)%8)+8)%8 {
		return errors.New("yêu cầu shop không hợp lệ")
	}
	for _, b := range payload[end:] {
		if b != 0 {
			return errors.New("yêu cầu shop không hợp lệ")
		}
	}
	return nil
}
