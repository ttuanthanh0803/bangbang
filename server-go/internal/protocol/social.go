package protocol

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"sort"
	"strconv"
)

const (
	// MailV1MaxRequestBytes caps C60000 JSON body length matching offline_mail.py MAX_REQUEST_BYTES.
	MailV1MaxRequestBytes = 2048
	// MailV1MaxReplyBytes caps S60001 JSON body length matching offline_mail.py MAX_REPLY_BYTES.
	MailV1MaxReplyBytes = 60000
)

// GuildBuddyWire describes a guild member, applicant, or friend in S1508 / S1816 / S10001 / S10005 / S10006 / S1903.
type GuildBuddyWire struct {
	ProfileID     uint32
	CharUUID      string
	Name          string
	Level         uint8
	Sex           uint8
	Connected     bool
	State         uint8
	RoomType      uint8
	VIPLevel      uint8
	ELOSectionID  uint8
	ELO           int16
	LastSeen      uint32
	Avatar        uint32
	DecorateID    uint32
	HonorID       uint32
	BoosterAttack uint32
}

// GuildInfoWire describes a guild header in S1800.
type GuildInfoWire struct {
	ID         uint32
	Name       string
	Level      uint32
	LeaderUUID string
	ViceUUID   string
	Notice     string
	Coin       int32
	Created    uint32
	Settings   int32
	MinLevel   uint32
	MinLadder  uint32
	Recruit    string
}

// GuildTeamWire describes a guild team in S1800.
type GuildTeamWire struct {
	ID         uint32
	GuildID    uint32
	Name       string
	LeaderUUID string
	Created    uint32
	Level      uint32
	Coin       int32
	Glory      int32
	Merit      int32
	ExtFlag    uint32
}

// GuildMemberWire describes a guild member row in S1831.
type GuildMemberWire struct {
	TeamID      uint32
	CharUUID    string
	ProfileID   uint32
	Joined      uint32
	Transferred uint32
	Merit       int32
	AllMerit    int32
}

// GuildApplyRef maps an applicant profile ID to an inviter name in S1816.
type GuildApplyRef struct {
	ProfileID uint32
	Inviter   string
}

// GuildSkillSlotWire describes an equipped guild skill slot in S1350.
type GuildSkillSlotWire struct {
	Slot  uint32
	Group uint32
	Level uint32
}

// WriteBuddyBrief writes a BUDDY_BRIEF record to w.
func WriteBuddyBrief(w *Writer, b GuildBuddyWire) {
	w.WriteU32(b.ProfileID)
	w.WritePString(b.CharUUID)
	w.WritePString(b.Name)
	w.WritePString("")
	w.WriteU8(b.Level)
	w.WriteU8(b.Sex)
	if b.Connected {
		w.WriteU8(1)
	} else {
		w.WriteU8(0)
	}
	w.WriteU8(b.State)
	w.WriteU8(b.RoomType)
	w.WriteU8(b.VIPLevel)
	w.WriteU8(0)
	w.WriteU8(b.ELOSectionID)
	w.WriteI16(b.ELO)
	w.WriteU32(0)
	w.WriteU32(b.LastSeen)
	w.WriteU32(b.Avatar)
	w.WriteU32(b.DecorateID)
	w.WriteU32(b.HonorID)
	w.WriteU32(b.BoosterAttack)
}

func writeGuildBuddy(w *Writer, b GuildBuddyWire) {
	WriteBuddyBrief(w, b)
}

// EncodeGuildBuddyList builds S1508 (guild member buddy list).
func EncodeGuildBuddyList(buddies []GuildBuddyWire) []byte {
	w := NewWriter(2 + len(buddies)*64)
	w.WriteU16(uint16(len(buddies)))
	for _, b := range buddies {
		writeGuildBuddy(w, b)
	}
	return EncodeFrame(MsgSGuildBuddyList, w.Bytes())
}

// EncodeGuildInfo builds S1800 (guild header + teams + caller's team ID).
func EncodeGuildInfo(g GuildInfoWire, teams []GuildTeamWire, myTeamID uint32) []byte {
	w := NewWriter(128 + len(teams)*64)
	w.WriteU32(g.ID)
	w.WritePString(g.Name)
	w.WriteU32(g.Level)
	w.WritePString(g.LeaderUUID)
	w.WritePString(g.ViceUUID)
	w.WritePString(g.Notice)
	w.WriteU32(0)
	w.WriteI32(g.Coin)
	w.WriteU32(g.Created)
	w.WriteI32(g.Settings)
	w.WriteU32(g.MinLevel)
	w.WriteU32(g.MinLadder)
	w.WritePString(g.Recruit)
	w.WriteU32(0)
	w.WriteU32(0)

	w.WriteU16(uint16(len(teams)))
	for _, t := range teams {
		w.WriteU32(t.ID)
		w.WriteU32(t.GuildID)
		w.WritePString(t.Name)
		w.WritePString(t.LeaderUUID)
		w.WriteU32(0)
		w.WriteU32(0)
		w.WriteU32(t.Created)
		w.WriteU32(t.Level)
		w.WriteI32(t.Coin)
		w.WriteI32(t.Glory)
		w.WriteI32(t.Merit)
		w.WriteU32(t.ExtFlag)
		w.WriteU32(0)
	}
	w.WriteU32(myTeamID)
	return EncodeFrame(MsgSGuildInfo, w.Bytes())
}

// EncodeGuildTeamMembers builds S1831 (members of one guild team).
func EncodeGuildTeamMembers(guildID, teamID uint32, members []GuildMemberWire) []byte {
	w := NewWriter(14 + len(members)*48)
	w.WriteU32(0)
	w.WriteU32(guildID)
	w.WriteU32(teamID)
	w.WriteU16(uint16(len(members)))
	for _, m := range members {
		w.WriteU32(m.TeamID)
		w.WritePString(m.CharUUID)
		w.WriteU32(m.ProfileID)
		w.WriteU32(m.Joined)
		w.WriteU32(m.Transferred)
		w.WriteI32(m.Merit)
		w.WriteI32(m.AllMerit)
		w.WriteU32(0)
		w.WriteU32(0)
	}
	return EncodeFrame(MsgSGuildTeamMembers, w.Bytes())
}

// EncodeGuildSkillList builds S1832 (guild research) or S1351 (learned skills).
func EncodeGuildSkillList(msgID uint16, skills map[string]int32, reset bool) []byte {
	keys := make([]string, 0, len(skills))
	for k := range skills {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	w := NewWriter(6 + len(keys)*8)
	w.WriteU16(uint16(len(keys)))
	for _, k := range keys {
		gid, _ := strconv.ParseUint(k, 10, 32)
		w.WriteU32(uint32(gid))
		w.WriteU32(uint32(skills[k]))
	}
	if reset {
		w.WriteU32(1)
	} else {
		w.WriteU32(0)
	}
	return EncodeFrame(msgID, w.Bytes())
}

// EncodeGuildSkillSlots builds S1350 (equipped skill slots + unlocked bitmask).
func EncodeGuildSkillSlots(slots map[string][2]int32, flags uint32) []byte {
	keys := make([]string, 0, len(slots))
	for k := range slots {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	w := NewWriter(6 + len(keys)*12)
	w.WriteU16(uint16(len(keys)))
	for _, k := range keys {
		slotNum, _ := strconv.ParseUint(k, 10, 32)
		pair := slots[k]
		w.WriteU32(uint32(slotNum))
		w.WriteU32(uint32(pair[0]))
		w.WriteU32(uint32(pair[1]))
	}
	w.WriteU32(flags)
	return EncodeFrame(MsgSGuildSkillSlots, w.Bytes())
}

// EncodeGuildApplyList builds S1816 (pending guild applications + inviter refs).
func EncodeGuildApplyList(applicants []GuildBuddyWire, refs []GuildApplyRef) []byte {
	w := NewWriter(4 + len(applicants)*64 + len(refs)*24)
	w.WriteU16(uint16(len(applicants)))
	for _, a := range applicants {
		writeGuildBuddy(w, a)
	}
	w.WriteU16(uint16(len(refs)))
	for _, r := range refs {
		w.WriteU32(r.ProfileID)
		w.WritePString(r.Inviter)
	}
	return EncodeFrame(MsgSGuildApplyList, w.Bytes())
}

// EncodeGuildDailyCounters builds S1045 (<HIiIiIi: 3, 2, joinedToday, 12, silverDonation, 220, cashDonation).
func EncodeGuildDailyCounters(joinedToday bool, silverDonation, cashDonation int32) []byte {
	w := NewWriter(26)
	w.WriteU16(3)
	w.WriteU32(2)
	if joinedToday {
		w.WriteI32(1)
	} else {
		w.WriteI32(0)
	}
	w.WriteU32(12)
	w.WriteI32(silverDonation)
	w.WriteU32(220)
	w.WriteI32(cashDonation)
	return EncodeFrame(MsgSCrystalLimit, w.Bytes())
}

// EncodeGuildMemberRemoved builds S1801 (left) or S1802 (kicked) carrying pstr(charUUID).
func EncodeGuildMemberRemoved(msgID uint16, charUUID string) []byte {
	w := NewWriter(2 + len(charUUID))
	w.WritePString(charUUID)
	return EncodeFrame(msgID, w.Bytes())
}

// EncodeGuildInviteNotify builds S1804 (guild invite notification).
func EncodeGuildInviteNotify(senderName string, guildID uint32, guildName string, teamID uint32, teamName string) []byte {
	w := NewWriter(32 + len(senderName) + len(guildName) + len(teamName))
	w.WritePString(senderName)
	w.WriteU32(guildID)
	w.WritePString(guildName)
	w.WriteU32(teamID)
	w.WritePString(teamName)
	w.WriteU8(1)
	return EncodeFrame(MsgSGuildInviteNotify, w.Bytes())
}

// EncodeGuildTeamInviteNotify builds S1830 (team transfer invite notification).
func EncodeGuildTeamInviteNotify(senderUUID, targetUUID string, teamID uint32, teamName string) []byte {
	w := NewWriter(16 + len(senderUUID) + len(targetUUID) + len(teamName))
	w.WritePString(senderUUID)
	w.WritePString(targetUUID)
	w.WriteU32(teamID)
	w.WritePString(teamName)
	return EncodeFrame(MsgSGuildTeamInviteNotify, w.Bytes())
}

// EncodeMailUnreadCount builds S1230 (<i: unreadCount).
func EncodeMailUnreadCount(unread int32) []byte {
	w := NewWriter(4)
	w.WriteI32(unread)
	return EncodeFrame(MsgSMailUnreadCount, w.Bytes())
}

// DecodeMailV1Payload validates a C60000 <H+JSON envelope matching offline_mail.decode_request.
func DecodeMailV1Payload(body []byte) ([]byte, error) {
	if len(body) < 2 || len(body) > MailV1MaxRequestBytes+2 {
		return nil, errors.New("gói thư không hợp lệ")
	}
	declared := int(binary.LittleEndian.Uint16(body[:2]))
	if declared <= 0 || declared > MailV1MaxRequestBytes || len(body) < declared+2 || !AllZeroBytes(body[declared+2:]) {
		return nil, errors.New("chiều dài gói thư không khớp")
	}
	return body[2 : declared+2], nil
}

// EncodeMailV1Reply serializes a JSON reply envelope as S60001 (<H length prefix + JSON).
func EncodeMailV1Reply(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	raw := bytes.TrimRight(buf.Bytes(), "\n")
	if len(raw) > MailV1MaxReplyBytes {
		return nil, errors.New("thư vượt giới hạn gói tin; chưa thay đổi dữ liệu")
	}
	body := make([]byte, 2+len(raw))
	binary.LittleEndian.PutUint16(body[:2], uint16(len(raw)))
	copy(body[2:], raw)
	return EncodeFrame(MsgSMailV1Reply, body), nil
}
