-- name: GetProfileByNameCI :one
SELECT *
FROM profiles
WHERE LOWER(name) = LOWER($1)
LIMIT 1;

-- name: GetChatMute :one
SELECT *
FROM chat_mutes
WHERE profile_id = $1;

-- name: UpsertChatMute :exec
INSERT INTO chat_mutes (profile_id, muted_until_sec, reason, muted_by, updated_at)
VALUES ($1, $2, $3, $4, NOW())
ON CONFLICT (profile_id) DO UPDATE SET
    muted_until_sec = EXCLUDED.muted_until_sec,
    reason = EXCLUDED.reason,
    muted_by = EXCLUDED.muted_by,
    updated_at = NOW();

-- name: DeleteChatMute :exec
DELETE FROM chat_mutes
WHERE profile_id = $1;

-- name: ListInventoryItemsByTemplateForUpdate :many
SELECT *
FROM inventory_items
WHERE profile_id = $1 AND container = $2 AND template_id = $3 AND count > 0
ORDER BY slot_no ASC, uuid ASC
FOR UPDATE;
