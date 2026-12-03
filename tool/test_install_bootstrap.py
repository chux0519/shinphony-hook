import hashlib
import os
from pathlib import Path
import subprocess
import tempfile
import time
import unittest

SCRIPT = Path(__file__).resolve().parents[1] / 'install.sh'


class BootstrapTests(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory(prefix='sp-bootstrap-test-')
        self.addCleanup(self.temp.cleanup)
        self.root = Path(self.temp.name)
        self.home = self.root / 'home'
        self.home.mkdir(mode=0o700)
        self.stub = self.root / 'hook'
        self.stub.write_text('#!/bin/sh\nexit 0\n')
        self.digest = hashlib.sha256(self.stub.read_bytes()).hexdigest()

    def run_script(self, *extra, expiry=None, digest=None):
        args = ['sh', str(SCRIPT), '--expires', str(expiry or int((time.time() + 120) * 1000))]
        for platform in ['darwin-arm64', 'darwin-amd64', 'linux-arm64', 'linux-amd64']:
            args.extend(['--' + platform, digest or self.digest])
        return subprocess.run(args + list(extra), env={**os.environ, 'HOME': str(self.home)},
                              text=True, capture_output=True, timeout=15)

    def test_dry_run_does_not_download_or_write(self):
        result = self.run_script('--dry-run')
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertIn(self.digest, result.stdout)
        self.assertEqual(list(self.home.iterdir()), [])

    def test_expired_and_extended_commands_stop_before_writing(self):
        for delta in [-30, 600]:
            result = self.run_script('--dry-run', expiry=int((time.time() + delta) * 1000))
            self.assertNotEqual(result.returncode, 0)
        self.assertEqual(list(self.home.iterdir()), [])

    def test_offline_mismatch_and_symlink_directory_are_rejected(self):
        result = self.run_script('--offline', str(self.stub), digest='a' * 64)
        self.assertNotEqual(result.returncode, 0)
        self.assertFalse((self.home / '.shinphony-agent').exists())
        other = self.root / 'other'
        other.mkdir(mode=0o700)
        (self.home / '.shinphony-agent').symlink_to(other, target_is_directory=True)
        result = self.run_script('--offline', str(self.stub))
        self.assertNotEqual(result.returncode, 0)
        self.assertEqual(list(other.iterdir()), [])

    def test_verified_offline_helper_is_installed_privately(self):
        result = self.run_script('--offline', str(self.stub))
        self.assertEqual(result.returncode, 0, result.stderr)
        binary = self.home / '.shinphony-agent' / ('shinphony-hook-' + self.digest)
        self.assertEqual(hashlib.sha256(binary.read_bytes()).hexdigest(), self.digest)
        self.assertEqual(binary.stat().st_mode & 0o777, 0o700)
        self.assertEqual(binary.stat().st_nlink, 1)


if __name__ == '__main__':
    unittest.main()
