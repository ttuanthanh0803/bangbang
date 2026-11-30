package arena

import (
	"github.com/cockroachdb/apd/v3"

	"github.com/bangbang/server-go/internal/domain/combatmath"
	"github.com/bangbang/server-go/internal/domain/geometry"
)

// CastRequest describes a player or AI skill/attack cast request routed to TankBehavior.Cast.
type CastRequest struct {
	Slot     int
	TargetID int
	Start    geometry.IntPoint
	Dest     geometry.IntPoint
	SkillID  int
}

// DamageOptions configures a single Damage call through combatmath and behavior hooks.
type DamageOptions struct {
	School             combatmath.School
	SkillID            int
	Basic              bool
	BulletID           uint32
	Reflected          bool
	Periodic           bool
	IgnoreArmor        bool
	InverseArmor       bool
	BypassShield       bool
	IgnoreReductions   bool
	AllowFriendly      bool
	CanCrit            bool
	Critical           bool
	CriticalHandled    bool
	CriticalDisplay    bool
	DisableCrystalVamp bool
	AttackerAP         *apd.Decimal
	ArmorConstant      *apd.Decimal
	ReductionPct       *apd.Decimal
	ReductionFlat      *apd.Decimal
	PenetrationPct     *apd.Decimal
	PenetrationFlat    *apd.Decimal
	OutgoingBonus      *apd.Decimal
	IncomingBonus      *apd.Decimal
	CriticalMultiplier *apd.Decimal
	Reductions         []*apd.Decimal
	SourceGeneration   int
	HasSourceGen       bool
	CreditOverrideID   uint32
	Lifesteal          *apd.Decimal
	HPSwapLoss         *apd.Decimal
	Execute            bool
	SkipPassive        bool
	FuryFlag           uint8
	Tag                string
	ResolvedDamage     *apd.Decimal
}

// ActorGenKey identifies an actor lifetime generation for per-life hit deduplication.
type ActorGenKey struct {
	ID         int
	Generation int
}

// HitOutcome reports the atomic result of applying damage to a target actor.
type HitOutcome struct {
	Applied bool
	Result  combatmath.HitResult
	Killed  bool
}

// BuffSpec defines a buff application request (inline parameters or XML template lookup).
type BuffSpec struct {
	TemplateID        int
	SourceID          int
	DurationMS        int64 `arena:"non_deadline"`
	HasDuration       bool
	Stacks            int
	HasStacks         bool
	Refresh           bool
	EffectType        int
	EffectTypes       []int
	TypeParam         int
	Harmful           bool
	IsCC              bool
	SpeedDelta        *apd.Decimal
	FireIntervalDelta *apd.Decimal
	DamageReduction   *apd.Decimal
	OnExpire          func(a *Arena, target *TankActor, buff *BuffInstance)
}

// FlightProjectile tracks an active linear, homing, or dash projectile across 20ms flight ticks.
type FlightProjectile struct {
	ID               uint32
	Kind             string // "bullet" or "dash"
	OwnerID          int
	SkillTemplate    int
	School           combatmath.School
	Basic            bool
	Raw              *apd.Decimal
	HPFraction       *apd.Decimal
	Start            geometry.Point
	End              geometry.Point
	Pos              geometry.Point
	Speed            float64
	Begin            Deadline
	Previous         Deadline
	Finish           Deadline
	SourceGeneration int
	TargetID         int
	TargetGeneration int
	ThroughWalls     bool
	AttackerAP       *apd.Decimal
	Power            *apd.Decimal
	Lifesteal        *apd.Decimal
	Reflected        bool
	Proc             bool
	InverseArmor     bool
	DashID           uint32
	Hits             []int
	HitsGen          []ActorGenKey
	SharedHits       map[ActorGenKey]struct{}
	CriticalDisplay  bool
	Context          any
	Tag              string
}

// Shift advances all active Deadlines on proj by deltaMS.
func (p *FlightProjectile) Shift(deltaMS int64) {
	if p == nil {
		return
	}
	p.Begin.Shift(deltaMS)
	p.Previous.Shift(deltaMS)
	p.Finish.Shift(deltaMS)
}

// HasHit reports whether targetID is already recorded in Hits.
func (p *FlightProjectile) HasHit(targetID int) bool {
	for _, id := range p.Hits {
		if id == targetID {
			return true
		}
	}
	return false
}

// RecordHit records targetID in Hits if absent.
func (p *FlightProjectile) RecordHit(targetID int) {
	if !p.HasHit(targetID) {
		p.Hits = append(p.Hits, targetID)
	}
}

// ShootOptions configures launching a projectile from TankActor.Shoot.
type ShootOptions struct {
	SkillTemplate   int
	School          combatmath.School
	Basic           bool
	Raw             *apd.Decimal
	Power           *apd.Decimal
	Lifesteal       *apd.Decimal
	Start           *geometry.Point
	Target          *TankActor
	SpeedMultiplier float64
	RangeMultiplier float64
	FixedDest       bool
	ThroughWalls    bool
	Reflected       bool
	Proc            bool
	InverseArmor    bool
	CriticalDisplay bool
	SharedHits      map[ActorGenKey]struct{}
	Context         any
	Tag             string
	SkipMapAmmo     bool
}

// TankBehavior is the strategy interface implemented per tank ID (with BaseBehavior defaults).
// Combat math/lifecycle hooks are shared across all tanks; individual kits override only what they need.
type TankBehavior interface {
	OnSpawn(a *Arena, self *TankActor, nowMS int64)
	Cast(a *Arena, self *TankActor, req CastRequest, nowMS int64) bool
	OnEvent(a *Arena, self *TankActor, tag string, data any, nowMS int64)
	OnFlight(a *Arena, self *TankActor, proj *FlightProjectile, nowMS int64)
	HandleFlight(a *Arena, self *TankActor, proj *FlightProjectile, nowMS int64) bool
	Update(a *Arena, self *TankActor, nowMS int64)
	HandleInput(a *Arena, self *TankActor, msgID uint16, payload []byte, nowMS int64) bool
	Interrupt(a *Arena, self *TankActor, reason string, nowMS int64)

	Speed(a *Arena, self *TankActor, base float64, nowMS int64) float64
	Blocked(a *Arena, self *TankActor, action string, nowMS int64) bool
	CooldownPacket(a *Arena, self *TankActor, slot int, nowMS int64) *Packet

	IsUntargetable(a *Arena, self *TankActor, nowMS int64) bool
	IsAreaTargetable(a *Arena, self *TankActor, nowMS int64) bool
	CCImmune(a *Arena, self *TankActor, slow bool, nowMS int64) bool
	DamageImmune(a *Arena, self *TankActor, src *TankActor, opts DamageOptions, nowMS int64) bool

	RejectBuff(a *Arena, self *TankActor, spec BuffSpec, nowMS int64) bool
	RemoveBuff(a *Arena, self *TankActor, buff *BuffInstance, nowMS int64)

	AttrBonus(a *Arena, self *TankActor, attr int, nowMS int64) *apd.Decimal
	DamageBonus(a *Arena, self *TankActor, target *TankActor, opts DamageOptions, nowMS int64) *apd.Decimal
	BlockHit(a *Arena, self *TankActor, src *TankActor, amount *apd.Decimal, opts DamageOptions, nowMS int64) bool
	LimitHit(a *Arena, self *TankActor, amount *apd.Decimal, src *TankActor, opts DamageOptions, nowMS int64) *apd.Decimal
	PreventLethalHit(a *Arena, self *TankActor, res combatmath.HitResult, src *TankActor, opts DamageOptions, nowMS int64) (*apd.Decimal, bool)
	CommitHP(a *Arena, self *TankActor, beforeHP, nextHP *apd.Decimal, src *TankActor, nowMS int64)

	OnDamage(a *Arena, self *TankActor, src *TankActor, out HitOutcome, opts DamageOptions, nowMS int64)
	OnDamageDealt(a *Arena, self *TankActor, target *TankActor, out HitOutcome, opts DamageOptions, nowMS int64)
	OnBasicDamage(a *Arena, self *TankActor, target *TankActor, out HitOutcome, nowMS int64)
	OnSkillDamage(a *Arena, self *TankActor, target *TankActor, out HitOutcome, opts DamageOptions, nowMS int64)
	OnControl(a *Arena, self *TankActor, src *TankActor, buff *BuffInstance, nowMS int64)
	OnBulletHit(a *Arena, self *TankActor, target *TankActor, proj *FlightProjectile, out HitOutcome, nowMS int64)
	OnDashHit(a *Arena, self *TankActor, target *TankActor, proj *FlightProjectile, out HitOutcome, nowMS int64)
	OnShieldBreak(a *Arena, self *TankActor, shieldID string, nowMS int64)
	OnTargetDeath(a *Arena, self *TankActor, victim *TankActor, nowMS int64)
	OnDeath(a *Arena, self *TankActor, killer *TankActor, nowMS int64)
}

// --- Explicit Capability Interfaces (spec.md §5b) ---

// StasisProvider marks actors whose behavior can place them into stasis (e.g., Noel box, Dora travel).
type StasisProvider interface {
	InStasis(nowMS int64) bool
}

// WaterWallProvider marks actors that project temporary impassable water walls on the battlefield.
type WaterWallProvider interface {
	WaterWallRects(nowMS int64) []geometry.Rect
}

// ProjectileAbsorber marks actors that can intercept/absorb incoming enemy projectiles in flight.
type ProjectileAbsorber interface {
	AbsorbProjectile(a *Arena, self *TankActor, proj *FlightProjectile, start, end geometry.Point, prevMS, nowMS int64) bool
}

// ResourceProvider marks actors whose behavior manages a custom MP/energy resource pool.
type ResourceProvider interface {
	AddResource(a *Arena, self *TankActor, delta int, nowMS int64)
}

// BorrowableBehavior allows Kakashi's borrowed E executor to run a donor's E in isolation from independent donor passives.
type BorrowableBehavior interface {
	SetBorrowedMode(borrowed bool)
}

// DamageRedirector allows a behavior (e.g. CaoCao hostage) to redirect part of incoming post-mitigation damage.
type DamageRedirector interface {
	RedirectDamage(a *Arena, self *TankActor, amount *apd.Decimal, school combatmath.School, nowMS int64) *apd.Decimal
}

// DefenseStripper allows a behavior (e.g. Songoku) to strip additional buffs when defenses are suppressed.
type DefenseStripper interface {
	StripDefenses(a *Arena, self *TankActor, nowMS int64)
}

// LifestealProvider allows a behavior to compute hit-time lifesteal (e.g. Zhao Yun's scaling passive).
type LifestealProvider interface {
	DamageLifesteal(a *Arena, self, target *TankActor, opts DamageOptions, nowMS int64) *apd.Decimal
}

// StasisHoldProvider marks summon behaviors (e.g., NoelBox) that freeze held target cooldowns each tick.
type StasisHoldProvider interface {
	HoldTarget(a *Arena, target *TankActor, nowMS int64)
}

// BorrowedKitHost marks actors temporarily piloting another tank's kit (e.g., Shangguan/Kakashi).
type BorrowedKitHost interface {
	BorrowedKitTankID(nowMS int64) (int, bool)
}

// StatLoanProvider marks actors providing/receiving temporary flat stat loans (e.g., Groot link).
type StatLoanProvider interface {
	StatLoanDelta(statKey string, nowMS int64) *apd.Decimal
}

// TargetStatLoanProvider marks actors imposing temporary flat stat loans onto another actor.
type TargetStatLoanProvider interface {
	TargetStatLoanDelta(target *TankActor, statKey string, nowMS int64) *apd.Decimal
}

// MapActorRect marks static map actors/destructible obstacles using an axis-aligned collision rect.
type MapActorRect interface {
	CollisionRect() (geometry.Rect, bool)
}

// DeadlineShifter allows behaviors with dynamic Deadline fields (e.g. active casts/channels)
// to shift those timestamps cleanly during Arena.ShiftAll on pause/resume.
type DeadlineShifter interface {
	ShiftDeadlines(deltaMS int64)
}

// CleanseTargetObserver is implemented by behaviors tracking cleansable marks or links on other actors (e.g. Naruto e_hits, Dracula link).
type CleanseTargetObserver interface {
	OnTargetCleanse(a *Arena, self *TankActor, target *TankActor, nowMS int64)
}

// EmergencyReactor is implemented by behaviors that react immediately when damage is resolved in the arena (e.g. Baymax 10000073).
type EmergencyReactor interface {
	EmergencyCheck(a *Arena, self *TankActor, nowMS int64)
}

// SkillSealer allows a behavior to seal skill slots dynamically.
type SkillSealer interface {
	SkillSealed(a *Arena, self *TankActor, slot int, nowMS int64) bool
}

// BaseBehavior provides default no-op implementations for all TankBehavior hooks.
// Per-tank behavior structs embed BaseBehavior and override only relevant methods.
type BaseBehavior struct{}

// OnSpawn is a no-op default hook.
func (*BaseBehavior) OnSpawn(*Arena, *TankActor, int64) {}

// Cast returns false by default (handled by TankActor default basic attack if Slot == 0).
func (*BaseBehavior) Cast(*Arena, *TankActor, CastRequest, int64) bool { return false }

// OnEvent is a no-op default hook.
func (*BaseBehavior) OnEvent(*Arena, *TankActor, string, any, int64) {}

// OnFlight is a no-op default hook.
func (*BaseBehavior) OnFlight(*Arena, *TankActor, *FlightProjectile, int64) {}

// HandleFlight returns false by default so standard TankActor projectile step logic runs.
func (*BaseBehavior) HandleFlight(*Arena, *TankActor, *FlightProjectile, int64) bool { return false }

// Update is a no-op default hook.
func (*BaseBehavior) Update(*Arena, *TankActor, int64) {}

// HandleInput returns false by default so standard C501/C503/C510 decoding runs.
func (*BaseBehavior) HandleInput(*Arena, *TankActor, uint16, []byte, int64) bool { return false }

// Interrupt is a no-op default hook.
func (*BaseBehavior) Interrupt(*Arena, *TankActor, string, int64) {}

// Speed returns base unchanged by default.
func (*BaseBehavior) Speed(_ *Arena, _ *TankActor, base float64, _ int64) float64 { return base }

// Blocked returns false by default.
func (*BaseBehavior) Blocked(*Arena, *TankActor, string, int64) bool { return false }

// CooldownPacket returns nil by default so standard slot packet encoding is used.
func (*BaseBehavior) CooldownPacket(*Arena, *TankActor, int, int64) *Packet { return nil }

// IsUntargetable returns false by default.
func (*BaseBehavior) IsUntargetable(*Arena, *TankActor, int64) bool { return false }

// IsAreaTargetable returns true when targetable by default.
func (*BaseBehavior) IsAreaTargetable(*Arena, *TankActor, int64) bool { return true }

// CCImmune returns false by default.
func (*BaseBehavior) CCImmune(*Arena, *TankActor, bool, int64) bool { return false }

// DamageImmune returns false by default.
func (*BaseBehavior) DamageImmune(*Arena, *TankActor, *TankActor, DamageOptions, int64) bool {
	return false
}

// RejectBuff returns false by default.
func (*BaseBehavior) RejectBuff(*Arena, *TankActor, BuffSpec, int64) bool { return false }

// RemoveBuff is a no-op default hook.
func (*BaseBehavior) RemoveBuff(*Arena, *TankActor, *BuffInstance, int64) {}

// AttrBonus returns nil by default.
func (*BaseBehavior) AttrBonus(*Arena, *TankActor, int, int64) *apd.Decimal { return nil }

// DamageBonus returns nil (multiplier 1) by default.
func (*BaseBehavior) DamageBonus(*Arena, *TankActor, *TankActor, DamageOptions, int64) *apd.Decimal {
	return nil
}

// BlockHit returns false by default.
func (*BaseBehavior) BlockHit(*Arena, *TankActor, *TankActor, *apd.Decimal, DamageOptions, int64) bool {
	return false
}

// LimitHit returns amount unchanged by default.
func (*BaseBehavior) LimitHit(_ *Arena, _ *TankActor, amount *apd.Decimal, _ *TankActor, _ DamageOptions, _ int64) *apd.Decimal {
	return amount
}

// PreventLethalHit returns nil, false by default.
func (*BaseBehavior) PreventLethalHit(*Arena, *TankActor, combatmath.HitResult, *TankActor, DamageOptions, int64) (*apd.Decimal, bool) {
	return nil, false
}

// CommitHP is a no-op default hook.
func (*BaseBehavior) CommitHP(*Arena, *TankActor, *apd.Decimal, *apd.Decimal, *TankActor, int64) {}

// OnDamage is a no-op default hook.
func (*BaseBehavior) OnDamage(*Arena, *TankActor, *TankActor, HitOutcome, DamageOptions, int64) {}

// OnDamageDealt is a no-op default hook.
func (*BaseBehavior) OnDamageDealt(*Arena, *TankActor, *TankActor, HitOutcome, DamageOptions, int64) {
}

// OnBasicDamage is a no-op default hook.
func (*BaseBehavior) OnBasicDamage(*Arena, *TankActor, *TankActor, HitOutcome, int64) {}

// OnSkillDamage is a no-op default hook.
func (*BaseBehavior) OnSkillDamage(*Arena, *TankActor, *TankActor, HitOutcome, DamageOptions, int64) {
}

// OnControl is a no-op default hook.
func (*BaseBehavior) OnControl(*Arena, *TankActor, *TankActor, *BuffInstance, int64) {}

// OnBulletHit is a no-op default hook.
func (*BaseBehavior) OnBulletHit(*Arena, *TankActor, *TankActor, *FlightProjectile, HitOutcome, int64) {
}

// OnDashHit is a no-op default hook.
func (*BaseBehavior) OnDashHit(*Arena, *TankActor, *TankActor, *FlightProjectile, HitOutcome, int64) {
}

// OnShieldBreak is a no-op default hook.
func (*BaseBehavior) OnShieldBreak(*Arena, *TankActor, string, int64) {}

// OnTargetDeath is a no-op default hook.
func (*BaseBehavior) OnTargetDeath(*Arena, *TankActor, *TankActor, int64) {}

// OnDeath is a no-op default hook.
func (*BaseBehavior) OnDeath(*Arena, *TankActor, *TankActor, int64) {}
