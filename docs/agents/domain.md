# Domain Docs & Production Rules

How engineering agents should consume `BangBang_Offline`'s domain docs and enforce production standards across the Python Oracle (`server/`) and Go server (`server-go/`).

## Before exploring, read these

- **`GLOSSARY.md`** at the repo root: defines canonical game/server terms so code, issues, and tests stay consistent.
- **`docs/adr/`**: architectural decision records (`0001`–`0008`) governing Go migration, PostgreSQL, HTML5-only WS, in-memory arenas, tiered parity, XML/static-bundle gamedata, single-process topology, and security exceptions.
- **`.scratch/go-migration/spec.md`**: master architecture spec and M0–M7 milestones.

## File structure

Single-context repo layout:

```
/
├── GLOSSARY.md
├── docs/
│   ├── adr/                       ← 0001..0008 architectural decisions
│   └── agents/                    ← Domain rules, issue-tracker, triage-labels
├── .scratch/go-migration/         ← Migration spec & M0–M7 milestone tickets
├── tools/golden_capture/          ← Python Oracle harness & baseline benchmark
├── server/                        ← Python game server (read-only Oracle for diff tests)
├── server-go/                     ← Target Go server (Hexagonal-lite + Actor Arenas)
│   └── testdata/golden/           ← Combat Observable State traces & protocol fixtures
├── data/                          ← SQLite DB (Python Oracle only), xmlpack/*.xml, gamedata/
└── www/                           ← HTML5 client & admin buff web UI
```

## Use the glossary's vocabulary

Name every concept (in issue titles, packages, types, and tests) with its canonical term in `GLOSSARY.md`: *Tank*, *Action*, *Arena*, *Bot AI*, *World Boss Round*, *Profile*, *World*, *Room*, *Match*, *Ledger*, *Sixcube Protocol*, *Session Lease*, *Reconnect Grace*, *Admin Buff*, *Gamedata*, *Oracle*, *Golden Trace*, *Observable State*, *Parity*.

## Flag ADR conflicts

If a change contradicts an existing ADR, surface it explicitly instead of silently overriding:

> _Contradicts ADR-0002 (PostgreSQL & player data reset), but worth reopening because…_

---

## Production Engineering Rules (Must Do / Do Not Do)

### 1. Architecture & Boundaries (`Hexagonal-lite` + Explicit DI)
- **Must do:** Enforce inward dependencies only: `transport -> session -> app -> domain`. Keep `internal/domain/` 100% pure Go.
- **Must do:** Inject dependencies (`context.Context`, `clock.Clock`, `*slog.Logger`, `*gamedata.Catalog`, `sqlc` queries) explicitly in `internal/bootstrap/`. Pass `profileID` via `SessionContext` or function parameters.
- **Do not:** Import `net/http`, `database/sql`, `pgx`, or WebSocket packages inside `internal/domain/`.
- **Do not:** Use package-level mutable globals, `init()` side effects, `ContextVar`-style thread-local state, or a YAGNI abstract `Repository` layer wrapping `sqlc` (ADR-0002).

### 2. Concurrency, Actors & Backpressure (2,000-CCU Standard)
- **Must do:** Run each `Arena` on one owning goroutine (`20ms` ticker + ms `container/heap`, zero mutexes inside combat) wrapped with `defer recover()` supervision so one room failure never crashes the server.
- **Must do:** Manage lifecycle with `signal.NotifyContext`, `errgroup`, and graceful shutdown (drain connections, flush match-end settlements, close DB pool).
- **Must do:** Bound each `ClientSession` `sendCh` by **total queued bytes (4MB)**; disconnect or flag `resync` on slow clients without ever blocking an `Arena` goroutine.
- **Must do:** Validate `SessionLease` against an in-memory session cache with immediate push-invalidation on logout or password reset.
- **Do not:** Call PostgreSQL from inside `Arena` (emit match-end events to `app/battle` instead), block `Arena` on socket I/O, or poll PostgreSQL every 5s per socket.

### 3. Combat Determinism, Parity & Deadlines
- **Must do:** Use `internal/pycompat` (`Round` half-to-even, `FloorDiv`, `Mod`, `OrderedMap`) and `cockroachdb/apd` (`prec=60`, `ROUND_HALF_UP`, reusing a scratch context per `Arena`) for `combatmath` (ADR-0005).
- **Must do:** Register every tank, buff, map, and mode timer in the `Arena` event heap or a registered `Deadline` type so `Arena.ShiftAll(deltaMs)` preserves all timers on pause; enforce via reflection tests.
- **Must do:** Build the 91 playable Tanks via `TankActor` + `TankBehavior` + embeddable `BaseBehavior` + type-safe per-tank state structs + capability interfaces (`StasisProvider`, `WaterWallProvider`, `ProjectileAbsorber`, `BorrowedKitHost`, `StatLoan`).
- **Must do:** Port gameplay rules faithfully and track discovered balance/logic bugs as separate issues fixed only after diff tests pass.
- **Do not:** Use `math.Round`, raw `time.Now()`/`time.Since()`, global `rand`, or Go `map` iteration inside `domain/` combat loops, or hardcode `if tankID == ...` inside `Arena`.

### 4. Persistence, Economy & Gamedata
- **Must do:** Use `pgx/v5` + `sqlc` + `goose` migrations with normalized relational tables; update currency atomically as `BIGINT` alongside an immutable `ledger` row in the same transaction.
- **Must do:** Check stamina/tickets + acquire an in-memory per-profile lock on match entry, and deduct stamina/tickets + commit rewards/ELO/PvE/World Boss in one idempotent transaction keyed by `match_id` at match end or leave (ADR-0004).
- **Must do:** Test DB queries and migrations against real PostgreSQL (`testcontainers`), and load all static `Gamedata` into immutable RAM at boot from `data/xmlpack/*.xml` + `data/gamedata/` verified by `manifest.sha256`.
- **Do not:** Use an ORM, concatenate raw SQL strings, write `worlds.state` JSON blobs, create `reserved_runs` refund tables, or depend on SQLite inside `server-go/` (ADR-0002, ADR-0006).

### 5. Security & Public-Server Hygiene (ADR-0003, ADR-0008)
- **Must do:** Serve HTML5 HTTP/HTTPS + WebSocket `/html5/ws` only, enforcing `Origin`, `SessionLease`, `ALLOWED_MESSAGES`, and strict M3/M4/M8 payload validators.
- **Must do:** Separate `POST /api/register` from `POST /api/login` using `argon2id`, per-IP/account rate limits, per-IP connection caps, and `HttpOnly`/`SameSite`/`Secure` cookies.
- **Must do:** Restrict `/admin/buff/` and opt-in `/debug/pprof` to `127.0.0.1` + key file, restrict `/api/bots/*` to practice/custom rooms, and sanitize static file paths against traversal.
- **Do not:** Implement Flash TCP `:49119` / Policy `:843`, auto-create accounts on `/api/login`, keep test account `'1'`, enable the `netzone.id.vn` proxy by default, or log passwords, tokens, cookies, or admin keys.

### 6. Oracle Integrity, Error Handling & Verification Gates
- **Must do:** Keep `server/` and `data/bangbang.sqlite3` untouched (tools/tests always operate on temporary DB copies).
- **Must do:** Wrap errors with context (`fmt.Errorf("...: %w", err)`), use structured `log/slog`, and handle every I/O, transaction, and socket write error explicitly.
- **Must do:** Pass `cd server-go && make check` (`go vet ./...`, `go test -race ./...`, `golangci-lint run ./...`), Deadline reflection tests, and Observable State diff tests before closing any Go ticket.
- **Do not:** Ignore returned errors (`_ = ...` on I/O/tx/closes), ship unvetted code with `-race` failures, or alter `server/` Oracle behavior to hide Go parity mismatches.
