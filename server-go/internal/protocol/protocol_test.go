package protocol_test

import (
	"bytes"
	"testing"

	"github.com/bangbang/server-go/internal/protocol"
)

func TestStreamDecoderSplitAndCoalescedFrames(t *testing.T) {
	f1 := protocol.EncodeFrame(protocol.MsgSVersionOK, []byte{0x00, 0x00})
	f2 := protocol.EncodeFrame(protocol.MsgSCharPickApproved, []byte{0x03, 0x00, 'a', 'b', 'c'})

	wire := append(append([]byte{}, f1...), f2...)
	var dec protocol.StreamDecoder

	// Feed partial first header.
	got1, err := dec.Feed(wire[:5])
	if err != nil || len(got1) != 0 {
		t.Fatalf("partial feed = (%v, %v), want empty", got1, err)
	}
	// Feed remainder containing rest of f1 + partial f2.
	got2, err := dec.Feed(wire[5 : len(f1)+4])
	if err != nil || len(got2) != 1 || got2[0].MsgID != protocol.MsgSVersionOK {
		t.Fatalf("mid feed = (%v, %v)", got2, err)
	}
	// Feed final bytes.
	got3, err := dec.Feed(wire[len(f1)+4:])
	if err != nil || len(got3) != 1 || got3[0].MsgID != protocol.MsgSCharPickApproved || string(got3[0].Payload[2:]) != "abc" {
		t.Fatalf("final feed = (%v, %v)", got3, err)
	}
}

func TestGarageAndInventoryRoundTrip(t *testing.T) {
	tanks := []protocol.GarageTank{
		{
			UUID:            "char-30000800-tank-10000001",
			TankID:          10000001,
			Level:           1,
			ExtFlag:         2,
			ExternalID:      1001,
			SkinFrameType:   0,
			TalPageUUID:     "",
			BattleGains:     -5,
		},
	}
	trailer := []byte{0x01, 0x00}
	raw := protocol.EncodeGaragePayload(tanks, trailer)
	parsed, gotTrailer, err := protocol.ParseGaragePayload(raw)
	if err != nil {
		t.Fatalf("ParseGaragePayload failed: %v", err)
	}
	if len(parsed) != 1 || parsed[0] != tanks[0] || !bytes.Equal(gotTrailer, trailer) {
		t.Fatalf("garage round-trip mismatch: got=(%+v, %x)", parsed, gotTrailer)
	}

	items := []protocol.InventoryItem{
		{
			UUID:       "starter-ash-30000800",
			TemplateID: 2801001,
			ExtFlag:    32,
			Count:      1,
			SlotNo:     0,
		},
	}
	invRaw := protocol.EncodeInventoryList(4, items, 1)
	cont, parsedItems, notifyType, err := protocol.ParseInventoryList(invRaw)
	if err != nil {
		t.Fatalf("ParseInventoryList failed: %v", err)
	}
	if cont != 4 || notifyType != 1 || len(parsedItems) != 1 || parsedItems[0] != items[0] {
		t.Fatalf("inventory round-trip mismatch: cont=%d notify=%d items=%+v", cont, notifyType, parsedItems)
	}
}

func TestStandardPacketsMatchGoldenWireShapes(t *testing.T) {
	chat := protocol.EncodeChatConnected()
	if len(chat) != 18 || protocol.FrameMsgID(chat) != protocol.MsgSChatConnected {
		t.Fatalf("unexpected S3500 frame: len=%d mid=%d", len(chat), protocol.FrameMsgID(chat))
	}
	ver := protocol.EncodeVersionOK()
	if len(ver) != 10 || !bytes.Equal(ver[8:], []byte{0x00, 0x00}) {
		t.Fatalf("unexpected S903 frame: %x", ver)
	}
	srv := protocol.EncodeServerList("127.0.0.1", 19083, 1700000000)
	if len(srv) != 62 || protocol.FrameMsgID(srv) != protocol.MsgSServerList {
		t.Fatalf("unexpected S906 frame: len=%d mid=%d", len(srv), protocol.FrameMsgID(srv))
	}
}
