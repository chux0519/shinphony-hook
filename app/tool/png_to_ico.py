#!/usr/bin/env python3
"""Wraps PNGs in one Windows .ico (PNG-compressed entries, Vista and later).

  python3 tool/png_to_ico.py a.png [b.png ...] out.ico
"""
import struct
import sys

*sources, dst = sys.argv[1:]
if not sources:
    sys.exit('usage: png_to_ico.py a.png [b.png ...] out.ico')
images = []
for src in sources:
    png = open(src, 'rb').read()
    assert png[:8] == b'\x89PNG\r\n\x1a\n', f'not a PNG: {src}'
    images.append((struct.unpack('>II', png[16:24]), png))
offset = 6 + 16 * len(images)
header = struct.pack('<HHH', 0, 1, len(images))
entries = b''
for (width, height), png in images:
    entries += struct.pack('<BBBBHHII', width % 256, height % 256, 0, 0, 1, 32, len(png), offset)
    offset += len(png)
open(dst, 'wb').write(header + entries + b''.join(png for _, png in images))
