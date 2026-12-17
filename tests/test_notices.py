"""Exercise the release notice collector without accessing the Go module cache."""
from contextlib import redirect_stdout
import io
import json
from pathlib import Path
import tempfile
import unittest
from unittest.mock import patch

from scripts import notices


class NoticeTests(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.root = Path(temp.name)
        self.graph = self.root / 'modules.txt'
        self.output = self.root / 'open_source.json'
        self.rows = []
        for name in ('Go', 'tailscale.com', 'github.com/tailscale/tailscale-android'):
            folder = self.root / name
            folder.mkdir(parents=True)
            (folder / 'LICENSE').write_text(name)
            if name != 'Go':
                self.rows.append(f'{name}|{folder}|{folder}')

    def collect(self):
        self.graph.write_text('\n'.join(self.rows))
        with patch.object(notices, 'OUTPUT', self.output), redirect_stdout(io.StringIO()):
            notices.generate(self.root / 'Go', self.graph)
        return json.loads(self.output.read_text())

    def test_project_and_nested_licenses_are_bundled_once(self):
        module = self.root / 'tailscale.com'
        package = module / 'nested' / 'package'
        package.mkdir(parents=True)
        (package.parent / 'LICENSE.txt').write_text('separate terms')
        (package.parent / 'NOTICE').write_text('attribution')
        self.rows.extend([f'tailscale.com|{module}|{package}'] * 2)
        result = self.collect()
        items = {item['name']: item['body'] for item in result}
        self.assertEqual(len(result), len(items))
        self.assertEqual(items['WeavePath'], (notices.ROOT / 'LICENSE').read_text().strip())
        self.assertEqual(items['tailscale.com/nested'], 'separate terms\n\nattribution')
        self.assertEqual(items['github.com/tailscale/tailscale-android'], 'github.com/tailscale/tailscale-android')
        self.assertNotIn(str(self.root), self.output.read_text())

    def test_missing_android_dependency_fails(self):
        self.rows.pop()
        with self.assertRaisesRegex(SystemExit, 'incomplete'):
            self.collect()

    def test_unlicensed_dependency_fails(self):
        self.rows.append(f'example.org/new|{self.root}|{self.root}')
        with self.assertRaisesRegex(SystemExit, 'example.org/new'):
            self.collect()
