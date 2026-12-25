"""离线验证凭据保护、推送确认与状态恢复。"""
import json
from pathlib import Path
import tempfile
import unittest
from unittest.mock import Mock, patch

import requests

import main
from szu_reporter import config_store, net_egress, run_state


class RedactionTests(unittest.TestCase):
    def test_test_push_keeps_credentials_out_of_logs_and_message(self):
        key = 'SCTtestSecret123456789'
        config = dict(config_store.DEFAULT_CONFIG, room_name='101', room_id='8092',
                      client='10.0.0.1', server_chan_key=key,
                      proxy_url='http://user:privatePW@127.0.0.1:7899/privatePath?q=token')
        response = Mock(status_code=200)
        response.json.return_value = {'code': 0}
        with patch.object(requests.Session, 'request', return_value=response) as request, \
                patch.object(main, 'getConfig', return_value=config), \
                self.assertLogs('electricity', level='DEBUG') as logs:
            self.assertEqual(main.main(['--test-push', '--quiet']), 0)
        self.assertIn(key, request.call_args.args[1])
        output = str(logs.output) + request.call_args.kwargs['data']['desp']
        for secret in (key, 'privatePW', 'privatePath', 'q=token'):
            self.assertNotIn(secret, output)

    def test_server_response_and_network_errors_are_not_echoed(self):
        secret = 'SCTuntrustedSecret123'
        reply = Mock(status_code=200)
        reply.json.return_value = {'code': 1, 'message': secret}
        with patch.object(net_egress, 'request', return_value=(reply, 'direct')), \
                self.assertLogs('electricity', level='ERROR') as logs:
            self.assertFalse(main.sc_sender.send(secret, {}))
        self.assertNotIn(secret, str(logs.output))
        self.assertNotIn(secret, net_egress.short_error(requests.RequestException(secret)))

    def test_log_formatter_covers_exception_tracebacks(self):
        import logging
        import sys
        try:
            raise ValueError('https://user:privatePW@host/legacy-key.send SCTtestSecret')
        except ValueError:
            record = logging.LogRecord('electricity', logging.ERROR, __file__, 1,
                                       '失败', (), sys.exc_info())
        output = main._fh.formatter.format(record)
        for secret in ('privatePW', 'legacy-key', 'SCTtestSecret'):
            self.assertNotIn(secret, output)

    def test_error_file_omits_network_credentials(self):
        with tempfile.TemporaryDirectory() as tmp:
            path = Path(tmp) / 'error'
            with patch.object(run_state, 'LAST_ERROR_FILE', path):
                run_state.record_error('请求失败', requests.RequestException(
                    'http://user:privatePW@host/legacy-key.send'))
            self.assertNotIn('privatePW', path.read_text(encoding='utf-8'))
            self.assertNotIn('legacy-key', path.read_text(encoding='utf-8'))


class ReceiptTests(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.state = Path(tmp.name) / 'state'
        self.send = Mock(return_value=True)

    def trigger(self, day='2026-12-25'):
        return run_state.run_once_per_day(self.send, today=day, state_path=self.state)

    def test_invalid_utf8_without_receipt_recovers(self):
        self.state.write_bytes(b'\xff')
        self.assertEqual(self.trigger(), 'success')
        self.assertTrue(json.loads(self.state.read_text())['ok'])

    def test_corrupt_primary_after_success_does_not_repeat(self):
        self.trigger()
        self.state.write_bytes(b'\xff')
        self.assertEqual(self.trigger(), 'skipped')
        self.send.assert_called_once()
        self.assertEqual(self.trigger('2026-12-26'), 'success')

    def test_failed_primary_write_survives_restart(self):
        with patch.object(run_state, '_write_run_state', side_effect=OSError('full')), \
                self.assertLogs('electricity', level='WARNING'):
            self.assertEqual(self.trigger(), 'success')
        self.assertFalse(self.state.exists())
        self.assertEqual(self.trigger(), 'skipped')
        self.send.assert_called_once()

    def test_both_writes_fail_still_deduplicates_in_process(self):
        with patch.object(run_state, '_atomic_write_text', side_effect=OSError('full')), \
                self.assertLogs('electricity', level='ERROR'):
            self.assertEqual(self.trigger(), 'success')
            self.assertEqual(self.trigger(), 'skipped')
        self.send.assert_called_once()
        self.assertEqual(self.trigger('2026-12-26'), 'success')

    def test_error_reporting_does_not_crash_on_full_disk(self):
        self.send.side_effect = RuntimeError('failed')
        with patch.object(run_state, '_atomic_write_text', side_effect=OSError('full')):
            self.assertEqual(self.trigger(), 'failed')
