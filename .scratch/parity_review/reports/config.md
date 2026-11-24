# Parity review: config

- Python: `server/config.py`
- Go: `server-go/internal/config/config.go`
- Date: 2026-11-24
- Status: verified

## Findings

No Go logic bugs found in `server-go/internal/config/config.go`.

- **Layer 1 (Entry & Wire)**: `Load(args, getenv)` parses CLI flags and `BB_*` environment variables with precedence `CLI flags > env vars > defaults`. Port ranges (`[0, 65535]`), durations, booleans (`parseBool` supporting `yes`/`no` in addition to `strconv.ParseBool`), and optional URLs (`normalizeOptionalURL` stripping trailing `/` and mapping `""`/`"off"`/`"none"`/`"disabled"` to `""`) match Python's `http_server.py` normalization.
- **Layer 2 (Contract & Dispatch)**: `Validate()` checks non-empty `Bind`, port bounds `[0, 65535]`, positive `DBMaxConns` and `ShutdownTimeout`, valid `ParseLogLevel`, loopback-only `PprofAddr` (`127.0.0.1`, `localhost`, `::1`), `AdminKeyFile` requiring `EnableAdminBuff`, and `http`/`https` schemes for `AssetR2URL` / `AssetFallbackURL`.
- **Layer 3 (State & Timing)**: `Config` is an immutable value type. `EffectiveAdvertiseHost()` mirrors Python `sixcube_server._advertise_host()` by auto-detecting the outbound LAN IP via UDP dial (`1.1.1.1:80`, 500ms timeout) when `TCPBind` is `0.0.0.0` or `::` and `AdvertiseHost` is unset/loopback/wildcard.
- **Layer 4 (Outbound & Wiring)**: Every field of `config.Config` is consumed in `cmd/bangbang-server/main.go` and `internal/bootstrap/bootstrap.go` (no dead fields or orphaned helpers).
- **Intentional Go divergences (non-bugs)**:
  - `Defaults().LogLevel` is `"info"` (Python `ServerConfig.log_level` is `'WARNING'`).
  - `Defaults().AssetFallbackURL` is `""` (Python `http_server.py` defaults `BB_ASSET_FALLBACK_URL` to `'https://netzone.id.vn'`), explicitly verified as disabled-by-default in `TestLoadDefaults`.
  - Go adds PostgreSQL pool, `TCPBind`, `PolicyPort`, `SecureCookies`, `EnableAdminBuff`, `PprofAddr`, `ShutdownTimeout`, and `SkipGamedata` settings for the Go runtime.

## Function map

| Python symbol | Go symbol | Status | Notes |
| --- | --- | --- | --- |
| `ServerConfig` / `DEFAULT_CONFIG` (`server/config.py`) | `Config` / `Defaults()` (`config.go`) | Parity | Core bind/ports match (`127.0.0.1:19083`, TCP `49119`, policy `41843`); `LogLevel` `"info"` & `AssetFallbackURL` `""` intentional |
| `sixcube_server._advertise_host()` / `_detect_lan_ip()` | `(Config).EffectiveAdvertiseHost()` | Parity | Auto-detects LAN IP via UDP `1.1.1.1:80` when `TCPBind` is wildcard |
| `http_server._normalize_optional_url()` | `normalizeOptionalURL()` | Parity | Trims whitespace/trailing `/` and maps `""`/`off`/`none`/`disabled` to `""` |
| `http_server.py` env bool parsing | `parseBool()` | Parity | Accepts `yes`/`no` plus `strconv.ParseBool` (`1`/`0`/`true`/`false`/`t`/`f`) |
| `argparse` + `os.environ` (`launcher.py`, `http_server.py`) | `Load()`, `applyEnv()`, `Validate()` | Parity | Precedence: CLI flags > env vars > defaults |
| `logging` level mapping | `ParseLogLevel()` | Parity | Supports `debug`, `info`, `warn`/`warning`, `error` |
| — | `(Config).Addr()`, `validateOptionalHTTPURL()`, `isLoopbackHost()` | Go-only | Transport/validation helpers wired in `bootstrap.go` |

## Cross-package callers/callees audit

- **Callers**:
  - `server-go/cmd/bangbang-server/main.go`: calls `config.Load(os.Args[1:], os.Getenv)` and `config.ParseLogLevel(cfg.LogLevel)`.
  - `server-go/internal/bootstrap/bootstrap.go`: calls `cfg.Validate()`, `cfg.Addr()`, `cfg.EffectiveAdvertiseHost()`, and reads all remaining `Config` fields (`Bind`, `HTTPPort`, `TCPBind`, `TCPPort`, `PolicyPort`, `LaunchID`, `DataDir`, `WWWDir`, `AssetR2URL`, `AssetPreferR2`, `AssetFallbackURL`, `AssetCacheFallback`, `DatabaseURL`, `DBMaxConns`, `DBMaxConnLifetime`, `DBMaxConnIdleTime`, `SecureCookies`, `EnableAdminBuff`, `AdminKeyFile`, `PprofAddr`, `ShutdownTimeout`, `SkipGamedata`).
  - `server-go/internal/bootstrap/bootstrap_test.go`: constructs `config.Config` for bootstrap integration tests.
- **Callees**: Standard library only (`errors`, `flag`, `fmt`, `io`, `log/slog`, `net`, `net/url`, `strconv`, `strings`, `time`).

## Python-oracle verification

- Verified against `server/config.py`, `server/adapters/http/http_server.py` (lines 47–70, 272), `server/adapters/tcp/sixcube_server.py` (lines 140–159), `server/adapters/tcp/policy.py` (line 57), and `server/launcher.py` (lines 73–94, 125–128).
- `TestLoadDefaults`, `TestLoadPrecedenceFlagsOverEnv`, `TestLoadValidationErrors` (13 subtests), `TestLoopbackPprofAccepted`, and `TestPythonEnvNormalizationParity` in `config_test.go` verify defaults, precedence, validation, and Python env normalization parity.

## Tests added / run

- Read-only audit; no files modified or tests added.
- Executed `go test -v ./internal/config/...`: all 5 top-level tests (and 13 subtests) passed (`PASS ok github.com/bangbang/server-go/internal/config 0.002s`).
