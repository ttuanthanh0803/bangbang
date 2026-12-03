# Parity review: admin

- Python: `server/app/admin/admin_accounts.py`, `server/app/admin/account_entitlements_m813.py`, `server/app/admin/account_lifecycle.py`, `server/app/admin/admin_buff.py`, `server/adapters/persistence/server_logging.py`
- Go: `server-go/internal/app/economy/admin.go`, `server-go/internal/app/economy/admin_logging.go`, `server-go/internal/transport/httpserver/social_admin.go`, `server-go/internal/transport/httpserver/router.go`, `server-go/internal/app/economy/social_admin_test.go`, `server-go/internal/transport/httpserver/social_admin_test.go`
- Guideline: `docs/agents/parity-bug-hunting.md`
- Date: 2026-11-24
- Recommended Status: `verified`

## Submodule Matrix

| Python File | Go Target | Coverage | Notes |
|---|---|---|---|
| `admin_buff.py` | `admin.go` + `social_admin.go` + `router.go` | Full | Key-file security (`LoadOrCreateAdminKey`, `LoadOrCreateAdminKeyInDir`, `CheckAdminKeyOutsideWWW`, `VerifyAdminKey`), `AdminBuff`, `AdminAccess` (cookie-session `/api/admin/{session,unlock,logout,accounts/*,mail/*,recipients,catalog,logging}`, 5-try/60s rate limit, 8-session cap, 300s preview proof, CSRF, Host/Origin/loopback guards) alongside `/admin/*` `X-Admin-Key` routes. |
| `admin_accounts.py` | `admin.go` (`AdminCreateAccount`, `AdminDeleteAccount`, `AdminRestoreAccount`, `AdminDisableAccount`, `AdminEnableAccount`, `AdminResetPassword`, `AdminListAccounts`, `AdminAccountOpManager`) | Full | Password validation (Argon2id, rune length, username `"1"` exception, disabled check), session revocation, two-step preview/execute/cancel/receipt with `request_id` idempotency, HMAC `revision` & `fingerprint`, `"XOA <username>"` delete confirmation, legacy `profile_id=30000800`/`danchoi36` protection, and guild-member guard. |
| `account_lifecycle.py` | `admin.go` + Postgres schema | Full | Soft-disable via `users.disabled` and Postgres `BIGSERIAL` `profile_id` (`profile_id_seq` starting at `30000800`) replace SQLite `admin_account_deleted_v1`. |
| `account_entitlements_m813.py` | `admin.go` (`GrantM813Entitlements`) | Full | Offline M8.13 grant for username `"1"`: validates `ItemTemplate_table.xml` (`2600002` + 5 halos `5500002..5500007`), tops up existing stacks and allocates lowest free slots, expands `profiles.inventory_slots`, and records idempotent `shop_receipts` row (`m813_entitlements_once`). |
| `server_logging.py` | `admin_logging.go` (`DiagnosticLogger`) | Full | Disabled by default; thread-safe rotating `diagnostic.log` (`5 MiB`, `2` backups, `INFO` level) toggled via `GET/POST /api/admin/logging`. |

## Findings

| # | Severity | Area | Python behaviour | Go behaviour | Fix / Status |
|---|---|---|---|---|---|
| 1 | Medium | `AdminBuff` (`nExternal`) | `TankUpTemplate_table.xml` stores base tank exterior in `nExternal`. | Fixed: `admin.go` reads `row["nExternal"]` with fallback to `row["nExternalId"]`. | Verified fixed. |
| 2 | Low | Key-file `WWW_DIR` check (`LoadOrCreateAdminKey`) | `admin_buff.py::_safe_key_path` rejects key paths inside `WWW_DIR`. | Added `CheckAdminKeyOutsideWWW` and `LoadOrCreateAdminKeyInDir(keyPath, wwwDir)` resolving symlinks and rejecting any path inside `wwwDir`. | Verified fixed. |
| 3 | Medium | M8.13 offline installer entitlements | `account_entitlements_m813.py::grant` grants 9999 rename cards + 5 permanent halos to username `"1"` idempotently. | Ported `GrantM813Entitlements` in `admin.go` with `ItemTemplate_table.xml` verification, stack top-up, slot allocation, capacity expansion, and `shop_receipts` idempotency. | Verified fixed. |
| 4 | Medium | Account create/delete/restore + 300s preview proof + cookie-session `/api/admin/*` + diagnostic logging | `admin_accounts.py` two-step create/password/delete/restore, `admin_buff.py::Access` (5-try rate limit, 8-session cap, 300s preview proof, CSRF/Host/Origin), and `server_logging.py` rotating log toggle. | Ported `AdminCreateAccount`, `AdminDeleteAccount`, `AdminRestoreAccount`, `AdminAccess`, `AdminAccountOpManager`, `DiagnosticLogger`, and wired `/api/admin/{session,unlock,logout,logging,accounts/*,recipients,catalog,mail/*}` in `social_admin.go` and `router.go`. | Verified fixed. |

## Function map

| Python | Go | Status | Notes |
|---|---|---|---|
| `admin_buff.py::enable`, `_safe_key_path` | `admin.go::LoadOrCreateAdminKey`, `CheckAdminKeyOutsideWWW`, `LoadOrCreateAdminKeyInDir` | match | Rejects `..`, symlinks, `wwwDir` containment, group/other perms (`0o077`), non-regular/oversized files, verifies `os.SameFile` and 64-hex lowercase format. |
| `admin_buff.py::Access.unlock`, `session`, `logout`, `prove`, `check_proof` | `admin.go::AdminAccess` (`Unlock`, `Session`, `Logout`, `Prove`, `CheckProof`), `VerifyAdminKey` | match | 5-try/60s rate limit (`429 rate_limited`), 8-session cap (`429 session_limit`), 1800s cookie TTL, 300s preview proof (`max 32`), constant-time SHA-256 compare. |
| `admin_buff.py` grant + `inventory.grant_upgrade_materials` | `admin.go::AdminBuff` | match | `WithTx` + `GetProfileForUpdate`, grants all 91 `tanks.PlayableTanks`, container-2 materials (`999`), and currency top-ups via `ApplyCurrencyDeltaTx`. |
| `admin_accounts.py::_password`, `_username`, `accounts`, `preview`, `execute`, `cancel`, `receipt` | `admin.go::AdminCreateAccount`, `AdminDeleteAccount`, `AdminRestoreAccount`, `AdminDisableAccount`, `AdminEnableAccount`, `AdminResetPassword`, `AdminListAccounts`, `AdminAccountOpManager` | match | Enforces `minRunes=6` (`1` for `"1"`), `<=256` runes, `<=1024` bytes, no NUL, Argon2id hash, session revocation, `"XOA <username>"` delete confirmation, legacy protection, guild guard, HMAC `revision`/`fingerprint`, and idempotency. |
| `admin_buff.py::handle`, `guard`, `protect_page` | `social_admin.go::NewSocialAdminHandler`, `registerCookieAdminRoutes`, `router.go::NewMux` | match | Serves both `/admin/*` (`X-Admin-Key`) and cookie-session `/api/admin/{session,unlock,logout,logging,accounts/*,recipients,catalog,mail/*}` with loopback, `Host`, `Origin`, `Sec-Fetch-Site`, `Content-Type`, and `X-CSRF-Token` checks. |
| `account_entitlements_m813.py::grant` | `admin.go::GrantM813Entitlements` | match | Grants 9999x `2600002` + missing permanent halos (`5500002..5500007`) to username `"1"` with `shop_receipts` idempotency. |
| `server_logging.py::status`, `set_file_logging` | `admin_logging.go::DiagnosticLogger` (`Status`, `SetEnabled`, `LogInfo`) | match | Thread-safe `5 MiB` rotating `diagnostic.log` with `2` backups, `INFO` level, toggled by `/api/admin/logging`. |

## Cross-package callers/callees audit

- Callers: `server-go/internal/transport/httpserver/router.go` mounts `NewSocialAdminHandler` (`social_admin.go`) for `/admin/*` (when `EnableAdminBuff && Pool != nil && AdminKey != ""`) and `/api/admin/{session,unlock,logout,logging,accounts/*,recipients,catalog,mail/*}` (enforcing loopback + `enabled` state). `bootstrap.go` calls `economy.LoadOrCreateAdminKey`.
- Transactions & Concurrency: `AdminBuff`, `AdminDisableAccount`, `AdminResetPassword`, `AdminCreateAccount`, `AdminDeleteAccount`, `AdminRestoreAccount`, `AdminAccountOpManager.Execute`, and `GrantM813Entitlements` run inside Postgres transactions (`pgstore.WithTx` or `pool.BeginTx`) with `GetProfileForUpdate` row locks where inventory/currency/garage are mutated. `AdminAccess`, `AdminAccountOpManager`, and `DiagnosticLogger` guard in-memory state with `sync.Mutex`.
- Security: `LoadOrCreateAdminKeyInDir` prevents symlink/TOCTOU and `wwwDir` containment; `AdminAccess` enforces 5-try/60s rate limit, 8-session cap, `HttpOnly; SameSite=Strict` cookies, 64-hex CSRF tokens, and 300s preview proofs; `AdminResetPassword` / `AdminCreateAccount` use Argon2id (`auth.DefaultHasher()`).

## Known Python bugs ported faithfully

- Username `"1"` retains `minRunes = 1` password-length exception and username-validation exception from `admin_accounts.py::_username` and `_password` (all other accounts require `>= 3` username chars and `>= 6` password runes).
- Legacy protection in `AdminDeleteAccount` / `AdminAccountOpManager` blocks soft-deletion of `profile_id == 30000800` or `username == "danchoi36"` matching `admin_accounts.py:281`.

## Python-oracle verification

- Verified `AdminBuff` grants all 91 playable tanks, 7 upgrade material templates (`2600002`, `2600003`, `2600006`, `2600007`, `4000001`, `8000002`, `8000024`) up to 999, and target currency balances with ledger entries in `TestAdminBuff91TanksAndAccountLifecyclePostgres`.
- Verified `GrantM813Entitlements` rejects non-`"1"` accounts, tops up pre-existing `2600002` stacks (`100 + 9999 = 10099`), skips already-owned halos (`5500002`) while adding the remaining 4 halos, and returns `AlreadyApplied=true` on repeat invocation in `TestAdminKeyWWWContainmentAndM813EntitlementsPostgres`.
- Verified `LoadOrCreateAdminKeyInDir` rejects keys inside `wwwDir`, `AdminCreateAccount`/`AdminDeleteAccount`/`AdminRestoreAccount`, 300s `AdminAccess` preview proof expiry with `FakeClock`, and `DiagnosticLogger` toggle + file creation in `TestAdminAccountCreateDeleteRestorePreviewAndLoggingPostgres`.
- Verified `/api/admin/*` cookie-session unlock, 5-try/60s rate limit (`429 rate_limited`), 8-session cap (`429 session_limit`), CSRF enforcement, `/api/admin/accounts/{preview,execute,cancel,receipt}`, `/api/admin/logging`, `/api/admin/recipients`, `/api/admin/catalog`, and `/api/admin/mail/{preview,send}` in `TestCookieAdminSessionRateLimitAndEndpoints`.

## Tests added / run

- `server-go/internal/app/economy/social_admin_test.go`:
  - `TestAdminBuff91TanksAndAccountLifecyclePostgres`
  - `TestAdminKeyWWWContainmentAndM813EntitlementsPostgres`
  - `TestAdminAccountCreateDeleteRestorePreviewAndLoggingPostgres`
- `server-go/internal/transport/httpserver/social_admin_test.go`:
  - `TestSocialAdminLoopbackAndKeyGuard`
  - `TestObserveCharBoosterAndNewMuxAdminWiring`
  - `TestCookieAdminSessionRateLimitAndEndpoints`
- Command run: `cd /opt/project/BangBang_Offline/server-go && gofmt -w internal/app/economy/admin*.go internal/app/economy/social_admin_test.go internal/transport/httpserver/social_admin.go internal/transport/httpserver/router.go internal/transport/httpserver/social_admin_test.go && go build ./... && go test -race -count=1 ./internal/app/economy/... ./internal/transport/httpserver/...`
  - Result: `ok github.com/bangbang/server-go/internal/app/economy 161.187s`
  - Result: `ok github.com/bangbang/server-go/internal/transport/httpserver 75.975s`
