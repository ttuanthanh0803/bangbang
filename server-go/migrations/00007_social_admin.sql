-- +goose Up
CREATE TABLE guilds (
    id BIGSERIAL PRIMARY KEY,
    name TEXT NOT NULL,
    level INTEGER NOT NULL DEFAULT 1,
    coin BIGINT NOT NULL DEFAULT 1000 CHECK (coin >= 0),
    leader_profile_id BIGINT NOT NULL,
    vice_profile_id BIGINT NOT NULL DEFAULT 0,
    created_at_sec BIGINT NOT NULL,
    settings INTEGER NOT NULL DEFAULT 0,
    min_level INTEGER NOT NULL DEFAULT 1,
    min_ladder INTEGER NOT NULL DEFAULT 0,
    notice TEXT NOT NULL DEFAULT '',
    recruit TEXT NOT NULL DEFAULT '',
    channel TEXT NOT NULL DEFAULT '',
    research_json JSONB NOT NULL DEFAULT '{}'::jsonb
);

CREATE UNIQUE INDEX idx_guilds_name_lower ON guilds (LOWER(name));

CREATE TABLE guild_teams (
    id BIGSERIAL PRIMARY KEY,
    guild_id BIGINT NOT NULL REFERENCES guilds(id) ON DELETE CASCADE,
    name TEXT NOT NULL,
    leader_profile_id BIGINT NOT NULL DEFAULT 0,
    created_at_sec BIGINT NOT NULL,
    level INTEGER NOT NULL DEFAULT 1,
    coin BIGINT NOT NULL DEFAULT 1000 CHECK (coin >= 0),
    glory BIGINT NOT NULL DEFAULT 0,
    merit BIGINT NOT NULL DEFAULT 0
);

CREATE UNIQUE INDEX idx_guild_teams_name_lower ON guild_teams (LOWER(name));
CREATE INDEX idx_guild_teams_guild ON guild_teams(guild_id);

CREATE TABLE guild_members (
    profile_id BIGINT PRIMARY KEY REFERENCES profiles(profile_id) ON DELETE CASCADE,
    guild_id BIGINT NOT NULL REFERENCES guilds(id) ON DELETE CASCADE,
    team_id BIGINT NOT NULL REFERENCES guild_teams(id) ON DELETE CASCADE,
    joined_at_sec BIGINT NOT NULL,
    transferred_at_sec BIGINT NOT NULL DEFAULT 0,
    merit BIGINT NOT NULL DEFAULT 0,
    all_merit BIGINT NOT NULL DEFAULT 0
);

CREATE INDEX idx_guild_members_guild ON guild_members(guild_id);
CREATE INDEX idx_guild_members_team ON guild_members(team_id);

CREATE TABLE guild_requests (
    guild_id BIGINT NOT NULL REFERENCES guilds(id) ON DELETE CASCADE,
    profile_id BIGINT NOT NULL REFERENCES profiles(profile_id) ON DELETE CASCADE,
    team_id BIGINT NOT NULL DEFAULT 0,
    kind TEXT NOT NULL CHECK (kind IN ('application', 'invite')),
    inviter TEXT NOT NULL DEFAULT '',
    starter_profile_id BIGINT NOT NULL DEFAULT 0,
    expires_at_sec BIGINT NOT NULL DEFAULT 0,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (guild_id, profile_id, kind, team_id)
);

CREATE TABLE guild_accounts (
    profile_id BIGINT PRIMARY KEY REFERENCES profiles(profile_id) ON DELETE CASCADE,
    learned_json JSONB NOT NULL DEFAULT '{}'::jsonb,
    slots_json JSONB NOT NULL DEFAULT '{}'::jsonb,
    flags INTEGER NOT NULL DEFAULT 0,
    joined_day TEXT NOT NULL DEFAULT '',
    donation_day TEXT NOT NULL DEFAULT '',
    silver_donation BIGINT NOT NULL DEFAULT 0,
    cash_donation BIGINT NOT NULL DEFAULT 0,
    last_seen_sec BIGINT NOT NULL DEFAULT 0
);

CREATE TABLE mails (
    id TEXT PRIMARY KEY,
    profile_id BIGINT NOT NULL REFERENCES profiles(profile_id) ON DELETE CASCADE,
    recipient_json JSONB NOT NULL,
    subject TEXT NOT NULL,
    body TEXT NOT NULL,
    rewards_json JSONB NOT NULL,
    created_at_sec BIGINT NOT NULL,
    read_at_sec BIGINT,
    claimed_at_sec BIGINT,
    claim_receipt_json JSONB
);

CREATE INDEX idx_mails_profile_created ON mails(profile_id, created_at_sec DESC, id DESC);
CREATE INDEX idx_mails_claimed ON mails(claimed_at_sec) WHERE claimed_at_sec IS NOT NULL;

CREATE TABLE mail_send_receipts (
    request_id TEXT PRIMARY KEY,
    payload_hash TEXT NOT NULL,
    mail_id TEXT UNIQUE NOT NULL,
    profile_id BIGINT NOT NULL,
    recipient_json JSONB NOT NULL,
    created_at_sec BIGINT NOT NULL,
    claimed_at_sec BIGINT,
    deleted_at_sec BIGINT
);

-- +goose Down
DROP TABLE IF EXISTS mail_send_receipts;
DROP INDEX IF EXISTS idx_mails_claimed;
DROP INDEX IF EXISTS idx_mails_profile_created;
DROP TABLE IF EXISTS mails;
DROP TABLE IF EXISTS guild_accounts;
DROP TABLE IF EXISTS guild_requests;
DROP INDEX IF EXISTS idx_guild_members_team;
DROP INDEX IF EXISTS idx_guild_members_guild;
DROP TABLE IF EXISTS guild_members;
DROP INDEX IF EXISTS idx_guild_teams_guild;
DROP INDEX IF EXISTS idx_guild_teams_name_lower;
DROP TABLE IF EXISTS guild_teams;
DROP INDEX IF EXISTS idx_guilds_name_lower;
DROP TABLE IF EXISTS guilds;
