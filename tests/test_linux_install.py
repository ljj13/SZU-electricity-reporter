"""使用隔离的 HOME、crontab 和 Python 替身验证部署流程。"""
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest

ROOT = Path(__file__).resolve().parents[1]


@unittest.skipUnless(sys.platform.startswith('linux'), 'Linux 部署脚本')
class LinuxInstallTests(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.home = Path(tmp.name)
        self.table = self.home / 'table'
        self.app = self.home / 'szu-electricity-reporter'
        self.env = dict(os.environ, HOME=str(self.home),
                        PATH=f'{self.home}:/usr/bin:/bin', APP_DIR='', EGRESS_DIR='')
        self.stub(self.home / 'crontab', """
if [ "$1" = -l ]; then
  if [ -f "$HOME/table" ]; then cat "$HOME/table"; exit 0; fi
  echo "${ERROR:-no crontab for $(id -un)}" >&2
  exit 1
fi
cat > "$HOME/table"
""")

    def stub(self, path, body):
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_text('#!/bin/bash\n' + body, encoding='utf-8')
        path.chmod(0o755)

    def execute(self, script, *args):
        return subprocess.run(['bash', ROOT / script, *args], env=self.env,
                              capture_output=True, text=True, timeout=10)

    def test_read_error_does_not_install(self):
        self.env['ERROR'] = 'permission denied'
        self.assertNotEqual(self.execute('deploy/install-cron.sh').returncode, 0)
        self.assertFalse(self.table.exists())

    def test_first_install_and_reinstall_keep_unrelated_tasks(self):
        self.assertEqual(self.execute('deploy/install-cron.sh').returncode, 0)
        initial = self.table.read_text()
        self.assertIn(str(self.app), initial)
        other = '0 1 * * * /bin/backup szu-egress szu-electricity-reporter\n'
        self.table.write_text(initial + other + f'*/15 9-12 * * * {self.app}/run-once.sh\n')
        self.assertEqual(self.execute('deploy/install-cron.sh').returncode, 0)
        self.assertEqual(self.table.read_text(), initial + other)

    def test_incomplete_block_does_not_delete_following_jobs(self):
        original = '# BEGIN szu-electricity-reporter\n0 1 * * * backup\n'
        self.table.write_text(original)
        self.assertNotEqual(self.execute('deploy/install-cron.sh').returncode, 0)
        self.assertEqual(self.table.read_text(), original)

    def test_fresh_install_and_cron_share_venv(self):
        stage = self.home / 'stage'
        for name in ('install', 'start', 'stop', 'status'):
            self.stub(stage / 'deploy' / f'egress-{name}.sh', 'exit 0')
        sources = ['deploy/run-once.sh', 'deploy/install-cron.sh', 'main.py',
                   'docs/config.example.json', 'tests/__init__.py']
        sources.extend(path.relative_to(ROOT) for path in (ROOT / 'szu_reporter').glob('*.py'))
        for name in sources:
            (stage / name).parent.mkdir(parents=True, exist_ok=True)
            (stage / name).write_bytes((ROOT / name).read_bytes())
        (stage / 'requirements.txt').touch()
        self.stub(self.home / 'python3', """
mkdir -p "$3/bin"
cp "$HOME/fake-python" "$3/bin/python"
""")
        self.stub(self.home / 'fake-python', 'echo "$0 $*" >> "$HOME/calls"')
        self.stub(self.home / 'timeout', 'echo "$*" > "$HOME/timeout"; shift 3; exec "$@"')
        for script, args in [('deploy/board-install.sh', [stage]), (self.app / 'deploy/run-once.sh', [])]:
            result = self.execute(script, *args)
            self.assertEqual(result.returncode, 0, result.stderr)
        self.assertIn(str(self.app / 'deploy/run-once.sh'), self.table.read_text())
        for name in sources:
            self.assertEqual((self.app / name).read_bytes(), (ROOT / name).read_bytes())
        calls = (self.home / 'calls').read_text()
        self.assertIn('.venv/bin/python -m pip install', calls)
        self.assertIn('.venv/bin/python -m unittest', calls)
        self.assertIn('.venv/bin/python main.py --once', calls)
        self.assertIn('--kill-after=15s', (self.home / 'timeout').read_text())
