"""Centralized filesystem paths and server defaults for BangBang Offline."""

from __future__ import annotations

from dataclasses import dataclass
from pathlib import Path

SERVER_DIR = Path(__file__).resolve().parent
ROOT = SERVER_DIR.parent
DATA_DIR = ROOT / 'data'
WWW_DIR = ROOT / 'www'
DATA_CONFIGS_DIR = SERVER_DIR / 'data_configs'
NATIVE_DIR = SERVER_DIR / 'adapters' / 'native'


@dataclass(frozen=True, slots=True)
class ServerConfig:
    bind: str = '127.0.0.1'
    http_port: int = 19083
    native_port: int = 49119
    https_port: int = 18443
    log_level: str = 'WARNING'
    database: Path = DATA_DIR / 'bangbang.sqlite3'
    state_dir: Path = ROOT / 'runtime' / 'state'
    admin_key: Path = DATA_DIR / 'admin_buff.key'


DEFAULT_CONFIG = ServerConfig()
