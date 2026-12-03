-- name: GetRoulettePool :one
SELECT *
FROM roulette_pools
WHERE roulette_type = $1;

-- name: GetRoulettePoolForUpdate :one
SELECT *
FROM roulette_pools
WHERE roulette_type = $1
FOR UPDATE;

-- name: EnsureRoulettePoolRow :exec
INSERT INTO roulette_pools (roulette_type, gift_pool, season_id)
VALUES ($1, $2, 1)
ON CONFLICT (roulette_type) DO NOTHING;

-- name: UpdateRoulettePoolGift :one
UPDATE roulette_pools
SET gift_pool = $2,
    updated_at = NOW()
WHERE roulette_type = $1
RETURNING *;

-- name: UpsertRoulettePlayerSpin :one
INSERT INTO roulette_player_stats (roulette_type, season_id, profile_id, spin_count, updated_at)
VALUES ($1, $2, $3, $4, NOW())
ON CONFLICT (roulette_type, season_id, profile_id) DO UPDATE
SET spin_count = roulette_player_stats.spin_count + EXCLUDED.spin_count,
    updated_at = NOW()
RETURNING spin_count;

-- name: GetRoulettePlayerSpin :one
SELECT COALESCE(
    (SELECT spin_count FROM roulette_player_stats WHERE roulette_type = $1 AND season_id = $2 AND profile_id = $3),
    0
)::integer AS spin_count;

-- name: InsertRouletteAward :one
INSERT INTO roulette_awards (roulette_type, profile_id, char_name, roll_id, item_count, created_at)
VALUES ($1, $2, $3, $4, $5, $6)
RETURNING *;

-- name: ListRecentRouletteAwards :many
SELECT id, roulette_type, profile_id, char_name, roll_id, item_count, created_at
FROM roulette_awards
WHERE roulette_type = $1
ORDER BY id DESC
LIMIT $2;
