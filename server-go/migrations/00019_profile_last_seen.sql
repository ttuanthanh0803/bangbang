-- +goose Up
ALTER TABLE profiles ADD COLUMN IF NOT EXISTS last_seen_sec BIGINT NOT NULL DEFAULT 0;

UPDATE profiles p
SET last_seen_sec = ga.last_seen_sec
FROM guild_accounts ga
WHERE ga.profile_id = p.profile_id
  AND ga.last_seen_sec > p.last_seen_sec;

-- +goose Down
ALTER TABLE profiles DROP COLUMN IF EXISTS last_seen_sec;
