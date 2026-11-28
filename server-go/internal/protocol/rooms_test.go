package protocol_test

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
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

	// Padded RoomsV1 payload (with Blowfish 8-byte alignment trailing zeros).
	paddedReq := append(reqFrame[protocol.HeaderSize:], 0, 0, 0, 0, 0)
	paddedJSON, err := protocol.DecodeRoomsV1Payload(paddedReq, protocol.RoomsV1MaxRequestBytes)
	if err != nil {
		t.Fatalf("DecodeRoomsV1Payload on paddedReq: %v", err)
	}
	if !bytes.Equal(paddedJSON, rawJSON) {
		t.Errorf("padded decoded JSON mismatch: got %s, want %s", paddedJSON, rawJSON)
	}

	// Non-zero trailing bytes must be rejected.
	corruptReq := append(reqFrame[protocol.HeaderSize:], 0, 0, 1, 0)
	if _, err := protocol.DecodeRoomsV1Payload(corruptReq, protocol.RoomsV1MaxRequestBytes); err == nil {
		t.Errorf("expected error for non-zero trailing bytes in rooms-v1")
	}

	// MailV1 and ShopV1 trailing zero padding tests.
	testJSON := []byte(`{"v":1,"req":"test"}`)
	mailPayload := make([]byte, 2+len(testJSON)+5)
	binary.LittleEndian.PutUint16(mailPayload[:2], uint16(len(testJSON)))
	copy(mailPayload[2:], testJSON)
	// Trailing 5 bytes are zero.
	mailDec, err := protocol.DecodeMailV1Payload(mailPayload)
	if err != nil {
		t.Fatalf("DecodeMailV1Payload with zero padding failed: %v", err)
	}
	if !bytes.Equal(mailDec, testJSON) {
		t.Errorf("DecodeMailV1Payload mismatch: got %s, want %s", mailDec, testJSON)
	}

	shopDec, err := protocol.DecodeShopV1Payload(mailPayload)
	if err != nil {
		t.Fatalf("DecodeShopV1Payload with zero padding failed: %v", err)
	}
	if !bytes.Equal(shopDec, testJSON) {
		t.Errorf("DecodeShopV1Payload mismatch: got %s, want %s", shopDec, testJSON)
	}

	// Corrupt with non-zero trailing byte.
	mailPayload[len(mailPayload)-1] = 0xFF
	if _, err := protocol.DecodeMailV1Payload(mailPayload); err == nil {
		t.Errorf("expected error for non-zero trailing bytes in mail-v1")
	}
	if _, err := protocol.DecodeShopV1Payload(mailPayload); err == nil {
		t.Errorf("expected error for non-zero trailing bytes in shop-v1")
	}
}

func TestRoomPacketsPythonOracleBytes(t *testing.T) {
	assertHex := func(name string, got []byte, wantHex string) {
		t.Helper()
		want, err := hex.DecodeString(wantHex)
		if err != nil {
			t.Fatalf("hex.DecodeString(%s): %v", name, err)
		}
		if !bytes.Equal(got, want) {
			t.Fatalf("%s mismatch:\n got: %x\nwant: %x", name, got, want)
		}
	}

	pb := protocol.SerializePlayerBrief(protocol.PlayerBrief{
		AcctID: 30000800, CharUUID: "uuid-1", Name: "Alpha",
		Level: 36, Sex: 1, VIPLevel: 6, ELOSection: 4, PreELOSection: 3,
		Avatar: 101, DecorateID: 202, Graduate: 2, ELO: -50,
		HonorID: 3, BoosterAttack: 4, MilitaryStar: 5, TeamPlace: 6, TeamName: "TeamA",
	})
	assertHex("PB", pb, "a0c6c9010600757569642d310500416c706861240106040365000000ca0000000200ceff0300000004000000050000000600000005005465616d41")

	ob := protocol.SerializeOtherBrief(protocol.OtherBrief{
		TankID: 10000019, TankLevel: 5, TryTank: 1, BTItemID: 4440004,
		BTRank: 2, BTLevel: 3, BTUpLevel: 4, BTUpCost: 10, BTRankCost: 20,
		HonorID: 30, TankExternal: 395, HaloID: 77, SkinFrameType: 2,
		BTAtk: 111, TankPartScore: 222, CommandSkill: 901, SprayID: 333,
	})
	assertHex("OB", ob, "939698000501c4bf43000203040a000000140000001e0000008b0100004d000000026f000000de000000850300004d010000")

	cb := protocol.SerializeCharBrief(pb, ob, 0, 0, 1, []uint32{8001, 8002})
	assertHex("CB", cb, "a0c6c9010600757569642d310500416c706861240106040365000000ca0000000200ceff0300000004000000050000000600000005005465616d41939698000501c4bf43000203040a000000140000001e0000008b0100004d000000026f000000de000000850300004d010000f98f040000000000010200411f0000421f0000")

	rcb := protocol.SerializeRoomCharBrief(cb, 1, 0)
	assertHex("RCB", rcb, "0100a0c6c9010600757569642d310500416c706861240106040365000000ca0000000200ceff0300000004000000050000000600000005005465616d41939698000501c4bf43000203040a000000140000001e0000008b0100004d000000026f000000de000000850300004d010000f98f040000000000010200411f0000421f0000")

	rcfg := protocol.SerializeRoomConfig(19, 1, 2, 3, 4)
	assertHex("RCFG", rcfg, "1300000001020304")

	rinfo := protocol.SerializeRoomInfo(protocol.RoomInfo{
		RoomID: 1001, Num: 2, MaxNum: 10, MapID: 19, Mode: 3,
		State: 1, IsValidate: 1, RoomType: 2, Name: "Room A", TeamID: 99,
	})
	assertHex("RINFO", rinfo, "e9030000020000000a00000013000000030000000101020600526f6f6d204163000000")

	assertHex("S1724", protocol.EncodeHallDisplayList([][]byte{rinfo}, nil, -1, 1), "3400bc06000000000100e9030000020000000a00000013000000030000000101020600526f6f6d2041630000000000ffffffff01")
	assertHex("S1700", protocol.EncodeEnterRoomOK(protocol.EnterRoomOKParams{
		RoomID: 1001, CreateID: 30000800, MaxNum: 10, MinNum: 2, ObNum: 1,
		Name: "Room A", RoomType: 2, Mode: 3, RoomConfig: rcfg, CharVec: [][]byte{rcb},
	}), "b300a40600000000e9030000a0c6c9010a0201000000000600526f6f6d2041000203000000130000000102030401000100a0c6c9010600757569642d310500416c706861240106040365000000ca0000000200ceff0300000004000000050000000600000005005465616d41939698000501c4bf43000203040a000000140000001e0000008b0100004d000000026f000000de000000850300004d010000f98f040000000000010200411f0000421f00000000")
	assertHex("S1701", protocol.EncodeRoomOp(20, 30000800, 999), "1100a5060000000014a0c6c901e7030000")
	assertHex("S1704", protocol.EncodeRoomMap(19), "0c00a8060000000013000000")
	assertHex("S1705", protocol.EncodeStartGame(654321, 19, 2, [][]byte{cb}, []uint32{123}, 1), "9a00a90600000000f1fb090013000000020100a0c6c9010600757569642d310500416c706861240106040365000000ca0000000200ceff0300000004000000050000000600000005005465616d41939698000501c4bf43000203040a000000140000001e0000008b0100004d000000026f000000de000000850300004d010000f98f040000000000010200411f0000421f000001007b00000001")
	assertHex("S1707", protocol.EncodeLeaveBattle(654321, 30000800), "1c00ab060000000000000000f1fb0900a0c6c9010200000000000000")
	assertHex("S1709", protocol.EncodeLoadedRate(30000800, 15, 75), "1400ad0600000000a0c6c9010f0000004b000000")
	assertHex("S1711", protocol.EncodeRoomCharChange(pb, ob), "7500af0600000000a0c6c9010600757569642d310500416c706861240106040365000000ca0000000200ceff0300000004000000050000000600000005005465616d41939698000501c4bf43000203040a000000140000001e0000008b0100004d000000026f000000de000000850300004d010000")
	assertHex("S1721", protocol.EncodePrebattlePair(654321, 19, 2, [][]byte{cb}, []uint32{30000800}, 60), "9d00b90600000000f1fb090013000000020100a0c6c9010600757569642d310500416c706861240106040365000000ca0000000200ceff0300000004000000050000000600000005005465616d41939698000501c4bf43000203040a000000140000001e0000008b0100004d000000026f000000de000000850300004d010000f98f040000000000010200411f0000421f00000100a0c6c9013c000000")
	assertHex("S1727", protocol.EncodePrebattleSelected(30000800, 10000019, 395, 1, 7), "2000bf0600000000a0c6c90193969800000000008b0100000100000007000000")
	assertHex("S1728", protocol.EncodePrebattleLocked(30000800, 10000019), "1400c00600000000a0c6c9019396980000000000")
	assertHex("S1521", protocol.EncodeSetBattleMode(6), "0c00f1050000000006000000")
	assertHex("S1719", protocol.EncodeStartMatch(12, 2, 5, 3), "1500b706000000000c000000020500000003000000")
	assertHex("S1720", protocol.EncodeStopMatch(), "0800b80600000000")
	assertHex("S1729", protocol.EncodeNeedRoomPassword(1001, 1, 3), "0e00c10600000000e90300000103")
	assertHex("S1017", protocol.EncodeReturnLobby(), "0800f90300000000")
}
