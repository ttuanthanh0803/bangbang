#!/usr/bin/env python3
"""Generate golden geometry & BattleMap vectors from Python Oracle (Map 101, 7, 19)."""

from __future__ import annotations

import json
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
if str(ROOT) not in sys.path:
    sys.path.insert(0, str(ROOT))

from server.domain.battle.battle_map import BattleMap  # noqa: E402
from server.domain.battle.combat_geometry import circle_contact, rect_contact  # noqa: E402

OUT_PATH = ROOT / 'server-go' / 'testdata' / 'golden' / 'geometry_vectors.json'


def build_vectors() -> dict:
    primitive_rects = [
        [100.0, 100.0, 200.0, 250.0],
        [300.0, 50.0, 350.0, 400.0],
    ]
    rect_contacts = []
    for name, s, e, pad in [
        ('hit_first_wall', [0.0, 150.0], [400.0, 150.0], 0.0),
        ('hit_with_padding', [50.0, 150.0], [250.0, 150.0], 36.0),
        ('start_inside_zero', [150.0, 150.0], [250.0, 150.0], 0.0),
        ('miss_diagonal', [0.0, 0.0], [90.0, 500.0], 0.0),
        ('horizontal_tangent', [50.0, 100.0], [250.0, 100.0], 0.0),
    ]:
        t = rect_contact(tuple(s), tuple(e), [tuple(r) for r in primitive_rects], pad)
        rect_contacts.append(
            {
                'name': name,
                'start': s,
                'end': e,
                'rects': primitive_rects,
                'padding': pad,
                'expected': t,
            }
        )

    circle_contacts = []
    for name, s, e, cs, ce, r in [
        ('head_on_moving', [100.0, 100.0], [300.0, 100.0], [300.0, 100.0], [100.0, 100.0], 36.0),
        (
            'already_overlapping',
            [100.0, 100.0],
            [200.0, 100.0],
            [120.0, 100.0],
            [200.0, 100.0],
            36.0,
        ),
        ('parallel_miss', [100.0, 100.0], [300.0, 100.0], [100.0, 200.0], [300.0, 200.0], 36.0),
    ]:
        t = circle_contact(tuple(s), tuple(e), tuple(cs), tuple(ce), r)
        circle_contacts.append(
            {
                'name': name,
                'start': s,
                'end': e,
                'center_start': cs,
                'center_end': ce,
                'radius': r,
                'expected': t,
            }
        )

    maps_out = []
    for map_id in (101, 7, 19):
        bm = BattleMap(map_id)
        sp1 = list(bm.spawn(1, 0))
        sp2 = list(bm.spawn(2, 0))

        walk_probes = []
        candidates = [
            (sp1, [sp1[0] + 24, sp1[1]]),
            (sp1, [sp1[0] + 24, sp1[1] - 24]),
            (sp2, [sp2[0] - 24, sp2[1]]),
            ([50, 50], [74, 50]),
            ([bm.width // 2, bm.height // 2], [bm.width // 2 + 24, bm.height // 2]),
            ([300, 300], [324, 324]),
        ]
        for s, d in candidates:
            walk_probes.append(
                {
                    'start': s,
                    'dest': d,
                    'can_walk_start': bm.can_walk_to(tuple(s)),
                    'can_walk_dest': bm.can_walk_to(tuple(d)),
                    'can_walk_step': bm.can_walk_step(tuple(s), tuple(d)),
                    'walk_end': list(bm.walk_end(tuple(s), [d[0] + 96, d[1] + 96])),
                    'clamp_dest': list(bm.clamp_tank_position(tuple(d))),
                    'clip_motion': list(bm.clip_tank_motion(tuple(s), [d[0] + 500, d[1] - 500])),
                    'clear_landing': list(
                        bm.clear_tank_landing(tuple(s), [d[0] + 200, d[1] + 200])
                    ),
                    'recover_walk': list(res)
                    if (res := bm.recover_walk_position(tuple(s))) is not None
                    else None,
                }
            )

        wall_probes = []
        for s, d, pad, bullets in [
            (sp1, sp2, 0.0, True),
            (sp1, sp2, 36.0, False),
            ([240, 240], [900, 600], 0.0, False),
        ]:
            wall_probes.append(
                {
                    'start': s,
                    'dest': d,
                    'padding': pad,
                    'bullets': bullets,
                    'expected': bm.wall_contact(tuple(s), tuple(d), pad, bullets=bullets),
                }
            )

        maps_out.append(
            {
                'map_id': map_id,
                'width': bm.width,
                'height': bm.height,
                'bounds': list(bm.bounds),
                'spawn_1': sp1,
                'spawn_2': sp2,
                'walk_probes': walk_probes,
                'wall_probes': wall_probes,
            }
        )

    return {
        'rect_contacts': rect_contacts,
        'circle_contacts': circle_contacts,
        'maps': maps_out,
    }


def main() -> None:
    vectors = build_vectors()
    OUT_PATH.parent.mkdir(parents=True, exist_ok=True)
    OUT_PATH.write_text(json.dumps(vectors, indent=2) + '\n', encoding='utf-8')
    print(f'Generated {OUT_PATH}')


if __name__ == '__main__':
    main()
