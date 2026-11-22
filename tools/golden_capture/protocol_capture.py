"""Golden protocol fixture capture for HTTP, WS bridge, and Sixcube AUTH/GATE/CHAT (Ticket 03).

Runs entirely against an isolated temporary copy of data/bangbang.sqlite3 on
ephemeral loopback ports; never edits server/ or the main database.
"""

from __future__ import annotations

import argparse
import base64
import hashlib
import http.client
import json
import os
import secrets
import shutil
import socket
import struct
import tempfile
import threading
import time
from pathlib import Path
from typing import Any

ROOT = Path(__file__).resolve().parents[2]
DEFAULT_DB = ROOT / 'data' / 'bangbang.sqlite3'
DEFAULT_OUT = ROOT / 'server-go' / 'testdata' / 'golden' / 'protocol'


def _free_port() -> int:
    with socket.socket(socket.AF_INET, socket.SOCK_STREAM) as s:
        s.bind(('127.0.0.1', 0))
        return int(s.getsockname()[1])


def _frame(mid: int, body: bytes = b'') -> bytes:
    inner = struct.pack('<HI', mid, 0) + body
    return struct.pack('<H', 2 + len(inner)) + inner


def _pstr(text: str) -> bytes:
    raw = text.encode('utf-8')
    return struct.pack('<H', len(raw)) + raw


def _pop_frames(buf: bytearray) -> list[tuple[int, bytes]]:
    out: list[tuple[int, bytes]] = []
    while len(buf) >= 2:
        length = struct.unpack_from('<H', buf, 0)[0]
        if len(buf) < length:
            break
        raw = bytes(buf[:length])
        del buf[:length]
        if len(raw) >= 8:
            mid = struct.unpack_from('<H', raw, 2)[0]
            out.append((mid, raw[8:]))
    return out


class RawWSClient:
    """Minimal RFC 6455 client over loopback TCP for deterministic bridge capture."""

    def __init__(
        self, host: str, port: int, path: str, *, origin: str | None, cookie: str | None
    ) -> None:
        self.sock = socket.create_connection((host, port), timeout=5.0)
        key = base64.b64encode(secrets.token_bytes(16)).decode('ascii')
        headers = [
            f'GET {path} HTTP/1.1',
            f'Host: {host}:{port}',
            'Upgrade: websocket',
            'Connection: Upgrade',
            f'Sec-WebSocket-Key: {key}',
            'Sec-WebSocket-Version: 13',
        ]
        if origin is not None:
            headers.append(f'Origin: {origin}')
        if cookie is not None:
            headers.append(f'Cookie: bb_web_session={cookie}')
        req = '\r\n'.join(headers) + '\r\n\r\n'
        self.sock.sendall(req.encode('ascii'))
        resp = bytearray()
        while b'\r\n\r\n' not in resp:
            chunk = self.sock.recv(4096)
            if not chunk:
                break
            resp.extend(chunk)
        head, rest = (
            bytes(resp).split(b'\r\n\r\n', 1) if b'\r\n\r\n' in resp else (bytes(resp), b'')
        )
        lines = head.decode('latin-1').split('\r\n')
        self.status = int(lines[0].split()[1]) if lines and len(lines[0].split()) >= 2 else 0
        self.rx_buf = bytearray(rest)
        self.tcp_buf = bytearray()

    def close(self) -> None:
        try:
            self.sock.close()
        except OSError:
            pass

    def _recv_exact(self, n: int) -> bytes:
        while len(self.rx_buf) < n:
            chunk = self.sock.recv(4096)
            if not chunk:
                raise EOFError('WS closed')
            self.rx_buf.extend(chunk)
        out = bytes(self.rx_buf[:n])
        del self.rx_buf[:n]
        return out

    def send_ws_binary(self, payload: bytes) -> None:
        mask = secrets.token_bytes(4)
        n = len(payload)
        if n < 126:
            hdr = bytes((0x82, 0x80 | n))
        elif n <= 65535:
            hdr = bytes((0x82, 0x80 | 126)) + struct.pack('!H', n)
        else:
            hdr = bytes((0x82, 0x80 | 127)) + struct.pack('!Q', n)
        masked = bytes(b ^ mask[i % 4] for i, b in enumerate(payload))
        self.sock.sendall(hdr + mask + masked)

    def read_ws_frame(self, timeout: float = 2.0) -> tuple[int, bytes]:
        self.sock.settimeout(timeout)
        first, second = self._recv_exact(2)
        opcode = first & 0x0F
        n = second & 0x7F
        if n == 126:
            (n,) = struct.unpack('!H', self._recv_exact(2))
        elif n == 127:
            (n,) = struct.unpack('!Q', self._recv_exact(8))
        payload = self._recv_exact(n)
        return opcode, payload

    def drain_initial_handshake(self) -> None:
        # Bridge relays Sixcube's initial 2-byte 0x0000 encryption handshake.
        deadline = time.monotonic() + 2.0
        while len(self.tcp_buf) < 2 and time.monotonic() < deadline:
            op, payload = self.read_ws_frame(timeout=max(0.1, deadline - time.monotonic()))
            if op == 2:
                self.tcp_buf.extend(payload)
        if self.tcp_buf[:2] == b'\x00\x00':
            del self.tcp_buf[:2]

    def read_sixcube_until(self, predicate, timeout: float = 2.0) -> list[tuple[int, bytes]]:
        frames = _pop_frames(self.tcp_buf)
        deadline = time.monotonic() + timeout
        while not predicate(frames) and time.monotonic() < deadline:
            try:
                op, payload = self.read_ws_frame(timeout=max(0.05, deadline - time.monotonic()))
            except (TimeoutError, socket.timeout, EOFError):
                break
            if op == 8:
                code = struct.unpack_from('!H', payload)[0] if len(payload) >= 2 else 0
                frames.append((-1, struct.pack('<H', code)))
                break
            if op == 2:
                self.tcp_buf.extend(payload)
                frames.extend(_pop_frames(self.tcp_buf))
        return frames


def _http_req(
    port: int,
    method: str,
    path: str,
    body_obj: dict[str, Any] | None = None,
    cookie: str | None = None,
) -> dict[str, Any]:
    conn = http.client.HTTPConnection('127.0.0.1', port, timeout=5)
    headers: dict[str, str] = {}
    if cookie:
        headers['Cookie'] = f'bb_web_session={cookie}'
    raw_body = None
    if body_obj is not None:
        raw_body = json.dumps(body_obj).encode('utf-8')
        headers['Content-Type'] = 'application/json'
    conn.request(method, path, body=raw_body, headers=headers)
    resp = conn.getresponse()
    raw = resp.read().decode('utf-8', 'replace')
    set_cookie = resp.getheader('Set-Cookie')
    conn.close()
    parsed = None
    try:
        parsed = json.loads(raw)
    except ValueError:
        parsed = raw
    extracted_cookie = None
    if set_cookie and 'bb_web_session=' in set_cookie:
        val = set_cookie.split('bb_web_session=', 1)[1].split(';', 1)[0]
        if val:
            extracted_cookie = val
    return {
        'status': resp.status,
        'set_cookie_present': bool(set_cookie),
        'cookie': extracted_cookie,
        'body': parsed,
    }


def _normalize_http(obj: Any) -> Any:
    if isinstance(obj, dict):
        out = {}
        for k, v in obj.items():
            if k == 'loginToken' and isinstance(v, str) and v:
                out[k] = '<LOGIN_TOKEN>'
            elif k == 'cookie' and isinstance(v, str) and v:
                out[k] = '<SESSION_COOKIE>'
            elif k == 'instance' and isinstance(v, str):
                out[k] = '<INSTANCE>'
            else:
                out[k] = _normalize_http(v)
        return out
    if isinstance(obj, list):
        return [_normalize_http(v) for v in obj]
    return obj


def _normalize_frame(mid: int, body: bytes) -> dict[str, Any]:
    summary: dict[str, Any] = {'msg_id': mid, 'byte_len': len(body)}
    if mid == 901 and len(body) >= 16:
        _, _, flag, ident = struct.unpack_from('<4I', body, 0)
        summary['normalized'] = {
            'game_token': '<GAME_TOKEN>',
            'expires': '<EPOCH_SEC>',
            'flag': flag,
            'char_id': ident,
        }
    elif mid == 906 and len(body) >= 2:
        summary['normalized'] = {
            'server_count': struct.unpack_from('<H', body, 0)[0],
            'host': '127.0.0.1',
            'port': '<NATIVE_PORT>',
        }
    elif mid == 1003 and len(body) == 12:
        summary['normalized'] = {'utc_ms': '<EPOCH_MS>', 'utc_sec': '<EPOCH_SEC>'}
    elif mid == 1005 and len(body) == 8:
        ident, _ = struct.unpack_from('<II', body, 0)
        summary['normalized'] = {'char_id': ident, 'game_token': '<GAME_TOKEN>'}
    elif mid in (1951, 1952):
        summary['normalized'] = {
            'byte_len': len(body),
            'note': 'World Boss live status/timer normalized',
        }
    elif mid in (1008, 902, 903, 3500):
        summary['payload_hex'] = body.hex()
    elif mid == 1100 and len(body) >= 4:
        summary['normalized'] = {
            'container': struct.unpack_from('<I', body, 0)[0],
            'byte_len': len(body),
        }
    elif mid in (1016, 1023, 1150):
        summary['normalized'] = {'byte_len': len(body)}
    elif mid == 1724 and len(body) >= 2:
        summary['normalized'] = {'room_count': struct.unpack_from('<H', body, 0)[0]}
    elif mid in (60001, 60009) and len(body) >= 2:
        try:
            payload = json.loads(body[2:].decode('utf-8'))
            if isinstance(payload, dict) and 'server_time' in payload:
                payload['server_time'] = '<EPOCH_SEC>'
            summary['json'] = payload
        except (ValueError, UnicodeError):
            summary['payload_sha256_16'] = hashlib.sha256(body).hexdigest()[:16]
    else:
        summary['payload_sha256_16'] = hashlib.sha256(body).hexdigest()[:16]
    return summary


def capture_all(source_db: Path = DEFAULT_DB) -> dict[str, Any]:
    with tempfile.TemporaryDirectory(prefix='bb_proto_') as tmpdir:
        tmp_db = Path(tmpdir) / 'bangbang.sqlite3'
        shutil.copy2(source_db, tmp_db)
        old_env = os.environ.get('BB_DATABASE')
        old_launch = os.environ.get('BB_LAUNCH_ID')
        os.environ['BB_DATABASE'] = str(tmp_db)
        os.environ['BB_LAUNCH_ID'] = 'oracle-capture'

        import server.adapters.http.html5_bridge as html5_bridge
        import server.adapters.http.http_server as http_server
        import server.adapters.native.cpp_backend as cpp_backend
        import server.adapters.persistence.storage as storage
        import server.adapters.persistence.world_boss_store as world_boss_store
        import server.adapters.tcp.sixcube_server as sixcube_server
        import server.app.lobby.characters as characters
        import server.app.lobby.guilds as guilds
        import server.app.lobby.offline_mail as offline_mail
        import server.domain.battle.battle_map as battle_map
        import server.domain.battle.combat_data as combat_data
        from server.adapters.persistence.auth_store import Store

        storage._resolved_database.cache_clear()
        combat_data._rows.cache_clear()
        combat_data._matching_row.cache_clear()
        battle_map._definition.cache_clear()
        characters._sessions.clear()
        characters._locks.clear()

        cpp_backend.initialize()
        http_server.STORE = Store(tmp_db)
        characters.initialize()
        guilds.initialize()
        offline_mail.initialize()
        world_boss_store.initialize()

        native_port = _free_port()
        sixcube_server.LISTEN_PORT = native_port
        html5_bridge.TCP_DESTINATION = ('127.0.0.1', native_port)
        sixcube_server.start_sixcube(bind='127.0.0.1')

        http_server.Server.allow_reuse_address = True
        httpd = http_server.Server(('127.0.0.1', 0), http_server.Handler)
        http_port = httpd.server_address[1]
        http_thread = threading.Thread(target=httpd.serve_forever, daemon=True)
        http_thread.start()

        try:
            # 1. HTTP auth & health fixtures
            health = _normalize_http(_http_req(http_port, 'GET', '/health'))
            login_new = _http_req(
                http_port,
                'POST',
                '/api/login',
                {'username': 'oracle_user_1', 'password': 'secret123'},
            )
            cookie = login_new['cookie']
            login_wrong_pw = _normalize_http(
                _http_req(
                    http_port,
                    'POST',
                    '/api/login',
                    {'username': 'oracle_user_1', 'password': 'wrongpass'},
                )
            )
            login_short = _normalize_http(
                _http_req(
                    http_port,
                    'POST',
                    '/api/login',
                    {'username': 'ab', 'password': '123'},
                )
            )
            login_test_1 = _http_req(
                http_port,
                'POST',
                '/api/login',
                {'username': '1', 'password': '1'},
            )
            session_valid = _http_req(http_port, 'POST', '/api/session', {}, cookie=cookie)
            login_token = session_valid['body']['loginToken']
            session_missing = _normalize_http(_http_req(http_port, 'POST', '/api/session', {}))

            http_fixture = {
                'health': health,
                'cases': [
                    {
                        'name': 'login_auto_register',
                        'adr_0008_divergence': True,
                        'note': 'Python auto-registers unknown username on /api/login; Go splits POST /api/register.',
                        'response': _normalize_http(login_new),
                    },
                    {
                        'name': 'login_wrong_password',
                        'adr_0008_divergence': False,
                        'response': login_wrong_pw,
                    },
                    {
                        'name': 'login_invalid_length',
                        'adr_0008_divergence': False,
                        'response': login_short,
                    },
                    {
                        'name': 'login_test_account_1',
                        'adr_0008_divergence': True,
                        'note': 'Python allows special local test account "1"; Go removes it per ADR-0008.',
                        'response': _normalize_http(login_test_1),
                    },
                    {
                        'name': 'session_refresh_valid',
                        'adr_0008_divergence': False,
                        'response': _normalize_http(session_valid),
                    },
                    {
                        'name': 'session_missing_cookie',
                        'adr_0008_divergence': False,
                        'response': session_missing,
                    },
                ],
            }

            # 2. WS validation fixtures
            origin = f'http://127.0.0.1:{http_port}'
            ws_unauth = RawWSClient(
                '127.0.0.1', http_port, '/html5/ws?role=AUTH', origin=origin, cookie=None
            )
            ws_unauth_status = ws_unauth.status
            ws_unauth.close()

            ws_bad_origin = RawWSClient(
                '127.0.0.1',
                http_port,
                '/html5/ws?role=AUTH',
                origin='http://evil.example',
                cookie=cookie,
            )
            ws_bad_origin_status = ws_bad_origin.status
            ws_bad_origin.close()

            ws_bad_role = RawWSClient(
                '127.0.0.1', http_port, '/html5/ws?role=INVALID', origin=origin, cookie=cookie
            )
            ws_bad_role_status = ws_bad_role.status
            ws_bad_role.close()

            # Disallowed message on AUTH (C61 belongs to GATE)
            ws_reject_msg = RawWSClient(
                '127.0.0.1', http_port, '/html5/ws?role=AUTH', origin=origin, cookie=cookie
            )
            ws_reject_msg.drain_initial_handshake()
            ws_reject_msg.send_ws_binary(_frame(61))
            reject_frames = ws_reject_msg.read_sixcube_until(lambda fs: any(m == -1 for m, _ in fs))
            ws_reject_msg.close()

            # 3. Sixcube AUTH -> GATE -> CHAT
            ws_auth = RawWSClient(
                '127.0.0.1', http_port, '/html5/ws?role=AUTH', origin=origin, cookie=cookie
            )
            ws_auth.drain_initial_handshake()
            ws_auth.send_ws_binary(
                _frame(52, struct.pack('<III', 0, 0, 0) + _pstr('curVersion=1.0'))
            )
            auth_ver_frames = ws_auth.read_sixcube_until(lambda fs: any(m == 903 for m, _ in fs))
            c51_body = (
                b'\x00'
                + _pstr('oracle_user_1')
                + _pstr(login_token)
                + (_pstr('') * 6)
                + struct.pack('<I', 1)
            )
            ws_auth.send_ws_binary(_frame(51, c51_body))
            auth_login_frames = ws_auth.read_sixcube_until(lambda fs: any(m == 906 for m, _ in fs))
            ws_auth.close()

            s901_body = next(b for m, b in auth_login_frames if m == 901)
            game_token, _, _, char_id = struct.unpack_from('<4I', s901_body, 0)
            char_uuid = f'multiplayer-char-{char_id}'

            # GATE flow
            ws_gate = RawWSClient(
                '127.0.0.1', http_port, '/html5/ws?role=GATE', origin=origin, cookie=cookie
            )
            ws_gate.drain_initial_handshake()
            ws_gate.send_ws_binary(_frame(52, struct.pack('<III', 0, 0, 0) + _pstr('1.0')))
            gate_ver_frames = ws_gate.read_sixcube_until(lambda fs: any(m == 903 for m, _ in fs))

            ws_gate.send_ws_binary(_frame(54, struct.pack('<II', game_token, char_id)))
            gate_pick_frames = ws_gate.read_sixcube_until(lambda fs: any(m == 1008 for m, _ in fs))

            c56_body = (
                _pstr(char_uuid)
                + _pstr('')
                + struct.pack('<I', char_id)
                + _pstr('')
                + struct.pack('<h', 0)
            )
            ws_gate.send_ws_binary(_frame(56, c56_body))
            gate_enter_frames = ws_gate.read_sixcube_until(lambda fs: len(fs) >= 9)

            ws_gate.send_ws_binary(_frame(72))
            gate_garage_frames = ws_gate.read_sixcube_until(
                lambda fs: any(m == 1150 for m, _ in fs)
            )

            ws_gate.send_ws_binary(_frame(165))
            gate_complete_frames = ws_gate.read_sixcube_until(
                lambda fs: any(m == 1951 for m, _ in fs), timeout=1.0
            )

            ws_gate.send_ws_binary(_frame(61))
            gate_ping_frames = ws_gate.read_sixcube_until(lambda fs: any(m == 1003 for m, _ in fs))

            # Malformed M3 payload rejected on GATE (C605 wrong length)
            ws_gate_bad = RawWSClient(
                '127.0.0.1', http_port, '/html5/ws?role=GATE', origin=origin, cookie=cookie
            )
            ws_gate_bad.drain_initial_handshake()
            ws_gate_bad.send_ws_binary(_frame(61))
            ws_gate_bad.read_sixcube_until(lambda fs: any(m == 1003 for m, _ in fs))
            ws_gate_bad.send_ws_binary(_frame(605, b'\x01\x02'))  # Missing C54 bind & bad length
            gate_bad_frames = ws_gate_bad.read_sixcube_until(lambda fs: any(m == -1 for m, _ in fs))
            ws_gate_bad.close()

            # 4. Lobby / Shop / Mail / Guild / Settings on active GATE
            ws_gate.send_ws_binary(_frame(607, struct.pack('<IB', 0, 1)))
            hall_frames = ws_gate.read_sixcube_until(lambda fs: any(m == 1724 for m, _ in fs))

            shop_json = json.dumps(
                {'v': 1, 'request_id': 'req0001', 'operation_id': 'op0001', 'action': 'status'},
                separators=(',', ':'),
            ).encode('utf-8')
            ws_gate.send_ws_binary(_frame(60008, struct.pack('<H', len(shop_json)) + shop_json))
            shop_frames = ws_gate.read_sixcube_until(lambda fs: any(m == 60009 for m, _ in fs))

            mail_json = json.dumps(
                {'v': 1, 'request_id': 'mail0001', 'action': 'list', 'offset': 0, 'limit': 20},
                separators=(',', ':'),
            ).encode('utf-8')
            ws_gate.send_ws_binary(_frame(60000, struct.pack('<H', len(mail_json)) + mail_json))
            mail_frames = ws_gate.read_sixcube_until(lambda fs: any(m == 60001 for m, _ in fs))

            ws_gate.send_ws_binary(_frame(662, struct.pack('<H', 0)))
            guild_frames = ws_gate.read_sixcube_until(lambda fs: bool(fs), timeout=0.5)

            opts_json = json.dumps(
                {'skillSlot': [10, 1, 2, 4], 'keyBoardSet': []}, separators=(',', ':')
            ).encode('utf-8')
            ws_gate.send_ws_binary(_frame(88, struct.pack('<H', len(opts_json)) + opts_json))
            settings_frames = ws_gate.read_sixcube_until(lambda fs: any(m == 1047 for m, _ in fs))
            ws_gate.close()

            # CHAT flow
            ws_chat = RawWSClient(
                '127.0.0.1', http_port, '/html5/ws?role=CHAT', origin=origin, cookie=cookie
            )
            ws_chat.drain_initial_handshake()
            ws_chat.send_ws_binary(_frame(54, struct.pack('<II', game_token, char_id)))
            chat_bind_frames = ws_chat.read_sixcube_until(lambda fs: any(m == 3500 for m, _ in fs))
            ws_chat.send_ws_binary(_frame(60, struct.pack('<II', 1, 0)))
            ws_chat.close()

            logout_res = _normalize_http(
                _http_req(http_port, 'POST', '/api/logout', {}, cookie=cookie)
            )
            http_fixture['cases'].append(
                {'name': 'logout', 'adr_0008_divergence': False, 'response': logout_res}
            )

            ws_validation_fixture = {
                'handshake_rejections': [
                    {'case': 'unauthenticated', 'http_status': ws_unauth_status},
                    {'case': 'bad_origin', 'http_status': ws_bad_origin_status},
                    {'case': 'invalid_role', 'http_status': ws_bad_role_status},
                ],
                'inband_rejections': [
                    {
                        'case': 'disallowed_msg_id_on_auth_c61',
                        'ws_close_code': struct.unpack('<H', reject_frames[-1][1])[0]
                        if reject_frames and reject_frames[-1][0] == -1
                        else None,
                    },
                    {
                        'case': 'unbound_or_bad_m3_on_gate_c605',
                        'ws_close_code': struct.unpack('<H', gate_bad_frames[-1][1])[0]
                        if gate_bad_frames and gate_bad_frames[-1][0] == -1
                        else None,
                    },
                ],
            }

            sixcube_fixture = {
                'auth': {
                    'c52_reply': [_normalize_frame(m, b) for m, b in auth_ver_frames],
                    'c51_reply': [_normalize_frame(m, b) for m, b in auth_login_frames],
                },
                'gate': {
                    'c52_reply': [_normalize_frame(m, b) for m, b in gate_ver_frames],
                    'c54_reply': [_normalize_frame(m, b) for m, b in gate_pick_frames],
                    'c56_reply': [_normalize_frame(m, b) for m, b in gate_enter_frames],
                    'c72_reply': [_normalize_frame(m, b) for m, b in gate_garage_frames],
                    'c165_reply': [_normalize_frame(m, b) for m, b in gate_complete_frames],
                    'c61_ping_reply': [_normalize_frame(m, b) for m, b in gate_ping_frames],
                },
                'chat': {
                    'c54_reply': [_normalize_frame(m, b) for m, b in chat_bind_frames],
                    'c60_heartbeat_sent': True,
                },
            }

            lobby_ops_fixture = {
                'c607_hall_list': [_normalize_frame(m, b) for m, b in hall_frames],
                'c60008_normal_shop_status': [_normalize_frame(m, b) for m, b in shop_frames],
                'c60000_offline_mail_list': [_normalize_frame(m, b) for m, b in mail_frames],
                'c662_guild_search': [_normalize_frame(m, b) for m, b in guild_frames],
                'c88_player_settings': [_normalize_frame(m, b) for m, b in settings_frames],
            }

            return {
                'http_auth_health.json': http_fixture,
                'ws_validation.json': ws_validation_fixture,
                'sixcube_auth_gate_chat.json': sixcube_fixture,
                'lobby_shop_guild_mail.json': lobby_ops_fixture,
            }
        finally:
            httpd.shutdown()
            httpd.server_close()
            if old_env is None:
                os.environ.pop('BB_DATABASE', None)
            else:
                os.environ['BB_DATABASE'] = old_env
            if old_launch is None:
                os.environ.pop('BB_LAUNCH_ID', None)
            else:
                os.environ['BB_LAUNCH_ID'] = old_launch
            storage._resolved_database.cache_clear()
            combat_data._rows.cache_clear()
            combat_data._matching_row.cache_clear()
            battle_map._definition.cache_clear()


def main() -> int:
    parser = argparse.ArgumentParser(
        description='Capture golden HTTP/WS/Sixcube protocol fixtures.'
    )
    parser.add_argument('--out', type=Path, default=DEFAULT_OUT)
    parser.add_argument('--verify-reproducible', action='store_true')
    args = parser.parse_args()

    first = capture_all()
    if args.verify_reproducible:
        second = capture_all()
        for name, data in first.items():
            r1 = json.dumps(data, ensure_ascii=False, indent=2) + '\n'
            r2 = json.dumps(second[name], ensure_ascii=False, indent=2) + '\n'
            if r1 != r2:
                raise AssertionError(
                    f'Protocol fixture {name} is not reproducible across fresh DB runs'
                )

    args.out.mkdir(parents=True, exist_ok=True)
    for name, data in first.items():
        path = args.out / name
        path.write_text(json.dumps(data, ensure_ascii=False, indent=2) + '\n', encoding='utf-8')
        print(f'[protocol] wrote {path}')
    return 0


if __name__ == '__main__':
    raise SystemExit(main())
