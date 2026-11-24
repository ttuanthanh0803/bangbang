-- name: NextProfileID :one
SELECT nextval('profile_id_seq')::bigint AS profile_id;

-- name: CreateProfile :one
INSERT INTO profiles (
    profile_id, username, char_uuid, name, level, sex, vip_level,
    avatar, decorate_id, inventory_slots, selected_tank_uuid,
    tank_id, tank_level, tank_strength, tank_ext, halo_id, skin_frame_type,
    gold, silver, voucher, honor, crystal, present_point
) VALUES (
    $1, $2, $3, $4, $5, $6, $7,
    $8, $9, $10, $11,
    $12, $13, $14, $15, $16, $17,
    $18, $19, $20, $21, $22, $23
)
RETURNING *;

-- name: GetProfileByUsername :one
SELECT *
FROM profiles
WHERE username = $1;

-- name: GetProfileByID :one
SELECT *
FROM profiles
WHERE profile_id = $1;

-- name: GetProfileByUUID :one
SELECT *
FROM profiles
WHERE char_uuid = $1;

-- name: ListProfiles :many
SELECT *
FROM profiles
ORDER BY profile_id ASC;

-- name: UpdateProfileCurrencies :exec
UPDATE profiles
SET gold = $2, silver = $3, voucher = $4, honor = $5, crystal = $6, present_point = $7, updated_at = NOW()
WHERE profile_id = $1;

-- name: UpdateProfileAdminBuff :exec
UPDATE profiles
SET level = $2, vip_level = $3, selected_tank_uuid = $4,
    tank_id = $5, tank_level = $6, tank_strength = $7, tank_ext = $8,
    gold = $9, silver = $10, voucher = $11, updated_at = NOW()
WHERE profile_id = $1;

-- name: InsertGarageTank :exec
INSERT INTO garage_tanks (
    profile_id, ordinal, uuid, tank_id, level, n_exp, ext_flag, stth_level,
    external_id, war_count, week_war_count, cont_type, cash_hire, coin_hire,
    exist_time, halo_id, skin_frame_type, own_time, stth_count, com_skill_id,
    crystal_scheme_id, tal_page_uuid, prof_val, battle_gains
) VALUES (
    $1, $2, $3, $4, $5, $6, $7, $8,
    $9, $10, $11, $12, $13, $14,
    $15, $16, $17, $18, $19, $20,
    $21, $22, $23, $24
);

-- name: UpsertGarageTank :exec
INSERT INTO garage_tanks (
    profile_id, ordinal, uuid, tank_id, level, n_exp, ext_flag, stth_level,
    external_id, war_count, week_war_count, cont_type, cash_hire, coin_hire,
    exist_time, halo_id, skin_frame_type, own_time, stth_count, com_skill_id,
    crystal_scheme_id, tal_page_uuid, prof_val, battle_gains
) VALUES (
    $1, $2, $3, $4, $5, $6, $7, $8,
    $9, $10, $11, $12, $13, $14,
    $15, $16, $17, $18, $19, $20,
    $21, $22, $23, $24
)
ON CONFLICT (profile_id, uuid) DO UPDATE SET
    ordinal = EXCLUDED.ordinal,
    level = EXCLUDED.level,
    stth_level = EXCLUDED.stth_level,
    external_id = EXCLUDED.external_id,
    ext_flag = EXCLUDED.ext_flag;

-- name: ListGarageTanksByProfile :many
SELECT *
FROM garage_tanks
WHERE profile_id = $1
ORDER BY ordinal ASC;

-- name: InsertInventoryItem :exec
INSERT INTO inventory_items (
    profile_id, container, uuid, template_id, life_time, ext_flag, count,
    level, up_level, exp, rank, up_cost, rank_cost, create_time, slot_no
) VALUES (
    $1, $2, $3, $4, $5, $6, $7,
    $8, $9, $10, $11, $12, $13, $14, $15
);

-- name: ListInventoryItemsByProfile :many
SELECT *
FROM inventory_items
WHERE profile_id = $1
ORDER BY container ASC, slot_no ASC;

-- name: UpsertProfileSetting :exec
INSERT INTO profile_settings (profile_id, setting_key, value, updated_at)
VALUES ($1, $2, $3, NOW())
ON CONFLICT (profile_id, setting_key) DO UPDATE SET
    value = EXCLUDED.value,
    updated_at = NOW();

-- name: ListProfileSettingsByProfile :many
SELECT profile_id, setting_key, value, updated_at
FROM profile_settings
WHERE profile_id = $1;

-- name: CheckProfileNameExists :one
SELECT EXISTS (
    SELECT 1 FROM profiles
    WHERE profile_id != $1 AND LOWER(name) = LOWER($2)
)::boolean;

-- name: UpdateProfileName :exec
UPDATE profiles
SET name = $2, updated_at = NOW()
WHERE profile_id = $1;

-- name: UpdateProfileSelectedTank :exec
UPDATE profiles
SET selected_tank_uuid = $2,
    tank_id = $3,
    tank_level = $4,
    tank_strength = $5,
    tank_ext = $6,
    halo_id = $7,
    skin_frame_type = $8,
    updated_at = NOW()
WHERE profile_id = $1;

-- name: ListInventoryItemsByProfileAndContainer :many
SELECT *
FROM inventory_items
WHERE profile_id = $1 AND container = $2
ORDER BY slot_no ASC;

