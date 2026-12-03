-- name: ListMilitaryRankPage :many
SELECT
    m.profile_id,
    m.stars,
    m.achieved_at_ns,
    p.char_uuid,
    p.name AS char_name,
    p.level AS char_level,
    p.sex AS char_sex,
    p.avatar AS char_avatar,
    p.decorate_id AS char_decorate,
    p.vip_expires_at,
    p.super_vip_expires_at,
    p.vip_points,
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
    COALESCE(p.sex, 1)::smallint AS prof_sex,
    COALESCE(p.avatar, 0)::integer AS prof_avatar,
    COALESCE(p.decorate_id, 0)::integer AS prof_decorate_id,
    COALESCE(p.tank_id, 0)::integer AS prof_tank_id,
    COALESCE(p.tank_level, 0)::smallint AS prof_tank_level,
    COALESCE(p.tank_ext, 0)::integer AS prof_tank_ext,
    COALESCE(p.halo_id, 0)::integer AS prof_halo_id,
    COALESCE(p.vip_expires_at, 0)::bigint AS prof_vip_expires_at,
    COALESCE(p.super_vip_expires_at, 0)::bigint AS prof_super_vip_expires_at,
    COALESCE(p.vip_points, 0)::integer AS prof_vip_points,
    COALESCE(gteam.name, '')::text AS prof_team_name
FROM rank_entries e
LEFT JOIN profiles p ON e.is_bot = FALSE AND p.profile_id = e.profile_id
LEFT JOIN guild_members gm ON e.is_bot = FALSE AND gm.profile_id = p.profile_id
LEFT JOIN guild_teams gteam ON gm.team_id > 0 AND gteam.id = gm.team_id
WHERE e.season_id = $1
  AND (e.is_bot = FALSE OR e.owner_id = $2)
ORDER BY e.rating DESC, e.is_bot ASC, e.updated_ms ASC, e.object_id ASC, e.entry_key ASC;

-- name: ListCurrentSeasonRankedEntries :many
SELECT
    season_id,
    entry_key,
    profile_id,
    owner_id,
    is_bot,
    object_id,
    rating,
    played,
    wins,
    losses,
    draws,
    updated_ms,
    data,
    prof_id,
    prof_char_uuid,
    prof_name,
    prof_level,
    prof_sex,
    prof_avatar,
    prof_decorate_id,
    prof_tank_id,
    prof_tank_level,
    prof_tank_ext,
    prof_halo_id,
    prof_vip_expires_at,
    prof_super_vip_expires_at,
    prof_vip_points,
    prof_team_name
FROM (
    SELECT
        $1::integer AS season_id,
        COALESCE(e.entry_key, 'human:' || p.profile_id::text)::text AS entry_key,
        p.profile_id::bigint AS profile_id,
        COALESCE(e.owner_id, p.profile_id)::bigint AS owner_id,
        FALSE AS is_bot,
        0::integer AS object_id,
        COALESCE(e.rating, 1000)::integer AS rating,
        COALESCE(e.played, 0)::integer AS played,
        COALESCE(e.wins, 0)::integer AS wins,
        COALESCE(e.losses, 0)::integer AS losses,
        COALESCE(e.draws, 0)::integer AS draws,
        COALESCE(e.updated_ms, 9223372036854775807::bigint)::bigint AS updated_ms,
        COALESCE(e.data, '{}'::jsonb) AS data,
        p.profile_id::bigint AS prof_id,
        p.char_uuid::text AS prof_char_uuid,
        p.name::text AS prof_name,
        p.level::smallint AS prof_level,
        p.sex::smallint AS prof_sex,
        p.avatar::integer AS prof_avatar,
        p.decorate_id::integer AS prof_decorate_id,
        COALESCE(mt.tank_id, p.tank_id)::integer AS prof_tank_id,
        COALESCE(mt.level, p.tank_level)::smallint AS prof_tank_level,
        COALESCE(mt.external_id, p.tank_ext)::integer AS prof_tank_ext,
        COALESCE(mt.halo_id, p.halo_id)::integer AS prof_halo_id,
        p.vip_expires_at::bigint AS prof_vip_expires_at,
        p.super_vip_expires_at::bigint AS prof_super_vip_expires_at,
        p.vip_points::integer AS prof_vip_points,
        COALESCE(gteam.name, '')::text AS prof_team_name
    FROM profiles p
    LEFT JOIN LATERAL (
        SELECT e0.entry_key, e0.owner_id, e0.rating, e0.played, e0.wins, e0.losses, e0.draws, e0.updated_ms, e0.data
        FROM rank_entries e0
        WHERE e0.season_id = $1 AND e0.is_bot = FALSE AND e0.profile_id = p.profile_id
        ORDER BY e0.rating DESC, e0.updated_ms ASC
        LIMIT 1
    ) e ON TRUE
    LEFT JOIN LATERAL (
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
    LEFT JOIN guild_teams gteam ON gm.team_id > 0 AND gteam.id = gm.team_id

    UNION ALL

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
        0::bigint AS prof_id,
        ''::text AS prof_char_uuid,
        ''::text AS prof_name,
        0::smallint AS prof_level,
        1::smallint AS prof_sex,
        0::integer AS prof_avatar,
        0::integer AS prof_decorate_id,
        0::integer AS prof_tank_id,
        0::smallint AS prof_tank_level,
        0::integer AS prof_tank_ext,
        0::integer AS prof_halo_id,
        0::bigint AS prof_vip_expires_at,
        0::bigint AS prof_super_vip_expires_at,
        0::integer AS prof_vip_points,
        ''::text AS prof_team_name
    FROM rank_entries e
    WHERE e.season_id = $1
      AND e.is_bot = TRUE
      AND e.owner_id = $2
) combined
ORDER BY rating DESC, is_bot ASC, updated_ms ASC, prof_level DESC, object_id ASC, profile_id ASC, entry_key ASC;

-- name: ListTopPowerTanks :many
SELECT DISTINCT ON (gt.tank_id)
    p.profile_id,
    p.char_uuid,
    p.name AS char_name,
    gt.tank_id,
    gt.level AS tank_level,
    gt.external_id,
    gt.halo_id,
    p.vip_expires_at,
    p.super_vip_expires_at,
    p.vip_points
FROM garage_tanks gt
JOIN profiles p ON p.profile_id = gt.profile_id
ORDER BY gt.tank_id ASC, gt.prof_val DESC, gt.level DESC, gt.stth_level DESC, p.profile_id ASC;

-- name: ListTankRankPage :many
WITH ranked_tanks AS (
    SELECT DISTINCT ON (gt.profile_id)
        gt.profile_id,
        gt.prof_val,
        gt.level AS tank_level,
        gt.stth_level AS tank_hp_level
    FROM garage_tanks gt
    WHERE gt.tank_id = $1
    ORDER BY gt.profile_id, gt.prof_val DESC, gt.level DESC, gt.stth_level DESC, gt.ordinal ASC
)
SELECT
    rt.profile_id,
    p.char_uuid,
    p.name AS char_name,
    p.level AS char_level,
    p.vip_expires_at,
    p.super_vip_expires_at,
    p.vip_points,
    rt.prof_val,
    rt.tank_level,
    rt.tank_hp_level,
    (SELECT COUNT(*)::bigint FROM ranked_tanks) AS total_count
FROM ranked_tanks rt
JOIN profiles p ON p.profile_id = rt.profile_id
ORDER BY rt.prof_val DESC, rt.tank_level DESC, rt.tank_hp_level DESC, rt.profile_id ASC
LIMIT $2 OFFSET $3;

-- name: CountTankRankEntries :one
SELECT COUNT(DISTINCT gt.profile_id)::bigint
FROM garage_tanks gt
WHERE gt.tank_id = $1;

-- name: GetTankRankPositionByIdentity :one
WITH ranked_tanks AS (
    SELECT DISTINCT ON (gt.profile_id)
        gt.profile_id,
        gt.prof_val,
        gt.level AS tank_level,
        gt.stth_level AS tank_hp_level
    FROM garage_tanks gt
    WHERE gt.tank_id = $1
    ORDER BY gt.profile_id, gt.prof_val DESC, gt.level DESC, gt.stth_level DESC, gt.ordinal ASC
),
target AS (
    SELECT rt.profile_id, rt.prof_val, rt.tank_level, rt.tank_hp_level
    FROM profiles p
    JOIN ranked_tanks rt ON rt.profile_id = p.profile_id
    WHERE p.profile_id = $2 OR p.char_uuid = $3
    LIMIT 1
)
SELECT COALESCE((
    SELECT 1 + (
        SELECT COUNT(*)::bigint
        FROM ranked_tanks r2
        WHERE r2.prof_val > t.prof_val
           OR (r2.prof_val = t.prof_val AND r2.tank_level > t.tank_level)
           OR (r2.prof_val = t.prof_val AND r2.tank_level = t.tank_level AND r2.tank_hp_level > t.tank_hp_level)
           OR (r2.prof_val = t.prof_val AND r2.tank_level = t.tank_level AND r2.tank_hp_level = t.tank_hp_level AND r2.profile_id < t.profile_id)
    )
    FROM target t
), 0)::bigint AS rank_pos;

-- name: ListHelperRankPage :many
SELECT
    p.profile_id,
    p.char_uuid,
    p.name AS char_name,
    p.level AS char_level,
    p.sex AS char_sex,
    p.avatar AS char_avatar,
    p.vip_expires_at,
    p.super_vip_expires_at,
    p.vip_points,
    COALESCE(gteam.name, '')::text AS team_name,
    COALESCE(mt.tank_id, p.tank_id)::integer AS main_tank_id,
    COALESCE(mt.level, p.tank_level)::smallint AS main_tank_level,
    COALESCE(mt.external_id, p.tank_ext)::integer AS main_tank_ext,
    COALESCE(mt.halo_id, p.halo_id)::integer AS main_tank_halo_id,
    i.uuid AS booster_uuid,
    i.template_id AS booster_id,
    i.rank AS booster_rank,
    i.rank_cost AS booster_rank_cost,
    i.level AS booster_level,
    i.up_level AS booster_up_level,
    i.up_cost AS booster_up_cost,
    (SELECT COUNT(*)::bigint FROM inventory_items i2 WHERE i2.container = 5 AND i2.count = 1 AND i2.template_id > 0) AS total_count
FROM inventory_items i
JOIN profiles p ON p.profile_id = i.profile_id
LEFT JOIN LATERAL (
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
LEFT JOIN guild_teams gteam ON gm.team_id > 0 AND gteam.id = gm.team_id
WHERE i.container = 5
  AND i.count = 1
  AND i.template_id > 0
ORDER BY i.rank DESC, i.up_level DESC, i.level DESC, i.profile_id ASC, i.uuid ASC
LIMIT $1 OFFSET $2;

-- name: CountHelperRankEntries :one
SELECT COUNT(*)::bigint
FROM inventory_items i
WHERE i.container = 5
  AND i.count = 1
  AND i.template_id > 0;
