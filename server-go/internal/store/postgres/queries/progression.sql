-- name: GetGarageTankByUUID :one
SELECT *
FROM garage_tanks
WHERE profile_id = $1 AND uuid = $2;

-- name: UpdateGarageTankProgression :exec
UPDATE garage_tanks
SET level = $3,
    n_exp = $4,
    stth_level = $5,
    stth_count = $6,
    external_id = $7,
    halo_id = $8,
    crystal_scheme_id = $9
WHERE profile_id = $1 AND uuid = $2;

-- name: UpdateProfileSelectedTankProgression :exec
UPDATE profiles
SET selected_tank_uuid = $2,
    tank_level = $3,
    tank_strength = $4,
    tank_ext = $5,
    halo_id = $6,
    updated_at = NOW()
WHERE profile_id = $1;

-- name: UpdateInventoryItemProgression :exec
UPDATE inventory_items
SET count = $4,
    level = $5,
    up_level = $6,
    exp = $7,
    rank = $8,
    up_cost = $9,
    rank_cost = $10,
    ext_flag = $11
WHERE profile_id = $1 AND container = $2 AND uuid = $3;

-- name: GetBoosterProfile :one
SELECT *
FROM booster_profiles
WHERE profile_id = $1;

-- name: UpsertBoosterProfile :exec
INSERT INTO booster_profiles (profile_id, starter_received, active_uuid, updated_at)
VALUES ($1, $2, $3, NOW())
ON CONFLICT (profile_id) DO UPDATE SET
    starter_received = EXCLUDED.starter_received,
    active_uuid = EXCLUDED.active_uuid,
    updated_at = NOW();

-- name: GetCrystalProfile :one
SELECT *
FROM crystal_profiles
WHERE profile_id = $1;

-- name: UpsertCrystalProfile :exec
INSERT INTO crystal_profiles (profile_id, boards_json, rolls_0, rolls_1, updated_at)
VALUES ($1, $2, $3, $4, NOW())
ON CONFLICT (profile_id) DO UPDATE SET
    boards_json = EXCLUDED.boards_json,
    rolls_0 = EXCLUDED.rolls_0,
    rolls_1 = EXCLUDED.rolls_1,
    updated_at = NOW();

-- name: GetMilitaryRankStamp :one
SELECT *
FROM military_rank_stamps
WHERE profile_id = $1;

-- name: UpsertMilitaryRankStamp :exec
INSERT INTO military_rank_stamps (profile_id, stars, achieved_at_ns)
VALUES ($1, $2, $3)
ON CONFLICT (profile_id) DO UPDATE SET
    stars = EXCLUDED.stars,
    achieved_at_ns = EXCLUDED.achieved_at_ns;
