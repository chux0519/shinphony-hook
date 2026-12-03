"""python3 tool/test_scrub_public.py

Fixtures that must fail the scrub are assembled at run time, so this file
itself passes the scrub it tests.
"""
import os
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE))
import scrub_public as scrub  # noqa: E402

AT = '@'
DOT = '.'


def ip(*parts):
    return DOT.join(str(p) for p in parts)


class ScrubTests(unittest.TestCase):
    def scan_text(self, name, text, deny=()):
        with tempfile.TemporaryDirectory() as tmp:
            path = Path(tmp) / name
            path.write_text(text, encoding='utf-8')
            return scrub.scan(tmp, deny=scrub.Denylist(deny))

    def rules(self, findings):
        return [f[2] for f in findings]

    def test_clean_fixtures_pass(self):
        text = (
            'host=example-mac.local user=dev\n'
            'documentation 192.0.2.10 198.51.100.7 203.0.113.9 loopback 127.0.0.1\n'
            'sha256 7efa42eae8d70cdfa00d8f2d4d4a9c5f2f176dbc239de3135ad550c0ad44cfb9\n'
            'paths /Users/me/x /home/alice/.ssh C:\\Users\\you\\.ssh /home/.codex /Volumes/Work/tmp\n'
        )
        findings, scanned = self.scan_text('clean.md', text)
        self.assertEqual(findings, [])
        self.assertEqual(scanned, 1)

    def test_private_addresses(self):
        for address in (ip(10, 1, 2, 3), ip(192, 168, 1, 20), ip(172, 20, 0, 4),
                        ip(100, 101, 102, 103), ip(169, 254, 1, 1), ip(127, 0, 0, 2)):
            findings, _ = self.scan_text('x.md', f'host {address}\n')
            self.assertEqual(self.rules(findings), ['private-ip'], address)

    def test_test_files_may_use_private_ranges(self):
        findings, _ = self.scan_text('net_test.go', f'"{ip(192, 168, 1, 20)}"\n')
        self.assertEqual(findings, [])

    def test_home_and_volume_paths_with_real_looking_names(self):
        for text in ('/Users/' + 'jdoe' + '/repos', '/home/' + 'jdoe' + '/.ssh',
                     'C:\\Users\\' + 'jdoe' + '\\.ssh', '/Volumes/' + 'Scratch9' + '/tmp'):
            findings, _ = self.scan_text('x.md', text + '\n')
            self.assertIn('personal-path', self.rules(findings), text)

    def test_emails_keys_and_tokens(self):
        cases = {
            'email': 'write to someone' + AT + 'example.org',
            'private-key': '-----BEGIN OPENSSH ' + 'PRIVATE KEY-----',
            'aws-access-key': 'AKIA' + 'IOSFODNN7EXAMPLE',
            'github-token': 'ghp_' + 'a' * 36,
            'openai-key': 'sk-' + 'b' * 32,
        }
        for rule, text in cases.items():
            findings, _ = self.scan_text('x.md', text + '\n')
            self.assertIn(rule, self.rules(findings), rule)

    def test_reserved_and_noreply_emails_pass(self):
        for text in ('user.email=lab' + AT + 'example.invalid',
                     'https://u:p' + AT + 'updates.example.invalid/x',
                     'a' + AT + 'b.test',
                     'Co-Authored-By: Bot <noreply' + AT + 'example.com>',
                     '12345+dev' + AT + 'users.noreply.github.com'):
            findings, _ = self.scan_text('x.go', text + '\n')
            self.assertEqual(self.rules(findings), [], text)
        findings, _ = self.scan_text('x.go', 'mail a' + AT + 'corp.invalid.com\n')
        self.assertIn('email', self.rules(findings))

    def test_private_denylist_names_addresses_and_prefixes(self):
        deny = ['quokkahost', ip(203, 0, 113, 77), ip(198, 51) + '.', '/srv/' + 'secretvol']
        bad = {
            'ssh QuokkaHost now': 'quokkahost',
            f'relay {ip(203, 0, 113, 77)}:443': ip(203, 0, 113, 77),
            f'old {ip(198, 51, 100, 9)}': ip(198, 51) + '.',
            'cd /srv/' + 'secretvol/x': '/srv/secretvol',
        }
        for text in bad:
            findings, _ = self.scan_text('x.md', text + '\n', deny)
            self.assertIn('denylist', self.rules(findings), text)
        for text in ('quokkahosts and myquokkahost', f'{ip(203, 0, 113, 7)} {ip(203, 0, 113, 770)}'):
            findings, _ = self.scan_text('x.md', text + '\n', deny)
            self.assertNotIn('denylist', self.rules(findings), text)

    def test_denylist_file_and_environment(self):
        with tempfile.TemporaryDirectory() as tmp:
            deny = Path(tmp) / 'deny.txt'
            deny.write_text('# private names\n\nquokkahost\n', encoding='utf-8')
            self.assertTrue(scrub.Denylist.load(str(deny)).hit('on quokkahost'))
            old = os.environ.get('SHINPHONY_SCRUB_DENY')
            os.environ['SHINPHONY_SCRUB_DENY'] = str(deny)
            try:
                self.assertTrue(scrub.Denylist.load(None).hit('on quokkahost'))
            finally:
                if old is None:
                    os.environ.pop('SHINPHONY_SCRUB_DENY')
                else:
                    os.environ['SHINPHONY_SCRUB_DENY'] = old
            self.assertFalse(scrub.Denylist.load('').hit('on quokkahost'))

    def test_working_tree_skips_git_build_and_dependencies(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            bad = 'mail someone' + AT + 'example.org\n'
            (root / '.git').write_text('gitdir: /Users/' + 'jdoe' + '/x\n', encoding='utf-8')
            for skipped in ('build', 'node_modules', 'site/node_modules', 'site/.wrangler', 'sub/.git'):
                (root / skipped).mkdir(parents=True, exist_ok=True)
                (root / skipped / 'x.txt').write_text(bad, encoding='utf-8')
            (root / 'src').mkdir()
            (root / 'src' / 'ok.go').write_text('package src\n', encoding='utf-8')
            findings, scanned = scrub.scan(tmp)
            self.assertEqual(findings, [])
            self.assertEqual(scanned, 1)

    def test_git_work_tree_scans_tracked_staged_and_new_files_not_ignored_ones(self):
        bad = 'mail someone' + AT + 'example.org\n'
        with tempfile.TemporaryDirectory() as tmp:
            env = dict(os.environ, GIT_CONFIG_GLOBAL=os.devnull, GIT_CONFIG_NOSYSTEM='1')

            def git(*args):
                subprocess.run(['git', '-C', tmp, *args], check=True, env=env, capture_output=True)
            git('init', '-q')
            git('config', 'user.name', 'Dev')
            git('config', 'user.email', 'dev' + AT + 'example.invalid')
            root = Path(tmp)
            (root / '.gitignore').write_text('*.env\ngenerated/\n', encoding='utf-8')
            (root / 'tracked.md').write_text(bad, encoding='utf-8')
            git('add', '.gitignore', 'tracked.md')
            git('commit', '-q', '-m', 'base')
            (root / 'staged.md').write_text(bad, encoding='utf-8')
            git('add', 'staged.md')
            (root / 'new.md').write_text(bad, encoding='utf-8')
            (root / 'local.env').write_text(bad, encoding='utf-8')
            (root / 'generated').mkdir()
            (root / 'generated' / 'x.txt').write_text(bad, encoding='utf-8')
            findings, scanned = scrub.scan(tmp)
            self.assertEqual(sorted(Path(f[0]).name for f in findings), ['new.md', 'staged.md', 'tracked.md'])
            self.assertEqual(scanned, 4)  # .gitignore too
            # A subdirectory of a work tree lists only its own files.
            (root / 'sub').mkdir()
            (root / 'sub' / 'a.md').write_text(bad, encoding='utf-8')
            (root / 'sub' / 'b.env').write_text(bad, encoding='utf-8')
            findings, scanned = scrub.scan(root / 'sub')
            self.assertEqual([Path(f[0]).name for f in findings], ['a.md'])
            # A tracked file deleted from the tree is not an error.
            (root / 'tracked.md').unlink()
            findings, _ = scrub.scan(tmp)
            self.assertNotIn('tracked.md', [Path(f[0]).name for f in findings])

    def test_binary_certificates_are_skipped(self):
        with tempfile.TemporaryDirectory() as tmp:
            (Path(tmp) / 'root.cer').write_bytes(b'\x30\x82\xff\xfe\x00-----BEGIN ' + b'PRIVATE KEY-----')
            findings, scanned = scrub.scan(tmp)
            self.assertEqual(findings, [])
            self.assertEqual(scanned, 0)

    def test_commit_messages(self):
        with tempfile.TemporaryDirectory() as tmp:
            env = dict(os.environ, GIT_CONFIG_GLOBAL=os.devnull, GIT_CONFIG_NOSYSTEM='1')

            def git(*args):
                return subprocess.run(['git', '-C', tmp, *args], check=True, env=env,
                                      capture_output=True, text=True).stdout.strip()
            git('init', '-q')
            git('config', 'user.name', 'Dev')
            git('config', 'user.email', 'dev' + AT + 'example.invalid')
            git('commit', '-q', '--allow-empty', '-m', 'base')
            base = git('rev-parse', 'HEAD')
            git('commit', '-q', '--allow-empty', '-m', 'fix on quokkahost\n\nsee /home/' + 'jdoe' + '/x')
            findings = scrub.scan_commits(tmp, f'{base}..HEAD', scrub.Denylist(['quokkahost']))
            self.assertEqual(sorted(self.rules(findings)), ['denylist', 'personal-path'])
            self.assertEqual(scrub.scan_commits(tmp, f'{base}~0..{base}', scrub.Denylist([])), [])

    def test_cli_exit_codes(self):
        script = str(HERE / 'scrub_public.py')
        with tempfile.TemporaryDirectory() as tmp:
            (Path(tmp) / 'a.md').write_text('fine\n', encoding='utf-8')
            ok = subprocess.run([sys.executable, script, tmp], capture_output=True, text=True,
                                env=dict(os.environ, SHINPHONY_SCRUB_DENY=''))
            self.assertEqual(ok.returncode, 0, ok.stderr)
            (Path(tmp) / 'b.md').write_text('host ' + ip(10, 0, 0, 9) + '\n', encoding='utf-8')
            bad = subprocess.run([sys.executable, script, tmp], capture_output=True, text=True,
                                 env=dict(os.environ, SHINPHONY_SCRUB_DENY=''))
            self.assertEqual(bad.returncode, 1)
            self.assertIn('private-ip', bad.stdout)


if __name__ == '__main__':
    unittest.main(verbosity=2)
