"""Shared local arena: actor state, event order, projectiles and two-way damage.

Map 101 and radius36 remain the documented local test setup. Tank mechanics
live in their action classes; this module does not interpret raw Effect bytecode.
"""

from __future__ import annotations

import heapq
import math
import random
import struct
import time

from server.domain.actions.registry import tank_action_classes
from server.domain.battle.battle_map import BattleMap
from server.domain.battle.battle_participants import human
from server.domain.battle.combat_geometry import actor_contact, point_at, rect_contact
from server.domain.battle.combat_protocol import scene
from server.domain.battle.tank_actions import TankActions as TankActions
from server.domain.modes.pve_catalog import MAPS as PVE_MAPS

SUPPORTED_TANKS = {
    10000094,
    10000097,
    10000113,
    10000056,
    10000019,
    10000001,
    10000003,
    10000029,
    10000032,
    10000033,
    10000031,
    10000002,
    10000008,
    10000038,
    10000039,
    10000047,
    10000041,
    10000043,
    10000048,
    10000051,
    10000063,
    10000100,
    10000045,
    10000069,
    10000089,
    10000090,
    10000065,
    10000103,
    10000107,
    10000105,
    10000112,
    10000037,
    10000073,
    10000085,
    10000034,
    10000035,
    10000050,
    10000059,
    10000074,
    10000079,
    10000049,
    10000053,
    10000058,
    10000071,
    10000086,
    10000104,
    10000036,
    10000046,
    10000066,
    10000067,
    10000075,
    10000077,
    10000078,
    10000088,
    10000096,
    10000099,
    10000101,
    10000102,
    10000042,
    10000064,
    10000081,
    10000060,
    10000062,
    10000082,
    10000044,
    10000061,
    10000070,
    10000076,
    10000092,
    10000093,
    10000052,
    10000084,
    10000087,
    10000095,
    10000030,
    10000040,
    10000108,
    10000109,
    10000110,
    10000114,
    10000072,
    10000083,
    10000098,
    10000106,
    10000111,
    10000054,
    10000057,
    10000080,
    10000091,
    10000115,
    10000055,
}
DIRECTIONS = ((-1, -1), (0, -1), (1, -1), (1, 0), (1, 1), (0, 1), (-1, 1), (-1, 0), (0, 0))


class BattleArena:
    def __init__(self, state, clock=None, rng=None, *, bot_attacks=False, serial_start=0):
        self.bot_attacks = bot_attacks
        classes = tank_action_classes()
        self.state = state
        self.human_states = {
            p['object_id']: p['state'] for p in state.get('multiplayer_players', [])
        }
        self.clock = clock or (lambda: time.time_ns() // 1_000_000)
        self.rng = rng or random.Random()
        self.scene_id = state['battle']['scene_id']
        self.geometry = BattleMap(state['room'].get('map_id', 101))
        self.tank_test = self.geometry.id == 7 and state['room'].get('tank_test', False)
        self.bot_attacks = bot_attacks and not self.tank_test
        self.serial, self.event_serial = serial_start, 0
        self.pending = []
        self.active_buffs = {}
        self.objects = {}  # Live ObjInfo payloads for reconnect snapshots.
        self.pk = None
        self.bot_brains = {}
        camp = state['room'].get('camp', 1)
        spawns = {1: (444, 612), 2: (780, 804)}
        info = dict(
            acct_id=state['char_id'],
            name=state['name'],
            tank_id=state['tank_id'],
            tank_level=state['tank_level'],
            tank_strength=state.get('tank_strength', 0),
            human=True,
            human_profile_id=state['char_id'],
            tank_ext=state.get('tank_ext', 0),
            in_room=not state.get('multiplayer_left', False),
        )
        if state.get('crystal_build'):
            info['crystals'] = state['crystal_build']
        if state.get('military_build'):
            info['military'] = state['military_build']
        if state.get('guild_build'):
            info['guild'] = state['guild_build']
        if state.get('booster_build'):
            info['booster'] = state['booster_build']
        if self.geometry.id in (
            1,
            4,
            7,
            9,
            10,
            12,
            14,
            17,
            18,
            19,
            20,
            21,
            30,
            40,
            34,
            35,
            36,
            37,
            50,
            70,
            169,
            170,
        ):
            spawns = {c: self.geometry.spawn(c) for c in (1, 2)}
        if self.geometry.id in PVE_MAPS or self.geometry.id == 40002:
            if (
                state['room'].get('room_type') != (7 if self.geometry.id == 40002 else 4)
                or camp != 1
            ):
                raise ValueError('Map PvE chỉ nhận phòng PvE đơn, phe 1.')
            spawns = {1: self.geometry.spawn(1)}
        self.player = classes[info['tank_id']](self, 1, info, camp, spawns[camp])
        if self.geometry.id == 40002:
            from server.domain.modes.world_boss_mode import install

            self.actors = {1: self.player}
            self.bot = None
            self.bot_attacks = False
            install(self, self.clock())
            return
        if self.geometry.id in PVE_MAPS:
            from server.domain.modes.pve_rules import install as install_pve

            self.actors = {1: self.player}
            self.bot = None
            self.bot_attacks = False  # NPC scripts use the map tick, never the PvP roster.
            install_pve(self, self.clock())
            return
        if self.geometry.id in (
            1,
            4,
            7,
            9,
            10,
            12,
            14,
            17,
            18,
            19,
            20,
            21,
            30,
            40,
            34,
            35,
            36,
            37,
            50,
            70,
            169,
            170,
        ):
            from server.domain.actions.robo_actions import MayaChieftain, RoboActions
            from server.domain.bots.bot_setup import room_bots
            from server.domain.modes.pk_rules import initialize

            self.actors = {1: self.player}
            indices = {camp: 1, 3 - camp: 0}
            for member in state.get('multiplayer_players', []):
                ident, side, member_state = member['object_id'], member['camp'], member['state']
                if ident == 1:
                    continue
                member_info = dict(
                    acct_id=member_state['char_id'],
                    name=member_state['name'],
                    tank_id=member_state['tank_id'],
                    tank_level=member_state['tank_level'],
                    tank_strength=member_state.get('tank_strength', 0),
                    tank_ext=member_state.get('tank_ext', 0),
                    human=True,
                    human_profile_id=member_state['char_id'],
                    in_room=not member_state.get('multiplayer_left', False),
                    object_id=ident,
                    spawn_index=indices[side],
                )
                for source, target in (
                    ('crystal_build', 'crystals'),
                    ('military_build', 'military'),
                    ('guild_build', 'guild'),
                    ('booster_build', 'booster'),
                ):
                    if member_state.get(source):
                        member_info[target] = member_state[source]
                actor = classes[member_info['tank_id']](
                    self, ident, member_info, side, self.geometry.spawn(side, indices[side])
                )
                indices[side] += 1
                self.actors[ident] = actor
            for bot in room_bots(state):
                side = bot.get('camp', camp if bot['side'] == 'allies' else 3 - camp)
                spawn = (
                    tuple(bot['test_spawn'])
                    if self.tank_test
                    else self.geometry.spawn(side, indices[side])
                )
                actor = classes[bot['tank_id']](self, bot['object_id'], bot, side, spawn)
                actor.info['spawn_index'] = indices[side]
                indices[side] += 1
                self.actors[actor.id] = actor
            self.bot = next(a for a in self.actors.values() if a.camp != camp)
            for definition in self.geometry.data['robos']:
                ident = self.new_id(5)
                npc_class = MayaChieftain if self.geometry.id == 1 else RoboActions
                robo = npc_class(
                    self, ident, dict(definition), definition['camp'], tuple(definition['position'])
                )
                self.actors[ident] = robo
            if self.geometry.id == 17:
                from server.domain.modes.fastfood_map import install as install_mascots

                install_mascots(self)
            initialize(self, self.clock())
            if self.geometry.id in (12, 14, 50, 169):
                from server.domain.modes.base_mode import install as install_base

                install_base(self)
            if self.geometry.id in (
                1,
                4,
                9,
                10,
                12,
                14,
                17,
                21,
                30,
                40,
                34,
                35,
                36,
                37,
                50,
                70,
                169,
                170,
            ):
                self.pk['intro_until'] = self.clock() + 3000
                # Presentation-only native locks; the arena gate below is the
                # authority, unaffected by tank CC immunity or cleanse skills.
                self.pk['intro_buffs'] = [
                    (a.id, self.new_id(6), self.new_id(6), self.new_id(6))
                    for a in self.actors.values()
                    if not a.info.get('npc_template')
                ]
            if self.geometry.id in (7, 9, 10, 37, 170):
                from server.domain.modes.occupy_rules import install as install_flags

                install_flags(self)
            if self.geometry.id == 18:
                from server.domain.modes.totem_objectives import install as install_totems

                install_totems(self)
            if self.geometry.id == 70:
                from server.domain.modes.escort_mode import install as install_escort

                install_escort(self)
            if self.geometry.id in (20, 36):
                from server.domain.modes.cow_objectives import install as install_cows

                install_cows(self)
            from server.domain.battle.map_objects import install

            install(self)
            if self.geometry.id in (35, 40):
                from server.domain.battle.map_portals import install as install_portals

                install_portals(self)
            if self.geometry.id == 21:
                from server.domain.modes.lightning_map import install as install_lightning

                install_lightning(self)
            if self.geometry.id in (4, 12, 14, 17, 21, 30, 40, 34, 35, 36, 50, 70, 169):
                self.pk['air_drop_due_at'] = self.pk['begin'] + 60000
            if self.geometry.id == 1:
                from server.domain.modes.maya_map import install as install_maya

                install_maya(self)
            if self.geometry.id == 170:
                from server.domain.modes.quicksand_map import install as install_quicksand

                install_quicksand(self)
            if self.geometry.id in (30, 40):
                from server.domain.modes.death_mode import install as install_death

                install_death(self, self.clock())
            ready = self.pk.get('intro_until', self.clock())
            self.queue(
                ready
                if self.geometry.id
                in (1, 4, 9, 10, 12, 14, 17, 21, 30, 40, 34, 35, 36, 37, 50, 70, 169, 170)
                else ready + 50,
                self._map_tick,
            )
            for actor in self.actors.values():
                self.queue(ready, actor.on_spawn)
            if self.bot_attacks:
                self.queue(ready + 200, self._pk_tick)
            return
        bot = state['bot']
        self.bot = classes[bot['tank_id']](self, 2, bot, 3 - camp, spawns[3 - camp])
        self.actors = {1: self.player, 2: self.bot}
        if state.get('ally_bot'):
            self.actors[3] = classes[10000019](
                self, 3, state['ally_bot'], camp, (660, 804) if camp == 1 else (540, 612)
            )
        for actor in self.actors.values():
            self.queue(self.clock(), actor.on_spawn)
        if bot_attacks:
            self.queue(self.clock() + 1000, self._bot_attack)

    def new_id(self, object_type):
        self.serial += 1
        return (object_type << 26) | self.serial

    def queue(self, due, callback, *args):
        self.event_serial += 1
        heapq.heappush(self.pending, (due, self.event_serial, callback, args))

    def water_rects(self, now):
        actors = list(self.actors.values())
        for actor in list(actors):
            if hasattr(actor, 'borrowed_views'):
                actors.extend(actor.borrowed_views(current=False))
        return tuple(
            (x - 36, y - 36, x + 36, y + 36)
            for actor in actors
            if (wall := getattr(actor, 'water_wall', None)) and wall['end'] > now
            for _, (x, y) in wall['blocks']
        )

    def clip_motion(self, start, dest, now, *, allow_pass_water=False):
        dest = self.geometry.clip_tank_motion(start, dest)
        water = self.water_rects(now)
        hit = rect_contact(dest if allow_pass_water else start, dest, water, 36 - 0.001)
        if hit is not None:
            if allow_pass_water:
                hit = rect_contact(start, dest, water, 36 - 0.001)
            if hit is not None:
                dest = tuple(round(v) for v in point_at(start, dest, max(0, hit - 0.0001)))
        return self.geometry.clear_tank_landing(
            self.geometry.clamp_tank_position(start), dest, water
        )

    def free_position(self, pos, now, extra=(), occupied=()):
        """Nearest legal wall edge for a blink endpoint or a newly erected block."""
        pos = self.geometry.clamp_tank_position(pos)
        rects = self.water_rects(now) + tuple(extra)
        candidates = {pos}
        for l, t, r, b in rects:
            candidates.update(
                (
                    (round(l - 36), pos[1]),
                    (round(r + 36), pos[1]),
                    (pos[0], round(t - 36)),
                    (pos[0], round(b + 36)),
                )
            )
        legal = [
            p
            for p in candidates
            if self.geometry.clamp_tank_position(p) == p
            and self.geometry.in_playable_region(p)
            and rect_contact(p, p, rects, 36 - 0.001) is None
            and self.geometry.wall_contact(p, p, 36 - 0.001) is None
            and all(math.dist(p, q) >= 72 for q in occupied)
        ]
        return min(legal, key=lambda p: (math.dist(pos, p), p)) if legal else None

    def _water_blocked_flight(self, flight, due):
        if flight.get('kind') != 'bullet':
            return None
        if flight.get('template') == 352501:
            return None  # Mikasa's executor latches to water/static walls itself.
        rects = self.water_rects(due)
        if not rects:
            return None
        previous, begin, finish = flight['previous'], flight['begin'], flight['finish']
        target = self.actors.get(flight.get('target'))
        if target:
            start, dest = flight['pos'], target.position_at(due)
            end = point_at(
                start,
                dest,
                min(1, flight['speed'] * (due - previous) / 1000 / max(1, math.dist(start, dest))),
            )
        else:
            start = point_at(
                flight['start'], flight['end'], (previous - begin) / max(1, finish - begin)
            )
            end = point_at(
                flight['start'], flight['end'], min(1, (due - begin) / max(1, finish - begin))
            )
        hit = rect_contact(start, end, rects, 96 if flight.get('template') == 386301 else 0)
        # Stop before an endpoint callback can create a returning projectile
        # or detonate a projectile whose destination lies inside the wall.
        return (
            max(previous, min(finish - 1, previous + math.floor((due - previous) * hit)))
            if hit is not None
            else None
        )

    def _aquaman_absorbs(self, owner, flight, now):
        if not flight or flight.get('kind') != 'bullet':
            return False
        previous = flight['previous']
        source = self.actors[owner]
        absorbers = [
            a
            for a in self.actors.values()
            if a.info['tank_id'] == 10000110 and a.alive and a.camp != source.camp and a.dash
        ]
        absorbers.extend(
            v
            for a in self.actors.values()
            if a.alive and a.camp != source.camp and hasattr(a, 'borrowed_views')
            for v in a.borrowed_views()
            if v._session['tank'] == 10000110 and v.dash
        )
        if not absorbers:
            return False
        target = self.actors.get(flight.get('target'))
        if target:
            start = flight['pos']
            dest = target.position_at(now)
            end = point_at(
                start,
                dest,
                min(1, flight['speed'] * (now - previous) / 1000 / max(1, math.dist(start, dest))),
            )
        else:
            start = point_at(
                flight['start'],
                flight['end'],
                (previous - flight['begin']) / max(1, flight['finish'] - flight['begin']),
            )
            end = point_at(
                flight['start'],
                flight['end'],
                min(1, (now - flight['begin']) / max(1, flight['finish'] - flight['begin'])),
            )
        for actor in absorbers:
            hit = actor_contact(start, end, actor, previous, now, 96)
            if hit is None:
                continue
            wall = (
                self.geometry.wall_contact(start, end) if not flight.get('through_walls') else None
            )
            water = rect_contact(start, end, self.water_rects(now))
            if any(h is not None and h < hit for h in (wall, water)):
                continue
            earlier = any(
                t.alive
                and t.camp != source.camp
                and source.projectile_targetable(flight, t, now)
                and (not source.info.get('map_turret') or not target or t is target)
                and (h := actor_contact(start, end, t, previous, now)) is not None
                and h < hit
                for t in self.actors.values()
            )
            if not earlier:
                return True
        return False

    def tick(self, now=None):
        # Shared service already advanced this room once before its ordered
        # input frame. Legacy solo callers retain their original eager tick.
        if getattr(self, '_shared_input_dispatch', False):
            return []
        now = self.clock() if now is None else now
        from server.domain.battle.quanvu_hint import sync as sync_hint

        if self.pk and now < self.pk.get('intro_until', 0):
            return []
        if self.pk and self.pk['finished']:
            return sync_hint(self, now)
        if self.geometry.id in (30, 40) and self.pk.get('round_phase') == 'result':
            from server.domain.modes.death_mode import transition

            return transition(self, now)
        deadline = self.pk['end'] if self.pk and not self.tank_test else None
        if deadline is not None:
            now = min(now, deadline)
        packets = []
        while self.pending and self.pending[0][0] <= now and not (self.pk and self.pk['finished']):
            due, order, callback, args = heapq.heappop(self.pending)
            owner = getattr(callback.__self__, 'id', 0)
            flight = args[1][0] if args and args[0] == 'flight' else None
            self.damage_context = (
                flight.get('attack_key', (owner, order)) if flight else (owner, order)
            )
            self.current_flight = flight
            self.event_now = due
            try:
                if self._aquaman_absorbs(owner, flight, due):
                    packets.append(scene(expired_bullets=(struct.pack('<I', flight['id']),)))
                    continue
                wall_due = self._water_blocked_flight(flight, due) if flight else None
                # Process contacts before the wall using the existing executor,
                # then cancel only this projectile's remaining flight. Other
                # damage/timers and independent pellets retain their schedules.
                packets.extend(callback(wall_due if wall_due is not None else due, *args))
                if wall_due is not None:
                    remaining = [
                        e
                        for e in self.pending
                        if not (
                            e[2].__name__ == '_event'
                            and e[3][0] == 'flight'
                            and e[3][1][0] is flight
                        )
                    ]
                    if len(remaining) != len(self.pending):
                        self.pending = remaining
                        heapq.heapify(self.pending)
                        packets.append(scene(expired_bullets=(struct.pack('<I', flight['id']),)))
            finally:
                self.damage_context = None
                self.current_flight = None
                self.event_now = None
            if self.geometry.id in (30, 40) and (not self.pending or self.pending[0][0] > due):
                from server.domain.modes.death_mode import check_round

                result = check_round(self, due)
                if result:
                    return packets + result
        if self.pk and self.pk['finished']:
            return packets + sync_hint(self, now)
        for actor in list(self.actors.values()):
            box = self.actors.get(getattr(actor, 'noel_box', None))
            if box:
                box.hold(actor, now)
            packets.extend(actor.update(now))
        if self.geometry.id in (30, 40):
            from server.domain.modes.death_mode import check_round

            return packets + check_round(self, now) + sync_hint(self, now)
        if deadline is not None and now >= deadline:
            from server.domain.modes.pk_rules import finish

            packets.extend(finish(self, deadline))
        return packets + sync_hint(self, now)

    def input_open(self, now, actor=None):
        """Input may outlive a tick that settled the match or replaced actors.

        Call this again after advancing events, not only before dispatch.
        Result locks sent to the client are presentation, not server CC buffs.
        """
        if actor is not None and self.actors.get(actor.id) is not actor:
            return False
        if self.pk and (self.pk['finished'] or now < self.pk.get('intro_until', 0)):
            return False
        return self.geometry.id not in (30, 40) or self.pk.get('round_phase') == 'playing'

    def handle(self, message, payload):
        if not self.input_open(self.clock()):
            return []
        from server.domain.battle.quanvu_hint import sync

        packets = self.player.handle(message, payload)
        if self.geometry.id in (30, 40):
            from server.domain.modes.death_mode import check_round

            packets += check_round(self, self.clock())
        return packets + sync(self, self.clock())

    def handle_for(self, object_id, message, payload):
        """Authenticated shared-room input; object ownership is resolved upstream."""
        actor = self.actors.get(object_id)
        if actor is None or not human(actor) or not self.input_open(self.clock(), actor):
            return []
        packets = actor.handle(message, payload)
        if self.geometry.id in (30, 40):
            from server.domain.modes.death_mode import check_round

            packets += check_round(self, self.clock())
        from server.domain.battle.quanvu_hint import sync

        return packets + sync(self, self.clock())

    def _pk_tick(self, now):
        if self.tank_test:
            return []
        from server.domain.bots.bot_ai import tick

        packets = tick(self, now)
        if not self.pk['finished']:
            self.queue(now + 50, self._pk_tick)
        return packets

    def _map_tick(self, now):
        from server.domain.battle.map_objects import tick

        packets = [
            (1559, struct.pack('<II', actor, ident))
            for actor, *ids in self.pk.pop('intro_buffs', [])
            for ident in ids
        ]
        packets += tick(self, now)
        if self.geometry.id == 40002 and not self.pk['finished']:
            from server.domain.modes.world_boss_mode import tick as world_boss_tick

            packets += world_boss_tick(self, now)
        if self.geometry.id in PVE_MAPS and not self.pk['finished']:
            from server.domain.modes.pve_rules import tick as pve_tick

            packets += pve_tick(self, now)
        if (
            self.geometry.id in (4, 12, 14, 17, 21, 30, 40, 34, 35, 36, 50, 70, 169)
            and not self.pk['finished']
        ):
            from server.domain.battle.map_objects import air_drop_tick
            from server.domain.modes.quicksand_map import apply_bonuses

            for actor in self.actors.values():
                packets += apply_bonuses(actor, now)
            packets += air_drop_tick(self, now)
        if self.geometry.id in (12, 14, 50, 169) and not self.pk['finished']:
            from server.domain.modes.base_mode import tick as base_tick

            packets += base_tick(self, now)
        if self.geometry.id in (30, 40) and not self.pk['finished']:
            from server.domain.modes.death_mode import hazard_tick

            packets += hazard_tick(self, now)
        if self.geometry.id in (35, 40) and not self.pk['finished']:
            from server.domain.battle.map_portals import tick as portal_tick

            packets += portal_tick(self, now)
        if self.geometry.id == 21 and not self.pk['finished']:
            from server.domain.modes.lightning_map import tick as lightning_tick

            packets += lightning_tick(self, now)
        if self.geometry.id == 1 and not self.pk['finished']:
            from server.domain.modes.maya_map import tick as maya_tick

            packets += maya_tick(self, now)
        if self.geometry.id == 170 and not self.pk['finished']:
            from server.domain.modes.quicksand_map import tick as quicksand_tick

            packets += quicksand_tick(self, now)
        if self.geometry.id in (7, 9, 10, 37, 170) and not self.pk['finished']:
            from server.domain.modes.occupy_rules import tick as flag_tick

            packets += flag_tick(self, now)
        if self.geometry.id == 70 and not self.pk['finished']:
            from server.domain.modes.escort_mode import tick as escort_tick

            packets += escort_tick(self, now)
        if self.geometry.id in (20, 36) and not self.pk['finished']:
            from server.domain.modes.cow_objectives import tick as cow_tick

            packets += cow_tick(self, now)
        if not self.pk['finished']:
            self.queue(now + 50, self._map_tick)
        return packets

    def _bot_attack(self, now):
        # Stationary test opponent. Uses the same normal attack as a player.
        bot, target = self.bot, self.player
        packets = []
        if (
            bot.alive
            and target.alive
            and not target.is_untargetable()
            and not bot.blocked('attack', now)
        ):
            start, dest = bot.position_at(now), target.position_at(now)
            if (
                math.dist(start, dest) <= int(bot.stats['nFireRange'])
                and self.geometry.wall_contact(start, dest) is None
            ):
                packets = bot.cast(0, start, dest, target.id, now)
        self.queue(now + 50, self._bot_attack)
        return packets
