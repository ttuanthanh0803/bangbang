#!/usr/bin/env python3
"""Patch PageNumProxy in ShopModuleFactory.swf to support >19 pages via 19-page windowing."""

import struct
import sys
import zlib

sys.path.insert(0, ".scratch")
import export_as


def u30_enc(val: int) -> bytes:
    out = bytearray()
    while True:
        b = val & 0x7F
        val >>= 7
        if val:
            out.append(b | 0x80)
        else:
            out.append(b)
            break
    return bytes(out)


def s24_enc(val: int) -> bytes:
    if val < 0:
        val += 1 << 24
    return bytes((val & 0xFF, (val >> 8) & 0xFF, (val >> 16) & 0xFF))


def find_abc_tag(swf_data: bytes):
    if swf_data[:3] == b"CWS":
        raw = b"FWS" + swf_data[3:8] + zlib.decompress(swf_data[8:])
    elif swf_data[:3] == b"FWS":
        raw = swf_data
    else:
        raise ValueError("Unsupported SWF header")

    nbits = raw[8] >> 3
    rect_bytes = (5 + 4 * nbits + 7) // 8
    pos = 8 + rect_bytes + 4
    while pos < len(raw):
        tag_start = pos
        th = struct.unpack_from("<H", raw, pos)[0]
        tt, tl = th >> 6, th & 0x3F
        pos += 2
        if tl == 0x3F:
            tl = struct.unpack_from("<i", raw, pos)[0]
            pos += 4
        if tt == 82:
            p = pos + 4
            while raw[p] != 0:
                p += 1
            header_len = (p + 1) - pos
            return raw, tag_start, pos + tl, raw[pos : pos + header_len], raw[pos + header_len : pos + tl]
        pos += tl
    raise RuntimeError("DoABC tag not found")


def skip_traits(abc: bytes, pos: int) -> int:
    tc, pos = export_as.read_u30(abc, pos)
    for _ in range(tc):
        _, pos = export_as.read_u30(abc, pos)
        k = abc[pos]
        pos += 1
        tk = k & 0x0F
        if tk in (0, 6):
            _, pos = export_as.read_u30(abc, pos)
            _, pos = export_as.read_u30(abc, pos)
            vi, pos = export_as.read_u30(abc, pos)
            if vi:
                pos += 1
        elif tk in (1, 2, 3):
            _, pos = export_as.read_u30(abc, pos)
            _, pos = export_as.read_u30(abc, pos)
        elif tk == 4:
            _, pos = export_as.read_u30(abc, pos)
            _, pos = export_as.read_u30(abc, pos)
        elif tk == 5:
            _, pos = export_as.read_u30(abc, pos)
            _, pos = export_as.read_u30(abc, pos)
        if k & 0x40:
            mc, pos = export_as.read_u30(abc, pos)
            for __ in range(mc):
                _, pos = export_as.read_u30(abc, pos)
    return pos


def locate_bodies_offset(abc: bytes) -> int:
    pos = 4  # minor, major
    # ints
    n, pos = export_as.read_u30(abc, pos)
    for _ in range(max(0, n - 1)):
        _, pos = export_as.read_s32(abc, pos)
    # uints
    n, pos = export_as.read_u30(abc, pos)
    for _ in range(max(0, n - 1)):
        _, pos = export_as.read_u30(abc, pos)
    # doubles
    n, pos = export_as.read_u30(abc, pos)
    pos += max(0, n - 1) * 8
    # strings
    n, pos = export_as.read_u30(abc, pos)
    for _ in range(max(0, n - 1)):
        sl, pos = export_as.read_u30(abc, pos)
        pos += sl
    # namespaces
    n, pos = export_as.read_u30(abc, pos)
    for _ in range(max(0, n - 1)):
        pos += 1
        _, pos = export_as.read_u30(abc, pos)
    # ns_sets
    n, pos = export_as.read_u30(abc, pos)
    for _ in range(max(0, n - 1)):
        cnt, pos = export_as.read_u30(abc, pos)
        for __ in range(cnt):
            _, pos = export_as.read_u30(abc, pos)
    # multinames
    n, pos = export_as.read_u30(abc, pos)
    for _ in range(max(0, n - 1)):
        kind = abc[pos]
        pos += 1
        if kind in (0x07, 0x0D):
            _, pos = export_as.read_u30(abc, pos)
            _, pos = export_as.read_u30(abc, pos)
        elif kind in (0x0F, 0x10):
            _, pos = export_as.read_u30(abc, pos)
        elif kind in (0x11, 0x12):
            pass
        elif kind in (0x09, 0x0E):
            _, pos = export_as.read_u30(abc, pos)
            _, pos = export_as.read_u30(abc, pos)
        elif kind in (0x1B, 0x1C):
            _, pos = export_as.read_u30(abc, pos)
        elif kind == 0x1D:
            _, pos = export_as.read_u30(abc, pos)
            pc, pos = export_as.read_u30(abc, pos)
            for __ in range(pc):
                _, pos = export_as.read_u30(abc, pos)
    # methods
    mc, pos = export_as.read_u30(abc, pos)
    for _ in range(mc):
        pc, pos = export_as.read_u30(abc, pos)
        _, pos = export_as.read_u30(abc, pos)
        for __ in range(pc):
            _, pos = export_as.read_u30(abc, pos)
        _, pos = export_as.read_u30(abc, pos)
        fl = abc[pos]
        pos += 1
        if fl & 0x08:
            oc, pos = export_as.read_u30(abc, pos)
            for __ in range(oc):
                _, pos = export_as.read_u30(abc, pos)
                pos += 1
        if fl & 0x80:
            for __ in range(pc):
                _, pos = export_as.read_u30(abc, pos)
    # metadata
    mdc, pos = export_as.read_u30(abc, pos)
    for _ in range(mdc):
        _, pos = export_as.read_u30(abc, pos)
        vc, pos = export_as.read_u30(abc, pos)
        for __ in range(vc * 2):
            _, pos = export_as.read_u30(abc, pos)
    # classes
    cc, pos = export_as.read_u30(abc, pos)
    for _ in range(cc):
        _, pos = export_as.read_u30(abc, pos)
        _, pos = export_as.read_u30(abc, pos)
        fl = abc[pos]
        pos += 1
        if fl & 0x08:
            _, pos = export_as.read_u30(abc, pos)
        ic, pos = export_as.read_u30(abc, pos)
        for __ in range(ic):
            _, pos = export_as.read_u30(abc, pos)
        _, pos = export_as.read_u30(abc, pos)
        pos = skip_traits(abc, pos)
    for _ in range(cc):
        _, pos = export_as.read_u30(abc, pos)
        pos = skip_traits(abc, pos)
    # scripts
    sc, pos = export_as.read_u30(abc, pos)
    for _ in range(sc):
        _, pos = export_as.read_u30(abc, pos)
        pos = skip_traits(abc, pos)
    return pos


def find_mn_map(mns):
    """Map simple name -> list of multiname indices."""
    res = {}
    for i, (_, name) in enumerate(mns):
        res.setdefault(name, []).append(i)
    return res


def extract_mn_indices(code: bytes, ints, uints, doubles, strings, mns):
    """Return {name: mn_idx} for every multiname referenced in code."""
    found = {}
    i = 0
    n = len(code)
    while i < n:
        op = code[i]
        i += 1
        _, enc = export_as.OP_INFO.get(op, ("", ""))
        if enc == "u30":
            idx, i = export_as.read_u30(code, i)
            if op not in (0x08, 0x25, 0x2C, 0x2D, 0x2E, 0x2F, 0x31, 0x40, 0x41, 0x42, 0x49, 0x53, 0x55, 0x56, 0x58, 0x5A, 0x62, 0x63, 0x6C, 0x6D, 0x6E, 0x6F, 0xF0):
                if idx < len(mns):
                    found[mns[idx][1]] = idx
        elif enc == "u30_u30":
            idx1, i = export_as.read_u30(code, i)
            idx2, i = export_as.read_u30(code, i)
            if op in (0x45, 0x46, 0x4A, 0x4C, 0x4E, 0x4F) and idx1 < len(mns):
                found[mns[idx1][1]] = idx1
        elif enc == "s24":
            i += 3
        elif enc == "byte":
            i += 1
        elif enc == "switch":
            i += 3
            cnt, i = export_as.read_u30(code, i)
            i += (cnt + 1) * 3
    return found


def build_patched_bodies(bodies, ints, uints, doubles, strings, mns):
    # Collect exact multiname indices from existing PageNumProxy bodies
    mn = {}
    for mi in (863, 867, 869, 870, 872, 874, 879):
        mn.update(extract_mn_indices(bodies[mi], ints, uints, doubles, strings, mns))

    PAGE_SIZE = 19

    # 1) onStateChange (mi=867):
    # setPageButton(m_selectedIndex % 19, m_selectColor)
    c867 = (
        b"\xD0\x30"  # getlocal_0; pushscope
        b"\xD0\xD0"  # getlocal_0; getlocal_0
        b"\x66" + u30_enc(mn["m_selectedIndex"]) +
        b"\x24" + bytes([PAGE_SIZE]) +  # pushbyte 19
        b"\xA4"  # modulo
        b"\xD0"
        b"\x66" + u30_enc(mn["m_selectColor"]) +
        b"\x4F" + u30_enc(mn["setPageButton"]) + u30_enc(2) +
        b"\x47"  # returnvoid
    )

    # 2) onLastClick (mi=869):
    # Original code ends with: refreshPageNum(); selectPageHandle(); starTime(); returnvoid
    # Replace tail so it calls refreshPageNum(); setListCenter(); selectPageHandle(); starTime(); returnvoid
    orig869 = bodies[869]
    tail_old = (
        b"\xD0\x4F" + u30_enc(mn["refreshPageNum"]) + u30_enc(0) +
        b"\xD0\x4F" + u30_enc(mn["selectPageHandle"]) + u30_enc(0) +
        b"\xD0\x4F" + u30_enc(mn["starTime"]) + u30_enc(0) +
        b"\x47"
    )
    assert orig869.endswith(tail_old), "Unexpected tail in onLastClick"
    tail_new_869 = (
        b"\xD0\x4F" + u30_enc(mn["refreshPageNum"]) + u30_enc(0) +
        b"\xD0\x4F" + u30_enc(mn["setListCenter"]) + u30_enc(0) +
        b"\xD0\x4F" + u30_enc(mn["selectPageHandle"]) + u30_enc(0) +
        b"\xD0\x4F" + u30_enc(mn["starTime"]) + u30_enc(0) +
        b"\x47"
    )
    c869 = orig869[: -len(tail_old)] + tail_new_869

    # 3) nextHandle (mi=870):
    orig870 = bodies[870]
    tail_old_870 = (
        b"\xD0\x4F" + u30_enc(mn["refreshPageNum"]) + u30_enc(0) +
        b"\xD0\x4F" + u30_enc(mn["selectPageHandle"]) + u30_enc(0) +
        b"\x47"
    )
    assert orig870.endswith(tail_old_870), "Unexpected tail in nextHandle"
    tail_new_870 = (
        b"\xD0\x4F" + u30_enc(mn["refreshPageNum"]) + u30_enc(0) +
        b"\xD0\x4F" + u30_enc(mn["setListCenter"]) + u30_enc(0) +
        b"\xD0\x4F" + u30_enc(mn["selectPageHandle"]) + u30_enc(0) +
        b"\x47"
    )
    c870 = orig870[: -len(tail_old_870)] + tail_new_870

    # 4) onIndexClick (mi=872):
    # slot = m_arrPageLbl.indexOf(e.currentTarget) -> local 2
    # pageStart = m_selectedIndex - (m_selectedIndex % 19) -> local 3
    # newPage = pageStart + slot -> local 4
    # if (newPage == m_selectedIndex) return;
    # setPageButton(m_selectedIndex % 19, m_defColor);
    # m_selectedIndex = newPage;
    # setPageButton(slot, m_selectColor);
    # selectPageHandle(); starTime();
    c872_pre = (
        b"\xD0\x30"  # getlocal_0; pushscope
        b"\xD1\x4F" + u30_enc(mn["stopPropagation"]) + u30_enc(0) +
        b"\x60" + u30_enc(mn["SoundTool"]) +
        b"\x60" + u30_enc(mn["ResourcePath"]) +
        b"\x66" + u30_enc(mn["MP3_BUTTON_CLICK_CLASS"]) +
        b"\x4F" + u30_enc(mn["playEmbedSound"]) + u30_enc(1) +
        b"\xD0\x66" + u30_enc(mn["m_arrPageLbl"]) +
        b"\xD1\x66" + u30_enc(mn["currentTarget"]) +
        b"\x46" + u30_enc(mn["indexOf"]) + u30_enc(1) +
        b"\x73\xD6"  # convert_i; setlocal_2 (slot)
        # local 3 = pageStart = m_selectedIndex - (m_selectedIndex % 19)
        b"\xD0\x66" + u30_enc(mn["m_selectedIndex"]) +
        b"\xD0\x66" + u30_enc(mn["m_selectedIndex"]) +
        b"\x24" + bytes([PAGE_SIZE]) + b"\xA4" +
        b"\xA1\x74\xD7"  # subtract; convert_u; setlocal_3
        # local 4 = newPage = pageStart + slot
        b"\xD3\xD2\xA0\x74\x63\x04"  # getlocal_3; getlocal_2; add; convert_u; setlocal 4
        # if (newPage == m_selectedIndex) return
        b"\x62\x04"  # getlocal 4
        b"\xD0\x66" + u30_enc(mn["m_selectedIndex"]) +
        b"\x14" + s24_enc(1) +  # ifne +1 (skip returnvoid)
        b"\x47" +  # returnvoid
        # setPageButton(m_selectedIndex % 19, m_defColor)
        b"\xD0"
        b"\xD0\x66" + u30_enc(mn["m_selectedIndex"]) +
        b"\x24" + bytes([PAGE_SIZE]) + b"\xA4" +
        b"\xD0\x66" + u30_enc(mn["m_defColor"]) +
        b"\x4F" + u30_enc(mn["setPageButton"]) + u30_enc(2) +
        # m_selectedIndex = newPage
        b"\xD0\x62\x04\x68" + u30_enc(mn["m_selectedIndex"]) +
        # setPageButton(slot, m_selectColor)
        b"\xD0\xD2\xD0\x66" + u30_enc(mn["m_selectColor"]) +
        b"\x4F" + u30_enc(mn["setPageButton"]) + u30_enc(2) +
        b"\xD0\x4F" + u30_enc(mn["selectPageHandle"]) + u30_enc(0) +
        b"\xD0\x4F" + u30_enc(mn["starTime"]) + u30_enc(0) +
        b"\x47"
    )

    # 5) setListCenter (mi=879):
    # w = 28 (local 1), pad = 30 (local 2)
    # pageStart = m_selectedIndex - (m_selectedIndex % 19) (local 3)
    # count = m_bulletinCount - pageStart (local 4)
    # if (count > 19) count = 19
    # m_frmPageNum.cvsBtnList.width = count * w + pad * 2
    # m_frmPageNum.cvsBtnList.x = int((m_frmPageNum.width - m_frmPageNum.cvsBtnList.width) * 0.5)
    assign_count_19 = b"\x24" + bytes([PAGE_SIZE]) + b"\x74\x63\x04"  # pushbyte 19; convert_u; setlocal 4
    c879 = (
        b"\xD0\x30"
        b"\x24\x1C\x74\xD5"  # pushbyte 28; convert_u; setlocal_1
        b"\x24\x1E\x74\xD6"  # pushbyte 30; convert_u; setlocal_2
        b"\xD0\x66" + u30_enc(mn["m_selectedIndex"]) +
        b"\xD0\x66" + u30_enc(mn["m_selectedIndex"]) +
        b"\x24" + bytes([PAGE_SIZE]) + b"\xA4" +
        b"\xA1\x74\xD7"  # subtract; convert_u; setlocal_3 (pageStart)
        b"\xD0\x66" + u30_enc(mn["m_bulletinCount"]) +
        b"\xD3\xA1\x74\x63\x04"  # getlocal_3; subtract; convert_u; setlocal 4 (count)
        b"\x62\x04\x24" + bytes([PAGE_SIZE]) +
        b"\x0E" + s24_enc(len(assign_count_19)) +  # ifngt -> skip
        assign_count_19 +
        b"\xD0\x66" + u30_enc(mn["m_frmPageNum"]) +
        b"\x66" + u30_enc(mn["cvsBtnList"]) +
        b"\x62\x04\xD1\xA2"  # count * w
        b"\xD2\x24\x02\xA2"  # pad * 2
        b"\xA0"  # add
        b"\x61" + u30_enc(mn["width"]) +
        b"\xD0\x66" + u30_enc(mn["m_frmPageNum"]) +
        b"\x66" + u30_enc(mn["cvsBtnList"]) +
        b"\x5D" + u30_enc(mn["int"]) +
        b"\xD0\x66" + u30_enc(mn["m_frmPageNum"]) +
        b"\x66" + u30_enc(mn["width"]) +
        b"\xD0\x66" + u30_enc(mn["m_frmPageNum"]) +
        b"\x66" + u30_enc(mn["cvsBtnList"]) +
        b"\x66" + u30_enc(mn["width"]) +
        b"\xA1"  # subtract
        b"\x2F" + u30_enc(doubles.index(0.5)) +
        b"\xA2"  # multiply
        b"\x46" + u30_enc(mn["int"]) + u30_enc(1) +
        b"\x61" + u30_enc(mn["x"]) +
        b"\x47"
    )

    # 6) refreshPageNum (mi=874):
    # Keep header + hide loops (0..141 in original) intact, then compute pageStart (local 8), visibleCount (local 9),
    # and loop i (local 5) from 0 to visibleCount - 1.
    orig874 = bodies[874]
    # Find offset of loop start: pushbyte 0; convert_u; setlocal 5; jump ->282 (at offset 141 in original)
    # Let's check exact prefix up to 0141:
    prefix874 = orig874[:141]
    # Verify prefix874 ends with kill 6 (0x08 0x06)
    assert prefix874[-2:] == b"\x08\x06", f"Unexpected prefix end: {prefix874[-4:].hex()}"

    err_str_idx = strings.index("页数超标!@页数：")
    set_vis_19 = b"\x24" + bytes([PAGE_SIZE]) + b"\x74\x63\x09"

    # Build loop body first to know exact jump offsets
    # Inside loop (local 5 = i, local 8 = pageStart, local 9 = visibleCount):
    # lbl = m_arrPageLbl[i]; img = m_arrPageImage[i];
    # if (lbl == null || img == null) { CSystem.error(...); } else {
    #   lbl.text = (1 + pageStart + i).toString();
    #   lbl.visible = true; img.visible = true;
    #   if (pageStart + i == m_selectedIndex) setPageButton(i, m_selectColor);
    #   else setPageButton(i, m_defColor);
    # }
    # i++
    # We need exact multiname for <MultinameL> used in m_arrPageLbl[i]
    # In orig874 at 0157: getproperty <u30>
    assert orig874[157] == 0x66, f"Expected getproperty at 157, got {hex(orig874[157])}"
    idx_multiname_l = export_as.read_u30(orig874, 158)[0]

    part_fetch = (
        b"\x09"  # label
        b"\xD0\x66" + u30_enc(mn["m_arrPageLbl"]) +
        b"\x62\x05\x66" + u30_enc(idx_multiname_l) +
        b"\x80" + u30_enc(mn["Label"]) + b"\xD5"  # coerce Label; setlocal_1
        b"\xD0\x66" + u30_enc(mn["m_arrPageImage"]) +
        b"\x62\x05\x66" + u30_enc(idx_multiname_l) +
        b"\x80" + u30_enc(mn["CImageCheckLocal"]) + b"\xD6"  # coerce CImageCheckLocal; setlocal_2
    )

    part_err = (
        b"\x60" + u30_enc(mn["CSystem"]) +
        b"\x2C" + u30_enc(err_str_idx) +
        b"\xD0\x66" + u30_enc(mn["m_bulletinCount"]) +
        b"\x46" + u30_enc(mn["toString"]) + u30_enc(0) +
        b"\xA0" +
        b"\x60" + u30_enc(mn["CLASS_NAME"]) +
        b"\x4F" + u30_enc(mn["error"]) + u30_enc(2)
    )

    part_else_color = (
        b"\xD0\x62\x05\xD0\x66" + u30_enc(mn["m_defColor"]) +
        b"\x4F" + u30_enc(mn["setPageButton"]) + u30_enc(2)
    )
    part_then_color = (
        b"\xD0\x62\x05\xD0\x66" + u30_enc(mn["m_selectColor"]) +
        b"\x4F" + u30_enc(mn["setPageButton"]) + u30_enc(2) +
        b"\x10" + s24_enc(len(part_else_color))
    )
    part_set = (
        b"\xD1"
        b"\x24\x01\x62\x08\xA0\x62\x05\xA0"  # 1 + pageStart + i
        b"\x46" + u30_enc(mn["toString"]) + u30_enc(0) +
        b"\x61" + u30_enc(mn["text"]) +
        b"\xD1\x26\x61" + u30_enc(mn["visible"]) +
        b"\xD2\x26\x61" + u30_enc(mn["visible"]) +
        b"\xD0\x66" + u30_enc(mn["m_selectedIndex"]) +
        b"\x62\x08\x62\x05\xA0"  # pageStart + i
        b"\x14" + s24_enc(len(part_then_color)) +
        part_then_color +
        part_else_color
    )

    part_err_with_jump = part_err + b"\x10" + s24_enc(len(part_set))

    # null check: if (lbl == null || img == null)
    # D1 20 AB 2A 11 <off1> 29 D2 20 AB
    # off1 jumps past (pop; getlocal_2; pushnull; equals) to iffalse
    part_check2 = b"\x29\xD2\x20\xAB"  # pop; getlocal_2; pushnull; equals
    part_null_check = (
        b"\xD1\x20\xAB\x2A\x11" + s24_enc(len(part_check2)) +
        part_check2 +
        b"\x12" + s24_enc(len(part_err_with_jump)) +
        part_err_with_jump +
        part_set
    )

    part_inc = b"\x62\x05\x91\x74\x63\x05"  # getlocal 5; increment; convert_u; setlocal 5
    loop_body = part_fetch + part_null_check + part_inc

    part_cond = b"\x62\x05\x62\x09\x15" + s24_enc(-(len(loop_body) + 8))  # getlocal 5; getlocal 9; iflt -> loop_body

    setup_874 = (
        b"\xD0\x66" + u30_enc(mn["m_selectedIndex"]) +
        b"\xD0\x66" + u30_enc(mn["m_selectedIndex"]) +
        b"\x24" + bytes([PAGE_SIZE]) + b"\xA4\xA1\x74\x63\x08"  # local 8 = pageStart
        b"\xD0\x66" + u30_enc(mn["m_bulletinCount"]) +
        b"\x62\x08\xA1\x74\x63\x09"  # local 9 = m_bulletinCount - pageStart
        b"\x62\x09\x24" + bytes([PAGE_SIZE]) +
        b"\x0E" + s24_enc(len(set_vis_19)) +
        set_vis_19 +
        b"\x24\x00\x74\x63\x05"  # i = 0
        b"\x10" + s24_enc(len(loop_body))
    )

    c874 = prefix874 + setup_874 + loop_body + part_cond + b"\x47"

    return {
        867: (6, 4, c867),
        869: (6, 4, c869),
        870: (6, 4, c870),
        872: (6, 5, c872_pre),
        874: (8, 10, c874),
        879: (8, 5, c879),
    }


def rebuild_abc(abc: bytes, patches: dict) -> bytes:
    bodies_off = locate_bodies_offset(abc)
    bc, pos = export_as.read_u30(abc, bodies_off)
    out = bytearray(abc[:bodies_off])
    out += u30_enc(bc)

    for _ in range(bc):
        mi, pos = export_as.read_u30(abc, pos)
        max_stack, pos = export_as.read_u30(abc, pos)
        local_count, pos = export_as.read_u30(abc, pos)
        init_scope, pos = export_as.read_u30(abc, pos)
        max_scope, pos = export_as.read_u30(abc, pos)
        cl, pos = export_as.read_u30(abc, pos)
        code = abc[pos : pos + cl]
        pos += cl
        ex_start = pos
        ec, pos = export_as.read_u30(abc, pos)
        for __ in range(ec * 5):
            _, pos = export_as.read_u30(abc, pos)
        pos = skip_traits(abc, pos)
        rest = abc[ex_start:pos]

        if mi in patches:
            new_stack, new_locals, new_code = patches[mi]
            max_stack = max(max_stack, new_stack)
            local_count = max(local_count, new_locals)
            code = new_code

        out += u30_enc(mi)
        out += u30_enc(max_stack)
        out += u30_enc(local_count)
        out += u30_enc(init_scope)
        out += u30_enc(max_scope)
        out += u30_enc(len(code))
        out += code
        out += rest

    out += abc[pos:]
    return bytes(out)


def make_tag(tag_type: int, payload: bytes) -> bytes:
    if len(payload) < 0x3F:
        return struct.pack("<H", (tag_type << 6) | len(payload)) + payload
    return struct.pack("<Hi", (tag_type << 6) | 0x3F, len(payload)) + payload


def encrypt_swf(dec: bytes, n: int = 32) -> bytes:
    # Reverse of DecryptTool.decryptBytes:
    # dec = tail_n + middle + head_n
    # enc = 20 1e 20 00 + [n] + head_n + middle + tail_n? Wait:
    # DecryptTool reads:
    #   n = readByte()
    #   readBytes(buf, len-n-5, n)  -> writes enc[5:5+n] into buf[len-n-5 : len-5] (the END of buf!)
    #   position = 5 + n; readBytes(buf, n, len - 2*n - 5) -> writes middle into buf[n : len-n-5]
    #   position = len - n; readBytes(buf, 0, n) -> writes enc[len-n:] into buf[0:n] (the START of buf!)
    # So:
    #   enc[5 : 5+n] = dec[-n:]
    #   enc[5+n : len-n] = dec[n : -n]
    #   enc[-n:] = dec[:n]
    return b"\x20\x1E\x20\x00" + bytes([n]) + dec[-n:] + dec[n:-n] + dec[:n]


def main():
    with open(".scratch/swf_decrypted/ShopModuleFactory.swf", "rb") as f:
        orig_swf = f.read()

    raw_fws, tag_start, tag_end, tag_hdr, abc_data = find_abc_tag(orig_swf)
    ints, uints, doubles, strings, mns, methods_meta, classes, bodies = export_as.parse_abc(abc_data)

    patches = build_patched_bodies(bodies, ints, uints, doubles, strings, mns)
    new_abc = rebuild_abc(abc_data, patches)
    new_tag = make_tag(82, tag_hdr + new_abc)

    new_fws = raw_fws[:tag_start] + new_tag + raw_fws[tag_end:]
    new_fws = new_fws[:4] + struct.pack("<I", len(new_fws)) + new_fws[8:]
    new_cws = b"CWS" + new_fws[3:8] + zlib.compress(new_fws[8:], 9)

    with open(".scratch/swf_decrypted/ShopModuleFactory_patched.swf", "wb") as f:
        f.write(new_cws)

    enc_swf = encrypt_swf(new_cws, 32)
    # Verify round-trip decrypt
    n = enc_swf[4]
    roundtrip = enc_swf[len(enc_swf) - n :] + enc_swf[5 + n : len(enc_swf) - n] + enc_swf[5 : 5 + n]
    assert roundtrip == new_cws, "Encrypt/decrypt roundtrip failed!"

    with open("www/rez/zh_CN/module/ShopModuleFactory.swf", "wb") as f:
        f.write(enc_swf)

    print("Patched and wrote www/rez/zh_CN/module/ShopModuleFactory.swf successfully!")
    print(f"Old CWS len: {len(orig_swf)}, New CWS len: {len(new_cws)}")


if __name__ == "__main__":
    main()
