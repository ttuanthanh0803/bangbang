package combatmath_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"testing"

	"github.com/cockroachdb/apd/v3"

	"github.com/bangbang/server-go/internal/domain/combatmath"
	"github.com/bangbang/server-go/internal/pycompat"
)

type shieldJSON struct {
	ShieldID  string `json:"shield_id"`
	Remaining string `json:"remaining"`
	School    string `json:"school"`
	ExpiresMS int64  `json:"expires_ms"`
}

type combatmathVectors struct {
	Stats []struct {
		Name  string `json:"name"`
		Input struct {
			Base                   string   `json:"base"`
			FlatPre                []string `json:"flat_pre"`
			PercentAdd             []string `json:"percent_add"`
			IndependentMultipliers []string `json:"independent_multipliers"`
			FlatPost               []string `json:"flat_post"`
			LowerBound             *string  `json:"lower_bound"`
		} `json:"input"`
		Expected string `json:"expected"`
	} `json:"stats"`
	Damages []struct {
		Name  string `json:"name"`
		Input struct {
			Raw                       string   `json:"raw"`
			School                    string   `json:"school"`
			Armor                     string   `json:"armor"`
			ReductionPct              string   `json:"reduction_pct"`
			ReductionFlat             string   `json:"reduction_flat"`
			PenetrationPct            string   `json:"penetration_pct"`
			PenetrationFlat           string   `json:"penetration_flat"`
			SourceConditionMultiplier string   `json:"source_condition_multiplier"`
			TargetClassMultiplier     string   `json:"target_class_multiplier"`
			OutgoingBonus             string   `json:"outgoing_bonus"`
			IncomingBonus             string   `json:"incoming_bonus"`
			Reductions                []string `json:"reductions"`
			Critical                  bool     `json:"critical"`
			CanCritical               bool     `json:"can_critical"`
			CriticalMultiplier        string   `json:"critical_multiplier"`
			Immune                    bool     `json:"immune"`
			InverseArmor              bool     `json:"inverse_armor"`
			ArmorConstant             string   `json:"armor_constant"`
		} `json:"input"`
		Expected string `json:"expected"`
	} `json:"damages"`
	Hits []struct {
		Name     string       `json:"name"`
		Amount   string       `json:"amount"`
		HP       string       `json:"hp"`
		Shields  []shieldJSON `json:"shields"`
		School   string       `json:"school"`
		NowMS    int64        `json:"now_ms"`
		HPFloor  string       `json:"hp_floor"`
		Expected struct {
			PotentialDamage string       `json:"potential_damage"`
			ShieldAbsorbed  string       `json:"shield_absorbed"`
			HPLoss          string       `json:"hp_loss"`
			HPAfter         string       `json:"hp_after"`
			Overkill        string       `json:"overkill"`
			Killed          bool         `json:"killed"`
			Shields         []shieldJSON `json:"shields"`
			BrokenShieldIDs []string     `json:"broken_shield_ids"`
		} `json:"expected"`
	} `json:"hits"`
	Heals []struct {
		Name            string   `json:"name"`
		Raw             string   `json:"raw"`
		HP              string   `json:"hp"`
		MaxHP           string   `json:"max_hp"`
		OutgoingBonus   string   `json:"outgoing_bonus"`
		IncomingBonus   string   `json:"incoming_bonus"`
		WoundReductions []string `json:"wound_reductions"`
		Expected        struct {
			PotentialHeal string `json:"potential_heal"`
			EffectiveHeal string `json:"effective_heal"`
			HPAfter       string `json:"hp_after"`
			Overheal      string `json:"overheal"`
		} `json:"expected"`
	} `json:"heals"`
	Splits []struct {
		Total    string   `json:"total"`
		Count    int      `json:"count"`
		Expected []string `json:"expected"`
	} `json:"splits"`
	Cooldowns []struct {
		BaseMS   int64    `json:"base_ms"`
		CDRAdd   []string `json:"cdr_add"`
		Expected int64    `json:"expected"`
	} `json:"cooldowns"`
	FireIntervals []struct {
		BaseMS        int64    `json:"base_ms"`
		SpeedBonusAdd []string `json:"speed_bonus_add"`
		Expected      int64    `json:"expected"`
	} `json:"fire_intervals"`
	CDReduces []struct {
		RemainingMS int64  `json:"remaining_ms"`
		Ratio       string `json:"ratio"`
		Basis       string `json:"basis"`
		BaseMS      *int64 `json:"base_ms"`
		Expected    int64  `json:"expected"`
	} `json:"cd_reduces"`
	MaxChanges []struct {
		HP       interface{} `json:"hp"`
		OldMax   int64       `json:"old_max"`
		NewMax   int64       `json:"new_max"`
		Expected string      `json:"expected"`
	} `json:"max_changes"`
	Swaps []struct {
		HPA      string   `json:"hp_a"`
		MaxA     string   `json:"max_a"`
		HPB      string   `json:"hp_b"`
		MaxB     string   `json:"max_b"`
		Expected []string `json:"expected"`
	} `json:"swaps"`
	Skins struct {
		ActiveTypes []int             `json:"active_types"`
		FlatPre     map[string]string `json:"flat_pre"`
		PercentAdd  map[string]string `json:"percent_add"`
		BornBuffIDs []string          `json:"born_buff_ids"`
	} `json:"skins"`
}

func decSlice(ss []string) []*apd.Decimal {
	out := make([]*apd.Decimal, len(ss))
	for i, s := range ss {
		out[i] = pycompat.MustDecimal(s)
	}
	return out
}

func assertDecEqual(t *testing.T, label string, got *apd.Decimal, wantStr string) {
	t.Helper()
	want := pycompat.MustDecimal(wantStr)
	if got.Cmp(want) != 0 {
		t.Fatalf("%s numeric mismatch: got %s, want %s", label, pycompat.FormatString(got), wantStr)
	}
	if pycompat.FormatString(got) != wantStr {
		t.Fatalf("%s exact string mismatch: got %q, want %q", label, pycompat.FormatString(got), wantStr)
	}
}

func TestCombatMathGoldenVectorsBitExact(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "testdata", "golden", "combatmath_vectors.json"))
	if err != nil {
		t.Fatalf("read combatmath_vectors.json: %v", err)
	}
	var vec combatmathVectors
	if err := json.Unmarshal(raw, &vec); err != nil {
		t.Fatalf("parse combatmath_vectors.json: %v", err)
	}

	calc := combatmath.NewCalculator(nil)

	for _, tc := range vec.Stats {
		var lb *apd.Decimal
		if tc.Input.LowerBound != nil {
			lb = pycompat.MustDecimal(*tc.Input.LowerBound)
		}
		got, err := calc.Stat(combatmath.StatInput{
			Base:                   pycompat.MustDecimal(tc.Input.Base),
			FlatPre:                decSlice(tc.Input.FlatPre),
			PercentAdd:             decSlice(tc.Input.PercentAdd),
			IndependentMultipliers: decSlice(tc.Input.IndependentMultipliers),
			FlatPost:               decSlice(tc.Input.FlatPost),
			LowerBound:             lb,
		})
		if err != nil {
			t.Fatalf("Stat(%s) failed: %v", tc.Name, err)
		}
		assertDecEqual(t, "Stat/"+tc.Name, got, tc.Expected)
	}

	for _, tc := range vec.Damages {
		got, err := calc.DamageAmount(combatmath.DamageInput{
			Raw:                       pycompat.MustDecimal(tc.Input.Raw),
			School:                    combatmath.School(tc.Input.School),
			Armor:                     pycompat.MustDecimal(tc.Input.Armor),
			ReductionPct:              pycompat.MustDecimal(tc.Input.ReductionPct),
			ReductionFlat:             pycompat.MustDecimal(tc.Input.ReductionFlat),
			PenetrationPct:            pycompat.MustDecimal(tc.Input.PenetrationPct),
			PenetrationFlat:           pycompat.MustDecimal(tc.Input.PenetrationFlat),
			SourceConditionMultiplier: pycompat.MustDecimal(tc.Input.SourceConditionMultiplier),
			TargetClassMultiplier:     pycompat.MustDecimal(tc.Input.TargetClassMultiplier),
			OutgoingBonus:             pycompat.MustDecimal(tc.Input.OutgoingBonus),
			IncomingBonus:             pycompat.MustDecimal(tc.Input.IncomingBonus),
			Reductions:                decSlice(tc.Input.Reductions),
			Critical:                  tc.Input.Critical,
			CanCritical:               tc.Input.CanCritical,
			CriticalMultiplier:        pycompat.MustDecimal(tc.Input.CriticalMultiplier),
			Immune:                    tc.Input.Immune,
			InverseArmor:              tc.Input.InverseArmor,
			ArmorConstant:             pycompat.MustDecimal(tc.Input.ArmorConstant),
		})
		if err != nil {
			t.Fatalf("DamageAmount(%s) failed: %v", tc.Name, err)
		}
		assertDecEqual(t, "Damage/"+tc.Name, got, tc.Expected)
	}

	for _, tc := range vec.Hits {
		shields := make([]combatmath.Shield, len(tc.Shields))
		for i, s := range tc.Shields {
			shields[i] = combatmath.Shield{
				ShieldID:  s.ShieldID,
				Remaining: pycompat.MustDecimal(s.Remaining),
				School:    combatmath.ShieldSchool(s.School),
				ExpiresMS: s.ExpiresMS,
			}
		}
		got, err := calc.ApplyDamage(
			pycompat.MustDecimal(tc.Amount),
			pycompat.MustDecimal(tc.HP),
			shields,
			combatmath.School(tc.School),
			tc.NowMS,
			pycompat.MustDecimal(tc.HPFloor),
		)
		if err != nil {
			t.Fatalf("ApplyDamage(%s) failed: %v", tc.Name, err)
		}
		assertDecEqual(t, "Hit/"+tc.Name+"/potential", got.PotentialDamage, tc.Expected.PotentialDamage)
		assertDecEqual(t, "Hit/"+tc.Name+"/absorbed", got.ShieldAbsorbed, tc.Expected.ShieldAbsorbed)
		assertDecEqual(t, "Hit/"+tc.Name+"/hp_loss", got.HPLoss, tc.Expected.HPLoss)
		assertDecEqual(t, "Hit/"+tc.Name+"/hp_after", got.HPAfter, tc.Expected.HPAfter)
		assertDecEqual(t, "Hit/"+tc.Name+"/overkill", got.Overkill, tc.Expected.Overkill)
		if got.Killed != tc.Expected.Killed {
			t.Fatalf("Hit/%s killed=%v, want %v", tc.Name, got.Killed, tc.Expected.Killed)
		}
		if !reflect.DeepEqual(got.BrokenShieldIDs, tc.Expected.BrokenShieldIDs) && (len(got.BrokenShieldIDs) != 0 || len(tc.Expected.BrokenShieldIDs) != 0) {
			t.Fatalf("Hit/%s broken=%v, want %v", tc.Name, got.BrokenShieldIDs, tc.Expected.BrokenShieldIDs)
		}
		if len(got.Shields) != len(tc.Expected.Shields) {
			t.Fatalf("Hit/%s remaining shields len=%d, want %d", tc.Name, len(got.Shields), len(tc.Expected.Shields))
		}
		for i, gs := range got.Shields {
			es := tc.Expected.Shields[i]
			if gs.ShieldID != es.ShieldID || string(gs.School) != es.School || gs.ExpiresMS != es.ExpiresMS {
				t.Fatalf("Hit/%s shield[%d] = %+v, want %+v", tc.Name, i, gs, es)
			}
			assertDecEqual(t, "Hit/"+tc.Name+"/shield_rem", gs.Remaining, es.Remaining)
		}
	}

	for _, tc := range vec.Heals {
		got, err := calc.Heal(combatmath.HealInput{
			Raw:             pycompat.MustDecimal(tc.Raw),
			HP:              pycompat.MustDecimal(tc.HP),
			MaxHP:           pycompat.MustDecimal(tc.MaxHP),
			OutgoingBonus:   pycompat.MustDecimal(tc.OutgoingBonus),
			IncomingBonus:   pycompat.MustDecimal(tc.IncomingBonus),
			WoundReductions: decSlice(tc.WoundReductions),
		})
		if err != nil {
			t.Fatalf("Heal(%s) failed: %v", tc.Name, err)
		}
		assertDecEqual(t, "Heal/"+tc.Name+"/potential", got.PotentialHeal, tc.Expected.PotentialHeal)
		assertDecEqual(t, "Heal/"+tc.Name+"/effective", got.EffectiveHeal, tc.Expected.EffectiveHeal)
		assertDecEqual(t, "Heal/"+tc.Name+"/hp_after", got.HPAfter, tc.Expected.HPAfter)
		assertDecEqual(t, "Heal/"+tc.Name+"/overheal", got.Overheal, tc.Expected.Overheal)
	}

	for i, tc := range vec.Splits {
		got, err := calc.SplitTotal(pycompat.MustDecimal(tc.Total), tc.Count)
		if err != nil {
			t.Fatalf("SplitTotal[%d] failed: %v", i, err)
		}
		for j, d := range got {
			assertDecEqual(t, "SplitTotal", d, tc.Expected[j])
		}
	}

	for i, tc := range vec.Cooldowns {
		got, err := calc.CooldownMS(tc.BaseMS, decSlice(tc.CDRAdd))
		if err != nil || got != tc.Expected {
			t.Fatalf("CooldownMS[%d] = (%d, %v), want %d", i, got, err, tc.Expected)
		}
	}

	for i, tc := range vec.FireIntervals {
		got, err := calc.FireIntervalMS(tc.BaseMS, decSlice(tc.SpeedBonusAdd))
		if err != nil || got != tc.Expected {
			t.Fatalf("FireIntervalMS[%d] = (%d, %v), want %d", i, got, err, tc.Expected)
		}
	}

	for i, tc := range vec.CDReduces {
		got, err := calc.ReduceCooldownPercent(tc.RemainingMS, pycompat.MustDecimal(tc.Ratio), tc.Basis, tc.BaseMS)
		if err != nil || got != tc.Expected {
			t.Fatalf("ReduceCooldownPercent[%d] = (%d, %v), want %d", i, got, err, tc.Expected)
		}
	}

	for i, tc := range vec.MaxChanges {
		var hpStr string
		switch v := tc.HP.(type) {
		case string:
			hpStr = v
		case float64:
			hpStr = strconv.FormatInt(int64(v), 10)
		}
		got, err := calc.HPAfterMaxChange(pycompat.MustDecimal(hpStr), pycompat.DecimalFromInt(tc.OldMax), pycompat.DecimalFromInt(tc.NewMax))
		if err != nil {
			t.Fatalf("HPAfterMaxChange[%d] failed: %v", i, err)
		}
		assertDecEqual(t, "HPAfterMaxChange", got, tc.Expected)
	}

	for i, tc := range vec.Swaps {
		a, b, err := calc.AtomicRatioSwap(
			pycompat.MustDecimal(tc.HPA),
			pycompat.MustDecimal(tc.MaxA),
			pycompat.MustDecimal(tc.HPB),
			pycompat.MustDecimal(tc.MaxB),
		)
		if err != nil {
			t.Fatalf("AtomicRatioSwap[%d] failed: %v", i, err)
		}
		assertDecEqual(t, "SwapA", a, tc.Expected[0])
		assertDecEqual(t, "SwapB", b, tc.Expected[1])
	}

	skins := []combatmath.OwnedSkin{
		{TankID: "10000001", Quality: 2, Owned: true, ActivityValid: true},
		{TankID: "10000001", Quality: 5, Owned: true, ActivityValid: true},
		{TankID: "10000001", Quality: 4, Owned: true, ActivityValid: false},
		{TankID: "10000002", Quality: 3, Owned: true, ActivityValid: true},
	}
	act := combatmath.ActiveSkinTypes("10000001", skins)
	for _, wantType := range vec.Skins.ActiveTypes {
		if _, ok := act[wantType]; !ok {
			t.Fatalf("missing active skin type %d in %v", wantType, act)
		}
	}
	if len(act) != len(vec.Skins.ActiveTypes) {
		t.Fatalf("active skin types len=%d, want %d", len(act), len(vec.Skins.ActiveTypes))
	}
	bonuses, err := calc.ComputeSkinBonuses("10000001", act, []combatmath.SkinBonusRow{
		{Row1Based: 1, TankID: "10000001", ActiveType: 1, Kind: "stat_modifier", ValueType: 1, AttributeID: 1, Amount: pycompat.MustDecimal("50")},
		{Row1Based: 2, TankID: "10000001", ActiveType: 12, Kind: "stat_modifier", ValueType: 2, AttributeID: 12, Amount: pycompat.MustDecimal("0.05")},
		{Row1Based: 3, TankID: "10000001", ActiveType: 4, Kind: "born_buff_reference", BuffID: 9001},
	})
	if err != nil {
		t.Fatalf("ComputeSkinBonuses failed: %v", err)
	}
	if !reflect.DeepEqual(bonuses.BornBuffIDs, vec.Skins.BornBuffIDs) && (len(bonuses.BornBuffIDs) != 0 || len(vec.Skins.BornBuffIDs) != 0) {
		t.Fatalf("BornBuffIDs = %v, want %v", bonuses.BornBuffIDs, vec.Skins.BornBuffIDs)
	}
	assertDecEqual(t, "SkinFlat1", bonuses.FlatPre[1], vec.Skins.FlatPre["1"])
	assertDecEqual(t, "SkinPct12", bonuses.PercentAdd[12], vec.Skins.PercentAdd["12"])
}

func TestChargesStateMachine(t *testing.T) {
	ch, err := combatmath.NewCharges(2, 2, 5000, nil, 0)
	if err != nil {
		t.Fatalf("NewCharges failed: %v", err)
	}
	ch, err = ch.Spend(500)
	if err != nil || ch.Available != 1 || !ch.HasTimer || ch.RemainingMS != 5000 || ch.GapRemainingMS != 500 {
		t.Fatalf("Spend #1 = (%+v, %v)", ch, err)
	}
	if _, err := ch.Spend(500); err == nil {
		t.Fatal("expected gap delay error on immediate 2nd spend")
	}
	ch, err = ch.Advance(500)
	if err != nil || ch.GapRemainingMS != 0 || ch.RemainingMS != 4500 {
		t.Fatalf("Advance(500) = (%+v, %v)", ch, err)
	}
	ch, err = ch.Advance(4500)
	if err != nil || ch.Available != 2 || ch.HasTimer {
		t.Fatalf("Advance(4500) = (%+v, %v)", ch, err)
	}
}

func TestHealConversion(t *testing.T) {
	calc := combatmath.NewCalculator(nil)

	// Normal 25% vamp
	h1, err := calc.HealConversion(pycompat.MustDecimal("400"), pycompat.MustDecimal("0.25"))
	if err != nil {
		t.Fatalf("HealConversion 400 * 0.25 failed: %v", err)
	}
	assertDecEqual(t, "HealConversion1", h1, "100.00")

	// Over-100% vamp (Dracula 125%)
	h2, err := calc.HealConversion(pycompat.MustDecimal("500"), pycompat.MustDecimal("1.25"))
	if err != nil {
		t.Fatalf("HealConversion 500 * 1.25 failed: %v", err)
	}
	assertDecEqual(t, "HealConversion2", h2, "625.00")

	// 100% vamp (Panda)
	h3, err := calc.HealConversion(pycompat.MustDecimal("350.5"), pycompat.MustDecimal("1"))
	if err != nil {
		t.Fatalf("HealConversion 350.5 * 1 failed: %v", err)
	}
	assertDecEqual(t, "HealConversion3", h3, "350.5")

	// Negative inputs should fail
	if _, err := calc.HealConversion(pycompat.MustDecimal("-100"), pycompat.MustDecimal("0.5")); err == nil {
		t.Fatal("expected error on negative HP loss")
	}
	if _, err := calc.HealConversion(pycompat.MustDecimal("100"), pycompat.MustDecimal("-0.5")); err == nil {
		t.Fatal("expected error on negative ratio")
	}
}

func TestTickOffsets(t *testing.T) {
	// Periodic non-immediate
	t1, err := combatmath.TickOffsets(1000, 250, false)
	if err != nil || !reflect.DeepEqual(t1, []int64{250, 500, 750, 1000}) {
		t.Fatalf("TickOffsets(1000, 250, false) = (%v, %v), want [250 500 750 1000]", t1, err)
	}

	// Periodic immediate
	t2, err := combatmath.TickOffsets(1000, 250, true)
	if err != nil || !reflect.DeepEqual(t2, []int64{0, 250, 500, 750, 1000}) {
		t.Fatalf("TickOffsets(1000, 250, true) = (%v, %v), want [0 250 500 750 1000]", t2, err)
	}

	// Duration 0
	t3, err := combatmath.TickOffsets(0, 100, false)
	if err != nil || len(t3) != 0 {
		t.Fatalf("TickOffsets(0, 100, false) = (%v, %v), want empty", t3, err)
	}
	t4, err := combatmath.TickOffsets(0, 100, true)
	if err != nil || !reflect.DeepEqual(t4, []int64{0}) {
		t.Fatalf("TickOffsets(0, 100, true) = (%v, %v), want [0]", t4, err)
	}

	// Duration < interval
	t5, err := combatmath.TickOffsets(100, 200, false)
	if err != nil || len(t5) != 0 {
		t.Fatalf("TickOffsets(100, 200, false) = (%v, %v), want empty", t5, err)
	}
	t6, err := combatmath.TickOffsets(100, 200, true)
	if err != nil || !reflect.DeepEqual(t6, []int64{0}) {
		t.Fatalf("TickOffsets(100, 200, true) = (%v, %v), want [0]", t6, err)
	}

	// Validation errors
	if _, err := combatmath.TickOffsets(-1, 100, false); err == nil {
		t.Fatal("expected error on negative duration")
	}
	if _, err := combatmath.TickOffsets(100, 0, false); err == nil {
		t.Fatal("expected error on zero interval")
	}
	if _, err := combatmath.TickOffsets(100, -1, false); err == nil {
		t.Fatal("expected error on negative interval")
	}
	if _, err := combatmath.TickOffsets(100000000, 1, false); err == nil {
		t.Fatal("expected error on unreasonable tick count")
	}
}

func TestReduceCooldownFlat(t *testing.T) {
	r1, err := combatmath.ReduceCooldownFlat(5000, 2000)
	if err != nil || r1 != 3000 {
		t.Fatalf("ReduceCooldownFlat(5000, 2000) = (%d, %v), want 3000", r1, err)
	}

	r2, err := combatmath.ReduceCooldownFlat(2000, 5000)
	if err != nil || r2 != 0 {
		t.Fatalf("ReduceCooldownFlat(2000, 5000) = (%d, %v), want 0", r2, err)
	}

	r3, err := combatmath.ReduceCooldownFlat(2000, 2000)
	if err != nil || r3 != 0 {
		t.Fatalf("ReduceCooldownFlat(2000, 2000) = (%d, %v), want 0", r3, err)
	}

	if _, err := combatmath.ReduceCooldownFlat(-1, 1000); err == nil {
		t.Fatal("expected error on negative remaining")
	}
	if _, err := combatmath.ReduceCooldownFlat(1000, -1); err == nil {
		t.Fatal("expected error on negative amount")
	}
}

func TestEffectiveArmorAndMultiplierStandalone(t *testing.T) {
	calc := combatmath.NewCalculator(nil)

	// Positive armor with reductions and penetrations
	ea1, err := calc.EffectiveArmor(
		pycompat.MustDecimal("100"),
		pycompat.MustDecimal("0.5"),
		pycompat.MustDecimal("20"),
		pycompat.MustDecimal("0.2"),
		pycompat.MustDecimal("10"),
	)
	if err != nil {
		t.Fatalf("EffectiveArmor failed: %v", err)
	}
	assertDecEqual(t, "EA1", ea1, "14.00")

	// Negative armor debuff: penetration cannot strengthen negative armor
	ea2, err := calc.EffectiveArmor(
		pycompat.MustDecimal("100"),
		pycompat.MustDecimal("0.5"),
		pycompat.MustDecimal("100"),
		pycompat.MustDecimal("0.2"),
		pycompat.MustDecimal("10"),
	)
	if err != nil {
		t.Fatalf("EffectiveArmor negative debuff failed: %v", err)
	}
	assertDecEqual(t, "EA2", ea2, "-50.0")

	// Armor multipliers
	am0, err := calc.ArmorMultiplier(pycompat.MustDecimal("0"), nil)
	if err != nil {
		t.Fatalf("ArmorMultiplier(0) failed: %v", err)
	}
	if am0.Cmp(pycompat.MustDecimal("1")) != 0 {
		t.Fatalf("ArmorMultiplier(0) = %s, want 1", pycompat.FormatString(am0))
	}

	am300, err := calc.ArmorMultiplier(pycompat.MustDecimal("300"), nil)
	if err != nil {
		t.Fatalf("ArmorMultiplier(300) failed: %v", err)
	}
	if am300.Cmp(pycompat.MustDecimal("0.5")) != 0 {
		t.Fatalf("ArmorMultiplier(300) = %s, want 0.5", pycompat.FormatString(am300))
	}

	amNeg, err := calc.ArmorMultiplier(pycompat.MustDecimal("-150"), nil)
	if err != nil {
		t.Fatalf("ArmorMultiplier(-150) failed: %v", err)
	}
	assertDecEqual(t, "AMNeg", amNeg, "1.33333333333333333333333333333333333333333333333333333333333")

	amCustomK, err := calc.ArmorMultiplier(pycompat.MustDecimal("500"), pycompat.MustDecimal("1200"))
	if err != nil {
		t.Fatalf("ArmorMultiplier(500, K=1200) failed: %v", err)
	}
	assertDecEqual(t, "AMCustomK", amCustomK, "0.705882352941176470588235294117647058823529411764705882352941")

	// Invalid K <= 0 should fail
	if _, err := calc.ArmorMultiplier(pycompat.MustDecimal("100"), pycompat.MustDecimal("0")); err == nil {
		t.Fatal("expected error on K=0")
	}
	if _, err := calc.ArmorMultiplier(pycompat.MustDecimal("100"), pycompat.MustDecimal("-100")); err == nil {
		t.Fatal("expected error on K<0")
	}
}

func TestDamageAmountEdgeCasesAndValidation(t *testing.T) {
	calc := combatmath.NewCalculator(nil)

	// Invalid damage school
	_, err := calc.DamageAmount(combatmath.DamageInput{
		Raw:    pycompat.MustDecimal("100"),
		School: combatmath.School("invalid"),
	})
	if err == nil {
		t.Fatal("expected error on invalid damage school")
	}

	// Critical multiplier < 1
	_, err = calc.DamageAmount(combatmath.DamageInput{
		Raw:                pycompat.MustDecimal("100"),
		School:             combatmath.SchoolPhysical,
		CriticalMultiplier: pycompat.MustDecimal("0.5"),
	})
	if err == nil {
		t.Fatal("expected error on critical multiplier < 1")
	}

	// Critical on true damage
	_, err = calc.DamageAmount(combatmath.DamageInput{
		Raw:         pycompat.MustDecimal("100"),
		School:      combatmath.SchoolTrue,
		Critical:    true,
		CanCritical: true,
	})
	if err == nil {
		t.Fatal("expected error on critical with true damage")
	}

	// Critical without can_critical
	_, err = calc.DamageAmount(combatmath.DamageInput{
		Raw:         pycompat.MustDecimal("100"),
		School:      combatmath.SchoolPhysical,
		Critical:    true,
		CanCritical: false,
	})
	if err == nil {
		t.Fatal("expected error on critical without can_critical")
	}

	// Negative reduction fraction
	_, err = calc.DamageAmount(combatmath.DamageInput{
		Raw:          pycompat.MustDecimal("100"),
		School:       combatmath.SchoolPhysical,
		ReductionPct: pycompat.MustDecimal("-0.1"),
	})
	if err == nil {
		t.Fatal("expected error on negative reduction_pct")
	}

	// Reduction fraction > 1
	_, err = calc.DamageAmount(combatmath.DamageInput{
		Raw:          pycompat.MustDecimal("100"),
		School:       combatmath.SchoolPhysical,
		ReductionPct: pycompat.MustDecimal("1.5"),
	})
	if err == nil {
		t.Fatal("expected error on reduction_pct > 1")
	}

	// Constants check
	if combatmath.RulesetSource != "balance_v1_provisional" {
		t.Fatalf("RulesetSource = %q, want balance_v1_provisional", combatmath.RulesetSource)
	}
	assertDecEqual(t, "DefaultArmorConstant", combatmath.DefaultArmorConstant, "300")
}

func BenchmarkDamageAmount(b *testing.B) {
	calc := combatmath.NewCalculator(nil)
	in := combatmath.DamageInput{
		Raw:                pycompat.MustDecimal("1234.567"),
		School:             combatmath.SchoolPhysical,
		Armor:              pycompat.MustDecimal("600"),
		ReductionPct:       pycompat.MustDecimal("0.2"),
		PenetrationPct:     pycompat.MustDecimal("0.3"),
		Critical:           true,
		CanCritical:        true,
		CriticalMultiplier: pycompat.MustDecimal("2.25"),
		OutgoingBonus:      pycompat.MustDecimal("0.15"),
		IncomingBonus:      pycompat.MustDecimal("0.10"),
		Reductions:         []*apd.Decimal{pycompat.MustDecimal("0.2")},
	}
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if _, err := calc.DamageAmount(in); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkApplyDamage(b *testing.B) {
	calc := combatmath.NewCalculator(nil)
	amt := pycompat.MustDecimal("300.125")
	hp := pycompat.MustDecimal("5000")
	shields := []combatmath.Shield{
		{ShieldID: "s1", Remaining: pycompat.MustDecimal("200"), School: combatmath.ShieldPhysical, ExpiresMS: 5000},
		{ShieldID: "s2", Remaining: pycompat.MustDecimal("200"), School: combatmath.ShieldAll, ExpiresMS: 6000},
	}
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if _, err := calc.ApplyDamage(amt, hp, shields, combatmath.SchoolPhysical, 1000, nil); err != nil {
			b.Fatal(err)
		}
	}
}
