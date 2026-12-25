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
  if [ -n "${ERROR:-}" ]; then echo "$ERROR" >&2; exit 1; fi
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

    def prepare_stage(self):
        stage = self.home / 'stage'
        for name in ('install', 'start', 'stop', 'status'):
            self.stub(stage / 'deploy' / f'egress-{name}.sh', 'exit 0')
        sources = ['deploy/board-install.sh', 'deploy/run-once.sh', 'deploy/install-cron.sh', 'main.py',
                   'docs/config.example.json', 'tests/__init__.py', 'tests/test_linux_install.py']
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
        return stage, sources

    def test_fresh_install_and_cron_share_venv(self):
        stage, sources = self.prepare_stage()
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

    def prepare_upgrade(self):
        stage, _ = self.prepare_stage()
        self.app.mkdir()
        for path in ('main.py', 'config.json', 'electricity_history.csv', 'last_success_date.txt'):
            (self.app / path).write_text('original')
        self.table.write_text('0 1 * * * backup\n')
        return stage

    def assert_unchanged(self):
        for path in ('main.py', 'config.json', 'electricity_history.csv', 'last_success_date.txt'):
            self.assertEqual((self.app / path).read_text(), 'original')
        self.assertFalse((self.app / 'szu_reporter/reporting.py').exists())
        self.assertEqual(self.table.read_text(), '0 1 * * * backup\n')

    def test_incomplete_stage_rejected_before_install(self):
        stage = self.prepare_upgrade()
        (stage / 'szu_reporter/reporting.py').unlink()
        result = self.execute('deploy/board-install.sh', stage)
        self.assertNotEqual(result.returncode, 0)
        self.assertFalse((self.home / 'calls').exists())
        self.assert_unchanged()

    def test_dependency_failure_restores_venv(self):
        stage = self.prepare_upgrade()
        python = self.app / '.venv/bin/python'
        self.stub(python, 'echo changed > "$HOME/szu-electricity-reporter/.venv/version"; exit 4')
        version = python.parents[1] / 'version'
        version.write_text('old')
        result = self.execute('deploy/board-install.sh', stage)
        self.assertEqual(result.returncode, 4)
        self.assertEqual(version.read_text(), 'old')
        self.assert_unchanged()

    def test_copy_failure_restores_original_files(self):
        stage = self.prepare_upgrade()
        self.stub(self.home / 'cp', """
case "$*" in
  *stage/docs/config.example.json*) exit 42 ;;
esac
exec /bin/cp "$@"
""")
        result = self.execute('deploy/board-install.sh', stage)
        self.assertNotEqual(result.returncode, 0)
        self.assertIn('回滚', result.stderr)
        self.assert_unchanged()

    def test_self_test_failure_restores_egress_and_application(self):
        stage = self.prepare_upgrade()
        old = self.home / '.local/lib/szu-egress/start.sh'
        self.stub(old, 'echo original')
        self.stub(self.home / 'fake-python', 'if [ "$2" = unittest ]; then exit 9; fi')
        result = self.execute('deploy/board-install.sh', stage)
        self.assertNotEqual(result.returncode, 0)
        self.assertIn('回滚', result.stderr)
        self.assertEqual(old.read_text(), '#!/bin/bash\necho original')
        self.assert_unchanged()

    def test_cron_failure_restores_previous_package(self):
        stage = self.prepare_upgrade()
        self.env['ERROR'] = 'cannot read cron'
        module = self.app / 'szu_reporter/charts.py'
        module.parent.mkdir()
        module.write_text('old module')
        result = self.execute('deploy/board-install.sh', stage)
        self.assertNotEqual(result.returncode, 0)
        self.assertEqual(module.read_text(), 'old module')
        self.assert_unchanged()
