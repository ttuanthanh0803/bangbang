-- +goose Up
CREATE TABLE IF NOT EXISTS pve_records (
    map_id INTEGER PRIMARY KEY,
    pass_time BIGINT NOT NULL DEFAULT 0,
    use_time INTEGER NOT NULL DEFAULT 0,
    players_json JSONB NOT NULL DEFAULT '[]'::jsonb,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

-- +goose Down
DROP TABLE IF EXISTS pve_records;
