#!/usr/bin/env bash
# Automated PostgreSQL backup & restore verification script for BangBang Go Server.
#
# Usage:
#   PG_DSN="postgres://user:pass@localhost:5432/bangbang?sslmode=disable" \
#   BACKUP_DIR="/var/backups/bangbang" \
#   ./deploy/backup/pg_backup_restore.sh [backup|verify|all]
#
# Exit codes:
#   0 - Success
#   1 - Invalid usage / missing dependency
#   2 - Backup (pg_dump) or checksum generation failed
#   3 - Checksum verification failed
#   4 - Restore verification failed

set -euo pipefail

MODE="${1:-all}"
PG_DSN="${PG_DSN:-}"
BACKUP_DIR="${BACKUP_DIR:-./backups/postgres}"
RETENTION_DAYS="${RETENTION_DAYS:-14}"
VERIFY_DB_NAME="${VERIFY_DB_NAME:-bangbang_restore_verify}"
TIMESTAMP="$(date -u +%Y%m%dT%H%M%SZ)"
DUMP_FILE="${BACKUP_DIR}/bangbang_${TIMESTAMP}.dump"
SHA_FILE="${DUMP_FILE}.sha256"

log() {
    printf '[%s] %s\n' "$(date -u +%Y-%m-%dT%H:%M:%SZ)" "$*"
}

require_cmd() {
    if ! command -v "$1" >/dev/null 2>&1; then
        log "ERROR: required command not found: $1"
        exit 1
    fi
}

if [[ -z "${PG_DSN}" ]]; then
    log "ERROR: PG_DSN environment variable is required."
    exit 1
fi

require_cmd pg_dump
require_cmd pg_restore
require_cmd psql
require_cmd sha256sum

mkdir -p "${BACKUP_DIR}"

run_backup() {
    log "Starting pg_dump (custom format) -> ${DUMP_FILE}"
    if ! pg_dump --format=custom --compress=6 --no-owner --no-privileges --file="${DUMP_FILE}" "${PG_DSN}"; then
        log "ERROR: pg_dump failed"
        exit 2
    fi

    if [[ ! -s "${DUMP_FILE}" ]]; then
        log "ERROR: dump file is empty: ${DUMP_FILE}"
        exit 2
    fi

    (cd "${BACKUP_DIR}" && sha256sum "$(basename "${DUMP_FILE}")" > "$(basename "${SHA_FILE}")")
    log "Backup complete. Checksum written to ${SHA_FILE}"

    # Prune backups older than RETENTION_DAYS
    find "${BACKUP_DIR}" -maxdepth 1 -type f \( -name 'bangbang_*.dump' -o -name 'bangbang_*.dump.sha256' \) -mtime +"${RETENTION_DAYS}" -delete
}

run_verify() {
    local target_dump="${DUMP_FILE}"
    if [[ ! -f "${target_dump}" ]]; then
        target_dump="$(ls -1t "${BACKUP_DIR}"/bangbang_*.dump 2>/dev/null | head -n 1 || true)"
    fi
    if [[ -z "${target_dump}" || ! -f "${target_dump}" ]]; then
        log "ERROR: no dump file found to verify in ${BACKUP_DIR}"
        exit 3
    fi

    local target_sha="${target_dump}.sha256"
    if [[ -f "${target_sha}" ]]; then
        log "Verifying SHA-256 checksum for ${target_dump}"
        if ! (cd "$(dirname "${target_dump}")" && sha256sum -c "$(basename "${target_sha}")"); then
            log "ERROR: checksum verification failed for ${target_dump}"
            exit 3
        fi
    else
        log "WARN: checksum file ${target_sha} missing; skipping checksum check"
    fi

    # Build admin DSN pointing to 'postgres' maintenance DB and verify DB DSN.
    local base_dsn="${PG_DSN%%\?*}"
    local query_part=""
    if [[ "${PG_DSN}" == *"?"* ]]; then
        query_part="?${PG_DSN#*\?}"
    fi
    local admin_dsn="${base_dsn%/*}/postgres${query_part}"
    local verify_dsn="${base_dsn%/*}/${VERIFY_DB_NAME}${query_part}"

    cleanup_verify_db() {
        psql "${admin_dsn}" -v ON_ERROR_STOP=1 -c "DROP DATABASE IF EXISTS \"${VERIFY_DB_NAME}\";" >/dev/null 2>&1 || true
    }
    trap cleanup_verify_db EXIT

    log "Recreating scratch verification database ${VERIFY_DB_NAME}"
    psql "${admin_dsn}" -v ON_ERROR_STOP=1 -c "DROP DATABASE IF EXISTS \"${VERIFY_DB_NAME}\";" >/dev/null
    psql "${admin_dsn}" -v ON_ERROR_STOP=1 -c "CREATE DATABASE \"${VERIFY_DB_NAME}\";" >/dev/null

    log "Running pg_restore into ${VERIFY_DB_NAME}"
    if ! pg_restore --no-owner --no-privileges --exit-on-error --dbname="${verify_dsn}" "${target_dump}"; then
        log "ERROR: pg_restore failed"
        exit 4
    fi

    local table_count
    table_count="$(psql "${verify_dsn}" -tAc "SELECT count(*) FROM information_schema.tables WHERE table_schema = 'public';")"
    log "Restore verified: ${table_count} public tables restored into ${VERIFY_DB_NAME}"
    if [[ "${table_count}" -lt 1 ]]; then
        log "ERROR: restored database has 0 public tables"
        exit 4
    fi
}

case "${MODE}" in
    backup)
        run_backup
        ;;
    verify)
        run_verify
        ;;
    all)
        run_backup
        run_verify
        ;;
    *)
        log "ERROR: unknown mode '${MODE}' (expected: backup | verify | all)"
        exit 1
        ;;
esac

log "Done."
