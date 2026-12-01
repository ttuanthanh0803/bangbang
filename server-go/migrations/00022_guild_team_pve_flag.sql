-- +goose Up
ALTER TABLE guild_teams
    ADD COLUMN ext_flag INTEGER NOT NULL DEFAULT 0,
    ADD COLUMN pve_flag_day TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE guild_teams
    DROP COLUMN IF EXISTS pve_flag_day,
    DROP COLUMN IF EXISTS ext_flag;
