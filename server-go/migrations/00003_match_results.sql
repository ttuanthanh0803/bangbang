-- +goose Up
CREATE TABLE match_commits (
    match_id TEXT PRIMARY KEY,
    profile_id BIGINT NOT NULL REFERENCES profiles(profile_id) ON DELETE CASCADE,
    mode TEXT NOT NULL,
    map_id INTEGER NOT NULL,
    winner_camp SMALLINT NOT NULL,
    kills INTEGER NOT NULL DEFAULT 0,
    deaths INTEGER NOT NULL DEFAULT 0,
    assists INTEGER NOT NULL DEFAULT 0,
    reward_gold BIGINT NOT NULL DEFAULT 0 CHECK (reward_gold >= 0),
    reward_silver BIGINT NOT NULL DEFAULT 0 CHECK (reward_silver >= 0),
    committed_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX idx_match_commits_profile_time ON match_commits(profile_id, committed_at DESC);

-- +goose Down
DROP INDEX IF EXISTS idx_match_commits_profile_time;
DROP TABLE IF EXISTS match_commits;
