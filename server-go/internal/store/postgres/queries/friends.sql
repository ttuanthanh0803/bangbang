-- Friends & Relations

-- name: AdvisoryLockProfile :exec
SELECT pg_advisory_xact_lock((75001::bigint << 32) | ($1::bigint & 4294967295::bigint));

-- name: GetProfileByNameLower :one
SELECT * FROM profiles WHERE LOWER(name) = LOWER($1) ORDER BY profile_id ASC LIMIT 1;

-- name: UpdateProfileLastSeen :exec
UPDATE profiles SET last_seen_sec = $2 WHERE profile_id = $1;

-- name: GetProfileSetting :one
SELECT value FROM profile_settings WHERE profile_id = $1 AND setting_key = $2;

-- name: GetProfileRankRating :one
SELECT COALESCE((
    SELECT re.rating FROM rank_entries re
    WHERE re.season_id = COALESCE((SELECT MAX(season_id) FROM rank_seasons), 0)
      AND re.entry_key = 'human:' || $1::bigint::text
    LIMIT 1
), 0)::integer AS rank_rating;

-- name: GetProfileGuildTeamInfo :one
SELECT
    gm.guild_id,
    g.level AS guild_level,
    g.name AS guild_name,
    gm.team_id,
    COALESCE(gt.level, 0)::bigint AS team_level,
    COALESCE(gt.name, '')::text AS team_name
FROM guild_members gm
JOIN guilds g ON g.id = gm.guild_id
LEFT JOIN guild_teams gt ON gt.id = gm.team_id
WHERE gm.profile_id = $1;

-- name: ListFriendProfiles :many
SELECT
    p.profile_id, p.char_uuid, p.name, p.level, p.sex, p.vip_level,
    p.avatar, p.decorate_id,
    GREATEST(p.last_seen_sec, COALESCE(ga.last_seen_sec, 0))::bigint AS last_seen_sec,
    COALESCE((
        SELECT re.rating FROM rank_entries re
        WHERE re.season_id = COALESCE((SELECT MAX(season_id) FROM rank_seasons), 0)
          AND re.entry_key = 'human:' || p.profile_id::text
        LIMIT 1
    ), 0)::integer AS rank_rating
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
    p.char_uuid, p.name, p.avatar, p.level, p.vip_level, p.sex,
    COALESCE((
        SELECT re.rating FROM rank_entries re
        WHERE re.season_id = COALESCE((SELECT MAX(season_id) FROM rank_seasons), 0)
          AND re.entry_key = 'human:' || p.profile_id::text
        LIMIT 1
    ), 0)::integer AS rank_rating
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
    GREATEST(p.last_seen_sec, COALESCE(ga.last_seen_sec, 0))::bigint AS last_seen_sec,
    COALESCE((
        SELECT re.rating FROM rank_entries re
        WHERE re.season_id = COALESCE((SELECT MAX(season_id) FROM rank_seasons), 0)
          AND re.entry_key = 'human:' || p.profile_id::text
        LIMIT 1
    ), 0)::integer AS rank_rating
FROM player_relations r
JOIN profiles p ON p.profile_id = r.target_profile_id
LEFT JOIN guild_accounts ga ON ga.profile_id = p.profile_id
WHERE r.profile_id = $1
ORDER BY r.created_at_sec ASC, p.profile_id ASC;

-- name: ListActiveBoosterItemsForProfiles :many
SELECT ii.*
FROM inventory_items ii
JOIN booster_profiles bp
  ON bp.profile_id = ii.profile_id
 AND bp.active_uuid = ii.uuid
WHERE ii.container = 5
  AND ii.count > 0
  AND ii.profile_id = ANY($1::bigint[]);

-- name: ListQuickAddOnlineCandidates :many
SELECT p.*
FROM profiles p
WHERE p.profile_id = ANY($2::bigint[])
  AND p.profile_id <> $1
  AND NOT EXISTS (
      SELECT 1 FROM friendships f
      WHERE f.profile_id = $1 AND f.friend_profile_id = p.profile_id
  )
  AND NOT EXISTS (
      SELECT 1 FROM player_relations r
      WHERE r.relation_type = 2
        AND ((r.profile_id = $1 AND r.target_profile_id = p.profile_id)
          OR (r.profile_id = p.profile_id AND r.target_profile_id = $1))
  )
  AND NOT EXISTS (
      SELECT 1 FROM friend_applies a
      WHERE (a.target_profile_id = $1 AND a.applicant_profile_id = p.profile_id)
         OR (a.target_profile_id = p.profile_id AND a.applicant_profile_id = $1)
  )
  AND NOT EXISTS (
      SELECT 1 FROM profile_settings ps
      WHERE ps.profile_id = p.profile_id
        AND ps.setting_key = 79
        AND ps.value ~ '^[0-9]+$'
        AND (ps.value::bigint & 32768) <> 0
  )
LIMIT $3;

-- name: ListQuickAddCandidates :many
SELECT p.*
FROM profiles p
WHERE p.profile_id <> $1
  AND NOT EXISTS (
      SELECT 1 FROM friendships f
      WHERE f.profile_id = $1 AND f.friend_profile_id = p.profile_id
  )
  AND NOT EXISTS (
      SELECT 1 FROM player_relations r
      WHERE r.relation_type = 2
        AND ((r.profile_id = $1 AND r.target_profile_id = p.profile_id)
          OR (r.profile_id = p.profile_id AND r.target_profile_id = $1))
  )
  AND NOT EXISTS (
      SELECT 1 FROM friend_applies a
      WHERE (a.target_profile_id = $1 AND a.applicant_profile_id = p.profile_id)
         OR (a.target_profile_id = p.profile_id AND a.applicant_profile_id = $1)
  )
  AND NOT EXISTS (
      SELECT 1 FROM profile_settings ps
      WHERE ps.profile_id = p.profile_id
        AND ps.setting_key = 79
        AND ps.value ~ '^[0-9]+$'
        AND (ps.value::bigint & 32768) <> 0
  )
ORDER BY p.last_seen_sec DESC, p.profile_id DESC
LIMIT $2;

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

