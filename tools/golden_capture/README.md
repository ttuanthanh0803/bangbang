# BangBang M0 Oracle Harness & Golden Capture

Bộ công cụ đối chiếu (Oracle Harness) cho quá trình port từ `server/` (Python) sang `server-go/` (Go), tuân thủ [ADR-0005](../../docs/adr/0005-tiered-parity-with-python-oracle.md).

## 1. Cấu trúc file

- `scenario.schema.json`: JSON Schema (Draft 2020-12) mô tả kịch bản đầu vào cho combat test.
- `observable_state.schema.json`: JSON Schema mô tả chuỗi **Observable State** đầu ra.
- `validator.py`: Validator thuần stdlib + hàm `compare_traces(expected, actual)` kiểm tra parity phân tầng.
- `combat_runner.py`: Runner điều khiển `BattleArena(clock=FakeClock, rng=DeterministicRNG)` trên bản sao SQLite tạm (`data/bangbang.sqlite3` không bao giờ bị ghi).
- `protocol_capture.py`: Runner bắt golden fixture HTTP/WS/Sixcube trên port loopback và SQLite tạm.
- `baseline_benchmark.py`: Benchmark tải Python `BattleService` với N phòng 4v4, xuất kết quả ra `baseline.md`.

## 2. Định dạng Scenario JSON (`scenario.schema.json`)

| Field | Kiểu | Ý nghĩa |
|---|---|---|
| `schema_version` | `1` | Phiên bản schema cố định. |
| `name` | `string` | Tên định danh duy nhất của kịch bản (trùng với `scenario` trong trace). |
| `description` | `string` | Mô tả ngắn kịch bản test cơ chế nào. |
| `map_id` | `int` | ID map (mặc định test 1v1 dùng `101`). |
| `start_ms` | `int` | Mốc thời gian khởi tạo `FakeClock` (ms). |
| `end_ms` | `int` | Độ dài mô phỏng tính từ `start_ms` (ms). |
| `step_ms` | `int` | Bước tick đánh thức (mặc định `20` ms = 50Hz). |
| `seed` | `int` | Seed cho `random.Random(seed)`. |
| `bot_attacks` | `bool` | `false` cho kịch bản input điều khiển tay; `true` nếu cho bot tự đánh. |
| `rng_overrides` | `object?` | Tùy chọn `{ "random_floats": [...] }` để ép kết quả `rng.random()` khi test crit/proc biên. |
| `actors` | `array` | Danh sách actor ban đầu (`object_id`, `tank_id`, `tank_level`, `tank_strength`, `camp`, tùy chọn `name`, `position`). |
| `inputs` | `array` | Chuỗi thao tác theo thứ tự thời gian (`at_ms`, `actor_id`, `kind`: `"move" \| "basic" \| "skill" \| "tick"`, cùng `direction`/`slot`/`target_id`/`start`/`dest`). |

## 3. Định dạng Observable State (`observable_state.schema.json`)

Mỗi frame ghi lại trạng thái quan sát tại các mốc `"init"`, `"input"`, `"event"` (khi `tick()` phát ra packet), và `"end"`:

| Field | Kiểu | Quy tắc so sánh (Parity phân tầng) |
|---|---|---|
| `hp`, `max_hp` | `string` (Decimal) | **Bit-exact** (chuỗi decimal chính xác từ `combat_math`). |
| `shields[]` | `[{shield_id, remaining, school, expires_ms}]` | **Bit-exact** toàn bộ danh sách khiên còn hiệu lực. |
| `buffs[]` | `[{template_id, end_ms, stacks}]` | **Bit-exact** (sắp theo `(template_id, end_ms)`). |
| `cooldowns` | `map[slot] -> end_ms` | **Bit-exact** cho các slot `0, 1, 2, 10`. |
| `alive` | `bool` | **Bit-exact**. |
| `position` | `[x, y]` (`int`) | Dung sai **±1px** trên từng trục (`\|x1-x2\| <= 1 && \|y1-y2\| <= 1`). |
| `events[]` | `[{msg_id, byte_len, detail}]` | Khớp chuỗi `msg_id` phát ra theo thứ tự sự kiện; không so raw hex trực tiếp, không so luồng RNG nội bộ. |

## 4. Cách chạy

```bash
# Chạy toàn bộ kịch bản và xuất golden trace cho M2
.venv/bin/python -m tools.golden_capture.combat_runner --all --verify-determinism --out server-go/testdata/golden/combat

# Bắt golden fixture giao thức HTTP/WS/Sixcube
.venv/bin/python -m tools.golden_capture.protocol_capture --verify-reproducible --out server-go/testdata/golden/protocol

# Chạy benchmark baseline Python
.venv/bin/python -m tools.golden_capture.baseline_benchmark --out tools/golden_capture/baseline.md

# Chạy kiểm chứng toàn bộ M0
.venv/bin/python -m pytest -v tools/golden_capture/test_m0.py
```
