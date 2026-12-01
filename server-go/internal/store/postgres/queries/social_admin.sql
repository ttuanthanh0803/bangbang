-- Guilds
-- name: CreateGuild :one
INSERT INTO guilds (
    name, level, coin, leader_profile_id, vice_profile_id, created_at_sec,
    settings, min_level, min_ladder, notice, recruit, channel, research_json
) VALUES (
    $1, $2, $3, $4, $5, $6,
    $7, $8, $9, $10, $11, $12, $13
)
RETURNING *;

-- name: GetGuildByID :one
SELECT * FROM guilds WHERE id = $1;

-- name: GetGuildByIDForUpdate :one
SELECT * FROM guilds WHERE id = $1 FOR UPDATE;

-- name: GetGuildByName :one
SELECT * FROM guilds WHERE LOWER(name) = LOWER($1);

-- name: ListGuilds :many
SELECT * FROM guilds ORDER BY id ASC;

-- name: UpdateGuild :exec
UPDATE guilds
SET name = $2, level = $3, coin = $4, leader_profile_id = $5, vice_profile_id = $6,
    settings = $7, min_level = $8, min_ladder = $9, notice = $10, recruit = $11,
    channel = $12, research_json = $13
WHERE id = $1;

-- name: DeleteGuild :exec
DELETE FROM guilds WHERE id = $1;

-- Guild Teams
-- name: CreateGuildTeam :one
INSERT INTO guild_teams (
    guild_id, name, leader_profile_id, created_at_sec, level, coin, glory, merit
) VALUES (
    $1, $2, $3, $4, $5, $6, $7, $8
)
RETURNING *;

-- name: GetGuildTeamByID :one
SELECT * FROM guild_teams WHERE id = $1;

-- name: ListGuildTeamsByGuild :many
SELECT * FROM guild_teams WHERE guild_id = $1 ORDER BY id ASC;

-- name: ListAllGuildTeams :many
SELECT * FROM guild_teams ORDER BY id ASC;

-- name: UpdateGuildTeam :exec
UPDATE guild_teams
SET name = $2, leader_profile_id = $3, level = $4, coin = $5, glory = $6, merit = $7
WHERE id = $1;

-- name: UpdateGuildTeamPvEFlag :exec
UPDATE guild_teams
SET coin = $2, ext_flag = $3, pve_flag_day = $4
WHERE id = $1;

-- name: DeleteGuildTeam :exec
DELETE FROM guild_teams WHERE id = $1;

-- Guild Members
-- name: UpsertGuildMember :exec
INSERT INTO guild_members (
    profile_id, guild_id, team_id, joined_at_sec, transferred_at_sec, merit, all_merit
) VALUES (
    $1, $2, $3, $4, $5, $6, $7
)
ON CONFLICT (profile_id) DO UPDATE SET
    guild_id = EXCLUDED.guild_id,
    team_id = EXCLUDED.team_id,
    joined_at_sec = EXCLUDED.joined_at_sec,
    transferred_at_sec = EXCLUDED.transferred_at_sec,
    merit = EXCLUDED.merit,
    all_merit = EXCLUDED.all_merit;

-- name: GetGuildMemberByProfile :one
SELECT * FROM guild_members WHERE profile_id = $1;

-- name: ListGuildMembersByGuild :many
SELECT * FROM guild_members WHERE guild_id = $1 ORDER BY profile_id ASC;

-- name: ListGuildMembersByTeam :many
SELECT * FROM guild_members WHERE team_id = $1 ORDER BY profile_id ASC;

-- name: CountGuildMembersByTeam :one
SELECT COUNT(*)::bigint FROM guild_members WHERE team_id = $1;

-- name: UpdateGuildMember :exec
UPDATE guild_members
SET team_id = $2, transferred_at_sec = $3, merit = $4, all_merit = $5
WHERE profile_id = $1;

-- name: DeleteGuildMember :exec
DELETE FROM guild_members WHERE profile_id = $1;

-- Guild Requests (applications & invites)
-- name: UpsertGuildRequest :exec
INSERT INTO guild_requests (
    guild_id, profile_id, team_id, kind, inviter, starter_profile_id, expires_at_sec
) VALUES (
    $1, $2, $3, $4, $5, $6, $7
)
ON CONFLICT (guild_id, profile_id, kind, team_id) DO UPDATE SET
    inviter = EXCLUDED.inviter,
    starter_profile_id = EXCLUDED.starter_profile_id,
    expires_at_sec = EXCLUDED.expires_at_sec;

-- name: GetGuildRequest :one
SELECT * FROM guild_requests
WHERE guild_id = $1 AND profile_id = $2 AND kind = $3 AND team_id = $4;

-- name: ListGuildApplicationsByGuild :many
SELECT * FROM guild_requests
WHERE guild_id = $1 AND kind = 'application'
ORDER BY profile_id ASC;

-- name: DeleteGuildRequestsByProfileKind :exec
DELETE FROM guild_requests WHERE profile_id = $1 AND kind = $2;

-- name: DeleteGuildApplication :exec
DELETE FROM guild_requests WHERE guild_id = $1 AND profile_id = $2 AND kind = 'application';

-- name: DeleteAllGuildApplications :exec
DELETE FROM guild_requests WHERE guild_id = $1 AND kind = 'application';

-- Guild Accounts
-- name: GetGuildAccount :one
SELECT * FROM guild_accounts WHERE profile_id = $1;

-- name: UpsertGuildAccount :exec
INSERT INTO guild_accounts (
    profile_id, learned_json, slots_json, flags, joined_day,
    donation_day, silver_donation, cash_donation, last_seen_sec
) VALUES (
    $1, $2, $3, $4, $5,
    $6, $7, $8, $9
)
ON CONFLICT (profile_id) DO UPDATE SET
    learned_json = EXCLUDED.learned_json,
    slots_json = EXCLUDED.slots_json,
    flags = EXCLUDED.flags,
    joined_day = EXCLUDED.joined_day,
    donation_day = EXCLUDED.donation_day,
    silver_donation = EXCLUDED.silver_donation,
    cash_donation = EXCLUDED.cash_donation,
    last_seen_sec = EXCLUDED.last_seen_sec;

-- name: UpdateGuildAccountLastSeen :exec
INSERT INTO guild_accounts (profile_id, last_seen_sec)
VALUES ($1, $2)
ON CONFLICT (profile_id) DO UPDATE SET
    last_seen_sec = EXCLUDED.last_seen_sec;

-- Offline Mails
-- name: InsertMail :exec
INSERT INTO mails (
    id, profile_id, recipient_json, subject, body, rewards_json, created_at_sec
) VALUES (
    $1, $2, $3, $4, $5, $6, $7
);

-- name: GetMailByIDForUpdate :one
SELECT * FROM mails WHERE id = $1 AND profile_id = $2 FOR UPDATE;

-- name: ListMailsByProfile :many
SELECT * FROM mails
WHERE profile_id = $1
ORDER BY created_at_sec DESC, id DESC
LIMIT $2 OFFSET $3;

-- name: ListUnreadMailsByProfile :many
SELECT * FROM mails
WHERE profile_id = $1 AND read_at_sec IS NULL
ORDER BY created_at_sec DESC, id DESC
LIMIT $2 OFFSET $3;

-- name: CountMailsByProfile :one
SELECT
    COUNT(*)::bigint AS total,
    COUNT(*) FILTER (WHERE read_at_sec IS NULL)::bigint AS unread,
    COUNT(*) FILTER (WHERE claimed_at_sec IS NULL)::bigint AS pending
FROM mails
WHERE profile_id = $1;

-- name: ListClaimedExpiredMails :many
SELECT * FROM mails
WHERE claimed_at_sec IS NOT NULL AND claimed_at_sec <= $1;

-- name: ListClaimedExpiredMailsByProfile :many
SELECT * FROM mails
WHERE profile_id = $1 AND claimed_at_sec IS NOT NULL AND claimed_at_sec <= $2;

-- name: ListClaimedReadMailsByProfile :many
SELECT * FROM mails
WHERE profile_id = $1 AND read_at_sec IS NOT NULL AND claimed_at_sec IS NOT NULL;

-- name: ListUnclaimedReadCountByProfile :one
SELECT COUNT(*)::bigint FROM mails
WHERE profile_id = $1 AND read_at_sec IS NOT NULL AND claimed_at_sec IS NULL;

-- name: ListOldestClaimedMailsByProfile :many
SELECT * FROM mails
WHERE profile_id = $1 AND claimed_at_sec IS NOT NULL
ORDER BY claimed_at_sec ASC, created_at_sec ASC, id ASC
LIMIT $2;

-- name: MarkMailRead :exec
UPDATE mails
SET read_at_sec = COALESCE(read_at_sec, $3)
WHERE id = $1 AND profile_id = $2;

-- name: MarkMailClaimed :execrows
UPDATE mails
SET claimed_at_sec = $3, claim_receipt_json = $4
WHERE id = $1 AND profile_id = $2 AND claimed_at_sec IS NULL;

-- name: DeleteMailByID :exec
DELETE FROM mails WHERE id = $1 AND profile_id = $2;

-- Mail Send Receipts
-- name: InsertMailSendReceipt :exec
INSERT INTO mail_send_receipts (
    request_id, payload_hash, mail_id, profile_id, recipient_json, created_at_sec
) VALUES (
    $1, $2, $3, $4, $5, $6
);

-- name: GetMailSendReceiptByRequestID :one
SELECT r.*, m.claimed_at_sec AS live_claimed_at_sec
FROM mail_send_receipts r
LEFT JOIN mails m ON m.id = r.mail_id
WHERE r.request_id = $1;

-- name: GetMailSendReceiptByMailID :one
SELECT * FROM mail_send_receipts
WHERE mail_id = $1 AND profile_id = $2;

-- name: UpdateMailSendReceiptClaimed :exec
UPDATE mail_send_receipts
SET claimed_at_sec = $3
WHERE mail_id = $1 AND profile_id = $2;

-- name: UpdateMailSendReceiptDeleted :exec
UPDATE mail_send_receipts
SET claimed_at_sec = $3, deleted_at_sec = $4
WHERE mail_id = $1 AND profile_id = $2;

-- Profile Lookup by Name or UUID
-- name: GetProfileByNameOrUUID :one
SELECT * FROM profiles
WHERE char_uuid = $1 OR name = $1
LIMIT 1;

-- name: GetProfileByNameInsensitive :one
SELECT * FROM profiles
WHERE LOWER(name) = LOWER($1)
LIMIT 1;

-- Player-to-player / Flash Mail queries
-- name: InsertPlayerMail :exec
INSERT INTO mails (
    id, profile_id, recipient_json, subject, body, rewards_json, created_at_sec,
    sender_profile_id, sender_name, mail_type, send_mode, cash_num, items_json, tank_json
) VALUES (
    $1, $2, $3, $4, $5, $6, $7,
    $8, $9, $10, $11, $12, $13, $14
);

-- name: UpdateMailAttachments :exec
UPDATE mails
SET cash_num = $3,
    items_json = $4,
    tank_json = $5,
    send_mode = $6,
    rewards_json = $7,
    claimed_at_sec = $8,
    read_at_sec = COALESCE(read_at_sec, $9)
WHERE id = $1 AND profile_id = $2;

-- name: ReturnMailToSender :exec
UPDATE mails
SET profile_id = $3,
    recipient_json = $4,
    sender_profile_id = $5,
    sender_name = $6,
    mail_type = $7,
    send_mode = $8,
    read_at_sec = NULL
WHERE id = $1 AND profile_id = $2;

-- name: DeleteGarageTankByUUID :exec
DELETE FROM garage_tanks
WHERE profile_id = $1 AND uuid = $2;
