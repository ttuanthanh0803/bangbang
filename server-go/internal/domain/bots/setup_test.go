package bots_test

import (
	"slices"
	"testing"

	"github.com/bangbang/server-go/internal/domain/bots"
)

func TestAITanksAndModesCounts(t *testing.T) {
	tanks := bots.AITankNames()
	if len(tanks) != 91 {
		t.Fatalf("len(AITankNames) = %d, want 91", len(tanks))
	}
	if tanks[0] != "Gundam" || tanks[len(tanks)-1] != "Nữ Thần Thời Gian" {
		t.Errorf("unexpected tank boundary order: first=%q last=%q", tanks[0], tanks[len(tanks)-1])
	}
	if len(bots.ModeMaps) != 24 {
		t.Fatalf("len(ModeMaps) = %d, want 24", len(bots.ModeMaps))
	}
}

func TestValidateSetupAndOverrides(t *testing.T) {
	def := bots.DefaultSetup()
	got, err := bots.ValidateSetup(def)
	if err != nil {
		t.Fatalf("ValidateSetup(DefaultSetup): %v", err)
	}
	if got.Mode != "pk_robo" || len(got.Allies) != 4 || len(got.Enemies) != 5 {
		t.Errorf("unexpected validated default: %+v", got)
	}

	// test_desert overrides allies/enemies matching Python bot_setup.validate_setup.
	desert := def
	desert.Mode = "test_desert"
	desert.Allies = []int{1, 2}
	desert.Enemies = []int{3}
	got, err = bots.ValidateSetup(desert)
	if err != nil {
		t.Fatalf("ValidateSetup(test_desert): %v", err)
	}
	if len(got.Allies) != 0 || !slices.Equal(got.Enemies, []int{6, 6, 6, 6, 6}) {
		t.Errorf("test_desert override failed: allies=%v enemies=%v", got.Allies, got.Enemies)
	}

	// Team-specific AI defaults to BotAI when empty.
	partial := bots.Setup{
		Mode:    "pk_maya",
		Allies:  []int{4},
		Enemies: []int{5, 6},
		BotAI:   bots.PolicyElite,
	}
	got, err = bots.ValidateSetup(partial)
	if err != nil {
		t.Fatalf("ValidateSetup(partial): %v", err)
	}
	if got.BotAIAllies != bots.PolicyElite || got.BotAIEnemies != bots.PolicyElite {
		t.Errorf("expected team policies to inherit %q, got allies=%q enemies=%q",
			bots.PolicyElite, got.BotAIAllies, got.BotAIEnemies)
	}

	// Reject invalid inputs.
	badCases := []bots.Setup{
		{Mode: "nonexistent", Allies: []int{5}, Enemies: []int{5}},
		{Mode: "pk_robo", Allies: []int{1, 2, 3, 4, 5}, Enemies: []int{5}},
		{Mode: "pk_robo", Allies: []int{1}, Enemies: []int{1, 2, 3, 4, 5, 6}},
		{Mode: "pk_robo", Allies: []int{0}, Enemies: []int{5}},
		{Mode: "pk_robo", Allies: []int{7}, Enemies: []int{5}},
		{Mode: "pk_robo", Allies: []int{5}, Enemies: []int{5}, BotAI: "cheater"},
		{Mode: "pk_robo", Allies: []int{5}, Enemies: []int{5}, BotAI: bots.PolicyLegacy, BotAIEnemies: "hack"},
	}
	for i, bad := range badCases {
		if _, err := bots.ValidateSetup(bad); err == nil {
			t.Errorf("case %d: expected validation error for %+v", i, bad)
		}
	}
}

func TestEffectiveRoomSetupADR0008Isolation(t *testing.T) {
	saved := bots.Setup{
		Mode:              "test_desert",
		Allies:            []int{},
		Enemies:           []int{6, 6, 6, 6, 6},
		QuanVuExecuteHint: true,
		BotGuild:          true,
		BotCrystals:       true,
		BotMilitary:       true,
		BotAI:             bots.PolicyElite,
		BotAIAllies:       bots.PolicyElite,
		BotAIEnemies:      bots.PolicyLegacy,
	}

	// Practice and Custom honor saved setup.
	for _, scope := range []bots.RoomScope{bots.RoomScopePractice, bots.RoomScopeCustom} {
		eff := bots.EffectiveRoomSetup(scope, 1000, saved)
		if eff.Mode != "test_desert" || !eff.BotGuild || !eff.BotCrystals || !eff.BotMilitary || eff.BotAI != bots.PolicyElite {
			t.Errorf("scope %s did not apply saved setup: %+v", scope, eff)
		}
	}

	// Public PvP MUST ignore saved setup completely.
	pvp := bots.EffectiveRoomSetup(bots.RoomScopePublicPvP, 2000, saved)
	if pvp.Mode != "pk_robo" || pvp.BotGuild || pvp.BotCrystals || pvp.BotMilitary || pvp.BotAI != bots.PolicyLegacy {
		t.Errorf("PublicPvP leaked saved setup: %+v", pvp)
	}

	// Ranked MUST ignore saved buffs/levels/mode and choose AI policy strictly from ownerRating.
	lowRank := bots.EffectiveRoomSetup(bots.RoomScopeRanked, 1599, saved)
	if lowRank.Mode != "pk_robo" || lowRank.BotGuild || lowRank.BotAI != bots.PolicyLegacy || lowRank.BotAIEnemies != bots.PolicyLegacy {
		t.Errorf("Ranked(1599) leaked saved setup or wrong policy: %+v", lowRank)
	}
	highRank := bots.EffectiveRoomSetup(bots.RoomScopeRanked, 1600, saved)
	if highRank.Mode != "pk_robo" || highRank.BotGuild || highRank.BotAI != bots.PolicyElite || highRank.BotAIEnemies != bots.PolicyElite {
		t.Errorf("Ranked(1600) expected elite_v1 without saved buffs: %+v", highRank)
	}
}
