package bots

import (
	"math"
	"sort"

	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/geometry"
)

// ProfileID identifies one of the 20 specialized AI profile modules (plus Core fallback).
type ProfileID int

const (
	ProfileCore ProfileID = 0
	ProfileAI01 ProfileID = 1
	ProfileAI02 ProfileID = 2
	ProfileAI03 ProfileID = 3
	ProfileAI04 ProfileID = 4
	ProfileAI05 ProfileID = 5
	ProfileAI06 ProfileID = 6
	ProfileAI07 ProfileID = 7
	ProfileAI08 ProfileID = 8
	ProfileAI09 ProfileID = 9
	ProfileAI10 ProfileID = 10
	ProfileAI11 ProfileID = 11
	ProfileAI12 ProfileID = 12
	ProfileAI13 ProfileID = 13
	ProfileAI14 ProfileID = 14
	ProfileAI15 ProfileID = 15
	ProfileAI16 ProfileID = 16
	ProfileAI17 ProfileID = 17
	ProfileAI18 ProfileID = 18
	ProfileAI19 ProfileID = 19
	ProfileAI20 ProfileID = 20
)

// SkillChoice describes a candidate (slot, aimPoint, targetID) cast attempt.
type SkillChoice struct {
	Slot     int
	Point    geometry.Point
	TargetID int
}

var tankProfiles = map[int]ProfileID{
	// Core (bot_ai.py)
	10000001: ProfileCore,
	10000019: ProfileCore,
	10000031: ProfileCore,
	10000056: ProfileCore,
	10000065: ProfileCore,

	// AI01
	10000003: ProfileAI01, 10000029: ProfileAI01, 10000032: ProfileAI01, 10000041: ProfileAI01, 10000063: ProfileAI01,
	// AI02
	10000002: ProfileAI02, 10000037: ProfileAI02, 10000073: ProfileAI02, 10000085: ProfileAI02,
	// AI03
	10000039: ProfileAI03, 10000043: ProfileAI03, 10000047: ProfileAI03, 10000069: ProfileAI03, 10000089: ProfileAI03,
	// AI04
	10000034: ProfileAI04, 10000036: ProfileAI04, 10000046: ProfileAI04, 10000066: ProfileAI04, 10000103: ProfileAI04,
	// AI05
	10000067: ProfileAI05, 10000075: ProfileAI05, 10000077: ProfileAI05, 10000081: ProfileAI05, 10000096: ProfileAI05, 10000099: ProfileAI05,
	// AI06
	10000045: ProfileAI06, 10000074: ProfileAI06, 10000079: ProfileAI06, 10000086: ProfileAI06, 10000106: ProfileAI06, 10000107: ProfileAI06,
	// AI07
	10000058: ProfileAI07, 10000088: ProfileAI07, 10000098: ProfileAI07, 10000105: ProfileAI07, 10000112: ProfileAI07,
	// AI08
	10000008: ProfileAI08, 10000078: ProfileAI08, 10000100: ProfileAI08, 10000110: ProfileAI08, 10000111: ProfileAI08,
	// AI09
	10000030: ProfileAI09, 10000048: ProfileAI09, 10000071: ProfileAI09, 10000108: ProfileAI09, 10000114: ProfileAI09,
	// AI10
	10000038: ProfileAI10, 10000059: ProfileAI10, 10000070: ProfileAI10, 10000076: ProfileAI10,
	// AI11
	10000042: ProfileAI11, 10000051: ProfileAI11, 10000062: ProfileAI11, 10000064: ProfileAI11, 10000082: ProfileAI11,
	// AI12
	10000044: ProfileAI12, 10000061: ProfileAI12, 10000092: ProfileAI12, 10000093: ProfileAI12,
	// AI13
	10000049: ProfileAI13, 10000053: ProfileAI13, 10000090: ProfileAI13, 10000102: ProfileAI13, 10000104: ProfileAI13,
	// AI14
	10000033: ProfileAI14, 10000052: ProfileAI14, 10000060: ProfileAI14, 10000095: ProfileAI14, 10000101: ProfileAI14,
	// AI15
	10000035: ProfileAI15, 10000040: ProfileAI15, 10000072: ProfileAI15, 10000087: ProfileAI15,
	// AI16
	10000050: ProfileAI16, 10000080: ProfileAI16, 10000083: ProfileAI16, 10000109: ProfileAI16,
	// AI17
	10000054: ProfileAI17, 10000057: ProfileAI17, 10000091: ProfileAI17, 10000115: ProfileAI17,
	// AI18
	10000084: ProfileAI18,
	// AI19
	10000055: ProfileAI19,
	// AI20
	10000094: ProfileAI20, 10000097: ProfileAI20, 10000113: ProfileAI20,
}

var lastStandMap = map[int][]int{
	10000001: {1, 2}, 10000019: {10, 1}, 10000056: {2, 10}, 10000031: {1, 2}, 10000065: {1, 2},
	// AI01
	10000003: {1, 2}, 10000029: {1, 2, 10}, 10000032: {1, 2}, 10000041: {2, 10}, 10000063: {2, 10},
	// AI02
	10000002: {2, 10}, 10000037: {1, 2}, 10000073: {2, 10}, 10000085: {1, 2},
	// AI03
	10000039: {1, 10}, 10000047: {2, 10}, 10000043: {1, 2}, 10000069: {2, 10}, 10000089: {2, 10},
	// AI04
	10000034: {2, 10}, 10000036: {2, 10}, 10000046: {1, 2}, 10000066: {2, 10}, 10000103: {2, 10},
	// AI05
	10000067: {10, 2}, 10000075: {1, 2}, 10000077: {10, 2}, 10000081: {10, 2}, 10000096: {2, 10}, 10000099: {1, 10},
	// AI06
	10000045: {2, 1}, 10000074: {10, 2}, 10000107: {2, 10}, 10000086: {10, 2}, 10000106: {10, 1}, 10000079: {10, 2},
	// AI07
	10000105: {2, 10}, 10000112: {2, 1}, 10000058: {10, 2}, 10000088: {10, 1}, 10000098: {10, 2},
	// AI08
	10000008: {2, 1}, 10000100: {2, 10}, 10000078: {2, 10}, 10000110: {2, 10}, 10000111: {2, 10},
	// AI09
	10000048: {2, 10}, 10000030: {2, 10}, 10000071: {2, 10}, 10000114: {2, 10}, 10000108: {2, 10},
	// AI10
	10000038: {2, 10}, 10000059: {2, 10}, 10000070: {2, 10}, 10000076: {2, 10},
	// AI11
	10000051: {2, 10}, 10000042: {1, 2}, 10000064: {2, 10}, 10000062: {1, 10}, 10000082: {2, 10},
	// AI12
	10000061: {1, 2}, 10000092: {1, 2}, 10000044: {1, 10}, 10000093: {1, 2, 10},
	// AI13
	10000049: {1, 2, 10}, 10000053: {1, 2}, 10000090: {2, 10}, 10000104: {1, 10}, 10000102: {2, 10},
	// AI14
	10000033: {10, 1}, 10000101: {1, 0}, 10000052: {1, 2, 10}, 10000060: {10, 2}, 10000095: {2, 10, 1},
	// AI15
	10000035: {1, 2}, 10000040: {2, 10}, 10000072: {10, 2}, 10000087: {10, 2},
	// AI16
	10000050: {2, 10}, 10000109: {10, 2}, 10000083: {1, 10, 2}, 10000080: {1, 2, 10},
	// AI17
	10000054: {1, 10, 2}, 10000057: {2, 1}, 10000091: {2, 10}, 10000115: {2, 10},
	// AI18
	10000084: {1, 2},
	// AI19
	10000055: {2, 10},
	// AI20
	10000094: {2, 10, 1}, 10000097: {2, 1, 10}, 10000113: {2, 10, 1},
}

// ProfileForTank returns the AI profile module matching tankID across all 91 playable tanks.
func ProfileForTank(tankID int) ProfileID {
	if p, ok := tankProfiles[tankID]; ok {
		return p
	}
	return ProfileCore
}

// LastStandSlots returns the emergency counter-attack slots used by useful_last_stand.
func LastStandSlots(tankID int) []int {
	if s, ok := lastStandMap[tankID]; ok {
		return s
	}
	return []int{1, 2}
}

// AllMappedTankIDs returns all mapped playable tank IDs in deterministic sorted order.
func AllMappedTankIDs() []int {
	out := make([]int, 0, len(tankProfiles))
	for id := range tankProfiles {
		out = append(out, id)
	}
	sort.Ints(out)
	return out
}

func statFireRange(actor *arena.TankActor) float64 {
	if actor == nil || actor.Stats == nil {
		return 480
	}
	if s, ok := actor.Stats["nFireRange"]; ok {
		if v := atoiSafe(s); v > 0 {
			return float64(v)
		}
	}
	return 480
}

// BasicRange returns effective basic-attack reach matching bot_execution.basic_range.
func BasicRange(actor *arena.TankActor, nowMS int64) float64 {
	base := statFireRange(actor)
	if actor == nil {
		return base
	}
	switch actor.TankID {
	case 10000043:
		if actor.HasBuff(317402, nowMS) {
			return base * 1.25
		}
	case 10000036:
		if actor.HasBuff(310111, nowMS) {
			return 192
		}
	case 10000075:
		if actor.HasBuff(349111, nowMS) {
			return 480
		}
	case 10000096:
		return 408
	case 10000064:
		if actor.HasBuff(339111, nowMS) {
			return 408
		}
	case 10000101: // Sniper
		if actor.HasBuff(376142, nowMS) {
			return 960
		}
	case 10000055: // Kakashi
		if host, ok := actor.Behavior.(arena.BorrowedKitHost); ok {
			if _, borrowed := host.BorrowedKitTankID(nowMS); borrowed {
				return 600
			}
		}
		if actor.HasBuff(330111, nowMS) {
			return 420
		}
	case 10000033: // Pea Shooter gatling
		if actor.HasBuff(307301, nowMS) {
			return 720
		}
	case 10000038: // Ghost Rider soul
		if actor.HasBuff(312161, nowMS) {
			return 168
		}
	case 10000062: // Optimus Prime melee form
		if actor.HasBuff(8190311, nowMS) {
			return 216
		}
	case 10000095: // Kurumi dash-empowered basic
		if actor.HasBuff(370203, nowMS) || actor.HasBuff(370207, nowMS) || actor.HasBuff(370209, nowMS) {
			return 600
		}
	case 10000097: // Magneto
		return 480
	case 10000113: // Time Goddess
		return 720
	}
	return base
}

var fixedDesiredRange = map[int]float64{
	10000056: 125, // Quan Vu
	10000031: 340, // Captain
	10000001: 420, // IronMan
	10000019: 420, // Gundam
	10000065: 420, // Mermaid
	10000008: 210, // Spider
	10000100: 190, // Panther
	10000078: 120,
	10000110: 140, // Aquaman
	10000111: 340,
	10000045: 250, 10000074: 300, 10000107: 350, 10000086: 350, 10000106: 420, 10000079: 420, // AI06 (ThuyTinh = 420)
	10000048: 220, 10000030: 240, 10000071: 330, 10000114: 220, 10000108: 200, // AI09 (Assassin = 220)
	10000033: 450, 10000101: 480, 10000052: 330, 10000060: 420, 10000095: 410, // AI14 (Pumpkin = 330)
	10000054: 400, 10000057: 230, 10000091: 180, 10000115: 320, // AI17 (Noel = 400)
	10000055: 260,                               // AI19 (Kakashi = 260)
	10000084: 380,                               // AI18 (Zhuge)
	10000094: 260, 10000097: 400, 10000113: 500, // AI20 (TimeGoddess=500, Magneto=400)
}

// DesiredRange returns preferred spacing distance matching Python bot_ai.desired_range.
func DesiredRange(a *arena.Arena, actor *arena.TankActor, nowMS int64) float64 {
	if actor == nil {
		return 420
	}
	switch actor.TankID {
	case 10000075:
		if actor.HasBuff(349204, nowMS) {
			return 130
		}
		return 200
	case 10000062:
		if actor.HasBuff(8190311, nowMS) {
			return 150
		}
		return 330
	case 10000038:
		if actor.HasBuff(312161, nowMS) {
			return 140
		}
		return 180
	case 10000057:
		if actor.HasBuff(332221, nowMS) && ActorHPRatio(actor) > 0.45 {
			return 100
		}
		return 230
	case 10000094:
		if actor.HasBuff(387301, nowMS) {
			return 340
		}
		return 180
	}
	if r, ok := fixedDesiredRange[actor.TankID]; ok {
		return r
	}
	if r := BasicRange(actor, nowMS) - 36; r > 120 {
		return math.Min(420, r)
	}
	return 420
}

// CanRecover reports whether actor is permitted to peel toward a repair box right now.
func CanRecover(a *arena.Arena, actor *arena.TankActor, nowMS int64) bool {
	return AICanRecover(a, actor, nowMS)
}

// IsRecastSlot reports whether slot currently exposes an active multi-stage recast window.
func IsRecastSlot(a *arena.Arena, actor *arena.TankActor, slot int, nowMS int64) bool {
	if actor == nil {
		return false
	}
	switch actor.TankID {
	case 10000075: // Lu Bu E recast
		return slot == 1 && actor.HasBuff(349204, nowMS)
	case 10000106: // Elsa Space channel recast
		return slot == 2 && actor.HasBuff(381303, nowMS)
	case 10000079: // Thuy Tinh W/Q wall recast
		return slot == 1 && actor.HasBuff(353501, nowMS)
	case 10000112: // Chu Du R channel cancel
		return slot == 10 && actor.HasBuff(388401, nowMS)
	case 10000048: // Assassin R recast
		return slot == 2 && actor.HasBuff(322302, nowMS)
	case 10000059: // Phoenix E recast
		return slot == 1 && actor.HasBuff(334212, nowMS)
	case 10000070: // Deadpool E mark recast
		return slot == 1 && actor.HasBuff(344212, nowMS)
	case 10000064: // Ichigo Bankai recast
		return slot == 2 && actor.HasBuff(339303, nowMS)
	case 10000093: // Sasuke Space / R recast
		return (slot == 2 && actor.HasBuff(368304, nowMS)) || (slot == 10 && actor.HasBuff(368404, nowMS))
	case 10000033: // Pea Shooter gatling cancel
		return slot == 2 && actor.HasBuff(307301, nowMS)
	case 10000087: // Erlang dog E2 recast
		return slot == 1 && actor.HasBuff(361201, nowMS)
	case 10000050: // Time Hunter R worm recast
		return slot == 10 && actor.HasBuff(325502, nowMS)
	case 10000057: // Dracula bat form recast
		return slot == 1 && actor.HasBuff(332221, nowMS)
	case 10000099: // Mulan recast window
		return (slot == 10 && actor.HasBuff(374401, nowMS)) || slot == 2
	case 10000110: // Aquaman
		return slot == 2 && actor.HasBuff(386302, nowMS)
	case 10000082: // Pikachu
		return slot == 1 && actor.HasBuff(356201, nowMS)
	case 10000102: // Thor
		return slot == 2 && actor.HasBuff(377301, nowMS)
	case 10000035: // Invi
		return slot == 1 && actor.HasBuff(309201, nowMS)
	case 10000109: // Storm
		return slot == 1 && actor.HasBuff(384201, nowMS)
	case 10000083: // Shadow
		return slot == 1 && actor.HasBuff(357201, nowMS)
	case 10000094: // Saitama
		return slot == 1 && actor.HasBuff(369201, nowMS)
	case 10000055: // Kakashi borrowed E recast
		if slot == 1 {
			if host, ok := actor.Behavior.(arena.BorrowedKitHost); ok {
				_, borrowed := host.BorrowedKitTankID(nowMS)
				return borrowed
			}
		}
	}
	return false
}

// SupportChoices produces proactive buff/heal/utility skill choices for bots outside/during fights.
func SupportChoices(
	a *arena.Arena,
	actor *arena.TankActor,
	allies []*arena.TankActor,
	seen []ContactSample,
	nowMS int64,
	brain *Brain,
	recovering bool,
) []SkillChoice {
	if actor == nil || a == nil {
		return nil
	}
	pos := actor.PositionAt(nowMS)
	hp := ActorHPRatio(actor)
	var out []SkillChoice
	switch actor.TankID {
	case 10000054: // Noel heals injured allies with E/Q
		var lowest *arena.TankActor
		lowestHP := 0.65
		for _, ally := range allies {
			if !ally.Alive || ally.IsUntargetable(a, nowMS) {
				continue
			}
			if geometry.Dist(pos, ally.PositionAt(nowMS)) > 600 {
				continue
			}
			r := ActorHPRatio(ally)
			if r < lowestHP {
				lowestHP = r
				lowest = ally
			}
		}
		if lowest != nil {
			out = append(out, SkillChoice{Slot: 1, Point: lowest.PositionAt(nowMS), TargetID: lowest.ID})
		}
		if hp < 0.55 || recovering {
			out = append(out, SkillChoice{Slot: 1, Point: pos, TargetID: actor.ID})
		}
	case 10000031: // Captain heal/shield
		if hp < 0.65 {
			out = append(out, SkillChoice{Slot: 2, Point: pos, TargetID: actor.ID})
		}
	case 10000048: // Assassin stealth approach
		if !actor.HasBuff(322201, nowMS) {
			minD := 10000.0
			for _, s := range seen {
				if !s.Objective && !s.Barrier {
					if d := geometry.Dist(pos, s.Pos); d < minD {
						minD = d
					}
				}
			}
			if minD < 600 && (recovering || (minD > 300 && minD < 600)) {
				out = append(out, SkillChoice{Slot: 1, Point: pos, TargetID: actor.ID})
			}
		}
	case 10000081: // Sword God R cleanses hard CC
		if actor.Blocked(a, "attack", nowMS) {
			out = append(out, SkillChoice{Slot: 10, Point: pos, TargetID: actor.ID})
		}
	case 10000112: // Chu Du channel cancel / global spell
		if actor.HasBuff(388401, nowMS) && !actor.SkillSealed(a, 10, nowMS) {
			closeThreat := false
			for _, s := range seen {
				if !s.Barrier && geometry.Dist(pos, s.Pos) <= 480 {
					closeThreat = true
					break
				}
			}
			if recovering || !closeThreat || actor.MP < 20 {
				out = append(out, SkillChoice{Slot: 10, Point: pos, TargetID: actor.ID})
			}
		}
		combatCount := 0
		lowEnemy := false
		for _, s := range seen {
			if !s.Structure && !s.Barrier {
				combatCount++
				if s.HP < 0.4 {
					lowEnemy = true
				}
			}
		}
		if combatCount >= 2 || lowEnemy {
			out = append(out, SkillChoice{Slot: 2, Point: pos, TargetID: actor.ID})
		}
	case 10000064: // Ichigo Bankai cleanse/shield
		if !actor.HasBuff(339308, nowMS) {
			nearEnemy := false
			for _, s := range seen {
				if !s.Barrier && geometry.Dist(pos, s.Pos) <= 600 {
					nearEnemy = true
					break
				}
			}
			if actor.Blocked(a, "attack", nowMS) || (actor.MP < 70 && nearEnemy) {
				out = append(out, SkillChoice{Slot: 2, Point: pos, TargetID: actor.ID})
			}
		}
	case 10000115: // Daredevil Space usable in stun
		if (actor.Blocked(a, "attack", nowMS) || recovering) && hp > 0.18 && !actor.HasBuff(391307, nowMS) {
			for _, s := range seen {
				if !s.Objective && !s.Robo && !s.Barrier && geometry.Dist(pos, s.Pos) <= 192 {
					out = append(out, SkillChoice{Slot: 2, Point: pos, TargetID: actor.ID})
					break
				}
			}
		}
	case 10000055: // Kakashi defensive/clone support + donor copy
		if hp < 0.55 || recovering {
			out = append(out, SkillChoice{Slot: 10, Point: pos, TargetID: actor.ID})
		}
		if cp, ok := aiCopyChoice(a, actor, allies, seen, nowMS); ok {
			out = append(out, cp)
		}
	default:
		if choices, ok := AISupportChoices(a, actor, allies, seen, nowMS, brain, recovering); ok {
			return choices
		}
	}
	return out
}

func blockedAttackSkillChoices(a *arena.Arena, actor *arena.TankActor, allies []*arena.TankActor, target ContactSample, nearby []ContactSample, dest geometry.Point, retreat bool, nowMS int64) []SkillChoice {
	if actor == nil {
		return nil
	}
	switch actor.TankID {
	case 10000063, 10000066: // Thach Sanh / Edwina R usable during attack CC
		var filtered []SkillChoice
		for _, ch := range CombatChoices(a, actor, nil, allies, target, nearby, dest, retreat, false, nowMS) {
			if ch.Slot == 10 {
				filtered = append(filtered, ch)
			}
		}
		return filtered
	case 10000099: // Mulan ready release during attack CC
		return CombatChoices(a, actor, nil, allies, target, nearby, dest, retreat, false, nowMS)
	}
	return nil
}

// StructureChoicesWithContext selects skill casts permitted against destructible barriers/turrets
// using delayed observations and mode travel guards (bot_ai03/11/12/13/14/15).
func StructureChoicesWithContext(
	a *arena.Arena,
	actor *arena.TankActor,
	brain *Brain,
	target ContactSample,
	seen []ContactSample,
	dest geometry.Point,
	nowMS int64,
) []SkillChoice {
	if choices := AIStructureChoices(a, actor, brain, target, seen, dest, nowMS); len(choices) > 0 {
		return choices
	}
	return StructureChoices(actor, target, dest)
}

// StructureChoices selects skill casts permitted against destructible barriers/turrets.
func StructureChoices(
	actor *arena.TankActor,
	target ContactSample,
	dest geometry.Point,
) []SkillChoice {
	if actor == nil {
		return nil
	}
	switch ProfileForTank(actor.TankID) {
	case ProfileAI03, ProfileAI11, ProfileAI12, ProfileAI13, ProfileAI14, ProfileAI15:
		return []SkillChoice{{Slot: 1, Point: dest, TargetID: target.ID}}
	}
	return nil
}

// CombatChoices produces ordered skill priority candidates matching Python bot_ai / bot_ai01..20.
func CombatChoices(
	a *arena.Arena,
	actor *arena.TankActor,
	brain *Brain,
	allies []*arena.TankActor,
	target ContactSample,
	nearby []ContactSample,
	dest geometry.Point,
	retreat bool,
	blocked bool,
	nowMS int64,
) []SkillChoice {
	if choices, ok := AICombatChoices(a, actor, brain, allies, target, nearby, dest, retreat, blocked, nowMS); ok {
		return choices
	}
	pos := actor.PositionAt(nowMS)
	dist := geometry.Dist(pos, target.Pos)
	hp := ActorHPRatio(actor)
	var out []SkillChoice

	switch actor.TankID {
	case 10000019: // Gundam
		if dist < 270 || retreat {
			out = append(out, SkillChoice{Slot: 10, Point: dest, TargetID: target.ID})
		}
		if dist < 560 {
			out = append(out, SkillChoice{Slot: 1, Point: dest, TargetID: target.ID})
		}
		if dist < 650 && (len(nearby) > 1 || target.HP < 0.65) {
			out = append(out, SkillChoice{Slot: 2, Point: dest, TargetID: target.ID})
		}
	case 10000001: // IronMan
		if dist < 600 {
			out = append(out, SkillChoice{Slot: 1, Point: dest, TargetID: target.ID})
		}
		if dist < 650 {
			out = append(out, SkillChoice{Slot: 10, Point: dest, TargetID: target.ID})
		}
		if dist < 550 && !retreat && len(allies) >= 2 {
			out = append(out, SkillChoice{Slot: 2, Point: dest, TargetID: target.ID})
		}
	case 10000031: // Captain
		if len(allies) > 0 {
			weak := allies[0]
			weakRatio := ActorHPRatio(weak)
			for _, ally := range allies[1:] {
				if r := ActorHPRatio(ally); r < weakRatio || (r == weakRatio && ally.ID < weak.ID) {
					weak = ally
					weakRatio = r
				}
			}
			if weakRatio < 0.6 {
				out = append(out, SkillChoice{Slot: 10, Point: dest, TargetID: weak.ID})
			}
		}
		if len(allies) > 1 && (hp < 0.65 || len(nearby) >= 2) {
			out = append(out, SkillChoice{Slot: 2, Point: dest, TargetID: actor.ID})
		}
		if dist < 560 {
			out = append(out, SkillChoice{Slot: 1, Point: dest, TargetID: target.ID})
		}
	case 10000065: // Mermaid
		if dist < 600 {
			out = append(out, SkillChoice{Slot: 1, Point: dest, TargetID: target.ID})
		}
		if dist < 620 {
			out = append(out, SkillChoice{Slot: 10, Point: dest, TargetID: target.ID})
		}
		if dist < 750 && (len(nearby) >= 2 || retreat) {
			out = append(out, SkillChoice{Slot: 2, Point: dest, TargetID: target.ID})
		}
	case 10000056: // QuanVu
		if dist <= 288 && target.HP < 0.30 {
			out = append(out, SkillChoice{Slot: 2, Point: dest, TargetID: target.ID})
		}
		if dist <= 216 {
			out = append(out, SkillChoice{Slot: 10, Point: dest, TargetID: target.ID})
		}
		if dist > 200 && !retreat {
			out = append(out, SkillChoice{Slot: 1, Point: dest, TargetID: target.ID})
		}
	case 10000054: // Noel
		if dist <= 480 {
			out = append(out, SkillChoice{Slot: 10, Point: dest, TargetID: target.ID})
		}
		if dist <= 600 && !retreat {
			out = append(out, SkillChoice{Slot: 1, Point: dest, TargetID: target.ID})
		}
		if dist <= 520 && (target.HP < 0.5 || len(nearby) > 1) {
			out = append(out, SkillChoice{Slot: 2, Point: dest, TargetID: target.ID})
		}
	case 10000052: // Pumpkin
		if dist <= 500 && !retreat {
			out = append(out, SkillChoice{Slot: 1, Point: dest, TargetID: target.ID})
		}
		if dist <= 450 {
			out = append(out, SkillChoice{Slot: 10, Point: dest, TargetID: target.ID})
		}
		if dist <= 420 && (len(nearby) > 1 || hp < 0.65) {
			out = append(out, SkillChoice{Slot: 2, Point: dest, TargetID: target.ID})
		}
	case 10000079: // Thuy Tinh
		if !blocked && dist <= 560 {
			out = append(out, SkillChoice{Slot: 10, Point: dest, TargetID: target.ID})
		}
		if dist <= 560 && (retreat || len(nearby) > 1 || target.HP < 0.55) {
			out = append(out, SkillChoice{Slot: 2, Point: dest, TargetID: target.ID})
		}
		if dist <= 560 {
			out = append(out, SkillChoice{Slot: 1, Point: dest, TargetID: target.ID})
		}
	case 10000048: // Assassin
		if dist <= 280 && !retreat {
			out = append(out, SkillChoice{Slot: 2, Point: dest, TargetID: target.ID})
			out = append(out, SkillChoice{Slot: 10, Point: dest, TargetID: target.ID})
		}
		if dist <= 500 {
			out = append(out, SkillChoice{Slot: 1, Point: pos, TargetID: actor.ID})
		}
	case 10000055: // Kakashi
		if dist <= 420 && !retreat {
			out = append(out, SkillChoice{Slot: 10, Point: dest, TargetID: target.ID})
		}
		if dist <= 520 {
			out = append(out, SkillChoice{Slot: 2, Point: dest, TargetID: target.ID})
			out = append(out, SkillChoice{Slot: 1, Point: dest, TargetID: target.ID})
		}
	case 10000100: // Panther
		if dist <= 320 && !retreat {
			out = append(out, SkillChoice{Slot: 1, Point: dest, TargetID: target.ID})
			out = append(out, SkillChoice{Slot: 10, Point: dest, TargetID: target.ID})
		}
		if dist <= 420 {
			out = append(out, SkillChoice{Slot: 2, Point: dest, TargetID: target.ID})
		}
	case 10000110: // Aquaman
		if dist <= 580 && !retreat {
			out = append(out, SkillChoice{Slot: 2, Point: dest, TargetID: target.ID})
		}
		if dist <= 280 {
			out = append(out, SkillChoice{Slot: 1, Point: dest, TargetID: target.ID})
			out = append(out, SkillChoice{Slot: 10, Point: dest, TargetID: target.ID})
		}
	default:
		if choices, ok := AICombatChoices(a, actor, brain, allies, target, nearby, dest, retreat, blocked, nowMS); ok {
			return choices
		}
		// Uniform kit-aware fallback across all 20 profiles using LAST_STAND priority + slot reach.
		desired := DesiredRange(a, actor, nowMS)
		reach := math.Max(desired+180, BasicRange(actor, nowMS)+80)
		if dist <= reach {
			for _, slot := range LastStandSlots(actor.TankID) {
				if slot == 0 {
					continue
				}
				if !retreat || slot == 2 || slot == 10 {
					out = append(out, SkillChoice{Slot: slot, Point: dest, TargetID: target.ID})
				}
			}
			out = append(out,
				SkillChoice{Slot: 10, Point: dest, TargetID: target.ID},
				SkillChoice{Slot: 1, Point: dest, TargetID: target.ID},
				SkillChoice{Slot: 2, Point: dest, TargetID: target.ID},
			)
		}
	}
	return out
}
