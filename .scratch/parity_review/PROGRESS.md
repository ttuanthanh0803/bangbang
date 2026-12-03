# Logic Parity Review & Fix Progress Dashboard

**Tổng số mục kiểm tra:** 137 file pairs
- ⏳ **Pending (Chưa kiểm tra):** 0
- 🔍 **In Review (Đang rà soát):** 0
- ⚠️ **Partial (Còn phần chưa port/chưa nối):** 0
- 🛠️ **Fixed (Đã sửa sơ bộ, chờ verify đủ 5 gates):** 0
- ✅ **Verified (Đã pass đủ 5 gates & oracle test):** 137
- 📊 **Tiến độ Verified thật:** 100.0%

---

## 1. Battle Core & Combat Math (14 mục)

| Mục / Tank | Python Source | Go Source | Trạng thái | Ghi chú |
|---|---|---|---|---|
| **battle_data** | `server/domain/battle/combat_data.py` | `server-go/internal/gamedata/catalog.go` | ✅ Verified | [+3 go] Pass-2 4-layer audit clean; Python-oracle & race tests pass |
| **battle_entry** | `server/domain/battle/battle_entry.py` | `server-go/internal/app/battle/manager.go` | ✅ Verified | Pass-2 verified against Python oracle |
| **battle_map** | `server/domain/battle/battle_map.py` | `server-go/internal/domain/geometry/battle_map.go` | ✅ Verified | [+1 py] Pass-2 verified against Python oracle |
| **battle_progression** | `server/domain/battle/battle_levels.py` | `server-go/internal/app/battle/commit.go` | ✅ Verified | [+1 go] Pass-2 verified against Python oracle |
| **battle_runtime** | `server/domain/battle/battle_runtime.py` | `server-go/internal/domain/arena/arena.go` | ✅ Verified | [+4 py, +7 go] Pass-2 verified against Python oracle |
| **borrowed_e** | `server/domain/battle/borrowed_e.py` | `server-go/internal/domain/tanks/kakashi.go` | ✅ Verified | [+2 py, +1 go] Pass-2 verified against Python oracle |
| **combat_geometry** | `server/domain/battle/combat_geometry.py` | `server-go/internal/domain/geometry/geometry.go` | ✅ Verified | Pass-2 4-layer audit clean; Python-oracle & race tests pass |
| **combat_math** | `server/domain/battle/combat_math.py` | `server-go/internal/domain/combatmath/combatmath.go` | ✅ Verified | Pass-2 4-layer audit clean; Python-oracle & race tests pass |
| **combat_protocol** | `server/domain/battle/combat_protocol.py` | `server-go/internal/domain/arena/packets.go` | ✅ Verified | Pass-2 4-layer audit clean; Python-oracle & race tests pass |
| **crystal_combat** | `server/domain/battle/crystal_combat.py` | `server-go/internal/domain/arena/crystal_combat.go` | ✅ Verified | Pass-2 verified against Python oracle |
| **guild_combat** | `server/domain/battle/guild_combat.py` | `server-go/internal/domain/arena/guild_combat.go` | ✅ Verified | Pass-2 verified against Python oracle |
| **robo_actions** | `server/domain/actions/robo_actions.py` | `server-go/internal/domain/arena/robo_npc.go` | ✅ Verified | [+1 py] Pass-2 verified against Python oracle |
| **tank_actions** | `server/domain/battle/tank_actions.py` | `server-go/internal/domain/arena/actor.go` | ✅ Verified | [+2 py, +2 go] Pass-2 verified against Python oracle |
| **tank_registry** | `server/domain/actions/registry.py` | `server-go/internal/domain/tanks/factory.go` | ✅ Verified | Pass-2 4-layer audit clean; Python-oracle & race tests pass |

## 2. Modes, PvP & PvE Chapters (4 mục)

| Mục / Tank | Python Source | Go Source | Trạng thái | Ghi chú |
|---|---|---|---|---|
| **pk_rules** | `server/domain/modes/pk_rules.py` | `server-go/internal/domain/modes/pk_rules.go` | ✅ Verified | Pass-2 reverified against Python oracle |
| **pve_chapters** | `server/domain/modes/pve_catalog.py` | `server-go/internal/domain/modes/pve.go` | ✅ Verified | [+31 py] Pass-2 reverified against Python oracle |
| **pvp_modes** | `server/domain/modes/death_mode.py` | `server-go/internal/domain/modes/map_modes.go` | ✅ Verified | [+10 py] Pass-2 reverified against Python oracle |
| **world_boss** | `server/domain/modes/world_boss.py` | `server-go/internal/domain/modes/world_boss.go` | ✅ Verified | [+2 py] Pass-2 reverified against Python oracle |

## 3. Bot AI & Navigation (4 mục)

| Mục / Tank | Python Source | Go Source | Trạng thái | Ghi chú |
|---|---|---|---|---|
| **bot_controller** | `server/domain/bots/bot_ai.py` | `server-go/internal/domain/bots/controller.go` | ✅ Verified | [+23 py, +1 go] Pass-2 reverified against Python oracle |
| **bot_engagement** | `server/domain/bots/combat_ai.py` | `server-go/internal/domain/bots/engagement.go` | ✅ Verified | [+3 py] Pass-2 reverified against Python oracle |
| **bot_execution** | `server/domain/bots/bot_execution.py` | `server-go/internal/domain/bots/execution.go` | ✅ Verified | [+3 py, +2 go] Pass-2 reverified against Python oracle |
| **bot_navigation** | `server/domain/bots/navigation.py` | `server-go/internal/domain/bots/navigation.go` | ✅ Verified | [+3 py, +3 go] Pass-2 reverified against Python oracle |

## 4. Economy, Shops & Progression (9 mục)

| Mục / Tank | Python Source | Go Source | Trạng thái | Ghi chú |
|---|---|---|---|---|
| **admin** | `server/app/admin/admin_accounts.py` | `server-go/internal/app/economy/admin.go` | ✅ Verified | [+3 py, +1 go] Pass-2 reverified against Python oracle |
| **cosmetic_shop** | `server/app/economy/cosmetic_shop.py` | `server-go/internal/app/economy/cosmetic_shop.go` | ✅ Verified | [+5 py, +2 go] Pass-2 reverified against Python oracle |
| **economy_actions** | `server/domain/actions/economy_actions.py` | `server-go/internal/app/economy/normal_shop.go` | ✅ Verified | [+1 go] Pass-2 4-layer audit clean; Python-oracle & race tests pass |
| **guilds** | `server/app/economy/guilds.py` | `server-go/internal/app/economy/guilds.go` | ✅ Verified | Pass-2 reverified against Python oracle |
| **mail** | `server/app/lobby/offline_mail.py` | `server-go/internal/app/economy/mail.go` | ✅ Verified | Pass-2 reverified against Python oracle |
| **normal_shop** | `server/app/economy/normal_shop.py` | `server-go/internal/app/economy/normal_shop.go` | ✅ Verified | Pass-2 reverified against Python oracle |
| **persistence** | `server/adapters/persistence/storage.py` | `server-go/internal/store/postgres/db.go` | ✅ Verified | [+5 py, +9 go] Pass-2 reverified against Python oracle |
| **progression** | `server/app/economy/progression.py` | `server-go/internal/app/economy/progression.go` | ✅ Verified | [+8 py, +3 go] Pass-2 reverified against Python oracle |
| **skin_effects** | `server/domain/battle/skin_effects.py` | `server-go/internal/app/economy/tank_progression.go` | ✅ Verified | [+1 go] Pass-2 reverified against Python oracle |

## 5. Lobby, Rooms & Matchmaking (9 mục)

| Mục / Tank | Python Source | Go Source | Trạng thái | Ghi chú |
|---|---|---|---|---|
| **lobby_battle** | `server/app/lobby/multiplayer_rooms.py` | `server-go/internal/app/rooms/hub.go` | ✅ Verified | Pass-2 4-layer audit clean; Python-oracle & race tests pass |
| **lobby_characters** | `server/app/lobby/characters.py` | `server-go/internal/app/lobby/starter.go` | ✅ Verified | Pass-2 reverified against Python oracle |
| **lobby_handler** | `server/app/lobby/handler.py` | `server-go/internal/app/lobby/handler.go` | ✅ Verified | [+17 py, +8 go] Pass-2 reverified against Python oracle |
| **lobby_inventory** | `server/app/lobby/inventory.py` | `server-go/internal/app/economy/crystals.go` | ✅ Verified | Pass-2 reverified against Python oracle |
| **lobby_settings** | `server/app/lobby/player_settings.py` | `server-go/internal/app/lobby/handler.go` | ✅ Verified | Pass-2 reverified against Python oracle |
| **lobby_social** | `server/app/lobby/guilds.py` | `server-go/internal/app/economy/guilds.go` | ✅ Verified | Pass-2 reverified against Python oracle |
| **prebattle_selection** | `server/domain/battle/prebattle_selection.py` | `server-go/internal/app/rooms/prebattle.go` | ✅ Verified | Pass-2 reverified against Python oracle |
| **rooms_bridge** | `server/app/lobby/rooms_bridge.py` | `server-go/internal/app/lobby/rooms_bridge.go` | ✅ Verified | [+2 py] Pass-2 reverified against Python oracle |
| **rooms_hub** | `server/app/lobby/multiplayer_gate.py` | `server-go/internal/app/rooms/hub.go` | ✅ Verified | [+3 py, +6 go] Pass-2 4-layer audit clean; Python-oracle & race tests pass |

## 6. Transport & Binary Protocol (6 mục)

| Mục / Tank | Python Source | Go Source | Trạng thái | Ghi chú |
|---|---|---|---|---|
| **config** | `server/config.py` | `server-go/internal/config/config.go` | ✅ Verified | Pass-2 4-layer audit clean; Python-oracle & race tests pass |
| **http_transport** | `server/adapters/http/http_server.py` | `server-go/internal/transport/httpserver/router.go` | ✅ Verified | [+1 py, +6 go] Pass-2 verified against Python oracle |
| **launcher** | `server/launcher.py` | `server-go/cmd/bangbang-server/main.go` | ✅ Verified | [+1 go] Pass-2 4-layer audit clean; Python-oracle & race tests pass |
| **tcp_bridge** | `server/adapters/tcp/sixcube_server.py` | `server-go/internal/transport/tcpbridge/server.go` | ✅ Verified | [+2 py, +3 go] Pass-2 4-layer audit clean; Python-oracle & race tests pass |
| **tcp_protocol** | `server/adapters/tcp/sixcube_packets.py` | `server-go/internal/protocol/rooms.go` | ✅ Verified | [+1 py, +5 go] Pass-2 4-layer audit clean; Python-oracle & race tests pass |
| **ws_bridge** | `server/adapters/http/ws_handler.py` | `server-go/internal/transport/wsbridge/handler.go` | ✅ Verified | [+1 py, +1 go] Pass-2 4-layer audit clean; Python-oracle & race tests pass |

## 7. Playable Tanks (91 Tanks) (91 mục)

| Mục / Tank | Python Source | Go Source | Trạng thái | Ghi chú |
|---|---|---|---|---|
| **tank_angel** | `server/domain/actions/angel_actions.py` | `server-go/internal/domain/tanks/angel.go` | ✅ Verified | Verified angel.go + angel_parity_test.go under -race |
| **tank_apocalypse** | `server/domain/actions/apocalypse_actions.py` | `server-go/internal/domain/tanks/apocalypse.go` | ✅ Verified | Verified apocalypse.go + apocalypse_parity_test.go under -race |
| **tank_aquaman** | `server/domain/actions/aquaman_actions.py` | `server-go/internal/domain/tanks/aquaman.go` | ✅ Verified | Verified aquaman.go + aquaman_parity_test.go under -race |
| **tank_assassin** | `server/domain/actions/assassin_actions.py` | `server-go/internal/domain/tanks/assassin.go` | ✅ Verified | Verified assassin.go + assassin_parity_test.go under -race |
| **tank_athena** | `server/domain/actions/athena_actions.py` | `server-go/internal/domain/tanks/athena.go` | ✅ Verified | Verified athena.go + athena_parity_test.go + actor.go 359301 death floor under -race |
| **tank_baymax** | `server/domain/actions/baymax_actions.py` | `server-go/internal/domain/tanks/baymax.go` | ✅ Verified | Verified baymax.go + baymax_parity_test.go under -race |
| **tank_caocao** | `server/domain/actions/caocao_actions.py` | `server-go/internal/domain/tanks/caocao.go` | ✅ Verified | Verified caocao.go + caocao_parity_test.go under -race |
| **tank_captain** | `server/domain/actions/captain_actions.py` | `server-go/internal/domain/tanks/captain.go` | ✅ Verified | Verified captain.go + captain_parity_test.go under -race |
| **tank_chopper** | `server/domain/actions/chopper_actions.py` | `server-go/internal/domain/tanks/chopper.go` | ✅ Verified | Verified chopper.go + chopper_parity_test.go under -race |
| **tank_chudu** | `server/domain/actions/chudu_actions.py` | `server-go/internal/domain/tanks/chudu.go` | ✅ Verified | Verified chudu.go + chudu_parity_test.go under -race |
| **tank_daredevil** | `server/domain/actions/daredevil_actions.py` | `server-go/internal/domain/tanks/daredevil.go` | ✅ Verified | Verified daredevil.go + daredevil_parity_test.go under -race |
| **tank_darkknight** | `server/domain/actions/darkknight_actions.py` | `server-go/internal/domain/tanks/darkknight.go` | ✅ Verified | Verified darkknight.go + darkknight_parity_test.go under -race |
| **tank_deadpool** | `server/domain/actions/deadpool_actions.py` | `server-go/internal/domain/tanks/deadpool.go` | ✅ Verified | Verified deadpool.go + deadpool_parity_test.go under -race |
| **tank_diaochan** | `server/domain/actions/diaochan_actions.py` | `server-go/internal/domain/tanks/diaochan.go` | ✅ Verified | Verified diaochan.go + diaochan_parity_test.go under -race |
| **tank_doraemon** | `server/domain/actions/doraemon_actions.py` | `server-go/internal/domain/tanks/doraemon.go` | ✅ Verified | Verified doraemon.go + doraemon_parity_test.go under -race |
| **tank_dracula** | `server/domain/actions/dracula_actions.py` | `server-go/internal/domain/tanks/dracula.go` | ✅ Verified | Verified dracula.go + dracula_parity_test.go under -race |
| **tank_edwina** | `server/domain/actions/edwina_actions.py` | `server-go/internal/domain/tanks/edwina.go` | ✅ Verified | Verified edwina.go + edwina_parity_test.go under -race |
| **tank_elsa** | `server/domain/actions/elsa_actions.py` | `server-go/internal/domain/tanks/elsa.go` | ✅ Verified | Verified elsa.go + elsa_parity_test.go under -race |
| **tank_erlang** | `server/domain/actions/erlang_actions.py` | `server-go/internal/domain/tanks/erlang.go` | ✅ Verified | Verified erlang.go + erlang_parity_test.go under -race |
| **tank_falcon** | `server/domain/actions/falcon_actions.py` | `server-go/internal/domain/tanks/falcon.go` | ✅ Verified | Verified falcon.go + falcon_parity_test.go under -race |
| **tank_firegod** | `server/domain/actions/firegod_actions.py` | `server-go/internal/domain/tanks/firegod.go` | ✅ Verified | Verified firegod.go + firegod_parity_test.go under -race |
| **tank_fox** | `server/domain/actions/fox_actions.py` | `server-go/internal/domain/tanks/fox.go` | ✅ Verified | Verified fox.go + fox_parity_test.go under -race |
| **tank_ghost** | `server/domain/actions/ghost_actions.py` | `server-go/internal/domain/tanks/ghost.go` | ✅ Verified | Verified ghost.go + ghost_parity_test.go under -race |
| **tank_gilgamesh** | `server/domain/actions/gilgamesh_actions.py` | `server-go/internal/domain/tanks/gilgamesh.go` | ✅ Verified | Verified gilgamesh.go + gilgamesh_parity_test.go under -race |
| **tank_giong** | `server/domain/actions/giong_actions.py` | `server-go/internal/domain/tanks/giong.go` | ✅ Verified |  |
| **tank_groot** | `server/domain/actions/groot_actions.py` | `server-go/internal/domain/tanks/groot.go` | ✅ Verified |  |
| **tank_gundam** | `server/domain/actions/gundam_actions.py` | `server-go/internal/domain/tanks/gundam.go` | ✅ Verified |  |
| **tank_hades** | `server/domain/actions/hades_actions.py` | `server-go/internal/domain/tanks/hades.go` | ✅ Verified |  |
| **tank_hikari** | `server/domain/actions/hikari_actions.py` | `server-go/internal/domain/tanks/hikari.go` | ✅ Verified |  |
| **tank_hulk** | `server/domain/actions/hulk_actions.py` | `server-go/internal/domain/tanks/hulk.go` | ✅ Verified |  |
| **tank_hulu** | `server/domain/actions/hulu_actions.py` | `server-go/internal/domain/tanks/hulu.go` | ✅ Verified |  |
| **tank_ichigo** | `server/domain/actions/ichigo_actions.py` | `server-go/internal/domain/tanks/ichigo.go` | ✅ Verified |  |
| **tank_ironman** | `server/domain/actions/ironman_actions.py` | `server-go/internal/domain/tanks/ironman.go` | ✅ Verified |  |
| **tank_joker** | `server/domain/actions/joker_actions.py` | `server-go/internal/domain/tanks/joker.go` | ✅ Verified |  |
| **tank_kakashi** | `server/domain/actions/kakashi_actions.py` | `server-go/internal/domain/tanks/kakashi.go` | ✅ Verified |  |
| **tank_kaneki** | `server/domain/actions/kaneki_actions.py` | `server-go/internal/domain/tanks/kaneki.go` | ✅ Verified |  |
| **tank_kirito** | `server/domain/actions/kirito_actions.py` | `server-go/internal/domain/tanks/kirito.go` | ✅ Verified |  |
| **tank_kurumi** | `server/domain/actions/kurumi_actions.py` | `server-go/internal/domain/tanks/kurumi.go` | ✅ Verified |  |
| **tank_laclongquan** | `server/domain/actions/laclongquan_actions.py` | `server-go/internal/domain/tanks/laclongquan.go` | ✅ Verified |  |
| **tank_legolas** | `server/domain/actions/legolas_actions.py` | `server-go/internal/domain/tanks/legolas.go` | ✅ Verified |  |
| **tank_lubu** | `server/domain/actions/lubu_actions.py` | `server-go/internal/domain/tanks/lubu.go` | ✅ Verified |  |
| **tank_luffy** | `server/domain/actions/luffy_actions.py` | `server-go/internal/domain/tanks/luffy.go` | ✅ Verified |  |
| **tank_magneto** | `server/domain/actions/magneto_actions.py` | `server-go/internal/domain/tanks/magneto.go` | ✅ Verified |  |
| **tank_medusa** | `server/domain/actions/medusa_actions.py` | `server-go/internal/domain/tanks/medusa.go` | ✅ Verified |  |
| **tank_mermaid** | `server/domain/actions/mermaid_actions.py` | `server-go/internal/domain/tanks/mermaid.go` | ✅ Verified |  |
| **tank_mikasa** | `server/domain/actions/mikasa_actions.py` | `server-go/internal/domain/tanks/mikasa.go` | ✅ Verified |  |
| **tank_minion** | `server/domain/actions/minion_actions.py` | `server-go/internal/domain/tanks/minion.go` | ✅ Verified |  |
| **tank_mulan** | `server/domain/actions/mulan_actions.py` | `server-go/internal/domain/tanks/mulan.go` | ✅ Verified |  |
| **tank_naruto** | `server/domain/actions/naruto_actions.py` | `server-go/internal/domain/tanks/naruto.go` | ✅ Verified |  |
| **tank_natsu** | `server/domain/actions/natsu_actions.py` | `server-go/internal/domain/tanks/natsu.go` | ✅ Verified |  |
| **tank_nezha** | `server/domain/actions/nezha_actions.py` | `server-go/internal/domain/tanks/nezha.go` | ✅ Verified |  |
| **tank_nightwing** | `server/domain/actions/nightwing_actions.py` | `server-go/internal/domain/tanks/nightwing.go` | ✅ Verified |  |
| **tank_noel** | `server/domain/actions/noel_actions.py` | `server-go/internal/domain/tanks/noel.go` | ✅ Verified |  |
| **tank_optimus** | `server/domain/actions/optimus_actions.py` | `server-go/internal/domain/tanks/optimus.go` | ✅ Verified |  |
| **tank_ox** | `server/domain/actions/ox_actions.py` | `server-go/internal/domain/tanks/ox.go` | ✅ Verified |  |
| **tank_panda** | `server/domain/actions/panda_actions.py` | `server-go/internal/domain/tanks/panda.go` | ✅ Verified |  |
| **tank_panther** | `server/domain/actions/panther_actions.py` | `server-go/internal/domain/tanks/panther.go` | ✅ Verified |  |
| **tank_pea** | `server/domain/actions/pea_actions.py` | `server-go/internal/domain/tanks/pea.go` | ✅ Verified |  |
| **tank_pegasus** | `server/domain/actions/pegasus_actions.py` | `server-go/internal/domain/tanks/pegasus.go` | ✅ Verified |  |
| **tank_phoenix** | `server/domain/actions/phoenix_actions.py` | `server-go/internal/domain/tanks/phoenix.go` | ✅ Verified |  |
| **tank_pikachu** | `server/domain/actions/pikachu_actions.py` | `server-go/internal/domain/tanks/pikachu.go` | ✅ Verified |  |
| **tank_pumpkin** | `server/domain/actions/pumpkin_actions.py` | `server-go/internal/domain/tanks/pumpkin.go` | ✅ Verified |  |
| **tank_quanvu** | `server/domain/actions/quanvu_actions.py` | `server-go/internal/domain/tanks/quanvu.go` | ✅ Verified | [+1 py] |
| **tank_saitama** | `server/domain/actions/saitama_actions.py` | `server-go/internal/domain/tanks/saitama.go` | ✅ Verified |  |
| **tank_sasuke** | `server/domain/actions/sasuke_actions.py` | `server-go/internal/domain/tanks/sasuke.go` | ✅ Verified |  |
| **tank_scorpion** | `server/domain/actions/scorpion_actions.py` | `server-go/internal/domain/tanks/scorpion.go` | ✅ Verified |  |
| **tank_shadowblade** | `server/domain/actions/shadowblade_actions.py` | `server-go/internal/domain/tanks/shadowblade.go` | ✅ Verified |  |
| **tank_simayi** | `server/domain/actions/simayi_actions.py` | `server-go/internal/domain/tanks/simayi.go` | ✅ Verified |  |
| **tank_sniper** | `server/domain/actions/sniper_actions.py` | `server-go/internal/domain/tanks/sniper.go` | ✅ Verified |  |
| **tank_songoku** | `server/domain/actions/songoku_actions.py` | `server-go/internal/domain/tanks/songoku.go` | ✅ Verified |  |
| **tank_sontinh** | `server/domain/actions/sontinh_actions.py` | `server-go/internal/domain/tanks/sontinh.go` | ✅ Verified |  |
| **tank_spider** | `server/domain/actions/spider_actions.py` | `server-go/internal/domain/tanks/spider.go` | ✅ Verified |  |
| **tank_sponge** | `server/domain/actions/sponge_actions.py` | `server-go/internal/domain/tanks/sponge.go` | ✅ Verified |  |
| **tank_starlord** | `server/domain/actions/starlord_actions.py` | `server-go/internal/domain/tanks/starlord.go` | ✅ Verified |  |
| **tank_stonegod** | `server/domain/actions/stonegod_actions.py` | `server-go/internal/domain/tanks/stonegod.go` | ✅ Verified |  |
| **tank_strange** | `server/domain/actions/strange_actions.py` | `server-go/internal/domain/tanks/strange.go` | ✅ Verified |  |
| **tank_superman** | `server/domain/actions/superman_actions.py` | `server-go/internal/domain/tanks/superman.go` | ✅ Verified |  |
| **tank_swordgod** | `server/domain/actions/swordgod_actions.py` | `server-go/internal/domain/tanks/swordgod.go` | ✅ Verified |  |
| **tank_teddy** | `server/domain/actions/teddy_actions.py` | `server-go/internal/domain/tanks/teddy.go` | ✅ Verified |  |
| **tank_thachsanh** | `server/domain/actions/thachsanh_actions.py` | `server-go/internal/domain/tanks/thachsanh.go` | ✅ Verified |  |
| **tank_thor** | `server/domain/actions/thor_actions.py` | `server-go/internal/domain/tanks/thor.go` | ✅ Verified |  |
| **tank_thuytinh** | `server/domain/actions/thuytinh_actions.py` | `server-go/internal/domain/tanks/thuytinh.go` | ✅ Verified |  |
| **tank_timegoddess** | `server/domain/actions/timegoddess_actions.py` | `server-go/internal/domain/tanks/timegoddess.go` | ✅ Verified |  |
| **tank_timehunter** | `server/domain/actions/timehunter_actions.py` | `server-go/internal/domain/tanks/timehunter.go` | ✅ Verified |  |
| **tank_transformer** | `server/domain/actions/transformer_actions.py` | `server-go/internal/domain/tanks/transformer.go` | ✅ Verified |  |
| **tank_tsubasa** | `server/domain/actions/tsubasa_actions.py` | `server-go/internal/domain/tanks/tsubasa.go` | ✅ Verified |  |
| **tank_wolf** | `server/domain/actions/wolf_actions.py` | `server-go/internal/domain/tanks/wolf.go` | ✅ Verified |  |
| **tank_wukong** | `server/domain/actions/wukong_actions.py` | `server-go/internal/domain/tanks/wukong.go` | ✅ Verified |  |
| **tank_zhaoyun** | `server/domain/actions/zhaoyun_actions.py` | `server-go/internal/domain/tanks/zhaoyun.go` | ✅ Verified |  |
| **tank_zhuge** | `server/domain/actions/zhuge_actions.py` | `server-go/internal/domain/tanks/zhuge.go` | ✅ Verified |  |
| **tank_zoro** | `server/domain/actions/zoro_actions.py` | `server-go/internal/domain/tanks/zoro.go` | ✅ Verified |  |

