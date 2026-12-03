# Parity review: skin_effects

- Python: `server/domain/battle/skin_effects.py`, `server/app/economy/skin_catalog_overrides.py`, `server/app/economy/skin_catalog_m34.py`, `server/app/economy/skin_catalog_m35.py`, `server/app/economy/tank_skins.py`
- Go: `server-go/internal/domain/arena/skin_effects.go`, `server-go/internal/domain/arena/skin_effects_test.go`, `server-go/internal/app/battle/manager.go`, `server-go/internal/app/battle/shared.go`, `server-go/internal/app/economy/tank_progression.go`, `server-go/internal/gamedata/catalog.go`
- Guideline: `docs/agents/parity-bug-hunting.md`
- Date: 2026-11-24
- Recommended Status: `verified`

## Findings

| # | Severity | Area | Python behaviour | Go behaviour | Fix |
|---|---|---|---|---|---|
| 1 | High | In-match `present_packets` & `translate_packets` (`skin_effects.py`) | `skin_effects.present_packets(packets, state, arena, viewer)` runs `team_space_cooldowns`, `immediate_positions`, and `translate_packets` on outbound combat packets (`1564`, `1558`, `1556` incl. minion `20007` buff `335321` caster `3000->owner`, `1572`, `1579`, `1583`, `1550`, `1551`, `1552`) in `sixcube_server.py` and `multiplayer_battle.py`. | `arena.PresentPackets` and `arena.TranslateSkinPackets` are now implemented in `server-go/internal/domain/arena/skin_effects.go` and wired into all 5 outbound/snapshot/reconnect pipelines in `server-go/internal/app/battle/manager.go` and `server-go/internal/app/battle/shared.go`. | Fixed in `skin_effects.go`, `manager.go`, and `shared.go`; verified with Python `struct.pack` golden vectors in `skin_effects_test.go`. |
| 2 | Low | `C207` selection lock guard (`lobby/handler.go`) | `multiplayer_gate.py:955` rejects `C207` once selection is locked or `selection_remaining_ms <= 0`. | `handler.go` only checked `inBattle`, allowing skin changes while locked or in `PhaseLoading`. | Fixed `handler.go` + `rooms_bridge.go` (`isSelectionLockedOrExpired`) to block `C207` when locked/expired/`PhaseLoading`/`PhaseBattle`, and refresh `roomHub` peer when mutated in waiting/unlocked-selecting. |
| 3 | Info | Lobby `skinEffectSupported` (`tank_progression.go`) | `skin_catalog_overrides.py`, `m34`, `m35` unlock 14 exact `(tank, ext) -> item` overrides, block `(10000052,10701)`, `(10000074,10701)`, `(10000078,10648)`, map `2907415 -> 3007415`, and validate `skin_effect_maps`. | `tank_progression.go:398-491` matches all 14 `approvedOverrideSkinItems`, 3 `blockedSkinExts`, `2907415 -> 3007415`, and `skin_effect_maps.json` tank ownership checks. | Verified against `data/bangbang.sqlite3` (`skin_support_phase1`: 309 ready + 8 overrides/blocks) and `data/gamedata/static/skin_effect_maps.json` (94 maps). |

## Function map

| Python | Go | Status | Notes |
|---|---|---|---|
| `skin_effects.preload` | `gamedata/catalog.go::SkinEffectMaps` + `arena/skin_effects.go::ParseSkinEffectMaps` + `tank_progression.go::skinEffectSupported` | match | Loads `skin_effect_maps.json`, caches parsed `SkinEffectTable` per `*gamedata.Catalog`, and validates `tankID` + override/block tables in `ApplyTankSkin`. |
| `skin_effects.present_packets` | `arena/skin_effects.go::PresentPackets` | match | Runs `TeamSpaceCooldowns`, `ImmediatePositions`, and `TranslateSkinPackets` in exact Python order; wired into `manager.go` and `shared.go`. |
| `skin_effects.translate_packets` | `arena/skin_effects.go::TranslateSkinPackets` | match | Translates `1564`, `1558`, `1556` (including Minion `20007` buff `335321` caster `3000 -> owner`), `1572`, `1579`, `1583`, `1550`, `1551`, `1552`, and `owned_npc` propagation from `a.ActorsInOrder()` and `1556` spawn packets. |
| `tank_skins.apply` + `skin_catalog_overrides` | `tank_progression.go::ApplyTankSkin` | match | Verified `level-look:*`, `2907415->3007415`, `approvedOverrideSkinItems`, `blockedSkinExts`, `S1151` + `0x0a`. |

## Cross-package callers/callees audit

- Callers / wiring:
  - Lobby `C207` (`MsgCTankSkin`) is wired in `handler.go` -> `economy.ApplyTankSkin` and blocked during locked prebattle/`PhaseLoading`/`PhaseBattle` via `isSelectionLockedOrExpired`.
  - In-match `arena.PresentPackets` is wired into all 5 battle outbound/snapshot/reconnect pipelines: `battle/manager.go` (`StartSoloMatch` `OnPackets`) and `battle/shared.go` (`InitialSnapshotFor`, `StartSharedMatch` `OnPackets`, solo `Reconnect`, and shared `Reconnect`).
- Shared helpers / lifecycle hook order / no-op side-effects:
  - `PresentPackets` runs `TeamSpaceCooldowns` -> `ImmediatePositions` -> `TranslateSkinPackets` without mutating input `Packet.Payload` slices in place.
  - `TranslateSkinPackets` verifies `spec.Tank == info.TankID` before applying any skin table, and skips translation cleanly when no fighter has a matching equipped skin.
  - `ApplyTankSkin` uses `WithTx` and updates both `garage_tanks` and `profiles` when the modified tank is selected; rejects `life_time != 0` and unsupported exteriors before any DB write.
- Concurrency (`-race` / tx):
  - `Catalog.SkinEffectMaps()` returns a defensive copy; `catalogSkinEffectTable` caches parsed `SkinEffectTable` per `*gamedata.Catalog` under `sync.RWMutex`; `TranslateSkinPackets` clones payload bytes before mutation; `ApplyTankSkin` runs inside Postgres transaction (`TestTankUpgradeSkinHaloE2E`).

## Known Python bugs ported faithfully

- `2907415` (Fire Dance for tank `10000074`) remaps raw `iReuseB=10701` to virtual exterior `3007415` in `ApplyTankSkin`, keeping Pumpkin `10701` blocked on `10000052` and `10000074`.
- Invalid `C207` requests emit `S1501` (`SystemTip` 3997) instead of `S1153` because Flash `S1153` only handles upgrade/strengthen failures.
- Minion `20007` device snapshots in `S1556` store `casterId=3000` on self-visual buff `335321`; `TranslateSkinPackets` remaps `caster=3000` to `owner` for translation without altering saved/protocol fields.

## Python-oracle verification

- Generated exact `struct.pack` + `skin_effects.translate_packets` hex golden vectors from `server/domain/battle/skin_effects.py` against `data/gamedata/static/skin_effect_maps.json` and asserted byte-for-byte `bytes.Equal` in `TestTranslateSkinPacketsPythonGoldenVectors` across `1564`, `1558`, `1556` (NPC `20007` + buff `335321` caster `3000->owner` + scene `335301`), `1572`, `1579`, `1583`, `1550`, `1551`, `1552`, and `owned_npc` propagation.
- Verified `PresentPackets` end-to-end (`TeamSpaceCooldowns` + `ImmediatePositions` + `TranslateSkinPackets`) in `TestPresentPacketsPipeline`.
- Cross-checked `data/bangbang.sqlite3` (`skin_support_phase1`: 309 `ready` + 8 held entries) and `data/gamedata/static/skin_effect_maps.json` (94 maps) against `tank_progression.go` (`approvedOverrideSkinItems` and `blockedSkinExts`): 100% alignment on lobby skin eligibility.
- Verified `TestTankUpgradeSkinHaloE2E` and `TestEconomyV1C60004AndLobbyGuardsE2EOverWebSocket` (C207 blocked after `C614` lock).

## Tests added / run

- Added `server-go/internal/domain/arena/skin_effects_test.go`:
  - `TestTranslateSkinPacketsPythonGoldenVectors`
  - `TestTranslateSkinPacketsTankMismatchAndNoop`
  - `TestPresentPacketsPipeline`
- Command run: `cd /opt/project/BangBang_Offline/server-go && go build ./internal/domain/arena/... ./internal/app/battle/... && go test -race -count=1 ./internal/domain/arena/... ./internal/app/battle/...` -> PASS.
- Previously run: `C207` post-lock rejection in `TestEconomyV1C60004AndLobbyGuardsE2EOverWebSocket`, `TestTankUpgradeSkinHaloE2E`, `TestProgressionGoldenParity` (`go test -race -count=1 -v ./internal/app/economy/... ./internal/app/lobby/...` -> PASS).
