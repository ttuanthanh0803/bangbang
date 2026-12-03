# Parity review: combat_math

- Python: `server/domain/battle/combat_math.py`
- Go: `server-go/internal/domain/combatmath/combatmath.go`
- Date: 2026-11-24
- Status: verified

## Findings

No logic discrepancies or parity bugs found between `server/domain/battle/combat_math.py` and `server-go/internal/domain/combatmath/combatmath.go`.

Minor non-bug observations:
- `Heal` in Python evaluates `amount *= max(ZERO, ONE + outgoing_bonus) * max(ZERO, ONE + incoming_bonus)` (multiplying the two factors first), whereas Go multiplies `amountPos * outFactor` then `* inFactor`. Both use `prec=60, ROUND_HALF_UP` and quantize to `0.001`, so results are identical for all standard decimal inputs.
- `Charges.Reset` is implemented with exact parity to Python `Charges.reset`, though `TestChargesStateMachine` does not currently exercise `Reset`.

## Function map

| Python (`server/domain/battle/combat_math.py`) | Go (`server-go/internal/domain/combatmath/combatmath.go`) | Parity |
|---|---|---|
| `CTX`, `D`, `positive`, `fraction`, `int_ms` | `pycompat.DecimalContext` (`prec=60`, `ROUND_HALF_UP`), `validatePositive`, `validateFraction`, `checkIntMS` | Exact |
| `quantize` | `Calculator.Quantize` (`pycompat.DecimalContext.QuantizeMilli`) | Exact |
| `stat` | `Calculator.Stat` | Exact |
| `effective_armor` | `Calculator.EffectiveArmor` | Exact |
| `armor_multiplier` | `Calculator.ArmorMultiplier` | Exact |
| `damage_amount` | `Calculator.DamageAmount` | Exact |
| `Shield`, `HitResult`, `apply_damage` | `Shield`, `HitResult`, `Calculator.ApplyDamage` | Exact |
| `HealResult`, `heal` | `HealResult`, `Calculator.Heal` | Exact |
| `heal_conversion` | `Calculator.HealConversion` | Exact |
| `hp_after_max_change` | `Calculator.HPAfterMaxChange` | Exact |
| `atomic_ratio_swap` | `Calculator.AtomicRatioSwap`, `clampSwapHP` | Exact |
| `split_total` | `Calculator.SplitTotal` | Exact |
| `tick_offsets` | `TickOffsets` | Exact |
| `cooldown_ms` | `Calculator.CooldownMS` | Exact |
| `fire_interval_ms` | `Calculator.FireIntervalMS` | Exact |
| `reduce_cooldown_flat` | `ReduceCooldownFlat` | Exact |
| `reduce_cooldown_percent` | `Calculator.ReduceCooldownPercent` | Exact |
| `Charges` (`__post_init__`, `spend`, `advance`, `reset`) | `Charges` (`NewCharges`, `Spend`, `Advance`, `Reset`) | Exact |
| `OwnedSkin`, `active_skin_types`, `skin_bonuses` | `OwnedSkin`, `ActiveSkinTypes`, `Calculator.ComputeSkinBonuses` | Exact |

## Cross-package callers/callees audit

- **Callees**: `combatmath` depends only on `github.com/cockroachdb/apd/v3` and `internal/pycompat` (`NewDecimalContext`, `QuantizeMilli`, `CeilInt64`, `DivMod`, `MustDecimal`).
- **Production callers in `server-go/`**:
  - `internal/domain/arena/arena.go`: `Arena.Calc = combatmath.NewCalculator(dc)`.
  - `internal/domain/arena/actor.go`: calls `a.Calc.Stat`, `a.Calc.Quantize`, `a.Calc.Heal`, `a.Calc.DamageAmount`, `a.Calc.ApplyDamage`, and uses `combatmath.Shield`, `combatmath.School*`, `combatmath.Charges`.
  - `internal/domain/tanks/*.go`: `factory.go` calls `a.Calc.CooldownMS`; `minion.go`, `sasuke.go`, `daredevil.go` call `a.Calc.Quantize`; `tsubasa.go` uses `combatmath.Charges`; various tanks use `combatmath.School*`, `combatmath.HitResult`, `combatmath.HealResult`.
  - `internal/domain/bots/controller.go` and `internal/domain/modes/*.go`: use `combatmath.School*`.
  - Library helpers `EffectiveArmor` and `ArmorMultiplier` are called internally by `DamageAmount`. `HealConversion`, `HPAfterMaxChange`, `AtomicRatioSwap`, `SplitTotal`, `TickOffsets`, `FireIntervalMS`, `ReduceCooldownFlat`, `ReduceCooldownPercent`, `ActiveSkinTypes`, and `ComputeSkinBonuses` have no external production callers yet (covered by golden-vector/unit tests).

## Python-oracle verification

- Checked all 4 layers against `server/domain/battle/combat_math.py`:
  - Layer 1 (Entry & Wire): N/A (pure domain arithmetic package, no wire handlers).
  - Layer 2 (Contract & Dispatch): All validation guards (non-negative, positive, `[0, 1]` fractions, `int_ms`, `critical` eligibility, `school` enum, `hp_floor <= hp`, `Charges` invariants, duplicate `ShieldID` / `Row1Based`, `ErrUnresolvedFormula`) match Python's ordering and error conditions.
  - Layer 3 (State & Timing): `apd.Context` uses `prec=60, ROUND_HALF_UP` matching Python `CTX`; `CooldownMS`, `FireIntervalMS`, and `ReduceCooldownPercent` use `ROUND_CEILING` via `CeilInt64`; `ApplyDamage` uses `sort.SliceStable` matching Python's `(s.school == 'all', s.expires_ms, s.shield_id)` sort key and preserves insertion order for remaining shields; `SplitTotal` uses `pycompat.DivMod`; `Shield.ExpiresMS` and `Charges` fields are tagged `arena:"non_deadline"`.
  - Layer 4 (Outbound & Wiring): `Arena` initializes `Calc` with its `DecimalContext` and routes stat, damage, shield, heal, and quantization calls through it.

## Tests added / run

- Read-only audit: no tests added or modified.
- Ran `cd server-go && go test -v ./internal/domain/combatmath/...`: all 7 tests passed (`TestCombatMathGoldenVectorsBitExact`, `TestChargesStateMachine`, `TestHealConversion`, `TestTickOffsets`, `TestReduceCooldownFlat`, `TestEffectiveArmorAndMultiplierStandalone`, `TestDamageAmountEdgeCasesAndValidation`).

