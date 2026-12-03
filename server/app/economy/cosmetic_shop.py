"""Native avatar/background shop. One permanent item for 100 silver, SQLite atomicity."""

from __future__ import annotations

import json
import logging
import struct
import time
import uuid
import xml.etree.ElementTree as ET

import server.adapters.persistence.storage as storage
import server.app.lobby.inventory as inventory

log = logging.getLogger(__name__)

CATALOG = 'cosmetic_shop_catalog'
PROFILE = 'cosmetic_shop_profile'
PRICE = 100
SILVER = 2  # COIN_GOLDEN: CurrencyTool labels this currency silver.
GOODS_BASE = 70_000_000
CAPACITY = {4: 100, 7: 80}


def _get(db, key, default=None):
    row = db.execute(
        'SELECT value FROM settings WHERE name=?', (storage.setting_key(key),)
    ).fetchone()
    return json.loads(row[0]) if row else default


def _set(db, key, value):
    db.execute(
        'INSERT INTO settings(name,value) VALUES(?,?) ON CONFLICT(name) DO UPDATE SET value=excluded.value',
        (storage.setting_key(key), json.dumps(value, ensure_ascii=False, separators=(',', ':'))),
    )


def currency_offset(body):
    # CHAR_BASIC: 126 fixed bytes followed by name and character UUID (UTF).
    pos = 126
    for _ in range(2):
        (size,) = struct.unpack_from('<H', body, pos)
        pos += 2 + size
    if pos + 24 > len(body):
        raise ValueError('Truncated native character data')
    return pos


def initialize():
    inventory.initialize()
    with storage.connection(write=True) as db:
        if _get(db, PROFILE) is not None:
            return
        frame = next(
            bytes(r[0])
            for r in db.execute('SELECT frame FROM lobby_frames ORDER BY ordinal')
            if struct.unpack_from('<H', r[0], 2)[0] == 1016
        )
        body = frame[8:]
        avatar, decorate = struct.unpack_from('<II', body, 52)
        _set(
            db,
            PROFILE,
            dict(
                avatar=avatar,
                decorate=decorate,
                currency=list(struct.unpack_from('<6i', body, currency_offset(body))),
            ),
        )


def snapshot(db=None):
    if db is None:
        with storage.connection() as opened:
            return snapshot(opened)
    profile = _get(db, PROFILE)
    if profile is None:
        raise RuntimeError('Cosmetic shop has not been initialized')
    return profile


def login_payload(mid, body, profile):
    if mid == 1023:
        return struct.pack('<I', profile['avatar'])
    if mid == 1016:
        data = bytearray(body)
        struct.pack_into('<II', data, 52, profile['avatar'], profile['decorate'])
        struct.pack_into('<6i', data, currency_offset(data), *profile['currency'])
        return bytes(data)
    return body


def _normal_shop_xml(gt, st, page, size):
    import server.app.economy.normal_shop as normal_shop

    offers = [o for o in normal_shop.catalog()['offers'] if o.get('available') and o['tab'] == gt]
    if st in (0, 1):
        pass
    elif st == 3:
        offers = [
            o
            for o in offers
            if o.get('canUseGift') or any(p['coinType'] == 3 for p in o['payments'])
        ]
    else:
        offers = []

    xml = ET.Element('query', amount=str(len(offers)), cur_time=str(int(time.time())))
    for idx, offer in enumerate(offers[page * size : (page + 1) * size]):
        primary = offer['payments'][0]
        alt = offer['payments'][1] if len(offer['payments']) > 1 else None
        grant_kind = offer['grantKind']
        goods_type = 2 if grant_kind == 'tank' else 6 if grant_kind == 'skin' else 4
        count_1 = primary['quantity'] if primary['quantity'] > 1 else 0
        values = dict(
            goods_uuid=f'offline-goods-{offer["goodsId"]}',
            goods_id=offer['goodsId'],
            template_oid=offer['itemId'],
            slot_no=idx,
            goods_sort=idx,
            first_label=gt,
            second_label=st or 1,
            goods_type=goods_type,
            coin_type=primary['coinType'],
            token_itemid=0,
            price1=primary['price'],
            price2=0,
            price3=0,
            count_1=count_1,
            count_2=0,
            count_3=0,
            coin_type2=alt['coinType'] if alt else 0,
            price2_1=alt['price'] if alt else 0,
            price2_2=0,
            price2_3=0,
            is_agio=0,
            agio_price1=0,
            agio_price2=0,
            agio_price3=0,
            agio_price2_1=0,
            agio_price2_2=0,
            agio_price2_3=0,
            agio_time='0000-00-00 00:00:00',
            agio_time_out='0000-00-00 00:00:00',
            is_new=1 if gt == 1 else 0,
            is_hot=1 if gt == 1 else 0,
            is_limit_time=0,
            sale_time='0000-00-00 00:00:00',
            sale_time_out='0000-00-00 00:00:00',
            is_limit_count=0,
            limit_count=0,
            char_limit_count=0,
            char_limit_cyc=0,
            space_count=0,
            salesum=0,
            char_count='',
            limit_level=0,
            vip_level=0,
            can_use_gift=1 if offer.get('canUseGift') else 0,
        )
        ET.SubElement(xml, 'row', {k: str(v) for k, v in values.items()})
    return ET.tostring(xml, encoding='utf-8', xml_declaration=True)


def shop_query(qs):
    """Zero-based paging, native first/second labels; cosmetic + normal shop tabs."""
    try:
        gt, st, page, size = (
            int(qs.get(k, [str(d)])[0]) for k, d in (('gt', 3), ('st', 1), ('p', 0), ('r', 3))
        )
    except (ValueError, TypeError, IndexError):
        gt, st, page, size = 0, 0, 0, 3
    size, page = max(1, min(size, 100)), max(0, page)
    if gt not in (3, 9):
        return _normal_shop_xml(gt, st, page, size)
    with storage.connection() as db:
        catalog = _get(db, CATALOG, {})
        rows = [r for r in catalog.values() if r['label'] == gt and st == 1]
    rows.sort(key=lambda r: r['id'])
    xml = ET.Element('query', amount=str(len(rows)), cur_time=str(int(time.time())))
    for row in rows[page * size : (page + 1) * size]:
        values = dict(
            goods_id=GOODS_BASE + row['id'],
            template_oid=row['id'],
            slot_no=0,
            first_label=gt,
            second_label=1,
            goods_type=3 if gt == 3 else 8,
            coin_type=SILVER,
            price1=PRICE,
            price2=0,
            price3=0,
            count_1=0,
            count_2=0,
            count_3=0,
            coin_type2=0,
            is_agio=0,
            is_new=0,
            is_hot=0,
            is_limit_time=0,
            is_limit_count=0,
            limit_level=0,
            vip_level=0,
            can_use_gift=0,
        )
        ET.SubElement(xml, 'row', {k: str(v) for k, v in values.items()})
    return ET.tostring(xml, encoding='utf-8', xml_declaration=True)


def tip(mid, message):
    raw = message.encode('utf-8')
    return 1501, struct.pack('<IiHH', mid, 3997, 1, len(raw)) + raw


def _end(payload, end):
    if len(payload) - end not in (0, (-(6 + end)) % 8) or any(payload[end:]):
        raise ValueError('Yêu cầu shop không hợp lệ.')


def _parse_buy_packet(payload):
    kind, goods, coin, price, count, n = struct.unpack_from('<iIIiiH', payload)
    if n > 6:
        raise ValueError('Yêu cầu mua không hợp lệ.')
    coins = {}
    for i in range(n):
        key, val = struct.unpack_from('<Ii', payload, 22 + 8 * i)
        if key in coins or key not in range(1, 7) or val < 0:
            raise ValueError('Yêu cầu thanh toán không hợp lệ.')
        coins[key] = val
    _end(payload, 22 + n * 8)
    return kind, goods, coin, price, count, coins


def _buy(payload):
    kind, goods, coin, price, count, coins = _parse_buy_packet(payload)
    if (
        kind != 1
        or coin != SILVER
        or price != PRICE
        or count != 1
        or coins.get(SILVER) != PRICE
        or any(v for k, v in coins.items() if k != SILVER)
    ):
        raise ValueError('Mỗi avatar/nền mua một lần, giá 100 bạc và sở hữu vĩnh viễn.')
    return goods - GOODS_BASE


def _try_normal_shop_buy(state, mid, payload, db):
    import server.app.economy.normal_shop as normal_shop
    import server.app.lobby.mail_rewards as mail_rewards

    kind, goods, coin, price, count, coins = _parse_buy_packet(payload)
    offer = next(
        (
            o
            for o in normal_shop.catalog()['offers']
            if o.get('available') and o['goodsId'] == goods
        ),
        None,
    )
    if offer is None:
        return None
    paid = {k: v for k, v in coins.items() if v > 0}
    effective_coin = next(iter(paid)) if len(paid) == 1 else coin
    payment = next((p for p in offer['payments'] if p['coinType'] == effective_coin), None)
    if payment is None or count < 1 or (coins and len(paid) != 1):
        log.warning(
            '[shop-buy] rejected goods=%s coin=%s price=%s count=%s coins=%s payments=%s',
            goods,
            coin,
            price,
            count,
            coins,
            offer['payments'],
        )
        raise ValueError('Cách trả hoặc số lượng mua không hợp lệ.')
    expected_total = payment['price'] * count
    if (
        (price != payment['price'] and not (price == 0 and effective_coin != coin))
        or coins.get(effective_coin) != expected_total
        or any(v for k, v in coins.items() if k != effective_coin)
    ):
        raise ValueError('Giá hoặc loại tiền thanh toán không khớp danh mục.')
    try:
        db.execute('BEGIN IMMEDIATE')
        planned = normal_shop.plan(
            db,
            {'kind': 'buy', 'goods_id': goods, 'payment': payment['key'], 'quantity': count},
        )
        normal_shop._preflight_values(planned['values'], state)
        packets = mail_rewards.commit_plan(db, state, planned['values'][0]['value'])
        packets.append(tip(mid, f'Đã mua {offer["name"]}.'))
        db.commit()
        return packets, None
    except mail_rewards.RewardError as exc:
        db.rollback()
        raise ValueError(str(exc)) from exc


def _use(payload, state):
    container, slot, size = struct.unpack_from('<IhH', payload)
    if size > 200:
        raise ValueError('Yêu cầu sử dụng không hợp lệ.')
    target = payload[8 : 8 + size].decode('utf-8')
    count, auto = struct.unpack_from('<iB', payload, 8 + size)
    _end(payload, 13 + size)
    if (
        container not in CAPACITY
        or slot < (-1 if container == 7 else 0)
        or count not in (0, 1)
        or auto
        or target not in ('', state['char_uuid'])
    ):
        raise ValueError('Chỉ hỗ trợ chọn avatar/nền đã sở hữu cho nhân vật của bạn.')
    return container, slot


def apply(state, mid, payload, db):
    """Acknowledge only after wallet, ownership and equipped selection commit."""
    try:
        if state.get('battle'):
            raise ValueError('Hãy về sảnh hoặc phòng chờ để mua/chọn avatar và nền.')
        if mid == 250:
            normal_result = _try_normal_shop_buy(state, mid, payload, db)
            if normal_result is not None:
                return normal_result
        request = _buy(payload) if mid == 250 else _use(payload, state)
        db.execute('BEGIN IMMEDIATE')
        profile, containers = snapshot(db), inventory.load(db)
        catalog = _get(db, CATALOG, {})
        if mid == 250:
            row = catalog.get(str(request))
            if not row:
                raise ValueError('Món này chưa đủ tài nguyên để mở bán.')
            container = row['container']
            items = containers.setdefault(str(container), [])
            if any(i['template_id'] == request and i['count'] > 0 for i in items):
                raise ValueError('Bạn đã sở hữu món này vĩnh viễn, không cần mua lại.')
            if profile['currency'][1] < PRICE:
                raise ValueError('Bạn không đủ 100 bạc.')
            occupied = {i['slot_no'] for i in items}
            slot = next((s for s in range(CAPACITY[container]) if s not in occupied), None)
            if slot is None:
                raise ValueError('Túi avatar/nền đã đầy.')
            item = dict.fromkeys(inventory.FIELDS, 0)
            item.update(
                uuid='cosmetic-' + uuid.uuid4().hex,
                template_id=request,
                count=1,
                create_time=int(time.time()),
                slot_no=slot,
            )
            items.append(item)
            profile['currency'][1] -= PRICE
            packets = [
                (1039, struct.pack('<HH6i', 2, 0, *profile['currency'])),
                (1100, inventory.list_payload(container, [item], notify_type=2)),
            ]
            packets.append(tip(mid, 'Đã mua vĩnh viễn. Vào Túi đồ để chọn sử dụng.'))
        else:
            container, slot = request
            items = containers.get(str(container), [])
            item = next((i for i in items if i['slot_no'] == slot and i['count'] > 0), None)
            removing = container == 7 and slot == -1
            if not removing and (item is None or item.get('life_time', 0)):
                raise ValueError('Không tìm thấy avatar/nền vĩnh viễn trong túi.')
            row = catalog.get(str(item['template_id'])) if item else None
            if not removing and (not row or row['container'] != container):
                raise ValueError('Món này chưa đủ tài nguyên để sử dụng.')
            key = 'avatar' if container == 4 else 'decorate'
            profile[key] = 0 if removing else item['template_id']
            for other in items:
                other['ext_flag'] = (other['ext_flag'] & ~32) | (32 if other is item else 0)
            packets = [
                (1100, inventory.list_payload(container, items)),
                (1023, struct.pack('<I', profile[key]))
                if container == 4
                else (85, struct.pack('<BIH', 1, profile[key], 0)),
            ]
        inventory.save(containers, db)
        _set(db, PROFILE, profile)
        db.commit()
        state.update(avatar=profile['avatar'], decorate_id=profile['decorate'])
        return packets, None
    except (ValueError, UnicodeError, struct.error) as exc:
        db.rollback()
        message = (
            str(exc)
            if isinstance(exc, ValueError) and not isinstance(exc, UnicodeError)
            else 'Yêu cầu shop không hợp lệ.'
        )
        return [tip(mid, message)], message


def sell_item(state, payload, db):
    """Handle Flash C151 RequestSaleItem (<Ih: container, slot_no) atomically."""
    try:
        if state.get('battle'):
            raise ValueError('Hãy về sảnh hoặc phòng chờ để bán vật phẩm.')
        container, slot_no = struct.unpack_from('<Ih', payload)
        _end(payload, 6)
        if container not in (2, 3):
            raise ValueError('Chỉ hỗ trợ bán vật phẩm ở ngăn Vật phẩm hoặc Nguyên liệu.')
        db.execute('BEGIN IMMEDIATE')
        profile, containers = snapshot(db), inventory.load(db)
        items = containers.get(str(container), [])
        item = next((i for i in items if i['slot_no'] == slot_no and i['count'] > 0), None)
        if item is None:
            raise ValueError('Không tìm thấy vật phẩm trong ô đã chọn.')
        tmpl = next(
            (
                r
                for r in storage.template_rows('ItemTemplate_table.xml')
                if int(r.get('nItemId') or 0) == item['template_id']
            ),
            None,
        )
        sale_price = int(tmpl.get('iSalePrice') or 0) if tmpl else 0
        sale_coin = int(tmpl.get('nSaleCoinType') or 0) if tmpl else 0
        if sale_price <= 0 or sale_coin not in range(1, 7):
            raise ValueError('Vật phẩm này không thể bán.')
        total = sale_price * item['count']
        containers[str(container)] = [i for i in items if i is not item]
        profile['currency'][sale_coin - 1] += total
        inventory.save(containers, db)
        _set(db, PROFILE, profile)
        db.commit()
        uid = item['uuid'].encode('utf-8')
        delete_body = struct.pack('<IHhHH', container, 1, slot_no, 1, len(uid)) + uid
        name = (tmpl.get('szName') or '').strip() or f'#{item["template_id"]}'
        packets = [
            (1039, struct.pack('<HH6i', 2, 0, *profile['currency'])),
            (1103, delete_body),
            tip(151, f'Đã bán {name} x{item["count"]}.'),
        ]
        return packets, None
    except (ValueError, UnicodeError, struct.error) as exc:
        db.rollback()
        message = (
            str(exc)
            if isinstance(exc, ValueError) and not isinstance(exc, UnicodeError)
            else 'Yêu cầu bán vật phẩm không hợp lệ.'
        )
        return [tip(151, message)], message


def tidy_container(state, payload, db):
    """Handle Flash C152 RequestCleanUpCont (<I: container) by stacking, sorting and compacting slots."""
    try:
        if state.get('battle'):
            raise ValueError('Hãy về sảnh hoặc phòng chờ để sắp xếp túi.')
        (container,) = struct.unpack_from('<I', payload)
        _end(payload, 4)
        if container not in (2, 3, 4, 5, 7):
            raise ValueError('Ngăn túi không hỗ trợ sắp xếp.')
        stack_limits = {
            int(r['nItemId']): max(1, int(r.get('iStackMax') or 1))
            for r in storage.template_rows('ItemTemplate_table.xml')
            if r.get('nItemId')
        }
        db.execute('BEGIN IMMEDIATE')
        containers = inventory.load(db)
        items = [dict(i) for i in containers.get(str(container), []) if i.get('count', 0) > 0]
        merged = []
        for item in items:
            limit = stack_limits.get(item['template_id'], 1)
            if limit <= 1 or item['count'] >= limit:
                merged.append(item)
                continue
            key = (
                item['template_id'],
                item['life_time'],
                item['ext_flag'],
                item['level'],
                item['up_level'],
                item['exp'],
                item['rank'],
            )
            remaining = item['count']
            for existing in merged:
                ekey = (
                    existing['template_id'],
                    existing['life_time'],
                    existing['ext_flag'],
                    existing['level'],
                    existing['up_level'],
                    existing['exp'],
                    existing['rank'],
                )
                if ekey == key and existing['count'] < limit:
                    take = min(remaining, limit - existing['count'])
                    existing['count'] += take
                    remaining -= take
                    if remaining == 0:
                        break
            if remaining > 0:
                item['count'] = remaining
                merged.append(item)
        merged.sort(
            key=lambda i: (
                i['template_id'],
                -i['level'],
                -i['count'],
                i['create_time'],
                i['uuid'],
            )
        )
        for slot_no, item in enumerate(merged):
            item['slot_no'] = slot_no
        containers[str(container)] = merged
        inventory.save(containers, db)
        db.commit()
        return [
            (1100, inventory.list_payload(container, merged, notify_type=1)),
            tip(152, 'Đã sắp xếp túi đồ.'),
        ], None
    except (ValueError, UnicodeError, struct.error) as exc:
        db.rollback()
        message = (
            str(exc)
            if isinstance(exc, ValueError) and not isinstance(exc, UnicodeError)
            else 'Yêu cầu sắp xếp túi không hợp lệ.'
        )
        return [tip(152, message)], message
    except BaseException:
        db.rollback()
        raise
