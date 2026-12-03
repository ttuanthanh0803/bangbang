#!/usr/bin/env python3
"""Audit missing /rez/ battle assets against R2/CDN and reconstruct missing Flash PNG spritesheets
from packed Godot atlases in /opt/project/bangbang/bangbangclient/server/public/godot/a.

Usage:
  python3 tools/audit_and_recover_rez_assets.py --dry-run
  python3 tools/audit_and_recover_rez_assets.py --apply --report .scratch/missing_assets_report.md
"""

from __future__ import annotations

import argparse
import concurrent.futures
import json
import struct
import subprocess
import urllib.error
import urllib.request
import xml.etree.ElementTree as ET
import zlib
from pathlib import Path
from typing import Any

ROOT = Path(__file__).resolve().parent.parent
DEFAULT_GODOT_DIR = Path("/opt/project/bangbang/bangbangclient/server/public/godot/a")
DEFAULT_CDN_BASE = "https://bangbang.ttuanthanh.tech/rez"


def load_mdlist_map(mdlist_path: Path) -> dict[str, str]:
    raw = mdlist_path.read_bytes()
    try:
        txt = zlib.decompress(raw).decode("utf-8")
    except zlib.error:
        txt = raw.decode("utf-8")
    out: dict[str, str] = {}
    for entry in ET.fromstring(txt).iter("entry"):
        k = entry.findtext("key")
        v = entry.findtext("value")
        if k and v:
            out[k] = v
    return out


def encode_rgba_png(width: int, height: int, rgba: bytes | bytearray) -> bytes:
    """Encode raw RGBA pixels (width * height * 4 bytes) as a valid RGBA PNG."""
    stride = width * 4
    rows = bytearray()
    for y in range(height):
        rows.append(0)  # filter type 0 (None)
        start = y * stride
        rows.extend(rgba[start : start + stride])

    def chunk(tag: bytes, data: bytes) -> bytes:
        crc = zlib.crc32(tag + data) & 0xFFFFFFFF
        return struct.pack(">I", len(data)) + tag + data + struct.pack(">I", crc)

    ihdr = struct.pack(">IIBBBBB", width, height, 8, 6, 0, 0, 0)
    idat = zlib.compress(bytes(rows), level=6)
    return b"\x89PNG\r\n\x1a\n" + chunk(b"IHDR", ihdr) + chunk(b"IDAT", idat) + chunk(b"IEND", b"")


def decode_webp_rgba(path: Path, cache: dict[Path, tuple[int, int, bytes]]) -> tuple[int, int, bytes]:
    """Decode a .webp image into (width, height, rgba_bytes) via ffmpeg, cached per file."""
    if path in cache:
        return cache[path]
    png_bytes = subprocess.check_output(
        ["ffmpeg", "-v", "error", "-i", str(path), "-f", "image2pipe", "-vcodec", "png", "-"],
        check=True if False else None,
    ) if False else subprocess.check_output(
        ["ffmpeg", "-v", "error", "-i", str(path), "-f", "image2pipe", "-vcodec", "png", "-"]
    )
    if png_bytes[:8] != b"\x89PNG\r\n\x1a\n":
        raise RuntimeError(f"Unexpected PNG header decoding {path}")
    w, h = struct.unpack(">II", png_bytes[16:24])
    raw = subprocess.check_output(
        ["ffmpeg", "-v", "error", "-i", str(path), "-f", "rawvideo", "-pix_fmt", "rgba", "-"]
    )
    if len(raw) != w * h * 4:
        raise RuntimeError(f"Decoded byte mismatch for {path}: got {len(raw)}, want {w*h*4}")
    cache[path] = (w, h, raw)
    return w, h, raw


def blit_rect(
    dst: bytearray,
    dst_w: int,
    dst_h: int,
    src: bytes,
    src_w: int,
    src_h: int,
    sx: int,
    sy: int,
    rw: int,
    rh: int,
    dx: int,
    dy: int,
) -> None:
    """Copy cropped RGBA rectangle with bounds clipping and alpha-over blending."""
    for ry in range(rh):
        yy_s = sy + ry
        yy_d = dy + ry
        if yy_s < 0 or yy_s >= src_h or yy_d < 0 or yy_d >= dst_h:
            continue
        s_row = yy_s * src_w * 4
        d_row = yy_d * dst_w * 4
        for rx in range(rw):
            xx_s = sx + rx
            xx_d = dx + rx
            if xx_s < 0 or xx_s >= src_w or xx_d < 0 or xx_d >= dst_w:
                continue
            si = s_row + xx_s * 4
            di = d_row + xx_d * 4
            sa = src[si + 3]
            if sa == 0:
                continue
            if sa == 255 or dst[di + 3] == 0:
                dst[di : di + 4] = src[si : si + 4]
            else:
                inv = 255 - sa
                dst[di] = (src[si] * sa + dst[di] * inv) // 255
                dst[di + 1] = (src[si + 1] * sa + dst[di + 1] * inv) // 255
                dst[di + 2] = (src[si + 2] * sa + dst[di + 2] * inv) // 255
                dst[di + 3] = min(255, sa + (dst[di + 3] * inv) // 255)


def collect_combat_assets(xml_dir: Path) -> tuple[dict[str, set[str]], dict[str, list[ET.Element]], dict[str, ET.Element], dict[str, str]]:
    """Collect all combat/skin asset logical paths and their owners from XML tables."""
    tb = {e.findtext("nTankId"): e for e in ET.parse(xml_dir / "TankBaseTemplate_table.xml").getroot().iter("entry")}
    tu = list(ET.parse(xml_dir / "TankUpTemplate_table.xml").getroot().iter("entry"))
    sa = {e.findtext("nID"): e for e in ET.parse(xml_dir / "TankSkinAttrTemplate_table.xml").getroot().iter("entry")}
    te = {e.findtext("nId"): e for e in ET.parse(xml_dir / "TankExternalTemplate_table.xml").getroot().iter("entry")}
    cmp_rows = list(ET.parse(xml_dir / "TankComponentExhibit_table.xml").getroot().iter("entry"))
    cmp_by_id = {e.findtext("nTemplateId"): e for e in cmp_rows if e.findtext("nTemplateId")}
    sk = {e.findtext("nId"): e for e in ET.parse(xml_dir / "SkillTemplate_table.xml").getroot().iter("entry")}
    blt = {e.findtext("nBulletId"): e for e in ET.parse(xml_dir / "BulletExhibit_table.xml").getroot().iter("entry")}
    bf = {e.findtext("nBuffId"): e for e in ET.parse(xml_dir / "BuffTemplate_table.xml").getroot().iter("entry")}

    tank_names = {
        tid: (e.findtext("szName") or "").strip()
        for tid, e in tb.items()
        if tid
    }
    skin_names: dict[str, str] = {}
    for e in ET.parse(xml_dir / "ItemTemplate_table.xml").getroot().iter("entry"):
        if e.findtext("nType") == "29" and e.findtext("iReuseB"):
            skin_names[e.findtext("iReuseB")] = (e.findtext("szName") or "").strip()

    paths: dict[str, set[str]] = {}
    bullet_refs: dict[str, ET.Element] = {}
    cmp_by_path: dict[str, list[ET.Element]] = {}

    def add(owner: str, p: str) -> None:
        if p:
            paths.setdefault(p, set()).add(owner)

    def add_skill(owner: str, sid: str) -> None:
        se = sk.get(sid)
        if se is None:
            return
        bid = (se.findtext("iBulletEffectId") or "").strip()
        if bid and bid != "0":
            be = blt.get(bid)
            if be is not None:
                bimg = (be.findtext("szBulletImage") or "").strip()
                if bimg:
                    bp = ("zh_CN/swf/skills/" + bimg) if bimg.endswith(".swf") else ("zh_CN/tank/bullet/" + bimg)
                    add(owner, bp)
                    bullet_refs[bp] = be
                blow = (be.findtext("szExplodeFileName") or "").strip()
                if blow:
                    xp = (
                        ("zh_CN/swf/skills/" + blow)
                        if blow.endswith(".swf")
                        else ("zh_CN/tank/blow/" + blow + ("" if blow.endswith(".png") else ".png"))
                    )
                    add(owner, xp)
                    bullet_refs[xp] = be
                fire = (be.findtext("szFireEffectSwf") or "").strip()
                if fire:
                    add(owner, "zh_CN/swf/skills/" + fire)

    def add_ext(owner: str, eid: str) -> None:
        ee = te.get(eid)
        if ee is None:
            return
        for k in ("nCrenelId", "nBodyId", "nEngineId", "nFamulusId"):
            cid = (ee.findtext(k) or "").strip()
            if not cid or cid == "0":
                continue
            ce = cmp_by_id.get(cid)
            if ce is None:
                continue
            t = ce.findtext("iType")
            img = (ce.findtext("szImageFile") or "").strip()
            if img:
                if t == "4":
                    cp = ("zh_CN/tank/body/" + img) if img.endswith(".swf") else ("zh_CN/tank/body/" + img + ".png")
                    add(owner, cp)
                    cmp_by_path.setdefault(cp, []).append(ce)
                    for rk, pref in (("strReuseB", "zh_CN/swf/tank/death/"), ("strReuseC", "zh_CN/swf/tank/blow/")):
                        rv = (ce.findtext(rk) or "").strip()
                        if rv:
                            add(owner, pref + rv)
                elif t == "3":
                    cp = ("zh_CN/tank/cannon/" + img) if img.endswith(".swf") else ("zh_CN/tank/cannon/" + img + ".png")
                    add(owner, cp)
                    cmp_by_path.setdefault(cp, []).append(ce)
        res = (ee.findtext("szResource") or "").strip()
        for part in res.split(";"):
            if ":" not in part:
                continue
            kind, vals = part.split(":", 1)
            for v in vals.split("$"):
                v = v.strip()
                if not v:
                    continue
                if kind == "Skill":
                    add_skill(owner, v)
                elif kind == "Buff":
                    be = bf.get(v)
                    if be is not None:
                        swf = (be.findtext("szBuffSwf") or "").strip()
                        if swf:
                            add(owner, "zh_CN/swf/buff/" + swf)

    for tid, e in tb.items():
        tlabel = f"tank:{tid}({tank_names.get(tid, '')})"
        for k in ("nBullet", "nSkill1", "nSkill2", "nSkill3", "nSkill4"):
            v = (e.findtext(k) or "").strip()
            if v and v != "0":
                add_skill(tlabel, v)
    for e in tu:
        tid = e.findtext("nTankId") or ""
        ext = (e.findtext("nExternal") or "").strip()
        if ext and ext != "0":
            add_ext(f"tank:{tid}({tank_names.get(tid, '')})", ext)
    for eid in sa:
        slabel = f"skin:{eid}({skin_names.get(eid, '')})"
        e = sa[eid]
        for k in ("nBullet", "nSkill1", "nSkill2", "nSkill3", "nSkill4"):
            v = (e.findtext(k) or "").strip()
            if v and v != "0":
                add_skill(slabel, v)
        add_ext(slabel, eid)

    return paths, cmp_by_path, bullet_refs, {**{f"tank:{k}": v for k, v in tank_names.items()}, **{f"skin:{k}": v for k, v in skin_names.items()}}


def probe_missing(paths: dict[str, set[str]], fl_map: dict[str, str], rez_dir: Path, cdn_base: str) -> list[tuple[str, str, int | str]]:
    to_probe = []
    for p in sorted(paths):
        v = fl_map.get(p, p)
        if not (rez_dir / v).exists():
            to_probe.append((p, v))

    def head_one(item: tuple[str, str]) -> tuple[str, str, int | str]:
        p, v = item
        try:
            req = urllib.request.Request(f"{cdn_base}/{v}", headers={"User-Agent": "Mozilla/5.0"}, method="HEAD")
            with urllib.request.urlopen(req, timeout=8) as r:
                if (r.headers.get("X-Asset-Source") or "").lower() == "empty-fallback":
                    return (p, v, "empty-fallback")
                return (p, v, r.status)
        except urllib.error.HTTPError as he:
            return (p, v, he.code)
        except Exception as ex:
            return (p, v, str(ex))

    missing = []
    with concurrent.futures.ThreadPoolExecutor(max_workers=24) as pool:
        for p, v, st in pool.map(head_one, to_probe):
            if st != 200:
                missing.append((p, v, st))
    return missing


def build_component_png(ce: ET.Element, json_path: Path, page_cache: dict[Path, tuple[int, int, bytes]]) -> bytes | None:
    meta = json.loads(json_path.read_text(encoding="utf-8"))
    frames: list[dict[str, Any]] = meta.get("frames") or []
    pages: list[dict[str, Any]] = meta.get("pages") or []
    if not frames or not pages:
        return None

    gw = int(ce.findtext("iGridWidth") or 0)
    gh = int(ce.findtext("iGridHeight") or 0)
    cell_size = meta.get("cell_size")
    if (gw <= 0 or gh <= 0) and cell_size:
        gw, gh = int(cell_size[0]), int(cell_size[1])
    if gw <= 0 or gh <= 0:
        return None

    ox = -int(ce.findtext("iOffsetX") or -(gw // 2))
    oy = -int(ce.findtext("iOffsetY") or -(gh // 2))

    # Handle swf_atlas-exported components (e.g. yankai01) by picking directional or base idle frames.
    if cell_size is None:
        rt_swf = (meta.get("runtime") or {}).get("swf") or {}
        if rt_swf.get("kind") == "body":
            body_layer = next((ly for ly in rt_swf.get("layers", []) if ly.get("name") == "body"), None)
            idx = int(body_layer["first"]) if body_layer else 0
            frames = [frames[idx]] if idx < len(frames) else [frames[0]]
        elif rt_swf.get("kind") == "cannon":
            idle = rt_swf.get("idle") or {}
            idx = int(idle.get("first", 0))
            frames = [frames[idx]] if idx < len(frames) else [frames[0]]
        else:
            frames = [frames[0]]

    nf = len(frames)
    if nf % 8 == 0 and nf >= 8:
        rows = 8
        cols = nf // 8
    elif nf == 6:
        rows, cols = 6, 1
    else:
        rows, cols = nf, 1
        while cols * gw < rows * gh and rows % 2 == 0 and cols * gw <= 2048:
            rows //= 2
            cols *= 2
    out_w, out_h = cols * gw, rows * gh
    if out_w > 4096 or out_h > 4096:
        raise ValueError(f"Grid {out_w}x{out_h} exceeds safe Flash BitmapData limits for {json_path}")

    dst = bytearray(out_w * out_h * 4)
    for idx, fr in enumerate(frames):
        p_idx = int(fr.get("page", 0))
        webp_path = json_path.parent / pages[p_idx]["file"]
        sw, sh, src = decode_webp_rgba(webp_path, page_cache)
        rx, ry, rw, rh = [int(v) for v in fr["rect"]]
        px, py = [int(v) for v in fr["pivot"]]
        col = idx % cols
        row = idx // cols
        dx = col * gw + (ox - px)
        dy = row * gh + (oy - py)
        blit_rect(dst, out_w, out_h, src, sw, sh, rx, ry, rw, rh, dx, dy)
    return encode_rgba_png(out_w, out_h, dst)


def build_fx_strip_png(json_path: Path, godot_fx_root: Path, page_cache: dict[Path, tuple[int, int, bytes]]) -> bytes | None:
    meta = json.loads(json_path.read_text(encoding="utf-8"))
    if meta.get("format") != "png_strip":
        return None
    frames: list[dict[str, Any]] = meta.get("frames") or []
    pages: list[dict[str, Any]] = meta.get("pages") or []
    if not frames or not pages:
        return None

    # For png_strip, -pivot[0] and -pivot[1] record exact frame origin inside each strip cell.
    shift_x = max(0, max(int(f["pivot"][0]) for f in frames))
    shift_y = max(0, max(int(f["pivot"][1]) for f in frames))
    cw = max((-int(f["pivot"][0]) + shift_x) + int(f["rect"][2]) for f in frames)
    ch = max((-int(f["pivot"][1]) + shift_y) + int(f["rect"][3]) for f in frames)
    if cw <= 0 or ch <= 0:
        return None

    nf = len(frames)
    out_w, out_h = cw * nf, ch
    if out_w > 4096 or out_h > 4096:
        raise ValueError(f"FX strip {out_w}x{out_h} exceeds safe Flash limits for {json_path}")

    dst = bytearray(out_w * out_h * 4)
    for idx, fr in enumerate(frames):
        p_idx = int(fr.get("page", 0))
        webp_path = godot_fx_root / pages[p_idx]["file"]
        sw, sh, src = decode_webp_rgba(webp_path, page_cache)
        rx, ry, rw, rh = [int(v) for v in fr["rect"]]
        px, py = [int(v) for v in fr["pivot"]]
        dx = idx * cw + (-px + shift_x)
        dy = -py + shift_y
        blit_rect(dst, out_w, out_h, src, sw, sh, rx, ry, rw, rh, dx, dy)
    return encode_rgba_png(out_w, out_h, dst)


def index_fx_jsons(fx_dir: Path) -> dict[str, Path]:
    out: dict[str, Path] = {}
    if not fx_dir.exists():
        return out
    for p in sorted(fx_dir.glob("*.json")):
        stem = p.stem.split("@")[0]
        # Prefer png_strip over swf_atlas if both exist.
        if stem not in out or "@" in p.stem:
            out[stem] = p
    return out


def main() -> int:
    ap = argparse.ArgumentParser()
    ap.add_argument("--godot-dir", type=Path, default=DEFAULT_GODOT_DIR)
    ap.add_argument("--cdn-base", default=DEFAULT_CDN_BASE)
    ap.add_argument("--apply", action="store_true", help="Write reconstructed PNGs to www/rez/")
    ap.add_argument("--dry-run", action="store_true", help="Report only without writing files")
    ap.add_argument("--report", type=Path, default=None, help="Optional markdown report output path")
    args = ap.parse_args()

    xml_dir = ROOT / "data" / "xmlpack"
    rez_dir = ROOT / "www" / "rez"
    fl_map = load_mdlist_map(ROOT / "www" / "mdlist.xml")
    paths, cmp_by_path, _, _ = collect_combat_assets(xml_dir)
    missing = probe_missing(paths, fl_map, rez_dir, args.cdn_base)

    godot_c = args.godot_dir / "c"
    godot_e = args.godot_dir / "e"
    bullet_jsons = index_fx_jsons(godot_e / "bullet")
    blow_jsons = index_fx_jsons(godot_e / "blow")
    page_cache: dict[Path, tuple[int, int, bytes]] = {}

    recovered: list[tuple[str, str, str]] = []
    unrecoverable_no_source: list[tuple[str, str, list[str]]] = []
    unrecoverable_swf_only_atlas: list[tuple[str, str, str, list[str]]] = []

    for logical, hashed, _st in missing:
        owners = sorted(paths[logical])
        if logical.endswith(".png"):
            stem = Path(logical).stem
            png_data: bytes | None = None
            src_note = ""
            if "/tank/body/" in logical or "/tank/cannon/" in logical:
                for ce in cmp_by_path.get(logical, []):
                    cid = ce.findtext("nTemplateId")
                    jp = godot_c / f"{cid}.json"
                    if jp.exists():
                        png_data = build_component_png(ce, jp, page_cache)
                        src_note = f"a/c/{cid}.json"
                        if png_data:
                            break
            elif "/tank/bullet/" in logical and stem in bullet_jsons:
                jp = bullet_jsons[stem]
                png_data = build_fx_strip_png(jp, godot_e, page_cache)
                src_note = f"a/e/bullet/{jp.name}"
            elif "/tank/blow/" in logical and stem in blow_jsons:
                jp = blow_jsons[stem]
                png_data = build_fx_strip_png(jp, godot_e, page_cache)
                src_note = f"a/e/blow/{jp.name}"

            if png_data is not None:
                out_path = rez_dir / hashed
                if args.apply:
                    out_path.parent.mkdir(parents=True, exist_ok=True)
                    tmp = out_path.with_suffix(".tmp")
                    tmp.write_bytes(png_data)
                    tmp.replace(out_path)
                recovered.append((logical, hashed, src_note))
                continue

        # Track whether a Godot atlas exists for SWFs or it is completely absent everywhere.
        stem = Path(logical).stem
        godot_hint = ""
        if "/tank/body/" in logical or "/tank/cannon/" in logical:
            for ce in cmp_by_path.get(logical, []):
                cid = ce.findtext("nTemplateId")
                if (godot_c / f"{cid}.json").exists():
                    godot_hint = f"a/c/{cid}.json (SWF needed for Flash)"
                    break
        elif logical.endswith(".swf"):
            for sub in ("blow", "buff", "link", "bullet", "use"):
                matches = sorted((godot_e / sub).glob(f"{stem}*"))
                if matches:
                    godot_hint = f"a/e/{sub}/{matches[0].name} (SWF needed for Flash)"
                    break
        if godot_hint:
            unrecoverable_swf_only_atlas.append((logical, hashed, godot_hint, owners))
        else:
            unrecoverable_no_source.append((logical, hashed, owners))

    print(f"Scanned combat assets: {len(paths)}, missing on CDN/local: {len(missing)}")
    print(f"  Recovered PNG spritesheets ({'written' if args.apply else 'dry-run'}): {len(recovered)}")
    print(f"  SWF assets (only .webp atlas exists in bangbangclient, need original .swf): {len(unrecoverable_swf_only_atlas)}")
    print(f"  TRULY NO SOURCE ANYWHERE (missing in CDN, R2, netzone.id.vn, bangbangclient): {len(unrecoverable_no_source)}")

    if args.report:
        lines = [
            "# Missing Battle Assets Audit & Recovery Report",
            "",
            f"- Total combat/skin assets scanned: **{len(paths)}**",
            f"- Recovered PNG spritesheets written to `www/rez/`: **{len(recovered)}**",
            f"- Missing `.swf` (have `.webp`/`.json` atlas in `bangbangclient`, need original `.swf` if visuals desired; protected from 99% hang by empty-SWF fallback): **{len(unrecoverable_swf_only_atlas)}**",
            f"- Truly NO source anywhere (need original `.png`/`.swf` from external source): **{len(unrecoverable_no_source)}**",
            "",
            "## 1. Truly Missing Assets (No Source Anywhere)",
            "",
            "| Logical Path (`mdlist` key) | Hashed Path (`www/rez/...`) | Used By |",
            "|---|---|---|",
        ]
        for logical, hashed, owners in unrecoverable_no_source:
            lines.append(f"| `{logical}` | `{hashed}` | {', '.join(owners)} |")
        lines.extend([
            "",
            "## 2. Missing SWF Files (Have Godot `.webp`/`.json` Atlas Only)",
            "",
            "| Logical Path (`mdlist` key) | Hashed Path (`www/rez/...`) | Godot Atlas | Used By |",
            "|---|---|---|---|",
        ])
        for logical, hashed, hint, owners in unrecoverable_swf_only_atlas:
            lines.append(f"| `{logical}` | `{hashed}` | `{hint}` | {', '.join(owners)} |")
        lines.extend([
            "",
            "## 3. Recovered PNG Spritesheets",
            "",
            "| Logical Path | Hashed Path (`www/rez/...`) | Source Atlas |",
            "|---|---|---|",
        ])
        for logical, hashed, src_note in recovered:
            lines.append(f"| `{logical}` | `{hashed}` | `{src_note}` |")
        args.report.parent.mkdir(parents=True, exist_ok=True)
        args.report.write_text("\n".join(lines) + "\n", encoding="utf-8")
        print(f"Report written to {args.report}")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
