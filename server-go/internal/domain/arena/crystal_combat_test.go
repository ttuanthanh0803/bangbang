package arena

import (
	"path/filepath"
	"testing"

	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/gamedata"
	"github.com/bangbang/server-go/internal/pycompat"
)

func mustNewArena(t *testing.T, cfg ArenaConfig) *Arena {
	t.Helper()
	if cfg.Catalog == nil {
		cfg.Catalog = loadArenaTestCatalog(t)
	}
	if cfg.Map == nil {
		mapID := cfg.MapID
		if mapID == 0 {
			mapID = 12
		}
		bm, err := geometry.LoadBattleMap(cfg.Catalog, mapID)
		if err != nil {
			bm = geometry.NewBattleMap(&geometry.MapData{ID: mapID, Width: 2000, Height: 2000})
		}
		cfg.Map = bm
	}
	a, err := NewArena(cfg)
	if err != nil {
		t.Fatalf("NewArena: %v", err)
	}
	return a
}

func loadArenaTestCatalog(t *testing.T) *gamedata.Catalog {
	t.Helper()
	cat, err := gamedata.Load(filepath.Join("..", "..", "..", "..", "data"))
	if err != nil {
		t.Fatalf("gamedata.Load: %v", err)
	}
	return cat
}

type fixedFloatRNG struct {
	vals []float64
	idx  int
}

func (r *fixedFloatRNG) Float64() float64 {
	if len(r.vals) == 0 {
		return 0
	}
	v := r.vals[r.idx%len(r.vals)]
	r.idx++
	return v
}

func (r *fixedFloatRNG) Intn(n int) int {
	if n <= 0 {
		return 0
	}
	return 0
}

func TestCrystalCombatEligibility(t *testing.T) {
	humanInfo := LoadoutInfo{Human: true}
	if !LoadoutEligible(1, humanInfo) || !MilitaryEquipped(1, humanInfo) {
		t.Fatal("expected human actor to be loadout & military eligible")
	}

	npcHuman := LoadoutInfo{Human: true, NPCTemplate: 402}
	if LoadoutEligible(1, npcHuman) || MilitaryEquipped(1, npcHuman) {
		t.Fatal("expected NPCTemplate != 0 to never be eligible")
	}

	botOK := LoadoutInfo{ObjectID: 3, BotLoadoutVersion: 1, MilitaryStars: 12, MilitaryBuildStars: 12}
	if !LoadoutEligible(3, botOK) || !MilitaryEquipped(3, botOK) {
		t.Fatal("expected opted-in bot (ID 2..10) with matching ObjectID & version=1 to be eligible")
	}

	botBadID := LoadoutInfo{ObjectID: 11, BotLoadoutVersion: 1}
	if LoadoutEligible(11, botBadID) {
		t.Fatal("expected actor ID 11 (outside 2..10) to be ineligible")
	}

	botMismatchStars := LoadoutInfo{ObjectID: 3, BotLoadoutVersion: 1, MilitaryStars: 12, MilitaryBuildStars: 10}
	if !LoadoutEligible(3, botMismatchStars) || MilitaryEquipped(3, botMismatchStars) {
		t.Fatal("expected bot with mismatched military stars to have crystals eligible but military not equipped")
	}
}

func TestCrystalCombatBonusAndApplyFlat(t *testing.T) {
	dc := pycompat.NewDecimalContext()
	cc := NewCrystalCombat(LoadoutInfo{
		Human: true,
		Crystals: []CrystalAttr{
			{AttrType: 2, ValueType: 1, Value: "15"},
			{AttrType: 4, ValueType: 1, Value: "12.5"},
			{AttrType: 5, ValueType: 1, Value: "8.25"},
			{AttrType: 6, ValueType: 1, Value: "5"},
			{AttrType: 7, ValueType: 1, Value: "7"},
			{AttrType: 8, ValueType: 1, Value: "11"},
			{AttrType: 9, ValueType: 1, Value: "13"},
			{AttrType: 12, ValueType: 1, Value: "100"},
			{AttrType: 16, ValueType: 2, Value: "-0.003"},
			{AttrType: 16, ValueType: 2, Value: "-0.007"},
			{AttrType: 26, ValueType: 1, Value: "2"},
		},
	}, 0)

	cdrBonus := cc.Bonus(dc, 1, []int{16}, 2)
	if pycompat.FormatString(cdrBonus) != "-0.010" {
		t.Fatalf("Bonus(16, kind=2) = %s, want -0.010", pycompat.FormatString(cdrBonus))
	}
	regenBonus := cc.Bonus(dc, 1, []int{26}, 1)
	if pycompat.FormatString(regenBonus) != "2" {
		t.Fatalf("Bonus(26, kind=1) = %s, want 2", pycompat.FormatString(regenBonus))
	}

	stats := gamedata.Row{
		"iHp":       "1000",
		"iAttack":   "100",
		"iEgAtk":    "80",
		"iArmor":    "50",
		"iEgArmor":  "40",
		"iCentesis": "10",
		"iEgCtsis":  "20",
	}
	ApplyCrystalFlat(dc, stats, cc.Info.Crystals)
	ApplyMilitaryFlatRow(dc, stats, []CrystalAttr{
		{AttrType: 1, ValueType: 1, Value: "25"},
		{AttrType: 3, ValueType: 1, Value: "9"},
		{AttrType: 12, ValueType: 1, Value: "50"},
	})

	want := map[string]string{
		"iHp":       "1150",
		"iAttack":   "137.5",
		"iEgAtk":    "113.25",
		"iArmor":    "70",
		"iEgArmor":  "62",
		"iCentesis": "30",
		"iEgCtsis":  "42",
	}
	for k, w := range want {
		if stats[k] != w {
			t.Fatalf("stats[%s] = %s, want %s", k, stats[k], w)
		}
	}
}

func TestCrystalCombatCooldown(t *testing.T) {
	cat := loadArenaTestCatalog(t)
	a := mustNewArena(t, ArenaConfig{
		MapID:   12,
		Catalog: cat,
	})
	actor := NewTankActor(TankActorConfig{
		ID:    1,
		Human: true,
		Stats: gamedata.Row{"iHp": "1000"},
	})

	// Python oracle: round(D(10000) * (1 - D('0.05') + D('-0.003') + D('-0.005'))) == 9420
	cc := NewCrystalCombat(LoadoutInfo{
		Human: true,
		Crystals: []CrystalAttr{
			{AttrType: 16, ValueType: 2, Value: "-0.003"},
		},
		MilitaryAttrs: []CrystalAttr{
			{AttrType: 14, ValueType: 2, Value: "-0.005"},
		},
	}, 0)

	if got := cc.Cooldown(a, actor, 10000, 1, false, true, 4); got != 9420 {
		t.Fatalf("Cooldown(10000, lv4, crystal+mil) = %d, want 9420", got)
	}
	// Slot 0 and charge slots are never reduced.
	if got := cc.Cooldown(a, actor, 1000, 0, false, true, 4); got != 1000 {
		t.Fatalf("Cooldown(slot=0) = %d, want 1000", got)
	}
	if got := cc.Cooldown(a, actor, 6000, 1, true, true, 4); got != 6000 {
		t.Fatalf("Cooldown(charge slot=1) = %d, want 6000", got)
	}

	// Zero crystal+mil CDR falls back to BattleLevelCooldown with Python round-half-even.
	ccZero := NewCrystalCombat(LoadoutInfo{Human: true}, 0)
	if got := ccZero.Cooldown(a, actor, 50, 1, false, true, 4); got != 48 {
		t.Fatalf("Cooldown(50, lv4) = %d, want 48", got)
	}
	if got := ccZero.Cooldown(a, actor, 70, 1, false, true, 4); got != 66 {
		t.Fatalf("Cooldown(70, lv4) = %d, want 66", got)
	}
}

func TestCrystalCombatCriticalAndVamp(t *testing.T) {
	rng := &fixedFloatRNG{vals: []float64{0.10, 0.90}}
	a := mustNewArena(t, ArenaConfig{MapID: 12, RNG: rng})
	actor := NewTankActor(TankActorConfig{ID: 1, Camp: 1, Human: true, Stats: gamedata.Row{"iHp": "1000"}})
	enemy := NewTankActor(TankActorConfig{ID: 2, Camp: 2, Human: true, Stats: gamedata.Row{"iHp": "1000"}})
	ally := NewTankActor(TankActorConfig{ID: 3, Camp: 1, Human: true, Stats: gamedata.Row{"iHp": "1000"}})

	cc := NewCrystalCombat(LoadoutInfo{
		Human: true,
		Crystals: []CrystalAttr{
			{AttrType: 27, ValueType: 2, Value: "0.25"},
			{AttrType: 28, ValueType: 2, Value: "0.08"},
			{AttrType: 29, ValueType: 2, Value: "0.12"},
		},
	}, 0)

	// Guards
	if cc.Critical(a, actor, CrystalCritKey{ActorID: 1, KeyID: 10}, CritOptions{Basic: false, School: "physical"}) {
		t.Fatal("non-basic hit cannot crystal crit")
	}
	if cc.Critical(a, actor, CrystalCritKey{ActorID: 1, KeyID: 11}, CritOptions{Basic: true, School: "true"}) {
		t.Fatal("true damage cannot crystal crit")
	}
	if cc.Critical(a, actor, CrystalCritKey{ActorID: 1, KeyID: 12}, CritOptions{Basic: true, School: "physical", Handled: true}) {
		t.Fatal("already-handled crit cannot crystal crit")
	}

	// First roll consumes 0.10 (< 0.25) -> true; repeat same key stays true without consuming 0.90!
	k1 := CrystalCritKey{ActorID: 1, KeyID: 100}
	if !cc.Critical(a, actor, k1, CritOptions{Basic: true, School: "physical"}) {
		t.Fatal("expected first crit roll (0.10 < 0.25) to succeed")
	}
	if !cc.Critical(a, actor, k1, CritOptions{Basic: true, School: "physical"}) {
		t.Fatal("expected cached crit key to stay true")
	}
	// New key consumes 0.90 (>= 0.25) -> false.
	k2 := CrystalCritKey{ActorID: 1, KeyID: 101}
	if cc.Critical(a, actor, k2, CritOptions{Basic: true, School: "physical"}) {
		t.Fatal("expected second crit roll (0.90 >= 0.25) to fail")
	}

	// Vamp
	if got := pycompat.FormatString(cc.Vamp(a.DecCtx, actor, enemy, VampOptions{Basic: true, Allowed: true})); got != "0.08" {
		t.Fatalf("basic vamp = %s, want 0.08", got)
	}
	if got := pycompat.FormatString(cc.Vamp(a.DecCtx, actor, enemy, VampOptions{Basic: false, Allowed: true})); got != "0.12" {
		t.Fatalf("skill vamp = %s, want 0.12", got)
	}
	if got := pycompat.FormatString(cc.Vamp(a.DecCtx, actor, ally, VampOptions{Basic: true, Allowed: true})); got != "0" {
		t.Fatalf("ally vamp = %s, want 0", got)
	}
	if got := pycompat.FormatString(cc.Vamp(a.DecCtx, actor, enemy, VampOptions{Basic: true, Allowed: false})); got != "0" {
		t.Fatalf("disallowed vamp = %s, want 0", got)
	}
}

func TestCrystalCombatRegenTickAndShift(t *testing.T) {
	a := mustNewArena(t, ArenaConfig{MapID: 12})
	actor := NewTankActor(TankActorConfig{
		ID:       1,
		Camp:     1,
		Human:    true,
		Position: geometry.IntPoint{X: 100, Y: 100},
		Stats:    gamedata.Row{"iHp": "1000"},
	})
	actor.HP = pycompat.DecimalFromInt(900)
	a.AddActor(actor, 0)

	cc := NewCrystalCombat(LoadoutInfo{
		Human:    true,
		Crystals: []CrystalAttr{{AttrType: 26, ValueType: 1, Value: "15"}},
	}, 0)
	a.RegisterDeadline(&cc.HealAt)

	// Before 5000ms: no heal.
	cc.RegenTick(a, actor, 4999)
	if pycompat.FormatString(actor.HP) != "900" {
		t.Fatalf("HP at 4999ms = %s, want 900", pycompat.FormatString(actor.HP))
	}

	// At 10000ms: two 5000ms ticks fire -> +30 HP.
	cc.RegenTick(a, actor, 10000)
	if pycompat.FormatString(actor.HP) != "930.000" && pycompat.FormatString(actor.HP) != "930" {
		t.Fatalf("HP at 10000ms = %s, want 930", pycompat.FormatString(actor.HP))
	}
	if cc.HealAt.AtMS != 15000 {
		t.Fatalf("HealAt after 10000ms = %d, want 15000", cc.HealAt.AtMS)
	}

	// ShiftAll shifts HealAt properly.
	a.ShiftAll(2000)
	if cc.HealAt.AtMS != 17000 {
		t.Fatalf("HealAt after ShiftAll(2000) = %d, want 17000", cc.HealAt.AtMS)
	}

	// While dead, RegenTick does not heal and pushes HealAt to nowMS + 5000.
	actor.Alive = false
	cc.RegenTick(a, actor, 20000)
	if cc.HealAt.AtMS != 25000 {
		t.Fatalf("HealAt while dead = %d, want 25000", cc.HealAt.AtMS)
	}
}

func TestCrystalCombatActorWiring(t *testing.T) {
	rng := &fixedFloatRNG{vals: []float64{0.05}}
	a := mustNewArena(t, ArenaConfig{MapID: 12, RNG: rng})
	actor := NewTankActor(TankActorConfig{
		ID:       1,
		Camp:     1,
		Human:    true,
		Position: geometry.IntPoint{X: 100, Y: 100},
		Stats: gamedata.Row{
			"iHp":         "1000",
			"iAttack":     "100",
			"iEgAtk":      "100",
			"iArmor":      "0",
			"iEgArmor":    "0",
			"iCentesis":   "0",
			"iEgCtsis":    "0",
			"iSpeed":      "180",
			"iFireInterv": "1000",
		},
		Loadout: &LoadoutInfo{
			Human: true,
			Crystals: []CrystalAttr{
				{AttrType: 12, ValueType: 1, Value: "100"},    // +100 flat HP -> 1100
				{AttrType: 16, ValueType: 2, Value: "-0.003"}, // -0.3% CDR
				{AttrType: 26, ValueType: 1, Value: "15"},     // +15 HP per 5s
				{AttrType: 27, ValueType: 2, Value: "0.25"},   // 25% crit
				{AttrType: 28, ValueType: 2, Value: "0.10"},   // 10% basic vamp
			},
			MilitaryAttrs: []CrystalAttr{
				{AttrType: 14, ValueType: 2, Value: "-0.005"}, // -0.5% CDR
			},
		},
		BattleLevel: &BattleLevelState{Level: 4},
	})
	enemy := NewTankActor(TankActorConfig{
		ID:       2,
		Camp:     2,
		Human:    true,
		Position: geometry.IntPoint{X: 200, Y: 100},
		Stats:    gamedata.Row{"iHp": "1000", "iArmor": "0", "iEgArmor": "0"},
	})
	if actor.MaxHP.Cmp(pycompat.DecimalFromInt(1100)) != 0 {
		t.Fatalf("actor.MaxHP with flat crystal = %s, want 1100", pycompat.FormatString(actor.MaxHP))
	}
	a.AddActor(actor, 0)
	a.AddActor(enemy, 0)

	// SkillCooldown uses wired Crystal + Military + BattleLevel (lv4: 5% + 0.3% + 0.5% = 5.8% -> 9420).
	if got := actor.SkillCooldown(a, 10000, 1); got != 9420 {
		t.Fatalf("actor.SkillCooldown(10000, slot=1) = %d, want 9420", got)
	}

	// Damage triggers Crystal.Critical (0.05 < 0.25 -> 2x crit) and Crystal.Vamp (10% of 200 = 20).
	actor.HP = pycompat.DecimalFromInt(900)
	out, err := actor.Damage(a, enemy, pycompat.DecimalFromInt(100), DamageOptions{Basic: true}, 100)
	if err != nil {
		t.Fatalf("Damage: %v", err)
	}
	if out.Result.HPLoss.Cmp(pycompat.DecimalFromInt(200)) != 0 {
		t.Fatalf("crit basic HPLoss = %s, want 200", pycompat.FormatString(out.Result.HPLoss))
	}
	if actor.HP.Cmp(pycompat.DecimalFromInt(920)) != 0 {
		t.Fatalf("actor.HP after 10%% basic vamp = %s, want 920", pycompat.FormatString(actor.HP))
	}

	// Arena.Step(5000) triggers Crystal.RegenTick (+15 HP -> 935).
	a.Step(5000)
	if actor.HP.Cmp(pycompat.DecimalFromInt(935)) != 0 {
		t.Fatalf("actor.HP after Step(5000) regen = %s, want 935", pycompat.FormatString(actor.HP))
	}
	// ShiftAll shifts registered actor.Crystal.HealAt (was 10000 -> 12000).
	a.ShiftAll(2000)
	if actor.Crystal.HealAt.AtMS != 12000 {
		t.Fatalf("actor.Crystal.HealAt after ShiftAll(2000) = %d, want 12000", actor.Crystal.HealAt.AtMS)
	}
}
