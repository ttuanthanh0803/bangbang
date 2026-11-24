# Parity review: launcher

- Python: `server/launcher.py`
- Go: `server-go/cmd/bangbang-server/main.go`, `server-go/internal/bootstrap/bootstrap.go`
- Date: 2026-11-24
- Status: verified

## Findings

No Go logic bugs found. `server-go/cmd/bangbang-server/main.go` and `server-go/internal/bootstrap/bootstrap.go` cleanly implement Go process bootstrap, HTTP/WS/TCP/Policy/pprof listener setup, dependency wiring, and graceful shutdown.

Note on architectural scope: Python's `server/launcher.py` is a desktop portable launcher (`flock` single-instance lock, `ready.json`, `webbrowser.open`, SQLite `PRAGMA quick_check`, C++ combat init, and spawning `http_server.py`), whereas `bangbang-server` is a standalone server process using PostgreSQL and `config.Load` (CLI flags + env vars). Within that server bootstrap scope, defaults (`127.0.0.1:19083` HTTP, `49119` Sixcube TCP, `info`/configurable log level, `admin_buff.key` path) and lifecycle/health wiring match.

## Function map

| Python (`server/launcher.py`) | Go (`cmd/bangbang-server/main.go`, `internal/bootstrap/bootstrap.go`) | Notes |
| --- | --- | --- |
| `main` (CLI/env parsing, signal/exit) | `cmd/bangbang-server/main.go:main` | Loads `config.Load(os.Args[1:], os.Getenv)`, sets `slog` handler, `signal.NotifyContext` (`SIGINT`, `SIGTERM`), calls `bootstrap.Run`. |
| `main` (startup, `app.main()`, `finally` cleanup) | `bootstrap.Run(ctx, opts)` | Validates config, loads `gamedata.Catalog`, opens `net.Listen` listeners (HTTP, Sixcube TCP, Flash policy, optional pprof), opens/migrates `pgxpool.Pool`, wires services, runs `errgroup`, performs ordered graceful shutdown. |
| `available_port` / `project_lock` / `open_pages` / `when_ready` | N/A (desktop launcher only) | Standalone server binds configured ports (or `:0` ephemeral) directly without `flock` or browser launch. |

## Cross-package callers/callees audit

- **Callers**: `server-go/cmd/bangbang-server/main.go` and `server-go/internal/bootstrap/bootstrap_test.go` call `bootstrap.Run`.
- **Callees & Wiring**:
  - `config.Load`, `config.ParseLogLevel`, `cfg.Validate()`, `cfg.EffectiveAdvertiseHost()` (`internal/config`).
  - `gamedata.Load(cfg.DataDir)` (`internal/gamedata`).
  - `pgstore.MigrateUp`, `pgstore.Open` (`internal/store/postgres`).
  - `auth.NewService` with `OnUserRegistered` -> `lobby.EnsureProfileInTx` (`internal/app/auth`, `internal/app/lobby`).
  - `lobby.NewService`, `lobbySvc.SetSessionCleanupRegistrar` (routing to `tcpServer.RegisterCleanup` or `wsHandler.RegisterCleanup`), `lobbySvc.SweepRooms` (250ms ticker), `lobbySvc.Close()`.
  - `wsbridge.NewHandler`, `wsHandler.CloseAll()`.
  - `tcpbridge.NewServer`, `tcpServer.Serve`, `tcpServer.CloseAll()`, `tcpbridge.ServePolicy`.
  - `economy.LoadOrCreateAdminKey` (`internal/app/economy`).
  - `httpserver.NewMux` wrapped by `httpserver.WrapWithHardening` (`internal/transport/httpserver`), with `StartedAt` using injected `clock.Clock`.
- **Shutdown ordering**: Stops `policyLn` & `tcpLn` -> `tcpServer.CloseAll()` & `wsHandler.CloseAll()` -> `lobbySvc.Close()` -> `srv.Shutdown` & `pprofSrv.Shutdown` -> `pool.Close()` (only if `ownedPool`). Early listener/DB errors release all previously opened listeners and pools.

## Python-oracle verification

- **Layer 1 (Entry & Wire)**: Default ports (`19083` HTTP, `49119` Sixcube TCP, `41843` policy) and bind host (`127.0.0.1`) match `server/config.py` `DEFAULT_CONFIG`; `pprof` is restricted to loopback in `config.Validate()`.
- **Layer 2 (Contract & Dispatch)**: Error paths during startup cleanly close previously acquired `ln`, `tcpLn`, `policyLn`, and `ownedPool`. `http.Server` sets `ReadHeaderTimeout: 5 * time.Second`.
- **Layer 3 (State & Timing)**: `StartedAt` uses injected `clock.Clock` (`clk.Since(startedAt).Milliseconds()`). `errgroup.WithContext(ctx)` propagates listener errors to trigger graceful shutdown; `srv.Shutdown` / `pprofSrv.Shutdown` use `cfg.ShutdownTimeout` with fallback to `.Close()`.
- **Layer 4 (Outbound & Wiring)**: `OnReady` fires after listeners bind; `WrapWithHardening` is wired around `httpserver.NewMux`; `OnUserRegistered` and `SetSessionCleanupRegistrar` hooks are wired when `pool != nil`.

## Tests added / run

- Ran `cd server-go && go test -v ./cmd/bangbang-server/... ./internal/bootstrap/...`:
  - `TestBootstrapHealthAndGracefulShutdown`: PASS (0.00s) — verifies `/health` JSON (`ok`, `service`, `storage`, `instance`, `uptime_ms` via `clock.NewFake`), `X-Content-Type-Options: nosniff` hardening header, `/healthz`, `/readyz`, `/metrics`, and clean context cancellation shutdown.
  - `TestBootstrapLoadsRealGamedata`: PASS (0.60s) — verifies loading real `../data` gamedata (`gamedata_tables == 98`) and clean shutdown.
  - `cmd/bangbang-server`: `[no test files]` (thin CLI entrypoint delegating to `config.Load` and `bootstrap.Run`).
