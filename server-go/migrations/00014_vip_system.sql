-- +goose Up
ALTER TABLE profiles ADD COLUMN IF NOT EXISTS vip_expires_at BIGINT NOT NULL DEFAULT 0;
ALTER TABLE profiles ADD COLUMN IF NOT EXISTS super_vip_expires_at BIGINT NOT NULL DEFAULT 0;
ALTER TABLE profiles ADD COLUMN IF NOT EXISTS vip_points INTEGER NOT NULL DEFAULT 0;
ALTER TABLE profiles ADD COLUMN IF NOT EXISTS vip_daily_gift_date TEXT NOT NULL DEFAULT '';
ALTER TABLE profiles ADD COLUMN IF NOT EXISTS vip_claimed_level_gifts INTEGER[] NOT NULL DEFAULT '{}';

-- +goose Down
ALTER TABLE profiles DROP COLUMN IF EXISTS vip_claimed_level_gifts;
ALTER TABLE profiles DROP COLUMN IF EXISTS vip_daily_gift_date;
ALTER TABLE profiles DROP COLUMN IF EXISTS vip_points;
ALTER TABLE profiles DROP COLUMN IF EXISTS super_vip_expires_at;
ALTER TABLE profiles DROP COLUMN IF EXISTS vip_expires_at;
