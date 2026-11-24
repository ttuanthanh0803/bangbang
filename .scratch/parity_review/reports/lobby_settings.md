# Parity review: lobby_settings

- Python: `server/app/lobby/player_settings.py`, `server/app/lobby/display_locale.py`, `server/app/lobby/capi.py`
- Go: `server-go/internal/app/lobby/handler.go`, `server-go/internal/app/lobby/templates.go` (and `server-go/internal/transport/httpserver/capi.go` for CAPI HTTP)
- Guideline: `docs/agents/parity-bug-hunting.md`
- Date: 2026-11-24
- Recommended Status: `verified`

## Findings

| # | Severity | Area | Python behaviour | Go behaviour | Fix |
|---|---|---|---|---|---|
| 1 | Info | `display_locale.py` (HTML5 M31 locale) | Reads `WWW_DIR/html5/m81331_locale_catalog.json` for legacy HTML5 client. | Per ADR-0009, HTML5 legacy is frozen; Flash client is the active target and static assets are served by `httpserver`. | No Go change needed; documented under ADR-0009. |

## Function map

| Python | Go | Status | Notes |
|---|---|---|---|
| `player_settings.save(79, payload)` | `handler.go` (`MsgCSaveSettingFlags`) | match | Reads `<I` uint32 flags, persists to `profile_settings`, replies `S1036` (`MsgSSettingFlags`) with `<I`. |
| `player_settings.save(88, payload)` | `handler.go` (`MsgCSaveCharOptions`), `wsbridge/guard.go:613` | match | Reads `<H` length (max 16384), validates UTF-8 JSON object, validates `skillSlot` and `keyBoardSet` are JSON arrays (rejecting `null`/non-array), persists JSON-encoded string, replies `S1047` (`MsgSCharOptions`). |
| `player_settings.snapshot` | `templates.go::buildBatch` (`MsgSSettingFlags`, `MsgSCharOptions`) | match | Uses saved `C79`/`C88` when present; defaults `C88` to `{"skillSlot":[10,1,2,4],"keyBoardSet":[]}` without writing a row. |
| `display_locale.item_name` | N/A (ADR-0009 frozen HTML5) | match | Static HTML5 locale catalog served directly if requested; Flash client uses native templates. |
| `capi.handle` | `httpserver/capi.go` | match | Serves `goodsshopquery.php`, `normalshopquery.php`, `ongamestart.php`, `getplayerlogins.php`, `svrlinelist.php`, `cgetopbulletininfo.php`, `getuseraward.php`, `cshopquery.php`, `ctankrentlist.php`, `cleaguelist.php`, and fallback `.php` JSON. |

## Cross-package callers/callees audit

- Callers / wiring: `handler.go` handles `MsgCSaveSettingFlags` (`C79`) and `MsgCSaveCharOptions` (`C88`) for bound GATE sessions; `templates.go::BuildC56Batch` emits `S1036` and `S1047` during login bootstrap (`MsgCEnterWorld`).
- Shared helpers / lifecycle hook order / no-op side-effects: `C88` validation rejects JSON `null` for `skillSlot`/`keyBoardSet` (`arr == nil`) while preserving explicit empty arrays `[]` (`arr != nil`), matching `player_settings.py:29-31` and `snapshot()` docstring.
- Concurrency (`-race` / tx): `UpsertProfileSetting` uses atomic Postgres `ON CONFLICT DO UPDATE`; `TestCharactersAndSettingsOracleParity` runs under `-race`.

## Known Python bugs ported faithfully

- `C88` stores `json.dumps(value)` (a JSON-encoded string inside `settings`/`profile_settings`), so `templates.go` unmarshals the outer JSON string before writing `WritePString(raw)` for `S1047`.

## Python-oracle verification

- Exact Python `struct.pack` byte checks in `TestCharactersAndSettingsOracleParity`:
  - `C79` -> `S1036` (`05010000` for `0x00000105`).
  - `C88` -> `S1047` (`29007b22736b696c6c536c6f74223a5b31302c312c322c345d2c226b6579426f617264536574223a5b5d7d`).
  - Rejection of `{"skillSlot":null,"keyBoardSet":[]}` via `wsbridge` + `handler.go` validation.
- HTTP `/capi/onGameStart.php`, `/goodsshopquery.php` verified in `TestFullLobbyE2ERegisterLoginAuthGateChatAdminBuffAndLogoutPush`.

## Tests added / run

- Added `TestCharactersAndSettingsOracleParity` in `server-go/internal/app/lobby/lobby_integration_test.go`.
- Executed `cd server-go && go test -race -count=1 ./internal/app/lobby/...`.
