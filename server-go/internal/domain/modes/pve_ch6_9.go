package modes

import (
	"math"
	"sort"
	"strconv"

	"github.com/cockroachdb/apd/v3"

	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/combatmath"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/gamedata"
	"github.com/bangbang/server-go/internal/pycompat"
)

// =============================================================================
// 1. Local Mechanics Profile & SHA256 Contracts (pve_local_mechanics.py)
// =============================================================================

const LocalMechanicsVersion = 1

// LocalMechanicsSourceSHA256 maps canonical map IDs to their reviewed native layout SHA-256.
var LocalMechanicsSourceSHA256 = map[int]string{
	501:   "2e41f780d42a25b9cc67a1ae79409b22cf17e1e3363da9d12fe2403663c54e03",
	502:   "aa6b91f33527390a1234cce77c6717ec50ef4f90befda411ce902ded8308f5f2",
	503:   "77594140837da09ca9e6e9967a86f26485c25ca6f7ef963e70c1850045d1c5fe",
	505:   "bbcb32edbce556d51be581b16a8466afbfd638364e29dde70a5fa62573bb829a",
	603:   "184f690f3dc68e7f595adf6a82ae948154d8f1391b74986a196473c3ace67d3f",
	30102: "df5f5fe3bc4d9961d61e0ad0e82777574e1119ecc846b859a3bf9ae29c6d9466",
	30103: "91da59ec5b5f9112f3d8274ddcb9d42be82b1d8e83895c608b6f458702fdf7fc",
	31202: "7484fd5b48227166ede79f372c5957c9c19382892cb6bc07c3271bec98b711d5",
	31403: "a68071b4d629b15155aea717bbc7eb0120bf015b08808f9c0f743cd23c9cd441",
	31601: "2828c13b9b2b445b3f886fbec6909b8e32ed72ec4653207ef32c44fe8a70d0d7",
}

// PvELocalProfile carries frozen opt-in version flags for PvE mechanics and tactics.
type PvELocalProfile struct {
	MapID                 int
	LocalMechanicsVersion int
	PvETacticsVersion     int
	PvEMobTacticsVersion  int
	PvEBossTacticsVersion int
	SourceSHA256          string
	Frozen                bool
}

// DefaultPvELocalProfile creates a frozen local profile with canonical SHA-256 for mapID.
func DefaultPvELocalProfile(mapID int) *PvELocalProfile {
	sha := LocalMechanicsSourceSHA256[mapID]
	return &PvELocalProfile{
		MapID:                 mapID,
		LocalMechanicsVersion: LocalMechanicsVersion,
		PvETacticsVersion:     1,
		PvEMobTacticsVersion:  1,
		PvEBossTacticsVersion: 1,
		SourceSHA256:          sha,
		Frozen:                true,
	}
}

// IsLocalMechanicsEnabled reports whether opt-in M42 local mechanics apply to mapID.
func IsLocalMechanicsEnabled(mapID int, profile *PvELocalProfile) bool {
	if profile == nil || !profile.Frozen {
		return false
	}
	expected, ok := LocalMechanicsSourceSHA256[mapID]
	if !ok {
		return false
	}
	return profile.LocalMechanicsVersion == LocalMechanicsVersion &&
		profile.MapID == mapID &&
		profile.SourceSHA256 == expected
}

// =============================================================================
// Shared Geometry, LOS & Actor Helpers
// =============================================================================

var ch69Directions = [8]geometry.IntPoint{
	{X: 1, Y: 0},
	{X: 1, Y: 1},
	{X: 0, Y: 1},
	{X: -1, Y: 1},
	{X: -1, Y: 0},
	{X: -1, Y: -1},
	{X: 0, Y: -1},
	{X: 1, Y: -1},
}

func ch69DecAdd(a, b *apd.Decimal) *apd.Decimal {
	dc := pycompat.NewDecimalContext()
	dst := new(apd.Decimal)
	_ = dc.Add(dst, a, b)
	return dst
}

func ch69DecMul(a, b *apd.Decimal) *apd.Decimal {
	dc := pycompat.NewDecimalContext()
	dst := new(apd.Decimal)
	_ = dc.Mul(dst, a, b)
	return dst
}

func ch69DecAbs(a *apd.Decimal) *apd.Decimal {
	dst := new(apd.Decimal)
	dst.Abs(a)
	return dst
}

func ch69RoundPt(p geometry.Point) geometry.IntPoint {
	return geometry.IntPoint{X: int(pycompat.Round(p.X)), Y: int(pycompat.Round(p.Y))}
}

func ch69RowStr(row gamedata.Row, key, def string) string {
	if row == nil {
		return def
	}
	if v, ok := row[key]; ok && v != "" {
		return v
	}
	return def
}

func ch69RowInt(row gamedata.Row, key string, def int) int {
	if row == nil {
		return def
	}
	if v, ok := row[key]; ok && v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
	}
	return def
}

func ch69RowFloat(row gamedata.Row, key string, def float64) float64 {
	if row == nil {
		return def
	}
	if v, ok := row[key]; ok && v != "" {
		if f, err := strconv.ParseFloat(v, 64); err == nil {
			return f
		}
	}
	return def
}

func ch69Dist(a, b geometry.Point) float64 {
	return math.Hypot(a.X-b.X, a.Y-b.Y)
}

func ch69DistInt(a, b geometry.IntPoint) float64 {
	return math.Hypot(float64(a.X-b.X), float64(a.Y-b.Y))
}

func ch69WallFree(a *arena.Arena, start, end geometry.Point) bool {
	if a.Map == nil {
		return true
	}
	_, hit := a.Map.WallContact(start, end, 0, nil, true)
	return !hit
}

func ch69WaterFree(a *arena.Arena, start, end geometry.Point, nowMS int64) bool {
	water := a.WaterWallRects(nowMS)
	if len(water) == 0 {
		return true
	}
	_, hit := geometry.RectContact(start, end, water, 0)
	return !hit
}

func ch69WeaponLine(a *arena.Arena, start, end geometry.Point, nowMS int64) bool {
	return ch69WallFree(a, start, end) && ch69WaterFree(a, start, end, nowMS)
}

func ch69Observable(a *arena.Arena, observer, target *arena.TankActor, nowMS int64, radius float64) bool {
	if observer == nil || target == nil || !target.Alive || !target.InRoom || target.Camp == observer.Camp {
		return false
	}
	if target.InStasis(nowMS) || target.IsUntargetable(a, nowMS) {
		return false
	}
	p1 := observer.PositionAt(nowMS)
	p2 := target.PositionAt(nowMS)
	if ch69Dist(p1, p2) > radius {
		return false
	}
	return ch69WallFree(a, p1, p2)
}

func ch69AreaTargets(a *arena.Arena, attacker *arena.TankActor, center geometry.Point, radius float64, nowMS int64, excludeID int) []*arena.TankActor {
	var out []*arena.TankActor
	for _, t := range a.ActorsInOrder() {
		if t.ID == excludeID || !t.Alive || !t.InRoom || t.Camp == attacker.Camp {
			continue
		}
		if t.InStasis(nowMS) || !t.IsAreaTargetable(a, nowMS) {
			continue
		}
		if ch69Dist(center, t.PositionAt(nowMS)) <= radius {
			out = append(out, t)
		}
	}
	return out
}

func ch69EmitSkillEvent(a *arena.Arena, skillID int, start, dest geometry.IntPoint, targetID, ownerID int, ready uint8) {
	a.EmitPacket(arena.EncodeSceneUpdate(arena.SceneUpdate{
		Skills: []arena.SkillEvent{{
			Owner:   uint32(ownerID),
			Target:  uint32(targetID),
			SkillID: uint32(skillID),
			SX:      int16(start.X),
			SY:      int16(start.Y),
			DX:      int16(dest.X),
			DY:      int16(dest.Y),
			Ready:   ready,
		}},
	}))
}

func ch69FireIntervalMS(a *arena.Arena, actor *arena.TankActor, nowMS int64) int64 {
	if actor == nil {
		return 1000
	}
	ms := actor.FireIntervalMS(a, nowMS)
	if ms <= 0 {
		return 1000
	}
	return ms
}

func ch69FireRange(actor *arena.TankActor) float64 {
	if actor == nil {
		return 0
	}
	if r := ch69RowInt(actor.Stats, "nFireRange", 0); r > 0 {
		return float64(r)
	}
	return 300
}

func ch69InsideRect(pos geometry.Point, r geometry.Rect) bool {
	return pos.X >= r.Left && pos.X <= r.Right && pos.Y >= r.Top && pos.Y <= r.Bottom
}

func ch69TableRow(cat *gamedata.Catalog, table string, key string, id int) (gamedata.Row, bool) {
	if cat == nil {
		return nil, false
	}
	row, err := cat.TableRowRef(table, map[string]string{key: pycompatIntStr(id)})
	if err != nil {
		return nil, false
	}
	return row, true
}

func pycompatIntStr(v int) string {
	if v == 0 {
		return "0"
	}
	neg := v < 0
	if neg {
		v = -v
	}
	var buf [20]byte
	i := len(buf)
	for v > 0 {
		i--
		buf[i] = byte('0' + v%10)
		v /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}

// =============================================================================
// 2. PvE Bosses — Eye of Revenge 3160211 (pve_bosses.py)
// =============================================================================

const (
	EyeBossTemplate   = 3160211
	EyeBossSkill      = 1000150
	EyeBossRadius     = 300.0
	EyeBossRange      = 800.0
	EyeBossChargeMS   = int64(2000)
	EyeBossIntervalMS = int64(5000)
)

// EyeBossCast tracks an active death-ray telegraph for EyeBossTemplate (3160211).
type EyeBossCast struct {
	Start          geometry.IntPoint
	Dest           geometry.IntPoint
	TargetID       int
	TargetGen      int
	Generation     int
	Finish         arena.Deadline
	Raw            *apd.Decimal
	TacticsVersion int
}

// IsEyeBossEnabled reports whether the Eye of Revenge offline death-ray rule applies.
func IsEyeBossEnabled(a *arena.Arena, actor *arena.TankActor, profile *PvELocalProfile) bool {
	return actor != nil &&
		actor.IsNPC &&
		actor.NPCTemplateID == EyeBossTemplate &&
		a.MapID == 31602 &&
		profile != nil &&
		profile.Frozen
}

// ConfigureEyeBoss configures weapon and fire range on 3160211.
func ConfigureEyeBoss(a *arena.Arena, actor *arena.TankActor, profile *PvELocalProfile) {
	if !IsEyeBossEnabled(a, actor, profile) {
		return
	}
	actor.BasicSkillID = EyeBossSkill
	if actor.Stats != nil {
		actor.Stats["nFireRange"] = "800"
	}
}

// InterruptEyeBoss cancels an active EyeBossCast and emits S1583 interrupt.
func InterruptEyeBoss(a *arena.Arena, actor *arena.TankActor, cast **EyeBossCast, tactics *BossTacticsV1State, nowMS int64) bool {
	if cast == nil || *cast == nil {
		return false
	}
	c := *cast
	*cast = nil
	if c.TacticsVersion == 1 && tactics != nil {
		tactics.OnInterrupted(actor, nowMS)
	}
	a.EmitPacket(arena.EncodeInterrupt(uint32(actor.ID), EyeBossSkill))
	return true
}

// ResumeEyeBoss repaints the saved ready=1 telegraph on reconnect without extending its timer.
func ResumeEyeBoss(a *arena.Arena, actor *arena.TankActor, cast *EyeBossCast, tactics *BossTacticsV1State, profile *PvELocalProfile, nowMS int64) bool {
	if cast == nil ||
		!IsEyeBossEnabled(a, actor, profile) ||
		a.Finished() ||
		!actor.Alive ||
		actor.Generation != cast.Generation ||
		!cast.Finish.Active ||
		cast.Finish.AtMS <= nowMS {
		return false
	}
	target, ok := a.Actor(cast.TargetID)
	if !ok || !target.Alive || target.Generation != cast.TargetGen || target.Camp == actor.Camp || !target.IsAreaTargetable(a, nowMS) {
		return false
	}
	if cast.TacticsVersion == 1 {
		if !IsValidEyeTacticsCast(a, actor, cast, profile, nowMS) {
			return false
		}
	}
	ch69EmitSkillEvent(a, EyeBossSkill, cast.Start, cast.Dest, cast.TargetID, actor.ID, 1)
	return true
}

// EyeBossShot starts a death-ray cast (delegating to TacticsV1 if active).
func EyeBossShot(
	a *arena.Arena,
	actor *arena.TankActor,
	target *arena.TankActor,
	cast **EyeBossCast,
	tactics *BossTacticsV1State,
	profile *PvELocalProfile,
	isHostage func(*arena.TankActor) bool,
	nowMS int64,
) bool {
	if !IsEyeBossEnabled(a, actor, profile) {
		return false
	}
	if IsBossTacticsV1Enabled(a, actor, profile) && tactics != nil {
		return EyeTacticsShot(a, actor, target, cast, tactics, profile, isHostage, nowMS)
	}
	if a.Finished() ||
		!actor.Alive ||
		actor.Blocked(a, "attack", nowMS) ||
		actor.SkillSealed(a, 0, nowMS) ||
		(cast != nil && *cast != nil) ||
		target == nil ||
		!target.Alive ||
		target.Camp == actor.Camp ||
		!target.IsAreaTargetable(a, nowMS) ||
		(isHostage != nil && isHostage(target)) {
		return false
	}
	startPt := actor.PositionAt(nowMS)
	destPt := target.PositionAt(nowMS)
	if ch69Dist(startPt, destPt) > EyeBossRange {
		return false
	}
	raw := ch69DecAdd(pycompat.MustDecimal("1000"), actor.CombatStat(a, "iEgAtk", nowMS))
	start := ch69RoundPt(startPt)
	dest := ch69RoundPt(destPt)
	c := &EyeBossCast{
		Start:      start,
		Dest:       dest,
		TargetID:   target.ID,
		TargetGen:  target.Generation,
		Generation: actor.Generation,
		Raw:        raw,
	}
	c.Finish.Set(nowMS + EyeBossChargeMS)
	a.RegisterDeadline(&c.Finish)
	if cast != nil {
		*cast = c
	}
	actor.SetCooldown(0, EyeBossSkill, nowMS+EyeBossIntervalMS)
	a.Queue(c.Finish.AtMS, func(ar *arena.Arena, tMS int64) {
		EyeBossRelease(ar, actor, c, cast, tactics, profile, isHostage, tMS)
	})
	ch69EmitSkillEvent(a, EyeBossSkill, start, dest, target.ID, actor.ID, 1)
	return true
}

// EyeBossRelease resolves the queued EyeBossCast at Finish.AtMS.
func EyeBossRelease(
	a *arena.Arena,
	actor *arena.TankActor,
	expected *EyeBossCast,
	cast **EyeBossCast,
	tactics *BossTacticsV1State,
	profile *PvELocalProfile,
	isHostage func(*arena.TankActor) bool,
	nowMS int64,
) {
	if cast == nil || *cast != expected {
		return
	}
	if expected.TacticsVersion == 1 {
		EyeTacticsRelease(a, actor, expected, cast, tactics, profile, isHostage, nowMS)
		return
	}
	if a.Finished() {
		return
	}
	target, ok := a.Actor(expected.TargetID)
	if !IsEyeBossEnabled(a, actor, profile) ||
		!actor.Alive ||
		actor.Generation != expected.Generation ||
		actor.Blocked(a, "attack", nowMS) ||
		actor.SkillSealed(a, 0, nowMS) ||
		!ok ||
		!target.Alive ||
		target.Generation != expected.TargetGen ||
		target.Camp == actor.Camp ||
		!target.IsAreaTargetable(a, nowMS) {
		InterruptEyeBoss(a, actor, cast, tactics, nowMS)
		return
	}
	*cast = nil
	ch69EmitSkillEvent(a, EyeBossSkill, expected.Start, expected.Dest, expected.TargetID, actor.ID, 0)
	destF := geometry.Point{X: float64(expected.Dest.X), Y: float64(expected.Dest.Y)}
	for _, victim := range ch69AreaTargets(a, actor, destF, EyeBossRadius, nowMS, 0) {
		_, _ = actor.Damage(a, victim, expected.Raw, arena.DamageOptions{
			School:           combatmath.SchoolEnergy,
			SkillID:          EyeBossSkill,
			SourceGeneration: expected.Generation,
			HasSourceGen:     true,
		}, nowMS)
		if a.Finished() {
			return
		}
	}
}

// =============================================================================
// 3. PvE Boss Tactics V1 — Chapter 9 (pve_boss_tactics.py)
// =============================================================================

const (
	MazeBossTemplate = 3160111
	EyeWarningMS     = int64(2000)
	EyeGapMS         = int64(450)
	EyeGuardCap      = 3
	EyeGuardGraceMS  = int64(1200)
)

var (
	BossTacticsV1Maps = map[int]int{
		31601: MazeBossTemplate,
		31602: EyeBossTemplate,
	}
	BossTacticsV1SourceSHA256 = map[int]string{
		31601: "2828c13b9b2b445b3f886fbec6909b8e32ed72ec4653207ef32c44fe8a70d0d7",
		31602: "3361dcb7a29619360007a85d3c6ca71ddb5fc281bf7f439ca43c39fc6f7880ec",
	}
	EyeRecoveryMS = map[int]int64{1: 2500, 2: 2300, 3: 1800}
	EyeGuardWaves = map[int][2]int{
		1: {3160201, 3160210},
		2: {3160210, 3160202},
		3: {3160201, 3160202},
	}
)

// BossTacticsV1State tracks Chapter 9 boss phases, guard waves, and predictive aim.
type BossTacticsV1State struct {
	Version       int
	Generation    int
	Phase         int
	CyclePhase    int
	Remaining     int
	WaveCursors   [4]int
	NextTickAt    arena.Deadline
	PhaseEnd      arena.Deadline
	PhaseGap      arena.Deadline
	WaveDueAt     arena.Deadline
	ObservedAt    arena.Deadline
	LastTargetPos *geometry.IntPoint
	Goal          *geometry.IntPoint
	Patrolling    bool
	NoticeAt      arena.Deadline
}

// RegisterDeadlines registers all BossTacticsV1State deadlines.
func (s *BossTacticsV1State) RegisterDeadlines(reg *arena.DeadlineRegistry) {
	if s == nil || reg == nil {
		return
	}
	reg.Register(&s.NextTickAt, &s.PhaseEnd, &s.PhaseGap, &s.WaveDueAt, &s.ObservedAt, &s.NoticeAt)
}

// IsBossTacticsV1Enabled checks opt-in V1 tactics for 3160111 / 3160211.
func IsBossTacticsV1Enabled(a *arena.Arena, actor *arena.TankActor, profile *PvELocalProfile) bool {
	if a == nil || actor == nil || profile == nil || !profile.Frozen {
		return false
	}
	if profile.PvETacticsVersion != 1 || !actor.IsNPC || actor.Camp == 1 {
		return false
	}
	tpl, ok := BossTacticsV1Maps[a.MapID]
	if !ok || actor.NPCTemplateID != tpl {
		return false
	}
	return profile.MapID == a.MapID && profile.SourceSHA256 == BossTacticsV1SourceSHA256[a.MapID]
}

func (s *BossTacticsV1State) ensureInit(a *arena.Arena, actor *arena.TankActor, nowMS int64) {
	if s.Version == 0 || s.Generation != actor.Generation {
		s.Version = 1
		s.Generation = actor.Generation
		s.Phase = 1
		s.CyclePhase = 1
		s.Remaining = 0
		s.WaveCursors = [4]int{}
		s.NextTickAt.Set(nowMS + 1200)
		s.PhaseEnd.Set(nowMS)
		s.PhaseGap.Set(nowMS)
		s.WaveDueAt.Set(nowMS)
		s.ObservedAt.Set(nowMS)
		s.LastTargetPos = nil
		s.RegisterDeadlines(a.Deadlines)
	}
	p35 := ch69DecMul(actor.MaxHP, pycompat.MustDecimal("0.35"))
	p70 := ch69DecMul(actor.MaxHP, pycompat.MustDecimal("0.70"))
	phase := 1
	if actor.HP.Cmp(p35) <= 0 {
		phase = 3
	} else if actor.HP.Cmp(p70) <= 0 {
		phase = 2
	}
	if phase > s.Phase {
		s.Phase = phase
	}
}

// OnInterrupted resets Eye burst remaining and applies phase recovery cooldown.
func (s *BossTacticsV1State) OnInterrupted(actor *arena.TankActor, nowMS int64) {
	if s == nil {
		return
	}
	s.Remaining = 0
	rec := EyeRecoveryMS[s.Phase]
	if rec <= 0 {
		rec = 2500
	}
	s.NextTickAt.Set(nowMS + rec)
	if actor != nil {
		end := actor.CooldownEnd(0)
		if s.NextTickAt.AtMS > end {
			actor.SetCooldown(0, EyeBossSkill, s.NextTickAt.AtMS)
		}
	}
}

func ch69V1Eligible(a *arena.Arena, actor, target *arena.TankActor, isHostage func(*arena.TankActor) bool, nowMS int64, radius float64) bool {
	if target == nil || !target.Alive || !target.InRoom || target.Camp == actor.Camp ||
		target.IsMapObject || (isHostage != nil && isHostage(target)) ||
		target.InStasis(nowMS) || !target.IsAreaTargetable(a, nowMS) {
		return false
	}
	return ch69Observable(a, actor, target, nowMS, radius) &&
		ch69WaterFree(a, actor.PositionAt(nowMS), target.PositionAt(nowMS), nowMS)
}

func ch69V1Target(a *arena.Arena, actor *arena.TankActor, isHostage func(*arena.TankActor) bool, nowMS int64, radius float64) *arena.TankActor {
	pos := actor.PositionAt(nowMS)
	var best *arena.TankActor
	bestNPC := false
	bestDist := math.Inf(1)
	for _, t := range a.ActorsInOrder() {
		if !ch69V1Eligible(a, actor, t, isHostage, nowMS, radius) {
			continue
		}
		isNPC := t.NPCTemplateID != 0
		d := ch69Dist(pos, t.PositionAt(nowMS))
		if best == nil ||
			(!isNPC && bestNPC) ||
			(isNPC == bestNPC && (d < bestDist || (d == bestDist && t.ID < best.ID))) {
			best = t
			bestNPC = isNPC
			bestDist = d
		}
	}
	return best
}

func ch69V1Aim(a *arena.Arena, target *arena.TankActor, nowMS int64, predictive bool) geometry.IntPoint {
	pos := target.PositionAt(nowMS)
	m := target.Motion
	if !predictive || m == nil || !m.End.Active || m.End.AtMS <= nowMS || m.End.AtMS <= m.Begin.AtMS {
		return ch69RoundPt(pos)
	}
	dur := float64(m.End.AtMS - m.Begin.AtMS)
	dx := (m.Dest.X - m.Start.X) * 550.0 / dur
	dy := (m.Dest.Y - m.Start.Y) * 550.0 / dur
	dist := math.Hypot(dx, dy)
	if dist > 96 {
		dx = dx * 96.0 / dist
		dy = dy * 96.0 / dist
	}
	wish := geometry.IntPoint{X: int(pycompat.Round(pos.X + dx)), Y: int(pycompat.Round(pos.Y + dy))}
	if a.Map != nil {
		wish = a.Map.ClampTankPositionInt(wish)
		return a.Map.WalkEnd(pos, geometry.Point{X: float64(wish.X), Y: float64(wish.Y)}, a.WaterWallRects(nowMS))
	}
	return wish
}

// IsValidEyeTacticsCast validates an active EyeBossCast under Tactics V1.
func IsValidEyeTacticsCast(a *arena.Arena, actor *arena.TankActor, cast *EyeBossCast, profile *PvELocalProfile, nowMS int64) bool {
	if cast == nil || !IsBossTacticsV1Enabled(a, actor, profile) || !actor.Alive || a.Finished() {
		return false
	}
	if actor.Generation != cast.Generation || actor.Blocked(a, "attack", nowMS) || actor.SkillSealed(a, 0, nowMS) {
		return false
	}
	startF := geometry.Point{X: float64(cast.Start.X), Y: float64(cast.Start.Y)}
	if ch69Dist(actor.PositionAt(nowMS), startF) > 1 {
		return false
	}
	target, ok := a.Actor(cast.TargetID)
	return ok && target.Generation == cast.TargetGen && ch69V1Eligible(a, actor, target, nil, nowMS, EyeBossRange)
}

// EyeTacticsShot initiates one warned ray under Tactics V1.
func EyeTacticsShot(
	a *arena.Arena,
	actor *arena.TankActor,
	target *arena.TankActor,
	cast **EyeBossCast,
	tactics *BossTacticsV1State,
	profile *PvELocalProfile,
	isHostage func(*arena.TankActor) bool,
	nowMS int64,
) bool {
	if !IsBossTacticsV1Enabled(a, actor, profile) || actor.NPCTemplateID != EyeBossTemplate || tactics == nil {
		return false
	}
	tactics.ensureInit(a, actor, nowMS)
	if a.Finished() ||
		!actor.Alive ||
		actor.Blocked(a, "attack", nowMS) ||
		actor.SkillSealed(a, 0, nowMS) ||
		nowMS < tactics.NextTickAt.AtMS ||
		(cast != nil && *cast != nil) ||
		!ch69V1Eligible(a, actor, target, isHostage, nowMS, EyeBossRange) {
		return false
	}
	if tactics.Remaining <= 0 {
		tactics.Remaining = tactics.Phase
		tactics.CyclePhase = tactics.Phase
	}
	start := ch69RoundPt(actor.PositionAt(nowMS))
	dest := ch69V1Aim(a, target, nowMS, tactics.Phase >= 2)
	raw := ch69DecAdd(pycompat.MustDecimal("1000"), actor.CombatStat(a, "iEgAtk", nowMS))
	c := &EyeBossCast{
		Start:          start,
		Dest:           dest,
		TargetID:       target.ID,
		TargetGen:      target.Generation,
		Generation:     actor.Generation,
		Raw:            raw,
		TacticsVersion: 1,
	}
	c.Finish.Set(nowMS + EyeWarningMS)
	a.RegisterDeadline(&c.Finish)
	if cast != nil {
		*cast = c
	}
	actor.SetCooldown(0, EyeBossSkill, c.Finish.AtMS+EyeGapMS)
	a.Queue(c.Finish.AtMS, func(ar *arena.Arena, tMS int64) {
		EyeBossRelease(ar, actor, c, cast, tactics, profile, isHostage, tMS)
	})
	ch69EmitSkillEvent(a, EyeBossSkill, start, dest, target.ID, actor.ID, 1)
	return true
}

// EyeTacticsRelease executes a Tactics V1 death-ray release.
func EyeTacticsRelease(
	a *arena.Arena,
	actor *arena.TankActor,
	expected *EyeBossCast,
	cast **EyeBossCast,
	tactics *BossTacticsV1State,
	profile *PvELocalProfile,
	isHostage func(*arena.TankActor) bool,
	nowMS int64,
) {
	if !IsValidEyeTacticsCast(a, actor, expected, profile, nowMS) {
		InterruptEyeBoss(a, actor, cast, tactics, nowMS)
		return
	}
	if cast != nil {
		*cast = nil
	}
	tactics.ensureInit(a, actor, nowMS)
	if tactics.Remaining > 0 {
		tactics.Remaining--
	}
	if tactics.Remaining > 0 {
		tactics.NextTickAt.Set(nowMS + EyeGapMS)
	} else {
		rec := EyeRecoveryMS[tactics.CyclePhase]
		if rec <= 0 {
			rec = 2500
		}
		tactics.NextTickAt.Set(nowMS + rec)
	}
	actor.SetCooldown(0, EyeBossSkill, tactics.NextTickAt.AtMS)
	ch69EmitSkillEvent(a, EyeBossSkill, expected.Start, expected.Dest, expected.TargetID, actor.ID, 0)
	destF := geometry.Point{X: float64(expected.Dest.X), Y: float64(expected.Dest.Y)}
	for _, victim := range ch69AreaTargets(a, actor, destF, EyeBossRadius, nowMS, 0) {
		_, _ = actor.Damage(a, victim, expected.Raw, arena.DamageOptions{
			School:           combatmath.SchoolEnergy,
			SkillID:          EyeBossSkill,
			SourceGeneration: expected.Generation,
			HasSourceGen:     true,
		}, nowMS)
		if a.Finished() || !actor.Alive {
			break
		}
	}
}

func ch69NearestWalkable(a *arena.Arena, pt geometry.Point) (geometry.IntPoint, bool) {
	if a.Map == nil {
		return ch69RoundPt(pt), true
	}
	sx := int(pycompat.Round(pt.X/24.0)) * 24
	sy := int(pycompat.Round(pt.Y/24.0)) * 24
	for r := 0; r <= 3; r++ {
		for dx := -r; dx <= r; dx++ {
			for dy := -r; dy <= r; dy++ {
				cand := geometry.IntPoint{X: sx + dx*24, Y: sy + dy*24}
				candF := geometry.Point{X: float64(cand.X), Y: float64(cand.Y)}
				if a.Map.ClampTankPositionInt(cand) == cand && a.Map.CanWalkTo(candF) {
					return cand, true
				}
			}
		}
	}
	return geometry.IntPoint{}, false
}

func ch69GuardPosition(a *arena.Arena, actor *arena.TankActor, nearestFn func(geometry.Point) (geometry.IntPoint, bool), nowMS int64, cursor int) (geometry.IntPoint, bool) {
	if a.Map == nil {
		return geometry.IntPoint{}, false
	}
	center := actor.PositionAt(nowMS)
	water := a.WaterWallRects(nowMS)
	var others []geometry.Point
	var enemies []geometry.Point
	for _, other := range a.ActorsInOrder() {
		if !other.Alive || other.IsMapObject {
			continue
		}
		p := other.PositionAt(nowMS)
		others = append(others, p)
		if other.Camp != actor.Camp {
			enemies = append(enemies, p)
		}
	}
	offsets := [10][2]int{
		{-144, 120}, {144, 120}, {0, 216}, {-216, 0}, {216, 0},
		{-144, -120}, {144, -120}, {0, -216}, {-240, 144}, {240, 144},
	}
	for i := 0; i < len(offsets); i++ {
		off := offsets[(cursor+i)%len(offsets)]
		targetPt := geometry.Point{X: center.X + float64(off[0]), Y: center.Y + float64(off[1])}
		var pt geometry.IntPoint
		var ok bool
		if nearestFn != nil {
			pt, ok = nearestFn(targetPt)
		} else {
			pt, ok = ch69NearestWalkable(a, targetPt)
		}
		if !ok {
			continue
		}
		ptF := geometry.Point{X: float64(pt.X), Y: float64(pt.Y)}
		if ch69Dist(center, ptF) > 300 {
			continue
		}
		if !a.Map.CanWalkTo(ptF) {
			continue
		}
		if _, hit := a.Map.WallContact(ptF, ptF, 35.999, nil, false); hit {
			continue
		}
		if _, hit := geometry.RectContact(ptF, ptF, water, 35.999); hit {
			continue
		}
		if !ch69WeaponLine(a, center, ptF, nowMS) {
			continue
		}
		tooClose := false
		for _, o := range others {
			if ch69Dist(ptF, o) < 96 {
				tooClose = true
				break
			}
		}
		if tooClose {
			continue
		}
		for _, e := range enemies {
			if ch69Dist(ptF, e) < 180 {
				tooClose = true
				break
			}
		}
		if tooClose {
			continue
		}
		hasExit := false
		for _, d := range ch69Directions {
			step := geometry.IntPoint{X: pt.X + 24*d.X, Y: pt.Y + 24*d.Y}
			if a.Map.WalkEnd(ptF, geometry.Point{X: float64(step.X), Y: float64(step.Y)}, water) == step {
				hasExit = true
				break
			}
		}
		if hasExit {
			return pt, true
		}
	}
	return geometry.IntPoint{}, false
}

// =============================================================================
// 4. PvE Boss Tactics V2 — Chapters 2-8 (pve_boss_tactics_v2.py)
// =============================================================================

const (
	V2PerceptionMS = int64(200)
	V2PlanMS       = int64(600)
	V2MemoryMS     = int64(1600)
	V2OrbitMS      = int64(4000)
	V2NoticeRange  = 600.0
)

// BossTacticsV2Key identifies a (MapID, TemplateID) boss binding.
type BossTacticsV2Key struct {
	MapID      int
	TemplateID int
}

// BossTacticsV2Bindings maps (MapID, TemplateID) to boss archetype ("heavy", "skirmisher", "air", "siege", "hunter").
var BossTacticsV2Bindings = map[BossTacticsV2Key]string{
	{211, 614}:       "heavy",
	{212, 625}:       "skirmisher",
	{213, 633}:       "air",
	{401, 413}:       "air",
	{403, 422}:       "skirmisher",
	{405, 1437}:      "skirmisher",
	{406, 1430}:      "heavy",
	{302, 346}:       "siege",
	{303, 347}:       "siege",
	{303, 359}:       "siege",
	{304, 1331}:      "air",
	{306, 1332}:      "heavy",
	{702, 2641}:      "heavy",
	{703, 2610}:      "air",
	{503, 515}:       "hunter",
	{506, 566}:       "skirmisher",
	{602, 710}:       "heavy",
	{603, 715}:       "skirmisher",
	{30101, 3110108}: "skirmisher",
	{30102, 3110211}: "skirmisher",
	{31201, 3120106}: "hunter",
	{31202, 3120209}: "skirmisher",
	{31203, 3120309}: "skirmisher",
	{31302, 3130209}: "skirmisher",
	{31303, 3130313}: "skirmisher",
	{31401, 3140111}: "hunter",
	{31402, 3140209}: "skirmisher",
	{31403, 3140314}: "skirmisher",
	{31501, 3150109}: "skirmisher",
	{31502, 3150208}: "skirmisher",
	{31503, 3150314}: "skirmisher",
}

// BossTacticsV2SourceSHA256 maps each V2 map ID to its reviewed native layout SHA-256.
var BossTacticsV2SourceSHA256 = map[int]string{
	211:   "29cd00d2e500300c858b3814206a34f514a835d6dc536f9df284c6cc782ce772",
	212:   "3a931857336ecae7e0486df5133f8ef1cca7382f5366b377eba3b9ebe4d2ac15",
	213:   "126998ff568dd9bc8af57e276f562d2be002bd36e0adedd1ba2970752200ebbd",
	302:   "af152ddc6f77e8837012cb4a0f90acdc968c2c6508b65e0cebd7ce65f40ffada",
	303:   "bc329b9cdc7bb155f389146b9cb38e05f1f605b7553395b0e46dba41acb16093",
	304:   "1256fb0a52ae33575ce669891090e257de620f7037cc6ce2799363e8e1b3370c",
	306:   "20dbdaf01048ed8b13c3f38fa11e766ec52674038d67492a59f2320a447f57e4",
	401:   "de6730b5f2ddc3fa8b6e56fd1cb0f102dbcaed0d6a90db9f3b7b658ade31a119",
	403:   "e47d3e8acffd5f6059c26d4f799dbfd851e56466b845eaa856bb37a86b2c6a68",
	405:   "c9d355360a909880eaba7c9a561b1eed33ba3db7a7fb76b596c21091ee8ed1d9",
	406:   "c15e8b02de72afe300a2f1e92bfc8571f48ae2b22a4869291b1836782e14a4f0",
	503:   "77594140837da09ca9e6e9967a86f26485c25ca6f7ef963e70c1850045d1c5fe",
	506:   "cd5762b325096ad5735f4a3a263b231d1fca7ecc94b5e3fb341916fbee93d0ad",
	602:   "43f0025fe3774507108bc3649780d86a199b22a6210bcc476dcf6d62072e03f2",
	603:   "184f690f3dc68e7f595adf6a82ae948154d8f1391b74986a196473c3ace67d3f",
	702:   "2a8a01303af3586674c8f41fdb0844569ebc59f5be01eab8259ce7704464ffc0",
	703:   "56cd5383937d4006ce2babcaf5ee64266932d43465a433ccf8a0b0f421744366",
	30101: "c9ccdf09c27259729bbf68e40a977f6e3d4130c93123666cbfa7167100b8385e",
	30102: "df5f5fe3bc4d9961d61e0ad0e82777574e1119ecc846b859a3bf9ae29c6d9466",
	31201: "70a2bda77b57aff038429a66b0a7aebc1e0192d6160c1e53613dfa500e4ecfc2",
	31202: "7484fd5b48227166ede79f372c5957c9c19382892cb6bc07c3271bec98b711d5",
	31203: "972a549eba075400e70ccb8d9b40dd3fce395a2afd0fc07c52fd1fa284e69fee",
	31302: "963e098e46c2f911dc52311fd41d70b6634c170ef66e2506837cd9b981425dba",
	31303: "122fd2a058a2734d4f901bf797e7e887492606a3ae4af572d9c92e24415e4412",
	31401: "53b8df05d5741ac37de6dbba9cf2085032dfb264f3d6ab2d0e04d2244e2536cc",
	31402: "1712595558f68d367ea3576c7e2a61e2f9ef2ec8ef6bf3f1265f933a84dcc13f",
	31403: "a68071b4d629b15155aea717bbc7eb0120bf015b08808f9c0f743cd23c9cd441",
	31501: "7d462a521ed9fa3ff79c452982b6e9f1f4462fe9b255c4f0a9c262e038227d0f",
	31502: "a7fcae916b6d85d38c0353e9dacba8a4ad8ef795ad82a5552ee85c427a88140b",
	31503: "2debebed38e2ce5cc748edb7ba5a3d7d3ec19e3756d188d8272b09c135b043e6",
}

// BossTacticsV2NoLead lists tracking/instant weapons that must not receive predictive lead.
var BossTacticsV2NoLead = map[int]bool{
	1000009: true, 1000015: true, 1000025: true, 1000026: true,
	1000031: true, 1000032: true, 1000033: true, 1000039: true,
	1000056: true, 1000088: true, 1000120: true, 1000123: true,
}

// BossTacticsV2Splash maps splash weapon IDs to their real splash radii.
var BossTacticsV2Splash = map[int]float64{
	1000004: 144,
	1000010: 108,
	1000017: 108,
	1000030: 216,
}

// BossTacticsV2State holds per-boss V2 tactical state.
type BossTacticsV2State struct {
	Version    int
	Generation int
	Phase      int
	Side       int
	NoticeAt   arena.Deadline
	NextTickAt arena.Deadline
	End        arena.Deadline
	ObservedAt arena.Deadline
	PhaseEnd   arena.Deadline
	TargetID   int
	TargetGen  int
	HasMemory  bool
	MemoryPos  geometry.IntPoint
	Goal       geometry.IntPoint
	HasGoal    bool
	Patrolling bool
}

// RegisterDeadlines registers all BossTacticsV2State deadlines.
func (s *BossTacticsV2State) RegisterDeadlines(reg *arena.DeadlineRegistry) {
	if s == nil || reg == nil {
		return
	}
	reg.Register(&s.NoticeAt, &s.NextTickAt, &s.End, &s.ObservedAt, &s.PhaseEnd)
}

// HandlesBossTacticsV2 reports whether actor is owned by V2 boss tactics.
func HandlesBossTacticsV2(a *arena.Arena, actor *arena.TankActor, profile *PvELocalProfile, specialRole bool) bool {
	if a == nil || actor == nil || profile == nil || !profile.Frozen || specialRole {
		return false
	}
	if profile.PvEBossTacticsVersion != 1 || !actor.IsNPC || actor.Camp == 1 || actor.IsMapObject {
		return false
	}
	if _, ok := BossTacticsV2Bindings[BossTacticsV2Key{MapID: a.MapID, TemplateID: actor.NPCTemplateID}]; !ok {
		return false
	}
	return profile.MapID == a.MapID && profile.SourceSHA256 == BossTacticsV2SourceSHA256[a.MapID]
}

func (s *BossTacticsV2State) ensureInit(a *arena.Arena, actor *arena.TankActor, nowMS int64) {
	if s.Version == 0 || s.Generation != actor.Generation {
		s.Version = 1
		s.Generation = actor.Generation
		s.Phase = 1
		s.NoticeAt.Clear()
		s.NextTickAt.Clear()
		s.End.Clear()
		s.ObservedAt.Clear()
		s.PhaseEnd.Set(nowMS + V2OrbitMS)
		if actor.ID%2 != 0 {
			s.Side = 1
		} else {
			s.Side = -1
		}
		s.TargetID = 0
		s.TargetGen = 0
		s.HasMemory = false
		s.Goal = ch69RoundPt(actor.PositionAt(nowMS))
		s.HasGoal = true
		s.Patrolling = false
		s.RegisterDeadlines(a.Deadlines)
	}
	p35 := ch69DecMul(actor.MaxHP, pycompat.MustDecimal("0.35"))
	p70 := ch69DecMul(actor.MaxHP, pycompat.MustDecimal("0.70"))
	phase := 1
	if actor.HP.Cmp(p35) <= 0 {
		phase = 3
	} else if actor.HP.Cmp(p70) <= 0 {
		phase = 2
	}
	if phase > s.Phase {
		s.Phase = phase
		s.NextTickAt.Set(nowMS)
	}
	if s.PhaseEnd.Due(nowMS) {
		turns := 1 + pycompat.FloorDiv(nowMS-s.PhaseEnd.AtMS, V2OrbitMS)
		if turns%2 != 0 {
			s.Side = -s.Side
		}
		s.PhaseEnd.Set(s.PhaseEnd.AtMS + turns*V2OrbitMS)
	}
}

func ch69V2SelectTarget(a *arena.Arena, actor *arena.TankActor, state *BossTacticsV2State, isHostage func(*arena.TankActor) bool, nowMS int64) *arena.TankActor {
	pos := actor.PositionAt(nowMS)
	var visible []*arena.TankActor
	for _, t := range a.ActorsInOrder() {
		if t.IsMapObject || (isHostage != nil && isHostage(t)) || t.InStasis(nowMS) || !t.IsAreaTargetable(a, nowMS) {
			continue
		}
		if ch69Observable(a, actor, t, nowMS, V2NoticeRange) {
			visible = append(visible, t)
		}
	}
	sort.SliceStable(visible, func(i, j int) bool {
		di := ch69Dist(pos, visible[i].PositionAt(nowMS))
		dj := ch69Dist(pos, visible[j].PositionAt(nowMS))
		if di != dj {
			return di < dj
		}
		return visible[i].ID < visible[j].ID
	})
	if len(visible) > 16 {
		visible = visible[:16]
	}
	if len(visible) == 0 {
		return nil
	}
	pts := make(map[int]geometry.Point, len(visible))
	for _, t := range visible {
		pts[t.ID] = t.PositionAt(nowMS)
	}
	splashRadius := BossTacticsV2Splash[actor.BasicSkillID]
	fireRange := ch69FireRange(actor)
	score := func(target *arena.TankActor) float64 {
		pt := pts[target.ID]
		dist := ch69Dist(pos, pt)
		blocked := 0.0
		if !ch69WeaponLine(a, pos, pt, nowMS) {
			blocked = 900
		}
		outOfRange := 0.0
		if dist > fireRange {
			outOfRange = 180
		}
		group := 0
		if splashRadius > 0 {
			for _, other := range visible {
				if other.ID == target.ID {
					continue
				}
				opt := pts[other.ID]
				if ch69Dist(pt, opt) <= splashRadius && ch69WeaponLine(a, pt, opt, nowMS) {
					group++
				}
			}
		}
		if group > 3 {
			group = 3
		}
		npcPen := 0.0
		if target.NPCTemplateID != 0 {
			npcPen = 48
		}
		return blocked + outOfRange + dist + npcPen - float64(group)*56.0
	}
	selected := visible[0]
	bestScore := score(selected)
	var current *arena.TankActor
	for _, t := range visible {
		sc := score(t)
		if sc < bestScore || (sc == bestScore && t.ID < selected.ID) {
			selected = t
			bestScore = sc
		}
		if t.ID == state.TargetID && t.Generation == state.TargetGen {
			current = t
		}
	}
	if current != nil && score(current) <= bestScore+72 {
		return current
	}
	return selected
}

func ch69V2Lead(a *arena.Arena, target *arena.TankActor, nowMS int64, limit float64, horizon float64) geometry.IntPoint {
	pt := target.PositionAt(nowMS)
	m := target.Motion
	if limit <= 0 || m == nil || !m.End.Active || m.End.AtMS <= nowMS || m.End.AtMS <= m.Begin.AtMS {
		return ch69RoundPt(pt)
	}
	dur := float64(m.End.AtMS - m.Begin.AtMS)
	dx := (m.Dest.X - m.Start.X) * horizon / dur
	dy := (m.Dest.Y - m.Start.Y) * horizon / dur
	dist := math.Hypot(dx, dy)
	if dist > limit {
		dx = dx * limit / dist
		dy = dy * limit / dist
	}
	wish := geometry.IntPoint{X: int(pycompat.Round(pt.X + dx)), Y: int(pycompat.Round(pt.Y + dy))}
	if a.Map != nil {
		wish = a.Map.ClampTankPositionInt(wish)
		return a.Map.WalkEnd(pt, geometry.Point{X: float64(wish.X), Y: float64(wish.Y)}, a.WaterWallRects(nowMS))
	}
	return wish
}

// =============================================================================
// 5. PvE Dooku — Map 30103, Template 3110312 (pve_dooku.py)
// =============================================================================

const (
	DookuMap             = 30103
	DookuTemplate        = 3110312
	DookuLaserSkill      = 50334
	DookuCycleMS         = int64(15000)
	DookuLaserWarningMS  = int64(1200)
	DookuDebuffWarningMS = int64(1500)
	DookuRecoveryMS      = int64(1000)
	DookuRange           = 600.0
	DookuPoisonBuff      = 50346
)

// DookuDebuffs defines the deterministic rotation of Dooku's (skillID, buffID) debuffs.
var DookuDebuffs = [4][2]int{
	{50335, 50346},
	{50338, 50347},
	{50339, 50348},
	{50340, 50349},
}

// DookuCast tracks an active Dooku laser or debuff warning cast.
type DookuCast struct {
	Skill      int
	Buff       int
	Start      geometry.IntPoint
	Dest       geometry.IntPoint
	TargetID   int
	TargetGen  int
	Generation int
	Finish     arena.Deadline
	Count      int
	IntervalMS int64 `arena:"non_deadline"`
	Width      float64
	Raw        *apd.Decimal
}

// DookuPoisonDoT tracks a 50346 poison DoT instance applied by Dooku.
type DookuPoisonDoT struct {
	TargetID   int
	TargetGen  int
	Generation int
	Version    int
	NextTickAt arena.Deadline
	End        arena.Deadline
	IntervalMS int64 `arena:"non_deadline"`
	Raw        *apd.Decimal
	Remaining  int
}

// DookuState tracks Dooku's deterministic phase machine and active DoTs.
type DookuState struct {
	Version    int
	Generation int
	Phase      string
	Cast       *DookuCast
	Cursor     int
	Poisons    []*DookuPoisonDoT
	PhaseEnd   arena.Deadline
	NextTickAt arena.Deadline
	PhaseGap   arena.Deadline
}

// RegisterDeadlines registers all DookuState deadlines.
func (s *DookuState) RegisterDeadlines(reg *arena.DeadlineRegistry) {
	if s == nil || reg == nil {
		return
	}
	reg.Register(&s.PhaseEnd, &s.NextTickAt, &s.PhaseGap)
	if s.Cast != nil {
		reg.Register(&s.Cast.Finish)
	}
	for _, p := range s.Poisons {
		if p != nil {
			reg.Register(&p.NextTickAt, &p.End)
		}
	}
}

// IsDookuEnabled reports whether Dooku's deterministic phase script is active.
func IsDookuEnabled(a *arena.Arena, actor *arena.TankActor, profile *PvELocalProfile) bool {
	return a != nil &&
		actor != nil &&
		actor.IsNPC &&
		actor.NPCTemplateID == DookuTemplate &&
		a.MapID == DookuMap &&
		IsLocalMechanicsEnabled(a.MapID, profile)
}

func (s *DookuState) ensureInit(a *arena.Arena, actor *arena.TankActor, nowMS int64) {
	if s.Version == 0 || s.Generation != actor.Generation {
		s.Version = 1
		s.Generation = actor.Generation
		s.Phase = "idle"
		s.Cast = nil
		s.Cursor = 0
		s.Poisons = nil
		s.PhaseEnd.Set(nowMS)
		s.NextTickAt.Set(nowMS)
		s.PhaseGap.Set(nowMS)
		s.RegisterDeadlines(a.Deadlines)
	}
}

func ch69DookuEligible(a *arena.Arena, actor, target *arena.TankActor, isHostage func(*arena.TankActor) bool, nowMS int64, radius float64) bool {
	if target == nil || !target.Alive || !target.InRoom || target.Camp == actor.Camp ||
		target.NPCTemplateID != 0 || (isHostage != nil && isHostage(target)) ||
		target.InStasis(nowMS) || !target.IsAreaTargetable(a, nowMS) {
		return false
	}
	return ch69Observable(a, actor, target, nowMS, radius) &&
		ch69WaterFree(a, actor.PositionAt(nowMS), target.PositionAt(nowMS), nowMS)
}

func ch69DookuNearest(a *arena.Arena, actor *arena.TankActor, isHostage func(*arena.TankActor) bool, nowMS int64, radius float64) *arena.TankActor {
	start := actor.PositionAt(nowMS)
	var best *arena.TankActor
	bestDist := math.Inf(1)
	for _, t := range a.ActorsInOrder() {
		if !ch69DookuEligible(a, actor, t, isHostage, nowMS, radius) {
			continue
		}
		d := ch69Dist(start, t.PositionAt(nowMS))
		if best == nil || d < bestDist || (d == bestDist && t.ID < best.ID) {
			best = t
			bestDist = d
		}
	}
	return best
}

func ch69DookuBeamEnd(a *arena.Arena, start, dest geometry.IntPoint, nowMS int64) geometry.IntPoint {
	sF := geometry.Point{X: float64(start.X), Y: float64(start.Y)}
	dF := geometry.Point{X: float64(dest.X), Y: float64(dest.Y)}
	frac := 1.0
	if a.Map != nil {
		if wf, hit := a.Map.WallContact(sF, dF, 0, nil, true); hit && wf < frac {
			frac = wf
		}
	}
	water := a.WaterWallRects(nowMS)
	if len(water) > 0 {
		if rf, hit := geometry.RectContact(sF, dF, water, 0); hit && rf < frac {
			frac = rf
		}
	}
	return ch69RoundPt(geometry.PointAt(sF, dF, frac))
}

func ch69DookuEmitWarning(a *arena.Arena, actor *arena.TankActor, cast *DookuCast, nowMS int64) {
	dest := cast.Dest
	if cast.Skill == DookuLaserSkill {
		dest = ch69DookuBeamEnd(a, cast.Start, cast.Dest, nowMS)
	}
	ch69EmitSkillEvent(a, cast.Skill, cast.Start, dest, cast.TargetID, actor.ID, 1)
}

func ch69DookuValidCast(a *arena.Arena, actor *arena.TankActor, cast *DookuCast, isHostage func(*arena.TankActor) bool, nowMS int64) bool {
	if cast == nil || !actor.Alive || actor.Generation != cast.Generation || a.Finished() {
		return false
	}
	if actor.Blocked(a, "attack", nowMS) || actor.SkillSealed(a, 0, nowMS) {
		return false
	}
	startF := geometry.Point{X: float64(cast.Start.X), Y: float64(cast.Start.Y)}
	if ch69Dist(actor.PositionAt(nowMS), startF) > 1 {
		return false
	}
	target, ok := a.Actor(cast.TargetID)
	return ok && target.Generation == cast.TargetGen && ch69DookuEligible(a, actor, target, isHostage, nowMS, DookuRange)
}

// InterruptDooku interrupts an active Dooku cast and enters recovery/stopped.
func InterruptDooku(a *arena.Arena, actor *arena.TankActor, state *DookuState, nowMS int64) bool {
	if state == nil || state.Cast == nil {
		return false
	}
	c := state.Cast
	state.Cast = nil
	if a.Finished() || !actor.Alive {
		state.Phase = "stopped"
	} else {
		state.Phase = "recovery"
	}
	state.PhaseEnd.Set(nowMS + DookuRecoveryMS)
	if end := actor.CooldownEnd(0); state.PhaseEnd.AtMS > end {
		actor.SetCooldown(0, DookuLaserSkill, state.PhaseEnd.AtMS)
	}
	a.EmitPacket(arena.EncodeInterrupt(uint32(actor.ID), uint32(c.Skill)))
	return true
}

// ResumeDooku repaints the saved Dooku warning without mutating state.
func ResumeDooku(a *arena.Arena, actor *arena.TankActor, state *DookuState, profile *PvELocalProfile, isHostage func(*arena.TankActor) bool, nowMS int64) bool {
	if !IsDookuEnabled(a, actor, profile) || state == nil || state.Cast == nil {
		return false
	}
	if state.Phase != "laser_warning" && state.Phase != "laser_gap" && state.Phase != "debuff_warning" {
		return false
	}
	if !state.Cast.Finish.Active || state.Cast.Finish.AtMS <= nowMS {
		return false
	}
	if !ch69DookuValidCast(a, actor, state.Cast, isHostage, nowMS) {
		return false
	}
	ch69DookuEmitWarning(a, actor, state.Cast, nowMS)
	return true
}

func ch69DookuStart(a *arena.Arena, actor *arena.TankActor, state *DookuState, target *arena.TankActor, nowMS int64, laser bool) {
	if actor.Motion != nil && actor.Motion.End.Active && actor.Motion.End.AtMS > nowMS {
		return
	}
	actor.StopPosition(a, nowMS, true)
	start := ch69RoundPt(actor.PositionAt(nowMS))
	dest := ch69RoundPt(target.PositionAt(nowMS))
	if laser {
		if start == dest {
			return
		}
		skillRange := 600
		count := 2
		interval := int64(800)
		if row, ok := ch69TableRow(a.Catalog, "SkillTemplate_table.xml", "nId", DookuLaserSkill); ok {
			skillRange = ch69RowInt(row, "iRange", skillRange)
			count = ch69RowInt(row, "iCount", count)
			interval = int64(ch69RowInt(row, "iInterval", int(interval)))
		}
		effRange1 := 600
		effRange2 := 60.0
		effVal := pycompat.MustDecimal("500")
		addVal := pycompat.MustDecimal("1")
		if eff, ok := ch69TableRow(a.Catalog, "EffectTemplate_table.xml", "nId", 269); ok {
			effRange1 = ch69RowInt(eff, "iRange1", effRange1)
			effRange2 = ch69RowFloat(eff, "iRange2", effRange2)
			if v, err := pycompat.ParseDecimal(ch69RowStr(eff, "fEffectVal", "500")); err == nil {
				effVal = v
			}
			if v, err := pycompat.ParseDecimal(ch69RowStr(eff, "fAddVal", "1")); err == nil {
				addVal = v
			}
		}
		length := float64(min(skillRange, effRange1))
		sF := geometry.Point{X: float64(start.X), Y: float64(start.Y)}
		dF := geometry.Point{X: float64(dest.X), Y: float64(dest.Y)}
		dest = ch69RoundPt(geometry.PointAt(sF, dF, length/ch69Dist(sF, dF)))
		dest = ch69DookuBeamEnd(a, start, dest, nowMS)
		raw := ch69DecAdd(effVal, ch69DecMul(actor.CombatStat(a, "iEgAtk", nowMS), addVal))
		c := &DookuCast{
			Skill:      DookuLaserSkill,
			Start:      start,
			Dest:       dest,
			TargetID:   target.ID,
			TargetGen:  target.Generation,
			Generation: actor.Generation,
			Count:      count,
			IntervalMS: interval,
			Width:      effRange2,
			Raw:        raw,
		}
		c.Finish.Set(nowMS + DookuLaserWarningMS)
		a.RegisterDeadline(&c.Finish)
		state.Cast = c
		state.Phase = "laser_warning"
		state.NextTickAt.Set(nowMS + DookuCycleMS)
		lock := c.Finish.AtMS + int64(count-1)*interval + DookuRecoveryMS
		if lock > actor.CooldownEnd(0) {
			actor.SetCooldown(0, DookuLaserSkill, lock)
		}
		ch69DookuEmitWarning(a, actor, c, nowMS)
		return
	}
	pair := DookuDebuffs[state.Cursor%len(DookuDebuffs)]
	state.Cursor++
	c := &DookuCast{
		Skill:      pair[0],
		Buff:       pair[1],
		Start:      start,
		Dest:       dest,
		TargetID:   target.ID,
		TargetGen:  target.Generation,
		Generation: actor.Generation,
	}
	c.Finish.Set(nowMS + DookuDebuffWarningMS)
	a.RegisterDeadline(&c.Finish)
	state.Cast = c
	state.Phase = "debuff_warning"
	state.PhaseGap.Set(nowMS + DookuCycleMS)
	lock := c.Finish.AtMS + DookuRecoveryMS
	if lock > actor.CooldownEnd(0) {
		actor.SetCooldown(0, DookuLaserSkill, lock)
	}
	ch69DookuEmitWarning(a, actor, c, nowMS)
}

func ch69DookuFireLaser(a *arena.Arena, actor *arena.TankActor, cast *DookuCast, nowMS int64) {
	end := ch69DookuBeamEnd(a, cast.Start, cast.Dest, nowMS)
	ch69EmitSkillEvent(a, DookuLaserSkill, cast.Start, end, cast.TargetID, actor.ID, 0)
	sF := geometry.Point{X: float64(cast.Start.X), Y: float64(cast.Start.Y)}
	eF := geometry.Point{X: float64(end.X), Y: float64(end.Y)}
	beamLen := ch69Dist(sF, eF)
	for _, t := range ch69AreaTargets(a, actor, sF, beamLen+36, nowMS, 0) {
		if geometry.InStrip(t.PositionAt(nowMS), sF, eF, beamLen, cast.Width) && !actor.ProjectileBlockedInArena(a, t, false, nowMS) {
			_, _ = actor.Damage(a, t, cast.Raw, arena.DamageOptions{
				School:           combatmath.SchoolEnergy,
				SkillID:          DookuLaserSkill,
				SourceGeneration: cast.Generation,
				HasSourceGen:     true,
			}, nowMS)
			if a.Finished() || !actor.Alive {
				return
			}
		}
	}
}

func ch69DookuFireDebuff(a *arena.Arena, actor *arena.TankActor, state *DookuState, cast *DookuCast, nowMS int64) {
	target, ok := a.Actor(cast.TargetID)
	if !ok {
		return
	}
	ch69EmitSkillEvent(a, cast.Skill, cast.Start, ch69RoundPt(target.PositionAt(nowMS)), target.ID, actor.ID, 0)
	buffID := cast.Buff
	before := target.BuffVersion(buffID)
	_, _ = target.ApplyBuff(a, arena.BuffSpec{
		TemplateID: buffID,
		SourceID:   actor.ID,
	}, nowMS)
	if buffID == DookuPoisonBuff &&
		target.BuffVersion(buffID) != before &&
		target.HasBuff(buffID, nowMS) &&
		target.BuffSource(buffID) == actor.ID {
		interval := int64(2000)
		duration := int64(10000)
		raw := pycompat.MustDecimal("100")
		if row, ok := ch69TableRow(a.Catalog, "BuffTemplate_table.xml", "nBuffId", buffID); ok {
			interval = int64(ch69RowInt(row, "iCoolTime", int(interval)))
			duration = int64(ch69RowInt(row, "iPersistTime", int(duration)))
			if v, err := pycompat.ParseDecimal(ch69RowStr(row, "fEffectValA", "100")); err == nil {
				raw = ch69DecAbs(v)
			}
		}
		kept := state.Poisons[:0]
		for _, p := range state.Poisons {
			if p.TargetID != target.ID {
				kept = append(kept, p)
			}
		}
		dot := &DookuPoisonDoT{
			TargetID:   target.ID,
			TargetGen:  target.Generation,
			Generation: actor.Generation,
			Version:    target.BuffVersion(buffID),
			IntervalMS: interval,
			Raw:        raw,
			Remaining:  int(pycompat.FloorDiv(duration, interval)),
		}
		dot.NextTickAt.Set(nowMS + interval)
		dot.End.Set(nowMS + duration)
		a.RegisterDeadline(&dot.NextTickAt, &dot.End)
		state.Poisons = append(kept, dot)
	}
}

func ch69DookuTickPoisons(a *arena.Arena, actor *arena.TankActor, state *DookuState, nowMS int64) {
	var keep []*DookuPoisonDoT
	for _, dot := range state.Poisons {
		target, ok := a.Actor(dot.TargetID)
		hasBuff := ok && target.HasBuff(DookuPoisonBuff, nowMS)
		lastBoundary := dot.Remaining == 1 && dot.NextTickAt.AtMS == dot.End.AtMS && nowMS >= dot.End.AtMS
		if a.Finished() ||
			!actor.Alive ||
			actor.Generation != dot.Generation ||
			!ok ||
			!target.Alive ||
			target.Generation != dot.TargetGen ||
			target.BuffVersion(DookuPoisonBuff) != dot.Version ||
			target.BuffSource(DookuPoisonBuff) != actor.ID ||
			(!hasBuff && !lastBoundary) {
			continue
		}
		if dot.NextTickAt.Due(nowMS) {
			_, _ = actor.Damage(a, target, dot.Raw, arena.DamageOptions{
				School:           combatmath.SchoolTrue,
				Periodic:         true,
				SourceGeneration: dot.Generation,
				HasSourceGen:     true,
			}, nowMS)
			dot.Remaining--
			dot.NextTickAt.Set(dot.NextTickAt.AtMS + dot.IntervalMS)
			if a.Finished() || !actor.Alive {
				state.Poisons = nil
				return
			}
		}
		if dot.Remaining > 0 {
			keep = append(keep, dot)
		}
	}
	state.Poisons = keep
}

// TickDooku advances Dooku's deterministic phase machine. Returns true if Dooku owns movement/attack this tick.
func TickDooku(a *arena.Arena, actor *arena.TankActor, state *DookuState, profile *PvELocalProfile, isHostage func(*arena.TankActor) bool, nowMS int64) bool {
	if !IsDookuEnabled(a, actor, profile) || state == nil {
		return false
	}
	state.ensureInit(a, actor, nowMS)
	if a.Finished() || !actor.Alive || actor.Generation != state.Generation {
		InterruptDooku(a, actor, state, nowMS)
		return true
	}
	ch69DookuTickPoisons(a, actor, state, nowMS)
	if a.Finished() || !actor.Alive {
		return true
	}
	if state.Cast != nil {
		if !ch69DookuValidCast(a, actor, state.Cast, isHostage, nowMS) {
			InterruptDooku(a, actor, state, nowMS)
			return true
		}
		if nowMS < state.Cast.Finish.AtMS {
			return true
		}
		if state.Cast.Skill == DookuLaserSkill {
			ch69DookuFireLaser(a, actor, state.Cast, nowMS)
			if a.Finished() || !actor.Alive {
				return true
			}
			state.Cast.Count--
			if state.Cast.Count > 0 {
				state.Cast.Finish.Set(nowMS + state.Cast.IntervalMS)
				state.Phase = "laser_gap"
				ch69DookuEmitWarning(a, actor, state.Cast, nowMS)
				return true
			}
		} else {
			ch69DookuFireDebuff(a, actor, state, state.Cast, nowMS)
		}
		state.Cast = nil
		state.Phase = "recovery"
		state.PhaseEnd.Set(nowMS + DookuRecoveryMS)
		return true
	}
	if state.Phase == "recovery" {
		if nowMS < state.PhaseEnd.AtMS {
			return true
		}
		state.Phase = "barrage"
	}
	target := ch69DookuNearest(a, actor, isHostage, nowMS, DookuRange)
	if state.Phase == "idle" {
		if target != nil {
			state.Phase = "barrage"
			state.NextTickAt.Set(nowMS + 6000)
			state.PhaseGap.Set(nowMS + DookuCycleMS - DookuDebuffWarningMS)
		}
		return false
	}
	if target == nil || actor.Blocked(a, "attack", nowMS) || actor.SkillSealed(a, 0, nowMS) {
		return false
	}
	if state.PhaseGap.Due(nowMS) {
		ch69DookuStart(a, actor, state, target, nowMS, false)
		return true
	}
	if state.NextTickAt.Due(nowMS) {
		laserTarget := ch69DookuNearest(a, actor, isHostage, nowMS, 500)
		if laserTarget != nil && ch69RoundPt(actor.PositionAt(nowMS)) != ch69RoundPt(laserTarget.PositionAt(nowMS)) {
			ch69DookuStart(a, actor, state, laserTarget, nowMS, true)
			return true
		}
	}
	return false
}

// =============================================================================
// 6. PvE Bio — Poison, Melee, Splash & Plague 10001091 (pve_bio.py)
// =============================================================================

const (
	BioPlagueBuffID = 10001091
)

// BioPoison applies a 10s poison buff and queues 10x 1s 5%-max-HP true periodic ticks.
func BioPoison(a *arena.Arena, actor, target *arena.TankActor, buffID int, nowMS int64) {
	if a.Finished() || target == nil || !target.Alive {
		return
	}
	_, _ = target.ApplyBuff(a, arena.BuffSpec{
		TemplateID:  buffID,
		SourceID:    actor.ID,
		DurationMS:  10000,
		HasDuration: true,
		Refresh:     true,
	}, nowMS)
	if target.HasBuff(buffID, nowMS) && target.BuffSource(buffID) == actor.ID {
		ver := target.BuffVersion(buffID)
		targetGen := target.Generation
		actorGen := actor.Generation
		scheduleBioPoisonTick(a, actor, target.ID, targetGen, buffID, ver, actorGen, 10, nowMS+1000)
	}
}

func scheduleBioPoisonTick(a *arena.Arena, actor *arena.TankActor, targetID, targetGen, buffID, version, actorGen, remaining int, dueMS int64) {
	a.Queue(dueMS, func(ar *arena.Arena, nowMS int64) {
		if ar.Finished() {
			return
		}
		target, ok := ar.Actor(targetID)
		if !ok || !target.Alive || target.Generation != targetGen ||
			target.BuffVersion(buffID) != version || target.BuffSource(buffID) != actor.ID {
			return
		}
		if !target.HasBuff(buffID, nowMS) && remaining != 1 {
			return
		}
		raw := ch69DecMul(target.MaxHP, pycompat.MustDecimal("0.05"))
		_, _ = actor.Damage(ar, target, raw, arena.DamageOptions{
			School:           combatmath.SchoolTrue,
			Periodic:         true,
			SourceGeneration: actorGen,
			HasSourceGen:     true,
		}, nowMS)
		if remaining > 1 && !ar.Finished() {
			scheduleBioPoisonTick(ar, actor, targetID, targetGen, buffID, version, actorGen, remaining-1, nowMS+1000)
		}
	})
}

// BioMelee executes a biological NPC melee attack (with optional AoE and poison).
func BioMelee(a *arena.Arena, actor, target *arena.TankActor, nowMS int64) {
	skill := actor.BasicSkillID
	posF := actor.PositionAt(nowMS)
	pos := ch69RoundPt(posF)
	ch69EmitSkillEvent(a, skill, pos, pos, 0, actor.ID, 0)
	area := skill == 1000103 || skill == 1000117 || skill == 1000133
	radius := ch69FireRange(actor)
	if area {
		radius = 144
	}
	victims := ch69AreaTargets(a, actor, posF, radius, nowMS, 0)
	if !area {
		var single []*arena.TankActor
		for _, v := range victims {
			if v == target {
				single = append(single, v)
				break
			}
		}
		victims = single
	}
	atk := actor.CombatStat(a, "iAttack", nowMS)
	for _, v := range victims {
		_, _ = actor.Damage(a, v, atk, arena.DamageOptions{
			School: combatmath.SchoolPhysical,
			Basic:  true,
		}, nowMS)
		if a.Finished() {
			return
		}
		if skill == 1000088 || skill == 1000128 {
			BioPoison(a, actor, v, 10000882, nowMS)
		}
		if skill == 1000123 {
			BioPoison(a, actor, v, 10001062, nowMS)
		}
	}
}

// BioOnHit handles bio projectile hits (poison on 1000106/125/131, else 200px splash, plus 1020022 buff).
func BioOnHit(a *arena.Arena, actor *arena.TankActor, proj *arena.FlightProjectile, target *arena.TankActor, nowMS int64) {
	if a.Finished() || proj == nil || target == nil {
		return
	}
	tpl := proj.SkillTemplate
	if tpl == 1000106 || tpl == 1000125 || tpl == 1000131 {
		BioPoison(a, actor, target, 10001062, nowMS)
		return
	}
	pos := target.PositionAt(nowMS)
	for _, other := range ch69AreaTargets(a, actor, pos, 200, nowMS, target.ID) {
		if !actor.ProjectileBlockedInArena(a, other, true, nowMS) {
			_, _ = actor.Damage(a, other, proj.Raw, arena.DamageOptions{
				School:           combatmath.SchoolPhysical,
				Basic:            true,
				SourceGeneration: proj.SourceGeneration,
				HasSourceGen:     true,
			}, nowMS)
			if a.Finished() {
				return
			}
		}
	}
	if tpl == 1020022 {
		for _, other := range ch69AreaTargets(a, actor, pos, 300, nowMS, 0) {
			_, _ = other.ApplyBuff(a, arena.BuffSpec{
				TemplateID: 10200211,
				SourceID:   actor.ID,
			}, nowMS)
		}
	}
}

// SchedulePlagueTick queues the 500ms plague aura tick on 3130313 / 3140314.
func SchedulePlagueTick(a *arena.Arena, actor *arena.TankActor, gen int, dueMS int64) {
	a.Queue(dueMS, func(ar *arena.Arena, nowMS int64) {
		if ar.Finished() || !actor.Alive || actor.Generation != gen || !actor.HasBuff(BioPlagueBuffID, nowMS) {
			return
		}
		raw := ch69DecMul(actor.CombatStat(ar, "iAttack", nowMS), pycompat.MustDecimal("0.5"))
		for _, t := range ch69AreaTargets(ar, actor, actor.PositionAt(nowMS), 168, nowMS, 0) {
			_, _ = actor.Damage(ar, t, raw, arena.DamageOptions{
				School:   combatmath.SchoolPhysical,
				Periodic: true,
			}, nowMS)
			if ar.Finished() {
				return
			}
		}
		SchedulePlagueTick(ar, actor, gen, nowMS+500)
	})
}

// =============================================================================
// 7. PvE Final Attacks — Chain Lightning & Spider Explode (pve_final_attacks.py)
// =============================================================================

// ChainLightningContext tracks bounce hits across a single chain cast.
type ChainLightningContext struct {
	Hits       []arena.ActorGenKey
	Generation int
}

func ch69FinalVisible(a *arena.Arena, actor, target *arena.TankActor, nowMS int64) bool {
	if target == nil || !target.Alive {
		return false
	}
	for _, scout := range a.ActorsInOrder() {
		if scout.Alive && scout.Camp == actor.Camp && ch69Observable(a, scout, target, nowMS, 600) {
			return true
		}
	}
	return false
}

// FinalChain launches an initial or bounced chain-lightning projectile (1000120 / 1001120).
func FinalChain(a *arena.Arena, actor *arena.TankActor, start geometry.Point, target *arena.TankActor, ctx *ChainLightningContext, nowMS int64) *arena.FlightProjectile {
	if target == nil || !target.Alive || !ch69FinalVisible(a, actor, target, nowMS) {
		return nil
	}
	initial := ctx == nil
	if ctx == nil {
		ctx = &ChainLightningContext{Generation: actor.Generation}
	}
	radius := 312.0
	skill := 1001120
	if initial {
		radius = 450.0
		skill = 1000120
	}
	found := false
	for _, t := range ch69AreaTargets(a, actor, start, radius, nowMS, 0) {
		if t == target {
			found = true
			break
		}
	}
	if !found {
		return nil
	}
	raw := ch69DecMul(target.MaxHP, pycompat.MustDecimal("0.25"))
	return actor.Shoot(a, target.PositionAt(nowMS), arena.ShootOptions{
		SkillTemplate: skill,
		School:        combatmath.SchoolEnergy,
		Basic:         true,
		Raw:           raw,
		Target:        target,
		Context:       ctx,
	}, nowMS)
}

// FinalBounce handles a chain-lightning hit and bounces up to 5 distinct (ID, Generation) targets.
func FinalBounce(a *arena.Arena, actor *arena.TankActor, proj *arena.FlightProjectile, target *arena.TankActor, nowMS int64) *arena.FlightProjectile {
	if proj == nil || proj.Reflected {
		return nil
	}
	ctx, ok := proj.Context.(*ChainLightningContext)
	if !ok || ctx == nil || ctx.Generation != actor.Generation {
		return nil
	}
	key := arena.ActorGenKey{ID: target.ID, Generation: target.Generation}
	ctx.Hits = append(ctx.Hits, key)
	if len(ctx.Hits) >= 5 || a.Finished() {
		return nil
	}
	pos := target.PositionAt(nowMS)
	var nextTarget *arena.TankActor
	bestDist := math.Inf(1)
	for _, t := range ch69AreaTargets(a, actor, pos, 312, nowMS, 0) {
		tk := arena.ActorGenKey{ID: t.ID, Generation: t.Generation}
		hit := false
		for _, h := range ctx.Hits {
			if h == tk {
				hit = true
				break
			}
		}
		if hit || !ch69FinalVisible(a, actor, t, nowMS) {
			continue
		}
		d := ch69Dist(pos, t.PositionAt(nowMS))
		if nextTarget == nil || d < bestDist || (d == bestDist && t.ID < nextTarget.ID) {
			nextTarget = t
			bestDist = d
		}
	}
	if nextTarget == nil {
		return nil
	}
	return FinalChain(a, actor, pos, nextTarget, ctx, nowMS)
}

// SpiderExplode detonates a spider NPC (1000122) for 100 + iAttack true damage in 144px and kills self.
func SpiderExplode(a *arena.Arena, actor *arena.TankActor, exploded *bool, nowMS int64) bool {
	if exploded != nil && *exploded {
		return false
	}
	if exploded != nil {
		*exploded = true
	}
	posF := actor.PositionAt(nowMS)
	pos := ch69RoundPt(posF)
	ch69EmitSkillEvent(a, 1000122, pos, pos, 0, actor.ID, 0)
	raw := ch69DecAdd(pycompat.MustDecimal("100"), actor.CombatStat(a, "iAttack", nowMS))
	for _, t := range ch69AreaTargets(a, actor, posF, 144, nowMS, 0) {
		_, _ = actor.Damage(a, t, raw, arena.DamageOptions{
			School: combatmath.SchoolTrue,
			Basic:  true,
		}, nowMS)
	}
	if actor.Alive {
		actor.CommitHP(a, pycompat.MustDecimal("0"), actor, false, nowMS)
	}
	return true
}

// =============================================================================
// 8. PvE Tactics — Mobile & Extended Mob AI (pve_tactics.py)
// =============================================================================

const (
	TacticsPerceptionMS = int64(200)
	TacticsPlanMS       = int64(800)
	TacticsMemoryMS     = int64(1800)
	TacticsNoticeRange  = 600.0
)

// TacticsScriptedTemplates lists chapter-owned traps, escorts, and bespoke boss templates.
var TacticsScriptedTemplates = map[int]bool{
	255: true, 261: true, 263: true, 264: true, 265: true, 266: true,
	409: true, 414: true, 415: true, 416: true, 440: true, 612: true, 613: true,
	1409: true, 1414: true, 1416: true, 1440: true, 353: true, 342: true,
	1350: true, 1351: true, 1353: true, 1354: true, 2612: true, 2613: true, 2673: true, 2676: true,
	517: true, 518: true, 519: true, 520: true, 522: true, 524: true, 525: true, 526: true, 527: true,
	567: true, 578: true, 717: true, 718: true, 719: true, 720: true, 721: true,
	3110112: true, 3110113: true, 3110310: true, 3110312: true,
	3130108: true, 3130210: true, 3130211: true, 3140212: true, 3160203: true,
	3150209: true, 3150210: true, 3160111: true, 3160112: true, 3160113: true, 3160115: true, 3160116: true, 3160211: true,
}

// TacticsSpecialWeapons lists special/suicide/no-op skills excluded from generic tactics.
var TacticsSpecialWeapons = map[int]bool{
	0: true, 1000034: true, 1000062: true, 1000122: true,
	1000054: true, 1000055: true, 1000057: true, 1000060: true, 1000061: true, 1000134: true, 50332: true,
}

// TacticsLobWeapons lists lob weapons that ignore water in V1 (non-upgraded) tactics.
var TacticsLobWeapons = map[int]bool{
	1000010: true, 1000017: true, 1000037: true, 1000065: true, 1000069: true,
}

// IsTacticsEnabled reports whether PvE tactics V1 are active.
func IsTacticsEnabled(profile *PvELocalProfile) bool {
	return profile != nil && profile.Frozen && profile.PvETacticsVersion == 1
}

// IsTacticsUpgraded reports whether M44 mob tactics apply (never Chapter 1).
func IsTacticsUpgraded(mapID int, profile *PvELocalProfile) bool {
	if profile == nil || !profile.Frozen || profile.PvEMobTacticsVersion != 1 || profile.MapID != mapID {
		return false
	}
	ch := ChapterForMap(mapID)
	return ch >= 2
}

// ChooseGoalOptions configures ChooseGoal / ChooseAirGoal.
type ChooseGoalOptions struct {
	FireRange      float64
	HasFireRange   bool
	PreferredRange float64
	HasPreferred   bool
	Strafe         bool
	StrafeSide     int // 0 = auto from actor.ID%2, >0 = +1, <0 = -1
	Upgraded       bool
}

func ch69TacticsLine(a *arena.Arena, actor *arena.TankActor, start, end geometry.Point, nowMS int64, upgraded bool) bool {
	if upgraded {
		return ch69WeaponLine(a, start, end, nowMS)
	}
	return ch69WallFree(a, start, end) && (TacticsLobWeapons[actor.BasicSkillID] || ch69WaterFree(a, start, end, nowMS))
}

func ch69LessPoint(a, b geometry.IntPoint) bool {
	if a.X != b.X {
		return a.X < b.X
	}
	return a.Y < b.Y
}

// ChooseGoal computes a bounded legal ground goal from up to 16 local candidates.
func ChooseGoal(a *arena.Arena, actor *arena.TankActor, targetPos geometry.Point, nowMS int64, opts ChooseGoalOptions) geometry.IntPoint {
	posF := actor.PositionAt(nowMS)
	pos := ch69RoundPt(posF)
	radius := ch69FireRange(actor)
	if opts.HasFireRange {
		radius = opts.FireRange
	}
	melee := radius <= 180
	ideal := math.Min(360, math.Max(144, radius*0.66))
	if melee {
		ideal = math.Max(48, radius*0.65)
	}
	if opts.HasPreferred {
		ideal = math.Max(24, math.Min(radius, opts.PreferredRange))
	}
	distance := ch69Dist(posF, targetPos)
	water := a.WaterWallRects(nowMS)

	var friends []geometry.Point
	for _, f := range a.ActorsInOrder() {
		if f == actor || !f.Alive || f.Camp != actor.Camp || f.IsMapObject {
			continue
		}
		fp := f.PositionAt(nowMS)
		if ch69Dist(posF, fp) < 240 {
			friends = append(friends, fp)
		}
	}
	sort.SliceStable(friends, func(i, j int) bool {
		return ch69Dist(posF, friends[i]) < ch69Dist(posF, friends[j])
	})
	if len(friends) > 8 {
		friends = friends[:8]
	}

	dx := targetPos.X - posF.X
	dy := targetPos.Y - posF.Y
	length := math.Max(1, math.Hypot(dx, dy))
	side := 1.0
	if opts.StrafeSide == 0 {
		if actor.ID%2 == 0 {
			side = -1
		}
	} else if opts.StrafeSide < 0 {
		side = -1
	}

	choices := []geometry.IntPoint{pos}
	for _, step := range [2]int{48, 96} {
		for _, dir := range ch69Directions {
			pt := geometry.IntPoint{
				X: int(pycompat.Round(posF.X + float64(dir.X*step))),
				Y: int(pycompat.Round(posF.Y + float64(dir.Y*step))),
			}
			if a.Map == nil || a.Map.WalkEnd(posF, geometry.Point{X: float64(pt.X), Y: float64(pt.Y)}, water) == pt {
				choices = append(choices, pt)
			}
		}
	}

	score := func(pt geometry.IntPoint) float64 {
		ptF := geometry.Point{X: float64(pt.X), Y: float64(pt.Y)}
		gap := ch69Dist(ptF, targetPos)
		spacing := math.Abs(gap - ideal)
		if melee && gap <= radius {
			spacing *= 0.35
		}
		obstruction := 0.0
		if !ch69TacticsLine(a, actor, ptF, targetPos, nowMS, opts.Upgraded) {
			obstruction = 300
		}
		crowd := 0.0
		for _, fp := range friends {
			if d := 84 - ch69Dist(ptF, fp); d > 0 {
				crowd += d * 2
			}
		}
		travel := ch69Dist(posF, ptF) * 0.07
		lateral := ((ptF.Y-posF.Y)*dx - (ptF.X-posF.X)*dy) / length
		orbit := 0.0
		if opts.Strafe && !melee && distance <= radius {
			orbit = -math.Min(24, math.Max(0, side*lateral)*0.35)
		}
		return spacing + obstruction + crowd + travel + orbit
	}

	pickBest := func(pts []geometry.IntPoint, fn func(geometry.IntPoint) float64) geometry.IntPoint {
		best := pts[0]
		bestS := fn(best)
		bestD := ch69DistInt(pos, best)
		for _, pt := range pts[1:] {
			s := fn(pt)
			d := ch69DistInt(pos, pt)
			if s < bestS || (s == bestS && (d < bestD || (d == bestD && ch69LessPoint(pt, best)))) {
				best = pt
				bestS = s
				bestD = d
			}
		}
		return best
	}

	current := score(pos)
	goal := pickBest(choices, score)
	if !ch69TacticsLine(a, actor, posF, targetPos, nowMS, opts.Upgraded) {
		var clear []geometry.IntPoint
		for _, pt := range choices {
			if ch69TacticsLine(a, actor, geometry.Point{X: float64(pt.X), Y: float64(pt.Y)}, targetPos, nowMS, opts.Upgraded) {
				clear = append(clear, pt)
			}
		}
		if len(clear) > 0 {
			return pickBest(clear, score)
		}
		limit := math.Min(TacticsNoticeRange-24, math.Max(radius*1.15, distance+24))
		var probes []geometry.IntPoint
		for _, pt := range choices {
			if pt != pos && ch69Dist(geometry.Point{X: float64(pt.X), Y: float64(pt.Y)}, targetPos) <= limit {
				probes = append(probes, pt)
			}
		}
		if len(probes) > 0 {
			return pickBest(probes, func(pt geometry.IntPoint) float64 {
				ptF := geometry.Point{X: float64(pt.X), Y: float64(pt.Y)}
				lateral := ((ptF.Y-posF.Y)*dx - (ptF.X-posF.X)*dy) / length
				crowd := 0.0
				for _, fp := range friends {
					if d := 84 - ch69Dist(ptF, fp); d > 0 {
						crowd += d * 2
					}
				}
				bonus := 0.0
				if side*lateral > 0 {
					bonus = 16
				}
				return math.Abs(ch69Dist(ptF, targetPos)-ideal)*0.2 + crowd - math.Abs(lateral) - bonus
			})
		}
	}
	if score(goal) < current-2 {
		return goal
	}
	if distance > radius*0.9 {
		return ch69RoundPt(targetPos)
	}
	return pos
}

// ChooseAirGoal computes a bounded legal air goal from up to 16 local candidates.
func ChooseAirGoal(a *arena.Arena, actor *arena.TankActor, targetPos geometry.Point, nowMS int64, opts ChooseGoalOptions) geometry.IntPoint {
	posF := actor.PositionAt(nowMS)
	pos := ch69RoundPt(posF)
	radius := ch69FireRange(actor)
	ideal := math.Min(360, math.Max(144, radius*0.66))
	if opts.HasPreferred {
		ideal = math.Max(24, math.Min(radius, opts.PreferredRange))
	}
	distance := ch69Dist(posF, targetPos)

	var friends []geometry.Point
	for _, f := range a.ActorsInOrder() {
		if f == actor || !f.Alive || f.Camp != actor.Camp || f.IsMapObject {
			continue
		}
		fp := f.PositionAt(nowMS)
		if ch69Dist(posF, fp) < 240 {
			friends = append(friends, fp)
		}
	}
	sort.SliceStable(friends, func(i, j int) bool {
		return ch69Dist(posF, friends[i]) < ch69Dist(posF, friends[j])
	})
	if len(friends) > 8 {
		friends = friends[:8]
	}

	dx := targetPos.X - posF.X
	dy := targetPos.Y - posF.Y
	length := math.Max(1, math.Hypot(dx, dy))
	side := 1.0
	if opts.StrafeSide == 0 {
		if actor.ID%2 == 0 {
			side = -1
		}
	} else if opts.StrafeSide < 0 {
		side = -1
	}

	choices := []geometry.IntPoint{pos}
	for _, step := range [2]int{48, 96} {
		for _, dir := range ch69Directions {
			pt := geometry.IntPoint{
				X: int(pycompat.Round(posF.X + float64(dir.X*step))),
				Y: int(pycompat.Round(posF.Y + float64(dir.Y*step))),
			}
			ptF := geometry.Point{X: float64(pt.X), Y: float64(pt.Y)}
			if a.Map == nil || (a.Map.ClampTankPosition(ptF) == pt && a.Map.InPlayableRegion(ptF)) {
				choices = append(choices, pt)
			}
		}
	}

	score := func(pt geometry.IntPoint) float64 {
		ptF := geometry.Point{X: float64(pt.X), Y: float64(pt.Y)}
		spacing := math.Abs(ch69Dist(ptF, targetPos) - ideal)
		crowd := 0.0
		for _, fp := range friends {
			if d := 84 - ch69Dist(ptF, fp); d > 0 {
				crowd += d * 2
			}
		}
		lateral := ((ptF.Y-posF.Y)*dx - (ptF.X-posF.X)*dy) / length
		orbit := 0.0
		if opts.Strafe && distance <= radius {
			orbit = -math.Min(24, math.Max(0, side*lateral)*0.35)
		}
		return spacing + crowd + ch69Dist(posF, ptF)*0.07 + orbit
	}

	var clear []geometry.IntPoint
	for _, pt := range choices {
		if ch69WeaponLine(a, geometry.Point{X: float64(pt.X), Y: float64(pt.Y)}, targetPos, nowMS) {
			clear = append(clear, pt)
		}
	}
	if len(clear) > 0 {
		best := clear[0]
		bestS := score(best)
		bestD := ch69DistInt(pos, best)
		for _, pt := range clear[1:] {
			s := score(pt)
			d := ch69DistInt(pos, pt)
			if s < bestS || (s == bestS && (d < bestD || (d == bestD && ch69LessPoint(pt, best)))) {
				best = pt
				bestS = s
				bestD = d
			}
		}
		if !ch69WeaponLine(a, posF, targetPos, nowMS) || bestS < score(pos)-2 {
			return best
		}
	} else if len(choices) > 1 {
		limit := math.Max(TacticsNoticeRange-24, distance+24)
		var probes []geometry.IntPoint
		for _, pt := range choices {
			if pt != pos && ch69Dist(geometry.Point{X: float64(pt.X), Y: float64(pt.Y)}, targetPos) <= limit {
				probes = append(probes, pt)
			}
		}
		if len(probes) > 0 {
			probeScore := func(pt geometry.IntPoint) float64 {
				ptF := geometry.Point{X: float64(pt.X), Y: float64(pt.Y)}
				lateral := ((ptF.Y-posF.Y)*dx - (ptF.X-posF.X)*dy) / length
				bonus := 0.0
				if side*lateral > 0 {
					bonus = 16
				}
				return score(pt)*0.2 - math.Abs(lateral) - bonus
			}
			best := probes[0]
			bestS := probeScore(best)
			for _, pt := range probes[1:] {
				s := probeScore(pt)
				if s < bestS || (s == bestS && ch69LessPoint(pt, best)) {
					best = pt
					bestS = s
				}
			}
			return best
		}
	}
	if distance > radius*0.9 {
		if a.Map != nil {
			return a.Map.ClampTankPosition(targetPos)
		}
		return ch69RoundPt(targetPos)
	}
	return pos
}

// =============================================================================
// 9. PvE Local Late — Map 31202 Forklift & Map 31403 Fortifications (pve_local_late.py)
// =============================================================================

const (
	ForkliftMap           = 31202
	ForkliftTemplate      = 3120209
	ForkliftCaptureRadius = 144.0
	ForkliftCaptureMS     = int64(1000)
	ForkliftClearRadius   = 180.0
	ForkliftClearMS       = int64(1500)
	FortHoldMS            = int64(1000)
)

var (
	ForkliftGateIDs       = [5]int{29950, 29951, 29952, 29953, 29954}
	ForkliftGatePositions = [5]geometry.IntPoint{
		{X: 2818, Y: 795},
		{X: 2818, Y: 867},
		{X: 2818, Y: 939},
		{X: 2818, Y: 1011},
		{X: 2818, Y: 1083},
	}
	ForkliftGoal = geometry.IntPoint{X: 2700, Y: 939}
	ForkliftExit = geometry.Rect{Left: 2870, Top: 800, Right: 2870 + 70, Bottom: 800 + 310}

	FortRows = [3]struct {
		Y         int
		Templates [2]int
	}{
		{Y: 1665, Templates: [2]int{3140311, 3140312}},
		{Y: 1230, Templates: [2]int{3140313, 3140308}},
		{Y: 735, Templates: [2]int{3140312, 3140311}},
	}
	FortNames = map[int]string{
		3140311: "Pháo đài laser",
		3140312: "Tank quân phản kháng",
		3140313: "Bác sĩ chiến trường",
		3140308: "Mira",
	}
)

// LocalForkliftState tracks the Map 31202 forklift capture -> drive -> clear -> exit flow.
type LocalForkliftState struct {
	Phase        string
	VehicleID    int
	HasSpawn     bool
	Spawn        geometry.IntPoint
	GateIDs      []uint32
	NextTickAt   arena.Deadline
	CaptureOwner int
	CaptureGen   int
	CaptureBegin arena.Deadline
	CaptureEnd   arena.Deadline
	ClearOwner   int
	ClearGen     int
	ClearBegin   arena.Deadline
	ClearEnd     arena.Deadline
}

// RegisterDeadlines registers all LocalForkliftState deadlines.
func (s *LocalForkliftState) RegisterDeadlines(reg *arena.DeadlineRegistry) {
	if s == nil || reg == nil {
		return
	}
	reg.Register(&s.NextTickAt, &s.CaptureBegin, &s.CaptureEnd, &s.ClearBegin, &s.ClearEnd)
}

// FortChoice records one player-selected allied fortification unit on Map 31403.
type FortChoice struct {
	Side     int
	Template int
	ActorID  int
}

// LocalFortificationsState tracks the Map 31403 3-row allied support selection.
type LocalFortificationsState struct {
	Choices      map[int]FortChoice
	Noticed      map[int]bool
	PendingRow   int
	PendingSide  int
	PendingOwner int
	PendingGen   int
	PendingBegin arena.Deadline
	PendingEnd   arena.Deadline
}

// RegisterDeadlines registers all LocalFortificationsState deadlines.
func (s *LocalFortificationsState) RegisterDeadlines(reg *arena.DeadlineRegistry) {
	if s == nil || reg == nil {
		return
	}
	reg.Register(&s.PendingBegin, &s.PendingEnd)
}

func ch69LocalPlayers(a *arena.Arena, nowMS int64) []*arena.TankActor {
	var out []*arena.TankActor
	for _, t := range a.ActorsInOrder() {
		if t.Camp == 1 && t.NPCTemplateID == 0 && t.InRoom && t.Alive && !t.InStasis(nowMS) {
			out = append(out, t)
		}
	}
	return out
}

func ch69CanHold(a *arena.Arena, actor *arena.TankActor, center geometry.Point, radius float64, nowMS int64) bool {
	if !actor.Alive || !actor.InRoom || actor.InStasis(nowMS) ||
		actor.Blocked(a, "move", nowMS) || actor.Blocked(a, "attack", nowMS) {
		return false
	}
	pos := actor.PositionAt(nowMS)
	return ch69Dist(pos, center) <= radius && ch69WeaponLine(a, pos, center, nowMS)
}

func ch69FreePosition(a *arena.Arena, center geometry.IntPoint, nowMS int64, ignoreID int) (geometry.IntPoint, bool) {
	if a.Map == nil {
		return center, true
	}
	var occupied []geometry.Point
	for _, t := range a.ActorsInOrder() {
		if t.ID == ignoreID || !t.Alive || !t.InRoom || t.IsMapObject || t.InStasis(nowMS) {
			continue
		}
		occupied = append(occupied, t.PositionAt(nowMS))
	}
	type cand struct {
		d2, dx, dy int
	}
	var cands []cand
	for dx := -144; dx <= 144; dx += 24 {
		for dy := -144; dy <= 144; dy += 24 {
			if dx*dx+dy*dy <= 144*144 {
				cands = append(cands, cand{d2: dx*dx + dy*dy, dx: dx, dy: dy})
			}
		}
	}
	sort.SliceStable(cands, func(i, j int) bool {
		if cands[i].d2 != cands[j].d2 {
			return cands[i].d2 < cands[j].d2
		}
		if cands[i].dx != cands[j].dx {
			return cands[i].dx < cands[j].dx
		}
		return cands[i].dy < cands[j].dy
	})
	water := a.WaterWallRects(nowMS)
	for _, c := range cands {
		pt := geometry.IntPoint{X: center.X + c.dx, Y: center.Y + c.dy}
		ptF := geometry.Point{X: float64(pt.X), Y: float64(pt.Y)}
		if a.Map.ClampTankPositionInt(pt) != pt || !a.Map.CanWalkTo(ptF) {
			continue
		}
		if _, hit := a.Map.WallContact(ptF, ptF, 35.999, nil, false); hit {
			continue
		}
		if _, hit := geometry.RectContact(ptF, ptF, water, 35.999); hit {
			continue
		}
		tooClose := false
		for _, o := range occupied {
			if ch69Dist(ptF, o) < 72 {
				tooClose = true
				break
			}
		}
		if tooClose {
			continue
		}
		for _, d := range [4]geometry.IntPoint{{X: 24, Y: 0}, {X: -24, Y: 0}, {X: 0, Y: 24}, {X: 0, Y: -24}} {
			next := geometry.IntPoint{X: pt.X + d.X, Y: pt.Y + d.Y}
			if a.Map.WalkEnd(ptF, geometry.Point{X: float64(next.X), Y: float64(next.Y)}, water) == next {
				return pt, true
			}
		}
	}
	return geometry.IntPoint{}, false
}

// InstallForkliftExit installs the 5 sandbag exit gates on Map 31202.
func InstallForkliftExit(a *arena.Arena, st *LocalForkliftState) {
	if a == nil || st == nil {
		return
	}
	st.GateIDs = st.GateIDs[:0]
	for _, pos := range ForkliftGatePositions {
		id := a.AddObject(2008, 2, 0, pos)
		st.GateIDs = append(st.GateIDs, id)
	}
}

// OnForkliftBossDefeated transitions Map 31202 from boss to capture when 3120209 dies.
func OnForkliftBossDefeated(a *arena.Arena, st *LocalForkliftState, boss *arena.TankActor, spawnVehicle func(pos geometry.IntPoint, nowMS int64) int, nowMS int64) bool {
	if st == nil || st.Phase != "boss" {
		return false
	}
	st.Phase = "capture"
	st.HasSpawn = true
	st.Spawn = ch69RoundPt(boss.PositionAt(nowMS))
	st.NextTickAt.Set(nowMS)
	a.EmitPacket(encodeNoticePacket("Đã hạ Xe Cẩu Điên. Đến gần xe nâng và giữ vị trí 1 giây để chiếm xe; sau đó đi cùng xe tới lối ra phía đông."))
	if spawnVehicle != nil && st.VehicleID == 0 && st.NextTickAt.Due(nowMS) {
		st.NextTickAt.Set(nowMS + 250)
		if pos, ok := ch69FreePosition(a, st.Spawn, nowMS, 0); ok {
			st.VehicleID = spawnVehicle(pos, nowMS)
		}
	}
	return true
}

// TickForklift advances Map 31202's forklift escort/capture/clear/exit state machine.
func TickForklift(
	a *arena.Arena,
	st *LocalForkliftState,
	spawnVehicle func(pos geometry.IntPoint, nowMS int64) int,
	moveVehicle func(vehicle *arena.TankActor, goal geometry.IntPoint, nowMS int64),
	onWin func(nowMS int64),
	nowMS int64,
) {
	if a.Finished() || st == nil || st.Phase == "boss" {
		return
	}
	if st.VehicleID == 0 && st.HasSpawn && st.NextTickAt.Due(nowMS) && spawnVehicle != nil {
		st.NextTickAt.Set(nowMS + 250)
		if pos, ok := ch69FreePosition(a, st.Spawn, nowMS, 0); ok {
			st.VehicleID = spawnVehicle(pos, nowMS)
		}
	}
	vehicle, ok := a.Actor(st.VehicleID)
	if !ok {
		return
	}
	players := ch69LocalPlayers(a, nowMS)
	switch st.Phase {
	case "capture":
		var owner *arena.TankActor
		vPos := vehicle.PositionAt(nowMS)
		for _, p := range players {
			if ch69CanHold(a, p, vPos, ForkliftCaptureRadius, nowMS) {
				owner = p
				break
			}
		}
		if owner == nil {
			st.CaptureOwner = 0
			st.CaptureBegin.Clear()
			st.CaptureEnd.Clear()
			return
		}
		if st.CaptureOwner != owner.ID || st.CaptureGen != owner.Generation {
			st.CaptureOwner = owner.ID
			st.CaptureGen = owner.Generation
			st.CaptureBegin.Set(nowMS)
			st.CaptureEnd.Set(nowMS + ForkliftCaptureMS)
			return
		}
		if st.CaptureEnd.Due(nowMS) {
			st.Phase = "driving"
			st.CaptureOwner = 0
			st.CaptureBegin.Clear()
			st.CaptureEnd.Clear()
			a.EmitPacket(encodeNoticePacket("Đã chiếm xe nâng. Theo xe đến lối ra phía đông; ở gần xe khi xe dọn chướng ngại."))
		}
	case "exit":
		for _, p := range players {
			if ch69InsideRect(p.PositionAt(nowMS), ForkliftExit) {
				if onWin != nil {
					onWin(nowMS)
				}
				return
			}
		}
	default: // "driving" or "clearing"
		vPos := vehicle.PositionAt(nowMS)
		var guide *arena.TankActor
		bestDist := math.Inf(1)
		for _, p := range players {
			d := ch69Dist(p.PositionAt(nowMS), vPos)
			if guide == nil || d < bestDist || (d == bestDist && p.ID < guide.ID) {
				guide = p
				bestDist = d
			}
		}
		if guide == nil || bestDist > 600 || vehicle.Blocked(a, "move", nowMS) {
			st.ClearOwner = 0
			st.ClearBegin.Clear()
			st.ClearEnd.Clear()
			st.Phase = "driving"
			if vehicle.Motion == nil || !vehicle.Motion.End.Active || nowMS >= vehicle.Motion.End.AtMS {
				vehicle.StopPosition(a, nowMS, true)
			}
			return
		}
		goalF := geometry.Point{X: float64(ForkliftGoal.X), Y: float64(ForkliftGoal.Y)}
		if ch69Dist(vPos, goalF) > 36 {
			st.ClearOwner = 0
			st.ClearBegin.Clear()
			st.ClearEnd.Clear()
			st.Phase = "driving"
			if moveVehicle != nil {
				moveVehicle(vehicle, ForkliftGoal, nowMS)
			}
			return
		}
		if vehicle.Motion == nil || !vehicle.Motion.End.Active || nowMS >= vehicle.Motion.End.AtMS {
			vehicle.StopPosition(a, nowMS, true)
		}
		var owner *arena.TankActor
		for _, p := range players {
			if ch69CanHold(a, p, vPos, ForkliftClearRadius, nowMS) {
				owner = p
				break
			}
		}
		if owner == nil {
			st.ClearOwner = 0
			st.ClearBegin.Clear()
			st.ClearEnd.Clear()
			st.Phase = "driving"
			return
		}
		if st.Phase != "clearing" {
			a.EmitPacket(encodeNoticePacket("Xe nâng đang dọn chướng ngại: giữ gần xe trong 1,5 giây."))
			st.Phase = "clearing"
		}
		if st.ClearOwner != owner.ID || st.ClearGen != owner.Generation {
			st.ClearOwner = owner.ID
			st.ClearGen = owner.Generation
			st.ClearBegin.Set(nowMS)
			st.ClearEnd.Set(nowMS + ForkliftClearMS)
			return
		}
		if st.ClearEnd.Due(nowMS) {
			st.Phase = "exit"
			st.ClearOwner = 0
			st.ClearBegin.Clear()
			st.ClearEnd.Clear()
			for _, gid := range st.GateIDs {
				a.RemoveObject(gid, true)
			}
			a.EmitPacket(encodeNoticePacket("Lối ra đã thông! Đi qua cửa phía đông để hoàn thành phụ bản."))
		}
	}
}

func ch69FortFront(pos geometry.Point, rowY, side int) bool {
	left, right := 480.0, 550.0
	if side != 0 {
		left, right = 950.0, 1020.0
	}
	return pos.X >= left && pos.X <= right && math.Abs(pos.Y-float64(rowY)) <= 64
}

// TickFortifications advances Map 31403's 3-row allied support choice mechanic.
func TickFortifications(
	a *arena.Arena,
	st *LocalFortificationsState,
	spawnSupport func(rowIdx, template int, pos geometry.IntPoint, nowMS int64) int,
	nowMS int64,
) {
	if a.Finished() || st == nil {
		return
	}
	if st.Choices == nil {
		st.Choices = make(map[int]FortChoice)
	}
	if st.Noticed == nil {
		st.Noticed = make(map[int]bool)
	}
	players := ch69LocalPlayers(a, nowMS)
	type cand struct {
		rowIdx  int
		ownerID int
		side    int
		owner   *arena.TankActor
	}
	var cands []cand
	for idx, row := range FortRows {
		if _, chosen := st.Choices[idx]; chosen {
			continue
		}
		if !st.Noticed[idx] {
			for _, p := range players {
				if math.Abs(p.PositionAt(nowMS).Y-float64(row.Y)) < 180 {
					st.Noticed[idx] = true
					a.EmitPacket(encodeNoticePacket(
						"Công sự " + pycompatIntStr(idx+1) + "/3: sát mép trái chọn " + FortNames[row.Templates[0]] +
							"; sát mép phải chọn " + FortNames[row.Templates[1]] + ". Giữ vị trí 1 giây; mỗi hàng chỉ chọn một bên.",
					))
					break
				}
			}
		}
		for _, p := range players {
			pPos := p.PositionAt(nowMS)
			for side := 0; side < 2; side++ {
				if ch69FortFront(pPos, row.Y, side) && ch69CanHold(a, p, pPos, 0, nowMS) {
					cands = append(cands, cand{rowIdx: idx, ownerID: p.ID, side: side, owner: p})
				}
			}
		}
	}
	if len(cands) == 0 {
		st.PendingOwner = 0
		st.PendingBegin.Clear()
		st.PendingEnd.Clear()
		return
	}
	sort.SliceStable(cands, func(i, j int) bool {
		if cands[i].rowIdx != cands[j].rowIdx {
			return cands[i].rowIdx < cands[j].rowIdx
		}
		if cands[i].ownerID != cands[j].ownerID {
			return cands[i].ownerID < cands[j].ownerID
		}
		return cands[i].side < cands[j].side
	})
	best := cands[0]
	if st.PendingOwner != best.ownerID || st.PendingGen != best.owner.Generation ||
		st.PendingRow != best.rowIdx || st.PendingSide != best.side {
		st.PendingRow = best.rowIdx
		st.PendingSide = best.side
		st.PendingOwner = best.ownerID
		st.PendingGen = best.owner.Generation
		st.PendingBegin.Set(nowMS)
		st.PendingEnd.Set(nowMS + FortHoldMS)
		return
	}
	if !st.PendingEnd.Due(nowMS) {
		return
	}
	row := FortRows[best.rowIdx]
	targetX := 600
	if best.side != 0 {
		targetX = 900
	}
	pos, ok := ch69FreePosition(a, geometry.IntPoint{X: targetX, Y: row.Y}, nowMS, 0)
	if !ok {
		return
	}
	tpl := row.Templates[best.side]
	actorID := 0
	if spawnSupport != nil {
		actorID = spawnSupport(best.rowIdx, tpl, pos, nowMS)
	}
	st.Choices[best.rowIdx] = FortChoice{Side: best.side, Template: tpl, ActorID: actorID}
	st.PendingOwner = 0
	st.PendingBegin.Clear()
	st.PendingEnd.Clear()
	a.EmitPacket(encodeNoticePacket("Công sự " + pycompatIntStr(best.rowIdx+1) + "/3 đã chọn " + FortNames[tpl] + ". Lựa chọn được giữ đến hết trận."))
}

// =============================================================================
// 10. Chapters 6-9 Unified Controller (pve_chapter6.py, pve_chapter7.py, pve_chapter8_9.py)
// =============================================================================

// Chapter6To9Bosses maps canonical map IDs in Chapters 6-9 to their primary boss template IDs.
var Chapter6To9Bosses = map[int]int{
	// Chapter 6
	602:   710,
	603:   715,
	30101: 3110108,
	30102: 3110211,
	30103: 3110312,
	// Chapter 7
	31201: 3120106,
	31202: 3120209,
	31203: 3120309,
	31302: 3130209,
	31303: 3130313,
	// Chapter 8-9
	31401: 3140111,
	31402: 3140209,
	31403: 3140314,
	31501: 3150109,
	31502: 3150208,
	31503: 3150314,
	31601: 3160111,
	31602: 3160211,
}

// Chapter6To9Stages defines stage counts for multi-stage Chapter 6 maps.
var Chapter6To9Stages = map[int]int{
	601: 5,
	602: 2,
	603: 5,
}

// Chapter6To9Lasers maps fixed laser turret templates to their directional fire offset.
var Chapter6To9Lasers = map[int]geometry.IntPoint{
	// Chapter 6
	719:     {X: -360, Y: 0},
	720:     {X: 360, Y: 0},
	721:     {X: 0, Y: -300},
	3110112: {X: 0, Y: 300},
	// Chapter 7
	3130210: {X: -360, Y: 0},
	3130211: {X: 360, Y: 0},
	// Chapter 8-9
	3150209: {X: -360, Y: 0},
	3150210: {X: 360, Y: 0},
}

// Chapter6To9Saws lists moving saw templates.
var Chapter6To9Saws = map[int]bool{
	3130108: true,
	3160112: true,
}

// Chapter6To9TeleportTraps lists Chapter 9 maze teleport trap emitter templates.
var Chapter6To9TeleportTraps = map[int]bool{
	3160113: true,
	3160115: true,
	3160116: true,
}

// Chapter6To9Decor lists decorative/immortal/non-objective templates across Chapters 6-9.
var Chapter6To9Decor = map[int]bool{
	// Chapter 6
	717: true, 718: true, 719: true, 720: true, 721: true, 3110112: true, 3110113: true,
	// Chapter 7
	3130210: true, 3130211: true, 3130108: true,
	// Chapter 8-9
	3150209: true, 3150210: true, 3160112: true, 3160113: true, 3160115: true, 3160116: true,
}

// Chapter6To9Crossings defines crossing endpoints for Chapter 6-7 maps.
var Chapter6To9Crossings = map[int][2]geometry.IntPoint{
	603:   {{X: 1188, Y: 2916}, {X: 996, Y: 2892}},
	31302: {{X: 348, Y: 324}, {X: 468, Y: 324}},
}

// Chapter6To9Escorts lists escort templates in Chapters 8-9.
var Chapter6To9Escorts = map[int]bool{
	3140212: true,
	3160203: true,
}

// Chapter6To9EscortKey identifies a (MapID, Point) escort endpoint.
type Chapter6To9EscortKey struct {
	MapID int
	Point int
}

// Chapter6To9EscortEnds maps (MapID, Point) to escort destination coordinates.
var Chapter6To9EscortEnds = map[Chapter6To9EscortKey]geometry.IntPoint{
	{31402, 901}: {X: 1898, Y: 1395},
	{31402, 902}: {X: 1088, Y: 505},
	{31602, 301}: {X: 1026, Y: 933},
}

// PvEScriptCmd represents one authored script action (kind, arg, ...).
type PvEScriptCmd struct {
	Kind int
	Arg  int
}

// PvESpawnRule represents one authored NPC spawn rule.
type PvESpawnRule struct {
	Index     int
	MapID     int
	Point     int
	Wave      int
	Delay     int
	Interval  int
	Repeat    int
	Camp      int
	Logic     int
	Position  geometry.IntPoint
	Templates []int
}

// PvEZoneDef represents an authored trigger zone rectangle and its scripts.
type PvEZoneDef struct {
	Fields  [5]int // [id, x, y, w, h]
	Scripts []PvEScriptCmd
}

// PvEWaveDef represents an authored wave script trigger.
type PvEWaveDef struct {
	Wave    int
	Scripts []PvEScriptCmd
}

// PvENPCObjectDef represents an authored destructible map object with optional scripts.
type PvENPCObjectDef struct {
	Instance int
	Scripts  []PvEScriptCmd
}

// Chapter6To9SpawnEvent represents a pending scheduled NPC spawn.
type Chapter6To9SpawnEvent struct {
	RuleIndex  int
	Template   int
	Remaining  int
	Loop       bool
	SpawnDueAt arena.Deadline
}

// Chapter6To9Callbacks provides optional integration hooks for map-specific spawns, navigation, and win/loss.
type Chapter6To9Callbacks struct {
	SpawnNPC         func(a *arena.Arena, rec PvESpawnRule, tpl int, pos geometry.IntPoint, camp int, loop bool, remaining int, unscored bool, nowMS int64) *arena.TankActor
	SpawnSpecialNPC  func(a *arena.Arena, point, tpl int, pos geometry.IntPoint, camp int, role string, bossOwnerID, bossOwnerGen int, nowMS int64) *arena.TankActor
	RemoveMapObjects func(a *arena.Arena, instance int, nowMS int64)
	MoveActorTo      func(a *arena.Arena, actor *arena.TankActor, goal geometry.IntPoint, air bool, nowMS int64)
	PatrolGoal       func(a *arena.Arena, actor *arena.TankActor, nowMS int64) geometry.IntPoint
	TickTeleportTrap func(a *arena.Arena, actor *arena.TankActor, nowMS int64)
	NearestWalkable  func(pt geometry.Point) (geometry.IntPoint, bool)
	OnWin            func(a *arena.Arena, damageTotal *apd.Decimal, nowMS int64)
}

// Chapter6To9Controller manages Chapter 6, 7, 8, and 9 PvE map execution.
type Chapter6To9Controller struct {
	MapID      int
	Chapter    int
	Profile    *PvELocalProfile
	Rules      []PvESpawnRule
	Zones      []PvEZoneDef
	Waves      []PvEWaveDef
	NPCObjects []PvENPCObjectDef
	Callbacks  Chapter6To9Callbacks

	Started         bool
	Stage           int
	DamageTotal     *apd.Decimal
	ActiveRules     map[int]bool
	StoppedRules    map[int]bool
	ZoneDone        map[int]bool
	Rescued         []int
	RuleKills       map[int]int
	BossKills       int
	CrossingLatched bool
	EscortDone      map[int]bool
	DeferredBoss    []int
	Spawns          []*Chapter6To9SpawnEvent

	Forklift       *LocalForkliftState
	Fortifications *LocalFortificationsState

	// Per-actor controller states indexed by actor ID
	DookuStates  map[int]*DookuState
	EyeCasts     map[int]*EyeBossCast
	BossV1States map[int]*BossTacticsV1State
	BossV2States map[int]*BossTacticsV2State
	TurretNextAt map[int]*arena.Deadline
	NoticeAt     map[int]*arena.Deadline
	Exploded     map[int]bool
	ActorMeta    map[int]*Ch69ActorMeta
}

// Ch69ActorMeta stores per-NPC metadata for Chapters 6-9 without modifying arena.TankActor.
type Ch69ActorMeta struct {
	Point         int
	RuleIndex     int
	Loop          bool
	Remaining     int
	Unscored      bool
	Hostage       bool
	Trap          bool
	Stationary    bool
	Flying        bool
	Fortification bool
	Forklift      bool
	BossAddOwner  int
	BossAddGen    int
	BurstCount    int
	BurstBreakMS  int64 `arena:"non_deadline"`
}

// NewChapter6To9Controller constructs a controller for a Chapter 6-9 PvE map.
func NewChapter6To9Controller(
	mapID int,
	profile *PvELocalProfile,
	rules []PvESpawnRule,
	zones []PvEZoneDef,
	waves []PvEWaveDef,
	npcObjects []PvENPCObjectDef,
	cbs Chapter6To9Callbacks,
) *Chapter6To9Controller {
	ch := ChapterForMap(mapID)
	ctrl := &Chapter6To9Controller{
		MapID:        mapID,
		Chapter:      ch,
		Profile:      profile,
		Rules:        rules,
		Zones:        zones,
		Waves:        waves,
		NPCObjects:   npcObjects,
		Callbacks:    cbs,
		ActiveRules:  make(map[int]bool),
		StoppedRules: make(map[int]bool),
		ZoneDone:     make(map[int]bool),
		RuleKills:    make(map[int]int),
		EscortDone:   make(map[int]bool),
		DookuStates:  make(map[int]*DookuState),
		EyeCasts:     make(map[int]*EyeBossCast),
		BossV1States: make(map[int]*BossTacticsV1State),
		BossV2States: make(map[int]*BossTacticsV2State),
		TurretNextAt: make(map[int]*arena.Deadline),
		NoticeAt:     make(map[int]*arena.Deadline),
		Exploded:     make(map[int]bool),
		ActorMeta:    make(map[int]*Ch69ActorMeta),
		DamageTotal:  pycompat.MustDecimal("0"),
	}
	return ctrl
}

// Initialize prepares initial DamageTotal and map-specific local mechanics (31202/31403).
func (c *Chapter6To9Controller) Initialize(a *arena.Arena, hpFor func(tpl int) *apd.Decimal) {
	total := pycompat.MustDecimal("0")
	for _, r := range c.Rules {
		for _, t := range r.Templates {
			if c.IsObjective(r, t) && hpFor != nil {
				mult := pycompat.MustDecimal(pycompatIntStr(r.Repeat + 1))
				total = ch69DecAdd(total, ch69DecMul(hpFor(t), mult))
			}
		}
	}
	c.DamageTotal = total
	if IsLocalMechanicsEnabled(ForkliftMap, c.Profile) && c.MapID == ForkliftMap {
		c.Forklift = &LocalForkliftState{Phase: "boss"}
		c.Forklift.RegisterDeadlines(a.Deadlines)
		InstallForkliftExit(a, c.Forklift)
	} else if IsLocalMechanicsEnabled(31403, c.Profile) && c.MapID == 31403 {
		c.Fortifications = &LocalFortificationsState{
			Choices: make(map[int]FortChoice),
			Noticed: make(map[int]bool),
		}
		c.Fortifications.RegisterDeadlines(a.Deadlines)
	}
}

// RegisterDeadlines registers all active controller deadlines with reg.
func (c *Chapter6To9Controller) RegisterDeadlines(reg *arena.DeadlineRegistry) {
	if c == nil || reg == nil {
		return
	}
	for _, sp := range c.Spawns {
		reg.Register(&sp.SpawnDueAt)
	}
	if c.Forklift != nil {
		c.Forklift.RegisterDeadlines(reg)
	}
	if c.Fortifications != nil {
		c.Fortifications.RegisterDeadlines(reg)
	}
	for _, st := range c.DookuStates {
		st.RegisterDeadlines(reg)
	}
	for _, ec := range c.EyeCasts {
		if ec != nil {
			reg.Register(&ec.Finish)
		}
	}
	for _, v1 := range c.BossV1States {
		v1.RegisterDeadlines(reg)
	}
	for _, v2 := range c.BossV2States {
		v2.RegisterDeadlines(reg)
	}
	for _, d := range c.TurretNextAt {
		reg.Register(d)
	}
	for _, d := range c.NoticeAt {
		reg.Register(d)
	}
}

// ZoneFields returns the effective trigger rectangle for zone, applying Map 30101 extensions.
func (c *Chapter6To9Controller) ZoneFields(zone PvEZoneDef) geometry.Rect {
	f := zone.Fields
	if c.MapID == 30101 && f[0] == 1 {
		f[1] -= 24
		f[3] += 24
	} else if c.MapID == 30101 && f[0] == 6 {
		f[3] += 144
	}
	return geometry.Rect{
		Left:   float64(f[1]),
		Top:    float64(f[2]),
		Right:  float64(f[1] + f[3]),
		Bottom: float64(f[2] + f[4]),
	}
}

// IsObjective reports whether spawning tpl under rule r counts toward clear objectives.
func (c *Chapter6To9Controller) IsObjective(r PvESpawnRule, tpl int) bool {
	if c.Chapter == 6 {
		if r.MapID == 601 && r.Point == 53 {
			return false
		}
		if r.MapID == 602 && r.Point == 171 && tpl != 710 {
			return false
		}
	}
	return r.Camp == 0 && r.Repeat >= 0 && !Chapter6To9Decor[tpl]
}

func (c *Chapter6To9Controller) scheduleRule(a *arena.Arena, rec PvESpawnRule, nowMS int64) {
	if c.Chapter == 8 || c.Chapter == 9 {
		needed := 0
		if c.MapID == 31402 {
			needed = 2
		}
		bossTpl := Chapter6To9Bosses[c.MapID]
		hasBoss := false
		for _, t := range rec.Templates {
			if t == bossTpl {
				hasBoss = true
				break
			}
		}
		if hasBoss && len(c.EscortDone) < needed {
			for _, idx := range c.DeferredBoss {
				if idx == rec.Index {
					return
				}
			}
			c.DeferredBoss = append(c.DeferredBoss, rec.Index)
			return
		}
	}
	if c.ActiveRules[rec.Index] || c.StoppedRules[rec.Index] {
		return
	}
	c.ActiveRules[rec.Index] = true
	delay := rec.Delay
	if delay < 0 {
		delay = -delay
	}
	interval := rec.Interval
	if interval < 1 {
		interval = 1
	}
	for n, tpl := range rec.Templates {
		rem := rec.Repeat
		loop := rec.Repeat < 0
		if c.Chapter == 6 && Chapter6To9Decor[tpl] {
			rem = 0
			loop = false
		}
		ev := &Chapter6To9SpawnEvent{
			RuleIndex: rec.Index,
			Template:  tpl,
			Remaining: rem,
			Loop:      loop,
		}
		ev.SpawnDueAt.Set(nowMS + int64(delay+n*interval)*1000)
		a.RegisterDeadline(&ev.SpawnDueAt)
		c.Spawns = append(c.Spawns, ev)
	}
}

func (c *Chapter6To9Controller) stopPoint(a *arena.Arena, point int) {
	for _, r := range c.Rules {
		if r.Point == point {
			c.StoppedRules[r.Index] = true
		}
	}
}

func (c *Chapter6To9Controller) runScripts(a *arena.Arena, cmds []PvEScriptCmd, nowMS int64) {
	for _, cmd := range cmds {
		switch cmd.Kind {
		case 4:
			if c.Callbacks.RemoveMapObjects != nil {
				c.Callbacks.RemoveMapObjects(a, cmd.Arg, nowMS)
			}
		case 5:
			c.stopPoint(a, cmd.Arg)
			if c.Chapter == 6 {
				var removed []uint32
				for _, actor := range a.ActorsInOrder() {
					meta := c.ActorMeta[actor.ID]
					if actor.Alive && actor.IsNPC && meta != nil && meta.Point == cmd.Arg {
						if _, isLaser := Chapter6To9Lasers[actor.NPCTemplateID]; isLaser {
							actor.Alive = false
							actor.InRoom = false
							actor.HP = pycompat.MustDecimal("0")
							removed = append(removed, uint32(actor.ID))
						}
					}
				}
				if len(removed) > 0 {
					a.EmitPacket(arena.EncodeSceneUpdate(arena.SceneUpdate{Removed: removed}))
				}
			}
		case 7:
			for _, rec := range c.Rules {
				if rec.Point != cmd.Arg || rec.Delay >= 0 {
					continue
				}
				if c.Chapter == 6 && rec.Wave != 0 && rec.Wave != c.Stage {
					continue
				}
				c.scheduleRule(a, rec, nowMS)
			}
		}
	}
}

// OnObjectDestroyed handles destructible map object scripts (kind 4/5/7).
func (c *Chapter6To9Controller) OnObjectDestroyed(a *arena.Arena, instance int, nowMS int64) {
	for _, obj := range c.NPCObjects {
		if obj.Instance == instance {
			c.runScripts(a, obj.Scripts, nowMS)
			return
		}
	}
}

func (c *Chapter6To9Controller) enterStage(a *arena.Arena, wave int, nowMS int64) {
	old := c.Stage
	c.Stage = wave
	for _, rec := range c.Rules {
		if old != 0 && rec.Wave == old && rec.Repeat < 0 {
			c.stopPoint(a, rec.Point)
		}
		if rec.Wave == wave && rec.Delay >= 0 {
			c.scheduleRule(a, rec, nowMS)
		}
	}
	for _, w := range c.Waves {
		if w.Wave == wave {
			c.runScripts(a, w.Scripts, nowMS)
		}
	}
	for idx := 0; idx < len(c.Zones); idx++ {
		if c.ZoneDone[idx] {
			c.runScripts(a, c.Zones[idx].Scripts, nowMS)
		}
	}
}

func (c *Chapter6To9Controller) spawnEvent(a *arena.Arena, ev *Chapter6To9SpawnEvent, nowMS int64) {
	if ev.RuleIndex < 0 || ev.RuleIndex >= len(c.Rules) {
		return
	}
	rec := c.Rules[ev.RuleIndex]
	tpl := ev.Template
	unscored := !c.IsObjective(rec, tpl)
	var actor *arena.TankActor
	if c.Callbacks.SpawnNPC != nil {
		actor = c.Callbacks.SpawnNPC(a, rec, tpl, rec.Position, rec.Camp, ev.Loop, ev.Remaining, unscored, nowMS)
	}
	if actor == nil {
		return
	}
	c.ActorMeta[actor.ID] = &Ch69ActorMeta{
		Point:        rec.Point,
		RuleIndex:    rec.Index,
		Loop:         ev.Loop,
		Remaining:    ev.Remaining,
		Unscored:     unscored,
		BurstCount:   1,
		BurstBreakMS: 0,
	}
	if tpl == DookuTemplate {
		st := &DookuState{}
		st.ensureInit(a, actor, nowMS)
		c.DookuStates[actor.ID] = st
	}
	if _, isLaser := Chapter6To9Lasers[tpl]; isLaser {
		d := &arena.Deadline{}
		d.Set(nowMS + ch69FireIntervalMS(a, actor, nowMS))
		a.RegisterDeadline(d)
		c.TurretNextAt[actor.ID] = d
	}
	if tpl == 3110310 {
		_, _ = actor.ApplyBuff(a, arena.BuffSpec{TemplateID: 50350, SourceID: actor.ID}, nowMS)
	}
	if tpl == 3130313 || (tpl == 3140314 && c.Profile != nil && c.Profile.Frozen) {
		_, _ = actor.ApplyBuff(a, arena.BuffSpec{TemplateID: BioPlagueBuffID, SourceID: actor.ID}, nowMS)
		SchedulePlagueTick(a, actor, actor.Generation, nowMS+500)
	}
	if tpl == 3160211 {
		_, _ = actor.ApplyBuff(a, arena.BuffSpec{TemplateID: 15101, SourceID: actor.ID}, nowMS)
	}
}

// OnNPCDeath handles Chapter 6-9 NPC death transitions, respawns, boss wins, and guard cleanup.
func (c *Chapter6To9Controller) OnNPCDeath(a *arena.Arena, actor *arena.TankActor, nowMS int64) bool {
	if actor == nil {
		return false
	}
	meta := c.ActorMeta[actor.ID]
	if meta == nil || meta.Forklift || meta.Fortification || meta.BossAddOwner != 0 {
		return false
	}
	tpl := actor.NPCTemplateID
	if tpl == 3160203 {
		return false
	}
	if tpl == 3140212 {
		ev := &Chapter6To9SpawnEvent{
			RuleIndex: meta.RuleIndex,
			Template:  tpl,
			Remaining: 0,
			Loop:      false,
		}
		ev.SpawnDueAt.Set(nowMS + 5000)
		a.RegisterDeadline(&ev.SpawnDueAt)
		c.Spawns = append(c.Spawns, ev)
		return false
	}
	c.RuleKills[meta.RuleIndex]++
	if meta.RuleIndex >= 0 && meta.RuleIndex < len(c.Rules) {
		rec := c.Rules[meta.RuleIndex]
		if c.ActiveRules[rec.Index] && (meta.Loop || meta.Remaining > 0) {
			interval := rec.Interval
			if interval < 1 {
				interval = 1
			}
			rem := meta.Remaining - 1
			if rem < 0 {
				rem = 0
			}
			ev := &Chapter6To9SpawnEvent{
				RuleIndex: rec.Index,
				Template:  tpl,
				Remaining: rem,
				Loop:      meta.Loop,
			}
			ev.SpawnDueAt.Set(nowMS + int64(interval)*1000)
			a.RegisterDeadline(&ev.SpawnDueAt)
			c.Spawns = append(c.Spawns, ev)
		}
	}
	if c.MapID == 601 && tpl == 716 {
		if meta.Point == 69 {
			c.stopPoint(a, 56)
		} else if meta.Point == 65 {
			c.stopPoint(a, 53)
		}
	}
	if tpl == Chapter6To9Bosses[c.MapID] {
		c.BossKills++
		if c.MapID == 602 {
			c.enterStage(a, 3, nowMS)
		}
		if tpl == DookuTemplate {
			if st := c.DookuStates[actor.ID]; st != nil {
				InterruptDooku(a, actor, st, nowMS)
			}
		}
		if tpl == 3120209 && c.Forklift != nil {
			if OnForkliftBossDefeated(a, c.Forklift, actor, func(pos geometry.IntPoint, tMS int64) int {
				if c.Callbacks.SpawnSpecialNPC == nil {
					return 0
				}
				v := c.Callbacks.SpawnSpecialNPC(a, 602, ForkliftTemplate, pos, 1, "forklift", 0, 0, tMS)
				if v == nil {
					return 0
				}
				c.ActorMeta[v.ID] = &Ch69ActorMeta{Point: 602, Unscored: true, Hostage: true, Forklift: true}
				return v.ID
			}, nowMS) {
				return false
			}
		}
		// Cleanup owned boss guards on real boss death (Ch9 Eye).
		c.cleanupBossGuards(a, actor, nowMS)
		c.finishMatch(a, nowMS)
		return true
	}
	return false
}

func (c *Chapter6To9Controller) cleanupBossGuards(a *arena.Arena, boss *arena.TankActor, nowMS int64) {
	var removed []uint32
	for _, g := range a.ActorsInOrder() {
		meta := c.ActorMeta[g.ID]
		if g.Alive && meta != nil && meta.BossAddOwner == boss.ID && meta.BossAddGen == boss.Generation {
			g.Alive = false
			g.InRoom = false
			g.HP = pycompat.MustDecimal("0")
			g.Position = ch69RoundPt(g.PositionAt(nowMS))
			g.Motion = nil
			removed = append(removed, uint32(g.ID))
		}
	}
	if len(removed) > 0 {
		a.EmitPacket(arena.EncodeSceneUpdate(arena.SceneUpdate{Removed: removed}))
	}
}

func (c *Chapter6To9Controller) isRuleCompleted(rec PvESpawnRule) bool {
	if c.Chapter == 6 && c.StoppedRules[rec.Index] {
		return true
	}
	objCount := 0
	for _, t := range rec.Templates {
		if c.IsObjective(rec, t) {
			objCount++
		}
	}
	expected := objCount * (rec.Repeat + 1)
	return c.RuleKills[rec.Index] >= expected
}

func (c *Chapter6To9Controller) finishMatch(a *arena.Arena, nowMS int64) {
	if c.Callbacks.OnWin != nil {
		c.Callbacks.OnWin(a, c.DamageTotal, nowMS)
	}
}

func (c *Chapter6To9Controller) tickCrossings(a *arena.Arena, nowMS int64) {
	ends, ok := Chapter6To9Crossings[c.MapID]
	if !ok {
		return
	}
	players := ch69LocalPlayers(a, nowMS)
	if len(players) == 0 {
		return
	}
	pPos := players[0].PositionAt(nowMS)
	e0 := geometry.Point{X: float64(ends[0].X), Y: float64(ends[0].Y)}
	e1 := geometry.Point{X: float64(ends[1].X), Y: float64(ends[1].Y)}
	if ch69Dist(pPos, e0) <= 24 {
		c.CrossingLatched = true
	} else if c.CrossingLatched && ch69Dist(pPos, e1) <= 24 {
		c.CrossingLatched = false
	}
}

func (c *Chapter6To9Controller) tickMechanisms(a *arena.Arena, nowMS int64) {
	if c.Chapter == 7 && c.Forklift != nil {
		TickForklift(a, c.Forklift, func(pos geometry.IntPoint, tMS int64) int {
			if c.Callbacks.SpawnSpecialNPC == nil {
				return 0
			}
			v := c.Callbacks.SpawnSpecialNPC(a, 602, ForkliftTemplate, pos, 1, "forklift", 0, 0, tMS)
			if v == nil {
				return 0
			}
			c.ActorMeta[v.ID] = &Ch69ActorMeta{Point: 602, Unscored: true, Hostage: true, Forklift: true}
			return v.ID
		}, func(v *arena.TankActor, goal geometry.IntPoint, tMS int64) {
			if c.Callbacks.MoveActorTo != nil {
				c.Callbacks.MoveActorTo(a, v, goal, false, tMS)
			}
		}, func(tMS int64) {
			c.finishMatch(a, tMS)
		}, nowMS)
		if a.Finished() {
			return
		}
	}
	if (c.Chapter == 8 || c.Chapter == 9) && c.Fortifications != nil {
		TickFortifications(a, c.Fortifications, func(rowIdx, tpl int, pos geometry.IntPoint, tMS int64) int {
			if c.Callbacks.SpawnSpecialNPC == nil {
				return 0
			}
			sup := c.Callbacks.SpawnSpecialNPC(a, 910+rowIdx, tpl, pos, 1, "fortification", 0, 0, tMS)
			if sup == nil {
				return 0
			}
			c.ActorMeta[sup.ID] = &Ch69ActorMeta{Point: 910 + rowIdx, Unscored: true, Fortification: true}
			return sup.ID
		}, nowMS)
		if a.Finished() {
			return
		}
	}

	players := ch69LocalPlayers(a, nowMS)
	for _, actor := range a.ActorsInOrder() {
		if !actor.IsNPC {
			continue
		}
		tpl := actor.NPCTemplateID
		if Chapter6To9TeleportTraps[tpl] && c.Callbacks.TickTeleportTrap != nil {
			c.Callbacks.TickTeleportTrap(a, actor, nowMS)
			if a.Finished() {
				return
			}
		}
		if actor.Alive && tpl == 3160211 && !actor.HasBuff(15101, nowMS) {
			_, _ = actor.ApplyBuff(a, arena.BuffSpec{TemplateID: 15101, SourceID: actor.ID}, nowMS)
		}
		if !actor.Alive {
			continue
		}
		if c.Chapter == 6 && tpl == 717 && len(players) > 0 {
			pos := actor.PositionAt(nowMS)
			if ch69Dist(players[0].PositionAt(nowMS), pos) <= 72 {
				c.Rescued = append(c.Rescued, actor.ID)
				actor.Alive = false
				actor.InRoom = false
				actor.HP = pycompat.MustDecimal("0")
				a.EmitPacket(arena.EncodeSceneUpdate(arena.SceneUpdate{
					Removed: []uint32{uint32(actor.ID)},
				}))
				continue
			}
		}
		offset, isLaser := Chapter6To9Lasers[tpl]
		if !isLaser {
			continue
		}
		nextAt := c.TurretNextAt[actor.ID]
		if nextAt == nil {
			nextAt = &arena.Deadline{}
			nextAt.Set(nowMS)
			a.RegisterDeadline(nextAt)
			c.TurretNextAt[actor.ID] = nextAt
		}
		if !nextAt.Due(nowMS) {
			continue
		}
		pos := ch69RoundPt(actor.PositionAt(nowMS))
		dest := geometry.IntPoint{X: pos.X + offset.X, Y: pos.Y + offset.Y}
		meta := c.ActorMeta[actor.ID]
		burstCount := 1
		burstBreak := int64(0)
		if meta != nil && meta.BurstCount > 1 {
			burstCount = meta.BurstCount
			burstBreak = meta.BurstBreakMS
		}
		nextAt.Set(nowMS + int64(burstCount-1)*burstBreak + ch69FireIntervalMS(a, actor, nowMS))
		c.fireFixedLaser(a, actor, dest, nowMS)
		if a.Finished() {
			return
		}
		gen := actor.Generation
		for n := 1; n < burstCount; n++ {
			d := dest
			a.Queue(nowMS+int64(n)*burstBreak, func(ar *arena.Arena, tMS int64) {
				if ar.Finished() || !actor.Alive || actor.Generation != gen {
					return
				}
				c.fireFixedLaser(ar, actor, d, tMS)
			})
		}
	}
}

func (c *Chapter6To9Controller) fireFixedLaser(a *arena.Arena, actor *arena.TankActor, dest geometry.IntPoint, nowMS int64) {
	destF := geometry.Point{X: float64(dest.X), Y: float64(dest.Y)}
	raw := actor.CombatStat(a, "iAttack", nowMS)
	_ = actor.Shoot(a, destF, arena.ShootOptions{
		SkillTemplate: actor.BasicSkillID,
		School:        combatmath.SchoolEnergy,
		Basic:         true,
		Raw:           raw,
	}, nowMS)
}

func (c *Chapter6To9Controller) cleanseAllies(a *arena.Arena, actor *arena.TankActor, nowMS int64) {
	posF := actor.PositionAt(nowMS)
	pos := ch69RoundPt(posF)
	ch69EmitSkillEvent(a, 50332, pos, pos, 0, actor.ID, 0)
	for _, target := range a.ActorsInOrder() {
		meta := c.ActorMeta[target.ID]
		if target.Camp != actor.Camp || !target.Alive || target.InStasis(nowMS) ||
			target.IsMapObject || (meta != nil && meta.Hostage) {
			continue
		}
		dest := target.PositionAt(nowMS)
		if ch69Dist(posF, dest) > 300 || !ch69WeaponLine(a, posF, dest, nowMS) {
			continue
		}
		target.Cleanse(a, nowMS)
	}
}

// Tick advances the Chapter 6-9 controller by one arena tick.
func (c *Chapter6To9Controller) Tick(a *arena.Arena, nowMS int64) {
	if a.Finished() {
		return
	}
	if !c.Started {
		c.Started = true
		if c.Chapter == 6 {
			c.enterStage(a, 1, nowMS)
			for _, rec := range c.Rules {
				if rec.Wave == 0 && rec.Delay >= 0 {
					c.scheduleRule(a, rec, nowMS)
				}
			}
		} else {
			c.Stage = 1
			for _, rec := range c.Rules {
				if rec.Delay >= 0 {
					c.scheduleRule(a, rec, nowMS)
				}
			}
		}
	}
	c.tickCrossings(a, nowMS)
	players := ch69LocalPlayers(a, nowMS)
	if len(players) > 0 {
		pPos := players[0].PositionAt(nowMS)
		for idx, z := range c.Zones {
			if !c.ZoneDone[idx] && ch69InsideRect(pPos, c.ZoneFields(z)) {
				c.ZoneDone[idx] = true
				c.runScripts(a, z.Scripts, nowMS)
			}
		}
	}
	waiting := c.Spawns
	c.Spawns = nil
	for _, ev := range waiting {
		if ev.SpawnDueAt.Due(nowMS) {
			c.spawnEvent(a, ev, nowMS)
		} else {
			c.Spawns = append(c.Spawns, ev)
		}
	}
	c.tickMechanisms(a, nowMS)
	if a.Finished() {
		return
	}
	c.tickAI(a, nowMS)
	if a.Finished() {
		return
	}
	if c.Chapter == 6 {
		if maxStage, ok := Chapter6To9Stages[c.MapID]; ok && c.Stage < maxStage {
			allDone := true
			for _, r := range c.Rules {
				if r.Wave == c.Stage && !c.isRuleCompleted(r) {
					allDone = false
					break
				}
			}
			if allDone {
				c.enterStage(a, c.Stage+1, nowMS)
			}
		}
		if c.MapID == 601 && c.Stage == 5 && len(c.Rescued) > 0 {
			c.finishMatch(a, nowMS)
		}
	} else if c.Chapter == 7 && c.MapID == 31301 {
		allDone := true
		for _, r := range c.Rules {
			if !c.isRuleCompleted(r) {
				allDone = false
				break
			}
		}
		if allDone {
			c.finishMatch(a, nowMS)
		}
	} else if c.Chapter == 8 || c.Chapter == 9 {
		needed := 0
		if c.MapID == 31402 {
			needed = 2
		}
		if len(c.EscortDone) >= needed && len(c.DeferredBoss) > 0 {
			waitBoss := c.DeferredBoss
			c.DeferredBoss = nil
			for _, idx := range waitBoss {
				if idx >= 0 && idx < len(c.Rules) {
					c.scheduleRule(a, c.Rules[idx], nowMS)
				}
			}
		}
	}
}

func (c *Chapter6To9Controller) tickAI(a *arena.Arena, nowMS int64) {
	if a.Finished() {
		return
	}
	players := ch69LocalPlayers(a, nowMS)
	for _, actor := range a.ActorsInOrder() {
		if !actor.Alive || !actor.IsNPC {
			continue
		}
		tpl := actor.NPCTemplateID
		meta := c.ActorMeta[actor.ID]
		if _, isLaser := Chapter6To9Lasers[tpl]; isLaser || Chapter6To9TeleportTraps[tpl] {
			continue
		}
		if c.Chapter == 6 && Chapter6To9Decor[tpl] && tpl != 718 {
			continue
		}
		if c.Chapter == 7 && meta != nil && meta.Forklift {
			continue
		}
		if (c.Chapter == 8 || c.Chapter == 9) && meta != nil && meta.Fortification {
			c.tickFortificationAI(a, actor, nowMS)
			if a.Finished() {
				return
			}
			continue
		}
		if tpl == DookuTemplate {
			st := c.DookuStates[actor.ID]
			if st == nil {
				st = &DookuState{}
				c.DookuStates[actor.ID] = st
			}
			if TickDooku(a, actor, st, c.Profile, func(t *arena.TankActor) bool {
				m := c.ActorMeta[t.ID]
				return m != nil && m.Hostage
			}, nowMS) {
				if a.Finished() {
					return
				}
				continue
			}
		}
		if IsBossTacticsV1Enabled(a, actor, c.Profile) {
			c.tickBossV1(a, actor, nowMS)
			if a.Finished() {
				return
			}
			continue
		}
		if Chapter6To9Escorts[tpl] && meta != nil {
			end, hasEnd := Chapter6To9EscortEnds[Chapter6To9EscortKey{MapID: c.MapID, Point: meta.Point}]
			if hasEnd {
				if tpl == 3140212 && (len(players) == 0 || ch69Dist(players[0].PositionAt(nowMS), actor.PositionAt(nowMS)) > 200) {
					actor.StopPosition(a, nowMS, true)
					continue
				}
				endF := geometry.Point{X: float64(end.X), Y: float64(end.Y)}
				if ch69Dist(actor.PositionAt(nowMS), endF) <= 24 {
					if !c.EscortDone[meta.Point] {
						c.EscortDone[meta.Point] = true
						if tpl == 3140212 {
							actor.Alive = false
							actor.InRoom = false
							actor.HP = pycompat.MustDecimal("0")
							actor.Motion = nil
							a.EmitPacket(arena.EncodeSceneUpdate(arena.SceneUpdate{
								Removed: []uint32{uint32(actor.ID)},
							}))
							continue
						}
					}
				}
			}
		}

		// Standard NPC / Saw / Yoda / Exploder fallback tick
		notice := c.NoticeAt[actor.ID]
		if notice == nil {
			notice = &arena.Deadline{}
			notice.Set(nowMS)
			a.RegisterDeadline(notice)
			c.NoticeAt[actor.ID] = notice
		}
		if notice.Due(nowMS) {
			notice.Set(nowMS + 200)
			posF := actor.PositionAt(nowMS)
			var target *arena.TankActor
			bestDist := math.Inf(1)
			r := 600.0
			if IsEyeBossEnabled(a, actor, c.Profile) {
				r = EyeBossRange
			}
			for _, t := range a.ActorsInOrder() {
				tm := c.ActorMeta[t.ID]
				if t.IsMapObject || (tm != nil && tm.Hostage) || !ch69Observable(a, actor, t, nowMS, r) {
					continue
				}
				d := ch69Dist(posF, t.PositionAt(nowMS))
				if target == nil || d < bestDist || (d == bestDist && t.ID < target.ID) {
					target = t
					bestDist = d
				}
			}
			if Chapter6To9Saws[tpl] {
				if target != nil && ch69Dist(posF, target.PositionAt(nowMS)) <= 72 && nowMS >= actor.CooldownEnd(0) {
					actor.SetCooldown(0, actor.BasicSkillID, nowMS+ch69FireIntervalMS(a, actor, nowMS))
					_ = actor.Shoot(a, target.PositionAt(nowMS), arena.ShootOptions{
						SkillTemplate: actor.BasicSkillID,
						School:        combatmath.SchoolPhysical,
						Basic:         true,
						Raw:           actor.CombatStat(a, "iAttack", nowMS),
						Target:        target,
					}, nowMS)
				}
			} else if tpl == 718 {
				if target != nil && ch69Dist(posF, target.PositionAt(nowMS)) <= 100 && nowMS >= actor.CooldownEnd(0) {
					actor.SetCooldown(0, actor.BasicSkillID, nowMS+1000)
					raw := ch69DecAdd(pycompat.MustDecimal("100"), actor.CombatStat(a, "iAttack", nowMS))
					for _, v := range ch69AreaTargets(a, actor, posF, 144, nowMS, 0) {
						_, _ = actor.Damage(a, v, raw, arena.DamageOptions{
							School: combatmath.SchoolTrue,
							Basic:  true,
						}, nowMS)
						if a.Finished() {
							return
						}
					}
				}
			} else if tpl == 3110310 {
				if nowMS >= actor.CooldownEnd(0) && !actor.Blocked(a, "attack", nowMS) && !actor.SkillSealed(a, 0, nowMS) {
					actor.SetCooldown(0, 50332, nowMS+2000)
					c.cleanseAllies(a, actor, nowMS)
				}
			} else if target != nil && tpl != 3140212 && actor.BasicSkillID != 0 {
				destF := target.PositionAt(nowMS)
				if ch69Dist(posF, destF) <= ch69FireRange(actor) {
					actor.StopPosition(a, nowMS, true)
					if actor.Behavior != nil {
						actor.Behavior.Cast(a, actor, arena.CastRequest{
							Slot:     0,
							TargetID: target.ID,
							Start:    ch69RoundPt(posF),
							Dest:     ch69RoundPt(destF),
							SkillID:  actor.BasicSkillID,
						}, nowMS)
					}
				} else if c.Callbacks.MoveActorTo != nil {
					c.Callbacks.MoveActorTo(a, actor, ch69RoundPt(destF), meta != nil && meta.Flying, nowMS)
				}
			} else if c.Callbacks.PatrolGoal != nil && c.Callbacks.MoveActorTo != nil {
				goal := c.Callbacks.PatrolGoal(a, actor, nowMS)
				c.Callbacks.MoveActorTo(a, actor, goal, meta != nil && meta.Flying, nowMS)
			}
		}
	}
}

func (c *Chapter6To9Controller) tickBossV1(a *arena.Arena, actor *arena.TankActor, nowMS int64) {
	st := c.BossV1States[actor.ID]
	if st == nil {
		st = &BossTacticsV1State{}
		c.BossV1States[actor.ID] = st
	}
	st.ensureInit(a, actor, nowMS)
	isHostage := func(t *arena.TankActor) bool {
		m := c.ActorMeta[t.ID]
		return m != nil && m.Hostage
	}
	if actor.NPCTemplateID == EyeBossTemplate {
		castPtr := c.EyeCasts[actor.ID]
		target := ch69V1Target(a, actor, isHostage, nowMS, EyeBossRange)
		if actor.Blocked(a, "attack", nowMS) || actor.SkillSealed(a, 0, nowMS) || target == nil {
			if castPtr != nil {
				InterruptEyeBoss(a, actor, &castPtr, st, nowMS)
				c.EyeCasts[actor.ID] = castPtr
				return
			}
			if st.Remaining > 0 {
				st.OnInterrupted(actor, nowMS)
			}
			return
		}
		if castPtr != nil && !IsValidEyeTacticsCast(a, actor, castPtr, c.Profile, nowMS) {
			InterruptEyeBoss(a, actor, &castPtr, st, nowMS)
			c.EyeCasts[actor.ID] = castPtr
			return
		}
		// Summon guards
		c.summonEyeGuard(a, actor, st, nowMS)
		if castPtr == nil && st.NextTickAt.Due(nowMS) {
			EyeTacticsShot(a, actor, target, &castPtr, st, c.Profile, isHostage, nowMS)
			c.EyeCasts[actor.ID] = castPtr
		}
		return
	}
	// Maze Boss 3160111
	if st.NoticeAt.Due(nowMS) || !st.NoticeAt.Active {
		st.NoticeAt.Set(nowMS + 200)
		st.Patrolling = false
		target := ch69V1Target(a, actor, isHostage, nowMS, 600)
		posF := actor.PositionAt(nowMS)
		if target != nil {
			destF := target.PositionAt(nowMS)
			dest := ch69RoundPt(destF)
			st.LastTargetPos = &dest
			st.ObservedAt.Set(nowMS)
			ready := actor.Motion == nil || !actor.Motion.End.Active || actor.Motion.End.AtMS <= nowMS
			if ready && st.PhaseGap.Due(nowMS) {
				pref := [3]float64{384, 312, 240}[st.Phase-1]
				g := ChooseGoal(a, actor, destF, nowMS, ChooseGoalOptions{
					FireRange:      600,
					HasFireRange:   true,
					PreferredRange: pref,
					HasPreferred:   true,
					Strafe:         true,
				})
				st.Goal = &g
				st.PhaseGap.Set(nowMS + 900)
			}
			if ch69Dist(posF, destF) <= ch69FireRange(actor) && actor.Behavior != nil {
				aim := ch69V1Aim(a, target, nowMS, st.Phase >= 2)
				actor.Behavior.Cast(a, actor, arena.CastRequest{
					Slot:     0,
					TargetID: target.ID,
					Start:    ch69RoundPt(posF),
					Dest:     aim,
					SkillID:  actor.BasicSkillID,
				}, nowMS)
			}
		} else if st.LastTargetPos != nil && nowMS-st.ObservedAt.AtMS <= 1600 {
			g := *st.LastTargetPos
			st.Goal = &g
		} else if c.Callbacks.PatrolGoal != nil {
			g := c.Callbacks.PatrolGoal(a, actor, nowMS)
			st.Goal = &g
		}
	}
	if !a.Finished() && st.Goal != nil && c.Callbacks.MoveActorTo != nil {
		c.Callbacks.MoveActorTo(a, actor, *st.Goal, false, nowMS)
	}
}

func (c *Chapter6To9Controller) summonEyeGuard(a *arena.Arena, boss *arena.TankActor, st *BossTacticsV1State, nowMS int64) {
	if !st.WaveDueAt.Due(nowMS) {
		return
	}
	guardCount := 0
	for _, g := range a.ActorsInOrder() {
		m := c.ActorMeta[g.ID]
		if g.Alive && m != nil && m.BossAddOwner == boss.ID && m.BossAddGen == boss.Generation {
			guardCount++
		}
	}
	if guardCount >= EyeGuardCap {
		return
	}
	st.WaveDueAt.Set(nowMS + 1500)
	targetPhase := 0
	for p := 1; p <= st.Phase; p++ {
		if st.WaveCursors[p] < 2 {
			targetPhase = p
			break
		}
	}
	if targetPhase == 0 {
		return
	}
	cursor := st.WaveCursors[targetPhase]
	pt, ok := ch69GuardPosition(a, boss, c.Callbacks.NearestWalkable, nowMS, targetPhase*2+cursor)
	if !ok || c.Callbacks.SpawnSpecialNPC == nil {
		return
	}
	tpl := EyeGuardWaves[targetPhase][cursor]
	bossMeta := c.ActorMeta[boss.ID]
	point := 0
	if bossMeta != nil {
		point = bossMeta.Point
	}
	guard := c.Callbacks.SpawnSpecialNPC(a, point, tpl, pt, boss.Camp, "boss_add", boss.ID, boss.Generation, nowMS)
	if guard == nil {
		return
	}
	guard.SetCooldown(0, guard.BasicSkillID, nowMS+EyeGuardGraceMS)
	c.ActorMeta[guard.ID] = &Ch69ActorMeta{
		Point:        point,
		Unscored:     true,
		BossAddOwner: boss.ID,
		BossAddGen:   boss.Generation,
	}
	st.WaveCursors[targetPhase]++
}

func (c *Chapter6To9Controller) tickFortificationAI(a *arena.Arena, actor *arena.TankActor, nowMS int64) {
	if !IsLocalMechanicsEnabled(31403, c.Profile) || c.MapID != 31403 {
		return
	}
	notice := c.NoticeAt[actor.ID]
	if notice == nil {
		notice = &arena.Deadline{}
		notice.Set(nowMS)
		a.RegisterDeadline(notice)
		c.NoticeAt[actor.ID] = notice
	}
	if notice.Due(nowMS) {
		notice.Set(nowMS + 200)
		posF := actor.PositionAt(nowMS)
		players := ch69LocalPlayers(a, nowMS)
		var guide *arena.TankActor
		bestDist := math.Inf(1)
		for _, p := range players {
			d := ch69Dist(posF, p.PositionAt(nowMS))
			if guide == nil || d < bestDist || (d == bestDist && p.ID < guide.ID) {
				guide = p
				bestDist = d
			}
		}
		goal := ch69RoundPt(posF)
		if guide != nil && bestDist > 168 {
			goal = ch69RoundPt(guide.PositionAt(nowMS))
		}
		if actor.NPCTemplateID == 3140313 {
			if !actor.Blocked(a, "attack", nowMS) && !actor.SkillSealed(a, 0, nowMS) && nowMS >= actor.CooldownEnd(0) {
				var patients []*arena.TankActor
				for _, t := range a.ActorsInOrder() {
					tm := c.ActorMeta[t.ID]
					if t == actor || t.Camp != actor.Camp || !t.Alive || t.HP.Cmp(t.MaxHP) >= 0 ||
						!t.InRoom || t.InStasis(nowMS) || t.IsMapObject ||
						(tm != nil && (tm.Hostage || tm.Trap)) {
						continue
					}
					tp := t.PositionAt(nowMS)
					if ch69Dist(posF, tp) <= 216 && ch69WeaponLine(a, posF, tp, nowMS) {
						patients = append(patients, t)
					}
				}
				if len(patients) > 0 {
					actor.SetCooldown(0, actor.BasicSkillID, nowMS+ch69FireIntervalMS(a, actor, nowMS))
					actor.StopPosition(a, nowMS, true)
					for _, p := range patients {
						amt := ch69DecAdd(pycompat.MustDecimal("300"), ch69DecMul(p.MaxHP, pycompat.MustDecimal("0.05")))
						_, _ = p.RestoreHP(a, amt, actor, nowMS)
					}
				}
			}
		} else {
			var target *arena.TankActor
			bestT := math.Inf(1)
			for _, t := range a.ActorsInOrder() {
				tm := c.ActorMeta[t.ID]
				if t.IsMapObject || (tm != nil && tm.Hostage) || !ch69Observable(a, actor, t, nowMS, 600) {
					continue
				}
				d := ch69Dist(posF, t.PositionAt(nowMS))
				if target == nil || d < bestT || (d == bestT && t.ID < target.ID) {
					target = t
					bestT = d
				}
			}
			if target != nil {
				destF := target.PositionAt(nowMS)
				if ch69Dist(posF, destF) <= ch69FireRange(actor) {
					goal = ch69RoundPt(posF)
					actor.StopPosition(a, nowMS, true)
					if actor.Behavior != nil {
						actor.Behavior.Cast(a, actor, arena.CastRequest{
							Slot:     0,
							TargetID: target.ID,
							Start:    goal,
							Dest:     ch69RoundPt(destF),
							SkillID:  actor.BasicSkillID,
						}, nowMS)
					}
				} else {
					goal = ch69RoundPt(destF)
				}
			}
		}
		if !a.Finished() && c.Callbacks.MoveActorTo != nil {
			c.Callbacks.MoveActorTo(a, actor, goal, false, nowMS)
		}
	}
}
