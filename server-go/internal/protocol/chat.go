package protocol

import (
	"errors"
	"fmt"
)

// CHAT_CHANNEL bitmask constants matching sixcube.protocol.ShareTypes.CHAT_CHANNEL.
const (
	ChatChannelUnspecific int32 = 0
	ChatChannelPrivate    int32 = 1 << 0
	ChatChannelNormal     int32 = 1 << 1
	ChatChannelTeam       int32 = 1 << 2
	ChatChannelRoom       int32 = 1 << 3
	ChatChannelRoomCamp   int32 = 1 << 4
	ChatChannelScene      int32 = 1 << 5
	ChatChannelSceneCamp  int32 = 1 << 6
	ChatChannelWorld      int32 = 1 << 7
	ChatChannelBugle      int32 = 1 << 8
	ChatChannelGM         int32 = 1 << 9
	ChatChannelGuild      int32 = 1 << 10
	ChatChannelGlobal     int32 = 1 << 11
	ChatChannelMask       int32 = 4095
)

// ENUM_CHAT_ERROR constants matching sixcube.protocol.ShareTypes.ENUM_CHAT_ERROR.
const (
	ChatErrUnspecific         int32 = 0
	ChatErrAuthOK             int32 = 1
	ChatErrAuthInvalidKey     int32 = 2
	ChatErrAuthNoPlayer       int32 = 3
	ChatErrPrivateNoPlayer    int32 = 4
	ChatErrBeenBlocked        int32 = 5
	ChatErrNormalChannelLimit int32 = 6
	ChatErrBanChat            int32 = 7
)

// BULLETIN_POSITION bitmask constants matching sixcube.protocol.BulkDataEnum.BULLETIN_POSITION.
const (
	BulletinPosNone     uint32 = 0
	BulletinPosChat     uint32 = 1 << 0
	BulletinPosCenter   uint32 = 1 << 1
	BulletinPosRoll     uint32 = 1 << 2
	BulletinPosGuild    uint32 = 1 << 3
	BulletinPosChatRoll uint32 = 1 << 4
)

// ChatContents mirrors sixcube.protocol.ShareTypes.ChatContents in wire order.
type ChatContents struct {
	Channel        int32
	SenderVipLvl   uint8
	SenderGmLv     uint8
	ReceiverVipLvl uint8
	SenderOid      uint32
	SenderUUID     string
	Sender         string
	SenderGid      uint32
	ReceiverOid    uint32
	ReceiverUUID   string
	Receiver       string
	Content        string
	ParamVec       string
}

// ChatMessage mirrors sixcube.protocol.ChatMessage.ChatMessage (MsgID 450).
type ChatMessage struct {
	Contents       ChatContents
	RecvClientTime int64
	RecvChatTime   int64
}

// ChatErrorInfo mirrors sixcube.protocol.ChatMessage.ChatErrorInfo (MsgID 3500).
type ChatErrorInfo struct {
	ErrNo   int32
	ErrDesc string
}

// SystemBulletinNotify mirrors sixcube.protocol.ChatMessage.SystemBulletinNotify (MsgID 3502).
type SystemBulletinNotify struct {
	Pos        uint32
	Color      string
	Content    string
	Platform   string
	PlayItemID uint32
}

// SystemTemplateBltNotify mirrors sixcube.protocol.ChatMessage.SystemTemplateBltNotify (MsgID 3505).
type SystemTemplateBltNotify struct {
	BltID      uint32
	Args       []string
	PlayItemID uint32
}

// DecodeChatMessage parses a C450 ChatMessage payload, allowing 0..7 trailing zero pad bytes.
func DecodeChatMessage(payload []byte) (ChatMessage, error) {
	r := NewReader(payload)
	var msg ChatMessage
	var err error
	if msg.Contents.Channel, err = r.ReadI32(); err != nil {
		return ChatMessage{}, fmt.Errorf("chat channel: %w", err)
	}
	if msg.Contents.SenderVipLvl, err = r.ReadU8(); err != nil {
		return ChatMessage{}, fmt.Errorf("chat senderVipLvl: %w", err)
	}
	if msg.Contents.SenderGmLv, err = r.ReadU8(); err != nil {
		return ChatMessage{}, fmt.Errorf("chat senderGmLv: %w", err)
	}
	if msg.Contents.ReceiverVipLvl, err = r.ReadU8(); err != nil {
		return ChatMessage{}, fmt.Errorf("chat receiverVipLvl: %w", err)
	}
	if msg.Contents.SenderOid, err = r.ReadU32(); err != nil {
		return ChatMessage{}, fmt.Errorf("chat senderOid: %w", err)
	}
	if msg.Contents.SenderUUID, err = r.ReadPString(); err != nil {
		return ChatMessage{}, fmt.Errorf("chat senderUuid: %w", err)
	}
	if msg.Contents.Sender, err = r.ReadPString(); err != nil {
		return ChatMessage{}, fmt.Errorf("chat sender: %w", err)
	}
	if msg.Contents.SenderGid, err = r.ReadU32(); err != nil {
		return ChatMessage{}, fmt.Errorf("chat senderGid: %w", err)
	}
	if msg.Contents.ReceiverOid, err = r.ReadU32(); err != nil {
		return ChatMessage{}, fmt.Errorf("chat receiverOid: %w", err)
	}
	if msg.Contents.ReceiverUUID, err = r.ReadPString(); err != nil {
		return ChatMessage{}, fmt.Errorf("chat receiverUuid: %w", err)
	}
	if msg.Contents.Receiver, err = r.ReadPString(); err != nil {
		return ChatMessage{}, fmt.Errorf("chat receiver: %w", err)
	}
	if msg.Contents.Content, err = r.ReadPString(); err != nil {
		return ChatMessage{}, fmt.Errorf("chat content: %w", err)
	}
	if msg.Contents.ParamVec, err = r.ReadPString(); err != nil {
		return ChatMessage{}, fmt.Errorf("chat paramVec: %w", err)
	}
	clientTS, err := r.ReadU64()
	if err != nil {
		return ChatMessage{}, fmt.Errorf("chat recvClientTime: %w", err)
	}
	chatTS, err := r.ReadU64()
	if err != nil {
		return ChatMessage{}, fmt.Errorf("chat recvChatTime: %w", err)
	}
	msg.RecvClientTime = int64(clientTS)
	msg.RecvChatTime = int64(chatTS)
	if rem := r.Remaining(); rem > 7 || (rem > 0 && !AllZeroBytes(r.RemainingBytes())) {
		return ChatMessage{}, errors.New("unexpected trailing bytes in C450 payload")
	}
	return msg, nil
}

// EncodeChatMessage builds an S450 ChatMessage frame.
func EncodeChatMessage(msg ChatMessage) []byte {
	c := msg.Contents
	capHint := 48 + len(c.SenderUUID) + len(c.Sender) + len(c.ReceiverUUID) + len(c.Receiver) + len(c.Content) + len(c.ParamVec)
	w := NewWriter(capHint)
	w.WriteI32(c.Channel)
	w.WriteU8(c.SenderVipLvl)
	w.WriteU8(c.SenderGmLv)
	w.WriteU8(c.ReceiverVipLvl)
	w.WriteU32(c.SenderOid)
	w.WritePString(c.SenderUUID)
	w.WritePString(c.Sender)
	w.WriteU32(c.SenderGid)
	w.WriteU32(c.ReceiverOid)
	w.WritePString(c.ReceiverUUID)
	w.WritePString(c.Receiver)
	w.WritePString(c.Content)
	w.WritePString(c.ParamVec)
	w.WriteU64(uint64(msg.RecvClientTime))
	w.WriteU64(uint64(msg.RecvChatTime))
	return EncodeFrame(MsgSChatMessage, w.Bytes())
}

// EncodeChatErrorInfo builds an S3500 ChatErrorInfo frame.
func EncodeChatErrorInfo(errNo int32, errDesc string) []byte {
	w := NewWriter(6 + len(errDesc))
	w.WriteI32(errNo)
	w.WritePString(errDesc)
	return EncodeFrame(MsgSChatErrorInfo, w.Bytes())
}

// DecodeChatErrorInfo parses an S3500 ChatErrorInfo payload.
func DecodeChatErrorInfo(payload []byte) (ChatErrorInfo, error) {
	r := NewReader(payload)
	errNo, err := r.ReadI32()
	if err != nil {
		return ChatErrorInfo{}, err
	}
	errDesc, err := r.ReadPString()
	if err != nil {
		return ChatErrorInfo{}, err
	}
	if rem := r.Remaining(); rem > 0 && !AllZeroBytes(r.RemainingBytes()) {
		return ChatErrorInfo{}, errors.New("unexpected trailing bytes in S3500 payload")
	}
	return ChatErrorInfo{ErrNo: errNo, ErrDesc: errDesc}, nil
}

// EncodeSystemBulletin builds an S3502 SystemBulletinNotify frame.
func EncodeSystemBulletin(n SystemBulletinNotify) []byte {
	w := NewWriter(16 + len(n.Color) + len(n.Content) + len(n.Platform))
	w.WriteU32(n.Pos)
	w.WritePString(n.Color)
	w.WritePString(n.Content)
	w.WritePString(n.Platform)
	w.WriteU32(n.PlayItemID)
	return EncodeFrame(MsgSSystemBulletin, w.Bytes())
}

// DecodeSystemBulletin parses an S3502 SystemBulletinNotify payload.
func DecodeSystemBulletin(payload []byte) (SystemBulletinNotify, error) {
	r := NewReader(payload)
	var n SystemBulletinNotify
	var err error
	if n.Pos, err = r.ReadU32(); err != nil {
		return SystemBulletinNotify{}, err
	}
	if n.Color, err = r.ReadPString(); err != nil {
		return SystemBulletinNotify{}, err
	}
	if n.Content, err = r.ReadPString(); err != nil {
		return SystemBulletinNotify{}, err
	}
	if n.Platform, err = r.ReadPString(); err != nil {
		return SystemBulletinNotify{}, err
	}
	if n.PlayItemID, err = r.ReadU32(); err != nil {
		return SystemBulletinNotify{}, err
	}
	if r.Remaining() != 0 {
		return SystemBulletinNotify{}, errors.New("unexpected trailing bytes in S3502 payload")
	}
	return n, nil
}

// EncodeSystemTemplateBulletin builds an S3505 SystemTemplateBltNotify frame.
func EncodeSystemTemplateBulletin(n SystemTemplateBltNotify) []byte {
	w := NewWriter(16 + len(n.Args)*16)
	w.WriteU32(n.BltID)
	w.WriteU16(uint16(len(n.Args)))
	for _, arg := range n.Args {
		w.WritePString(arg)
	}
	w.WriteU32(n.PlayItemID)
	return EncodeFrame(MsgSSystemTemplateBlt, w.Bytes())
}

// DecodeSystemTemplateBulletin parses an S3505 SystemTemplateBltNotify payload.
func DecodeSystemTemplateBulletin(payload []byte) (SystemTemplateBltNotify, error) {
	r := NewReader(payload)
	var n SystemTemplateBltNotify
	var err error
	if n.BltID, err = r.ReadU32(); err != nil {
		return SystemTemplateBltNotify{}, err
	}
	cnt, err := r.ReadU16()
	if err != nil {
		return SystemTemplateBltNotify{}, err
	}
	n.Args = make([]string, cnt)
	for i := 0; i < int(cnt); i++ {
		if n.Args[i], err = r.ReadPString(); err != nil {
			return SystemTemplateBltNotify{}, err
		}
	}
	if n.PlayItemID, err = r.ReadU32(); err != nil {
		return SystemTemplateBltNotify{}, err
	}
	if r.Remaining() != 0 {
		return SystemTemplateBltNotify{}, errors.New("unexpected trailing bytes in S3505 payload")
	}
	return n, nil
}
