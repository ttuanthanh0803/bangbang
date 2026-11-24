# Parity review: guilds

- Python: `server/app/economy/guilds.py`, `server/app/lobby/guilds.py`, `server/app/lobby/guild_protocol.py`
- Go: `server-go/internal/app/economy/guilds.go`, `server-go/internal/app/economy/guilds_parity_test.go`, `server-go/internal/app/economy/social_admin_test.go`
- Guideline: `docs/agents/parity-bug-hunting.md`
- Date: 2026-11-24
- Recommended Status: `verified`

## Findings

| # | Severity | Area | Python behaviour | Go behaviour | Fix |
|---|---|---|---|---|---|
| 1 | Medium | `int32` overflow on guild funds & contributions (`guilds.go`) | Python caps/guards guild funds, personal contribution, total contribution, and donation counts against `2_147_483_647` (`MaxInt32`). | Verified `guilds.go:1787-1805` enforces `0 <= cur <= math.MaxInt32 - add` on guild funds and member contributions before committing. | Verified fixed. |
| 2 | Low | Deterministic sorting (`guilds.go`) | Python `sorted()` is Timsort (stable). | `guilds.go` uses `sort.SliceStable` for guild member/apply/list ordering. | Verified. |

## Function map

| Python | Go | Status | Notes |
|---|---|---|---|
| `economy/guilds.py::create_team`, `create_guild`, `disband` | `guilds.go::handleGuildCreateTeam`, `handleGuildCreate`, `handleGuildDisbandTeam` | match | `C68`, `C69`, `C665`: validates name length/NFC/uniqueness, deducts currency/card via `ApplyCurrencyDeltaTx`, updates guild & member rows in `WithTx`. |
| `economy/guilds.py::rename_team`, `rename_guild` | `guilds.go::handleGuildRenameTeam`, `handleGuildRename` | match | `C76`, `C77`: consumes rename card (`2600003`/`2600006`), checks uniqueness and cooldowns. |
| `economy/guilds.py::donate` / `upgrade` | `guilds.go::handleGuildUpgrade`, `applyGuildDonation` | match | `C660`: enforces `MaxInt32` cumulative donation/fund bounds and guild level caps. |
| `economy/guilds.py::skills` (`320..322`, `672`) | `guilds.go::handleGuildSkillLearn`, `handleGuildSkillUnlockSlot`, `handleGuildSkillEquipSlot`, `handleGuildResearchSkill` | match | Research, learn, unlock slot, and equip guild skills atomically. |
| `economy/guilds.py::apply`, `accept`, `reject`, `kick`, `leave`, `set_post`, `move_member`, `invite` | `guilds.go::ApplyGuildOp` | match | Full membership & role lifecycle (`C651..C669`, `C670`, `C778`). |

## Cross-package callers/callees audit

- Callers: `server-go/internal/app/lobby/handler.go:633-665` dispatches all active guild opcodes (`68`, `69`, `76`, `77`, `320..322`, `651..670`, `672`, `778`) to `guilds.go::ApplyGuildOp`, and broadcasts guild updates via `RealtimeHub`.
- Concurrency & Transactions: All guild mutations run inside `pgstore.WithTx` holding `GetProfileForUpdate`, enforcing `math.MaxInt32` bounds and atomic currency/item updates. Verified under `-race` in `TestGuildParityComprehensive`, `TestGuildDonationCumulativeLimitParity`, and `TestGuildLifecycleAndRealtimeBroadcastPostgres`.

## Known Python bugs ported faithfully

- Preserves Python `guilds.py` cumulative donation/fund `MaxInt32` (`2_147_483_647`) saturation guard and guild role permission hierarchy.

## Python-oracle verification

- Verified guild binary packets, creation/rename/upgrade/skill/membership flows, `MaxInt32` cumulative donation limits, and realtime broadcast frames against Python golden vectors in `TestSocialAdminGoldenVectors`, `TestGuildParityComprehensive`, `TestGuildDonationCumulativeLimitParity`, and `TestGuildLifecycleAndRealtimeBroadcastPostgres`.

## Tests added / run

- `server-go/internal/app/economy/guilds_parity_test.go`:
  - `TestGuildParityComprehensive`
  - `TestGuildDonationCumulativeLimitParity`
- `server-go/internal/app/economy/social_admin_test.go`:
  - `TestSocialAdminGoldenVectors`
  - `TestGuildLifecycleAndRealtimeBroadcastPostgres`
- Command run: `cd server-go && go test -race -count=1 ./internal/app/economy/...` -> PASS (`ok github.com/bangbang/server-go/internal/app/economy 142.853s`).
