package protocol_test

import (
	"bytes"
	"encoding/hex"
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
			UUID:          "char-30000800-tank-10000001",
			TankID:        10000001,
			Level:         1,
			ExtFlag:       2,
			ExternalID:    1001,
			SkinFrameType: 0,
			TalPageUUID:   "",
			BattleGains:   -5,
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
	mustHex := func(s string) []byte {
		b, err := hex.DecodeString(s)
		if err != nil {
			t.Fatalf("hex.DecodeString(%q): %v", s, err)
		}
		return b
	}

	assertBytes := func(name string, got []byte, wantHex string) {
		t.Helper()
		want := mustHex(wantHex)
		if !bytes.Equal(got, want) {
			t.Fatalf("%s byte mismatch:\n got: %x\nwant: %x", name, got, want)
		}
	}

	// Exact Python struct.pack golden vectors (sixcube_packets.py, sixcube_server.py, cosmetic_shop.py, crystals.py, boosters.py, guild_protocol.py).
	assertBytes("S903", protocol.EncodeVersionOK(), "0a008703000000000000")
	assertBytes("S901", protocol.EncodeAuthOK(123456, 1700003600, 1, 30000791), "180085030000000040e2010010ff53650100000097c6c901")
	assertBytes("S902", protocol.EncodeAuthError(1, "Bad token"), "1b008603000000000100000000000000090042616420746f6b656e")
	assertBytes("S906", protocol.EncodeServerList("127.0.0.1", 49119, 1700000000), "3e008a03000000000100f98f04000a00507269766174652d303109003132372e302e302e31dfbf09003132372e302e302e31dfbf000000f1536500000000")
	assertBytes("S1003", protocol.EncodeTick(1700000000123), "1400eb03000000007b68e5cf8b01000000f15365")
	assertBytes("S1008", protocol.EncodeCharPickApproved("uuid-1"), "1000f003000000000600757569642d31")
	assertBytes("S3500", protocol.EncodeChatConnected(), "1200ac0d0000000001000000000000000000")
	assertBytes("S1501", protocol.EncodeTip(250, "Lỗi"), "1900dd0500000000fa0000009d0f0000010005004ce1bb9769")
	assertBytes("S1039", protocol.EncodeCurrencyUpdate([6]int32{10, 200, 30, 40, 50, 60}), "24000f0400000000020000000a000000c80000001e00000028000000320000003c000000")
	assertBytes("S1023", protocol.EncodeAvatarUpdate(2801001), "0c00ff030000000069bd2a00")
	assertBytes("S85_dec", protocol.EncodeDecorateUpdate(2901001), "0f005500000000000109442c000000")
	assertBytes("S85_mil", protocol.EncodeMilitaryStarUpdate(42), "0f005500000000001b2a0000000000")
	assertBytes("S1153", protocol.EncodeTankUpgradeFail("tank-uuid", 3), "1700810400000000090074616e6b2d7575696403000000")
	assertBytes("S1160", protocol.EncodeTankHaloResult(true, "tank-uuid", 77), "180088040000000001090074616e6b2d757569644d000000")
	assertBytes("S1103", protocol.EncodeInventoryDelete(4, []int16{-1}, []string{"u1"}), "16004f0400000000040000000100ffff010002007531")
	assertBytes("S1104", protocol.EncodeSettleAward(19, []protocol.AwardEntry{{TemplateID: 5001, Count: -1}}), "39005004000000001300000000000000000000000000000000000000010000000000010089130000ffffffff00000000000000000100000000")
	assertBytes("S1056", protocol.EncodeBoosterActive("pet-1"), "0f0020040000000005007065742d31")
	assertBytes("S1106", protocol.EncodeBoosterResult(31, true, "pet-1", 1, 2), "20005204000000001f000000010000000005007065742d310100000002000000")
	assertBytes("S1045_cry", protocol.EncodeCrystalLimit(3, 4), "1a0015040000000002001c010000030000001d01000004000000")
	assertBytes("S1045_cry_neg", protocol.EncodeCrystalLimit(-2, -1), "1a0015040000000002001c010000030000001d01000004000000")
	assertBytes("S1455", protocol.EncodeCrystalBoardNames([]protocol.CrystalBoardView{{ID: 1, Name: "Trang 1"}}), "1700af050000000001000100000007005472616e672031")
	var crystalItems [30]uint32
	crystalItems[0] = 5001
	crystalItems[29] = 5002
	assertBytes("S1454", protocol.EncodeCrystalBoardDetails([]protocol.CrystalBoardView{{ID: 1, Items: crystalItems}}), "8600ae050000000001000100000089130000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000008a130000")
	assertBytes("S1456", protocol.EncodeStatusU32(protocol.MsgSCrystalSaveResult, 0), "0c00b0050000000000000000")
	assertBytes("S1230", protocol.EncodeMailUnreadCount(5), "0c00ce040000000005000000")
	assertBytes("S1801", protocol.EncodeGuildMemberRemoved(protocol.MsgSGuildMemberLeft, "char-uuid"), "13000907000000000900636861722d75756964")
	assertBytes("S1804", protocol.EncodeGuildInviteNotify("Alice", 7, "Bang", 9, "Doi"), "23000c07000000000500416c69636507000000040042616e67090000000300446f6901")
	assertBytes("S1830", protocol.EncodeGuildTeamInviteNotify("u1", "u2", 9, "Doi"), "19002607000000000200753102007532090000000300446f69")
	assertBytes("S1045_gld", protocol.EncodeGuildDailyCounters(true, 500, 10), "2200150400000000030002000000010000000c000000f4010000dc0000000a000000")

	buddies := []protocol.GuildBuddyWire{{
		ProfileID: 42, CharUUID: "cu-42", Name: "Bob", Level: 30, Sex: 1,
		Connected: true, VIPLevel: 5, LastSeen: 1700000000, Avatar: 2801001, DecorateID: 2901001,
	}}
	assertBytes("S1508", protocol.EncodeGuildBuddyList(buddies), "3e00e4050000000001002a000000050063752d34320300426f6200001e0101000005000000000000000000f1536569bd2a0009442c000000000000000000")
	assertBytes("S1800", protocol.EncodeGuildInfo(
		protocol.GuildInfoWire{
			ID: 7, Name: "Bang", Level: 2, LeaderUUID: "u-lead", ViceUUID: "u-vice",
			Notice: "Hi", Coin: 1000, Created: 1700000000, Settings: 3, MinLevel: 10, MinLadder: 1200, Recruit: "Join",
		},
		[]protocol.GuildTeamWire{{
			ID: 9, GuildID: 7, Name: "Doi1", LeaderUUID: "u-lead",
			Created: 1700000000, Level: 1, Coin: 50, Glory: 60, Merit: 70,
		}},
		9,
	), "900008070000000007000000040042616e67020000000600752d6c6561640600752d766963650200486900000000e803000000f15365030000000a000000b004000004004a6f696e0000000000000000010009000000070000000400446f69310600752d6c656164000000000000000000f1536501000000320000003c00000046000000000000000000000009000000")
	assertBytes("S1800_extflag", protocol.EncodeGuildInfo(
		protocol.GuildInfoWire{
			ID: 7, Name: "Bang", Level: 2, LeaderUUID: "u-lead", ViceUUID: "u-vice",
			Notice: "Hi", Coin: 1000, Created: 1700000000, Settings: 3, MinLevel: 10, MinLadder: 1200, Recruit: "Join",
		},
		[]protocol.GuildTeamWire{{
			ID: 9, GuildID: 7, Name: "Doi1", LeaderUUID: "u-lead",
			Created: 1700000000, Level: 1, Coin: 50, Glory: 60, Merit: 70, ExtFlag: 3,
		}},
		9,
	), "900008070000000007000000040042616e67020000000600752d6c6561640600752d766963650200486900000000e803000000f15365030000000a000000b004000004004a6f696e0000000000000000010009000000070000000400446f69310600752d6c656164000000000000000000f1536501000000320000003c00000046000000030000000000000009000000")
	assertBytes("S1831", protocol.EncodeGuildTeamMembers(7, 9, []protocol.GuildMemberWire{{
		TeamID: 9, CharUUID: "u-lead", ProfileID: 42, Joined: 1700000000, Transferred: 1700000100, Merit: 15, AllMerit: 25,
	}}), "3e002707000000000000000007000000090000000100090000000600752d6c6561642a00000000f1536564f153650f000000190000000000000000000000")
	assertBytes("S1832", protocol.EncodeGuildSkillList(protocol.MsgSGuildResearchList, map[string]int32{"1": 2, "2": 3}, true), "1e0028070000000002000100000002000000020000000300000001000000")
	assertBytes("S1350", protocol.EncodeGuildSkillSlots(map[string][2]int32{"1": {10, 2}, "5": {20, 1}}, 34), "26004605000000000200010000000a0000000200000005000000140000000100000022000000")
	assertBytes("S1816", protocol.EncodeGuildApplyList(buddies, []protocol.GuildApplyRef{{ProfileID: 42, Inviter: "Alice"}}), "4b0018070000000001002a000000050063752d34320300426f6200001e0101000005000000000000000000f1536569bd2a0009442c00000000000000000001002a0000000500416c696365")

	// Garage (S1150/S1151) & Inventory (S1100) exact Python struct.pack bytes
	garageTank := protocol.GarageTank{
		UUID: "t-1", TankID: 10000001, Level: 5, Exp: 100, ExtFlag: 2, StthLevel: 3, ExternalID: 1001,
		WarCount: 10, WeekWarCount: 4, ContType: 1, ExistTime: 0, HaloID: 55, SkinFrameType: 1,
		OwnTime: 1700000000, StthCount: 2, ComSkillID: 901, CrystalSchemeID: 1, TalPageUUID: "page-1",
		ProfVal: 500, BattleGains: -5,
	}
	assertBytes("S1150_body", protocol.EncodeGaragePayload([]protocol.GarageTank{garageTank}, []byte{0x01, 0x00}), "01000300742d318196980005640000000200000003e90300000a0000000400000001000000000000370000000100f153650285030000010600706167652d31f4010000fbffffff0100")
	assertBytes("S1151", protocol.EncodeTankUpdate(garageTank, 8), "4e007f04000000000300742d318196980005640000000200000003e90300000a0000000400000001000000000000370000000100f153650285030000010600706167652d31f4010000fbffffff08")
	assertBytes("S1100_body", protocol.EncodeInventoryList(7, []protocol.InventoryItem{{
		UUID: "i-1", TemplateID: 2801001, ExtFlag: 32, Count: -1, Level: 1, CreateTime: 1700000000, SlotNo: -1,
	}}, 1), "0700000001000300692d3169bd2a000000000020000000ffffffff01000000000000000000000000000000f15365ffff01")

	// Skin Gacha (S1163, S1164, S1165, S1185)
	assertBytes("S1163", protocol.EncodeTankSkinChipInfo([]protocol.TankSkinChipInfo{{SkinID: 2901001, Schedule: 42}}), "12008b0400000000010009442c002a000000")
	assertBytes("S1164", protocol.EncodeSkinChipResult(protocol.BuySkinChipOK, 2901001, 43), "14008c04000000000100000009442c002b000000")
	assertBytes("S1165", protocol.EncodeGetTankSkinResult(protocol.GetTankSkinOK, 2901001), "10008d04000000000100000009442c00")
	assertBytes("S1185", protocol.EncodeRepeatGiveTankSkin(3000151), "0c00a1040000000057c72d00")
}

func TestEncodeFrameSafeRejectsOversizedPayloadWithoutPanic(t *testing.T) {
	maxPayload := make([]byte, protocol.MaxFrameSize-protocol.HeaderSize)
	if frame, err := protocol.EncodeFrameSafe(protocol.MsgSTip, maxPayload); err != nil || len(frame) != protocol.MaxFrameSize {
		t.Fatalf("max payload = (len=%d, %v), want (65535, nil)", len(frame), err)
	}
	tooLarge := make([]byte, protocol.MaxFrameSize-protocol.HeaderSize+1)
	if _, err := protocol.EncodeFrameSafe(protocol.MsgSTip, tooLarge); err != protocol.ErrFrameTooLarge {
		t.Fatalf("oversized payload err = %v, want ErrFrameTooLarge", err)
	}
}
