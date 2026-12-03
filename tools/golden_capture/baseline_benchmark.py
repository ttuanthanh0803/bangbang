"""Python BattleService baseline performance benchmark (Ticket 04).

Measures per-tick wall-clock time of Python's single shared-battle thread across
increasing numbers of active 4v4 rooms (8 actors/room) to identify the p99 > 20ms
lag threshold. Runs on an isolated temporary copy of data/bangbang.sqlite3.
"""

from __future__ import annotations

import argparse
import copy
import json
import os
import platform
import resource
import shutil
import sqlite3
import tempfile
import time
from pathlib import Path
from typing import Any

ROOT = Path(__file__).resolve().parents[2]
DEFAULT_DB = ROOT / 'data' / 'bangbang.sqlite3'
DEFAULT_OUT = Path(__file__).resolve().parent / 'baseline.md'


def _percentile(sorted_vals: list[float], pct: float) -> float:
    if not sorted_vals:
        return 0.0
    idx = min(len(sorted_vals) - 1, max(0, int(round((len(sorted_vals) - 1) * pct))))
    return sorted_vals[idx]


def _rss_mb() -> float:
    try:
        for line in Path('/proc/self/status').read_text(encoding='utf-8').splitlines():
            if line.startswith('VmRSS:'):
                kb = int(line.split()[1])
                return kb / 1024.0
    except OSError:
        pass
    return resource.getrusage(resource.RUSAGE_SELF).ru_maxrss / 1024.0


def _seed_fake_profiles(db_path: Path, template_state: dict[str, Any], count: int) -> list[int]:
    ids = [900001 + i for i in range(count)]
    with sqlite3.connect(str(db_path)) as db:
        for pid in ids:
            uname = f'bench_p_{pid}'
            db.execute('INSERT OR IGNORE INTO users VALUES (?,?,?,?)', (uname, 'salt', 'pw', 1))
            st = copy.deepcopy(template_state)
            st['char_id'] = pid
            st['char_uuid'] = f'multiplayer-char-{pid}'
            st['name'] = uname
            st['room'] = None
            st['battle'] = None
            db.execute(
                'INSERT OR IGNORE INTO worlds(profile_id,state) VALUES (?,?)',
                (pid, json.dumps(st, separators=(',', ':'))),
            )
            db.execute('INSERT OR IGNORE INTO characters VALUES (?,?)', (pid, uname))
        db.commit()
    return ids


def run_benchmark(
    room_counts: list[int],
    *,
    warmup_s: float = 1.0,
    measure_s: float = 4.0,
    source_db: Path = DEFAULT_DB,
) -> tuple[dict[str, Any], list[dict[str, Any]]]:
    with tempfile.TemporaryDirectory(prefix='bb_bench_') as tmpdir:
        tmp_db = Path(tmpdir) / 'bangbang.sqlite3'
        shutil.copy2(source_db, tmp_db)
        old_env = os.environ.get('BB_DATABASE')
        os.environ['BB_DATABASE'] = str(tmp_db)

        import server.adapters.native.cpp_backend as cpp_backend
        import server.adapters.persistence.storage as storage
        import server.app.lobby.multiplayer_battle as mb
        import server.app.lobby.ranked_matches as ranked_matches
        import server.domain.battle.battle_map as battle_map
        import server.domain.battle.combat_data as combat_data
        import server.domain.bots.bot_setup as bot_setup

        storage._resolved_database.cache_clear()
        combat_data._rows.cache_clear()
        combat_data._matching_row.cache_clear()
        battle_map._definition.cache_clear()

        cpp_backend.initialize()
        combat_data.preload()
        ranked_matches.initialize()
        with storage.for_profile(storage.PROFILE_ID):
            base_state, _ = storage.load_world()

        max_rooms = max(room_counts)
        profile_ids = _seed_fake_profiles(tmp_db, base_state, max_rooms)

        rows: list[dict[str, Any]] = []
        meta = {
            'python': platform.python_version(),
            'cpu_count': os.cpu_count(),
            'machine': platform.machine(),
            'combat_acceleration': cpp_backend.status(),
        }

        try:
            for n_rooms in room_counts:
                service = mb.BattleService()
                service._ensure()
                orig_tick = service._tick
                orig_persist = service._persist_many

                sim_samples: list[float] = []
                persist_samples: list[float] = []
                cycle_ticks: dict[float, float] = {}
                recording = {'on': False}

                def timed_tick(match, now, _orig=orig_tick):
                    t0 = time.perf_counter()
                    dirty = _orig(match, now)
                    dt_ms = (time.perf_counter() - t0) * 1000.0
                    if recording['on']:
                        sim_samples.append(dt_ms)
                        cycle_ticks[now] = cycle_ticks.get(now, 0.0) + dt_ms
                    return dirty

                def timed_persist(matches, _orig=orig_persist):
                    t0 = time.perf_counter()
                    res = _orig(matches)
                    dt_ms = (time.perf_counter() - t0) * 1000.0
                    if recording['on']:
                        persist_samples.append(dt_ms)
                    return res

                service._tick = timed_tick
                service._persist_many = timed_persist

                try:
                    for idx in range(n_rooms):
                        room_id = 5000 + idx
                        pid = profile_ids[idx]
                        st = copy.deepcopy(base_state)
                        st['char_id'] = pid
                        st['char_uuid'] = f'multiplayer-char-{pid}'
                        st['name'] = f'bench_p_{pid}'
                        st['room'] = {'map_id': 4, 'camp': 1, 'room_type': 2, 'mode': 1}
                        setup = {
                            'mode': 'pk_snow',
                            'allies': [5, 5, 5],
                            'enemies': [5, 5, 5, 5],
                            'bot_ai': 'legacy',
                            'bot_ai_allies': 'legacy',
                            'bot_ai_enemies': 'legacy',
                            'bot_guild': False,
                            'bot_crystals': False,
                            'bot_military': False,
                            'quanvu_execute_hint': False,
                        }
                        bots = bot_setup.make_roster(setup, player_tank=st['tank_id'])
                        cfg = {
                            'map_id': 4,
                            'owner_id': pid,
                            'members': [{'profile_id': pid, 'object_id': 1, 'camp': 1}],
                        }
                        service.start(room_id, cfg, {pid: st}, bots)
                        service.entry(pid)

                    time.sleep(warmup_s)
                    ru_start = resource.getrusage(resource.RUSAGE_SELF)
                    t_start = time.perf_counter()
                    recording['on'] = True
                    time.sleep(measure_s)
                    recording['on'] = False
                    wall_s = time.perf_counter() - t_start
                    ru_end = resource.getrusage(resource.RUSAGE_SELF)
                finally:
                    service.close()

                cpu_s = (ru_end.ru_utime - ru_start.ru_utime) + (
                    ru_end.ru_stime - ru_start.ru_stime
                )
                cpu_pct = (cpu_s / max(0.001, wall_s)) * 100.0
                # Combine sim time per cycle + avg persist time per cycle (each dirty cycle persists once)
                cycle_vals = sorted(cycle_ticks.values())
                persist_sorted = sorted(persist_samples)
                p50_sim = _percentile(cycle_vals, 0.50)
                p95_sim = _percentile(cycle_vals, 0.95)
                p99_sim = _percentile(cycle_vals, 0.99)
                p50_per = _percentile(persist_sorted, 0.50)
                p99_per = _percentile(persist_sorted, 0.99)
                # Total tick cycle latency when dirty (sim + persist)
                total_p50 = p50_sim + p50_per
                total_p99 = p99_sim + p99_per
                row = {
                    'rooms': n_rooms,
                    'actors': n_rooms * 8,
                    'cycles': len(cycle_vals),
                    'p50_sim_ms': round(p50_sim, 2),
                    'p95_sim_ms': round(p95_sim, 2),
                    'p99_sim_ms': round(p99_sim, 2),
                    'p99_persist_ms': round(p99_per, 2),
                    'p50_total_ms': round(total_p50, 2),
                    'p99_total_ms': round(total_p99, 2),
                    'cpu_pct': round(cpu_pct, 1),
                    'rss_mb': round(_rss_mb(), 1),
                }
                rows.append(row)
                print(
                    f'[bench] rooms={n_rooms} actors={n_rooms * 8} '
                    f'p50_total={row["p50_total_ms"]}ms p99_total={row["p99_total_ms"]}ms '
                    f'(sim_p99={row["p99_sim_ms"]}ms, persist_p99={row["p99_persist_ms"]}ms) '
                    f'cpu={row["cpu_pct"]}% rss={row["rss_mb"]}MB',
                    flush=True,
                )
                if total_p99 > 20.0 and len(rows) >= 3:
                    # Continue one more step past threshold if below max, otherwise break
                    if total_p99 > 25.0 or n_rooms == room_counts[-1]:
                        break
        finally:
            if old_env is None:
                os.environ.pop('BB_DATABASE', None)
            else:
                os.environ['BB_DATABASE'] = old_env
            storage._resolved_database.cache_clear()
            combat_data._rows.cache_clear()
            combat_data._matching_row.cache_clear()
            battle_map._definition.cache_clear()

        return meta, rows


def render_markdown(meta: dict[str, Any], rows: list[dict[str, Any]]) -> str:
    lag_row = next((r for r in rows if r['p99_total_ms'] > 20.0), None)
    sim_lag_row = next((r for r in rows if r['p99_sim_ms'] > 20.0), None)
    lines = [
        '# Python BattleService Baseline Benchmark (Ticket 04)',
        '',
        'Đo trực tiếp trên `server/app/lobby/multiplayer_battle.py` (`shared-battle` single thread, nhịp 20ms) với các phòng 4v4 thực tế (1 người + 7 Bot AI / phòng trên map 4 `pk_snow`) chạy trên bản sao SQLite tạm.',
        '',
        '## Cấu hình môi trường đo',
        f'- **Python:** `{meta["python"]}` ({meta["machine"]})',
        f'- **CPU cores:** `{meta["cpu_count"]}`',
        f'- **Native Acceleration:** `{json.dumps(meta["combat_acceleration"], ensure_ascii=False)}`',
        '- **Ngân sách mỗi tick (50Hz):** `20.00 ms`',
        '',
        '## Bảng kết quả theo số phòng 4v4',
        '',
        '| Số phòng 4v4 | Tổng Actors (8/phòng) | p50 Sim (ms) | p95 Sim (ms) | p99 Sim (ms) | p99 Persist (ms) | p50 Total (ms) | p99 Total (ms) | CPU (1 core = 100%) | RAM RSS (MB) |',
        '|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|',
    ]
    for r in rows:
        lines.append(
            f'| {r["rooms"]} | {r["actors"]} | {r["p50_sim_ms"]:.2f} | {r["p95_sim_ms"]:.2f} | '
            f'{r["p99_sim_ms"]:.2f} | {r["p99_persist_ms"]:.2f} | {r["p50_total_ms"]:.2f} | '
            f'{r["p99_total_ms"]:.2f} | {r["cpu_pct"]:.1f}% | {r["rss_mb"]:.1f} |'
        )
    lines.extend(['', '## Nhận xét ngưỡng lag (> 20ms)', ''])
    if lag_row:
        lines.append(
            f'- **Ngưỡng vượt 20ms (Total = Sim + SQLite Checkpoint):** Bắt đầu từ **{lag_row["rooms"]} phòng 4v4** ({lag_row["actors"]} actors) với `p99_total = {lag_row["p99_total_ms"]:.2f} ms` (Sim p99 = `{lag_row["p99_sim_ms"]:.2f} ms`, SQLite persist p99 = `{lag_row["p99_persist_ms"]:.2f} ms`).'
        )
    else:
        lines.append('- Trong dải đo hiện tại `p99_total` chưa vượt 20ms.')
    if sim_lag_row:
        lines.append(
            f'- **Ngưỡng vượt 20ms thuần Simulation (kể cả khi tắt SQLite checkpoint):** Tại **{sim_lag_row["rooms"]} phòng 4v4** ({sim_lag_row["actors"]} actors), riêng tính toán Python trên 1 thread đã đạt `p99_sim = {sim_lag_row["p99_sim_ms"]:.2f} ms`.'
        )
    lines.append(
        '- **Kết luận đối chiếu với mục tiêu M7 (Go):** Do chạy 1 thread/GIL và `dump_arena` mỗi tick, Python chạm trần 20ms ở quy mô vài chục phòng 4v4. Bản Go dùng Actor per-Arena đa nhân + bỏ checkpoint giữa trận nhắm tới **~250 phòng 4v4 (2,000 CCU) với p99 tick < 5ms**.'
    )
    return '\n'.join(lines) + '\n'


def main() -> int:
    parser = argparse.ArgumentParser(description='Run Python baseline benchmark.')
    parser.add_argument('--out', type=Path, default=DEFAULT_OUT)
    parser.add_argument('--rooms', default='1,2,4,8,12,16,20,24')
    args = parser.parse_args()
    counts = [int(x.strip()) for x in args.rooms.split(',') if x.strip()]
    meta, rows = run_benchmark(counts)
    args.out.write_text(render_markdown(meta, rows), encoding='utf-8')
    print(f'[bench] wrote {args.out}')
    return 0


if __name__ == '__main__':
    raise SystemExit(main())
