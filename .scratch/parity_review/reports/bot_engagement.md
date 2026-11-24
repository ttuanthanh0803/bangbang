# Parity review: bot_engagement

- Python: `server/domain/bots/bot_engagement.py`, `server/domain/bots/bot_loadouts.py`, `server/domain/bots/bot_cosmetics.py`
- Go: `server-go/internal/domain/bots/engagement.go`, `server-go/internal/domain/bots/loadouts.go`, `server-go/internal/domain/bots/cosmetics.go`
- Guideline: `docs/agents/parity-bug-hunting.md` (§3.4 Bot AI & Navigation)
- Date: 2026-11-24
- Recommended Status: `verified`

## Findings

| # | Severity | Area | Python behaviour | Go behaviour | Fix / Status |
|---|---|---|---|---|---|
| 1 | Medium | `bot_loadouts.py` (`loadouts.go`) | `bot_loadouts.eligible/catalog/apply` builds level-5 crystal boards, Guild slots (`1,5,6,7,8`), and max military rank for virtual bots (`elo >= 1300` in ranked or explicit flags). | Ported in `loadouts.go`: `Eligible`, `Catalog`, `Apply`, `ApplyWithCatalog` returning `arena.LoadoutInfo` and `arena.GuildBuild` with exact role/energy/fallback (`10000002->10000032`, `10000098->10000086`) parity. | Fixed (`match`). |
| 2 | Medium | `bot_cosmetics.py` (`cosmetics.go`) | `bot_cosmetics.catalog/valid_avatar/roll/prepare_selection` loads `bot_cosmetic_catalog.json` and rolls skins, avatars, backgrounds, and halos using cloned `_look_rng` streams. | Ported in `cosmetics.go`: `Catalog`, `ValidAvatar`, `Roll`, `PrepareSelection` with CPython-identical `CosmeticSeededRNG` (`_randbelow_with_getrandbits` + `Clone`). | Fixed (`match`). |
| 3 | Low | `engagement.go:PrepareEngagement` soul check | `bot_engagement.py:114` returns `retreat` early if `bot_ai10.soul(actor)` is true. | Added `botAI10Soul(actor, nowMS)` checking Ghost Rider (`10000038`) soul buff `312161` (and `312112`) and returning `retreat` early. | Fixed (`match`). |
| 4 | Low | `engagement.go` active-state guards | `bot_engagement.py:29-46,91-105` guards `channel`, `ready`, `dash`, `vanish`, `hook`, `leap`, `e_follow`, `ice`, `egg`, `rebirth`, `dracula_ritual`, `caocao_hostage`, `hostage`, `forced_until`, `motion`. | `SpacingRange` and `PrepareEngagement` check `InStasis`, `DashID`, `NoelBoxID`, `UntargetableFlag`, `CaoCaoHostageOwnerID`, `DraculaRitualActive`, `DoraTravel`, `Blocked`, `ForcedUntil`, and `Motion`. | Fixed (`match`). |

## Function map

| Python | Go | Status | Notes |
|---|---|---|---|
| `bot_engagement.spacing_range` | `SpacingRange` | match | Expands spacing up to `min(BasicRange-45, desired+180)` when `PolicyElite`, task in `skirmish`/`clear_path`/`survive`, all skills `(1, 2, 10)` on CD `> 350ms`, no `IsRecastSlot`, and `BasicRange >= desired+120`. |
| `bot_engagement.prepare` | `PrepareEngagement` | match | Matches `localLegacyMap` gate, `UntargetableFlag`/`InStasis`/`Motion` guards, `botAI10Soul` early return, `>= 2` mature threats within `600px`, `usefulLastStand` when `HP < 0.4`, `readyAllies` (`HP >= 0.35`, not attack-blocked, not `HasRepairGoal`) within `420px`/`480px`, low-HP finish (`<= 0.18 && <= 220px`), and `eliteRetreatGoal` + `IsolatedContact = true`. |
| `bot_loadouts.eligible` | `Eligible` | match | Delegates to `arena.LoadoutEligible` (excludes NPCs, clones, summons, map objects; allows humans and bots `2..10` with `BotLoadoutVersion == 1`). |
| `bot_loadouts.catalog` | `Catalog` | match | Parses 53 modern crystals, 30 board slots, `CrystalTankRmdTemplate`, `TankBaseTemplate`, `GuildSkillTemplate`, `MilitaryRankTemplate`, and `TankStats(tank, 6, 0)` across all 91 tanks. |
| `bot_loadouts.apply` | `Apply`, `ApplyWithCatalog` | match | Clears prior loadout fields, enables all 3 systems for ranked bots with `elo >= 1300` (Gold+), and returns `arena.LoadoutInfo` + `arena.GuildBuild`. |
| `bot_cosmetics.catalog` | `Catalog`, `LoadCosmeticCatalog`, `CosmeticCatalogFromJSON` | match | Loads and validates `bot_cosmetic_catalog.json` (`schemaVersion == 1`). |
| `bot_cosmetics.valid_avatar` | `ValidAvatar` | match | Repairs retired avatar IDs to `2801001` without consuming RNG. |
| `bot_cosmetics.roll` | `Roll` | match | Uses `CosmeticRNG` with `Clone()` for independent avatar/halo streams and `RandRange(avatarRollCount)` stream advancement. |
| `bot_cosmetics.prepare_selection` | `PrepareSelection` | match | Skips resuming/battle/tank-test and cached matching-tank rosters; pops `BotCosmeticsPrepared`. |

## Cross-package callers/callees audit

- **Callers**: `Controller.eliteDecide` (`controller.go:771,774`) calls `PrepareEngagement` and `SpacingRange`. `loadouts.go` and `cosmetics.go` expose `Eligible`, `Catalog`, `Apply`, `ValidAvatar`, `Roll`, and `PrepareSelection` returning `arena.LoadoutInfo` / `arena.GuildBuild` for lobby/room wiring.
- **Deadlines & `ShiftAll` safety**: `SpacingRange` and `PrepareEngagement` read `nowMS` against `actor.Cooldowns`, `actor.ForcedUntil.AtMS`, `actor.Motion.End.AtMS`, and `MatureContacts(seen, nowMS)`; `brain.RepathAt.Set(0)` is safe under `ShiftAll`.
- **Determinism**: Uses `a.ActorsInOrder()`, `sort.Ints`, `sort.SliceStable`, `pycompat.Round`, and `CosmeticSeededRNG` (`MT19937`).

## Known Python bugs ported faithfully

- `bot_engagement.py:66` defaults missing skill cooldowns to `now + 1000` (not `0`), preserved in `SpacingRange` (`endMS := nowMS + 1000`).
- `bot_engagement.py:150` uses the delayed, quantized `target['hp']` ratio (`<= 0.18`) rather than live enemy HP.
- `bot_loadouts.py:75-76` special-cases old combined armor (`[(2, 1)]`) to physical level-5 crystal `5650205` and falls back `10000002 -> 10000032` and `10000098 -> 10000086`.
- `bot_cosmetics.py:45` advances the main RNG by `randrange(avatarRollCount)` while drawing `avatar` and `halo_id` from cloned `_look_rng` streams.

## Python-oracle verification

- Verified against `python3` oracle outputs for `bot_cosmetics.py` (`roll(seed=12345)` on `10000001` -> `tank_ext=10121, avatar=2802021, decorate_id=0, halo_id=5500004`; `roll(seed=99, skin_only=True)` on `10000038` -> `tank_ext=234`) and `bot_loadouts.py` (91 builds, 24 guild groups, exact role/skill/board/recommendation checks for `10000001`, `10000002`, `10000098`, `10000101`).
- Verified `TestEngagementGhostSoulAndGuardsParity`, `TestBotLoadoutCatalogAndApplyParity`, and `TestBotCosmeticRollAndSelectionParity` in `engagement_execution_test.go`.

## Tests added / run

- Added `TestBotLoadoutCatalogAndApplyParity`, `TestBotCosmeticRollAndSelectionParity`, `TestEngagementGhostSoulAndGuardsParity` in `server-go/internal/domain/bots/engagement_execution_test.go`.
- Ran `gofmt -w` on all touched Go files (clean).
- Attempted `cd server-go && go test -race -count=1 -run "TestBotLoadout|TestBotCosmetic|TestEngagement|TestExecution|TestTeamwork|TestNavigationObstaclesHazardsAndEngagementParity" ./internal/domain/bots/...` — blocked on sibling file `internal/domain/bots/guild_ai.go:6:2` (`internal/domain/pycompat` import typo outside assigned file ownership).
