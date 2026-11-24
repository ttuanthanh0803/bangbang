---
description: Review a specific Python↔Go file pair or manifest key and fix Go
---

Review parity for the requested unit and fix the Go port.

Arguments: `$1` is a manifest key (e.g. `tank_teddy`) **or** a Python path.
`$2` is the Go path when `$1` is a path; it is optional for a manifest key.

1. Resolve the unit:
   - If `$1` looks like a manifest key, run
     `python3 tools/parity_reviewer.py show $1`.
   - Otherwise treat `$1` as the Python file and `$2` as the Go file, and read
     both directly.
2. Launch the `logic-parity-reviewer` subagent with the resolved key or the two
   paths. Require the full workflow: parity map, 8-criteria checklist, report,
   Go-only fixes, regression tests, build + test verification.
3. When it returns, independently check `go build ./...`, the relevant
   `go test`, and that the diff is scoped.
4. Update the tracker:
   - `python3 tools/parity_reviewer.py mark <key> verified --notes "<summary>"`
     when tests pass.
   - Keep `in_review` and report the blocker otherwise.
5. Reply with findings by severity, files changed, tests run, and status.

$ARGUMENTS
