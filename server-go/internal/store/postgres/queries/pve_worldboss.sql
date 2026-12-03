-- name: GetPvEStamina :one
SELECT profile_id, thew, thew_buy, thew_vip, tickets, updated_at
FROM pve_stamina
WHERE profile_id = $1;

-- name: GetPvEStaminaForUpdate :one
SELECT profile_id, thew, thew_buy, thew_vip, tickets, updated_at
FROM pve_stamina
WHERE profile_id = $1
FOR UPDATE;

-- name: EnsurePvEStamina :one
INSERT INTO pve_stamina (profile_id, thew, thew_buy, thew_vip, tickets)
VALUES ($1, $2, 0, 0, $3)
ON CONFLICT (profile_id) DO UPDATE SET
    profile_id = EXCLUDED.profile_id
RETURNING profile_id, thew, thew_buy, thew_vip, tickets, updated_at;

-- name: DebitPvEStaminaAndTicket :one
UPDATE pve_stamina
SET thew = thew - $2,
    tickets = tickets - $3,
    updated_at = NOW()
WHERE profile_id = $1
  AND thew >= $2
  AND tickets >= $3
RETURNING profile_id, thew, thew_buy, thew_vip, tickets, updated_at;

-- name: CreditPvEStamina :one
UPDATE pve_stamina
SET thew = LEAST(32767, thew + $2),
    thew_buy = LEAST(32767, thew_buy + $3),
    updated_at = NOW()
WHERE profile_id = $1
RETURNING profile_id, thew, thew_buy, thew_vip, tickets, updated_at;

-- name: GetPvEProgress :one
SELECT profile_id, clears, best_grade, second_pet_earned, second_pet_pending, pending_v3, maps_json, hard_maps_json, last_run, updated_at
FROM pve_progress
WHERE profile_id = $1;

-- name: GetPvEProgressForUpdate :one
SELECT profile_id, clears, best_grade, second_pet_earned, second_pet_pending, pending_v3, maps_json, hard_maps_json, last_run, updated_at
FROM pve_progress
WHERE profile_id = $1
FOR UPDATE;

-- name: UpsertPvEProgress :one
INSERT INTO pve_progress (
    profile_id, clears, best_grade, second_pet_earned, second_pet_pending, pending_v3, maps_json, hard_maps_json, last_run, updated_at
)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, NOW())
ON CONFLICT (profile_id) DO UPDATE SET
    clears = EXCLUDED.clears,
    best_grade = EXCLUDED.best_grade,
    second_pet_earned = EXCLUDED.second_pet_earned,
    second_pet_pending = EXCLUDED.second_pet_pending,
    pending_v3 = EXCLUDED.pending_v3,
    maps_json = EXCLUDED.maps_json,
    hard_maps_json = EXCLUDED.hard_maps_json,
    last_run = EXCLUDED.last_run,
    updated_at = NOW()
RETURNING profile_id, clears, best_grade, second_pet_earned, second_pet_pending, pending_v3, maps_json, hard_maps_json, last_run, updated_at;

-- name: GetLatestWorldBossRound :one
SELECT id, start_ms, end_ms, hp, closed_ms, next_ms, revision
FROM world_boss_rounds
ORDER BY id DESC
LIMIT 1;

-- name: GetLatestWorldBossRoundForUpdate :one
SELECT id, start_ms, end_ms, hp, closed_ms, next_ms, revision
FROM world_boss_rounds
ORDER BY id DESC
LIMIT 1
FOR UPDATE;

-- name: GetWorldBossRoundByIDForUpdate :one
SELECT id, start_ms, end_ms, hp, closed_ms, next_ms, revision
FROM world_boss_rounds
WHERE id = $1
FOR UPDATE;

-- name: InsertWorldBossRound :one
INSERT INTO world_boss_rounds (start_ms, end_ms, hp, closed_ms, next_ms, revision)
VALUES ($1, $2, $3, NULL, NULL, 0)
RETURNING id, start_ms, end_ms, hp, closed_ms, next_ms, revision;

-- name: UpdateWorldBossRoundHP :one
UPDATE world_boss_rounds
SET hp = $2,
    revision = revision + 1
WHERE id = $1
RETURNING id, start_ms, end_ms, hp, closed_ms, next_ms, revision;

-- name: CloseWorldBossRound :one
UPDATE world_boss_rounds
SET closed_ms = $2,
    next_ms = $3,
    revision = revision + 1
WHERE id = $1 AND closed_ms IS NULL
RETURNING id, start_ms, end_ms, hp, closed_ms, next_ms, revision;

-- name: UpsertWorldBossContribution :one
INSERT INTO world_boss_contributions (round_id, profile_id, uuid, name, damage, attained_ms, reward_delivered)
VALUES ($1, $2, $3, $4, $5, $6, FALSE)
ON CONFLICT (round_id, profile_id) DO UPDATE SET
    uuid = EXCLUDED.uuid,
    name = EXCLUDED.name,
    damage = world_boss_contributions.damage + EXCLUDED.damage,
    attained_ms = GREATEST(world_boss_contributions.attained_ms, EXCLUDED.attained_ms)
RETURNING round_id, profile_id, uuid, name, damage, attained_ms, reward_delivered;

-- name: ListWorldBossContributions :many
SELECT round_id, profile_id, uuid, name, damage, attained_ms, reward_delivered
FROM world_boss_contributions
WHERE round_id = $1
ORDER BY damage DESC, attained_ms ASC, profile_id ASC;

-- name: MarkWorldBossRewardDelivered :execrows
UPDATE world_boss_contributions
SET reward_delivered = TRUE
WHERE round_id = $1 AND profile_id = $2 AND reward_delivered = FALSE;

-- name: UpdateProfileLevelAndExp :one
UPDATE profiles
SET level = $2,
    exp = $3,
    updated_at = NOW()
WHERE profile_id = $1
RETURNING *;
