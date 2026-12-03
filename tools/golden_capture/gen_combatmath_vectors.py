#!/usr/bin/env python3
"""Generate bit-exact golden combat_math vectors from Python Oracle."""

from __future__ import annotations

import json
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
if str(ROOT) not in sys.path:
    sys.path.insert(0, str(ROOT))

from server.domain.battle import combat_math as cm  # noqa: E402

OUT_PATH = ROOT / 'server-go' / 'testdata' / 'golden' / 'combatmath_vectors.json'


def dec_str(v) -> str:
    return str(v)


def serialize_shield(s: cm.Shield) -> dict:
    return {
        'shield_id': s.shield_id,
        'remaining': str(s.remaining),
        'school': s.school,
        'expires_ms': s.expires_ms,
    }


def build_vectors() -> dict:
    stats = []
    for idx, kwargs in enumerate(
        [
            dict(
                base=100,
                flat_pre=[20, 5],
                percent_add=['0.25', '0.10'],
                independent_multipliers=['1.2'],
                flat_post=[15],
            ),
            dict(
                base=50,
                flat_pre=[-10],
                percent_add=['-1.5'],
                independent_multipliers=[],
                flat_post=[-10],
                lower_bound=0,
            ),
            dict(
                base=50,
                flat_pre=[-100],
                percent_add=['0.5'],
                independent_multipliers=[],
                flat_post=[-5],
                lower_bound=None,
            ),
            dict(
                base='123.456',
                flat_pre=['0.544'],
                percent_add=['0.125'],
                independent_multipliers=['0.9', '1.05'],
                flat_post=['3.1'],
                lower_bound='10',
            ),
        ]
    ):
        res = cm.stat(**kwargs)
        stats.append(
            {
                'name': f'stat_{idx}',
                'input': {
                    'base': str(kwargs['base']),
                    'flat_pre': [str(x) for x in kwargs['flat_pre']],
                    'percent_add': [str(x) for x in kwargs['percent_add']],
                    'independent_multipliers': [str(x) for x in kwargs['independent_multipliers']],
                    'flat_post': [str(x) for x in kwargs['flat_post']],
                    'lower_bound': None
                    if kwargs.get('lower_bound') is None
                    else str(kwargs['lower_bound']),
                },
                'expected': str(res),
            }
        )

    damages = []
    dmg_cases = [
        ('phys_basic', dict(raw=1000, school='physical', armor=150)),
        (
            'phys_crit_pen',
            dict(
                raw='1234.567',
                school='physical',
                armor=600,
                reduction_pct='0.2',
                reduction_flat=50,
                penetration_pct='0.3',
                penetration_flat=20,
                critical=True,
                can_critical=True,
                critical_multiplier='2.25',
                outgoing_bonus='0.15',
                incoming_bonus='0.10',
                reductions=['0.2', '0.1'],
            ),
        ),
        (
            'neg_armor_debuff',
            dict(
                raw=500,
                school='energy',
                armor=50,
                reduction_pct='0.5',
                reduction_flat=100,
                penetration_pct='0.4',
                penetration_flat=30,
            ),
        ),
        (
            'inverse_armor_q69',
            dict(
                raw=800,
                school='physical',
                armor=300,
                reduction_pct='0.25',
                reduction_flat=25,
                penetration_pct='0.5',
                inverse_armor=True,
            ),
        ),
        ('custom_k_pve', dict(raw=1000, school='energy', armor=500, armor_constant=1200)),
        (
            'true_damage_bypasses_armor_crit',
            dict(
                raw=750,
                school='true',
                armor=1000,
                source_condition_multiplier='1.2',
                target_class_multiplier='0.85',
                outgoing_bonus='0.5',
                reductions=['0.5'],
            ),
        ),
        ('immune_zero', dict(raw=9999, school='physical', armor=0, immune=True)),
        (
            'negative_in_bonus_clamped',
            dict(raw=500, school='physical', armor=0, outgoing_bonus='-1.5', incoming_bonus='-0.2'),
        ),
    ]
    for name, kwargs in dmg_cases:
        res = cm.damage_amount(**kwargs)
        damages.append(
            {
                'name': name,
                'input': {
                    'raw': str(kwargs['raw']),
                    'school': kwargs['school'],
                    'armor': str(kwargs.get('armor', 0)),
                    'reduction_pct': str(kwargs.get('reduction_pct', 0)),
                    'reduction_flat': str(kwargs.get('reduction_flat', 0)),
                    'penetration_pct': str(kwargs.get('penetration_pct', 0)),
                    'penetration_flat': str(kwargs.get('penetration_flat', 0)),
                    'source_condition_multiplier': str(
                        kwargs.get('source_condition_multiplier', 1)
                    ),
                    'target_class_multiplier': str(kwargs.get('target_class_multiplier', 1)),
                    'outgoing_bonus': str(kwargs.get('outgoing_bonus', 0)),
                    'incoming_bonus': str(kwargs.get('incoming_bonus', 0)),
                    'reductions': [str(x) for x in kwargs.get('reductions', ())],
                    'critical': bool(kwargs.get('critical', False)),
                    'can_critical': bool(kwargs.get('can_critical', False)),
                    'critical_multiplier': str(kwargs.get('critical_multiplier', 2)),
                    'immune': bool(kwargs.get('immune', False)),
                    'inverse_armor': bool(kwargs.get('inverse_armor', False)),
                    'armor_constant': str(kwargs.get('armor_constant', 300)),
                },
                'expected': str(res),
            }
        )

    hits = []
    shields_a = [
        cm.Shield('s_all_early', 200, 'all', 2000),
        cm.Shield('s_phys_late', 150, 'physical', 5000),
        cm.Shield('s_phys_early', 100, 'physical', 3000),
        cm.Shield('s_energy', 300, 'energy', 4000),
        cm.Shield('s_expired', 500, 'physical', 1000),
    ]
    for name, amount, hp, shields, school, now_ms, hp_floor in [
        ('multi_shield_absorb_and_break', '300.1255', 1000, shields_a, 'physical', 1500, 0),
        ('true_ignores_all_and_kills', 500, 350, shields_a, 'true', 1500, 0),
        ('hp_floor_prevents_lethal', 900, 500, shields_a[:2], 'energy', 1000, 1),
        ('dead_target_no_change', 500, 0, shields_a, 'physical', 1000, 0),
    ]:
        hr = cm.apply_damage(amount, hp, shields, school=school, now_ms=now_ms, hp_floor=hp_floor)
        hits.append(
            {
                'name': name,
                'amount': str(amount),
                'hp': str(hp),
                'shields': [serialize_shield(s) for s in shields],
                'school': school,
                'now_ms': now_ms,
                'hp_floor': str(hp_floor),
                'expected': {
                    'potential_damage': str(hr.potential_damage),
                    'shield_absorbed': str(hr.shield_absorbed),
                    'hp_loss': str(hr.hp_loss),
                    'hp_after': str(hr.hp_after),
                    'overkill': str(hr.overkill),
                    'killed': hr.killed,
                    'shields': [serialize_shield(s) for s in hr.shields],
                    'broken_shield_ids': list(hr.broken_shield_ids),
                },
            }
        )

    heals = []
    for name, raw, hp, max_hp, out_b, in_b, wounds in [
        ('normal_clamp', 500, 800, 1000, '0.2', '0.1', ['0.25']),
        ('dead_no_heal', 500, 0, 1000, 0, 0, []),
    ]:
        hl = cm.heal(
            raw, hp, max_hp, outgoing_bonus=out_b, incoming_bonus=in_b, wound_reductions=wounds
        )
        heals.append(
            {
                'name': name,
                'raw': str(raw),
                'hp': str(hp),
                'max_hp': str(max_hp),
                'outgoing_bonus': str(out_b),
                'incoming_bonus': str(in_b),
                'wound_reductions': [str(w) for w in wounds],
                'expected': {
                    'potential_heal': str(hl.potential_heal),
                    'effective_heal': str(hl.effective_heal),
                    'hp_after': str(hl.hp_after),
                    'overheal': str(hl.overheal),
                },
            }
        )

    splits = [
        {'total': '10.005', 'count': 4, 'expected': [str(x) for x in cm.split_total('10.005', 4)]},
        {'total': '100', 'count': 3, 'expected': [str(x) for x in cm.split_total('100', 3)]},
    ]

    cooldowns = [
        {
            'base_ms': 8000,
            'cdr_add': ['0.15', '0.20'],
            'expected': cm.cooldown_ms(8000, ['0.15', '0.20']),
        },
        {'base_ms': 7501, 'cdr_add': ['0.60'], 'expected': cm.cooldown_ms(7501, ['0.60'])},
        {'base_ms': 0, 'cdr_add': ['0.30'], 'expected': cm.cooldown_ms(0, ['0.30'])},
    ]

    fire_intervals = [
        {
            'base_ms': 1000,
            'speed_bonus_add': ['0.50'],
            'expected': cm.fire_interval_ms(1000, ['0.50']),
        },
        {
            'base_ms': 1000,
            'speed_bonus_add': ['5.0'],
            'expected': cm.fire_interval_ms(1000, ['5.0']),
        },
        {
            'base_ms': 500,
            'speed_bonus_add': ['-0.9'],
            'expected': cm.fire_interval_ms(500, ['-0.9']),
        },
    ]

    cd_reduces = [
        {
            'remaining_ms': 4000,
            'ratio': '0.333',
            'basis': 'remaining',
            'base_ms': None,
            'expected': cm.reduce_cooldown_percent(4000, '0.333', basis='remaining'),
        },
        {
            'remaining_ms': 4000,
            'ratio': '0.25',
            'basis': 'base',
            'base_ms': 8000,
            'expected': cm.reduce_cooldown_percent(4000, '0.25', basis='base', base_ms=8000),
        },
        {
            'remaining_ms': 1500,
            'ratio': '0.9',
            'basis': 'base',
            'base_ms': 8000,
            'expected': cm.reduce_cooldown_percent(1500, '0.9', basis='base', base_ms=8000),
        },
    ]

    max_changes = [
        {
            'hp': 500,
            'old_max': 1000,
            'new_max': 1200,
            'expected': str(cm.hp_after_max_change(500, 1000, 1200)),
        },
        {
            'hp': '333.333',
            'old_max': 1000,
            'new_max': 700,
            'expected': str(cm.hp_after_max_change('333.333', 1000, 700)),
        },
    ]

    swap_a, swap_b = cm.atomic_ratio_swap(250, 1000, 1500, 2000)
    swaps = [
        {
            'hp_a': '250',
            'max_a': '1000',
            'hp_b': '1500',
            'max_b': '2000',
            'expected': [str(swap_a), str(swap_b)],
        },
    ]

    skins_input = [
        cm.OwnedSkin('10000001', 2, True, True),
        cm.OwnedSkin('10000001', 5, True, True),
        cm.OwnedSkin('10000001', 4, True, False),
        cm.OwnedSkin('10000002', 3, True, True),
    ]
    active_types = sorted(cm.active_skin_types('10000001', skins_input))
    bonus_rows = [
        {
            'row_1based': 1,
            'tank_id': '10000001',
            'active_type': 1,
            'kind': 'stat_modifier',
            'value_type': 1,
            'attribute_id': 1,
            'amount': '50',
        },
        {
            'row_1based': 2,
            'tank_id': '10000001',
            'active_type': 12,
            'kind': 'stat_modifier',
            'value_type': 2,
            'attribute_id': 12,
            'amount': '0.05',
        },
        {
            'row_1based': 3,
            'tank_id': '10000001',
            'active_type': 4,
            'kind': 'born_buff_reference',
            'buff_id': 9001,
        },
    ]
    skin_res = cm.skin_bonuses('10000001', active_types, bonus_rows)

    return {
        'stats': stats,
        'damages': damages,
        'hits': hits,
        'heals': heals,
        'splits': splits,
        'cooldowns': cooldowns,
        'fire_intervals': fire_intervals,
        'cd_reduces': cd_reduces,
        'max_changes': max_changes,
        'swaps': swaps,
        'skins': {
            'active_types': active_types,
            'flat_pre': {str(k): str(v) for k, v in skin_res['flat_pre'].items()},
            'percent_add': {str(k): str(v) for k, v in skin_res['percent_add'].items()},
            'born_buff_ids': skin_res['born_buff_ids'],
        },
    }


def main() -> None:
    vectors = build_vectors()
    OUT_PATH.parent.mkdir(parents=True, exist_ok=True)
    OUT_PATH.write_text(json.dumps(vectors, indent=2) + '\n', encoding='utf-8')
    print(f'Generated {OUT_PATH}')


if __name__ == '__main__':
    main()
