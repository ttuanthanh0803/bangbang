#!/usr/bin/env python3
"""Merge missing Vietnamese translations from www/html5/m81331_locale_catalog.json
into Flash's www/rez/vi_VN/mo/data_b.mo using standard GNU MO binary format.
"""

from __future__ import annotations

import argparse
import gettext
import glob
import json
import struct
from pathlib import Path

REPO_ROOT = Path(__file__).resolve().parent.parent
DEFAULT_LOCALE_JSON = REPO_ROOT / 'www' / 'html5' / 'm81331_locale_catalog.json'
DEFAULT_MO_DIR = REPO_ROOT / 'www' / 'rez' / 'vi_VN' / 'mo'
DEFAULT_TARGET_MO = DEFAULT_MO_DIR / 'data_b.mo'


def load_mo_catalog(path: Path) -> dict[str, str]:
    with path.open('rb') as f:
        trans = gettext.GNUTranslations(f)
    return {k: v for k, v in trans._catalog.items() if isinstance(k, str) and isinstance(v, str)}


def collect_m81331_pairs(locale_data: dict) -> dict[str, str]:
    pairs: dict[str, str] = {}

    for k, v in (locale_data.get('translations') or {}).items():
        if isinstance(k, str) and isinstance(v, str) and k and v and k != v:
            pairs[k] = v

    for entry in (locale_data.get('itemNames') or {}).values():
        if isinstance(entry, dict):
            src, txt = entry.get('source'), entry.get('text')
            if isinstance(src, str) and isinstance(txt, str) and src and txt and src != txt:
                pairs.setdefault(src, txt)

    for scope in (locale_data.get('scoped') or {}).values():
        if not isinstance(scope, dict):
            continue
        for table in scope.values():
            if not isinstance(table, dict):
                continue
            for row in table.values():
                if not isinstance(row, dict):
                    continue
                for entry in row.values():
                    if isinstance(entry, dict):
                        src, txt = entry.get('source'), entry.get('text')
                        if (
                            isinstance(src, str)
                            and isinstance(txt, str)
                            and src
                            and txt
                            and src != txt
                        ):
                            pairs.setdefault(src, txt)

    return pairs


def build_mo_bytes(catalog: dict[str, str]) -> bytes:
    encoded = sorted(
        ((k.encode('utf-8'), v.encode('utf-8')) for k, v in catalog.items()),
        key=lambda item: item[0],
    )
    count = len(encoded)
    header_size = 28
    orig_table_offset = header_size
    trans_table_offset = orig_table_offset + count * 8
    hash_table_offset = trans_table_offset + count * 8

    # String data starts immediately after the two offset tables (hash_size = 0).
    cursor = hash_table_offset
    orig_entries: list[tuple[int, int]] = []
    trans_entries: list[tuple[int, int]] = []
    orig_blob = bytearray()
    trans_blob = bytearray()

    for k_bytes, _ in encoded:
        orig_entries.append((len(k_bytes), cursor))
        orig_blob.extend(k_bytes)
        orig_blob.append(0)
        cursor += len(k_bytes) + 1

    for _, v_bytes in encoded:
        trans_entries.append((len(v_bytes), cursor))
        trans_blob.extend(v_bytes)
        trans_blob.append(0)
        cursor += len(v_bytes) + 1

    out = bytearray()
    out.extend(
        struct.pack(
            '<7I',
            0x950412DE,
            0,
            count,
            orig_table_offset,
            trans_table_offset,
            0,
            hash_table_offset,
        )
    )
    for length, offset in orig_entries:
        out.extend(struct.pack('<2I', length, offset))
    for length, offset in trans_entries:
        out.extend(struct.pack('<2I', length, offset))
    out.extend(orig_blob)
    out.extend(trans_blob)
    return bytes(out)


def main() -> int:
    parser = argparse.ArgumentParser(
        description='Sync missing M81331 translations into Flash data_b.mo'
    )
    parser.add_argument('--locale', type=Path, default=DEFAULT_LOCALE_JSON)
    parser.add_argument('--mo-dir', type=Path, default=DEFAULT_MO_DIR)
    parser.add_argument('--target', type=Path, default=DEFAULT_TARGET_MO)
    parser.add_argument('--overwrite', action='store_true', help='Overwrite existing entries in target MO when M81331 has updated text')
    parser.add_argument('--dry-run', action='store_true')
    args = parser.parse_args()

    existing_all: dict[str, str] = {}
    for mo_path in sorted(glob.glob(str(args.mo_dir / '*.mo'))):
        existing_all.update(load_mo_catalog(Path(mo_path)))

    target_catalog = load_mo_catalog(args.target)
    locale_data = json.loads(args.locale.read_text(encoding='utf-8'))
    m81331_pairs = collect_m81331_pairs(locale_data)

    added = 0
    updated = 0
    for src, txt in m81331_pairs.items():
        if src not in existing_all:
            target_catalog[src] = txt
            added += 1
        elif args.overwrite and src in target_catalog and target_catalog[src] != txt:
            target_catalog[src] = txt
            updated += 1

    if args.dry_run:
        print(
            f'[DRY RUN] Would add {added}, update {updated} entries in {args.target} '
            f'(total={len(target_catalog)})'
        )
        return 0

    mo_bytes = build_mo_bytes(target_catalog)
    tmp_path = args.target.with_suffix('.mo.tmp')
    tmp_path.write_bytes(mo_bytes)
    tmp_path.replace(args.target)

    # Verify with Python's gettext parser
    verified = load_mo_catalog(args.target)
    assert len(verified) == len(target_catalog), (
        f'Count mismatch: {len(verified)} != {len(target_catalog)}'
    )
    print(f'Updated {args.target}: added={added}, updated={updated}, total={len(verified)}')
    return 0


if __name__ == '__main__':
    raise SystemExit(main())
