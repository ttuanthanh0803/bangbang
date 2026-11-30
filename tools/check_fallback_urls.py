#!/usr/bin/env python3
"""Check one or more fallback asset base URLs for missing BangBang /rez/ assets.

Reuses XML & mdlist collection from tools/audit_and_recover_rez_assets.py, verifies real
asset magic headers (PNG/SWF/JPG/MP3) instead of trusting HTTP 200 HTML error pages,
and can optionally download found assets into www/rez/.

Examples:
  python3 tools/check_fallback_urls.py
  python3 tools/check_fallback_urls.py --urls https://bangbangunit.unitglobalvn.com/
  python3 tools/check_fallback_urls.py --urls https://example1.com https://example2.com --download
"""

from __future__ import annotations

import argparse
import concurrent.futures
import sys
import urllib.error
import urllib.request
import xml.etree.ElementTree as ET
import zlib

from audit_and_recover_rez_assets import (
    DEFAULT_CDN_BASE,
    ROOT,
    collect_combat_assets,
    load_mdlist_map,
    probe_missing,
)

USER_AGENT = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 Chrome/120.0.0.0 Safari/537.36"


def is_valid_asset_payload(logical_path: str, data: bytes) -> bool:
    """Validate minimal file magic bytes & sizes so HTML error pages and 1x1/empty stubs are rejected."""
    if not data:
        return False
    low = logical_path.lower()
    if low.endswith(".png"):
        return data.startswith(b"\x89PNG\r\n\x1a\n") and len(data) > 100
    if low.endswith(".swf"):
        return data[:3] in (b"FWS", b"CWS", b"ZWS") and len(data) > 256
    if low.endswith((".jpg", ".jpeg")):
        return data.startswith(b"\xff\xd8\xff") and len(data) > 100
    if low.endswith(".mp3"):
        return (data.startswith(b"ID3") or (len(data) >= 2 and data[0] == 0xFF and (data[1] & 0xE0) == 0xE0)) and len(data) > 128
    head = data[:64].lstrip().lower()
    return not (head.startswith(b"<!doctype") or head.startswith(b"<html"))


def normalize_base_url(raw: str) -> str:
    s = raw.strip().rstrip("/")
    if s and "://" not in s:
        s = "https://" + s
    return s


def read_urls_interactive() -> list[str]:
    print("Nhập các URL fallback (cách nhau bằng dấu phẩy, khoảng trắng hoặc xuống dòng; dòng trống để bắt đầu):")
    raw_lines: list[str] = []
    while True:
        try:
            line = input("> ").strip()
        except EOFError:
            break
        if not line:
            if raw_lines:
                break
            continue
        raw_lines.append(line)
    tokens: list[str] = []
    for ln in raw_lines:
        for part in ln.replace(",", " ").split():
            if part.strip():
                tokens.append(normalize_base_url(part))
    return list(dict.fromkeys(tokens))


def make_headers(base_url: str, cookie: str, referer: str) -> dict[str, str]:
    headers = {"User-Agent": USER_AGENT, "Referer": referer or (base_url + "/")}
    if cookie:
        headers["Cookie"] = cookie
    return headers


def fetch_remote_mdlist(base_url: str, headers: dict[str, str], timeout: float) -> dict[str, str]:
    for suffix in ("/mdlist.xml", "/rez/mdlist.xml", "/rez/fileList.xml"):
        url = base_url + suffix
        try:
            req = urllib.request.Request(url, headers=headers, method="GET")
            with urllib.request.urlopen(req, timeout=timeout) as r:
                raw = r.read()
            try:
                txt = zlib.decompress(raw).decode("utf-8")
            except zlib.error:
                txt = raw.decode("utf-8")
            if "<entry>" not in txt:
                continue
            out: dict[str, str] = {}
            for entry in ET.fromstring(txt).iter("entry"):
                k = entry.findtext("key")
                v = entry.findtext("value")
                if k and v:
                    out[k] = v
            if out:
                print(f"  [mdlist] loaded {len(out)} entries from {url}")
                return out
        except Exception:
            continue
    return {}


def probe_base_url(
    base_url: str,
    missing_items: list[tuple[str, str]],
    cookie: str,
    referer: str,
    timeout: float,
    workers: int,
) -> tuple[dict[str, tuple[str, bytes]], dict[str, int]]:
    headers = make_headers(base_url, cookie, referer)
    remote_md = fetch_remote_mdlist(base_url, headers, timeout)

    # Quick pre-check on first item to detect site-wide 403/401/network failure immediately.
    status_counts: dict[str, int] = {}
    found: dict[str, tuple[str, bytes]] = {}

    def candidate_urls(logical: str, hashed: str) -> list[str]:
        rels = [hashed, logical]
        if logical in remote_md:
            rels.insert(0, remote_md[logical])
        urls: list[str] = []
        prefixes = [""] if base_url.endswith("/rez") else ["/rez/", "/"]
        for rel in dict.fromkeys(rels):
            clean = rel.lstrip("/")
            for pref in prefixes:
                u = f"{base_url}{pref}{clean}" if pref.startswith("/") else f"{base_url}/{clean}"
                if u not in urls:
                    urls.append(u)
        return urls

    def check_one(item: tuple[str, str]) -> tuple[str, str | None, bytes | None, str]:
        logical, hashed = item
        last_status = "err"
        for u in candidate_urls(logical, hashed):
            try:
                req = urllib.request.Request(u, headers=headers, method="GET")
                with urllib.request.urlopen(req, timeout=timeout) as r:
                    if (r.headers.get("X-Asset-Source") or "").lower() == "empty-fallback":
                        last_status = "200-empty-fallback"
                        continue
                    data = r.read()
                    if is_valid_asset_payload(logical, data):
                        return (logical, u, data, "200-valid")
                    last_status = "200-stub-or-invalid"
            except urllib.error.HTTPError as he:
                last_status = str(he.code)
                if he.code in (401, 403):
                    return (logical, None, None, last_status)
            except Exception as ex:
                last_status = type(ex).__name__
        return (logical, None, None, last_status)

    if not missing_items:
        return found, status_counts

    # Probe 1 sample first so blocked/auth-gated sites don't get hammered with 200+ requests.
    sample_res = check_one(missing_items[0])
    status_counts[sample_res[3]] = status_counts.get(sample_res[3], 0) + 1
    if sample_res[1] and sample_res[2]:
        found[sample_res[0]] = (sample_res[1], sample_res[2])
    if sample_res[3] in ("401", "403"):
        print(f"  [!] Site trả về HTTP {sample_res[3]} cho {missing_items[0][0]} (cần cookie đăng nhập hoặc chặn truy cập trực tiếp); dừng quét URL này.")
        return found, status_counts

    with concurrent.futures.ThreadPoolExecutor(max_workers=workers) as pool:
        for logical, hit_url, data, st in pool.map(check_one, missing_items[1:]):
            status_counts[st] = status_counts.get(st, 0) + 1
            if hit_url and data:
                found[logical] = (hit_url, data)
    return found, status_counts


def main() -> int:
    ap = argparse.ArgumentParser()
    ap.add_argument("--urls", nargs="*", help="Candidate fallback base URLs")
    ap.add_argument("--cookie", default="", help="Optional Cookie header if the fallback site requires login")
    ap.add_argument("--referer", default="", help="Optional Referer header if required by the fallback site")
    ap.add_argument("--cdn-base", default=DEFAULT_CDN_BASE, help="Current CDN /rez base to diff against")
    ap.add_argument("--download", action="store_true", help="Download valid found assets into www/rez/<hashed>")
    ap.add_argument("--timeout", type=float, default=6.0)
    ap.add_argument("--workers", type=int, default=12)
    args = ap.parse_args()

    urls = [normalize_base_url(u) for u in (args.urls or []) if u.strip()]
    if not urls:
        urls = read_urls_interactive()
    if not urls:
        print("Không có URL nào được nhập.", file=sys.stderr)
        return 2

    rez_dir = ROOT / "www" / "rez"
    xml_dir = ROOT / "data" / "xmlpack"
    fl_map = load_mdlist_map(ROOT / "www" / "mdlist.xml")
    paths, _, _, _ = collect_combat_assets(xml_dir)
    missing = probe_missing(paths, fl_map, rez_dir, args.cdn_base)
    missing_pairs = [(p, h) for p, h, _ in missing]
    hashed_by_logical = {p: h for p, h, _ in missing}

    print(f"Số asset trận đấu còn thiếu (ngoài 55 PNG đã khôi phục): {len(missing_pairs)}")
    if not missing_pairs:
        return 0

    all_found: dict[str, tuple[str, bytes]] = {}
    for base_url in urls:
        remaining = [(p, h) for p, h in missing_pairs if p not in all_found]
        if not remaining:
            break
        print(f"\n==> Checking {base_url} ({len(remaining)} assets)...")
        found, counts = probe_base_url(base_url, remaining, args.cookie, args.referer, args.timeout, args.workers)
        print(f"  Status breakdown: {counts}")
        for logical, (hit_url, data) in sorted(found.items()):
            all_found[logical] = (hit_url, data)
            print(f"  [FOUND] {logical} <- {hit_url} ({len(data)} bytes)")
            if args.download:
                out_path = rez_dir / hashed_by_logical[logical]
                out_path.parent.mkdir(parents=True, exist_ok=True)
                tmp = out_path.with_suffix(".tmp")
                tmp.write_bytes(data)
                tmp.replace(out_path)
                print(f"    saved -> {out_path.relative_to(ROOT)}")

    still = [p for p, _ in missing_pairs if p not in all_found]
    print(f"\nTổng kết: tìm thấy {len(all_found)}/{len(missing_pairs)}, còn thiếu {len(still)}.")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
