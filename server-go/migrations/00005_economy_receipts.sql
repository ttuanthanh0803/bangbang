-- +goose Up
CREATE TABLE shop_receipts (
    profile_id BIGINT NOT NULL REFERENCES profiles(profile_id) ON DELETE CASCADE,
    operation_id TEXT NOT NULL,
    intent_hash TEXT NOT NULL,
    receipt_json JSONB NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (profile_id, operation_id)
);

-- +goose Down
DROP TABLE IF EXISTS shop_receipts;
