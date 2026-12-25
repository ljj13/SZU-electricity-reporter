"""跨日统计、历史恢复及演练模式的回归测试。"""
from contextlib import redirect_stderr
import io
import os
from pathlib import Path
import tempfile
import unittest
from unittest import mock

from szu_reporter import analysis
from szu_reporter import config_store
from szu_reporter import data_store
import main
from szu_reporter import reporting


class HistoryTests(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.csv = Path(temp.name) / 'history.csv'
        patch = mock.patch.object(data_store, 'CSV_FILE', self.csv)
        patch.start()
        self.addCleanup(patch.stop)

    def test_cross_month_and_week_average(self):
        rows = reporting.processingData([
            ['2025-01-29', 100, 0, 0],
            ['2025-02-02', 60, 0, 0],
            ['2025-02-06', 40, 0, 0],
        ])
        data_store.save(rows)
        report = analysis.analyze()
        self.assertIn('2025-01 为 30.0 度', report)
        self.assertIn('2025-02 累计用电 **30.0** 度', report)
        self.assertIn('最近 7 天平均用电 **7.1**', report)

    def test_interval_average_rounding_does_not_change_total(self):
        data_store.save(reporting.processingData([
            ['2025-01-01', 100, 0, 0],
            ['2025-02-01', 90, 0, 0],
            ['2025-02-02', 85, 0, 0],
        ]))
        self.assertIn('2025-01 为 10.0 度', analysis.analyze())

    def test_report_uses_charge_adjusted_cost_and_matching_temperature(self):
        readings = [['2025-01-01', 100, 0, 0], ['2025-01-02', 98, 0, 8],
                    ['2025-01-03', 96, 0, 16], ['2025-01-04', 86, 0, 16]]
        config = dict(config_store.DEFAULT_CONFIG, room_name='101', room_id='8092',
                      client='10.0.0.1', server_chan_key='SCTexample', low_power_threshold=6)
        with mock.patch.object(reporting.crawler, 'crawlData', return_value=readings), \
                mock.patch.object(reporting.weather, 'fetch_temperature',
                                  return_value={'2025-01-04': 26.5}), \
                mock.patch.object(reporting.sc_sender, 'send', return_value=True) as send:
            self.assertTrue(main.job(config)['ok'])
        payload = send.call_args.kwargs['data']
        self.assertIn('还有 8 天', payload['text'])
        self.assertIn('| 01-04 | 26.50 |', payload['desp'])
        self.assertEqual(data_store.load()[0]['date'], '2025-01-04')

    def test_legacy_csv_infers_interval_and_handles_leap_day(self):
        self.csv.write_text('date,cost,rest,charge,temp\n'
                            '2024-02-28,10,50,-,\n'
                            '2024-03-02,-,20,-,\n')
        self.assertIn('2024-02 为 20.0 度', analysis.analyze())
        self.assertIn('2024-03 累计用电 **10.0**', analysis.analyze())

    def test_same_month_day_different_years(self):
        data_store.save(reporting.processingData([
            ['2025-02-03', 100, 0, 0], ['2026-02-03', 80, 0, 0],
        ]))
        self.assertEqual(data_store.update_temperatures({'2026-02-03': 27}), 1)
        latest, older = data_store.load()
        self.assertEqual(latest['temp'], 27)
        self.assertEqual(older['temp'], '-')
        self.assertEqual(older['date'], '2025-02-03')

    def test_constant_usage_or_temperature_skips_correlation(self):
        for temps, costs in [([25, 25, 25], [1, 2, 3]), ([20, 25, 30], [2, 2, 2])]:
            rows = [dict(date=f'2026-01-0{i}', temp=t, cost=c)
                    for i, (t, c) in enumerate(zip(temps, costs), 1)]
            with mock.patch.object(data_store, 'load', return_value=rows[::-1]), \
                    mock.patch.object(analysis.np, 'corrcoef') as corr:
                report = analysis.analyze()
            corr.assert_not_called()
            self.assertNotIn('nan', report.lower())
            self.assertIn('暂无法计算相关性', report)

    def test_failed_replacement_preserves_history_and_removes_temp(self):
        data_store.save([{'date': '2025-01-01', 'rest': 100}])
        before = self.csv.read_bytes()
        replace = os.replace

        def fail_final(source, target):
            if target == self.csv:
                raise OSError('disk full')
            replace(source, target)

        with mock.patch('szu_reporter.atomic_file.os.replace', side_effect=fail_final):
            with self.assertRaises(OSError):
                data_store.save([{'date': '2025-01-02', 'rest': 98}])
            with self.assertRaises(OSError):
                data_store.update_temp('2025-01-01', 25)
        self.assertEqual(self.csv.read_bytes(), before)
        self.assertFalse(list(self.csv.parent.glob('*.tmp')))

    def test_recover_previous_version_without_losing_corrupt_file(self):
        data_store.save([{'date': '2025-01-01', 'rest': 100}])
        before = self.csv.read_bytes()
        data_store.update_temp('2025-01-01', 20)
        self.csv.write_bytes(b'truncated')
        self.assertEqual(data_store.load()[0]['rest'], 100)
        self.assertEqual(self.csv.read_bytes(), before)
        self.assertEqual(self.csv.with_suffix('.csv.corrupt').read_bytes(), b'truncated')

    def test_corrupt_without_backup_is_not_overwritten(self):
        self.csv.write_bytes(b'broken')
        with self.assertRaises(ValueError):
            data_store.save([{'date': '2025-02-03', 'rest': 30}])
        self.assertEqual(self.csv.read_bytes(), b'broken')

    def test_failed_config_save_preserves_previous_config(self):
        config = self.csv.with_name('config.json')
        config_store.save_config({'room_name': '101'}, config)
        with mock.patch('szu_reporter.atomic_file.os.fsync', side_effect=OSError('disk full')):
            with self.assertRaises(OSError):
                config_store.save_config({'room_name': '102'}, config)
        self.assertEqual(config_store.read_config(config)['room_name'], '101')
        self.assertFalse(list(config.parent.glob('*.tmp')))


class DryRunTests(unittest.TestCase):
    def test_cli_modes_are_mutually_exclusive(self):
        with mock.patch.object(main.sc_sender, 'send') as send, \
                redirect_stderr(io.StringIO()), self.assertRaises(SystemExit) as error:
            main.main(['--dry-run', '--test-push'])
        self.assertEqual(error.exception.code, 2)
        send.assert_not_called()

    def test_config_dry_run_disables_test_push(self):
        config = dict(config_store.DEFAULT_CONFIG, room_name='101', room_id='8092',
                      client='10.0.0.1', dry_run=True, server_chan_key='SCTexample')
        with mock.patch.object(main, 'getConfig', return_value=config), \
                mock.patch.object(main.sc_sender, 'send') as send:
            self.assertEqual(main.main(['--test-push']), main.EXIT_CONFIG)
        send.assert_not_called()
