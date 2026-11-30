-- name: ListMilitaryRankPage :many
SELECT
    m.profile_id,
    m.stars,
    m.achieved_at_ns,
    p.char_uuid,
    p.name AS char_name,
    p.level AS char_level,
    p.avatar AS char_avatar,
    p.decorate_id AS char_decorate,
    mt.tank_id AS main_tank_id,
    mt.level AS main_tank_level,
    mt.external_id AS main_tank_ext,
    mt.halo_id AS main_tank_halo_id,
    COALESCE(g.id, 0)::bigint AS guild_id,
    COALESCE(g.level, 0)::integer AS guild_level,
    COALESCE(g.name, '')::text AS guild_name,
    COALESCE(gteam.id, 0)::bigint AS team_id,
    COALESCE(gteam.level, 0)::integer AS team_level,
    COALESCE(gteam.name, '')::text AS team_name,
    (SELECT COUNT(*)::bigint FROM military_rank_stamps m2 WHERE EXISTS (SELECT 1 FROM garage_tanks g2 WHERE g2.profile_id = m2.profile_id)) AS total_count
FROM military_rank_stamps m
JOIN profiles p ON p.profile_id = m.profile_id
JOIN LATERAL (
    SELECT gt0.tank_id, gt0.level, gt0.external_id, gt0.halo_id
    FROM garage_tanks gt0
    WHERE gt0.profile_id = p.profile_id
    ORDER BY CASE
        WHEN p.selected_tank_uuid <> '' THEN (gt0.uuid = p.selected_tank_uuid)
        ELSE (gt0.tank_id = p.tank_id)
    END DESC, gt0.ordinal ASC
    LIMIT 1
) mt ON TRUE
LEFT JOIN guild_members gm ON gm.profile_id = p.profile_id
LEFT JOIN guilds g ON g.id = gm.guild_id
LEFT JOIN guild_teams gteam ON gm.team_id > 0 AND gteam.id = gm.team_id
ORDER BY m.stars DESC, m.achieved_at_ns ASC, m.profile_id ASC
LIMIT $1 OFFSET $2;

-- name: CountMilitaryRankEntries :one
SELECT COUNT(*)::bigint
FROM military_rank_stamps m
WHERE EXISTS (SELECT 1 FROM garage_tanks gt WHERE gt.profile_id = m.profile_id);

-- name: GetMilitaryRankPositionByIdentity :one
WITH target AS (
    SELECT m.profile_id, m.stars, m.achieved_at_ns
    FROM profiles p
    JOIN military_rank_stamps m ON m.profile_id = p.profile_id
    WHERE (p.profile_id = $1 OR p.char_uuid = $2)
      AND EXISTS (SELECT 1 FROM garage_tanks gt WHERE gt.profile_id = p.profile_id)
    LIMIT 1
)
SELECT COALESCE((
    SELECT 1 + (
        SELECT COUNT(*)::bigint
        FROM military_rank_stamps m2
        WHERE EXISTS (SELECT 1 FROM garage_tanks gt2 WHERE gt2.profile_id = m2.profile_id)
          AND (
              m2.stars > t.stars
              OR (m2.stars = t.stars AND m2.achieved_at_ns < t.achieved_at_ns)
              OR (m2.stars = t.stars AND m2.achieved_at_ns = t.achieved_at_ns AND m2.profile_id < t.profile_id)
          )
    )
    FROM target t
), 0)::bigint AS rank_pos;

-- name: ListRankedEntriesWithProfile :many
SELECT
    e.season_id,
    e.entry_key,
    e.profile_id,
    e.owner_id,
    e.is_bot,
    e.object_id,
    e.rating,
    e.played,
    e.wins,
    e.losses,
    e.draws,
    e.updated_ms,
    e.data,
    COALESCE(p.profile_id, 0)::bigint AS prof_id,
    COALESCE(p.char_uuid, '')::text AS prof_char_uuid,
    COALESCE(p.name, '')::text AS prof_name,
    COALESCE(p.level, 0)::smallint AS prof_level,
    COALESCE(p.avatar, 0)::integer AS prof_avatar,
    COALESCE(p.decorate_id, 0)::integer AS prof_decorate_id,
    COALESCE(p.tank_id, 0)::integer AS prof_tank_id,
    COALESCE(p.tank_level, 0)::smallint AS prof_tank_level,
    COALESCE(p.tank_ext, 0)::integer AS prof_tank_ext,
    COALESCE(p.halo_id, 0)::integer AS prof_halo_id
FROM rank_entries e
LEFT JOIN profiles p ON e.is_bot = FALSE AND p.profile_id = e.profile_id
WHERE e.season_id = $1
  AND (e.is_bot = FALSE OR e.owner_id = $2)
ORDER BY e.rating DESC, e.is_bot ASC, e.updated_ms ASC, e.object_id ASC, e.entry_key ASC;
