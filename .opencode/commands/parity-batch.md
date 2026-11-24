---
description: Review N parity units in parallel, fix Go, and verify each
---

Run a parallel parity-review batch.

Arguments: `$1` = number of units (default 3, cap 4). `$2` = optional category
(`battle_core`, `modes_pve`, `bots`, `economy`, `lobby_rooms`,
`transport_protocol`, `tanks`).

1. Get the work list:
   `python3 tools/parity_reviewer.py batch --limit $1 --category $2 --json`
   (omit `--category` when `$2` is empty).
2. Group the items so no two parallel units write the same Go file. Prefer
   distinct tank files. If two items share a Go path, run them sequentially.
3. Launch one `logic-parity-reviewer` subagent per item, in parallel, with the
   manifest key and a reminder to write its own report and not touch Python.
4. As each returns, verify independently:
   - `cd server-go && go build ./...`
   - `go test` on the packages that unit touched
   - `git diff --stat` is scoped
5. Mark each passing unit `verified` with
   `python3 tools/parity_reviewer.py mark <key> verified --notes "<summary>"`.
   Leave failures `in_review` with the exact error.
6. Reply with a table: key | findings (critical/high/medium/low) | files changed |
   tests | status. Call out any cross-unit conflicts or shared-file regressions.

$ARGUMENTS
