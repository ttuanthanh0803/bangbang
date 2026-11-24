# Parity Report: crystal_combat

- **Python oracle**: `server/domain/battle/crystal_combat.py`
- **Go targets**: `server-go/internal/domain/arena/crystal_combat.go`, `server-go/internal/domain/arena/actor.go`, `server-go/internal/domain/tanks/factory.go`, `server-go/internal/app/battle/manager.go`, `server-go/internal/app/battle/shared.go`
- **Status**: `fixed` (ready for `verified` once `geometry/battle_map.go` external build break is resolved)

## Findings

| Severity | Finding | Resolution |
|---|---|---|
| High | `crystal_combat_test.go` failed to load catalog (`../../../data` vs `../../../../data`) and constructed `Arena` without a `BattleMap`. | Fixed `loadArenaTestCatalog` and `mustNewArena` in `crystal_combat_test.go`. |
| High | `CrystalCombat` lacked wiring into `TankActor` (`actor.go`), `skillCooldown` (`tanks/factory.go`), and `app/battle/{manager.go,shared.go}` (Fixed). | Wired `Loadout` + `Crystal` onto `TankActor` (flat stats on init, `AttrBonus`, `Speed`, `SkillCooldown`, `Damage` critical + vamp, `Update` regen tick, `Arena.Deadlines` registration) and `skillCooldown` via `a.ActiveCaster`. |
| Medium | `factory.go:329` had a `CooldownMS(baseMS, nil)` stub. | Replaced with `a.ActiveCaster.SkillCooldown(a, baseMS, slot)` and `CooldownMS(baseMS, []*apd.Decimal{})` fallback. |

## Function map

| Python function | Go symbol | Status | Notes |
|---|---|---|---|
| `bonus` | `(*CrystalCombat).Bonus` | match | Called in `actor.go` `AttrBonus` and `Speed` |
| `apply_flat` | `ApplyCrystalFlat` | match | Called in `NewTankActor` when `LoadoutEligible` is true |
| `cooldown` | `(*CrystalCombat).Cooldown` | match | Called in `(*TankActor).SkillCooldown` and `tanks/factory.go::skillCooldown` |
| `critical` | `(*CrystalCombat).Critical` | match | Called in `(*TankActor).Damage` with `CrystalCritKey` |
| `vamp` | `(*CrystalCombat).Vamp` | match | Called in `(*TankActor).Damage` before `RestoreHP` |
| `regenerate` | `(*CrystalCombat).RegenTick` | match | Called in `(*TankActor).Update`; `HealAt` registered in `Arena.Deadlines` |

## Cross-package callers/callees audit

- **Entry & Wiring**: `TankActorConfig.Loadout` flows from `app/battle/manager.go` and `app/battle/shared.go` into `arena.NewTankActor`.
- **Cooldowns**: `tanks/factory.go::skillCooldown` delegates to `a.ActiveCaster.SkillCooldown(a, baseMS, slot)` during `executeCast` and `Arena.Step`, preserving exact `0` CDR for actors without crystals/military/battle_levels (`TestGoldenDiffAll81M6Tanks` unchanged).
- **Deadlines & ShiftAll**: `Crystal.HealAt` is registered on `Arena.Deadlines` in `registerActor` and shifted cleanly by `Arena.ShiftAll`.
- **No dead code**: All 6 Python functions have active production callers in `actor.go` and `factory.go`.

## Known Python bugs ported faithfully

- `CrystalCombat.Critical` caches per-key rolls by `(actorID, keyID)` so AoE hits within the same cast share one crit roll (`arena.DamageContextID`).
- Slot `0` and charge slots (`1, 2, 10` with active charge tracking) never receive CDR.

## Python-oracle verification

- Verified `Cooldown(10000, lv4, -0.003 crystal, -0.005 mil) == 9420` and `Cooldown(50, lv4) == 48`, `Cooldown(70, lv4) == 66` (round-half-even) against `server/domain/battle/crystal_combat.py`.
- Verified flat crystal + military stat accumulation (`iHp`, `iAttack`, `iEgAtk`, `iArmor`, `iEgArmor`, `iCentesis`, `iEgCtsis`) matches Python `D()` arithmetic.

## Tests added / run

- `TestCrystalCombatEligibility`, `TestCrystalCombatBonusAndApplyFlat`, `TestCrystalCombatCooldown`, `TestCrystalCombatCriticalAndVamp`, `TestCrystalCombatRegenTickAndShift`, `TestCrystalCombatActorWiring` in `server-go/internal/domain/arena/crystal_combat_test.go`.
