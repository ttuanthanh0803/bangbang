// Package combatmath implements bit-exact BangBang combat arithmetic (prec=60, ROUND_HALF_UP)
// ported from server/domain/battle/combat_math.py.
package combatmath

import (
	"errors"
	"fmt"
	"slices"
	"sort"
	"strconv"

	"github.com/cockroachdb/apd/v3"

	"github.com/bangbang/server-go/internal/pycompat"
)

// School defines a damage/healing school in combatmath.
type School string

const (
	// SchoolPhysical represents physical damage mitigated by armor.
	SchoolPhysical School = "physical"
	// SchoolEnergy represents energy/magic damage mitigated by armor.
	SchoolEnergy School = "energy"
	// SchoolTrue represents true damage bypassing armor, crits, and reductions.
	SchoolTrue School = "true"
)

// ShieldSchool defines which damage schools a shield can absorb.
type ShieldSchool string

const (
	// ShieldAll absorbs physical, energy, and (unless bypassed) matching damage.
	ShieldAll ShieldSchool = "all"
	// ShieldPhysical absorbs physical damage only.
	ShieldPhysical ShieldSchool = "physical"
	// ShieldEnergy absorbs energy damage only.
	ShieldEnergy ShieldSchool = "energy"
	// ShieldTrue absorbs true damage only.
	ShieldTrue ShieldSchool = "true"
)

// RulesetSource defines the balance ruleset version matching Python combat_math.RULESET_SOURCE.
const RulesetSource = "balance_v1_provisional"

// DefaultArmorConstant matches Python combat_math.K = Decimal('300').
var DefaultArmorConstant = pycompat.MustDecimal("300")

var (
	zeroDec     = pycompat.MustDecimal("0")
	oneDec      = pycompat.MustDecimal("1")
	twoDec      = pycompat.MustDecimal("2")
	threeDec    = pycompat.MustDecimal("3")
	k300Dec     = pycompat.MustDecimal("300")
	milliDec    = pycompat.MustDecimal("0.001")
	cdrCapDec   = pycompat.MustDecimal("0.50")
	minSpeedDec = pycompat.MustDecimal("0.25")
	thousandDec = pycompat.MustDecimal("1000")
)

// ErrUnresolvedFormula marks a branch missing required semantic parameters.
var ErrUnresolvedFormula = errors.New("unresolved combat formula")

// Shield represents an active damage-absorbing shield instance.
type Shield struct {
	ShieldID  string
	Remaining *apd.Decimal
	School    ShieldSchool
	ExpiresMS int64 `arena:"non_deadline"`
}

// HitResult captures the atomic output of applying damage to HP + shields.
type HitResult struct {
	PotentialDamage *apd.Decimal
	ShieldAbsorbed  *apd.Decimal
	HPLoss          *apd.Decimal
	HPAfter         *apd.Decimal
	Overkill        *apd.Decimal
	Killed          bool
	Shields         []Shield
	BrokenShieldIDs []string
}

// HealResult captures the atomic output of applying healing to HP.
type HealResult struct {
	PotentialHeal *apd.Decimal
	EffectiveHeal *apd.Decimal
	HPAfter       *apd.Decimal
	Overheal      *apd.Decimal
}

// StatInput parameterizes combatmath.Stat calculation.
type StatInput struct {
	Base                   *apd.Decimal
	FlatPre                []*apd.Decimal
	PercentAdd             []*apd.Decimal
	IndependentMultipliers []*apd.Decimal
	FlatPost               []*apd.Decimal
	LowerBound             *apd.Decimal // nil disables lower-bound clamping
}

// DamageInput parameterizes combatmath.DamageAmount calculation.
type DamageInput struct {
	Raw                       *apd.Decimal
	School                    School
	Armor                     *apd.Decimal
	ReductionPct              *apd.Decimal
	ReductionFlat             *apd.Decimal
	PenetrationPct            *apd.Decimal
	PenetrationFlat           *apd.Decimal
	SourceConditionMultiplier *apd.Decimal
	TargetClassMultiplier     *apd.Decimal
	OutgoingBonus             *apd.Decimal
	IncomingBonus             *apd.Decimal
	Reductions                []*apd.Decimal
	Critical                  bool
	CanCritical               bool
	CriticalMultiplier        *apd.Decimal
	Immune                    bool
	InverseArmor              bool
	ArmorConstant             *apd.Decimal
}

// HealInput parameterizes combatmath.Heal calculation.
type HealInput struct {
	Raw             *apd.Decimal
	HP              *apd.Decimal
	MaxHP           *apd.Decimal
	OutgoingBonus   *apd.Decimal
	IncomingBonus   *apd.Decimal
	WoundReductions []*apd.Decimal
}

// Calculator holds a per-Arena DecimalContext (prec=60, ROUND_HALF_UP) for deterministic arithmetic.
// Instances are NOT goroutine-safe; create one per Arena goroutine.
type Calculator struct {
	dc *pycompat.DecimalContext
}

// NewCalculator constructs a Calculator using dc (or a fresh DecimalContext if nil).
func NewCalculator(dc *pycompat.DecimalContext) *Calculator {
	if dc == nil {
		dc = pycompat.NewDecimalContext()
	}
	return &Calculator{dc: dc}
}

// Quantize rounds v to 0.001 (ROUND_HALF_UP).
func (c *Calculator) Quantize(v *apd.Decimal) (*apd.Decimal, error) {
	if v == nil {
		return nil, errors.New("decimal must not be nil")
	}
	var out apd.Decimal
	if err := c.dc.QuantizeMilli(&out, v); err != nil {
		return nil, err
	}
	return &out, nil
}

// Stat evaluates additive and multiplicative stat modifiers without intermediate quantization.
func (c *Calculator) Stat(in StatInput) (*apd.Decimal, error) {
	if in.Base == nil {
		return nil, errors.New("stat base must not be nil")
	}
	var value apd.Decimal
	value.Set(in.Base)
	for _, x := range in.FlatPre {
		if err := c.dc.Add(&value, &value, nonNil(x)); err != nil {
			return nil, err
		}
	}

	var pctSum apd.Decimal
	for _, x := range in.PercentAdd {
		if err := c.dc.Add(&pctSum, &pctSum, nonNil(x)); err != nil {
			return nil, err
		}
	}
	var pctFactor apd.Decimal
	if err := c.dc.Add(&pctFactor, oneDec, &pctSum); err != nil {
		return nil, err
	}
	if pctFactor.Cmp(zeroDec) < 0 {
		pctFactor.Set(zeroDec)
	}
	if err := c.dc.Mul(&value, &value, &pctFactor); err != nil {
		return nil, err
	}

	for _, factor := range in.IndependentMultipliers {
		f, err := validatePositive(factor, true)
		if err != nil {
			return nil, err
		}
		if err := c.dc.Mul(&value, &value, f); err != nil {
			return nil, err
		}
	}
	for _, x := range in.FlatPost {
		if err := c.dc.Add(&value, &value, nonNil(x)); err != nil {
			return nil, err
		}
	}
	if in.LowerBound != nil && value.Cmp(in.LowerBound) < 0 {
		value.Set(in.LowerBound)
	}
	return &value, nil
}

// EffectiveArmor computes armor after percent/flat reductions and penetrations.
func (c *Calculator) EffectiveArmor(armor, redPct, redFlat, penPct, penFlat *apd.Decimal) (*apd.Decimal, error) {
	arm := nonNil(armor)
	rp, err := validateFraction(defaultDec(redPct, zeroDec))
	if err != nil {
		return nil, err
	}
	rf, err := validatePositive(defaultDec(redFlat, zeroDec), true)
	if err != nil {
		return nil, err
	}
	pp, err := validateFraction(defaultDec(penPct, zeroDec))
	if err != nil {
		return nil, err
	}
	pf, err := validatePositive(defaultDec(penFlat, zeroDec), true)
	if err != nil {
		return nil, err
	}

	var oneMinusRP, scaled, a apd.Decimal
	if err := c.dc.Sub(&oneMinusRP, oneDec, rp); err != nil {
		return nil, err
	}
	if err := c.dc.Mul(&scaled, arm, &oneMinusRP); err != nil {
		return nil, err
	}
	if err := c.dc.Sub(&a, &scaled, rf); err != nil {
		return nil, err
	}
	if a.Cmp(zeroDec) < 0 {
		return &a, nil
	}

	var oneMinusPP, penScaled, out apd.Decimal
	if err := c.dc.Sub(&oneMinusPP, oneDec, pp); err != nil {
		return nil, err
	}
	if err := c.dc.Mul(&penScaled, &a, &oneMinusPP); err != nil {
		return nil, err
	}
	if err := c.dc.Sub(&out, &penScaled, pf); err != nil {
		return nil, err
	}
	if out.Cmp(zeroDec) < 0 {
		out.Set(zeroDec)
	}
	return &out, nil
}

// ArmorMultiplier computes K/(K+A) (or 2 - K/(K-A) when effective < 0).
func (c *Calculator) ArmorMultiplier(effective, armorConstant *apd.Decimal) (*apd.Decimal, error) {
	a := nonNil(effective)
	k, err := validatePositive(defaultDec(armorConstant, k300Dec), false)
	if err != nil {
		return nil, err
	}
	var denom, quo, out apd.Decimal
	if a.Cmp(zeroDec) >= 0 {
		if err := c.dc.Add(&denom, k, a); err != nil {
			return nil, err
		}
		if err := c.dc.Quo(&out, k, &denom); err != nil {
			return nil, err
		}
		return &out, nil
	}
	if err := c.dc.Sub(&denom, k, a); err != nil {
		return nil, err
	}
	if err := c.dc.Quo(&quo, k, &denom); err != nil {
		return nil, err
	}
	if err := c.dc.Sub(&out, twoDec, &quo); err != nil {
		return nil, err
	}
	return &out, nil
}

// DamageAmount returns potential damage before shields and HP, quantized to 0.001.
func (c *Calculator) DamageAmount(in DamageInput) (*apd.Decimal, error) {
	if !validDamageSchool(in.School) {
		return nil, fmt.Errorf("school must be physical, energy, or true, got %q", in.School)
	}
	raw, err := validatePositive(in.Raw, true)
	if err != nil {
		return nil, err
	}
	armorK, err := validatePositive(defaultDec(in.ArmorConstant, k300Dec), false)
	if err != nil {
		return nil, err
	}
	cm, err := validatePositive(defaultDec(in.CriticalMultiplier, twoDec), true)
	if err != nil {
		return nil, err
	}
	if cm.Cmp(oneDec) < 0 {
		return nil, errors.New("critical multiplier must be >= 1")
	}
	if in.Critical && (!in.CanCritical || in.School == SchoolTrue) {
		return nil, errors.New("packet is not eligible to critical strike")
	}

	armorVal, err := c.EffectiveArmor(
		defaultDec(in.Armor, zeroDec),
		in.ReductionPct,
		in.ReductionFlat,
		in.PenetrationPct,
		in.PenetrationFlat,
	)
	if err != nil {
		return nil, err
	}

	rs := make([]*apd.Decimal, len(in.Reductions))
	for i, r := range in.Reductions {
		vr, err := validateFraction(r)
		if err != nil {
			return nil, err
		}
		rs[i] = vr
	}

	srcMult, err := validatePositive(defaultDec(in.SourceConditionMultiplier, oneDec), true)
	if err != nil {
		return nil, err
	}
	tgtMult, err := validatePositive(defaultDec(in.TargetClassMultiplier, oneDec), true)
	if err != nil {
		return nil, err
	}

	var value apd.Decimal
	if err := c.dc.Mul(&value, raw, srcMult); err != nil {
		return nil, err
	}
	if err := c.dc.Mul(&value, &value, tgtMult); err != nil {
		return nil, err
	}

	var outFactor, inFactor apd.Decimal
	if err := c.dc.Add(&outFactor, oneDec, defaultDec(in.OutgoingBonus, zeroDec)); err != nil {
		return nil, err
	}
	if outFactor.Cmp(zeroDec) < 0 {
		outFactor.Set(zeroDec)
	}
	if err := c.dc.Add(&inFactor, oneDec, defaultDec(in.IncomingBonus, zeroDec)); err != nil {
		return nil, err
	}
	if inFactor.Cmp(zeroDec) < 0 {
		inFactor.Set(zeroDec)
	}

	if in.Immune {
		return c.Quantize(zeroDec)
	}

	if in.School != SchoolTrue {
		if in.Critical {
			if err := c.dc.Mul(&value, &value, cm); err != nil {
				return nil, err
			}
		}
		var armorFactor *apd.Decimal
		if in.InverseArmor {
			reduced, err := c.EffectiveArmor(
				defaultDec(in.Armor, zeroDec),
				in.ReductionPct,
				in.ReductionFlat,
				zeroDec,
				zeroDec,
			)
			if err != nil {
				return nil, err
			}
			if reduced.Cmp(zeroDec) < 0 {
				reduced.Set(zeroDec)
			}
			var denom, frac, sum apd.Decimal
			if err := c.dc.Add(&denom, armorK, reduced); err != nil {
				return nil, err
			}
			if err := c.dc.Quo(&frac, reduced, &denom); err != nil {
				return nil, err
			}
			if err := c.dc.Add(&sum, oneDec, &frac); err != nil {
				return nil, err
			}
			armorFactor = &sum
		} else {
			armorFactor, err = c.ArmorMultiplier(armorVal, armorK)
			if err != nil {
				return nil, err
			}
		}

		if err := c.dc.Mul(&value, &value, &outFactor); err != nil {
			return nil, err
		}
		if err := c.dc.Mul(&value, &value, armorFactor); err != nil {
			return nil, err
		}
		if err := c.dc.Mul(&value, &value, &inFactor); err != nil {
			return nil, err
		}
		for _, red := range rs {
			var factor apd.Decimal
			if err := c.dc.Sub(&factor, oneDec, red); err != nil {
				return nil, err
			}
			if err := c.dc.Mul(&value, &value, &factor); err != nil {
				return nil, err
			}
		}
	}

	return c.Quantize(&value)
}

// ApplyDamage resolves shields (specialized before all, earliest expiry, shield ID) then HP loss.
func (c *Calculator) ApplyDamage(
	amount, hp *apd.Decimal,
	shields []Shield,
	school School,
	nowMS int64,
	hpFloor *apd.Decimal,
) (HitResult, error) {
	if !validDamageSchool(school) {
		return HitResult{}, fmt.Errorf("unknown damage school %q", school)
	}
	if err := checkIntMS(nowMS, false); err != nil {
		return HitResult{}, err
	}
	amtPos, err := validatePositive(amount, true)
	if err != nil {
		return HitResult{}, err
	}
	potential, err := c.Quantize(amtPos)
	if err != nil {
		return HitResult{}, err
	}
	hpPos, err := validatePositive(hp, true)
	if err != nil {
		return HitResult{}, err
	}
	health, err := c.Quantize(hpPos)
	if err != nil {
		return HitResult{}, err
	}
	floorPos, err := validatePositive(defaultDec(hpFloor, zeroDec), true)
	if err != nil {
		return HitResult{}, err
	}
	floor, err := c.Quantize(floorPos)
	if err != nil {
		return HitResult{}, err
	}
	if health.Cmp(zeroDec) > 0 && floor.Cmp(health) > 0 {
		return HitResult{}, errors.New("HP floor must not increase current HP")
	}

	seen := make(map[string]struct{}, len(shields))
	remaining := make([]Shield, 0, len(shields))
	idxByID := make(map[string]int, len(shields))
	for _, s := range shields {
		if s.ShieldID == "" {
			return HitResult{}, errors.New("shield IDs must be unique and nonempty")
		}
		if _, dup := seen[s.ShieldID]; dup {
			return HitResult{}, errors.New("shield IDs must be unique and nonempty")
		}
		seen[s.ShieldID] = struct{}{}
		if !validShieldSchool(s.School) {
			return HitResult{}, fmt.Errorf("unknown shield school %q", s.School)
		}
		if err := checkIntMS(s.ExpiresMS, false); err != nil {
			return HitResult{}, err
		}
		remPos, err := validatePositive(s.Remaining, true)
		if err != nil {
			return HitResult{}, err
		}
		remQ, err := c.Quantize(remPos)
		if err != nil {
			return HitResult{}, err
		}
		if s.ExpiresMS > nowMS && remQ.Cmp(zeroDec) > 0 {
			s.Remaining = remQ
			idxByID[s.ShieldID] = len(remaining)
			remaining = append(remaining, s)
		}
	}

	qZero, err := c.Quantize(zeroDec)
	if err != nil {
		return HitResult{}, err
	}
	if health.Cmp(zeroDec) == 0 {
		return HitResult{
			PotentialDamage: potential,
			ShieldAbsorbed:  cloneDec(qZero),
			HPLoss:          cloneDec(qZero),
			HPAfter:         health,
			Overkill:        cloneDec(qZero),
			Killed:          false,
			Shields:         remaining,
			BrokenShieldIDs: []string{},
		}, nil
	}

	matching := make([]Shield, 0, len(remaining))
	for _, s := range remaining {
		if s.School == ShieldAll || string(s.School) == string(school) {
			matching = append(matching, s)
		}
	}
	sort.SliceStable(matching, func(i, j int) bool {
		iAll := matching[i].School == ShieldAll
		jAll := matching[j].School == ShieldAll
		if iAll != jAll {
			return !iAll
		}
		if matching[i].ExpiresMS != matching[j].ExpiresMS {
			return matching[i].ExpiresMS < matching[j].ExpiresMS
		}
		return matching[i].ShieldID < matching[j].ShieldID
	})

	left := cloneDec(potential)
	absorbed := cloneDec(zeroDec)
	brokenSet := make(map[string]struct{})
	brokenIDs := make([]string, 0)

	for _, s := range matching {
		used := cloneDec(s.Remaining)
		if left.Cmp(used) < 0 {
			used = cloneDec(left)
		}
		if err := c.dc.Sub(left, left, used); err != nil {
			return HitResult{}, err
		}
		if err := c.dc.Add(absorbed, absorbed, used); err != nil {
			return HitResult{}, err
		}
		var newAmt apd.Decimal
		if err := c.dc.Sub(&newAmt, s.Remaining, used); err != nil {
			return HitResult{}, err
		}
		if newAmt.Cmp(zeroDec) == 0 && used.Cmp(zeroDec) > 0 {
			brokenIDs = append(brokenIDs, s.ShieldID)
			brokenSet[s.ShieldID] = struct{}{}
		} else {
			remaining[idxByID[s.ShieldID]].Remaining = cloneDec(&newAmt)
		}
		if left.Cmp(zeroDec) == 0 {
			break
		}
	}

	keptShields := make([]Shield, 0, len(remaining))
	for _, s := range remaining {
		if _, broken := brokenSet[s.ShieldID]; !broken {
			keptShields = append(keptShields, s)
		}
	}

	var availHP apd.Decimal
	if err := c.dc.Sub(&availHP, health, floor); err != nil {
		return HitResult{}, err
	}
	if availHP.Cmp(zeroDec) < 0 {
		availHP.Set(zeroDec)
	}
	lost := cloneDec(left)
	if availHP.Cmp(lost) < 0 {
		lost = cloneDec(&availHP)
	}
	var after, overkill apd.Decimal
	if err := c.dc.Sub(&after, health, lost); err != nil {
		return HitResult{}, err
	}
	if err := c.dc.Sub(&overkill, left, lost); err != nil {
		return HitResult{}, err
	}

	// Ensure zero outputs match Python's 0.000 formatting from quantized operands.
	absQ, err := c.Quantize(absorbed)
	if err != nil {
		return HitResult{}, err
	}
	lostQ, err := c.Quantize(lost)
	if err != nil {
		return HitResult{}, err
	}
	afterQ, err := c.Quantize(&after)
	if err != nil {
		return HitResult{}, err
	}
	overkillQ, err := c.Quantize(&overkill)
	if err != nil {
		return HitResult{}, err
	}

	return HitResult{
		PotentialDamage: potential,
		ShieldAbsorbed:  absQ,
		HPLoss:          lostQ,
		HPAfter:         afterQ,
		Overkill:        overkillQ,
		Killed:          afterQ.Cmp(zeroDec) == 0 && health.Cmp(zeroDec) > 0,
		Shields:         keptShields,
		BrokenShieldIDs: brokenIDs,
	}, nil
}

// Heal computes effective healing clamped to MaxHP without revival or overheal shield.
func (c *Calculator) Heal(in HealInput) (HealResult, error) {
	amountPos, err := validatePositive(in.Raw, true)
	if err != nil {
		return HealResult{}, err
	}
	hpPos, err := validatePositive(in.HP, true)
	if err != nil {
		return HealResult{}, err
	}
	current, err := c.Quantize(hpPos)
	if err != nil {
		return HealResult{}, err
	}
	maxPos, err := validatePositive(in.MaxHP, false)
	if err != nil {
		return HealResult{}, err
	}
	maximum, err := c.Quantize(maxPos)
	if err != nil {
		return HealResult{}, err
	}
	if maximum.Cmp(zeroDec) <= 0 || current.Cmp(maximum) > 0 {
		return HealResult{}, errors.New("invalid HP state")
	}

	var outFactor, inFactor apd.Decimal
	if err := c.dc.Add(&outFactor, oneDec, defaultDec(in.OutgoingBonus, zeroDec)); err != nil {
		return HealResult{}, err
	}
	if outFactor.Cmp(zeroDec) < 0 {
		outFactor.Set(zeroDec)
	}
	if err := c.dc.Add(&inFactor, oneDec, defaultDec(in.IncomingBonus, zeroDec)); err != nil {
		return HealResult{}, err
	}
	if inFactor.Cmp(zeroDec) < 0 {
		inFactor.Set(zeroDec)
	}

	var amount apd.Decimal
	if err := c.dc.Mul(&amount, amountPos, &outFactor); err != nil {
		return HealResult{}, err
	}
	if err := c.dc.Mul(&amount, &amount, &inFactor); err != nil {
		return HealResult{}, err
	}
	for _, w := range in.WoundReductions {
		wf, err := validateFraction(w)
		if err != nil {
			return HealResult{}, err
		}
		var factor apd.Decimal
		if err := c.dc.Sub(&factor, oneDec, wf); err != nil {
			return HealResult{}, err
		}
		if err := c.dc.Mul(&amount, &amount, &factor); err != nil {
			return HealResult{}, err
		}
	}

	amountQ, err := c.Quantize(&amount)
	if err != nil {
		return HealResult{}, err
	}
	effective, err := c.Quantize(zeroDec)
	if err != nil {
		return HealResult{}, err
	}
	if current.Cmp(zeroDec) > 0 {
		var gap apd.Decimal
		if err := c.dc.Sub(&gap, maximum, current); err != nil {
			return HealResult{}, err
		}
		if amountQ.Cmp(&gap) < 0 {
			effective = cloneDec(amountQ)
		} else {
			effective, err = c.Quantize(&gap)
			if err != nil {
				return HealResult{}, err
			}
		}
	}
	var hpAfter, overheal apd.Decimal
	if err := c.dc.Add(&hpAfter, current, effective); err != nil {
		return HealResult{}, err
	}
	if err := c.dc.Sub(&overheal, amountQ, effective); err != nil {
		return HealResult{}, err
	}
	hpAfterQ, err := c.Quantize(&hpAfter)
	if err != nil {
		return HealResult{}, err
	}
	overhealQ, err := c.Quantize(&overheal)
	if err != nil {
		return HealResult{}, err
	}
	return HealResult{
		PotentialHeal: amountQ,
		EffectiveHeal: effective,
		HPAfter:       hpAfterQ,
		Overheal:      overhealQ,
	}, nil
}

// HealConversion computes raw healing from actual enemy HP loss * ratio.
func (c *Calculator) HealConversion(actualEnemyHPLoss, ratio *apd.Decimal) (*apd.Decimal, error) {
	a, err := validatePositive(actualEnemyHPLoss, true)
	if err != nil {
		return nil, err
	}
	r, err := validatePositive(ratio, true)
	if err != nil {
		return nil, err
	}
	var out apd.Decimal
	if err := c.dc.Mul(&out, a, r); err != nil {
		return nil, err
	}
	return &out, nil
}

// HPAfterMaxChange rescales HP proportionally when max HP changes cleanly.
func (c *Calculator) HPAfterMaxChange(hp, oldMax, newMax *apd.Decimal) (*apd.Decimal, error) {
	cur, err := validatePositive(hp, true)
	if err != nil {
		return nil, err
	}
	oldM, err := validatePositive(oldMax, false)
	if err != nil {
		return nil, err
	}
	newM, err := validatePositive(newMax, false)
	if err != nil {
		return nil, err
	}
	if cur.Cmp(oldM) > 0 {
		return nil, errors.New("HP exceeds old maximum")
	}
	var ratio, scaled apd.Decimal
	if err := c.dc.Quo(&ratio, cur, oldM); err != nil {
		return nil, err
	}
	if err := c.dc.Mul(&scaled, &ratio, newM); err != nil {
		return nil, err
	}
	qNew, err := c.Quantize(newM)
	if err != nil {
		return nil, err
	}
	qScaled, err := c.Quantize(&scaled)
	if err != nil {
		return nil, err
	}
	if qScaled.Cmp(qNew) < 0 {
		return qScaled, nil
	}
	return qNew, nil
}

// AtomicRatioSwap swaps ally HP ratios atomically clamped within [min(1, max), max].
func (c *Calculator) AtomicRatioSwap(hpA, maxA, hpB, maxB *apd.Decimal) (*apd.Decimal, *apd.Decimal, error) {
	a, err := validatePositive(hpA, false)
	if err != nil {
		return nil, nil, err
	}
	am, err := validatePositive(maxA, false)
	if err != nil {
		return nil, nil, err
	}
	b, err := validatePositive(hpB, false)
	if err != nil {
		return nil, nil, err
	}
	bm, err := validatePositive(maxB, false)
	if err != nil {
		return nil, nil, err
	}
	if a.Cmp(am) > 0 || b.Cmp(bm) > 0 {
		return nil, nil, errors.New("HP exceeds maximum")
	}

	var rb, ra, naRaw, nbRaw apd.Decimal
	if err := c.dc.Quo(&rb, b, bm); err != nil {
		return nil, nil, err
	}
	if err := c.dc.Mul(&naRaw, &rb, am); err != nil {
		return nil, nil, err
	}
	if err := c.dc.Quo(&ra, a, am); err != nil {
		return nil, nil, err
	}
	if err := c.dc.Mul(&nbRaw, &ra, bm); err != nil {
		return nil, nil, err
	}

	naQ, err := c.Quantize(&naRaw)
	if err != nil {
		return nil, nil, err
	}
	nbQ, err := c.Quantize(&nbRaw)
	if err != nil {
		return nil, nil, err
	}
	amQ, err := c.Quantize(am)
	if err != nil {
		return nil, nil, err
	}
	bmQ, err := c.Quantize(bm)
	if err != nil {
		return nil, nil, err
	}

	return clampSwapHP(naQ, am, amQ), clampSwapHP(nbQ, bm, bmQ), nil
}

func clampSwapHP(val, rawMax, qMax *apd.Decimal) *apd.Decimal {
	floor := oneDec
	if rawMax.Cmp(floor) < 0 {
		floor = rawMax
	}
	res := val
	if res.Cmp(floor) < 0 {
		res = cloneDec(floor)
	}
	if res.Cmp(qMax) > 0 {
		res = cloneDec(qMax)
	}
	return res
}

// SplitTotal divides total into count milli-HP packets summing exactly to Quantize(total).
func (c *Calculator) SplitTotal(total *apd.Decimal, count int) ([]*apd.Decimal, error) {
	if count < 1 || count > 100000 {
		return nil, errors.New("count must be in [1, 100000]")
	}
	tPos, err := validatePositive(total, true)
	if err != nil {
		return nil, err
	}
	tQ, err := c.Quantize(tPos)
	if err != nil {
		return nil, err
	}
	var unitsDec apd.Decimal
	if err := c.dc.Mul(&unitsDec, tQ, thousandDec); err != nil {
		return nil, err
	}
	units, err := unitsDec.Int64()
	if err != nil {
		return nil, err
	}
	q, r := pycompat.DivMod(units, int64(count))
	out := make([]*apd.Decimal, count)
	for i := 0; i < count; i++ {
		val := q
		if int64(i) < r {
			val++
		}
		var d apd.Decimal
		if err := c.dc.Mul(&d, apd.New(val, 0), milliDec); err != nil {
			return nil, err
		}
		out[i] = &d
	}
	return out, nil
}

// TickOffsets returns periodic millisecond offsets for durationMS and intervalMS.
func TickOffsets(durationMS, intervalMS int64, immediate bool) ([]int64, error) {
	if err := checkIntMS(durationMS, false); err != nil {
		return nil, err
	}
	if err := checkIntMS(intervalMS, true); err != nil {
		return nil, err
	}
	if durationMS/intervalMS > 100000 {
		return nil, errors.New("unreasonable tick count")
	}
	var out []int64
	if immediate {
		out = append(out, 0)
	}
	for t := intervalMS; t <= durationMS; t += intervalMS {
		out = append(out, t)
	}
	return out, nil
}

// CooldownMS calculates skill cooldown with CDR additive pool capped at 50%, rounded toward +inf.
func (c *Calculator) CooldownMS(baseMS int64, cdrAdd []*apd.Decimal) (int64, error) {
	if err := checkIntMS(baseMS, false); err != nil {
		return 0, err
	}
	if baseMS == 0 {
		return 0, nil
	}
	var sum apd.Decimal
	for _, x := range cdrAdd {
		if err := c.dc.Add(&sum, &sum, nonNil(x)); err != nil {
			return 0, err
		}
	}
	if sum.Cmp(zeroDec) < 0 {
		sum.Set(zeroDec)
	}
	if sum.Cmp(cdrCapDec) > 0 {
		sum.Set(cdrCapDec)
	}
	var oneMinus, result apd.Decimal
	if err := c.dc.Sub(&oneMinus, oneDec, &sum); err != nil {
		return 0, err
	}
	if err := c.dc.Mul(&result, apd.New(baseMS, 0), &oneMinus); err != nil {
		return 0, err
	}
	return c.dc.CeilInt64(&result)
}

// FireIntervalMS computes basic attack interval clamped to speed factor [0.25, 3], min 1ms.
func (c *Calculator) FireIntervalMS(baseMS int64, speedBonusAdd []*apd.Decimal) (int64, error) {
	if err := checkIntMS(baseMS, true); err != nil {
		return 0, err
	}
	var sum, factor, result apd.Decimal
	for _, x := range speedBonusAdd {
		if err := c.dc.Add(&sum, &sum, nonNil(x)); err != nil {
			return 0, err
		}
	}
	if err := c.dc.Add(&factor, oneDec, &sum); err != nil {
		return 0, err
	}
	if factor.Cmp(minSpeedDec) < 0 {
		factor.Set(minSpeedDec)
	}
	if factor.Cmp(threeDec) > 0 {
		factor.Set(threeDec)
	}
	if err := c.dc.Quo(&result, apd.New(baseMS, 0), &factor); err != nil {
		return 0, err
	}
	ceiled, err := c.dc.CeilInt64(&result)
	if err != nil {
		return 0, err
	}
	if ceiled < 1 {
		return 1, nil
	}
	return ceiled, nil
}

// ReduceCooldownFlat subtracts amountMS from remainingMS clamped at 0.
func ReduceCooldownFlat(remainingMS, amountMS int64) (int64, error) {
	if err := checkIntMS(remainingMS, false); err != nil {
		return 0, err
	}
	if err := checkIntMS(amountMS, false); err != nil {
		return 0, err
	}
	if remainingMS <= amountMS {
		return 0, nil
	}
	return remainingMS - amountMS, nil
}

// ReduceCooldownPercent reduces cooldown by ratio of "remaining" or "base" MS, rounded up.
func (c *Calculator) ReduceCooldownPercent(remainingMS int64, ratio *apd.Decimal, basis string, baseMS *int64) (int64, error) {
	if err := checkIntMS(remainingMS, false); err != nil {
		return 0, err
	}
	r, err := validateFraction(ratio)
	if err != nil {
		return 0, err
	}
	var b int64
	switch basis {
	case "remaining":
		b = remainingMS
	case "base":
		if baseMS == nil {
			return 0, ErrUnresolvedFormula
		}
		if err := checkIntMS(*baseMS, false); err != nil {
			return 0, err
		}
		b = *baseMS
	default:
		return 0, ErrUnresolvedFormula
	}
	var prod, val apd.Decimal
	if err := c.dc.Mul(&prod, apd.New(b, 0), r); err != nil {
		return 0, err
	}
	if err := c.dc.Sub(&val, apd.New(remainingMS, 0), &prod); err != nil {
		return 0, err
	}
	if val.Cmp(zeroDec) < 0 {
		val.Set(zeroDec)
	}
	return c.dc.CeilInt64(&val)
}

// Charges tracks multi-charge skill pools cleanly using relative tick increments.
type Charges struct {
	Maximum        int   `arena:"non_deadline"`
	Available      int   `arena:"non_deadline"`
	RechargeMS     int64 `arena:"non_deadline"`
	HasTimer       bool
	RemainingMS    int64 `arena:"non_deadline"`
	GapRemainingMS int64 `arena:"non_deadline"`
}

// NewCharges validates and builds a Charges value.
func NewCharges(maximum, available int, rechargeMS int64, remainingMS *int64, gapRemainingMS int64) (Charges, error) {
	if maximum < 1 || available < 0 || available > maximum {
		return Charges{}, errors.New("invalid charge count")
	}
	if err := checkIntMS(rechargeMS, true); err != nil {
		return Charges{}, err
	}
	if err := checkIntMS(gapRemainingMS, false); err != nil {
		return Charges{}, err
	}
	c := Charges{
		Maximum:        maximum,
		Available:      available,
		RechargeMS:     rechargeMS,
		GapRemainingMS: gapRemainingMS,
	}
	if available == maximum {
		if remainingMS != nil {
			return Charges{}, errors.New("full charge pool has no running recharge timer")
		}
	} else {
		if remainingMS == nil {
			return Charges{}, errors.New("non-full charge pool requires a running timer")
		}
		if err := checkIntMS(*remainingMS, true); err != nil {
			return Charges{}, err
		}
		c.HasTimer = true
		c.RemainingMS = *remainingMS
	}
	return c, nil
}

// Spend consumes 1 charge and applies useGapMS internal cast delay.
func (ch Charges) Spend(useGapMS int64) (Charges, error) {
	if err := checkIntMS(useGapMS, false); err != nil {
		return Charges{}, err
	}
	if ch.Available == 0 || ch.GapRemainingMS > 0 {
		return Charges{}, errors.New("skill is not ready")
	}
	next := ch
	next.Available--
	if ch.Available == ch.Maximum {
		next.HasTimer = true
		next.RemainingMS = ch.RechargeMS
	}
	next.GapRemainingMS = useGapMS
	return next, nil
}

// Advance steps recharge timers and gap timer forward by elapsedMS.
func (ch Charges) Advance(elapsedMS int64) (Charges, error) {
	if err := checkIntMS(elapsedMS, false); err != nil {
		return Charges{}, err
	}
	dt := elapsedMS
	next := ch
	if dt >= next.GapRemainingMS {
		next.GapRemainingMS = 0
	} else {
		next.GapRemainingMS -= dt
	}
	for next.Available < next.Maximum && next.HasTimer && dt >= next.RemainingMS {
		dt -= next.RemainingMS
		next.Available++
		if next.Available < next.Maximum {
			next.HasTimer = true
			next.RemainingMS = next.RechargeMS
		} else {
			next.HasTimer = false
			next.RemainingMS = 0
		}
	}
	if next.HasTimer {
		next.RemainingMS -= dt
	}
	return next, nil
}

// Reset restores full charges immediately, optionally clearing GapRemainingMS.
func (ch Charges) Reset(clearGap bool) Charges {
	next := ch
	next.Available = next.Maximum
	next.HasTimer = false
	next.RemainingMS = 0
	if clearGap {
		next.GapRemainingMS = 0
	}
	return next
}

// OwnedSkin describes a player's skin entitlement row resolved by the ownership adapter.
type OwnedSkin struct {
	TankID        string
	Quality       int
	Owned         bool
	ActivityValid bool
}

// ActiveSkinTypes computes active skin bonus categories for tankID matching hasSkinAttrActive.
func ActiveSkinTypes(tankID string, skins []OwnedSkin) map[int]struct{} {
	qualities := make(map[int]struct{})
	for _, s := range skins {
		if s.TankID == tankID && s.Owned && s.ActivityValid && s.Quality >= 2 && s.Quality <= 5 {
			qualities[s.Quality] = struct{}{}
		}
	}
	active := make(map[int]struct{}, len(qualities)+4)
	for q := range qualities {
		active[q-1] = struct{}{}
	}
	if len(qualities) >= 1 {
		active[11] = struct{}{}
	}
	if len(qualities) >= 2 {
		active[12] = struct{}{}
	}
	if len(qualities) >= 3 {
		if _, hasQ5 := qualities[5]; hasQ5 {
			active[13] = struct{}{}
		}
	}
	if len(qualities) == 4 {
		active[14] = struct{}{}
	}
	return active
}

// SkinBonusRow mirrors one SkinAttrTemplate row classified by combat_data.py.
type SkinBonusRow struct {
	Row1Based   int
	TankID      string
	ActiveType  int
	Kind        string // "born_buff_reference" or "stat_modifier"
	BuffID      int
	ValueType   int // 1=flat, 2=percent
	AttributeID int
	Amount      *apd.Decimal
}

// SkinBonuses aggregates flat, percent, and born-buff skin bonuses once per source row.
type SkinBonuses struct {
	FlatPre     map[int]*apd.Decimal
	PercentAdd  map[int]*apd.Decimal
	BornBuffIDs []string
}

// ComputeSkinBonuses sums active bonus rows without double-counting duplicate row IDs.
func (c *Calculator) ComputeSkinBonuses(tankID string, activeTypes map[int]struct{}, rows []SkinBonusRow) (SkinBonuses, error) {
	flat := make(map[int]*apd.Decimal)
	pct := make(map[int]*apd.Decimal)
	buffs := make(map[string]struct{})
	seen := make(map[int]struct{})

	for _, row := range rows {
		if row.TankID != tankID {
			continue
		}
		if _, ok := activeTypes[row.ActiveType]; !ok {
			continue
		}
		if _, dup := seen[row.Row1Based]; dup {
			return SkinBonuses{}, errors.New("duplicate bonus row supplied")
		}
		seen[row.Row1Based] = struct{}{}

		switch row.Kind {
		case "born_buff_reference":
			buffs[strconv.Itoa(row.BuffID)] = struct{}{}
		case "stat_modifier":
			var bucket map[int]*apd.Decimal
			switch row.ValueType {
			case 1:
				bucket = flat
			case 2:
				bucket = pct
			default:
				return SkinBonuses{}, ErrUnresolvedFormula
			}
			prev := bucket[row.AttributeID]
			if prev == nil {
				prev = zeroDec
			}
			var sum apd.Decimal
			if err := c.dc.Add(&sum, prev, nonNil(row.Amount)); err != nil {
				return SkinBonuses{}, err
			}
			bucket[row.AttributeID] = &sum
		default:
			return SkinBonuses{}, ErrUnresolvedFormula
		}
	}

	buffList := make([]string, 0, len(buffs))
	for b := range buffs {
		buffList = append(buffList, b)
	}
	slices.Sort(buffList)

	return SkinBonuses{
		FlatPre:     flat,
		PercentAdd:  pct,
		BornBuffIDs: buffList,
	}, nil
}

func validDamageSchool(s School) bool {
	return s == SchoolPhysical || s == SchoolEnergy || s == SchoolTrue
}

func validShieldSchool(s ShieldSchool) bool {
	return s == ShieldAll || s == ShieldPhysical || s == ShieldEnergy || s == ShieldTrue
}

func nonNil(d *apd.Decimal) *apd.Decimal {
	if d == nil {
		return zeroDec
	}
	return d
}

func defaultDec(d, def *apd.Decimal) *apd.Decimal {
	if d == nil {
		return def
	}
	return d
}

func cloneDec(d *apd.Decimal) *apd.Decimal {
	var cp apd.Decimal
	cp.Set(d)
	return &cp
}

func validatePositive(d *apd.Decimal, allowZero bool) (*apd.Decimal, error) {
	if d == nil {
		return nil, errors.New("decimal must not be nil")
	}
	cmp := d.Cmp(zeroDec)
	if cmp < 0 || (!allowZero && cmp == 0) {
		return nil, errors.New("expected positive/nonnegative decimal")
	}
	return d, nil
}

func validateFraction(d *apd.Decimal) (*apd.Decimal, error) {
	if d == nil {
		return nil, errors.New("fraction decimal must not be nil")
	}
	if d.Cmp(zeroDec) < 0 || d.Cmp(oneDec) > 0 {
		return nil, errors.New("expected fraction in [0, 1]")
	}
	return d, nil
}

func checkIntMS(n int64, positiveOnly bool) error {
	if positiveOnly && n < 1 {
		return errors.New("milliseconds must be positive")
	}
	if !positiveOnly && n < 0 {
		return errors.New("milliseconds must be nonnegative")
	}
	return nil
}
