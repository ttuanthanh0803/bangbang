package arena

import (
	"math"
	"strconv"
	"strings"

	"github.com/cockroachdb/apd/v3"

	"github.com/bangbang/server-go/internal/domain/combatmath"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/gamedata"
	"github.com/bangbang/server-go/internal/protocol"
	"github.com/bangbang/server-go/internal/pycompat"
)

var moveDirections = [9]geometry.IntPoint{
	{X: -1, Y: -1},
	{X: 0, Y: -1},
	{X: 1, Y: -1},
	{X: 1, Y: 0},
	{X: 1, Y: 1},
	{X: 0, Y: 1},
	{X: -1, Y: 1},
	{X: -1, Y: 0},
	{X: 0, Y: 0},
}

// MotionState captures linear actor translation between Begin and End timestamps.
type MotionState struct {
	Start     geometry.Point
	Dest      geometry.Point
	Begin     Deadline
	End       Deadline
	Speed     float64
	Direction uint8
	Kind      uint8
}

// Shift moves Begin and End timestamps by deltaMS.
func (m *MotionState) Shift(deltaMS int64) {
	if m == nil {
		return
	}
	m.Begin.Shift(deltaMS)
	m.End.Shift(deltaMS)
}

// BuffInstance stores an active buff on a TankActor using Deadline rather than raw integers.
type BuffInstance struct {
	InstID            uint32
	TemplateID        int
	SourceID          int
	Stacks            int
	Version           int
	EffectType        int
	EffectTypes       []int
	TypeParam         int
	Started           Deadline
	End               Deadline
	SpeedDelta        *apd.Decimal
	FireIntervalDelta *apd.Decimal
	DamageReduction   *apd.Decimal
	OnExpire          func(a *Arena, target *TankActor, buff *BuffInstance)

	xmlCached    bool
	xmlEffValA   *apd.Decimal
	xmlStackAdd  *apd.Decimal
	xmlCoolTime  int64 `arena:"non_deadline"`
	xmlTimeValA  *apd.Decimal
	xmlHasTimeA  bool
}

// CooldownSlot tracks skill cooldown or multi-charge recovery in a slot (0, 1, 2, 4, 10).
type CooldownSlot struct {
	Slot       int
	SkillID    int
	End        Deadline
	NextCharge Deadline
	Gap        Deadline
	BaseMS     int64 `arena:"non_deadline"`
	Charges    *combatmath.Charges
}

// TankActorConfig configures constructing a TankActor without global singletons.
type TankActorConfig struct {
	ID             int
	AcctID         uint32
	Name           string
	TankID         int
	TankLevel      int
	TankStrength   int
	Camp           int
	Human          bool
	IsSummon       bool
	IsNPC          bool
	OwnerID        int
	BasicSkillID   int
	Position       geometry.IntPoint
	RespawnDelayMS int64 `arena:"non_deadline"`
	Stats          gamedata.Row
	Behavior       TankBehavior
}

// TankActor holds per-actor combat state and delegates kit mechanics to Behavior.
// No raw time.Time/Timer/Ticker or unannotated timestamp fields are allowed (verified via reflection).
type TankActor struct {
	ID           int
	AcctID       uint32
	Name         string
	TankID       int
	TankLevel    int
	TankStrength int
	Camp         int
	Human        bool
	InRoom       bool
	IsSummon     bool
	IsNPC        bool
	OwnerID      int
	BasicSkillID int

	Stats  gamedata.Row
	HP     *apd.Decimal
	MaxHP  *apd.Decimal
	MP     int
	MaxMP  int
	Alive  bool
	Kills  int
	Deaths int
	Assists int

	Position geometry.IntPoint
	Spawn    geometry.IntPoint
	Motion   *MotionState

	Generation     int
	ForcedUntil    Deadline
	RespawnAt      Deadline
	RespawnDelayMS int64 `arena:"non_deadline"`

	LastSpeed        int64
	LastInterval     int64
	SpeedLockID      uint32
	DashID           uint32
	NoelBoxID        int
	UntargetableFlag bool
	DamageImmuneFlag bool

	Cooldowns    *pycompat.OrderedMap[int, *CooldownSlot]
	Buffs        *pycompat.OrderedMap[uint32, *BuffInstance]
	BuffVersions map[int]int
	BuffSources  map[int]int
	Shields      []combatmath.Shield

	Behavior TankBehavior
}

// NewTankActor builds a TankActor initialized from stats and config.
func NewTankActor(cfg TankActorConfig) *TankActor {
	hp := statDecimalOrDefault(cfg.Stats, "iHp", "1000")
	baseSpeed := statIntOrDefault(cfg.Stats, "iSpeed", 180)
	baseInterval := statIntOrDefault(cfg.Stats, "iFireInterv", 1000)
	basicSkill := cfg.BasicSkillID
	if basicSkill == 0 {
		basicSkill = int(statIntOrDefault(cfg.Stats, "nCommonSkillId", 1000001))
	}
	respawnDelay := cfg.RespawnDelayMS
	if respawnDelay == 0 {
		respawnDelay = 2000
	}
	beh := cfg.Behavior
	if beh == nil {
		beh = &BaseBehavior{}
	}
	var cooldowns *pycompat.OrderedMap[int, *CooldownSlot]
	if cfg.IsSummon {
		cooldowns = pycompat.NewOrderedMap[int, *CooldownSlot](0)
	} else {
		cooldowns = pycompat.NewOrderedMap[int, *CooldownSlot](5)
		for _, slot := range []int{0, 1, 2, 10} {
			cooldowns.Set(slot, &CooldownSlot{Slot: slot})
		}
	}
	return &TankActor{
		ID:             cfg.ID,
		AcctID:         cfg.AcctID,
		Name:           cfg.Name,
		TankID:         cfg.TankID,
		TankLevel:      cfg.TankLevel,
		TankStrength:   cfg.TankStrength,
		Camp:           cfg.Camp,
		Human:          cfg.Human,
		InRoom:         true,
		IsSummon:       cfg.IsSummon,
		IsNPC:          cfg.IsNPC,
		OwnerID:        cfg.OwnerID,
		BasicSkillID:   basicSkill,
		Stats:          cfg.Stats,
		HP:             cloneDecimal(hp),
		MaxHP:          cloneDecimal(hp),
		Alive:          true,
		Position:       cfg.Position,
		Spawn:          cfg.Position,
		LastSpeed:      baseSpeed,
		LastInterval:   baseInterval,
		RespawnDelayMS: respawnDelay,
		Cooldowns:      cooldowns,
		Buffs:          pycompat.NewOrderedMap[uint32, *BuffInstance](8),
		BuffVersions:   make(map[int]int),
		BuffSources:    make(map[int]int),
		Behavior:       beh,
	}
}

// SetCooldown updates a cooldown slot end timestamp and skill ID.
func (t *TankActor) SetCooldown(slot, skillID int, endMS int64) {
	cs, ok := t.Cooldowns.Get(slot)
	if !ok {
		cs = &CooldownSlot{Slot: slot}
		t.Cooldowns.Set(slot, cs)
	}
	cs.SkillID = skillID
	if endMS > 0 {
		cs.End.Set(endMS)
	} else {
		cs.End.Clear()
	}
}

// CooldownEnd returns the absolute cooldown end timestamp for slot (0 if inactive).
func (t *TankActor) CooldownEnd(slot int) int64 {
	cs, ok := t.Cooldowns.Get(slot)
	if !ok || !cs.End.Active {
		return 0
	}
	return cs.End.AtMS
}

// BuffByTemplate returns the active BuffInstance for templateID at nowMS, if present.
func (t *TankActor) BuffByTemplate(templateID int, nowMS int64) (*BuffInstance, bool) {
	for _, b := range t.Buffs.Values() {
		if b.TemplateID == templateID && b.End.Active && b.End.AtMS > nowMS {
			return b, true
		}
	}
	return nil, false
}

// RemoveBuffByTemplate removes any buff matching templateID and returns whether one was removed.
func (t *TankActor) RemoveBuffByTemplate(a *Arena, templateID int, nowMS int64) bool {
	for _, b := range t.Buffs.Values() {
		if b.TemplateID == templateID {
			return t.RemoveBuff(a, b.InstID, nowMS)
		}
	}
	return false
}

// BuffVersion returns the monotonic replacement version counter for templateID.
func (t *TankActor) BuffVersion(templateID int) int {
	return t.BuffVersions[templateID]
}

// BuffSource returns the caster actor ID for templateID (0 if absent).
func (t *TankActor) BuffSource(templateID int) int {
	return t.BuffSources[templateID]
}

// MoveDestination constrains dest inside bounds, water walls, and obstacle landings matching tank_actions.move_destination.
func (t *TankActor) MoveDestination(a *Arena, start, dest geometry.Point, nowMS int64) geometry.IntPoint {
	if t.InStasis(nowMS) {
		return geometry.IntPoint{X: int(pycompat.Round(start.X)), Y: int(pycompat.Round(start.Y))}
	}
	return a.ClipMotion(start, dest, nowMS)
}

// BlinkDestination finds the legal landing coordinate for a blink/teleport matching tank_actions.blink_destination.
func (t *TankActor) BlinkDestination(a *Arena, start, dest geometry.Point, nowMS int64) geometry.IntPoint {
	if t.InStasis(nowMS) {
		return geometry.IntPoint{X: int(pycompat.Round(start.X)), Y: int(pycompat.Round(start.Y))}
	}
	clampedStart := a.Map.ClampTankPosition(start)
	clipped := a.Map.ClipTankMotion(start, dest)
	water := a.WaterWallRects(nowMS)
	landed := a.Map.ClearTankLanding(
		geometry.Point{X: float64(clampedStart.X), Y: float64(clampedStart.Y)},
		geometry.Point{X: float64(clipped.X), Y: float64(clipped.Y)},
		water,
	)
	pt := geometry.Point{X: float64(landed.X), Y: float64(landed.Y)}
	if _, hit := geometry.RectContact(pt, pt, water, geometry.WalkBodyPadding); !hit {
		return landed
	}
	if free, ok := a.FreePosition(pt, nowMS, nil); ok {
		return free
	}
	return geometry.IntPoint{X: int(pycompat.Round(start.X)), Y: int(pycompat.Round(start.Y))}
}

// PrepareDisplacement settles forced/dash motion cleanly before replacing or cancelling movement.
func (t *TankActor) PrepareDisplacement(a *Arena, nowMS int64, interrupt, cancelMotion bool) geometry.IntPoint {
	motion := t.Motion
	forcedUntil := int64(0)
	if t.ForcedUntil.Active {
		forcedUntil = t.ForcedUntil.AtMS
	}
	if cancelMotion && motion != nil {
		pos := t.PositionAt(nowMS)
		if (motion.Kind != 0 || forcedUntil > nowMS) && motion.End.AtMS > nowMS {
			clipped := t.StopPosition(a, nowMS, false)
			pos = geometry.Point{X: float64(clipped.X), Y: float64(clipped.Y)}
		}
		resPos := geometry.IntPoint{X: int(pycompat.Round(pos.X)), Y: int(pycompat.Round(pos.Y))}
		t.Position = resPos
		t.Motion = nil
		a.EmitPacket(EncodeStopMove(a.SceneID, uint32(t.ID), int16(resPos.X), int16(resPos.Y)))
		if forcedUntil > nowMS && forcedUntil == motion.End.AtMS {
			t.ForcedUntil.Set(nowMS)
		}
	} else if motion != nil && (motion.Kind != 0 || forcedUntil > nowMS) && motion.End.AtMS > nowMS {
		cur := t.PositionAt(nowMS)
		stopped := t.StopPosition(a, nowMS, false)
		curInt := geometry.IntPoint{X: int(pycompat.Round(cur.X)), Y: int(pycompat.Round(cur.Y))}
		if stopped != curInt {
			t.Position = stopped
			t.Motion = nil
			a.EmitPacket(EncodeStopMove(a.SceneID, uint32(t.ID), int16(stopped.X), int16(stopped.Y)))
		}
	}
	if interrupt {
		t.Behavior.Interrupt(a, t, "displacement", nowMS)
	}
	cur := t.PositionAt(nowMS)
	return geometry.IntPoint{X: int(pycompat.Round(cur.X)), Y: int(pycompat.Round(cur.Y))}
}

// PositionAt computes the interpolated actor position at nowMS matching tank_actions.position_at.
func (t *TankActor) PositionAt(nowMS int64) geometry.Point {
	if t.Motion == nil {
		return geometry.Point{X: float64(t.Position.X), Y: float64(t.Position.Y)}
	}
	begin := t.Motion.Begin.AtMS
	end := t.Motion.End.AtMS
	denom := float64(max64(1, end-begin))
	f := math.Min(1.0, math.Max(0.0, float64(nowMS-begin)/denom))
	pt := geometry.PointAt(t.Motion.Start, t.Motion.Dest, f)
	return geometry.Point{
		X: float64(pycompat.Round(pt.X)),
		Y: float64(pycompat.Round(pt.Y)),
	}
}

// SetMotion configures linear movement from start toward dest clipped to map bounds and walls.
func (t *TankActor) SetMotion(a *Arena, start, dest geometry.Point, speed float64, dir, kind uint8, nowMS int64) int64 {
	if t.InStasis(nowMS) || speed <= 0 {
		dest = start
	}
	clamped := a.Map.ClampTankPosition(start)
	clipped := a.ClipMotion(geometry.Point{X: float64(clamped.X), Y: float64(clamped.Y)}, dest, nowMS)
	startPt := geometry.Point{X: float64(clamped.X), Y: float64(clamped.Y)}
	destPt := geometry.Point{X: float64(clipped.X), Y: float64(clipped.Y)}
	dist := geometry.Dist(startPt, destPt)
	denomSpeed := math.Max(1.0, speed)
	duration := max64(1, pycompat.Round(dist*1000.0/denomSpeed))

	var beginDL, endDL Deadline
	beginDL.Set(nowMS)
	endDL.Set(nowMS + duration)
	t.Position = clipped
	t.Motion = &MotionState{
		Start:     startPt,
		Dest:      destPt,
		Begin:     beginDL,
		End:       endDL,
		Speed:     speed,
		Direction: dir,
		Kind:      kind,
	}
	scene := a.QueueSceneUpdate()
	scene.Moves = append(scene.Moves, MoveEvent{
		Owner:     uint32(t.ID),
		X:         roundToInt16(startPt.X),
		Y:         roundToInt16(startPt.Y),
		Speed:     roundToInt16(speed),
		Direction: dir,
		Kind:      kind,
	})
	return duration
}

// StopPosition stops active motion at the current clipped position and optionally emits S1554.
func (t *TankActor) StopPosition(a *Arena, nowMS int64, emitStop bool) geometry.IntPoint {
	return t.StopPositionAt(a, nowMS, t.PositionAt(nowMS), emitStop)
}

// StopPositionAt stops active motion clipped from origin toward posPt and optionally emits S1554.
func (t *TankActor) StopPositionAt(a *Arena, nowMS int64, posPt geometry.Point, emitStop bool) geometry.IntPoint {
	origin := posPt
	if t.Motion != nil {
		origin = t.Motion.Start
	}
	clipped := a.ClipMotion(origin, posPt, nowMS)
	t.Position = clipped
	t.Motion = nil
	if emitStop {
		a.EmitPacket(EncodeStopMove(a.SceneID, uint32(t.ID), int16(clipped.X), int16(clipped.Y)))
	}
	return clipped
}

// AddMP adjusts MP clamped within [0, MaxMP] and emits scene MP update if changed or forced.
func (t *TankActor) AddMP(a *Arena, delta int, forceEmit bool) {
	if !t.Alive || t.NoelBoxID != 0 {
		return
	}
	old := t.MP
	next := max(0, min(t.MaxMP, old+delta))
	t.MP = next
	if forceEmit || next != old {
		a.QueueSceneUpdate().MP = append(a.QueueSceneUpdate().MP, ValueEvent{
			Owner: uint32(t.ID),
			Value: int32(next),
		})
	}
}

// Cleanse removes all harmful buffs (iAspect == "-1" or cleansable marks) from t.
func (t *TankActor) Cleanse(a *Arena, nowMS int64) {
	for _, b := range t.Buffs.Values() {
		cleanse := b.TemplateID == 344207 || b.TemplateID == 344211 || b.TemplateID == 368305 || b.TemplateID == 368405
		if !cleanse && a.Catalog != nil {
			if row, err := a.Catalog.TableRow("BuffTemplate_table.xml", map[string]string{"nBuffId": strconv.Itoa(b.TemplateID)}); err == nil {
				cleanse = strings.TrimSpace(row["iAspect"]) == "-1"
			}
		}
		if cleanse {
			t.RemoveBuff(a, b.InstID, nowMS)
		}
	}
}

// FreezeCooldowns advances active cooldown deadlines by deltaMS (used during stasis holds).
func (t *TankActor) FreezeCooldowns(deltaMS int64) {
	if deltaMS == 0 {
		return
	}
	for _, cs := range t.Cooldowns.Values() {
		if cs.End.Active {
			cs.End.Shift(deltaMS)
		}
		if cs.NextCharge.Active {
			cs.NextCharge.Shift(deltaMS)
		}
		if cs.Gap.Active {
			cs.Gap.Shift(deltaMS)
		}
	}
}

// InStasis reports whether this actor is currently in stasis (via StasisProvider, NoelBox hold, or buff 357402).
func (t *TankActor) InStasis(nowMS int64) bool {
	if t.NoelBoxID != 0 {
		return true
	}
	if sp, ok := t.Behavior.(StasisProvider); ok && sp.InStasis(nowMS) {
		return true
	}
	return t.HasBuff(357402, nowMS)
}

// HasBuff reports whether an active buff instance matches templateID at nowMS.
func (t *TankActor) HasBuff(templateID int, nowMS int64) bool {
	for _, b := range t.Buffs.Values() {
		if b.TemplateID == templateID && b.End.Active && b.End.AtMS > nowMS {
			return true
		}
	}
	return false
}

// BuffTypes collects active effect type codes across buffs on this actor at nowMS.
func (t *TankActor) BuffTypes(a *Arena, nowMS int64) map[int]struct{} {
	if t.Buffs.Len() == 0 {
		return nil
	}
	var types map[int]struct{}
	for _, b := range t.Buffs.Values() {
		if !b.End.Active || b.End.AtMS <= nowMS {
			continue
		}
		if b.EffectType != 0 {
			if types == nil {
				types = make(map[int]struct{}, 4)
			}
			types[b.EffectType] = struct{}{}
		}
		for _, et := range b.EffectTypes {
			if et != 0 {
				if types == nil {
					types = make(map[int]struct{}, 4)
				}
				types[et] = struct{}{}
			}
		}
		if b.EffectType == 0 && len(b.EffectTypes) == 0 && !b.xmlCached && a.Catalog != nil {
			b.populateXMLCache(a)
			if b.EffectType != 0 {
				if types == nil {
					types = make(map[int]struct{}, 4)
				}
				types[b.EffectType] = struct{}{}
			}
		}
	}
	return types
}

func (b *BuffInstance) populateXMLCache(a *Arena) {
	b.xmlCached = true
	if a == nil || a.Catalog == nil {
		return
	}
	row, err := a.Catalog.TableRow("BuffTemplate_table.xml", map[string]string{"nBuffId": strconv.Itoa(b.TemplateID)})
	if err != nil {
		return
	}
	if b.EffectType == 0 {
		b.EffectType, _ = strconv.Atoi(strings.TrimSpace(row["nEffectType"]))
	}
	if b.TypeParam == 0 {
		b.TypeParam, _ = strconv.Atoi(strings.TrimSpace(row["nTypeParam"]))
	}
	if b.EffectType == 201 {
		b.xmlEffValA = parseDecOrZero(row["fEffectValA"])
		b.xmlStackAdd = parseDecOrZero(row["iStackAdd"])
		if ct, err := strconv.ParseInt(strings.TrimSpace(row["iCoolTime"]), 10, 64); err == nil && ct > 0 {
			b.xmlCoolTime = ct
		}
		if strings.TrimSpace(row["fTimeEffectValA"]) != "" {
			b.xmlTimeValA = parseDecOrZero(row["fTimeEffectValA"])
			b.xmlHasTimeA = true
		}
	}
}

// IsUntargetable reports whether this actor cannot be directly targeted.
func (t *TankActor) IsUntargetable(a *Arena, nowMS int64) bool {
	if !t.Alive || t.InStasis(nowMS) || t.UntargetableFlag {
		return true
	}
	return t.Behavior.IsUntargetable(a, t, nowMS)
}

// IsAreaTargetable reports whether area skills can hit this actor.
func (t *TankActor) IsAreaTargetable(a *Arena, nowMS int64) bool {
	if !t.Alive || t.InStasis(nowMS) {
		return false
	}
	return t.Behavior.IsAreaTargetable(a, t, nowMS)
}

// CCImmune reports whether this actor resists hard crowd control (or slows when slow=true).
func (t *TankActor) CCImmune(a *Arena, slow bool, nowMS int64) bool {
	if t.HasBuff(311313, nowMS) || t.HasBuff(510711, nowMS) {
		return true
	}
	if !slow {
		types := t.BuffTypes(a, nowMS)
		if _, ok := types[54]; ok {
			return true
		}
	}
	return t.Behavior.CCImmune(a, t, slow, nowMS)
}

// DamageImmune reports whether this actor ignores incoming damage of school.
func (t *TankActor) DamageImmune(a *Arena, src *TankActor, opts DamageOptions, nowMS int64) bool {
	if t.DamageImmuneFlag || t.HasBuff(511202, nowMS) ||
		t.HasBuff(330132, nowMS) || t.HasBuff(353121, nowMS) || t.HasBuff(327222, nowMS) ||
		(opts.School == combatmath.SchoolPhysical && t.HasBuff(332205, nowMS)) ||
		(opts.School == combatmath.SchoolEnergy && t.HasBuff(333301, nowMS)) ||
		(opts.School == combatmath.SchoolTrue && t.HasBuff(330305, nowMS)) {
		return true
	}
	return t.Behavior.DamageImmune(a, t, src, opts, nowMS)
}

// Blocked reports whether action ("move" or "attack") is blocked by stasis, stun, charm, or root.
func (t *TankActor) Blocked(a *Arena, action string, nowMS int64) bool {
	if !t.Alive || t.InStasis(nowMS) {
		return true
	}
	if (action == "attack" || action == "basic") && a.ForcedBasicActor == t.ID {
		return false
	}
	types := t.BuffTypes(a, nowMS)
	if _, stun := types[30]; stun {
		return true
	}
	if _, charm := types[62]; charm {
		return true
	}
	if action == "move" {
		if t.ForcedUntil.Active && nowMS < t.ForcedUntil.AtMS {
			return true
		}
		if _, root := types[36]; root {
			return true
		}
	}
	return t.Behavior.Blocked(a, t, action, nowMS)
}

// SkillSealed reports whether slot is silenced or sealed at nowMS.
func (t *TankActor) SkillSealed(a *Arena, slot int, nowMS int64) bool {
	if !t.Alive || t.InStasis(nowMS) {
		return true
	}
	slotBit := map[int]int{0: 1, 1: 2, 2: 4, 10: 8}[slot]
	for _, b := range t.Buffs.Values() {
		if !b.End.Active || b.End.AtMS <= nowMS {
			continue
		}
		if !b.xmlCached && a.Catalog != nil {
			b.populateXMLCache(a)
		}
		eff := b.EffectType
		if eff != 66 && (eff != 35 || slot == 0) {
			continue
		}
		mask := 0
		if a != nil && a.Catalog != nil {
			if row, err := a.Catalog.TableRow("BuffTemplate_table.xml", map[string]string{"nBuffId": strconv.Itoa(b.TemplateID)}); err == nil && row != nil {
				mask, _ = strconv.Atoi(strings.TrimSpace(row["fEffectValB"]))
			}
		}
		if mask == 0 || (mask&slotBit) != 0 {
			return true
		}
	}
	return false
}

// Speed returns the effective movement speed in px/s at nowMS matching tank_actions._speed.
func (t *TankActor) Speed(a *Arena, nowMS int64) float64 {
	if !t.Alive || t.InStasis(nowMS) {
		return 0
	}
	types := t.BuffTypes(a, nowMS)
	if _, root := types[36]; root || t.HasBuff(366801, nowMS) {
		return 0
	}
	base := float64(statIntOrDefault(t.Stats, "iSpeed", 180))
	bonusSum := 0.0
	slowMin := 0.0
	flat := 0.0
	for _, b := range t.Buffs.Values() {
		if !b.End.Active || b.End.AtMS <= nowMS {
			continue
		}
		if b.TemplateID == 30106 {
			flat += 72
			continue
		}
		var delta *apd.Decimal
		if b.SpeedDelta != nil {
			delta = b.SpeedDelta
		} else {
			if !b.xmlCached && a.Catalog != nil {
				b.populateXMLCache(a)
			}
			if b.TemplateID == 362107 {
				delta = pycompat.MustDecimal("-0.5")
			} else if b.EffectType == 201 && (b.TypeParam == 11 || b.TemplateID == 381203) && b.TemplateID != 358607 {
				val := cloneDecimal(b.xmlEffValA)
				if b.Stacks > 1 && b.xmlStackAdd != nil {
					var mul apd.Decimal
					_ = a.DecCtx.Mul(&mul, b.xmlStackAdd, pycompat.DecimalFromInt(int64(b.Stacks-1)))
					_ = a.DecCtx.Add(val, val, &mul)
				}
				if b.xmlCoolTime > 0 && b.xmlHasTimeA && b.Started.Active {
					steps := (nowMS - b.Started.AtMS) / b.xmlCoolTime
					var deltaT, changed apd.Decimal
					_ = a.DecCtx.Mul(&deltaT, b.xmlTimeValA, pycompat.DecimalFromInt(steps))
					_ = a.DecCtx.Add(&changed, val, &deltaT)
					if val.Sign() > 0 && changed.Sign() < 0 {
						val = pycompat.DecimalFromInt(0)
					} else if val.Sign() < 0 && changed.Sign() > 0 {
						val = pycompat.DecimalFromInt(0)
					} else {
						*val = changed
					}
				}
				delta = val
			}
		}
		if delta == nil {
			continue
		}
		v, err := strconv.ParseFloat(delta.Text('f'), 64)
		if err != nil {
			continue
		}
		if v < 0 {
			if v < slowMin {
				slowMin = v
			}
		} else {
			bonusSum += v
		}
	}
	if attrDelta := t.Behavior.AttrBonus(a, t, 11, nowMS); attrDelta != nil {
		if v, err := strconv.ParseFloat(attrDelta.Text('f'), 64); err == nil {
			if v < 0 && v < slowMin {
				slowMin = v
			} else if v > 0 {
				bonusSum += v
			}
		}
	}
	mult := math.Max(0, 1.0+bonusSum+slowMin)
	speed := float64(pycompat.Round(math.Max(0, base*mult+flat)))
	if ov, ok := t.Behavior.(interface {
		SpeedOverride(*Arena, *TankActor, int64) (float64, bool)
	}); ok {
		if v, active := ov.SpeedOverride(a, t, nowMS); active {
			return v
		}
	}
	return t.Behavior.Speed(a, t, speed, nowMS)
}

var nonBuffedLoanTemplates = map[int]struct{}{
	416412: {}, 416413: {}, 416415: {}, 416416: {}, 388112: {}, 336106: {},
	344207: {}, 358923: {}, 305110: {}, 305111: {}, 305112: {}, 305314: {},
	381203: {}, 381204: {}, 391103: {}, 391104: {}, 391105: {}, 330122: {},
}

// AttrBonus aggregates XML effect-201 buff modifiers and Behavior.AttrBonus across attributes.
func (t *TankActor) AttrBonus(a *Arena, attrs []int, nowMS int64) *apd.Decimal {
	total := pycompat.DecimalFromInt(0)
	hasAttr := func(param int) bool {
		for _, attr := range attrs {
			if attr == param {
				return true
			}
		}
		return false
	}
	for _, attr := range attrs {
		if b := t.Behavior.AttrBonus(a, t, attr, nowMS); b != nil {
			_ = a.DecCtx.Add(total, total, b)
		}
	}
	for _, b := range t.Buffs.Values() {
		if !b.End.Active || b.End.AtMS <= nowMS {
			continue
		}
		if _, skip := nonBuffedLoanTemplates[b.TemplateID]; skip {
			continue
		}
		if b.TemplateID == 358607 && !hasAttr(10) {
			continue
		}
		if b.FireIntervalDelta != nil && hasAttr(10) {
			_ = a.DecCtx.Add(total, total, b.FireIntervalDelta)
			continue
		}
		if !b.xmlCached && a.Catalog != nil {
			b.populateXMLCache(a)
		}
		if b.EffectType != 201 {
			continue
		}
		param := b.TypeParam
		if b.TemplateID == 358607 {
			param = 10
		}
		if !hasAttr(param) {
			continue
		}
		amt := cloneDecimal(b.xmlEffValA)
		if b.Stacks > 1 && b.xmlStackAdd != nil {
			var mul apd.Decimal
			_ = a.DecCtx.Mul(&mul, b.xmlStackAdd, pycompat.DecimalFromInt(int64(b.Stacks-1)))
			_ = a.DecCtx.Add(amt, amt, &mul)
		}
		if b.xmlCoolTime > 0 && b.xmlHasTimeA && b.Started.Active {
			steps := (nowMS - b.Started.AtMS) / b.xmlCoolTime
			var deltaT, changed apd.Decimal
			_ = a.DecCtx.Mul(&deltaT, b.xmlTimeValA, pycompat.DecimalFromInt(steps))
			_ = a.DecCtx.Add(&changed, amt, &deltaT)
			if amt.Sign() > 0 && changed.Sign() < 0 {
				amt = pycompat.DecimalFromInt(0)
			} else if amt.Sign() < 0 && changed.Sign() > 0 {
				amt = pycompat.DecimalFromInt(0)
			} else {
				*amt = changed
			}
		}
		_ = a.DecCtx.Add(total, total, amt)
	}
	return total
}

// FireIntervalMS computes the current basic-attack cooldown in ms matching tank_actions.fire_interval.
func (t *TankActor) FireIntervalMS(a *Arena, nowMS int64) int64 {
	baseMS := statIntOrDefault(t.Stats, "iFireInterv", 1000)
	bonus := t.AttrBonus(a, []int{10}, nowMS)
	var factor, quo apd.Decimal
	_ = a.DecCtx.Add(&factor, pycompat.DecimalFromInt(1), bonus)
	minFactor := pycompat.MustDecimal("0.01")
	if factor.Cmp(minFactor) < 0 {
		factor.Set(minFactor)
	}
	if err := a.DecCtx.Quo(&quo, pycompat.DecimalFromInt(baseMS), &factor); err != nil {
		return baseMS
	}
	f, err := strconv.ParseFloat(quo.Text('f'), 64)
	if err != nil {
		return baseMS
	}
	return max64(1, pycompat.Round(f))
}

// CombatStat computes an effective offensive or defensive stat using combatmath.Stat + StatLoanProvider.
func (t *TankActor) CombatStat(a *Arena, key string, nowMS int64) *apd.Decimal {
	base := statDecimalOrDefault(t.Stats, key, "0")
	var pctAdds []*apd.Decimal
	if attrs := combatStatAttrs(key); len(attrs) > 0 {
		pctAdds = append(pctAdds, t.AttrBonus(a, attrs, nowMS))
	}
	var flatPost []*apd.Decimal
	if provider, ok := t.Behavior.(StatLoanProvider); ok {
		if delta := provider.StatLoanDelta(key, nowMS); delta != nil {
			flatPost = append(flatPost, delta)
		}
	}
	for _, other := range a.ActorsInOrder() {
		if ext, ok := other.Behavior.(TargetStatLoanProvider); ok {
			if delta := ext.TargetStatLoanDelta(t, key, nowMS); delta != nil {
				flatPost = append(flatPost, delta)
			}
		}
	}
	var lower *apd.Decimal
	if key != "iArmor" && key != "iEgArmor" {
		lower = pycompat.DecimalFromInt(0)
	}
	val, err := a.Calc.Stat(combatmath.StatInput{
		Base:       base,
		PercentAdd: pctAdds,
		FlatPost:   flatPost,
		LowerBound: lower,
	})
	if err != nil {
		return base
	}
	return val
}

// ApplyBuff installs or refreshes a buff on t, schedules expiry, emits S1558, and syncs speed.
func (t *TankActor) ApplyBuff(a *Arena, spec BuffSpec, nowMS int64) (*BuffInstance, bool) {
	if !t.Alive || t.InStasis(nowMS) {
		return nil, false
	}
	if t.Behavior.RejectBuff(a, t, spec, nowMS) {
		return nil, false
	}
	effectType := spec.EffectType
	durationMS := spec.DurationMS
	stacksMax := 1
	harmful := spec.Harmful
	if src, ok := a.Actor(spec.SourceID); ok && src.Camp != t.Camp {
		harmful = true
	}
	isSlow := spec.SpeedDelta != nil && spec.SpeedDelta.Negative
	if a.Catalog != nil {
		if row, err := a.Catalog.TableRow("BuffTemplate_table.xml", map[string]string{"nBuffId": strconv.Itoa(spec.TemplateID)}); err == nil {
			if effectType == 0 {
				effectType, _ = strconv.Atoi(strings.TrimSpace(row["nEffectType"]))
			}
			if !spec.HasDuration {
				durationMS, _ = strconv.ParseInt(strings.TrimSpace(row["iPersistTime"]), 10, 64)
			}
			if sc, err := strconv.Atoi(strings.TrimSpace(row["iStackCount"])); err == nil && sc > 0 {
				stacksMax = sc
			}
			if effectType == 201 && strings.TrimSpace(row["nTypeParam"]) == "11" {
				if val := parseDecOrZero(row["fEffectValA"]); val.Sign() < 0 {
					isSlow = true
				}
			}
		}
	}
	if spec.TemplateID == 327113 {
		stacksMax = 6
	}
	isCC := spec.IsCC || effectType == 30 || effectType == 35 || effectType == 36 || effectType == 39 || effectType == 62 || effectType == 66 || effectType == 88 || spec.TemplateID == 357402 || spec.TemplateID == 381203
	if harmful && (isCC || isSlow) && t.CCImmune(a, isSlow && !isCC, nowMS) {
		return nil, false
	}

	var existing *BuffInstance
	for _, b := range t.Buffs.Values() {
		if b.TemplateID == spec.TemplateID {
			existing = b
			break
		}
	}
	stacks := 1
	if spec.HasStacks {
		stacks = max(1, min(stacksMax, spec.Stacks))
	} else if existing != nil && existing.End.Active && existing.End.AtMS > nowMS {
		stacks = min(stacksMax, existing.Stacks+1)
	}
	instID := a.NewObjectID(ObjectTypeBuff)
	version := t.BuffVersions[spec.TemplateID] + 1
	if existing != nil {
		a.EmitPacket(EncodeBuffRemove(uint32(t.ID), existing.InstID))
		t.Buffs.Delete(existing.InstID)
	}
	var started, end Deadline
	started.Set(nowMS)
	if durationMS >= 0 {
		end.Set(nowMS + durationMS)
	} else {
		end.Set(math.MaxInt64)
	}
	t.BuffVersions[spec.TemplateID] = version
	t.BuffSources[spec.TemplateID] = spec.SourceID
	inst := &BuffInstance{
		InstID:            instID,
		TemplateID:        spec.TemplateID,
		SourceID:          spec.SourceID,
		Stacks:            stacks,
		Version:           version,
		EffectType:        effectType,
		EffectTypes:       append([]int(nil), spec.EffectTypes...),
		TypeParam:         spec.TypeParam,
		Started:           started,
		End:               end,
		SpeedDelta:        spec.SpeedDelta,
		FireIntervalDelta: spec.FireIntervalDelta,
		DamageReduction:   spec.DamageReduction,
		OnExpire:          spec.OnExpire,
	}
	t.Buffs.Set(instID, inst)
	if a.Catalog != nil {
		inst.populateXMLCache(a)
	}
	if durationMS >= 0 {
		targetID := t.ID
		a.Queue(end.AtMS, func(ar *Arena, curMS int64) {
			curTarget, ok := ar.Actor(targetID)
			if !ok {
				return
			}
			curInst, ok := curTarget.Buffs.Get(instID)
			if !ok || (curInst.End.Active && curInst.End.AtMS > curMS) {
				return
			}
			curTarget.removeBuff(ar, instID, curMS, true)
		})
	}
	dur32 := uint32(max64(0, durationMS))
	a.EmitPacket(EncodeBuffAdd(uint32(t.ID), uint32(spec.TemplateID), instID, uint8(min(255, stacks)), uint32(spec.SourceID), dur32))

	if effectType == 30 || effectType == 36 || spec.TemplateID == 357402 {
		pos := t.StopPosition(a, nowMS, false)
		a.QueueSceneUpdate().Moves = append(a.QueueSceneUpdate().Moves, MoveEvent{
			Owner:     uint32(t.ID),
			X:         int16(pos.X),
			Y:         int16(pos.Y),
			Speed:     0,
			Direction: 8,
			Kind:      5,
		})
		if effectType == 30 || spec.TemplateID == 357402 {
			t.Behavior.Interrupt(a, t, "cc", nowMS)
		}
	}
	t.SyncSpeed(a, nowMS)
	if harmful && isCC {
		src, _ := a.Actor(spec.SourceID)
		t.Behavior.OnControl(a, t, src, inst, nowMS)
	}
	return inst, true
}

// RemoveBuff deletes buff instID, emits S1559, triggers expiration/remove hooks, and syncs speed.
func (t *TankActor) RemoveBuff(a *Arena, instID uint32, nowMS int64) bool {
	return t.removeBuff(a, instID, nowMS, false)
}

func (t *TankActor) removeBuff(a *Arena, instID uint32, nowMS int64, expired bool) bool {
	inst, ok := t.Buffs.Get(instID)
	if !ok {
		return false
	}
	t.Buffs.Delete(instID)
	if !expired {
		t.BuffVersions[inst.TemplateID]++
	}
	a.EmitPacket(EncodeBuffRemove(uint32(t.ID), instID))
	shieldKey := strconv.Itoa(inst.TemplateID)
	removedShield := false
	kept := t.Shields[:0]
	for _, s := range t.Shields {
		if s.ShieldID == shieldKey {
			removedShield = true
			continue
		}
		kept = append(kept, s)
	}
	t.Shields = kept
	if removedShield {
		a.QueueSceneUpdate().Shields = append(a.QueueSceneUpdate().Shields, ValueEvent{
			Owner: uint32(t.ID),
			Value: t.activeShieldCeil(a.DecCtx, nowMS),
		})
	}
	if inst.OnExpire != nil {
		inst.OnExpire(a, t, inst)
	}
	t.Behavior.RemoveBuff(a, t, inst, nowMS)
	t.SyncSpeed(a, nowMS)
	return true
}

// SyncSpeed emits S1560 attr updates whenever movement speed or fire interval changed.
func (t *TankActor) SyncSpeed(a *Arena, nowMS int64) {
	speed := int64(pycompat.Round(t.Speed(a, nowMS)))
	if speed != t.LastSpeed {
		t.LastSpeed = speed
		if speed == 0 && t.Alive {
			types := t.BuffTypes(a, nowMS)
			if _, has45 := types[45]; !has45 && !t.HasBuff(50353, nowMS) {
				if inst, ok := t.ApplyBuff(a, BuffSpec{TemplateID: 50353, SourceID: t.ID}, nowMS); ok && inst != nil {
					t.SpeedLockID = inst.InstID
				}
			}
			pos := t.PositionAt(nowMS)
			if t.Motion != nil && t.Motion.End.AtMS > nowMS {
				if t.Motion.Kind == 0 && t.ForcedUntil.Active && t.ForcedUntil.AtMS > nowMS {
					posInt := t.StopPosition(a, nowMS, false)
					pos = geometry.Point{X: float64(posInt.X), Y: float64(posInt.Y)}
				}
				a.EmitPacket(EncodeStopMove(a.SceneID, uint32(t.ID), roundToInt16(pos.X), roundToInt16(pos.Y)))
				if t.Motion.Kind == 0 {
					t.Position = geometry.IntPoint{X: int(pycompat.Round(pos.X)), Y: int(pycompat.Round(pos.Y))}
					t.Motion = nil
				}
			}
		}
		a.EmitPacket(EncodeAttrSync(t.AcctID, 1, int32(speed)))
	}
	if speed > 0 && t.SpeedLockID != 0 && (t.Motion == nil || t.Motion.End.AtMS <= nowMS) {
		lockID := t.SpeedLockID
		t.SpeedLockID = 0
		if cur, ok := t.Buffs.Get(lockID); ok && cur.TemplateID == 50353 {
			t.RemoveBuff(a, lockID, nowMS)
		}
	}
	interval := t.FireIntervalMS(a, nowMS)
	if interval != t.LastInterval {
		t.LastInterval = interval
		a.EmitPacket(EncodeAttrSync(t.AcctID, 4, int32(interval)))
	}
}

// AddBuffShield installs both a buff template and its linked damage shield matching tank_actions.add_shield.
func (t *TankActor) AddBuffShield(a *Arena, templateID int, amount *apd.Decimal, caster *TankActor, durationMS int64, hasDuration bool, nowMS int64) bool {
	if !t.Alive || t.InStasis(nowMS) || amount == nil {
		return false
	}
	adj := cloneDecimal(amount)
	if t.HasBuff(375309, nowMS) {
		var tmp apd.Decimal
		_ = a.DecCtx.Mul(&tmp, adj, pycompat.MustDecimal("0.5"))
		adj = &tmp
	}
	srcID := t.ID
	if caster != nil {
		srcID = caster.ID
	}
	prevVer := t.BuffVersion(templateID)
	inst, ok := t.ApplyBuff(a, BuffSpec{
		TemplateID:  templateID,
		SourceID:    srcID,
		DurationMS:  durationMS,
		HasDuration: hasDuration,
	}, nowMS)
	if !ok || inst == nil || t.BuffVersion(templateID) == prevVer {
		return false
	}
	dur := int64(-1)
	if inst.End.AtMS < math.MaxInt64 {
		dur = inst.End.AtMS - nowMS
	}
	_ = t.AddShield(a, strconv.Itoa(templateID), adj, combatmath.ShieldAll, dur, nowMS)
	return true
}

// AddShield installs a damage shield on t matching shieldID and emits scene Shield updates.
func (t *TankActor) AddShield(a *Arena, shieldID string, amount *apd.Decimal, school combatmath.ShieldSchool, durationMS, nowMS int64) error {
	if !t.Alive || t.InStasis(nowMS) || amount == nil {
		return nil
	}
	q, err := a.Calc.Quantize(amount)
	if err != nil {
		return err
	}
	expires := nowMS + durationMS
	if durationMS < 0 {
		expires = math.MaxInt64
	}
	replaced := false
	for i := range t.Shields {
		if t.Shields[i].ShieldID == shieldID {
			t.Shields[i] = combatmath.Shield{
				ShieldID:  shieldID,
				Remaining: q,
				School:    school,
				ExpiresMS: expires,
			}
			replaced = true
			break
		}
	}
	if !replaced {
		t.Shields = append(t.Shields, combatmath.Shield{
			ShieldID:  shieldID,
			Remaining: q,
			School:    school,
			ExpiresMS: expires,
		})
	}
	a.QueueSceneUpdate().Shields = append(a.QueueSceneUpdate().Shields, ValueEvent{
		Owner: uint32(t.ID),
		Value: t.activeShieldCeil(a.DecCtx, nowMS),
	})
	return nil
}

// ActiveShieldCeil returns ceil(sum of unexpired shields) matching combat_protocol shield packet formatting.
func (t *TankActor) ActiveShieldCeil(nowMS int64) int32 {
	return t.activeShieldCeil(pycompat.NewDecimalContext(), nowMS)
}

func (t *TankActor) activeShieldCeil(dc *pycompat.DecimalContext, nowMS int64) int32 {
	total := pycompat.DecimalFromInt(0)
	for _, s := range t.Shields {
		if s.ExpiresMS > nowMS && s.Remaining != nil {
			next := pycompat.DecimalFromInt(0)
			if err := dc.Add(next, total, s.Remaining); err == nil {
				total = next
			}
		}
	}
	ceilVal, err := dc.CeilInt64(total)
	if err != nil {
		return 0
	}
	return int32(ceilVal)
}

// RestoreHP applies healing through combatmath.Heal, commits HP, and emits scene HP + S1605 combat text.
func (t *TankActor) RestoreHP(a *Arena, raw *apd.Decimal, src *TankActor, nowMS int64) (combatmath.HealResult, error) {
	if !t.Alive || t.InStasis(nowMS) {
		return combatmath.HealResult{}, nil
	}
	if t.HasBuff(510610, nowMS) {
		return combatmath.HealResult{}, nil
	}
	amount := raw
	if t.HasBuff(510901, nowMS) {
		var tmp apd.Decimal
		_ = a.DecCtx.Mul(&tmp, amount, pycompat.MustDecimal("1.3"))
		amount = &tmp
	}
	healBonus := t.AttrBonus(a, []int{21}, nowMS)
	mult := pycompat.DecimalFromInt(1)
	if healBonus != nil && healBonus.Sign() != 0 {
		var tmp apd.Decimal
		_ = a.DecCtx.Add(&tmp, mult, healBonus)
		if tmp.Sign() < 0 {
			mult = pycompat.DecimalFromInt(0)
		} else {
			mult = &tmp
		}
	}
	var scaled apd.Decimal
	_ = a.DecCtx.Mul(&scaled, amount, mult)
	var wounds []*apd.Decimal
	for _, tmpl := range []int{
		343111, 343112, 343113, 343114, 343115, 343116, 343117, 343118, 343119, 343120,
		364102, 364105, 364106, 364107, 334111, 368102, 368311,
		305100, 305101, 305102, 305301, 380121, 380122, 380123, 380124, 380125,
	} {
		if t.HasBuff(tmpl, nowMS) {
			wounds = append(wounds, pycompat.MustDecimal("0.3"))
			break
		}
	}
	res, err := a.Calc.Heal(combatmath.HealInput{
		Raw:             &scaled,
		HP:              t.HP,
		MaxHP:           t.MaxHP,
		WoundReductions: wounds,
	})
	if err != nil {
		return combatmath.HealResult{}, err
	}
	if res.EffectiveHeal != nil && res.EffectiveHeal.Sign() > 0 {
		t.CommitHP(a, res.HPAfter, src, false, nowMS)
	}
	return res, nil
}

// CommitHP updates HP atomically, emits S1605 combat text and scene HP, and handles death/respawn transitions.
func (t *TankActor) CommitHP(a *Arena, nextHP *apd.Decimal, src *TankActor, critical bool, nowMS int64) {
	if a.finished {
		return
	}
	qNext, err := a.Calc.Quantize(nextHP)
	if err != nil {
		return
	}
	if qNext.Cmp(t.MaxHP) >= 0 {
		qNext = cloneDecimal(t.MaxHP)
	}
	if qNext.Sign() < 0 {
		qNext = pycompat.DecimalFromInt(0)
	}
	before := t.HP
	t.HP = qNext

	beforeCeil, _ := a.DecCtx.CeilInt64(before)
	afterCeil, _ := a.DecCtx.CeilInt64(qNext)
	delta := afterCeil - beforeCeil
	if delta != 0 {
		var fury uint8
		if critical && delta < 0 {
			fury = 1
		}
		creditID := uint32(t.ID)
		if src != nil {
			creditID = uint32(src.ID)
		}
		a.EmitPacket(EncodeCombatText(uint32(t.ID), int32(delta), fury, creditID))
	}
	a.QueueSceneUpdate().HP = append(a.QueueSceneUpdate().HP, ValueEvent{
		Owner: uint32(t.ID),
		Value: int32(afterCeil),
	})
	t.Behavior.CommitHP(a, t, before, qNext, src, nowMS)
	if a.onActorHP != nil {
		a.onActorHP(a, t, before, src, nowMS)
	}

	if before.Sign() > 0 && qNext.IsZero() {
		t.handleDeath(a, src, nowMS)
	}
}

func (t *TankActor) handleDeath(a *Arena, killer *TankActor, nowMS int64) {
	t.Alive = false
	t.Deaths++
	if killer != nil && killer.Camp != t.Camp {
		killer.Kills++
	}
	t.Motion = nil
	t.Behavior.Interrupt(a, t, "death", nowMS)
	for _, b := range t.Buffs.Values() {
		a.EmitPacket(EncodeBuffRemove(uint32(t.ID), b.InstID))
		t.Buffs.Delete(b.InstID)
	}
	t.Shields = nil
	a.QueueSceneUpdate().Shields = append(a.QueueSceneUpdate().Shields, ValueEvent{
		Owner: uint32(t.ID),
		Value: 0,
	})
	t.Behavior.OnDeath(a, t, killer, nowMS)
	for _, actor := range a.ActorsInOrder() {
		if actor.ID != t.ID {
			actor.Behavior.OnTargetDeath(a, actor, t, nowMS)
		}
	}
	if a.onActorDeath != nil {
		a.onActorDeath(a, t, killer, nowMS)
	}
	a.evaluateMatchEnd(nowMS)
	if !a.finished && t.RespawnDelayMS > 0 && !t.IsSummon {
		gen := t.Generation
		delay := t.RespawnDelayMS
		t.RespawnAt.Set(nowMS + delay)
		targetID := t.ID
		a.Queue(nowMS+delay, func(ar *Arena, curMS int64) {
			cur, ok := ar.Actor(targetID)
			if !ok || cur.Alive || cur.Generation != gen {
				return
			}
			cur.Respawn(ar, curMS)
		})
		if !t.IsNPC {
			a.EmitPacket(EncodeRespawnDelay(t.AcctID, int32(delay)))
		}
	}
}

// Respawn restores actor HP/position at its spawn point and clears temporary death state.
func (t *TankActor) Respawn(a *Arena, nowMS int64) {
	if a.finished {
		return
	}
	t.Generation++
	t.Alive = true
	t.HP = cloneDecimal(t.MaxHP)
	t.Position = t.Spawn
	t.Motion = nil
	t.ForcedUntil.Clear()
	t.RespawnAt.Clear()
	t.Shields = nil
	afterCeil, _ := a.DecCtx.CeilInt64(t.HP)
	a.QueueSceneUpdate().HP = append(a.QueueSceneUpdate().HP, ValueEvent{
		Owner: uint32(t.ID),
		Value: int32(afterCeil),
	})
	t.Behavior.OnSpawn(a, t, nowMS)
}

// Damage computes armor/shield/lethal mitigation via combatmath and commits the hit onto target.
func (t *TankActor) Damage(a *Arena, target *TankActor, raw *apd.Decimal, opts DamageOptions, nowMS int64) (HitOutcome, error) {
	if a.finished || target == nil || !target.Alive || target.InStasis(nowMS) {
		return HitOutcome{}, nil
	}
	if !opts.AllowFriendly && target.Camp == t.Camp {
		return HitOutcome{}, nil
	}
	school := opts.School
	if school == "" {
		school = combatmath.SchoolPhysical
	}
	armorKey, penKey := "iArmor", "iCentesis"
	if school != combatmath.SchoolPhysical {
		armorKey, penKey = "iEgArmor", "iEgCtsis"
	}
	armor := pycompat.DecimalFromInt(0)
	if !opts.IgnoreArmor {
		armor = target.CombatStat(a, armorKey, nowMS)
	}
	penFlat := opts.PenetrationFlat
	if penFlat == nil {
		penFlat = t.CombatStat(a, penKey, nowMS)
	}
	sourceBonus := opts.OutgoingBonus
	if behBonus := t.Behavior.DamageBonus(a, t, target, opts, nowMS); behBonus != nil {
		sourceBonus = behBonus
	}
	reductions := append([]*apd.Decimal(nil), opts.Reductions...)
	if !opts.IgnoreReductions && !target.HasBuff(306341, nowMS) {
		if target.HasBuff(330305, nowMS) {
			reductions = append(reductions, pycompat.MustDecimal("0.99"))
		}
		if !opts.Basic && target.HasBuff(331224, nowMS) {
			reductions = append(reductions, pycompat.MustDecimal("0.5"))
		}
		if school == combatmath.SchoolEnergy && target.HasBuff(363309, nowMS) {
			reductions = append(reductions, pycompat.MustDecimal("0.5"))
		}
		if opts.Basic && target.HasBuff(322214, nowMS) {
			reductions = append(reductions, pycompat.MustDecimal("0.25"))
		}
		if target.HasBuff(322305, nowMS) {
			reductions = append(reductions, pycompat.MustDecimal("0.5"))
		}
		if inst, ok := t.BuffByTemplate(340104, nowMS); ok && inst.SourceID == target.ID {
			reductions = append(reductions, pycompat.MustDecimal("0.25"))
		}
		if !opts.Basic && t.HasBuff(378302, nowMS) {
			reductions = append(reductions, pycompat.MustDecimal("0.5"))
		}
		if inst, ok := t.BuffByTemplate(388411, nowMS); ok && inst.SourceID == target.ID {
			reductions = append(reductions, pycompat.MustDecimal("0.25"))
		}
		if school == combatmath.SchoolPhysical {
			if inst, ok := t.BuffByTemplate(388112, nowMS); ok {
				var d apd.Decimal
				_ = a.DecCtx.Mul(&d, pycompat.MustDecimal("0.05"), pycompat.DecimalFromInt(int64(inst.Stacks)))
				reductions = append(reductions, &d)
			}
		}
		if opts.Basic && target.HasBuff(380401, nowMS) {
			reductions = append(reductions, pycompat.MustDecimal("0.5"))
		}
		if target.HasBuff(387302, nowMS) {
			reductions = append(reductions, pycompat.MustDecimal("0.25"))
		}
		if inst, ok := target.BuffByTemplate(387314, nowMS); ok {
			var d apd.Decimal
			_ = a.DecCtx.Mul(&d, pycompat.MustDecimal("0.05"), pycompat.DecimalFromInt(int64(max(1, inst.Stacks))))
			reductions = append(reductions, &d)
		}
		if !opts.Basic && target.HasBuff(389305, nowMS) {
			reductions = append(reductions, pycompat.MustDecimal("0.25"))
		}
	} else if target.HasBuff(306341, nowMS) || opts.IgnoreReductions {
		reductions = nil
	}
	reductionPct := opts.ReductionPct
	addArmorRed := func(val string) {
		if reductionPct == nil {
			reductionPct = pycompat.MustDecimal(val)
			return
		}
		var sum apd.Decimal
		_ = a.DecCtx.Add(&sum, reductionPct, pycompat.MustDecimal(val))
		reductionPct = &sum
	}
	if school == combatmath.SchoolPhysical {
		if target.HasBuff(306101, nowMS) {
			addArmorRed("0.2")
		}
		if target.HasBuff(306311, nowMS) {
			addArmorRed("0.4")
		}
	} else {
		if target.HasBuff(306102, nowMS) {
			addArmorRed("0.2")
		}
		if target.HasBuff(306321, nowMS) {
			addArmorRed("0.4")
		}
	}
	incomingBonus := opts.IncomingBonus
	addIncoming := func(val string) {
		if incomingBonus == nil {
			incomingBonus = pycompat.MustDecimal(val)
			return
		}
		var sum apd.Decimal
		_ = a.DecCtx.Add(&sum, incomingBonus, pycompat.MustDecimal(val))
		incomingBonus = &sum
	}
	if target.HasBuff(303305, nowMS) {
		addIncoming("0.3")
	}
	if target.HasBuff(510841, nowMS) {
		addIncoming("0.15")
	}
	if (target.HasBuff(381131, nowMS) && target.HasBuff(381132, nowMS)) ||
		(target.HasBuff(381412, nowMS) && target.HasBuff(381415, nowMS)) {
		addIncoming("0.1")
	}
	if target.HasBuff(321113, nowMS) {
		addIncoming("0.25")
	}
	if opts.Basic && target.HasBuff(379412, nowMS) {
		addIncoming("0.25")
	}
	if target.HasBuff(358505, nowMS) {
		addIncoming("0.15")
	}
	if opts.Basic && target.HasBuff(384337, nowMS) {
		addIncoming("0.5")
	}
	if opts.Basic && target.HasBuff(314101, nowMS) && target.MaxHP.Sign() > 0 {
		var missing, ratio, red apd.Decimal
		_ = a.DecCtx.Sub(&missing, target.MaxHP, target.HP)
		_ = a.DecCtx.Quo(&ratio, &missing, target.MaxHP)
		_ = a.DecCtx.Mul(&red, &ratio, pycompat.MustDecimal("-0.6"))
		if incomingBonus == nil {
			incomingBonus = &red
		} else {
			var sum apd.Decimal
			_ = a.DecCtx.Add(&sum, incomingBonus, &red)
			incomingBonus = &sum
		}
	}
	penPct := opts.PenetrationPct
	if attr34 := t.AttrBonus(a, []int{34}, nowMS); attr34 != nil && attr34.Sign() != 0 {
		if penPct != nil {
			sum := pycompat.DecimalFromInt(0)
			_ = a.DecCtx.Add(sum, penPct, attr34)
			penPct = sum
		} else {
			penPct = attr34
		}
	}
	if school == combatmath.SchoolPhysical && t.HasBuff(358913, nowMS) {
		base := pycompat.DecimalFromInt(0)
		if penPct != nil {
			base = penPct
		}
		var sub apd.Decimal
		_ = a.DecCtx.Sub(&sub, base, pycompat.MustDecimal("0.15"))
		penPct = &sub
	}
	if school == combatmath.SchoolPhysical && t.HasBuff(377121, nowMS) {
		base := pycompat.DecimalFromInt(0)
		if penPct != nil {
			base = penPct
		}
		var add apd.Decimal
		_ = a.DecCtx.Add(&add, base, pycompat.MustDecimal("0.5"))
		penPct = &add
	}
	if penPct != nil && penPct.Sign() < 0 {
		penPct = pycompat.DecimalFromInt(0)
	}
	amount, err := a.Calc.DamageAmount(combatmath.DamageInput{
		Raw:                       raw,
		School:                    school,
		Armor:                     armor,
		ArmorConstant:             opts.ArmorConstant,
		ReductionPct:              reductionPct,
		ReductionFlat:             opts.ReductionFlat,
		PenetrationPct:            penPct,
		PenetrationFlat:           penFlat,
		SourceConditionMultiplier: sourceBonus,
		OutgoingBonus:             nil,
		IncomingBonus:             incomingBonus,
		Reductions:                reductions,
		Critical:                  opts.Critical,
		CanCritical:               opts.CanCrit && school != combatmath.SchoolTrue,
		CriticalMultiplier:        opts.CriticalMultiplier,
		Immune:                    target.DamageImmune(a, t, opts, nowMS),
		InverseArmor:              opts.InverseArmor || (opts.Basic && t.HasBuff(379113, nowMS)),
	})
	if err != nil {
		return HitOutcome{}, err
	}
	amount = target.Behavior.LimitHit(a, target, amount, t, opts, nowMS)
	if target.Behavior.BlockHit(a, target, t, amount, opts, nowMS) {
		return HitOutcome{}, nil
	}

	shieldsArg := target.Shields
	if opts.BypassShield {
		shieldsArg = nil
	}
	res, err := a.Calc.ApplyDamage(amount, target.HP, shieldsArg, school, nowMS, nil)
	if err != nil {
		return HitOutcome{}, err
	}
	if opts.BypassShield {
		res.Shields = target.Shields
	}
	hpAfter := res.HPAfter
	killed := res.Killed
	if res.Killed {
		if clampedHP, prevented := target.Behavior.PreventLethalHit(a, target, res, t, opts, nowMS); prevented {
			hpAfter = clampedHP
			killed = false
		}
	}
	target.Shields = res.Shields
	if len(res.BrokenShieldIDs) > 0 || (res.ShieldAbsorbed != nil && res.ShieldAbsorbed.Sign() > 0) {
		a.QueueSceneUpdate().Shields = append(a.QueueSceneUpdate().Shields, ValueEvent{
			Owner: uint32(target.ID),
			Value: target.activeShieldCeil(a.DecCtx, nowMS),
		})
	}
	for _, sid := range res.BrokenShieldIDs {
		if tid, err := strconv.Atoi(sid); err == nil {
			target.RemoveBuffByTemplate(a, tid, nowMS)
		}
		target.Behavior.OnShieldBreak(a, target, sid, nowMS)
	}
	out := HitOutcome{
		Applied: true,
		Result:  res,
		Killed:  killed,
	}
	target.CommitHP(a, hpAfter, t, opts.Critical || opts.CriticalDisplay, nowMS)
	if opts.Lifesteal != nil && opts.Lifesteal.Sign() > 0 && res.HPLoss != nil && res.HPLoss.Sign() > 0 {
		var healAmt apd.Decimal
		if err := a.DecCtx.Mul(&healAmt, res.HPLoss, opts.Lifesteal); err == nil {
			_, _ = t.RestoreHP(a, &healAmt, t, nowMS)
		}
	}
	target.Behavior.OnDamage(a, target, t, out, opts, nowMS)
	t.Behavior.OnDamageDealt(a, t, target, out, opts, nowMS)
	if opts.Basic && out.Result.HPLoss != nil && out.Result.HPLoss.Sign() > 0 {
		target.Behavior.OnBasicDamage(a, target, t, out, nowMS)
	} else if !opts.Basic && out.Result.PotentialDamage != nil && out.Result.PotentialDamage.Sign() > 0 {
		target.Behavior.OnSkillDamage(a, target, t, out, opts, nowMS)
	}
	return out, nil
}

// Shoot spawns a linear or homing projectile packet (S1564 fires) and schedules 20ms flight ticks.
func (t *TankActor) Shoot(a *Arena, dest geometry.Point, opts ShootOptions, nowMS int64) *FlightProjectile {
	start := t.PositionAt(nowMS)
	if opts.Start != nil {
		start = *opts.Start
	}
	skillID := opts.SkillTemplate
	if skillID == 0 {
		skillID = t.BasicSkillID
	}
	durationMS := int64(600)
	flyRange := 480.0
	if a.Catalog != nil {
		if row, err := a.Catalog.TableRow("SkillTemplate_table.xml", map[string]string{"nId": strconv.Itoa(skillID)}); err == nil {
			if lt, err := strconv.ParseInt(strings.TrimSpace(row["iLifeTime"]), 10, 64); err == nil && lt > 0 {
				durationMS = lt
			}
			if fr, err := strconv.ParseFloat(strings.TrimSpace(row["iFlyRange"]), 64); err == nil && fr > 0 {
				flyRange = fr
			}
		}
	}
	attrID := 37
	if opts.Basic {
		attrID = 23
	}
	launchBonus := t.AttrBonus(a, []int{attrID}, nowMS)
	launchFactor := 1.0
	if lf, err := strconv.ParseFloat(launchBonus.Text('f'), 64); err == nil {
		launchFactor = math.Max(0.01, 1.0+lf)
	}
	speedMult := opts.SpeedMultiplier
	if speedMult <= 0 {
		speedMult = 1.0
	}
	speedMult *= launchFactor
	rangeMult := opts.RangeMultiplier
	if rangeMult <= 0 {
		rangeMult = 1.0
	}
	speed := math.Max(1.0, float64(pycompat.Round(flyRange*1000.0/float64(durationMS)*speedMult)))
	endPt := dest
	if opts.FixedDest {
		dist := geometry.Dist(start, dest)
		speed = math.Max(1.0, float64(pycompat.Round(dist*1000.0/float64(durationMS)*launchFactor)))
		durationMS = max64(1, pycompat.Round(float64(durationMS)/launchFactor))
	} else if opts.Target != nil {
		durationMS = max64(1, pycompat.Round(float64(durationMS)/launchFactor))
	} else {
		aimDist := geometry.Dist(start, dest)
		if aimDist == 0 {
			return nil
		}
		endPt = geometry.PointAt(start, dest, (flyRange*rangeMult)/aimDist)
		durationMS = max64(1, pycompat.Round((flyRange*rangeMult)*1000.0/speed))
	}
	endRounded := geometry.Point{
		X: float64(pycompat.Round(endPt.X)),
		Y: float64(pycompat.Round(endPt.Y)),
	}
	bulletID := a.NewObjectID(ObjectTypeBullet)
	var beginDL, prevDL, finishDL Deadline
	beginDL.Set(nowMS)
	prevDL.Set(nowMS)
	finishDL.Set(nowMS + durationMS)

	raw := opts.Raw
	if raw == nil {
		raw = t.CombatStat(a, "iAttack", nowMS)
	}
	power := opts.Power
	if power == nil {
		power = t.CombatStat(a, "iEgAtk", nowMS)
	}
	school := opts.School
	if school == "" {
		school = combatmath.SchoolPhysical
	}
	targetID, targetGen := 0, 0
	if opts.Target != nil {
		targetID = opts.Target.ID
		targetGen = opts.Target.Generation
	}

	proj := &FlightProjectile{
		ID:               bulletID,
		Kind:             "bullet",
		OwnerID:          t.ID,
		SkillTemplate:    skillID,
		School:           school,
		Basic:            opts.Basic,
		Raw:              raw,
		Start:            start,
		End:              endRounded,
		Pos:              start,
		Speed:            speed,
		Begin:            beginDL,
		Previous:         prevDL,
		Finish:           finishDL,
		SourceGeneration: t.Generation,
		TargetID:         targetID,
		TargetGeneration: targetGen,
		ThroughWalls:     opts.ThroughWalls,
		AttackerAP:       t.CombatStat(a, "iAttack", nowMS),
		Power:            power,
		Lifesteal:        opts.Lifesteal,
		Reflected:        opts.Reflected,
		Proc:             opts.Proc,
		InverseArmor:     opts.InverseArmor,
		CriticalDisplay:  opts.CriticalDisplay,
		Context:          opts.Context,
		Tag:              opts.Tag,
	}
	a.RegisterProjectile(proj)
	a.QueueSceneUpdate().Fires = append(a.QueueSceneUpdate().Fires, FireEvent{
		BulletID:      bulletID,
		Owner:         uint32(t.ID),
		SX:            roundToInt16(start.X),
		SY:            roundToInt16(start.Y),
		DX:            roundToInt16(endRounded.X),
		DY:            roundToInt16(endRounded.Y),
		Speed:         roundToInt16(speed),
		SkillTemplate: uint32(skillID),
	})
	stepDue := nowMS + min64(20, durationMS)
	a.Queue(stepDue, func(ar *Arena, curMS int64) {
		owner, ok := ar.Actor(proj.OwnerID)
		if !ok {
			ar.UnregisterProjectile(proj.ID)
			return
		}
		owner.FlightStep(ar, proj, curMS)
	})
	return proj
}

// LaunchDash launches an active body-dash hitbox ticked every <=20ms calling Behavior.OnDashHit.
func (t *TankActor) LaunchDash(a *Arena, dashID uint32, start, dest geometry.Point, durationMS int64, raw *apd.Decimal, nowMS int64) *FlightProjectile {
	var beginDL, prevDL, finishDL Deadline
	beginDL.Set(nowMS)
	prevDL.Set(nowMS)
	finishDL.Set(nowMS + durationMS)
	proj := &FlightProjectile{
		ID:               dashID,
		DashID:           dashID,
		Kind:             "dash",
		OwnerID:          t.ID,
		School:           combatmath.SchoolPhysical,
		Raw:              raw,
		Start:            start,
		End:              dest,
		Pos:              start,
		Begin:            beginDL,
		Previous:         prevDL,
		Finish:           finishDL,
		SourceGeneration: t.Generation,
	}
	a.RegisterProjectile(proj)
	stepDue := nowMS + min64(20, durationMS)
	a.Queue(stepDue, func(ar *Arena, curMS int64) {
		owner, ok := ar.Actor(proj.OwnerID)
		if !ok {
			ar.UnregisterProjectile(proj.ID)
			return
		}
		owner.FlightStep(ar, proj, curMS)
	})
	return proj
}

// FlightStep advances proj along its segment for one <=20ms slice matching tank_actions._flight.
func (t *TankActor) FlightStep(a *Arena, proj *FlightProjectile, nowMS int64) {
	if proj == nil || a.finished {
		return
	}
	if !a.activeProjectiles.Has(proj.ID) {
		return
	}
	if proj.Kind == "dash" && (t.DashID != proj.DashID || !t.Alive) {
		a.UnregisterProjectile(proj.ID)
		return
	}
	if t.Behavior.HandleFlight(a, t, proj, nowMS) {
		return
	}
	prevMS := proj.Previous.AtMS
	beginMS := proj.Begin.AtMS
	finishMS := proj.Finish.AtMS

	var start, end geometry.Point
	var homing *TankActor
	if proj.Kind == "dash" {
		start = t.PositionAt(prevMS)
		end = t.PositionAt(nowMS)
	} else if proj.TargetID != 0 {
		var ok bool
		homing, ok = a.Actor(proj.TargetID)
		if !ok || !homing.Alive || homing.Generation != proj.TargetGeneration {
			a.UnregisterProjectile(proj.ID)
			a.QueueSceneUpdate().ExpiredBullets = append(a.QueueSceneUpdate().ExpiredBullets, proj.ID)
			return
		}
		start = proj.Pos
		dest := homing.PositionAt(nowMS)
		dist := geometry.Dist(start, dest)
		frac := math.Min(1.0, proj.Speed*float64(nowMS-prevMS)/1000.0/math.Max(1.0, dist))
		end = geometry.PointAt(start, dest, frac)
		proj.Pos = end
	} else {
		denom := float64(max64(1, finishMS-beginMS))
		start = geometry.PointAt(proj.Start, proj.End, float64(prevMS-beginMS)/denom)
		end = geometry.PointAt(proj.Start, proj.End, math.Min(1.0, float64(nowMS-beginMS)/denom))
		proj.Pos = end
	}

	// ProjectileAbsorber check (e.g. Aquaman dash shield) before damage resolution.
	if proj.Kind == "bullet" && a.CheckAbsorbed(t, proj, start, end, prevMS, nowMS) {
		a.UnregisterProjectile(proj.ID)
		a.QueueSceneUpdate().ExpiredBullets = append(a.QueueSceneUpdate().ExpiredBullets, proj.ID)
		return
	}

	// Water-wall and static-wall check.
	wallFrac := 2.0
	hasWall := false
	waterFrac := 2.0
	hasWater := false
	if proj.Kind == "bullet" {
		if !proj.ThroughWalls {
			if wf, ok := a.Map.WallContact(start, end, 0, nil, true); ok {
				wallFrac = wf
				hasWall = true
			}
		}
		if proj.SkillTemplate != 352501 {
			water := a.WaterWallRects(nowMS)
			if len(water) > 0 {
				if wf, ok := geometry.RectContact(start, end, water, 0); ok {
					waterFrac = wf
					hasWater = true
				}
			}
		}
	}
	effWallFrac := wallFrac
	hasAnyWall := hasWall
	if hasWater && (!hasAnyWall || waterFrac < effWallFrac) {
		effWallFrac = waterFrac
		hasAnyWall = true
	}

	// Actor contact check across deterministic actor list.
	var bestTarget *TankActor
	bestHit := 2.0
	candidates := a.ActorsInOrder()
	if homing != nil {
		candidates = []*TankActor{homing}
	}
	for _, cand := range candidates {
		if !cand.Alive || cand.Camp == t.Camp || cand.IsUntargetable(a, nowMS) {
			continue
		}
		if hitFrac, hit := ActorContact(start, end, cand, prevMS, nowMS, geometry.TankContactRadius); hit {
			if bestTarget == nil || hitFrac < bestHit || (hitFrac == bestHit && cand.ID < bestTarget.ID) {
				bestTarget = cand
				bestHit = hitFrac
			}
		}
	}

	contact := bestTarget != nil && (!hasAnyWall || bestHit < effWallFrac)
	if contact {
		raw := proj.Raw
		if proj.HPFraction != nil {
			raw = pycompat.DecimalFromInt(0)
			_ = a.DecCtx.Mul(raw, bestTarget.MaxHP, proj.HPFraction)
		}
		out, _ := t.Damage(a, bestTarget, raw, DamageOptions{
			School:           proj.School,
			SkillID:          proj.SkillTemplate,
			Basic:            proj.Basic,
			BulletID:         proj.ID,
			Reflected:        proj.Reflected,
			InverseArmor:     proj.InverseArmor,
			Lifesteal:        proj.Lifesteal,
			AttackerAP:       proj.AttackerAP,
			SourceGeneration: proj.SourceGeneration,
			HasSourceGen:     true,
		}, nowMS)
		proj.Pos = geometry.PointAt(start, end, bestHit)
		proj.RecordHit(bestTarget.ID)
		if proj.Kind == "dash" {
			t.Behavior.OnDashHit(a, t, bestTarget, proj, out, nowMS)
		} else {
			t.Behavior.OnBulletHit(a, t, bestTarget, proj, out, nowMS)
		}
	}
	t.Behavior.OnFlight(a, t, proj, nowMS)

	waterStopped := !contact && hasWater && (!hasWall || waterFrac <= wallFrac)
	stopped := contact || hasAnyWall || nowMS >= finishMS ||
		(proj.Kind == "dash" && (t.Motion == nil || nowMS >= t.Motion.End.AtMS))
	if stopped {
		a.UnregisterProjectile(proj.ID)
		if proj.Kind == "bullet" {
			if contact || (hasWall && !waterStopped) {
				a.QueueSceneUpdate().BlownBullets = append(a.QueueSceneUpdate().BlownBullets, proj.ID)
			} else {
				a.QueueSceneUpdate().ExpiredBullets = append(a.QueueSceneUpdate().ExpiredBullets, proj.ID)
			}
		}
		return
	}

	proj.Previous.Set(nowMS)
	nextDue := min64(nowMS+20, finishMS)
	a.Queue(nextDue, func(ar *Arena, curMS int64) {
		owner, ok := ar.Actor(proj.OwnerID)
		if !ok {
			ar.UnregisterProjectile(proj.ID)
			return
		}
		owner.FlightStep(ar, proj, curMS)
	})
}

// CheckAbsorbed checks if any enemy ProjectileAbsorber intercepts bullet segment start->end.
func (a *Arena) CheckAbsorbed(owner *TankActor, proj *FlightProjectile, start, end geometry.Point, prevMS, nowMS int64) bool {
	if owner == nil || proj == nil || proj.Kind != "bullet" {
		return false
	}
	for _, actor := range a.ActorsInOrder() {
		if actor.Alive && actor.Camp != owner.Camp {
			if absorber, ok := actor.Behavior.(ProjectileAbsorber); ok {
				if absorber.AbsorbProjectile(a, actor, proj, start, end, prevMS, nowMS) {
					return true
				}
			}
		}
	}
	return false
}

// ActorContact computes earliest swept contact fraction between segment start->end and target.
func ActorContact(start, end geometry.Point, target *TankActor, prevMS, nowMS int64, radius float64) (float64, bool) {
	if rectProv, ok := target.Behavior.(MapActorRect); ok {
		if rect, hasRect := rectProv.CollisionRect(); hasRect {
			pad := math.Max(0, radius-geometry.TankContactRadius)
			if hit, ok := geometry.RectContact(start, end, []geometry.Rect{rect}, pad); ok {
				return math.Max(0, hit-1e-7), true
			}
			return 0, false
		}
	}
	return geometry.CircleContact(start, end, target.PositionAt(prevMS), target.PositionAt(nowMS), radius)
}

// HandleInput processes decoded C501, C510, or C503 packets on this actor.
func (t *TankActor) HandleInput(a *Arena, msgID uint16, payload []byte, nowMS int64) {
	if !t.Alive {
		return
	}
	if t.Behavior.HandleInput(a, t, msgID, payload, nowMS) {
		return
	}
	switch msgID {
	case protocol.MsgCBattleMove:
		in, err := DecodeMoveInput(payload)
		if err != nil || in.SceneID != a.SceneID || in.Direction > 8 || t.Blocked(a, "move", nowMS) {
			return
		}
		startPt := geometry.Point{X: float64(in.X), Y: float64(in.Y)}
		if !a.Map.Inside(startPt) {
			return
		}
		speed := t.Speed(a, nowMS)
		if speed <= 0 {
			return
		}
		water := a.WaterWallRects(nowMS)
		_, inWater := geometry.RectContact(startPt, startPt, water, geometry.WalkBodyPadding)
		if !a.Map.CanWalkTo(startPt) || inWater {
			cur := t.PositionAt(nowMS)
			if _, hit := geometry.RectContact(cur, cur, water, geometry.WalkBodyPadding); hit {
				if free, ok := a.FreePosition(cur, nowMS, t.occupiedOtherActors(a, nowMS, true)); ok {
					cur = geometry.Point{X: float64(free.X), Y: float64(free.Y)}
				}
			}
			if !a.Map.CanWalkTo(cur) {
				if rec, ok := a.Map.RecoverWalkPosition(cur, water, t.occupiedOtherActors(a, nowMS, false)); ok {
					cur = geometry.Point{X: float64(rec.X), Y: float64(rec.Y)}
				}
			}
			pos := geometry.IntPoint{X: int(pycompat.Round(cur.X)), Y: int(pycompat.Round(cur.Y))}
			t.Position = pos
			t.Motion = nil
			a.EmitPacket(EncodeStopMove(a.SceneID, uint32(t.ID), int16(pos.X), int16(pos.Y)))
			return
		}
		dir := moveDirections[in.Direction]
		dest := geometry.Point{
			X: startPt.X + geometry.WalkGridStep*float64(dir.X),
			Y: startPt.Y + geometry.WalkGridStep*float64(dir.Y),
		}
		endInt := a.Map.WalkEnd(startPt, dest, water)
		destInt := geometry.IntPoint{X: int(dest.X), Y: int(dest.Y)}
		if endInt == destInt {
			t.SetMotion(a, startPt, dest, speed, in.Direction, 0, nowMS)
			if in.Direction == 8 {
				a.EmitPacket(EncodeStopMove(a.SceneID, uint32(t.ID), int16(endInt.X), int16(endInt.Y)))
			}
		} else {
			if !a.Map.CanWalkTo(geometry.Point{X: float64(endInt.X), Y: float64(endInt.Y)}) {
				endInt = a.ClipMotion(startPt, geometry.Point{X: float64(endInt.X), Y: float64(endInt.Y)}, nowMS)
			}
			t.Position = endInt
			t.Motion = nil
			a.QueueSceneUpdate().Moves = append(a.QueueSceneUpdate().Moves, MoveEvent{
				Owner:     uint32(t.ID),
				X:         int16(endInt.X),
				Y:         int16(endInt.Y),
				Speed:     0,
				Direction: 8,
				Kind:      5,
			})
		}

	case protocol.MsgCBattleAttack:
		in, err := DecodeAttackInput(payload)
		if err != nil || in.SceneID != a.SceneID || t.Blocked(a, "attack", nowMS) || t.SkillSealed(a, 0, nowMS) {
			return
		}
		rawStart := geometry.Point{X: float64(in.SX), Y: float64(in.SY)}
		if !a.Map.Inside(rawStart) {
			return
		}
		clamped := a.Map.ClampTankPosition(rawStart)
		t.executeCast(a, CastRequest{
			Slot:    0,
			Start:   clamped,
			Dest:    geometry.IntPoint{X: int(in.DX), Y: int(in.DY)},
			SkillID: t.BasicSkillID,
		}, nowMS)

	case protocol.MsgCBattleSkill:
		in, err := DecodeSkillInput(payload)
		if err != nil || in.SceneID != a.SceneID || t.Blocked(a, "skill:"+strconv.Itoa(int(in.Slot)), nowMS) {
			return
		}
		slot := int(in.Slot)
		if t.SkillSealed(a, slot, nowMS) {
			return
		}
		pos := t.PositionAt(nowMS)
		t.executeCast(a, CastRequest{
			Slot:     slot,
			TargetID: int(in.TargetID),
			Start:    geometry.IntPoint{X: int(pos.X), Y: int(pos.Y)},
			Dest:     geometry.IntPoint{X: int(in.DX), Y: int(in.DY)},
		}, nowMS)
	}
}

func (t *TankActor) executeCast(a *Arena, req CastRequest, nowMS int64) {
	cdSlot, ok := t.Cooldowns.Get(req.Slot)
	if !ok {
		cdSlot = &CooldownSlot{Slot: req.Slot, SkillID: req.SkillID}
		t.Cooldowns.Set(req.Slot, cdSlot)
	}
	if t.Behavior.Cast(a, t, req, nowMS) {
		if pkt := t.Behavior.CooldownPacket(a, t, req.Slot, nowMS); pkt != nil {
			a.EmitPacket(*pkt)
		}
		return
	}
	if cdSlot.End.Active && cdSlot.End.AtMS > nowMS {
		return
	}
	// Default Slot 0 fallback: basic attack shot.
	if req.Slot == 0 {
		interval := t.FireIntervalMS(a, nowMS)
		cdSlot.SkillID = t.BasicSkillID
		cdSlot.End.Set(nowMS + interval)
		dest := geometry.Point{X: float64(req.Dest.X), Y: float64(req.Dest.Y)}
		t.Shoot(a, dest, ShootOptions{
			SkillTemplate: t.BasicSkillID,
			School:        combatmath.SchoolPhysical,
			Basic:         true,
		}, nowMS)
		a.EmitPacket(EncodeCooldown(uint32(t.BasicSkillID), 0, -1, uint64(cdSlot.End.AtMS), 0, uint32(t.ID)))
	}
}

// Update advances per-tick actor maintenance at nowMS.
func (t *TankActor) Update(a *Arena, nowMS int64) {
	t.SyncSpeed(a, nowMS)
	t.Behavior.Update(a, t, nowMS)
}

// ShiftDeadlines shifts all timestamps inside Motion, Cooldowns, Buffs, and Shields by deltaMS.
func (t *TankActor) ShiftDeadlines(deltaMS int64) {
	t.Motion.Shift(deltaMS)
	for _, slot := range t.Cooldowns.Values() {
		slot.End.Shift(deltaMS)
		slot.NextCharge.Shift(deltaMS)
		slot.Gap.Shift(deltaMS)
	}
	for _, b := range t.Buffs.Values() {
		b.Started.Shift(deltaMS)
		b.End.Shift(deltaMS)
	}
	for i := range t.Shields {
		t.Shields[i].ExpiresMS += deltaMS
	}
}

func (t *TankActor) occupiedOtherActors(a *Arena, nowMS int64, includeMapObjects bool) []geometry.Point {
	var pts []geometry.Point
	for _, other := range a.ActorsInOrder() {
		if other.ID == t.ID || !other.Alive {
			continue
		}
		if !includeMapObjects && other.IsNPC {
			continue
		}
		pts = append(pts, other.PositionAt(nowMS))
	}
	return pts
}

func statDecimalOrDefault(row gamedata.Row, key, def string) *apd.Decimal {
	if row != nil {
		if raw := strings.TrimSpace(row[key]); raw != "" {
			if d, err := pycompat.ParseDecimal(raw); err == nil {
				return d
			}
		}
	}
	d, err := pycompat.ParseDecimal(def)
	if err != nil {
		return pycompat.DecimalFromInt(1000)
	}
	return d
}

func statIntOrDefault(row gamedata.Row, key string, def int64) int64 {
	if row != nil {
		if raw := strings.TrimSpace(row[key]); raw != "" {
			if v, err := strconv.ParseInt(raw, 10, 64); err == nil {
				return v
			}
			if f, err := strconv.ParseFloat(raw, 64); err == nil {
				return pycompat.Round(f)
			}
		}
	}
	return def
}

func combatStatAttrs(key string) []int {
	switch key {
	case "iAttack":
		return []int{1, 4}
	case "iEgAtk":
		return []int{1, 5}
	case "iArmor":
		return []int{2, 6}
	case "iEgArmor":
		return []int{2, 7}
	case "iCentesis":
		return []int{3, 8}
	case "iEgCtsis":
		return []int{3, 9}
	default:
		return nil
	}
}

func parseDecOrZero(raw string) *apd.Decimal {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return pycompat.DecimalFromInt(0)
	}
	d, err := pycompat.ParseDecimal(raw)
	if err != nil {
		return pycompat.DecimalFromInt(0)
	}
	return d
}

func cloneDecimal(d *apd.Decimal) *apd.Decimal {
	if d == nil {
		return pycompat.DecimalFromInt(0)
	}
	var out apd.Decimal
	out.Set(d)
	return &out
}

func max64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}

func min64(a, b int64) int64 {
	if a < b {
		return a
	}
	return b
}
