# Parity review: `tank_caocao` (`10000091`)

- **Python Oracle:** `server/domain/actions/caocao_actions.py` (`CaoCaoActions`)
- **Go Implementation:** `server-go/internal/domain/tanks/caocao.go` (`CaoCaoBehavior`)
- **Dedicated E2E Parity Tests:** `server-go/internal/domain/tanks/caocao_parity_test.go`
- **Guideline:** `docs/agents/parity-bug-hunting.md`
- **Date:** 2026-11-24
- **Status:** verified

## Findings

| # | Severity | Area | Python behaviour | Go behaviour | Fix |
|---|---|---|---|---|---|
| 1 | HIGH | `Init` dead method | `passive_ready_at` active across arena lifecycle | `Init` was never called by `Arena`, leaving `passiveReadyAt` unregistered | Moved `a.RegisterDeadline(&t.passiveReadyAt)` into `OnSpawn` (`caocao.go:80`) |
| 2 | HIGH | `HandlesSlot0Cast` & `IsReady` | Rejected slot-0 casts return `[]`; `ready`/`dash`/`hostage` block actions | Missing `HandlesSlot0Cast()` caused generic fallback; missing `IsReady()` | Added `HandlesSlot0Cast() bool` and `IsReady() bool` (`caocao.go:46-51`) |
| 3 | HIGH | `CooldownPacket` & CDR | `S1572` emitted via `executeCast`; `skill_cooldown(base, slot)` | Missing `CooldownPacket`, used `skillCooldown(a, baseCD)` without `slot`, unconditional `emitCD` | Added `CooldownPacket`, `syncCooldownSlots`, `self.SkillCooldown(a, baseCD, slot)`, and `a.ActiveCaster != self` guard |
| 4 | HIGH | AoE & target filters | `enemies(self, area=True)` hits stealthed enemies; `!npc_template` filters summons/objects | `areaEnemyTargets` skipped stealthed enemies; `IsNPC` missed summons/map objects | Iterated `ActorsInOrder()` live for `stepAura` and `HandleFlight`, checked `NPCTemplateID`/`IsNPC`/`IsSummon`/`IsMapObject` |

## Function map

| Python (`CaoCaoActions`) | Go (`CaoCaoBehavior`) | Status | Notes |
|---|---|---|---|
| `SLOTS`, `__init__` | `caoCaoSlots`, `NewCaoCaoBehavior`, `HandlesSlot0Cast`, `IsReady` | `match` | Initializes `passiveDamage` and lifecycle hooks |
| `on_spawn`, `_cooldown` | `OnSpawn`, `CooldownPacket`, `emitCD`, `syncCooldownSlots` | `match` | Registers `passiveReadyAt`, applies `366101/366102` |
| `_start_aura`, `cao_aura` | `startAura`, `stepAura` | `match` | 500ms AoE ticks hitting stealthed enemies, 2% MaxHP heal on non-NPCs |
| `on_damage`, `on_skill_damage` | `OnDamage`, `OnSkillDamage` | `match` | 30% MaxHP threshold passive (`366103/366104`, 15s CD) + 3% skill-hit heal |
| `redirect_damage`, `_release`, `_hold` | `RedirectDamage`, `release`, `hold`, `stepHostage` | `match` | 50/50 true/school damage split, CC-immunity strip (`nEffectType==54`), 12x 250ms ticks |
| `cast` (0/1/2/10), `_flight` | `Cast`, `HandleFlight`, `stepDash`, `Interrupt`, `OnControl` | `match` | Fixed-dest E pull, 10ms Space ready -> dash -> hostage, R aura |

## Cross-package callers/callees audit

- Callers / wiring (`actor.go`): `executeCast` respects `HandlesSlot0Cast()` and `CooldownPacket`; `RedirectDamage` wired via `CaoCaoHostageOwnerID`.
- Shared helpers / lifecycle hook order: `Arena.Deadlines` shifts `passiveReadyAt`, `aura.end`, and `cast.end` on `ShiftAll`.
- Pause/Resume `ShiftAll` & `Deadline` / concurrency (`-race`): verified safe under `-race`.

## Known Python bugs ported faithfully

- `stepAura` and `HandleFlight` (`366201`) use `enemies(self, area=True)` hitting stealthed targets inside radius.

## Python-oracle verification

- Verified against `server/domain/actions/caocao_actions.py` in `caocao_parity_test.go` and `TestGoldenDiffAll81M6Tanks` (`10000091_CaoCaoActions`).

## Tests added / run

- Added `server-go/internal/domain/tanks/caocao_parity_test.go` (`TestCaoCaoSlot0RejectPassiveEAndStealthAoE`, `TestCaoCaoSpaceHostageRedirectAndRAura`).
- `cd /opt/project/BangBang_Offline/server-go && gofmt -w internal/domain/tanks/caocao*.go && go test -race -count=1 -run "Test.*CaoCao|TestGoldenDiffAll81M6Tanks" ./internal/domain/tanks/...` -> PASS
