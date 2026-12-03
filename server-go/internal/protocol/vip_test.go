package protocol_test

import (
	"encoding/binary"
	"testing"

	"github.com/bangbang/server-go/internal/protocol"
)

func TestVIPCodecsRoundTrip(t *testing.T) {
	f1049 := protocol.EncodeNotifyVipChange(250, 1798500000, 2592000, 100, 0, 0)
	if mid := binary.LittleEndian.Uint16(f1049[2:4]); mid != protocol.MsgSNotifyVipChange {
		t.Fatalf("msgID = %d, want %d", mid, protocol.MsgSNotifyVipChange)
	}
	if len(f1049) != protocol.HeaderSize+24 {
		t.Fatalf("len(f1049) = %d, want %d", len(f1049), protocol.HeaderSize+24)
	}
	body1049 := f1049[protocol.HeaderSize:]
	if pts := binary.LittleEndian.Uint32(body1049[0:4]); pts != 250 {
		t.Fatalf("points = %d, want 250", pts)
	}
	if end := binary.LittleEndian.Uint32(body1049[4:8]); end != 1798500000 {
		t.Fatalf("endedUTC = %d, want 1798500000", end)
	}
	if today := binary.LittleEndian.Uint32(body1049[12:16]); today != 100 {
		t.Fatalf("todayAddPoints = %d, want 100", today)
	}

	f1306 := protocol.EncodeNotifyStageReward(601, 1, 0, 0, 0, 1, 250)
	if len(f1306) != protocol.HeaderSize+28 {
		t.Fatalf("len(f1306) = %d, want %d", len(f1306), protocol.HeaderSize+28)
	}
	f1307 := protocol.EncodeNotifyStageReapResult(0, 601)
	if binary.LittleEndian.Uint16(f1307[2:4]) != protocol.MsgSNotifyStageReapResult || len(f1307) != protocol.HeaderSize+8 {
		t.Fatalf("unexpected f1307")
	}
	f1308 := protocol.EncodeNotifyStageCleared(1611, 20)
	if binary.LittleEndian.Uint16(f1308[2:4]) != protocol.MsgSNotifyStageCleared || len(f1308) != protocol.HeaderSize+8 {
		t.Fatalf("unexpected f1308")
	}
	f1522 := protocol.EncodeDrawGoldenPoolResult(protocol.DrawGoldenPoolOK, 1234)
	if binary.LittleEndian.Uint16(f1522[2:4]) != protocol.MsgSDrawGoldenPoolResult || binary.LittleEndian.Uint32(f1522[protocol.HeaderSize+4:]) != 1234 {
		t.Fatalf("unexpected f1522")
	}
	f85 := protocol.EncodeCharAttrUint(protocol.CharAttrGoldenPool, 500)
	if binary.LittleEndian.Uint16(f85[2:4]) != protocol.MsgSRankAttrUpdate || f85[protocol.HeaderSize] != protocol.CharAttrGoldenPool {
		t.Fatalf("unexpected f85")
	}

	w := protocol.NewWriter(5)
	w.WriteU32(1600)
	w.WriteU8(1)
	st, show, err := protocol.DecodeStageReapReward(w.Bytes())
	if err != nil || st != 1600 || show != 1 {
		t.Fatalf("DecodeStageReapReward = (%d, %d, %v)", st, show, err)
	}
}
