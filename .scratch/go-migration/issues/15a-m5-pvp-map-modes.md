# 15a: M5 — PvP Map Modes & Map Mechanics

Status: done
Parent: 15-m5-map-modes-pve-worldboss.md
Spec: ../spec.md

## Scope
- `server-go/internal/domain/modes/map_modes.go`:
  - Death mode (`death_mode.py`, `death_city.py`): collapse circle, radiation steps, fire vents, survival round scoring & reset.
  - Escort mode (`escort_mode.py`): bomb cart progress, push/contest, speed scaling, herder buffs.
  - Occupy mode (`occupy_rules.py`): flag capture, tick scoring (3s interval, 1000 win score, 3-flag double bonus).
  - Base mode (`base_mode.py`): turret unlock chain, base destruction, wave spawning, respawn delay scaling.
  - Map mechanics: Maya chieftain quest & mine spiders (`maya_map.py`), Quicksand tornadoes & bonuses (`quicksand_map.py`), Lightning energy/electric towers (`lightning_map.py`), Fastfood mascots (`fastfood_map.py`), Cow objectives (`cow_objectives.py`), Totem objectives (`totem_objectives.py`), and Portals (`map_portals.py`).
- All timestamps in `arena.Deadline`, zero raw map iteration in combat loops, zero `net/http`/`pgx`/`database/sql`.
- Golden diff tests & `arena.ValidateNoUnregisteredTimeFields` in `m5_diff_test.go`.
