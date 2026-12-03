#!/usr/bin/env python3
"""python3 tool/test_png_to_ico.py: the .ico writer (one or several PNGs)."""
import os
import struct
import subprocess
import sys
import tempfile
import unittest
import zlib

HERE = os.path.dirname(os.path.abspath(__file__))


def png(size):
    def chunk(kind, data):
        return struct.pack('>I', len(data)) + kind + data + struct.pack('>I', zlib.crc32(kind + data) & 0xffffffff)
    raw = b''.join(b'\x00' + b'\x00\x00\x00\x00' * size for _ in range(size))
    return (b'\x89PNG\r\n\x1a\n' + chunk(b'IHDR', struct.pack('>IIBBBBB', size, size, 8, 6, 0, 0, 0))
            + chunk(b'IDAT', zlib.compress(raw)) + chunk(b'IEND', b''))


class IcoTest(unittest.TestCase):
    def write(self, sizes):
        d = tempfile.mkdtemp()
        paths = []
        for s in sizes:
            p = os.path.join(d, f'{s}.png')
            open(p, 'wb').write(png(s))
            paths.append(p)
        out = os.path.join(d, 'out.ico')
        subprocess.run([sys.executable, os.path.join(HERE, 'png_to_ico.py'), *paths, out], check=True)
        return open(out, 'rb').read(), paths

    def entries(self, ico):
        reserved, kind, count = struct.unpack('<HHH', ico[:6])
        self.assertEqual((reserved, kind), (0, 1))
        return [struct.unpack('<BBBBHHII', ico[6 + 16 * i:22 + 16 * i]) for i in range(count)]

    def test_one(self):
        ico, paths = self.write([64])
        (e,) = self.entries(ico)
        self.assertEqual((e[0], e[1]), (64, 64))
        self.assertEqual(ico[e[7]:e[7] + e[6]], open(paths[0], 'rb').read())

    def test_several_with_256(self):
        ico, paths = self.write([16, 32, 256])
        es = self.entries(ico)
        self.assertEqual([(e[0], e[1]) for e in es], [(16, 16), (32, 32), (0, 0)])  # 256 is written as 0
        for e, p in zip(es, paths):
            self.assertEqual(ico[e[7]:e[7] + e[6]], open(p, 'rb').read())


if __name__ == '__main__':
    unittest.main()
