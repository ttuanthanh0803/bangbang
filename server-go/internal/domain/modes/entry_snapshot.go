package modes

import (
	"encoding/binary"
	"math"
	"sort"
	"strconv"

	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/protocol"
	"github.com/bangbang/server-go/internal/pycompat"
)

// EncodeTankInfo packs a TankActor snapshot matching battle_entry.py::_tank_info (<IIhhiiBBH + name + <H buffs + <hIBBiii).
func EncodeTankInfo(actor *arena.TankActor, nowMS int64) []byte {
	nameBytes := []byte(actor.Name)
	pos := actor.PositionAt(nowMS)
	x := int16(pycompat.Round(pos.X))
	y := int16(pycompat.Round(pos.Y))
	hp := ceilApdInt32(actor.HP)
	maxHP := ceilApdInt32(actor.MaxHP)
	if maxHP <= 0 {
		maxHP = hp
	}
	shield := actor.ActiveShieldCeil(nowMS)

	var permanentBuffID uint32
	if actor.TankLevel == 6 {
		permanentBuffID = uint32((7<<26)-1-actor.ID)
	}
	buffCount := uint16(0)
	if permanentBuffID != 0 {
		buffCount = 1
	}

	buf := make([]byte, 0, 64+len(nameBytes))
	var head [24]byte
	binary.LittleEndian.PutUint32(head[0:4], uint32(actor.ID))
	binary.LittleEndian.PutUint32(head[4:8], actor.AcctID)
	binary.LittleEndian.PutUint16(head[8:10], uint16(x))
	binary.LittleEndian.PutUint16(head[10:12], uint16(y))
	binary.LittleEndian.PutUint32(head[12:16], uint32(hp))
	binary.LittleEndian.PutUint32(head[16:20], uint32(maxHP))
	head[20] = 0
	head[21] = uint8(actor.Camp)
	binary.LittleEndian.PutUint16(head[22:24], uint16(len(nameBytes)))
	buf = append(buf, head[:]...)
	buf = append(buf, nameBytes...)

	var bc [2]byte
	binary.LittleEndian.PutUint16(bc[:], buffCount)
	buf = append(buf, bc[:]...)
	if permanentBuffID != 0 {
		var b [13]byte
		binary.LittleEndian.PutUint32(b[0:4], 15001)
		binary.LittleEndian.PutUint32(b[4:8], permanentBuffID)
		b[8] = 1
		binary.LittleEndian.PutUint32(b[9:13], uint32(actor.ID))
		buf = append(buf, b[:]...)
	}

	var tail [20]byte
	lives := int16(-1)
	binary.LittleEndian.PutUint16(tail[0:2], uint16(lives)) // lives = -1 (PvP)
	binary.LittleEndian.PutUint32(tail[2:6], 0)                  // battle_exp
	tail[6] = 1                                                  // battle_level
	tail[7] = uint8(max64(1, int64(actor.TankLevel)))
	binary.LittleEndian.PutUint32(tail[8:12], uint32(actor.MP))
	binary.LittleEndian.PutUint32(tail[12:16], uint32(actor.MaxMP))
	binary.LittleEndian.PutUint32(tail[16:20], uint32(shield))
	buf = append(buf, tail[:]...)
	return buf
}

// BuildEntrySnapshot produces the ordered battle-entry / reconnect packet sequence
// for viewer (S1586, S1550 [+S1560], S1551, active S1558 buffs, S1572 cooldowns, S1710/S1561 scoreboards),
// or returns S1708 if pk is already finished.
func BuildEntrySnapshot(
	a *arena.Arena,
	pk *PKState,
	viewer *arena.TankActor,
	nowMS int64,
	matchUUID string,
	ranked bool,
	rankResults map[uint32]RankDeltaInfo,
) []arena.Packet {
	if a == nil || viewer == nil {
		return nil
	}
	if pk != nil && pk.Finished {
		return []arena.Packet{pk.EncodeSettlement(a, matchUUID, ranked, rankResults)}
	}

	var packets []arena.Packet
	elapsedSec := int64(0)
	if pk != nil && pk.Begin.Active && nowMS > pk.Begin.AtMS {
		elapsedSec = (nowMS - pk.Begin.AtMS) / 1000
	} else if nowMS > a.StartMS() {
		elapsedSec = (nowMS - a.StartMS()) / 1000
	}
	enterSec := uint32(max64(0, nowMS/1000-elapsedSec))
	enterBuf := make([]byte, 5)
	binary.LittleEndian.PutUint32(enterBuf[0:4], enterSec)
	enterBuf[4] = 0
	packets = append(packets, arena.Packet{MsgID: protocol.MsgSBattleEnter, Payload: enterBuf})

	selfData, rawFireInterval, needsAttrSync := buildSelfDataPacket(a, pk, viewer, nowMS)
	packets = append(packets, arena.Packet{MsgID: protocol.MsgSBattleSelfData, Payload: selfData})
	if needsAttrSync {
		packets = append(packets, arena.EncodeAttrSync(viewer.AcctID, 4, rawFireInterval))
	}

	var othersBuf []byte
	othersCount := uint16(0)
	for _, actor := range a.ActorsInOrder() {
		if actor == nil || actor.ID == viewer.ID || actor.IsNPC || actor.IsSummon || !actor.InRoom {
			continue
		}
		othersBuf = append(othersBuf, EncodeTankInfo(actor, nowMS)...)
		othersCount++
	}
	otherPayload := make([]byte, 2+len(othersBuf))
	binary.LittleEndian.PutUint16(otherPayload[0:2], othersCount)
	copy(otherPayload[2:], othersBuf)
	packets = append(packets, arena.Packet{MsgID: protocol.MsgSBattleOtherList, Payload: otherPayload})

	// Active buffs on alive room participants (deterministic actor + buff order).
	for _, actor := range a.ActorsInOrder() {
		if actor == nil || !actor.Alive || !actor.InRoom || actor.Buffs == nil {
			continue
		}
		for _, b := range actor.Buffs.Values() {
			if !b.End.Active || b.End.AtMS <= nowMS {
				continue
			}
			remMS := uint32(b.End.AtMS - nowMS)
			packets = append(packets, arena.EncodeBuffAdd(
				uint32(actor.ID),
				uint32(b.TemplateID),
				b.InstID,
				uint8(b.Stacks),
				uint32(b.SourceID),
				remMS,
			))
		}
	}

	// Active cooldowns for viewer sorted by slot.
	if viewer.Cooldowns != nil {
		slots := viewer.Cooldowns.Values()
		sort.Slice(slots, func(i, j int) bool { return slots[i].Slot < slots[j].Slot })
		for _, cd := range slots {
			if (!cd.End.Active || cd.End.AtMS <= nowMS) && (!cd.NextCharge.Active || cd.NextCharge.AtMS <= nowMS) {
				continue
			}
			count := int8(1)
			if cd.Charges != nil {
				count = int8(cd.Charges.Available)
			}
			var endMS, nextChargeMS uint64
			if cd.End.Active && cd.End.AtMS > nowMS {
				endMS = uint64(cd.End.AtMS)
			}
			if cd.NextCharge.Active && cd.NextCharge.AtMS > nowMS {
				nextChargeMS = uint64(cd.NextCharge.AtMS)
			}
			packets = append(packets, arena.EncodeCooldown(
				uint32(cd.SkillID),
				uint8(cd.Slot),
				count,
				endMS,
				nextChargeMS,
				uint32(viewer.ID),
			))
		}
	}

	if pk != nil {
		packets = append(packets, pk.ScorePackets(a)...)
	} else {
		packets = append(packets, arena.EncodeSceneUpdate(arena.SceneUpdate{}))
	}
	return packets
}

func buildSelfDataPacket(a *arena.Arena, pk *PKState, viewer *arena.TankActor, nowMS int64) ([]byte, int32, bool) {
	playerInfo := EncodeTankInfo(viewer, nowMS)

	type skillEntry struct {
		skillID uint32
		slot    uint8
		count   int8
		cdEnd   uint64
		nextChg uint64
	}
	slotDefs := []struct {
		field string
		slot  uint8
	}{
		{"nBullet", 0},
		{"nSkill1", 1},
		{"nSkill2", 2},
		{"nSkill3", 3},
		{"nSkill4", 10},
	}

	var skills []skillEntry
	for _, sd := range slotDefs {
		sid := statInt(viewer.Stats, sd.field)
		if sid <= 0 {
			continue
		}
		if viewer.TankID == 10000095 && sd.slot == 3 && sid == 370101 {
			continue
		}
		count := int8(-1)
		if a.Catalog != nil {
			if row, err := a.Catalog.TableRow("SkillTemplate_table.xml", map[string]string{"nId": strconv.Itoa(sid)}); err == nil {
				if c, convErr := strconv.Atoi(row["iStackCount"]); convErr == nil {
					count = int8(c)
				}
			}
		}
		var cdEnd, nextChg uint64
		if viewer.Cooldowns != nil {
			if cd, ok := viewer.Cooldowns.Get(int(sd.slot)); ok {
				if cd.End.Active && cd.End.AtMS > nowMS {
					cdEnd = uint64(cd.End.AtMS)
				}
				if cd.NextCharge.Active && cd.NextCharge.AtMS > nowMS {
					nextChg = uint64(cd.NextCharge.AtMS)
				}
			}
		}
		skills = append(skills, skillEntry{
			skillID: uint32(sid),
			slot:    sd.slot,
			count:   count,
			cdEnd:   cdEnd,
			nextChg: nextChg,
		})
	}

	fireInterval := int32(viewer.FireIntervalMS(a, nowMS))
	if fireInterval <= 0 {
		if v := statInt(viewer.Stats, "iFireInterv"); v > 0 {
			fireInterval = int32(v)
		}
	}
	needsSync := fireInterval < -32768 || fireInterval > 32767
	clampedFire := int16(max64(-32768, min64(32767, int64(fireInterval))))
	speed := int16(pycompat.Round(viewer.Speed(a, nowMS)))
	if speed <= 0 {
		if v := statInt(viewer.Stats, "iSpeed"); v > 0 {
			speed = int16(v)
		}
	}

	buf := make([]byte, 0, len(playerInfo)+16+len(skills)*22)
	buf = append(buf, playerInfo...)
	var mid [6]byte
	binary.LittleEndian.PutUint16(mid[0:2], uint16(clampedFire))
	binary.LittleEndian.PutUint16(mid[2:4], uint16(speed))
	binary.LittleEndian.PutUint16(mid[4:6], uint16(len(skills)))
	buf = append(buf, mid[:]...)
	for _, sk := range skills {
		var sb [22]byte
		binary.LittleEndian.PutUint32(sb[0:4], sk.skillID)
		sb[4] = sk.slot
		sb[5] = uint8(sk.count)
		binary.LittleEndian.PutUint64(sb[6:14], sk.cdEnd)
		binary.LittleEndian.PutUint64(sb[14:22], sk.nextChg)
		buf = append(buf, sb[:]...)
	}

	var k, d, asst uint8
	if pk != nil {
		if st := pk.Stats[viewer.ID]; st != nil {
			k = clampU8(st[StatTotalKills])
			d = clampU8(st[StatDeaths])
			asst = clampU8(st[StatAssists])
		}
	}
	buf = append(buf, 0, 0, k, d, asst)
	return buf, fireInterval, needsSync
}

func statInt(row map[string]string, key string) int {
	if row == nil {
		return 0
	}
	v, err := strconv.Atoi(row[key])
	if err != nil {
		return 0
	}
	return v
}

func clampU8(v int32) uint8 {
	if v <= 0 {
		return 0
	}
	if v >= 255 {
		return 255
	}
	return uint8(v)
}

func ceilApdInt32(d interface{ Text(byte) string }) int32 {
	if d == nil {
		return 0
	}
	f, err := strconv.ParseFloat(d.Text('f'), 64)
	if err != nil {
		return 0
	}
	return int32(math.Ceil(f))
}
