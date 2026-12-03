-- +goose Up
CREATE TABLE IF NOT EXISTS profile_skin_chips (
    profile_id BIGINT NOT NULL REFERENCES profiles(profile_id) ON DELETE CASCADE,
    skin_item_id INTEGER NOT NULL,
    schedule INTEGER NOT NULL DEFAULT 0,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (profile_id, skin_item_id)
);

-- +goose Down
DROP TABLE IF EXISTS profile_skin_chips;
