package vip_test

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/bangbang/server-go/internal/domain/vip"
	"github.com/bangbang/server-go/internal/gamedata"
)

func TestVIPTiersAndEffectiveLevel(t *testing.T) {
	cat, err := gamedata.Load(filepath.Join("..", "..", "..", "..", "data"))
	if err != nil {
		t.Fatalf("gamedata.Load: %v", err)
	}
	tiers := cat.VIPTiers()
	if len(tiers) != 12 {
		t.Fatalf("len(VIPTiers) = %d, want 12", len(tiers))
	}
	if tiers[0].Level != 1 || tiers[0].Points != 10 || tiers[0].ExtraThew != 20 || tiers[0].VipGiftItemID != 2001104 {
		t.Fatalf("unexpected tier 1: %+v", tiers[0])
	}

	dailyStages := cat.StageRewardsByType(vip.StageTypeVIPDaily)
	levelStages := cat.StageRewardsByType(vip.StageTypeVIPLevel)
	if len(dailyStages) != 12 || len(levelStages) != 12 {
		t.Fatalf("stage counts = (%d, %d), want (12, 12)", len(dailyStages), len(levelStages))
	}
	if grants := cat.ItemPresentGrants(2001104); len(grants) != 5 || grants[0].GiveType != 2 || grants[0].Count != 5000 {
		t.Fatalf("unexpected 2001104 present grants: %+v", grants)
	}

	now := int64(1700000000)
	// Expired VIP -> level 0 even with 1000 points
	if got := vip.EffectiveLevel(now-1, 0, 1000, now, tiers); got != 0 {
		t.Fatalf("expired EffectiveLevel = %d, want 0", got)
	}
	// Active VIP with < 10 points -> level 0 (matches Flash VipTool.getVipLevelWithoutTime)
	if got := vip.EffectiveLevel(now+3600, 0, 0, now, tiers); got != 0 {
		t.Fatalf("active 0-pt EffectiveLevel = %d, want 0", got)
	}
	if got := vip.EffectiveLevel(now+3600, 0, 9, now, tiers); got != 0 {
		t.Fatalf("active 9-pt EffectiveLevel = %d, want 0", got)
	}
	// EnsureMinActivePoints bumps <10 to 10 -> VIP 1
	minPts, added := vip.EnsureMinActivePoints(0, tiers)
	if minPts != 10 || added != 10 {
		t.Fatalf("EnsureMinActivePoints = (%d, %d), want (10, 10)", minPts, added)
	}
	if got := vip.EffectiveLevel(now+3600, 0, minPts, now, tiers); got != 1 {
		t.Fatalf("active 10-pt EffectiveLevel = %d, want 1", got)
	}
	// Super VIP disabled -> active superVipExpiresAt alone is inactive
	if vip.IsActive(0, now+3600, now) {
		t.Fatalf("IsActive should be false when superVipExpiresAt is disabled")
	}
	if got := vip.EffectiveLevel(0, now+3600, 500, now, tiers); got != 0 {
		t.Fatalf("SuperVIP-only EffectiveLevel = %d, want 0", got)
	}
	// Extending from existing expiry stacks regular VIP time and keeps Super VIP 0
	vExp, sExp := vip.ApplyTimeCard(now+1000, 0, now, 24, 720)
	if vExp != now+1000+24*3600 || sExp != 0 {
		t.Fatalf("ApplyTimeCard = (%d, %d), want (%d, 0)", vExp, sExp, now+1000+24*3600)
	}
	if got := vip.ExpiryTimestampU32(now); got != uint32(now) {
		t.Fatalf("ExpiryTimestampU32 = %d, want %d", got, now)
	}
	// Golden Pool clamps at 10000
	if got := vip.AddGoldenPool(9800, 500); got != vip.GoldenPoolMax {
		t.Fatalf("AddGoldenPool = %d, want %d", got, vip.GoldenPoolMax)
	}

	// Daily maintenance: resets points_today on new day and decays 5 pts/day when expired
	day1 := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	day4 := day1.Add(3 * 24 * time.Hour)
	m := vip.ApplyDailyMaintenance(day1.Unix()-60, 1, 12, 50, vip.DateKey(day1), vip.DateKey(day1), day4, tiers)
	if !m.Changed || m.Points != 0 || m.PointsToday != 0 || m.Level != 0 {
		t.Fatalf("expired decay maintenance = %+v, want pts=0, ptsToday=0, lvl=0", m)
	}

	// Percent bonus & gameplay helpers
	if got := vip.ApplyPercentBonus(1000, 55); got != 1550 {
		t.Fatalf("ApplyPercentBonus(1000, 55) = %d, want 1550", got)
	}
	tier3 := tiers[2]
	if got := vip.RespawnDelayMS(5000, tier3, true); got != 3000 {
		t.Fatalf("RespawnDelayMS = %d, want 3000", got)
	}
	if got := vip.PvEStartingLives(3, tier3, true); got != 5 {
		t.Fatalf("PvEStartingLives = %d, want 5", got)
	}
	if !vip.CanKickInRoom(tier3, true, 1, false) || vip.CanKickInRoom(tier3, true, 3, false) || vip.CanKickInRoom(tier3, true, 0, true) {
		t.Fatalf("unexpected CanKickInRoom result")
	}
	if !vip.CanTenSweep(tier3, true) || vip.CanTenSweep(tiers[0], true) {
		t.Fatalf("unexpected CanTenSweep result")
	}
	if got := vip.ExtraLotteryDraws(tier3, true); got != 1 {
		t.Fatalf("ExtraLotteryDraws = %d, want 1", got)
	}
	if got := vip.BoosterCompeteCooldownMS(10000, tier3, true); got != 5000 {
		t.Fatalf("BoosterCompeteCooldownMS = %d, want 5000", got)
	}
}
