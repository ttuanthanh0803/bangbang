# Parity Review: `tank_hulu` (TankID 10000037)

- **Python oracle**: [hulu_actions.py](file:///opt/project/BangBang_Offline/server/domain/actions/hulu_actions.py)
- **Go implementation**: [hulu.go](file:///opt/project/BangBang_Offline/server-go/internal/domain/tanks/hulu.go)
- **Parity tests**: [hulu_parity_test.go](file:///opt/project/BangBang_Offline/server-go/internal/domain/tanks/hulu_parity_test.go)

## Function map

| Python (`hulu_actions.py`) | Go (`hulu.go`) | Notes |
| --- | --- | --- |
| `on_spawn` / `_cooldown` | `OnSpawn` / `CooldownPacket` / `syncCooldownSlots` | Buff `311101`, passive heal, slot sync |
| `cast` | `HandlesSlot0Cast` / `Cast` | Slots `0`, `1` (shield convert), `2` (area), `10` (NPC 20017) |
| `_area` / `hulu_area` | `applyArea` / `queueArea` | Ally heal & buffs `311312`/`311313` |
| `HuluTurret` | `huluTurretBehavior` | Reveal `480px`, decay `2%`, taunt attack `360px` |

## Cross-package callers/callees audit

- Checked `arena.TankActor.executeCast` (`HandlesSlot0Cast` & `ActiveCaster` guard).
- Checked `arena.Arena.CooldownPacket` (`CooldownPacket` + `Cooldowns.Get(slot)`).
- Checked `arena.Arena.SpawnSummon` for NPC `20017` turret lifecycle.

## Findings

1. **Missing `HandlesSlot0Cast` and `Cooldowns` map sync**:
   - Added `HandlesSlot0Cast() bool` and `syncCooldownSlots(self)` in `OnSpawn`.
2. **Duplicate cooldown packet guard**:
   - Replaced `startSlotCooldown(...)` in `Cast` with `self.SetCooldown(...)` and guarded `emitCooldownSlot` with `if a.ActiveCaster != self`.

## Tests added / run

- Added [hulu_parity_test.go](file:///opt/project/BangBang_Offline/server-go/internal/domain/tanks/hulu_parity_test.go) (`TestHuluBehaviorCapabilitiesAndCrystalCDR`).
- Ran `gofmt -w internal/domain/tanks/hulu*.go internal/domain/tanks/ichigo*.go && go test -race -count=1 -run "Test.*Hulu|Test.*Ichigo|TestGoldenDiffAll81M6Tanks" ./internal/domain/tanks/...` -> PASS.
