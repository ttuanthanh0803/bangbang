# Parity Audit Report: `tank_ironman` (`10000001`)

- **Python Oracle:** `server/domain/actions/ironman_actions.py` (285 lines)
- **Go Implementation:** `server-go/internal/domain/tanks/ironman.go`
- **Parity Tests:** `server-go/internal/domain/tanks/ironman_parity_test.go`, `server-go/internal/domain/tanks/golden_diff_test.go` (`ironman_10000001`)
- **Recommended Status:** `verified` (pending final test run confirmation)

---

## Findings

| # | Severity | Location | Summary | Resolution |
|---|---|---|---|---|
| 1 | High | `ironman.go` (`CooldownPacket`) | `IronManBehavior` did not override `CooldownPacket`. `emitCD` emitted `363601` (`end=0`) during cancel window, but `actor.CooldownPacket`, `TeamSpaceCooldowns`, and portrait/snapshot syncs fell back to `BaseBehavior.CooldownPacket` returning `363301` with `end = CooldownEnd(2)`. | Added `CooldownPacket` override on `IronManBehavior` returning `363601` (`end=0`) when `slot == 2 && im.cancelAvailable`. |
| 2 | Medium | `ironman.go` (`OnShieldBreak`) | `self.PositionAt(nowMS)` and `self.CombatStat(a, "iAttack", nowMS)` were hoisted outside the target loop, whereas `ironman_actions.py:58-67` evaluates both per target inside the loop. | Moved `self.PositionAt(nowMS)` and `self.CombatStat(a, "iAttack", nowMS)` inside the target loop. |
| 3 | Medium | `ironman.go` (`ShiftDeadlines`) | `IronManBehavior` did not implement `arena.DeadlineShifter`, leaving `im.channel.began` and `im.channel.beamAim` unshifted during `Arena.ShiftAll(deltaMS)`. | Implemented `ShiftDeadlines(deltaMS int64)` shifting `im.channel.began` and `im.channel.beamAim` via `Deadline.Shift`. |
| 4 | Low | `ironman.go` (`HandleInput`, XML fallbacks) | `HandleInput` used `arena.DecodeAimInput` (`len >= 8`) instead of Python's exact `len(payload) == 8` (`ironman_actions.py:105`). XML fallbacks were `fEffectValB=60` (XML `30`), `iRange=400` (XML `600`), `iReadyTime=200` (XML `100` for E/R, `50` for Space). | Added `len(payload) == 8` guard in `HandleInput` and aligned XML fallbacks (`fEffectValB=30`, `iRange=600`, `iReadyTime=100`/`50`). |

---

## Function map

| Python (`ironman_actions.py`) | Go (`ironman.go`) | Status | Notes |
|---|---|---|---|
| `IronManActions.__init__` | `newIronManBehavior` | `match` | Loads `363100, 363201, 363301, 363401` skills and `363301` buff row. |
| `_cooldown` | `emitCD` + `CooldownPacket` | `match` | Overrides slot 2 to `363601`, `end=0` when `cancelAvailable`. |
| `on_spawn` | `OnSpawn` | `match` | Increments `shieldEpoch`, adds permanent `363102` shield (`0.3 * MaxHP`). |
| `blocked` | `Blocked` | `match` | `im.ready != nil || im.channel != nil`. |
| `_speed` | `Speed` | `match` | Returns `0` while `im.channel != nil`. |
| `on_shield_break` | `OnShieldBreak` | `match` | `363104` buff, `363103` + 15s `shield_return` if `Alive`, `2.36 * iAttack` AoE (`<= 300`) with per-target re-entrant `PositionAt`/`CombatStat`. |
| `interrupt` | `Interrupt` | `match` | Emits `1583` for `ready`; clears `channel` + `cancelAvailable`, removes `CHANNEL_BUFFS + (363601,)`, emits slot 2 CDs. |
| `on_death` | `OnDeath` | `match` | Clears `ready`, `channel`, `cancelAvailable`; increments `shieldEpoch`. |
| `on_bullet_hit` | `OnBulletHit` | `match` | `363401`: applies `363203` if target has `363206`, plus `363402` and `363403`. |
| `handle` (`514`) | `HandleInput` (`MsgCBattleAim`) | `match` | Exact `len(payload) == 8`, `scene_id` match, `(x, y) != pos`. |
| `bot_beam_dest` | `botBeamDest` | `match` | Rotates at `fEffectValB` (`30` deg/s) toward `beamGoal`, projects 2000px. |
| `aim_bot_channel` | `AimBotChannel` | `match` | Updates `beamGoal` and emits `MsgSBattleBeamAim (1603)`. |
| `_area_object` | `a.AddObject` | `match` | `363201` -> `363204` after 50ms. |
| `_event` (`shield_return`, `prepared`, `area_start`, `area_end`, `area_tick`, `beam_tick`, `enable_cancel`, `channel_end`) | `a.Queue` callbacks + `onPrepared` | `match` | Exact timings (`50ms`, `500..3000ms`, `200..4000ms`, `1000ms`, `4000ms`, `15000ms`) and math (`0.75`, `2.67`, `1.25` + `0.25` lifesteal). |
| `cast` | `Cast` | `match` | Slot 2 cancel when `cancelAvailable`, slot 0 basic, E/R/Space ready + displacement prep. |
| *(N/A - Go lifecycle)* | `ShiftDeadlines` | `extra-in-go` | Implements `arena.DeadlineShifter` for `channel.began` & `channel.beamAim` on `Arena.ShiftAll`. |

---

## Cross-package callers/callees audit

1. **Bot AI (`server/domain/bots/bot_ai.py:1559, 1829` -> `server-go/internal/domain/bots/controller.go:823`)**:
   - `Controller.Tick` checks `actor.TankID == 10000001` and `actor.HasBuff(363301, nowMS)`, then calls `aimer.AimBotChannel(a, actor, dest, nowMS)`. Confirmed wired and active in production bot loop.
2. **Battle Runtime (`server/domain/battle/battle_runtime.py:29` -> `server-go/internal/domain/tanks/factory.go:20`)**:
   - `NewBehavior(10000001, cat)` returns `newIronManBehavior(cat)`.
3. **Arena `C503` / `CooldownPacket` / `TeamSpaceCooldowns` (`actor.go:258, 2752-2788`, `packets.go:1235-1256`)**:
   - `TankActor.HandleInput(C503)` -> `executeCast` -> `IronManBehavior.Cast`. Rejected casts emit 0 packets/scene updates so `castEmitted == false` and `358902` stealth is preserved. Accepted casts/cancels emit packets and strip `358902`.
   - `TeamSpaceCooldowns` calls `CooldownPacket(a, 2, nowMS)` for self (`MsgSBattleSelfData`) and teammates (`MsgSBattleOtherList`/`MsgSBattleOtherEnter`), now receiving `363601` (`end=0`) during the cancel window.
4. **Arena `ShiftAll` (`arena.go:756`, `actor.go:2817-2834`)**:
   - `TankActor.ShiftDeadlines` calls `shifter.ShiftDeadlines(deltaMS)` on `IronManBehavior`, shifting `channel.began` and `channel.beamAim`, while `ShiftTimestamp` protects permanent `363102` shield (`math.MaxInt64`).

---

## Known Python bugs ported faithfully

- `ironman_actions.py:15-17`: `CHANNEL_BUFFS` applies silence (`363303`) and root (`363304`) **before** control immunity (`363302`) so `363302` does not block the caster's own root. Preserved in `ironManChannelBuffs`.
- `ironman_actions.py:54-56`: `on_shield_break` applies `363104` (explosion visual) unconditionally even when `not self.alive`, while `363103` and `shield_return` are gated on `self.alive`. Preserved in `OnShieldBreak`.

---

## Python-oracle verification

- **XML Table Inspection (`SkillTemplate_table.xml`, `BuffTemplate_table.xml`)**:
  - `363100`: `iRange=480`
  - `363201`: `iCoolTime=8000`, `iRange=600`, `iReadyTime=100`
  - `363301` (Skill): `iCoolTime=20000`, `iRange=600`, `iReadyTime=50`
  - `363401`: `iCoolTime=6000`, `iRange=600`, `iReadyTime=100`
  - `363301` (Buff): `fEffectValB=30`, `iPersistTime=4000`, `iCoolTime=200`
  - `363102` (Buff): `iPersistTime=-1` (permanent, `0xFFFFFFFF` in `S1558`)
- **Wire Bytes**:
  - `combat_protocol.skill_event(363100, (444, 612), (564, 612), owner=1, ready=0)` -> 22 bytes (`<IIIhhhhBB`).
  - `combat_protocol.props(363601, 2, end=0)` -> 22 bytes (`<IBbQQ`).

---

## Tests added / run

- Added `server-go/internal/domain/tanks/ironman_parity_test.go`:
  - `TestIronManSpaceChannelCancelAndCooldownPacket`: real `C503` Space cast -> 22B `SkillEvent` in `S1564` -> `363102` `0xFFFFFFFF` in `S1558` -> `C514` aim (8B vs 9B ignored) -> `t+1000ms` `363601` (`end=0`) in `S1579`, `S1572`, `CooldownPacket`, `TeamSpaceCooldowns` -> `C503` slot 2 cancel.
  - `TestIronManRejectedCastPreservesStealth`: out-of-range and on-cooldown `C503` rejections preserve `358902` stealth; accepted `C503` strips it.
  - `TestIronManLethalShieldBreakSeesDeadAndNoShieldReturn`: lethal hit breaking `363102` sees `Alive == false`, no `363103`, no 15s `shield_return`.
  - `TestIronManShiftAllMidChannelAndPermanentShield`: `Arena.ShiftAll(60_000)` mid-channel preserves permanent `363102` shield and shifts channel/cancel deadlines accurately.
- Command run: `gofmt -w`, `go build ./...`, `go test -race -v -run "TestIronMan|TestGoldenDiffAllM2Scenarios|TestGoldenDiffAll81M6Tanks" ./internal/domain/tanks/...` (see final run result).
