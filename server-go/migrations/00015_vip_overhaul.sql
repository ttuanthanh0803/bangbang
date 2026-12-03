-- +goose Up
ALTER TABLE profiles ADD COLUMN IF NOT EXISTS vip_points_today INTEGER NOT NULL DEFAULT 0;
ALTER TABLE profiles ADD COLUMN IF NOT EXISTS vip_points_date TEXT NOT NULL DEFAULT '';
ALTER TABLE profiles ADD COLUMN IF NOT EXISTS vip_decay_date TEXT NOT NULL DEFAULT '';
ALTER TABLE profiles ADD COLUMN IF NOT EXISTS vip_thew_date TEXT NOT NULL DEFAULT '';
ALTER TABLE profiles ADD COLUMN IF NOT EXISTS golden_pool INTEGER NOT NULL DEFAULT 0;

UPDATE profiles
SET vip_level = 0,
    vip_expires_at = 0,
    super_vip_expires_at = 0,
    vip_points = 0,
    vip_points_today = 0,
    vip_points_date = '',
    vip_decay_date = '',
    vip_thew_date = '',
    vip_daily_gift_date = '',
    vip_claimed_level_gifts = '{}',
    golden_pool = 0;

UPDATE pve_stamina SET thew_vip = 0;

DELETE FROM inventory_items
WHERE (template_id BETWEEN 2200001 AND 2200030)
   OR template_id IN (8410001, 8410002, 8410005, 8410006, 8410007)
   OR (template_id BETWEEN 2001101 AND 2001135);

-- +goose Down
ALTER TABLE profiles DROP COLUMN IF EXISTS golden_pool;
ALTER TABLE profiles DROP COLUMN IF EXISTS vip_thew_date;
ALTER TABLE profiles DROP COLUMN IF EXISTS vip_decay_date;
ALTER TABLE profiles DROP COLUMN IF EXISTS vip_points_date;
ALTER TABLE profiles DROP COLUMN IF EXISTS vip_points_today;
