package rooms

import (
	"crypto/rand"
	"math/big"
)

// PvPMapInfo describes a supported PvP map, its domain mode key, and its BATTLE_MODE id.
type PvPMapInfo struct {
	MapID      int
	ModeKey    string
	BattleMode int // 1=MODE_BASE, 2=MODE_OCCUPY, 3=MODE_LIVE, 4=MODE_DEAD
	PairWeight int
}

const allBattleModeBits uint32 = (1 << 1) | (1 << 2) | (1 << 3) | (1 << 4)

var supportedPvPMaps = []PvPMapInfo{
	// MODE_BASE = 1
	{MapID: 12, ModeKey: "base_mineral", BattleMode: 1, PairWeight: 50},
	{MapID: 14, ModeKey: "base_ruins", BattleMode: 1, PairWeight: 50},
	{MapID: 50, ModeKey: "base_town", BattleMode: 1, PairWeight: 50},
	{MapID: 169, ModeKey: "base_polar", BattleMode: 1, PairWeight: 40},
	{MapID: 70, ModeKey: "escort_bomb", BattleMode: 1, PairWeight: 100},

	// MODE_OCCUPY = 2
	{MapID: 7, ModeKey: "occupy_desert", BattleMode: 2, PairWeight: 50},
	{MapID: 9, ModeKey: "occupy_tomb", BattleMode: 2, PairWeight: 50},
	{MapID: 10, ModeKey: "occupy_freight", BattleMode: 2, PairWeight: 50},
	{MapID: 37, ModeKey: "occupy_military", BattleMode: 2, PairWeight: 50},
	{MapID: 170, ModeKey: "occupy_quicksand", BattleMode: 2, PairWeight: 50},

	// MODE_LIVE = 3
	{MapID: 1, ModeKey: "pk_maya", BattleMode: 3, PairWeight: 30},
	{MapID: 4, ModeKey: "pk_snow", BattleMode: 3, PairWeight: 100},
	{MapID: 17, ModeKey: "pk_fastfood", BattleMode: 3, PairWeight: 30},
	{MapID: 18, ModeKey: "pk_totem", BattleMode: 3, PairWeight: 30},
	{MapID: 19, ModeKey: "pk_robo", BattleMode: 3, PairWeight: 100},
	{MapID: 20, ModeKey: "pk_cow", BattleMode: 3, PairWeight: 100},
	{MapID: 21, ModeKey: "pk_lightning", BattleMode: 3, PairWeight: 30},
	{MapID: 34, ModeKey: "pk_polar", BattleMode: 3, PairWeight: 35},
	{MapID: 35, ModeKey: "pk_fortress", BattleMode: 3, PairWeight: 35},
	{MapID: 36, ModeKey: "pk_mine", BattleMode: 3, PairWeight: 35},

	// MODE_DEAD = 4
	{MapID: 30, ModeKey: "death_mine", BattleMode: 4, PairWeight: 100},
	{MapID: 40, ModeKey: "death_city", BattleMode: 4, PairWeight: 70},
}

var pvpMapByID = func() map[int]PvPMapInfo {
	m := make(map[int]PvPMapInfo, len(supportedPvPMaps))
	for _, info := range supportedPvPMaps {
		m[info.MapID] = info
	}
	return m
}()

// SupportedPvPMaps returns a copy of all 22 supported PvP maps.
func SupportedPvPMaps() []PvPMapInfo {
	out := make([]PvPMapInfo, len(supportedPvPMaps))
	copy(out, supportedPvPMaps)
	return out
}

// LookupPvPMap resolves a standard PvP map ID.
func LookupPvPMap(mapID int) (PvPMapInfo, bool) {
	info, ok := pvpMapByID[mapID]
	return info, ok
}

// LookupCustomOrPvPMap resolves a PvP map ID or custom test map 101.
func LookupCustomOrPvPMap(mapID int) (PvPMapInfo, bool) {
	if mapID == 101 {
		return PvPMapInfo{MapID: 101, ModeKey: "test", BattleMode: 3}, true
	}
	return LookupPvPMap(mapID)
}

// EffectiveModeBits normalizes a BATTLE_MODE bitmask; 0 or MODE_RANDOM (bit 0) enables all 4 modes.
func EffectiveModeBits(mask uint32) uint32 {
	if mask == 0 || (mask&1) != 0 {
		return allBattleModeBits
	}
	bits := mask & allBattleModeBits
	if bits == 0 {
		return allBattleModeBits
	}
	return bits
}

// CompatibleModeMasks returns the intersecting BATTLE_MODE bitmask if non-empty.
func CompatibleModeMasks(a, b uint32) (uint32, bool) {
	common := EffectiveModeBits(a) & EffectiveModeBits(b)
	return common, common != 0
}

// PickRandomPvPMap selects a weighted-random supported PvP map matching modeMask.
func PickRandomPvPMap(modeMask uint32) PvPMapInfo {
	bits := EffectiveModeBits(modeMask)
	var candidates []PvPMapInfo
	totalWeight := 0
	for _, info := range supportedPvPMaps {
		if (bits & (1 << uint(info.BattleMode))) != 0 {
			candidates = append(candidates, info)
			w := info.PairWeight
			if w <= 0 {
				w = 1
			}
			totalWeight += w
		}
	}
	if len(candidates) == 0 {
		return PvPMapInfo{MapID: 19, ModeKey: "pk_robo", BattleMode: 3, PairWeight: 100}
	}
	nBig, err := rand.Int(rand.Reader, big.NewInt(int64(totalWeight)))
	if err != nil {
		return candidates[0]
	}
	roll := int(nBig.Int64())
	for _, c := range candidates {
		w := c.PairWeight
		if w <= 0 {
			w = 1
		}
		if roll < w {
			return c
		}
		roll -= w
	}
	return candidates[0]
}
