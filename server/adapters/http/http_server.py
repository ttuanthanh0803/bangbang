"""Bang Bang Private — HTTP + login + static + start policy/socket threads."""

from __future__ import annotations

import argparse
import json
import logging
import os
import posixpath
import shutil
import ssl
import sys
import tempfile
import threading
import time
import urllib.request
from http.server import SimpleHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from urllib.parse import urlparse

if sys.stdout and hasattr(sys.stdout, 'reconfigure'):
    try:
        sys.stdout.reconfigure(encoding='utf-8', errors='replace')
    except Exception:
        pass
if sys.stderr and hasattr(sys.stderr, 'reconfigure'):
    try:
        sys.stderr.reconfigure(encoding='utf-8', errors='replace')
    except Exception:
        pass

from server.adapters.persistence.auth_store import Store
from server.adapters.persistence.server_logging import LEVELS, configure, get_logger
from server.adapters.persistence.storage import SCHEMA_VERSION, connection
from server.adapters.persistence.storage_import import initialize
from server.config import DATA_DIR as DATA
from server.config import WWW_DIR as WWW

log = get_logger('http')

STORE = Store()
MAX_FALLBACK_BYTES = 20 * 1024 * 1024
NATIVE_PORT: int = 49119
DYNAMIC_FLASH_CUBS = frozenset(('/rez/server.cub', '/rez/serverList.cub'))


def _normalize_optional_url(raw: str) -> str:
    val = raw.strip().rstrip('/')
    if val.lower() in ('', 'off', 'none', 'disabled'):
        return ''
    return val


ASSET_R2_URL: str = os.environ.get('BB_ASSET_R2_URL', '').strip().rstrip('/')
ASSET_PREFER_R2: bool = os.environ.get('BB_ASSET_PREFER_R2', '').strip().lower() in (
    '1',
    'true',
    'yes',
)
ASSET_FALLBACK_URL: str = _normalize_optional_url(
    os.environ.get('BB_ASSET_FALLBACK_URL', 'https://netzone.id.vn')
)
ASSET_CACHE_FALLBACK: bool = os.environ.get(
    'BB_ASSET_CACHE_FALLBACK', 'true'
).strip().lower() not in (
    '0',
    'false',
    'no',
)


def _is_admin_or_api(path: str) -> bool:
    return (
        path == '/admin' or path.startswith('/admin/') or path == '/api' or path.startswith('/api/')
    )


def _is_r2_asset_path(path: str) -> bool:
    if _is_admin_or_api(path) or path in DYNAMIC_FLASH_CUBS:
        return False
    if (
        path.startswith('/rez/')
        or path.startswith('/assets/')
        or path.startswith('/html5/assets/')
        or path.startswith('/html5/assets_')
        or path.startswith('/html5/vendor_m82/')
    ):
        return True
    if path.startswith('/html5/'):
        rest = path.removeprefix('/html5/')
        return '/' not in rest and rest.endswith('_catalog.json')
    if path == '/mdlist.xml':
        return True
    top = path.lstrip('/')
    if '/' in top:
        return False
    return posixpath.splitext(top)[1].lower() in ('.dat', '.swf', '.swz', '.cub')


def _is_fallback_asset_path(path: str) -> bool:
    if (
        _is_admin_or_api(path)
        or path in DYNAMIC_FLASH_CUBS
        or path == '/html5'
        or path.startswith('/html5/')
    ):
        return False
    if path.startswith('/rez/'):
        return True
    return posixpath.splitext(path)[1].lower() in ('.swf', '.png', '.jpg', '.dat', '.cub', '.xml')


def _safe_www_target(root: Path, req_path: str) -> tuple[str, Path] | None:
    if '..' in req_path:
        return None
    cleaned = posixpath.normpath('/' + req_path.lstrip('/'))
    if cleaned == '/':
        cleaned = '/index.html'
    resolved_root = root.resolve()
    rel = cleaned.lstrip('/')
    target = (resolved_root / rel).resolve() if rel else resolved_root
    if target != resolved_root and resolved_root not in target.parents:
        return None
    return cleaned, target


def _write_atomic(target: Path, data: bytes) -> None:
    target.parent.mkdir(parents=True, exist_ok=True)
    tmp_path: Path | None = None
    try:
        with tempfile.NamedTemporaryFile(
            dir=target.parent, prefix='.asset-tmp-', delete=False
        ) as tmp:
            tmp_path = Path(tmp.name)
            tmp.write(data)
        os.replace(tmp_path, target)
    except Exception:
        if tmp_path is not None:
            tmp_path.unlink(missing_ok=True)
        raise


class Handler(SimpleHTTPRequestHandler):
    def __init__(self, *args, **kwargs):
        super().__init__(*args, directory=str(WWW), **kwargs)

    def end_headers(self) -> None:
        path = urlparse(getattr(self, 'path', '')).path
        import server.app.admin.admin_buff as admin_buff

        if admin_buff.page_path(path):
            self.send_header('Cache-Control', 'no-store')
            self.send_header('X-Content-Type-Options', 'nosniff')
            self.send_header('Referrer-Policy', 'no-referrer')
            self.send_header('X-Frame-Options', 'DENY')
            self.send_header(
                'Content-Security-Policy',
                "default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self'; connect-src 'self'; frame-ancestors 'none'; object-src 'none'; base-uri 'none'; form-action 'self'",
            )
        super().end_headers()

    def do_HEAD(self) -> None:
        path = urlparse(self.path).path
        import server.app.admin.admin_buff as admin_buff

        if path.startswith('/api/admin/'):
            return admin_buff.handle(self)
        if admin_buff.page_path(path):
            if not admin_buff.protect_page(self):
                return
        cub_body = self._dynamic_flash_cub(path)
        if cub_body is not None:
            self.send_response(200)
            self.send_header('Content-Type', 'application/xml; charset=utf-8')
            self.send_header('Cache-Control', 'no-store')
            self.send_header('Content-Length', str(len(cub_body)))
            self.end_headers()
            return
        if path not in ('/', '/index.html') and self._try_remote_asset(path, head_only=True):
            return
        super().do_HEAD()

    def log_message(self, fmt: str, *args) -> None:
        log.info('[http] ' + fmt, *args)

    def log_request(self, code='-', size='-') -> None:
        status = int(code) if str(code).isdigit() else 0
        level = (
            logging.ERROR if status >= 500 else logging.WARNING if status >= 400 else logging.INFO
        )
        if not log.isEnabledFor(level):
            return
        # Log status failures, including JSON responses that do not call send_error.
        # Avoid copying query tokens into persistent diagnostics.
        log.log(
            level,
            '[http] %s %s %s %s',
            self.command,
            urlparse(getattr(self, 'path', '')).path,
            code,
            size,
        )

    def log_error(self, fmt: str, *args) -> None:
        # The status/path is recorded once by log_request().
        log.debug('[http] ' + fmt, *args)

    def _json(
        self, code: int, obj: dict, set_cookie: str | None = None, clear_cookie: bool = False
    ) -> None:
        body = json.dumps(obj, ensure_ascii=False).encode('utf-8')
        self.send_response(code)
        self.send_header('Content-Type', 'application/json; charset=UTF-8')
        self.send_header('Cache-Control', 'no-store')
        self.send_header('Content-Length', str(len(body)))
        if clear_cookie:
            self.send_header(
                'Set-Cookie',
                'bb_web_session=; Path=/; Max-Age=0; HttpOnly; SameSite=Lax',
            )
        elif set_cookie:
            self.send_header(
                'Set-Cookie',
                f'bb_web_session={set_cookie}; Path=/; Max-Age=86400; HttpOnly; SameSite=Lax',
            )
        self.end_headers()
        self.wfile.write(body)

    def _read_json(self) -> dict:
        n = int(self.headers.get('Content-Length') or 0)
        raw = self.rfile.read(n) if n else b'{}'
        try:
            return json.loads(raw.decode('utf-8') or '{}')
        except Exception:
            return {}

    def _cookie(self) -> str | None:
        raw = self.headers.get('Cookie') or ''
        for part in raw.split(';'):
            if '=' in part:
                k, v = part.strip().split('=', 1)
                if k == 'bb_web_session':
                    return v
        return None

    def do_GET(self) -> None:
        path = urlparse(self.path).path
        import server.app.admin.admin_buff as admin_buff

        if path.startswith('/api/admin/'):
            return admin_buff.handle(self)
        if admin_buff.page_path(path):
            if not admin_buff.protect_page(self):
                return
        if path == '/html5/ws':
            from server.adapters.http.html5_bridge import handle_websocket

            session = STORE.session_from_cookie(self._cookie())
            return handle_websocket(self, session=session, store=STORE)
        if path == '/health':
            from server.adapters.native.cpp_backend import status as acceleration_status

            with connection() as db:
                db.execute('SELECT 1 FROM worlds LIMIT 1').fetchone()
            return self._json(
                200,
                {
                    'ok': True,
                    'service': 'bangbang-private',
                    'storage': 'sqlite',
                    'schema': SCHEMA_VERSION,
                    'instance': os.environ.get('BB_LAUNCH_ID', ''),
                    'combat_acceleration': acceleration_status(),
                },
            )
        from server.app.lobby.character_info import HTTP_ROUTES as CHARACTER_ROUTES
        from server.app.lobby.guild_protocol import HTTP_ROUTES

        if (
            path.startswith('/capi')
            or path.lower().endswith('.php')
            or path.lstrip('/').lower() in HTTP_ROUTES | CHARACTER_ROUTES
        ):
            from server.app.lobby.capi import handle

            hit = handle(self.path)
            if hit is None:
                self.send_error(404)
                return
            body, ctype = hit
            self.send_response(200)
            self.send_header('Content-Type', ctype)
            self.send_header('Cache-Control', 'no-store')
            self.send_header('Content-Length', str(len(body)))
            self.end_headers()
            self.wfile.write(body)
            return
        if path in ('/', '/index.html'):
            self.path = '/index.html'
            return super().do_GET()

        cub_body = self._dynamic_flash_cub(path)
        if cub_body is not None:
            self.send_response(200)
            self.send_header('Content-Type', 'application/xml; charset=utf-8')
            self.send_header('Cache-Control', 'no-store')
            self.send_header('Content-Length', str(len(cub_body)))
            self.end_headers()
            self.wfile.write(cub_body)
            return

        if self._try_remote_asset(path, head_only=False):
            return

        return super().do_GET()

    def _dynamic_flash_cub(self, path: str) -> bytes | None:
        if path not in DYNAMIC_FLASH_CUBS:
            return None
        xfp = self.headers.get('X-Forwarded-Proto', '').split(',')[0].strip().lower()
        if xfp in ('http', 'https'):
            proto = xfp
        else:
            proto = 'https' if isinstance(self.connection, ssl.SSLSocket) else 'http'
        host = self.headers.get('Host') or f'127.0.0.1:{self.server.server_port}'
        base_url = f'{proto}://{host}'
        from server.adapters.tcp.sixcube_server import _advertise_host

        tcp_ip = _advertise_host()
        tcp_port = NATIVE_PORT
        if path == '/rez/server.cub':
            xml = (
                '<?xml version="1.0" encoding="utf-8"?>\n'
                '<config><localDatas><localData>\n'
                f'<serverIp>{tcp_ip}</serverIp><port>{tcp_port}</port><loginType>1</loginType>\n'
                f'<localeDefine>vi_VN</localeDefine><redirectUrl>{base_url}/offline.html</redirectUrl>\n'
                f'<homeUrl>{base_url}/offline.html</homeUrl><sourceRootPath></sourceRootPath>\n'
                '<templetLoadType>0</templetLoadType><serverListPath>rez/serverList.cub</serverListPath>\n'
                f'<loginFailUrl>{base_url}/offline.html</loginFailUrl><regionUrl>{base_url}/capi</regionUrl>\n'
                f'<chargeUrl>{base_url}/offline.html</chargeUrl><bulletinUrl>{base_url}/offline.html</bulletinUrl>\n'
                '<multiClient>1</multiClient><isNeedCheckActive>0</isNeedCheckActive><datadiff>8</datadiff>\n'
                '<regionHead>299000</regionHead>\n'
                '</localData></localDatas></config>\n'
            )
            return xml.encode('utf-8')
        xml = (
            '<?xml version="1.0" encoding="utf-8"?>\n'
            '<config><localDatas><localData><region name="Private">'
            f'<server ip="{tcp_ip}" port="{tcp_port}" name="Private-01" sid="299001" isNew="1" isHot="1" isDefault="1" />'
            '</region></localData></localDatas></config>\n'
        )
        return xml.encode('utf-8')

    def _proxy_from_r2(self, cleaned: str, head_only: bool = False) -> bool:
        upstream_url = f'{ASSET_R2_URL}{cleaned}'
        method = 'HEAD' if head_only else 'GET'
        req = urllib.request.Request(
            upstream_url,
            method=method,
            headers={'User-Agent': 'Mozilla/5.0 BB-r2-proxy'},
        )
        try:
            with urllib.request.urlopen(req, timeout=15) as resp:
                if resp.status != 200:
                    return False
                ctype = resp.headers.get('Content-Type') or self.guess_type(cleaned)
                cl = resp.headers.get('Content-Length')
                self.send_response(200)
                if ctype:
                    self.send_header('Content-Type', ctype)
                if cl is not None:
                    self.send_header('Content-Length', cl)
                self.send_header('Cache-Control', 'public, max-age=86400')
                self.send_header('X-Asset-Source', 'r2')
                self.end_headers()
                if not head_only:
                    shutil.copyfileobj(resp, self.wfile)
                return True
        except Exception as exc:
            log.debug('[http] R2 asset miss/error for %s: %s', cleaned, exc)
            return False

    def _proxy_from_fallback(self, cleaned: str, file_path: Path, head_only: bool = False) -> bool:
        upstream_url = f'{ASSET_FALLBACK_URL}{cleaned}'
        req = urllib.request.Request(
            upstream_url,
            headers={'User-Agent': 'Mozilla/5.0 BB-private-mirror'},
        )
        ctx = None
        if upstream_url.startswith('https://'):
            ctx = ssl.create_default_context()
            ctx.check_hostname = False
            ctx.verify_mode = ssl.CERT_NONE
        try:
            with urllib.request.urlopen(req, context=ctx, timeout=5) as resp:
                if resp.status != 200:
                    return False
                data = resp.read(MAX_FALLBACK_BYTES + 1)
                if len(data) > MAX_FALLBACK_BYTES:
                    log.warning('[http] Fallback asset too large for %s', cleaned)
                    return False
                if ASSET_CACHE_FALLBACK:
                    try:
                        _write_atomic(file_path, data)
                    except Exception as exc:
                        log.warning('[http] Failed to cache fallback %s: %s', cleaned, exc)
                log.info(f'[http] Proxy-cached {cleaned} ({len(data)} bytes) from fallback')
                self.send_response(200)
                ctype = resp.headers.get('Content-Type') or self.guess_type(str(file_path))
                self.send_header('Content-Type', ctype)
                self.send_header('Content-Length', str(len(data)))
                self.send_header('X-Asset-Source', 'fallback')
                self.end_headers()
                if not head_only:
                    self.wfile.write(data)
                return True
        except Exception:
            return False

    def _try_remote_asset(self, req_path: str, head_only: bool = False) -> bool:
        resolved = _safe_www_target(WWW, req_path)
        if resolved is None:
            self.send_error(400, 'Invalid path')
            return True
        cleaned, file_path = resolved

        if ASSET_PREFER_R2 and ASSET_R2_URL and _is_r2_asset_path(cleaned):
            if self._proxy_from_r2(cleaned, head_only=head_only):
                return True

        if file_path.exists():
            return False

        if not ASSET_PREFER_R2 and ASSET_R2_URL and _is_r2_asset_path(cleaned):
            if self._proxy_from_r2(cleaned, head_only=head_only):
                return True

        if ASSET_FALLBACK_URL and _is_fallback_asset_path(cleaned):
            if self._proxy_from_fallback(cleaned, file_path, head_only=head_only):
                return True

        if cleaned.lower().endswith('.xml'):
            log.warning(f'[http] Missing XML fallback for {cleaned}')
            empty_xml = (
                b'<?xml version="1.0" encoding="utf-8"?><config><localDatas></localDatas></config>'
            )
            self.send_response(200)
            self.send_header('Content-Type', 'application/xml; charset=utf-8')
            self.send_header('Content-Length', str(len(empty_xml)))
            self.end_headers()
            if not head_only:
                self.wfile.write(empty_xml)
            return True

        return False

    def do_POST(self) -> None:
        path = urlparse(self.path).path
        if path.startswith('/api/admin/'):
            import server.app.admin.admin_buff as admin_buff

            return admin_buff.handle(self)
        if path in ('/api/bots/get', '/api/bots/save'):
            session = STORE.session_from_cookie(self._cookie())
            if not session:
                return self._json(
                    401, dict(success=False, message='Đăng nhập lại để thiết lập trận.')
                )
            from server.domain.bots.bot_setup import AI_TANKS, load_setup, save_setup

            try:
                import server.app.lobby.characters as characters
                from server.adapters.persistence.storage import for_profile

                with for_profile(characters.for_username(session['username'])):
                    setup = (
                        save_setup(self._read_json()) if path.endswith('/save') else load_setup()
                    )
                return self._json(
                    200, dict(success=True, setup=setup, tanks=list(AI_TANKS.values()))
                )
            except ValueError as exc:
                return self._json(400, dict(success=False, message=str(exc)))
        if path == '/api/login':
            payload = self._read_json()
            result = STORE.login(
                str(payload.get('username') or ''), str(payload.get('password') or '')
            )
            if result.get('success'):
                cookie = result.pop('cookie')
                return self._json(200, result, set_cookie=cookie)
            return self._json(200, result, clear_cookie=True)
        if path == '/api/session':
            result = STORE.refresh_from_cookie(self._cookie())
            if result is None:
                return self._json(200, {'success': False}, clear_cookie=True)
            return self._json(200, result)
        if path == '/api/logout':
            STORE.logout_cookie(self._cookie())
            return self._json(200, {'success': True}, clear_cookie=True)
        if path == '/capi':
            return self._json(200, {'ok': True})
        from server.app.lobby.character_info import HTTP_ROUTES as CHARACTER_ROUTES
        from server.app.lobby.guild_protocol import HTTP_ROUTES

        if (
            path.startswith('/capi')
            or path.lower().endswith('.php')
            or path.lstrip('/').lower() in HTTP_ROUTES | CHARACTER_ROUTES
        ):
            from server.app.lobby.capi import handle

            hit = handle(self.path)
            if hit is not None:
                body, ctype = hit
                self.send_response(200)
                self.send_header('Content-Type', ctype)
                self.send_header('Cache-Control', 'no-store')
                self.send_header('Content-Length', str(len(body)))
                self.end_headers()
                self.wfile.write(body)
                return
        self.send_error(404)


class Server(ThreadingHTTPServer):
    def handle_error(self, request, client_address):
        log.exception('[http] Request failed from %s', client_address)


def start_side_servers(html5_local=False, native_port=49119) -> None:
    global NATIVE_PORT
    NATIVE_PORT = native_port
    from server.adapters.tcp.policy import start_policy_servers
    from server.adapters.tcp.sixcube_server import start_sixcube

    if html5_local:
        import server.adapters.http.html5_bridge as html5_bridge
        import server.adapters.tcp.sixcube_server as sixcube_server

        sixcube_server.LISTEN_PORT = native_port
        html5_bridge.TCP_DESTINATION = ('127.0.0.1', native_port)
        start_policy_servers(bind='0.0.0.0')
        start_sixcube(bind='0.0.0.0')
    else:
        start_policy_servers()
        start_sixcube()


def start_https(bind: str, port: int) -> None:
    import ssl

    cert = DATA / 'certs' / 'cert.pem'
    key = DATA / 'certs' / 'key.pem'
    if not cert.exists() or not key.exists():
        log.warning('[https] missing certs, skip')
        return
    httpd = Server((bind, port), Handler)
    ctx = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
    ctx.load_cert_chain(str(cert), str(key))
    httpd.socket = ctx.wrap_socket(httpd.socket, server_side=True)
    log.info(f'[https] https://{bind}:{port}/')
    threading.Thread(target=httpd.serve_forever, daemon=True).start()


def main() -> None:
    parser = argparse.ArgumentParser()
    parser.add_argument(
        '--html5-local',
        action='store_true',
        help='HTML5 loopback only; no Flash policy or HTTPS services',
    )
    parser.add_argument('--native-port', type=int, default=49119)
    parser.add_argument('--port', type=int, default=19083)
    parser.add_argument('--https-port', type=int, default=18443)
    parser.add_argument('--bind', default='0.0.0.0')
    parser.add_argument(
        '--enable-admin-buff',
        action='store_true',
        help='Explicitly enable loopback-only gift-mail admin; never grants on startup',
    )
    parser.add_argument(
        '--admin-key-file',
        type=Path,
        help='Private key file outside www; contents are never printed or logged',
    )
    parser.add_argument(
        '--log-level',
        choices=LEVELS,
        default='WARNING',
        type=str.upper,
        help='WARNING by default; DEBUG also records raw TCP packets',
    )
    parser.add_argument('--www-dir', type=Path, default=None)
    parser.add_argument('--asset-r2-url', default=None)
    parser.add_argument('--asset-prefer-r2', action='store_true', default=None)
    parser.add_argument('--asset-fallback-url', default=None)
    parser.add_argument('--no-cache-fallback', action='store_true')
    args = parser.parse_args()
    if args.admin_key_file and not args.enable_admin_buff:
        parser.error('--admin-key-file requires --enable-admin-buff')
    global WWW, ASSET_R2_URL, ASSET_PREFER_R2, ASSET_FALLBACK_URL, ASSET_CACHE_FALLBACK
    if args.www_dir is not None:
        WWW = args.www_dir.resolve()
    if args.asset_r2_url is not None:
        ASSET_R2_URL = args.asset_r2_url.strip().rstrip('/')
    if args.asset_prefer_r2 is not None:
        ASSET_PREFER_R2 = args.asset_prefer_r2
    if args.asset_fallback_url is not None:
        ASSET_FALLBACK_URL = _normalize_optional_url(args.asset_fallback_url)
    if args.no_cache_fallback:
        ASSET_CACHE_FALLBACK = False
    configure(args.log_level)
    from server.adapters.native.cpp_backend import initialize as initialize_acceleration

    initialize_acceleration()
    DATA.mkdir(parents=True, exist_ok=True)
    WWW.mkdir(parents=True, exist_ok=True)
    initialize()
    import server.app.lobby.characters as characters

    characters.initialize()
    import server.app.lobby.guilds as guilds

    guilds.initialize()
    import server.app.lobby.offline_mail as offline_mail

    offline_mail.initialize()
    import server.adapters.persistence.world_boss_store as world_boss_store

    world_boss_store.initialize()
    if args.enable_admin_buff:
        import server.app.admin.admin_buff as admin_buff

        key_path = admin_buff.enable(args.admin_key_file)
        print('[admin] Local gift-mail admin: http://127.0.0.1:' + str(args.port) + '/admin/buff/')
        print('[admin] Operator key file (open locally, never share): ' + str(key_path))
    start_side_servers(args.html5_local, args.native_port)
    if not args.html5_local:
        start_https(args.bind, args.https_port)

    Server.allow_reuse_address = True
    for attempt in range(5):
        try:
            httpd = Server((args.bind, args.port), Handler)
            break
        except OSError as e:
            log.warning(f'[http] bind attempt {attempt + 1} failed: {e}, retrying...')
            time.sleep(1)
    else:
        log.error(f'[http] ERROR: Could not bind port {args.port}!')
        return

    log.info(f'[http] http://{args.bind}:{args.port}/  www={WWW}')
    if ASSET_R2_URL:
        log.info(f'[http] asset-r2={ASSET_R2_URL} prefer_r2={ASSET_PREFER_R2}')
    if ASSET_FALLBACK_URL:
        log.info(f'[http] asset-fallback={ASSET_FALLBACK_URL} cache={ASSET_CACHE_FALLBACK}')
    try:
        httpd.serve_forever()
    except KeyboardInterrupt:
        log.info('[http] stop')


if __name__ == '__main__':
    main()
