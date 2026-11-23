package modes

import (
	"encoding/binary"
	"math"
	"sort"

	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/geometry"
)

const (
	WorldBossMapID           = 40002
	WorldBossActivity        = 8
	WorldBossMaxHP           = int64(10_000_000)
	WorldBossMaxHPThousandth = int64(10_000_000_000)
	WorldBossDurationMS      = int64(1_800_000)
	WorldBossIntermissionMS  = int64(60_000)
	WorldBossMainTemplate    = 10001
	WorldBossMinionTemplate  = 20004
	WorldBossMainArmor       = int64(100)
	WorldBossEnergyMax       = 8
	WorldBossEnergyDuration  = int64(120_000)
	WorldBossBeamDuration    = int64(3530)
)

// WorldBossEnergyFlat maps energy stacks (0..7) to flat bonus damage.
var WorldBossEnergyFlat = [8]int64{0, 400, 600, 800, 1000, 1500, 2000, 2500}

// WorldBossRound represents a global World Boss round lifecycle record.
type WorldBossRound struct {
	ID       int64
	StartMS  int64 `arena:"non_deadline"`
	EndMS    int64 `arena:"non_deadline"`
	HP       int64 // HP in thousandths (0..10_000_000_000)
	ClosedMS *int64
	NextMS   *int64
	Revision int32
}

// IsActive reports whether the round is currently open for combat.
func (r WorldBossRound) IsActive() bool {
	return r.ClosedMS == nil
}

// DisplayHP returns the ceiling integer HP for native S1952 display.
func (r WorldBossRound) DisplayHP() int64 {
	if !r.IsActive() || r.HP <= 0 {
		return 0
	}
	return (r.HP + 999) / 1000
}

// WorldBossContribution represents a player's cumulative damage in a World Boss round.
type WorldBossContribution struct {
	RoundID         int64
	ProfileID       int64
	UUID            string
	Name            string
	Damage          int64 // damage in thousandths
	AttainedMS      int64 `arena:"non_deadline"`
	RewardDelivered bool
}

// RankWorldBossContributions returns a deterministically sorted copy of contributions:
// Damage DESC, AttainedMS ASC, ProfileID ASC.
func RankWorldBossContributions(entries []WorldBossContribution) []WorldBossContribution {
	out := make([]WorldBossContribution, len(entries))
	copy(out, entries)
	sort.Slice(out, func(i, j int) bool {
		if out[i].Damage != out[j].Damage {
			return out[i].Damage > out[j].Damage
		}
		if out[i].AttainedMS != out[j].AttainedMS {
			return out[i].AttainedMS < out[j].AttainedMS
		}
		return out[i].ProfileID < out[j].ProfileID
	})
	return out
}

// CloseWorldBossRound transitions an active round to closed with a 60s intermission.
func CloseWorldBossRound(r WorldBossRound, nowMS int64) WorldBossRound {
	if r.ClosedMS != nil {
		return r
	}
	closed := nowMS
	if r.EndMS < closed {
		closed = r.EndMS
	}
	next := closed + WorldBossIntermissionMS
	r.ClosedMS = &closed
	r.NextMS = &next
	r.Revision++
	return r
}

// ShouldCloseWorldBossRound reports whether an active round should close at nowMS.
func ShouldCloseWorldBossRound(r WorldBossRound, nowMS int64) bool {
	return r.ClosedMS == nil && (r.HP <= 0 || nowMS >= r.EndMS)
}

// ShouldStartNextWorldBossRound reports whether a new round should open at nowMS.
func ShouldStartNextWorldBossRound(r *WorldBossRound, nowMS int64) bool {
	if r == nil {
		return true
	}
	return r.ClosedMS != nil && r.NextMS != nil && nowMS >= *r.NextMS
}

// NewWorldBossRound creates a fresh active round at nowMS.
func NewWorldBossRound(id, nowMS int64) WorldBossRound {
	return WorldBossRound{
		ID:      id,
		StartMS: nowMS,
		EndMS:   nowMS + WorldBossDurationMS,
		HP:      WorldBossMaxHPThousandth,
	}
}

// WorldBossSpawnEntry tracks a scheduled boss/minion spawn in a World Boss arena.
type WorldBossSpawnEntry struct {
	Point      int
	Summoned   bool
	SpawnDueAt arena.Deadline
}

// WorldBossArenaState tracks per-arena World Boss combat state using arena.Deadline.
type WorldBossArenaState struct {
	RoundID      int64
	Finished     bool
	Damage       int64 // thousandths
	BossActorID  int
	Energy       int
	BeamActive   bool
	BeamStart    geometry.IntPoint
	BeamDest     geometry.IntPoint
	Spawns       []WorldBossSpawnEntry
	Begin        arena.Deadline
	End          arena.Deadline
	IntroUntil   arena.Deadline
	EnergyEndAt  arena.Deadline
	BeamEndAt    arena.Deadline
	BeamTickAt   arena.Deadline
}

// InstallWorldBossArena initializes a WorldBossArenaState for a player entering roundID.
func InstallWorldBossArena(roundID, remainingMS, nowMS int64) *WorldBossArenaState {
	ready := nowMS + 3000
	st := &WorldBossArenaState{
		RoundID: roundID,
		Spawns: []WorldBossSpawnEntry{
			{Point: 1},
			{Point: 33},
			{Point: 37},
		},
	}
	st.Begin.Set(ready)
	st.End.Set(nowMS + remainingMS)
	st.IntroUntil.Set(ready)
	st.Spawns[0].SpawnDueAt.Set(ready + 1000)
	st.Spawns[1].SpawnDueAt.Set(ready + 10000)
	st.Spawns[2].SpawnDueAt.Set(ready + 10000)
	return st
}

// RegisterDeadlines registers all WorldBossArenaState deadlines with an Arena registry.
func (w *WorldBossArenaState) RegisterDeadlines(reg *arena.DeadlineRegistry) {
	if w == nil || reg == nil {
		return
	}
	reg.Register(&w.Begin, &w.End, &w.IntroUntil, &w.EnergyEndAt, &w.BeamEndAt, &w.BeamTickAt)
	for i := range w.Spawns {
		reg.Register(&w.Spawns[i].SpawnDueAt)
	}
}

// EnergyLevel returns the active energy bonus tier [0..7] at nowMS.
func (w *WorldBossArenaState) EnergyLevel(alive bool, nowMS int64) int {
	if !alive || !w.EnergyEndAt.Active || w.EnergyEndAt.Due(nowMS) {
		return 0
	}
	if w.Energy > 7 {
		return 7
	}
	return w.Energy
}

// CollectEnergy increments energy up to 8 and refreshes the 120s expiry deadline.
func (w *WorldBossArenaState) CollectEnergy(nowMS int64) bool {
	if w.Energy >= WorldBossEnergyMax {
		return false
	}
	w.Energy++
	w.EnergyEndAt.Set(nowMS + WorldBossEnergyDuration)
	return true
}

// ClearEnergy resets energy and active beam state.
func (w *WorldBossArenaState) ClearEnergy() {
	w.Energy = 0
	w.EnergyEndAt.Clear()
	w.BeamActive = false
	w.BeamEndAt.Clear()
	w.BeamTickAt.Clear()
}

// CastBeam activates the 8-stack energy beam when ready.
func (w *WorldBossArenaState) CastBeam(start, dest geometry.IntPoint, nowMS int64) bool {
	if w.Energy != WorldBossEnergyMax || !w.EnergyEndAt.Active || w.EnergyEndAt.Due(nowMS) || w.BeamActive {
		return false
	}
	dx := float64(dest.X - start.X)
	dy := float64(dest.Y - start.Y)
	dist := math.Hypot(dx, dy)
	if dist <= 0 {
		return false
	}
	end := geometry.IntPoint{
		X: int(math.Round(float64(start.X) + dx*1000.0/dist)),
		Y: int(math.Round(float64(start.Y) + dy*1000.0/dist)),
	}
	w.BeamActive = true
	w.BeamStart = start
	w.BeamDest = end
	w.BeamEndAt.Set(nowMS + WorldBossBeamDuration)
	w.BeamTickAt.Set(nowMS + 200)
	return true
}

// RecordDamage adds credited boss damage in thousandths.
func (w *WorldBossArenaState) RecordDamage(lossThousandths int64) {
	if w.Finished || lossThousandths <= 0 {
		return
	}
	w.Damage += lossThousandths
}

// WorldBossStatePacket encodes S1951 activity state (2=running, 3=closed).
func WorldBossStatePacket(active bool) (uint16, []byte) {
	state := int32(3)
	if active {
		state = 2
	}
	buf := make([]byte, 12)
	binary.LittleEndian.PutUint32(buf[0:4], uint32(WorldBossActivity))
	binary.LittleEndian.PutUint32(buf[4:8], uint32(state))
	return 1951, buf
}

// WorldBossBoardPacket encodes S1952 World Boss HP and top-10 ranking board.
func WorldBossBoardPacket(r WorldBossRound, board []WorldBossContribution, selfProfileID int64) (uint16, []byte) {
	ranked := RankWorldBossContributions(board)
	var selfDmg int32
	var selfRank uint32
	for i, entry := range ranked {
		if entry.ProfileID == selfProfileID {
			selfRank = uint32(i + 1)
			selfDmg = int32(entry.Damage / 1000)
			break
		}
	}
	topCount := len(ranked)
	if topCount > 10 {
		topCount = 10
	}
	buf := make([]byte, 26)
	binary.LittleEndian.PutUint32(buf[0:4], uint32(WorldBossActivity))
	binary.LittleEndian.PutUint32(buf[4:8], uint32(r.DisplayHP()))
	binary.LittleEndian.PutUint32(buf[8:12], uint32(WorldBossMaxHP))
	binary.LittleEndian.PutUint32(buf[12:16], uint32(selfDmg))
	binary.LittleEndian.PutUint32(buf[16:20], selfRank)
	binary.LittleEndian.PutUint32(buf[20:24], 0)
	binary.LittleEndian.PutUint16(buf[24:26], uint16(topCount))
	for i := 0; i < topCount; i++ {
		e := ranked[i]
		buf = appendPStr(buf, e.UUID)
		buf = appendPStr(buf, e.Name)
		var dmgBuf [4]byte
		binary.LittleEndian.PutUint32(dmgBuf[:], uint32(e.Damage/1000))
		buf = append(buf, dmgBuf[:]...)
	}
	return 1952, buf
}

func appendPStr(dst []byte, s string) []byte {
	var lenBuf [2]byte
	binary.LittleEndian.PutUint16(lenBuf[:], uint16(len(s)))
	dst = append(dst, lenBuf[:]...)
	return append(dst, s...)
}
