# Parity review: economy_actions

- Python: `server/domain/actions/economy_actions.py`
- Go: `server-go/internal/app/economy/normal_shop.go`, `server-go/internal/app/economy/ledger.go`, `server-go/internal/app/economy/economy_actions.go`
- Date: 2026-11-24
- Status: verified

## Findings

No Go logic bugs or parity discrepancies found in `economy_actions` (`C60004` / `S60005` economy-v1 sell, dismantle, and helper feed).

Minor note (display-only): `economyItemLabel` in `server-go/internal/app/economy/economy_actions.go` reads `szName` / `szName1` from `ItemTemplate_table.xml` directly (truncated to 300 runes), whereas Python `economy_actions.py` passes it through `display_locale.item_name(...)` (`m81331_locale_catalog.json` HTML5 Vietnamese display overrides). Wire packets, state mutations, HMAC proofs, receipts, and concurrency guarantees are 100% parity.

## Function map

| Python (`server/domain/actions/economy_actions.py`) | Go (`server-go/internal/app/economy/economy_actions.go` + helpers) | Status |
|---|---|---|
| `text`, `digest` | `CanonicalJSON`, `DigestSHA256` (`catalog.go`) | match |
| `session` | `NewShopSession` (`normal_shop.go`) | match |
| `_integer` | `asStrictIntRange` | match |
| `_ref` | `decodeEconomyItemRef` | match |
| `canonical` | `canonicalizeEconomyIntent` | match |
| `decode_request` | `decodeEconomyV1Request`, `parseStrictJSONObject` | match |
| `packet` | `encodeEconomyV1Reply` | match |
| `_receipt_key`, `_receipt` | `economyReceiptPrefix`, `q.GetShopReceipt` | match |
| `_lookup` | `findEconomyItemIdx` | match |
| `_protection` | `checkEconomyProtection` | match |
| `_catalog`, `_helper` | `gd.TableRow` / `gd.Table`, `validateHelperRow` | match |
| `_label`, `_row` | `economyItemLabel`, `economyQuoteRow` | match (display-only locale note) |
| `plan` | `planEconomyAction` | match |
| `_proof` | `signProof` (`normal_shop.go`) | match |
| `_snapshot_packets` | `economySnapshotFrames`, `encodeEconomyCurrency1039` | match |
| `_validate_packets` | `validateEconomyFrames` | match |
| `_score` | `GetActiveBoosterScore` (`boosters.go`) | match |
| `apply` | `HandleEconomyV1`, `applyEconomyMutationsTx`, `ApplyCurrencyDeltaTx` (`ledger.go`) | match |

## Cross-package callers/callees audit

- **Entry & Wire (Layer 1)**:
  - `server-go/internal/protocol/messages.go:198` registers `60004` in allowed client opcodes.
  - `server-go/internal/transport/wsbridge/guard.go:428` validates `60004` uint16-prefixed JSON frames.
  - `server-go/internal/app/lobby/handler.go:501` dispatches `economy.MsgCEconomyV1Request` (`60004`).
- **Contract & Dispatch (Layer 2)**:
  - `handler.go:502-509` enforces `bound` profile, `s.isFinalSynced(cs)` (matching Python `boss_ready`), per-connection `ShopSession` (`s.getOrCreateShopSession(cs)`), and `s.isProfileRestrictedForEconomy(boundProfile)` (blocks active battle and non-waiting room phases, allowing lobby and waiting room).
  - `economy_actions.go:480` wraps all reads/writes in `pgstore.WithTx` with `q.GetProfileForUpdate` (`SELECT ... FOR UPDATE`), `GetShopReceipt` idempotency/conflict check, and `knownAbsent` tracking for `not_committed` error reporting.
- **State & Timing (Layer 3)**:
  - `planEconomyAction` validates wallet bounds, exact item `(container, uuid, template_id, count, slot_no)` uniqueness, protection flags (`ext_flag & 2`, `ext_flag &^ 17` for sell/dismantle/chips, `ext_flag &^ 49` for feed helper, `life_time == 0`, active helper dismantle block), `MaxInt32` gold/exp overflow, and `cap_remainder` confirmation.
  - `HandleEconomyV1` verifies `ShopSession.Generation`, `revision`, `expires` window (`[now, now+120]`), and constant-time HMAC-SHA256 `token`, then commits `applyEconomyMutationsTx`, `ApplyCurrencyDeltaTx` (with immutable ledger entry in `ledger.go`), and `q.InsertShopReceipt` atomically.
- **Outbound & Wiring (Layer 4)**:
  - `economyBagUpdates` emits `S1103` (`EncodeInventoryDelete`) + `S1100` (`EncodeInventoryList(..., 2)`), plus `S1106` (`EncodeBoosterResult`) for `feed` or `S1039` (`encodeEconomyCurrency1039`) for `sell`/`dismantle`, followed by `S60005` (`MsgSEconomyV1Reply`).
  - `handler.go:510-513` calls `s.notifyRoomProfileChanged(ctx, cs, boundProfile, false)` when `res.Mutated && res.BoosterScore != nil` and sends `res.Frames` via `s.sendFrames(cs, res.Frames)`.

## Python-oracle verification

- `economy_actions_test.go` (`TestEconomyV1GoldenPacketsAndLifecycleParity`) verifies:
  - Strict JSON rejection of duplicate keys and float-encoded integers (`1.0`).
  - `status`, `preview`, `apply`, idempotent replay (`duplicate: true`), `helper_equipped` with `not_committed: true`.
  - Exact Python `struct.pack` hex bytes for `S1039` (`0100000069000000c800000000000000000000000000000000000000`), `S1106` (`1f000000010000000005007065742d310100000002000000`), and `S1103` (`030000000100040001000b00636869702d757569642d31`).
- `economy_actions_test.go` (`TestEconomyV1ConcurrentSellRaceAndNoDoubleGold`) verifies `FOR UPDATE` serialization under concurrent `apply` calls (exactly 1 winner, no double gold).
- `lobby_integration_test.go` (`TestEconomyV1C60004AndLobbyGuardsE2EOverWebSocket`) verifies live WebSocket `C60004` sell, waiting-room `feed` updating `BoosterAttack`, and `economy_phase` rejection once tank selection begins.

## Tests added / run

- Read-only audit (no tests added).
- Ran: `cd server-go && go test -race -run "TestEconomyV1" ./internal/app/economy/... ./internal/app/lobby/...` -> PASS (`internal/app/economy` 18.162s, `internal/app/lobby` 17.105s).

