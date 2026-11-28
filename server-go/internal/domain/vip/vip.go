package vip

import (
	"math"
	"time"

	"github.com/bangbang/server-go/internal/gamedata"
)

const (
	// GoldenPoolMax is the maximum Silver accumulation in the VIP Golden Pool (GameDefine.GOLDEN_POOL_MAX).
	GoldenPoolMax int32 = 10000
	// DailyExpiredDecayPoints is deducted per calendar day when VIP is expired (TIP_639).
	DailyExpiredDecayPoints int64 = 5
	// MinActiveVIPPoints is the VIP 1 point threshold from VipTemplate_table.xml (nId=1, nPoint=10).
	MinActiveVIPPoints int32 = 10

	// StageTypeVIPDaily is CSTAGE_TYPE.CSTAGE_VIP_DAILY (6).
	StageTypeVIPDaily = 6
	// StageTypeVIPLevel is CSTAGE_TYPE.CSTAGE_VIP_LEVEL (16).
	StageTypeVIPLevel = 16
)

var ictZone = time.FixedZone("ICT", 7*3600)

// DateKey returns the YYYY-MM-DD calendar date string in ICT (UTC+7), matching quest.PeriodKey.
func DateKey(t time.Time) string {
	return t.In(ictZone).Format("2006-01-02")
}

// IsActive reports whether regular VIP is currently active. Super VIP is disabled.
func IsActive(vipExpiresAt, _ int64, nowUnix int64) bool {
	return vipExpiresAt > nowUnix
}

// ExpiryTimestampU32 converts a Unix expiry timestamp into a uint32 wire value for S1016/S1049.
func ExpiryTimestampU32(expiresAt int64) uint32 {
	if expiresAt <= 0 {
		return 0
	}
	if expiresAt > math.MaxUint32 {
		return math.MaxUint32
	}
	return uint32(expiresAt)
}

// RemainingSeconds returns the remaining seconds until expiry (0 if expired).
func RemainingSeconds(expiresAt, nowUnix int64) uint32 {
	if expiresAt <= nowUnix {
		return 0
	}
	diff := expiresAt - nowUnix
	if diff > math.MaxUint32 {
		return math.MaxUint32
	}
	return uint32(diff)
}

// LevelWithoutTime returns the VIP tier (0..12) from VIP points alone, matching VipTool.getVipLevelWithoutTime.
// Returns 0 when vipPoints is below the tier 1 threshold (10 points).
func LevelWithoutTime(vipPoints int32, tiers []gamedata.VIPTier) int16 {
	if len(tiers) == 0 || vipPoints <= 0 {
		return 0
	}
	var level int16
	for _, t := range tiers {
		if vipPoints >= t.Points && int16(t.Level) > level {
			level = int16(t.Level)
		}
	}
	return level
}

// EffectiveLevel computes the active VIP level (0..12) from expiry timestamp and accumulated points.
// When VIP is expired or points are below VIP 1 (10 points), EffectiveLevel returns 0.
func EffectiveLevel(vipExpiresAt, superVIPExpiresAt int64, vipPoints int32, nowUnix int64, tiers []gamedata.VIPTier) int16 {
	if !IsActive(vipExpiresAt, superVIPExpiresAt, nowUnix) {
		return 0
	}
	return LevelWithoutTime(vipPoints, tiers)
}

// EnsureMinActivePoints guarantees at least MinActiveVIPPoints (tier 1 threshold) so the Flash VIP UI never hits NPE.
func EnsureMinActivePoints(vipPoints int32, tiers []gamedata.VIPTier) (newPoints int32, added int32) {
	minPts := MinActiveVIPPoints
	if len(tiers) > 0 && tiers[0].Points > 0 {
		minPts = tiers[0].Points
	}
	if vipPoints >= minPts {
		return vipPoints, 0
	}
	return minPts, minPts - vipPoints
}

// TierFor returns the active VIPTier for the player, or false if VIP is inactive.
func TierFor(vipExpiresAt, superVIPExpiresAt int64, vipPoints int32, nowUnix int64, tiers []gamedata.VIPTier) (gamedata.VIPTier, bool) {
	lvl := int(EffectiveLevel(vipExpiresAt, superVIPExpiresAt, vipPoints, nowUnix, tiers))
	if lvl <= 0 {
		return gamedata.VIPTier{}, false
	}
	for _, t := range tiers {
		if t.Level == lvl {
			return t, true
		}
	}
	return gamedata.VIPTier{}, false
}

// ApplyTimeCard extends vipExpiresAt by the given hours from max(nowUnix, currentExpiry).
// Super VIP is disabled and always returns 0.
func ApplyTimeCard(vipExpiresAt, _ int64, nowUnix int64, vipHours, _ int64) (int64, int64) {
	newVIP := vipExpiresAt
	if vipHours > 0 {
		base := nowUnix
		if newVIP > base {
			base = newVIP
		}
		newVIP = base + vipHours*3600
	}
	return newVIP, 0
}

// AddPoints adds delta points (clamped to int32 max, never negative).
func AddPoints(current int32, delta int64) int32 {
	if delta <= 0 {
		return current
	}
	sum := int64(current) + delta
	if sum > math.MaxInt32 {
		return math.MaxInt32
	}
	return int32(sum)
}

// AddGoldenPool adds delta Silver into the Golden Pool, clamped to GoldenPoolMax (10000).
func AddGoldenPool(current int32, delta int64) int32 {
	if current < 0 {
		current = 0
	}
	if delta <= 0 {
		return current
	}
	sum := int64(current) + delta
	if sum > int64(GoldenPoolMax) {
		return GoldenPoolMax
	}
	return int32(sum)
}

// DailyMaintenance holds daily-evaluated VIP state fields.
type DailyMaintenance struct {
	Level       int16
	Points      int32
	PointsToday int32
	PointsDate  string
	DecayDate   string
	Changed     bool
}

// ApplyDailyMaintenance resets vip_points_today on new days, deducts 5 VIP points per expired day,
// and recomputes the effective VIP level.
func ApplyDailyMaintenance(
	vipExpiresAt int64,
	curLevel int16,
	curPoints, curPointsToday int32,
	curPointsDate, curDecayDate string,
	now time.Time,
	tiers []gamedata.VIPTier,
) DailyMaintenance {
	today := DateKey(now)
	nowUnix := now.Unix()
	out := DailyMaintenance{
		Level:       curLevel,
		Points:      curPoints,
		PointsToday: curPointsToday,
		PointsDate:  curPointsDate,
		DecayDate:   curDecayDate,
	}
	if out.Points < 0 {
		out.Points = 0
		out.Changed = true
	}
	if out.PointsToday < 0 {
		out.PointsToday = 0
		out.Changed = true
	}
	if out.PointsDate != today {
		out.PointsToday = 0
		out.PointsDate = today
		out.Changed = true
	}
	if IsActive(vipExpiresAt, 0, nowUnix) {
		if out.DecayDate != today {
			out.DecayDate = today
			out.Changed = true
		}
	} else {
		baseDate := out.DecayDate
		if vipExpiresAt > 0 {
			expDate := DateKey(time.Unix(vipExpiresAt, 0))
			if baseDate == "" || expDate > baseDate {
				baseDate = expDate
			}
		}
		if baseDate == "" {
			baseDate = today
		}
		if baseTime, err := time.Parse("2006-01-02", baseDate); err == nil {
			if todayTime, err2 := time.Parse("2006-01-02", today); err2 == nil {
				days := int(todayTime.Sub(baseTime) / (24 * time.Hour))
				if days > 0 && out.Points > 0 {
					decay := int64(days) * DailyExpiredDecayPoints
					if int64(out.Points) <= decay {
						out.Points = 0
					} else {
						out.Points -= int32(decay)
					}
					out.Changed = true
				}
			}
		}
		if out.DecayDate != today {
			out.DecayDate = today
			out.Changed = true
		}
	}
	newLvl := EffectiveLevel(vipExpiresAt, 0, out.Points, nowUnix, tiers)
	if newLvl != out.Level {
		out.Level = newLvl
		out.Changed = true
	}
	return out
}

// ApplyPercentBonus adds pct% rounded down to base (only when base > 0 and pct > 0).
func ApplyPercentBonus(base int64, pct int) int64 {
	if base <= 0 || pct <= 0 {
		return base
	}
	return base + (base*int64(pct))/100
}

// RespawnDelayMS reduces baseMS by tier.RdReliveTime seconds when VIP is active, clamped to >= 1000ms.
func RespawnDelayMS(baseMS int64, tier gamedata.VIPTier, active bool) int64 {
	if !active || tier.RdReliveTime <= 0 || baseMS <= 1000 {
		return baseMS
	}
	reduced := baseMS - int64(tier.RdReliveTime)*1000
	if reduced < 1000 {
		return 1000
	}
	return reduced
}

// PvEStartingLives returns baseLives + tier.ExtraLife when VIP is active.
func PvEStartingLives(baseLives int, tier gamedata.VIPTier, active bool) int {
	if !active || tier.ExtraLife <= 0 {
		return baseLives
	}
	return baseLives + tier.ExtraLife
}

// CanKickInRoom reports whether a non-owner VIP can kick a target seat in a waiting room.
func CanKickInRoom(actorTier gamedata.VIPTier, actorActive bool, targetVIPLevel int, isTargetOwner bool) bool {
	if !actorActive || !actorTier.EpKick || isTargetOwner {
		return false
	}
	return actorTier.Level > targetVIPLevel
}

// CanTenSweep reports whether 10x PvE sweep is unlocked for the active VIP tier.
func CanTenSweep(tier gamedata.VIPTier, active bool) bool {
	return active && tier.TenSweep
}

// ExtraLotteryDraws returns additional lottery draws granted by the active VIP tier.
func ExtraLotteryDraws(tier gamedata.VIPTier, active bool) int {
	if !active || tier.ExtraLottery <= 0 {
		return 0
	}
	return tier.ExtraLottery
}

// BoosterCompeteCooldownMS reduces baseMS by tier.BoosterCompeteCool seconds when VIP is active, clamped to >= 0.
func BoosterCompeteCooldownMS(baseMS int64, tier gamedata.VIPTier, active bool) int64 {
	if !active || tier.BoosterCompeteCool <= 0 || baseMS <= 0 {
		return baseMS
	}
	reduced := baseMS - int64(tier.BoosterCompeteCool)*1000
	if reduced < 0 {
		return 0
	}
	return reduced
}
