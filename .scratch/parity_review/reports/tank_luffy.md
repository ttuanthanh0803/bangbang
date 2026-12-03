# Parity Review: `tank_luffy` (TankID 10000046)

- **Python oracle**: [luffy_actions.py](file:///opt/project/BangBang_Offline/server/domain/actions/luffy_actions.py)
- **Go implementation**: [luffy.go](file:///opt/project/BangBang_Offline/server-go/internal/domain/tanks/luffy.go)
- **Parity tests**: [luffy_parity_test.go](file:///opt/project/BangBang_Offline/server-go/internal/domain/tanks/luffy_parity_test.go)

## Function map

| Python (`luffy_actions.py`) | Go (`luffy.go`) | Notes |
| --- | --- | --- |
| `on_spawn` / `_cooldown` | `OnSpawn` / `CooldownPacket` / `syncCooldownSlots` | Registers `passiveReadyAt`, deletes slot 10, syncs 0/1/2 |
| `commit_hp` / `_speed` / `interrupt` | `OnBeforeCommitHP` / `SpeedOverride` / `Interrupt` / `IsReady` | `<40%` HP rescue & 5-punch channel |
| `_push` / `luffy_push` | `pushTarget` / `stepPush` | One collision per pair + wall slam 5% MaxHP |
| `cast` | `HandlesSlot0Cast` / `Cast` | Slots `0`, `1` (strip push), `2` (5 punches) + CDR |

## Cross-package callers/callees audit

- Checked `arena.Arena.AddActor` (`OnSpawn` vs dead `Init` for deadline registration).
- Checked `arena.TankActor.executeCast` (`HandlesSlot0Cast` & `ActiveCaster` guard).
- Checked `arena.TankActor.IsChannelingOrReady` (`IsReady() bool`).
- Checked `arena.Arena.CooldownPacket` (`CooldownPacket` + `Cooldowns.Get(slot)`).

## Findings

1. **Dead `Init` method**:
   - Moved `a.RegisterDeadline(&t.passiveReadyAt)` from unused `Init` into `OnSpawn`.
2. **Missing `HandlesSlot0Cast`, `IsReady`, `CooldownPacket`, and `Cooldowns` map sync**:
   - Added `HandlesSlot0Cast() bool`, `IsReady() bool`, `CooldownPacket`, and `syncCooldownSlots(self)` in `OnSpawn`.
3. **Crystal CDR & duplicate cooldown packet guard**:
   - Replaced `skillCooldown(a, baseCD)` with `self.SkillCooldown(a, baseCD, slot)` in `Cast`.
   - Guarded `t.emitCD(a, self, slot)` in `Cast` with `if a.ActiveCaster != self`.

## Tests added / run

- Added [luffy_parity_test.go](file:///opt/project/BangBang_Offline/server-go/internal/domain/tanks/luffy_parity_test.go) (`TestLuffyBehaviorCapabilitiesAndCrystalCDR`).
- Ran `gofmt -w internal/domain/tanks/lubu*.go internal/domain/tanks/luffy*.go && go test -race -count=1 -run "Test(LuBu|Luffy|GoldenDiffAll81M6Tanks)" ./internal/domain/tanks/...` -> PASS.
