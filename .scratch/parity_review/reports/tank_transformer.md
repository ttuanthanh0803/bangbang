# Parity Review: tank_transformer

- **Python**: `server/domain/actions/transformer_actions.py`
- **Go**: `server-go/internal/domain/tanks/transformer.go`
- **Status**: `verified`

## Findings
1. **Readiness & Deadlines**: Added `IsReady() bool { return t.ready != nil }` and moved `a.RegisterDeadline(&t.rNextCharge)` from dead `Init` into `OnSpawn`.
2. **Charge Sync**: Added `syncRCharge(self)` and called it in `OnSpawn`, `Update`, `hit`, and `Cast` so `Cooldowns.Get(10).Charges` stays in sync.

## Function map
| Python (`server/domain/actions/transformer_actions.py`) | Go (`server-go/internal/domain/tanks/transformer.go`) | Status |
|---|---|---|
| `TransformerActions.on_spawn` / `update` | `TransformerBehavior.OnSpawn` / `Update` | Fixed & verified |
| `TransformerActions._hit` / `on_bullet_hit` | `TransformerBehavior.hit` / `OnBulletHit` | Fixed & verified |
| `TransformerActions._flight` | `TransformerBehavior.HandleFlight` | Parity verified |
| `TransformerActions.cast` | `TransformerBehavior.Cast` | Fixed & verified |

## Cross-package callers/callees audit
- `arena.TankActor` (`HandlesSlot0Cast`, `IsReady`, `CooldownPacket`, `SkillCooldown`, `SetCooldown`, `Shoot`), `arena.Arena` (`ActorsInOrder`, `RegisterDeadline`), `protocol.MsgCBattleSkill`.

## Tests added / run
- Added `server-go/internal/domain/tanks/transformer_parity_test.go`.
- `go test -race -count=1 -run "Test(Transformer|TsubasaParity|GoldenDiffAll81M6Tanks)" ./internal/domain/tanks/...` -> PASS.
