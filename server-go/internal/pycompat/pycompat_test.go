package pycompat

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/cockroachdb/apd/v3"
)

type pycompatVectors struct {
	SchemaVersion int `json:"schema_version"`
	Round         []struct {
		X        float64 `json:"x"`
		Expected int64   `json:"expected"`
	} `json:"round"`
	FloordivMod []struct {
		A   int64 `json:"a"`
		B   int64 `json:"b"`
		Div int64 `json:"div"`
		Mod int64 `json:"mod"`
	} `json:"floordiv_mod"`
	IntTrunc []struct {
		X        float64 `json:"x"`
		Expected int64   `json:"expected"`
	} `json:"int_trunc"`
	DecimalBasic []struct {
		Op       string `json:"op"`
		A        string `json:"a"`
		B        string `json:"b"`
		Expected any    `json:"expected"`
	} `json:"decimal_basic"`
	ArmorMultiplier []struct {
		Effective string `json:"effective"`
		K         string `json:"k"`
		Expected  string `json:"expected"`
	} `json:"armor_multiplier"`
	DamageAmount []struct {
		Name   string `json:"name"`
		Params struct {
			Raw                      string   `json:"raw"`
			School                   string   `json:"school"`
			Armor                    string   `json:"armor"`
			ReductionPct             string   `json:"reduction_pct"`
			ReductionFlat            string   `json:"reduction_flat"`
			PenetrationPct           string   `json:"penetration_pct"`
			PenetrationFlat          string   `json:"penetration_flat"`
			SourceConditionMult      string   `json:"source_condition_multiplier"`
			TargetClassMult          string   `json:"target_class_multiplier"`
			OutgoingBonus            string   `json:"outgoing_bonus"`
			IncomingBonus            string   `json:"incoming_bonus"`
			Reductions               []string `json:"reductions"`
			Critical                 bool     `json:"critical"`
			CanCritical              bool     `json:"can_critical"`
			CriticalMultiplier       string   `json:"critical_multiplier"`
			InverseArmor             bool     `json:"inverse_armor"`
			ArmorConstant            string   `json:"armor_constant"`
		} `json:"params"`
		Expected string `json:"expected"`
	} `json:"damage_amount"`
	CooldownMs []struct {
		BaseMs   int64    `json:"base_ms"`
		CDR      []string `json:"cdr"`
		Expected int64    `json:"expected"`
	} `json:"cooldown_ms"`
	FireIntervalMs []struct {
		BaseMs   int64    `json:"base_ms"`
		Bonus    []string `json:"bonus"`
		Expected int64    `json:"expected"`
	} `json:"fire_interval_ms"`
	HPAfterMaxChange []struct {
		HP       string `json:"hp"`
		OldMax   string `json:"old_max"`
		NewMax   string `json:"new_max"`
		Expected string `json:"expected"`
	} `json:"hp_after_max_change"`
	SplitTotal []struct {
		Total    string   `json:"total"`
		Count    int64    `json:"count"`
		Expected []string `json:"expected"`
	} `json:"split_total"`
}

func loadVectors(t *testing.T) pycompatVectors {
	t.Helper()
	path := filepath.Join("..", "..", "testdata", "golden", "pycompat_vectors.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read vectors %s: %v", path, err)
	}
	var v pycompatVectors
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatalf("unmarshal vectors: %v", err)
	}
	return v
}

func decOr(s, def string) *apd.Decimal {
	if s == "" {
		return MustDecimal(def)
	}
	return MustDecimal(s)
}

func maxDec(a, b *apd.Decimal) *apd.Decimal {
	if a.Cmp(b) >= 0 {
		return a
	}
	return b
}

func minDec(a, b *apd.Decimal) *apd.Decimal {
	if a.Cmp(b) <= 0 {
		return a
	}
	return b
}

func TestPythonMathParity(t *testing.T) {
	v := loadVectors(t)
	for _, tc := range v.Round {
		if got := Round(tc.X); got != tc.Expected {
			t.Errorf("Round(%v) = %d, want %d", tc.X, got, tc.Expected)
		}
	}
	for _, tc := range v.FloordivMod {
		if got := FloorDiv(tc.A, tc.B); got != tc.Div {
			t.Errorf("FloorDiv(%d, %d) = %d, want %d", tc.A, tc.B, got, tc.Div)
		}
		if got := Mod(tc.A, tc.B); got != tc.Mod {
			t.Errorf("Mod(%d, %d) = %d, want %d", tc.A, tc.B, got, tc.Mod)
		}
		q, r := DivMod(tc.A, tc.B)
		if q != tc.Div || r != tc.Mod {
			t.Errorf("DivMod(%d, %d) = (%d, %d), want (%d, %d)", tc.A, tc.B, q, r, tc.Div, tc.Mod)
		}
	}
	for _, tc := range v.IntTrunc {
		if got := IntTrunc(tc.X); got != tc.Expected {
			t.Errorf("IntTrunc(%v) = %d, want %d", tc.X, got, tc.Expected)
		}
	}
}

func TestMathPanics(t *testing.T) {
	assertPanic := func(name string, fn func()) {
		t.Helper()
		defer func() {
			if recover() == nil {
				t.Fatalf("%s: expected panic", name)
			}
		}()
		fn()
	}
	assertPanic("FloorDiv/0", func() { FloorDiv(1, 0) })
	assertPanic("Mod/0", func() { Mod(1, 0) })
	assertPanic("DivMod/0", func() { DivMod(1, 0) })
	assertPanic("Round(NaN)", func() { Round(math.NaN()) })
	assertPanic("IntTrunc(Inf)", func() { IntTrunc(math.Inf(1)) })
}

func TestDecimalBasicParity(t *testing.T) {
	v := loadVectors(t)
	ctx := NewDecimalContext()
	for _, tc := range v.DecimalBasic {
		a := MustDecimal(tc.A)
		var out apd.Decimal
		switch tc.Op {
		case "add":
			if err := ctx.Add(&out, a, MustDecimal(tc.B)); err != nil {
				t.Fatalf("add error: %v", err)
			}
			if got, want := FormatString(&out), tc.Expected.(string); got != want {
				t.Errorf("add(%s, %s) = %s, want %s", tc.A, tc.B, got, want)
			}
		case "sub":
			if err := ctx.Sub(&out, a, MustDecimal(tc.B)); err != nil {
				t.Fatalf("sub error: %v", err)
			}
			if got, want := FormatString(&out), tc.Expected.(string); got != want {
				t.Errorf("sub(%s, %s) = %s, want %s", tc.A, tc.B, got, want)
			}
		case "mul":
			if err := ctx.Mul(&out, a, MustDecimal(tc.B)); err != nil {
				t.Fatalf("mul error: %v", err)
			}
			if got, want := FormatString(&out), tc.Expected.(string); got != want {
				t.Errorf("mul(%s, %s) = %s, want %s", tc.A, tc.B, got, want)
			}
		case "quo":
			if err := ctx.Quo(&out, a, MustDecimal(tc.B)); err != nil {
				t.Fatalf("quo error: %v", err)
			}
			if got, want := FormatString(&out), tc.Expected.(string); got != want {
				t.Errorf("quo(%s, %s) = %s, want %s", tc.A, tc.B, got, want)
			}
		case "quantize_milli":
			if err := ctx.QuantizeMilli(&out, a); err != nil {
				t.Fatalf("quantize error: %v", err)
			}
			if got, want := FormatString(&out), tc.Expected.(string); got != want {
				t.Errorf("quantize(%s) = %s, want %s", tc.A, got, want)
			}
		case "ceil_int":
			got, err := ctx.CeilInt64(a)
			if err != nil {
				t.Fatalf("ceil error: %v", err)
			}
			want := int64(tc.Expected.(float64))
			if got != want {
				t.Errorf("ceil(%s) = %d, want %d", tc.A, got, want)
			}
		default:
			t.Fatalf("unknown op %q", tc.Op)
		}
	}
}

func computeArmorMultiplier(t *testing.T, ctx *DecimalContext, eff, k *apd.Decimal) *apd.Decimal {
	t.Helper()
	var sum, ratio, res apd.Decimal
	zero := DecimalFromInt(0)
	two := DecimalFromInt(2)
	if eff.Cmp(zero) >= 0 {
		if err := ctx.Add(&sum, k, eff); err != nil {
			t.Fatal(err)
		}
		if err := ctx.Quo(&res, k, &sum); err != nil {
			t.Fatal(err)
		}
		return &res
	}
	if err := ctx.Sub(&sum, k, eff); err != nil {
		t.Fatal(err)
	}
	if err := ctx.Quo(&ratio, k, &sum); err != nil {
		t.Fatal(err)
	}
	if err := ctx.Sub(&res, two, &ratio); err != nil {
		t.Fatal(err)
	}
	return &res
}

func TestCombatMathFormulaParity(t *testing.T) {
	v := loadVectors(t)
	ctx := NewDecimalContext()
	zero := DecimalFromInt(0)
	one := DecimalFromInt(1)

	for _, tc := range v.ArmorMultiplier {
		got := computeArmorMultiplier(t, ctx, MustDecimal(tc.Effective), MustDecimal(tc.K))
		want := MustDecimal(tc.Expected)
		if got.Cmp(want) != 0 {
			t.Errorf("armor_multiplier(%s, %s) numeric = %s, want %s", tc.Effective, tc.K, FormatString(got), tc.Expected)
		}
		var reducedGot, reducedWant apd.Decimal
		ctx.Reduce(&reducedGot, got)
		ctx.Reduce(&reducedWant, want)
		if FormatString(&reducedGot) != FormatString(&reducedWant) {
			t.Errorf("armor_multiplier(%s, %s) reduced = %s, want %s", tc.Effective, tc.K, FormatString(&reducedGot), FormatString(&reducedWant))
		}
	}

	for _, tc := range v.DamageAmount {
		p := tc.Params
		raw := decOr(p.Raw, "0")
		armor := decOr(p.Armor, "0")
		redPct := decOr(p.ReductionPct, "0")
		redFlat := decOr(p.ReductionFlat, "0")
		penPct := decOr(p.PenetrationPct, "0")
		penFlat := decOr(p.PenetrationFlat, "0")
		srcCond := decOr(p.SourceConditionMult, "1")
		tgtClass := decOr(p.TargetClassMult, "1")
		outBonus := decOr(p.OutgoingBonus, "0")
		inBonus := decOr(p.IncomingBonus, "0")
		critMult := decOr(p.CriticalMultiplier, "2")
		armorK := decOr(p.ArmorConstant, "300")

		var tmp1, tmp2, reducedArmor, effArmor apd.Decimal
		_ = ctx.Sub(&tmp1, one, redPct)
		_ = ctx.Mul(&tmp2, armor, &tmp1)
		_ = ctx.Sub(&reducedArmor, &tmp2, redFlat)
		if reducedArmor.Cmp(zero) < 0 {
			effArmor.Set(&reducedArmor)
		} else {
			_ = ctx.Sub(&tmp1, one, penPct)
			_ = ctx.Mul(&tmp2, &reducedArmor, &tmp1)
			_ = ctx.Sub(&tmp1, &tmp2, penFlat)
			effArmor.Set(maxDec(zero, &tmp1))
		}

		var val, outFactor, inFactor apd.Decimal
		_ = ctx.Mul(&tmp1, raw, srcCond)
		_ = ctx.Mul(&val, &tmp1, tgtClass)
		_ = ctx.Add(&tmp1, one, outBonus)
		outFactor.Set(maxDec(zero, &tmp1))
		_ = ctx.Add(&tmp1, one, inBonus)
		inFactor.Set(maxDec(zero, &tmp1))

		if p.School != "true" {
			if p.Critical && p.CanCritical {
				_ = ctx.Mul(&tmp1, &val, critMult)
				val.Set(&tmp1)
			}
			var armorFactor apd.Decimal
			if p.InverseArmor {
				a := maxDec(zero, &reducedArmor)
				_ = ctx.Add(&tmp1, armorK, a)
				_ = ctx.Quo(&tmp2, a, &tmp1)
				_ = ctx.Add(&armorFactor, one, &tmp2)
			} else {
				armorFactor.Set(computeArmorMultiplier(t, ctx, &effArmor, armorK))
			}
			_ = ctx.Mul(&tmp1, &val, &outFactor)
			_ = ctx.Mul(&tmp2, &tmp1, &armorFactor)
			_ = ctx.Mul(&val, &tmp2, &inFactor)
			for _, r := range p.Reductions {
				_ = ctx.Sub(&tmp1, one, MustDecimal(r))
				_ = ctx.Mul(&tmp2, &val, &tmp1)
				val.Set(&tmp2)
			}
		}

		var finalVal apd.Decimal
		if err := ctx.QuantizeMilli(&finalVal, &val); err != nil {
			t.Fatal(err)
		}
		if got := FormatString(&finalVal); got != tc.Expected {
			t.Errorf("damage_amount(%s) = %s, want %s", tc.Name, got, tc.Expected)
		}
	}

	half := MustDecimal("0.50")
	for _, tc := range v.CooldownMs {
		sum := apd.New(0, 0)
		for _, c := range tc.CDR {
			_ = ctx.Add(sum, sum, MustDecimal(c))
		}
		cdr := minDec(half, maxDec(zero, sum))
		var oneMinus, scaled apd.Decimal
		_ = ctx.Sub(&oneMinus, one, cdr)
		_ = ctx.Mul(&scaled, DecimalFromInt(tc.BaseMs), &oneMinus)
		got, err := ctx.CeilInt64(&scaled)
		if err != nil {
			t.Fatal(err)
		}
		if got != tc.Expected {
			t.Errorf("cooldown_ms(%d, %v) = %d, want %d", tc.BaseMs, tc.CDR, got, tc.Expected)
		}
	}

	quarter := MustDecimal("0.25")
	three := DecimalFromInt(3)
	for _, tc := range v.FireIntervalMs {
		sum := apd.New(0, 0)
		for _, b := range tc.Bonus {
			_ = ctx.Add(sum, sum, MustDecimal(b))
		}
		_ = ctx.Add(sum, one, sum)
		factor := minDec(three, maxDec(quarter, sum))
		var ratio apd.Decimal
		_ = ctx.Quo(&ratio, DecimalFromInt(tc.BaseMs), factor)
		got, err := ctx.CeilInt64(&ratio)
		if err != nil {
			t.Fatal(err)
		}
		if got < 1 {
			got = 1
		}
		if got != tc.Expected {
			t.Errorf("fire_interval_ms(%d, %v) = %d, want %d", tc.BaseMs, tc.Bonus, got, tc.Expected)
		}
	}

	for _, tc := range v.HPAfterMaxChange {
		var ratio, scaled, qNew, qScaled apd.Decimal
		newMax := MustDecimal(tc.NewMax)
		_ = ctx.Quo(&ratio, MustDecimal(tc.HP), MustDecimal(tc.OldMax))
		_ = ctx.Mul(&scaled, &ratio, newMax)
		_ = ctx.QuantizeMilli(&qNew, newMax)
		_ = ctx.QuantizeMilli(&qScaled, &scaled)
		got := minDec(&qNew, &qScaled)
		if FormatString(got) != tc.Expected {
			t.Errorf("hp_after_max_change(%s, %s, %s) = %s, want %s", tc.HP, tc.OldMax, tc.NewMax, FormatString(got), tc.Expected)
		}
	}

	qStep := MustDecimal("0.001")
	for _, tc := range v.SplitTotal {
		var qTot, unitsDec apd.Decimal
		_ = ctx.QuantizeMilli(&qTot, MustDecimal(tc.Total))
		_ = ctx.Quo(&unitsDec, &qTot, qStep)
		units, err := unitsDec.Int64()
		if err != nil {
			t.Fatal(err)
		}
		q, r := DivMod(units, tc.Count)
		got := make([]string, tc.Count)
		for i := range tc.Count {
			extra := int64(0)
			if i < r {
				extra = 1
			}
			var val apd.Decimal
			_ = ctx.Mul(&val, DecimalFromInt(q+extra), qStep)
			got[i] = FormatString(&val)
		}
		if !slices.Equal(got, tc.Expected) {
			t.Errorf("split_total(%s, %d) = %v, want %v", tc.Total, tc.Count, got, tc.Expected)
		}
	}
}

func TestOrderedMap(t *testing.T) {
	m := NewOrderedMap[string, int](4)
	if m.Len() != 0 || m.Has("a") {
		t.Fatal("expected empty OrderedMap")
	}

	m.Set("b", 2)
	m.Set("a", 1)
	m.Set("c", 3)
	m.Set("a", 10) // update in-place must preserve original order: b, a, c

	if got := m.Keys(); !slices.Equal(got, []string{"b", "a", "c"}) {
		t.Fatalf("Keys = %v, want [b a c]", got)
	}
	if got := m.Values(); !slices.Equal(got, []int{2, 10, 3}) {
		t.Fatalf("Values = %v, want [2 10 3]", got)
	}
	if v, ok := m.Get("a"); !ok || v != 10 {
		t.Fatalf("Get(a) = (%d, %v), want (10, true)", v, ok)
	}

	if !m.Delete("a") || m.Delete("missing") {
		t.Fatal("unexpected Delete result")
	}
	m.Set("a", 99) // re-insert appends to end: b, c, a
	if got := m.Keys(); !slices.Equal(got, []string{"b", "c", "a"}) {
		t.Fatalf("Keys after delete+reinsert = %v, want [b c a]", got)
	}

	clone := m.Clone()
	clone.Set("d", 4)
	if m.Has("d") {
		t.Fatal("Clone mutated original map")
	}

	var iterKeys []string
	for k := range m.All() {
		iterKeys = append(iterKeys, k)
	}
	if !slices.Equal(iterKeys, []string{"b", "c", "a"}) {
		t.Fatalf("All() keys = %v, want [b c a]", iterKeys)
	}
}

func BenchmarkRound(b *testing.B) {
	sink := int64(0)
	for i := range b.N {
		sink += Round(float64(i) + 0.5)
	}
	_ = sink
}

func BenchmarkFloorDivMod(b *testing.B) {
	sink := int64(0)
	for i := range b.N {
		q, r := DivMod(-int64(i)-7, 24)
		sink += q + r
	}
	_ = sink
}

func BenchmarkDecimalDamageChain(b *testing.B) {
	ctx := NewDecimalContext()
	raw := MustDecimal("320")
	armor := MustDecimal("125")
	k := MustDecimal("300")
	outFactor := MustDecimal("1.10")
	inFactor := MustDecimal("0.95")
	red := MustDecimal("0.80")
	var sum, factor, t1, t2, out apd.Decimal

	b.ResetTimer()
	for range b.N {
		_ = ctx.Add(&sum, k, armor)
		_ = ctx.Quo(&factor, k, &sum)
		_ = ctx.Mul(&t1, raw, outFactor)
		_ = ctx.Mul(&t2, &t1, &factor)
		_ = ctx.Mul(&t1, &t2, inFactor)
		_ = ctx.Mul(&t2, &t1, red)
		_ = ctx.QuantizeMilli(&out, &t2)
	}
}

func BenchmarkOrderedMapSetGetIter(b *testing.B) {
	for range b.N {
		m := NewOrderedMap[int, int](16)
		for k := range 16 {
			m.Set(k, k*10)
		}
		sum := 0
		for _, v := range m.All() {
			sum += v
		}
		_ = sum
	}
}
