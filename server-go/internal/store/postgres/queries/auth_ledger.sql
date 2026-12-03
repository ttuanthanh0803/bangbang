-- name: CreateUser :one
INSERT INTO users (username, password_hash)
VALUES ($1, $2)
RETURNING username, password_hash, disabled, created_at, updated_at;

-- name: GetUserByUsername :one
SELECT username, password_hash, disabled, created_at, updated_at
FROM users
WHERE username = $1;

-- name: UpdateUserPasswordHash :execrows
UPDATE users
SET password_hash = $2, updated_at = NOW()
WHERE username = $1;

-- name: SetUserDisabled :execrows
UPDATE users
SET disabled = $2, updated_at = NOW()
WHERE username = $1;

-- name: CreateSession :one
INSERT INTO sessions (token, username, cookie, expires_at)
VALUES ($1, $2, $3, $4)
RETURNING token, username, cookie, expires_at, created_at;

-- name: GetSessionByCookie :one
SELECT token, username, cookie, expires_at, created_at
FROM sessions
WHERE cookie = $1 AND expires_at >= $2
ORDER BY expires_at DESC
LIMIT 1;

-- name: GetSessionByToken :one
SELECT token, username, cookie, expires_at, created_at
FROM sessions
WHERE token = $1 AND expires_at >= $2
LIMIT 1;

-- name: ExtendSessionByCookie :execrows
UPDATE sessions
SET expires_at = $2
WHERE cookie = $1;

-- name: DeleteSessionByCookie :execrows
DELETE FROM sessions
WHERE cookie = $1;

-- name: DeleteSessionsByUsername :execrows
DELETE FROM sessions
WHERE username = $1;

-- name: DeleteExpiredSessions :execrows
DELETE FROM sessions
WHERE expires_at < $1;

-- name: InsertLedgerEntry :one
INSERT INTO ledger (profile_id, currency, delta, balance_after, reason, ref_id)
VALUES ($1, $2, $3, $4, $5, $6)
RETURNING id, profile_id, currency, delta, balance_after, reason, ref_id, created_at;

-- name: ListLedgerByProfile :many
SELECT id, profile_id, currency, delta, balance_after, reason, ref_id, created_at
FROM ledger
WHERE profile_id = $1
ORDER BY id DESC
LIMIT $2;
