-- Friends & Relations

-- name: GetProfileByNameLower :one
SELECT * FROM profiles WHERE LOWER(name) = LOWER($1) LIMIT 1;

-- name: GetProfileSetting :one
SELECT value FROM profile_settings WHERE profile_id = $1 AND setting_key = $2;

-- name: ListFriendProfiles :many
SELECT
    p.profile_id, p.char_uuid, p.name, p.level, p.sex, p.vip_level,
    p.avatar, p.decorate_id,
    COALESCE(ga.last_seen_sec, 0)::bigint AS last_seen_sec
FROM friendships f
JOIN profiles p ON p.profile_id = f.friend_profile_id
LEFT JOIN guild_accounts ga ON ga.profile_id = p.profile_id
WHERE f.profile_id = $1
ORDER BY f.created_at_sec ASC, p.profile_id ASC;

-- name: CountFriends :one
SELECT COUNT(*)::bigint FROM friendships WHERE profile_id = $1;

-- name: IsFriend :one
SELECT EXISTS(
    SELECT 1 FROM friendships WHERE profile_id = $1 AND friend_profile_id = $2
)::boolean;

-- name: InsertFriendshipPair :exec
INSERT INTO friendships (profile_id, friend_profile_id, created_at_sec)
VALUES ($1, $2, $3), ($2, $1, $3)
ON CONFLICT DO NOTHING;

-- name: DeleteFriendshipPair :exec
DELETE FROM friendships
WHERE (profile_id = $1 AND friend_profile_id = $2)
   OR (profile_id = $2 AND friend_profile_id = $1);

-- name: ListFriendApplies :many
SELECT
    a.applicant_profile_id, a.apply_origin, a.created_at_sec,
    p.char_uuid, p.name, p.avatar, p.level, p.vip_level, p.sex
FROM friend_applies a
JOIN profiles p ON p.profile_id = a.applicant_profile_id
WHERE a.target_profile_id = $1
ORDER BY a.created_at_sec ASC, a.applicant_profile_id ASC;

-- name: CountFriendApplies :one
SELECT COUNT(*)::bigint FROM friend_applies WHERE target_profile_id = $1;

-- name: HasFriendApply :one
SELECT EXISTS(
    SELECT 1 FROM friend_applies WHERE target_profile_id = $1 AND applicant_profile_id = $2
)::boolean;

-- name: UpsertFriendApply :exec
INSERT INTO friend_applies (target_profile_id, applicant_profile_id, apply_origin, created_at_sec)
VALUES ($1, $2, $3, $4)
ON CONFLICT (target_profile_id, applicant_profile_id) DO NOTHING;

-- name: DeleteFriendApply :exec
DELETE FROM friend_applies WHERE target_profile_id = $1 AND applicant_profile_id = $2;

-- name: DeleteFriendAppliesBetween :exec
DELETE FROM friend_applies
WHERE (target_profile_id = $1 AND applicant_profile_id = $2)
   OR (target_profile_id = $2 AND applicant_profile_id = $1);

-- name: DeleteAllFriendAppliesForTarget :exec
DELETE FROM friend_applies WHERE target_profile_id = $1;

-- name: ListRelationsByProfile :many
SELECT
    r.relation_type, r.created_at_sec,
    p.profile_id, p.char_uuid, p.name, p.level, p.sex, p.vip_level,
    p.avatar, p.decorate_id,
    COALESCE(ga.last_seen_sec, 0)::bigint AS last_seen_sec
FROM player_relations r
JOIN profiles p ON p.profile_id = r.target_profile_id
LEFT JOIN guild_accounts ga ON ga.profile_id = p.profile_id
WHERE r.profile_id = $1
ORDER BY r.created_at_sec ASC, p.profile_id ASC;

-- name: CountRelationsByType :one
SELECT COUNT(*)::bigint FROM player_relations WHERE profile_id = $1 AND relation_type = $2;

-- name: HasRelation :one
SELECT EXISTS(
    SELECT 1 FROM player_relations
    WHERE profile_id = $1 AND target_profile_id = $2 AND relation_type = $3
)::boolean;

-- name: UpsertRelation :exec
INSERT INTO player_relations (profile_id, target_profile_id, relation_type, created_at_sec)
VALUES ($1, $2, $3, $4)
ON CONFLICT (profile_id, target_profile_id, relation_type) DO NOTHING;

-- name: DeleteRelation :exec
DELETE FROM player_relations
WHERE profile_id = $1 AND target_profile_id = $2 AND relation_type = $3;

