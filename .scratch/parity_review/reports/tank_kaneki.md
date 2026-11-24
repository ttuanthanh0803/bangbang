# Parity Review: `tank_kaneki` (TankID 10000076)

- **Python oracle**: [kaneki_actions.py](file:///opt/project/BangBang_Offline/server/domain/actions/kaneki_actions.py)
- **Go implementation**: [kaneki.go](file:///opt/project/BangBang_Offline/server-go/internal/domain/tanks/kaneki.go)
- **Parity tests**: [kaneki_parity_test.go](file:///opt/project/BangBang_Offline/server-go/internal/domain/tanks/kaneki_parity_test.go)

## Function map

| Python (`kaneki_actions.py`) | Go (`kaneki.go`) | Notes |
| --- | --- | --- |
| `on_spawn` / `_cooldown` | `OnSpawn` / `CooldownPacket` / `syncCooldownSlots` | Registers deadlines, syncs R charges (`Maximum: 2`) |
| `limit_hit` / `_proc` / `update` | `LimitHit` / `proc` / `Update` | 5% MaxHP hit cap & R charge regen |
| `_flight` / `_e_hit` / `kaneki_regen` | `HandleFlight` / `queueRegen` | E hit missing-HP dmg + 1500ms CDR |
| `cast` | `HandlesSlot0Cast` / `Cast` | Slots `0`, `1` (15% HP cost), `2` (in stun), `10` (2-charge) |

## Cross-package callers/callees audit

- Checked `arena.TankActor.executeCast` (`HandlesSlot0Cast` & `ActiveCaster` guard).
- Checked `arena.Arena.CooldownPacket` (`CooldownPacket` + `Cooldowns.Get(10)` charges).
- Checked `arena.TankActor.SkillCooldown` (charge-skill slot `10` vs charge regen `slot=-1`).

## Findings

1. **Missing `HandlesSlot0Cast` and `Cooldowns` charge/slot sync**:
   - Added `HandlesSlot0Cast() bool`, `syncCooldownSlots`, and `syncRCharge` (`Maximum: 2`) on `OnSpawn`, `Update`, and `Cast`.
2. **Crystal CDR & duplicate cooldown packet guard**:
   - Replaced `skillCooldown(a, ...)` with `self.SkillCooldown(a, baseCD, slot)` in `HandleFlight` and `Cast`, and `self.SkillCooldown(a, 10000, -1)` for R charge regeneration.
   - Guarded `k.emitCD(a, self, slot)` in `Cast` with `if a.ActiveCaster != self`.

## Tests added / run

- Added [kaneki_parity_test.go](file:///opt/project/BangBang_Offline/server-go/internal/domain/tanks/kaneki_parity_test.go) (`TestKanekiBehaviorCapabilitiesChargeRegenAndCrystalCDR`).
- Ran `gofmt -w internal/domain/tanks/kakashi*.go internal/domain/tanks/kaneki*.go && go test -race -count=1 -run "Test.*Kakashi|Test.*Kaneki|TestGoldenDiffAll81M6Tanks" ./internal/domain/tanks/...` -> PASS.
