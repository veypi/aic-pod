#!/usr/bin/env python3
"""Verify all Chinese/symbol string literals in main/*.c are covered by lv_font_cjk_14.c.

Run: python3 tests/check_font_coverage.py
"""
import os
import re
import sys

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
FONT = os.path.join(ROOT, 'main', 'lv_font_cjk_16.c')


def font_codepoints():
    t = open(FONT, encoding='utf-8').read()
    cmaps_block = t[t.index('static const lv_font_fmt_txt_cmap_t cmaps[]'):]
    cmaps_block = cmaps_block[:cmaps_block.index('};')]
    blocks = re.findall(r'\{([^}]+)\}', cmaps_block)
    cps = set(range(0x20, 0x7F))
    for b in blocks:
        rs = re.search(r'\.range_start = (\d+)', b)
        rl = re.search(r'\.range_length = (\d+)', b)
        ty = re.search(r'\.type = (LV_FONT_FMT_TXT_CMAP_\w+)', b)
        if not rs or not rl:
            continue
        start, length = int(rs.group(1)), int(rl.group(1))
        if ty and 'FORMAT0' in ty.group(1):
            cps.update(range(start, start + length))
        else:
            m = re.search(r'\.unicode_list = (\w+)', b)
            if m:
                ul = t[t.index('static const uint16_t ' + m.group(1)): ]
                ul = ul[:ul.index('};')]
                vals = [int(x, 16) for x in re.findall(r'0x([0-9a-fA-F]+)', ul)]
                cps.update(start + v for v in vals)
    return cps


def extract_cjk_literals():
    files = ['ui.c', 'app_main.c']
    chars = set()
    for fn in files:
        t = open(os.path.join(ROOT, 'main', fn), encoding='utf-8').read()
        for m in re.finditer(r'"((?:[^"\\]|\\.)*)"', t):
            for ch in m.group(1):
                if ord(ch) >= 0xA0 and ch not in '\uFFFD':
                    chars.add(ch)
    return chars


def main():
    cps = font_codepoints()
    needed = extract_cjk_literals()
    missing = sorted(c for c in needed if ord(c) not in cps)
    print(f'font codepoints: {len(cps)}, UI non-ascii chars checked: {len(needed)}')
    if missing:
        print('MISSING GLYPHS:', ''.join(missing))
        sys.exit(1)
    print('ALL UI NON-ASCII CHARS COVERED')


if __name__ == '__main__':
    main()
