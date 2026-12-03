# Python → Go parity review

The Go server under `server-go/` is a port of the Python server under `server/`.
Python is the behavioural oracle. This page describes the agent workflow that
reviews each port unit, finds divergences, and fixes the Go side.

## Components

| Path | Purpose |
|---|---|
| `.opencode/agents/logic-parity-reviewer.md` | Subagent: reviews one unit, fixes Go, adds tests, verifies |
| `.opencode/commands/parity-next.md` | `/parity-next` — next pending unit |
| `.opencode/commands/parity-file.md` | `/parity-file <key\|py> [go]` — one specific pair |
| `.opencode/commands/parity-batch.md` | `/parity-batch <n> [category]` — parallel batch |
| `.opencode/commands/parity-status.md` | `/parity-status` — progress + coverage |
| `.agents/skills/logic-parity-review/SKILL.md` | Full checklist and conventions |
| `docs/agents/parity-bug-hunting.md` | Deep bug-hunting guideline across all 7 categories (4-layer tracing, anti-patterns, automated scans, 5 verification gates) |
| `tools/parity_reviewer.py` | Manifest, progress, batch/coverage/report CLI |

## Tracker

```bash
python3 tools/parity_reviewer.py status
python3 tools/parity_reviewer.py next --json
python3 tools/parity_reviewer.py batch --limit 3 --category tanks --json
python3 tools/parity_reviewer.py show <key>
python3 tools/parity_reviewer.py report <key>
python3 tools/parity_reviewer.py mark <key> verified --notes "..."
python3 tools/parity_reviewer.py coverage
```

State lives in `.scratch/parity_review/`:

- `manifest.json` — every unit, its Python/Go paths, status, notes
- `PROGRESS.md` — generated dashboard
- `reports/<key>.md` — per-unit findings

Statuses: `pending` → `in_review` → `fixed` → `verified`.

## Unit shape

A unit is not always one Python file. Go merged several Python modules into one
package/file, so each manifest entry may list `py_files` and `go_files` in
addition to the primary `py`/`go` paths. The reviewer reads all of them.

## Rules

1. Never modify Python. Port its behaviour, including known bugs (ADR-0005),
   and record the bug in the report.
2. Use `internal/pycompat` for Python semantics (`FloorDiv`, `Mod`, `Round`,
   `OrderedMap`, `MT19937`, decimal context). Do not reimplement them.
3. Never range a Go map when order is observable. Use ordered slices,
   `ActorsInOrder()`, or `pycompat.OrderedMap`.
4. Use `a.Queue(...)` / `arena.Deadline`, not `time.Sleep` / `time.Now()` in
   domain code.
5. Damage/HP/shield/cooldown math must be bit-exact (`prec=60`,
   `ROUND_HALF_UP`). Geometry/bot positions may differ by at most ±1 px.
6. Verify with `go build ./...` and the relevant `go test` before marking a unit
   `verified`.
7. **Flash-first scope (ADR-0009):** Parity review targets the native Flash client
   (`tcp_protocol`, `tcp_bridge`, `combat_protocol`, HTTP CAPI `/*.php`, battle/lobby/economy/tanks).
   The HTML5 client/WebSocket bridge (`ws_bridge` / `html5_bridge.py` / `www/html5/`) is
   deprecated and frozen; do not add HTML5 features or block Flash sign-off on HTML5-only behavior.

## Known gaps

`coverage` currently reports full file coverage, but two combat units have no Go
implementation yet:

- `crystal_combat` — crystal stat bonuses applied in combat
- `guild_combat` — guild passive/active combat effects

They are tracked with an empty Go path so they are not silently treated as done.
