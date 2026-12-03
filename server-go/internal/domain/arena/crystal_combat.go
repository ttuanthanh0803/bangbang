package arena

import (
	"math"

	"github.com/cockroachdb/apd/v3"

	"github.com/bangbang/server-go/internal/gamedata"
	"github.com/bangbang/server-go/internal/pycompat"
)

// CrystalAttr represents one frozen crystal or military attribute entry:
// (nAttrType, nValueType, fAttrValue). ValueType 1 = flat, ValueType 2 = rate.
type CrystalAttr struct {
	AttrType  int
	ValueType int
	Value     string
}

// CrystalCritKey caches per-hit critical rolls keyed by (actorID, damageKeyID).
type CrystalCritKey struct {
	ActorID int
	KeyID   uint32
}

// CrystalFlatFields maps flat crystal attribute types (nValueType == 1) to tank stat keys,
// matching server/domain/battle/crystal_combat.py::FLAT.
var CrystalFlatFields = map[int][]string{
	2:  {"iArmor", "iEgArmor"},
	4:  {"iAttack"},
	5:  {"iEgAtk"},
	6:  {"iArmor"},
	7:  {"iEgArmor"},
	8:  {"iCentesis"},
	9:  {"iEgCtsis"},
	12: {"iHp"},
}

// MilitaryFlatFields maps flat military attribute types (nValueType == 1) to tank stat keys,
// matching server/app/lobby/military_rank.py::FLAT.
var MilitaryFlatFields = map[int][]string{
	1:  {"iAttack", "iEgAtk"},
	3:  {"iCentesis", "iEgCtsis"},
	6:  {"iArmor"},
	7:  {"iEgArmor"},
	12: {"iHp"},
}

// LoadoutInfo holds match-frozen loadout attributes for an actor (crystals, military rank).
type LoadoutInfo struct {
	NPCTemplate        int
	Human              bool
	ObjectID           int
	BotLoadoutVersion  int
	Crystals           []CrystalAttr
	MilitaryStars      int
	MilitaryBuildStars int
	MilitaryAttrs      []CrystalAttr
	SkinAttrs          []CrystalAttr
	SkinBornBuffs      []int
}

// LoadoutEligible reports whether an actor is eligible for frozen crystal/guild/military loadouts,
// matching server/domain/bots/bot_loadouts.py::eligible.
// NPCs, clones, summons, and map objects never inherit a loadout.
func LoadoutEligible(actorID int, info LoadoutInfo) bool {
	if info.NPCTemplate != 0 {
		return false
	}
	if info.Human {
		return true
	}
	return 2 <= actorID && actorID <= 10 && info.ObjectID == actorID && info.BotLoadoutVersion == 1
}

// MilitaryEquipped reports whether military rank bonuses apply to the actor,
// matching server/app/lobby/military_rank.py::equipped.
func MilitaryEquipped(actorID int, info LoadoutInfo) bool {
	if !LoadoutEligible(actorID, info) {
		return false
	}
	if info.Human {
		return true
	}
	return info.MilitaryStars > 0 && info.MilitaryBuildStars == info.MilitaryStars
}

// CrystalCombat holds per-actor crystal combat state (crit cache and regen timer)
// and provides crystal bonus, stat, cooldown, crit, vamp, and regen calculations.
type CrystalCombat struct {
	Info   LoadoutInfo
	Crits  map[CrystalCritKey]bool
	HealAt Deadline
}

// NewCrystalCombat initializes CrystalCombat for an actor at startMS,
// scheduling the first regeneration tick at startMS + 5000.
func NewCrystalCombat(info LoadoutInfo, startMS int64) *CrystalCombat {
	c := &CrystalCombat{
		Info:  info,
		Crits: make(map[CrystalCritKey]bool),
	}
	c.HealAt.Set(startMS + 5000)
	return c
}

// Bonus sums crystal attribute values matching any attr in attributes with kind == valueType.
// Returns 0 if the actor is not loadout-eligible.
func (c *CrystalCombat) Bonus(dc *pycompat.DecimalContext, actorID int, attributes []int, valueType int) *apd.Decimal {
	zero := pycompat.DecimalFromInt(0)
	if c == nil || !LoadoutEligible(actorID, c.Info) || len(c.Info.Crystals) == 0 {
		return zero
	}
	if dc == nil {
		dc = pycompat.NewDecimalContext()
	}
	total := pycompat.DecimalFromInt(0)
	for _, entry := range c.Info.Crystals {
		if entry.ValueType != valueType || !containsInt(attributes, entry.AttrType) {
			continue
		}
		val, err := pycompat.ParseDecimal(entry.Value)
		if err != nil {
			continue
		}
		var sum apd.Decimal
		if err := dc.Add(&sum, total, val); err == nil {
			total = &sum
		}
	}
	return total
}

// ApplyCrystalFlat adds flat crystal bonuses (kind == 1) to stats in place,
// matching server/domain/battle/crystal_combat.py::apply_flat.
func ApplyCrystalFlat(dc *pycompat.DecimalContext, stats gamedata.Row, crystals []CrystalAttr) gamedata.Row {
	if stats == nil || len(crystals) == 0 {
		return stats
	}
	if dc == nil {
		dc = pycompat.NewDecimalContext()
	}
	for _, entry := range crystals {
		if entry.ValueType != 1 {
			continue
		}
		fields := CrystalFlatFields[entry.AttrType]
		if len(fields) == 0 {
			continue
		}
		val, err := pycompat.ParseDecimal(entry.Value)
		if err != nil {
			continue
		}
		for _, field := range fields {
			curStr := stats[field]
			if curStr == "" {
				curStr = "0"
			}
			cur, err := pycompat.ParseDecimal(curStr)
			if err != nil {
				continue
			}
			var sum apd.Decimal
			if err := dc.Add(&sum, cur, val); err == nil {
				stats[field] = pycompat.FormatString(&sum)
			}
		}
	}
	return stats
}

// ApplyMilitaryFlatRow adds flat military rank bonuses (kind == 1) to stats in place,
// matching server/app/lobby/military_rank.py::apply_flat.
func ApplyMilitaryFlatRow(dc *pycompat.DecimalContext, stats gamedata.Row, attrs []CrystalAttr) gamedata.Row {
	if stats == nil || len(attrs) == 0 {
		return stats
	}
	if dc == nil {
		dc = pycompat.NewDecimalContext()
	}
	for _, entry := range attrs {
		if entry.ValueType != 1 {
			continue
		}
		fields := MilitaryFlatFields[entry.AttrType]
		if len(fields) == 0 {
			continue
		}
		val, err := pycompat.ParseDecimal(entry.Value)
		if err != nil {
			continue
		}
		for _, field := range fields {
			curStr := stats[field]
			if curStr == "" {
				curStr = "0"
			}
			cur, err := pycompat.ParseDecimal(curStr)
			if err != nil {
				continue
			}
			var sum apd.Decimal
			if err := dc.Add(&sum, cur, val); err == nil {
				stats[field] = pycompat.FormatString(&sum)
			}
		}
	}
	return stats
}

// ApplySkinStats applies flat (ValueType == 1) and percent (ValueType == 2) skin bonuses to stats in place.
func ApplySkinStats(dc *pycompat.DecimalContext, stats gamedata.Row, attrs []CrystalAttr) gamedata.Row {
	if stats == nil || len(attrs) == 0 {
		return stats
	}
	if dc == nil {
		dc = pycompat.NewDecimalContext()
	}
	ApplyMilitaryFlatRow(dc, stats, attrs)

	pctByAttr := make(map[int]*apd.Decimal)
	for _, entry := range attrs {
		if entry.ValueType != 2 {
			continue
		}
		fields := MilitaryFlatFields[entry.AttrType]
		if len(fields) == 0 {
			continue
		}
		val, err := pycompat.ParseDecimal(entry.Value)
		if err != nil {
			continue
		}
		prev := pctByAttr[entry.AttrType]
		if prev == nil {
			prev = pycompat.DecimalFromInt(0)
		}
		var sum apd.Decimal
		if err := dc.Add(&sum, prev, val); err == nil {
			pctByAttr[entry.AttrType] = &sum
		}
	}
	one := pycompat.DecimalFromInt(1)
	for attrType, pct := range pctByAttr {
		var mult apd.Decimal
		if err := dc.Add(&mult, one, pct); err != nil {
			continue
		}
		for _, field := range MilitaryFlatFields[attrType] {
			curStr := stats[field]
			if curStr == "" {
				continue
			}
			cur, err := pycompat.ParseDecimal(curStr)
			if err != nil {
				continue
			}
			var scaled apd.Decimal
			if err := dc.Mul(&scaled, cur, &mult); err == nil {
				stats[field] = pycompat.FormatString(&scaled)
			}
		}
	}
	return stats
}

// MilitaryCooldownRate sums military rank cooldown reduction (attr 14, valueType 2),
// matching server/app/lobby/military_rank.py::cooldown_rate.
func MilitaryCooldownRate(dc *pycompat.DecimalContext, actorID int, info LoadoutInfo) *apd.Decimal {
	zero := pycompat.DecimalFromInt(0)
	if !MilitaryEquipped(actorID, info) || len(info.MilitaryAttrs) == 0 {
		return zero
	}
	if dc == nil {
		dc = pycompat.NewDecimalContext()
	}
	total := pycompat.DecimalFromInt(0)
	for _, entry := range info.MilitaryAttrs {
		if entry.AttrType == 14 && entry.ValueType == 2 {
			val, err := pycompat.ParseDecimal(entry.Value)
			if err != nil {
				continue
			}
			var sum apd.Decimal
			if err := dc.Add(&sum, total, val); err == nil {
				total = &sum
			}
		}
	}
	return total
}

// Cooldown computes effective skill cooldown in milliseconds, combining crystal CDR (attr 16),
// military rank CDR (attr 14), and battle level CDR (fSkillCoolTimeReduceRate),
// matching server/domain/battle/crystal_combat.py::cooldown.
func (c *CrystalCombat) Cooldown(
	a *Arena,
	actor *TankActor,
	durationMS int64,
	slot int,
	hasChargeSlot bool,
	levelEnabled bool,
	battleLevel int,
) int64 {
	if actor == nil {
		return durationMS
	}
	var dc *pycompat.DecimalContext
	var cat *gamedata.Catalog
	if a != nil {
		dc = a.DecCtx
		cat = a.Catalog
	}
	if dc == nil {
		dc = pycompat.NewDecimalContext()
	}

	crystalRate := c.Bonus(dc, actor.ID, []int{16}, 2)
	milRate := pycompat.DecimalFromInt(0)
	if c != nil {
		milRate = MilitaryCooldownRate(dc, actor.ID, c.Info)
	}
	var rate apd.Decimal
	_ = dc.Add(&rate, crystalRate, milRate)
	if rate.IsZero() {
		return BattleLevelCooldown(cat, dc, durationMS, slot, hasChargeSlot, levelEnabled, battleLevel)
	}
	if slot == 0 || ((slot == 1 || slot == 2 || slot == 10) && hasChargeSlot) {
		return durationMS
	}

	levelRate := pycompat.DecimalFromInt(0)
	if levelEnabled && cat != nil {
		if r, err := BattleExpRow(cat, battleLevel); err == nil {
			if parsed, err := pycompat.ParseDecimal(r["fSkillCoolTimeReduceRate"]); err == nil {
				levelRate = parsed
			}
		}
	}

	one := pycompat.DecimalFromInt(1)
	var mult apd.Decimal
	_ = dc.Sub(&mult, one, levelRate)
	_ = dc.Add(&mult, &mult, &rate)
	if mult.Sign() < 0 {
		mult = *pycompat.DecimalFromInt(0)
	}
	var scaled apd.Decimal
	_ = dc.Mul(&scaled, pycompat.DecimalFromInt(durationMS), &mult)
	rounded := roundDecimalHalfEven(&scaled)
	if rounded < 0 {
		return 0
	}
	return rounded
}

// CritOptions configures a crystal critical strike check.
type CritOptions struct {
	Basic     bool
	School    string
	Handled   bool
	Reflected bool
	Resolved  bool
}

// Critical evaluates and caches crystal basic-attack critical chance (attr 27),
// matching server/domain/battle/crystal_combat.py::critical.
func (c *CrystalCombat) Critical(a *Arena, actor *TankActor, key CrystalCritKey, opts CritOptions) bool {
	if c == nil || actor == nil {
		return false
	}
	var dc *pycompat.DecimalContext
	if a != nil {
		dc = a.DecCtx
	}
	rate := c.Bonus(dc, actor.ID, []int{27}, 2)
	if !opts.Basic || opts.School == "true" || opts.Handled || opts.Reflected || opts.Resolved || rate.Sign() <= 0 {
		return false
	}
	if c.Crits == nil {
		c.Crits = make(map[CrystalCritKey]bool)
	}
	if cached, ok := c.Crits[key]; ok {
		return cached
	}
	prob, err := rate.Float64()
	if err != nil {
		prob = 0
	}
	if prob > 1 {
		prob = 1
	}
	var rolled bool
	if a != nil && a.RNG != nil {
		rolled = a.RNG.Float64() < prob
	}
	c.Crits[key] = rolled
	return rolled
}

// VampOptions configures a crystal lifesteal/spell-vamp lookup.
type VampOptions struct {
	Basic     bool
	Reflected bool
	Resolved  bool
	Allowed   bool
}

// Vamp returns the crystal lifesteal (attr 28 for basic, attr 29 for skill) rate,
// matching server/domain/battle/crystal_combat.py::vamp.
func (c *CrystalCombat) Vamp(dc *pycompat.DecimalContext, actor, target *TankActor, opts VampOptions) *apd.Decimal {
	zero := pycompat.DecimalFromInt(0)
	if c == nil || actor == nil || target == nil {
		return zero
	}
	if !opts.Allowed || opts.Reflected || opts.Resolved || target.Camp == actor.Camp {
		return zero
	}
	attr := 29
	if opts.Basic {
		attr = 28
	}
	return c.Bonus(dc, actor.ID, []int{attr}, 2)
}

// RegenTick advances the 5-second crystal HP regeneration timer (attr 26, valueType 1)
// and applies RestoreHP for each elapsed 5000ms interval,
// matching server/domain/battle/crystal_combat.py::regenerate.
func (c *CrystalCombat) RegenTick(a *Arena, actor *TankActor, nowMS int64) {
	if c == nil || a == nil || actor == nil {
		return
	}
	amount := c.Bonus(a.DecCtx, actor.ID, []int{26}, 1)
	if amount.IsZero() {
		return
	}
	if !actor.Alive || actor.InStasis(nowMS) {
		c.HealAt.Set(nowMS + 5000)
		return
	}
	if !c.HealAt.Active {
		c.HealAt.Set(nowMS + 5000)
		return
	}
	for c.HealAt.AtMS <= nowMS {
		_, _ = actor.RestoreHP(a, amount, actor, c.HealAt.AtMS)
		c.HealAt.Set(c.HealAt.AtMS + 5000)
	}
}

func containsInt(slice []int, target int) bool {
	for _, v := range slice {
		if v == target {
			return true
		}
	}
	return false
}

var halfEvenCtx = apd.Context{
	Precision:   pycompat.DefaultDecimalPrecision,
	MaxExponent: apd.MaxExponent,
	MinExponent: apd.MinExponent,
	Rounding:    apd.RoundHalfEven,
}

func roundDecimalHalfEven(x *apd.Decimal) int64 {
	if x == nil {
		return 0
	}
	var q apd.Decimal
	if _, err := halfEvenCtx.Quantize(&q, x, 0); err != nil {
		f, _ := x.Float64()
		if math.IsNaN(f) || math.IsInf(f, 0) {
			return 0
		}
		return pycompat.Round(f)
	}
	if q.IsZero() && q.Negative {
		q.Negative = false
	}
	v, err := q.Int64()
	if err != nil {
		return 0
	}
	return v
}
