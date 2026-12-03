-- +goose Up
CREATE TABLE chat_mutes (
    profile_id BIGINT PRIMARY KEY REFERENCES profiles(profile_id) ON DELETE CASCADE,
    muted_until_sec BIGINT NOT NULL,
    reason TEXT NOT NULL DEFAULT '',
    muted_by TEXT NOT NULL DEFAULT '',
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_profiles_name_lower ON profiles (LOWER(name));

-- +goose Down
DROP INDEX IF EXISTS idx_profiles_name_lower;
DROP TABLE IF EXISTS chat_mutes;
