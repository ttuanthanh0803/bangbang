-- +goose Up
CREATE TABLE IF NOT EXISTS roulette_pools (
    roulette_type INTEGER PRIMARY KEY,
    gift_pool BIGINT NOT NULL DEFAULT 10000 CHECK (gift_pool >= 0),
    season_id INTEGER NOT NULL DEFAULT 1,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

INSERT INTO roulette_pools (roulette_type, gift_pool, season_id)
VALUES
    (13, 10000, 1)
ON CONFLICT (roulette_type) DO NOTHING;

CREATE TABLE IF NOT EXISTS roulette_player_stats (
    roulette_type INTEGER NOT NULL,
    season_id INTEGER NOT NULL,
    profile_id BIGINT NOT NULL REFERENCES profiles(profile_id) ON DELETE CASCADE,
    spin_count INTEGER NOT NULL DEFAULT 0 CHECK (spin_count >= 0),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (roulette_type, season_id, profile_id)
);

CREATE INDEX IF NOT EXISTS idx_roulette_stats_rank
    ON roulette_player_stats (roulette_type, season_id, spin_count DESC, updated_at ASC, profile_id ASC);

CREATE TABLE IF NOT EXISTS roulette_awards (
    id BIGSERIAL PRIMARY KEY,
    roulette_type INTEGER NOT NULL,
    profile_id BIGINT NOT NULL REFERENCES profiles(profile_id) ON DELETE CASCADE,
    char_name TEXT NOT NULL,
    roll_id INTEGER NOT NULL,
    item_count INTEGER NOT NULL,
    created_at BIGINT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_roulette_awards_recent
    ON roulette_awards (roulette_type, id DESC);

-- +goose Down
DROP TABLE IF EXISTS roulette_awards;
DROP TABLE IF EXISTS roulette_player_stats;
DROP TABLE IF EXISTS roulette_pools;
