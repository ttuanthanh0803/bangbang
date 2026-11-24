# Parity review: lobby_handler

- Python: `server/adapters/tcp/sixcube_server.py`, `server/adapters/http/html5_bridge.py`, `server/app/lobby/{capi,character_info,character_rename,characters,crystals,display_locale,guild_protocol,guilds,inventory,mail_rewards,military_rank,multiplayer_battle,multiplayer_gate,multiplayer_rooms,offline_mail,player_settings,ranked_matches,starter_appearance}.py`
- Go: `server-go/internal/app/lobby/handler.go`, `server-go/internal/app/lobby/starter.go`, `server-go/internal/app/lobby/templates.go`, `server-go/internal/app/lobby/rooms_bridge.go`
- Guideline: `docs/agents/parity-bug-hunting.md`
- Date: 2026-11-24
- Recommended Status: `verified`

## Opcode Routing Matrix (Python vs `lobby/handler.go`)

| Opcode | Name / Role | Python handler | Go `handler.go` | Status |
|---|---|---|---|---|
| `C51` | `MsgCLogin` (AUTH) | `sixcube_server.py:916` | `handleAUTH` | match |
| `C52` | `MsgCVersionCheck` (AUTH/GATE) | `sixcube_server.py:910, 1150` | `handleAUTH` / `handleGATE` | match |
| `C54` | `MsgCBind` (GATE/CHAT) | `sixcube_server.py:1156, 1982` | `handleGATE` / `handleCHAT` | match |
| `C56` | `MsgCEnterWorld` | `sixcube_server.py:1195` | `handleGATE` -> `BuildC56Batch` | match |
| `C60` | `MsgCChatHeartbeat` (CHAT) | `sixcube_server.py:1989` | `handleCHAT` (no-op) | match |
| `C61` | `MsgCPing` | `sixcube_server.py:945` | `handleGATE` -> `S1003` | match |
| `C68,69,76,77,320-322,651-670,672,778` | Guild ops | `sixcube_server.py:1067` | `handleGATE` -> `handleGuildFrame` | match |
| `C70,71,671,673-676` | Guild deferred ops | `guilds.py:32, 505` | `handleGATE` -> `handleGuildFrame` | match |
| `C72` | `MsgCClientReady` | `sixcube_server.py:1211` | `handleGATE` -> `BuildC72Batch` | match |
| `C75` | `MsgCRenameCharacter` | `sixcube_server.py:1081` | `handleCharacterRename` | match |
| `C78` | Buy PvE stamina | `sixcube_server.py:1019` (`pve_stamina.py`) | `handleGATE` -> `battle.BuyPvEStamina` | match |
| `C79, C88` | Player settings / quick cast | `sixcube_server.py:1028` | `handleGATE` -> `UpsertProfileSetting` | match |
| `C151,152,153,250` | Cosmetic shop / tidy / sell / use | `sixcube_server.py:1100-1148` | `handleGATE` -> `economy.Apply*` | match |
| `C155,423-427,430,560` | Crystals | `sixcube_server.py:1052` | `handleGATE` -> `economy.ApplyCrystalOp` | match |
| `C156-159,166` | Boosters | `sixcube_server.py:1041` | `handleGATE` -> `economy.ApplyBoosterOp` | match |
| `C165` | `MsgCFinalSync` | `sixcube_server.py:1221` | `handleGATE` -> `BuildC165Batch` | match |
| `C200,215,509,512,552,600-603,605,607,610,611,613,614,60006` | Rooms & prebattle | `multiplayer_gate.py` | `handleGATE` -> `rooms_bridge.go` | match |
| `C203,204,207,210` | Tank upgrade/strengthen/skin/halo | `sixcube_server.py` + `multiplayer_gate.py:955` | `handleGATE` -> `economy.ApplyTank*` | match |
| `C304` | Enter solo PvE | `sixcube_server.py:1329` | `handleGATE` -> `battleMgr.StartPvEMatch` (`S1700`+`S1705`) | match |
| `C350,556,557,60002` | World Boss enter / UI / meta | `sixcube_server.py:997-1017` | `handleGATE` -> `SyncWorldBoss` / `DeliverWorldBossRewards` / `StartWorldBossMatch` | match |
| `C501,503,510,514` | Battle inputs | `sixcube_server.py:1876` | `handleGATE` -> `battleMgr.SubmitPlayerInput` | match |
| `C558` | Solo PvE best-record query | `sixcube_server.py:1319` | `handleGATE` -> `S1516` / `S1501` | match |
| `C608` | `RequestOutHall` | `sixcube_server.py:1975` (`pass`) | `default: return nil` | match (intentional no-op) |
| `C60000` | `MsgCMailV1Request` | `sixcube_server.py:977` | `handleGATE` -> `economy.HandleMailV1` | match |
| `C60004` | `economy_actions` (`sell`/`dismantle`/`feed`) | `sixcube_server.py:953` | `handleGATE` -> `economy.HandleEconomyV1` | match |
| `C60008` | `MsgCShopV1Request` | `sixcube_server.py:962` | `handleGATE` -> `economy.HandleShopV1` | match |

## Findings

| # | Severity | Area | Python behaviour | Go behaviour | Fix |
|---|---|---|---|---|---|
| 1 | High | `C60004` | `sixcube_server.py:953` routes `C60004` to `economy_actions.apply` after `C165`. | Wired `case economy.MsgCEconomyV1Request:` in `handler.go` behind `isFinalSynced` + `isProfileRestrictedForEconomy`. | Fixed & verified via WebSocket E2E test. |
| 2 | High | `C78`, `C304`, `C350`, `C556`, `C557`, `C60002` | Python routes solo PvE (`C304`), World Boss (`C350`, `C556`, `C557`, `C60002`), and PvE stamina (`C78`). | Wired all six opcodes in `handler.go` backed by `battle.BuyPvEStamina`, `SyncWorldBoss`, `DeliverWorldBossRewards`, `StartWorldBossMatch`, and `StartPvEMatch`. | Fixed & verified via `TestLobbyWorldBossAndBuyThewEndToEnd` and `TestLobbySoloPvEC304EndToEnd`. |
| 3 | Medium | Selection lock guard & room refresh (`C203/204/207/210`, `C153`, `C156-159,166`) | `multiplayer_gate.py:955` blocks `C203/204/207/210` once locked/expired; `sixcube_server.py:1048,1107` refreshes room state/sends `S1711` on `C153`/booster changes. | Enforces `isSelectionLockedOrExpired`, allows boosters in waiting rooms, and calls `notifyRoomProfileChanged`. | Fixed & verified. |
| 4 | Medium | `C558` & Guild `70,71,671,673-676` & `C165` barrier | `C558` returns `S1516`; `guilds.py` handles deferred guild IDs; `C60004`/`C60008` require `C165` (`boss_ready`). | Wired `558`, `70,71,671,673-676`, and `finalSyncs` tracking (`setFinalSynced` at `C165`, cleared on disconnect). | Fixed & verified. |

## Function map

| Python | Go | Status | Notes |
|---|---|---|---|
| `sixcube_server._handle` AUTH/GATE/CHAT | `handler.go::HandleFrame`, `handleAUTH`, `handleGATE`, `handleCHAT` | match | All AUTH/GATE/CHAT opcodes including `C78`, `C304`, `C350`, `C556`, `C557`, `C558`, `C60002`, `C60004` wired. |
| `characters.for_username` + `starter_appearance` | `starter.go::EnsureProfile`, `EnsureProfileInTx` | match | Atomic starter profile, 3 tanks, Ash `2801001`, ledger entries. |
| `character_rename.apply` | `handler.go::handleCharacterRename` | match | NFC, rune limit 1..12, padding validation, `WithTx`. |
| `player_settings.save/snapshot` | `handler.go` (`C79/C88`) + `templates.go` (`BuildC56Batch`) | match | Preserves `skillSlot: [10,1,2,4]` default and saved overrides. |
| `sixcube_server._template_batch` | `templates.go::BuildC56Batch`, `BuildC72Batch`, `BuildC165Batch`, `BuildS1016Frame` | match | Skips `1003`/`1303`; syncs container 7 after container 4; patches `MilitaryStar` & currencies. |

## Cross-package callers/callees audit

- `wsbridge.Handler` and `tcpbridge.Server` dispatch validated Sixcube frames into `lobby.Service.HandleFrame`; no unwired opcodes remain.
- `C60004`/`C60008` silently no-op before `C165` (`isFinalSynced`), matching `sixcube_server.py`. `connMu` is never held across `cs.Send`, `roomHub.*`, or `battleMgr.*` calls.

## Known Python bugs ported faithfully

- `C608` (`RequestOutHall`) is an intentional no-op (`pass` in `sixcube_server.py:1975`).
- `C75` rename allows waiting room (`PhaseWaiting`) and only blocks `PhaseSelecting`/`PhaseLoading`/`PhaseBattle`, matching `character_rename.py:40`.

## Python-oracle verification

- Verified `S1516` (`C558` map `304`), `C78` -> `S1027`+`S1039`, `C60002` -> `S1951`+`S1952`+`S60003`, `C350` -> `S1705`, `C304` -> `S1700`+`S1705`, `C60004`, and `C51/C52/C54/C56/C72/C165/C61/C79/C88` via live WebSocket E2E tests.

## Tests added / run

- `TestEconomyV1C60004AndLobbyGuardsE2EOverWebSocket`, `TestLobbyWorldBossAndBuyThewEndToEnd`, `TestLobbySoloPvEC304EndToEnd`, and all rooms/reconnect integration tests in `server-go/internal/app/lobby/`.
- Ran `cd server-go && go test -race -count=1 ./internal/app/lobby/...` -> PASS.
