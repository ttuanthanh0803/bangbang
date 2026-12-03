# Protocol Golden Fixtures (Ticket 03)

Golden request/response fixtures captured from the Python server (`http_server.py`, `html5_bridge.py`, `sixcube_server.py`) running on an isolated copy of `data/bangbang.sqlite3`.

## Fixture Files

1. `http_auth_health.json`
   - `GET /health`: status `200`, storage/schema/instance/acceleration payload.
   - `POST /api/login`:
     - `login_auto_register` (**ADR-0008 divergence**): Python auto-creates unknown accounts on `/api/login`; Go splits `POST /api/register`.
     - `login_wrong_password`: returns `success: false` with localized error message.
     - `login_invalid_length`: rejects `< 3` char username / `< 6` char password.
     - `login_test_account_1` (**ADR-0008 divergence**): Python permits test account `'1'`; Go removes it.
   - `POST /api/session`: `session_refresh_valid` (mints `<LOGIN_TOKEN>`) and `session_missing_cookie`.
   - `POST /api/logout`: clears `bb_web_session` cookie.

2. `ws_validation.json`
   - Handshake rejections: unauthenticated (`401`), bad `Origin` (`403`), invalid `role` (`400`).
   - In-band frame rejections: disallowed `msg_id` on `AUTH` (`C61` -> WS close `1008`), unbound/malformed `M3` payload on `GATE` (`C605` -> WS close `1008`).

3. `sixcube_auth_gate_chat.json`
   - `AUTH`: `C52` (with `curVersion`) -> `S903`; `C51` -> `S903`, `S901`, `S906`.
   - `GATE`: `C52` -> `S903`; `C54` -> `S1008`; `C56` -> CharData batch (`1005`, `1016`, `1023`, `1036`, `1047`, ...); `C72` -> Garage/Inventory batch (`1100`, `1150`, ...); `C165` -> Lobby completion + Guild (`S...`) + Mail + World Boss sync (`1951`/`1952`); `C61` -> `S1003` Ping.
   - `CHAT`: `C54` -> `S3500` (`0x0DAC`), `C60` heartbeat.

4. `lobby_shop_guild_mail.json`
   - `C607` (`RequestInHall`) -> `S1724` (`NotifyHallDisplayList`).
   - `C60008` (`NormalShop` status) -> `S60009`.
   - `C60000` (`OfflineMail` list) -> `S60001`.
   - `C662` (Guild list/search on unguilded profile) -> tip response.
   - `C88` (`PlayerSettings` save) -> `S1047`.

## Normalization Placeholders

Volatile per-run fields are normalized before comparison:
- `<LOGIN_TOKEN>`, `<SESSION_COOKIE>`, `<GAME_TOKEN>`, `<INSTANCE>`
- `<EPOCH_MS>`, `<EPOCH_SEC>`, `<NATIVE_PORT>`
- `1016`, `1023`, `1100`, `1150`, `1951`, `1952`: verified by `msg_id` and `byte_len` (because `characters` / `skin` UUIDs / World Boss timers vary per DB seed/run; Go compares decoded structures where appropriate).
