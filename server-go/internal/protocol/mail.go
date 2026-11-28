package protocol

import "fmt"

// Flash MAIL_OPERATE constants matching TankLib sixcube.protocol.MailMessage.MAIL_OPERATE.
const (
	MailOpNone       int32 = 0
	MailOpOpenBox    int32 = 1
	MailOpCloseBox   int32 = 2
	MailOpSend       int32 = 3
	MailOpRead       int32 = 4
	MailOpDelete     int32 = 5
	MailOpBack       int32 = 6
	MailOpPayCash    int32 = 7
	MailOpPickUpItem int32 = 8
	MailOpPickUpCash int32 = 9
	MailOpPickUpTank int32 = 10
)

// Flash MAIL_TYPE constants.
const (
	MailTypeChar   uint32 = 0
	MailTypeSys    uint32 = 1
	MailTypeBack   uint32 = 2
	MailTypeSysTip uint32 = 3
)

// Flash MAIL_STATE constants.
const (
	MailStateNoRead uint32 = 0
	MailStateRead   uint32 = 1
	MailStateNoPay  uint32 = 2
)

// Flash MAIL_SEND_MODE constants.
const (
	MailSendModeChar   uint32 = 0
	MailSendModeBack   uint32 = 1
	MailSendModePay    uint32 = 2
	MailSendModeForPay uint32 = 3
	MailSendModeSys    uint32 = 4
)

// Flash MAIL_AFFIX_TYPE bitmask constants.
const (
	MailAffixItem  uint32 = 1 << 0
	MailAffixMoney uint32 = 1 << 1
	MailAffixTank  uint32 = 1 << 2
)

// Flash RESULT_TYPE constants for S1233.
const (
	MailResultFail    int32 = 0
	MailResultSucceed int32 = 1
)

// MailSendPacket represents decoded C270 RequestSendMail.
type MailSendPacket struct {
	Receiver     string
	Title        string
	Text         string
	CashNum      int32
	EquipSlots   []int32
	GrocerySlots []int32
	Time         int32
	TankUUID     string
}

// MailBriefInfo represents Flash MAIL_BRIEF_INFO.
type MailBriefInfo struct {
	UUID       string
	SendUUID   string
	Sender     string
	Title      string
	ArriveTime uint32
	MailType   uint32
	MailState  uint32
	SendMode   uint32
	AffixSign  uint32
	CreateTime uint32
}

// MailInsideInfo represents Flash MAIL_INSIDE_INFO.
type MailInsideInfo struct {
	UUID    string
	Text    string
	CashNum int32
	Items   []InventoryItem
	Tank    GarageTank
}

// DecodeMailSend decodes C270 RequestSendMail.
func DecodeMailSend(body []byte) (MailSendPacket, error) {
	r := NewReader(body)
	var p MailSendPacket
	var err error
	if p.Receiver, err = r.ReadPString(); err != nil {
		return p, err
	}
	if p.Title, err = r.ReadPString(); err != nil {
		return p, err
	}
	if p.Text, err = r.ReadPString(); err != nil {
		return p, err
	}
	if p.CashNum, err = r.ReadI32(); err != nil {
		return p, err
	}
	equipCnt, err := r.ReadU16()
	if err != nil {
		return p, err
	}
	if equipCnt > 32 {
		return p, fmt.Errorf("too many equip slots: %d", equipCnt)
	}
	p.EquipSlots = make([]int32, equipCnt)
	for i := 0; i < int(equipCnt); i++ {
		if p.EquipSlots[i], err = r.ReadI32(); err != nil {
			return p, err
		}
	}
	grocCnt, err := r.ReadU16()
	if err != nil {
		return p, err
	}
	if grocCnt > 32 {
		return p, fmt.Errorf("too many grocery slots: %d", grocCnt)
	}
	p.GrocerySlots = make([]int32, grocCnt)
	for i := 0; i < int(grocCnt); i++ {
		if p.GrocerySlots[i], err = r.ReadI32(); err != nil {
			return p, err
		}
	}
	if p.Time, err = r.ReadI32(); err != nil {
		return p, err
	}
	if p.TankUUID, err = r.ReadPString(); err != nil {
		return p, err
	}
	if !AllZeroBytes(r.RemainingBytes()) {
		return p, fmt.Errorf("non-zero trailing bytes in C270: %d", r.Remaining())
	}
	return p, nil
}

// DecodeMailOperate decodes C271 RequestMailOperate.
func DecodeMailOperate(body []byte) (string, int32, error) {
	r := NewReader(body)
	uuid, err := r.ReadPString()
	if err != nil {
		return "", 0, err
	}
	opType, err := r.ReadI32()
	if err != nil {
		return "", 0, err
	}
	if !AllZeroBytes(r.RemainingBytes()) {
		return "", 0, fmt.Errorf("non-zero trailing bytes in C271: %d", r.Remaining())
	}
	return uuid, opType, nil
}

// DecodeMailPickUpItem decodes C272 ReuqestPickUpMailItem.
func DecodeMailPickUpItem(body []byte) (string, string, error) {
	r := NewReader(body)
	mailUUID, err := r.ReadPString()
	if err != nil {
		return "", "", err
	}
	itemUUID, err := r.ReadPString()
	if err != nil {
		return "", "", err
	}
	if !AllZeroBytes(r.RemainingBytes()) {
		return "", "", fmt.Errorf("non-zero trailing bytes in C272: %d", r.Remaining())
	}
	return mailUUID, itemUUID, nil
}

func writeMailBriefInfo(w *Writer, b MailBriefInfo) {
	w.WritePString(b.UUID)
	w.WritePString(b.SendUUID)
	w.WritePString(b.Sender)
	w.WritePString(b.Title)
	w.WriteU32(b.ArriveTime)
	w.WriteU32(b.MailType)
	w.WriteU32(b.MailState)
	w.WriteU32(b.SendMode)
	w.WriteU32(b.AffixSign)
	w.WriteU32(b.CreateTime)
}

// EncodeMailList encodes S1231 NotifyMailList.
func EncodeMailList(briefs []MailBriefInfo) []byte {
	w := NewWriter(2 + len(briefs)*64)
	w.WriteU16(uint16(len(briefs)))
	for _, b := range briefs {
		writeMailBriefInfo(w, b)
	}
	return EncodeFrame(MsgSMailList, w.Bytes())
}

// EncodeMailInsideInfo encodes S1232 NotifyMailInsideInfo.
func EncodeMailInsideInfo(info MailInsideInfo) []byte {
	w := NewWriter(64 + len(info.Items)*48 + 64)
	w.WritePString(info.UUID)
	w.WritePString(info.Text)
	w.WriteI32(info.CashNum)
	w.WriteU16(uint16(len(info.Items)))
	for _, it := range info.Items {
		WriteInventoryItem(w, it)
	}
	w.WriteBytes(EncodeTankInstancePayload(info.Tank))
	return EncodeFrame(MsgSMailInsideInfo, w.Bytes())
}

// EncodeMailOperateResult encodes S1233 NotifyMailOperateResult.
func EncodeMailOperateResult(result int32, opType int32, mailUUID string) []byte {
	w := NewWriter(10 + len(mailUUID))
	w.WriteI32(result)
	w.WriteI32(opType)
	w.WritePString(mailUUID)
	return EncodeFrame(MsgSMailOperateResult, w.Bytes())
}

// EncodeMailBriefUpdate encodes S1234 UpdateMailBriefInfo.
func EncodeMailBriefUpdate(b MailBriefInfo) []byte {
	w := NewWriter(64)
	writeMailBriefInfo(w, b)
	return EncodeFrame(MsgSMailBriefUpdate, w.Bytes())
}
