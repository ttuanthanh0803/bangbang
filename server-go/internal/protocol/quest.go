package protocol

import "encoding/json"

// Native Flash Quest state and list type constants.
const (
	QuestStateNone     uint32 = 0
	QuestStateNew      uint32 = 1
	QuestStateGoing    uint32 = 2
	QuestStateComplete uint32 = 3
	QuestStateOver     uint32 = 4

	QuestListInit int32 = 1
	QuestListAdd  int32 = 2
)

// NativeQuestInfo mirrors sixcube.protocol.QuestMessage.QuestInfo.
type NativeQuestInfo struct {
	ID         uint32
	State      uint32
	CheckCount uint32
	AcceptTime uint32
	BeginTime  uint32
	EndTime    uint32
	ChangeTime uint32
}

func writeNativeQuestInfo(w *Writer, q NativeQuestInfo) {
	w.WriteU32(q.ID)
	w.WriteU32(q.State)
	w.WriteU32(q.CheckCount)
	w.WriteU32(q.AcceptTime)
	w.WriteU32(q.BeginTime)
	w.WriteU32(q.EndTime)
	w.WriteU32(q.ChangeTime)
}

// EncodeNotifyQuestList builds MsgSNotifyQuestList (1250).
func EncodeNotifyQuestList(listType int32, quests []NativeQuestInfo) []byte {
	w := NewWriter(6 + len(quests)*28)
	w.WriteU16(uint16(len(quests)))
	for _, q := range quests {
		writeNativeQuestInfo(w, q)
	}
	w.WriteI32(listType)
	return EncodeFrame(MsgSNotifyQuestList, w.Bytes())
}

// EncodeNotifyQuestInfo builds MsgSNotifyQuestInfo (1251).
func EncodeNotifyQuestInfo(q NativeQuestInfo) []byte {
	w := NewWriter(28)
	writeNativeQuestInfo(w, q)
	return EncodeFrame(MsgSNotifyQuestInfo, w.Bytes())
}

// EncodeNotifyCompleteQuest builds MsgSNotifyCompleteQuest (1253).
func EncodeNotifyCompleteQuest(questID uint32) []byte {
	w := NewWriter(4)
	w.WriteU32(questID)
	return EncodeFrame(MsgSNotifyCompleteQuest, w.Bytes())
}

// EncodeNotifyCompleteQuestFail builds MsgSNotifyCompleteQuestFail (1254).
func EncodeNotifyCompleteQuestFail(questID uint32) []byte {
	w := NewWriter(4)
	w.WriteU32(questID)
	return EncodeFrame(MsgSNotifyCompleteQuestFail, w.Bytes())
}

// DecodeRequestCompleteQuest parses MsgCCompleteQuest (280).
func DecodeRequestCompleteQuest(payload []byte) (uint32, uint32, error) {
	r := NewReader(payload)
	qid, err := r.ReadU32()
	if err != nil {
		return 0, 0, err
	}
	cho, err := r.ReadU32()
	if err != nil {
		return 0, 0, err
	}
	return qid, cho, nil
}

// EncodeQuestV1Frame serializes a JSON-encoded Quest V1 payload into a Sixcube frame.
func EncodeQuestV1Frame(msgID uint16, payload any) ([]byte, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	if len(raw) > 60000 {
		return nil, ErrFrameTooLarge
	}
	w := NewWriter(len(raw) + 2)
	w.WritePString(string(raw))
	return EncodeFrameSafe(msgID, w.Bytes())
}
