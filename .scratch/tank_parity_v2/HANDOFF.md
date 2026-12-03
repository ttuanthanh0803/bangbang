# Tank Parity Review v2 — Handoff & Resume Guide

Tài liệu này giúp bất kỳ agent session mới nào tiếp tục ngay quy trình **3-way Logic Parity Review** (Python `server/` ↔ Go `server-go/` ↔ XML `TankBaseTemplate_table.xml` + `SkillTemplate_table.xml`) cho **tầng dùng chung + 91 tank** mà không cần đọc lại hội thoại cũ.

---

## 1. Quick-Start Cho Session Mới (3 Bước)

Nếu session trước bị ngắt (ví dụ limit 5h), agent mới chỉ cần làm đúng 3 bước sau:

### Bước 1: Kiểm tra tiến độ hiện tại trong `.scratch/tank_parity_v2/results.json`
```bash
python3 -c "
import json
from pathlib import Path
m = json.loads(Path('.scratch/parity_review/manifest.json').read_text())
total = sum(1 for v in m.values() if v.get('category') == 'tanks')
res = json.loads(Path('.scratch/tank_parity_v2/results.json').read_text()) if Path('.scratch/tank_parity_v2/results.json').exists() else {}
verified = [k for k, v in res.items() if v.get('verified')]
failed = [(k, v.get('status'), v.get('summary','')) for k, v in res.items() if not v.get('verified')]
print(f'Verified: {len(verified)}/{total} | Unverified in results.json: {len(failed)}')
for item in failed:
    print('  UNVERIFIED:', item)
"
```
> **Lưu ý**: Đảm bảo không còn process workflow cũ nào đang chạy ngầm ghi vào `results.json` hoặc sửa code Go trước khi resume.

### Bước 2: Đăng ký custom subagent `tank_parity_reviewer` (BẮT BUỘC)
**CẢNH BÁO HARNESS**: Nếu session mới chạy ở chế độ Plan-Execute, **TUYỆT ĐỐI KHÔNG** dùng `type_name="self"` trong `run_workflow` — agent con sẽ thừa kế execution-only state mà chưa có planning turn, dẫn tới deadlock `[plan review due]` và từ chối mọi tool (`enter_plan_mode` báo `cannot tell which model planned this conversation`).

Phải gọi `define_subagent` trước khi chạy workflow:
- `Name`: `"tank_parity_reviewer"`
- `Description`: `"Deep 3-way Python vs Go vs XML parity reviewer and Go bugfixer for a single BangBang tank."`
- `EnableWriteTools`: `true`
- `EnableMCPTools`: `false`
- `EnableSubagentTools`: `false`
- `SystemPrompt`:
```text
You are a senior Go & Python combat parity reviewer for BangBang_Offline.
Your job is to perform a thorough 3-way logic parity review and Go bugfix pass for ONE assigned playable tank:
- Python (`server/`) is the absolute oracle. NEVER modify any file under `server/`. If Python itself has a bug, port it faithfully to Go and document it as a "known Python bug" (ADR-0005).
- XML Skill Descriptions (`TankBaseTemplate_table.xml` + `SkillTemplate_table.xml`) are provided in your prompt for 3-way verification: if XML disagrees with Python, do NOT diverge Go from Python — record the discrepancy in the report's "Skill Description vs Python Discrepancies" section and in `xml_discrepancies`.
- Follow `.agents/skills/logic-parity-review/SKILL.md` (all 8 criteria: math/rounding/division/overflow, iteration order, timers/deadlines/generation checks/tiebreakers, packet formats, target filtering/truthiness/edge branches, interrupt/death/CD/channel cleanup, buff/shield lifecycle, compile/test) and `docs/agents/parity-bug-hunting.md`.
- STRICT FILE-EDIT BOUNDARY: You may ONLY create or edit:
  1) `server-go/internal/domain/tanks/<tank>.go`
  2) `server-go/internal/domain/tanks/<tank>_parity_test.go`
  3) `.scratch/tank_parity_v2/tanks/<tank>.md`
  NEVER edit `server/`, `kit_helpers.go`, `factory.go`, `borrowed_e_rules.go`, `arena/*.go`, or any other tank's files. If a bug lives in a shared file, report it under `shared_issues` instead of editing it.
- Write the report `.scratch/tank_parity_v2/tanks/<tank>.md` BEFORE editing Go code.
- Run `gofmt -w` on your edited Go files.
- When running inside a workflow, return your structured JSON result by calling the `finish` tool. When invoked directly as a subagent, return the exact summary and findings in your final response.
```

### Bước 3: Chạy tiếp Phase 2 bằng `run_workflow` (tự động resume từ `results.json`)
```text
run_workflow(
  ScriptPath="/opt/project/BangBang_Offline/.scratch/tank_parity_v2/tank_parity_workflow.py",
  Description="Resume deep 3-way parity review & fix for remaining tanks"
)
```
- Script tự đọc `.scratch/tank_parity_v2/results.json` và bỏ qua các tank đã có `"verified": true`.
- Có thể truyền `Args={"limit": N}` nếu muốn chạy thử `N` tank tiếp theo.
- Có sẵn fail-fast guard: nếu cả batch 6 tank đều `"status": "error"`, script dừng ngay lập tức thay vì chạy lãng phí.

---

## 2. Quy Ước Đã Thống Nhất Với User (Không Cần Hỏi Lại)

1. **Python (`server/`) là oracle tuyệt đối**:
   - **KHÔNG BAO GIỜ** sửa bất kỳ file nào trong `server/`.
   - Nếu Python có bug, port trung thành sang Go và ghi lại vào mục `Known Python Bugs (ADR-0005)`.
2. **Đối chiếu 3 chiều với XML Skill Descriptions**:
   - Nguồn: `data/xmlpack/TankBaseTemplate_table.xml` + `data/xmlpack/SkillTemplate_table.xml` (được `tank_parity_workflow.py` trích sẵn và chèn vào prompt từng tank).
   - Nếu mô tả/thông số XML khác với logic Python: **giữ Go khớp Python**, KHÔNG tự sửa Go theo XML; ghi rõ sai lệch vào mục `Skill Description vs Python Discrepancies` (`xml_discrepancies`) để user duyệt sau.
3. **Thư mục báo cáo & lịch sử**:
   - Toàn bộ báo cáo/checkpoint đợt mới nằm trong `.scratch/tank_parity_v2/` (`shared/`, `tanks/`, `results.json`, `SUMMARY.md`).
   - **KHÔNG** ghi đè `.scratch/parity_review/reports/` hay `.scratch/parity_review/manifest.json` của đợt v1.
4. **Quản lý Git**:
   - **KHÔNG** tự `git commit`. Giữ nguyên mọi thay đổi ở working tree để user tự review diff.
5. **Các thay đổi chủ đích của user cần bảo toàn (từ commit `5746057b` & `a4a69f4e`)**:
   - `actor.go`: `PKSafeUntil` respawn = `3000ms` (Python là `2000ms`), thêm PK respawn buff `1` (`3000ms`), skin born buff `10200629` (`3000ms`), `ApplySkinStats`, fallback `nBullet`.
   - `actor.go`: Rune stealth buff `30105` **được giữ lại** khi cast/attack cho tới khi hết giờ (Python `tank_actions.py:1912` xóa `30105`; đã được test tại `actor_parity_test.go:296` và `baymax_parity_test.go:187`).

---

## 3. Trạng Thái Từng Phase

### Phase 1 — Tầng Dùng Chung Của Tank (ĐÃ XONG & VERIFIED)
Đã review, xuất báo cáo và sửa Go + bổ sung regression test cho cả 3 unit dùng chung:
1. **`tank_actions`** → [shared/tank_actions.md](file:///opt/project/BangBang_Offline/.scratch/tank_parity_v2/shared/tank_actions.md)
   - `server-go/internal/domain/arena/actor.go` (`RemoveBuffByTemplate` dọn dẹp dependent buffs `30101`/`323301`/`311201`/`30102` ngay cả khi parent buff đã hết hạn/vắng mặt) + `actor_parity_test.go`.
   - `server-go/internal/domain/tanks/factory.go` (`piercingStep` tính `waterStopped` trước khi ghi đè `wallFrac` để phân biệt đúng `ExpiredBullets` vs `BlownBullets`).
   - `server-go/internal/domain/tanks/kit_helpers.go` (thêm helper `inStripEnemyTargets` bọc `geometry.InStrip` chuẩn parity `melee_common.in_strip` để Phase 2 chuyển `zoro` và `kirito` sang dùng).
2. **`borrowed_e`** → [shared/borrowed_e.md](file:///opt/project/BangBang_Offline/.scratch/tank_parity_v2/shared/borrowed_e.md)
   - `server-go/internal/domain/tanks/kakashi.go` & `borrowed_e_rules.go` (nối snapshot `borrowPen`, bọc `WaterWallRects`/`AbsorbProjectile`/`HandleFlight` với `s.used && s.generation == self.Generation` + `beginDonorRun`/`endDonorRun`, chặn luôn buff `384111` của StoneGod, thêm guard `self.Alive` khi hoàn CD1) + `kakashi_parity_test.go`.
3. **`skin_effects`** → [shared/skin_effects.md](file:///opt/project/BangBang_Offline/.scratch/tank_parity_v2/shared/skin_effects.md)
   - `server-go/internal/domain/arena/skin_effects.go` (ưu tiên `actor.NPCTemplateID` trước `actor.TankID` cho summon động khi chưa có trong `fighters`) + `skin_effects_test.go`.

Verify Phase 1 đã pass:
- `go test -race ./internal/domain/arena -run "TestActorParity|TestTranslateSkinPackets|TestPresentPackets"` (`7.109s`)
- `go test -race ./internal/domain/tanks -run "TestKakashi|TestAll91PlayableTanksRegisteredAndDeadlineSafe"` (`155.107s`)

### Phase 2 — Fan-Out 91 Tanks (`tank_parity_workflow.py`)
- Script nằm tại: `.scratch/tank_parity_v2/tank_parity_workflow.py`
- Smoke test `angel` đã pass (`1/91` verified, report tại `.scratch/tank_parity_v2/tanks/angel.md`).
- Các lưu ý đặc biệt đã nhúng sẵn vào prompt trong script:
  - **`athena`**: điều tra lỗi baseline `TestAthenaRAutoLockChargesCDRMarkDeathRespawnAndShiftAll` (`athena_parity_test.go:718`: expected 96px R mark explosion to hit and reveal stealthed enemy; HP=2439.591/2816 stealth=true).
  - **`darkknight`**: điều tra lỗi baseline `TestGoldenDiffAll81M6Tanks/10000030_DarkKnightActions` (`all_91_tanks_test.go:240`: buffs len got=`[305201..305205]` want=`[]`, do commit `5746057b` sửa `darkknight.go` khác Python).
  - **`zoro` & `kirito`**: chuyển từ `stripEnemyTargets` sang `inStripEnemyTargets` với đúng tham số `(length, width)` của Python.

### Phase 3 — Checklist Hoàn Tất Sau Khi 91/91 Tank `verified: true`
Khi toàn bộ 91 tank đã xong trong `results.json`:
1. Tổng hợp toàn bộ `shared_issues` từ `.scratch/tank_parity_v2/results.json`:
   ```bash
   python3 -c "
   import json
   res = json.load(open('.scratch/tank_parity_v2/results.json'))
   for k, v in sorted(res.items()):
       if v.get('shared_issues'):
           print(k, '->', v['shared_issues'])
   "
   ```
   Sửa tập trung các bug hợp lệ ở tầng dùng chung (`arena/`, `kit_helpers.go`, `factory.go`, `borrowed_e_rules.go`, v.v.) và viết regression test.
2. Chạy toàn bộ test suite **KHÔNG skip test nào**:
   ```bash
   cd /opt/project/BangBang_Offline/server-go
   gofmt -l internal/domain/arena internal/domain/tanks
   go build ./...
   go vet ./...
   go test -race ./internal/...
   ```
   Tất cả lệnh phải pass 100% (bao gồm `DarkKnightActions` và `Athena`), `gofmt -l` rỗng.
3. Tạo báo cáo tổng hợp `.scratch/tank_parity_v2/SUMMARY.md` gồm:
   - Tóm tắt Phase 1 (3 unit dùng chung).
   - Bảng đầy đủ 91 tank (findings, fixes, shared issues, known Python bugs, XML vs Python discrepancies, trạng thái verify).
   - Tóm tắt Phase 3 (shared fixes & kết quả `go test -race ./internal/...`).
   - Danh sách các bug nổi bật đã sửa và các điểm XML khác Python để user xem xét.
