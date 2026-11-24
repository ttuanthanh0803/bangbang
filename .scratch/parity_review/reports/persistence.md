# Parity review: persistence

- Python: `server/adapters/persistence/storage.py`, `server/adapters/persistence/auth_store.py`, `server/adapters/persistence/battle_persistence.py`, `server/adapters/persistence/server_logging.py`, `server/adapters/persistence/storage_import.py`, `server/adapters/persistence/world_boss_store.py`, `server/domain/modes/pve_stamina.py`
- Go: `server-go/internal/store/postgres/`, `server-go/internal/session/`, `server-go/internal/app/auth/`, `server-go/internal/domain/modes/pve_stamina_buy.go`, `server-go/internal/app/battle/pve_worldboss.go`, `server-go/internal/app/lobby/handler.go`
- Guideline: `docs/agents/parity-bug-hunting.md` (§3.5 Economy & Persistence), `docs/adr/0005-tiered-parity-with-python-oracle.md`
- Date: 2026-11-24
- Recommended Status: `verified`

## Findings

| # | Severity | Area | Python behaviour | Go behaviour | Fix / Status |
|---|---|---|---|---|---|
| 1 | High | World Boss late settlement (`world_boss_store.py:247-250` vs `pve_worldboss.go:492-522`) | `checkpoint()` calls `advance(db, now)` before accepting damage so an expired round (`now >= end_ms`) is closed first and cannot credit late damage. | `settleWorldBossMatchTx` previously applied damage before checking `ShouldCloseWorldBossRound`, and called `UpsertWorldBossContribution` even when `appliedDmg == 0`. | Fixed in `pve_worldboss.go`: close expired round before damage check, and guard `UpsertWorldBossContribution` with `if appliedDmg > 0`. |
| 2 | Medium | Session cache memory growth (`session/cache.go`) | SQLite `sessions` table is queried with `exp >= time.time()`. | `Cache.MintGameToken` pruned `gameTokens`, but `byCookie` and `byToken` were not pruned on mint. | Added `Cache.PruneExpired(now time.Time) int` and `pruneExpiredLocked(now)` called from `MintGameToken`. |
| 3 | Medium | World Boss `C60002` / `S60003`, `S1951` / `S1952`, and `deliver()` (`world_boss_store.py`) | `world_boss_store.py` implements `C60002` -> `S60003` (`metadata`), `S1951`/`S1952` (`packets` leaderboard), and `deliver()` (`REWARD_V3` bag delivery on login/transition). | `ListWorldBossContributions`, `MarkWorldBossRewardDelivered`, and `C60002` lacked production wiring. | Implemented `SyncWorldBoss` and `DeliverWorldBossRewards` in `app/battle/pve_worldboss.go` and wired `C60002`/`C556`/`C557`/`C350` + `C165` delivery in `app/lobby/handler.go`. |
| 4 | Medium | `C78` PvE stamina purchase (`pve_stamina.py`) | `C78` (`<HIi: 1, 1, 1`) atomically debits 1 Xu (`Gold`) and credits +100 `thew`, +1 `thew_buy`, emitting `S1039` + `S1027` (or `S1017` tip). | `CreditPvEStamina` SQL query existed without a handler. | Added `pve_stamina_buy.go`, `BuyPvEStamina` in `pve_worldboss.go`, and wired `case modes.MsgCBuyThew:` (`78`) in `lobby/handler.go`. |
| 5 | Info | Dead variable (`auth/service.go:302`) | — | `RefreshSession` created unused `q := sqlcdb.New(s.pool)`. | Removed unused `q` in `auth/service.go`. |
| 6 | Info | Intentional architectural divergences (ADR-0004 / ADR-0008) | `auth_store.py` uses SHA-256 + SQLite; `battle_persistence.py` dumps/restores mid-battle JSON snapshots; `server_logging.py` writes rotating diagnostic logs. | Go uses PostgreSQL + `goose` migrations + `pgxpool` (`WithTx`/`WithTxRetry`) + Argon2id + structured `slog`; active battles stay in RAM per ADR-0004 and settle atomically in 1 tx. | Intentional per ADR-0004 / ADR-0008; documented in Function map. |

## Function map

| Python | Go | Status | Notes |
|---|---|---|---|
| `storage.connection` / `save_world` | `store/postgres/db.go::Open`, `MigrateUp`, `WithTx`, `WithTxOptions`, `WithTxRetry`, `IsRetryableTxError` | match | Postgres `pgxpool` + `goose` migrations; `WithTxRetry` retries SQLSTATE `40001` & `40P01`. |
| `storage.template_rows`, `setting`, `garage`, `load_world` | `store/postgres/queries/*.sql` (`FOR UPDATE` on `profiles`, `rank_entries`, `pve_stamina`, `pve_progress`, `world_boss_rounds`, `guilds`, `mails`) | match | Normalized Postgres tables replace SQLite JSON blobs. |
| `storage_import.initialize`, `parse_garage`, `garage_payload` | `migrations/` + direct XML/asset loading | match | Intentional ADR-0004/0008 Postgres asset loading; no SQLite capture import needed. |
| `auth_store.hash_pw`, `Store.login` | `auth/password.go::PasswordHasher.Hash`, `VerifyPassword`; `auth/service.go::Register`, `Login`; `auth/ratelimit.go::RateLimiter` | match | Intentional ADR-0008 Argon2id (`m=65536, t=2, p=1`), separate `Register`/`Login`, IP & account rate limiters. |
| `auth_store.session_from_token`, `session_from_cookie`, `refresh_from_cookie`, `logout_cookie` | `auth/service.go::ResolveToken`, `ResolveCookie`, `RefreshSession`, `Logout`, `ResetPassword`; `session/cache.go::Cache` | match | `RefreshSession` extends cookie & mints 5-min `loginToken` linked to `LinkedCookie` for instant push-revocation. |
| `auth_store._mint` / GATE single-session | `session/cache.go::MintGameToken`, `GetGameToken`, `PruneExpired`; `session/registry.go::OnlineRegistry`; `session/client_session.go::ClientSession` | match | `OnlineRegistry.Acquire` enforces 1 active GATE slot per profile; `ClientSession` bounds send buffer (4 MiB) and idle timeout (90s). |
| `world_boss_store.poll`, `advance`, `close` | `battle/pve_worldboss.go::PollOrAdvanceWorldBossRound` | match | Atomic `GetLatestWorldBossRoundForUpdate` + `CloseWorldBossRound` + `InsertWorldBossRound`. |
| `world_boss_store.checkpoint` | `battle/pve_worldboss.go::EnterWorldBossMatch`, `SettleWorldBossMatch`, `EnterPvEMatch`, `SettlePvEMatch` | match | ADR-0004 read-only entry check + 1-match/profile lock; 1-tx atomic settlement (`match_commits`, `pve_stamina`, `world_boss_rounds`, `world_boss_contributions`, `ledger`). |
| `world_boss_store.ranking`, `packets`, `metadata` | `battle/pve_worldboss.go::SyncWorldBoss`, `sqlcdb::ListWorldBossContributions` | match | `C60002` -> `S60003`, `C556` -> `S1951`/`S1952`, ordered by `damage DESC, attained_ms ASC, profile_id ASC`. |
| `world_boss_store.deliver` | `battle/pve_worldboss.go::DeliverWorldBossRewards`, `sqlcdb::MarkWorldBossRewardDelivered` | match | Atomic container 3 `PvERewardV3Items` delivery on `C165` login and `C556` transition, emitting `S1100` + `S1017`. |
| `pve_stamina.apply` (`C78` / `S1027`) | `modes/pve_stamina_buy.go`, `battle/pve_worldboss.go::BuyPvEStamina`, `lobby/handler.go` | match | Atomic 1 Xu debit + 100 thew credit (`S1039` + `S1027`), state-restricted and payload-validated. |
| `battle_persistence` / `server_logging` | ADR-0004 RAM arena + `slog` structured logging | match | Intentional ADR-0004 architecture: RAM matches refund on crash, `slog` replaces rotating file logger. |

## Cross-package callers/callees audit

- **Transaction & locking audit**:
  - `GetProfileForUpdate`, `GetRankEntryForUpdate`, `GetPvEStaminaForUpdate`, `GetPvEProgressForUpdate`, `GetLatestWorldBossRoundForUpdate`, `GetWorldBossRoundByIDForUpdate`, `guilds ... FOR UPDATE`, and `mails ... FOR UPDATE` all use row-level `FOR UPDATE` inside `pgstore.WithTx`.
  - `WithTxRetry` (`db.go:156`) handles SQLSTATE `40001` (serialization failure) and `40P01` (deadlock detected).
  - `sort.Slice` check: 0 occurrences across `internal/store/postgres/`, `internal/session/`, `internal/app/auth/`, and `internal/app/battle/pve_worldboss.go`.
- **All SQL queries & opcodes wired**:
  - `ListWorldBossContributions` is called by `SyncWorldBoss` (`C556` and `C60002` in `lobby/handler.go`).
  - `MarkWorldBossRewardDelivered` is called by `DeliverWorldBossRewards` (`C165` and `C556` in `lobby/handler.go`).
  - `CreditPvEStamina` is called by `BuyPvEStamina` (`C78` in `lobby/handler.go`).
- **Concurrency & cleanup**:
  - `session.Cache` uses `sync.RWMutex` and releases locks before invoking revocation callbacks.
  - `session.OnlineRegistry` uses token-checked release callbacks (`cur == token`).
  - `auth.RateLimiter` uses `sync.Mutex` + periodic `maybeGC` every 256 ops.

## Known Python bugs ported faithfully

- `world_boss_store.py:71` (`close`): On timeout, keeps the actual remaining `hp` in `world_boss_rounds` while `S1952`/`S60003` protocol output reports `hp = 0` when closed.
- `world_boss_store.py:247-250`: Late checkpoints arriving after `end_ms` close the round first and do not apply damage or insert 0-damage rows into `world_boss_scores`.

## Python-oracle verification

- Verified SQLite/Python `world_boss_store.py` ordering (`ORDER BY damage DESC, attained, profile_id`) matches `pve_worldboss.sql:118` (`ORDER BY damage DESC, attained_ms ASC, profile_id ASC`).
- Verified `world_boss_store.py` expiry-before-damage (`advance(db, now)` before `credit` and `world_boss_scores` upsert) in `TestWorldBossLateSettlementAfterRoundExpiryDoesNotCreditDamage`.
- Verified `pve_stamina.py` `C78` (`01000100000001000000`) -> `S1039` + `S1027` (`c80000000100000000000000`) byte-for-byte.
- Verified `auth_store.py` `exp >= time.time()` boundary matches `auth_ledger.sql`, `session/cache.go`, and `PruneExpired`.
- Verified `WithTxRetry` serialization retry (`40001`) and `MigrateUp`/`MigrateDown` against live PostgreSQL via Testcontainers (`db_test.go`).

## Tests added / run

- `server-go/internal/session/cache_test.go`: `TestCachePruneExpired`.
- `server-go/internal/domain/modes/world_boss_npc_test.go`: `TestWorldBossMetaAndBuyThewPythonOracle`.
- `server-go/internal/app/battle/pve_worldboss_test.go`: `TestBuyPvEStaminaAtomicAndGuards`, `TestSyncAndDeliverWorldBossRewards`, `TestStartWorldBossMatchLiveArena`, `TestWorldBossLateSettlementAfterRoundExpiryDoesNotCreditDamage`.
- `server-go/internal/app/lobby/lobby_integration_test.go`: `TestLobbyWorldBossAndBuyThewEndToEnd`.
- Verified with `cd server-go && go test -race -count=1 ./internal/domain/modes/... ./internal/app/battle/... ./internal/app/lobby/...`.
