package protocol_test

import (
	"testing"

	"github.com/bangbang/server-go/internal/protocol"
)

func TestFlashMailCodecs(t *testing.T) {
	// C270 RequestSendMail round-trip via Writer -> DecodeMailSend.
	w := protocol.NewWriter(64)
	w.WritePString("NguoiNhan")
	w.WritePString("Tieu de")
	w.WritePString("Noi dung")
	w.WriteI32(500)
	w.WriteU16(1)
	w.WriteI32(2)
	w.WriteU16(2)
	w.WriteI32(0)
	w.WriteI32(5)
	w.WriteI32(0)
	w.WritePString("tank-uuid-1")

	pkt, err := protocol.DecodeMailSend(w.Bytes())
	if err != nil {
		t.Fatalf("DecodeMailSend failed: %v", err)
	}
	if pkt.Receiver != "NguoiNhan" || pkt.Title != "Tieu de" || pkt.Text != "Noi dung" ||
		pkt.CashNum != 500 || len(pkt.EquipSlots) != 1 || pkt.EquipSlots[0] != 2 ||
		len(pkt.GrocerySlots) != 2 || pkt.GrocerySlots[0] != 0 || pkt.GrocerySlots[1] != 5 ||
		pkt.Time != 0 || pkt.TankUUID != "tank-uuid-1" {
		t.Fatalf("unexpected C270 packet: %+v", pkt)
	}

	// C271 RequestMailOperate (including Flash zero-byte padding).
	wOp := protocol.NewWriter(16)
	wOp.WritePString("mail-123")
	wOp.WriteI32(protocol.MailOpRead)
	paddedOp := append(wOp.Bytes(), 0, 0)
	uid, op, err := protocol.DecodeMailOperate(paddedOp)
	if err != nil || uid != "mail-123" || op != protocol.MailOpRead {
		t.Fatalf("DecodeMailOperate with padding failed: uid=%q op=%d err=%v", uid, op, err)
	}

	// C272 ReuqestPickUpMailItem.
	wPick := protocol.NewWriter(32)
	wPick.WritePString("mail-123")
	wPick.WritePString("item-456")
	mUID, iUID, err := protocol.DecodeMailPickUpItem(wPick.Bytes())
	if err != nil || mUID != "mail-123" || iUID != "item-456" {
		t.Fatalf("DecodeMailPickUpItem failed: m=%q i=%q err=%v", mUID, iUID, err)
	}

	// S1231, S1232, S1233, S1234 framing checks.
	brief := protocol.MailBriefInfo{
		UUID:       "mail-1",
		SendUUID:   "10",
		Sender:     "Alice",
		Title:      "Qua",
		ArriveTime: 1700000000,
		MailType:   protocol.MailTypeChar,
		MailState:  protocol.MailStateNoRead,
		SendMode:   protocol.MailSendModeChar,
		AffixSign:  protocol.MailAffixItem | protocol.MailAffixMoney,
		CreateTime: 1700000000,
	}
	dec := &protocol.StreamDecoder{}
	s1231 := protocol.EncodeMailList([]protocol.MailBriefInfo{brief})
	f1231, err := dec.Feed(s1231)
	if err != nil || len(f1231) != 1 || f1231[0].MsgID != protocol.MsgSMailList {
		t.Fatalf("S1231 decode failed: %v", err)
	}

	s1232 := protocol.EncodeMailInsideInfo(protocol.MailInsideInfo{
		UUID:    "mail-1",
		Text:    "Tang ban",
		CashNum: 100,
		Items:   []protocol.InventoryItem{{UUID: "it-1", TemplateID: 2000039, Count: 1}},
	})
	f1232, err := dec.Feed(s1232)
	if err != nil || len(f1232) != 1 || f1232[0].MsgID != protocol.MsgSMailInsideInfo {
		t.Fatalf("S1232 decode failed: %v", err)
	}

	s1233 := protocol.EncodeMailOperateResult(protocol.MailResultSucceed, protocol.MailOpSend, "mail-1")
	f1233, err := dec.Feed(s1233)
	if err != nil || len(f1233) != 1 || f1233[0].MsgID != protocol.MsgSMailOperateResult {
		t.Fatalf("S1233 decode failed: %v", err)
	}

	s1234 := protocol.EncodeMailBriefUpdate(brief)
	f1234, err := dec.Feed(s1234)
	if err != nil || len(f1234) != 1 || f1234[0].MsgID != protocol.MsgSMailBriefUpdate {
		t.Fatalf("S1234 decode failed: %v", err)
	}
}
