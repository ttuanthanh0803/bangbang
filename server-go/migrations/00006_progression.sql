-- +goose Up
CREATE TABLE booster_profiles (
    profile_id BIGINT PRIMARY KEY REFERENCES profiles(profile_id) ON DELETE CASCADE,
    starter_received BOOLEAN NOT NULL DEFAULT FALSE,
    active_uuid TEXT NOT NULL DEFAULT '',
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE crystal_profiles (
    profile_id BIGINT PRIMARY KEY REFERENCES profiles(profile_id) ON DELETE CASCADE,
    boards_json JSONB NOT NULL,
    rolls_0 INTEGER NOT NULL DEFAULT 0,
    rolls_1 INTEGER NOT NULL DEFAULT 0,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE military_rank_stamps (
    profile_id BIGINT PRIMARY KEY REFERENCES profiles(profile_id) ON DELETE CASCADE,
    stars INTEGER NOT NULL DEFAULT 0,
    achieved_at_ns BIGINT NOT NULL DEFAULT 0
);

-- +goose Down
DROP TABLE IF EXISTS military_rank_stamps;
DROP TABLE IF EXISTS crystal_profiles;
DROP TABLE IF EXISTS booster_profiles;
