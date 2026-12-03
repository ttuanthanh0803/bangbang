#!/usr/bin/env python3
"""Export ActionScript 3 class/method stubs & readable opcode traces from SWF/DAT DoABC tags."""

import glob
import os
import struct
import zlib

# ABC opcode operand encodings
# 0: no operands
# u30: 1 u30
# u30_u30: 2 u30s
# s24: 1 s24 (jump offset)
# byte: 1 u8
# switch: s24 + u30 count + (count+1)*s24
# debug: special
# debugfile/debugline: u30
OP_INFO = {
    0x01: ('bkpt', ''),
    0x02: ('nop', ''),
    0x03: ('throw', ''),
    0x04: ('getsuper', 'u30'),
    0x05: ('setsuper', 'u30'),
    0x06: ('dxns', 'u30'),
    0x07: ('dxnslate', ''),
    0x08: ('kill', 'u30'),
    0x09: ('label', ''),
    0x0C: ('ifnlt', 's24'),
    0x0D: ('ifnle', 's24'),
    0x0E: ('ifngt', 's24'),
    0x0F: ('ifnge', 's24'),
    0x10: ('jump', 's24'),
    0x11: ('iftrue', 's24'),
    0x12: ('iffalse', 's24'),
    0x13: ('ifeq', 's24'),
    0x14: ('ifne', 's24'),
    0x15: ('iflt', 's24'),
    0x16: ('ifle', 's24'),
    0x17: ('ifgt', 's24'),
    0x18: ('ifge', 's24'),
    0x19: ('ifstricteq', 's24'),
    0x1A: ('ifstrictne', 's24'),
    0x1B: ('lookupswitch', 'switch'),
    0x1C: ('pushwith', ''),
    0x1D: ('popscope', ''),
    0x1E: ('nextname', ''),
    0x1F: ('hasnext', ''),
    0x20: ('pushnull', ''),
    0x21: ('pushundefined', ''),
    0x23: ('nextvalue', ''),
    0x24: ('pushbyte', 'byte'),
    0x25: ('pushshort', 'u30'),
    0x26: ('pushtrue', ''),
    0x27: ('pushfalse', ''),
    0x28: ('pushnan', ''),
    0x29: ('pop', ''),
    0x2A: ('dup', ''),
    0x2B: ('swap', ''),
    0x2C: ('pushstring', 'u30'),
    0x2D: ('pushint', 'u30'),
    0x2E: ('pushuint', 'u30'),
    0x2F: ('pushdouble', 'u30'),
    0x30: ('pushscope', ''),
    0x31: ('pushnamespace', 'u30'),
    0x32: ('hasnext2', 'u30_u30'),
    0x40: ('newfunction', 'u30'),
    0x41: ('call', 'u30'),
    0x42: ('construct', 'u30'),
    0x43: ('callmethod', 'u30_u30'),
    0x44: ('callstatic', 'u30_u30'),
    0x45: ('callsuper', 'u30_u30'),
    0x46: ('callproperty', 'u30_u30'),
    0x47: ('returnvoid', ''),
    0x48: ('returnvalue', ''),
    0x49: ('constructsuper', 'u30'),
    0x4A: ('constructprop', 'u30_u30'),
    0x4C: ('callproplex', 'u30_u30'),
    0x4E: ('callsupervoid', 'u30_u30'),
    0x4F: ('callpropvoid', 'u30_u30'),
    0x53: ('applytype', 'u30'),
    0x55: ('newobject', 'u30'),
    0x56: ('newarray', 'u30'),
    0x57: ('newactivation', ''),
    0x58: ('newclass', 'u30'),
    0x59: ('getdescendants', 'u30'),
    0x5A: ('newcatch', 'u30'),
    0x5D: ('findpropstrict', 'u30'),
    0x5E: ('findproperty', 'u30'),
    0x5F: ('finddef', 'u30'),
    0x60: ('getlex', 'u30'),
    0x61: ('setproperty', 'u30'),
    0x62: ('getlocal', 'u30'),
    0x63: ('setlocal', 'u30'),
    0x64: ('getglobalscope', ''),
    0x65: ('getscopeobject', 'byte'),
    0x66: ('getproperty', 'u30'),
    0x68: ('initproperty', 'u30'),
    0x6A: ('deleteproperty', 'u30'),
    0x6C: ('getslot', 'u30'),
    0x6D: ('setslot', 'u30'),
    0x6E: ('getglobalslot', 'u30'),
    0x6F: ('setglobalslot', 'u30'),
    0x70: ('convert_s', ''),
    0x71: ('esc_xelem', ''),
    0x72: ('esc_xattr', ''),
    0x73: ('convert_i', ''),
    0x74: ('convert_u', ''),
    0x75: ('convert_d', ''),
    0x76: ('convert_b', ''),
    0x77: ('convert_o', ''),
    0x78: ('checkfilter', ''),
    0x80: ('coerce', 'u30'),
    0x82: ('coerce_a', ''),
    0x85: ('coerce_s', ''),
    0x86: ('astype', 'u30'),
    0x87: ('astypelate', ''),
    0x90: ('negate', ''),
    0x91: ('increment', ''),
    0x92: ('inclocal', 'u30'),
    0x93: ('decrement', ''),
    0x94: ('declocal', 'u30'),
    0x95: ('typeof', ''),
    0x96: ('not', ''),
    0x97: ('bitnot', ''),
    0xA0: ('add', ''),
    0xA1: ('subtract', ''),
    0xA2: ('multiply', ''),
    0xA3: ('divide', ''),
    0xA4: ('modulo', ''),
    0xA5: ('lshift', ''),
    0xA6: ('rshift', ''),
    0xA7: ('urshift', ''),
    0xA8: ('bitand', ''),
    0xA9: ('bitor', ''),
    0xAA: ('bitxor', ''),
    0xAB: ('equals', ''),
    0xAC: ('strictequals', ''),
    0xAD: ('lessthan', ''),
    0xAE: ('lessequals', ''),
    0xAF: ('greaterthan', ''),
    0xB0: ('greaterequals', ''),
    0xB1: ('instanceof', ''),
    0xB2: ('istype', 'u30'),
    0xB3: ('istypelate', ''),
    0xB4: ('in', ''),
    0xC0: ('increment_i', ''),
    0xC1: ('decrement_i', ''),
    0xC2: ('inclocal_i', 'u30'),
    0xC3: ('declocal_i', 'u30'),
    0xC4: ('negate_i', ''),
    0xC5: ('add_i', ''),
    0xC6: ('subtract_i', ''),
    0xC7: ('multiply_i', ''),
    0xD0: ('getlocal_0', ''),
    0xD1: ('getlocal_1', ''),
    0xD2: ('getlocal_2', ''),
    0xD3: ('getlocal_3', ''),
    0xD4: ('setlocal_0', ''),
    0xD5: ('setlocal_1', ''),
    0xD6: ('setlocal_2', ''),
    0xD7: ('setlocal_3', ''),
    0xEF: ('debug', 'debug'),
    0xF0: ('debugline', 'u30'),
    0xF1: ('debugfile', 'u30'),
    0xF2: ('bkptline', 'u30'),
}


def read_u30(b, pos):
    res = 0
    shift = 0
    for _ in range(5):
        byte = b[pos]
        pos += 1
        res |= (byte & 0x7F) << shift
        if not (byte & 0x80):
            break
        shift += 7
    return res, pos


def read_s32(b, pos):
    v, pos = read_u30(b, pos)
    if v & 0x80000000:
        v -= 0x100000000
    return v, pos


def read_s24(b, pos):
    v = b[pos] | (b[pos + 1] << 8) | (b[pos + 2] << 16)
    if v & 0x800000:
        v -= 0x1000000
    return v, pos + 3


def parse_abc(abc):
    pos = 4
    ic, pos = read_u30(abc, pos)
    ints = [0]
    for _ in range(max(0, ic - 1)):
        v, pos = read_s32(abc, pos)
        ints.append(v)
    uc, pos = read_u30(abc, pos)
    uints = [0]
    for _ in range(max(0, uc - 1)):
        v, pos = read_u30(abc, pos)
        uints.append(v)
    dc, pos = read_u30(abc, pos)
    doubles = [0.0]
    for _ in range(max(0, dc - 1)):
        doubles.append(struct.unpack_from('<d', abc, pos)[0])
        pos += 8
    sc, pos = read_u30(abc, pos)
    strings = ['']
    for _ in range(max(0, sc - 1)):
        sl, pos = read_u30(abc, pos)
        strings.append(abc[pos : pos + sl].decode('utf-8', 'replace'))
        pos += sl
    nsc, pos = read_u30(abc, pos)
    nss = [(0, '')]
    for _ in range(max(0, nsc - 1)):
        k = abc[pos]
        pos += 1
        ni, pos = read_u30(abc, pos)
        nss.append((k, strings[ni] if ni < len(strings) else ''))
    nssc, pos = read_u30(abc, pos)
    for _ in range(max(0, nssc - 1)):
        c, pos = read_u30(abc, pos)
        for __ in range(c):
            _, pos = read_u30(abc, pos)
    mnc, pos = read_u30(abc, pos)
    mns = [('', '')]
    for _ in range(max(0, mnc - 1)):
        k = abc[pos]
        pos += 1
        if k in (0x07, 0x0D):
            nsi, pos = read_u30(abc, pos)
            ni, pos = read_u30(abc, pos)
            mns.append(
                (nss[nsi][1] if nsi < len(nss) else '', strings[ni] if ni < len(strings) else '')
            )
        elif k in (0x0F, 0x10):
            ni, pos = read_u30(abc, pos)
            mns.append(('', strings[ni] if ni < len(strings) else ''))
        elif k in (0x11, 0x12):
            mns.append(('', '<RTQNameL>'))
        elif k in (0x09, 0x0E):
            ni, pos = read_u30(abc, pos)
            _, pos = read_u30(abc, pos)
            nm = strings[ni] if ni < len(strings) else ''
            mns.append(('', '@' + nm if k == 0x0E else nm))
        elif k in (0x1B, 0x1C):
            _, pos = read_u30(abc, pos)
            mns.append(('', '<MultinameL>'))
        elif k == 0x1D:
            _, pos = read_u30(abc, pos)
            c, pos = read_u30(abc, pos)
            for __ in range(c):
                _, pos = read_u30(abc, pos)
            mns.append(('', '<TypeName>'))

    mc, pos = read_u30(abc, pos)
    methods_meta = []
    for _ in range(mc):
        pc, pos = read_u30(abc, pos)
        rt, pos = read_u30(abc, pos)
        ptypes = []
        for __ in range(pc):
            pt, pos = read_u30(abc, pos)
            ptypes.append(mns[pt][1] if pt < len(mns) else '*')
        ni, pos = read_u30(abc, pos)
        fl = abc[pos]
        pos += 1
        if fl & 0x08:
            oc, pos = read_u30(abc, pos)
            for __ in range(oc):
                _, pos = read_u30(abc, pos)
                pos += 1
        pnames = [f'p{k}' for k in range(pc)]
        if fl & 0x80:
            pnames = []
            for __ in range(pc):
                pni, pos = read_u30(abc, pos)
                pnames.append(strings[pni] if pni < len(strings) else f'p{__}')
        methods_meta.append((mns[rt][1] if rt < len(mns) else '*', list(zip(pnames, ptypes))))

    mtc, pos = read_u30(abc, pos)
    for _ in range(mtc):
        _, pos = read_u30(abc, pos)
        ic2, pos = read_u30(abc, pos)
        for __ in range(ic2 * 2):
            _, pos = read_u30(abc, pos)

    cc, pos = read_u30(abc, pos)

    def read_traits(p):
        tcnt, p = read_u30(abc, p)
        fields = []
        methods = []
        for _ in range(tcnt):
            ni, p = read_u30(abc, p)
            name = mns[ni][1] if ni < len(mns) else '?'
            k = abc[p]
            p += 1
            tk = k & 0x0F
            if tk in (0, 6):
                _, p = read_u30(abc, p)
                ti, p = read_u30(abc, p)
                vi, p = read_u30(abc, p)
                val_str = ''
                if vi:
                    vk = abc[p]
                    p += 1
                    if vk == 0x01 and vi < len(strings):
                        val_str = repr(strings[vi])
                    elif vk == 0x03 and vi < len(ints):
                        val_str = str(ints[vi])
                    elif vk == 0x04 and vi < len(uints):
                        val_str = str(uints[vi])
                    elif vk == 0x06 and vi < len(doubles):
                        val_str = str(doubles[vi])
                    elif vk == 0x0B:
                        val_str = 'true'
                    elif vk == 0x0A:
                        val_str = 'false'
                fields.append((tk == 6, name, mns[ti][1] if ti < len(mns) else '*', val_str))
            elif tk in (1, 2, 3, 5):
                _, p = read_u30(abc, p)
                mi, p = read_u30(abc, p)
                kind_lbl = {1: 'function', 2: 'function get', 3: 'function set', 5: 'function'}[tk]
                methods.append((kind_lbl, name, mi))
            elif tk == 4:
                _, p = read_u30(abc, p)
                _, p = read_u30(abc, p)
            if k & 0x40:
                mc2, p = read_u30(abc, p)
                for __ in range(mc2):
                    _, p = read_u30(abc, p)
        return fields, methods, p

    classes = []
    for _ in range(cc):
        ni, pos = read_u30(abc, pos)
        pkg, cls = mns[ni] if ni < len(mns) else ('', '?')
        si, pos = read_u30(abc, pos)
        sup = mns[si][1] if si < len(mns) else ''
        fl = abc[pos]
        pos += 1
        if fl & 0x08:
            _, pos = read_u30(abc, pos)
        ic2, pos = read_u30(abc, pos)
        for __ in range(ic2):
            _, pos = read_u30(abc, pos)
        ii, pos = read_u30(abc, pos)
        ifields, imethods, pos = read_traits(pos)
        classes.append(
            {
                'pkg': pkg,
                'cls': cls,
                'sup': sup,
                'iinit': ii,
                'ifields': ifields,
                'imethods': imethods,
                'cfields': [],
                'cmethods': [],
                'cinit': 0,
            }
        )
    for c in classes:
        ci, pos = read_u30(abc, pos)
        cfields, cmethods, pos = read_traits(pos)
        c['cinit'] = ci
        c['cfields'] = cfields
        c['cmethods'] = cmethods

    sc2, pos = read_u30(abc, pos)
    for _ in range(sc2):
        _, pos = read_u30(abc, pos)
        _, _, pos = read_traits(pos)

    bc, pos = read_u30(abc, pos)
    bodies = {}
    for _ in range(bc):
        mi, pos = read_u30(abc, pos)
        for __ in range(4):
            _, pos = read_u30(abc, pos)
        cl, pos = read_u30(abc, pos)
        code = abc[pos : pos + cl]
        pos += cl
        ec, pos = read_u30(abc, pos)
        for __ in range(ec * 5):
            _, pos = read_u30(abc, pos)
        _, _, pos = read_traits(pos)
        bodies[mi] = code
    return ints, uints, doubles, strings, mns, methods_meta, classes, bodies


def disasm_body(code, ints, uints, doubles, strings, mns):
    i = 0
    lines = []
    n = len(code)
    while i < n:
        off = i
        op = code[i]
        i += 1
        name, enc = OP_INFO.get(op, (f'op_{hex(op)}', ''))
        arg = ''
        if enc == 'u30':
            idx, i = read_u30(code, i)
            if op == 0x2C:
                arg = repr(strings[idx]) if idx < len(strings) else str(idx)
            elif op == 0x2D:
                arg = str(ints[idx]) if idx < len(ints) else str(idx)
            elif op == 0x2E:
                arg = str(uints[idx]) if idx < len(uints) else str(idx)
            elif op == 0x2F:
                arg = str(doubles[idx]) if idx < len(doubles) else str(idx)
            elif op in (
                0x04,
                0x05,
                0x5D,
                0x5E,
                0x5F,
                0x60,
                0x61,
                0x66,
                0x68,
                0x6A,
                0x80,
                0x86,
                0xB2,
            ):
                arg = mns[idx][1] if idx < len(mns) else str(idx)
            elif op == 0xF1:
                arg = repr(strings[idx]) if idx < len(strings) else str(idx)
            else:
                arg = str(idx)
        elif enc == 'u30_u30':
            a, i = read_u30(code, i)
            b, i = read_u30(code, i)
            if op in (0x45, 0x46, 0x4A, 0x4C, 0x4E, 0x4F):
                mn = mns[a][1] if a < len(mns) else str(a)
                arg = f'{mn}({b})'
            else:
                arg = f'{a}, {b}'
        elif enc == 's24':
            ofs, i = read_s24(code, i)
            arg = f'->{i + ofs}'
        elif enc == 'byte':
            b = code[i]
            i += 1
            if op == 0x24 and b >= 128:
                b -= 256
            arg = str(b)
        elif enc == 'switch':
            d_ofs, i = read_s24(code, i)
            cnt, i = read_u30(code, i)
            targets = []
            for _ in range(cnt + 1):
                t, i = read_s24(code, i)
                targets.append(str(off + t))
            arg = f'default->{off + d_ofs} [{",".join(targets)}]'
        elif enc == 'debug':
            i += 1
            _, i = read_u30(code, i)
            i += 1
            _, i = read_u30(code, i)
            continue
        if op == 0xF0:
            continue
        lines.append(f'            // {off:04d}: {name} {arg}'.rstrip())
    return lines


def export_swf(swf_path, out_root):
    with open(swf_path, 'rb') as f:
        raw = f.read()
    if raw[:3] == b'CWS':
        body = zlib.decompress(raw[8:])
    elif raw[:3] == b'FWS':
        body = raw[8:]
    else:
        return 0
    nbits = body[0] >> 3
    pos = ((5 + nbits * 4 + 7) // 8) + 4
    count = 0
    while pos + 2 <= len(body):
        hdr = struct.unpack('<H', body[pos : pos + 2])[0]
        pos += 2
        code = hdr >> 6
        length = hdr & 0x3F
        if length == 0x3F:
            length = struct.unpack('<I', body[pos : pos + 4])[0]
            pos += 4
        tdata = body[pos : pos + length]
        pos += length
        if code != 82:
            continue
        z = tdata.find(b'\x00', 4)
        abc = tdata[z + 1 :]
        ints, uints, doubles, strings, mns, methods_meta, classes, bodies = parse_abc(abc)
        for c in classes:
            cls = c['cls']
            if (
                cls.startswith('_')
                or '__embed_' in cls
                or 'mx.' in c['pkg']
                or 'fl.' in c['pkg']
                or 'starling.' in c['pkg']
            ):
                continue
            pkg_dir = os.path.join(out_root, c['pkg'].replace('.', '/'))
            os.makedirs(pkg_dir, exist_ok=True)
            out_file = os.path.join(pkg_dir, f'{cls}.as')
            out = [
                f'package {c["pkg"]} {{',
                f'    public class {cls}' + (f' extends {c["sup"]}' if c['sup'] else '') + ' {',
            ]
            for is_const, fname, ftype, fval in c['cfields']:
                kw = 'const' if is_const else 'var'
                out.append(
                    f'        public static {kw} {fname}:{ftype or "*"}'
                    + (f' = {fval}' if fval else '')
                    + ';'
                )
            for is_const, fname, ftype, fval in c['ifields']:
                kw = 'const' if is_const else 'var'
                out.append(
                    f'        public {kw} {fname}:{ftype or "*"}'
                    + (f' = {fval}' if fval else '')
                    + ';'
                )

            def emit_method(prefix, mname, mi):
                rt, params = methods_meta[mi] if mi < len(methods_meta) else ('*', [])
                pstr = ', '.join(f'{pn}:{pt or "*"}' for pn, pt in params)
                out.append(f'        {prefix} {mname}({pstr}):{rt or "*"} {{')
                bcode = bodies.get(mi)
                if bcode:
                    out.extend(disasm_body(bcode, ints, uints, doubles, strings, mns))
                out.append('        }')

            if c['cinit'] in bodies:
                emit_method('static function', '__cinit__', c['cinit'])
            for klbl, mname, mi in c['cmethods']:
                emit_method(f'public static {klbl}', mname, mi)
            emit_method('public function', cls, c['iinit'])
            for klbl, mname, mi in c['imethods']:
                emit_method(f'public {klbl}', mname, mi)
            out.append('    }')
            out.append('}')
            with open(out_file, 'w', encoding='utf-8') as wf:
                wf.write('\n'.join(out) + '\n')
            count += 1
    return count


def main():
    out_base = '.scratch/as_src'
    total = 0
    n = export_swf('www/TankLib.dat', os.path.join(out_base, 'TankLib'))
    print(f'TankLib.dat -> {n} classes')
    total += n
    for swf in sorted(glob.glob('.scratch/swf_decrypted/*.swf')):
        mod = os.path.splitext(os.path.basename(swf))[0]
        n = export_swf(swf, os.path.join(out_base, mod))
        if n:
            print(f'{mod}.swf -> {n} classes')
            total += n
    print(f'Total exported classes: {total}')


if __name__ == '__main__':
    main()
