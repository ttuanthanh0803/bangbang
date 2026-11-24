# Parity review: http_transport

- Python: `server/adapters/http/http_server.py`, `server/adapters/http/html5_bridge.py`, `server/app/lobby/capi.py`, `server/app/lobby/character_info.py`, `server/app/lobby/guild_protocol.py`, `server/app/lobby/ranked_matches.py`
- Go: `server-go/internal/transport/httpserver/router.go`, `server-go/internal/transport/httpserver/assets.go`, `server-go/internal/transport/httpserver/auth.go`, `server-go/internal/transport/httpserver/bots.go`, `server-go/internal/transport/httpserver/capi.go`, `server-go/internal/transport/httpserver/hardening.go`, `server-go/internal/transport/httpserver/social_admin.go`
- Guideline: `docs/agents/parity-bug-hunting.md`
- Date: 2026-11-24
- Status: verified

## Findings

| # | Severity | Area | Python behaviour | Go behaviour | Fix |
|---|---|---|---|---|---|
| 1 | High | `httpserver/bots.go` (`/api/bots/get`, `/api/bots/save`) | Returns `"allies": []` / `"enemies": []` JSON arrays when empty (`www/bots.html:48` reads `.length`) | `bots.ValidateSetup` returned `nil` slices on empty `Allies`/`Enemies`, serializing `"allies": null` | Added `normalizeSetupSlices` in `bots.go` before persisting and before encoding JSON responses |
| 2 | High | `httpserver/router.go` + `social_admin.go` | `http_server.py` wires admin endpoints when `--enable-admin-buff` is set | `NewSocialAdminHandler` (`/admin/buff`, `/admin/accounts`, `/admin/accounts/{disable,enable,reset-password}`, `/admin/mail/send`) had no production caller | Added `Options.AdminKey` and mounted `NewSocialAdminHandler` routes in `router.go` when `EnableAdminBuff && Pool != nil && AdminKey != ""` |
| 3 | Medium | `httpserver/capi.go:observeCharacter` (`observechar.php`) | `character_info.py:_public_companion` populates `booster` object from `booster_profile.active` + container 5 item when equipped | Hardcoded `"booster": nil` unconditionally | Implemented `publicCompanion` querying `GetBoosterProfile` and `ListInventoryItemsByProfileAndContainer` |
| 4 | Medium | `httpserver/assets.go` (`PreferR2` & `HEAD .xml`) | `http_server.py:427` checks `ASSET_PREFER_R2` before local disk; `do_HEAD` omits body on `.xml` fallback | Always checked local disk before R2; `.xml` fallback wrote body on `HEAD` | Added `AssetPreferR2` to `Options`/`assetConfig` checked before `os.Stat`; skipped writing `.xml` body on `HEAD` with `Content-Length` |
| 5 | Low | `httpserver/social_admin.go` (`sort.Slice`, `nil` rows) & `auth.go` (`SetEscapeHTML`) | Deterministic sort & `ensure_ascii=False` JSON without HTML escaping, `[]` for empty lists | Used `sort.Slice` (lines 168, 207), `rows` could serialize as `null`, `json.NewEncoder` escaped HTML | Switched to `sort.SliceStable`, normalized `rows` to `[]economy.AdminAccountSummary{}`, set `enc.SetEscapeHTML(false)` in `writeJSON` |
| 6 | High | `httpserver/capi.go` (`crankquery.php`, `ccharrankquery.php`, `cchallengerankquery.php`, `crankstatus.php`) | `character_info.py` & `ranked_matches.py` serve military-star (`rt=11`) and ranked ELO (`rt=4`) leaderboards, pagination, self-rank, top-10 Challengers, and season status/history | Returned empty fallback schemas | Implemented `handleMilitaryRankHTTP` and `handleRankedHTTP` querying PostgreSQL (`profiles`, `garage_tanks`, `military_rank_stamps`, `rank_entries`, `rank_seasons`, `match_history`) using `sort.SliceStable` and exact JSON schemas |

## Function map

| Python | Go | Status | Notes |
|---|---|---|---|
| `http_server.Handler.do_GET` / `do_POST` / `do_HEAD` | `router.go:NewMux` | fixed | Preserves `/health`, `/api/*`, `/html5/ws`, `/capi*`, `*.php`, static `www/`, `/admin/buff/` CSP/Referrer-Policy, and `NewSocialAdminHandler` |
| `http_server.Handler._dynamic_flash_cub` | `assets.go:serveDynamicFlashCub` | match | Exact XML for `/rez/server.cub` and `/rez/serverList.cub`, respects `X-Forwarded-Proto` |
| `http_server.Handler._try_remote_asset` / `_proxy_from_r2` / `_proxy_from_fallback` | `assets.go:assetServer.ServeHTTP` | fixed | Added `PreferR2` before local disk, negative cache, atomic temp-file write, `HEAD .xml` fix |
| `http_server.Handler.do_POST` (`/api/login`, `/api/session`, `/api/logout`) | `auth.go:RegisterAuthRoutes` | fixed | Cookie `HttpOnly; SameSite=Lax`, `Secure` flag configurable, `SetEscapeHTML(false)` |
| `http_server.Handler.do_POST` (`/api/bots/get`, `/api/bots/save`) | `bots.go:RegisterBotSetupRoutes` | fixed | Cookie-authenticated, returns `setup`, `modes`, `tanks`, `ai_tanks`, normalizes `[]` vs `null` |
| `capi.handle`, `guild_protocol.http`, `character_info.http` (`observechar.php`, `crankquery.php`, `ccharrankquery.php`, `cchallengerankquery.php`, `crankstatus.php`) | `capi.go:handleCAPI`, `capi.go:handleMilitaryRankHTTP`, `capi.go:handleRankedHTTP`, `social_admin.go:handleGuildHTTP` | match | `/capi/*`, guild HTTP views, `goodsshopquery.php`, `normalshopquery.php`, `observechar.php` (with `booster`), `crankquery.php` (`rt=4,11`), `crankstatus.php`, `ccharrankquery.php`, and `cchallengerankquery.php` match Python |
| `admin_buff.py` (`protect_page`, `/admin/buff/`, `/api/admin/*`) | `router.go` (`isAdminPath`, `POST /api/admin/buff-91`) + `social_admin.go:NewSocialAdminHandler` | match | Loopback-only, `Cache-Control: no-store`, `Referrer-Policy: no-referrer`, `X-Frame-Options: DENY`, identical CSP |
| Go production hardening | `hardening.go:WrapWithHardening` | fixed | Wired via `bootstrap.go` (exposes `/healthz`, `/readyz`, `/metrics` + security headers) |

## Cross-package callers/callees audit

- Callers / wiring: `bootstrap.go` calls `httpserver.NewMux` and wraps it with `httpserver.WrapWithHardening`. `NewSocialAdminHandler` is wired into `router.go` when `EnableAdminBuff && Pool != nil && AdminKey != ""`. `handleCAPI` passes `pool`, `catalog`, and `clk` into `writeCharacterInfoResponse`, which dispatches to `handleMilitaryRankHTTP` and `handleRankedHTTP`.
- Stability / determinism: Replaced `sort.Slice` calls with `sort.SliceStable` and used `slices.SortStableFunc` for garage tank ordering; zero `math.Round` or `sort.Slice` hits remain in `httpserver/`.
- Concurrency: Tested with `go test -race`; `assetServer.negative` and `ipRateLimiter.buckets` are mutex-guarded, and ranked queries execute inside `pgstore.WithTx`.

## Known Python bugs ported faithfully

- `cguildinfo.php` and `cteaminfo.php` return HTTP 200 with empty body (`""`) and `Content-Type: application/json; charset=utf-8` when not found, matching `guild_protocol.py:512,519`.
- Missing `.xml` static paths return HTTP 200 with empty `<config><localDatas></localDatas></config>` XML, matching `http_server.py:442-453`.
- `/api/login` returns HTTP 200 even on invalid credentials (with `{"success": false}` and `Set-Cookie` clearing `bb_web_session`), matching `http_server.py:492`.
- `ccharrankquery.php` preserves the native `yestoday_rank` typo field name, and `crankquery.php?rt=11` omits profiles with zero garage tanks and treats missing/stale `military_rank_stamps` as `math.MaxInt64`, matching `character_info.py:_ranked`.

## Python-oracle verification

- Verified `observechar.php`, `crankquery.php?rt=11`, `crankquery.php?rt=4`, `ccharrankquery.php?rt=11`, `ccharrankquery.php?rt=4`, `cchallengerankquery.php`, `crankstatus.php`, `cguildlist.php`, `cguildjoinlist.php`, `cteamserverlist.php`, `cteammember.php`, `cguildinfo.php`, `cteaminfo.php`, `goodsshopquickquery.php`, `/rez/server.cub`, `/rez/serverList.cub`, and `/admin/buff/` headers against `http_server.py`, `capi.py`, `character_info.py`, `ranked_matches.py`, and `guild_protocol.py`.
- Verified `economy_shop_vectors.json` against `/capi/normalshopquery.php` and `/goodsshopquery.php`.

## Tests added / run

- Existing: `TestHTTPAuthRegisterLoginSessionLogout`, `TestHTTPShopQueriesMatchGolden`, `TestHardeningSecurityHeaders`, `TestHardeningRateLimitDeterministicClock`, `TestHardeningXForwardedForParsing`, `TestHardeningHealthzAndReadyz`, `TestHardeningMetricsPrometheusFormat`, `TestHardeningConcurrentRace`, `TestAssetServer*`, `TestDynamicFlashCubs`, `TestBotsEndpointsAuthValidationAndPersistence`, `TestSocialAdminLoopbackAndKeyGuard`, `TestGuildCAPIRoutes`.
- Added: `TestMilitaryRankLeaderboardAndSelfRank` and `TestRankedELOLeaderboardChallengerAndStatus` in `capi_test.go`, plus non-null `"allies":[]` check in `TestBotsEndpointsAuthValidationAndPersistence` (`bots_test.go`), `TestAssetServerPreferR2HeadXMLAndAdminHeaders` (`assets_test.go`), and `TestObserveCharBoosterAndNewMuxAdminWiring` (`social_admin_test.go`).
- Ran: `cd /opt/project/BangBang_Offline/server-go && gofmt -w internal/transport/httpserver/*.go && go build ./... && go test -race -count=1 ./internal/transport/httpserver/...` -> PASS.
