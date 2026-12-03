# Parity Review: `tank_gundam` (TankID 10000019)

- **Python oracle**: [gundam_actions.py](file:///opt/project/BangBang_Offline/server/domain/actions/gundam_actions.py)
- **Go implementation**: [gundam.go](file:///opt/project/BangBang_Offline/server-go/internal/domain/tanks/gundam.go)
- **Parity tests**: [gundam_parity_test.go](file:///opt/project/BangBang_Offline/server-go/internal/domain/tanks/gundam_parity_test.go)

## Function map

| Python (`gundam_actions.py`) | Go (`gundam.go`) | Notes |
| --- | --- | --- |
| `__init__` | `newGundamBehavior` / `OnSpawn` | Registers `comboUntil` & `syncCooldownSlots` |
| `blocked` / `on_death` / `update` / `interrupt` | `Blocked` / `OnDeath` / `Update` / `Interrupt` / `IsReady` | Ready windup & break CDR |
| `on_bullet_hit` | `OnBulletHit` | 3-hit mark combo & 25% extra missile |
| `_event` (`missile`, `laser`) | `Cast` queued closures | `ActorsInOrder()` strip laser |
| `cast` | `HandlesSlot0Cast` / `Cast` | Slots `0`, `1`, `2`, `10` + CDR |
| `_cooldown` | `CooldownPacket` | Cooldown sync packet |

## Cross-package callers/callees audit

- Checked `arena.TankActor.executeCast` (`HandlesSlot0Cast` & `ActiveCaster` guard).
- Checked `arena.TankActor.IsChannelingOrReady` (`IsReady() bool`).
- Checked `arena.Arena.CooldownPacket` (`CooldownPacket` + `Cooldowns.Get(slot)`).
- Checked `arena.TankActor.SkillCooldown(a, baseCD, slot)`.

## Findings

1. **Missing `HandlesSlot0Cast`, `IsReady`, `CooldownPacket`, and `Cooldowns` map sync**:
   - Added `HandlesSlot0Cast() bool`, `IsReady() bool`, `CooldownPacket`, and `syncCooldownSlots(self)` in `OnSpawn`.
2. **Crystal CDR & duplicate cooldown packet guard**:
   - Replaced `skillCooldown(a, ...)` with `self.SkillCooldown(a, baseCD, slot)` in `Interrupt` and `Cast`.
   - Guarded `emitCooldownSlot(...)` in `Cast` with `if a.ActiveCaster != self`.

## Tests added / run

- Added [gundam_parity_test.go](file:///opt/project/BangBang_Offline/server-go/internal/domain/tanks/gundam_parity_test.go) (`TestGundamBehaviorCapabilitiesAndCrystalCDR`).
- Ran `gofmt -w internal/domain/tanks/gundam*.go internal/domain/tanks/hades*.go && go test -race -count=1 -run "Test.*Gundam|Test.*Hades|TestGoldenDiffAll81M6Tanks" ./internal/domain/tanks/...` -> PASS.
