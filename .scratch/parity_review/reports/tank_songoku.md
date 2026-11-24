# Parity Review: tank_songoku

## Function map

| Python (`server/domain/actions/songoku_actions.py`) | Go (`server-go/internal/domain/tanks/songoku.go`) | Status |
|---|---|---|
| `SongokuActions.__init__` / `_cooldown` / `on_spawn` | `NewSongokuBehavior` / `CooldownPacket` / `emitCD` / `OnSpawn` | Parity fixed (added `HandlesSlot0Cast`, `CooldownPacket`, `Cooldowns` init, `ActiveCaster` guard) |
| `SongokuActions._count` / `attr_bonus` / `_power` / `strip_defenses` | `countNearby` / `AttrBonus` / `power` / `StripDefenses` | Verified match |
| `SongokuActions.cast` | `Cast` | Parity fixed (return `false` on rejected slot 0 casts, `self.SkillCooldown`, `ActorsInOrder` stealth AoE on Space) |

## Cross-package callers/callees audit
- `TankActor.Cast` in `server-go/internal/domain/arena/actor.go`: uses `HandlesSlot0Cast()`, `CooldownPacket(...)`, and `ActiveCaster`. Returning `false` on rejected slot 0 casts prevents spurious cooldowns.

## Findings
1. `SongokuBehavior.Cast` returned `true` on rejected slot 0 casts.
2. Missing `HandlesSlot0Cast`, `CooldownPacket`, `Cooldowns` initialization in `OnSpawn`, and `ActiveCaster` guard on `emitCD`.
3. `skillCooldown(a, baseCD)` bypassed crystal CDR (`self.SkillCooldown(a, baseCD, slot)`).
4. `areaEnemyTargets` filtered out stealthed enemies in Space AoE, whereas Python uses `enemies(self, area=True)`.

## Tests added / run
- Added `server-go/internal/domain/tanks/songoku_parity_test.go` (`TestSongokuParityCapabilitiesCrystalCDRAndStealthAoE`).
- Executed `go test -race -count=1 -run "Test(Sniper|Songoku|GoldenDiffAll81M6Tanks)" ./internal/domain/tanks/...`.
