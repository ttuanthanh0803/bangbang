package arena

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"

	"github.com/bangbang/server-go/internal/protocol"
	"github.com/bangbang/server-go/internal/pycompat"
)

var (
	// ErrInvalidInputPayload indicates a malformed or truncated battle client packet.
	ErrInvalidInputPayload = errors.New("invalid battle input payload")
)

// Packet represents a domain-level battle message ready for Sixcube framing.
type Packet struct {
	MsgID   uint16
	Payload []byte
}

// MoveEvent encodes one actor movement vector inside MsgSBattleScene (1564).
type MoveEvent struct {
	Owner     uint32
	X         int16
	Y         int16
	Speed     int16
	Direction uint8
	Kind      uint8
}

// FireEvent encodes one projectile spawn inside MsgSBattleScene (1564).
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

// SkillEvent encodes one skill activation visual inside MsgSBattleScene (1564).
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

// ValueEvent encodes one owner+value entry inside HP/MP/Shield vectors of MsgSBattleScene (1564).
type ValueEvent struct {
	Owner uint32
	Value int32
}

// SceneUpdate collects the 10-vector MsgSBattleScene (1564) batch matching combat_protocol.py.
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
		len(u.Skills)*24 +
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
		off += 24
	}

	// 4. hp (<Ii)
	off = writeValueEvents(buf, off, u.HP)

	// 5. unknown (always empty in battle_runtime)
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

func writeUint32Events(buf []byte, off int, ids []uint32) int {
	binary.LittleEndian.PutUint16(buf[off:], uint16(len(ids)))
	off += 2
	for _, id := range ids {
		binary.LittleEndian.PutUint32(buf[off:], id)
		off += 4
	}
	return off
}

// EncodeStopMove builds MsgSBattleStopMove (1554): <IIhh.
func EncodeStopMove(sceneID, owner uint32, x, y int16) Packet {
	buf := make([]byte, 12)
	binary.LittleEndian.PutUint32(buf[0:4], sceneID)
	binary.LittleEndian.PutUint32(buf[4:8], owner)
	binary.LittleEndian.PutUint16(buf[8:10], uint16(x))
	binary.LittleEndian.PutUint16(buf[10:12], uint16(y))
	return Packet{MsgID: protocol.MsgSBattleStopMove, Payload: buf}
}

// EncodeRespawnDelay builds MsgSBattleRespawn (1553): <Ii.
func EncodeRespawnDelay(acctID uint32, delayMS int32) Packet {
	buf := make([]byte, 8)
	binary.LittleEndian.PutUint32(buf[0:4], acctID)
	binary.LittleEndian.PutUint32(buf[4:8], uint32(delayMS))
	return Packet{MsgID: protocol.MsgSBattleRespawn, Payload: buf}
}

// EncodeBuffAdd builds MsgSBattleBuffAdd (1558): <IIIBII.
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

// EncodeBuffRemove builds MsgSBattleBuffRemove (1559): <II.
func EncodeBuffRemove(targetID, instID uint32) Packet {
	buf := make([]byte, 8)
	binary.LittleEndian.PutUint32(buf[0:4], targetID)
	binary.LittleEndian.PutUint32(buf[4:8], instID)
	return Packet{MsgID: protocol.MsgSBattleBuffRemove, Payload: buf}
}

// EncodeAttrSync builds MsgSBattleAttrSync (1560): <IBi (attrType 1=speed, 4=fireInterval).
func EncodeAttrSync(acctID uint32, attrType uint8, value int32) Packet {
	buf := make([]byte, 9)
	binary.LittleEndian.PutUint32(buf[0:4], acctID)
	buf[4] = attrType
	binary.LittleEndian.PutUint32(buf[5:9], uint32(value))
	return Packet{MsgID: protocol.MsgSBattleAttrSync, Payload: buf}
}

// EncodeCooldown builds MsgSBattleCooldown (1572): <IBbQQI.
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

// EncodeBuffUpdate builds MsgSBattleBuffUpdate (1581): <IIB.
func EncodeBuffUpdate(instID, durationMS uint32, stacks uint8) Packet {
	buf := make([]byte, 9)
	binary.LittleEndian.PutUint32(buf[0:4], instID)
	binary.LittleEndian.PutUint32(buf[4:8], durationMS)
	buf[8] = stacks
	return Packet{MsgID: protocol.MsgSBattleBuffUpdate, Payload: buf}
}

// EncodeCombatText builds MsgSBattleCombatText (1605): <HIiBI (leading uint16(1)).
func EncodeCombatText(targetID uint32, deltaHP int32, furyFlag uint8, creditID uint32) Packet {
	buf := make([]byte, 15)
	binary.LittleEndian.PutUint16(buf[0:2], 1)
	binary.LittleEndian.PutUint32(buf[2:6], targetID)
	binary.LittleEndian.PutUint32(buf[6:10], uint32(deltaHP))
	buf[10] = furyFlag
	binary.LittleEndian.PutUint32(buf[11:15], creditID)
	return Packet{MsgID: protocol.MsgSBattleCombatText, Payload: buf}
}

// EncodeInterrupt builds MsgSBattleInterrupt (1583): <II.
func EncodeInterrupt(ownerID, skillID uint32) Packet {
	buf := make([]byte, 8)
	binary.LittleEndian.PutUint32(buf[0:4], ownerID)
	binary.LittleEndian.PutUint32(buf[4:8], skillID)
	return Packet{MsgID: protocol.MsgSBattleInterrupt, Payload: buf}
}

// EncodeBeamAim builds MsgSBattleBeamAim (1603): <Ihh.
func EncodeBeamAim(ownerID uint32, x, y int16) Packet {
	buf := make([]byte, 8)
	binary.LittleEndian.PutUint32(buf[0:4], ownerID)
	binary.LittleEndian.PutUint16(buf[4:6], uint16(x))
	binary.LittleEndian.PutUint16(buf[6:8], uint16(y))
	return Packet{MsgID: protocol.MsgSBattleBeamAim, Payload: buf}
}

// EncodeRetarget builds MsgSBattleRetarget (1562): <Ihhhh.
func EncodeRetarget(bulletID uint32, sx, sy, dx, dy int16) Packet {
	buf := make([]byte, 12)
	binary.LittleEndian.PutUint32(buf[0:4], bulletID)
	binary.LittleEndian.PutUint16(buf[4:6], uint16(sx))
	binary.LittleEndian.PutUint16(buf[6:8], uint16(sy))
	binary.LittleEndian.PutUint16(buf[8:10], uint16(dx))
	binary.LittleEndian.PutUint16(buf[10:12], uint16(dy))
	return Packet{MsgID: protocol.MsgSBattleRetarget, Payload: buf}
}

// AimInput holds the decoded fields of MsgCBattleAim (514): <Ihh.
type AimInput struct {
	SceneID uint32
	X       int16
	Y       int16
}

// DecodeAimInput decodes a C514 beam/aim update payload.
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

// EncodeSpawnObject builds MsgSBattleSpawnObj (1556): <I + <IIhhiBiIiH.
func EncodeSpawnObject(sceneID, objectID, templateID uint32, x, y int16, hp int32, camp uint8, maxHP int32, ownerID uint32) Packet {
	buf := make([]byte, 4+32)
	binary.LittleEndian.PutUint32(buf[0:4], sceneID)
	binary.LittleEndian.PutUint32(buf[4:8], objectID)
	binary.LittleEndian.PutUint32(buf[8:12], templateID)
	binary.LittleEndian.PutUint16(buf[12:14], uint16(x))
	binary.LittleEndian.PutUint16(buf[14:16], uint16(y))
	binary.LittleEndian.PutUint32(buf[16:20], uint32(hp))
	buf[20] = camp
	binary.LittleEndian.PutUint32(buf[21:25], uint32(maxHP))
	binary.LittleEndian.PutUint32(buf[25:29], ownerID)
	binary.LittleEndian.PutUint32(buf[29:33], 0)
	binary.LittleEndian.PutUint16(buf[33:35], 0)
	return Packet{MsgID: protocol.MsgSBattleSpawnObj, Payload: buf[:35]}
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
