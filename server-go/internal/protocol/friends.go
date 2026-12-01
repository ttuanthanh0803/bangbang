package protocol

// Relation types matching sixcube.protocol.FriendMessage.RELATION_TYPE.
const (
	RelationTypeNone      int32 = 0
	RelationTypeAttention int32 = 1 << 0
	RelationTypeBlack     int32 = 1 << 1
)

// Social relation types matching sixcube.protocol.BulkDataEnum.SOCIAL_RELTYPE.
const (
	SocialRelTypeNone     uint32 = 0
	SocialRelTypeTrainee  uint32 = 1
	SocialRelTypeMarriage uint32 = 2
	SocialRelTypeFriend   uint32 = 3
)

// Friend apply result codes matching sixcube.protocol.FriendMessage.NotifyApplyFriendResult.
const (
	ApplyFriendNone             uint8 = 0
	ApplyFriendOK               uint8 = 1
	ApplyFriendErrApplyListFull uint8 = 2
	ApplyFriendErrInBlacklist   uint8 = 3
	ApplyFriendErrClosed        uint8 = 4
	ApplyFriendErrAlreadyApply  uint8 = 5
	ApplyFriendErrAlreadyFriend uint8 = 6
	ApplyFriendErrCannotAddSelf uint8 = 7
	ApplyFriendErrInSelfBlack   uint8 = 8
	ApplyFriendErrSelfFull      uint8 = 9
)

// SettingFlagRejectFriendApply is CHAR_SETTING_FLAG_BIT.CSFB_REJECT_FRIEND_APPLY (1 << 15).
const SettingFlagRejectFriendApply uint32 = 1 << 15

// SettingFlagRejectStranger is CHAR_SETTING_FLAG_BIT.CSFB_REJECT_STRANGER (1 << 16).
const SettingFlagRejectStranger uint32 = 1 << 16

// PlayerListTypeQuickFriendAdd is PLAYER_LIST_TYPE.PLT_QUICKFRIENDADD (11).
const PlayerListTypeQuickFriendAdd uint8 = 11

// FriendApplyWire describes a pending friend request in S10002 (FriendApplyInfo).
type FriendApplyWire struct {
	CharUUID     string
	Name         string
	AvatarID     uint32
	Level        uint8
	VIPLevel     uint8
	Sex          uint8
	ELOSectionID uint8
	ApplyOrigin  uint8
}

// RelationFriendWire describes an attention relation entry in S1900 (RelationFriendInfo).
type RelationFriendWire struct {
	FriendUUID string
	FriendFlag uint32
}

// DecodeRequestAddFriend decodes C750 (RequestAddFriend).
func DecodeRequestAddFriend(payload []byte) (targetName string, applyOrigin uint8, err error) {
	r := NewReader(payload)
	targetName, err = r.ReadString(256, false)
	if err != nil {
		return "", 0, err
	}
	applyOrigin, err = r.ReadU8()
	if err != nil {
		return "", 0, err
	}
	return targetName, applyOrigin, nil
}

// DecodeApproveFriendApply decodes C751 (ApproveFriendApply).
func DecodeApproveFriendApply(payload []byte) (string, error) {
	r := NewReader(payload)
	return r.ReadString(256, false)
}

// DecodeIgnoreFriendApply decodes C753 (IgnoreFriendApply).
func DecodeIgnoreFriendApply(payload []byte) (string, error) {
	r := NewReader(payload)
	return r.ReadString(256, false)
}

// DecodeDeleteSocialRelation decodes C712 (RequestDeleteSocialRelation).
func DecodeDeleteSocialRelation(payload []byte) (relType uint32, targetUUID string, err error) {
	r := NewReader(payload)
	relType, err = r.ReadU32()
	if err != nil {
		return 0, "", err
	}
	targetUUID, err = r.ReadString(256, false)
	if err != nil {
		return 0, "", err
	}
	return relType, targetUUID, nil
}

// DecodeRequestAddRelation decodes C701 (RequestAddRelation).
func DecodeRequestAddRelation(payload []byte) (targetName string, relType int32, err error) {
	r := NewReader(payload)
	targetName, err = r.ReadString(256, false)
	if err != nil {
		return "", 0, err
	}
	relType, err = r.ReadI32()
	if err != nil {
		return "", 0, err
	}
	return targetName, relType, nil
}

// DecodeRequestDeleteRelation decodes C702 (RequestDeleteRelation).
func DecodeRequestDeleteRelation(payload []byte) (targetUUID string, relType int32, err error) {
	r := NewReader(payload)
	targetUUID, err = r.ReadString(256, false)
	if err != nil {
		return "", 0, err
	}
	relType, err = r.ReadI32()
	if err != nil {
		return "", 0, err
	}
	return targetUUID, relType, nil
}

func encodeBuddyBriefListFrame(msgID uint16, buddies []GuildBuddyWire) []byte {
	w := NewWriter(2 + len(buddies)*64)
	w.WriteU16(uint16(len(buddies)))
	for _, b := range buddies {
		WriteBuddyBrief(w, b)
	}
	return EncodeFrame(msgID, w.Bytes())
}

// EncodeNotifyAddFriend builds S10001 (NotifyAddFriend).
func EncodeNotifyAddFriend(friends []GuildBuddyWire) []byte {
	return encodeBuddyBriefListFrame(MsgSNotifyAddFriend, friends)
}

// EncodeNotifyInitFriendData builds S10005 (NotifyInitFriendData).
func EncodeNotifyInitFriendData(friends []GuildBuddyWire) []byte {
	return encodeBuddyBriefListFrame(MsgSNotifyInitFriendData, friends)
}

// EncodeNotifyRefreshFriendData builds S10006 (NotifyRefreshFriendData).
func EncodeNotifyRefreshFriendData(friends []GuildBuddyWire) []byte {
	return encodeBuddyBriefListFrame(MsgSNotifyRefreshFriendData, friends)
}

// EncodeNotifyFriendApplyList builds S10002 (NotifyFriendApplyList).
func EncodeNotifyFriendApplyList(applies []FriendApplyWire) []byte {
	w := NewWriter(2 + len(applies)*40)
	w.WriteU16(uint16(len(applies)))
	for _, a := range applies {
		w.WritePString(a.CharUUID)
		w.WritePString(a.Name)
		w.WriteU32(a.AvatarID)
		w.WriteU8(a.Level)
		w.WriteU8(a.VIPLevel)
		w.WriteU8(a.Sex)
		w.WriteU8(a.ELOSectionID)
		w.WriteU8(a.ApplyOrigin)
	}
	return EncodeFrame(MsgSNotifyFriendApplyList, w.Bytes())
}

// EncodeNotifyFriendApplyCount builds S10003 (NotifyFriendApplyCount).
func EncodeNotifyFriendApplyCount(count uint8) []byte {
	w := NewWriter(1)
	w.WriteU8(count)
	return EncodeFrame(MsgSNotifyFriendApplyCount, w.Bytes())
}

// EncodeNotifyApplyFriendResult builds S10004 (NotifyApplyFriendResult).
func EncodeNotifyApplyFriendResult(result uint8) []byte {
	w := NewWriter(1)
	w.WriteU8(result)
	return EncodeFrame(MsgSNotifyApplyFriendResult, w.Bytes())
}

// EncodeNotifyRemoveSocialRelation builds S1911 (NotifyRemoveSocialRelation).
func EncodeNotifyRemoveSocialRelation(relType uint32, targetUUID string) []byte {
	w := NewWriter(6 + len(targetUUID))
	w.WriteU32(relType)
	w.WritePString(targetUUID)
	return EncodeFrame(MsgSRemoveSocialRelation, w.Bytes())
}

// EncodeNotifyRelationInit builds S1900 (NotifyRelationInit).
func EncodeNotifyRelationInit(attentions []RelationFriendWire, blacks []string) []byte {
	w := NewWriter(4 + len(attentions)*24 + len(blacks)*16)
	w.WriteU16(uint16(len(attentions)))
	for _, a := range attentions {
		w.WritePString(a.FriendUUID)
		w.WriteU32(a.FriendFlag)
	}
	w.WriteU16(uint16(len(blacks)))
	for _, b := range blacks {
		w.WritePString(b)
	}
	return EncodeFrame(MsgSRelationInit, w.Bytes())
}

// EncodeNotifyAddRelationInfo builds S1903 (NotifyAddRelationInfo).
func EncodeNotifyAddRelationInfo(relType int32, info GuildBuddyWire) []byte {
	w := NewWriter(68)
	w.WriteI32(relType)
	WriteBuddyBrief(w, info)
	return EncodeFrame(MsgSRelationAdd, w.Bytes())
}

// EncodeNotifyDeleteRelation builds S1902 (NotifyDeleteRelation).
func EncodeNotifyDeleteRelation(targetUUID string, relType int32) []byte {
	w := NewWriter(6 + len(targetUUID))
	w.WritePString(targetUUID)
	w.WriteI32(relType)
	return EncodeFrame(MsgSRelationDelete, w.Bytes())
}

// CharStateWire describes a player's live state in S1716 (NotifyCharState).
type CharStateWire struct {
	TargetUUID string
	State      uint8
	RoomID     uint32
	RoomType   uint8
	SceneID    uint32
	GuildID    uint32
	GuildLevel uint8
	GuildName  string
	TeamID     uint32
	TeamLevel  uint8
	TeamName   string
}

// DecodeRequestCharState decodes C606 (RequestCharState).
func DecodeRequestCharState(payload []byte) (string, error) {
	r := NewReader(payload)
	return r.ReadString(256, false)
}

// EncodeNotifyCharState builds S1716 (NotifyCharState).
func EncodeNotifyCharState(st CharStateWire) []byte {
	w := NewWriter(32 + len(st.TargetUUID) + len(st.GuildName) + len(st.TeamName))
	w.WritePString(st.TargetUUID)
	w.WriteU8(st.State)
	w.WriteU32(st.RoomID)
	w.WriteU8(st.RoomType)
	w.WriteU32(st.SceneID)
	w.WriteU32(st.GuildID)
	w.WriteU8(st.GuildLevel)
	w.WritePString(st.GuildName)
	w.WriteU32(st.TeamID)
	w.WriteU8(st.TeamLevel)
	w.WritePString(st.TeamName)
	return EncodeFrame(MsgSNotifyCharState, w.Bytes())
}

// EncodeUpdateBuddyBrief builds S1509 (UpdateBuddyBrief).
func EncodeUpdateBuddyBrief(b GuildBuddyWire) []byte {
	w := NewWriter(64)
	WriteBuddyBrief(w, b)
	return EncodeFrame(MsgSUpdateBuddyBrief, w.Bytes())
}

// DecodeRequestQuickAddFriend decodes C707 (RequestQuickAddFriend).
func DecodeRequestQuickAddFriend(payload []byte) (uint32, error) {
	r := NewReader(payload)
	return r.ReadU32()
}

