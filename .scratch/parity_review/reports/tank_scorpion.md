# Parity Review: tank_scorpion

## Function map

| Python (`server/domain/actions/scorpion_actions.py`) | Go (`server-go/internal/domain/tanks/scorpion.go`) | Status |
|---|---|---|
| `ScorpionActions.__init__` / `_cooldown` / `on_spawn` | `newScorpionBehavior` / `CooldownPacket` / `emitCD` / `OnSpawn` | Parity fixed (added `HandlesSlot0Cast`, `syncSpaceCharge`, `ActiveCaster` guard) |
| `ScorpionActions.remove_buff` / `update` / `interrupt` / `on_target_death` | `RemoveBuff` / `Update` / `Interrupt` / `OnTargetDeath` | Parity fixed (`self.SkillCooldown(a, 15000, -1)` + `syncSpaceCharge`) |
| `ScorpionActions._poison` / `_flight` / `_explode` / `_event` | `applyPoison` / `HandleFlight` / `stepSpray` | Verified match |
| `ScorpionActions.cast` | `Cast` | Parity fixed (`self.SkillCooldown` for cast & `-1` Space charge regen, `syncSpaceCharge`) |

## Cross-package callers/callees audit
- `TankActor.Cast` and `TankActor.SkillCooldown` in `server-go/internal/domain/arena/actor.go`: `slot=-1` for Space charge regen applies crystal CDR while `slot=2` inter-cast cooldown respects `Charges != nil` via `syncSpaceCharge`.

## Findings
1. Missing `HandlesSlot0Cast`, `syncSpaceCharge`, `Cooldowns` initialization in `OnSpawn`, and `ActiveCaster` guard on `emitCD`.
2. `skillCooldown(a, ...)` bypassed crystal CDR on skill casts (`slot`) and Space charge regen (`slot=-1`).

## Tests added / run
- Added `server-go/internal/domain/tanks/scorpion_parity_test.go` (`TestScorpionParityChargesAndCrystalCDR`).
- Executed `go test -race -count=1 -run "Test(Sasuke|Scorpion|GoldenDiffAll81M6Tanks)" ./internal/domain/tanks/...`.
