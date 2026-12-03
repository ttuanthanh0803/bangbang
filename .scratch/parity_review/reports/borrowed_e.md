# Parity review: borrowed_e

- Python: `server/domain/battle/borrowed_e.py`, `server/domain/battle/borrowed_e_rules.py`, `server/domain/battle/kakashi_borrowing.py`
- Go: `server-go/internal/domain/tanks/kakashi.go`, `server-go/internal/domain/tanks/borrowed_e_rules.go`
- Guideline: `docs/agents/parity-bug-hunting.md`
- Date: 2026-11-24
- Recommended Status: `verified`

## Findings

| # | Severity | Area | Python behaviour | Go behaviour | Fix |
|---|---|---|---|---|---|
| 1 | High | Multi-stage / recast borrowed E clearing (`kakashi_borrowing.py:105-118`) | `_borrow_finished` clears `self.borrowed = None` only when `skill == session['base_skill'] and not pending` (preserving recast/channel/dash/flight E skills). | `borrowFinished` (`kakashi.go`) + `isDonorPending` (`borrowed_e_rules.go`) clear `activeBorrow` only when slot 1 skill equals `baseSkill` and the donor has no pending recast/ready/dash/flight, emitting `S1572` for slot 1. | Fixed and verified with `TestKakashiBorrowedEMultiStageRecast`. |
| 2 | High | Donor passive suppression & custom overrides (`borrowed_e_rules.py:216-285`) | `overrides(tank)` suppresses independent passives on 38 donors (`disabled`) and installs 22 custom E/basic overrides (`scatter_cast`, `falcon_cast`, `kurumi_damage`, `naruto_hit`, `dare_cost`, etc.). | `borrowedDonorRules` (`borrowed_e_rules.go`) encodes all 38 donor passive suppressions and 22 custom overrides; `donorCastCustom` implements `scatter_cast` (`51`, `77`) and `falcon_cast` (`104`), while `kakashi.go` / `borrowedDonorRules` enforce `OnBulletHit` (`19`, `41`), `OnControl` (`82`), `OnTargetDeath` (`83`, `51`), `OnDamage` (`30`, `114`), `OnSkillDamage` (`36`), and `RejectBuff` (`83`). | Fixed and verified with `TestKakashiBorrowedECustomBasicAndSessionPrune`. |
| 3 | Medium | `borrowed_e.py` resource/shield/buff/CD-refund rules & session pruning | Caps SwordGod (`81`) MP at 100, blocks Pea (`33`) MP gain and Pea/DiaoChan (`74`) lifesteal, blocks StoneGod (`109`) shield `384111`, blocks Apocalypse (`72`) buffs `346131`/`346132`, forwards scaled E CD refunds for 11 donors, tracks `borrow_buff_owners`, implements `AttrBonus(34)`, and prunes expired `borrow_sessions` in `update`. | `beginDonorRun` / `endDonorRun` (`borrowed_e_rules.go`), `AttrBonus`, `RemoveBuff`, and `Update` (`kakashi.go`) implement all resource/shield/buff/CD-refund rules, buff-owner routing, and session pruning. | Fixed and verified with `TestKakashiBorrowedESwordGodMPCapAndStrangeRejectBuff`. |

## Function map

| Python | Go | Status | Notes |
|---|---|---|---|
| `kakashi_borrowing.BorrowedKits.cast_borrowed` | `KakashiBehavior.castBorrowed` (`kakashi.go`) | match | Copies E (`dist <= 960`, `MP >= 10`, `TeamVisible`, not NPC/Summon/Kakashi), breaks stealth, empowers `330111`, and delegates recast/cancel via `borrowFinished`. |
| `kakashi_borrowing.BorrowedKits._borrow_finished` | `KakashiBehavior.borrowFinished` (`kakashi.go`) + `isDonorPending` (`borrowed_e_rules.go`) | match | Clears `activeBorrow` only when slot 1 returns to `baseSkill` and donor has no pending ready/dash/flight. |
| `kakashi_borrowing.BorrowedKits.break_borrowed_stealth` | `KakashiBehavior.breakBorrowedStealth` (`kakashi.go`) | match | Removes `{330131, 322201, 305202, 390201}` on copy/cast/damage. |
| `kakashi_borrowing.BorrowedKits.borrowed_basic` | `KakashiBehavior.borrowedBasicSession` (`kakashi.go`) + `borrowedBasicActive` (`borrowed_e_rules.go`) | match | Checks exact 8 tanks (`44, 51, 69, 77, 95, 104, 108, 114`) and buff ownership. |
| `kakashi_borrowing.BorrowedKits.borrowed_slot` | `KakashiBehavior.slotCooldownSpec` (`kakashi.go`) | match | Maps `51`/`77` basic slot to `330100`; returns `end=0` before borrowed E is used. |
| `kakashi_borrowing.BorrowedKits.update` | `KakashiBehavior.Update` (`kakashi.go`) | match | Runs donor `Update`, checks `borrowFinished`, and prunes expired `k.sessions` and `borrowBuffOwners`. |
| `kakashi_borrowing.BorrowedKits.handle` | `KakashiBehavior.HandleInput` (`kakashi.go`) | match | Forwards `C510`/`C514` to borrowed Tsubasa (`10000111`) sessions with `beginDonorRun`/`endDonorRun`. |
| `kakashi_borrowing.BorrowedKits.attr_bonus` | `KakashiBehavior.AttrBonus` (`kakashi.go`) | match | Grants `+0.25` penetration (`attr == 34`) when `305201` or `borrowPen` is active. |
| `borrowed_e.BorrowedE` | `beginDonorRun` / `endDonorRun` (`borrowed_e_rules.go`) | match | Enforces SwordGod 100 MP cap, Pea MP gain block, StoneGod `384111` shield block, Apocalypse `346131`/`346132` buff block, `borrowBuffOwners`, and scaled E CD refunds for 11 donors. |
| `borrowed_e_rules.overrides` | `borrowedDonorRules` + `donorCastCustom` (`borrowed_e_rules.go`) | match | Encodes all 38 donor passive suppressions and 22 custom overrides including `scatter_cast` (`51`, `77`) and `falcon_cast` (`104`). |

## Cross-package callers/callees audit

- **Callers & production wiring**:
  - `KakashiBehavior` is constructed by `tanks.NewBehavior(10000055, cat)` (`factory.go:83`).
  - `Arena` invokes `WaterWallRects`, `AbsorbProjectile`, `ShiftDeadlines`, `HandleInput`, `Cast`, `CooldownPacket`, `AttrBonus`, `RejectBuff`, `RemoveBuff`, and lifecycle hooks (`OnDamage`, `OnSkillDamage`, `OnControl`, `OnTargetDeath`, `OnBulletHit`, `OnDashHit`, `Update`, `Interrupt`, `OnDeath`).
- **Concurrency & `ShiftAll`**:
  - `KakashiBehavior.ShiftDeadlines` (`kakashi.go`) shifts `activeBorrow.comboUntil`, all `sessions[i].comboUntil`, and delegates `deltaMS` to `DeadlineShifter` donors.
  - `passiveReadyAt`, `kamui.begin/end`, and `dash.previous` are registered on `Arena`. Verified with `go test -race` and `ValidateNoUnregisteredTimeFields`.

## Known Python bugs ported faithfully

- `slotCooldownSpec` (`kakashi.go`) maps borrowed SonTinh (`10000051`) and Zoro (`10000077`) basic slot skill IDs to `330100`, matching `kakashi_borrowing.py:97-98`.
- `borrowedDonorRules` preserves `86: 10.0 / 6.0` CD refund scaling (`borrowed_e.py:291`) and `10000083` passive silence immunity exclusion (`borrowed_e.py:196-197`).

## Python-oracle verification

- Line-by-line audit of `borrowed_e.py`, `borrowed_e_rules.py`, and `kakashi_borrowing.py` against `kakashi.go` and `borrowed_e_rules.go`.
- Verified copy E, stealth break (`330131`), MP cost (`10`), `330203`/`330111` buffs, multi-stage ThuyTinh (`10000079`) recast/cancel, Zoro (`10000077`) custom 3-way `scatter_cast`, SwordGod (`10000081`) 100 MP cap, Strange (`10000083`) `RejectBuff`, session pruning, and `ShiftAll` via `arena.HandleInput`.

## Tests added / run

- `server-go/internal/domain/tanks/kakashi_parity_test.go`:
  - `TestKakashiBorrowedECopyCastStealthBreakAndShift`
  - `TestKakashiBorrowedEMultiStageRecast`
  - `TestKakashiBorrowedECustomBasicAndSessionPrune`
  - `TestKakashiBorrowedESwordGodMPCapAndStrangeRejectBuff`
- Commands run:
  - `cd /opt/project/BangBang_Offline/server-go && gofmt -w internal/domain/tanks/kakashi.go internal/domain/tanks/borrowed_e_rules.go internal/domain/tanks/kakashi_parity_test.go` -> PASS
  - `cd /opt/project/BangBang_Offline/server-go && go test -race -count=1 -run "TestKakashi|TestGoldenDiffAll81M6Tanks/10000055" ./internal/domain/tanks/...` -> PASS
