# Parity review: mail

- Python: `server/app/lobby/offline_mail.py`, `server/app/lobby/mail_rewards.py`
- Go: `server-go/internal/app/economy/mail.go`, `server-go/internal/app/economy/mail_test.go`, `server-go/internal/app/economy/social_admin_test.go`
- Guideline: `docs/agents/parity-bug-hunting.md`
- Date: 2026-11-24
- Recommended Status: `verified`

## Findings

| # | Severity | Area | Python behaviour | Go behaviour | Fix |
|---|---|---|---|---|---|
| 1 | High | Tank `nExternal` XML attribute (`mail.go`) | `TankUpTemplate_table.xml` stores base exterior under `nExternal`. | `mail.go` previously read `nExternalId` (empty). | Fixed in prior pass: reads `nExternal` with fallback to `nExternalId`. |
| 2 | Low | Deterministic sorting (`mail.go`) | Python `sorted()` is Timsort (stable). | `mail.go` used `sort.Slice`. | Fixed in prior pass: replaced with `sort.SliceStable`. |

## Function map

| Python | Go | Status | Notes |
|---|---|---|---|
| `offline_mail.py::canonical`, `_subject`, `_body` | `mail.go::canonicalMailPayload`, `normalizeMailText` | match | Normalizes subject/body with `norm.NFC.String`, trims whitespace, enforces rune/byte limits and control-char rejection. |
| `offline_mail.py::send_receipt`, `send` | `mail.go::SendOfflineMail` | match | `WithTx` + `GetProfileForUpdate`, `request_id` idempotency + payload hash conflict check, preflights rewards before persisting mail. |
| `offline_mail.py::apply` (`C60000`) | `mail.go::HandleMailV1` | match | Supports `list`, `read`, `claim`, `delete` actions; emits `S1230` (`EncodeMailUnreadCount`), `S60001` (`EncodeMailV1Reply`), `S1039`, `S1100`, `S1019` on claim. |
| `offline_mail.py::changed_packets` | `mail.go::EncodeMailChangedFrames` | match | Emits `S1230` (`<I` unread count) + optional `S60001` `changed` notification. |
| `mail_rewards.py::grant` / stacking / overflow | `mail.go::grantMailRewardsTx` | match | Checks `math.MaxInt32` (`2_147_483_647`) for currency/item stack counts, stacks up to `iStackMax`, checks unique tank/skin/halo ownership. |

## Cross-package callers/callees audit

- Callers: `server-go/internal/app/lobby/handler.go:626` dispatches `protocol.MsgCMailV1Request` (`60000`) to `mail.go::HandleMailV1` behind `isFinalSynced(cs)` and phase checks. `server-go/internal/transport/httpserver/social_admin.go` dispatches `POST /admin/mail/send` to `SendOfflineMail`.
- Concurrency & Transactions: `SendOfflineMail` and `HandleMailV1` run inside `pgstore.WithTx` holding `GetProfileForUpdate`, guaranteeing idempotency under concurrent `request_id` retries and preventing double-claim. Verified under `-race` in `TestOfflineMailIdempotencyConcurrencyAndRollbackPostgres` and `TestMailV1LifecycleFullParityPostgres`.

## Known Python bugs ported faithfully

- `mail.go` preserves Python's `norm.NFC` normalization and exact `S1230` + `S60001` dual-frame notification ordering on mail state changes.

## Python-oracle verification

- Verified `S1230` (`struct.pack('<I', 3)` -> `03000000`) and `S60001` JSON envelope bytes against Python in `TestSocialAdminGoldenVectors` and `TestMailV1LifecycleFullParityPostgres`.
- Verified concurrent `SendOfflineMail` idempotency, conflict rejection, bag-full/overflow rollback, and full `list -> read -> claim -> delete` lifecycle in Postgres tests.

## Tests added / run

- `server-go/internal/app/economy/mail_test.go`: `TestMailV1LifecycleFullParityPostgres`
- `server-go/internal/app/economy/social_admin_test.go`: `TestSocialAdminGoldenVectors`, `TestOfflineMailIdempotencyConcurrencyAndRollbackPostgres`
- Command run: `cd server-go && go test -race -count=1 ./internal/app/economy/...` -> PASS (`ok github.com/bangbang/server-go/internal/app/economy 142.853s`).
