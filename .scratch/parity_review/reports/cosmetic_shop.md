# Parity review: cosmetic_shop

- Python: `server/app/economy/cosmetic_shop.py`, `server/app/economy/tank_skins.py`, `server/app/economy/tank_halos.py`, `server/app/economy/skin_catalog_m34.py`, `server/app/economy/skin_catalog_m35.py`, `server/app/economy/skin_catalog_overrides.py`
- Go: `server-go/internal/app/economy/cosmetic_shop.go`, `server-go/internal/app/economy/catalog.go`, `server-go/internal/app/economy/tank_progression.go`, `server-go/internal/app/economy/cosmetic_shop_test.go`
- Guideline: `docs/agents/parity-bug-hunting.md`
- Date: 2026-11-24
- Recommended Status: `verified`

## Submodule Matrix

| Python File | Go Target | Status | Notes |
|---|---|---|---|
| `cosmetic_shop.py` | `cosmetic_shop.go` | match | `ApplyCosmeticBuy` (`C250`, including `tryNormalShopBuy` delegation), `ApplyCosmeticUse` (`C153`), `ApplySaleItem` (`C151`), `ApplyCleanUpCont` (`C152`), `BuildCosmeticShopXML`, `BuildNormalShopXML`. |
| `tank_skins.py` | `tank_progression.go::ApplyTankSkin` | match | `C194` container-6 permanent skins, `level-look:` exterior unlocks, `skinEffectSupported`, `S1019` (`0x0a`). |
| `tank_halos.py` | `tank_progression.go::ApplyTankHalo` | match | `C210` container-9 permanent halos, `supportedHalos` gate, `S1208` (`EncodeTankHaloResult`). |
| `skin_catalog_m34.py`, `skin_catalog_m35.py`, `skin_catalog_overrides.py` | `tank_progression.go::m35SkinItemSpecs`, `approvedOverrideSkinItems`, `blockedSkinExts`, `gamedata.Catalog.SkinEffectMaps()` | match | Matches M34/M35/override allowlist and blocked skin exteriors. |

## Findings

| # | Severity | Area | Python behaviour | Go behaviour | Fix |
|---|---|---|---|---|---|
| 1 | Low | Deterministic sorting (`ApplyCleanUpCont`) | Python `sorted()` is Timsort (stable). | `cosmetic_shop.go` used `sort.Slice` when compacting container items. | Fixed in prior pass: replaced with `sort.SliceStable` (`cosmetic_shop.go:658`). |

## Function map

| Python | Go | Status | Notes |
|---|---|---|---|
| `cosmetic_shop.py::_buy`, `_try_normal_shop_buy` | `cosmetic_shop.go::ApplyCosmeticBuy`, `tryNormalShopBuy` | match | Delegates normal-shop `goods_id` / split gold+voucher gift mixes to `planShopAction` + `commitShopBranch`; otherwise buys container-4/7 cosmetic for 100 silver with unique permanent ownership check. |
| `cosmetic_shop.py::_use`, `apply` (`153`) | `cosmetic_shop.go::ApplyCosmeticUse` | match | Container 4 (avatar) and 7 (background), `slot == -1 && container == 7` unequip, updates `ExtFlag` bit 32, emits `S1100(notify=1)` + `S1107`/`S1108`. |
| `cosmetic_shop.py::sell_item` (`151`) | `cosmetic_shop.go::ApplySaleItem` | match | Containers 2/3, `ItemTemplate_table.xml` `iSalePrice`/`nSaleCoinType`, atomic delete + `ApplyCurrencyDeltaTx`, emits `S1039` + `S1103` + `S1017`. |
| `cosmetic_shop.py::tidy_container` (`152`) | `cosmetic_shop.go::ApplyCleanUpCont` | match | Containers `{2,3,4,5,7}`, stacks up to `iStackMax` matching `(TemplateID, LifeTime, ExtFlag, Level, UpLevel, Exp, Rank)`, `sort.SliceStable`, compacts slots `0..N-1`. |
| `cosmetic_shop.py::shop_query`, `_normal_shop_xml` | `cosmetic_shop.go::BuildCosmeticShopXML`, `BuildNormalShopXML`, `parseShopQueryParams` | match | `gt=3,9` cosmetic XML (`goods_id = 900000 + id`), other `gt` normal shop XML, `st=0,1,3` filtering and `p`/`r` pagination. |
| `tank_skins.py` + `tank_halos.py` | `tank_progression.go::ApplyTankSkin`, `ApplyTankHalo` | match | Atomic `WithTx` + `GetProfileForUpdate`, updates `garage_tanks` and selected tank on `profiles`. |

## Cross-package callers/callees audit

- Callers: `server-go/internal/app/lobby/handler.go` dispatches `MsgCBuyCosmetic` (`250`), `MsgCSaleItem` (`151`), `MsgCCleanUpCont` (`152`), `MsgCUseItem` (`153`), `MsgCTankSkin` (`194`), `MsgCTankHalo` (`210`) after `isFinalSynced(cs)` and phase guards. HTTP `/goodsshopquery.php` calls `BuildCosmeticShopXML`.
- Concurrency & Transactions: All mutations run inside `pgstore.WithTx` holding `GetProfileForUpdate` and use `ApplyCurrencyDeltaTx` for currency updates. Verified race-free under `TestConcurrentCosmeticBuyNoNegativeBalanceOrDupe`.

## Known Python bugs ported faithfully

- `ApplyCosmeticBuy` / `ApplyCosmeticUse` / `ApplyCleanUpCont` share `cosmeticErr` (`S1017` tip) on validation/phase errors, matching Python `cosmetic_shop.py::tip(...)`.
- `BuildCosmeticShopXML` hardcodes `price1="100"` `coin_type="2"` (silver) for all cosmetic entries, matching Python `cosmetic_shop.py::shop_query`.

## Python-oracle verification

- Verified `S1039`, `S1100`, `S1107`, `S1108`, `S1103`, `S1017` golden byte layouts and `goodsshopquery.php` XML output against Python in `TestEconomyGoldenParity` and `TestCosmeticShopParity`.

## Tests added / run

- `server-go/internal/app/economy/cosmetic_shop_test.go`: `TestCosmeticShopParity`
- `server-go/internal/app/economy/economy_test.go`: `TestEconomyGoldenParity`, `TestConcurrentCosmeticBuyNoNegativeBalanceOrDupe`
- Command run: `cd server-go && go test -race -count=1 ./internal/app/economy/...` -> PASS (`ok github.com/bangbang/server-go/internal/app/economy 142.853s`).
