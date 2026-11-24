# Parity review: lobby_characters

- Python: `server/app/lobby/characters.py`, `server/app/lobby/character_info.py`, `server/app/lobby/character_rename.py`, `server/app/lobby/starter_appearance.py`
- Go: `server-go/internal/app/lobby/starter.go`, `server-go/internal/app/lobby/templates.go`, `server-go/internal/app/lobby/handler.go` (and `server-go/internal/transport/httpserver/capi.go` for HTTP inspection)
- Guideline: `docs/agents/parity-bug-hunting.md`
- Date: 2026-11-24
- Recommended Status: `verified`

## Findings

| # | Severity | Area | Python behaviour | Go behaviour | Fix |
|---|---|---|---|---|---|
| 1 | Info | `character_info.py` rank HTTP routes (`capi.go:150-166`) | `observechar.php` inspects profile/garage/companion; `ctoppowertanklist.php` returns `[]`; `crankquery.php`/`ccharrankquery.php`/`crankstatus.php` query ranked/military lists. | `httpserver/capi.go` implements `observechar.php` and `ctoppowertanklist.php` (`[]`), while rank query HTTP routes return empty defaults (tracked under `http_transport`). | No Go change needed in `lobby/`; documented for traceability. |

## Function map

| Python | Go | Status | Notes |
|---|---|---|---|
| `characters.for_username`, `starter_appearance.new_item` | `starter.go::EnsureProfile`, `EnsureProfileInTx` | match | Atomically creates starter profile, 3 starter tanks, Ash `2801001` in closet container 4 (`ext_flag=32`), and `starter_grant` ledger entries (`gold`, `silver`, `voucher`). |
| `characters.login` / `bind` / `acquire` | `handler.go` (`MsgCLogin`, `MsgCBind`) | match | Validates session token, allocates 32-bit `gameToken`, enforces single-session `registry.Acquire` lock, sends `S1004`/`S1005`. |
| `characters.validate_enter` | `handler.go::validateEnterWorld` | match | Accepts `acctID == 0` or `acctID == profileID` while requiring exact `char_uuid` match. |
| `characters.login_payload(1005/1016)` | `templates.go::BuildC56Batch`, `BuildS1016Frame`, `patchCharacterData1016` | match | Patches `ProfileID`, `Sex`, `Level`, `Avatar`, `DecorateID`, `bonusSlots`, `militaryStar`, `Name`, `CharUuid`, and 6 int32-clamped currencies. |
| `character_rename.request` / `apply` | `handler.go::handleCharacterRename` | match | NFC normalization + trim, 1..12 UTF-8 runes, rejects control chars and `<>&`, checks `sex == 0` and 8-byte zero padding, checks battle/prebattle phase, idempotent same-name retry without consuming card `2600002`, atomic `FOR UPDATE` + case-insensitive uniqueness check. |
| `character_info.inspect` (`observechar.php`) | `httpserver/capi.go::observeCharacter` | match | Public profile + garage + companion booster (`booster_tid` etc. or `null`) + `char_tank: []` when missing. |

## Cross-package callers/callees audit

- Callers / wiring: `handler.go` dispatches `MsgCLogin`, `MsgCBind`, `MsgCEnterWorld`, `MsgCClientReady`, `MsgCFinalSync`, `MsgCRenameCharacter` (`C75`) directly. `EnsureProfile` is invoked on auth/bind and `BuffProfileAll91Tanks` is wired to loopback `/api/admin/buff-91`.
- Shared helpers / lifecycle hook order / no-op side-effects: `handleCharacterRename` runs `GetProfileForUpdate` + `CheckProfileNameExists` + card consumption + `UpdateProfileName` in a single `pgstore.WithTx` transaction, then refreshes `roomHub` peer/waiting seat outside the DB tx.
- Concurrency (`-race` / tx): Duplicate concurrent `EnsureProfile` handles Postgres `23505` unique violation cleanly; `handleCharacterRename` prevents double-spend of rename cards on retries.

## Known Python bugs ported faithfully

- `validateEnterWorld` permits `acctID == 0` because the native Flash `GameTool.requestEnterWorld` leaves `m_accountId` at its default `0`.
- `character_rename` checks `len(payload) - end in (0, (-(6 + end)) % 8)` with all-zero padding bytes, ported identically in `handler.go:978-982`.

## Python-oracle verification

- Verified `C75` rename with Python `struct.pack` NFD payload (`050041cc816e6800000000` for `"A\u0301nh"`) normalizes to NFC `"Ánh"`, consumes 1 card (`2600002`), and idempotent retry consumes 0 cards in `TestCharactersAndSettingsOracleParity` (note: `handler.go` accepts 8-byte zero-padding, while `wsbridge/guard.go:840` enforces `r.Remaining() == 0`).
- Verified starter Ash `2801001` (`ext_flag=32`, container 4) and `S1005`/`S1016` bootstrap in `TestCharactersAndSettingsOracleParity` and `TestFullLobbyE2ERegisterLoginAuthGateChatAdminBuffAndLogoutPush`.

## Tests added / run

- Added `TestCharactersAndSettingsOracleParity` in `server-go/internal/app/lobby/lobby_integration_test.go`.
- Executed `cd server-go && go test -race -count=1 ./internal/app/lobby/...`.
