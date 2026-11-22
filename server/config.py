"""Centralized filesystem paths for BangBang Offline."""

from __future__ import annotations

from pathlib import Path

SERVER_DIR = Path(__file__).resolve().parent
ROOT = SERVER_DIR.parent
DATA_DIR = ROOT / 'data'
WWW_DIR = ROOT / 'www'
DATA_CONFIGS_DIR = SERVER_DIR / 'data_configs'
NATIVE_DIR = SERVER_DIR / 'adapters' / 'native'
