# Parity Review: tank_noel

## Function map

| Python (`server/domain/actions/noel_actions.py`) | Go (`server-go/internal/domain/tanks/noel.go`) | Status |
|---|---|---|
| `NoelActions.__init__` / `on_spawn` | `newNoelBehavior` / `OnSpawn` | Parity fixed (synced cooldown slots & E/R charge slots in `OnSpawn`) |
| `NoelActions._cooldown` | `CooldownPacket` / `emitCD` / `syncCharges` | Parity fixed (added `HandlesSlot0Cast`, `IsReady`, `syncCharges`, `ActiveCaster` guard) |
| `NoelActions.blocked` / `_speed` / `interrupt` / `on_control` | `Blocked` / `Speed` / `Interrupt` / `OnControl` | Verified match (`Speed` is called by `TankActor.Speed`) |
| `NoelActions.update` | `Update` | Parity fixed (`self.SkillCooldown(a, 6000, -1)` + `syncCharges`) |
| `NoelActions._gift` / `_gift_reward` | `dropGift` / `applyGiftReward` | Parity fixed (`syncCharges` after gift CDR) |
| `NoelActions._flight` / `_event` | `HandleFlight` / `spawnBox` | Verified match |
| `NoelActions.cast` | `Cast` | Parity fixed (return `false` on rejected casts, `self.SkillCooldown` for cast & `-1` charge regen, `syncCharges`) |
| `NoelBox` | `NoelBoxBehavior` | Verified match |

## Cross-package callers/callees audit
- `TankActor.Cast` in `server-go/internal/domain/arena/actor.go`: uses `HandlesSlot0Cast()`, `IsReady()`, `CooldownPacket(...)`, and `ActiveCaster`. Returning `false` on rejected casts prevents spurious cooldown emissions.

## Findings
1. `NoelBehavior.Cast` returned `true` on rejected casts (`Blocked`, `SkillSealed`, `CooldownEnd`, `start == dest`, `eCount == 0`, `rCount == 0`), causing `TankActor.Cast` to treat rejected casts as valid.
2. Missing `HandlesSlot0Cast`, `IsReady`, `syncCharges`, and `ActiveCaster` guard on `emitCD`.
3. `skillCooldown(a, ...)` bypassed crystal CDR on skill casts (`req.Slot`) and E/R charge regen (`slot=-1`).

## Tests added / run
- Added `server-go/internal/domain/tanks/noel_parity_test.go` (`TestNoelParityChargesAndCrystalCDR`).
- Executed `go test -race -count=1 -run "Test(Noel|Optimus|GoldenDiffAll81M6Tanks)" ./internal/domain/tanks/...`.
