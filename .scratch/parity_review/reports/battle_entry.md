# Parity review: battle_entry

- Python: `server/domain/battle/battle_entry.py`
- Go: `server-go/internal/domain/modes/entry_snapshot.go`, wired in `server-go/internal/app/battle/manager.go` and `server-go/internal/app/battle/shared.go`
- Guideline: `docs/agents/parity-bug-hunting.md`
- Date: 2026-11-24
- Recommended Status: `verified`

## Findings

| # | Severity | Area | Python behaviour | Go behaviour | Fix |
|---|---|---|---|---|---|
| 1 | High | Broken test build (`shared_test.go:337`) | `actor_info` reads active `shields` on the actor. | `TestEntrySnapshotPythonGoldenBytes` called nonexistent `a2.ApplyShield(ar, arena.ShieldSpec{...})` which failed compilation of `internal/app/battle`. | Fixed `shared_test.go:337` to append `combatmath.Shield{ShieldID: "s1", Remaining: pycompat.DecimalFromInt(50), School: combatmath.ShieldAll, ExpiresMS: ...}` to `a2.Shields`. |
| 2 | Medium | `S1550` golden byte assertion (`shared_test.go:376`) | `self_snapshot_packets` packs `S1550` (`_tank_info` + `<hhH` + 22B `PropsInfo` slots + `<HBBB`). | `TestEntrySnapshotPythonGoldenBytes` only asserted `len(got1550) == 171` instead of `bytes.Equal` against Python `struct.pack`. | Generated exact 171-byte Python `S1550` hex vector and replaced length-only check with `bytes.Equal(got1550, want1550)`. |
| 3 | Info | `S1552` (`MsgSBattleOtherEnter`) | Python `battle_entry.py` does not emit `S1552` (it is emitted on respawn in `tank_actions.py:1438` and filtered by `combat_protocol.team_space_cooldowns`). | `arena.TeamSpaceCooldowns` (`packets.go:1247`) handles `MsgSBattleOtherEnter` (`1552`) identically; `entry_snapshot.go` emits `S1586`, `S1550` (+`S1560`), `S1551`. | Verified; no discrepancy in `battle_entry` scope. |

## Function map

| Python | Go | Status | Notes |
|---|---|---|---|
| `battle_entry._tank_info` | `modes.EncodeTankInfo` (`entry_snapshot.go:15-73`) | match | Exact `<IIhhiiBBH` + UTF-8 name + `<H` + `15001` lv6 buff + `<hIBBiii` layout; verified byte-for-byte for `a1` and `a2` (lv6 + shield). |
| `battle_entry.actor_info` | `modes.EncodeTankInfo` (`entry_snapshot.go:15-73`) | match | Uses `ceil(HP)`, `ceil(MaxHP)`, `ActiveShieldCeil(nowMS)`, `MP`, `MaxMP`. Note: PvE `lives` and `battle_level`/`battle_exp` await `pve`/`battle_levels` wiring. |
| `battle_entry._self_snapshot_parts` | `modes.buildSelfDataPacket` (`entry_snapshot.go:194-302`) | match | Packs `nBullet/nSkill1/nSkill2/nSkill3/nSkill4` 22-byte `PropsInfo`, skips Kurumi `10000095` slot 3 `370101`, clamps `fireInterval` to `int16`, appends `<HBBB` KDA. |
| `battle_entry.self_snapshot_packets` | `modes.BuildEntrySnapshot` (`entry_snapshot.go:109-113`) | match | Emits `S1550` and appends `S1560` (`EncodeAttrSync(..., 4, rawFireInterval)`) when out of `int16` range. |
| `battle_entry.entry_packets` | `modes.BuildEntrySnapshot` (`entry_snapshot.go:78-192`) | match | Emits `S1586`, `S1550` (+`S1560`), `S1551`, active `S1558` buffs, active `S1572` cooldowns, and `S1710`/`S1561` scoreboards (or `S1708` if finished). |

## Cross-package callers/callees audit

- **Callers & production wiring**:
  - `server-go/internal/app/battle/shared.go`: `InitialSnapshotFor` (`:136`) and `ReconnectPlayer` (`:654` solo, `:698` shared) call `modes.BuildEntrySnapshot`, then pipe through `arena.ForViewer` (shared), `arena.TeamSpaceCooldowns`, and `arena.ImmediatePositions` before `EncodePackets`.
  - `server-go/internal/app/battle/manager.go`: `StartSoloMatch` `OnPackets` (`:278-281`) pipes live packets through `arena.TeamSpaceCooldowns` and `arena.ImmediatePositions`.
- **Concurrency & ordering**:
  - `BuildEntrySnapshot` iterates `a.ActorsInOrder()` and sorts viewer cooldowns with `sort.SliceStable`. Snapshot reads run inside `h.Arena.Do(...)` on the single Arena goroutine. Verified with `go test -race`.

## Known Python bugs ported faithfully

- Kurumi (`10000095`) virtual passive skill `370101` on slot `3` is explicitly skipped in `S1550` (`entry_snapshot.go:231-233`), matching `battle_entry.py:141-142`.
- Level-6 `TankLevel == 6` injects visual-only buff `15001` with instance ID `(7 << 26) - 1 - actor.ID` (`entry_snapshot.go:28-30`), matching `battle_entry.py:60`.

## Python-oracle verification

- Generated exact byte hex from Python `server.domain.battle.battle_entry._tank_info` and `_self_snapshot_parts` for `a1` (`10000001` lv5, 171B `S1550`), `a2` (`10000019` lv6 + 50 shield), `S1586` (5B), and `S1551` (66B).
- Asserted `bytes.Equal` in `TestEntrySnapshotPythonGoldenBytes` (`server-go/internal/app/battle/shared_test.go`).

## Tests added / run

- Updated `TestEntrySnapshotPythonGoldenBytes` in `server-go/internal/app/battle/shared_test.go` to fix `a2.Shields` compilation and assert exact `bytes.Equal` for `S1550` (171B), `S1551` (66B), `S1586` (5B), and `EncodeTankInfo`.
- Command run after final edit:
  - `cd server-go && go test -race -run "TestManager|TestShared|TestCommit|TestRanked|TestEntrySnapshot" ./internal/app/battle/...` -> PASS (`16.471s`)
