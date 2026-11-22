-- +goose Up
CREATE TABLE rank_seasons (
    season_id INTEGER PRIMARY KEY,
    starts_at BIGINT NOT NULL,
    ends_at BIGINT NOT NULL
);

CREATE TABLE rank_entries (
    season_id INTEGER NOT NULL REFERENCES rank_seasons(season_id) ON DELETE CASCADE,
    entry_key TEXT NOT NULL,
    profile_id BIGINT NOT NULL,
    owner_id BIGINT NOT NULL,
    is_bot BOOLEAN NOT NULL DEFAULT FALSE,
    object_id INTEGER NOT NULL DEFAULT 0,
    rating INTEGER NOT NULL CHECK (rating BETWEEN 1000 AND 32767),
    played INTEGER NOT NULL DEFAULT 0,
    wins INTEGER NOT NULL DEFAULT 0,
    losses INTEGER NOT NULL DEFAULT 0,
    draws INTEGER NOT NULL DEFAULT 0,
    updated_ms BIGINT NOT NULL,
    data JSONB NOT NULL DEFAULT '{}'::jsonb,
    PRIMARY KEY (season_id, entry_key)
);

CREATE INDEX idx_rank_entries_order
    ON rank_entries(season_id, rating DESC, is_bot ASC, updated_ms ASC, object_id ASC, entry_key ASC);

CREATE TABLE match_history (
    profile_id BIGINT NOT NULL REFERENCES profiles(profile_id) ON DELETE CASCADE,
    match_uuid TEXT NOT NULL,
    season_id INTEGER NOT NULL REFERENCES rank_seasons(season_id) ON DELETE CASCADE,
    ended_ms BIGINT NOT NULL,
    ranked BOOLEAN NOT NULL DEFAULT FALSE,
    summary JSONB NOT NULL,
    PRIMARY KEY (profile_id, match_uuid)
);

CREATE INDEX idx_match_history_recent
    ON match_history(profile_id, ended_ms DESC, match_uuid DESC);

CREATE TABLE custom_bot_setups (
    profile_id BIGINT PRIMARY KEY REFERENCES profiles(profile_id) ON DELETE CASCADE,
    setup JSONB NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

-- +goose Down
DROP TABLE IF EXISTS custom_bot_setups;
DROP INDEX IF EXISTS idx_match_history_recent;
DROP TABLE IF EXISTS match_history;
DROP INDEX IF EXISTS idx_rank_entries_order;
DROP TABLE IF EXISTS rank_entries;
DROP TABLE IF EXISTS rank_seasons;
