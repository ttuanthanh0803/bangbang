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

-- name: UpdateProfileVIP :one
UPDATE profiles
SET vip_level = $2,
    vip_expires_at = $3,
    super_vip_expires_at = $4,
    vip_points = $5,
    vip_points_today = $6,
    vip_points_date = $7,
    vip_decay_date = $8,
    updated_at = NOW()
WHERE profile_id = $1
RETURNING *;

-- name: UpdateProfileVIPDailyGift :exec
UPDATE profiles
SET vip_daily_gift_date = $2,
    updated_at = NOW()
WHERE profile_id = $1;

-- name: UpdateProfileVIPClaimedLevelGifts :exec
UPDATE profiles
SET vip_claimed_level_gifts = $2,
    updated_at = NOW()
WHERE profile_id = $1;

-- name: UpdateProfileVIPThewDate :exec
UPDATE profiles
SET vip_thew_date = $2,
    updated_at = NOW()
WHERE profile_id = $1;

-- name: UpdateProfileGoldenPool :one
UPDATE profiles
SET golden_pool = $2,
    updated_at = NOW()
WHERE profile_id = $1
RETURNING *;

-- name: GrantVIPDailyStamina :one
UPDATE pve_stamina
SET thew = LEAST(32767, thew + $2)::smallint,
    thew_vip = $3,
    updated_at = NOW()
WHERE profile_id = $1
RETURNING *;

-- name: ListSkinChipsByProfile :many
SELECT skin_item_id, schedule
FROM profile_skin_chips
WHERE profile_id = $1 AND schedule > 0
ORDER BY skin_item_id;

-- name: GetSkinChipForUpdate :one
SELECT profile_id, skin_item_id, schedule
FROM profile_skin_chips
WHERE profile_id = $1 AND skin_item_id = $2
FOR UPDATE;

-- name: UpsertSkinChip :exec
INSERT INTO profile_skin_chips (profile_id, skin_item_id, schedule, updated_at)
VALUES ($1, $2, $3, NOW())
ON CONFLICT (profile_id, skin_item_id)
DO UPDATE SET schedule = EXCLUDED.schedule, updated_at = NOW();

-- name: DeleteSkinChip :exec
DELETE FROM profile_skin_chips
WHERE profile_id = $1 AND skin_item_id = $2;

-- name: UpdateGarageTankSkinFrame :exec
UPDATE garage_tanks
SET skin_frame_type = $3
WHERE profile_id = $1 AND uuid = $2;

-- name: UpdateProfileSkinFrame :exec
UPDATE profiles
SET skin_frame_type = $2,
    updated_at = NOW()
WHERE profile_id = $1;

-- name: UpdateProfileCashback :one
UPDATE profiles
SET cashback_times = $2,
    cashback_picked = $3,
    updated_at = NOW()
WHERE profile_id = $1
RETURNING *;

