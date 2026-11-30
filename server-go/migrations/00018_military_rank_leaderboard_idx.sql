-- +goose Up
WITH per_tank AS (
    SELECT profile_id,
           tank_id,
           GREATEST(1, LEAST(6, MAX(level)))::integer - 1 AS tank_stars
    FROM garage_tanks
    WHERE cont_type = 0
    GROUP BY profile_id, tank_id
),
computed AS (
    SELECT gt_profiles.profile_id,
           COALESCE(SUM(pt.tank_stars), 0)::integer AS stars
    FROM (SELECT DISTINCT profile_id FROM garage_tanks) gt_profiles
    LEFT JOIN per_tank pt ON pt.profile_id = gt_profiles.profile_id
    GROUP BY gt_profiles.profile_id
)
INSERT INTO military_rank_stamps (profile_id, stars, achieved_at_ns)
SELECT c.profile_id,
       c.stars,
       (EXTRACT(EPOCH FROM NOW()) * 1000000000)::bigint
FROM computed c
ON CONFLICT (profile_id) DO UPDATE
SET stars = EXCLUDED.stars,
    achieved_at_ns = CASE
        WHEN military_rank_stamps.stars = EXCLUDED.stars THEN military_rank_stamps.achieved_at_ns
        ELSE EXCLUDED.achieved_at_ns
    END
WHERE military_rank_stamps.stars <> EXCLUDED.stars;

DELETE FROM military_rank_stamps m
WHERE NOT EXISTS (
    SELECT 1 FROM garage_tanks gt WHERE gt.profile_id = m.profile_id
);

CREATE INDEX IF NOT EXISTS idx_military_rank_leaderboard
    ON military_rank_stamps (stars DESC, achieved_at_ns ASC, profile_id ASC);

CREATE INDEX IF NOT EXISTS idx_rank_entries_owner_bots
    ON rank_entries (season_id, owner_id)
    WHERE is_bot = TRUE;

-- +goose Down
DROP INDEX IF EXISTS idx_rank_entries_owner_bots;
DROP INDEX IF EXISTS idx_military_rank_leaderboard;
