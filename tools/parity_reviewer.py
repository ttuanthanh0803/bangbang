#!/usr/bin/env python3
"""
tools/parity_reviewer.py

Mapping and Progress Tracking Tool for Python -> Go Logic Parity Review & Bug Fixing.
Provides automated mapping of files, manifest tracking, and CLI utilities for agents and humans.
"""

import argparse
import json
import os
import re
import sys
from typing import Any, Dict, List, Optional, Tuple

MANIFEST_DIR = os.environ.get(
    "PARITY_DIR",
    os.path.join(os.path.dirname(__file__), "..", ".scratch", "parity_review")
)
MANIFEST_FILE = os.path.join(MANIFEST_DIR, "manifest.json")
PROGRESS_MD = os.path.join(MANIFEST_DIR, "PROGRESS.md")
REPORT_DIR = os.path.join(MANIFEST_DIR, "reports")


def set_manifest_dir(path: str):
    global MANIFEST_DIR, MANIFEST_FILE, PROGRESS_MD, REPORT_DIR
    MANIFEST_DIR = os.path.abspath(path)
    MANIFEST_FILE = os.path.join(MANIFEST_DIR, "manifest.json")
    PROGRESS_MD = os.path.join(MANIFEST_DIR, "PROGRESS.md")
    REPORT_DIR = os.path.join(MANIFEST_DIR, "reports")

REPO_ROOT = os.path.abspath(os.path.join(os.path.dirname(__file__), ".."))

# Canonical mappings for non-tank subsystems
SPECIAL_MAPPINGS = {
    # Battle Core
    "battle_runtime": {
        "category": "battle_core",
        "py": "server/domain/battle/battle_runtime.py",
        "go": "server-go/internal/domain/arena/arena.go",
        "desc": "Battle runtime loop, Arena state and tick execution"
    },
    "tank_actions": {
        "category": "battle_core",
        "py": "server/domain/battle/tank_actions.py",
        "go": "server-go/internal/domain/arena/actor.go",
        "desc": "TankActor base state, stats, HP/Shield and event dispatch"
    },
    "combat_math": {
        "category": "battle_core",
        "py": "server/domain/battle/combat_math.py",
        "go": "server-go/internal/domain/combatmath/combatmath.go",
        "desc": "Bit-exact damage, defense, crit, penetration formulas"
    },
    "combat_geometry": {
        "category": "battle_core",
        "py": "server/domain/battle/combat_geometry.py",
        "go": "server-go/internal/domain/geometry/geometry.go",
        "desc": "Spatial geometry, contact radius, raycasts, distances"
    },
    "combat_protocol": {
        "category": "battle_core",
        "py": "server/domain/battle/combat_protocol.py",
        "go": "server-go/internal/domain/arena/packets.go",
        "desc": "Binary framing for scene updates, moves, skills, shields"
    },
    "battle_map": {
        "category": "battle_core",
        "py": "server/domain/battle/battle_map.py",
        "go": "server-go/internal/domain/geometry/battle_map.go",
        "desc": "Battle map walls, obstacles, portal tiles"
    },
    "robo_actions": {
        "category": "battle_core",
        "py": "server/domain/actions/robo_actions.py",
        "go": "server-go/internal/domain/arena/robo_npc.go",
        "desc": "NPC, Turret and Map Actor behaviors"
    },

    # Modes & PvE
    "pvp_modes": {
        "category": "modes_pve",
        "py": "server/domain/modes/death_mode.py",
        "go": "server-go/internal/domain/modes/map_modes.go",
        "desc": "PvP Map modes (Death, Escort, Occupy, Base, Maya, Fastfood)"
    },
    "pve_chapters": {
        "category": "modes_pve",
        "py": "server/domain/modes/pve_catalog.py",
        "go": "server-go/internal/domain/modes/pve.go",
        "desc": "PvE Chapters 1-9 progression, stages and settlement"
    },
    "world_boss": {
        "category": "modes_pve",
        "py": "server/domain/modes/world_boss.py",
        "go": "server-go/internal/domain/modes/world_boss.go",
        "desc": "World Boss battle rules and settlement"
    },
    "pk_rules": {
        "category": "modes_pve",
        "py": "server/domain/modes/pk_rules.py",
        "go": "server-go/internal/domain/modes/pk_rules.go",
        "desc": "PK room rules, Rational MVP scoring, ranked elo"
    },

    # Bots
    "bot_controller": {
        "category": "bots",
        "py": "server/domain/bots/bot_ai.py",
        "go": "server-go/internal/domain/bots/controller.go",
        "desc": "Bot AI controller main tick and state machine"
    },
    "bot_navigation": {
        "category": "bots",
        "py": "server/domain/bots/navigation.py",
        "go": "server-go/internal/domain/bots/navigation.go",
        "desc": "Bot obstacle avoidance and pathfinding"
    },
    "bot_engagement": {
        "category": "bots",
        "py": "server/domain/bots/combat_ai.py",
        "go": "server-go/internal/domain/bots/engagement.go",
        "desc": "Bot target selection, casting, and skill combos"
    },
    "bot_execution": {
        "category": "bots",
        "py": "server/domain/bots/bot_execution.py",
        "go": "server-go/internal/domain/bots/execution.go",
        "desc": "Bot execution layer: setup, teamwork, cast execution and elite hooks"
    },

    # Economy & Social
    "cosmetic_shop": {
        "category": "economy",
        "py": "server/app/economy/cosmetic_shop.py",
        "go": "server-go/internal/app/economy/cosmetic_shop.go",
        "desc": "Cosmetic shop catalog, preview, buy, and inventory sync"
    },
    "normal_shop": {
        "category": "economy",
        "py": "server/app/economy/normal_shop.py",
        "go": "server-go/internal/app/economy/normal_shop.go",
        "desc": "Normal shop receipts, HMAC proof, and currency purchase"
    },
    "progression": {
        "category": "economy",
        "py": "server/app/economy/progression.py",
        "go": "server-go/internal/app/economy/progression.go",
        "desc": "Tank upgrades, skins, halos, boosters, crystals, military rank"
    },
    "guilds": {
        "category": "economy",
        "py": "server/app/economy/guilds.py",
        "go": "server-go/internal/app/economy/guilds.go",
        "desc": "Guild creation, roster, donations, skills"
    },
    "mail": {
        "category": "economy",
        "py": "server/app/lobby/offline_mail.py",
        "go": "server-go/internal/app/economy/mail.go",
        "desc": "System and player mail with item attachments"
    },

    # Lobby & Rooms
    "lobby_handler": {
        "category": "lobby_rooms",
        "py": "server/app/lobby/handler.py",
        "go": "server-go/internal/app/lobby/handler.go",
        "desc": "Lobby request routing and protocol handlers"
    },
    "rooms_hub": {
        "category": "lobby_rooms",
        "py": "server/app/lobby/multiplayer_gate.py",
        "go": "server-go/internal/app/rooms/hub.go",
        "desc": "Rooms hub, state machine, matchmaking and ready barrier"
    },
    "rooms_bridge": {
        "category": "lobby_rooms",
        "py": "server/app/lobby/rooms_bridge.py",
        "go": "server-go/internal/app/lobby/rooms_bridge.go",
        "desc": "Lobby to rooms dispatch and session sync"
    },

    # Transport & Protocol
    "tcp_bridge": {
        "category": "transport_protocol",
        "py": "server/adapters/tcp/sixcube_server.py",
        "go": "server-go/internal/transport/tcpbridge/server.go",
        "desc": "TCP Flash client framing and session bridge"
    },
    "ws_bridge": {
        "category": "transport_protocol",
        "py": "server/adapters/http/ws_handler.py",
        "go": "server-go/internal/transport/wsbridge/handler.go",
        "desc": "WebSocket HTML5 transport and frame codecs"
    },

    # Battle helpers and entry/progression paths
    "battle_data": {
        "category": "battle_core",
        "py": "server/domain/battle/combat_data.py",
        "go": "server-go/internal/gamedata/catalog.go",
        "desc": "Client table loading (SkillData/BulletExhibit), tank stats, duplicate-ID policy"
    },
    "battle_entry": {
        "category": "battle_core",
        "py": "server/domain/battle/battle_entry.py",
        "go": "server-go/internal/app/battle/manager.go",
        "desc": "Initial battle snapshot, NotifyBattleEnter/NotifySelfData/NotifyOtherList"
    },
    "battle_progression": {
        "category": "battle_core",
        "py": "server/domain/battle/battle_levels.py",
        "go": "server-go/internal/app/battle/commit.go",
        "desc": "Battle-only BattleExp level progression and post-match rewards"
    },
    "borrowed_e": {
        "category": "battle_core",
        "py": "server/domain/battle/borrowed_e.py",
        "go": "server-go/internal/domain/tanks/kakashi.go",
        "desc": "Kakashi borrowed-E executor, donor boundaries and persistent cast state"
    },
    "crystal_combat": {
        "category": "battle_core",
        "py": "server/domain/battle/crystal_combat.py",
        "go": "server-go/internal/domain/arena/crystal_combat.go",
        "desc": "Crystal stat bonuses, crit, vamp, regen, and CDR applied in combat"
    },
    "guild_combat": {
        "category": "battle_core",
        "py": "server/domain/battle/guild_combat.py",
        "go": "server-go/internal/domain/arena/guild_combat.go",
        "desc": "Guild passive skills and active guild combat effects"
    },
    "tank_registry": {
        "category": "battle_core",
        "py": "server/domain/actions/registry.py",
        "go": "server-go/internal/domain/tanks/factory.go",
        "desc": "Tank action class registry and tank-ID mapping"
    },

    # Lobby subsystems
    "prebattle_selection": {
        "category": "lobby_rooms",
        "py": "server/domain/battle/prebattle_selection.py",
        "go": "server-go/internal/app/rooms/prebattle.go",
        "desc": "Native select/lock packets and 60s prebattle selection"
    },
    "lobby_characters": {
        "category": "lobby_rooms",
        "py": "server/app/lobby/characters.py",
        "go": "server-go/internal/app/lobby/starter.go",
        "desc": "Character list/info/rename, starter appearance and lobby templates"
    },
    "lobby_inventory": {
        "category": "lobby_rooms",
        "py": "server/app/lobby/inventory.py",
        "go": "server-go/internal/app/economy/crystals.go",
        "desc": "Inventory, crystals, mail rewards and offline mail"
    },
    "lobby_social": {
        "category": "lobby_rooms",
        "py": "server/app/lobby/guilds.py",
        "go": "server-go/internal/app/economy/guilds.go",
        "desc": "Guilds, guild protocol, military rank and social packets"
    },
    "lobby_battle": {
        "category": "lobby_rooms",
        "py": "server/app/lobby/multiplayer_rooms.py",
        "go": "server-go/internal/app/rooms/hub.go",
        "desc": "Multiplayer battle/rooms flow, ranked match entry"
    },
    "lobby_settings": {
        "category": "lobby_rooms",
        "py": "server/app/lobby/player_settings.py",
        "go": "server-go/internal/app/lobby/handler.go",
        "desc": "Player settings, display locale and CAPI"
    },

    # Economy / admin
    "skin_effects": {
        "category": "economy",
        "py": "server/domain/battle/skin_effects.py",
        "go": "server-go/internal/app/economy/tank_progression.go",
        "desc": "Presentation-only skin ID translation maps"
    },
    "admin": {
        "category": "economy",
        "py": "server/app/admin/admin_accounts.py",
        "go": "server-go/internal/app/economy/admin.go",
        "desc": "Admin accounts, lifecycle, entitlements and admin buff"
    },
    "economy_actions": {
        "category": "economy",
        "py": "server/domain/actions/economy_actions.py",
        "go": "server-go/internal/app/economy/normal_shop.go",
        "desc": "In-battle economy actions (pickups, boxes, rewards)"
    },
    "persistence": {
        "category": "economy",
        "py": "server/adapters/persistence/storage.py",
        "go": "server-go/internal/store/postgres/db.go",
        "desc": "Storage, auth store, battle persistence and world-boss store"
    },

    # Transport, config and bootstrap
    "http_transport": {
        "category": "transport_protocol",
        "py": "server/adapters/http/http_server.py",
        "go": "server-go/internal/transport/httpserver/router.go",
        "desc": "HTTP server, HTML5 bridge, static assets and hardening"
    },
    "tcp_protocol": {
        "category": "transport_protocol",
        "py": "server/adapters/tcp/sixcube_packets.py",
        "go": "server-go/internal/protocol/rooms.go",
        "desc": "Sixcube packet builders, TCP policy and room bridge"
    },
    "config": {
        "category": "transport_protocol",
        "py": "server/config.py",
        "go": "server-go/internal/config/config.go",
        "desc": "Server configuration and environment parsing"
    },
    "launcher": {
        "category": "transport_protocol",
        "py": "server/launcher.py",
        "go": "server-go/cmd/bangbang-server/main.go",
        "desc": "Process bootstrap, listeners and graceful shutdown"
    }
}

# Extra Python/Go files that belong to a manifest unit but are not the primary
# path. This covers Python modules that were merged into one Go file/package.
GROUP_FILE_LISTS = {
    "battle_runtime": {
        "py_files": [
            "server/domain/battle/battle_entry.py",
            "server/domain/battle/battle_levels.py",
            "server/domain/battle/battle_participants.py",
            "server/domain/battle/prebattle_selection.py",
        ],
        "go_files": [
            "server-go/internal/app/battle/manager.go",
            "server-go/internal/app/battle/shared.go",
            "server-go/internal/app/battle/commit.go",
            "server-go/internal/app/rooms/prebattle.go",
            "server-go/internal/domain/modes/entry_snapshot.go",
            "server-go/internal/clock/clock.go",
            "server-go/internal/domain/arena/deadline.go",
        ],
    },
    "tank_actions": {
        "py_files": [
            "server/domain/battle/melee_common.py",
            "server/domain/battle/battle_participants.py",
        ],
        "go_files": [
            "server-go/internal/domain/arena/behavior.go",
            "server-go/internal/domain/tanks/kit_helpers.go",
        ],
    },
    "robo_actions": {
        "py_files": ["server/domain/battle/map_objects.py"],
        "go_files": [],
    },
    "battle_map": {
        "py_files": ["server/domain/battle/map_portals.py"],
        "go_files": [],
    },
    "battle_data": {
        "py_files": [],
        "go_files": [
            "server-go/internal/gamedata/xml.go",
            "server-go/internal/gamedata/manifest.go",
            "server-go/internal/gamedata/worldboss.go",
        ],
    },
    "tcp_protocol": {
        "py_files": ["server/adapters/tcp/policy.py"],
        "go_files": [
            "server-go/internal/protocol/messages.go",
            "server-go/internal/protocol/economy.go",
            "server-go/internal/protocol/progression.go",
            "server-go/internal/protocol/social.go",
            "server-go/internal/transport/tcpbridge/server.go",
        ],
    },
    "launcher": {
        "py_files": [],
        "go_files": ["server-go/internal/bootstrap/bootstrap.go"],
    },
    "economy_actions": {
        "py_files": [],
        "go_files": ["server-go/internal/app/economy/ledger.go"],
    },
    "pvp_modes": {
        "py_files": [
            "server/domain/modes/base_mode.py",
            "server/domain/modes/cow_objectives.py",
            "server/domain/modes/death_city.py",
            "server/domain/modes/escort_mode.py",
            "server/domain/modes/fastfood_map.py",
            "server/domain/modes/lightning_map.py",
            "server/domain/modes/maya_map.py",
            "server/domain/modes/occupy_rules.py",
            "server/domain/modes/quicksand_map.py",
            "server/domain/modes/totem_objectives.py",
        ],
        "go_files": [],
    },
    "pve_chapters": {
        "py_files": [
            "server/domain/modes/pve_balance.py",
            "server/domain/modes/pve_bio.py",
            "server/domain/modes/pve_bomb_puzzles.py",
            "server/domain/modes/pve_boss_tactics.py",
            "server/domain/modes/pve_boss_tactics_v2.py",
            "server/domain/modes/pve_bosses.py",
            "server/domain/modes/pve_chapter1.py",
            "server/domain/modes/pve_chapter2.py",
            "server/domain/modes/pve_chapter3.py",
            "server/domain/modes/pve_chapter4.py",
            "server/domain/modes/pve_chapter5.py",
            "server/domain/modes/pve_chapter6.py",
            "server/domain/modes/pve_chapter7.py",
            "server/domain/modes/pve_chapter8_9.py",
            "server/domain/modes/pve_dooku.py",
            "server/domain/modes/pve_factory505.py",
            "server/domain/modes/pve_final_attacks.py",
            "server/domain/modes/pve_hazards.py",
            "server/domain/modes/pve_local_late.py",
            "server/domain/modes/pve_local_mechanics.py",
            "server/domain/modes/pve_movement.py",
            "server/domain/modes/pve_npc.py",
            "server/domain/modes/pve_progress.py",
            "server/domain/modes/pve_rules.py",
            "server/domain/modes/pve_scoring.py",
            "server/domain/modes/pve_shots.py",
            "server/domain/modes/pve_spawn_exits.py",
            "server/domain/modes/pve_stamina.py",
            "server/domain/modes/pve_support.py",
            "server/domain/modes/pve_tactics.py",
            "server/domain/modes/pve_transport_traps.py",
        ],
        "go_files": [],
    },
    "world_boss": {
        "py_files": [
            "server/domain/modes/world_boss_data.py",
            "server/domain/modes/world_boss_mode.py",
        ],
        "go_files": [],
    },
    "bot_controller": {
        "py_files": [
            "server/domain/bots/bot_ai01.py",
            "server/domain/bots/bot_ai02.py",
            "server/domain/bots/bot_ai03.py",
            "server/domain/bots/bot_ai04.py",
            "server/domain/bots/bot_ai05.py",
            "server/domain/bots/bot_ai06.py",
            "server/domain/bots/bot_ai07.py",
            "server/domain/bots/bot_ai08.py",
            "server/domain/bots/bot_ai09.py",
            "server/domain/bots/bot_ai10.py",
            "server/domain/bots/bot_ai11.py",
            "server/domain/bots/bot_ai12.py",
            "server/domain/bots/bot_ai13.py",
            "server/domain/bots/bot_ai14.py",
            "server/domain/bots/bot_ai15.py",
            "server/domain/bots/bot_ai16.py",
            "server/domain/bots/bot_ai17.py",
            "server/domain/bots/bot_ai18.py",
            "server/domain/bots/bot_ai19.py",
            "server/domain/bots/bot_ai20.py",
            "server/domain/bots/bot_elite.py",
            "server/domain/bots/bot_policy.py",
            "server/domain/bots/bot_guild_ai.py",
        ],
        "go_files": ["server-go/internal/domain/bots/profiles.go"],
    },
    "bot_engagement": {
        "py_files": [
            "server/domain/bots/bot_engagement.py",
            "server/domain/bots/bot_loadouts.py",
            "server/domain/bots/bot_cosmetics.py",
        ],
        "go_files": [],
    },
    "bot_execution": {
        "py_files": [
            "server/domain/bots/bot_setup.py",
            "server/domain/bots/bot_teamwork.py",
            "server/domain/bots/bot_elite.py",
        ],
        "go_files": [
            "server-go/internal/domain/bots/setup.go",
            "server-go/internal/domain/bots/teamwork.go",
        ],
    },
    "bot_navigation": {
        "py_files": [
            "server/domain/bots/bot_obstacles.py",
            "server/domain/bots/bot_pro_navigation.py",
            "server/domain/bots/bot_pro_hazards.py",
        ],
        "go_files": [
            "server-go/internal/domain/bots/obstacles.go",
            "server-go/internal/domain/bots/pro_navigation.go",
            "server-go/internal/domain/bots/hazards.go",
        ],
    },
    "progression": {
        "py_files": [
            "server/app/economy/tank_upgrade.py",
            "server/app/economy/tank_skins.py",
            "server/app/economy/tank_halos.py",
            "server/app/economy/boosters.py",
            "server/app/economy/shop_boxes.py",
            "server/app/economy/skin_catalog_m34.py",
            "server/app/economy/skin_catalog_m35.py",
            "server/app/economy/skin_catalog_overrides.py",
        ],
        "go_files": [
            "server-go/internal/app/economy/tank_progression.go",
            "server-go/internal/app/economy/boosters.go",
            "server-go/internal/app/economy/catalog.go",
        ],
    },
    "lobby_handler": {
        "py_files": [
            "server/app/lobby/capi.py",
            "server/app/lobby/character_info.py",
            "server/app/lobby/character_rename.py",
            "server/app/lobby/characters.py",
            "server/app/lobby/crystals.py",
            "server/app/lobby/display_locale.py",
            "server/app/lobby/guild_protocol.py",
            "server/app/lobby/guilds.py",
            "server/app/lobby/inventory.py",
            "server/app/lobby/mail_rewards.py",
            "server/app/lobby/military_rank.py",
            "server/app/lobby/multiplayer_battle.py",
            "server/app/lobby/multiplayer_rooms.py",
            "server/app/lobby/offline_mail.py",
            "server/app/lobby/player_settings.py",
            "server/app/lobby/ranked_matches.py",
            "server/app/lobby/starter_appearance.py",
        ],
        "go_files": [
            "server-go/internal/app/lobby/starter.go",
            "server-go/internal/app/lobby/templates.go",
            "server-go/internal/app/economy/guilds.go",
            "server-go/internal/app/economy/crystals.go",
            "server-go/internal/app/economy/mail.go",
            "server-go/internal/app/economy/military_rank.go",
            "server-go/internal/app/rooms/hub.go",
            "server-go/internal/app/battle/ranked_commit.go",
        ],
    },
    "rooms_hub": {
        "py_files": [
            "server/app/lobby/multiplayer_rooms.py",
            "server/app/lobby/multiplayer_battle.py",
            "server/app/lobby/ranked_matches.py",
        ],
        "go_files": [
            "server-go/internal/app/rooms/barrier.go",
            "server-go/internal/app/rooms/prebattle.go",
            "server-go/internal/app/rooms/protocol_v1.go",
            "server-go/internal/app/rooms/types.go",
            "server-go/internal/app/battle/ranked_commit.go",
            "server-go/internal/domain/ranked/ranked.go",
        ],
    },
    "rooms_bridge": {
        "py_files": [
            "server/app/lobby/multiplayer_gate.py",
            "server/app/lobby/multiplayer_rooms.py",
        ],
        "go_files": [],
    },
    "tcp_bridge": {
        "py_files": [
            "server/adapters/tcp/sixcube_packets.py",
            "server/adapters/tcp/policy.py",
        ],
        "go_files": [
            "server-go/internal/protocol/codec.go",
            "server-go/internal/protocol/frame.go",
            "server-go/internal/protocol/packets.go",
        ],
    },
    "ws_bridge": {
        "py_files": ["server/adapters/http/html5_bridge.py"],
        "go_files": ["server-go/internal/transport/wsbridge/guard.go"],
    },
    "http_transport": {
        "py_files": ["server/adapters/http/html5_bridge.py"],
        "go_files": [
            "server-go/internal/transport/httpserver/assets.go",
            "server-go/internal/transport/httpserver/auth.go",
            "server-go/internal/transport/httpserver/bots.go",
            "server-go/internal/transport/httpserver/capi.go",
            "server-go/internal/transport/httpserver/hardening.go",
            "server-go/internal/transport/httpserver/social_admin.go",
        ],
    },
    "admin": {
        "py_files": [
            "server/app/admin/account_entitlements_m813.py",
            "server/app/admin/account_lifecycle.py",
            "server/app/admin/admin_buff.py",
        ],
        "go_files": ["server-go/internal/transport/httpserver/social_admin.go"],
    },
    "persistence": {
        "py_files": [
            "server/adapters/persistence/auth_store.py",
            "server/adapters/persistence/battle_persistence.py",
            "server/adapters/persistence/server_logging.py",
            "server/adapters/persistence/storage_import.py",
            "server/adapters/persistence/world_boss_store.py",
        ],
        "go_files": [
            "server-go/internal/app/auth/service.go",
            "server-go/internal/app/auth/password.go",
            "server-go/internal/app/auth/ratelimit.go",
            "server-go/internal/app/battle/commit.go",
            "server-go/internal/app/battle/pve_worldboss.go",
            "server-go/internal/session/cache.go",
            "server-go/internal/session/client_session.go",
            "server-go/internal/session/registry.go",
            "server-go/internal/store/postgres/sqlcdb/models.go",
        ],
    },
    "borrowed_e": {
        "py_files": [
            "server/domain/battle/borrowed_e_rules.py",
            "server/domain/battle/kakashi_borrowing.py",
        ],
        "go_files": ["server-go/internal/domain/arena/behavior.go"],
    },
    "tank_quanvu": {
        "py_files": ["server/domain/battle/quanvu_hint.py"],
        "go_files": [],
    },
    "cosmetic_shop": {
        "py_files": [
            "server/app/economy/skin_catalog_m34.py",
            "server/app/economy/skin_catalog_m35.py",
            "server/app/economy/skin_catalog_overrides.py",
            "server/app/economy/tank_skins.py",
            "server/app/economy/tank_halos.py",
        ],
        "go_files": [
            "server-go/internal/app/economy/catalog.go",
            "server-go/internal/app/economy/tank_progression.go",
        ],
    },
}


def load_manifest() -> Dict[str, Any]:
    if os.path.exists(MANIFEST_FILE):
        with open(MANIFEST_FILE, "r", encoding="utf-8") as f:
            return json.load(f)
    return {}


def save_manifest(manifest: Dict[str, Any]):
    os.makedirs(MANIFEST_DIR, exist_ok=True)
    with open(MANIFEST_FILE, "w", encoding="utf-8") as f:
        json.dump(manifest, f, indent=2, ensure_ascii=False)
    generate_progress_markdown(manifest)


def discover_all_entries() -> Dict[str, Any]:
    existing = load_manifest()
    result = {}

    # 1. Add Special Mappings
    for key, spec in SPECIAL_MAPPINGS.items():
        entry = existing.get(key, {})
        group = GROUP_FILE_LISTS.get(key, {})
        entry.update({
            "key": key,
            "category": spec["category"],
            "py": spec["py"],
            "go": spec["go"],
            "desc": spec["desc"],
            "status": entry.get("status", "pending"),
            "notes": entry.get("notes", ""),
            "py_files": group.get("py_files", entry.get("py_files", [])),
            "go_files": group.get("go_files", entry.get("go_files", [])),
            "py_exists": os.path.exists(os.path.join(REPO_ROOT, spec["py"])),
            "go_exists": os.path.exists(os.path.join(REPO_ROOT, spec["go"])) if spec["go"] else False,
        })
        result[key] = entry

    # 2. Add 91 Tanks from server/domain/actions/<tank>_actions.py
    actions_dir = os.path.join(REPO_ROOT, "server/domain/actions")

    if os.path.exists(actions_dir):
        for f in sorted(os.listdir(actions_dir)):
            if f.endswith("_actions.py") and f not in ("robo_actions.py", "economy_actions.py"):
                tank = f[:-len("_actions.py")]
                key = f"tank_{tank}"
                py_path = f"server/domain/actions/{f}"
                go_path = f"server-go/internal/domain/tanks/{tank}.go"
                group = GROUP_FILE_LISTS.get(key, {})

                entry = existing.get(key, {})
                entry.update({
                    "key": key,
                    "category": "tanks",
                    "tank_name": tank,
                    "py": py_path,
                    "go": go_path,
                    "desc": f"Tank behavior kit: {tank.title()}",
                    "status": entry.get("status", "pending"),
                    "notes": entry.get("notes", ""),
                    "py_files": group.get("py_files", entry.get("py_files", [])),
                    "go_files": group.get("go_files", entry.get("go_files", [])),
                    "py_exists": os.path.exists(os.path.join(REPO_ROOT, py_path)),
                    "go_exists": os.path.exists(os.path.join(REPO_ROOT, go_path)),
                })
                result[key] = entry

    return result


def generate_progress_markdown(manifest: Dict[str, Any]):
    categories = {
        "battle_core": "1. Battle Core & Combat Math",
        "modes_pve": "2. Modes, PvP & PvE Chapters",
        "bots": "3. Bot AI & Navigation",
        "economy": "4. Economy, Shops & Progression",
        "lobby_rooms": "5. Lobby, Rooms & Matchmaking",
        "transport_protocol": "6. Transport & Binary Protocol",
        "tanks": "7. Playable Tanks (91 Tanks)"
    }

    total = len(manifest)
    status_counts = {"pending": 0, "in_review": 0, "partial": 0, "fixed": 0, "verified": 0}
    for e in manifest.values():
        st = e.get("status", "pending")
        status_counts[st] = status_counts.get(st, 0) + 1

    pct_verified = (status_counts["verified"] / total * 100) if total else 0

    lines = [
        "# Logic Parity Review & Fix Progress Dashboard",
        "",
        f"**Tổng số mục kiểm tra:** {total} file pairs",
        f"- ⏳ **Pending (Chưa kiểm tra):** {status_counts['pending']}",
        f"- 🔍 **In Review (Đang rà soát):** {status_counts['in_review']}",
        f"- ⚠️ **Partial (Còn phần chưa port/chưa nối):** {status_counts['partial']}",
        f"- 🛠️ **Fixed (Đã sửa sơ bộ, chờ verify đủ 5 gates):** {status_counts['fixed']}",
        f"- ✅ **Verified (Đã pass đủ 5 gates & oracle test):** {status_counts['verified']}",
        f"- 📊 **Tiến độ Verified thật:** {pct_verified:.1f}%",
        "",
        "---",
        ""
    ]

    for cat_id, cat_title in categories.items():
        cat_items = [v for v in manifest.values() if v.get("category") == cat_id]
        cat_items.sort(key=lambda x: x["key"])
        lines.append(f"## {cat_title} ({len(cat_items)} mục)")
        lines.append("")
        lines.append("| Mục / Tank | Python Source | Go Source | Trạng thái | Ghi chú |")
        lines.append("|---|---|---|---|---|")

        for it in cat_items:
            status_icon = {
                "pending": "⏳ Pending",
                "in_review": "🔍 Reviewing",
                "partial": "⚠️ Partial",
                "fixed": "🛠️ Fixed",
                "verified": "✅ Verified"
            }.get(it.get("status"), "⏳ Pending")

            py_link = f"`{it['py']}`"
            if it.get("go"):
                go_link = f"`{it['go']}`"
            elif it.get("desc", "").startswith("MISSING"):
                go_link = "_❌ MISSING_"
            else:
                go_link = "_N/A_"
            notes = it.get("notes", "").replace("|", "/")
            extra = []
            if it.get("py_files"):
                extra.append(f"+{len(it['py_files'])} py")
            if it.get("go_files"):
                extra.append(f"+{len(it['go_files'])} go")
            if extra:
                notes = f"[{', '.join(extra)}] {notes}".strip()
            lines.append(f"| **{it['key']}** | {py_link} | {go_link} | {status_icon} | {notes} |")

        lines.append("")

    with open(PROGRESS_MD, "w", encoding="utf-8") as f:
        f.write("\n".join(lines) + "\n")


PRIORITY = ["battle_core", "modes_pve", "economy", "lobby_rooms", "bots", "transport_protocol", "tanks"]


def _resolve(manifest: Dict[str, Any], key: str) -> Optional[Dict[str, Any]]:
    it = manifest.get(key)
    if not it and not key.startswith("tank_") and f"tank_{key}" in manifest:
        it = manifest[f"tank_{key}"]
    return it


def _candidates(manifest: Dict[str, Any], category: Optional[str], statuses) -> List[Dict[str, Any]]:
    out = []
    for cat in PRIORITY:
        if category and cat != category:
            continue
        items = [
            it for it in manifest.values()
            if it.get("category") == cat and it.get("status") in statuses
        ]
        items.sort(key=lambda x: x["key"])
        out.extend(items)
    return out


def _entry_public(it: Dict[str, Any]) -> Dict[str, Any]:
    return {
        "key": it["key"],
        "category": it.get("category"),
        "desc": it.get("desc", ""),
        "py": it.get("py"),
        "go": it.get("go"),
        "py_files": it.get("py_files", []),
        "go_files": it.get("go_files", []),
        "status": it.get("status", "pending"),
        "notes": it.get("notes", ""),
        "report": os.path.relpath(os.path.join(REPORT_DIR, f"{it['key']}.md"), REPO_ROOT),
    }


def cmd_status(manifest: Dict[str, Any]):
    total = len(manifest)
    counts = {}
    by_cat = {}
    for it in manifest.values():
        st = it.get("status", "pending")
        counts[st] = counts.get(st, 0) + 1
        cat = it.get("category", "other")
        by_cat.setdefault(cat, {})
        by_cat[cat][st] = by_cat[cat].get(st, 0) + 1

    print("=" * 60)
    print(" BANG BANG: PYTHON -> GO LOGIC PARITY DASHBOARD")
    print("=" * 60)
    print(f"Tổng số modules/tanks: {total}")
    for st, cnt in sorted(counts.items()):
        print(f"  - {st.upper():<12}: {cnt:>4} ({cnt/total*100:5.1f}%)")
    print("-" * 60)
    print("Chi tiết theo phân hệ:")
    for cat, c_counts in sorted(by_cat.items()):
        cat_total = sum(c_counts.values())
        ver = c_counts.get("verified", 0)
        print(f"  [{cat:<20}] {ver:>3}/{cat_total:<3} ({ver/cat_total*100:5.1f}%) | "
              f"pending: {c_counts.get('pending', 0)}, in_review: {c_counts.get('in_review', 0)}, "
              f"partial: {c_counts.get('partial', 0)}, fixed: {c_counts.get('fixed', 0)}, verified: {ver}")
    print("=" * 60)
    print(f"Xem file dashboard đầy đủ tại: {os.path.relpath(PROGRESS_MD, REPO_ROOT)}")


def cmd_next(manifest: Dict[str, Any], category: Optional[str] = None, as_json: bool = False,
             include_fixed: bool = False):
    statuses = ("pending", "in_review", "partial", "fixed") if include_fixed else ("pending", "in_review", "partial")
    candidates = _candidates(manifest, category, statuses)
    if not candidates:
        if as_json:
            print(json.dumps({"item": None, "message": "Tất cả các mục trong phạm vi đã được hoàn thành!"}, ensure_ascii=False))
        else:
            print("Tất cả các mục trong phạm vi đã được hoàn thành!")
        return

    it = candidates[0]
    if as_json:
        print(json.dumps({"item": _entry_public(it)}, ensure_ascii=False, indent=2))
        return

    print("MỤC TIẾP THEO CẦN REVIEW:")
    print(f"  Key       : {it['key']}")
    print(f"  Category  : {it['category']}")
    print(f"  Mô tả     : {it.get('desc', '')}")
    print(f"  Python    : {it['py']}")
    print(f"  Go        : {it['go']}")
    if it.get("py_files"):
        print(f"  Python+   : {', '.join(it['py_files'])}")
    if it.get("go_files"):
        print(f"  Go+       : {', '.join(it['go_files'])}")
    print(f"  Trạng thái: {it.get('status')}")
    print(f"  Report    : {os.path.relpath(os.path.join(REPORT_DIR, it['key'] + '.md'), REPO_ROOT)}")
    print("\nCâu lệnh gợi ý cho Agent:")
    print(f"  \"Hãy review logic giữa {it['py']} và {it['go']} theo docs/agents/parity-bug-hunting.md (truy vết 4 lớp + 5 Hard Gates), ghi report và thêm test đối chiếu Python.\"")


def cmd_batch(manifest: Dict[str, Any], limit: int, category: Optional[str], as_json: bool,
              include_in_review: bool = False, include_fixed: bool = False):
    statuses_list = ["pending"]
    if include_in_review:
        statuses_list.extend(["in_review", "partial"])
    if include_fixed:
        statuses_list.append("fixed")
    statuses = tuple(statuses_list)
    candidates = _candidates(manifest, category, statuses)
    items = candidates[:max(0, limit)]

    if as_json:
        print(json.dumps({"items": [_entry_public(it) for it in items]}, ensure_ascii=False, indent=2))
        return

    if not items:
        print("Không còn mục nào cần review trong phạm vi này.")
        return

    print(f"BATCH REVIEW ({len(items)} mục):")
    for it in items:
        print(f"  - {it['key']:<28} [{it['category']}] {it['py']} -> {it['go']}")


def cmd_coverage(manifest: Dict[str, Any]):
    import glob

    mapped_py = set()
    mapped_go = set()
    for it in manifest.values():
        if it.get("py"):
            mapped_py.add(it["py"])
        mapped_py.update(it.get("py_files", []))
        if it.get("go"):
            mapped_go.add(it["go"])
        mapped_go.update(it.get("go_files", []))

    py_files = sorted(
        p for p in glob.glob(os.path.join(REPO_ROOT, "server/**/*.py"), recursive=True)
        if "__pycache__" not in p
        and os.path.basename(p) != "__init__.py"
        # Native C++ backend is intentionally not ported (ADR-0003: HTML5 only).
        and not p.endswith("/adapters/native/cpp_backend.py")
    )
    go_files = sorted(
        p for p in glob.glob(os.path.join(REPO_ROOT, "server-go/**/*.go"), recursive=True)
        if not p.endswith("_test.go")
        and "/store/postgres/sqlcdb/" not in p
        and "/store/postgres/pgtest/" not in p
        and not p.endswith("/migrations/embed.go")
        and not p.endswith("/tanks/playable_gen.go")
        and "/internal/pycompat/" not in p
    )

    unmapped_py = [os.path.relpath(p, REPO_ROOT) for p in py_files if os.path.relpath(p, REPO_ROOT) not in mapped_py]
    unmapped_go = [os.path.relpath(p, REPO_ROOT) for p in go_files if os.path.relpath(p, REPO_ROOT) not in mapped_go]

    print("=" * 60)
    print(" PARITY COVERAGE GAPS")
    print("=" * 60)
    print(f"Python files mapped: {len(py_files) - len(unmapped_py)}/{len(py_files)}")
    print(f"Go files mapped    : {len(go_files) - len(unmapped_go)}/{len(go_files)}")
    print("-" * 60)
    print(f"UNMAPPED PYTHON ({len(unmapped_py)}):")
    for p in unmapped_py:
        print(f"  {p}")
    print("-" * 60)
    print(f"UNMAPPED GO ({len(unmapped_go)}):")
    for p in unmapped_go:
        print(f"  {p}")
    print("=" * 60)


VALID_STATUSES = ("pending", "in_review", "partial", "fixed", "verified")

UNFINISHED_PATTERNS = [
    re.compile(r"\bchưa\s+(?:port|nối|triển\s*khai|xong|hoàn\s*thành|hỗ\s*trợ|có\s+bản\s+go)\b", re.IGNORECASE),
    re.compile(r"\b(?:not\s+ported|not\s+wired|unwired|missing\s+in\s+go|unimplemented)\b", re.IGNORECASE),
    re.compile(r"\b(?:todo|fixme|wip)\b", re.IGNORECASE),
]

NEGATED_CONTEXT_RE = re.compile(
    r"(?:không\s+(?:có|còn)|0\s+|no\s+|zero\s+|none\b|đã\s+(?:sửa|nối|port)\s+.*)",
    re.IGNORECASE,
)

REQUIRED_REPORT_SECTIONS = (
    "## Findings",
    "## Function map",
    "## Cross-package callers/callees audit",
    "## Tests added / run",
)

MEGA_UNIT_PY_THRESHOLD = 5


def _report_path(key: str) -> str:
    return os.path.join(REPORT_DIR, f"{key}.md")


def _extract_markdown_section(content: str, heading: str) -> Optional[str]:
    pattern = re.compile(
        rf"^{re.escape(heading)}\s*$\n(.*?)(?=^##\s|\Z)",
        re.MULTILINE | re.DOTALL,
    )
    m = pattern.search(content)
    return m.group(1) if m else None


def _has_unfinished_disclaimer(text: str) -> Optional[str]:
    for raw_line in text.splitlines():
        line = raw_line.strip()
        if not line or line.startswith("<!--"):
            continue
        for pat in UNFINISHED_PATTERNS:
            m = pat.search(line)
            if not m:
                continue
            prefix = line[:m.start()]
            if NEGATED_CONTEXT_RE.search(prefix):
                continue
            return line
    return None


def _section_has_non_empty_body(section: str) -> bool:
    for raw_line in section.splitlines():
        line = raw_line.strip()
        if not line or line in ("-", "*", "- ", "* "):
            continue
        if line.startswith("<!--") and line.endswith("-->"):
            continue
        return True
    return False


def _table_has_data_row(section: str) -> bool:
    pipe_rows = []
    for raw_line in section.splitlines():
        line = raw_line.strip()
        if not line.startswith("|"):
            continue
        # Skip markdown separator rows like |---|---|
        cells = [c.strip() for c in line.strip("|").split("|")]
        if all(set(c) <= {"-", ":"} and c for c in cells):
            continue
        pipe_rows.append(cells)
    # First non-separator row is header; require at least 1 populated data row after header.
    for row in pipe_rows[1:]:
        if any(cell for cell in row):
            return True
    return False


def _is_smoke_only_notes(notes: str) -> bool:
    if not notes:
        return False
    if "TestAll91" not in notes:
        return False
    # Treat as smoke-only when notes only mention TestAll91 (and optionally build/arena pass)
    # without naming any unit-specific or oracle test.
    other_tests = re.findall(r"\bTest[A-Z][A-Za-z0-9_]*\b", notes)
    non_smoke = [t for t in other_tests if not t.startswith("TestAll91")]
    if non_smoke:
        return False
    if re.search(r"(?:oracle|golden|diff_test|parity_test|_test\.go|go test\s+-run)", notes, re.IGNORECASE):
        return False
    return True


def validate_verified_gate(it: Dict[str, Any], notes: str = "") -> Tuple[List[str], List[str]]:
    """Validate the 5 Hard Gates from docs/agents/parity-bug-hunting.md.

    Returns (errors, warnings). Any error blocks `mark <key> verified`.
    """
    errors: List[str] = []
    warnings: List[str] = []
    eff_notes = notes if notes else it.get("notes", "")

    # Gate 1: Go implementation must exist (either primary `go` or at least one `go_files` entry)
    go_path = it.get("go", "")
    all_go_paths = [p for p in ([go_path] + list(it.get("go_files", []))) if p]
    existing_go_paths = [p for p in all_go_paths if os.path.exists(os.path.join(REPO_ROOT, p))]
    if it.get("desc", "").startswith("MISSING") or not existing_go_paths:
        errors.append(
            "Gate 1 (Missing Go target): Go implementation is missing or unmapped; cannot mark `verified` (use `partial` or `in_review`)."
        )
    elif go_path and not os.path.exists(os.path.join(REPO_ROOT, go_path)):
        warnings.append(
            f"Primary Go path `{go_path}` does not exist on disk (covered via go_files: {', '.join(existing_go_paths)})."
        )

    # Gate 2: Parity report must exist with required filled sections
    rpath = _report_path(it["key"])
    rel_rpath = os.path.relpath(rpath, REPO_ROOT)
    report_text = ""
    if not os.path.exists(rpath):
        errors.append(
            f"Gate 2 (Missing report): `{rel_rpath}` does not exist. Run `python3 tools/parity_reviewer.py report {it['key']}` and fill it in first."
        )
    else:
        with open(rpath, "r", encoding="utf-8") as f:
            report_text = f.read()
        for heading in REQUIRED_REPORT_SECTIONS:
            sec = _extract_markdown_section(report_text, heading)
            if sec is None:
                errors.append(f"Gate 2 (Incomplete report): `{rel_rpath}` is missing section `{heading}`.")
                continue
            if heading == "## Function map":
                if not _table_has_data_row(sec):
                    errors.append(f"Gate 2 (Empty Function map): `{rel_rpath}` `{heading}` has no data rows.")
            elif heading in ("## Cross-package callers/callees audit", "## Tests added / run"):
                if not _section_has_non_empty_body(sec):
                    errors.append(f"Gate 2 (Empty section): `{rel_rpath}` `{heading}` is empty.")

    # Gate 3: No unfinished / unwired disclaimers in notes or report
    if eff_notes:
        hit = _has_unfinished_disclaimer(eff_notes)
        if hit:
            errors.append(
                f"Gate 3 (Unfinished disclaimer in notes): `{hit}`. Use status `partial` or `in_review` until wired/ported."
            )
    if report_text:
        for heading in ("## Findings", "## Cross-package callers/callees audit"):
            sec = _extract_markdown_section(report_text, heading)
            if sec:
                hit = _has_unfinished_disclaimer(sec)
                if hit:
                    errors.append(
                        f"Gate 3 (Unfinished item in `{heading}`): `{hit}`. Resolve or mark `partial`."
                    )

    # Gate 4: Reject smoke-test-only verification (`TestAll91` alone)
    tests_sec = _extract_markdown_section(report_text, "## Tests added / run") if report_text else ""
    oracle_sec = _extract_markdown_section(report_text, "## Python-oracle verification") if report_text else ""
    combined_test_info = "\n".join(s for s in (tests_sec or "", oracle_sec or "") if s)
    if _is_smoke_only_notes(eff_notes):
        if not combined_test_info or _is_smoke_only_notes(combined_test_info):
            errors.append(
                "Gate 4 (Smoke-only verification): `TestAll91` alone is insufficient for `verified`; add and record a targeted unit/E2E or Python-oracle test."
            )
    elif report_text and tests_sec and "TestAll91" in tests_sec and _is_smoke_only_notes(tests_sec) and not (oracle_sec and _section_has_non_empty_body(oracle_sec)):
        errors.append(
            "Gate 4 (Smoke-only report): `## Tests added / run` only cites `TestAll91`; record targeted unit/E2E or Python-oracle verification."
        )

    # Advisory warning for Mega-Units
    py_extra = len(it.get("py_files", []))
    if py_extra >= MEGA_UNIT_PY_THRESHOLD:
        warnings.append(
            f"Mega-unit (+{py_extra} extra Python files): ensure per-file/per-map matrix is covered in `{rel_rpath}`."
        )

    return errors, warnings


def _run_static_smell_scan() -> Dict[str, List[str]]:
    """Run lightweight repo-wide parity smell scans matching docs/agents/parity-bug-hunting.md §4."""
    import glob

    smells: Dict[str, List[str]] = {
        "math_round": [],
        "unstable_sort_slice": [],
        "cooldown_nil_stub": [],
        "delta_ms_shift": [],
    }
    go_internal = os.path.join(REPO_ROOT, "server-go", "internal")
    if not os.path.exists(go_internal):
        return smells

    for path in sorted(glob.glob(os.path.join(go_internal, "**", "*.go"), recursive=True)):
        if path.endswith("_test.go") or "/pycompat/" in path:
            continue
        rel = os.path.relpath(path, REPO_ROOT)
        try:
            with open(path, "r", encoding="utf-8") as f:
                lines = f.readlines()
        except OSError:
            continue
        in_domain_or_app = rel.startswith("server-go/internal/domain/") or rel.startswith("server-go/internal/app/")
        for idx, line in enumerate(lines, 1):
            stripped = line.strip()
            if stripped.startswith("//"):
                continue
            if "math.Round(" in line:
                smells["math_round"].append(f"{rel}:{idx}: {stripped}")
            if in_domain_or_app and "sort.Slice(" in line:
                smells["unstable_sort_slice"].append(f"{rel}:{idx}: {stripped}")
            if "CooldownMS(" in line and ", nil)" in line:
                smells["cooldown_nil_stub"].append(f"{rel}:{idx}: {stripped}")
            if rel.startswith("server-go/internal/domain/") and "+= deltaMS" in line:
                smells["delta_ms_shift"].append(f"{rel}:{idx}: {stripped}")
    return smells


def cmd_report(manifest: Dict[str, Any], key: str):
    it = _resolve(manifest, key)
    if not it:
        print(f"Không tìm thấy mục '{key}' trong manifest.", file=sys.stderr)
        sys.exit(1)
    os.makedirs(REPORT_DIR, exist_ok=True)
    path = _report_path(it["key"])
    if not os.path.exists(path):
        py_files = [it["py"]] + it.get("py_files", [])
        go_files = [it["go"]] + it.get("go_files", [])
        template = [
            f"# Parity review: {it['key']}",
            "",
            f"- Python: {', '.join(f'`{p}`' for p in py_files)}",
            f"- Go: {', '.join(f'`{p}`' for p in go_files if p) or '_MISSING_'}",
            "- Guideline: `docs/agents/parity-bug-hunting.md`",
            "- Date: ",
            "- Status: in_review",
            "",
            "## Findings",
            "",
            "| # | Severity | Area | Python behaviour | Go behaviour | Fix |",
            "|---|----------|------|------------------|--------------|-----|",
            "",
            "## Function map",
            "",
            "| Python | Go | Status | Notes |",
            "|--------|----|--------|-------|",
            "",
            "## Cross-package callers/callees audit",
            "",
            "- Callers / wiring (router, `actor.go`, `bots/`, `packets.go` post-processors): ",
            "- Shared helpers / lifecycle hook order / no-op side-effects: ",
            "- Pause/Resume `ShiftAll` & `Deadline` / concurrency (`-race` / tx): ",
            "",
            "## Known Python bugs ported faithfully",
            "",
            "- ",
            "",
            "## Python-oracle verification",
            "",
            "- ",
            "",
            "## Tests added / run",
            "",
            "- ",
            "",
        ]
        with open(path, "w", encoding="utf-8") as f:
            f.write("\n".join(template))
    print(os.path.relpath(path, REPO_ROOT))


def cmd_show(manifest: Dict[str, Any], key: str):
    it = _resolve(manifest, key)
    if not it:
        print(f"Không tìm thấy mục '{key}' trong manifest.", file=sys.stderr)
        sys.exit(1)

    pub = _entry_public(it)
    errors, warnings = validate_verified_gate(it)
    pub["report_exists"] = os.path.exists(_report_path(it["key"]))
    pub["gate_errors"] = errors
    pub["gate_warnings"] = warnings
    print(json.dumps(pub, indent=2, ensure_ascii=False))


def cmd_mark(manifest: Dict[str, Any], key: str, status: str, notes: str, force: bool = False):
    it = _resolve(manifest, key)
    if not it:
        print(f"Lỗi: Không tìm thấy mục '{key}'.", file=sys.stderr)
        sys.exit(1)

    if status not in VALID_STATUSES:
        print(f"Lỗi: status phải thuộc {VALID_STATUSES}", file=sys.stderr)
        sys.exit(1)

    if status == "verified":
        errors, warnings = validate_verified_gate(it, notes)
        for w in warnings:
            print(f"[WARN] {w}", file=sys.stderr)
        if errors and not force:
            print(f"TỪ CHỐI mark '{it['key']}' -> verified (không đạt Hard Gates):", file=sys.stderr)
            for err in errors:
                print(f"  - {err}", file=sys.stderr)
            print(
                "Hãy hoàn tất các gate trên (xem docs/agents/parity-bug-hunting.md), "
                "hoặc mark `fixed` / `partial` / `in_review` trước.",
                file=sys.stderr,
            )
            sys.exit(2)
        if errors and force:
            print(f"[FORCE OVERRIDE] Bỏ qua {len(errors)} gate error cho '{it['key']}'.", file=sys.stderr)

    it["status"] = status
    if notes:
        it["notes"] = notes

    save_manifest(manifest)
    print(f"Đã cập nhật '{it['key']}' -> {status}. Ghi chú: {it.get('notes', '')}")


def cmd_audit(
    manifest: Dict[str, Any],
    category: Optional[str] = None,
    as_json: bool = False,
    scan: bool = False,
    downgrade: bool = False,
    downgrade_to: str = "fixed",
):
    items = [
        it for it in manifest.values()
        if (not category or it.get("category") == category)
    ]
    items.sort(key=lambda x: x["key"])

    verified_items = [it for it in items if it.get("status") == "verified"]
    failing = []
    passed = []
    mega_units = []
    gate_counts = {
        "missing_go": 0,
        "missing_report": 0,
        "incomplete_report": 0,
        "unfinished_disclaimer": 0,
        "smoke_only": 0,
    }

    for it in verified_items:
        errors, warnings = validate_verified_gate(it)
        if len(it.get("py_files", [])) >= MEGA_UNIT_PY_THRESHOLD:
            mega_units.append({"key": it["key"], "category": it.get("category"), "extra_py": len(it.get("py_files", []))})
        if not errors:
            passed.append(it["key"])
            continue
        for e in errors:
            if "Gate 1" in e:
                gate_counts["missing_go"] += 1
            elif "Gate 2 (Missing report)" in e:
                gate_counts["missing_report"] += 1
            elif "Gate 2" in e:
                gate_counts["incomplete_report"] += 1
            elif "Gate 3" in e:
                gate_counts["unfinished_disclaimer"] += 1
            elif "Gate 4" in e:
                gate_counts["smoke_only"] += 1
        failing.append({
            "key": it["key"],
            "category": it.get("category"),
            "notes": it.get("notes", ""),
            "errors": errors,
            "warnings": warnings,
        })

    downgraded = []
    if downgrade and failing:
        for row in failing:
            it = manifest[row["key"]]
            is_unfinished = any("Gate 1" in e or "Gate 3" in e for e in row["errors"])
            target_status = "partial" if is_unfinished else downgrade_to
            it["status"] = target_status
            downgraded.append({"key": it["key"], "new_status": target_status})
        save_manifest(manifest)

    smells = _run_static_smell_scan() if scan else None

    if as_json:
        payload: Dict[str, Any] = {
            "category": category or "all",
            "verified_total": len(verified_items),
            "passed": len(passed),
            "failing": len(failing),
            "gate_counts": gate_counts,
            "mega_units": mega_units,
            "failing_items": failing,
            "downgraded": downgraded,
        }
        if smells is not None:
            payload["static_smells"] = smells
        print(json.dumps(payload, indent=2, ensure_ascii=False))
        return

    print("=" * 68)
    print(" PARITY VERIFICATION AUDIT (docs/agents/parity-bug-hunting.md)")
    print("=" * 68)
    print(f"Phạm vi            : {category or 'all'}")
    print(f"Verified tổng      : {len(verified_items)}")
    print(f"  - Đạt đủ 5 gates : {len(passed)}")
    print(f"  - Không đạt gate : {len(failing)}")
    print("Phân loại vi phạm:")
    print(f"  - Gate 1 (Thiếu file Go)           : {gate_counts['missing_go']}")
    print(f"  - Gate 2 (Thiếu file report)       : {gate_counts['missing_report']}")
    print(f"  - Gate 2 (Report thiếu nội dung)   : {gate_counts['incomplete_report']}")
    print(f"  - Gate 3 (Còn chưa port/chưa nối)  : {gate_counts['unfinished_disclaimer']}")
    print(f"  - Gate 4 (Chỉ smoke test TestAll91): {gate_counts['smoke_only']}")
    if mega_units:
        print("-" * 68)
        print(f"Mega-units đã verified (>= {MEGA_UNIT_PY_THRESHOLD} extra py files — nên re-audit theo từng module con):")
        for m in mega_units:
            print(f"  - {m['key']:<22} [{m['category']}] +{m['extra_py']} py")
    if failing:
        print("-" * 68)
        print("Các mục có cảnh báo nghiêm trọng nhất (Gate 1 / Gate 3 / Gate 4):")
        highlighted = [
            f for f in failing
            if any(("Gate 1" in e or "Gate 3" in e or "Gate 4" in e) for e in f["errors"])
        ]
        for f in highlighted[:25]:
            reasons = [e.split(":")[0] for e in f["errors"]]
            print(f"  - {f['key']:<24} [{f['category']}] {', '.join(reasons)}")
        if len(highlighted) > 25:
            print(f"  ... và {len(highlighted) - 25} mục khác (chạy với --json để xem toàn bộ).")
    if downgraded:
        print("-" * 68)
        print(f"Đã hạ trạng thái {len(downgraded)} mục chưa đạt gate (Gate 1/3 -> partial, còn lại -> {downgrade_to}).")
    if smells is not None:
        print("-" * 68)
        print("Static Parity Smell Scan (server-go/internal/):")
        for name, hits in smells.items():
            print(f"  - {name:<22}: {len(hits)} hits")
            for h in hits[:10]:
                print(f"      {h}")
            if len(hits) > 10:
                print(f"      ... (+{len(hits) - 10} more)")
    print("=" * 68)


def main():
    parser = argparse.ArgumentParser(description="BangBang Parity Reviewer CLI")
    parser.add_argument("--dir", default=None, help="Directory containing manifest and reports")
    subparsers = parser.add_subparsers(dest="cmd")

    subparsers.add_parser("init", help="Khởi tạo hoặc cập nhật lại toàn bộ manifest từ codebase")
    subparsers.add_parser("status", help="Xem báo cáo tổng quan tiến độ")
    subparsers.add_parser("coverage", help="Liệt kê file Python/Go chưa được map vào manifest")

    p_next = subparsers.add_parser("next", help="Lấy mục tiếp theo cần review")
    p_next.add_argument("--category", help="Lọc theo phân hệ (battle_core, tanks, economy, etc.)")
    p_next.add_argument("--include-fixed", action="store_true", help="Gồm cả mục `fixed` cần re-verify đủ 5 gates")
    p_next.add_argument("--json", action="store_true", help="Xuất JSON cho agent/orchestrator")

    p_batch = subparsers.add_parser("batch", help="Lấy N mục tiếp theo để review song song")
    p_batch.add_argument("--limit", type=int, default=3, help="Số mục tối đa (mặc định 3)")
    p_batch.add_argument("--category", help="Lọc theo phân hệ")
    p_batch.add_argument("--include-in-review", action="store_true", help="Gồm cả mục đang review dở / partial")
    p_batch.add_argument("--include-fixed", action="store_true", help="Gồm cả mục `fixed` cần re-verify đủ 5 gates")
    p_batch.add_argument("--json", action="store_true", help="Xuất JSON cho agent/orchestrator")

    p_show = subparsers.add_parser("show", help="Xem chi tiết một mục")
    p_show.add_argument("key", help="Key của mục (vd: ironman, cosmetic_shop, tank_gundam)")

    p_report = subparsers.add_parser("report", help="Tạo/in đường dẫn báo cáo parity của một mục")
    p_report.add_argument("key", help="Key của mục")

    p_mark = subparsers.add_parser("mark", help="Cập nhật trạng thái một mục")
    p_mark.add_argument("key", help="Key của mục")
    p_mark.add_argument("status", choices=list(VALID_STATUSES))
    p_mark.add_argument("--notes", default="", help="Ghi chú về các thay đổi hoặc sửa lỗi")
    p_mark.add_argument("--force", action="store_true", help="Bỏ qua Hard Gates khi mark verified (chỉ dùng thủ công)")

    p_audit = subparsers.add_parser("audit", help="Kiểm tra các mục verified theo 5 Hard Gates và quét smell toàn repo")
    p_audit.add_argument("--category", help="Lọc theo phân hệ")
    p_audit.add_argument("--scan", action="store_true", help="Quét thêm static parity smells trong server-go/internal/")
    p_audit.add_argument("--downgrade", action="store_true", help="Hạ trạng thái các mục verified không đạt gate")
    p_audit.add_argument(
        "--downgrade-to",
        choices=["pending", "in_review", "fixed"],
        default="fixed",
        help="Trạng thái hạ xuống cho các mục thiếu report/smoke-only (Gate 1/3 luôn về partial)",
    )
    p_audit.add_argument("--json", action="store_true", help="Xuất JSON")

    args = parser.parse_args()

    if args.dir:
        set_manifest_dir(args.dir)

    # Always ensure manifest is synchronized; only rewrite files on disk if changed or missing
    existing = load_manifest()
    manifest = discover_all_entries()
    if manifest != existing or not os.path.exists(MANIFEST_FILE) or not os.path.exists(PROGRESS_MD) or args.cmd == "init":
        save_manifest(manifest)

    if args.cmd == "init" or not args.cmd:
        cmd_status(manifest)
    elif args.cmd == "status":
        cmd_status(manifest)
    elif args.cmd == "coverage":
        cmd_coverage(manifest)
    elif args.cmd == "next":
        cmd_next(manifest, getattr(args, "category", None), getattr(args, "json", False), getattr(args, "include_fixed", False))
    elif args.cmd == "batch":
        cmd_batch(manifest, args.limit, args.category, args.json, args.include_in_review, args.include_fixed)
    elif args.cmd == "show":
        cmd_show(manifest, args.key)
    elif args.cmd == "report":
        cmd_report(manifest, args.key)
    elif args.cmd == "mark":
        cmd_mark(manifest, args.key, args.status, args.notes, force=args.force)
    elif args.cmd == "audit":
        cmd_audit(manifest, args.category, args.json, args.scan, args.downgrade, args.downgrade_to)


if __name__ == "__main__":
    main()
