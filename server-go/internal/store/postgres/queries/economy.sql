-- name: GetProfileForUpdate :one
SELECT *
FROM profiles
WHERE profile_id = $1
FOR UPDATE;

-- name: UpdateProfileCosmetic :exec
UPDATE profiles
SET avatar = $2, decorate_id = $3, updated_at = NOW()
WHERE profile_id = $1;

-- name: UpdateInventoryItemCountAndFlags :exec
UPDATE inventory_items
SET count = $4, ext_flag = $5
WHERE profile_id = $1 AND container = $2 AND uuid = $3;

-- name: DeleteInventoryItem :exec
DELETE FROM inventory_items
WHERE profile_id = $1 AND container = $2 AND uuid = $3;

-- name: GetShopReceipt :one
SELECT *
FROM shop_receipts
WHERE profile_id = $1 AND operation_id = $2;

-- name: InsertShopReceipt :exec
INSERT INTO shop_receipts (profile_id, operation_id, intent_hash, receipt_json)
VALUES ($1, $2, $3, $4);

-- name: MaxGarageOrdinal :one
SELECT COALESCE(MAX(ordinal), -1)::integer AS max_ordinal
FROM garage_tanks
WHERE profile_id = $1;
