#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
cd "$ROOT"

if [[ -x "$ROOT/.venv/bin/python" ]]; then
  PYTHON="$ROOT/.venv/bin/python"
elif command -v python3 >/dev/null 2>&1; then
  PYTHON="$(command -v python3)"
else
  echo "Khong tim thay Python 3. Hay tao .venv hoac cai python3." >&2
  exit 1
fi

exec "$PYTHON" -B -X utf8 "$ROOT/server/portable_launcher.py" "$@"
