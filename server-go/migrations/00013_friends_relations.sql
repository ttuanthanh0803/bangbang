-- +goose Up
CREATE TABLE friendships (
    profile_id BIGINT NOT NULL REFERENCES profiles(profile_id) ON DELETE CASCADE,
    friend_profile_id BIGINT NOT NULL REFERENCES profiles(profile_id) ON DELETE CASCADE,
    created_at_sec BIGINT NOT NULL,
    PRIMARY KEY (profile_id, friend_profile_id),
    CHECK (profile_id <> friend_profile_id)
);

CREATE INDEX idx_friendships_friend ON friendships(friend_profile_id);

CREATE TABLE friend_applies (
    target_profile_id BIGINT NOT NULL REFERENCES profiles(profile_id) ON DELETE CASCADE,
    applicant_profile_id BIGINT NOT NULL REFERENCES profiles(profile_id) ON DELETE CASCADE,
    apply_origin SMALLINT NOT NULL DEFAULT 0,
    created_at_sec BIGINT NOT NULL,
    PRIMARY KEY (target_profile_id, applicant_profile_id),
    CHECK (target_profile_id <> applicant_profile_id)
);

CREATE INDEX idx_friend_applies_applicant ON friend_applies(applicant_profile_id);

CREATE TABLE player_relations (
    profile_id BIGINT NOT NULL REFERENCES profiles(profile_id) ON DELETE CASCADE,
    target_profile_id BIGINT NOT NULL REFERENCES profiles(profile_id) ON DELETE CASCADE,
    relation_type INTEGER NOT NULL,
    created_at_sec BIGINT NOT NULL,
    PRIMARY KEY (profile_id, target_profile_id, relation_type),
    CHECK (profile_id <> target_profile_id)
);

CREATE INDEX idx_player_relations_target ON player_relations(target_profile_id, relation_type);

-- +goose Down
DROP INDEX IF EXISTS idx_player_relations_target;
DROP TABLE IF EXISTS player_relations;
DROP INDEX IF EXISTS idx_friend_applies_applicant;
DROP TABLE IF EXISTS friend_applies;
DROP INDEX IF EXISTS idx_friendships_friend;
DROP TABLE IF EXISTS friendships;

