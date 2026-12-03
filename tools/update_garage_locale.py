#!/usr/bin/env python3
"""Export untranslated Chinese strings from m8_garage_catalog.json and apply
Vietnamese overrides into m81331_locale_catalog.json without modifying the
SHA-256-pinned m8_garage_catalog.json.
"""

from __future__ import annotations

import argparse
import json
import re
from pathlib import Path

CJK_RE = re.compile(r'[\u4e00-\u9fff]')

REPO_ROOT = Path(__file__).resolve().parent.parent
DEFAULT_GARAGE = REPO_ROOT / 'www' / 'html5' / 'm8_garage_catalog.json'
DEFAULT_LOCALE = REPO_ROOT / 'www' / 'html5' / 'm81331_locale_catalog.json'

TABLE_FIELDS = {
    'items': ('name', 'description'),
    'skills': ('name', 'description', 'description2'),
    'tanks': ('name', 'description'),
}


def load_json(path: Path) -> dict:
    with path.open('r', encoding='utf-8') as f:
        return json.load(f)


def save_json(path: Path, data: dict, indent: int | None = None) -> None:
    tmp_path = path.with_suffix(path.suffix + '.tmp')
    with tmp_path.open('w', encoding='utf-8') as f:
        json.dump(data, f, ensure_ascii=False, indent=indent)
        if indent is not None:
            f.write('\n')
    tmp_path.replace(path)


def effective_value(row: dict, overrides: dict, field: str) -> str:
    val = row.get(field)
    if not isinstance(val, str):
        return ''
    ov = overrides.get(field)
    if isinstance(ov, dict) and ov.get('source') == val and isinstance(ov.get('text'), str):
        return ov['text']
    return val


def cmd_export(args: argparse.Namespace) -> int:
    garage = load_json(args.garage)
    locale = load_json(args.locale)
    menu_scoped = locale.get('scoped', {}).get('menu', {})

    out: dict[str, dict[str, dict[str, dict[str, str]]]] = {}
    counts: dict[str, int] = {}

    for table in args.tables:
        fields = TABLE_FIELDS[table]
        rows = garage.get(table, {})
        table_ov = menu_scoped.get(table, {})
        exported_rows: dict[str, dict[str, dict[str, str]]] = {}

        for row_id, row in rows.items():
            if not isinstance(row, dict):
                continue
            ov = table_ov.get(row_id, {})
            entry: dict[str, dict[str, str]] = {}
            for field in fields:
                raw = row.get(field)
                if not isinstance(raw, str) or not raw:
                    continue
                current = effective_value(row, ov, field)
                if CJK_RE.search(current):
                    entry[field] = {
                        'source': raw,
                        'current': current,
                        'text': '',
                    }
            if entry:
                exported_rows[row_id] = entry

        out[table] = exported_rows
        counts[table] = len(exported_rows)

    save_json(args.output, out, indent=2)
    print(f'Exported to {args.output}: ' + ', '.join(f'{k}={v}' for k, v in counts.items()))
    return 0


def cmd_apply(args: argparse.Namespace) -> int:
    garage = load_json(args.garage)
    locale = load_json(args.locale)
    patch = load_json(args.input)

    scoped_menu = locale.setdefault('scoped', {}).setdefault('menu', {})
    translations = locale.setdefault('translations', {})
    item_names = locale.setdefault('itemNames', {})

    updated = 0
    skipped_empty = 0
    skipped_mismatch = 0

    for table, rows_patch in patch.items():
        if table not in TABLE_FIELDS or not isinstance(rows_patch, dict):
            continue
        allowed_fields = set(TABLE_FIELDS[table])
        garage_rows = garage.get(table, {})
        table_ov = scoped_menu.setdefault(table, {})

        for row_id, fields_patch in rows_patch.items():
            garage_row = garage_rows.get(row_id)
            if not isinstance(garage_row, dict) or not isinstance(fields_patch, dict):
                continue

            for field, entry in fields_patch.items():
                if field not in allowed_fields or not isinstance(entry, dict):
                    continue
                text = (entry.get('text') or '').strip()
                if not text:
                    skipped_empty += 1
                    continue

                raw = garage_row.get(field)
                source = entry.get('source')
                if not isinstance(raw, str) or source != raw:
                    skipped_mismatch += 1
                    continue

                row_ov = table_ov.setdefault(row_id, {})
                row_ov[field] = {'source': raw, 'text': text}
                translations[raw] = text

                if table == 'items' and field == 'name':
                    item_names[row_id] = {'source': raw, 'text': text}

                updated += 1

    if args.dry_run:
        print(
            f'[DRY RUN] Would update={updated}, skipped_empty={skipped_empty}, skipped_mismatch={skipped_mismatch}'
        )
    else:
        save_json(args.locale, locale, indent=None)
        print(
            f'Updated {args.locale}: updated={updated}, skipped_empty={skipped_empty}, skipped_mismatch={skipped_mismatch}'
        )
    return 0


def build_parser() -> argparse.ArgumentParser:
    parser = argparse.ArgumentParser(
        description='Export/apply Vietnamese translations for m8_garage_catalog.json'
    )
    sub = parser.add_subparsers(dest='command', required=True)

    p_exp = sub.add_parser(
        'export', help='Export items/skills/tanks that still contain Chinese text'
    )
    p_exp.add_argument('-o', '--output', type=Path, required=True, help='Output JSON file path')
    p_exp.add_argument(
        '--tables',
        nargs='+',
        choices=sorted(TABLE_FIELDS),
        default=['items'],
        help='Tables to scan',
    )
    p_exp.add_argument('--garage', type=Path, default=DEFAULT_GARAGE)
    p_exp.add_argument('--locale', type=Path, default=DEFAULT_LOCALE)
    p_exp.set_defaults(func=cmd_export)

    p_app = sub.add_parser(
        'apply', help='Apply translated JSON back into m81331_locale_catalog.json'
    )
    p_app.add_argument('-i', '--input', type=Path, required=True, help='Translated JSON file path')
    p_app.add_argument(
        '--dry-run', action='store_true', help='Validate and count updates without writing'
    )
    p_app.add_argument('--garage', type=Path, default=DEFAULT_GARAGE)
    p_app.add_argument('--locale', type=Path, default=DEFAULT_LOCALE)
    p_app.set_defaults(func=cmd_apply)

    return parser


def main() -> int:
    parser = build_parser()
    args = parser.parse_args()
    return args.func(args)


if __name__ == '__main__':
    raise SystemExit(main())
