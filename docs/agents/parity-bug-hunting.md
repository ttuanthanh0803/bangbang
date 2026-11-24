# Guideline Săn Lỗi & Kiểm Chứng Parity Khi Migrate Python → Go

Tài liệu chính thức bổ sung cho [parity-review.md](./parity-review.md) và `.agents/skills/logic-parity-review/SKILL.md`. Áp dụng cho **toàn bộ 7 nhóm** trong `.scratch/parity_review/PROGRESS.md` (Battle Core, Modes/PvE, Bots, Economy/Persistence, Lobby/Rooms, Transport/Protocol, và 91 Tanks).

> **Nguyên tắc nền tảng**: Một file Go trông "giống 95%" khi so 1-1 với Python và pass smoke test (`TestAll91`, roundtrip test) vẫn có thể gãy nặng khi chạy thật — vì phần lớn lỗi nghiêm trọng nằm ở **ranh giới giữa các tầng** (wire bytes, caller/callee contract, thứ tự hook, concurrency/tx, clock shifting, và dead wiring).

---

## 1. 5 Điểm Mù Khiến Review Xong Vẫn Còn Nhiều Bug

Rút ra trực tiếp từ quá trình kiểm tra các mục đã mark `Verified` trong `.scratch/parity_review/PROGRESS.md`:

| # | Điểm mù | Ví dụ thực tế trong codebase | Cách khắc phục bắt buộc |
|---|---|---|---|
| **1** | **Tautology Test (Go tự test Go)** | `server-go/internal/domain/arena/packets_test.go:256-260` test `DecodeSkillEvent(EncodeSkillEvent(...))` — cả hai đều dùng sai **24 byte** thay vì **22 byte** (`<IIIhhhhBB` trong `server/domain/battle/combat_protocol.py:26-29`), test vẫn PASS. | Mọi codec/protocol phải đối chiếu trực tiếp với byte output từ `struct.pack` của Python (hoặc golden fixture sinh từ Python). |
| **2** | **Smoke Test tạo cảm giác an toàn giả** | `TestAll91PlayableTanksRegisteredAndDeadlineSafe` (`server-go/internal/domain/tanks/all_91_tanks_test.go:82-95`) chỉ chạy **120ms** và không assert kết quả combat; `ValidateNoUnregisteredTimeFields` (`server-go/internal/domain/arena/deadline.go:154-156`) chỉ check *kiểu* `arena.Deadline`, không check đăng ký `ShiftAll` hay tràn `MaxInt64`. | Bắt buộc viết test end-to-end phủ đủ vòng đời (ready → active → cancel/interrupt → death → respawn → `ShiftAll`), không dùng `TestAll91` làm bằng chứng duy nhất. |
| **3** | **Boundary Blindness (chỉ đọc 1 file cô lập)** | `actor.go:2701-2705` chặn `t.Blocked` trước `executeCast` ở `C503` làm Space cancel của `ironman.go:209-212` không bao giờ chạy được; `AimBotChannel` (`ironman.go:198-206`), `ImmediatePositions`, `TeamSpaceCooldowns` (`packets.go:1056-1215`) đã viết nhưng không có caller production. | Luôn truy vết cả **caller** và **callee** ngoài file chính; grep mọi hàm exported để loại trừ dead code. |
| **4** | **Mega-Unit quá lớn** | `pve_chapters` (+31 py), `bot_controller` (+23 py), `lobby_handler` (+17 py, +8 go), `pvp_modes` (+10 py). | Không review lướt 10–30 file trong 1 lượt; lập ma trận từng map/chương/nhóm opcode/tank ID rồi đối chiếu từng mục. |
| **5** | **Thiếu cổng kiểm soát trước khi mark `Verified`** | `.scratch/parity_review/reports/` bị bỏ trống; các mục còn ghi *"C60004 chưa nối handler"* hoặc *"present_packets in-match chưa port"* vẫn bị mark `Verified`. | Không mark `verified` nếu thiếu report thật, còn chức năng chưa port/chưa nối, hoặc chưa có test đối chiếu Python. |

---

## 2. Phương Pháp Truy Vết End-to-End 4 Lớp

Với **bất kỳ unit nào**, không chỉ so dòng-đối-dòng giữa 2 file. Bắt buộc truy vết theo 4 lớp:

```mermaid
flowchart LR
    L1["Lớp 1: Entry & Wire\n(Bytes thật / HTTP JSON /\nOpcode routing)"]
    L2["Lớp 2: Contract & Dispatch\n(Guard order, return value,\ninterface hooks, tx scope)"]
    L3["Lớp 3: State & Timing\n(Hook order, side-effects,\nconcurrency, clocks/ShiftAll)"]
    L4["Lớp 4: Outbound & Wiring\n(Caller tồn tại? Post-processor\nnối chưa? DB commit đủ?)"]
    L1 --> L2 --> L3 --> L4
```

1. **Lớp 1 — Entry & Wire**: Input đi từ socket/HTTP/router vào tới unit bằng đường nào? Opcode/route đã đăng ký chưa? Byte length, endianness, signedness, JSON `null`/empty có khớp Python 100% không?
2. **Lớp 2 — Contract & Dispatch**: Tầng gọi có guard nào chặn sớm hơn Python không? Giá trị trả về (`bool`, `error`, `nil`) có bị caller hiểu sai ngữ nghĩa so với Python (`[]`, `None`, exception) không?
3. **Lớp 3 — State, Side-Effect & Timing**: Thứ tự mutate state, gọi lifecycle hook, xử lý no-op, hẹn giờ cùng timestamp, khóa DB (`FOR UPDATE`), và `ShiftAll` (pause/resume) có giống hệt Python không?
4. **Lớp 4 — Outbound & Wiring**: Mọi hàm exported vừa port xong có caller production gọi tới không? Packet đầu ra có đi qua đủ post-processor (`ImmediatePositions`, `TeamSpaceCooldowns`, visibility/private filtering) không?

---

## 3. Checklist Săn Lỗi Theo 7 Nhóm Hệ Thống

### 3.1. Transport & Binary Protocol (`config`, `http_transport`, `launcher`, `tcp_bridge`, `tcp_protocol`, `combat_protocol`, legacy `ws_bridge`)

> **Phạm vi ưu tiên (ADR-0009):** Dự án tập trung toàn bộ vào **Flash client** (Sixcube TCP `:49119`, Flash Socket Policy `:41843`, HTTP CAPI `/*.php` + static Flash assets `:19083`). `ws_bridge` / `html5_bridge.py` là code HTML5 legacy đã đóng băng, không phát triển thêm.

- [ ] **Chống Tautology Test**: Dùng output hex/bytes sinh từ `struct.pack` của Python làm golden vector cho test Go. Cấm chỉ test `Decode(Encode(x)) == x`.
- [ ] **Kích thước byte & Layout**: Chạy `struct.calcsize(fmt)` trên tất cả format string Python (`combat_protocol.py`, `sixcube_packets.py`, `tank_actions.py`, `pk_rules.py`, `pve_*.py`) và so khớp từng `make([]byte, N)` trong Go.
- [ ] **Signed / Unsigned & Sentinel `-1`**: Kiểm tra mọi biểu thức `val & 0xFFFFFFFF` trong Python (ví dụ `iPersistTime = -1` trong `S1558`, `count = -1` trong `PropsInfo`) — không được clamp nhầm `max64(0, val)` thành `0`.
- [ ] **Payload length check**: Phân biệt rõ Python kiểm tra `len(payload) == N` hay `len(payload) >= N`.
- [ ] **TCP Stream & Policy Framing**: Kiểm tra partial read, sticky packets (nhiều frame trong 1 `Read`), max frame length, policy-file-request sniffing (`:41843` / inline `<policy-file-request/>`), đóng kết nối sạch khi lỗi/shutdown.
- [ ] **HTTP CAPI (`/*.php`) & JSON Parity**:
  - Phân biệt rõ **field vắng mặt**, **JSON `null`**, và **zero value** (`0`, `""`, `false`, `[]`).
  - Tránh trả `null` thay vì `[]` khi slice Go là `nil`.
  - Kiểm tra mã HTTP, response XML/PHP cho Flash client, headers (`Content-Type`, `CSP`, `Referrer-Policy`), và `crossdomain.xml`.
- [ ] **Post-Processor Wiring**: Đảm bảo `ImmediatePositions`, `TeamSpaceCooldowns`, `private`, `other_viewers` được gọi trên luồng gửi về Flash client thật, không chỉ trong unit test.

---

### 3.2. Battle Core & Combat Math (`actor.go`, `arena.go`, `combatmath.go`, `geometry.go`, `battle_map.go`, `battle_entry`, `crystal_combat`, `guild_combat`)

- [ ] **Thứ tự Lifecycle Hooks**: So từng bước đánh số trong `Damage()`, `CommitHP()`, `handleDeath()`, `ApplyBuff()`, `RemoveBuff()`, `FlightStep()` giữa `server/domain/battle/tank_actions.py` và `server-go/internal/domain/arena/actor.go`.
  - `CommitHP` / `handleDeath` phải chạy **trước** `OnShieldBreak` (khi đòn chí tử phá giáp + giết mục tiêu, bên trong `OnShieldBreak` thì `Alive` phải đã là `false`).
  - Đối chiếu đúng thứ tự giữa `CommitHP`, xóa buff phá tàng hình (`358902`), `Shields`, `OnShieldBreak`, `Lifesteal`, `OnDamage`, `OnBasicDamage`, `OnSkillDamage`.
- [ ] **Guard ở `HandleInput` vs `Cast`**: So trực tiếp `tank_actions.py:handle()` với `actor.go:HandleInput()`. Không chặn sớm `t.Blocked` trước `executeCast` ở `C503` nếu Python để từng tank tự check trong `cast()` (sẽ làm gãy cơ chế cancel/recast).
- [ ] **Pure Query vs Mutating Helper & No-op Side-Effect**:
  - `StopPosition` ở Go không được tự ý mutate `t.Position` / `t.Motion = nil` khi Python `stop_position` là hàm thuần đọc.
  - `RemoveBuffByTemplate` cần khớp hành vi Python `remove_buff` (luôn gọi `sync_speed` kể cả khi buff đã hết hạn trước đó).
  - `SyncSpeed` kiểm tra điều kiện gửi `S1554` khi tốc độ về 0 (kể cả lúc `t.Motion == nil`).
- [ ] **Ngữ nghĩa return `bool` của `Behavior.Cast`**: Reject (đang CD, ngoài tầm, bị block) tuyệt đối không được kích hoạt xóa buff `358902`/`30105` hoặc reset `pk_safe_until`.
- [ ] **Pause/Resume (`ShiftAll`) & Tràn `math.MaxInt64`**:
  - Mọi `Deadline.Shift(deltaMS)` và `Shield.ExpiresMS += deltaMS` phải chặn tràn khi giá trị là `math.MaxInt64` (buff/shield vĩnh viễn).
  - Mọi `arena.Deadline` trong behavior (kể cả struct cấp phát động khi cast/channel) phải được dịch khi `ShiftAll`.
- [ ] **Cross-Cutting Gaps**: Kiểm tra mọi chỗ truyền `nil` hoặc bỏ trống liên quan đến `crystal_combat` và `guild_combat` (như `CooldownMS(baseMS, nil)`, crystal vamp, guild buffs).
- [ ] **Số học & Determinism**:
  - Dùng `pycompat.Round` (không dùng `math.Round`), `pycompat.FloorDiv` / `pycompat.Mod` cho số âm, `apd.Decimal` (`prec=60`, `ROUND_HALF_UP`) cho combat math.
  - Dùng `sort.SliceStable`, `ActorsInOrder()`, `pycompat.OrderedMap`; cấm `range map` cho mọi đầu ra quan sát được.

---

### 3.3. Modes, PvP & PvE Chapters (`pk_rules`, `pve_chapters`, `pvp_modes`, `world_boss`)

- [ ] **Chẻ nhỏ theo từng Map ID / Chapter ID**: Không review chung 10–31 file Python trong 1 lần; lập bảng kiểm tra cho từng map/chapter.
- [ ] **Phân loại thực thể đặc biệt**: Kiểm tra xử lý riêng cho `IsSummon`, `IsNPC`, `map_object`, `totem`, `bomb_cart`, `base_robot`, `robo` ở: tính điểm kill/assist, killfeed, respawn delay, mục tiêu thắng/thua.
- [ ] **Biên kết thúc trận & Round**:
  - Khi `a.finished == true`, chặn mọi damage/heal/death/callback trễ.
  - Kiểm tra hòa điểm (tie-breaker), hết giờ, tất cả player disconnect.
  - Kiểm tra reset state mode khi qua phase, respawn, hoặc rơi vào stasis.
- [ ] **Gói tin tổng kết**: Đối chiếu từng byte của `S1708`, `S1707`, `S1732`, `S1733`, `S1104`, `S1565` với `struct.pack` của Python.

---

### 3.4. Bot AI & Navigation (`bot_controller`, `bot_engagement`, `bot_execution`, `bot_navigation`)

- [ ] **Đối chiếu đủ mọi `tank_id` trong `server/domain/bots/*.py`**: Grep tất cả nhánh đặc thù theo `tank_id` (`bot_ai.py`, `bot_ai04..19.py`, `bot_execution.py`, `bot_teamwork.py`) và kiểm tra đã có tương ứng và được gọi trong `server-go/internal/domain/bots/`.
- [ ] **Không để dead code hook**: Các hàm điều khiển kênh/xoay tia/recast trên tank (như `AimBotChannel`) phải được chứng minh chạy thật qua `Controller.Tick`.
- [ ] **Delayed Observation & Pause**:
  - Đảm bảo thứ tự *quyết định theo quan sát cũ → sau đó mới chụp quan sát mới*.
  - Kiểm tra reset `Brain` khi `Generation` thay đổi (respawn) và `syncDeadlineShift()` dịch đủ mọi timestamp trong `Brain` / `FirePlan` / `TeamDirector`.
- [ ] **RNG Parity**: Xác nhận dùng đúng `pycompat.MT19937` khi cần khớp trace.

---

### 3.5. Economy, Shops, Progression & Persistence (`admin`, `cosmetic_shop`, `economy_actions`, `guilds`, `mail`, `normal_shop`, `persistence`, `progression`, `skin_effects`)

- [ ] **Concurrency & Transaction Atomicity**:
  - Mọi thao tác đọc-sửa-ghi (mua/bán/mở rương/gộp túi/đổi tên/đóng góp bang/nhận thư/chốt điểm rank) phải nằm trong **1 transaction** kèm khóa `FOR UPDATE` theo thứ tự khóa nhất quán để chống lost update, dupe tiền/item và deadlock.
  - Đảm bảo idempotency khi `WithTxRetry` retry hoặc client gửi trùng request.
- [ ] **Opcode Wiring 100%**: Mọi opcode `C*` trong Python phải đã nối vào `switch msgID` trong `server-go/internal/app/lobby/handler.go`. Nếu còn opcode chưa nối, **không được** mark `verified`.
- [ ] **Biên dữ liệu & Bảo mật**:
  - Kiểm tra tràn `int32` (`2_147_483_647`) ở tiền tệ, quỹ bang, stack item, EXP.
  - Kiểm tra unique UUID/slot, cờ bảo vệ item (`item_protected`), pity counter (10/90), chuẩn hóa Unicode NFC, độ dài rune UTF-8 vs độ dài byte, `sort.SliceStable` khi dồn túi.
  - Kiểm tra thuật toán mật khẩu (Argon2id vs bcrypt), kiểm tra path traversal / symlink / hex validation cho cấu hình admin.

---

### 3.6. Lobby, Rooms & Matchmaking (`lobby_handler`, `lobby_battle`, `lobby_characters`, `lobby_inventory`, `lobby_settings`, `lobby_social`, `prebattle_selection`, `rooms_bridge`, `rooms_hub`)

- [ ] **Ma trận Opcode Routing**: So toàn bộ danh sách `MsgC*` giữa `server/app/lobby/` và `server-go/internal/app/lobby/handler.go` để phát hiện opcode bị thiếu.
- [ ] **Multi-Socket & Disconnect Lifecycle**:
  - Kiểm tra tách biệt `GATE` vs `CHAT` socket, chặn duplicate bind, không gửi trùng packet qua 2 socket.
  - Kiểm tra mọi nhánh bất thường: disconnect trong phòng chờ, timeout chọn tank (60s), `peer_grace_expired`, `resync_required`, hủy chọn tank → đảm bảo khôi phục primary tank, giải phóng slot phòng và hủy deadline.
- [ ] **Broadcast & Visibility**: Sort danh sách user ID trước khi broadcast (không duyệt `map` ngẫu nhiên); không phát nhầm packet riêng tư ra cả phòng.
- [ ] **Race & Deadlock**: Không gọi callback ngược vào hub/session khi đang giữ `sync.Mutex`; bắt buộc chạy `go test -race`.

---

### 3.7. Playable Tanks (91 Tanks)

- [ ] **Quét toàn repo cho `tank_id`**: Grep `tank_id` trên toàn bộ `server/` (không chỉ file `*_actions.py`) để bắt hết nhánh đặc thù ở `tank_actions.py`, `battle_runtime.py`, `bot_ai*.py`, `borrowed_e*.py`.
- [ ] **Đối chiếu XML gốc**: In tất cả row `SkillTemplate_table.xml`, `BuffTemplate_table.xml`, `EffectTemplate_table.xml` mà tank dùng; kiểm tra fallback khi `cat == nil` khớp đúng giá trị XML.
- [ ] **Kiểm tra Cancel / Recast qua raw `C503`**: Test gửi trực tiếp `arena.HandleInput(..., protocol.MsgCBattleSkill, ...)` trong lúc đang channel/dash/stun (nếu skill cho phép dùng trong stun).
- [ ] **Override `CooldownPacket`**: Mọi tank đổi skill trên slot (nút hủy, dạng 2, combo, charge) phải override `CooldownPacket`.
- [ ] **Re-entrancy trong vòng lặp AoE**: Kiểm tra biểu thức `PositionAt`, `CombatStat`, `Alive` nằm trong hay ngoài vòng lặp giống Python (vì hit vào target 1 có thể thay đổi state caster trước khi duyệt target 2).
- [ ] **Same-Tick Heap Order**: Kiểm tra các sự kiện hẹn trùng mốc (ví dụ buff hết hạn ở `T+4000` và `channel_end` ở `T+4000`).
- [ ] **Lifecycle đầy đủ**: Kiểm tra `OnSpawn`, `OnDeath`, `Interrupt`, `OnShieldBreak`, `OnBulletHit`, `HandleFlight` (`IsUntargetable`, `IsAreaTargetable`, `ProjectileBlockedInArena`, `CheckAbsorbed`, `HitsGen` theo `(id, generation)`).

---

## 4. Bộ Lệnh Quét Tự Động Toàn Repo

Chạy bộ lệnh sau từ thư mục gốc repo trước khi bắt đầu batch mới hoặc khi kiểm tra hồi quy:

```bash
# 1. Tìm mục Verified nhưng ghi chú tự nhận còn thiếu / chưa port / chưa nối
grep -n "Verified" .scratch/parity_review/PROGRESS.md | grep -iE "chưa|missing|todo|lưu ý|note"

# 2. Đếm số mục Verified chưa có file report trong .scratch/parity_review/reports/
python3 -c "
import json, os
data = json.load(open('.scratch/parity_review/manifest.json'))
items = data.get('items', data) if isinstance(data, dict) else data
if isinstance(items, dict): items = list(items.values())
missing = [x['key'] for x in items if x.get('status') == 'verified' and not os.path.exists(x.get('report', ''))]
print(f'Verified without report: {len(missing)} / {len(items)}')
"

# 3. Quét lỗi toán học & sort không ổn định trên domain/app
grep -rn "math\.Round(" server-go/internal/
grep -rn "sort\.Slice(" server-go/internal/domain/ server-go/internal/app/

# 4. Quét các phép dịch thời gian += deltaMS (kiểm tra tràn math.MaxInt64)
grep -rn "deltaMS" server-go/internal/domain/

# 5. Quét stub truyền nil vào CooldownMS
grep -rn "CooldownMS(" server-go/internal/

# 6. Liệt kê kích thước byte thực tế của mọi struct.pack/unpack trong Python để so với Go
python3 -c "
import re, struct, pathlib
seen = set()
for p in pathlib.Path('server').rglob('*.py'):
    txt = p.read_text(errors='ignore')
    for m in re.finditer(r'struct\.(?:pack|unpack|unpack_from)\(\s*[\'\"]([<>!=@]?[bBhHiIlLqQfdsp]+)[\'\"]', txt):
        fmt = m.group(1)
        if (str(p), fmt) not in seen:
            seen.add((str(p), fmt))
            try:
                print(f'{struct.calcsize(fmt):3d}B  {fmt:18s}  {p}')
            except Exception:
                pass
" | sort -k3,3 -k2,2

# 7. Chạy race detector trên app, transport và arena
cd server-go && go test -race ./internal/app/... ./internal/transport/... ./internal/domain/arena/...
```

---

## 5. Tiêu Chuẩn Cứng Để Được Đánh Dấu `Verified` (5 Hard Gates)

Một unit **chỉ** được chuyển sang `verified` khi đạt đủ 5 điều kiện sau (nếu thiếu bất kỳ điều kiện nào, giữ `in_review` hoặc `fixed` kèm ghi rõ blocker):

1. **Có Report thật** tại `.scratch/parity_review/reports/<key>.md` gồm đủ:
   - Function-level parity map (`match` / `diff` / `missing-in-go` / `extra-in-go`).
   - Mục **Cross-package callers/callees audit** (xác nhận không có dead code và không bị caller ở tầng khác chặn sai).
2. **Không còn chức năng bỏ dở**: Nếu còn opcode chưa nối, hàm chưa port, hoặc phụ thuộc vào module missing (`crystal_combat`, `guild_combat`), phải báo rõ trạng thái là `partial` / `in_review`, không mark `verified`.
3. **Có kiểm chứng gắn với Python Oracle**:
   - Protocol/Packet: so khớp byte-by-byte với output `struct.pack` của Python.
   - Combat/Arena/Tanks/Modes/Bots: test qua `arena.HandleInput` (payload binary thật) phủ đủ vòng đời skill/mode + `ShiftAll`, đối chiếu kết quả với Python.
   - Economy/Lobby/HTTP: test theo fixture input/output từ Python + chạy `go test -race`.
4. **Không còn lỗi tầng nền chưa xử lý**: Nếu phát hiện bug nằm ở `actor.go`, `packets.go`, `deadline.go`, `factory.go`, `handler.go` trong lúc review unit con, phải ghi rõ thành blocker hoặc sửa tầng nền kèm test hồi quy.
5. **Trình tự ưu tiên xử lý nợ kỹ thuật (từ lõi ra ngoài)**:
   1. **Wire & Protocol** (`packets.go`, `protocol/` — chốt 100% byte size với Python trước).
   2. **Shared Battle Core & Wiring** (`actor.go`, `arena.go`, `deadline.go`, `factory.go`, nối `ImmediatePositions` / `TeamSpaceCooldowns`, triển khai `crystal_combat` / `guild_combat`).
   3. **Non-Tank Subsystems** (wiring opcode `lobby/handler.go`, concurrency/tx `economy/` + `store/`, tách audit `modes/` và `bots/`).
   4. **Re-audit sâu 91 Tanks** bằng test E2E thay vì chỉ `TestAll91`.
