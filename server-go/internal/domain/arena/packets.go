package arena

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"math"

	"github.com/bangbang/server-go/internal/protocol"
	"github.com/bangbang/server-go/internal/pycompat"
)

var (
	// ErrInvalidInputPayload indicates a malformed or truncated battle packet.
	ErrInvalidInputPayload = errors.New("invalid battle input payload")
)

// Packet represents a domain-level battle message ready for Sixcube framing.
// ViewerID == 0 broadcasts to all viewers (except ExcludeViewerID if non-zero);
// non-zero ViewerID restricts delivery to that actor ID.
type Packet struct {
	MsgID           uint16
	Payload         []byte
	ViewerID        int
	ExcludeViewerID int
}

// MoveEvent encodes one actor movement vector inside MsgSBattleScene (1564): <IhhhBB.
type MoveEvent struct {
	Owner     uint32
	X         int16
	Y         int16
	Speed     int16
	Direction uint8
	Kind      uint8
}

// EncodeMoveEvent serializes one movement vector matching combat_protocol.move_event: <IhhhBB (12 bytes).
func EncodeMoveEvent(owner uint32, x, y, speed int16, direction, kind uint8) []byte {
	buf := make([]byte, 12)
	binary.LittleEndian.PutUint32(buf[0:4], owner)
	binary.LittleEndian.PutUint16(buf[4:6], uint16(x))
	binary.LittleEndian.PutUint16(buf[6:8], uint16(y))
	binary.LittleEndian.PutUint16(buf[8:10], uint16(speed))
	buf[10] = direction
	buf[11] = kind
	return buf
}

// DecodeMoveEvent deserializes one movement vector (<IhhhBB, 12 bytes).
func DecodeMoveEvent(data []byte) (MoveEvent, error) {
	if len(data) < 12 {
		return MoveEvent{}, fmt.Errorf("%w: MoveEvent requires 12 bytes, got %d", ErrInvalidInputPayload, len(data))
	}
	return MoveEvent{
		Owner:     binary.LittleEndian.Uint32(data[0:4]),
		X:         int16(binary.LittleEndian.Uint16(data[4:6])),
		Y:         int16(binary.LittleEndian.Uint16(data[6:8])),
		Speed:     int16(binary.LittleEndian.Uint16(data[8:10])),
		Direction: data[10],
		Kind:      data[11],
	}, nil
}

// FireEvent encodes one projectile spawn inside MsgSBattleScene (1564): <IIhhhhhI.
type FireEvent struct {
	BulletID      uint32
	Owner         uint32
	SX            int16
	SY            int16
	DX            int16
	DY            int16
	Speed         int16
	SkillTemplate uint32
}

// EncodeFireEvent serializes one projectile spawn matching combat_protocol fire vectors: <IIhhhhhI (22 bytes).
func EncodeFireEvent(bulletID, owner uint32, sx, sy, dx, dy, speed int16, skillTemplate uint32) []byte {
	buf := make([]byte, 22)
	binary.LittleEndian.PutUint32(buf[0:4], bulletID)
	binary.LittleEndian.PutUint32(buf[4:8], owner)
	binary.LittleEndian.PutUint16(buf[8:10], uint16(sx))
	binary.LittleEndian.PutUint16(buf[10:12], uint16(sy))
	binary.LittleEndian.PutUint16(buf[12:14], uint16(dx))
	binary.LittleEndian.PutUint16(buf[14:16], uint16(dy))
	binary.LittleEndian.PutUint16(buf[16:18], uint16(speed))
	binary.LittleEndian.PutUint32(buf[18:22], skillTemplate)
	return buf
}

// DecodeFireEvent deserializes one projectile spawn (<IIhhhhhI, 22 bytes).
func DecodeFireEvent(data []byte) (FireEvent, error) {
	if len(data) < 22 {
		return FireEvent{}, fmt.Errorf("%w: FireEvent requires 22 bytes, got %d", ErrInvalidInputPayload, len(data))
	}
	return FireEvent{
		BulletID:      binary.LittleEndian.Uint32(data[0:4]),
		Owner:         binary.LittleEndian.Uint32(data[4:8]),
		SX:            int16(binary.LittleEndian.Uint16(data[8:10])),
		SY:            int16(binary.LittleEndian.Uint16(data[10:12])),
		DX:            int16(binary.LittleEndian.Uint16(data[12:14])),
		DY:            int16(binary.LittleEndian.Uint16(data[14:16])),
		Speed:         int16(binary.LittleEndian.Uint16(data[16:18])),
		SkillTemplate: binary.LittleEndian.Uint32(data[18:22]),
	}, nil
}

// SkillEvent encodes one skill activation visual inside MsgSBattleScene (1564): <IIIhhhhBB.
type SkillEvent struct {
	Owner   uint32
	Target  uint32
	SkillID uint32
	SX      int16
	SY      int16
	DX      int16
	DY      int16
	Ready   uint8
}

// EncodeSkillEvent serializes one skill visual matching combat_protocol.skill_event: <IIIhhhhBB (22 bytes).
func EncodeSkillEvent(owner, target, skillID uint32, sx, sy, dx, dy int16, ready uint8) []byte {
	buf := make([]byte, 22)
	binary.LittleEndian.PutUint32(buf[0:4], owner)
	binary.LittleEndian.PutUint32(buf[4:8], target)
	binary.LittleEndian.PutUint32(buf[8:12], skillID)
	binary.LittleEndian.PutUint16(buf[12:14], uint16(sx))
	binary.LittleEndian.PutUint16(buf[14:16], uint16(sy))
	binary.LittleEndian.PutUint16(buf[16:18], uint16(dx))
	binary.LittleEndian.PutUint16(buf[18:20], uint16(dy))
	buf[20] = ready
	buf[21] = 1
	return buf
}

// DecodeSkillEvent deserializes one skill activation visual (<IIIhhhhBB, 22 bytes).
func DecodeSkillEvent(data []byte) (SkillEvent, error) {
	if len(data) < 22 {
		return SkillEvent{}, fmt.Errorf("%w: SkillEvent requires 22 bytes, got %d", ErrInvalidInputPayload, len(data))
	}
	return SkillEvent{
		Owner:   binary.LittleEndian.Uint32(data[0:4]),
		Target:  binary.LittleEndian.Uint32(data[4:8]),
		SkillID: binary.LittleEndian.Uint32(data[8:12]),
		SX:      int16(binary.LittleEndian.Uint16(data[12:14])),
		SY:      int16(binary.LittleEndian.Uint16(data[14:16])),
		DX:      int16(binary.LittleEndian.Uint16(data[16:18])),
		DY:      int16(binary.LittleEndian.Uint16(data[18:20])),
		Ready:   data[20],
	}, nil
}

// ValueEvent encodes one owner+value entry inside HP/MP/Shield vectors of MsgSBattleScene (1564): <Ii.
type ValueEvent struct {
	Owner uint32
	Value int32
}

// EncodeValueEvent serializes one ValueEvent (<Ii, 8 bytes).
func EncodeValueEvent(owner uint32, value int32) []byte {
	buf := make([]byte, 8)
	binary.LittleEndian.PutUint32(buf[0:4], owner)
	binary.LittleEndian.PutUint32(buf[4:8], uint32(value))
	return buf
}

// DecodeValueEvent deserializes one ValueEvent (<Ii, 8 bytes).
func DecodeValueEvent(data []byte) (ValueEvent, error) {
	if len(data) < 8 {
		return ValueEvent{}, fmt.Errorf("%w: ValueEvent requires 8 bytes, got %d", ErrInvalidInputPayload, len(data))
	}
	return ValueEvent{
		Owner: binary.LittleEndian.Uint32(data[0:4]),
		Value: int32(binary.LittleEndian.Uint32(data[4:8])),
	}, nil
}

// SceneUpdate collects the 10-vector MsgSBattleScene (1564) batch matching combat_protocol.py:
// (moves, fires, skills, hp, (), mp, blown_bullets, removed, expired_bullets, shields).
type SceneUpdate struct {
	Moves          []MoveEvent
	Fires          []FireEvent
	Skills         []SkillEvent
	HP             []ValueEvent
	MP             []ValueEvent
	BlownBullets   []uint32
	Removed        []uint32
	ExpiredBullets []uint32
	Shields        []ValueEvent
}

// IsEmpty reports whether all scene vectors have zero entries.
func (u SceneUpdate) IsEmpty() bool {
	return len(u.Moves) == 0 &&
		len(u.Fires) == 0 &&
		len(u.Skills) == 0 &&
		len(u.HP) == 0 &&
		len(u.MP) == 0 &&
		len(u.BlownBullets) == 0 &&
		len(u.Removed) == 0 &&
		len(u.ExpiredBullets) == 0 &&
		len(u.Shields) == 0
}

// EncodeSceneUpdate serializes u into a MsgSBattleScene (1564) packet matching combat_protocol.scene.
func EncodeSceneUpdate(u SceneUpdate) Packet {
	total := 20 +
		len(u.Moves)*12 +
		len(u.Fires)*22 +
		len(u.Skills)*22 +
		len(u.HP)*8 +
		len(u.MP)*8 +
		len(u.BlownBullets)*4 +
		len(u.Removed)*4 +
		len(u.ExpiredBullets)*4 +
		len(u.Shields)*8

	buf := make([]byte, total)
	off := 0

	// 1. moves (<IhhhBB)
	binary.LittleEndian.PutUint16(buf[off:], uint16(len(u.Moves)))
	off += 2
	for _, m := range u.Moves {
		binary.LittleEndian.PutUint32(buf[off:], m.Owner)
		binary.LittleEndian.PutUint16(buf[off+4:], uint16(m.X))
		binary.LittleEndian.PutUint16(buf[off+6:], uint16(m.Y))
		binary.LittleEndian.PutUint16(buf[off+8:], uint16(m.Speed))
		buf[off+10] = m.Direction
		buf[off+11] = m.Kind
		off += 12
	}

	// 2. fires (<IIhhhhhI)
	binary.LittleEndian.PutUint16(buf[off:], uint16(len(u.Fires)))
	off += 2
	for _, f := range u.Fires {
		binary.LittleEndian.PutUint32(buf[off:], f.BulletID)
		binary.LittleEndian.PutUint32(buf[off+4:], f.Owner)
		binary.LittleEndian.PutUint16(buf[off+8:], uint16(f.SX))
		binary.LittleEndian.PutUint16(buf[off+10:], uint16(f.SY))
		binary.LittleEndian.PutUint16(buf[off+12:], uint16(f.DX))
		binary.LittleEndian.PutUint16(buf[off+14:], uint16(f.DY))
		binary.LittleEndian.PutUint16(buf[off+16:], uint16(f.Speed))
		binary.LittleEndian.PutUint32(buf[off+18:], f.SkillTemplate)
		off += 22
	}

	// 3. skills (<IIIhhhhBB)
	binary.LittleEndian.PutUint16(buf[off:], uint16(len(u.Skills)))
	off += 2
	for _, s := range u.Skills {
		binary.LittleEndian.PutUint32(buf[off:], s.Owner)
		binary.LittleEndian.PutUint32(buf[off+4:], s.Target)
		binary.LittleEndian.PutUint32(buf[off+8:], s.SkillID)
		binary.LittleEndian.PutUint16(buf[off+12:], uint16(s.SX))
		binary.LittleEndian.PutUint16(buf[off+14:], uint16(s.SY))
		binary.LittleEndian.PutUint16(buf[off+16:], uint16(s.DX))
		binary.LittleEndian.PutUint16(buf[off+18:], uint16(s.DY))
		buf[off+20] = s.Ready
		buf[off+21] = 1
		off += 22
	}

	// 4. hp (<Ii)
	off = writeValueEvents(buf, off, u.HP)

	// 5. unknown (always empty in battle_runtime matching combat_protocol: ())
	binary.LittleEndian.PutUint16(buf[off:], 0)
	off += 2

	// 6. mp (<Ii)
	off = writeValueEvents(buf, off, u.MP)

	// 7. blown_bullets (<I)
	off = writeUint32Events(buf, off, u.BlownBullets)

	// 8. removed (<I)
	off = writeUint32Events(buf, off, u.Removed)

	// 9. expired_bullets (<I)
	off = writeUint32Events(buf, off, u.ExpiredBullets)

	// 10. shields (<Ii)
	writeValueEvents(buf, off, u.Shields)

	return Packet{
		MsgID:   protocol.MsgSBattleScene,
		Payload: buf,
	}
}

// DecodeSceneUpdate deserializes a MsgSBattleScene (1564) payload into SceneUpdate.
func DecodeSceneUpdate(payload []byte) (SceneUpdate, error) {
	if len(payload) < 20 {
		return SceneUpdate{}, fmt.Errorf("%w: scene packet requires at least 20 bytes, got %d", ErrInvalidInputPayload, len(payload))
	}
	var u SceneUpdate
	off := 0

	// 1. moves (<IhhhBB)
	movesCount := int(binary.LittleEndian.Uint16(payload[off : off+2]))
	off += 2
	if off+movesCount*12 > len(payload) {
		return SceneUpdate{}, fmt.Errorf("%w: truncated moves vector", ErrInvalidInputPayload)
	}
	if movesCount > 0 {
		u.Moves = make([]MoveEvent, movesCount)
		for i := 0; i < movesCount; i++ {
			u.Moves[i] = MoveEvent{
				Owner:     binary.LittleEndian.Uint32(payload[off : off+4]),
				X:         int16(binary.LittleEndian.Uint16(payload[off+4 : off+6])),
				Y:         int16(binary.LittleEndian.Uint16(payload[off+6 : off+8])),
				Speed:     int16(binary.LittleEndian.Uint16(payload[off+8 : off+10])),
				Direction: payload[off+10],
				Kind:      payload[off+11],
			}
			off += 12
		}
	}

	// 2. fires (<IIhhhhhI)
	if off+2 > len(payload) {
		return SceneUpdate{}, fmt.Errorf("%w: missing fires count", ErrInvalidInputPayload)
	}
	firesCount := int(binary.LittleEndian.Uint16(payload[off : off+2]))
	off += 2
	if off+firesCount*22 > len(payload) {
		return SceneUpdate{}, fmt.Errorf("%w: truncated fires vector", ErrInvalidInputPayload)
	}
	if firesCount > 0 {
		u.Fires = make([]FireEvent, firesCount)
		for i := 0; i < firesCount; i++ {
			u.Fires[i] = FireEvent{
				BulletID:      binary.LittleEndian.Uint32(payload[off : off+4]),
				Owner:         binary.LittleEndian.Uint32(payload[off+4 : off+8]),
				SX:            int16(binary.LittleEndian.Uint16(payload[off+8 : off+10])),
				SY:            int16(binary.LittleEndian.Uint16(payload[off+10 : off+12])),
				DX:            int16(binary.LittleEndian.Uint16(payload[off+12 : off+14])),
				DY:            int16(binary.LittleEndian.Uint16(payload[off+14 : off+16])),
				Speed:         int16(binary.LittleEndian.Uint16(payload[off+16 : off+18])),
				SkillTemplate: binary.LittleEndian.Uint32(payload[off+18 : off+22]),
			}
			off += 22
		}
	}

	// 3. skills (<IIIhhhhBB)
	if off+2 > len(payload) {
		return SceneUpdate{}, fmt.Errorf("%w: missing skills count", ErrInvalidInputPayload)
	}
	skillsCount := int(binary.LittleEndian.Uint16(payload[off : off+2]))
	off += 2
	if off+skillsCount*22 > len(payload) {
		return SceneUpdate{}, fmt.Errorf("%w: truncated skills vector", ErrInvalidInputPayload)
	}
	if skillsCount > 0 {
		u.Skills = make([]SkillEvent, skillsCount)
		for i := 0; i < skillsCount; i++ {
			u.Skills[i] = SkillEvent{
				Owner:   binary.LittleEndian.Uint32(payload[off : off+4]),
				Target:  binary.LittleEndian.Uint32(payload[off+4 : off+8]),
				SkillID: binary.LittleEndian.Uint32(payload[off+8 : off+12]),
				SX:      int16(binary.LittleEndian.Uint16(payload[off+12 : off+14])),
				SY:      int16(binary.LittleEndian.Uint16(payload[off+14 : off+16])),
				DX:      int16(binary.LittleEndian.Uint16(payload[off+16 : off+18])),
				DY:      int16(binary.LittleEndian.Uint16(payload[off+18 : off+20])),
				Ready:   payload[off+20],
			}
			off += 22
		}
	}

	// 4. hp (<Ii)
	var err error
	u.HP, off, err = readValueEvents(payload, off)
	if err != nil {
		return SceneUpdate{}, err
	}

	// 5. unknown (must be empty matching combat_protocol)
	if off+2 > len(payload) {
		return SceneUpdate{}, fmt.Errorf("%w: missing vector 5 count", ErrInvalidInputPayload)
	}
	unknownCount := int(binary.LittleEndian.Uint16(payload[off : off+2]))
	off += 2
	if unknownCount != 0 {
		return SceneUpdate{}, fmt.Errorf("%w: unexpected non-empty vector 5 count %d", ErrInvalidInputPayload, unknownCount)
	}

	// 6. mp (<Ii)
	u.MP, off, err = readValueEvents(payload, off)
	if err != nil {
		return SceneUpdate{}, err
	}

	// 7. blown_bullets (<I)
	u.BlownBullets, off, err = readUint32Events(payload, off)
	if err != nil {
		return SceneUpdate{}, err
	}

	// 8. removed (<I)
	u.Removed, off, err = readUint32Events(payload, off)
	if err != nil {
		return SceneUpdate{}, err
	}

	// 9. expired_bullets (<I)
	u.ExpiredBullets, off, err = readUint32Events(payload, off)
	if err != nil {
		return SceneUpdate{}, err
	}

	// 10. shields (<Ii)
	u.Shields, off, err = readValueEvents(payload, off)
	if err != nil {
		return SceneUpdate{}, err
	}

	return u, nil
}

func writeValueEvents(buf []byte, off int, vals []ValueEvent) int {
	binary.LittleEndian.PutUint16(buf[off:], uint16(len(vals)))
	off += 2
	for _, v := range vals {
		binary.LittleEndian.PutUint32(buf[off:], v.Owner)
		binary.LittleEndian.PutUint32(buf[off+4:], uint32(v.Value))
		off += 8
	}
	return off
}

func readValueEvents(payload []byte, off int) ([]ValueEvent, int, error) {
	if off+2 > len(payload) {
		return nil, off, fmt.Errorf("%w: missing ValueEvent count", ErrInvalidInputPayload)
	}
	count := int(binary.LittleEndian.Uint16(payload[off : off+2]))
	off += 2
	if off+count*8 > len(payload) {
		return nil, off, fmt.Errorf("%w: truncated ValueEvent vector", ErrInvalidInputPayload)
	}
	if count == 0 {
		return nil, off, nil
	}
	vals := make([]ValueEvent, count)
	for i := 0; i < count; i++ {
		vals[i] = ValueEvent{
			Owner: binary.LittleEndian.Uint32(payload[off : off+4]),
			Value: int32(binary.LittleEndian.Uint32(payload[off+4 : off+8])),
		}
		off += 8
	}
	return vals, off, nil
}

func writeUint32Events(buf []byte, off int, ids []uint32) int {
	binary.LittleEndian.PutUint16(buf[off:], uint16(len(ids)))
	off += 2
	for _, id := range ids {
		binary.LittleEndian.PutUint32(buf[off:], id)
		off += 4
	}
	return off
}

func readUint32Events(payload []byte, off int) ([]uint32, int, error) {
	if off+2 > len(payload) {
		return nil, off, fmt.Errorf("%w: missing uint32 count", ErrInvalidInputPayload)
	}
	count := int(binary.LittleEndian.Uint16(payload[off : off+2]))
	off += 2
	if off+count*4 > len(payload) {
		return nil, off, fmt.Errorf("%w: truncated uint32 vector", ErrInvalidInputPayload)
	}
	if count == 0 {
		return nil, off, nil
	}
	ids := make([]uint32, count)
	for i := 0; i < count; i++ {
		ids[i] = binary.LittleEndian.Uint32(payload[off : off+4])
		off += 4
	}
	return ids, off, nil
}

// StopMoveEvent holds the decoded fields of MsgSBattleStopMove (1554): <IIhh.
type StopMoveEvent struct {
	SceneID uint32
	Owner   uint32
	X       int16
	Y       int16
}

// EncodeStopMove builds MsgSBattleStopMove (1554): <IIhh (12 bytes).
func EncodeStopMove(sceneID, owner uint32, x, y int16) Packet {
	buf := make([]byte, 12)
	binary.LittleEndian.PutUint32(buf[0:4], sceneID)
	binary.LittleEndian.PutUint32(buf[4:8], owner)
	binary.LittleEndian.PutUint16(buf[8:10], uint16(x))
	binary.LittleEndian.PutUint16(buf[10:12], uint16(y))
	return Packet{MsgID: protocol.MsgSBattleStopMove, Payload: buf}
}

// DecodeStopMove decodes MsgSBattleStopMove (1554): <IIhh (12 bytes).
func DecodeStopMove(payload []byte) (StopMoveEvent, error) {
	if len(payload) < 12 {
		return StopMoveEvent{}, fmt.Errorf("%w: S1554 requires 12 bytes, got %d", ErrInvalidInputPayload, len(payload))
	}
	return StopMoveEvent{
		SceneID: binary.LittleEndian.Uint32(payload[0:4]),
		Owner:   binary.LittleEndian.Uint32(payload[4:8]),
		X:       int16(binary.LittleEndian.Uint16(payload[8:10])),
		Y:       int16(binary.LittleEndian.Uint16(payload[10:12])),
	}, nil
}

// RespawnDelayEvent holds the decoded fields of MsgSBattleRespawn (1553): <Ii.
type RespawnDelayEvent struct {
	AcctID  uint32
	DelayMS int32
}

// EncodeRespawnDelay builds MsgSBattleRespawn (1553): <Ii (8 bytes).
func EncodeRespawnDelay(acctID uint32, delayMS int32) Packet {
	buf := make([]byte, 8)
	binary.LittleEndian.PutUint32(buf[0:4], acctID)
	binary.LittleEndian.PutUint32(buf[4:8], uint32(delayMS))
	return Packet{MsgID: protocol.MsgSBattleRespawn, Payload: buf}
}

// DecodeRespawnDelay decodes MsgSBattleRespawn (1553): <Ii (8 bytes).
func DecodeRespawnDelay(payload []byte) (RespawnDelayEvent, error) {
	if len(payload) < 8 {
		return RespawnDelayEvent{}, fmt.Errorf("%w: S1553 requires 8 bytes, got %d", ErrInvalidInputPayload, len(payload))
	}
	return RespawnDelayEvent{
		AcctID:  binary.LittleEndian.Uint32(payload[0:4]),
		DelayMS: int32(binary.LittleEndian.Uint32(payload[4:8])),
	}, nil
}

// BuffAddEvent holds the decoded fields of MsgSBattleBuffAdd (1558): <IIIBII.
type BuffAddEvent struct {
	TargetID   uint32
	TemplateID uint32
	InstID     uint32
	Stacks     uint8
	SourceID   uint32
	DurationMS uint32
}

// EncodeBuffAdd builds MsgSBattleBuffAdd (1558): <IIIBII (21 bytes).
func EncodeBuffAdd(targetID, templateID, instID uint32, stacks uint8, sourceID, durationMS uint32) Packet {
	buf := make([]byte, 21)
	binary.LittleEndian.PutUint32(buf[0:4], targetID)
	binary.LittleEndian.PutUint32(buf[4:8], templateID)
	binary.LittleEndian.PutUint32(buf[8:12], instID)
	buf[12] = stacks
	binary.LittleEndian.PutUint32(buf[13:17], sourceID)
	binary.LittleEndian.PutUint32(buf[17:21], durationMS)
	return Packet{MsgID: protocol.MsgSBattleBuffAdd, Payload: buf}
}

// DecodeBuffAdd decodes MsgSBattleBuffAdd (1558): <IIIBII (21 bytes).
func DecodeBuffAdd(payload []byte) (BuffAddEvent, error) {
	if len(payload) < 21 {
		return BuffAddEvent{}, fmt.Errorf("%w: S1558 requires 21 bytes, got %d", ErrInvalidInputPayload, len(payload))
	}
	return BuffAddEvent{
		TargetID:   binary.LittleEndian.Uint32(payload[0:4]),
		TemplateID: binary.LittleEndian.Uint32(payload[4:8]),
		InstID:     binary.LittleEndian.Uint32(payload[8:12]),
		Stacks:     payload[12],
		SourceID:   binary.LittleEndian.Uint32(payload[13:17]),
		DurationMS: binary.LittleEndian.Uint32(payload[17:21]),
	}, nil
}

// BuffRemoveEvent holds the decoded fields of MsgSBattleBuffRemove (1559): <II.
type BuffRemoveEvent struct {
	TargetID uint32
	InstID   uint32
}

// EncodeBuffRemove builds MsgSBattleBuffRemove (1559): <II (8 bytes).
func EncodeBuffRemove(targetID, instID uint32) Packet {
	buf := make([]byte, 8)
	binary.LittleEndian.PutUint32(buf[0:4], targetID)
	binary.LittleEndian.PutUint32(buf[4:8], instID)
	return Packet{MsgID: protocol.MsgSBattleBuffRemove, Payload: buf}
}

// DecodeBuffRemove decodes MsgSBattleBuffRemove (1559): <II (8 bytes).
func DecodeBuffRemove(payload []byte) (BuffRemoveEvent, error) {
	if len(payload) < 8 {
		return BuffRemoveEvent{}, fmt.Errorf("%w: S1559 requires 8 bytes, got %d", ErrInvalidInputPayload, len(payload))
	}
	return BuffRemoveEvent{
		TargetID: binary.LittleEndian.Uint32(payload[0:4]),
		InstID:   binary.LittleEndian.Uint32(payload[4:8]),
	}, nil
}

// AttrSyncEvent holds the decoded fields of MsgSBattleAttrSync (1560): <IBi.
type AttrSyncEvent struct {
	AcctID   uint32
	AttrType uint8
	Value    int32
}

// EncodeAttrSync builds MsgSBattleAttrSync (1560): <IBi (9 bytes).
// attrType: 1=speed, 3=maxHP, 4=fireInterval, 5=pve lives.
func EncodeAttrSync(acctID uint32, attrType uint8, value int32) Packet {
	buf := make([]byte, 9)
	binary.LittleEndian.PutUint32(buf[0:4], acctID)
	buf[4] = attrType
	binary.LittleEndian.PutUint32(buf[5:9], uint32(value))
	return Packet{MsgID: protocol.MsgSBattleAttrSync, Payload: buf}
}

// DecodeAttrSync decodes MsgSBattleAttrSync (1560): <IBi (9 bytes).
func DecodeAttrSync(payload []byte) (AttrSyncEvent, error) {
	if len(payload) < 9 {
		return AttrSyncEvent{}, fmt.Errorf("%w: S1560 requires 9 bytes, got %d", ErrInvalidInputPayload, len(payload))
	}
	return AttrSyncEvent{
		AcctID:   binary.LittleEndian.Uint32(payload[0:4]),
		AttrType: payload[4],
		Value:    int32(binary.LittleEndian.Uint32(payload[5:9])),
	}, nil
}

// PropsInfo holds the 22-byte cooldown props matching combat_protocol.props: <IBbQQ.
type PropsInfo struct {
	SkillID      uint32
	Slot         uint8
	Count        int8
	EndMS        uint64
	NextChargeMS uint64
}

// EncodeProps serializes a 22-byte PropsInfo matching combat_protocol.props: <IBbQQ.
func EncodeProps(skillID uint32, slot uint8, count int8, endMS, nextChargeMS uint64) []byte {
	buf := make([]byte, 22)
	binary.LittleEndian.PutUint32(buf[0:4], skillID)
	buf[4] = slot
	buf[5] = uint8(count)
	binary.LittleEndian.PutUint64(buf[6:14], endMS)
	binary.LittleEndian.PutUint64(buf[14:22], nextChargeMS)
	return buf
}

// DecodeProps deserializes a 22-byte PropsInfo from binary data (<IBbQQ).
func DecodeProps(data []byte) (PropsInfo, error) {
	if len(data) < 22 {
		return PropsInfo{}, fmt.Errorf("%w: PropsInfo requires 22 bytes, got %d", ErrInvalidInputPayload, len(data))
	}
	return PropsInfo{
		SkillID:      binary.LittleEndian.Uint32(data[0:4]),
		Slot:         data[4],
		Count:        int8(data[5]),
		EndMS:        binary.LittleEndian.Uint64(data[6:14]),
		NextChargeMS: binary.LittleEndian.Uint64(data[14:22]),
	}, nil
}

// EncodeCooldownChg builds MsgSBattleCooldownChg (1579): <IBbQQ (22 bytes, ownerless local slot update).
func EncodeCooldownChg(skillID uint32, slot uint8, count int8, endMS, nextChargeMS uint64) Packet {
	return Packet{
		MsgID:   protocol.MsgSBattleCooldownChg,
		Payload: EncodeProps(skillID, slot, count, endMS, nextChargeMS),
	}
}

// DecodeCooldownChg decodes a MsgSBattleCooldownChg (1579) payload (<IBbQQ, 22 bytes).
func DecodeCooldownChg(payload []byte) (PropsInfo, error) {
	return DecodeProps(payload)
}

// CooldownEvent encodes one slot cooldown update inside MsgSBattleCooldown (1572): <IBbQQI.
type CooldownEvent struct {
	PropsInfo
	OwnerID uint32
}

// EncodeCooldown builds MsgSBattleCooldown (1572): <IBbQQI (26 bytes).
func EncodeCooldown(skillID uint32, slot uint8, count int8, endMS, nextChargeMS uint64, ownerID uint32) Packet {
	buf := make([]byte, 26)
	binary.LittleEndian.PutUint32(buf[0:4], skillID)
	buf[4] = slot
	buf[5] = uint8(count)
	binary.LittleEndian.PutUint64(buf[6:14], endMS)
	binary.LittleEndian.PutUint64(buf[14:22], nextChargeMS)
	binary.LittleEndian.PutUint32(buf[22:26], ownerID)
	return Packet{MsgID: protocol.MsgSBattleCooldown, Payload: buf}
}

// DecodeCooldown decodes a MsgSBattleCooldown (1572) payload (<IBbQQI, 26 bytes).
func DecodeCooldown(payload []byte) (CooldownEvent, error) {
	if len(payload) < 26 {
		return CooldownEvent{}, fmt.Errorf("%w: S1572 requires 26 bytes, got %d", ErrInvalidInputPayload, len(payload))
	}
	props, err := DecodeProps(payload[:22])
	if err != nil {
		return CooldownEvent{}, err
	}
	return CooldownEvent{
		PropsInfo: props,
		OwnerID:   binary.LittleEndian.Uint32(payload[22:26]),
	}, nil
}

// BuffUpdateEvent holds the decoded fields of MsgSBattleBuffUpdate (1581): <IIB.
type BuffUpdateEvent struct {
	InstID     uint32
	DurationMS uint32
	Stacks     uint8
}

// EncodeBuffUpdate builds MsgSBattleBuffUpdate (1581): <IIB (9 bytes).
func EncodeBuffUpdate(instID, durationMS uint32, stacks uint8) Packet {
	buf := make([]byte, 9)
	binary.LittleEndian.PutUint32(buf[0:4], instID)
	binary.LittleEndian.PutUint32(buf[4:8], durationMS)
	buf[8] = stacks
	return Packet{MsgID: protocol.MsgSBattleBuffUpdate, Payload: buf}
}

// DecodeBuffUpdate decodes MsgSBattleBuffUpdate (1581): <IIB (9 bytes).
func DecodeBuffUpdate(payload []byte) (BuffUpdateEvent, error) {
	if len(payload) < 9 {
		return BuffUpdateEvent{}, fmt.Errorf("%w: S1581 requires 9 bytes, got %d", ErrInvalidInputPayload, len(payload))
	}
	return BuffUpdateEvent{
		InstID:     binary.LittleEndian.Uint32(payload[0:4]),
		DurationMS: binary.LittleEndian.Uint32(payload[4:8]),
		Stacks:     payload[8],
	}, nil
}

// CombatTextEvent holds one entry inside MsgSBattleCombatText (1605): <IiBI (13 bytes).
type CombatTextEvent struct {
	TargetID uint32
	DeltaHP  int32
	FuryFlag uint8
	CreditID uint32
}

// EncodeCombatText builds MsgSBattleCombatText (1605): <HIiBI (15 bytes, leading count=1).
func EncodeCombatText(targetID uint32, deltaHP int32, furyFlag uint8, creditID uint32) Packet {
	buf := make([]byte, 15)
	binary.LittleEndian.PutUint16(buf[0:2], 1)
	binary.LittleEndian.PutUint32(buf[2:6], targetID)
	binary.LittleEndian.PutUint32(buf[6:10], uint32(deltaHP))
	buf[10] = furyFlag
	binary.LittleEndian.PutUint32(buf[11:15], creditID)
	return Packet{MsgID: protocol.MsgSBattleCombatText, Payload: buf}
}

// DecodeCombatTextList decodes all CombatTextEvents inside MsgSBattleCombatText (1605): <H + N*<IiBI.
func DecodeCombatTextList(payload []byte) ([]CombatTextEvent, error) {
	if len(payload) < 2 {
		return nil, fmt.Errorf("%w: S1605 requires at least 2 bytes, got %d", ErrInvalidInputPayload, len(payload))
	}
	count := int(binary.LittleEndian.Uint16(payload[0:2]))
	if len(payload) < 2+count*13 {
		return nil, fmt.Errorf("%w: truncated S1605 payload, need %d bytes, got %d", ErrInvalidInputPayload, 2+count*13, len(payload))
	}
	list := make([]CombatTextEvent, count)
	off := 2
	for i := 0; i < count; i++ {
		list[i] = CombatTextEvent{
			TargetID: binary.LittleEndian.Uint32(payload[off : off+4]),
			DeltaHP:  int32(binary.LittleEndian.Uint32(payload[off+4 : off+8])),
			FuryFlag: payload[off+8],
			CreditID: binary.LittleEndian.Uint32(payload[off+9 : off+13]),
		}
		off += 13
	}
	return list, nil
}

// DecodeCombatText decodes a single combat text event from MsgSBattleCombatText (1605).
func DecodeCombatText(payload []byte) (CombatTextEvent, error) {
	list, err := DecodeCombatTextList(payload)
	if err != nil {
		return CombatTextEvent{}, err
	}
	if len(list) == 0 {
		return CombatTextEvent{}, fmt.Errorf("%w: empty S1605 event list", ErrInvalidInputPayload)
	}
	return list[0], nil
}

// InterruptEvent holds the decoded fields of MsgSBattleInterrupt (1583): <II.
type InterruptEvent struct {
	OwnerID uint32
	SkillID uint32
}

// EncodeInterrupt builds MsgSBattleInterrupt (1583): <II (8 bytes).
func EncodeInterrupt(ownerID, skillID uint32) Packet {
	buf := make([]byte, 8)
	binary.LittleEndian.PutUint32(buf[0:4], ownerID)
	binary.LittleEndian.PutUint32(buf[4:8], skillID)
	return Packet{MsgID: protocol.MsgSBattleInterrupt, Payload: buf}
}

// DecodeInterrupt decodes MsgSBattleInterrupt (1583): <II (8 bytes).
func DecodeInterrupt(payload []byte) (InterruptEvent, error) {
	if len(payload) < 8 {
		return InterruptEvent{}, fmt.Errorf("%w: S1583 requires 8 bytes, got %d", ErrInvalidInputPayload, len(payload))
	}
	return InterruptEvent{
		OwnerID: binary.LittleEndian.Uint32(payload[0:4]),
		SkillID: binary.LittleEndian.Uint32(payload[4:8]),
	}, nil
}

// BeamAimEvent holds the decoded fields of MsgSBattleBeamAim (1603): <Ihh.
type BeamAimEvent struct {
	OwnerID uint32
	X       int16
	Y       int16
}

// EncodeBeamAim builds MsgSBattleBeamAim (1603): <Ihh (8 bytes).
func EncodeBeamAim(ownerID uint32, x, y int16) Packet {
	buf := make([]byte, 8)
	binary.LittleEndian.PutUint32(buf[0:4], ownerID)
	binary.LittleEndian.PutUint16(buf[4:6], uint16(x))
	binary.LittleEndian.PutUint16(buf[6:8], uint16(y))
	return Packet{MsgID: protocol.MsgSBattleBeamAim, Payload: buf}
}

// DecodeBeamAim decodes MsgSBattleBeamAim (1603): <Ihh (8 bytes).
func DecodeBeamAim(payload []byte) (BeamAimEvent, error) {
	if len(payload) < 8 {
		return BeamAimEvent{}, fmt.Errorf("%w: S1603 requires 8 bytes, got %d", ErrInvalidInputPayload, len(payload))
	}
	return BeamAimEvent{
		OwnerID: binary.LittleEndian.Uint32(payload[0:4]),
		X:       int16(binary.LittleEndian.Uint16(payload[4:6])),
		Y:       int16(binary.LittleEndian.Uint16(payload[6:8])),
	}, nil
}

// RetargetEvent holds the decoded fields of MsgSBattleRetarget (1562): <Ihhhh.
type RetargetEvent struct {
	BulletID uint32
	SX       int16
	SY       int16
	DX       int16
	DY       int16
}

// EncodeRetarget builds MsgSBattleRetarget (1562): <Ihhhh (12 bytes).
func EncodeRetarget(bulletID uint32, sx, sy, dx, dy int16) Packet {
	buf := make([]byte, 12)
	binary.LittleEndian.PutUint32(buf[0:4], bulletID)
	binary.LittleEndian.PutUint16(buf[4:6], uint16(sx))
	binary.LittleEndian.PutUint16(buf[6:8], uint16(sy))
	binary.LittleEndian.PutUint16(buf[8:10], uint16(dx))
	binary.LittleEndian.PutUint16(buf[10:12], uint16(dy))
	return Packet{MsgID: protocol.MsgSBattleRetarget, Payload: buf}
}

// DecodeRetarget decodes MsgSBattleRetarget (1562): <Ihhhh (12 bytes).
func DecodeRetarget(payload []byte) (RetargetEvent, error) {
	if len(payload) < 12 {
		return RetargetEvent{}, fmt.Errorf("%w: S1562 requires 12 bytes, got %d", ErrInvalidInputPayload, len(payload))
	}
	return RetargetEvent{
		BulletID: binary.LittleEndian.Uint32(payload[0:4]),
		SX:       int16(binary.LittleEndian.Uint16(payload[4:6])),
		SY:       int16(binary.LittleEndian.Uint16(payload[6:8])),
		DX:       int16(binary.LittleEndian.Uint16(payload[8:10])),
		DY:       int16(binary.LittleEndian.Uint16(payload[10:12])),
	}, nil
}

// AimInput holds the decoded fields of MsgCBattleAim (514): <Ihh.
type AimInput struct {
	SceneID uint32
	X       int16
	Y       int16
}

// DecodeAimInput decodes a C514 beam/aim update payload (<Ihh, 8 bytes).
func DecodeAimInput(payload []byte) (AimInput, error) {
	if len(payload) < 8 {
		return AimInput{}, fmt.Errorf("%w: C514 requires 8 bytes, got %d", ErrInvalidInputPayload, len(payload))
	}
	return AimInput{
		SceneID: binary.LittleEndian.Uint32(payload[0:4]),
		X:       int16(binary.LittleEndian.Uint16(payload[4:6])),
		Y:       int16(binary.LittleEndian.Uint16(payload[6:8])),
	}, nil
}

// SpawnObjectEvent holds the decoded fields of MsgSBattleSpawnObj (1556): <IIIhhiBiIiH.
type SpawnObjectEvent struct {
	SceneID    uint32
	ObjectID   uint32
	TemplateID uint32
	X          int16
	Y          int16
	HP         int32
	Camp       uint8
	MaxHP      int32
	OwnerID    uint32
}

// EncodeSpawnObject builds MsgSBattleSpawnObj (1556): <I + <IIhhiBiIiH (35 bytes).
func EncodeSpawnObject(sceneID, objectID, templateID uint32, x, y int16, hp int32, camp uint8, maxHP int32, ownerID uint32) Packet {
	buf := make([]byte, 35)
	binary.LittleEndian.PutUint32(buf[0:4], sceneID)
	binary.LittleEndian.PutUint32(buf[4:8], objectID)
	binary.LittleEndian.PutUint32(buf[8:12], templateID)
	binary.LittleEndian.PutUint16(buf[12:14], uint16(x))
	binary.LittleEndian.PutUint16(buf[14:16], uint16(y))
	binary.LittleEndian.PutUint32(buf[16:20], uint32(hp))
	buf[20] = camp
	binary.LittleEndian.PutUint32(buf[21:25], uint32(maxHP))
	binary.LittleEndian.PutUint32(buf[25:29], ownerID)
	binary.LittleEndian.PutUint32(buf[29:33], 0) // shield
	binary.LittleEndian.PutUint16(buf[33:35], 0) // buffs count (0)
	return Packet{MsgID: protocol.MsgSBattleSpawnObj, Payload: buf}
}

// DecodeSpawnObject decodes MsgSBattleSpawnObj (1556): <IIIhhiBiIiH (at least 35 bytes).
func DecodeSpawnObject(payload []byte) (SpawnObjectEvent, error) {
	if len(payload) < 35 {
		return SpawnObjectEvent{}, fmt.Errorf("%w: S1556 requires at least 35 bytes, got %d", ErrInvalidInputPayload, len(payload))
	}
	return SpawnObjectEvent{
		SceneID:    binary.LittleEndian.Uint32(payload[0:4]),
		ObjectID:   binary.LittleEndian.Uint32(payload[4:8]),
		TemplateID: binary.LittleEndian.Uint32(payload[8:12]),
		X:          int16(binary.LittleEndian.Uint16(payload[12:14])),
		Y:          int16(binary.LittleEndian.Uint16(payload[14:16])),
		HP:         int32(binary.LittleEndian.Uint32(payload[16:20])),
		Camp:       payload[20],
		MaxHP:      int32(binary.LittleEndian.Uint32(payload[21:25])),
		OwnerID:    binary.LittleEndian.Uint32(payload[25:29]),
	}, nil
}

// MoveInput holds the decoded fields of MsgCBattleMove (501): <HHBI.
type MoveInput struct {
	X         uint16
	Y         uint16
	Direction uint8
	SceneID   uint32
}

// DecodeMoveInput decodes a C501 movement payload.
func DecodeMoveInput(payload []byte) (MoveInput, error) {
	if len(payload) < 9 {
		return MoveInput{}, fmt.Errorf("%w: C501 requires 9 bytes, got %d", ErrInvalidInputPayload, len(payload))
	}
	return MoveInput{
		X:         binary.LittleEndian.Uint16(payload[0:2]),
		Y:         binary.LittleEndian.Uint16(payload[2:4]),
		Direction: payload[4],
		SceneID:   binary.LittleEndian.Uint32(payload[5:9]),
	}, nil
}

// EncodeMoveInput serializes a C501 movement payload (for tests and harnesses).
func EncodeMoveInput(in MoveInput) []byte {
	buf := make([]byte, 9)
	binary.LittleEndian.PutUint16(buf[0:2], in.X)
	binary.LittleEndian.PutUint16(buf[2:4], in.Y)
	buf[4] = in.Direction
	binary.LittleEndian.PutUint32(buf[5:9], in.SceneID)
	return buf
}

// AttackInput holds the decoded fields of MsgCBattleAttack (510): <Ihhhh.
type AttackInput struct {
	SceneID uint32
	SX      int16
	SY      int16
	DX      int16
	DY      int16
}

// DecodeAttackInput decodes a C510 basic-attack payload.
func DecodeAttackInput(payload []byte) (AttackInput, error) {
	if len(payload) < 12 {
		return AttackInput{}, fmt.Errorf("%w: C510 requires 12 bytes, got %d", ErrInvalidInputPayload, len(payload))
	}
	return AttackInput{
		SceneID: binary.LittleEndian.Uint32(payload[0:4]),
		SX:      int16(binary.LittleEndian.Uint16(payload[4:6])),
		SY:      int16(binary.LittleEndian.Uint16(payload[6:8])),
		DX:      int16(binary.LittleEndian.Uint16(payload[8:10])),
		DY:      int16(binary.LittleEndian.Uint16(payload[10:12])),
	}, nil
}

// EncodeAttackInput serializes a C510 basic-attack payload (for tests and harnesses).
func EncodeAttackInput(in AttackInput) []byte {
	buf := make([]byte, 12)
	binary.LittleEndian.PutUint32(buf[0:4], in.SceneID)
	binary.LittleEndian.PutUint16(buf[4:6], uint16(in.SX))
	binary.LittleEndian.PutUint16(buf[6:8], uint16(in.SY))
	binary.LittleEndian.PutUint16(buf[8:10], uint16(in.DX))
	binary.LittleEndian.PutUint16(buf[10:12], uint16(in.DY))
	return buf
}

// SkillInput holds the decoded fields of MsgCBattleSkill (503): <IIBhh.
type SkillInput struct {
	SceneID  uint32
	TargetID uint32
	Slot     uint8
	DX       int16
	DY       int16
}

// DecodeSkillInput decodes a C503 skill-cast payload.
func DecodeSkillInput(payload []byte) (SkillInput, error) {
	if len(payload) < 13 {
		return SkillInput{}, fmt.Errorf("%w: C503 requires 13 bytes, got %d", ErrInvalidInputPayload, len(payload))
	}
	return SkillInput{
		SceneID:  binary.LittleEndian.Uint32(payload[0:4]),
		TargetID: binary.LittleEndian.Uint32(payload[4:8]),
		Slot:     payload[8],
		DX:       int16(binary.LittleEndian.Uint16(payload[9:11])),
		DY:       int16(binary.LittleEndian.Uint16(payload[11:13])),
	}, nil
}

// EncodeSkillInput serializes a C503 skill-cast payload (for tests and harnesses).
func EncodeSkillInput(in SkillInput) []byte {
	buf := make([]byte, 13)
	binary.LittleEndian.PutUint32(buf[0:4], in.SceneID)
	binary.LittleEndian.PutUint32(buf[4:8], in.TargetID)
	buf[8] = in.Slot
	binary.LittleEndian.PutUint16(buf[9:11], uint16(in.DX))
	binary.LittleEndian.PutUint16(buf[11:13], uint16(in.DY))
	return buf
}

func packetEqual(a, b Packet) bool {
	if a.MsgID != b.MsgID || len(a.Payload) != len(b.Payload) {
		return false
	}
	return bytes.Equal(a.Payload, b.Payload)
}

// ForViewer filters and adapts viewer-targeted battle packets for a specific multiplayer actor,
// matching battle_participants.for_viewer:
// - drops packets tagged with a different ViewerID,
// - converts ownerless S1579 (MsgSBattleCooldownChg) to explicit-owner S1572 (MsgSBattleCooldown),
// - restricts untagged host-only local packets (1581, 1585, 1588, 1590) to actor ID 1,
// - drops S1550 (MsgSBattleSelfData) belonging to other actors.
func ForViewer(packets []Packet, viewer *TankActor) []Packet {
	if viewer == nil {
		return packets
	}
	var result []Packet
	for _, pkt := range packets {
		if pkt.ViewerID != 0 && pkt.ViewerID != viewer.ID {
			continue
		}
		if pkt.ExcludeViewerID != 0 && pkt.ExcludeViewerID == viewer.ID {
			continue
		}
		mid := pkt.MsgID
		body := pkt.Payload
		if mid == protocol.MsgSBattleCooldownChg {
			if len(body) >= 22 {
				owner := uint32(1)
				if len(body) >= 26 {
					owner = binary.LittleEndian.Uint32(body[22:26])
				}
				buf := make([]byte, 26)
				copy(buf[:22], body[:22])
				binary.LittleEndian.PutUint32(buf[22:26], owner)
				mid = protocol.MsgSBattleCooldown
				body = buf
			}
		}
		if (mid == protocol.MsgSBattleBuffUpdate || mid == 1585 || mid == 1588 || mid == 1590) &&
			pkt.ViewerID == 0 && viewer.ID != 1 {
			continue
		}
		if mid == protocol.MsgSBattleSelfData && len(body) >= 4 &&
			binary.LittleEndian.Uint32(body[0:4]) != uint32(viewer.ID) {
			continue
		}
		result = append(result, Packet{MsgID: mid, Payload: body, ViewerID: pkt.ViewerID})
	}
	return result
}

// ImmediatePositions converts MOVE_SERVER (kind=5, direction=8, speed=0) entries
// inside MsgSBattleScene (1564) into authoritative MsgSBattleStopMove (1554) snaps,
// matching combat_protocol.immediate_positions.
func ImmediatePositions(packets []Packet, sceneID uint32) []Packet {
	var result []Packet
	for _, pkt := range packets {
		if pkt.MsgID != protocol.MsgSBattleScene || len(pkt.Payload) < 2 {
			result = append(result, pkt)
			continue
		}
		count := int(binary.LittleEndian.Uint16(pkt.Payload[0:2]))
		if count == 0 {
			result = append(result, pkt)
			continue
		}
		movesEnd := 2 + count*12
		if len(pkt.Payload) < movesEnd {
			result = append(result, pkt)
			continue
		}
		var moves [][]byte
		for offset := 2; offset < movesEnd; offset += 12 {
			owner := binary.LittleEndian.Uint32(pkt.Payload[offset : offset+4])
			x := int16(binary.LittleEndian.Uint16(pkt.Payload[offset+4 : offset+6]))
			y := int16(binary.LittleEndian.Uint16(pkt.Payload[offset+6 : offset+8]))
			speed := int16(binary.LittleEndian.Uint16(pkt.Payload[offset+8 : offset+10]))
			direction := pkt.Payload[offset+10]
			kind := pkt.Payload[offset+11]
			if kind == 5 && direction == 8 && speed == 0 {
				if len(moves) > 0 {
					payload := make([]byte, 2+len(moves)*12+18)
					binary.LittleEndian.PutUint16(payload[0:2], uint16(len(moves)))
					cur := 2
					for _, m := range moves {
						copy(payload[cur:], m)
						cur += 12
					}
					// 9 empty vector headers (18 bytes of zeros)
					result = append(result, Packet{MsgID: protocol.MsgSBattleScene, Payload: payload})
					moves = nil
				}
				stopPkt := EncodeStopMove(sceneID, owner, x, y)
				if len(result) == 0 || !packetEqual(result[len(result)-1], stopPkt) {
					result = append(result, stopPkt)
				}
			} else {
				moves = append(moves, pkt.Payload[offset:offset+12])
			}
		}
		tail := pkt.Payload[movesEnd:]
		hasNonZeroTail := false
		for _, b := range tail {
			if b != 0 {
				hasNonZeroTail = true
				break
			}
		}
		if len(moves) > 0 || hasNonZeroTail {
			payload := make([]byte, 2+len(moves)*12+len(tail))
			binary.LittleEndian.PutUint16(payload[0:2], uint16(len(moves)))
			cur := 2
			for _, m := range moves {
				copy(payload[cur:], m)
				cur += 12
			}
			copy(payload[cur:], tail)
			result = append(result, Packet{MsgID: protocol.MsgSBattleScene, Payload: payload})
		}
	}
	return result
}

// TeamSpaceCooldowns filters teammates' cooldown packets so portrait HUDs only
// receive Space (slot 2) updates, and appends fresh Space cooldowns upon entry/spawn.
// Matches combat_protocol.team_space_cooldowns.
func TeamSpaceCooldowns(packets []Packet, a *Arena, viewer *TankActor) []Packet {
	if a == nil {
		return packets
	}
	if viewer == nil {
		for _, act := range a.ActorsInOrder() {
			if !act.IsNPC {
				viewer = act
				break
			}
		}
		if viewer == nil {
			return packets
		}
	}

	teammate := func(act *TankActor) bool {
		return act != nil &&
			act.ID != viewer.ID &&
			!act.IsNPC &&
			act.InRoom &&
			act.Camp == viewer.Camp
	}

	portrait := func(body []byte) []byte {
		if len(body) < 22 {
			return body
		}
		count := int8(body[5])
		end := binary.LittleEndian.Uint64(body[6:14])
		charge := binary.LittleEndian.Uint64(body[14:22])
		if count == 0 && charge > end {
			res := make([]byte, len(body))
			copy(res, body)
			binary.LittleEndian.PutUint64(res[6:14], charge)
			return res
		}
		return body
	}

	nowMS := a.NowMS()
	var result []Packet
	for _, pkt := range packets {
		mid := pkt.MsgID
		body := pkt.Payload
		if mid == protocol.MsgSBattleCooldown {
			if len(body) >= 26 {
				owner := binary.LittleEndian.Uint32(body[22:26])
				if owner != uint32(viewer.ID) {
					slot := body[4]
					act, _ := a.Actor(int(owner))
					if slot != 2 || !teammate(act) {
						continue
					}
					body = portrait(body)
					pkt = Packet{MsgID: mid, Payload: body}
				}
			}
		}
		result = append(result, pkt)
		if mid == protocol.MsgSBattleSelfData {
			// Self's portrait also needs a fresh value after initSkill().
			cd := viewer.CooldownPacket(a, 2, nowMS)
			result = append(result, cd)
		} else if mid == protocol.MsgSBattleOtherList {
			// Initial entry/new round: views now exist. Explicit zeros clear
			// the client's per-owner cache left over from the previous match.
			for _, act := range a.ActorsInOrder() {
				if teammate(act) {
					cd := act.CooldownPacket(a, 2, nowMS)
					cd.Payload = portrait(cd.Payload)
					result = append(result, cd)
				}
			}
		} else if mid == protocol.MsgSBattleOtherEnter {
			if len(body) >= 4 {
				actorID := int(binary.LittleEndian.Uint32(body[0:4]))
				act, _ := a.Actor(actorID)
				if teammate(act) {
					cd := act.CooldownPacket(a, 2, nowMS)
					cd.Payload = portrait(cd.Payload)
					result = append(result, cd)
				}
			}
		}
	}
	return result
}

func roundToInt16(v float64) int16 {
	r := pycompat.Round(v)
	if r < math.MinInt16 {
		return math.MinInt16
	}
	if r > math.MaxInt16 {
		return math.MaxInt16
	}
	return int16(r)
}
