# Phase 1 Parity Report: `borrowed_e`

- **Python Oracle**:
  - `server/domain/battle/borrowed_e.py`
  - `server/domain/battle/borrowed_e_rules.py`
  - `server/domain/battle/kakashi_borrowing.py`
- **Go Targets**:
  - `server-go/internal/domain/tanks/borrowed_e_rules.go`
  - `server-go/internal/domain/tanks/kakashi.go`
  - `server-go/internal/domain/arena/behavior.go`

## Function Parity Table

| Python Symbol | Go Symbol | Status | Notes |
|---|---|---|---|
| `borrowed_e_rules.overrides` (38 disabled + 22 custom) | `borrowedDonorRules` + `donorCastCustom` | `match` | All 38 disabled passives and 22 custom rules present |
| `BorrowedE.run` CD isolation & scaled refund | `beginDonorRun` / `endDonorRun` | `diff` | Missing `self.Alive` guard on CD1 refund; StoneGod `384111` block leaves buff `384111` attached |
| `BorrowedE.damage` / `BorrowedKits.borrowed_damage` | `kakashiBorrowSession` + `KakashiBehavior.AttrBonus` | `diff` | `k.borrowPen` field is declared & read in `AttrBonus`, but never populated from session snapshot |
| `BorrowedKits.cast_borrowed` | `KakashiBehavior.castBorrowed` | `match` | Copy/recast gating, stealth break, empower `330111`, buff `330203` match |
| `BorrowedKits.borrowed_basic` / `borrowed_slot` | `borrowedBasicSession` / `CooldownPacket` | `match` | |
| `BorrowedKits.reflect_projectile` / `handle` | `AbsorbProjectile` / `HandleInput` | `diff` | `AbsorbProjectile`, `WaterWallRects`, `HandleFlight` missing `s.generation == self.Generation` / `beginDonorRun`+`endDonorRun` wrapping |
| `BorrowedKits.update` / session pruning | `KakashiBehavior.Update` | `match` | |

## Findings by Severity

1. **[High] `kakashi.go` + `borrowed_e_rules.go` (`k.borrowPen` never assigned)**:
   - `kakashi.go:70, 287` defines `borrowPen *apd.Decimal` and checks `if k.borrowPen != nil` in `AttrBonus`, but nothing ever assigns `k.borrowPen`. In Python (`borrowed_e.py:254`, `kakashi_borrowing.py:25`), `session['pen']` is snapshotted at `cast()` (`0.25` if `has_buff(305201)` else `0`) and bound during donor runs so `attr_bonus((34,), now)` uses the snapshot rather than live `305201` state.
   - **Fix**: Snapshot `sess.pen` on `castBorrowed` when casting the borrowed E, and save/restore `k.borrowPen` inside `beginDonorRun` / `endDonorRun`.
2. **[Medium] `borrowed_e_rules.go:167-177` (StoneGod `384111` shield block leaves buff `384111`)**:
   - Python (`borrowed_e.py:172-175`) blocks `add_shield(384111)` completely before `_buff` runs. Go removes `"384111"` from `self.Shields` but leaves buff `384111` in `self.Buffs`.
   - **Fix**: When `rule.BlockShieldID == "384111"` and `snap.buffCounts[384111] == 0`, also call `self.RemoveBuffByTemplate(a, 384111, nowMS)`.
3. **[Medium] `borrowed_e_rules.go:199-221` (CD1 refund missing `self.Alive` check)**:
   - Python (`borrowed_e.py:280`) skips CD1 refund when `not self.alive`.
   - **Fix**: Guard the refund/restore block with `if refunding && self.Alive`.
4. **[Medium] `kakashi.go:108-131, 702-712` (`WaterWallRects`, `AbsorbProjectile`, `HandleFlight` generation & donor-run guards)**:
   - `WaterWallRects`, `AbsorbProjectile`, and `HandleFlight` did not check `s.generation == self.Generation`, `AbsorbProjectile` iterated forward instead of reverse (`kakashi_borrowing.py:306`), and `AbsorbProjectile`/`HandleFlight` did not wrap donor calls in `beginDonorRun`/`endDonorRun` + `borrowFinished`.
   - **Fix**: Add `s.used && s.generation == self.Generation` checks, reverse order in `AbsorbProjectile`, and wrap `AbsorbProjectile` / `HandleFlight` with `beginDonorRun`/`endDonorRun` + `borrowFinished`.
