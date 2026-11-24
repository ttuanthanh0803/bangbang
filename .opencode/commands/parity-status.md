---
description: Show Python↔Go parity review progress and coverage gaps
---

Show the parity review dashboard and coverage gaps.

1. Run `python3 tools/parity_reviewer.py status`.
2. Run `python3 tools/parity_reviewer.py coverage` to list Python/Go files that
   are not covered by any manifest entry.
3. Read `.scratch/parity_review/PROGRESS.md` and summarize:
   - overall progress by category,
   - the next 5 pending units,
   - the largest uncovered areas,
   - any `in_review` items stuck without a report.
4. Do not start reviewing unless the user asks.

$ARGUMENTS
