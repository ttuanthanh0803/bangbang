-- +goose Up
CREATE TABLE pve_progress (
    profile_id BIGINT PRIMARY KEY REFERENCES profiles(profile_id) ON DELETE CASCADE,
    clears INTEGER NOT NULL DEFAULT 0 CHECK (clears >= 0),
    best_grade SMALLINT NOT NULL DEFAULT 0 CHECK (best_grade >= 0),
    second_pet_earned BOOLEAN NOT NULL DEFAULT FALSE,
    second_pet_pending BOOLEAN NOT NULL DEFAULT FALSE,
    pending_v3 INTEGER NOT NULL DEFAULT 0 CHECK (pending_v3 >= 0),
    maps_json JSONB NOT NULL DEFAULT '{}'::jsonb,
    hard_maps_json JSONB NOT NULL DEFAULT '{}'::jsonb,
    last_run TEXT NOT NULL DEFAULT '',
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE pve_stamina (
    profile_id BIGINT PRIMARY KEY REFERENCES profiles(profile_id) ON DELETE CASCADE,
    thew INTEGER NOT NULL DEFAULT 100 CHECK (thew >= 0 AND thew <= 32767),
    thew_buy INTEGER NOT NULL DEFAULT 0 CHECK (thew_buy >= 0 AND thew_buy <= 32767),
    thew_vip INTEGER NOT NULL DEFAULT 0 CHECK (thew_vip >= 0 AND thew_vip <= 32767),
    tickets INTEGER NOT NULL DEFAULT 3 CHECK (tickets >= 0),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE world_boss_rounds (
    id BIGSERIAL PRIMARY KEY,
    start_ms BIGINT NOT NULL,
    end_ms BIGINT NOT NULL,
    hp BIGINT NOT NULL CHECK (hp >= 0),
    closed_ms BIGINT,
    next_ms BIGINT,
    revision INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE world_boss_contributions (
    round_id BIGINT NOT NULL REFERENCES world_boss_rounds(id) ON DELETE CASCADE,
    profile_id BIGINT NOT NULL REFERENCES profiles(profile_id) ON DELETE CASCADE,
    uuid TEXT NOT NULL DEFAULT '',
    name TEXT NOT NULL DEFAULT '',
    damage BIGINT NOT NULL DEFAULT 0 CHECK (damage >= 0),
    attained_ms BIGINT NOT NULL DEFAULT 0,
    reward_delivered BOOLEAN NOT NULL DEFAULT FALSE,
    PRIMARY KEY (round_id, profile_id)
);

CREATE INDEX idx_wb_contributions_ranking
    ON world_boss_contributions(round_id, damage DESC, attained_ms ASC, profile_id ASC);

-- +goose Down
DROP INDEX IF EXISTS idx_wb_contributions_ranking;
DROP TABLE IF EXISTS world_boss_contributions;
DROP TABLE IF EXISTS world_boss_rounds;
DROP TABLE IF EXISTS pve_stamina;
DROP TABLE IF EXISTS pve_progress;
