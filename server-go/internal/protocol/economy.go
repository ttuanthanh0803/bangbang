package protocol

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"unicode/utf8"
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
	if declared <= 0 || declared > ShopV1MaxRequestBytes || len(body) < declared+2 || !AllZeroBytes(body[declared+2:]) {
		return nil, errors.New("chiều dài gói shop không khớp")
	}
	return body[2 : declared+2], nil
}

// BuyPacket is the decoded C250 shop purchase payload.
type BuyPacket struct {
	Kind  int32
	Goods uint32
	Coin  uint32
	Price int32
	Count int32
	Coins map[uint32]int32
}

// DecodeBuyPacket parses a C250 shop purchase payload matching cosmetic_shop._parse_buy_packet.
func DecodeBuyPacket(payload []byte) (BuyPacket, error) {
	if len(payload) < 22 {
		return BuyPacket{}, errors.New("Yêu cầu shop không hợp lệ.")
	}
	r := NewReader(payload)
	kind, err := r.ReadI32()
	if err != nil {
		return BuyPacket{}, errors.New("Yêu cầu shop không hợp lệ.")
	}
	goods, err := r.ReadU32()
	if err != nil {
		return BuyPacket{}, errors.New("Yêu cầu shop không hợp lệ.")
	}
	coin, err := r.ReadU32()
	if err != nil {
		return BuyPacket{}, errors.New("Yêu cầu shop không hợp lệ.")
	}
	price, err := r.ReadI32()
	if err != nil {
		return BuyPacket{}, errors.New("Yêu cầu shop không hợp lệ.")
	}
	count, err := r.ReadI32()
	if err != nil {
		return BuyPacket{}, errors.New("Yêu cầu shop không hợp lệ.")
	}
	n, err := r.ReadU16()
	if err != nil || n > 6 {
		return BuyPacket{}, errors.New("Yêu cầu mua không hợp lệ.")
	}
	if err := checkTrailerPadding(payload, 22+int(n)*8); err != nil {
		return BuyPacket{}, err
	}
	coins := make(map[uint32]int32, n)
	for i := 0; i < int(n); i++ {
		key, err := r.ReadU32()
		if err != nil {
			return BuyPacket{}, errors.New("Yêu cầu shop không hợp lệ.")
		}
		val, err := r.ReadI32()
		if err != nil {
			return BuyPacket{}, errors.New("Yêu cầu shop không hợp lệ.")
		}
		if _, dup := coins[key]; dup || key < 1 || key > 6 || val < 0 {
			return BuyPacket{}, errors.New("Yêu cầu thanh toán không hợp lệ.")
		}
		coins[key] = val
	}
	return BuyPacket{
		Kind:  kind,
		Goods: goods,
		Coin:  coin,
		Price: price,
		Count: count,
		Coins: coins,
	}, nil
}

// DecodeSaleItem parses C151 RequestSaleItem (<Ih: container, slot_no).
func DecodeSaleItem(payload []byte) (uint32, int16, error) {
	if len(payload) < 6 {
		return 0, 0, errors.New("Yêu cầu bán vật phẩm không hợp lệ.")
	}
	r := NewReader(payload)
	container, err := r.ReadU32()
	if err != nil {
		return 0, 0, errors.New("Yêu cầu bán vật phẩm không hợp lệ.")
	}
	slotNo, err := r.ReadI16()
	if err != nil {
		return 0, 0, errors.New("Yêu cầu bán vật phẩm không hợp lệ.")
	}
	if err := checkTrailerPadding(payload, 6); err != nil {
		return 0, 0, err
	}
	return container, slotNo, nil
}

// DecodeCleanUpCont parses C152 RequestCleanUpCont (<I: container).
func DecodeCleanUpCont(payload []byte) (uint32, error) {
	if len(payload) < 4 {
		return 0, errors.New("Yêu cầu sắp xếp túi không hợp lệ.")
	}
	r := NewReader(payload)
	container, err := r.ReadU32()
	if err != nil {
		return 0, errors.New("Yêu cầu sắp xếp túi không hợp lệ.")
	}
	if err := checkTrailerPadding(payload, 4); err != nil {
		return 0, err
	}
	return container, nil
}

// DecodeSplitItem parses C162 RequestSplitItem (<IH + <h*count: container, slots).
func DecodeSplitItem(payload []byte) (uint32, []int16, error) {
	if len(payload) < 6 {
		return 0, nil, errors.New("Yêu cầu tách vật phẩm không hợp lệ.")
	}
	r := NewReader(payload)
	container, err := r.ReadU32()
	if err != nil {
		return 0, nil, errors.New("Yêu cầu tách vật phẩm không hợp lệ.")
	}
	count, err := r.ReadU16()
	if err != nil || count == 0 || count > 135 {
		return 0, nil, errors.New("Yêu cầu tách vật phẩm không hợp lệ.")
	}
	need := 6 + 2*int(count)
	if len(payload) < need {
		return 0, nil, errors.New("Yêu cầu tách vật phẩm không hợp lệ.")
	}
	if err := checkTrailerPadding(payload, need); err != nil {
		return 0, nil, err
	}
	slots := make([]int16, 0, count)
	for i := 0; i < int(count); i++ {
		slotNo, err := r.ReadI16()
		if err != nil {
			return 0, nil, errors.New("Yêu cầu tách vật phẩm không hợp lệ.")
		}
		slots = append(slots, slotNo)
	}
	return container, slots, nil
}

// DecodeCosmeticBuy validates C250 payload matching server/app/economy/cosmetic_shop.py::_buy.
func DecodeCosmeticBuy(payload []byte) (uint32, error) {
	pkt, err := DecodeBuyPacket(payload)
	if err != nil {
		return 0, err
	}
	otherPaid := false
	for k, v := range pkt.Coins {
		if k != CosmeticSilverCoin && v != 0 {
			otherPaid = true
			break
		}
	}
	if pkt.Kind != 1 || pkt.Coin != CosmeticSilverCoin || pkt.Price != CosmeticFixedPrice || pkt.Count != 1 || pkt.Coins[CosmeticSilverCoin] != CosmeticFixedPrice || otherPaid {
		return 0, errors.New("Mỗi avatar/nền mua một lần, giá 100 bạc và sở hữu vĩnh viễn.")
	}
	if pkt.Goods <= CosmeticGoodsBase {
		return 0, errors.New("Món này chưa đủ tài nguyên để mở bán.")
	}
	return pkt.Goods - CosmeticGoodsBase, nil
}

// ItemUseRequest contains decoded C153 payload fields.
type ItemUseRequest struct {
	Container uint32
	Slot      int16
	Target    string
	Count     int32
	AutoUse   uint8
}

// DecodeItemUse validates C153 payload matching Flash RequestUseItem.
func DecodeItemUse(payload []byte) (ItemUseRequest, error) {
	if len(payload) < 8 {
		return ItemUseRequest{}, errors.New("Yêu cầu shop không hợp lệ.")
	}
	r := NewReader(payload)
	container, err := r.ReadU32()
	if err != nil {
		return ItemUseRequest{}, errors.New("Yêu cầu shop không hợp lệ.")
	}
	slot, err := r.ReadI16()
	if err != nil {
		return ItemUseRequest{}, errors.New("Yêu cầu shop không hợp lệ.")
	}
	targetLen, err := r.ReadU16()
	if err != nil || targetLen > 200 {
		return ItemUseRequest{}, errors.New("Yêu cầu sử dụng không hợp lệ.")
	}
	targetBytes, err := r.ReadBytes(int(targetLen))
	if err != nil || !utf8.Valid(targetBytes) {
		return ItemUseRequest{}, errors.New("Yêu cầu shop không hợp lệ.")
	}
	count, err := r.ReadI32()
	if err != nil {
		return ItemUseRequest{}, errors.New("Yêu cầu shop không hợp lệ.")
	}
	autoUse, err := r.ReadU8()
	if err != nil {
		return ItemUseRequest{}, errors.New("Yêu cầu shop không hợp lệ.")
	}
	end := 13 + int(targetLen)
	if err := checkTrailerPadding(payload, end); err != nil {
		return ItemUseRequest{}, err
	}
	return ItemUseRequest{
		Container: container,
		Slot:      slot,
		Target:    string(targetBytes),
		Count:     count,
		AutoUse:   autoUse,
	}, nil
}

// DecodeCosmeticUse validates C153 payload matching server/app/economy/cosmetic_shop.py::_use.
func DecodeCosmeticUse(payload []byte, charUUID string) (uint32, int16, error) {
	req, err := DecodeItemUse(payload)
	if err != nil {
		return 0, 0, err
	}
	minSlot := int16(0)
	if req.Container == 7 {
		minSlot = -1
	}
	if (req.Container != 4 && req.Container != 7) || req.Slot < minSlot || (req.Count != 0 && req.Count != 1) || req.AutoUse != 0 || (req.Target != "" && req.Target != charUUID) {
		return 0, 0, errors.New("Chỉ hỗ trợ chọn avatar/nền đã sở hữu cho nhân vật của bạn.")
	}
	return req.Container, req.Slot, nil
}

func checkTrailerPadding(payload []byte, end int) error {
	if len(payload) < end {
		return errors.New("Yêu cầu shop không hợp lệ.")
	}
	rem := len(payload) - end
	if rem != 0 && rem != ((-(6+end)%8)+8)%8 {
		return errors.New("Yêu cầu shop không hợp lệ.")
	}
	for _, b := range payload[end:] {
		if b != 0 {
			return errors.New("Yêu cầu shop không hợp lệ.")
		}
	}
	return nil
}
