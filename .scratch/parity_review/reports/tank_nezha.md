# Parity Review: tank_nezha

## Function map

| Python (`server/domain/actions/nezha_actions.py`) | Go (`server-go/internal/domain/tanks/nezha.go`) | Status |
|---|---|---|
| `NezhaActions.__init__` / `on_spawn` | `NewNezhaBehavior` / `OnSpawn` | Parity fixed (registered deadlines & synced cooldown slots in `OnSpawn`) |
| `NezhaActions._skill` / `_cooldown` | `skill` / `CooldownPacket` / `emitCD` | Parity fixed (added `CooldownPacket`, `HandlesSlot0Cast`, `IsReady`, `ActiveCaster` guard) |
| `NezhaActions.attr_bonus` / `combat_stat` | `AttrBonus` / `StatLoanDelta` | Verified match |
| `NezhaActions.damage` / `on_damage` / `on_control` | `DamageBonus` / `OnDamage` / `OnControl` | Verified match |
| `NezhaActions._end_form` / `_end_follow` / `interrupt` | `endForm` / `endFollow` / `Interrupt` | Parity fixed (`self.SkillCooldown(a, 30000, 2)`) |
| `NezhaActions._root` / `_bullet_hit` / `_flight` | `root` / `bulletHit` / `HandleFlight` | Parity fixed (`ActorsInOrder` stealth AoE on `nezha_spread`, `self.SkillCooldown(a, 1500, 1)`) |
| `NezhaActions._event` / `cast` | `Cast` | Parity fixed (`self.SkillCooldown` for slots 1, 2, 10; `ActorsInOrder` stealth AoE on `nezha_land`) |

## Cross-package callers/callees audit
- `TankActor.Cast` in `server-go/internal/domain/arena/actor.go`: uses `HandlesSlot0Cast()`, `CooldownPacket(...)`, `IsReady()`, and `ActiveCaster` to emit cooldown updates cleanly without duplicates.
- `arena.Arena.ActorsInOrder()` used for `nezha_spread` and `nezha_land` AoE to match Python `enemies(self, area=True)` (includes stealthed enemies).

## Findings
1. Missing `HandlesSlot0Cast`, `IsReady`, `CooldownPacket`, and `ActiveCaster` guard on `emitCD`.
2. `Init` was not called by `arena`; moved deadline registration and `t.arena`/`t.self` initialization into `OnSpawn` alongside `Cooldowns` slot initialization.
3. `skillCooldown(a, ...)` bypassed crystal CDR (`self.SkillCooldown(a, ..., slot)`).
4. `areaEnemyTargets` filtered out stealthed enemies in `nezha_spread` and `nezha_land`, whereas Python `enemies(self, area=True)` includes them.

## Tests added / run
- Added `server-go/internal/domain/tanks/nezha_parity_test.go` (`TestNezhaParityCooldownAndStealthAoE`).
- Executed `go test -race -count=1 -run "Test(Nezha|NightWing|GoldenDiffAll81M6Tanks)" ./internal/domain/tanks/...`.
