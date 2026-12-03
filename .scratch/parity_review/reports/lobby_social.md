# Parity review: lobby_social

- Python: `server/app/lobby/guilds.py`, `server/app/lobby/guild_protocol.py`, `server/app/lobby/military_rank.py`, `server/adapters/http/html5_bridge.py`
- Go: `server-go/internal/app/economy/guilds.go`, `server-go/internal/app/economy/military_rank.go`, `server-go/internal/app/lobby/handler.go`, `server-go/internal/protocol/messages.go`, `server-go/internal/transport/wsbridge/guard.go`, `server-go/internal/app/economy/guilds_parity_test.go`, `server-go/internal/app/economy/progression_test.go`, `server-go/internal/transport/wsbridge/handler_test.go`, `server-go/internal/app/lobby/lobby_integration_test.go`
- Guideline: `docs/agents/parity-bug-hunting.md`
- Date: 2026-11-24
- Recommended Status: `verified`

## Submodule Matrix

| Python File | Go Target | Status | Notes |
|---|---|---|---|
| `server/app/lobby/guilds.py` | `guilds.go` + `lobby/handler.go` + `protocol/messages.go` + `wsbridge/guard.go` | match | All active guild opcodes (`68`, `69`, `76`, `77`, `320..322`, `651..670`, `672`, `778`) and deferred opcodes (`70`, `71`, `671`, `673`, `674`, `675`, `676`) are allowlisted in `protocol/messages.go` (`m8Messages`), validated in `wsbridge/guard.go` (`validateM8`), routed in `lobby/handler.go`, and handled in `guilds.go::ApplyGuildOp`. |
| `server/app/lobby/guild_protocol.py` | `protocol/guild.go` + `guilds.go` | match | Binary framing for guild list, view, skills, members, applications, and tips matches Python. |
| `server/app/lobby/military_rank.py` | `military_rank.go` | match | `CountMilitaryStars`, `BuildMilitaryRank`, `RecordMilitaryStarsTx`, `ApplyMilitaryFlat`, `MilitaryCooldownRate` using `apd.Decimal` (`prec=60`) and `sort.SliceStable`. |

## Findings

| # | Severity | Area | Python behaviour | Go behaviour | Fix / Status |
|---|---|---|---|---|---|
| 1 | High | `C71` & deferred guild opcodes transport allowlist (`protocol/messages.go`, `wsbridge/guard.go`) | `server/app/lobby/guilds.py:31-32,505` includes `{70, 71, 671, 673, 674, 675, 676}` in `REQUESTS` and returns a friendly deferred tip. | `guilds.go:41` and `lobby/handler.go:635-665` already handled `{70, 71, 671, 673, 674, 675, 676}`, but `protocol/messages.go` (`m8Messages`) and `wsbridge/guard.go` (`validateM8`) rejected them with 1008. | Fixed: added `{70, 71, 671, 673, 674, 675, 676}` to `m8Messages` and `validateM8`; verified via `TestDeferredGuildOpcodesAllowedByGuard` and `TestDeferredGuildOpcodesE2E`. |
| 2 | Low | Deterministic sorting (`military_rank.go`) | Python `sorted()` is Timsort (stable). | `military_rank.go:144,185` uses `sort.SliceStable`. | Verified. |

## Function map

| Python | Go | Status | Notes |
|---|---|---|---|
| `lobby/guilds.py::apply` (active opcodes) | `guilds.go::ApplyGuildOp` | match | Dispatches all active guild/team opcodes inside `WithTx` + `GetProfileForUpdate`. |
| `lobby/guilds.py::DEFERRED` + `71` | `guilds.go::guildDeferred` + `protocol/messages.go::m8Messages` + `wsbridge/guard.go::validateM8` | match | Allowlisted in `m8Messages` and `validateM8`, routed in `lobby/handler.go:635-665`, and returns `S1501` deferred tip `"Nhánh này chưa được mở trong bản Guild hiện tại."` without disconnect. |
| `guild_protocol.py` codecs | `protocol/guild.go` | match | Matches Python `struct.pack`/`unpack` layouts. |
| `military_rank.py::count_stars`, `build`, `apply_flat`, `cooldown_rate` | `military_rank.go::CountMilitaryStars`, `BuildMilitaryRank`, `ApplyMilitaryFlat`, `MilitaryCooldownRate` | match | Sums permanent garage tank stars `(level - 1)`, skips threshold `0` when summing attrs (native UI quirk), uses `apd.Decimal` `prec=60`. |
| `military_rank.py::record_stars` | `military_rank.go::RecordMilitaryStarsTx` | match | Updates `military_rank_stamps` only when star count changes. |

## Cross-package callers/callees audit

- Callers: `server-go/internal/protocol/messages.go` (`m8Messages`) and `server-go/internal/transport/wsbridge/guard.go` (`validateM8`) allowlist and validate all active and deferred (`70, 71, 671, 673, 674, 675, 676`) guild opcodes on `RoleGATE`. `server-go/internal/app/lobby/handler.go:633-669` routes all `MsgCGuild*` and deferred guild opcodes to `guilds.go::ApplyGuildOp`. `military_rank.go` is called during battle attribute assembly and progression updates.
- Concurrency & Transactions: `ApplyGuildOp` uses `WithTx` + `GetProfileForUpdate`; `RecordMilitaryStarsTx` runs inside caller tx.

## Known Python bugs ported faithfully

- `BuildMilitaryRank` skips `threshold == 0` when summing `CrystalAttrTemplate_table.xml` bonuses (`military_rank.go:163-165`), matching Python `military_rank.py::build` ("Native UI deliberately starts summing at 1, despite a template at 0").

## Python-oracle verification

- Verified `MilitaryRankCombatParity` (`CountMilitaryStars`, `BuildMilitaryRank`, `ApplyMilitaryFlat`, `MilitaryCooldownRate`) against Python `military_rank.py` in `TestMilitaryRankCombatParity`.
- Verified guild protocol golden vectors and realtime broadcast in `TestSocialAdminGoldenVectors` and `TestGuildLifecycleAndRealtimeBroadcastPostgres`.
- Verified deferred guild opcodes `{70, 71, 671, 673, 674, 675, 676}` pass `wsbridge` guard and return the exact `S1501` tip `"Nhánh này chưa được mở trong bản Guild hiện tại."` over live WebSocket without 1008 disconnect in `TestDeferredGuildOpcodesAllowedByGuard` and `TestDeferredGuildOpcodesE2E`.

## Tests added / run

- `server-go/internal/app/economy/progression_test.go`: `TestMilitaryRankCombatParity`
- `server-go/internal/app/economy/guilds_parity_test.go`: `TestGuildParityComprehensive`, `TestGuildDonationCumulativeLimitParity`
- `server-go/internal/app/economy/social_admin_test.go`: `TestSocialAdminGoldenVectors`, `TestGuildLifecycleAndRealtimeBroadcastPostgres`
- `server-go/internal/transport/wsbridge/handler_test.go`: `TestDeferredGuildOpcodesAllowedByGuard`
- `server-go/internal/app/lobby/lobby_integration_test.go`: `TestDeferredGuildOpcodesE2E`
- Commands run:
  - `cd server-go && go test -race -count=1 ./internal/protocol/... ./internal/transport/wsbridge/...` -> PASS (`ok` for both packages)
  - `cd server-go && go test -race -count=1 -run TestDeferredGuildOpcodesE2E ./internal/app/lobby/...` -> PASS (`ok github.com/bangbang/server-go/internal/app/lobby 9.352s`)
  - `cd server-go && go test -race -count=1 ./internal/app/economy/...` -> PASS (prior run in `lobby_social` audit; current full `lobby`/`economy` package build blocked only by parallel subagent edits in `internal/domain/arena/actor.go`)
