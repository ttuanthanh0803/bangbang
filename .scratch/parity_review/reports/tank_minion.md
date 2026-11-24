# Parity Review Report: `tank_minion` (`10000060`)

- **Tank ID**: `10000060` (`Minion`)
- **Python Oracle**: `server/domain/actions/minion_actions.py` (`MinionActions`, `MinionTurret`)
- **Go Implementation**: `server-go/internal/domain/tanks/minion.go` (`MinionBehavior`, `minionTurretBehavior`)
- **Recommended Status**: `verified`

## Findings

1. **[HIGH - Fixed] `minionTurretBehavior.DamageBonus` returned `factor - 1` (`0` at 0 stacks) instead of `factor`** (`server-go/internal/domain/tanks/minion.go:426-448` -> fixed):
   - `actor.go:1744,2109` passes `Behavior.DamageBonus(...)` into `combatmath.DamageInput.SourceConditionMultiplier` (a multiplier defaulting to `1` when `nil`, NOT an additive bonus).
   - Returning `decSub(a.DecCtx, factor, 1)` caused `0` damage at 0 stacks (and `0.025x` at 1 stack), breaking `TestGoldenDiffAll81M6Tanks/10000060_MinionActions` (`got=2589.869/2816 want=2476.804/2816`).
   - Fixed to return `factor` directly.

2. **[HIGH - Fixed] `MinionBehavior.DamageBonus` returned `"0.25"` instead of `"1.25"`** (`server-go/internal/domain/tanks/minion.go:140-145` -> fixed):
   - Python `MinionActions.damage` multiplies `raw *= D('1.25')` on basic attacks when the target has buff `335311` sourced by Minion.
   - Because `DamageBonus` feeds `SourceConditionMultiplier`, returning `"0.25"` reduced basic attack damage to 25% instead of 125%.
   - Fixed to return `pycompat.MustDecimal("1.25")`.

3. **[MEDIUM - Fixed] `Update` and Space windup callback called `t.BaseBehavior.Blocked` (always `false`) instead of base actor `Blocked`** (`server-go/internal/domain/tanks/minion.go:124,296` -> fixed):
   - Python checks `super().blocked('attack', now)` (which checks stun/charm/stasis/alive without `bool(self.ready)`).
   - `t.BaseBehavior.Blocked` is an empty stub returning `false`, so stun/charm/stasis failed to interrupt Minion's 600ms Space (`335401`) windup.
   - Added `baseBlocked` (temporarily clearing `t.ready` around `self.Blocked(a, action, nowMS)`) and wired it in both `Update` and the 600ms laser callback.

4. **[MEDIUM - Fixed] Missing `MinionBehavior.CooldownPacket` override** (`server-go/internal/domain/tanks/minion.go` -> fixed):
   - Without `CooldownPacket`, callers such as `actor.go:258` (`t.CooldownPacket`), `actor.go:2782` (rejected cast CD resync), `packets.go:1235` (`TeamSpaceCooldowns`), and `kakashi.go:112` (borrowed E) fell back to `t.Cooldowns.Get(slot)` with `count=-1, next=0` instead of `eCount` and `eNextCharge.AtMS` on slot 1.
   - Implemented `MinionBehavior.CooldownPacket` returning `minionSlots[slot]` with `eCount`/`eNextCharge.AtMS` for slot 1.

5. **[LOW - Fixed] `turretMarks` expired entries were not pruned in `Update`** (`server-go/internal/domain/tanks/minion.go:123` -> fixed):
   - Added `mk.endMS <= nowMS` pruning in `Update` to match Python `MinionActions.update`.

## Function map

| Python (`minion_actions.py`) | Go (`minion.go`) | Status | Notes |
|---|---|---|---|
| `SLOTS` | `minionSlots` | `match` | `{0: 335100, 1: 335201, 2: 335301, 10: 335401}` |
| `MinionActions.__init__` | `NewMinionBehavior` / `Init` | `match` | `eCount=2`, `eNextCharge` registered for `ShiftAll` |
| `MinionActions._cooldown` | `emitCD` / `CooldownPacket` | `match` | Slot 1 includes `eCount` and `eNextCharge.AtMS` |
| `MinionActions._resource` | `resource` | `match` | Suppressed in stasis; clamped `[0, 100]`; emits `SceneUpdate.MP` on change |
| `MinionActions.on_spawn` | `OnSpawn` | `match` | `MP=100`, `ready=nil`, emits MP + slot 1 CD, queues 1s energy tick |
| `MinionActions.blocked` | `Blocked` | `match` | `t.ready != nil \|\| t.BaseBehavior.Blocked(...)` |
| `MinionActions._speed` | `SpeedOverride` | `match` | Returns `(0, true)` when `t.ready != nil` |
| `MinionActions.interrupt` | `Interrupt` | `match` | Clears `ready`, sets slot 10 CD to `now+3000`, emits `S1583`, `SyncSpeed` |
| `MinionActions.update` | `Update` | `match` | Prunes `turretMarks`, interrupts Space if `baseBlocked \|\| SkillSealed(10)`, refills `eCount` |
| `MinionActions.damage` | `DamageBonus` | `match` | Returns `1.25` on basic attack if target has `335311` from self |
| `MinionActions.drop_component` | `dropComponent` | `match` | Adds object `335101`, registers `item.end` deadline (`+5000`), queues 100ms pickup |
| `MinionActions._pickup` | `stepPickup` | `match` | `<=72px`: `+10 MP`, `-4000ms` CDs, `335103` shield (`1.0*iAttack`), 4x `0.1*iAttack` decay |
| `MinionActions._device_area` | `deviceArea` | `match` | `d<=240`: `335311,335312`; `240<=d<=264`: `335313,335314`; self `d<=264`: `335315` |
| `MinionActions._event` (`minion_energy`, `minion_laser`, `minion_pickup`, `minion_shield`, `minion_device_start`, `minion_device_tick`) | `stepEnergy`, `Cast` closures, `stepPickup`, `decayShield`, `stepDevice` | `match` | All timers, generation checks, `3.98x` / `1.99x` damage, `335402` freeze |
| `MinionActions.cast` | `Cast` | `match` | Guard order, range/wall/water checks, `PrepareDisplacement` for slot 10, `SpawnSummon` for slot 1 |
| `MinionTurret.snapshot` | `a.SpawnSummon` + `turret` fields | `match` | `20006`, `0.6 * MaxHP`, `iSpeed=0`, `iFireInterv=1000`, `nFireRange=480` |
| `MinionTurret.on_spawn` | `minionTurretBehavior.OnSpawn` | `match` | Clears CDs, `passiveReadyAt=+1000`, buff `335221`, queues `stepTick(1, +1000)` |
| `MinionTurret.commit_hp` | `minionTurretBehavior.OnDeath` | `match` | Appends `Removed`, drops component `335101` once |
| `MinionTurret.damage` | `minionTurretBehavior.DamageBonus` + `OnBulletHit` | `match` | `(1 + 0.025*stacks) * (1.25 if 335312)` multiplier; `OnBulletHit` stacks `335212` up to 40 |
| `MinionTurret.taunt_attack` & `_event` | `minionTurretBehavior.stepTick` | `match` | 5% MaxHP self-decay (lethal at tick 20), 480px visible LOS target, `335211` `0.5*iAttack` |

## Cross-package callers/callees audit

- **`server-go/internal/domain/arena/actor.go`**:
  - `TankActor.Damage` (`actor.go:1744,2109`): Calls `t.Behavior.DamageBonus` as `SourceConditionMultiplier`. Confirmed both `MinionBehavior` (`1.25`) and `minionTurretBehavior` (`factor`) now return multipliers rather than additive deltas.
  - `TankActor.CooldownPacket` (`actor.go:258`) and `HandleInput` reject resync (`actor.go:2782`): Calls `t.Behavior.CooldownPacket`. Now implemented on `MinionBehavior`.
  - `TankActor.Blocked` (`actor.go:830`): Calls `t.Behavior.Blocked`. Verified `MinionBehavior.baseBlocked` avoids recursion while checking base actor stun/charm/stasis.
  - `HandleInput` (`C503`) rejection: Returns `false` from `Cast` before any state mutation, preserving stealth (`358902`).
- **`server/domain/battle/borrowed_e.py` & `server-go/internal/domain/tanks/kakashi.go`**:
  - Minion (`10000060`) is in `MEMORY = {10000060: ('turret_marks',)}`. `kakashi.go:112` calls `donor.CooldownPacket`, which now works for slot 1.
- **`server/domain/actions/timegoddess_actions.py:250`**:
  - Time Goddess skips `_resource(100)` for `10000060` (Minion components/energy).
- **`server/domain/bots/bot_ai14.py` & `bot_teamwork.py`**:
  - Bot AI references `10000060`; no special production hook missing in `MinionBehavior`.

## Known Python Bugs Ported Faithfully

- `deviceArea` / `_device_area`: `d <= 240` applies `335311, 335312` and `240 <= d <= 264` applies `335313, 335314` (at exact `d == 240`, both sets apply). Ported faithfully and verified in `TestMinionDeviceAreaDamageBuffsAndBasicBonus`.
- `MinionTurret` `iHp` override is `self.max_hp * D('.6')` (60% of Minion's MaxHP, vs tooltip text). Ported faithfully.

## Python-Oracle Verification

- **XML Templates (`data/xmlpack/SkillTemplate_table.xml`, `BuffTemplate_table.xml`)**:
  - Skills: `335100` (480 range), `335201` (480 range, 30 MP, 6000ms charge CD, 1000ms cast CD), `335301` (600 range, 25000ms CD, 264 select range), `335401` (600 range, 8000ms CD, 3000ms break CD, 600ms ready time).
  - Buffs: `335103` (5000ms shield, 1000ms decay tick), `335212` (1500ms, max 40 stacks, +2.5%/stack), `335221` (-1 persist, -0.05/s), `335311`/`335312` (500ms, +25%), `335313`/`335314` (3000ms, -75% move/atk speed), `335315` (500ms, 25% dmg reduction), `335402` (1250ms freeze/stun type 30).
- **Golden Diff Oracle**: `TestGoldenDiffAll81M6Tanks/10000060_MinionActions` (81/81 tick comparison against Python oracle trace).

## Tests added / run

- Added `server-go/internal/domain/tanks/minion_parity_test.go`:
  - `TestMinionSpawnCooldownPacketAndStealthReject`
  - `TestMinionDeviceAreaDamageBuffsAndBasicBonus`
  - `TestMinionTurretSummonMarksDeathAndComponentPickup`
  - `TestMinionSpaceLaserInterruptAndShiftAll`
- Executed `gofmt -w`, `go build ./...`, and `go test -race -v -run "TestMinion|TestGoldenDiffAll81M6Tanks/10000060_MinionActions"`.
