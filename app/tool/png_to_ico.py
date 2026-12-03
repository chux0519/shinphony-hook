#!/usr/bin/env python3
"""Wraps one PNG in a Windows .ico (PNG-compressed entry, Vista and later).

  python3 tool/png_to_ico.py assets/tray/tray.png assets/tray/tray.ico
"""
import struct
import sys

src, dst = sys.argv[1], sys.argv[2]
png = open(src, 'rb').read()
assert png[:8] == b'\x89PNG\r\n\x1a\n', 'not a PNG'
width, height = struct.unpack('>II', png[16:24])
entry = struct.pack('<BBBBHHII', width % 256, height % 256, 0, 0, 1, 32, len(png), 6 + 16)
open(dst, 'wb').write(struct.pack('<HHH', 0, 1, 1) + entry + png)
