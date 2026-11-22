"""Deterministic Python Oracle combat trace runner (Ticket 02).

Runs BattleArena against a temporary copy of data/bangbang.sqlite3 using a
FakeClock and seeded RNG, never mutating server/ or the main database.
"""

from __future__ import annotations

import argparse
import contextlib
import hashlib
import json
import os
import random
import shutil
import struct
import tempfile
from collections import deque
from pathlib import Path
from typing import Any

from tools.golden_capture.validator import validate_scenario, validate_trace

ROOT = Path(__file__).resolve().parents[2]
DEFAULT_DB = ROOT / 'data' / 'bangbang.sqlite3'
SCENARIOS_DIR = Path(__file__).resolve().parent / 'scenarios'
DEFAULT_OUT = ROOT / 'server-go' / 'testdata' / 'golden' / 'combat'

M2_SCENARIOS = (
    'ironman_10000001.json',
    'gundam_10000019.json',
    'quanvu_10000056.json',
    'panther_10000100.json',
    'assassin_10000048.json',
    'pumpkin_10000052.json',
    'thuytinh_10000079.json',
    'aquaman_10000110.json',
    'noel_10000054.json',
    'kakashi_10000055.json',
)


class FakeClock:
    def __init__(self, initial_ms: int) -> None:
        self.now_ms = int(initial_ms)

    def __call__(self) -> int:
        return self.now_ms

    def advance_to(self, ms: int) -> None:
        if ms < self.now_ms:
            raise ValueError(f'FakeClock cannot move backward: {ms} < {self.now_ms}')
        self.now_ms = int(ms)


class DeterministicRNG(random.Random):
    def __init__(self, seed: int, random_floats: list[float] | None = None) -> None:
        super().__init__(seed)
        self._overrides = deque(random_floats or ())

    def random(self) -> float:
        if self._overrides:
            return float(self._overrides.popleft())
        return super().random()


@contextlib.contextmanager
def isolated_database(source_db: Path = DEFAULT_DB):
    """Point BB_DATABASE at a temporary copy and clear cached table/map reads."""
    with tempfile.TemporaryDirectory(prefix='bb_oracle_') as tmpdir:
        tmp_db = Path(tmpdir) / 'bangbang.sqlite3'
        shutil.copy2(source_db, tmp_db)
        old_env = os.environ.get('BB_DATABASE')
        os.environ['BB_DATABASE'] = str(tmp_db)
        _clear_server_caches()
        try:
            yield tmp_db
        finally:
            if old_env is None:
                os.environ.pop('BB_DATABASE', None)
            else:
                os.environ['BB_DATABASE'] = old_env
            _clear_server_caches()


def _clear_server_caches() -> None:
    import server.adapters.persistence.storage as storage
    import server.domain.battle.battle_map as battle_map
    import server.domain.battle.combat_data as combat_data

    storage._resolved_database.cache_clear()
    combat_data._rows.cache_clear()
    combat_data._matching_row.cache_clear()
    battle_map._definition.cache_clear()


def _decode_packet(mid: int, body: bytes) -> dict[str, Any]:
    detail: dict[str, Any] = {}
    if mid == 1564 and len(body) >= 20:
        pos = 0
        counts: list[int] = []
        names = (
            'moves',
            'fires',
            'skills',
            'hp',
            'unknown',
            'mp',
            'blown_bullets',
            'removed',
            'expired_bullets',
            'shields',
        )
        sizes = (12, 22, 24, 8, 0, 8, 4, 4, 4, 8)
        for name, item_size in zip(names, sizes):
            if pos + 2 > len(body):
                break
            (count,) = struct.unpack_from('<H', body, pos)
            pos += 2
            counts.append(count)
            if count:
                detail[name] = count
            pos += count * item_size
    elif mid in (1572, 1579) and len(body) >= 22:
        skill_id, slot, count, end_ms, next_charge = struct.unpack_from('<IBbQQ', body, 0)
        owner = struct.unpack_from('<I', body, 22)[0] if len(body) >= 26 else 1
        detail = {
            'owner': owner,
            'slot': slot,
            'skill_id': skill_id,
            'count': count,
            'end_ms': end_ms,
            'next_charge': next_charge,
        }
    elif mid in (1558, 1559) and len(body) >= 8:
        actor_id = struct.unpack_from('<I', body, 0)[0]
        detail = {'actor_id': actor_id}
    elif mid == 1554 and len(body) >= 12:
        _, owner, x, y = struct.unpack_from('<IIhh', body, 0)
        detail = {'owner': owner, 'x': x, 'y': y}
    else:
        detail = {'payload_sha256_16': hashlib.sha256(body).hexdigest()[:16]}
    return {'msg_id': int(mid), 'byte_len': len(body), 'detail': detail}


def _snapshot_actor(actor: Any, now: int) -> dict[str, Any]:
    pos = actor.position_at(now)
    shields = sorted(
        (
            {
                'shield_id': str(s.shield_id),
                'remaining': str(s.remaining),
                'school': str(s.school),
                'expires_ms': int(s.expires_ms),
            }
            for s in actor.shields
            if s.expires_ms > now
        ),
        key=lambda item: (item['expires_ms'], item['shield_id']),
    )
    buffs = sorted(
        (
            {
                'template_id': int(tmpl),
                'end_ms': int(end),
                'stacks': int(actor.buff_stacks.get(tmpl, 1)),
            }
            for (owner, tmpl), (_, end) in actor.active_buffs.items()
            if owner == actor.id and end > now
        ),
        key=lambda item: (item['template_id'], item['end_ms']),
    )
    cooldowns = {str(k): int(v) for k, v in sorted(actor.cooldowns.items())}
    return {
        'object_id': int(actor.id),
        'tank_id': int(actor.info['tank_id']),
        'camp': int(actor.camp),
        'alive': bool(actor.alive),
        'hp': str(actor.hp),
        'max_hp': str(actor.max_hp),
        'position': [int(pos[0]), int(pos[1])],
        'shields': shields,
        'buffs': buffs,
        'cooldowns': cooldowns,
    }


def _build_input_payload(inp: dict[str, Any], actor: Any, scene_id: int) -> tuple[int, bytes]:
    kind = inp['kind']
    pos = actor.position_at(actor.clock())
    start = tuple(inp.get('start', pos))
    dest = tuple(inp.get('dest', start))
    if kind == 'move':
        direction = int(inp['direction'])
        return 501, struct.pack('<HHBI', int(start[0]), int(start[1]), direction, scene_id)
    if kind == 'basic':
        return 510, struct.pack(
            '<Ihhhh', scene_id, int(start[0]), int(start[1]), int(dest[0]), int(dest[1])
        )
    if kind == 'skill':
        slot = int(inp['slot'])
        target_id = int(inp.get('target_id', 0))
        return 503, struct.pack('<IIBhh', scene_id, target_id, slot, int(dest[0]), int(dest[1]))
    raise ValueError(f'Unsupported input kind for payload: {kind}')


def run_scenario(scenario: dict[str, Any], *, source_db: Path = DEFAULT_DB) -> dict[str, Any]:
    validate_scenario(scenario)
    with isolated_database(source_db):
        from server.adapters.native.cpp_backend import initialize as init_accel
        from server.domain.battle.battle_runtime import BattleArena
        from server.domain.battle.combat_data import preload as preload_combat_data

        init_accel()
        preload_combat_data()

        start_ms = int(scenario['start_ms'])
        end_ms = start_ms + int(scenario['end_ms'])
        step_ms = int(scenario['step_ms'])
        clock = FakeClock(start_ms)
        rng = DeterministicRNG(
            int(scenario['seed']),
            (scenario.get('rng_overrides') or {}).get('random_floats'),
        )

        actors_cfg = scenario['actors']
        p1 = actors_cfg[0]
        p2 = actors_cfg[1]
        state = {
            'char_id': 30000791,
            'name': p1.get('name', 'OracleP1'),
            'tank_id': int(p1['tank_id']),
            'tank_level': int(p1['tank_level']),
            'tank_strength': int(p1['tank_strength']),
            'room': {'map_id': int(scenario['map_id']), 'camp': int(p1['camp']), 'room_type': 1},
            'battle': {'scene_id': 1001},
            'bot': {
                'acct_id': 88888888,
                'name': p2.get('name', 'OracleP2'),
                'tank_id': int(p2['tank_id']),
                'tank_level': int(p2['tank_level']),
                'tank_strength': int(p2['tank_strength']),
                'in_room': True,
            },
        }
        arena = BattleArena(state, clock=clock, rng=rng, bot_attacks=bool(scenario['bot_attacks']))
        for cfg in actors_cfg:
            oid = int(cfg['object_id'])
            if oid in arena.actors and 'position' in cfg:
                pos = (int(cfg['position'][0]), int(cfg['position'][1]))
                arena.actors[oid].position = pos
                arena.actors[oid].spawn = pos

        frames: list[dict[str, Any]] = []

        def record_frame(trigger: str, packets: list[tuple[int, bytes]]) -> None:
            now = clock()
            frames.append(
                {
                    'at_ms': now,
                    'trigger': trigger,
                    'events': [_decode_packet(mid, body) for mid, body in packets],
                    'actors': [_snapshot_actor(a, now) for _, a in sorted(arena.actors.items())],
                }
            )

        # Initial on_spawn queued at start_ms
        init_packets = arena.tick(start_ms)
        record_frame('init', init_packets)

        inputs_by_ms: dict[int, list[dict[str, Any]]] = {}
        for inp in scenario['inputs']:
            inputs_by_ms.setdefault(int(inp['at_ms']), []).append(inp)

        all_ticks = sorted(set(range(start_ms + step_ms, end_ms + 1, step_ms)) | set(inputs_by_ms))
        for now in all_ticks:
            if now <= start_ms or now > end_ms:
                if now == start_ms and now in inputs_by_ms:
                    pass
                else:
                    continue
            clock.advance_to(now)
            tick_packets = arena.tick(now)
            step_inputs = inputs_by_ms.get(now, [])
            if step_inputs:
                all_pkts = list(tick_packets)
                for inp in step_inputs:
                    if inp['kind'] == 'tick':
                        continue
                    actor = arena.actors[int(inp['actor_id'])]
                    mid, payload = _build_input_payload(inp, actor, arena.scene_id)
                    all_pkts.extend(actor.handle(mid, payload))
                record_frame('input', all_pkts)
            elif tick_packets:
                record_frame('event', tick_packets)

        clock.advance_to(end_ms)
        if not frames or frames[-1]['at_ms'] != end_ms or frames[-1]['trigger'] != 'end':
            end_pkts = arena.tick(end_ms)
            record_frame('end', end_pkts)

        trace = {
            'schema_version': 1,
            'scenario': scenario['name'],
            'map_id': int(scenario['map_id']),
            'seed': int(scenario['seed']),
            'start_ms': start_ms,
            'comparison_policy': {
                'combat_math': 'bit-exact',
                'position_px_tolerance': 1,
                'ignore_rng_stream': True,
            },
            'frames': frames,
        }
        validate_trace(trace)
        return trace


def main() -> int:
    parser = argparse.ArgumentParser(description='Run Python Oracle combat scenarios.')
    parser.add_argument('--scenario', type=Path, help='Single scenario JSON path.')
    parser.add_argument('--all', action='store_true', help='Run all scenarios in scenarios/.')
    parser.add_argument('--out', type=Path, default=DEFAULT_OUT, help='Output directory.')
    parser.add_argument(
        '--verify-determinism',
        action='store_true',
        help='Run each scenario twice and assert byte-identical JSON output.',
    )
    args = parser.parse_args()

    if args.scenario:
        paths = [args.scenario]
    elif args.all:
        paths = sorted(SCENARIOS_DIR.glob('*.json'))
    else:
        parser.error('Specify --scenario <path> or --all')

    args.out.mkdir(parents=True, exist_ok=True)
    for path in paths:
        scenario = json.loads(path.read_text(encoding='utf-8'))
        trace1 = run_scenario(scenario)
        raw1 = json.dumps(trace1, ensure_ascii=False, indent=2) + '\n'
        if args.verify_determinism:
            trace2 = run_scenario(scenario)
            raw2 = json.dumps(trace2, ensure_ascii=False, indent=2) + '\n'
            if raw1 != raw2:
                raise AssertionError(f'Non-deterministic trace for {path.name}')
        out_path = args.out / f'{scenario["name"]}.trace.json'
        out_path.write_text(raw1, encoding='utf-8')
        print(f'[oracle] {path.name} -> {out_path} ({len(trace1["frames"])} frames)')
    return 0


if __name__ == '__main__':
    raise SystemExit(main())
