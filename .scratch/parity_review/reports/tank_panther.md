# Parity Review: tank_panther

## Function map

| Python (`server/domain/actions/panther_actions.py`) | Go (`server-go/internal/domain/tanks/panther.go`) | Status |
|---|---|---|
| `PantherActions.__init__` / `_cooldown` / `on_spawn` | `newPantherBehavior` / `CooldownPacket` / `OnSpawn` | Parity fixed (added `HandlesSlot0Cast`, `CooldownPacket`, `Cooldowns` init in `OnSpawn`) |
| `PantherActions.blocked` / `_speed` / `cc_immune` / `interrupt` | `Blocked` / `Speed` / `CCImmune` / `Interrupt` | Verified match |
| `PantherActions._dash` / `_e_second` / `_r_hit` / `_bombs` | `dashStep` / `eSecond` / `rHit` / `fireBombs` | Verified match |
| `PantherActions._space_final` / `_space_hit` / `on_target_death` | `spaceFinal` / `spaceHit` / `OnTargetDeath` | Verified match |
| `PantherActions._flight` / `handle` / `cast` | `HandleFlight` / `HandleInput` / `Cast` | Parity fixed (return `false` on rejected casts, `self.SkillCooldown`, `ActiveCaster` guard, `RegisterDeadline(&cast.begin, &cast.previous)`) |

## Cross-package callers/callees audit
- `TankActor.Cast` in `server-go/internal/domain/arena/actor.go`: uses `HandlesSlot0Cast()`, `CooldownPacket(...)`, and `ActiveCaster`. Returning `false` on rejected casts prevents spurious cooldown emissions.

## Findings
1. `PantherBehavior.Cast` returned `true` on rejected casts, causing `TankActor.Cast` to treat rejected casts as valid.
2. Missing `HandlesSlot0Cast`, `CooldownPacket`, `Cooldowns` initialization in `OnSpawn`, `ActiveCaster` guard, and `RegisterDeadline` for `cast.begin`/`cast.previous`.
3. `skillCooldown(a, cdBase)` bypassed crystal CDR (`self.SkillCooldown(a, cdBase, req.Slot)`).

## Tests added / run
- Added `server-go/internal/domain/tanks/panther_parity_test.go` (`TestPantherParityCapabilitiesAndCrystalCDR`).
- Executed `go test -race -count=1 -run "Test(Panther|Pea|GoldenDiffAll81M6Tanks)" ./internal/domain/tanks/...`.
