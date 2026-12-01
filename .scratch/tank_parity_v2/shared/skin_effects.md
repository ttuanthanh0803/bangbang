# Phase 1 Parity Report: `skin_effects`

- **Python Oracle**: `server/domain/battle/skin_effects.py`
- **Go Targets**: `server-go/internal/domain/arena/skin_effects.go`

## Function Parity Table

| Python Symbol | Go Symbol | Status | Notes |
|---|---|---|---|
| `preload` | `ParseSkinEffectMaps` / `catalogSkinEffectTable` | `match` | Includes Spider `10142` runtime override |
| `present_packets` | `PresentPackets` / `PresentPacketsWithTable` | `match` | Pipeline order: `TeamSpaceCooldowns` -> `ImmediatePositions` -> `TranslateSkinPackets` |
| `translate_packets` (`owned_npc` setup) | `TranslateSkinPacketsWithTable` | `diff` | When `fighters[actor.ID]` is absent, Go checked `actor.OwnerID != 0` and fell back to `actor.TankID` instead of checking `actor.NPCTemplateID` first |
| `translate` (`1564`, `1558`, `1556`, `1572`, `1579`, `1583`, `1550`, `1551`, `1552`) | `translateSkinPacket` | `match` | All offsets, `20007`/`335321`/`3000` rule, and byte layouts verified against Python golden vectors |

## Findings by Severity

1. **[Medium] `skin_effects.go:175-188` (`NPCTemplateID` lookup for spawned summons)**:
   - In Python (`skin_effects.py:88`), `owned_npc` passes `actor.info.get('npc_template')`.
   - In Go (`skin_effects.go:178-182`), if `fighters[actor.ID]` is not pre-populated (e.g. a summon spawned dynamically during battle with `NPCTemplateID: 20003` and `TankID: 10000055`), Go skipped `actor.NPCTemplateID` and used `actor.TankID`, failing to match `spec.NPC[20003]`.
   - **Fix**: Check `actor.NPCTemplateID != 0` before falling back to `actor.TankID`.
