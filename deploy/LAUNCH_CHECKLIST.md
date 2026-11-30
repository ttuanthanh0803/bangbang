# BangBang Go Server — Production Launch Checklist

Use this checklist before opening public traffic on the Go server (`server-go`).

## 1. Database & Migrations
- [ ] Provision production PostgreSQL 16+ instance with `max_connections >= 120` (required for `BB_DB_MAX_CONNS=80` + ops headroom).
- [ ] Run embedded `goose` migrations against production DB and verify `goose_db_version` is at latest (`00018_military_rank_leaderboard_idx.sql` or higher).
- [ ] Verify `BANGBANG_DATABASE_URL` uses SSL (`sslmode=require` or `verify-full`) in production.

## 1b. Cloudflare Tunnel + VPS TCP Gateway (2,000 CCU Env)
- [ ] Configure Homelab server environment variables:
  - `BB_TRUSTED_PROXIES=127.0.0.1/32,::1/128,10.66.66.2/32` (Cloudflare Tunnel on loopback + HAProxy VPS over WireGuard; never trust arbitrary clients).
  - `BB_TCP_PROXY_PROTOCOL=true` (matching `send-proxy-v2` in [deploy/haproxy/bangbang-tcp.cfg](haproxy/bangbang-tcp.cfg)).
  - `BB_ADVERTISE_HOST=<VPS_PUBLIC_IP_OR_TCP_SUBDOMAIN>` (DNS-only A record pointing to VPS gateway).
  - `BB_DB_MAX_CONNS=80` (default pool cap sized for 2,000 CCU bursts).
  - `BB_AUTH_HASH_CONCURRENCY=8` (bounds simultaneous 64 MiB Argon2id hashes to ~512 MiB RAM; excess bursts return `503 Service Unavailable`).
- [ ] Deploy HAProxy on the VPS gateway using [deploy/haproxy/bangbang-tcp.cfg](haproxy/bangbang-tcp.cfg) forwarding `:843`, `:41843` -> `10.66.66.1:41843 send-proxy-v2` and `:49119` -> `10.66.66.1:49119 send-proxy-v2`.

## 2. Backup & Restore Drill
- [ ] Configure daily/hourly cron or systemd timer running `deploy/backup/pg_backup_restore.sh all`.
- [ ] Execute a manual backup & restore drill against a scratch DB:
  ```bash
  PG_DSN="$BANGBANG_DATABASE_URL" BACKUP_DIR=/var/backups/bangbang ./deploy/backup/pg_backup_restore.sh all
  ```
- [ ] Confirm exit code `0`, valid `.sha256` checksum, and off-host replication of `/var/backups/bangbang`.

## 3. TLS, Reverse Proxy & Network Hardening
- [ ] Deploy `deploy/nginx/bangbang.conf` with valid TLS 1.3 certificates (`fullchain.pem` / `privkey.pem`).
- [ ] Verify HTTP -> HTTPS 301 redirect and HSTS header.
- [ ] Verify native Flash transports per ADR-0009: Sixcube TCP (`:49119`), Flash Socket Policy (`:41843`), and HTTP CAPI (`/*.php` + Flash SWF/XML assets on `:19083`) operate cleanly with per-IP connection caps and strict binary framing validation (`/html5/ws` is deprecated/frozen).
- [ ] Verify `429 Too Many Requests` triggers on abusive `/api/login` or HTTP flood bursts (both Nginx `limit_req` and Go `WrapWithHardening` token bucket).
- [ ] Verify security headers on responses: `X-Content-Type-Options: nosniff`, `X-Frame-Options: SAMEORIGIN`, `Referrer-Policy: same-origin`.

## 4. Admin & Secrets Hygiene
- [ ] Confirm `BANGBANG_ENABLE_ADMIN_BUFF=false` (or unset) in public production.
- [ ] Configure Cloudflare WAF Custom Rule / Access to **Block** all requests with URI Path starting with `/admin`, starting with `/api/admin`, or equal to `/metrics`.
- [ ] Confirm `/admin/buff`, `/api/admin/*`, and `/api/admin/buff-91` return `403 Forbidden` when any proxy header (`CF-Connecting-IP`, `Cf-Ray`, `X-Forwarded-For`, `X-Real-IP`, `Forwarded`) is present — even when `RemoteAddr == 127.0.0.1` via Cloudflare Tunnel (enforced by Go `isDirectLoopbackAdminRequest`), and `POST /api/admin/buff-91` requires valid `X-Admin-Key`.
- [ ] Confirm `BANGBANG_SECURE_COOKIES=true` so session cookies carry `HttpOnly; Secure; SameSite=Lax`.
- [ ] Confirm no default/dev secrets or test accounts (`1`) are enabled in production.

## 5. Performance, Load & Soak Verification
- [ ] Run 2,000 CCU (250 concurrent 4v4 arenas) load profile + Elite Bot AI (`PolicyElite`) on target hardware (8 vCPU / 16 GB):
  ```bash
  cd server-go && go test -v ./internal/domain/tanks -run 'TestLoad2000CCU4v4Profile|TestLoad2000CCU4v4EliteBots'
  ```
  Target: `p99` tick latency `< 5ms`, host CPU `< 70%`.
- [ ] Run 2,000 CCU `rooms.Hub` + Hall Display load test and Argon2id auth memory-bound burst test:
  ```bash
  cd server-go && go test -race -v ./internal/app/lobby -run TestRoomsHub2000CCUNoBroadcastStorm
  cd server-go && go test -race -v ./internal/app/auth -run TestAuthLoginBurstMemoryBound
  ```
  Target: zero oversized frame panics, `S1724 <= 65535B`, `PeerCount() == 0` on disconnect, Argon2id concurrency strictly bounded with clean `503` on saturation.
- [ ] Run goroutine leak soak test under `-race`:
  ```bash
  cd server-go && go test -race -v ./internal/domain/tanks -run TestSoakNoGoroutineLeak
  ```
  Target: zero data races, `runtime.NumGoroutine()` returns to baseline.

## 6. Observability & Alerting
- [ ] Verify `GET /healthz` returns `200 {"ok":true,"status":"alive"}`.
- [ ] Verify `GET /readyz` returns `200 {"ok":true,"status":"ready"}` when Postgres is reachable and `503` when unreachable.
- [ ] Configure Prometheus scrape on `127.0.0.1:8080/metrics` (blocked externally by Nginx).
- [ ] Configure alerts:
  - `bangbang_http_5xx_total` rate > 1% for 2m -> Page on-call.
  - `bangbang_http_rate_limited_total` spike -> DDoS/abuse warning.
  - `go_goroutines` monotonic growth over 15m -> Leak warning.
  - `/readyz` non-200 for 30s -> Critical outage alert.

## 7. Rollback Plan
- [ ] Keep previous release binary and DB backup snapshot ready.
- [ ] In case of critical regression: drain traffic via Nginx, restore previous binary, and if schema changed, restore pre-deploy `pg_dump` snapshot.
