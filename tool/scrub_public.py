#!/usr/bin/env python3
"""Scrub gate: nothing private reaches this public repository.

  python3 tool/scrub_public.py [--deny FILE] [DIR]          scan a tree (default: the repo)
  python3 tool/scrub_public.py [--deny FILE] --commits A..B scan commit messages

Fails (exit 1) when a text file or commit message contains a private IPv4
address outside the documentation ranges, a home or volume path with a
non-placeholder name, an email address that can reach a person, a private key,
a common API token shape, or an entry of the private denylist. Every hit is
printed as FILE:LINE: rule: text.

The denylist holds the names that only the maintainers know (machines, users,
retired servers). It never lives in this repository: pass --deny FILE or set
SHINPHONY_SCRUB_DENY=FILE. One entry per line, '#' starts a comment, matching
is case-insensitive; an entry that begins or ends with a letter or digit must
stand alone there (so 'host' does not match 'hosts'), an entry such as
'198.51.' matches as a prefix. Without a denylist only the general rules run,
which is what CI does.

When scanning a tree inside a git work tree, the files are the ones git would
commit (tracked, staged, and new files that are not ignored); elsewhere, such
as an export, every file. Either way .git, build, node_modules and .wrangler
are skipped, as are binary files and DER certificates.
"""
import argparse
import ipaddress
import os
import re
import subprocess
import sys
from pathlib import Path

SKIP_DIRS = {'.git', 'build', 'node_modules', '.wrangler'}
SKIP_SUFFIXES = {'.cer'}

DOC_RANGES = tuple(
    ipaddress.ip_network(net)
    for net in ('192.0.2.0/24', '198.51.100.0/24', '203.0.113.0/24')
)
# Carrier-grade NAT: Tailscale and NetBird hand out 100.64/10 addresses, which
# Python's ipaddress module does not call private.
PRIVATE_RANGES = (ipaddress.ip_network('100.64.0.0/10'),)
IPV4 = re.compile(r'(?<![\d.])(?:\d{1,3}\.){3}\d{1,3}(?![\d.])')

# Home folders and macOS volumes must use placeholder names.
PERSONAL_PATH = re.compile(
    r'(?:/Users/|/home/|[A-Za-z]:\\{1,2}Users\\{1,2}|/Volumes/)([A-Za-z][A-Za-z0-9_-]*)')
PLACEHOLDERS = {
    'me', 'you', 'u', 'a', 'x', 'alice', 'bob', 'carol', 'dev', 'test', 'tester', 'user',
    'username', 'someone', 'other', 'first', 'pi', 'runner', 'example', 'name', 'shared',
    'public', 'default', 'admin', 'administrator', 'work', 'data', 'external', 'backup',
}

# RFC 2606 reserved TLDs never reach a person; noreply addresses never read mail.
RESERVED_TLD = re.compile(r'\.(?:invalid|test|example|localhost)$', re.I)
NOREPLY = re.compile(r'^noreply@|@users\.noreply\.github\.com$', re.I)
EMAIL = re.compile(r'\b[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,}\b')
PRIVATE_KEY = re.compile(r'-----BEGIN [A-Z ]*PRIVATE KEY-----|PuTTY-User-Key-Fil[e]-')
SECRETS = (
    ('aws-access-key', re.compile(r'\b(?:AKIA|ASIA)[0-9A-Z]{16}\b')),
    ('github-token', re.compile(r'\bgh[pousr]_[A-Za-z0-9]{20,}\b')),
    ('github-pat', re.compile(r'\bgithub_pat_[A-Za-z0-9_]{20,}\b')),
    ('slack-token', re.compile(r'\bxox[abprs]-[A-Za-z0-9-]{10,}\b')),
    ('openai-key', re.compile(r'\bsk-[A-Za-z0-9]{20,}\b')),
    ('google-api-key', re.compile(r'\bAIza[0-9A-Za-z_-]{35}\b')),
    ('jwt', re.compile(r'\beyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}\.')),
)


class Denylist:
    """Private literals, matched case-insensitively with edge boundaries."""

    def __init__(self, entries):
        patterns = []
        for entry in entries:
            entry = entry.strip()
            if not entry or entry.startswith('#'):
                continue
            head = r'(?<![\w.])' if entry[0].isdigit() else (r'(?<!\w)' if entry[0].isalnum() else '')
            tail = r'(?!\w)' if entry[-1].isalnum() else ''
            patterns.append(head + re.escape(entry) + tail)
        self.count = len(patterns)
        self.regex = re.compile('|'.join(patterns), re.I) if patterns else None

    @classmethod
    def load(cls, path):
        """path None: use SHINPHONY_SCRUB_DENY; empty: no denylist."""
        if path is None:
            path = os.environ.get('SHINPHONY_SCRUB_DENY', '')
        if not path:
            return cls([])
        return cls(Path(path).expanduser().read_text(encoding='utf-8').splitlines())

    def __len__(self):
        return self.count

    def hit(self, line):
        return bool(self.regex and self.regex.search(line))


def private_ip(text, allow_private=False):
    for match in IPV4.finditer(text):
        value = match.group(0)
        try:
            address = ipaddress.ip_address(value)
        except ValueError:
            continue
        if value == '127.0.0.1':
            continue
        # A network prefix such as 100.64.0.0/10 names a range, not a host.
        if value.endswith('.0') and text[match.end():match.end() + 1] == '/':
            continue
        if any(address in network for network in DOC_RANGES) or allow_private:
            continue
        if (address.is_private or address.is_loopback or address.is_link_local
                or any(address in network for network in PRIVATE_RANGES)):
            return 'private-ip', value
    return None


def personal_path(line):
    for match in PERSONAL_PATH.finditer(line):
        if match.group(1).lower() not in PLACEHOLDERS:
            return True
    return False


def line_findings(line, deny, allow_private=False):
    for rule, regex in SECRETS:
        if regex.search(line):
            yield rule
    if PRIVATE_KEY.search(line):
        yield 'private-key'
    if deny.hit(line):
        yield 'denylist'
    if personal_path(line):
        yield 'personal-path'
    if any(not RESERVED_TLD.search(m.group(0)) and not NOREPLY.search(m.group(0))
           for m in EMAIL.finditer(line)):
        yield 'email'
    hit = private_ip(line, allow_private)
    if hit:
        yield hit[0]


def scan_text(label, text, deny, allow_private=False):
    findings = []
    for number, line in enumerate(text.splitlines(), 1):
        for rule in line_findings(line, deny, allow_private):
            findings.append((label, number, rule, line.strip()))
    return findings


def scan_file(path, deny):
    try:
        text = path.read_text(encoding='utf-8')
    except (UnicodeDecodeError, OSError):
        return []
    # Network-detection tests need RFC 1918 and 100.64/10 fixtures.
    return scan_text(path, text, deny, path.name.endswith('_test.go'))


def git_files(root):
    """Files git would commit under root (tracked, staged, new and not
    ignored), or None outside a work tree."""
    try:
        inside = subprocess.run(['git', '-C', str(root), 'rev-parse', '--is-inside-work-tree'],
                                capture_output=True, text=True)
        if inside.returncode != 0 or inside.stdout.strip() != 'true':
            return None
        out = subprocess.run(['git', '-C', str(root), 'ls-files', '-z', '--cached', '--others',
                              '--exclude-standard'], capture_output=True, check=True).stdout
    except (OSError, subprocess.CalledProcessError):
        return None
    names = {os.fsdecode(n) for n in out.split(b'\0') if n}
    return [Path(root) / n for n in sorted(names)]


def walked_files(root):
    for dirpath, dirnames, filenames in os.walk(root):
        dirnames[:] = sorted(d for d in dirnames if d not in SKIP_DIRS)
        for name in sorted(filenames):
            yield Path(dirpath) / name


def files(root):
    """Inside a git work tree: what git would commit (ignored and generated
    files are not part of the repo); elsewhere (an export): every file."""
    listed = git_files(root)
    for path in listed if listed is not None else walked_files(root):
        if (set(path.relative_to(root).parts) & SKIP_DIRS or path.suffix in SKIP_SUFFIXES
                or path.is_symlink() or not path.is_file()):
            continue
        try:
            if b'\0' in path.read_bytes()[:8192]:
                continue
        except OSError:
            continue
        yield path


def scan(root, deny=None):
    deny = deny if deny is not None else Denylist([])
    findings = []
    scanned = 0
    for path in files(root):
        scanned += 1
        findings.extend(scan_file(path, deny))
    return findings, scanned


def scan_commits(repo, revrange, deny):
    out = subprocess.run(
        ['git', '-C', str(repo), 'log', '--format=%H%n<%ae>%n%B%x00', revrange],
        check=True, capture_output=True, text=True).stdout
    findings = []
    for record in out.split('\0'):
        record = record.strip('\n')
        if not record:
            continue
        sha, _, body = record.partition('\n')
        findings.extend(scan_text(f'commit {sha[:12]}', body, deny))
    return findings


def main(argv):
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument('dir', nargs='?', default=str(Path(__file__).resolve().parent.parent))
    parser.add_argument('--deny', help='private denylist file (default: $SHINPHONY_SCRUB_DENY)')
    parser.add_argument('--commits', metavar='RANGE', help='scan the messages and authors of these commits instead')
    args = parser.parse_args(argv[1:])
    deny = Denylist.load(args.deny)
    note = f'{len(deny)} private denylist entries' if len(deny) else 'no private denylist (general rules only)'
    if args.commits:
        findings = scan_commits(args.dir, args.commits, deny)
        what = f'commits {args.commits}'
    else:
        if not Path(args.dir).is_dir():
            print(f'not a directory: {args.dir}', file=sys.stderr)
            return 2
        findings, scanned = scan(args.dir, deny)
        what = f'{scanned} files'
    if findings:
        for label, number, rule, line in findings:
            print(f'{label}:{number}: {rule}: {line}')
        print(f'scrub failed: {len(findings)} finding(s) in {what}; {note}', file=sys.stderr)
        return 1
    print(f'scrub passed: {what}; {note}')
    return 0


if __name__ == '__main__':
    sys.exit(main(sys.argv))
