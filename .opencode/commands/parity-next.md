---
description: Review the next pending Python↔Go parity unit, fix Go, and verify
---

Review the next pending parity unit end-to-end.

1. Run `python3 tools/parity_reviewer.py next` and capture the key, Python path,
   and Go path it prints.
2. Launch the `logic-parity-reviewer` subagent with that key. Tell it to follow
   its full workflow: function-level parity map, 8-criteria checklist, report in
   `.scratch/parity_review/reports/<key>.md`, fix only Go, add regression tests,
   and run `go build ./...` plus the relevant `go test`.
3. While it works, do not edit the same Go files.
4. When the subagent returns, independently verify:
   - `cd server-go && go build ./...`
   - `go test` on the packages it touched
   - `git diff --stat` is scoped to the parity unit (no unrelated churn)
   - the report exists and lists findings
5. If verification passes, run
   `python3 tools/parity_reviewer.py mark <key> verified --notes "<summary>"`.
   If it does not pass, keep the item `in_review`, report the exact failure, and
   do not paper over it.
6. Reply with: key, findings by severity, files changed, tests run, final status.

$ARGUMENTS
