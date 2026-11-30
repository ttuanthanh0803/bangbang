-- +goose Up
ALTER TABLE profiles ADD COLUMN IF NOT EXISTS cashback_times BIGINT NOT NULL DEFAULT 0;
ALTER TABLE profiles ADD COLUMN IF NOT EXISTS cashback_picked BIGINT NOT NULL DEFAULT 0;

-- +goose Down
ALTER TABLE profiles DROP COLUMN IF EXISTS cashback_picked;
ALTER TABLE profiles DROP COLUMN IF EXISTS cashback_times;
