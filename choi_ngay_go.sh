#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
cd "$ROOT"

if [[ -f "$ROOT/.env.r2" ]]; then
  set -a
  # shellcheck disable=SC1091
  . "$ROOT/.env.r2"
  set +a
fi

export BB_DATABASE_URL="${BB_DATABASE_URL:-postgres://postgres:postgres@127.0.0.1:5432/bangbang?sslmode=disable}"
export BB_LOG_LEVEL="${BB_LOG_LEVEL:-debug}"
if [[ -z "${BB_ASSET_R2_URL:-}" && -n "${R2_PUBLIC_URL:-}" ]]; then
  export BB_ASSET_R2_URL="$R2_PUBLIC_URL"
fi

cd "$ROOT/server-go"
if [[ ! -x "$ROOT/server-go/bangbang-server" ]]; then
  go build -o bangbang-server ./cmd/bangbang-server
fi

exec ./bangbang-server "$@" --enable-admin-buff
