# Domain Docs & Production Rules

> **Active Project Direction (Flash-First, ADR-0009):** Chúng ta tập trung toàn bộ vào **phát triển trên Flash client** (Sixcube TCP `:49119`, Policy `:41843`, HTTP CAPI `/*.php` và static Flash assets trên `:19083` trong `server/` và `server-go/`). **Không sử dụng và không phát triển thêm trên HTML5 client nữa** (`www/html5/`, `html5_bridge.py`, `wsbridge` ở trạng thái legacy/đóng băng theo ADR-0009, thay thế ADR-0003).

How engineering agents should consume `BangBang_Offline`'s domain docs and enforce production standards across the Python Oracle (`server/`) and Go server (`server-go/`).

## Before exploring, read these

- **`GLOSSARY.md`** at the repo root: defines canonical game/server terms so code, issues, and tests stay consistent.
- **`docs/adr/`**: architectural decision records (`0001`–`0009`) governing Go migration, PostgreSQL, Flash-first transport (ADR-0009, superseding ADR-0003), in-memory arenas, tiered parity, XML/static-bundle gamedata, single-process topology, and security exceptions.
- **`docs/agents/parity-review.md`**: Python→Go parity agent, commands, tracker, and known gaps.
- **`.scratch/go-migration/spec.md`**: master architecture spec and M0–M7 milestones.

## File structure

Single-context repo layout:

```
/
├── GLOSSARY.md
├── docs/
│   ├── adr/                       ← 0001..0009 architectural decisions
│   └── agents/                    ← Domain rules, issue-tracker, triage-labels
├── .scratch/go-migration/         ← Migration spec & M0–M7 milestone tickets
├── tools/golden_capture/          ← Python Oracle harness & baseline benchmark
├── server/                        ← Python game server (read-only Oracle for diff tests)
├── server-go/                     ← Target Go server (Hexagonal-lite + Actor Arenas)
│   └── testdata/golden/           ← Combat Observable State traces & protocol fixtures
├── data/                          ← SQLite DB (Python Oracle only), xmlpack/*.xml, gamedata/
└── www/                           ← Flash client assets (TankLib.dat, SWFs) & admin buff web UI (legacy www/html5/ frozen)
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
- **Do not:** Import `net/http`, `database/sql`, `pgx`, or `net` socket packages inside `internal/domain/`.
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

### 5. Security & Public-Server Hygiene (ADR-0008, ADR-0009)
- **Must do:** Serve native Flash transport — Sixcube TCP (`:49119`), Flash Socket Policy (`:41843`), and HTTP CAPI (`/*.php` + static Flash assets on `:19083`) — enforcing bind/session checks, per-IP connection limits, and strict binary frame validation.
- **Must do:** Separate `POST /api/register` from `POST /api/login` using `argon2id`, per-IP/account rate limits, per-IP connection caps, and `HttpOnly`/`SameSite`/`Secure` cookies.
- **Must do:** Restrict `/admin/buff/` and opt-in `/debug/pprof` to `127.0.0.1` + key file, restrict `/api/bots/*` to practice/custom rooms, and sanitize static file paths against traversal.
- **Do not:** Add new features, UI, or protocol work to the deprecated HTML5 client (`www/html5/`, `html5_bridge.py`, `wsbridge`); auto-create accounts on `/api/login`; keep test account `'1'`; enable the `netzone.id.vn` proxy by default; or log passwords, tokens, cookies, or admin keys.

### 6. Oracle Integrity, Error Handling & Verification Gates
- **Must do:** Keep `server/` and `data/bangbang.sqlite3` untouched (tools/tests always operate on temporary DB copies).
- **Must do:** Wrap errors with context (`fmt.Errorf("...: %w", err)`), use structured `log/slog`, and handle every I/O, transaction, and socket write error explicitly.
- **Must do:** Pass `cd server-go && make check` (`go vet ./...`, `go test -race ./...`, `golangci-lint run ./...`), Deadline reflection tests, and Observable State diff tests before closing any Go ticket.
- **Do not:** Ignore returned errors (`_ = ...` on I/O/tx/closes), ship unvetted code with `-race` failures, or alter `server/` Oracle behavior to hide Go parity mismatches.

---

## Implementing Missing Flash Features (Python Sixcube / CAPI)

Legacy HTML5 handlers (`html5_bridge.py`, `www/html5/`) are frozen for reference only (ADR-0009); active Flash features use native binary **Sixcube TCP** packets (`C->S`) and `.php` HTTP CAPI requests. To implement a missing Flash feature:

1. **Identify the client trigger (`mid` or HTTP endpoint):**
   - For HTTP CAPI, check server logs / browser DevTools Network for missing `/*.php` routes or XML attributes (`server/app/lobby/capi.py`, `server/app/economy/cosmetic_shop.py`).
   - For Sixcube TCP, search the exported ActionScript sources in `.scratch/as_src/` (generated from `www/TankLib.dat` and decrypted `www/rez/zh_CN/module/*.swf` via `.scratch/export_as.py`, or opened in JPEXS Free Flash Decompiler).
   - Trace from the UI handler (e.g., `PackageOperateProxy.onSellMenuClick`) → `MsgType` dispatch (e.g., `MsgType.SHOW_SELL_ITEM_ASK` handled in `GameUILayerModuleFactory/view/UILayer.as`) → confirmation dialog (e.g., `SellItemAskView.as`) → `Request*` packet class.
2. **Decode the `C->S` binary payload:**
   - Read `THIS_MSG_TYPE` (`mid`) and `writeToStream` / `readFromStream` in the `Request*` class (`writeUnsignedInt` = `<I`, `writeShort` = `<h`, `writeByte` = `<B`, `writeUTF` = `<H` length + UTF-8).
3. **Reuse existing economy/inventory logic atomically:**
   - Look up templates via `storage.template_rows('ItemTemplate_table.xml')` (and check existing HTML5 handlers in `server/domain/actions/economy_actions.py`, `server/app/lobby/crystals.py`, `server/app/economy/cosmetic_shop.py`).
   - Perform all inventory/currency SQLite mutations inside a single `BEGIN IMMEDIATE` transaction (`inventory.load`, `inventory.save`, `_set(db, PROFILE, profile)`).
4. **Emit the `S->C` notifications Flash expects:**
   - Check the corresponding `Manager` (e.g., `TankLib/control/item/ItemManager.as`) and send the required packets (`1039` currency update, `1100` `NotifyItemList`, `1103` `NotifyDeleteItem`, `1501` system tip).
5. **Wire and verify:**
   - Register `elif mid == <id>:` in `server/adapters/tcp/sixcube_server.py`.
   - Run `.venv/bin/ruff check` and `.venv/bin/ruff format --check` on modified Python files, then restart `./choi_ngay.sh` to verify end-to-end in Flash.
