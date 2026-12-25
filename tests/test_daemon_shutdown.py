"""常驻提醒模式：停止信号必须立即唤醒定时等待，而不是睡到下一个提醒点。"""

import signal
import threading
import time
import unittest
from unittest import mock

import schedule

import main
from tests.test_job_isolation import make_config


class DaemonShutdownTests(unittest.TestCase):
    def setUp(self):
        schedule.clear()
        main._shutdown_event.clear()
        main._running = True
        self.addCleanup(schedule.clear)
        self.addCleanup(main._shutdown_event.clear)

    def test_shutdown_signal_interrupts_long_schedule_wait(self):
        def stop_soon():
            time.sleep(0.1)
            main._shutdown_handler(signal.SIGINT, None)

        worker = threading.Thread(target=stop_soon, daemon=True)
        worker.start()
        started = time.monotonic()
        try:
            with mock.patch.object(main, 'getConfig', return_value=make_config(remind_daily=True)), \
                 mock.patch.object(main, 'validate_config', return_value=[]), \
                 mock.patch.object(main, 'run_once_per_day', return_value='success'), \
                 mock.patch.object(main.schedule, 'idle_seconds', return_value=2.0):
                code = main.main(['--quiet'])
        finally:
            worker.join(timeout=2)
        elapsed = time.monotonic() - started

        self.assertEqual(code, main.EXIT_OK)
        self.assertTrue(main._shutdown_event.is_set())
        self.assertFalse(main._running)
        self.assertLess(elapsed, 1.0,
                        '收到停止信号后仍阻塞在定时等待中')


if __name__ == '__main__':
    unittest.main()
