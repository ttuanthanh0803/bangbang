-- +goose Up
ALTER TABLE mails
    ADD COLUMN sender_profile_id BIGINT NOT NULL DEFAULT 0,
    ADD COLUMN sender_name TEXT NOT NULL DEFAULT 'Quản trị offline',
    ADD COLUMN mail_type INT NOT NULL DEFAULT 1,
    ADD COLUMN send_mode INT NOT NULL DEFAULT 4,
    ADD COLUMN cash_num INT NOT NULL DEFAULT 0,
    ADD COLUMN items_json JSONB NOT NULL DEFAULT '[]'::jsonb,
    ADD COLUMN tank_json JSONB;

-- +goose Down
ALTER TABLE mails
    DROP COLUMN IF EXISTS tank_json,
    DROP COLUMN IF EXISTS items_json,
    DROP COLUMN IF EXISTS cash_num,
    DROP COLUMN IF EXISTS send_mode,
    DROP COLUMN IF EXISTS mail_type,
    DROP COLUMN IF EXISTS sender_name,
    DROP COLUMN IF EXISTS sender_profile_id;
