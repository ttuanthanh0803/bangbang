-- name: InsertMatchCommitIfAbsent :one
INSERT INTO match_commits (
    match_id, profile_id, mode, map_id, winner_camp,
    kills, deaths, assists, reward_gold, reward_silver
)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
ON CONFLICT (match_id) DO NOTHING
RETURNING match_id, profile_id, mode, map_id, winner_camp, kills, deaths, assists, reward_gold, reward_silver, committed_at;

-- name: GetMatchCommit :one
SELECT match_id, profile_id, mode, map_id, winner_camp, kills, deaths, assists, reward_gold, reward_silver, committed_at
FROM match_commits
WHERE match_id = $1;

-- name: CreditProfileCurrencies :one
UPDATE profiles
SET gold = gold + $2,
    silver = silver + $3,
    updated_at = NOW()
WHERE profile_id = $1
RETURNING profile_id, gold, silver;
