# Tank Parity Review v2 — Master Summary (3-Way: Python Oracle ↔ Go ↔ XML)

## 1. Executive Summary

- **Scope**: Complete 3-way logic parity audit and Go bugfix pass comparing **Python oracle (`server/`)**, **Go implementation (`server-go/`)**, and **XML templates/skill descriptions (`TankBaseTemplate_table.xml` + `SkillTemplate_table.xml` + `BuffTemplate_table.xml`)** across shared combat plumbing and all **91 playable tanks**.
- **Oracle Policy**: Python (`server/`) is treated as the absolute oracle and **was not modified**. Intentional Go behavior from commits `5746057b` and `a4a69f4e` (`PKSafeUntil=3000ms`, PK respawn buff `1`, skin born buff `10200629`, rune stealth `30105` preserved on attack/cast, `358902` preserved on damage) was explicitly preserved.
- **Phase 1 (Shared Tank Plumbing)**: **3/3 shared units** reviewed, fixed, and verified ([tank_actions.md](file:///opt/project/BangBang_Offline/.scratch/tank_parity_v2/shared/tank_actions.md), [borrowed_e.md](file:///opt/project/BangBang_Offline/.scratch/tank_parity_v2/shared/borrowed_e.md), [skin_effects.md](file:///opt/project/BangBang_Offline/.scratch/tank_parity_v2/shared/skin_effects.md)).
- **Phase 2 (91 Playable Tanks)**: **91/91 tanks verified** (`Verified: 91/91`), **507 Go parity findings** identified (**504 fixed** directly in per-tank Go files; the remaining 3 are architectural/shared-file items deferred to shared layer), **194 Known Python Bugs** documented faithfully (ADR-0005), **414 XML vs Python discrepancies** catalogued for user review, and **208 shared-layer issue notes** collected.
- **Phase 3 (Central Shared Fixes & Full Verification)**: Applied 5 surgical shared fixes across `arena.go`, `kit_helpers.go`, `borrowed_e_rules.go`, and `kakashi.go`; removed the obsolete `10000067_ZhaoYunActions` skip in `all_91_tanks_test.go`; updated stale assertions in `athena_parity_test.go` and `chopper_parity_test.go`; added regression coverage in `kakashi_parity_test.go`; and verified **100% pass** on `gofmt`, `go build ./...`, `go vet ./...`, `TestGoldenDiffAll81M6Tanks` (81/81 unskipped), and `go test -race -short -p 4 ./internal/...`.

---

## 2. Phase 1 — Shared Tank Plumbing Fixes (Verified)

| Unit | Python Oracle | Go Target Files | Key Fixes Applied | Report |
|---|---|---|---|---|
| `tank_actions` | `server/domain/battle/tank_actions.py`, `melee_common.py`, `battle_participants.py` | `arena/actor.go`, `tanks/factory.go`, `tanks/kit_helpers.go`, `arena/actor_parity_test.go` | Fixed `RemoveBuffByTemplate` dependent cleanup (`30101`/`323301`/`311201`/`30102`) when parent buff absent/expired; fixed `piercingStep` `waterStopped` flag before overwriting `wallFrac` so water walls emit `ExpiredBullets` vs `BlownBullets`; added `inStripEnemyTargets` wrapping `geometry.InStrip` for Phase 2 `zoro`/`kirito` | [tank_actions.md](file:///opt/project/BangBang_Offline/.scratch/tank_parity_v2/shared/tank_actions.md) |
| `borrowed_e` | `server/domain/battle/borrowed_e.py`, `borrowed_e_rules.py`, `kakashi_borrowing.py` | `tanks/kakashi.go`, `tanks/borrowed_e_rules.go`, `tanks/kakashi_parity_test.go` | Snapshotted `sess.pen` into `k.borrowPen` on borrowed cast; guarded `CD1` refund with `self.Alive`; removed StoneGod buff `384111` alongside shield block; added `s.used && s.generation == self.Generation`, reverse order in `AbsorbProjectile`, and `beginDonorRun`/`endDonorRun` wrapping in `WaterWallRects`/`AbsorbProjectile`/`HandleFlight` | [borrowed_e.md](file:///opt/project/BangBang_Offline/.scratch/tank_parity_v2/shared/borrowed_e.md) |
| `skin_effects` | `server/domain/battle/skin_effects.py` | `arena/skin_effects.go`, `arena/skin_effects_test.go` | Checked `actor.NPCTemplateID != 0` before `actor.TankID` when `fighters[actor.ID]` is absent for dynamically spawned summons | [skin_effects.md](file:///opt/project/BangBang_Offline/.scratch/tank_parity_v2/shared/skin_effects.md) |

---

## 3. Phase 3 — Central Shared Fixes & Verification Results

### 3.1 Central Shared Fixes Applied

1. **`server-go/internal/domain/tanks/kit_helpers.go` (`emitMoveScene`)**: Added `Direction: 8` to `arena.MoveEvent` matching Python `combat_protocol.move_event` (enabling `arena.ImmediatePositions` to convert `Kind=5, Speed=0` into `S1554 NotifyStopMove`). Updated stale `Direction != 0` check in `server-go/internal/domain/tanks/chopper_parity_test.go:187` to `!= 8`.
2. **`server-go/internal/domain/tanks/borrowed_e_rules.go` (`borrowedBasicActive`)**: Fixed `owned(tmpl)` to return `false` when `tmpl` is absent from `k.borrowBuffOwners` (`owner, ok := k.borrowBuffOwners[tmpl]; return ok && owner == sess.serial`), matching `kakashi_borrowing.py:69`.
3. **`server-go/internal/domain/arena/arena.go` + `server-go/internal/domain/tanks/kakashi.go` (`QueueWrapper` for delayed donor callbacks)**: Added `Arena.QueueWrapper` hook invoked inside `Arena.Queue`, and wrapped `fn()` inside `KakashiBehavior.runDonor` so delayed donor callbacks (`a.Queue(dueMS, ...)`, e.g., Zoro's 100ms `zoro_blink` applying `351204`) execute within `runDonor(..., refunding=true, ...)` and call `borrowFinished`, ensuring `borrowBuffOwners`, snapshotted pen/multiplier, summon tagging, and scaled CD refunds apply identically to Python `Executor._event` (`borrowed_e.py:218-240`).
4. **`server-go/internal/domain/tanks/kakashi.go` (`AddResource`)**: Implemented `arena.ResourceProvider` on `KakashiBehavior` (guarded by `self.InStasis(nowMS)`), enabling Athena borrowed-E Chakra refunds (`actor.go:2696`) and TimeGoddess Space `+100` energy restores.
5. **`server-go/internal/domain/tanks/all_91_tanks_test.go` + `athena_parity_test.go` + `kakashi_parity_test.go`**: Removed the obsolete `10000067` (`ZhaoYun`) `t.Skip` in `TestGoldenDiffAll81M6Tanks`; updated the stale borrowed-Athena-E cooldown assertion in `TestAthenaEInterruptCharmSealTargetDeathAndBorrowedE` to verify both active borrowed `359201` S1572 (`EndMS: 4008040`), preserved Kakashi CD `4010020`, and post-windup reversion to `330201`; and added `TestKakashiResourceProviderAndUnownedBorrowedBasicBuff`.

### 3.2 Final Verification Results (After Last Edit)

- `gofmt -l internal/domain/arena internal/domain/tanks`: empty (clean)
- `go build ./...`: exit code `0`
- `go vet ./...`: exit code `0`
- `go test -race ./internal/domain/tanks -run "TestAthenaEInterruptCharmSealTargetDeathAndBorrowedE|TestKakashiResourceProviderAndUnownedBorrowedBasicBuff|TestGoldenDiffAll81M6Tanks/10000067_ZhaoYunActions"`: PASS (`7.088s`)
- `go test -race ./internal/domain/tanks -run "TestChopper|TestKakashi|TestAthena"`: PASS (`26.818s`)
- `go test -race -short -p 4 ./internal/...`: PASS across all 26 tested packages (`app/battle` `55.988s`, `app/lobby` `149.792s`, `bootstrap` `6.927s`, `domain/arena` `181.968s`, `domain/bots` `145.423s`, `domain/modes` `42.776s`, `domain/tanks` `219.671s` — including all 81/81 vectors in `TestGoldenDiffAll81M6Tanks` with `ZhaoYun` unskipped; remaining unmodified packages verified in `task-485`).

### 3.3 Intentional User Divergences Preserved (`5746057b` / `a4a69f4e`)

- `actor.go`: Respawn `PKSafeUntil = nowMS + 3000` (Python `2000`), PK respawn buff `1` (`3000ms`), skin born buff `10200629` (`3000ms`), `ApplySkinStats`, `nBullet` fallback.
- `actor.go`: Rune stealth buff `30105` preserved on cast/basic attack until duration expiry (tested in `actor_parity_test.go:296`, `baymax_parity_test.go:187`).
- `actor.go` & `actor_parity_test.go:285-289`: Buff `358902` preserved on taking damage (tested in `actor_parity_test.go:285-289`; `athena_parity_test.go:718` updated accordingly).

### 3.4 Deferred Cross-Module / Architectural Follow-Ups (Reported in `shared_issues`)

These shared-engine or bot-AI items were intentionally NOT altered mid-flight to preserve cross-package stability and user divergences, and remain tracked for future targeted work:
- **Bot AI profiles (`server-go/internal/domain/bots/profiles_ai01_20.go`, `controller.go`)**: Multiple per-hero bot branch gaps vs Python `bot_ai*.py` (e.g., Angel AI12 Fallen-form branches, Athena AI02 `r_count` guard, Baymax AI02 link/form hooks, CaoCao AI17 `!HasBuff(366401)`, Zoro immediate bot `_reflect_reply`, Tsubasa retreat steer).
- **Arena Core (`server-go/internal/domain/arena/actor.go`, `arena.go`)**: `executeCast` cooldown/stealth packet ordering & `castEmitted` gating, `FlightStep` vs `HandleFlight` Aquaman/WaterWall/DamageContextID interaction, `Arena.TeamVisible` map 1/40 fog (`visible_from`) & map 40 600px vision cap, `Arena.CurrentSlot` default & per-event `DamageContextID`, `WaterMotionReclip` (`accept_water_reclip`) with `thuytinh.go` for `luffy`/`sniper`.
- **Shared Projectile Helper (`server-go/internal/domain/tanks/factory.go`)**: `piercingStep` checking `CheckAbsorbed` before enemy contact sorting and checking `WaterWallRects` when `ThroughWalls=true` (differs from `melee_common.piercing_step`).
- **TimeGoddess Space `+100` `ResourceProvider` siblings**: `pea.go`, `spider.go`, `optimus.go`, `zhuge.go`, `edwina.go`, `sasuke.go` do not yet implement `arena.ResourceProvider` (Note: `kakashi.go` was fixed in Phase 3).

---

## 4. Full 91-Tank Parity Matrix

| # | Tank | ID | Class | Status | Verified | Findings | Fixed | Py Bugs | XML Diffs | Shared Issues | Report |
|---|---|---|---|---|:---:|---:|---:|---:|---:|---:|---|
| 1 | `angel` | `10000061` | `AngelActions` | fixed | yes | 1 | 1 | 4 | 4 | 2 | [angel.md](file:///opt/project/BangBang_Offline/.scratch/tank_parity_v2/tanks/angel.md) |
| 2 | `apocalypse` | `10000072` | `ApocalypseActions` | fixed | yes | 2 | 1 | 2 | 5 | 2 | [apocalypse.md](file:///opt/project/BangBang_Offline/.scratch/tank_parity_v2/tanks/apocalypse.md) |
| 3 | `aquaman` | `10000110` | `AquamanActions` | fixed | yes | 1 | 1 | 3 | 5 | 1 | [aquaman.md](file:///opt/project/BangBang_Offline/.scratch/tank_parity_v2/tanks/aquaman.md) |
| 4 | `assassin` | `10000048` | `AssassinActions` | clean | yes | 0 | 0 | 2 | 5 | 1 | [assassin.md](file:///opt/project/BangBang_Offline/.scratch/tank_parity_v2/tanks/assassin.md) |
| 5 | `athena` | `10000085` | `AthenaActions` | fixed | yes | 3 | 3 | 4 | 4 | 5 | [athena.md](file:///opt/project/BangBang_Offline/.scratch/tank_parity_v2/tanks/athena.md) |
| 6 | `baymax` | `10000073` | `BaymaxActions` | fixed | yes | 1 | 1 | 2 | 4 | 2 | [baymax.md](file:///opt/project/BangBang_Offline/.scratch/tank_parity_v2/tanks/baymax.md) |
| 7 | `caocao` | `10000091` | `CaoCaoActions` | fixed | yes | 7 | 7 | 3 | 3 | 3 | [caocao.md](file:///opt/project/BangBang_Offline/.scratch/tank_parity_v2/tanks/caocao.md) |
| 8 | `captain` | `10000031` | `CaptainActions` | fixed | yes | 9 | 9 | 4 | 4 | 3 | [captain.md](file:///opt/project/BangBang_Offline/.scratch/tank_parity_v2/tanks/captain.md) |
| 9 | `chopper` | `10000029` | `ChopperActions` | fixed | yes | 2 | 2 | 0 | 3 | 2 | [chopper.md](file:///opt/project/BangBang_Offline/.scratch/tank_parity_v2/tanks/chopper.md) |
| 10 | `chudu` | `10000112` | `ChuDuActions` | fixed | yes | 8 | 8 | 3 | 5 | 3 | [chudu.md](file:///opt/project/BangBang_Offline/.scratch/tank_parity_v2/tanks/chudu.md) |
| 11 | `daredevil` | `10000115` | `DaredevilActions` | fixed | yes | 10 | 10 | 2 | 4 | 2 | [daredevil.md](file:///opt/project/BangBang_Offline/.scratch/tank_parity_v2/tanks/daredevil.md) |
| 12 | `darkknight` | `10000030` | `DarkKnightActions` | fixed | yes | 7 | 7 | 3 | 4 | 2 | [darkknight.md](file:///opt/project/BangBang_Offline/.scratch/tank_parity_v2/tanks/darkknight.md) |
| 13 | `deadpool` | `10000070` | `DeadpoolActions` | fixed | yes | 6 | 6 | 3 | 6 | 4 | [deadpool.md](file:///opt/project/BangBang_Offline/.scratch/tank_parity_v2/tanks/deadpool.md) |
| 14 | `diaochan` | `10000074` | `DiaoChanActions` | fixed | yes | 9 | 9 | 3 | 4 | 2 | [diaochan.md](file:///opt/project/BangBang_Offline/.scratch/tank_parity_v2/tanks/diaochan.md) |
| 15 | `doraemon` | `10000080` | `DoraemonActions` | fixed | yes | 8 | 8 | 2 | 5 | 2 | [doraemon.md](file:///opt/project/BangBang_Offline/.scratch/tank_parity_v2/tanks/doraemon.md) |
| 16 | `dracula` | `10000057` | `DraculaActions` | fixed | yes | 9 | 9 | 2 | 6 | 3 | [dracula.md](file:///opt/project/BangBang_Offline/.scratch/tank_parity_v2/tanks/dracula.md) |
| 17 | `edwina` | `10000066` | `EdwinaActions` | fixed | yes | 6 | 6 | 2 | 3 | 2 | [edwina.md](file:///opt/project/BangBang_Offline/.scratch/tank_parity_v2/tanks/edwina.md) |
| 18 | `elsa` | `10000106` | `ElsaActions` | fixed | yes | 5 | 5 | 4 | 6 | 4 | [elsa.md](file:///opt/project/BangBang_Offline/.scratch/tank_parity_v2/tanks/elsa.md) |
| 19 | `erlang` | `10000087` | `ErlangActions` | fixed | yes | 5 | 5 | 2 | 6 | 1 | [erlang.md](file:///opt/project/BangBang_Offline/.scratch/tank_parity_v2/tanks/erlang.md) |
| 20 | `falcon` | `10000104` | `FalconActions` | fixed | yes | 2 | 2 | 5 | 4 | 2 | [falcon.md](file:///opt/project/BangBang_Offline/.scratch/tank_parity_v2/tanks/falcon.md) |
| 21 | `firegod` | `10000105` | `FireGodActions` | clean | yes | 0 | 0 | 2 | 5 | 4 | [firegod.md](file:///opt/project/BangBang_Offline/.scratch/tank_parity_v2/tanks/firegod.md) |
| 22 | `fox` | `10000086` | `FoxActions` | fixed | yes | 7 | 7 | 3 | 5 | 3 | [fox.md](file:///opt/project/BangBang_Offline/.scratch/tank_parity_v2/tanks/fox.md) |
| 23 | `ghost` | `10000038` | `GhostActions` | fixed | yes | 5 | 5 | 3 | 5 | 3 | [ghost.md](file:///opt/project/BangBang_Offline/.scratch/tank_parity_v2/tanks/ghost.md) |
| 24 | `gilgamesh` | `10000088` | `GilgameshActions` | fixed | yes | 4 | 4 | 3 | 3 | 0 | [gilgamesh.md](file:///opt/project/BangBang_Offline/.scratch/tank_parity_v2/tanks/gilgamesh.md) |
| 25 | `giong` | `10000043` | `GiongActions` | fixed | yes | 4 | 4 | 0 | 5 | 2 | [giong.md](file:///opt/project/BangBang_Offline/.scratch/tank_parity_v2/tanks/giong.md) |
| 26 | `groot` | `10000002` | `GrootActions` | fixed | yes | 4 | 4 | 4 | 5 | 0 | [groot.md](file:///opt/project/BangBang_Offline/.scratch/tank_parity_v2/tanks/groot.md) |
| 27 | `gundam` | `10000019` | `GundamActions` | fixed | yes | 1 | 1 | 2 | 3 | 0 | [gundam.md](file:///opt/project/BangBang_Offline/.scratch/tank_parity_v2/tanks/gundam.md) |
| 28 | `hades` | `10000092` | `HadesActions` | fixed | yes | 5 | 5 | 4 | 5 | 3 | [hades.md](file:///opt/project/BangBang_Offline/.scratch/tank_parity_v2/tanks/hades.md) |
| 29 | `hikari` | `10000107` | `HikariActions` | fixed | yes | 4 | 4 | 2 | 6 | 0 | [hikari.md](file:///opt/project/BangBang_Offline/.scratch/tank_parity_v2/tanks/hikari.md) |
| 30 | `hulk` | `10000034` | `HulkActions` | fixed | yes | 4 | 4 | 0 | 3 | 1 | [hulk.md](file:///opt/project/BangBang_Offline/.scratch/tank_parity_v2/tanks/hulk.md) |
| 31 | `hulu` | `10000037` | `HuluActions` | fixed | yes | 10 | 10 | 0 | 4 | 4 | [hulu.md](file:///opt/project/BangBang_Offline/.scratch/tank_parity_v2/tanks/hulu.md) |
| 32 | `ichigo` | `10000064` | `IchigoActions` | fixed | yes | 6 | 6 | 0 | 3 | 1 | [ichigo.md](file:///opt/project/BangBang_Offline/.scratch/tank_parity_v2/tanks/ichigo.md) |
| 33 | `ironman` | `10000001` | `IronManActions` | fixed | yes | 1 | 1 | 0 | 4 | 0 | [ironman.md](file:///opt/project/BangBang_Offline/.scratch/tank_parity_v2/tanks/ironman.md) |
| 34 | `joker` | `10000071` | `JokerActions` | fixed | yes | 3 | 3 | 4 | 4 | 3 | [joker.md](file:///opt/project/BangBang_Offline/.scratch/tank_parity_v2/tanks/joker.md) |
| 35 | `kakashi` | `10000055` | `KakashiActions` | fixed | yes | 8 | 8 | 2 | 4 | 5 | [kakashi.md](file:///opt/project/BangBang_Offline/.scratch/tank_parity_v2/tanks/kakashi.md) |
| 36 | `kaneki` | `10000076` | `KanekiActions` | fixed | yes | 3 | 3 | 0 | 3 | 4 | [kaneki.md](file:///opt/project/BangBang_Offline/.scratch/tank_parity_v2/tanks/kaneki.md) |
| 37 | `kirito` | `10000096` | `KiritoActions` | fixed | yes | 3 | 3 | 2 | 5 | 3 | [kirito.md](file:///opt/project/BangBang_Offline/.scratch/tank_parity_v2/tanks/kirito.md) |
| 38 | `kurumi` | `10000095` | `KurumiActions` | fixed | yes | 8 | 8 | 3 | 6 | 4 | [kurumi.md](file:///opt/project/BangBang_Offline/.scratch/tank_parity_v2/tanks/kurumi.md) |
| 39 | `laclongquan` | `10000094` | `LacLongQuanActions` | fixed | yes | 8 | 8 | 2 | 7 | 4 | [laclongquan.md](file:///opt/project/BangBang_Offline/.scratch/tank_parity_v2/tanks/laclongquan.md) |
| 40 | `legolas` | `10000041` | `LegolasActions` | fixed | yes | 7 | 7 | 2 | 4 | 3 | [legolas.md](file:///opt/project/BangBang_Offline/.scratch/tank_parity_v2/tanks/legolas.md) |
| 41 | `lubu` | `10000075` | `LuBuActions` | fixed | yes | 7 | 7 | 0 | 4 | 1 | [lubu.md](file:///opt/project/BangBang_Offline/.scratch/tank_parity_v2/tanks/lubu.md) |
| 42 | `luffy` | `10000046` | `LuffyActions` | fixed | yes | 7 | 6 | 2 | 4 | 4 | [luffy.md](file:///opt/project/BangBang_Offline/.scratch/tank_parity_v2/tanks/luffy.md) |
| 43 | `magneto` | `10000097` | `MagnetoActions` | fixed | yes | 5 | 5 | 0 | 3 | 2 | [magneto.md](file:///opt/project/BangBang_Offline/.scratch/tank_parity_v2/tanks/magneto.md) |
| 44 | `medusa` | `10000058` | `MedusaActions` | fixed | yes | 5 | 5 | 3 | 3 | 4 | [medusa.md](file:///opt/project/BangBang_Offline/.scratch/tank_parity_v2/tanks/medusa.md) |
| 45 | `mermaid` | `10000065` | `MermaidActions` | fixed | yes | 3 | 3 | 0 | 4 | 2 | [mermaid.md](file:///opt/project/BangBang_Offline/.scratch/tank_parity_v2/tanks/mermaid.md) |
| 46 | `mikasa` | `10000078` | `MikasaActions` | fixed | yes | 6 | 6 | 2 | 5 | 4 | [mikasa.md](file:///opt/project/BangBang_Offline/.scratch/tank_parity_v2/tanks/mikasa.md) |
| 47 | `minion` | `10000060` | `MinionActions` | fixed | yes | 10 | 10 | 2 | 3 | 1 | [minion.md](file:///opt/project/BangBang_Offline/.scratch/tank_parity_v2/tanks/minion.md) |
| 48 | `mulan` | `10000099` | `MulanActions` | fixed | yes | 2 | 2 | 0 | 6 | 2 | [mulan.md](file:///opt/project/BangBang_Offline/.scratch/tank_parity_v2/tanks/mulan.md) |
| 49 | `naruto` | `10000044` | `NarutoActions` | fixed | yes | 11 | 11 | 2 | 3 | 0 | [naruto.md](file:///opt/project/BangBang_Offline/.scratch/tank_parity_v2/tanks/naruto.md) |
| 50 | `natsu` | `10000090` | `NatsuActions` | fixed | yes | 5 | 5 | 0 | 3 | 2 | [natsu.md](file:///opt/project/BangBang_Offline/.scratch/tank_parity_v2/tanks/natsu.md) |
| 51 | `nezha` | `10000082` | `NezhaActions` | fixed | yes | 7 | 7 | 3 | 5 | 3 | [nezha.md](file:///opt/project/BangBang_Offline/.scratch/tank_parity_v2/tanks/nezha.md) |
| 52 | `nightwing` | `10000114` | `NightWingActions` | fixed | yes | 10 | 10 | 0 | 6 | 3 | [nightwing.md](file:///opt/project/BangBang_Offline/.scratch/tank_parity_v2/tanks/nightwing.md) |
| 53 | `noel` | `10000054` | `NoelActions` | fixed | yes | 6 | 6 | 2 | 5 | 3 | [noel.md](file:///opt/project/BangBang_Offline/.scratch/tank_parity_v2/tanks/noel.md) |
| 54 | `optimus` | `10000062` | `OptimusActions` | fixed | yes | 6 | 6 | 2 | 5 | 2 | [optimus.md](file:///opt/project/BangBang_Offline/.scratch/tank_parity_v2/tanks/optimus.md) |
| 55 | `ox` | `10000103` | `OxActions` | fixed | yes | 6 | 6 | 0 | 5 | 2 | [ox.md](file:///opt/project/BangBang_Offline/.scratch/tank_parity_v2/tanks/ox.md) |
| 56 | `panda` | `10000003` | `PandaActions` | fixed | yes | 8 | 8 | 0 | 5 | 2 | [panda.md](file:///opt/project/BangBang_Offline/.scratch/tank_parity_v2/tanks/panda.md) |
| 57 | `panther` | `10000100` | `PantherActions` | fixed | yes | 5 | 5 | 2 | 6 | 1 | [panther.md](file:///opt/project/BangBang_Offline/.scratch/tank_parity_v2/tanks/panther.md) |
| 58 | `pea` | `10000033` | `PeaActions` | fixed | yes | 4 | 4 | 2 | 5 | 1 | [pea.md](file:///opt/project/BangBang_Offline/.scratch/tank_parity_v2/tanks/pea.md) |
| 59 | `pegasus` | `10000035` | `PegasusActions` | fixed | yes | 7 | 7 | 2 | 3 | 4 | [pegasus.md](file:///opt/project/BangBang_Offline/.scratch/tank_parity_v2/tanks/pegasus.md) |
| 60 | `phoenix` | `10000059` | `PhoenixActions` | fixed | yes | 6 | 6 | 5 | 7 | 1 | [phoenix.md](file:///opt/project/BangBang_Offline/.scratch/tank_parity_v2/tanks/phoenix.md) |
| 61 | `pikachu` | `10000047` | `PikachuActions` | fixed | yes | 7 | 7 | 3 | 5 | 4 | [pikachu.md](file:///opt/project/BangBang_Offline/.scratch/tank_parity_v2/tanks/pikachu.md) |
| 62 | `pumpkin` | `10000052` | `PumpkinActions` | fixed | yes | 8 | 8 | 2 | 5 | 3 | [pumpkin.md](file:///opt/project/BangBang_Offline/.scratch/tank_parity_v2/tanks/pumpkin.md) |
| 63 | `quanvu` | `10000056` | `QuanVuActions` | fixed | yes | 4 | 4 | 0 | 5 | 2 | [quanvu.md](file:///opt/project/BangBang_Offline/.scratch/tank_parity_v2/tanks/quanvu.md) |
| 64 | `saitama` | `10000102` | `SaitamaActions` | fixed | yes | 14 | 14 | 4 | 6 | 3 | [saitama.md](file:///opt/project/BangBang_Offline/.scratch/tank_parity_v2/tanks/saitama.md) |
| 65 | `sasuke` | `10000093` | `SasukeActions` | fixed | yes | 9 | 9 | 2 | 3 | 2 | [sasuke.md](file:///opt/project/BangBang_Offline/.scratch/tank_parity_v2/tanks/sasuke.md) |
| 66 | `scorpion` | `10000069` | `ScorpionActions` | fixed | yes | 4 | 4 | 2 | 4 | 2 | [scorpion.md](file:///opt/project/BangBang_Offline/.scratch/tank_parity_v2/tanks/scorpion.md) |
| 67 | `shadowblade` | `10000108` | `ShadowbladeActions` | fixed | yes | 7 | 7 | 2 | 5 | 1 | [shadowblade.md](file:///opt/project/BangBang_Offline/.scratch/tank_parity_v2/tanks/shadowblade.md) |
| 68 | `simayi` | `10000098` | `SimayiActions` | fixed | yes | 7 | 7 | 4 | 5 | 4 | [simayi.md](file:///opt/project/BangBang_Offline/.scratch/tank_parity_v2/tanks/simayi.md) |
| 69 | `sniper` | `10000101` | `SniperActions` | fixed | yes | 6 | 5 | 3 | 5 | 2 | [sniper.md](file:///opt/project/BangBang_Offline/.scratch/tank_parity_v2/tanks/sniper.md) |
| 70 | `songoku` | `10000042` | `SongokuActions` | fixed | yes | 5 | 5 | 1 | 5 | 2 | [songoku.md](file:///opt/project/BangBang_Offline/.scratch/tank_parity_v2/tanks/songoku.md) |
| 71 | `sontinh` | `10000051` | `SonTinhActions` | fixed | yes | 8 | 8 | 3 | 5 | 3 | [sontinh.md](file:///opt/project/BangBang_Offline/.scratch/tank_parity_v2/tanks/sontinh.md) |
| 72 | `spider` | `10000008` | `SpiderActions` | fixed | yes | 5 | 5 | 3 | 6 | 0 | [spider.md](file:///opt/project/BangBang_Offline/.scratch/tank_parity_v2/tanks/spider.md) |
| 73 | `sponge` | `10000045` | `SpongeActions` | fixed | yes | 4 | 4 | 2 | 3 | 4 | [sponge.md](file:///opt/project/BangBang_Offline/.scratch/tank_parity_v2/tanks/sponge.md) |
| 74 | `starlord` | `10000089` | `StarLordActions` | fixed | yes | 5 | 5 | 0 | 6 | 4 | [starlord.md](file:///opt/project/BangBang_Offline/.scratch/tank_parity_v2/tanks/starlord.md) |
| 75 | `stonegod` | `10000109` | `StoneGodActions` | fixed | yes | 8 | 8 | 4 | 6 | 2 | [stonegod.md](file:///opt/project/BangBang_Offline/.scratch/tank_parity_v2/tanks/stonegod.md) |
| 76 | `strange` | `10000083` | `StrangeActions` | fixed | yes | 5 | 5 | 2 | 5 | 0 | [strange.md](file:///opt/project/BangBang_Offline/.scratch/tank_parity_v2/tanks/strange.md) |
| 77 | `superman` | `10000053` | `SupermanActions` | fixed | yes | 5 | 5 | 3 | 5 | 3 | [superman.md](file:///opt/project/BangBang_Offline/.scratch/tank_parity_v2/tanks/superman.md) |
| 78 | `swordgod` | `10000081` | `SwordGodActions` | fixed | yes | 8 | 8 | 3 | 4 | 3 | [swordgod.md](file:///opt/project/BangBang_Offline/.scratch/tank_parity_v2/tanks/swordgod.md) |
| 79 | `teddy` | `10000032` | `TeddyActions` | fixed | yes | 5 | 5 | 2 | 4 | 2 | [teddy.md](file:///opt/project/BangBang_Offline/.scratch/tank_parity_v2/tanks/teddy.md) |
| 80 | `thachsanh` | `10000063` | `ThachSanhActions` | fixed | yes | 7 | 7 | 2 | 4 | 0 | [thachsanh.md](file:///opt/project/BangBang_Offline/.scratch/tank_parity_v2/tanks/thachsanh.md) |
| 81 | `thor` | `10000039` | `ThorActions` | fixed | yes | 4 | 4 | 2 | 4 | 0 | [thor.md](file:///opt/project/BangBang_Offline/.scratch/tank_parity_v2/tanks/thor.md) |
| 82 | `thuytinh` | `10000079` | `ThuyTinhActions` | fixed | yes | 5 | 5 | 2 | 4 | 3 | [thuytinh.md](file:///opt/project/BangBang_Offline/.scratch/tank_parity_v2/tanks/thuytinh.md) |
| 83 | `timegoddess` | `10000113` | `TimeGoddessActions` | fixed | yes | 7 | 7 | 2 | 4 | 4 | [timegoddess.md](file:///opt/project/BangBang_Offline/.scratch/tank_parity_v2/tanks/timegoddess.md) |
| 84 | `timehunter` | `10000050` | `TimeHunterActions` | fixed | yes | 3 | 3 | 0 | 5 | 1 | [timehunter.md](file:///opt/project/BangBang_Offline/.scratch/tank_parity_v2/tanks/timehunter.md) |
| 85 | `transformer` | `10000049` | `TransformerActions` | clean | yes | 0 | 0 | 3 | 4 | 0 | [transformer.md](file:///opt/project/BangBang_Offline/.scratch/tank_parity_v2/tanks/transformer.md) |
| 86 | `tsubasa` | `10000111` | `TsubasaActions` | fixed | yes | 11 | 11 | 2 | 6 | 5 | [tsubasa.md](file:///opt/project/BangBang_Offline/.scratch/tank_parity_v2/tanks/tsubasa.md) |
| 87 | `wolf` | `10000040` | `WolfActions` | fixed | yes | 4 | 4 | 4 | 4 | 1 | [wolf.md](file:///opt/project/BangBang_Offline/.scratch/tank_parity_v2/tanks/wolf.md) |
| 88 | `wukong` | `10000036` | `WukongActions` | clean | yes | 0 | 0 | 2 | 6 | 2 | [wukong.md](file:///opt/project/BangBang_Offline/.scratch/tank_parity_v2/tanks/wukong.md) |
| 89 | `zhaoyun` | `10000067` | `ZhaoYunActions` | fixed | yes | 6 | 6 | 4 | 4 | 1 | [zhaoyun.md](file:///opt/project/BangBang_Offline/.scratch/tank_parity_v2/tanks/zhaoyun.md) |
| 90 | `zhuge` | `10000084` | `ZhugeActions` | fixed | yes | 10 | 10 | 2 | 4 | 3 | [zhuge.md](file:///opt/project/BangBang_Offline/.scratch/tank_parity_v2/tanks/zhuge.md) |
| 91 | `zoro` | `10000077` | `ZoroActions` | fixed | yes | 4 | 4 | 2 | 4 | 3 | [zoro.md](file:///opt/project/BangBang_Offline/.scratch/tank_parity_v2/tanks/zoro.md) |

---

## 5. Selected Highlights for User Review

### 5.1 Notable XML Skill Description vs Python Discrepancies (Go Kept Matching Python)

Every per-tank `.md` report contains the complete list under `Skill Description vs Python Discrepancies`. Highlights include:
- **`angel`**: Skill 336701 szDesc states 457% physical damage while Skill 336301 szDesc states 455%; Python uses D('4.55') (455%).
- **`caocao`**: 366701 SkillTemplate szDesc states 120% physical damage (referenced by Buff 366404 fEffectValA=366701), whereas 366401 szDesc and Python caocao_actions.py:234 deal 50% (power * D('.5')).
- **`captain`**: E (323201) XML says -15% CD per damaged target on return, whereas Python captain_actions.py:1,184 uses user-approved flat -1200ms on e_next_charge on any non-blocked return contact
- **`chopper`**: SkillTemplate [304101] szDesc states 20% MaxHP shield, whereas SkillTemplate [304401], BuffTemplate [304111] (fFixParam=0.25), and Python chopper_actions.py:35 use 25% MaxHP. Go matches Python (0.25 * MaxHP).
- **`chudu`**: [388100] basic attack: SkillTemplate XML has nProperty=1 (physical) and szDesc says basic attribute damage; Python uses iEgAtk and school='energy'.
- **`daredevil`**: Passive Radar Sense (391401): XML says '减少其所有技能冷却5%' without ICD; Python enforces a 250ms ICD (passive_ready_at) and _refund only reduces active charge recharge timers (e_next_charge, space_next_charge, r_next_charge) by round(base_charge_duration * 0.05) (400ms/400ms/300ms), not between-cast gap cooldowns or slot 0 fire interval.
- **`darkknight`**: [305101]/[305401]/[305411] vs BuffTemplate 305110..305112: XML describes 10%/20%/30% healing & shield reduction or 30% at 3 stacks; Python excludes 305110..305112 from attr_bonus, applies visual buff 305112 from stack 1, enforces a flat non-stacking 30% healing reduction in restore_hp, does not reduce shields, and triggers _poison on basic, Space, and R darts.
- **`deadpool`**: Skill 344101 Vietnamese szDesc says +15% physical attack and -15% damage taken permanently per rebirth (max 3), whereas Buff 344111 szBuffDesc and XML 344112/344113 list 10% per stack plus -10% respawn delay (lost on respawn). Python implements +15% attack (0.10 XML + 0.05 AttrBonus) and -15% damage taken (tank_actions.damage 344113), ignores respawn-delay reduction, and clears 344111..344113 on death.
- **`diaochan`**: Passive 348101: SkillTemplate 348101 szDesc says 1s root and szDesc2 describes periodic auto-firing flowers (max 3), while SkillTemplate 348401 szDesc, BuffTemplate 348123 (iPersistTime=500), and Python use a 0.5s root with no periodic passive flowers
- **`dracula`**: 332211 XML says 10 ghosts dealing 129% energy damage, whereas Python dracula_actions.py fires up to 6 homing projectiles (500ms interval over 3s) dealing 66% physical damage (matching 332201 XML description).
- **`edwina`**: Passive energy restore: SkillTemplate[341401] szDesc, EffectTemplate[341141], and BuffTemplate[341112] state 10 energy on basic hit and 10 energy/s out of combat, whereas SkillTemplate[341101] szDesc and Python edwina_actions.py:82,105 restore 5 energy on basic hit and 5 energy/s out of combat.
- **`elsa`**: [381101] vs [381401] passive freeze & amp: [381101] XML states 1s freeze and +15% incoming damage, while [381401] XML states 0.5s freeze and +10% incoming damage; Python implements 0.5s (381131/381132 duration 500ms) and +10% (D('.1')).
- **`erlang`**: 361401/361101/361403-361405: 361401 szDesc & BuffTemplate 361403-361405 say 3s (iPersistTime=3000) with 100% bonus dmg and 6% MaxHP heal, while 361101 szDesc says 5s with 45% bonus dmg and 1.5% MaxHP heal; Python uses 5000ms, 45% bonus dmg, 1.5% MaxHP heal, and 10% E CDR.
- **`firegod`**: [380401] SkillTemplate XML specifies 75% melee lifesteal halved (50% effect) on non-tank units and BuffTemplate 380402/380403/380404 XML descriptions say 50%, whereas Python firegod_actions.py:401 applies flat D('.75') unconditionally.
- **`gilgamesh`**: Passive [362101] vs [362401] vs Python: [362101] says 7 hits -> 50% slow 2s + 3s lockout + 3s active buffs; [362401] says 5 hits -> 15% missing-HP true damage (EffectTemplate 362109) + 100% decaying slow 1.5s (BuffTemplate 362107) + 3s lockout (BuffTemplate 362108) + 4s active buffs; Python implements 7 hits -> constant 50% slow for 2s (tank_actions.py:486-491), no true damage, no 3s lockout, and 4s R active buffs (BuffTemplate 362401/362402/362403 iPersistTime=4000, though 362402 szBuffDesc says 3s).
- **`kakashi`**: [330141] szDesc contains stale Kirito Four-Fang text (physical damage + 1s root + lifesteal/pen); Python 330141 is empowered basic Raijin-jutsu dealing 100% iEgAtk true damage (basic=True) + 0.25s stun (330145).
- **`naruto`**: SkillTemplate[318101].szDesc states basic attacks deal extra 5% max MP damage and kill/assist heals 15% max HP + grants +125% AS / +35% MS / +25% physical attack for 10s, whereas SkillTemplate[318401].szDesc, BuffTemplate[318111..318117], and Python naruto_actions.py implement +10 chakra/3s, 5 MP steal + 5% skill CDR on basic hit, and +50 chakra + 5s Nine-Tails (+100% AS, +100% MS, +50% basic dmg & lifesteal, -25% CC duration) on kill/assist.
- **`thachsanh`**: SkillTemplate 338101 (R): XML szDesc omits the 0.5s all-damage immunity buff (338103) applied on roll and only states usability while stunned, whereas Python applies 338103 and cleanses all negative CC/slow buffs (effect in 30,35,36,66 or slow 201).
- **`timegoddess`**: Skill [389101] szDesc states +25% basic range, explosion scaling closer to center, and 1.5s reload, whereas Python implements [389401] passive + Buff 389121 (+50% range=720, distance-from-caster 50%-100% damage, flat 100% iEgAtk ally heal, 1.0s reload).
- **`wukong`**: SkillTemplate_table.xml [310301] / EffectTemplate_table.xml [310311]: XML specifies 50% reduced damage vs buildings (nBuildingAmend=50), but Python wukong_actions.py:129 deals full 4.87 * power to all targets.
- **`zhaoyun`**: [342101]/[342401] vs BuffTemplate 342102/342103: XML describes +10% armor, energy shield, and lifesteal per stack (342102 fEffectValA=0.1/iStackAdd=0.1, 342103 nTypeParam=29 fEffectValA=0.05/iStackAdd=0.05); Python adds +0.05*stacks in attr_bonus (total +15%/stack iArmor/iEgArmor) and +0.15*stacks in damage() (25% basic / 50% skill + 15%/stack), ignoring 342103 nTypeParam=29 in crystal_combat.vamp.
- **`zoro`**: Passive heal %: SkillTemplate 351101 szDesc states 25% AP heal (#PH_25%_IC#), whereas 351401 szDesc passive section states 50% (#PH_50%_IC#); Python zoro_actions.py:93 uses 25% (D('.25'))

### 5.2 Notable Known Python Bugs Faithful in Go (ADR-0005)

- **`apocalypse`**: apocalypse_actions.py:182,269 captures cast['power'] at cast() time rather than after the 100ms windup (apoc_cast) or at +100/+200ms (apoc_burst); ported faithfully to Go.
- **`aquaman`**: _release (aquaman_actions.py:102-111) does not break out of its target loop when arena.pk['finished'] becomes true, unlike aqua_whirl and slot 10.
- **`assassin`**: _flight (assassin_actions.py:286-294) does not check target.is_untargetable() unlike TankActions._flight (ported faithfully in assassin.go:462-469).
- **`athena`**: AthenaActions._resource checks getattr(self, 'noel_box', None) instead of self.in_stasis(), so Dr. Strange 357402 exile stasis does not suppress Athena MP regen or shield MP refund.
- **`caocao`**: CaoCaoActions.on_damage subtracts 0.3 * max_hp from passive_damage on trigger (self.passive_damage -= self.max_hp * D('.3')), carrying over excess burst damage across the 15s cooldown window instead of resetting to 0.
- **`captain`**: captain_actions.py:183-186 emits S1572 _cooldown(1) twice when returning E hit reduces e_next_charge <= now and update(now) refills a charge
- **`chudu`**: chudu_actions.py:_burn overrides XML iPersistTime=3000 on 388111..388113 and 388115..388119 to 2000ms, deals missing-HP energy DoT at T+1000 and T+2000 (now <= end), and hits all enemies (ported faithfully).
- **`darkknight`**: _poison/Cast slot 2 snapshots 0.25 armor pen from 305201 onto dot['pen'] and cast['pen'] for the entire 3s/5s DoT duration even after stealth breaks; AttrBonus applies impactPen regardless of school
- **`deadpool`**: Real death (without 344101) wipes all active_buffs including 344111/344112/344113 in TankActions.commit_hp, matching Chinese 344111 desc rather than permanent-across-death interpretation of Vietnamese 344101 desc (ADR-0005).
- **`dracula`**: DraculaActions.cast sets initial slot 10 (R) cooldown using 5000ms (now + skill_cooldown(5000, 10)) before resetting to 6000ms in _end_link, even though XML 332401 says cooldown starts after completion; ported faithfully to Go.
- **`edwina`**: edwina_actions.py:177-190 Space edwina_field ticks continue dealing 0.82*power damage and applying 341311/341312 even if Edwina died and respawned (self.generation only gates self-buff 341313 and self-heal/MP); preserved in Go.
- **`erlang`**: ErlangActions.interrupt (erlang_actions.py:52) unconditionally overwrites cooldowns[2] = now + 500 when interrupted during Space phase 1/2 windup, shortening the 15s base cooldown started in phase 1 (ported faithfully in Go).
- **`firegod`**: Duplicate slot-0 1572 cooldown packet on R melee swings (firegod_actions.py:405,413,435): remove_buff(380402+stage) emits _basic_slot(), cast emits _basic_slot() again, and cast returns + [self._cooldown(0)] (ported faithfully in Go).
- **`fox`**: fox_actions.py:157-163 (_blink_hit) omits is_untargetable()/is_area_targetable() check, hitting untargetable enemies within 168px; ported faithfully in Go.
- **`ghost`**: ghost_actions.py:222-226 (_flight): E hook (312201) contact loop does not filter target.is_untargetable() or target.in_stasis() and does not collide with static walls (Go ports faithfully).
- **`gilgamesh`**: gilgamesh_actions.py:112 passes stacks=1 to _buff(362203) instead of stacking up to iStackCount=5 (-30% to -54%), keeping E slow constant at -30% (ported faithfully in Go)
- **`naruto`**: NarutoActions._event('naruto_dash') (naruto_actions.py:318-327) does not re-check self.alive after the AoE damage loop before setting the retreat motion.
- **`thachsanh`**: Kill reward (_reward) in server/domain/actions/thachsanh_actions.py:97 checks only `was_alive and not target.alive`, so killing turrets, bases, map objects, or summons also grants 338421 crit stacks, extends Space, and resets R.
- **`thor`**: thor_actions.py:179,196,114,129: Space hammer (313301), thunder_field (313302), and R thunder_strike (313402) filter targets by alive and camp without checking is_untargetable()/is_area_targetable(), hitting stealthed (358902) enemies (ported faithfully in Go).
- **`thuytinh`**: thuytinh_actions.py:339 stores freeze_consumed_version on target rather than per-caster (ported as t.freezeConsumed[target.ID]; identical in standard 1-per-team matches).
- **`timegoddess`**: TimeGoddessActions.cast passes through_walls=True for slot 1 (389201 E sleep projectile) as well as slot 0 (389100 basic), even though XML only describes piercing obstacles on basic attacks (389401 passive).
- **`tsubasa`**: server/domain/actions/tsubasa_actions.py:137-144: handle() unconditionally intercepts message==510 (C510) for _reflect_reply and never falls through to super().handle(510), so unsolicited C510 cannot fire basic attacks (ADR-0005).
- **`wolf`**: wolf_actions.py:127-143: Space (space=True) sets passive_ready_at=now+250 and grants 314112 speed buff even on 0 HP loss / damage-immune target (ported faithfully to Go).
- **`wukong`**: wukong_actions.py:104: Empowered sweep (310121) sets raw = power * D(2) while still passing basic=True without critical_handled=True, so crit-rate crystals (attr 27) can roll a second critical multiplier on top of the baked 2x sweep (preserved in wukong.go:248-256).
- **`zhaoyun`**: OnDamage clamps e_next_charge/r_next_charge to max(now, field - 500*count) without overflowing leftover CDR into a second charge; update(now) grants at most 1 charge with full skill_cooldown(8000) for the next charge.
- **`zhuge`**: zhuge_actions.py:37 (_resource) checks only getattr(self, 'noel_box', None) rather than self.in_stasis(), so buff 357402 stasis does not suppress MP regen/kill MP (ADR-0005 faithful port via AddMP).
- **`zoro`**: zoro_actions.py:103-112 computes missing = target.max_hp - target.hp BEFORE applying 3.22*AP physical damage, scaling the 5% missing-HP true damage off pre-hit missing HP (ported faithfully in zoro.go:170)
