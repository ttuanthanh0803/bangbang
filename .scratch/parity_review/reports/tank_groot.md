# Parity Review: `tank_groot` (TankID 10000002)

- **Python oracle**: [groot_actions.py](file:///opt/project/BangBang_Offline/server/domain/actions/groot_actions.py)
- **Go implementation**: [groot.go](file:///opt/project/BangBang_Offline/server-go/internal/domain/tanks/groot.go)
- **Parity tests**: [groot_parity_test.go](file:///opt/project/BangBang_Offline/server-go/internal/domain/tanks/groot_parity_test.go)

## Function map

| Python (`groot_actions.py`) | Go (`groot.go`) | Notes |
| --- | --- | --- |
| `__init__` / `on_spawn` | `OnSpawn` | Buff `416101`, `passiveReadyAt`, `syncCooldownSlots` |
| `on_damage_received` / `interrupt` | `OnDamageReceived` / `Interrupt` | Passive heal, death cleanup |
| `handle_flight` | `HandleFlight` | E explosion `168px` live `ActorsInOrder()` |
| `cast` | `HandlesSlot0Cast` / `Cast` | Slots `0`, `1`, `2`, `10` + `drain` & `stepFieldTick` |
| `cooldown_packet` | `CooldownPacket` | Cooldown sync packet |

## Cross-package callers/callees audit

- Checked `arena.Arena.AddActor` (behavior `OnSpawn` vs unused `Init` for deadline registration).
- Checked `arena.TankActor.executeCast` (`ActiveCaster` guard & `HandlesSlot0Cast`).
- Checked `arena.Arena.CooldownPacket` (`CooldownPacketProvider` + `Cooldowns.Get(slot)`).
- Checked `arena.Arena.ActorsInOrder()` vs `areaEnemyTargets` for stealth AoE parity.

## Findings

1. **Dead `Init` method**:
   - Moved `t.self`, `t.decCtx`, and `a.RegisterDeadline(&t.passiveReadyAt)` from unused `Init` into `OnSpawn`.
2. **Missing `HandlesSlot0Cast`, `CooldownPacket`, and `Cooldowns` map sync**:
   - Added `HandlesSlot0Cast() bool`, `CooldownPacket`, and `syncCooldownSlots` on `OnSpawn`.
3. **Stealth AoE target filtering**:
   - Python E explosion (`groot_actions.py:131`) and R `drain_tick` (`groot_actions.py:246`) iterate `actors.values()` without `IsAreaTargetable` filtering. Replaced `areaEnemyTargets` with live `ActorsInOrder()` loops.
4. **Crystal CDR & duplicate cooldown packet guard**:
   - Replaced `skillCooldown(...)` / `startSlotCooldown(...)` with `self.SkillCooldown(a, baseCD, slot)`.
   - Guarded `t.emitCD(a, self, slot)` with `if a.ActiveCaster != self`.

## Tests added / run

- Added [groot_parity_test.go](file:///opt/project/BangBang_Offline/server-go/internal/domain/tanks/groot_parity_test.go) (`TestGrootBehaviorCapabilitiesCrystalCDRAndStealthAoE`).
- Ran `gofmt -w internal/domain/tanks/giong*.go internal/domain/tanks/groot*.go && go test -race -count=1 -run "Test.*Giong|Test.*Groot|TestGoldenDiffAll81M6Tanks" ./internal/domain/tanks/...` -> PASS (`7.959s`).
