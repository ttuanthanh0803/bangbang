#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
ENV_FILE="$ROOT/.env.r2"
FILTER_FILE="$ROOT/scripts/r2-assets.filter"
WWW_DIR="$ROOT/www"

load_env_file() {
  local file="$1"
  [[ -f "$file" ]] || return 0
  while IFS= read -r line || [[ -n "$line" ]]; do
    line="${line#"${line%%[![:space:]]*}"}"
    [[ -z "$line" || "$line" == \#* ]] && continue
    if [[ "$line" == export\ * ]]; then
      line="${line#export }"
      line="${line#"${line%%[![:space:]]*}"}"
    fi
    [[ "$line" == *=* ]] || continue
    local key="${line%%=*}"
    local val="${line#*=}"
    key="${key%"${key##*[![:space:]]}"}"
    # Trim matching surrounding quotes if present.
    if [[ ( "$val" == \"*\" && "$val" == *\" ) || ( "$val" == \'*\' && "$val" == *\' ) ]]; then
      val="${val:1:${#val}-2}"
    fi
    if [[ -z "${!key+x}" ]]; then
      export "$key=$val"
    fi
  done < "$file"
}

load_env_file "$ENV_FILE"

usage() {
  cat <<'EOF'
Usage: scripts/sync-assets.sh <push|pull|verify|status> [--dry-run]

Subcommands:
  push [--dry-run]   Upload static game assets from www/ to Cloudflare R2 (uses rclone copy).
  pull [--dry-run]   Download static game assets from Cloudflare R2 to www/.
  verify             Check remote bucket size and probe R2_PUBLIC_URL/mdlist.xml if configured.
  status             Show rclone availability, .env.r2 status (without secrets), and local asset size.
EOF
}

print_rclone_install_help() {
  cat <<'EOF' >&2
rclone is not installed. Install it using one of the commands below:
  1) Official installer (with sudo):
     curl -fsSL https://rclone.org/install.sh | sudo bash
  2) User-local binary without sudo (~/.local/bin/rclone):
     mkdir -p ~/.local/bin && curl -fsSL https://downloads.rclone.org/rclone-current-linux-amd64.zip -o /tmp/rclone.zip && \
       python3 -m zipfile -e /tmp/rclone.zip /tmp/rclone-extract && \
       install -m 755 /tmp/rclone-extract/*/rclone ~/.local/bin/rclone && \
       rm -rf /tmp/rclone.zip /tmp/rclone-extract
EOF
}

require_rclone() {
  if ! command -v rclone >/dev/null 2>&1; then
    print_rclone_install_help
    exit 1
  fi
}

require_r2_env() {
  local missing=()
  for v in R2_BUCKET R2_ENDPOINT R2_ACCESS_KEY_ID R2_SECRET_ACCESS_KEY; do
    if [[ -z "${!v:-}" ]]; then
      missing+=("$v")
    fi
  done
  if (( ${#missing[@]} > 0 )); then
    echo "Missing required R2 config variable(s): ${missing[*]}" >&2
    echo "Copy .env.r2.example to .env.r2 and fill in your credentials." >&2
    exit 1
  fi
  export RCLONE_CONFIG_R2_TYPE=s3
  export RCLONE_CONFIG_R2_PROVIDER=Cloudflare
  export RCLONE_CONFIG_R2_ACCESS_KEY_ID="$R2_ACCESS_KEY_ID"
  export RCLONE_CONFIG_R2_SECRET_ACCESS_KEY="$R2_SECRET_ACCESS_KEY"
  export RCLONE_CONFIG_R2_ENDPOINT="$R2_ENDPOINT"
  export RCLONE_CONFIG_R2_ACL=private
  export RCLONE_CONFIG_R2_NO_CHECK_BUCKET=true
}

cmd="${1:-}"
shift || true

dry_run_args=()
for arg in "$@"; do
  case "$arg" in
    --dry-run)
      dry_run_args+=(--dry-run)
      ;;
    -h|--help)
      usage
      exit 0
      ;;
    *)
      echo "Unknown option: $arg" >&2
      usage >&2
      exit 2
      ;;
  esac
done

case "$cmd" in
  push)
    require_rclone
    require_r2_env
    [[ -d "$WWW_DIR" ]] || { echo "Missing directory: $WWW_DIR" >&2; exit 1; }
    exec rclone copy "$WWW_DIR" "r2:$R2_BUCKET" \
      --filter-from "$FILTER_FILE" \
      --transfers=32 --checkers=32 --fast-list --progress \
      "${dry_run_args[@]}"
    ;;
  pull)
    require_rclone
    require_r2_env
    mkdir -p "$WWW_DIR"
    exec rclone copy "r2:$R2_BUCKET" "$WWW_DIR" \
      --filter-from "$FILTER_FILE" \
      --transfers=32 --checkers=32 --fast-list --progress \
      "${dry_run_args[@]}"
    ;;
  verify)
    require_rclone
    require_r2_env
    echo "Checking R2 bucket r2:$R2_BUCKET ..."
    rclone size "r2:$R2_BUCKET"
    if [[ -n "${R2_PUBLIC_URL:-}" ]]; then
      probe_url="${R2_PUBLIC_URL%/}/mdlist.xml"
      echo "Probing $probe_url ..."
      if curl -fsSI "$probe_url" >/dev/null; then
        echo "OK: $probe_url is reachable"
      else
        echo "WARN: $probe_url did not return 200 OK (ensure files are pushed and r2.dev is enabled)" >&2
        exit 1
      fi
    else
      echo "R2_PUBLIC_URL is not set; skipping HTTP probe."
    fi
    ;;
  status)
    if command -v rclone >/dev/null 2>&1; then
      echo "rclone       : $(command -v rclone) ($(rclone version | head -n1))"
    else
      echo "rclone       : NOT INSTALLED"
      print_rclone_install_help
    fi
    if [[ -f "$ENV_FILE" ]]; then
      echo ".env.r2      : present ($ENV_FILE)"
    else
      echo ".env.r2      : missing (copy .env.r2.example -> .env.r2)"
    fi
    for v in R2_BUCKET R2_ENDPOINT R2_ACCESS_KEY_ID R2_SECRET_ACCESS_KEY R2_PUBLIC_URL BB_ASSET_FALLBACK_URL; do
      if [[ "$v" == *KEY* ]]; then
        if [[ -n "${!v:-}" ]]; then
          echo "$v : <set>"
        else
          echo "$v : <unset>"
        fi
      else
        echo "$v : ${!v:-<unset>}"
      fi
    done
    if [[ -d "$WWW_DIR" ]]; then
      echo "www/ total   : $(du -sh "$WWW_DIR" | awk '{print $1}')"
      [[ -d "$WWW_DIR/rez" ]] && echo "www/rez      : $(du -sh "$WWW_DIR/rez" | awk '{print $1}')"
      [[ -d "$WWW_DIR/html5" ]] && echo "www/html5    : $(du -sh "$WWW_DIR/html5" | awk '{print $1}')"
    fi
    ;;
  -h|--help|"")
    usage
    [[ -n "$cmd" ]] && exit 0 || exit 2
    ;;
  *)
    echo "Unknown subcommand: $cmd" >&2
    usage >&2
    exit 2
    ;;
esac
