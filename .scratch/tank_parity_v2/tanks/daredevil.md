# Parity Review: `daredevil` (`10000115`, `DaredevilActions`)

- **Python oracle:** `server/domain/actions/daredevil_actions.py` (and shared hooks in `server/domain/battle/tank_actions.py`, `server/domain/battle/melee_common.py`, `server/domain/battle/borrowed_e_rules.py`)
- **Go implementation:** `server-go/internal/domain/tanks/daredevil.go`
- **Go tests:** `server-go/internal/domain/tanks/daredevil_parity_test.go`
- **Tank ID:** `10000115` (`SLOTS = {0: 391100, 1: 391201, 2: 391301, 10: 391401}`)

---

## Function Parity Table

| Python Symbol (`daredevil_actions.py`) | Go Symbol (`daredevil.go`) | Status | Notes |
|---|---|---|---|
| `SLOTS`, `CHARGES`, `__init__` | `daredevilSlots`, `NewDaredevilBehavior`, `dareSlotIdx` | `match` | Slot IDs `{0:391100, 1:391201, 2:391301, 10:391401}`; charges `{1:(2,8000,4000), 2:(3,8000,5000), 10:(2,6000,3000)}`. `syncChargeSlots` uses map iteration (non-deterministic insertion order). |
| `_cooldown` | `CooldownPacket`, `emitCD` | `match` | Overrides slot 0 skill ID with `391111` or `391311`; includes charge count & `next_charge`; uses `S1579` when `changed && ID==1` else `S1572`. |
| `on_spawn` | `OnSpawn` | `diff` | Go wrongly resets `t.counts` to `{2,3,2}` and clears `t.nextCharges` on every `OnSpawn` (including respawn), whereas Python preserves charge counts and recharge timers across respawn. |
| `missing_bonus` | `missingBonus` | `match` | `max(0, 1 - hp / max_hp)` in `prec=60` decimal. |
| `attr_bonus` | `AttrBonus` | `match` | Adds `missingBonus` when attribute `10` (attack speed) is queried. |
| `_speed` | `SpeedOverride`, `Speed` | `diff` | Go `SpeedOverride` misses `self.Blocked(a, "move", nowMS)` (stun/charm/dead/forced), and `Speed` short-circuits `if baseSpeed == 0` (dropping missing-HP speed when slowed -100% but not blocked) and multiplies via `float64` instead of `Decimal`. |
| `blocked` | `Blocked` | `diff` | `Blocked("skill:2")` misses `DraculaRitualActive` and `CaoCaoHostage`. |
| `restore_hp` | `HealMultiplier` | `match` | Returns `1.25` multiplier while `t.ledger != nil`. |
| `defer_heal` | `DeferHeal` | `match` | Accumulates `res.PotentialHeal` into `t.ledger.healing`. |
| `defer_hit` | `DeferHit` | `diff` | Go omits `BrokenShieldIDs: res.BrokenShieldIDs` from the returned `HitResult` (skipping shield buff removal & `OnShieldBreak`), and doesn't resolve `CreditOverrideID` actor generation from `a.Actor`. |
| `_cast_cost` | `spend` | `match` | Deducts `quantize(hp * 0.85)`, applies `391111`, opens 1000ms ledger + `391113` if none active, emits slot-0 CD change & syncs speed. |
| `_settle` (`dare_settle`) | `spend` ledger callback | `diff` | Go omits `cur.DeathFloor` when computing settlement `floor` (`max(DeathFloor, hasBuff(359301) ? 1 : 0)`). |
| `dodge_projectile` | `DodgeProjectile` | `diff` | Go omits `a.CurrentFlight == nil` guard matching Python `if not flight`. |
| `_refund` | `refund` | `diff` | Go updates `t.nextCharges` without calling `t.syncChargeSlots(self)`, leaving `Cooldowns[slot].NextCharge` stale until next `Update`. |
| `update` | `Update` | `match` | Charge regeneration loop matches Python `skill_cooldown(duration)` (`slot=-1`). |
| `_spend` | `spend` | `match` | Decrements charge, starts recharge if inactive, sets gap cooldown (`4s`/`5s`/`3s`), calls cast cost. |
| `interrupt` | `Interrupt` | `match` | Preserves `ready` on stun (`"cc"`/`"stun"`) unless dead/stasis/sealed(2); cancels `dash` (`StopPosition`, `ExpiredBullets`, `Kind:5`); clears `ledger` on death. |
| `on_control` | `OnControl` | `match` | Cancels `dash` on `et in {30,35,66}` (mask 0 or `&2`), cancels `ready` on `et in {35,66}` (mask 0 or `&4`). |
| `remove_buff` | `RemoveBuff` | `match` | Emits slot-0 CD change when `391111` or `391307` is removed. |
| `_erase` | `erase` | `match` | Removes opposing `bullet` projectiles matching predicate and emits sorted `ExpiredBullets`. |
| `_hit` | `HandleFlight` (`onHit`) | `diff` | On `391211` hit, Go calls `SetMotion(..., dir=0, ...)` which emits an extra `MoveEvent` (`Direction:0, Kind:3`) before the `Direction:8, Kind:3` `MoveEvent`. |
| `_flight` | `HandleFlight` | `match` | Uses `piercingStep` with `pierce=(391411)`, radii `96`/`48`/`36`, and removes stopped `391211` rope when `dash` did not attach. (`BlownBullets[prevBlown:]` should guard slice bounds). |
| `_event` (`dare_dodge`, `dare_arrive`, `dare_space`) | `DodgeProjectile` / `HandleFlight` / `Cast` callbacks | `diff` | `dare_space` loop omits `!tgt.IsAreaTargetable(ar, dueMS)` (`enemies(self, area=True)`), wrongly hitting stealthed (`358902`), stasis, and untargetable enemies. |
| `cast` | `Cast` | `diff` | `slot == 2` guard omits `self.DraculaRitualActive` (already caught by `SkillSealed`, but inconsistent with Python and `Blocked("skill:2")`). |

---

## Go-vs-Python Findings

### High
1. **Space (`391301`) `dare_space` AoE ignores `IsAreaTargetable` (`daredevil.go:679`)**:
   - Python calls `enemies(self, area=True)` (`melee_common.py:79-86`), which enforces `target.is_area_targetable()` (excluding stealthed `358902` without true sight, stasis, and untargetable actors).
   - Go only checked `!tgt.Alive || tgt.Camp == cur.Camp || dist > 192`, hitting stealthed and untargetable enemies. Existing `daredevil_parity_test.go:90-108` also asserted the buggy behavior.
2. **`OnSpawn` resets charge counts and recharge deadlines on respawn (`daredevil.go:145-148`)**:
   - Python only initializes `e_count`/`space_count`/`r_count` and `*_next_charge` in `__init__`; `on_spawn` preserves them across death/respawn. Go wiped `counts` back to `{2, 3, 2}` and cleared `nextCharges` on every `OnSpawn`.
3. **`DeferHit` drops `BrokenShieldIDs` (`daredevil.go:245-253`)**:
   - Python `replace(hit, ...)` preserves `broken_shield_ids`. Go omitted `BrokenShieldIDs: res.BrokenShieldIDs`, so breaking a shield while Daredevil's ledger (`391113`) was active skipped `RemoveBuffByTemplate` and `OnShieldBreak`. Also `CreditOverrideID` generation was not looked up from `a.Actor`.

### Medium
4. **`SpeedOverride` / `Speed` diverges from Python `_speed` (`daredevil.go:178-192`)**:
   - `SpeedOverride` omitted `self.Blocked(a, "move", nowMS)`, leaving non-zero speed when stunned (`30`), charmed (`62`), dead, or in `ForcedUntil`.
   - `Speed` had `if baseSpeed == 0 { return 0 }`, wrongly suppressing the missing-HP bonus when slowed by -100% without a move block. Also converted `missingBonus` to `float64` prior to `iSpeed` multiplication instead of multiplying in `apd.Decimal` first.
5. **E hook (`391211`) pull dash emits duplicate `MoveEvent` (`daredevil.go:452, 477-484`)**:
   - `SetMotion(..., dir=0, kind=3, ...)` emits an extra `MoveEvent` with `start` and `Direction=0` before `daredevil.go:477` emits the `dest` `MoveEvent` with `Direction=8`. Python emits only the `dest` `MoveEvent` (plus `sync_speed` resume if speed becomes 0).
6. **`DodgeProjectile` omits `a.CurrentFlight == nil` check and `refund` omits `syncChargeSlots` (`daredevil.go:264, 271`)**:
   - Python requires `arena.current_flight` to be set.
   - `refund` updated `t.nextCharges` without syncing `self.Cooldowns` charge `NextCharge`.

### Low
7. **Ledger settlement omits `cur.DeathFloor` (`daredevil.go:538-544`)**:
   - Python computes `floor = min(self.hp, max(D(self.info.get('death_floor', 0)), D(1) if self.has_buff(359301, now) else D(0)))`.
8. **`Cast` (`slot == 2`) and `Blocked("skill:2")` omit `DraculaRitualActive` / `CaoCaoHostage` (`daredevil.go:295-297, 578-580`)**.
9. **`syncChargeSlots` iterates Go map `daredevilSlots` (`daredevil.go:76`)**, causing non-deterministic insertion order into `self.Cooldowns` (`OrderedMap`).
10. **`HandleFlight` slices `su.BlownBullets[prevBlown:]` without clamping `prevBlown <= len(su.BlownBullets)` (`daredevil.go:494`)**.

---

## Fixes Applied

1. **Space (`391301`) `IsAreaTargetable` filter (`daredevil.go`)**: Added `!tgt.IsAreaTargetable(ar, dueMS)` in the `dare_space` AoE loop (`enemies(self, area=True)` parity) and updated `daredevil_parity_test.go` to verify stealthed (`358902`) enemies are skipped while visible enemies are hit even while Daredevil is stunned.
2. **Preserve charges & recharge timers across respawn (`daredevil.go`)**: Removed `t.counts` and `t.nextCharges` reset from `OnSpawn`, keeping initialization in `NewDaredevilBehavior` and preserving charge state across death/respawn (`on_spawn` parity).
3. **`DeferHit` `BrokenShieldIDs` & `CreditOverrideID` (`daredevil.go`)**: Preserved `BrokenShieldIDs: res.BrokenShieldIDs`, cloned `self.HP` for `HPAfter`, and resolved `CreditOverrideID` actor generation from `a.Actor`.
4. **`SpeedOverride` & `Speed` parity (`daredevil.go`)**: Added `self.Blocked(a, "move", nowMS)` to `SpeedOverride`; removed `if baseSpeed == 0` short-circuit in `Speed`; multiplied `iSpeed * missingBonus` in `apd.Decimal` before `pycompat.Round`.
5. **E hook (`391211`) pull `MoveEvent` (`daredevil.go`)**: Changed `self.SetMotion(a, dStart, dDest, 720, 8, 3, nowMS)` (`dir=8`) to eliminate the duplicate `Direction: 0` `MoveEvent` before the `Direction: 8` `MoveEvent`.
6. **`DodgeProjectile` & `refund` (`daredevil.go`)**: Added `a.CurrentFlight == nil` guard in `DodgeProjectile` and called `t.syncChargeSlots(self)` in `refund`.
7. **Ledger `DeathFloor`, `DraculaRitualActive`, deterministic `syncChargeSlots`, `BlownBullets` slice bounds (`daredevil.go`)**: Included `cur.DeathFloor` in ledger settlement floor, added `DraculaRitualActive` / `CaoCaoHostage` checks in `Cast` (`slot == 2`) / `Blocked("skill:2")`, iterated `[]int{0, 1, 2, 10}` in `syncChargeSlots`, and clamped `prevBlown` when slicing `su.BlownBullets`.
8. **Regression tests (`daredevil_parity_test.go`)**: Updated `TestDaredevilSlot0RejectLedgerSpaceStealthAndChargeCDR` and added `TestDaredevilLedgerShieldBreakHealAndDeathFloor`, `TestDaredevilRespawnPreservesChargesAndTimers`, `TestDaredevilSpeedStunSlowAndECancel`, and `TestDaredevilRadarSenseDodgeAndRefund`. All 5 passed via `go test -v -run TestDaredevil ./internal/domain/tanks`.

---

## Shared-File Issues (Deferred to Phase 3)

1. **`borrowed_e_rules.go` / `kakashi.go` (`dare_cost` custom override)**:
   - `borrowedDonorRules[10000115]` declares `CustomOverrides: []string{"_cast_cost:dare_cost"}`, where Python `dare_cost` replaces `_cast_cost` to deduct 15% current HP without creating Daredevil's 1s ledger (`391113`) or empowered basic (`391111`). Currently `kakashi.go` has no `dare_cost` runtime hook if Daredevil's E is cast via Kakashi.
2. **`arena/actor.go:1650` (`357402` stasis interrupt `stun` parameter)**:
   - Python `tank_actions.py:682-685` passes `stun=True` only for `effect == 30 and tank_id == 10000115`, whereas `357402` calls `interrupt(now)` (`stun=False`). Go passes `"cc"` for both `30` and `357402`, though Daredevil's `Interrupt` checks `self.InStasis(nowMS)` on `"cc"` so `357402` still clears `t.ready` identically.

---

## Known Python Bugs (ADR-0005)

1. **Duplicate/stale `cast` when `391111` and `391307` overlap**:
   - When both `391111` (empowered basic, `iFlyRange=480`) and `391307` (Space spread, `391311`, `iFlyRange=336`) are active, Python chooses `template = 391111` (firing 3 spread bullets at `480` range instead of `336`), ported faithfully in Go.
2. **Skill damage transfer (`resolved_damage`) bypasses 25% ledger damage reduction**:
   - `defer_hit` scales incoming ledger damage by `1` instead of `0.75` when `transferred=True`, ported faithfully in Go.

---

## Skill Description vs Python Discrepancies

1. **Passive Radar Sense (`391401` passive) — "减少其所有技能冷却5%" vs `_refund`**:
   - XML description states dodging reduces *all* skill cooldowns by 5%. Python implements an internal `250ms` ICD (`passive_ready_at`, matching buff `391102` `iCoolTime=250`, unmentioned in skill text) and `_refund` only reduces active charge recharge timers (`e_next_charge`, `space_next_charge`, `r_next_charge`) by `round(base_charge_duration * 0.05)` (`400ms` for E/Space, `300ms` for R), without reducing the between-cast gap cooldowns (`4s`/`5s`/`3s`) or slot 0 fire interval.
2. **Passive Missing-HP Scaling (`391103`–`391105`)**:
   - Buff XML rows `391103`–`391105` list `fEffectValA=0.25, fFixParam=0.75`, whereas `391401` XML description specifies linear scaling up to `+100%` move speed, attack speed, and basic lifesteal as HP drops. Python skips `391103`–`391105` in `attr_bonus`/`_speed` and computes `missing_bonus() = max(0, 1 - hp / max_hp)` linearly.
3. **Space (`391301`) Buff Text (`391306` / `391307`) vs Skill Text**:
   - `391306` buff text mentions `+50%` attack speed and `+50%` lifesteal, and `391307` buff text mentions `+25%` move/attack speed, whereas `391301` skill text states `+50%` attack speed and `+25%` basic lifesteal. Python matches the `391301` skill text (`391305` gives `+50%` AS; `_hit` adds `+0.25` lifesteal for `391306`).
4. **E (`391201`) Self-Root Text vs Duration**:
   - `391201` buff `szBuffDesc` says `0.4秒`, while XML `iPersistTime` is `250` ms (used by Python).
5. **R (`391401`) Empowered Basic Slow Text Typo**:
   - `391401` XML description has a typo `0.5%秒` for slow duration (`391122` XML `iPersistTime=500` ms, used by Python).
