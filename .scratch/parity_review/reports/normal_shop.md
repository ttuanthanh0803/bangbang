# Parity review: normal_shop

- Python: `server/app/economy/normal_shop.py`, `server/app/economy/shop_boxes.py`
- Go: `server-go/internal/app/economy/normal_shop.go`, `server-go/internal/app/economy/catalog.go`, `server-go/internal/app/economy/economy_test.go`
- Guideline: `docs/agents/parity-bug-hunting.md`
- Date: 2026-11-24
- Recommended Status: `verified`

## Findings

| # | Severity | Area | Python behaviour | Go behaviour | Fix |
|---|---|---|---|---|---|
| 1 | Medium | Strict JSON decoding (`decodeShopV1Request`, `validateCanonicalIntentValue`) | `normal_shop.py::decode_request` rejects duplicate JSON keys and non-integer numbers in integer fields (`1.0` fails). | `json.Unmarshal` silently overwrote duplicate keys and coerced `1.0`. | Fixed in prior pass via `parseStrictJSONObject` + `asStrictIntRange`. |
| 2 | Medium | `not_committed` on DB errors (`HandleShopV1`) | `normal_shop.py:599` sets `not_committed = known_absent and not isinstance(exc, sqlite3.Error)`. | `normal_shop.go` passed `knownAbsent` even on non-`*shopError` Postgres errors. | Fixed in prior pass: `knownAbsent && errors.As(txErr, &se)`. |
| 3 | Medium | `selectBranch` empty pool & `AutoUse` overflow | `shop_boxes.select` errors if selected tier pool is empty; quantity multiplication checks `MaxInt32`. | `selectBranch` fell back to `branches` and `AutoUse` lacked `MaxInt32` overflow check. | Fixed in prior pass: returns `box_config` error when `len(pool) == 0` and checks `MaxInt32` in `AutoUse`. |
| 4 | Low | Deterministic sorting | Python `sorted()` is Timsort (stable). | Replaced `sort.Slice` with `sort.SliceStable`. | Fixed in prior pass. |

## Function map

| Python | Go | Status | Notes |
|---|---|---|---|
| `normal_shop.py::decode_request`, `canonical` | `normal_shop.go::decodeShopV1Request`, `validateCanonicalIntentValue`, `catalog.go::CanonicalJSON` | match | Rejects duplicate JSON keys, floats in int fields, unknown fields; canonical SHA-256 digest. |
| `normal_shop.py::plan`, `shop_boxes.py::plans` | `normal_shop.go::planShopAction`, `simulateGrants`, `simulateConsumeBox`, `applySimulatedCurrency` | match | All-or-nothing preflight across all box branches, checks `item_protected`, `MaxInt32` wallet/stack overflow, container capacity, duplicate owned tank/skin. |
| `shop_boxes.py::select` | `normal_shop.go::selectBranch` | match | Uses `crypto/rand` (`< 10` of 100) for 10% `main` / 90% `material` branch selection. |
| `normal_shop.py::_proof`, `apply` | `normal_shop.go::signProof`, `HandleShopV1`, `commitShopBranch` | match | `WithTx` + `GetProfileForUpdate` + `shop_receipts` idempotency (`(profile_id, operation_id)`), `ApplyCurrencyDeltaTx`, emits `S1039(2, 0)` + `S1100` + `S1103` + `S1101` + `S60009`. |
| `normal_shop.py::public_catalog` | `catalog.go::LoadNormalShopCatalog`, `PublicCatalogPayload` | match | Loads normal shop offers, boxes, and reward descriptors with `gamedata.Catalog` XML fallback. |

## Cross-package callers/callees audit

- Callers: `server-go/internal/app/lobby/handler.go:512` dispatches `protocol.MsgCShopV1Request` (`60008`) behind `isFinalSynced(cs)` and `isProfileRestrictedForShop(cs)` (blocks all rooms, matching `normal_shop.py`).
- Concurrency & Transactions: `HandleShopV1` executes inside `pgstore.WithTx` holding `GetProfileForUpdate`, enforces `shop_receipts` primary-key idempotency, and checks `2_147_483_647` (`math.MaxInt32`) bounds on cost, count, and wallet/stack balances. Verified under `-race` in `TestConcurrentNormalShopBuyNoNegativeBalanceOrDupe`.

## Known Python bugs ported faithfully

- `normal_shop.go` emits `S1039` with header `(2, 0)` (`protocol.EncodeCurrencyUpdate`), matching `normal_shop.py` (whereas `economy_actions.py` uses `(1, 0)`).
- `normal_shop.go` blocks all rooms (`isProfileRestrictedForShop`), unlike `economy_actions.go` which permits `PhaseWaiting`.

## Python-oracle verification

- Verified `S60009`, `S1039`, `S1100`, `S1101`, `S1103` packets, 10/90 random box preflight/rollback, `item_protected`, and gift-mix payments against Python fixtures in `TestNormalShopOpenBoxFixedAndRandomAllOrNothing`, `TestFlashNormalShopBuyGiftMix`, and `TestNormalShopParityComprehensive`.

## Tests added / run

- `server-go/internal/app/economy/economy_test.go`:
  - `TestConcurrentNormalShopBuyNoNegativeBalanceOrDupe`
  - `TestNormalShopOpenBoxFixedAndRandomAllOrNothing`
  - `TestFlashNormalShopBuyGiftMix`
  - `TestNormalShopParityComprehensive`
- Command run: `cd server-go && go test -race -count=1 ./internal/app/economy/...` -> PASS (`ok github.com/bangbang/server-go/internal/app/economy 142.853s`).
