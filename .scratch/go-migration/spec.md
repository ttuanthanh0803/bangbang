# Spec: Port BangBang server từ Python sang Go

> Thay thế plan cũ. Các quyết định dưới đây được chốt trong buổi review/grill ngày 2026-11-22 (bao gồm R1–R6).

## 1. Mục tiêu

Viết lại `server/` (Python, ~83k dòng, **91 tank playable** + `robo_actions.py` NPC/map actor) thành server Go (`server-go/`) để **chịu được nhiều CCU hơn và hiệu năng cao hơn**, nhắm tới **public server hàng nghìn CCU**.

Python hiện chạy 1 thread/kết nối, 1 thread `shared-battle` tick mọi phòng multiplayer mỗi 20ms (bị GIL giới hạn 1 core), cộng checkpoint `dump_arena` xuống SQLite.

### Non-goals
- Không hỗ trợ Flash (TCP 49119, policy :843).
- Không multi-node (không Redis/NATS, không tách battle node trong đợt port này).
- Không migrate dữ liệu người chơi từ SQLite (reset hoàn toàn khi lên Go).
- Không sửa luật game/balance trong lúc port (trừ ngoại lệ bảo mật ở D12).
- Không ra mắt từng phần: chỉ mở public khi port 100%.

## 2. Các quyết định

| # | Quyết định | ADR |
|---|---|---|
| D1 | Mục tiêu: CCU và hiệu năng cho public server | [0001](../../docs/adr/0001-port-server-to-go.md) |
| D2 | Parity phân tầng với Python Oracle (xem §4) | [0005](../../docs/adr/0005-tiered-parity-with-python-oracle.md) |
| D3 | PostgreSQL ngay từ đầu; reset dữ liệu người chơi; tài khoản mới dùng `starter_profile.json` | [0002](../../docs/adr/0002-postgres-and-player-data-reset.md) |
| D4 | Chuẩn hóa `worlds.state` (~33 key) thành bảng quan hệ; mỗi milestone thêm migration | 0002 |
| D5 | `pgx/v5` + `sqlc` + `goose`; tiền tệ BIGINT cập nhật nguyên tử + bảng `ledger`; test với Postgres thật (testcontainers). Không có lớp `Repository` trừu tượng để "đổi DB" | 0002 |
| D6 | Gamedata đọc thẳng `data/xmlpack/*.xml` (98 file) + static bundle `data/gamedata/` (71 `battle_map_*`, `map101_walls`, `cosmetic_shop_catalog`, `skin_effect_maps`, `garage_trailer`, `character_seed_v1`, `quanvu_hint_client`, `lobby_frames`, `http_bootstrap`, `starter_profile.json`) vào RAM bất biến lúc boot, kiểm sha256; Go không dính SQLite | [0006](../../docs/adr/0006-gamedata-from-xml.md) |
| D7 | Chỉ HTML5: HTTP + WebSocket (wss) nối thẳng vào session; payload vẫn là giao thức Sixcube | [0003](../../docs/adr/0003-html5-only-transport.md) |
| D8 | 1 process Go + Postgres riêng; ranh giới BattleManager qua interface/message để sau này tách | [0007](../../docs/adr/0007-single-process-topology.md) |
| D9 | Trận chỉ sống trên RAM; vào trận chỉ kiểm tra + khóa in-memory, trừ stamina/vé và cộng thưởng trong 1 transaction khi kết trận/rời trận (sập server = tự động hoàn, không cần bảng `reserved_runs`); reconnect 120s cho cả solo lẫn multiplayer | [0004](../../docs/adr/0004-in-memory-battles-commit-at-match-end.md) |
| D10 | Port trung thành: giữ luật/balance/bug đã biết; bug phát hiện ghi issue riêng, sửa sau khi pass diff test | 0005 |
| D11 | Chỉ ra mắt khi port 100% (91 tank playable + NPC/map actor, mọi mode, PvE ch1–9, World Boss, guild) | 0001 |
| D12 | Ngoại lệ bảo mật & frontend tối thiểu (`www/html5/` Register UI, in-memory session cache + push-invalidate, giới hạn `/api/bots/*` cho phòng tập/custom) | [0008](../../docs/adr/0008-security-exceptions-to-faithful-port.md) |
| D13 | Lộ trình M0–M7 (§6) | — |
| D14 | Nghiệm thu M7: 2000 CCU (~250 phòng 4v4 + lobby) trên 8 vCPU/16GB; p99 tick latency < 5ms; CPU < 70%; soak 24h không rò goroutine | — |

## 3. Kiến trúc Go

Hexagonal-lite: `transport` → `session` → `app` → `domain`; `domain` là Go thuần, không import `net/http`, `database/sql`, `pgx`.

```text
server-go/
├── go.mod, Makefile, sqlc.yaml
├── cmd/bangbang-server/main.go        # signal.NotifyContext + bootstrap.Run
├── migrations/                        # goose
├── internal/
│   ├── bootstrap/                     # composition root, graceful shutdown
│   ├── config/  clock/                # clock: Real + Fake (diff test)
│   ├── pycompat/                      # round half-even, floordiv, mod, decimal prec60, OrderedMap, int truncation
│   ├── protocol/                      # Sixcube framing, reader/writer, packet codecs
│   ├── gamedata/                      # XML + static bundle (data/gamedata/) loader -> Catalog bất biến
│   ├── store/postgres/                # code sinh bởi sqlc + tx helper
│   ├── transport/httpserver, wsbridge # static www/, /api/*, /capi*, /goodsshopquery.php, /health, /html5/ws
│   ├── session/                       # ClientSession (read/write goroutine, sendCh giới hạn theo BYTE 4MB, in-memory cache)
│   ├── app/{lobby,economy,social,rooms,worldboss,battle}
│   └── domain/{combatmath,geometry,arena,tanks,modes,bots}
└── testdata/golden/                   # trace/fixture xuất từ Python Oracle
```

Nguyên tắc:
- DI tường minh, không global mutable state, không `ContextVar` kiểu Python; `profileID` đi theo `SessionContext`/tham số.
- Mỗi `Arena` sở hữu toàn bộ state trận trên **1 goroutine**, input qua channel giới hạn, `defer recover()` để lỗi 1 phòng không sập process.
- Arena **không** gọi store. Khi kết trận Arena phát event kết quả; `app/battle` commit transaction.
- `sendCh` đếm byte tự quản (channel của Go chỉ giới hạn theo số phần tử). Client nghẽn bị ngắt/resync, không bao giờ block Arena goroutine.
- `SessionLease` tra **in-memory session cache** và nhận tín hiệu ngắt socket tức thì khi logout/reset mật khẩu (không poll Postgres 5s/socket).
- `log/slog`, `/health` tương thích `launcher.py`, `/debug/pprof` chỉ trên loopback khi bật cờ.

## 4. Parity contract (D2)

Python là **Oracle**. Mức khớp:

| Phần | Yêu cầu |
|---|---|
| `combat_math` và giá trị sát thương/HP/shield/cooldown | **Bit-exact**. `Decimal` context `prec=60`, `ROUND_HALF_UP`, có phép chia (`k / (k + a)`) → dùng thư viện decimal tương đương (ví dụ `cockroachdb/apd` tái sử dụng scratch context per-Arena), không dùng số nguyên 128-bit. |
| Vị trí / geometry / bot AI | Tương đương trong dung sai ±1px; không so luồng RNG. |
| So sánh | **Observable State** (HP, shield, vị trí, buff, cooldown, chuỗi sự kiện), không so hex packet. |

Luật bắt buộc cho code Go trong `domain/`:
1. `round()` của Python làm tròn half-to-even (252 chỗ dùng) → dùng `pycompat.Round`, không dùng `math.Round`.
2. `//` và `%` với số âm theo Python (floor) → `pycompat.FloorDiv`, `pycompat.Mod`. `int(float)` là cắt về 0.
3. `math.sin/cos/atan2/hypot/sqrt` (~150 lời gọi): Go không đảm bảo trùng libm tới ULP; chấp nhận sai số trong dung sai, nhưng mọi giá trị đi qua `round()` rồi vào combat_math phải có test biên.
4. Dict Python giữ thứ tự chèn → **cấm duyệt `map` của Go trong vòng lặp combat**; dùng slice có thứ tự hoặc `pycompat.OrderedMap`.
5. Mọi `time.time()`/`time.monotonic()` trong domain (ví dụ gói 1586 trong `battle_entry.py`) phải đi qua `clock.Clock`.
6. Tank dùng RNG thì nhận RNG qua tham số; diff test không so luồng RNG (kịch bản đặt kết quả RNG cố định hoặc dung sai).

## 5. Deadline convention (D9)

Python tự bắt mọi deadline khi pause nhờ dump/restore cả arena (`_rebase_clock` trong `multiplayer_battle.py`). Go không có dump/restore nên: **mọi deadline/hẹn giờ của tank, buff, map, mode phải nằm trong event heap hoặc một kiểu `Deadline` đăng ký với Arena**. Cấm lưu `time` thô trong struct tank. `Arena.ShiftAll(deltaMs)` dời toàn bộ; có test phản chiếu (reflection) quét struct tank để phát hiện field thời gian không đăng ký.

## 5b. Kiến trúc 91 Tank (`TankActor` + `TankBehavior` + Capabilities)

- **Composition thay vì map hook đơn giản:** Mỗi thực thể là `TankActor` (chứa state dùng chung: vị trí, vận tốc, HP, shield, buff, cooldown, event queue helpers) gắn với một `TankBehavior` (~25 hook thực tế audit từ 94 file `*_actions.py`: `OnSpawn`, `Cast`, `OnEvent`, `OnFlight`, `Update`, `HandleInput`, `Speed`, `Blocked`, `CooldownPacket`, `Interrupt`, `Snapshot`, `IsUntargetable`, `IsAreaTargetable`, `CCImmune`, `DamageImmune`, `RejectBuff`, `RemoveBuff`, `AttrBonus`, `DamageBonus`, `BlockHit`, `LimitHit`, `PreventLethalHit`, `CommitHP`, `OnDamage`, `OnControl`, `OnBulletHit`, `OnTargetDeath`, `OnDeath`).
- **`BaseBehavior` embeddable + state struct riêng:** Mỗi tank embed `BaseBehavior` và chỉ override các hook mình dùng; state riêng của tank đặt trong struct riêng (type-safe, tuân thủ §5 Deadline convention).
- **Capability interfaces cho cơ chế xuyên tank:** Chuẩn hóa `StasisProvider`, `WaterWallProvider`, `ProjectileAbsorber`, `BorrowedKitHost` (cho Kakashi `BorrowedKits`), và `StatLoan` (Groot) để `Arena` không hardcode `if tankID == ...`. Summon (`HuluTurret`, `PumpkinGhost`, `StrangeShadow`, `MayaChieftain`) là `*TankActor` thông thường trong `arena.Actors` với `TankBehavior` riêng.

## 6. Lộ trình

| Milestone | Nội dung | Ticket |
|---|---|---|
| M0 | Nền kiểm chứng: oracle harness, baseline Python, `pycompat` | [01](issues/01-m0-oracle-scenario-format.md) [02](issues/02-m0-python-combat-trace-runner.md) [03](issues/03-m0-protocol-golden-capture.md) [04](issues/04-m0-python-baseline-benchmark.md) [05](issues/05-m0-go-pycompat.md) |
| M1 | Nền Go: skeleton, gamedata, Postgres, auth, WS, lobby | [06](issues/06-m1-go-skeleton-config-bootstrap.md) [07](issues/07-m1-gamedata-xml-loader.md) [08](issues/08-m1-postgres-foundation.md) [09](issues/09-m1-auth-register-login-security.md) [10](issues/10-m1-ws-session-transport.md) [11](issues/11-m1-lobby-garage-settings-schema.md) |
| M2 | Lõi combat + 10 tank mẫu (epic) | [12](issues/12-m2-combat-core-10-tanks.md) |
| M3 | Phòng, matchmaking, ranked, reconnect, bot (epic) | [13](issues/13-m3-rooms-matchmaking-bots.md) |
| M4 | Kinh tế & xã hội & admin (epic) | [14](issues/14-m4-economy-social-admin.md) |
| M5 | Map mode, PvE ch1–9, World Boss (epic) | [15](issues/15-m5-map-modes-pve-worldboss.md) |
| M6 | 81 tank còn lại theo batch (epic) | [16](issues/16-m6-remaining-81-tanks.md) |
| M7 | Hardening & ngày mở cửa (epic) | [17](issues/17-m7-hardening-launch.md) |

Số tank playable (**91**) đếm từ `registry.py` (`93` file `*_actions.py` trừ `economy_actions.py` và `robo_actions.py` là NPC/map actor); danh sách chính thức sinh tự động từ `registry.py` ở ticket 12/16.

## 7. Rủi ro đã biết

- Repo **chưa có test nào** → M0 dựng harness từ đầu; đã hoàn thành toàn bộ M0 (`01`–`05` done).
- libm lệch 1 ULP giữa CPython và Go có thể đổi tọa độ sau `round()`.
- `Arena.ShiftAll` dễ sót deadline nếu tank lưu thời gian ngoài heap (xem §5).
- M0 (`01`–`05` done): chuẩn hoá Python Oracle scenario format (`01`), Python combat trace runner (`02`), protocol golden capture (`03`), Python baseline benchmark (`04`), và `go-pycompat` + `golangci-lint` CI gate (`05`).
- M1 (`06`–`11` done): hoàn thành toàn bộ nền Go (skeleton, gamedata XML/static loader, PostgreSQL `pgx/v5` + `sqlc` + `goose` + `testcontainers`, Argon2id auth + minimal Register UI, WS `/html5/ws` + Sixcube protocol + 4MB byte-bounded `ClientSession` + push-invalidate, và Lobby/Garage/Settings E2E).
- M2 (`12` — `12a`–`12d` done): hoàn thành toàn bộ lõi combat Go & 10 tank mẫu (`12a`: 91 tank registry generator, `combatmath` bit-exact, `geometry` 0-alloc spatial index/BattleMap, `arena.Deadline` + reflection guard; `12b`: `Arena` 1-goroutine loop + event heap + `defer recover()`, `TankActor`/`TankBehavior`/`BaseBehavior`/Capabilities, battle S-frame packets, `RoboBehavior`, `app/battle` solo match + idempotent Postgres `match_id` commit; `12c`: `PythonRandom` MT19937 + Batch 1 IronMan/Gundam/QuanVu/Panther/Assassin; `12d`: Batch 2 Pumpkin/ThuyTinh/Aquaman/Noel/Kakashi, **13/13 golden combat trace pass bit-exact**, reflection 10/10 + summon pass, và benchmark 250 arena 4v4 (2,000 actor) đạt `p50=79.273µs`, `p95=206.619µs`, **`p99=304.508µs` < 5ms**, `sumTickCPU=2.447s` trong `2.021s` wall).
- M3 (`13` — `13a`, `13b`, `13c`, `13d` done — **Epic 13 closed**):
  - `13a` done: `00004_ranked_and_bot_setup.sql` + `sqlc`, `domain/modes` PK rules/rational MVP/S1566-S1561-S1708 + reflection guard, `domain/ranked` 17 tier/UTC+7 14d/PRO V3/S85, `domain/bots` 91 AI tanks + ADR-0008 room isolation, `app/battle` `SettleSharedMatch` atomic multi-player Postgres tx + top-10 Thách Đấu leaderboard + pruning 20 trận, `httpserver` `POST /api/bots/get|save` cookie-authenticated.
  - `13b` done: Sixcube wire codecs (`S1700`/`S1701`/`S1704`/`S1705`/`S1707`/`S1709`/`S1711`/`S1721`/`S1727`/`S1728`/`C60006` `<H + JSON`), `app/rooms` state machine (`rooms-v1` strict decode & 64-entry SHA-256 idempotency, ADR-0008 bot roster scoping, `C215` prebattle selection giữ nguyên primary tank UUID, Ranked matchmaking FIFO/fallback 5s + bất biến PRO V3 theo ELO, loading barrier all-ready/timeout 20s), nối vào `lobby` & `bootstrap` với test E2E 2 tài khoản WS thật + Postgres thật pass `make check` (`0 issues`) & `go build ./cmd/bangbang-server`.
  - `13c` done: `Arena.Do`/`SetPaused` (`ShiftAll` zero-drift)/`ForceFinish`, `modes.BuildEntrySnapshot` (`S1586`/`S1550`/`S1551`/`S1558`/`S1572`/`S1561`), `app/battle` in-memory `profileActive` registry (1 trận/profile), `StartSharedMatch` dây nối `SettleSharedMatch`, `DisconnectPlayer`/`ReconnectPlayer`/`LeaveMatch`/`SweepDisconnects` (`120s` grace cho cả solo và multiplayer), nối vào `lobby` & `bootstrap` với test WS E2E `<120s` reconnect & `>120s` forfeit pass `make check` (`0 issues`) & `go build ./cmd/bangbang-server`.
  - `13d` done: Bot AI modular đầy đủ (`navigation.go`, `pro_navigation.go`, `hazards.go`, `obstacles.go`, `engagement.go`, `execution.go`, `teamwork.go`, `profiles.go`, `controller.go`) cho 20 profile & 91 tank (`legacy` + `elite_v1` PRO V3) tuân thủ `arena.Deadline` + gắn vào `app/battle`/`lobby`, cùng golden diff test (`testdata/golden/bots_pk_vectors.json` từ Python Oracle) và mô phỏng 4v4 `-race` pass `make check` (`0 issues`) & `go build ./cmd/bangbang-server`.
- M4 (`14` — `14a`–`14d` done — **Epic 14 closed**):
  - `14a` done: Migration `00005_economy_receipts.sql`, `sqlc` (`GetProfileForUpdate`, `shop_receipts`, `ledger`), `gamedata.NormalShopCatalog`, codecs `C153`/`C250`/`C60008`/`S1039`/`S1023`/`S85`/`S60009`, package `internal/app/economy` (`ApplyCurrencyDeltaTx`, Cosmetic Shop, Normal Shop `preview`/`apply`/`status` HMAC proof & 10%/90% boxes), nối `/capi/normalshopquery.php` + GATE handlers, cùng test concurrency & golden diff pass `make check` (`0 issues`).
  - `14b` done: Migration `00006_progression.sql` (`booster_profiles`, `crystal_profiles`, `military_rank_stamps`) + `sqlc`, codecs `S1045`/`S1056`/`S1103`/`S1104`/`S1106`/`S1151`/`S1153`/`S1160`/`S1454`/`S1455`/`S1456`/`S1457`/`S1459`/`S1524`, nâng cấp & cường hóa tank (`C203`/`C204`), skin (`C207`), vòng sáng (`C210`), trợ thủ (`C156`–`C159`, `C166`), tinh thể (`C423`–`C427`, `C430`, `C155`, `C560`), quân hàm (`MilitaryRank`) + nối vào `lobby`, kèm golden vectors (`progression_vectors.json`) & test concurrency/E2E pass `make check` (`0 issues`).
  - `14c`/`14d` done: Migration `00007_social_admin.sql` + `sqlc` (`queries/social_admin.sql`), codecs `internal/protocol/social.go`, guild/mail/admin services (`internal/app/economy/{guilds,mail,admin}.go`) & HTTP/WS endpoints (`internal/transport/httpserver/social_admin.go`), kèm `social_admin_vectors.json` & tests.
- M5 (`15` — `15a`–`15c` done — **Epic 15 closed**): Migration `00008_pve_worldboss.sql` + `sqlc` (`queries/pve_worldboss.sql`), map modes (Capture/Boss/Flag/Soccer/Escape), PvE Ch1–9, World Boss & settlement (`internal/domain/modes/{map_modes,pve,world_boss}.go`, `internal/app/battle/pve_worldboss.go`), kèm `m5_modes_pve_vectors.json` & tests.
- M6 (`16` — `16a`–`16c` done — **Epic 16 closed**): Port toàn bộ 81 playable tank còn lại (**91/91 tank** đăng ký trong `tanks/factory.go`, tuân thủ `arena.Deadline`), `all_91_tanks_test.go`, và golden diff `tanks_m6_vectors.json` từ Python Oracle.
- M7 (`17` done — **Epic 17 closed**): HTTP/WS rate-limiting & hardening (`internal/transport/httpserver/hardening.go`), soak/load tests (`internal/domain/tanks/soak_load_test.go`), Nginx reverse proxy (`deploy/nginx/bangbang.conf`), Postgres backup/restore (`deploy/backup/pg_backup_restore.sh`), và `deploy/LAUNCH_CHECKLIST.md`.
- Bỏ checkpoint = server sập thì trận hủy (chưa trừ DB nên tự động hoàn stamina/vé, không tính thua) — thay đổi hành vi có chủ đích.
