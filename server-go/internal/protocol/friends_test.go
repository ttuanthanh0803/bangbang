package protocol_test

import (
	"encoding/binary"
	"testing"

	"github.com/bangbang/server-go/internal/protocol"
)

func TestFriendRequestDecoders(t *testing.T) {
	// C750 RequestAddFriend
	w := protocol.NewWriter(32)
	w.WritePString("Alice")
	w.WriteU8(2)
	name, origin, err := protocol.DecodeRequestAddFriend(w.Bytes())
	if err != nil || name != "Alice" || origin != 2 {
		t.Fatalf("DecodeRequestAddFriend = (%q, %d, %v), want (Alice, 2, nil)", name, origin, err)
	}

	// C751 ApproveFriendApply
	w = protocol.NewWriter(16)
	w.WritePString("cu-1")
	uuid, err := protocol.DecodeApproveFriendApply(w.Bytes())
	if err != nil || uuid != "cu-1" {
		t.Fatalf("DecodeApproveFriendApply = (%q, %v), want (cu-1, nil)", uuid, err)
	}

	// C753 IgnoreFriendApply
	w = protocol.NewWriter(16)
	w.WritePString("cu-2")
	uuid, err = protocol.DecodeIgnoreFriendApply(w.Bytes())
	if err != nil || uuid != "cu-2" {
		t.Fatalf("DecodeIgnoreFriendApply = (%q, %v), want (cu-2, nil)", uuid, err)
	}

	// C712 RequestDeleteSocialRelation
	w = protocol.NewWriter(20)
	w.WriteU32(protocol.SocialRelTypeFriend)
	w.WritePString("cu-3")
	relTypeU32, uuid, err := protocol.DecodeDeleteSocialRelation(w.Bytes())
	if err != nil || relTypeU32 != protocol.SocialRelTypeFriend || uuid != "cu-3" {
		t.Fatalf("DecodeDeleteSocialRelation = (%d, %q, %v)", relTypeU32, uuid, err)
	}

	// C701 RequestAddRelation
	w = protocol.NewWriter(20)
	w.WritePString("Bob")
	w.WriteI32(protocol.RelationTypeBlack)
	name, relTypeI32, err := protocol.DecodeRequestAddRelation(w.Bytes())
	if err != nil || name != "Bob" || relTypeI32 != protocol.RelationTypeBlack {
		t.Fatalf("DecodeRequestAddRelation = (%q, %d, %v)", name, relTypeI32, err)
	}

	// C702 RequestDeleteRelation
	w = protocol.NewWriter(20)
	w.WritePString("cu-4")
	w.WriteI32(protocol.RelationTypeBlack)
	uuid, relTypeI32, err = protocol.DecodeRequestDeleteRelation(w.Bytes())
	if err != nil || uuid != "cu-4" || relTypeI32 != protocol.RelationTypeBlack {
		t.Fatalf("DecodeRequestDeleteRelation = (%q, %d, %v)", uuid, relTypeI32, err)
	}

	// C606 RequestCharState
	w = protocol.NewWriter(16)
	w.WritePString("cu-5")
	uuid, err = protocol.DecodeRequestCharState(w.Bytes())
	if err != nil || uuid != "cu-5" {
		t.Fatalf("DecodeRequestCharState = (%q, %v), want (cu-5, nil)", uuid, err)
	}

	// C707 RequestQuickAddFriend
	w = protocol.NewWriter(4)
	w.WriteU32(4)
	cnt, err := protocol.DecodeRequestQuickAddFriend(w.Bytes())
	if err != nil || cnt != 4 {
		t.Fatalf("DecodeRequestQuickAddFriend = (%d, %v), want (4, nil)", cnt, err)
	}
}

func TestFriendResponseEncoders(t *testing.T) {
	buddy := protocol.GuildBuddyWire{
		ProfileID:  42,
		CharUUID:   "cu-42",
		Name:       "Bob",
		Level:      10,
		Sex:        1,
		Connected:  true,
		VIPLevel:   2,
		Avatar:     2801001,
		DecorateID: 123,
	}

	for _, tc := range []struct {
		name  string
		frame []byte
		msgID uint16
	}{
		{"S10001", protocol.EncodeNotifyAddFriend([]protocol.GuildBuddyWire{buddy}), protocol.MsgSNotifyAddFriend},
		{"S10005", protocol.EncodeNotifyInitFriendData([]protocol.GuildBuddyWire{buddy}), protocol.MsgSNotifyInitFriendData},
		{"S10006", protocol.EncodeNotifyRefreshFriendData([]protocol.GuildBuddyWire{buddy}), protocol.MsgSNotifyRefreshFriendData},
		{"S10002", protocol.EncodeNotifyFriendApplyList([]protocol.FriendApplyWire{{CharUUID: "cu-1", Name: "Alice", AvatarID: 2801001, Level: 5, VIPLevel: 1, Sex: 2, ELOSectionID: 0, ApplyOrigin: 1}}), protocol.MsgSNotifyFriendApplyList},
		{"S10003", protocol.EncodeNotifyFriendApplyCount(3), protocol.MsgSNotifyFriendApplyCount},
		{"S10004", protocol.EncodeNotifyApplyFriendResult(protocol.ApplyFriendOK), protocol.MsgSNotifyApplyFriendResult},
		{"S1911", protocol.EncodeNotifyRemoveSocialRelation(protocol.SocialRelTypeFriend, "cu-42"), protocol.MsgSRemoveSocialRelation},
		{"S1900", protocol.EncodeNotifyRelationInit([]protocol.RelationFriendWire{{FriendUUID: "cu-1", FriendFlag: 1}}, []string{"cu-9"}), protocol.MsgSRelationInit},
		{"S1903", protocol.EncodeNotifyAddRelationInfo(protocol.RelationTypeBlack, buddy), protocol.MsgSRelationAdd},
		{"S1902", protocol.EncodeNotifyDeleteRelation("cu-9", protocol.RelationTypeBlack), protocol.MsgSRelationDelete},
		{"S1509", protocol.EncodeUpdateBuddyBrief(buddy), protocol.MsgSUpdateBuddyBrief},
		{"S1716", protocol.EncodeNotifyCharState(protocol.CharStateWire{
			TargetUUID: "cu-42",
			State:      2,
			RoomID:     101,
			RoomType:   1,
			SceneID:    500,
			GuildID:    7,
			GuildLevel: 3,
			GuildName:  "AlphaGuild",
			TeamID:     11,
			TeamLevel:  2,
			TeamName:   "AlphaTeam",
		}), protocol.MsgSNotifyCharState},
	} {
		if len(tc.frame) < protocol.HeaderSize {
			t.Fatalf("%s frame too short: %d", tc.name, len(tc.frame))
		}
		if gotLen := int(binary.LittleEndian.Uint16(tc.frame[0:2])); gotLen != len(tc.frame) {
			t.Fatalf("%s len = %d, want %d", tc.name, gotLen, len(tc.frame))
		}
		if gotMsgID := binary.LittleEndian.Uint16(tc.frame[2:4]); gotMsgID != tc.msgID {
			t.Fatalf("%s MsgID = %d, want %d", tc.name, gotMsgID, tc.msgID)
		}
	}

	if !protocol.IsAllowedMessage(protocol.RoleGATE, protocol.MsgCRequestAddFriend) {
		t.Fatal("expected MsgCRequestAddFriend to be allowed on RoleGATE")
	}
	if !protocol.IsAllowedMessage(protocol.RoleGATE, protocol.MsgCDeleteSocialRelation) {
		t.Fatal("expected MsgCDeleteSocialRelation to be allowed on RoleGATE")
	}
	if !protocol.IsAllowedMessage(protocol.RoleGATE, protocol.MsgCRelationAdd) {
		t.Fatal("expected MsgCRelationAdd to be allowed on RoleGATE")
	}
	if !protocol.IsAllowedMessage(protocol.RoleGATE, protocol.MsgCRequestCharState) {
		t.Fatal("expected MsgCRequestCharState to be allowed on RoleGATE")
	}
	if !protocol.IsAllowedMessage(protocol.RoleGATE, protocol.MsgCRequestQuickAddFriend) {
		t.Fatal("expected MsgCRequestQuickAddFriend to be allowed on RoleGATE")
	}
}
