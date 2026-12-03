-- +goose Up
CREATE TABLE quest_progress (
    profile_id BIGINT NOT NULL REFERENCES profiles(profile_id) ON DELETE CASCADE,
    quest_id INTEGER NOT NULL,
    period_key TEXT NOT NULL DEFAULT '',
    progress INTEGER NOT NULL DEFAULT 0 CHECK (progress >= 0),
    completed_at_sec BIGINT,
    claimed_at_sec BIGINT,
    PRIMARY KEY (profile_id, quest_id, period_key)
);

CREATE INDEX idx_quest_progress_profile_period
    ON quest_progress(profile_id, period_key);

CREATE TABLE quest_daily_chests (
    profile_id BIGINT NOT NULL REFERENCES profiles(profile_id) ON DELETE CASCADE,
    period_key TEXT NOT NULL,
    milestone INTEGER NOT NULL CHECK (milestone IN (20, 40, 60, 80, 100)),
    claimed_at_sec BIGINT NOT NULL,
    PRIMARY KEY (profile_id, period_key, milestone)
);

-- +goose Down
DROP TABLE IF EXISTS quest_daily_chests;
DROP INDEX IF EXISTS idx_quest_progress_profile_period;
DROP TABLE IF EXISTS quest_progress;
