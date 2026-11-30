// Package modes implements game mode scoring, multi-kill/assist rules, and settlement encoders
// ported from server/domain/modes/pk_rules.py.
package modes

import (
	"encoding/binary"
	"fmt"
	"math"
	"math/big"
	"sort"
	"strconv"

	"github.com/cockroachdb/apd/v3"

	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/protocol"
	"github.com/bangbang/server-go/internal/pycompat"
)

const (
	// MultiKillWindowMS is the window between consecutive kills to advance multi-kill chains.
	MultiKillWindowMS int64 = 8000
	// AssistWindowMS is the maximum age of an attacker hit that qualifies as an assist.
	AssistWindowMS int64 = 5000
	// StandardPKTargetScore is the kill target on standard PK maps.
	StandardPKTargetScore = 25

	// Stat index constants matching native 21-int battle stats array.
	StatDeaths          = 0
	StatKills           = 1
	StatTotalKills      = 2
	StatAssists         = 3
	StatDamageDealt     = 6
	StatStructureDamage = 7
	StatExp             = 10
	StatCoins           = 11
	StatDamageTaken     = 13
)

// RankDeltaInfo holds per-account ranked delta metadata included in S1708 settlement packets.
type RankDeltaInfo struct {
	Old     int16
	New     int16
	Section uint8
}

// SettleGroup encodes one Sixcube SettleGroup (<ii: m_type, m_value).
type SettleGroup struct {
	Type  int32 // 0 = BATTLE_ST_BASE
	Value int32
}

// PlayerSettleAwards holds per-account settle vectors and m_bAward flag for S1708 TankSettleInfo.
type PlayerSettleAwards struct {
	HasAward bool
	Exp      []SettleGroup
	Coin     []SettleGroup
	TankExp  []SettleGroup
}

// DamageCredit records the last damage timestamp by an attacker on a victim for assist tracking.
type DamageCredit struct {
	AttackerID int
	AttackerGn int
	VictimGn   int
	HitAt      arena.Deadline
}

// MultiKillRecord tracks an attacker's active multi-kill chain and last kill timestamp.
type MultiKillRecord struct {
	AttackerID int
	Count      int
	KillAt     arena.Deadline
}

// PKState tracks live mode scores, per-actor 21-column statistics, assist contributors,
// kill streaks, multi-kill chains, and structure damage for a single Arena match.
type PKState struct {
	Begin          arena.Deadline
	End            arena.Deadline
	MatchStartedAt arena.Deadline
	DurationMS     int64 `arena:"non_deadline"`

	Finished   bool
	Winner     int
	ElapsedSec int
	Scores     [3]int
	FirstBlood bool

	ActorOrder      []int
	Stats           map[int]*[21]int32
	Contributors    map[int]map[int]*DamageCredit
	Streaks         map[int]int
	Multi           map[int]*MultiKillRecord
	StructureDamage map[int]*apd.Decimal
	Escort          *EscortState
	PvE             *PvEState
}

// DurationSeconds returns the match time limit in seconds for mapID matching pk_rules.initialize.
func DurationSeconds(mapID int) int64 {
	switch mapID {
	case 30, 40:
		return 150
	case 12, 14, 50, 70, 169:
		return 900
	case 7, 9, 10, 37, 170:
		return 600
	case 18, 34:
		return 210
	default:
		return 240
	}
}

// IsBaseMap reports whether mapID uses base-destruction scoring (12, 14, 50, 169).
func IsBaseMap(mapID int) bool {
	return mapID == 12 || mapID == 14 || mapID == 50 || mapID == 169
}

// IsOccupyMap reports whether mapID uses control-point occupy scoring (7, 9, 10, 37, 170).
func IsOccupyMap(mapID int) bool {
	return mapID == 7 || mapID == 9 || mapID == 10 || mapID == 37 || mapID == 170
}

// IsDeathModeMap reports whether mapID is Death Mode (30, 40).
func IsDeathModeMap(mapID int) bool {
	return mapID == 30 || mapID == 40
}

// IsStandardPKMap reports whether mapID uses standard first-to-25 PK scoring.
func IsStandardPKMap(mapID int) bool {
	return !IsOccupyMap(mapID) && !IsBaseMap(mapID) && mapID != 70 && !IsDeathModeMap(mapID)
}

// NewPKState initializes a PKState for a and registers its deadlines with a.
func NewPKState(a *arena.Arena, nowMS int64) *PKState {
	durMS := DurationSeconds(a.MapID) * 1000
	pk := &PKState{
		DurationMS:      durMS,
		Stats:           make(map[int]*[21]int32, len(a.ActorsInOrder())),
		Contributors:    make(map[int]map[int]*DamageCredit),
		Streaks:         make(map[int]int),
		Multi:           make(map[int]*MultiKillRecord),
		StructureDamage: make(map[int]*apd.Decimal),
	}
	pk.Begin.Set(nowMS)
	pk.End.Set(nowMS + durMS)
	pk.MatchStartedAt.Set(nowMS)
	a.RegisterDeadline(&pk.Begin, &pk.End, &pk.MatchStartedAt)

	for _, actor := range a.ActorsInOrder() {
		if actor.IsNPC || actor.IsSummon {
			continue
		}
		pk.ActorOrder = append(pk.ActorOrder, actor.ID)
		pk.Stats[actor.ID] = &[21]int32{}
	}
	return pk
}

// RecordHP credits actual HP loss onto target's damage-taken stat and attacker's damage-dealt/assist table.
func (pk *PKState) RecordHP(a *arena.Arena, target *arena.TankActor, beforeHP *apd.Decimal, creditActorID, creditGen int, nowMS int64) {
	if pk == nil || pk.Finished || target == nil || target.HP == nil || beforeHP == nil {
		return
	}
	if _, tracked := pk.Stats[target.ID]; !tracked {
		return
	}
	var diff apd.Decimal
	if err := a.DecCtx.Sub(&diff, beforeHP, target.HP); err != nil || diff.Sign() <= 0 {
		return
	}
	lossFloat, err := strconv.ParseFloat(diff.Text('f'), 64)
	if err != nil {
		return
	}
	lossRounded := int32(pycompat.Round(lossFloat))
	pk.Stats[target.ID][StatDamageTaken] += lossRounded

	src, ok := a.Actor(creditActorID)
	if !ok || src.Camp == target.Camp || src.Generation != creditGen {
		return
	}
	if _, tracked := pk.Stats[src.ID]; !tracked {
		return
	}
	pk.Stats[src.ID][StatDamageDealt] += lossRounded

	byTarget, ok := pk.Contributors[target.ID]
	if !ok {
		byTarget = make(map[int]*DamageCredit)
		pk.Contributors[target.ID] = byTarget
	}
	rec, ok := byTarget[src.ID]
	if !ok {
		rec = &DamageCredit{AttackerID: src.ID}
		a.RegisterDeadline(&rec.HitAt)
		byTarget[src.ID] = rec
	}
	rec.AttackerGn = src.Generation
	rec.VictimGn = target.Generation
	rec.HitAt.Set(nowMS)
}

func isBaseOrTurret(target *arena.TankActor) bool {
	if target == nil {
		return false
	}
	if target.Name == "base" || target.Name == "map_turret" {
		return true
	}
	return target.Stats != nil && (target.Stats["base"] == "1" || target.Stats["map_turret"] == "1")
}

// RecordStructureHP credits actual enemy base/turret HP loss onto owner's StatStructureDamage.
func (pk *PKState) RecordStructureHP(a *arena.Arena, target *arena.TankActor, beforeHP *apd.Decimal, creditActorID, creditGen int) {
	if pk == nil || pk.Finished || !IsBaseMap(a.MapID) || target == nil || (target.Camp != 1 && target.Camp != 2) || !target.IsNPC || !isBaseOrTurret(target) {
		return
	}
	var diff apd.Decimal
	if err := a.DecCtx.Sub(&diff, beforeHP, target.HP); err != nil || diff.Sign() <= 0 {
		return
	}
	src, ok := a.Actor(creditActorID)
	if !ok || src.Generation != creditGen || src.Camp == target.Camp {
		return
	}
	owner := src
	if _, tracked := pk.Stats[owner.ID]; !tracked && src.OwnerID != 0 {
		if own, ok2 := a.Actor(src.OwnerID); ok2 {
			owner = own
		}
	}
	if _, tracked := pk.Stats[owner.ID]; !tracked || owner.Camp != src.Camp {
		return
	}
	cur := pk.StructureDamage[owner.ID]
	if cur == nil {
		cur = pycompat.DecimalFromInt(0)
	}
	var sum apd.Decimal
	_ = a.DecCtx.Add(&sum, cur, &diff)
	pk.StructureDamage[owner.ID] = &sum

	if f, err := strconv.ParseFloat(sum.Text('f'), 64); err == nil {
		pk.Stats[owner.ID][StatStructureDamage] = int32(pycompat.Round(f))
	}
}

// OnDeath records kill/death/assist/streak/multi-kill updates and emits S1566 + score/scoreboard packets.
func (pk *PKState) OnDeath(a *arena.Arena, victim, killer *arena.TankActor, skillID uint32, uncreditedBlast bool, nowMS int64) []arena.Packet {
	if pk == nil || pk.Finished || victim == nil {
		return nil
	}
	if victim.IsSummon {
		return nil
	}
	if victim.IsNPC {
		isRobo := false
		if victim.Behavior != nil {
			_, isRobo = victim.Behavior.(*arena.RoboBehavior)
		}
		isMascotOrTotem := victim.Stats != nil && (victim.Stats["mascot"] == "1" || victim.Stats["totem"] == "1")
		if !isMascotOrTotem && (a.MapID == 17 || a.MapID == 18) && !isBaseOrTurret(victim) && (victim.Stats == nil || victim.Stats["map_object"] != "1") {
			isMascotOrTotem = true
		}
		if !isRobo && !isMascotOrTotem {
			return nil
		}
	}
	winningCamp := 3 - victim.Camp
	if winningCamp != 1 && winningCamp != 2 {
		return nil
	}
	if IsStandardPKMap(a.MapID) {
		pk.Scores[winningCamp]++
	}
	if st, ok := pk.Stats[victim.ID]; ok {
		st[StatDeaths]++
	}
	if killer != nil && killer.Camp == winningCamp {
		if st, ok := pk.Stats[killer.ID]; ok {
			if !victim.IsNPC && !victim.IsSummon {
				st[StatKills]++
			}
			st[StatTotalKills]++
		}
	}

	deadStreak := pk.Streaks[victim.ID]
	delete(pk.Streaks, victim.ID)

	var assistants []int
	var multi, streak int
	var first uint8
	if !victim.IsNPC && !victim.IsSummon {
		records := pk.Contributors[victim.ID]
		delete(pk.Contributors, victim.ID)
		if !uncreditedBlast && killer != nil {
			if killer.IsMapObject || (killer.Stats != nil && killer.Stats["map_object"] == "1") {
				if mob, ok := killer.Behavior.(*arena.MapObjectBehavior); ok && mob.Explosion != nil {
					uncreditedBlast = true
				}
			}
		}
		if !uncreditedBlast && len(records) > 0 {
			for ident, hit := range records {
				if killer != nil && ident == killer.ID {
					continue
				}
				actor, ok := a.Actor(ident)
				if !ok || actor.Camp != winningCamp || actor.Generation != hit.AttackerGn || hit.VictimGn != victim.Generation {
					continue
				}
				if hit.HitAt.Active && nowMS-hit.HitAt.AtMS <= AssistWindowMS {
					assistants = append(assistants, ident)
					if st, ok2 := pk.Stats[ident]; ok2 {
						st[StatAssists]++
					}
				}
			}
			sort.Ints(assistants)
		}

		if killer != nil {
			if _, ok := pk.Stats[killer.ID]; ok {
				pk.Streaks[killer.ID]++
				streak = pk.Streaks[killer.ID]

				mRec, exists := pk.Multi[killer.ID]
				if !exists {
					mRec = &MultiKillRecord{AttackerID: killer.ID}
					a.RegisterDeadline(&mRec.KillAt)
					pk.Multi[killer.ID] = mRec
				}
				if mRec.KillAt.Active && nowMS-mRec.KillAt.AtMS <= MultiKillWindowMS {
					multi = mRec.Count + 1
				} else {
					multi = 1
				}
				mRec.Count = multi
				mRec.KillAt.Set(nowMS)

				if !pk.FirstBlood {
					first = 1
					pk.FirstBlood = true
				}
			}
		}
		delete(pk.Multi, victim.ID)
	}

	var packets []arena.Packet
	if killer != nil && killer.Camp == winningCamp {
		if skillID == 0 && a != nil {
			if tmpl := a.CurrentFlightTemplate(); tmpl > 0 {
				skillID = tmpl
			} else if a.LastDamageSkill() > 0 {
				skillID = a.LastDamageSkill()
			}
		}
		if skillID == 0 {
			switch {
			case killer.Stats != nil && killer.Stats["electric_tower"] == "1":
				skillID = 1000114
			case killer.Stats != nil && killer.Stats["map_spider"] == "1":
				skillID = 1000062
			case killer.BasicSkillID > 0:
				skillID = uint32(killer.BasicSkillID)
			case a.Catalog != nil && killer.TankID > 0:
				if row, err := a.Catalog.TableRowRef("TankBaseTemplate_table.xml", map[string]string{"nTankId": strconv.Itoa(killer.TankID)}); err == nil {
					if nb, convErr := strconv.Atoi(row["nBullet"]); convErr == nil && nb > 0 {
						skillID = uint32(nb)
					}
				}
			}
		}
		vPos := victim.PositionAt(nowMS)
		packets = append(packets, EncodeKillFeed(
			uint32(killer.ID),
			uint32(victim.ID),
			skillID,
			int16(pycompat.Round(vPos.X)),
			int16(pycompat.Round(vPos.Y)),
			uint8(min(255, multi)),
			uint8(min(255, streak)),
			uint8(min(255, deadStreak)),
			first,
			assistants,
		))
	}
	packets = append(packets, pk.ScorePackets(a)...)
	return packets
}

// ReachedTarget reports whether standard PK score threshold (25) is reached.
func (pk *PKState) ReachedTarget(a *arena.Arena) bool {
	if pk == nil || !IsStandardPKMap(a.MapID) {
		return false
	}
	return pk.Scores[1] >= StandardPKTargetScore || pk.Scores[2] >= StandardPKTargetScore
}

// ResolveWinner computes the authoritative winning camp (1, 2, or 0 for draw)
// matching pk_rules.finish without mutating PKState.
func (pk *PKState) ResolveWinner(a *arena.Arena, escort *EscortState, nowMS int64) int {
	if pk == nil || a == nil {
		return 0
	}
	if pk.Winner != 0 {
		return pk.Winner
	}
	if escort == nil {
		escort = pk.Escort
	}
	if a.MapID == 70 {
		if escort != nil && escort.BasePct[1] != escort.BasePct[2] {
			if escort.BasePct[1] > escort.BasePct[2] {
				return 1
			}
			return 2
		}
		var p1, p2 float64
		var have1, have2 bool
		if escort != nil {
			if c1 := escort.Carts[1]; c1 != nil {
				p1 = c1.Progress(nowMS)
				have1 = true
			}
			if c2 := escort.Carts[2]; c2 != nil {
				p2 = c2.Progress(nowMS)
				have2 = true
			}
		}
		if !have1 || !have2 {
			for _, actor := range a.ActorsInOrder() {
				if bc, ok := actor.Behavior.(*BombCartBehavior); ok && bc.State != nil {
					if actor.Camp == 1 && !have1 {
						p1 = bc.State.Progress(nowMS)
						have1 = true
					} else if actor.Camp == 2 && !have2 {
						p2 = bc.State.Progress(nowMS)
						have2 = true
					}
				}
			}
		}
		if have1 && have2 {
			switch {
			case p1 > p2:
				return 1
			case p2 > p1:
				return 2
			default:
				return 0
			}
		}
	}
	if IsBaseMap(a.MapID) {
		var base1, base2 *arena.TankActor
		for _, actor := range a.ActorsInOrder() {
			if actor.IsNPC && (actor.Camp == 1 || actor.Camp == 2) {
				if actor.Name == "base" || (actor.Stats != nil && actor.Stats["base"] == "1") {
					if actor.Camp == 1 && base1 == nil {
						base1 = actor
					} else if actor.Camp == 2 && base2 == nil {
						base2 = actor
					}
				}
			}
		}
		if base1 != nil && base2 != nil && base1.MaxHP != nil && base2.MaxHP != nil && base1.MaxHP.Sign() > 0 && base2.MaxHP.Sign() > 0 {
			var r1, r2 apd.Decimal
			_ = a.DecCtx.Quo(&r1, base1.HP, base1.MaxHP)
			_ = a.DecCtx.Quo(&r2, base2.HP, base2.MaxHP)
			cmp := r1.Cmp(&r2)
			switch {
			case cmp > 0:
				return 1
			case cmp < 0:
				return 2
			default:
				return 0
			}
		}
	}
	s1, s2 := pk.Scores[1], pk.Scores[2]
	switch {
	case s1 > s2:
		return 1
	case s2 > s1:
		return 2
	default:
		return 0
	}
}

// Finish transitions the match into terminal settled state and builds S1708.
func (pk *PKState) Finish(a *arena.Arena, matchUUID string, ranked bool, rankResults map[uint32]RankDeltaInfo, nowMS int64) arena.Packet {
	return pk.FinishWithEscort(a, pk.Escort, matchUUID, ranked, rankResults, nowMS)
}

// FinishWithEscort transitions the match into terminal settled state using an explicit EscortState
// for Map 70 cart-progress tie-breaking, and builds S1708.
func (pk *PKState) FinishWithEscort(a *arena.Arena, escort *EscortState, matchUUID string, ranked bool, rankResults map[uint32]RankDeltaInfo, nowMS int64) arena.Packet {
	roomType := uint8(2)
	if ranked {
		roomType = 9
	}
	return pk.FinishWithEscortRoomType(a, escort, matchUUID, roomType, rankResults, nowMS)
}

// FinishWithEscortRoomType finalizes match state and encodes S1708 with explicit roomType (1=freely, 2=pvp, 9=ranked).
func (pk *PKState) FinishWithEscortRoomType(a *arena.Arena, escort *EscortState, matchUUID string, roomType uint8, rankResults map[uint32]RankDeltaInfo, nowMS int64) arena.Packet {
	return pk.FinishWithEscortAndAwards(a, escort, matchUUID, roomType, rankResults, nil, nowMS)
}

// FinishWithEscortAndAwards finalizes match state and encodes S1708 with explicit roomType and per-account award vectors.
func (pk *PKState) FinishWithEscortAndAwards(a *arena.Arena, escort *EscortState, matchUUID string, roomType uint8, rankResults map[uint32]RankDeltaInfo, awards map[uint32]PlayerSettleAwards, nowMS int64) arena.Packet {
	if pk.Finished {
		return pk.EncodeSettlementWithAwards(a, matchUUID, roomType, rankResults, awards)
	}
	pk.Finished = true
	maxElapsed := int64(0)
	if pk.End.Active && pk.Begin.Active && pk.End.AtMS >= pk.Begin.AtMS {
		maxElapsed = (pk.End.AtMS - pk.Begin.AtMS) / 1000
	}
	rawElapsed := int64(0)
	if pk.Begin.Active && nowMS >= pk.Begin.AtMS {
		rawElapsed = (nowMS - pk.Begin.AtMS) / 1000
	}
	if IsDeathModeMap(a.MapID) && pk.MatchStartedAt.Active && nowMS >= pk.MatchStartedAt.AtMS {
		pk.ElapsedSec = int((nowMS - pk.MatchStartedAt.AtMS) / 1000)
	} else {
		pk.ElapsedSec = int(min64(maxElapsed, max64(0, rawElapsed)))
	}

	if pk.Winner == 0 {
		pk.Winner = pk.ResolveWinner(a, escort, nowMS)
	}
	for _, actor := range a.ActorsInOrder() {
		pos := actor.PositionAt(nowMS)
		actor.Position = geometry.IntPoint{X: int(pycompat.Round(pos.X)), Y: int(pycompat.Round(pos.Y))}
		actor.Motion = nil
	}
	return pk.EncodeSettlementWithAwards(a, matchUUID, roomType, rankResults, awards)
}

// ScorePackets encodes S1710/S1731/S1733 (+S1736 alive count for Death Mode) and S1561 scoreboard.
func (pk *PKState) ScorePackets(a *arena.Arena) []arena.Packet {
	sb := pk.EncodeScoreboard(a)
	if IsBaseMap(a.MapID) || a.MapID == 70 {
		return []arena.Packet{sb}
	}
	scoreMsg := protocol.MsgSBattleScorePK
	if IsOccupyMap(a.MapID) {
		scoreMsg = protocol.MsgSBattleScoreOccupy
	} else if IsDeathModeMap(a.MapID) {
		scoreMsg = protocol.MsgSBattleScoreDeath
	}
	buf := make([]byte, 8)
	binary.LittleEndian.PutUint32(buf[0:4], uint32(pk.Scores[1]))
	binary.LittleEndian.PutUint32(buf[4:8], uint32(pk.Scores[2]))
	if IsDeathModeMap(a.MapID) {
		var c1, c2 uint32
		for _, actor := range a.ActorsInOrder() {
			if actor == nil || !actor.Alive || actor.IsNPC || actor.IsSummon {
				continue
			}
			switch actor.Camp {
			case 1:
				c1++
			case 2:
				c2++
			}
		}
		aliveBuf := make([]byte, 8)
		binary.LittleEndian.PutUint32(aliveBuf[0:4], c1)
		binary.LittleEndian.PutUint32(aliveBuf[4:8], c2)
		return []arena.Packet{
			{MsgID: scoreMsg, Payload: buf},
			{MsgID: 1736, Payload: aliveBuf},
			sb,
		}
	}
	return []arena.Packet{
		{MsgID: scoreMsg, Payload: buf},
		sb,
	}
}

// EncodeKillFeed encodes MsgSBattleKillFeed (1566): <IIIhhBBBBH + []<I assistants.
func EncodeKillFeed(killerID, victimID, skillID uint32, x, y int16, multi, streak, deadStreak, first uint8, assistants []int) arena.Packet {
	buf := make([]byte, 22+len(assistants)*4)
	binary.LittleEndian.PutUint32(buf[0:4], killerID)
	binary.LittleEndian.PutUint32(buf[4:8], victimID)
	binary.LittleEndian.PutUint32(buf[8:12], skillID)
	binary.LittleEndian.PutUint16(buf[12:14], uint16(x))
	binary.LittleEndian.PutUint16(buf[14:16], uint16(y))
	buf[16] = multi
	buf[17] = streak
	buf[18] = deadStreak
	buf[19] = first
	binary.LittleEndian.PutUint16(buf[20:22], uint16(len(assistants)))
	off := 22
	for _, id := range assistants {
		binary.LittleEndian.PutUint32(buf[off:off+4], uint32(id))
		off += 4
	}
	return arena.Packet{MsgID: protocol.MsgSBattleKillFeed, Payload: buf}
}

// EncodeScoreboard encodes MsgSBattleScoreboard (1561): <H + rows(<IH21iB).
func (pk *PKState) EncodeScoreboard(a *arena.Arena) arena.Packet {
	const rowLen = 91
	buf := make([]byte, 2+len(pk.ActorOrder)*rowLen)
	off := 2
	count := 0
	for _, id := range pk.ActorOrder {
		actor, ok := a.Actor(id)
		st := pk.Stats[id]
		if !ok || st == nil {
			continue
		}
		binary.LittleEndian.PutUint32(buf[off:off+4], actor.AcctID)
		binary.LittleEndian.PutUint16(buf[off+4:off+6], 21)
		sOff := off + 6
		for i := 0; i < 21; i++ {
			binary.LittleEndian.PutUint32(buf[sOff+i*4:sOff+(i+1)*4], uint32(st[i]))
		}
		buf[off+90] = uint8(actor.TankLevel)
		off += rowLen
		count++
	}
	binary.LittleEndian.PutUint16(buf[0:2], uint16(count))
	return arena.Packet{MsgID: protocol.MsgSBattleScoreboard, Payload: buf[:off]}
}

// EncodeSettlement encodes MsgSBattleSettlement (1708) matching pk_rules.settlement.
func (pk *PKState) EncodeSettlement(a *arena.Arena, matchUUID string, ranked bool, rankResults map[uint32]RankDeltaInfo) arena.Packet {
	roomType := uint8(2)
	if ranked {
		roomType = 9
	}
	return pk.EncodeSettlementWithRoomType(a, matchUUID, roomType, rankResults)
}

// EncodeSettlementWithRoomType encodes MsgSBattleSettlement (1708) with explicit m_roomType.
func (pk *PKState) EncodeSettlementWithRoomType(a *arena.Arena, matchUUID string, roomType uint8, rankResults map[uint32]RankDeltaInfo) arena.Packet {
	return pk.EncodeSettlementWithAwards(a, matchUUID, roomType, rankResults, nil)
}

func appendSettleGroupVec(dst []byte, vec []SettleGroup) []byte {
	var hdr [2]byte
	binary.LittleEndian.PutUint16(hdr[:], uint16(len(vec)))
	dst = append(dst, hdr[:]...)
	for _, g := range vec {
		var item [8]byte
		binary.LittleEndian.PutUint32(item[0:4], uint32(g.Type))
		binary.LittleEndian.PutUint32(item[4:8], uint32(g.Value))
		dst = append(dst, item[:]...)
	}
	return dst
}

// EncodeSettlementWithAwards encodes MsgSBattleSettlement (1708) with explicit m_roomType and per-account SettleGroup vectors.
func (pk *PKState) EncodeSettlementWithAwards(a *arena.Arena, matchUUID string, roomType uint8, rankResults map[uint32]RankDeltaInfo, awards map[uint32]PlayerSettleAwards) arena.Packet {
	if matchUUID == "" {
		matchUUID = fmt.Sprintf("local-pk-%d", a.SceneID)
	}
	campCounts := [3]uint8{}
	for _, id := range pk.ActorOrder {
		if actor, ok := a.Actor(id); ok && (actor.Camp == 1 || actor.Camp == 2) {
			campCounts[actor.Camp]++
		}
	}

	const fixedPrefixLen = 113
	rows := make([]byte, 0, len(pk.ActorOrder)*126)
	rowCount := 0
	for _, id := range pk.ActorOrder {
		actor, ok := a.Actor(id)
		st := pk.Stats[id]
		if !ok || st == nil {
			continue
		}
		var aw PlayerSettleAwards
		if awards != nil {
			aw = awards[actor.AcctID]
		}
		row := make([]byte, fixedPrefixLen)
		binary.LittleEndian.PutUint32(row[0:4], actor.AcctID)
		binary.LittleEndian.PutUint32(row[4:8], uint32(actor.TankID))
		binary.LittleEndian.PutUint16(row[8:10], 21)
		for i := 0; i < 21; i++ {
			binary.LittleEndian.PutUint32(row[10+i*4:10+(i+1)*4], uint32(st[i]))
		}
		var rInfo RankDeltaInfo
		if rankResults != nil {
			rInfo = rankResults[actor.AcctID]
		}
		// 4 int16: 0, old, new, 0 at bytes [94..102]
		binary.LittleEndian.PutUint16(row[96:98], uint16(rInfo.Old))
		binary.LittleEndian.PutUint16(row[98:100], uint16(rInfo.New))
		// 1 int32 (0) at [102..106]
		// 7 uint8 at [106..113]: m_bAward, winner==camp, !human, section, level, campCount, camp
		if aw.HasAward {
			row[106] = 1
		}
		if pk.Winner == actor.Camp && pk.Winner != 0 {
			row[107] = 1
		}
		if !actor.Human {
			row[108] = 1
		}
		row[109] = rInfo.Section
		row[110] = uint8(actor.TankLevel)
		if actor.Camp == 1 || actor.Camp == 2 {
			row[111] = campCounts[actor.Camp]
		}
		row[112] = uint8(actor.Camp)

		row = appendSettleGroupVec(row, aw.Exp)
		row = appendSettleGroupVec(row, aw.Coin)
		row = appendSettleGroupVec(row, aw.TankExp)
		// m_itemVec length (uint16 = 0) + PVE_Evaluation_Result (5 uint8 = 0)
		row = append(row, 0, 0, 0, 0, 0, 0, 0)
		rows = append(rows, row...)
		rowCount++
	}

	modeFlag := roomType
	if modeFlag == 0 {
		modeFlag = 2
	}
	outcomeCode := uint8(1)
	if pk.Winner == 0 {
		outcomeCode = 4
	}
	header := make([]byte, 21)
	binary.LittleEndian.PutUint32(header[0:4], a.SceneID)
	binary.LittleEndian.PutUint32(header[4:8], uint32(a.MapID))
	binary.LittleEndian.PutUint32(header[8:12], uint32(pk.ElapsedSec))
	header[12] = modeFlag
	header[13] = uint8(pk.Winner)
	header[14] = outcomeCode
	binary.LittleEndian.PutUint16(header[15:17], uint16(int16(pk.Scores[1])))
	binary.LittleEndian.PutUint16(header[17:19], uint16(int16(pk.Scores[2])))
	binary.LittleEndian.PutUint16(header[19:21], uint16(rowCount))

	bestByStat := func(statIdx int) uint32 {
		bestID := 0
		var bestVal, bestDmg int32
		found := false
		for _, id := range pk.ActorOrder {
			st := pk.Stats[id]
			if st == nil || st[statIdx] <= 0 {
				continue
			}
			v, dmg := st[statIdx], st[StatDamageDealt]
			if !found || v > bestVal || (v == bestVal && (dmg > bestDmg || (dmg == bestDmg && id < bestID))) {
				found = true
				bestID = id
				bestVal = v
				bestDmg = dmg
			}
		}
		if !found {
			return 0
		}
		if actor, ok := a.Actor(bestID); ok {
			return actor.AcctID
		}
		return 0
	}

	mvpAcct := pk.ComputeMVPAcctID(a)
	destroyerAcct := uint32(0)
	if IsBaseMap(a.MapID) {
		var bestStruct *apd.Decimal
		var bestID int
		var bestDmg int32
		for _, id := range pk.ActorOrder {
			val := pk.StructureDamage[id]
			st := pk.Stats[id]
			if val == nil || val.Sign() <= 0 || st == nil {
				continue
			}
			cmp := 1
			if bestStruct != nil {
				cmp = val.Cmp(bestStruct)
			}
			if bestStruct == nil || cmp > 0 || (cmp == 0 && (st[StatDamageDealt] > bestDmg || (st[StatDamageDealt] == bestDmg && id < bestID))) {
				bestStruct = val
				bestDmg = st[StatDamageDealt]
				bestID = id
			}
		}
		if bestID != 0 {
			if actor, ok := a.Actor(bestID); ok {
				destroyerAcct = actor.AcctID
			}
		}
	}

	uidBytes := []byte(matchUUID)
	tail := make([]byte, 41+len(uidBytes))
	binary.LittleEndian.PutUint16(tail[0:2], 0)
	binary.LittleEndian.PutUint32(tail[2:6], math.Float32bits(1.0))
	binary.LittleEndian.PutUint32(tail[6:10], math.Float32bits(1.0))
	tail[10] = 0
	binary.LittleEndian.PutUint32(tail[11:15], 0)
	binary.LittleEndian.PutUint32(tail[15:19], bestByStat(StatKills))
	binary.LittleEndian.PutUint32(tail[19:23], bestByStat(StatAssists))
	binary.LittleEndian.PutUint32(tail[23:27], mvpAcct)
	binary.LittleEndian.PutUint32(tail[27:31], destroyerAcct)
	binary.LittleEndian.PutUint32(tail[31:35], mvpAcct)
	binary.LittleEndian.PutUint32(tail[35:39], 0)
	binary.LittleEndian.PutUint16(tail[39:41], uint16(len(uidBytes)))
	copy(tail[41:], uidBytes)

	payload := make([]byte, 0, len(header)+len(rows)+len(tail))
	payload = append(payload, header...)
	payload = append(payload, rows...)
	payload = append(payload, tail...)
	return arena.Packet{MsgID: protocol.MsgSBattleSettlement, Payload: payload}
}

// ComputeMVPAcctID selects the MVP account ID from winning camp by rational KDA=(K+A)/max(1,D), damage, -actorID.
func (pk *PKState) ComputeMVPAcctID(a *arena.Arena) uint32 {
	if pk == nil || pk.Winner == 0 {
		return 0
	}
	bestID := 0
	var bestRatio *big.Rat
	var bestDmg int32
	for _, id := range pk.ActorOrder {
		actor, ok := a.Actor(id)
		st := pk.Stats[id]
		if !ok || st == nil || actor.Camp != pk.Winner {
			continue
		}
		deaths := int64(st[StatDeaths])
		if deaths < 1 {
			deaths = 1
		}
		ratio := big.NewRat(int64(st[StatKills])+int64(st[StatAssists]), deaths)
		cmp := 1
		if bestRatio != nil {
			cmp = ratio.Cmp(bestRatio)
		}
		if bestRatio == nil || cmp > 0 || (cmp == 0 && (st[StatDamageDealt] > bestDmg || (st[StatDamageDealt] == bestDmg && id < bestID))) {
			bestRatio = ratio
			bestDmg = st[StatDamageDealt]
			bestID = id
		}
	}
	if bestID == 0 {
		return 0
	}
	if actor, ok := a.Actor(bestID); ok {
		return actor.AcctID
	}
	return 0
}

// ComputeLosingMVPAcctID selects the MVP account ID from losing camp by rational KDA=(K+A)/max(1,D), damage, -actorID.
func (pk *PKState) ComputeLosingMVPAcctID(a *arena.Arena) uint32 {
	if pk == nil || pk.Winner == 0 {
		return 0
	}
	loserCamp := 3 - pk.Winner
	bestID := 0
	var bestRatio *big.Rat
	var bestDmg int32
	for _, id := range pk.ActorOrder {
		actor, ok := a.Actor(id)
		st := pk.Stats[id]
		if !ok || st == nil || actor.Camp != loserCamp {
			continue
		}
		deaths := int64(st[StatDeaths])
		if deaths < 1 {
			deaths = 1
		}
		ratio := big.NewRat(int64(st[StatKills])+int64(st[StatAssists]), deaths)
		cmp := 1
		if bestRatio != nil {
			cmp = ratio.Cmp(bestRatio)
		}
		if bestRatio == nil || cmp > 0 || (cmp == 0 && (st[StatDamageDealt] > bestDmg || (st[StatDamageDealt] == bestDmg && id < bestID))) {
			bestRatio = ratio
			bestDmg = st[StatDamageDealt]
			bestID = id
		}
	}
	if bestID == 0 {
		return 0
	}
	if actor, ok := a.Actor(bestID); ok {
		return actor.AcctID
	}
	return 0
}

func min64(a, b int64) int64 {
	if a < b {
		return a
	}
	return b
}

func max64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}
