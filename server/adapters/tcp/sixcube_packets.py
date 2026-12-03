"""Pure binary packet serializers and builders for Sixcube TCP protocol."""

from __future__ import annotations

import struct
import time

import server.app.economy.boosters as boosters
import server.domain.battle.guild_combat as guild_combat
from server.domain.battle.battle_entry import ensure_test_ally
from server.domain.bots.bot_setup import BOT_MAPS, room_bots


def _frame(msg_id: int, payload: bytes = b'') -> bytes:
    inner = struct.pack('<H', msg_id) + struct.pack('<I', 0) + payload
    return struct.pack('<H', 2 + len(inner)) + inner


def _pstr(text: str) -> bytes:
    raw = text.encode('utf-8')
    return struct.pack('<H', len(raw)) + raw


def make_tick(client_time: int = 0) -> bytes:
    # NotifyPingGateSvr is server UTC milliseconds (UINT64), then UTC seconds.
    # The old client_time/416 pair made every epoch-based skill cooldown wrong.
    now_ms = time.time_ns() // 1_000_000
    payload = struct.pack('<QI', now_ms, now_ms // 1000)
    return _frame(0x03EB, payload)


def build_server_list(host: str, port: int) -> bytes:
    sid = 299001
    now = int(time.time()) & 0xFFFFFFFF
    payload = (
        struct.pack('<H', 1)
        + struct.pack('<I', sid)
        + _pstr('Private-01')
        + _pstr(host)
        + struct.pack('<H', port)
        + _pstr(host)
        + struct.pack('<H', port)
        + b'\x00\x00'
        + struct.pack('<I', now)
        + b'\x00\x00\x00\x00'
    )
    return _frame(0x038A, payload)


def serialize_player_brief(
    acct_id: int = 30000791,
    char_uuid: str = 'multiplayer-char-30000791',
    name: str = 'Vua36',
    level: int = 36,
    sex: int = 1,
    vip_level: int = 6,
    elo_section: int = 1,
    pre_elo_section: int = 1,
    avatar: int = 0,
    decorate_id: int = 0,
    graduate: int = 0,
    elo: int = 1200,
    honor_id: int = 0,
    booster_attack: int = 0,
    military_star: int = 0,
    team_place: int = 0,
    team_name: str = '',
) -> bytes:
    return (
        struct.pack('<I', acct_id)
        + _pstr(char_uuid)
        + _pstr(name)
        + struct.pack('<BBBBB', level, sex, vip_level, elo_section, pre_elo_section)
        + struct.pack('<II', avatar, decorate_id)
        + struct.pack('<Hh', graduate, elo)
        + struct.pack('<IIII', honor_id, booster_attack, military_star, team_place)
        + _pstr(team_name)
    )


def serialize_other_brief(
    tank_id: int = 10000056,
    tank_level: int = 5,
    try_tank: int = 0,
    bt_item_id: int = 0,
    bt_rank: int = 0,
    bt_level: int = 0,
    bt_up_level: int = 0,
    bt_up_cost: int = 0,
    bt_rank_cost: int = 0,
    honor_id: int = 0,
    tank_external: int = 395,
    halo_id: int = 0,
    skin_frame_type: int = 0,
    bt_atk: int = 0,
    tank_part_score: int = 0,
    command_skill: int = 0,
    spray_id: int = 0,
) -> bytes:
    # Kill banners call initFromExternalId directly and do not resolve zero,
    # unlike garage/scoreboard avatars. Resolve only the wire appearance.
    if not tank_external:
        from server.domain.battle.combat_data import table_row

        tank_external = int(
            table_row('TankUpTemplate_table.xml', nTankId=tank_id, nLevel=tank_level)['nExternal']
        )
    return (
        struct.pack('<I', tank_id)
        + struct.pack('<BB', tank_level, try_tank)
        + struct.pack('<I', bt_item_id)
        + struct.pack('<BBB', bt_rank, bt_level, bt_up_level)
        + struct.pack('<III', bt_up_cost, bt_rank_cost, honor_id)
        + struct.pack('<II', tank_external, halo_id)
        + struct.pack('<B', skin_frame_type)
        + struct.pack('<IIII', bt_atk, tank_part_score, command_skill, spray_id)
    )


def serialize_char_brief(
    player_brief: bytes,
    other_brief: bytes,
    region_uid: int = 299001,
    ip: int = 0,
    camp: int = 1,
    buff_vec: list[int] | None = None,
) -> bytes:
    if buff_vec is None:
        buff_vec = []
    b = (
        player_brief
        + other_brief
        + struct.pack('<IIB', region_uid, ip, camp)
        + struct.pack('<H', len(buff_vec))
    )
    for buff_id in buff_vec:
        b += struct.pack('<I', buff_id)
    return b


def serialize_room_char_brief(
    char_brief: bytes,
    ready: int = 1,
    battle: int = 0,
) -> bytes:
    return struct.pack('<BB', ready, battle) + char_brief


def serialize_room_config(
    map_id: int = 101,
    ban_robot: int = 0,
    tank_avail_level: int = 0,
    ladder_min: int = 0,
    ladder_max: int = 0,
) -> bytes:
    return struct.pack('<IBBBB', map_id, ban_robot, tank_avail_level, ladder_min, ladder_max)


def serialize_room_info(
    room_id: int = 1001,
    num: int = 1,
    max_num: int = 8,
    map_id: int = 101,
    mode: int = 1,
    state: int = 0,
    is_validate: int = 1,
    room_type: int = 1,
    name: str = 'PhÃ²ng cá»§a Vua36',
    team_id: int = 0,
) -> bytes:
    return (
        struct.pack('<IIIIIBBB', room_id, num, max_num, map_id, mode, state, is_validate, room_type)
        + _pstr(name)
        + struct.pack('<I', team_id)
    )


def make_hall_display_list(
    rooms: list[bytes] | None = None,
    scenes: list[bytes] | None = None,
    site: int = 0,
    room_type: int = 1,
) -> bytes:
    if rooms is None:
        rooms = []
    if scenes is None:
        scenes = []
    payload = (
        struct.pack('<H', len(rooms))
        + b''.join(rooms)
        + struct.pack('<H', len(scenes))
        + b''.join(scenes)
        + struct.pack('<iB', site, room_type)
    )
    return _frame(0x06BC, payload)


def make_enter_room_ok(
    room_id: int = 1001,
    create_id: int = 30000791,
    max_num: int = 10,
    min_num: int = 2,
    ob_num: int = 2,
    password: int = 0,
    name: str = 'Phong 5v5 [Bot Gundam]',
    state: int = 0,
    room_type: int = 1,
    mode: int = 1,
    room_config: bytes | None = None,
    char_vec: list[bytes] | None = None,
    observer_vec: list[bytes] | None = None,
) -> bytes:
    if room_config is None:
        room_config = serialize_room_config()
    if char_vec is None:
        char_vec = []
    if observer_vec is None:
        observer_vec = []
    payload = (
        struct.pack('<II', room_id, create_id)
        + struct.pack('<BBB', max_num, min_num, ob_num)
        + struct.pack('<I', password)
        + _pstr(name)
        + struct.pack('<BB', state, room_type)
        + struct.pack('<I', mode)
        + room_config
        + struct.pack('<H', len(char_vec))
        + b''.join(char_vec)
        + struct.pack('<H', len(observer_vec))
        + b''.join(observer_vec)
    )
    return _frame(0x06A4, payload)


def make_room_char_change(player_brief: bytes, other_brief: bytes) -> bytes:
    return _frame(0x06AF, player_brief + other_brief)


def make_room_op(room_op: int, start_oid: int, target: int) -> bytes:
    return _frame(0x06A5, struct.pack('<BII', room_op, start_oid, target))


def make_loaded_rate(tank_id: int, delay: int = 15, loaded: int = 100) -> bytes:
    # MessageType.MSG_NOTIFY_LOADED_RATE = 1709 (1706 is MIDWAY_JOIN).
    return _frame(0x06AD, struct.pack('<III', tank_id, delay, loaded))


def make_room_map(map_id: int) -> bytes:
    return _frame(0x06A8, struct.pack('<I', map_id))


def make_start_game(
    scene_id: int = 1001,
    map_id: int = 101,
    room_type: int = 1,
    char_data: list[bytes] | None = None,
    back_data: list[int] | None = None,
    enter_type: int = 0,
) -> bytes:
    """NotifyStartGame (0x06A9 / 1705): transition client into battle scene."""
    if char_data is None:
        char_data = []
    if back_data is None:
        back_data = []
    payload = (
        struct.pack('<IIB', scene_id, map_id, room_type)
        + struct.pack('<H', len(char_data))
        + b''.join(char_data)
        + struct.pack('<H', len(back_data))
    )
    for b_item in back_data:
        payload += struct.pack('<I', b_item)
    payload += struct.pack('<B', enter_type)
    return _frame(0x06A9, payload)


def get_room_char_briefs(session_state: dict) -> tuple[list[bytes], list[bytes]]:
    """Generate serialized CHAR_BRIEF and ROOM_CHAR_BRIEF lists for player and bot."""
    r = session_state.get('room')
    player_camp = r.get('camp', 1) if r else 1
    player_ready = r.get('ready', 1) if r else 1

    pb_player = serialize_player_brief(
        acct_id=session_state['char_id'],
        char_uuid=session_state['char_uuid'],
        name=session_state['name'],
        level=session_state['level'],
        vip_level=session_state['vip_level'],
        avatar=session_state.get('avatar', 0),
        decorate_id=session_state.get('decorate_id', 0),
        military_star=session_state.get('military_star', 0),
        elo=session_state.get('elo', 1000),
        elo_section=session_state.get('elo_section', 1),
        pre_elo_section=session_state.get('pre_elo_section', 1),
        booster_attack=session_state.get('booster_attack', 0),
    )
    ob_player = serialize_other_brief(
        tank_id=session_state['tank_id'],
        tank_level=session_state['tank_level'],
        tank_external=session_state['tank_ext'],
        halo_id=session_state['halo_id'],
        skin_frame_type=session_state['skin_frame_type'],
        command_skill=guild_combat.command(session_state.get('guild_build', {})),
        **boosters.other_brief(session_state),
    )
    guild_buffs = [v['skill'] for k, v in session_state.get('guild_build', {}).items() if k != '1']
    cb_player = serialize_char_brief(pb_player, ob_player, camp=player_camp, buff_vec=guild_buffs)
    rcb_player = serialize_room_char_brief(cb_player, ready=player_ready)

    cbs = [cb_player]
    rcbs = [rcb_player]
    if r and r.get('room_type') == 4:
        return cbs, rcbs

    if not r or r['map_id'] not in BOT_MAPS:
        ensure_test_ally(session_state)
    for bot in room_bots(session_state):
        if not bot or not bot.get('in_room', True):
            continue
        bot_camp = (
            player_camp
            if bot.get('side') == 'allies' or bot is session_state.get('ally_bot')
            else 3 - player_camp
        )
        bot['camp'] = bot_camp
        pb_bot = serialize_player_brief(
            acct_id=bot['acct_id'],
            char_uuid=bot['char_uuid'],
            name=bot['name'],
            level=36,
            vip_level=6,
            avatar=bot.get('avatar', 0),
            decorate_id=bot.get('decorate_id', 0),
            military_star=bot.get('military_star', 0),
            elo=bot.get('elo', 1000),
            elo_section=bot.get('elo_section', 1),
            pre_elo_section=bot.get('pre_elo_section', 1),
        )
        ob_bot = serialize_other_brief(
            tank_id=bot['tank_id'],
            tank_level=bot['tank_level'],
            tank_external=bot.get('tank_ext', 0),
            halo_id=bot.get('halo_id', 0),
            skin_frame_type=1,
            command_skill=guild_combat.command(bot.get('guild', {})),
        )
        cb_bot = serialize_char_brief(
            pb_bot,
            ob_bot,
            camp=bot_camp,
            buff_vec=[v['skill'] for k, v in bot.get('guild', {}).items() if k != '1'],
        )
        rcb_bot = serialize_room_char_brief(cb_bot, ready=bot.get('ready', 1))
        cbs.append(cb_bot)
        rcbs.append(rcb_bot)

    return cbs, rcbs
