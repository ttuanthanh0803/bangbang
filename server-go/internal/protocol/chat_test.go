package protocol_test

import (
	"reflect"
	"testing"

	"github.com/bangbang/server-go/internal/protocol"
)

func TestChatMessageRoundTripAndPadding(t *testing.T) {
	orig := protocol.ChatMessage{
		Contents: protocol.ChatContents{
			Channel:        protocol.ChatChannelPrivate,
			SenderVipLvl:   3,
			SenderGmLv:     0,
			ReceiverVipLvl: 5,
			SenderOid:      30000801,
			SenderUUID:     "multiplayer-char-30000801",
			Sender:         "ChiếnBinh01",
			SenderGid:      30000801,
			ReceiverOid:    30000802,
			ReceiverUUID:   "multiplayer-char-30000802",
			Receiver:       "ĐồngĐội02",
			Content:        "Chào bạn [emote:cyber_warrior:happy] #LI_1_2_3_4_NK#",
			ParamVec:       `{"subLineName":"[Kênh 1]"}`,
		},
		RecvClientTime: 1795800000123,
		RecvChatTime:   1795800000456,
	}

	frame := protocol.EncodeChatMessage(orig)
	if protocol.FrameMsgID(frame) != protocol.MsgSChatMessage {
		t.Fatalf("msgID = %d, want %d", protocol.FrameMsgID(frame), protocol.MsgSChatMessage)
	}
	payload := frame[protocol.HeaderSize:]

	got, err := protocol.DecodeChatMessage(payload)
	if err != nil {
		t.Fatalf("DecodeChatMessage failed: %v", err)
	}
	if !reflect.DeepEqual(got, orig) {
		t.Fatalf("round-trip mismatch:\ngot:  %+v\nwant: %+v", got, orig)
	}

	// Flash pads frames with up to 7 trailing zero bytes.
	for pad := 1; pad <= 7; pad++ {
		padded := append(append([]byte(nil), payload...), make([]byte, pad)...)
		gotPad, err := protocol.DecodeChatMessage(padded)
		if err != nil {
			t.Fatalf("DecodeChatMessage(pad=%d) failed: %v", pad, err)
		}
		if !reflect.DeepEqual(gotPad, orig) {
			t.Fatalf("padded(pad=%d) mismatch", pad)
		}
	}

	// Non-zero trailing byte must fail.
	badNonZero := append(append([]byte(nil), payload...), 0x01)
	if _, err := protocol.DecodeChatMessage(badNonZero); err == nil {
		t.Fatal("expected error for non-zero trailing byte")
	}

	// >7 trailing zero bytes must fail.
	badTooLong := append(append([]byte(nil), payload...), make([]byte, 8)...)
	if _, err := protocol.DecodeChatMessage(badTooLong); err == nil {
		t.Fatal("expected error for >7 trailing pad bytes")
	}
}

func TestChatErrorInfoRoundTrip(t *testing.T) {
	frame := protocol.EncodeChatErrorInfo(protocol.ChatErrBanChat, "1795803600")
	if protocol.FrameMsgID(frame) != protocol.MsgSChatErrorInfo {
		t.Fatalf("msgID = %d, want %d", protocol.FrameMsgID(frame), protocol.MsgSChatErrorInfo)
	}
	got, err := protocol.DecodeChatErrorInfo(frame[protocol.HeaderSize:])
	if err != nil {
		t.Fatalf("DecodeChatErrorInfo failed: %v", err)
	}
	if got.ErrNo != protocol.ChatErrBanChat || got.ErrDesc != "1795803600" {
		t.Fatalf("got %+v, want ErrNo=%d ErrDesc=1795803600", got, protocol.ChatErrBanChat)
	}
}

func TestSystemBulletinRoundTrip(t *testing.T) {
	orig := protocol.SystemBulletinNotify{
		Pos:        protocol.BulletinPosChat | protocol.BulletinPosRoll,
		Color:      "#FFCC00",
		Content:    "Bảo trì máy chủ lúc 23:00!",
		Platform:   "",
		PlayItemID: 0,
	}
	frame := protocol.EncodeSystemBulletin(orig)
	if protocol.FrameMsgID(frame) != protocol.MsgSSystemBulletin {
		t.Fatalf("msgID = %d, want %d", protocol.FrameMsgID(frame), protocol.MsgSSystemBulletin)
	}
	got, err := protocol.DecodeSystemBulletin(frame[protocol.HeaderSize:])
	if err != nil {
		t.Fatalf("DecodeSystemBulletin failed: %v", err)
	}
	if !reflect.DeepEqual(got, orig) {
		t.Fatalf("got %+v, want %+v", got, orig)
	}

	tplOrig := protocol.SystemTemplateBltNotify{
		BltID:      101,
		Args:       []string{"PlayerA", "TankX"},
		PlayItemID: 2100002,
	}
	tplFrame := protocol.EncodeSystemTemplateBulletin(tplOrig)
	if protocol.FrameMsgID(tplFrame) != protocol.MsgSSystemTemplateBlt {
		t.Fatalf("msgID = %d, want %d", protocol.FrameMsgID(tplFrame), protocol.MsgSSystemTemplateBlt)
	}
	tplGot, err := protocol.DecodeSystemTemplateBulletin(tplFrame[protocol.HeaderSize:])
	if err != nil {
		t.Fatalf("DecodeSystemTemplateBulletin failed: %v", err)
	}
	if !reflect.DeepEqual(tplGot, tplOrig) {
		t.Fatalf("got %+v, want %+v", tplGot, tplOrig)
	}
}

func TestChatRoleAllowed(t *testing.T) {
	if !protocol.IsAllowedMessage(protocol.RoleCHAT, protocol.MsgCChatMessage) {
		t.Fatal("expected MsgCChatMessage (450) to be allowed on RoleCHAT")
	}
	if protocol.IsAllowedMessage(protocol.RoleAUTH, protocol.MsgCChatMessage) {
		t.Fatal("expected MsgCChatMessage (450) to be rejected on RoleAUTH")
	}
}
