#!/usr/bin/env python3
"""One-time export of static gamedata from SQLite & data_configs into data/gamedata/."""

from __future__ import annotations

import base64
import hashlib
import json
import sqlite3
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
DATA_DIR = ROOT / 'data'
GAMEDATA_DIR = DATA_DIR / 'gamedata'
XMLPACK_DIR = DATA_DIR / 'xmlpack'
DATA_CONFIGS_DIR = ROOT / 'server' / 'data_configs'

STATIC_SETTING_NAMES = (
    'map101_walls',
    'cosmetic_shop_catalog',
    'skin_effect_maps',
    'garage_trailer',
    'character_seed_v1',
    'quanvu_hint_client',
)

WORLD_BOSS_PINS = {
    'world_boss_map_40002.json': '030a19ca33a817ec503061c457787807c7be6f8de4d360e34be4509eec7f795b',
    'world_boss_template_changes.json': 'eb4cc4034c85bc7b743f976d1630a01f4051a89ef82746694af062497617d518',
}

STARTER_PROFILE = {
    'version': 1,
    'level': 1,
    'sex': 1,
    'vip_level': 0,
    'avatar': 2801001,
    'decorate_id': 0,
    'inventory_slots': 90,
    'selected_tank_id': 10000001,
    'currency': {
        'gold': 1000,
        'silver': 5000,
        'voucher': 0,
    },
    'tanks': [
        {'tank_id': 10000001, 'level': 1, 'stth_level': 0},
        {'tank_id': 10000002, 'level': 1, 'stth_level': 0},
        {'tank_id': 10000008, 'level': 1, 'stth_level': 0},
        {'tank_id': 10000072, 'level': 1, 'stth_level': 0},
    ],
}


def sha256_bytes(raw: bytes) -> str:
    return hashlib.sha256(raw).hexdigest()


def write_bytes(path: Path, data: bytes) -> None:
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_bytes(data)


def write_json(path: Path, obj: object) -> None:
    raw = json.dumps(obj, ensure_ascii=False, indent=2, sort_keys=True) + '\n'
    write_bytes(path, raw.encode('utf-8'))


def main() -> int:
    db_path = DATA_DIR / 'bangbang.sqlite3'
    if not db_path.is_file():
        raise FileNotFoundError(f'Missing SQLite database: {db_path}')

    db = sqlite3.connect(db_path.as_uri() + '?mode=ro', uri=True)
    try:
        # 1. Export all 71 battle_map_* settings.
        battle_maps = db.execute(
            "SELECT name, value FROM settings WHERE name LIKE 'battle_map_%' ORDER BY name"
        ).fetchall()
        if len(battle_maps) != 71:
            raise RuntimeError(f'Expected 71 battle_map_* entries, got {len(battle_maps)}')
        for name, value in battle_maps:
            json.loads(value)
            write_bytes(GAMEDATA_DIR / 'battle_maps' / f'{name}.json', value.encode('utf-8'))

        # 2. Export the 6 required static settings.
        static_values: dict[str, str] = {}
        for name in STATIC_SETTING_NAMES:
            row = db.execute('SELECT value FROM settings WHERE name=?', (name,)).fetchone()
            if row is None:
                raise RuntimeError(f'Missing required setting: {name}')
            json.loads(row[0])
            static_values[name] = row[0]
            write_bytes(GAMEDATA_DIR / 'static' / f'{name}.json', row[0].encode('utf-8'))

        # 3. Export lobby_frames (54 frames).
        lobby_rows = db.execute(
            'SELECT ordinal, message_id, frame FROM lobby_frames ORDER BY ordinal'
        ).fetchall()
        if len(lobby_rows) != 54:
            raise RuntimeError(f'Expected 54 lobby_frames, got {len(lobby_rows)}')
        lobby_frames = [
            {
                'ordinal': int(ordinal),
                'message_id': int(message_id),
                'frame_b64': base64.b64encode(bytes(frame)).decode('ascii'),
            }
            for ordinal, message_id, frame in lobby_rows
        ]
        write_json(GAMEDATA_DIR / 'lobby_frames.json', lobby_frames)

        # 4. Export http_bootstrap (28 entries).
        bootstrap_rows = db.execute(
            'SELECT name, payload FROM http_bootstrap ORDER BY name'
        ).fetchall()
        if len(bootstrap_rows) != 28:
            raise RuntimeError(f'Expected 28 http_bootstrap entries, got {len(bootstrap_rows)}')
        http_bootstrap = [
            {
                'name': str(name),
                'payload_b64': base64.b64encode(bytes(payload)).decode('ascii'),
            }
            for name, payload in bootstrap_rows
        ]
        write_json(GAMEDATA_DIR / 'http_bootstrap.json', http_bootstrap)

        # 5. Copy and verify pinned World Boss config files.
        for fname, expected_sha in WORLD_BOSS_PINS.items():
            raw = (DATA_CONFIGS_DIR / fname).read_bytes()
            actual_sha = sha256_bytes(raw)
            if actual_sha != expected_sha:
                raise RuntimeError(
                    f'World Boss pin mismatch for {fname}: got {actual_sha}, want {expected_sha}'
                )
            write_bytes(GAMEDATA_DIR / 'world_boss' / fname, raw)

        # 6. Validate and write starter_profile.json.
        cosmetic_catalog = json.loads(static_values['cosmetic_shop_catalog'])
        avatar_key = str(STARTER_PROFILE['avatar'])
        if avatar_key not in cosmetic_catalog:
            raise RuntimeError(f'Starter avatar {avatar_key} missing from cosmetic_shop_catalog')
        for tank in STARTER_PROFILE['tanks']:
            tid = str(tank['tank_id'])
            lv = str(tank['level'])
            base_hit = db.execute(
                'SELECT 1 FROM client_TankBaseTemplate_table WHERE nTankId=?', (tid,)
            ).fetchone()
            up_hit = db.execute(
                'SELECT 1 FROM client_TankUpTemplate_table WHERE nTankId=? AND nLevel=?', (tid, lv)
            ).fetchone()
            if not base_hit or not up_hit:
                raise RuntimeError(f'Starter tank {tid} (level {lv}) missing from XML tables')
        write_json(GAMEDATA_DIR / 'starter_profile.json', STARTER_PROFILE)

        # 7. Export xml_expected_counts.json from template_sources and verify xmlpack SHA256s.
        source_rows = db.execute(
            'SELECT filename, sql_table, row_count, sha256 FROM template_sources ORDER BY filename'
        ).fetchall()
        if len(source_rows) != 98:
            raise RuntimeError(f'Expected 98 template_sources, got {len(source_rows)}')
        expected_counts: dict[str, dict[str, object]] = {}
        for filename, sql_table, row_count, expected_sha in source_rows:
            xml_path = XMLPACK_DIR / filename
            if not xml_path.is_file():
                raise FileNotFoundError(f'Missing xmlpack file: {xml_path}')
            actual_sha = sha256_bytes(xml_path.read_bytes())
            if actual_sha != expected_sha:
                raise RuntimeError(
                    f'XML hash mismatch for {filename}: disk={actual_sha}, db={expected_sha}'
                )
            expected_counts[filename] = {
                'sql_table': sql_table,
                'row_count': int(row_count),
                'sha256': expected_sha,
            }
        write_json(GAMEDATA_DIR / 'xml_expected_counts.json', expected_counts)
    finally:
        db.close()

    # 8. Build manifest.sha256 covering xmlpack/*.xml and gamedata/* (excluding manifest.sha256 itself).
    manifest_entries: list[tuple[str, str]] = []
    for p in sorted(XMLPACK_DIR.glob('*.xml')):
        rel = p.relative_to(DATA_DIR).as_posix()
        manifest_entries.append((rel, sha256_bytes(p.read_bytes())))
    for p in sorted(GAMEDATA_DIR.rglob('*')):
        if not p.is_file():
            continue
        rel = p.relative_to(DATA_DIR).as_posix()
        if rel == 'gamedata/manifest.sha256':
            continue
        manifest_entries.append((rel, sha256_bytes(p.read_bytes())))

    manifest_entries.sort(key=lambda item: item[0])
    manifest_text = ''.join(f'{digest}  {rel}\n' for rel, digest in manifest_entries)
    write_bytes(GAMEDATA_DIR / 'manifest.sha256', manifest_text.encode('utf-8'))

    print(f'Exported {len(manifest_entries)} manifest-tracked files to {GAMEDATA_DIR}')
    return 0


if __name__ == '__main__':
    raise SystemExit(main())
