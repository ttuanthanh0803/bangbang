"""Generate Python ground-truth vectors for internal/pycompat (Ticket 05)."""

from __future__ import annotations

import argparse
import json
import math
from decimal import ROUND_CEILING, ROUND_HALF_UP, Context, Decimal, localcontext
from pathlib import Path
from typing import Any

from server.domain.battle.combat_math import (
    armor_multiplier,
    cooldown_ms,
    damage_amount,
    fire_interval_ms,
    hp_after_max_change,
    quantize,
    split_total,
)

ROOT = Path(__file__).resolve().parents[2]
DEFAULT_OUT = ROOT / 'server-go' / 'testdata' / 'golden' / 'pycompat_vectors.json'
CTX = Context(prec=60, rounding=ROUND_HALF_UP)


def build_vectors() -> dict[str, Any]:
    round_inputs = [
        0.0,
        -0.0,
        0.5,
        1.5,
        2.5,
        3.5,
        4.5,
        -0.5,
        -1.5,
        -2.5,
        -3.5,
        -4.5,
        100.5,
        101.5,
        -100.5,
        -101.5,
        1.4999999999,
        1.5000000001,
        -1.4999999999,
        -1.5000000001,
        0.25,
        0.75,
        -0.25,
        -0.75,
        math.dist((444, 612), (588, 612)),
        math.dist((10, 20), (35, 57)),
        1234567890.5,
        -1234567890.5,
    ]
    round_cases = [{'x': x, 'expected': int(round(x))} for x in round_inputs]

    div_pairs = [
        (7, 3),
        (-7, 3),
        (7, -3),
        (-7, -3),
        (6, 3),
        (-6, 3),
        (6, -3),
        (-6, -3),
        (0, 5),
        (0, -5),
        (-1, 24),
        (-24, 24),
        (-25, 24),
        (1, 24),
        (24, 24),
        (25, 24),
        (-1000, 3),
        (1000, -3),
        (-1000000007, 192),
        (1000000007, -192),
    ]
    floordiv_mod_cases = [{'a': a, 'b': b, 'div': a // b, 'mod': a % b} for a, b in div_pairs]

    trunc_inputs = [
        0.0,
        -0.0,
        0.9,
        -0.9,
        3.9999,
        -3.9999,
        12.5,
        -12.5,
        999.0001,
        -999.0001,
    ]
    int_trunc_cases = [{'x': x, 'expected': int(x)} for x in trunc_inputs]

    with localcontext(CTX):
        decimal_basic = [
            {
                'op': 'add',
                'a': '123.456',
                'b': '0.544',
                'expected': str(Decimal('123.456') + Decimal('0.544')),
            },
            {
                'op': 'sub',
                'a': '100',
                'b': '123.456',
                'expected': str(Decimal('100') - Decimal('123.456')),
            },
            {
                'op': 'mul',
                'a': '320',
                'b': '1.145',
                'expected': str(Decimal('320') * Decimal('1.145')),
            },
            {
                'op': 'quo',
                'a': '300',
                'b': '425',
                'expected': str(Decimal('300') / Decimal('425')),
            },
            {
                'op': 'quo',
                'a': '1',
                'b': '3',
                'expected': str(Decimal('1') / Decimal('3')),
            },
            {
                'op': 'quantize_milli',
                'a': '100.0005',
                'expected': str(quantize('100.0005')),
            },
            {
                'op': 'quantize_milli',
                'a': '100.0015',
                'expected': str(quantize('100.0015')),
            },
            {
                'op': 'quantize_milli',
                'a': '0.00049999999999999999',
                'expected': str(quantize('0.00049999999999999999')),
            },
            {
                'op': 'quantize_milli',
                'a': '-12.3455',
                'expected': str(quantize('-12.3455')),
            },
            {
                'op': 'ceil_int',
                'a': '4000.000001',
                'expected': int(Decimal('4000.000001').to_integral_value(rounding=ROUND_CEILING)),
            },
            {
                'op': 'ceil_int',
                'a': '4000.0000',
                'expected': int(Decimal('4000.0000').to_integral_value(rounding=ROUND_CEILING)),
            },
        ]

        armor_cases = []
        for eff, k in [
            ('0', '300'),
            ('125', '300'),
            ('300', '300'),
            ('457', '300'),
            ('-75', '300'),
            ('180', '220'),
        ]:
            armor_cases.append(
                {
                    'effective': eff,
                    'k': k,
                    'expected': str(armor_multiplier(eff, armor_constant=k)),
                }
            )

        damage_cases = []
        for name, kw in [
            (
                'physical_basic_positive_armor',
                dict(
                    raw='320',
                    school='physical',
                    armor='125',
                    penetration_pct='0.15',
                    penetration_flat='20',
                    outgoing_bonus='0.10',
                    incoming_bonus='-0.05',
                    reductions=['0.2', '0.1'],
                ),
            ),
            (
                'energy_crit_negative_armor',
                dict(
                    raw='555',
                    school='energy',
                    armor='40',
                    reduction_pct='0.5',
                    reduction_flat='60',
                    source_condition_multiplier='1.25',
                    target_class_multiplier='1.1',
                    outgoing_bonus='0.22',
                    critical=True,
                    can_critical=True,
                    critical_multiplier='2',
                    reductions=['0.15'],
                ),
            ),
            (
                'inverse_armor_q69',
                dict(
                    raw='410',
                    school='energy',
                    armor='240',
                    reduction_pct='0.25',
                    reduction_flat='15',
                    inverse_armor=True,
                    armor_constant='300',
                ),
            ),
            (
                'true_damage_with_cond',
                dict(
                    raw='250.5555',
                    school='true',
                    armor='999',
                    source_condition_multiplier='1.15',
                    target_class_multiplier='0.9',
                ),
            ),
        ]:
            damage_cases.append(
                {
                    'name': name,
                    'params': kw,
                    'expected': str(damage_amount(**kw)),
                }
            )

        cooldown_cases = [
            {
                'base_ms': 8000,
                'cdr': ['0.15', '0.10'],
                'expected': cooldown_ms(8000, ['0.15', '0.10']),
            },
            {'base_ms': 8001, 'cdr': ['0.333'], 'expected': cooldown_ms(8001, ['0.333'])},
            {
                'base_ms': 10000,
                'cdr': ['0.40', '0.30'],
                'expected': cooldown_ms(10000, ['0.40', '0.30']),
            },
        ]
        fire_interval_cases = [
            {'base_ms': 1200, 'bonus': ['0.35'], 'expected': fire_interval_ms(1200, ['0.35'])},
            {'base_ms': 1000, 'bonus': ['2.5'], 'expected': fire_interval_ms(1000, ['2.5'])},
            {'base_ms': 1000, 'bonus': ['-0.9'], 'expected': fire_interval_ms(1000, ['-0.9'])},
        ]
        hp_change_cases = [
            {
                'hp': '1234.567',
                'old_max': '3000',
                'new_max': '3500',
                'expected': str(hp_after_max_change('1234.567', '3000', '3500')),
            },
            {
                'hp': '2976',
                'old_max': '2976',
                'new_max': '2400',
                'expected': str(hp_after_max_change('2976', '2976', '2400')),
            },
        ]
        split_cases = [
            {'total': '100', 'count': 3, 'expected': [str(x) for x in split_total('100', 3)]},
            {'total': '10.005', 'count': 4, 'expected': [str(x) for x in split_total('10.005', 4)]},
        ]

    return {
        'schema_version': 1,
        'round': round_cases,
        'floordiv_mod': floordiv_mod_cases,
        'int_trunc': int_trunc_cases,
        'decimal_basic': decimal_basic,
        'armor_multiplier': armor_cases,
        'damage_amount': damage_cases,
        'cooldown_ms': cooldown_cases,
        'fire_interval_ms': fire_interval_cases,
        'hp_after_max_change': hp_change_cases,
        'split_total': split_cases,
    }


def main() -> int:
    parser = argparse.ArgumentParser(description='Generate pycompat golden test vectors.')
    parser.add_argument('--out', type=Path, default=DEFAULT_OUT)
    args = parser.parse_args()
    data = build_vectors()
    args.out.parent.mkdir(parents=True, exist_ok=True)
    args.out.write_text(json.dumps(data, ensure_ascii=False, indent=2) + '\n', encoding='utf-8')
    print(f'[pycompat] wrote {args.out}')
    return 0


if __name__ == '__main__':
    raise SystemExit(main())
