package modes

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"math"
	"sort"

	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/pycompat"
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

	// Boss 5-phase rotation: Quake -> Laser -> Summon -> Hole -> Weak
	WorldBossPhaseQuake  = 0 // Phase 0: Ground slam / AoE cleave
	WorldBossPhaseLaser  = 1 // Phase 1: High-damage linear laser
	WorldBossPhaseSummon = 2 // Phase 2: Summon 2 minion creeps at points 33 & 37
	WorldBossPhaseHole   = 3 // Phase 3: Black hole / vortex pull
	WorldBossPhaseWeak   = 4 // Phase 4: Exhausted / weak state (0 armor)

	WorldBossPhaseCount = 5

	WorldBossCycleMS             = int64(8000)
	WorldBossWeakDurationMS      = int64(5000)
	WorldBossQuakeDelayMS        = int64(500)
	WorldBossQuakeRadius         = float64(144)
	WorldBossQuakeDamageFraction = 0.10 // 10% target max HP true damage
	WorldBossQuakeDebuff         = 10200936
	WorldBossQuakeDebuffDuration = int64(5000)

	WorldBossLaserDelayMS        = int64(1000)
	WorldBossLaserLength         = float64(524)
	WorldBossLaserWidth          = float64(96)
	WorldBossLaserDamageFraction = 0.40 // 40% target max HP true damage

	WorldBossSummonDelayMS   = int64(1000)
	WorldBossSummonLifeMS    = int64(30000) // Summoned creep expires after 30s
	WorldBossMinionRespawnMS = int64(10000) // Regular minion respawns after 10s

	WorldBossHoleDelayMS        = int64(1000)
	WorldBossHoleDurationMS     = int64(5000)
	WorldBossHoleTickMS         = int64(500)
	WorldBossHoleRadius         = float64(600)
	WorldBossHoleDamageFraction = 0.175 // 17.5% target max HP true damage per tick
	WorldBossHoleDebuff         = 10200973
	WorldBossHoleDebuffDuration = int64(2000)

	WorldBossBossAttackCDMS           = int64(2000)
	WorldBossBossAttackDamageFraction = 0.05 // 5% target max HP true damage
	WorldBossBossBurnDebuff           = 10200921
	WorldBossBossBurnDurationMS       = int64(5000)
	WorldBossBossBurnTicks            = 5
	WorldBossBossBurnIntervalMS       = int64(1000)
	WorldBossBossBurnDamageFraction   = 0.03 // 3% target max HP true damage per tick

	WorldBossMinionAttackCDMS           = int64(1500)
	WorldBossMinionAttackRange          = float64(100)
	WorldBossMinionAttackDamageFraction = 0.10 // 10% target max HP true damage

	WorldBossDropTemplate     = 483
	WorldBossDropDurationMS   = int64(12000) // 12 seconds
	WorldBossDropPickupRadius = float64(60)

	WorldBossBeamSkillID  = 1020099
	WorldBossBeamBuffID   = 10200994
	WorldBossBeamLength   = float64(1000)
	WorldBossBeamWidth    = float64(144)
	WorldBossBeamDamage   = int64(10000) // 10,000 true damage per pulse
	WorldBossBeamPulses   = 30
	WorldBossBeamInterval = int64(111)

	// Reward items from MathScriptTemplate_table.xml entries 30, 31, 32, 33:
	WorldBossRewardItemChip  = 2004004
	WorldBossRewardItemMedal = 8000004

	WorldBossMetaRequest uint16 = 60002
	WorldBossMetaReply   uint16 = 60003
	WorldBossMetaVersion byte   = 1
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
	sort.SliceStable(out, func(i, j int) bool {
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

// WorldBossDropItem represents a dropped energy orb (template 483) from a minion.
type WorldBossDropItem struct {
	ID       int
	Template int
	Position geometry.IntPoint
	EndAt    arena.Deadline
}

// WorldBossBossState tracks the boss rotation phase, cast delays, weak windows, and black hole timers.
type WorldBossBossState struct {
	Phase      int // 0..4 (Quake, Laser, Summon, Hole, Weak)
	CycleAt    arena.Deadline
	CastUntil  arena.Deadline
	WeakUntil  arena.Deadline
	HoleEndAt  arena.Deadline
	HoleTickAt arena.Deadline
	NextAttack arena.Deadline
}

// EffectiveArmor returns 0 if boss is currently exhausted/weak, else WorldBossMainArmor (100).
func (b *WorldBossBossState) EffectiveArmor(nowMS int64) int64 {
	if b.IsWeak(nowMS) {
		return 0
	}
	return WorldBossMainArmor
}

// IsWeak reports whether the boss is currently in the post-cycle exhausted phase.
func (b *WorldBossBossState) IsWeak(nowMS int64) bool {
	return b.WeakUntil.Active && !b.WeakUntil.Due(nowMS)
}

// CanAct reports whether the boss is free from casting locks or weak paralysis.
func (b *WorldBossBossState) CanAct(nowMS int64) bool {
	if b.IsWeak(nowMS) {
		return false
	}
	if b.CastUntil.Active && !b.CastUntil.Due(nowMS) {
		return false
	}
	return true
}

// AdvancePhase cycles boss phase 0->1->2->3->4->0 and schedules timers.
func (b *WorldBossBossState) AdvancePhase(nowMS int64) int {
	cur := b.Phase
	b.Phase = (cur + 1) % WorldBossPhaseCount
	b.CycleAt.Set(nowMS + WorldBossCycleMS)
	switch cur {
	case WorldBossPhaseQuake:
		b.CastUntil.Set(nowMS + WorldBossQuakeDelayMS)
	case WorldBossPhaseLaser:
		b.CastUntil.Set(nowMS + WorldBossLaserDelayMS)
	case WorldBossPhaseSummon:
		b.CastUntil.Set(nowMS + WorldBossSummonDelayMS)
	case WorldBossPhaseHole:
		b.CastUntil.Set(nowMS + WorldBossHoleDelayMS)
		b.HoleEndAt.Set(nowMS + WorldBossHoleDelayMS + WorldBossHoleDurationMS)
		b.HoleTickAt.Set(nowMS + WorldBossHoleDelayMS + WorldBossHoleTickMS)
	case WorldBossPhaseWeak:
		b.WeakUntil.Set(nowMS + WorldBossWeakDurationMS)
	}
	return cur
}

// WorldBossArenaState tracks per-arena World Boss combat state using arena.Deadline.
type WorldBossArenaState struct {
	RoundID     int64
	Finished    bool
	Damage      int64 // thousandths
	BossActorID int
	Energy      int
	BeamActive  bool
	BeamStart   geometry.IntPoint
	BeamDest    geometry.IntPoint
	Spawns      []WorldBossSpawnEntry
	Drops       []WorldBossDropItem
	Boss        WorldBossBossState
	Begin       arena.Deadline
	End         arena.Deadline
	IntroUntil  arena.Deadline
	EnergyEndAt arena.Deadline
	BeamEndAt   arena.Deadline
	BeamTickAt  arena.Deadline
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
	st.Boss.CycleAt.Set(ready + 1000 + WorldBossCycleMS)
	return st
}

// RegisterDeadlines registers fixed WorldBossArenaState deadlines with an Arena registry.
// Dynamic slice entries (Spawns, Drops) are shifted via ShiftDeadlines to avoid stale slice pointers.
func (w *WorldBossArenaState) RegisterDeadlines(reg *arena.DeadlineRegistry) {
	if w == nil || reg == nil {
		return
	}
	reg.Register(&w.Begin, &w.End, &w.IntroUntil, &w.EnergyEndAt, &w.BeamEndAt, &w.BeamTickAt)
	reg.Register(
		&w.Boss.CycleAt,
		&w.Boss.CastUntil,
		&w.Boss.WeakUntil,
		&w.Boss.HoleEndAt,
		&w.Boss.HoleTickAt,
		&w.Boss.NextAttack,
	)
}

// ShiftDeadlines shifts dynamic Spawns and Drops deadlines by deltaMS during Arena.ShiftAll.
func (w *WorldBossArenaState) ShiftDeadlines(deltaMS int64) {
	if w == nil || deltaMS == 0 {
		return
	}
	for i := range w.Spawns {
		w.Spawns[i].SpawnDueAt.Shift(deltaMS)
	}
	for i := range w.Drops {
		w.Drops[i].EndAt.Shift(deltaMS)
	}
}

// OnMinionDeath handles minion death: spawns drop 483 and schedules respawn if regular minion.
func (w *WorldBossArenaState) OnMinionDeath(dropID, point int, pos geometry.IntPoint, summoned bool, nowMS int64) {
	drop := WorldBossDropItem{
		ID:       dropID,
		Template: WorldBossDropTemplate,
		Position: pos,
	}
	drop.EndAt.Set(nowMS + WorldBossDropDurationMS)
	w.Drops = append(w.Drops, drop)

	if !summoned {
		respawn := WorldBossSpawnEntry{Point: point, Summoned: false}
		respawn.SpawnDueAt.Set(nowMS + WorldBossMinionRespawnMS)
		w.Spawns = append(w.Spawns, respawn)
	}
}

// TickDrops checks for expired drops or player pickups within range 60.
// Returns count of drops collected.
func (w *WorldBossArenaState) TickDrops(playerPos geometry.IntPoint, playerAlive bool, nowMS int64) int {
	return w.TickDropsWithStasis(playerPos, playerAlive, false, nowMS)
}

// TickDropsWithStasis checks for expired drops or player pickups within range 60, blocking pickup under stasis.
func (w *WorldBossArenaState) TickDropsWithStasis(playerPos geometry.IntPoint, playerAlive, playerInStasis bool, nowMS int64) int {
	collected := 0
	rem := make([]WorldBossDropItem, 0, len(w.Drops))
	for _, drop := range w.Drops {
		if drop.EndAt.Due(nowMS) {
			continue // expired
		}
		if playerAlive && !playerInStasis && w.Energy < WorldBossEnergyMax {
			dx := float64(playerPos.X - drop.Position.X)
			dy := float64(playerPos.Y - drop.Position.Y)
			if math.Hypot(dx, dy) <= WorldBossDropPickupRadius {
				w.CollectEnergy(nowMS)
				collected++
				continue
			}
		}
		rem = append(rem, drop)
	}
	w.Drops = rem
	return collected
}

// TickSpawns returns scheduled spawns that are due at nowMS and retains pending ones.
func (w *WorldBossArenaState) TickSpawns(nowMS int64) []WorldBossSpawnEntry {
	if w.Finished {
		return nil
	}
	var due []WorldBossSpawnEntry
	rem := make([]WorldBossSpawnEntry, 0, len(w.Spawns))
	for _, sp := range w.Spawns {
		if sp.SpawnDueAt.Due(nowMS) {
			due = append(due, sp)
		} else {
			rem = append(rem, sp)
		}
	}
	w.Spawns = rem
	return due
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

// CastBeam activates the 8-stack energy beam when ready, using Python banker's half-to-even rounding.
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
		X: int(pycompat.Round(float64(start.X) + dx*1000.0/dist)),
		Y: int(pycompat.Round(float64(start.Y) + dy*1000.0/dist)),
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

// WorldBossSettlementReward defines the item and medal payout for a participant in a World Boss round,
// calculated according to MathScriptTemplate_table.xml entries 30, 31, 32, 33 and PvERewardV3Items.
type WorldBossSettlementReward struct {
	Rank         int
	Percentile   float64 // 0..100%
	IsKiller     bool
	ChipCount    int // Item 2004004
	MedalCount   int // Item 8000004
	BaseRewardV3 []int
}

// CalculateWorldBossSettlementReward computes reward items based on final rank, participant count, and killer status.
func CalculateWorldBossSettlementReward(rank, totalParticipants int, isKiller bool) WorldBossSettlementReward {
	if rank <= 0 {
		rank = 1
	}
	if totalParticipants < rank {
		totalParticipants = rank
	}
	pct := (float64(rank) / float64(totalParticipants)) * 100.0

	var chips, medals int
	switch {
	case rank == 1:
		chips = 320 - 1*20    // 300
		medals = 1600 - 1*100 // 1500
	case rank == 2:
		chips = 290 - 2*10   // 270
		medals = 1450 - 2*50 // 1350
	case rank == 3:
		chips = 250 - 3*6    // 232
		medals = 1250 - 3*30 // 1160
	case rank <= 10:
		chips = 170 - rank*2
		medals = 850 - rank*10
	case rank <= 20:
		chips = 120 - rank
		medals = 600 - rank*5
	case rank <= 100:
		chips = int(30.0 - float64(rank)*0.1)
		medals = int(150.0 - float64(rank)*0.5)
	default:
		chips = 10
		medals = 50
	}
	if chips < 6 {
		chips = 6
	}
	if medals < 30 {
		medals = 30
	}

	// Killer bonus (MathScript 32 & 33): +100 chips, +500 medals
	if isKiller {
		chips += 100
		medals += 500
	}

	return WorldBossSettlementReward{
		Rank:         rank,
		Percentile:   pct,
		IsKiller:     isKiller,
		ChipCount:    chips,
		MedalCount:   medals,
		BaseRewardV3: PvERewardV3Items,
	}
}

// WorldBossFinishPacket encodes S1707 World Boss exit packet: <5I (0, sceneID, acctID, 1, 0).
func WorldBossFinishPacket(sceneID, acctID uint32) (uint16, []byte) {
	buf := make([]byte, 20)
	binary.LittleEndian.PutUint32(buf[4:8], sceneID)
	binary.LittleEndian.PutUint32(buf[8:12], acctID)
	binary.LittleEndian.PutUint32(buf[12:16], 1)
	return 1707, buf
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

// WorldBossMetadataRewards mirrors the rewards object inside S60003 JSON.
type WorldBossMetadataRewards struct {
	RoundID       int64  `json:"round_id"`
	Status        string `json:"status"`
	ItemCount     int    `json:"item_count"`
	PendingRounds int    `json:"pending_rounds"`
}

// WorldBossMetadata mirrors world_boss_store.py::metadata() JSON payload.
type WorldBossMetadata struct {
	Version     int                      `json:"version"`
	Activity    int                      `json:"activity"`
	RoundID     int64                    `json:"round_id"`
	State       int                      `json:"state"`
	ServerNowMS int64                    `json:"server_now_ms"`
	StartsAtMS  int64                    `json:"starts_at_ms"`
	EndsAtMS    int64                    `json:"ends_at_ms"`
	ReopensAtMS *int64                   `json:"reopens_at_ms"`
	HP          int64                    `json:"hp"`
	MaxHP       int64                    `json:"max_hp"`
	Revision    int32                    `json:"revision"`
	Rewards     WorldBossMetadataRewards `json:"rewards"`
}

// ValidateWorldBossMetaRequest validates C60002 payload (must be exactly [0x01]).
func ValidateWorldBossMetaRequest(payload []byte) error {
	if len(payload) != 1 || payload[0] != WorldBossMetaVersion {
		return errors.New("World Boss metadata requires version 1 and no extra fields")
	}
	return nil
}

// EncodeWorldBossMetadataPacket encodes S60003 (<H + UTF-8 JSON) matching world_boss_store.metadata().
func EncodeWorldBossMetadataPacket(
	r WorldBossRound,
	nowMS int64,
	rewardStatus string,
	pendingRounds int,
) (uint16, []byte, error) {
	if rewardStatus == "" {
		rewardStatus = "none"
	}
	state := 3
	if r.IsActive() {
		state = 2
	}
	meta := WorldBossMetadata{
		Version:     int(WorldBossMetaVersion),
		Activity:    WorldBossActivity,
		RoundID:     r.ID,
		State:       state,
		ServerNowMS: nowMS,
		StartsAtMS:  r.StartMS,
		EndsAtMS:    r.EndMS,
		ReopensAtMS: r.NextMS,
		HP:          r.DisplayHP(),
		MaxHP:       WorldBossMaxHP,
		Revision:    r.Revision,
		Rewards: WorldBossMetadataRewards{
			RoundID:       r.ID,
			Status:        rewardStatus,
			ItemCount:     len(PvERewardV3Items),
			PendingRounds: pendingRounds,
		},
	}
	raw, err := json.Marshal(meta)
	if err != nil {
		return 0, nil, err
	}
	buf := make([]byte, 2+len(raw))
	binary.LittleEndian.PutUint16(buf[0:2], uint16(len(raw)))
	copy(buf[2:], raw)
	return WorldBossMetaReply, buf, nil
}
