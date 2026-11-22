package protocol_test

import (
	"bytes"
	"encoding/binary"
	"testing"

	"github.com/bangbang/server-go/internal/protocol"
)

func TestOtherBriefWireOffsets(t *testing.T) {
	ob := protocol.SerializeOtherBrief(protocol.OtherBrief{
		TankID:        10000019,
		TankLevel:     5,
		TankExternal:  395,
		HaloID:        77,
		SkinFrameType: 2,
		CommandSkill:  901,
	})
	if len(ob) != 50 {
		t.Fatalf("len(OtherBrief) = %d, want 50", len(ob))
	}
	if got := binary.LittleEndian.Uint32(ob[0:4]); got != 10000019 {
		t.Errorf("TankID = %d, want 10000019", got)
	}
	// Python multiplayer_gate.py unpacks tank_external via struct.unpack_from('<I', ob, 25).
	if got := binary.LittleEndian.Uint32(ob[25:29]); got != 395 {
		t.Errorf("TankExternal at offset 25 = %d, want 395", got)
	}
	if got := binary.LittleEndian.Uint32(ob[42:46]); got != 901 {
		t.Errorf("CommandSkill at offset 42 = %d, want 901", got)
	}
}

func TestRoomAndPrebattlePacketsWireLayout(t *testing.T) {
	pb := protocol.SerializePlayerBrief(protocol.PlayerBrief{
		AcctID: 30000800, CharUUID: "uuid-1", Name: "Alpha",
		Level: 36, Sex: 1, VIPLevel: 6, ELOSection: 4, PreELOSection: 3, ELO: 1150,
	})
	ob := protocol.SerializeOtherBrief(protocol.OtherBrief{TankID: 10000001, TankLevel: 5, TankExternal: 101})
	cb := protocol.SerializeCharBrief(pb, ob, 0, 0, 1, []uint32{8001, 8002})
	rcb := protocol.SerializeRoomCharBrief(cb, 1, 0)
	if rcb[0] != 1 || rcb[1] != 0 {
		t.Fatalf("room char brief flags = %v, want [1 0]", rcb[:2])
	}

	s1700 := protocol.EncodeEnterRoomOK(protocol.EnterRoomOKParams{
		RoomID: 654321, CreateID: 30000800, Name: "Phòng A", RoomType: 2, Mode: 3,
		RoomConfig: protocol.SerializeRoomConfig(19, 0, 0, 0, 0),
		CharVec:    [][]byte{rcb},
	})
	if protocol.FrameMsgID(s1700) != protocol.MsgSEnterRoomOK {
		t.Fatalf("S1700 MsgID = %d", protocol.FrameMsgID(s1700))
	}

	s1705 := protocol.EncodeStartGame(654321, 19, 2, [][]byte{cb}, nil, 0)
	if protocol.FrameMsgID(s1705) != protocol.MsgSStartGame {
		t.Fatalf("S1705 MsgID = %d", protocol.FrameMsgID(s1705))
	}
	body1705 := s1705[protocol.HeaderSize:]
	if gotScene := binary.LittleEndian.Uint32(body1705[0:4]); gotScene != 654321 {
		t.Errorf("S1705 scene = %d, want 654321", gotScene)
	}
	if gotMap := binary.LittleEndian.Uint32(body1705[4:8]); gotMap != 19 {
		t.Errorf("S1705 map = %d, want 19", gotMap)
	}
	if gotRT := body1705[8]; gotRT != 2 {
		t.Errorf("S1705 room_type = %d, want 2", gotRT)
	}

	s1721 := protocol.EncodePrebattlePair(654321, 19, 2, [][]byte{cb}, []uint32{30000800}, 60)
	if protocol.FrameMsgID(s1721) != protocol.MsgSPrebattlePair {
		t.Fatalf("S1721 MsgID = %d", protocol.FrameMsgID(s1721))
	}
	trail := s1721[len(s1721)-4:]
	if sec := binary.LittleEndian.Uint32(trail); sec != 60 {
		t.Errorf("S1721 remaining seconds = %d, want 60", sec)
	}

	s1727 := protocol.EncodePrebattleSelected(30000800, 10000019, 395, 1, 7)
	if len(s1727) != protocol.HeaderSize+24 || protocol.FrameMsgID(s1727) != protocol.MsgSPrebattleSelected {
		t.Fatalf("unexpected S1727 frame len=%d mid=%d", len(s1727), protocol.FrameMsgID(s1727))
	}
	s1728 := protocol.EncodePrebattleLocked(30000800, 10000019)
	if len(s1728) != protocol.HeaderSize+12 || protocol.FrameMsgID(s1728) != protocol.MsgSPrebattleLocked {
		t.Fatalf("unexpected S1728 frame len=%d mid=%d", len(s1728), protocol.FrameMsgID(s1728))
	}
	s1709 := protocol.EncodeLoadedRate(30000800, 15, 75)
	if len(s1709) != protocol.HeaderSize+12 || binary.LittleEndian.Uint32(s1709[protocol.HeaderSize+8:]) != 75 {
		t.Fatalf("unexpected S1709 frame")
	}

	// RoomsV1 <H len + JSON round-trip.
	reqFrame, err := protocol.EncodeRoomsV1Frame(protocol.MsgCRoomsV1Request, map[string]any{
		"v": 1, "action": "status", "request_id": "req-1",
	})
	if err != nil {
		t.Fatalf("EncodeRoomsV1Frame: %v", err)
	}
	rawJSON, err := protocol.DecodeRoomsV1Payload(reqFrame[protocol.HeaderSize:], protocol.RoomsV1MaxRequestBytes)
	if err != nil {
		t.Fatalf("DecodeRoomsV1Payload: %v", err)
	}
	if !bytes.Contains(rawJSON, []byte(`"action":"status"`)) {
		t.Errorf("unexpected decoded JSON: %s", rawJSON)
	}
}
