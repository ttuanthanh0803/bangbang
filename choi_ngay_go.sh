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
export BB_LOG_LEVEL="${BB_LOG_LEVEL:-info}"
# Public deployment (Cloudflare Tunnel + Oracle TCP gateway)
export BB_ADVERTISE_HOST="${BB_ADVERTISE_HOST:-tcp.ttuanthanh.tech}"
export BB_SECURE_COOKIES="${BB_SECURE_COOKIES:-true}"
export BB_ASSET_R2_URL="${BB_ASSET_R2_URL:-${R2_PUBLIC_URL:-https://assets.ttuanthanh.tech}}"
export BB_ASSET_R2_REDIRECT="${BB_ASSET_R2_REDIRECT:-true}"
export BB_PUBLIC_QUERY_URL="${BB_PUBLIC_QUERY_URL:-https://bangbang.ttuanthanh.tech/capi}"

cd "$ROOT/server-go"
if [[ ! -x "$ROOT/server-go/bangbang-server" ]]; then
  go build -o bangbang-server ./cmd/bangbang-server
fi

exec ./bangbang-server "$@"
