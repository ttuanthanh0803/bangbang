# Parity review: progression

- Python: `server/app/economy/tank_upgrade.py`, `server/app/economy/tank_skins.py`, `server/app/economy/tank_halos.py`, `server/app/economy/boosters.py`, `server/app/economy/shop_boxes.py`, `server/app/economy/skin_catalog_m34.py`, `server/app/economy/skin_catalog_m35.py`, `server/app/economy/skin_catalog_overrides.py` (note: `server/app/economy/progression.py` does not exist on disk; this unit aggregates the 8 progression/catalog modules)
- Go: `server-go/internal/app/economy/tank_progression.go`, `server-go/internal/app/economy/boosters.go`, `server-go/internal/app/economy/catalog.go`, `server-go/internal/app/economy/progression_test.go` (note: `server-go/internal/app/economy/progression.go` does not exist on disk; logic is split across `tank_progression.go`, `boosters.go`, and `catalog.go`)
- Guideline: `docs/agents/parity-bug-hunting.md`
- Date: 2026-11-24
- Recommended Status: `verified`

## Submodule Matrix

| Python Module | Go Target | Status | Notes |
|---|---|---|---|
| `tank_upgrade.py` | `tank_progression.go::ApplyTankUpgradeOrStrengthen` | match | `C191` strengthen (`op=4`) & `C192` upgrade (`op=2`, max level 6, resets `StthLevel=0, StthCount=0, NExp=0`), `nWinRate1 == 100` check, material consumption across bags, updates selected tank on `profiles`, emits `S1019`/`S1020`/`S1100`. |
| `tank_skins.py` | `tank_progression.go::ApplyTankSkin` | match | `C194` container-6 permanent skins + `level-look:` exterior unlocks, `skinEffectSupported`, `S1019` (`0x0a`). |
| `tank_halos.py` | `tank_progression.go::ApplyTankHalo` | match | `C210` container-9 permanent halos, `supportedHalos` + `ItemTemplate_table.xml` (`nType=55, nContType=9`), `S1208`. |
| `skin_catalog_m34.py`, `skin_catalog_m35.py`, `skin_catalog_overrides.py` | `tank_progression.go::m35SkinItemSpecs`, `approvedOverrideSkinItems`, `blockedSkinExts` | match | Identical M34/M35/override allowlist and blocked skin exteriors. |
| `boosters.py` | `boosters.go` | match | `C411` feed, `C412` strengthen, `C413` rank-up, `C414` transfer, `C415` equip; `ComputeBoosterAttributes` & `GetActiveBoosterScore` (`apd.Decimal` `prec=60`), `EnsureBoosterStarterTx`, `ApplyBoosterFlat`. |
| `shop_boxes.py` | `catalog.go` + `normal_shop.go` | match | 10/90 box branch selection (`selectBranch`), all-or-nothing preflight (`planShopAction`), XML/catalog fallback. |

## Findings

| # | Severity | Area | Python behaviour | Go behaviour | Fix |
|---|---|---|---|---|---|
| 1 | Low | Deterministic sorting (`tank_progression.go`, `boosters.go`) | Python `sorted()` is Timsort (stable). | Used `sort.Slice` for touched containers and delta frames. | Fixed in prior pass: replaced with `sort.SliceStable`. |
| 2 | Info | Disk layout mapping | `progression.py` does not exist on disk; `parity_reviewer.py` groups 8 progression/catalog files under `progression`. | Split cleanly across `tank_progression.go`, `boosters.go`, `catalog.go` (no `progression.go`). | Documented in Submodule Matrix. |

## Function map

| Python | Go | Status | Notes |
|---|---|---|---|
| `tank_upgrade.py::apply` (`191`, `192`) | `tank_progression.go::ApplyTankUpgradeOrStrengthen` | match | Strengthens or upgrades permanent tank (`ContType==0`), consumes `nItemId1..5` sorted deterministically, syncs `profiles` if selected. |
| `tank_skins.py::apply` (`194`) | `tank_progression.go::ApplyTankSkin` | match | Supports `level-look:` and container-6 permanent skins with `skinEffectSupported` validation. |
| `tank_halos.py::apply` (`210`) | `tank_progression.go::ApplyTankHalo` | match | Equips/clears container-9 permanent halos with `supportedHalos` check. |
| `boosters.py::apply` (`411..415`) | `boosters.go::ApplyBoosterOp` | match | Handles feed, strengthen, rank-up, transfer, equip inside `WithTx` + `GetProfileForUpdate`; debits silver via `ApplyCurrencyDeltaTx`. |
| `boosters.py::attributes`, `score`, `apply_flat` | `boosters.go::ComputeBoosterAttributes`, `GetActiveBoosterScore`, `ApplyBoosterFlat` | match | Uses `apd.Decimal` (`prec=60`, `ROUND_HALF_UP`) matching Python `D()`. |
| `boosters.py::ensure_starter` | `boosters.go::EnsureBoosterStarter`, `EnsureBoosterStarterTx` | match | Grants starter pet + slots idempotently. |
| `shop_boxes.py::plans`, `select` | `normal_shop.go::planShopAction`, `selectBranch` | match | 10% main / 90% material random branch + atomic preflight. |

## Cross-package callers/callees audit

- Callers: `server-go/internal/app/lobby/handler.go` dispatches `C191`, `C192`, `C194`, `C210`, `C411..C415` behind `isFinalSynced(cs)` and phase checks. `battle` entry and `economy_actions.go` call `GetActiveBoosterScore` / `ComputeBoosterAttributes` / `ApplyBoosterFlat`.
- Concurrency & Transactions: All DB mutations in `tank_progression.go` and `boosters.go` execute inside `pgstore.WithTx` holding `GetProfileForUpdate`.

## Known Python bugs ported faithfully

- `ApplyTankUpgradeOrStrengthen` requires `nWinRate1 == 100` (matching Python's deterministic 100% rate guard) and requires maxing `TankStrengthenTemplate_table.xml` at the current level before `C192` upgrade.

## Python-oracle verification

- Verified `S1019`, `S1020`, `S1208`, `S1100`, `S1106`, `S1039` golden byte vectors, `apd.Decimal` booster scores, and E2E upgrade/skin/halo/booster flows against Python in `TestProgressionGoldenParity`, `TestTankUpgradeSkinHaloE2E`, `TestBoostersAndCrystalsLedgerAndConcurrency`, and `TestBoosterStarterAndScore`.

## Tests added / run

- `server-go/internal/app/economy/progression_test.go`:
  - `TestProgressionGoldenParity`
  - `TestTankUpgradeSkinHaloE2E`
  - `TestBoostersAndCrystalsLedgerAndConcurrency`
  - `TestBoosterStarterAndScore`
- Command run: `cd server-go && go test -race -count=1 ./internal/app/economy/...` -> PASS (`ok github.com/bangbang/server-go/internal/app/economy 142.853s`).
