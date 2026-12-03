# Parity review: lobby_inventory

- Python: `server/app/lobby/inventory.py`, `server/app/lobby/crystals.py`, `server/app/lobby/mail_rewards.py`, `server/app/lobby/offline_mail.py`
- Go: `server-go/internal/app/economy/crystals.go`, `server-go/internal/app/economy/mail.go`, `server-go/internal/protocol/packets.go` (`EncodeInventoryList`, `ParseInventoryList`)
- Guideline: `docs/agents/parity-bug-hunting.md`
- Date: 2026-11-24
- Recommended Status: `verified`

## Findings

| # | Severity | Area | Python behaviour | Go behaviour | Fix |
|---|---|---|---|---|---|
| 1 | Low | Deterministic sorting (`crystals.go`) | Python `sorted()` is Timsort (stable). | `crystals.go` used `sort.Slice` when sorting crystal boards/deltas. | Fixed in prior pass: replaced with `sort.SliceStable`. |

## Function map

| Python | Go | Status | Notes |
|---|---|---|---|
| `inventory.py::item_payload`, `list_payload` (`S1100`) | `protocol/packets.go::EncodeInventoryList`, `ParseInventoryList` | match | Exact `<IH` + `pstr(uuid)` + `<IIIiBBiBiiIh` (36B fixed fields) + `u8 notifyType` layout. |
| `inventory.py::grocery_capacity` | `normal_shop.go::capacityForContainer` | match | Container 2 uses `profile.InventorySlots` (default 45), container 3=45, 4=100, 5=100, 6=200, 7=80, 9=200, 10=100. |
| `crystals.py::login_packets`, `board_packets` | `crystals.go::CrystalLoginFrames`, `crystalLoginBoardFrames` | match | Emits crystal board names (`S1225`), details (`S1226`), and daily craft limits (`S1228`). |
| `crystals.py::apply` (`301..308`) | `crystals.go::ApplyCrystalOp` | match | Handles `C301` exchange, `C302` list, `C303` save board (30 slots), `C304` rename/add board (<=32 runes, no control chars), `C305` sell crystals for pieces, `C306` equip board, `C307` craft (weighted draw + daily limit), `C308` query limit. |
| `crystals.py::validate_board`, `owned` | `crystals.go::validateCrystalBoard`, `crystalOwnedCounts` | match | Validates scheme slots against `CrystalSchemeTemplate_table.xml` and owned container-10 counts. |
| `crystals.py::battle_build` | `crystals.go::BuildCrystalBattleAttributes` | match | Aggregates equipped board crystal attributes (`apd.Decimal` `prec=60`) for battle entry. |

## Cross-package callers/callees audit

- Callers: `server-go/internal/app/lobby/handler.go:611-618` dispatches all 8 crystal opcodes (`C301..C308`) behind `isFinalSynced(cs)` and phase guards. `CrystalLoginFrames` is sent on login (`EnterWorld` / `ClientReady`). `BuildCrystalBattleAttributes` is called during battle actor construction.
- Concurrency & Transactions: `ApplyCrystalOp` runs inside `pgstore.WithTx` holding `GetProfileForUpdate` and persists inventory deltas + `UpsertCrystalProfile` atomically. Verified under `-race` in `TestBoostersAndCrystalsLedgerAndConcurrency`.

## Known Python bugs ported faithfully

- `C304` (`MsgCCrystalRenameBoard`) allows creating a new board only when `boardID == len(boards)+1 && boardID <= 255`, matching `crystals.py`.
- `C301` (`MsgCExchangeCrystal`) rejects non-zero coin payment (`coins != 0`), enforcing crystal pieces (`crystalPiecesTemplate`) only.

## Python-oracle verification

- Verified `S1100` (`EncodeInventoryList`) exact byte hex against Python `struct.pack('<IH', 2, 1) + pstr('u1') + struct.pack('<IIIiBBiBiiIh', ...)` (48 bytes -> `0200000001000200753142ac270000000000010000000500000000000000000000000000000000000000f15365000001`) and `TestEconomyGoldenParity` (`got1100`).
- Verified multi-board crystal selling, crafting limits, and concurrent crystal ops in `TestBoostersAndCrystalsLedgerAndConcurrency` and `TestMultiBoardCrystalSellingParity`.

## Tests added / run

- `server-go/internal/app/economy/economy_test.go`: `TestEconomyGoldenParity`
- `server-go/internal/app/economy/progression_test.go`: `TestBoostersAndCrystalsLedgerAndConcurrency`, `TestMultiBoardCrystalSellingParity`
- Command run: `cd server-go && go test -race -count=1 ./internal/app/economy/...` -> PASS (`ok github.com/bangbang/server-go/internal/app/economy 142.853s`).
