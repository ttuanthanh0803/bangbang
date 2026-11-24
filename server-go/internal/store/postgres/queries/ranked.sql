-- name: GetMaxRankSeasonID :one
SELECT COALESCE(MAX(season_id), 0)::integer AS max_season_id
FROM rank_seasons;

-- name: InsertRankSeasonIfAbsent :exec
INSERT INTO rank_seasons (season_id, starts_at, ends_at)
VALUES ($1, $2, $3)
ON CONFLICT (season_id) DO NOTHING;

-- name: DeleteOldRankSeasons :exec
DELETE FROM rank_seasons
WHERE season_id < $1;

-- name: GetRankSeason :one
SELECT season_id, starts_at, ends_at
FROM rank_seasons
WHERE season_id = $1;

-- name: EnsureRankEntry :exec
INSERT INTO rank_entries (
    season_id, entry_key, profile_id, owner_id, is_bot, object_id,
    rating, updated_ms, data
)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
ON CONFLICT (season_id, entry_key) DO NOTHING;

-- name: GetRankEntry :one
SELECT season_id, entry_key, profile_id, owner_id, is_bot, object_id,
       rating, played, wins, losses, draws, updated_ms, data
FROM rank_entries
WHERE season_id = $1 AND entry_key = $2;

-- name: GetRankEntryForUpdate :one
SELECT season_id, entry_key, profile_id, owner_id, is_bot, object_id,
       rating, played, wins, losses, draws, updated_ms, data
FROM rank_entries
WHERE season_id = $1 AND entry_key = $2
FOR UPDATE;

-- name: UpdateRankEntry :exec
UPDATE rank_entries
SET rating = $3,
    played = played + 1,
    wins = wins + $4,
    losses = losses + $5,
    draws = draws + $6,
    updated_ms = $7,
    data = $8
WHERE season_id = $1 AND entry_key = $2;

-- name: ListRankEntriesForOwner :many
SELECT season_id, entry_key, profile_id, owner_id, is_bot, object_id,
       rating, played, wins, losses, draws, updated_ms, data
FROM rank_entries
WHERE season_id = $1 AND (is_bot = FALSE OR owner_id = $2)
ORDER BY rating DESC, is_bot ASC, updated_ms ASC, object_id ASC, entry_key ASC;

-- name: InsertMatchHistoryIfAbsent :one
INSERT INTO match_history (profile_id, match_uuid, season_id, ended_ms, ranked, summary)
VALUES ($1, $2, $3, $4, $5, $6)
ON CONFLICT (profile_id, match_uuid) DO NOTHING
RETURNING profile_id, match_uuid, season_id, ended_ms, ranked, summary;

-- name: GetMatchHistoryEntry :one
SELECT profile_id, match_uuid, season_id, ended_ms, ranked, summary
FROM match_history
WHERE profile_id = $1 AND match_uuid = $2;

-- name: UpdateMatchHistorySummary :exec
UPDATE match_history
SET summary = $3
WHERE profile_id = $1 AND match_uuid = $2;

-- name: ListRecentMatchHistory :many
SELECT profile_id, match_uuid, season_id, ended_ms, ranked, summary
FROM match_history
WHERE profile_id = $1
ORDER BY ended_ms DESC, match_uuid DESC
LIMIT $2;

-- name: PruneOldMatchHistory :exec
DELETE FROM match_history AS mh_outer
WHERE mh_outer.profile_id = $1
  AND mh_outer.match_uuid NOT IN (
      SELECT mh_inner.match_uuid
      FROM match_history AS mh_inner
      WHERE mh_inner.profile_id = $1
      ORDER BY mh_inner.ended_ms DESC, mh_inner.match_uuid DESC
      LIMIT $2
  );

-- name: GetCustomBotSetup :one
SELECT profile_id, setup, updated_at
FROM custom_bot_setups
WHERE profile_id = $1;

-- name: UpsertCustomBotSetup :exec
INSERT INTO custom_bot_setups (profile_id, setup, updated_at)
VALUES ($1, $2, NOW())
ON CONFLICT (profile_id) DO UPDATE SET
    setup = EXCLUDED.setup,
    updated_at = NOW();
