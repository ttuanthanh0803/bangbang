-- +goose Up
CREATE SEQUENCE IF NOT EXISTS profile_id_seq START WITH 30000800 INCREMENT BY 1;

CREATE TABLE profiles (
    profile_id BIGINT PRIMARY KEY DEFAULT nextval('profile_id_seq'),
    username TEXT UNIQUE NOT NULL REFERENCES users(username) ON DELETE CASCADE,
    char_uuid TEXT UNIQUE NOT NULL,
    name TEXT NOT NULL,
    level SMALLINT NOT NULL DEFAULT 1,
    sex SMALLINT NOT NULL DEFAULT 1,
    vip_level SMALLINT NOT NULL DEFAULT 0,
    avatar INTEGER NOT NULL DEFAULT 2801001,
    decorate_id INTEGER NOT NULL DEFAULT 0,
    inventory_slots SMALLINT NOT NULL DEFAULT 90,
    selected_tank_uuid TEXT NOT NULL DEFAULT '',
    tank_id INTEGER NOT NULL DEFAULT 10000001,
    tank_level SMALLINT NOT NULL DEFAULT 1,
    tank_strength SMALLINT NOT NULL DEFAULT 0,
    tank_ext INTEGER NOT NULL DEFAULT 0,
    halo_id INTEGER NOT NULL DEFAULT 0,
    skin_frame_type SMALLINT NOT NULL DEFAULT 0,
    gold BIGINT NOT NULL DEFAULT 0 CHECK (gold >= 0),
    silver BIGINT NOT NULL DEFAULT 0 CHECK (silver >= 0),
    voucher BIGINT NOT NULL DEFAULT 0 CHECK (voucher >= 0),
    honor BIGINT NOT NULL DEFAULT 0 CHECK (honor >= 0),
    crystal BIGINT NOT NULL DEFAULT 0 CHECK (crystal >= 0),
    present_point BIGINT NOT NULL DEFAULT 0 CHECK (present_point >= 0),
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE garage_tanks (
    profile_id BIGINT NOT NULL REFERENCES profiles(profile_id) ON DELETE CASCADE,
    ordinal INTEGER NOT NULL,
    uuid TEXT NOT NULL,
    tank_id INTEGER NOT NULL,
    level SMALLINT NOT NULL DEFAULT 1,
    n_exp INTEGER NOT NULL DEFAULT 0,
    ext_flag INTEGER NOT NULL DEFAULT 0,
    stth_level SMALLINT NOT NULL DEFAULT 0,
    external_id INTEGER NOT NULL DEFAULT 0,
    war_count INTEGER NOT NULL DEFAULT 0,
    week_war_count INTEGER NOT NULL DEFAULT 0,
    cont_type SMALLINT NOT NULL DEFAULT 0,
    cash_hire SMALLINT NOT NULL DEFAULT 0,
    coin_hire SMALLINT NOT NULL DEFAULT 0,
    exist_time INTEGER NOT NULL DEFAULT 0,
    halo_id INTEGER NOT NULL DEFAULT 0,
    skin_frame_type SMALLINT NOT NULL DEFAULT 0,
    own_time INTEGER NOT NULL DEFAULT 0,
    stth_count SMALLINT NOT NULL DEFAULT 0,
    com_skill_id INTEGER NOT NULL DEFAULT 0,
    crystal_scheme_id SMALLINT NOT NULL DEFAULT 0,
    tal_page_uuid TEXT NOT NULL DEFAULT '',
    prof_val INTEGER NOT NULL DEFAULT 0,
    battle_gains INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (profile_id, uuid)
);

CREATE INDEX idx_garage_tanks_profile_ordinal ON garage_tanks(profile_id, ordinal);

CREATE TABLE inventory_items (
    profile_id BIGINT NOT NULL REFERENCES profiles(profile_id) ON DELETE CASCADE,
    container INTEGER NOT NULL,
    uuid TEXT NOT NULL,
    template_id INTEGER NOT NULL,
    life_time INTEGER NOT NULL DEFAULT 0,
    ext_flag INTEGER NOT NULL DEFAULT 0,
    count INTEGER NOT NULL DEFAULT 1,
    level SMALLINT NOT NULL DEFAULT 0,
    up_level SMALLINT NOT NULL DEFAULT 0,
    exp INTEGER NOT NULL DEFAULT 0,
    rank SMALLINT NOT NULL DEFAULT 0,
    up_cost INTEGER NOT NULL DEFAULT 0,
    rank_cost INTEGER NOT NULL DEFAULT 0,
    create_time INTEGER NOT NULL DEFAULT 0,
    slot_no SMALLINT NOT NULL DEFAULT 0,
    PRIMARY KEY (profile_id, container, uuid)
);

CREATE INDEX idx_inventory_profile_container ON inventory_items(profile_id, container, slot_no);

CREATE TABLE profile_settings (
    profile_id BIGINT NOT NULL REFERENCES profiles(profile_id) ON DELETE CASCADE,
    setting_key INTEGER NOT NULL,
    value TEXT NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (profile_id, setting_key)
);

-- +goose Down
DROP TABLE IF EXISTS profile_settings;
DROP INDEX IF EXISTS idx_inventory_profile_container;
DROP TABLE IF EXISTS inventory_items;
DROP INDEX IF EXISTS idx_garage_tanks_profile_ordinal;
DROP TABLE IF EXISTS garage_tanks;
DROP TABLE IF EXISTS profiles;
DROP SEQUENCE IF EXISTS profile_id_seq;
