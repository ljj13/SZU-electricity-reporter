"""配置读取与校验：损坏文件、类型错误和空白字符串不能静默通过。"""

import math
import json
import shutil
import tempfile
import unittest
from pathlib import Path
from unittest import mock

from szu_reporter import config_store
import main


def valid_config(**overrides):
    config = config_store.DEFAULT_CONFIG.copy()
    config.update({
        'room_name': '101',
        'room_id': '8092',
        'client': '10.0.0.1',
    })
    config.update(overrides)
    return config


class ConfigReadTests(unittest.TestCase):
    def setUp(self):
        self.tmp = Path(tempfile.mkdtemp(prefix='szu-config-'))
        self.addCleanup(shutil.rmtree, self.tmp, True)

    def test_source_paths_stay_at_project_root(self):
        from szu_reporter import data_store, run_state
        root = Path(__file__).resolve().parents[1]
        self.assertEqual(config_store.get_config_path(), root / 'config.json')
        self.assertEqual(data_store.SCRIPT_DIR, root)
        self.assertEqual(run_state.SCRIPT_DIR, root)

    def test_missing_file_returns_defaults_copy(self):
        first = config_store.read_config(self.tmp / 'missing.json')
        second = config_store.read_config(self.tmp / 'missing.json')
        self.assertEqual(first, config_store.DEFAULT_CONFIG)
        self.assertIsNot(first, config_store.DEFAULT_CONFIG)
        first['room_name'] = 'modified'
        self.assertNotEqual(first['room_name'], second['room_name'])

    def test_deprecated_city_is_absent_and_removed_from_legacy_config(self):
        self.assertNotIn('city', config_store.DEFAULT_CONFIG)
        self.assertNotIn('city', json.loads(
            config_store.strip_json_comments(config_store.CONFIG_TEMPLATE)))
        example = Path(__file__).resolve().parents[1] / 'docs' / 'config.example.json'
        self.assertNotIn('city', json.loads(example.read_text(encoding='utf-8')))

        legacy = self.tmp / 'legacy.json'
        legacy.write_text('{"room_name": "101", "city": "深圳"}', encoding='utf-8')
        config = config_store.read_config(legacy)
        self.assertNotIn('city', config)
        saved = self.tmp / 'saved.json'
        config_store.save_config(config, saved)
        self.assertNotIn('city', json.loads(saved.read_text(encoding='utf-8')))

    def test_valid_json_with_comments_is_loaded(self):
        path = self.tmp / 'config.json'
        path.write_text(
            '{\n'
            '  // 注释不影响解析\n'
            '  "room_name": "101",\n'
            '  "room_id": "8092"\n'
            '}\n',
            encoding='utf-8',
        )
        config = config_store.read_config(path)
        self.assertEqual(config['room_name'], '101')
        self.assertEqual(config['room_id'], '8092')
        self.assertEqual(config['interval_day'], 14)

    def test_malformed_json_raises_readable_config_error(self):
        path = self.tmp / 'config.json'
        path.write_text('{"room_name": "101",}', encoding='utf-8')
        with self.assertRaises(config_store.ConfigError) as ctx:
            config_store.read_config(path)
        self.assertIn('JSON 语法错误', str(ctx.exception))

    def test_non_object_json_is_rejected(self):
        path = self.tmp / 'config.json'
        path.write_text('["room_name", "101"]', encoding='utf-8')
        with self.assertRaisesRegex(config_store.ConfigError, '顶层必须是 JSON 对象'):
            config_store.read_config(path)

    def test_invalid_utf8_is_rejected(self):
        path = self.tmp / 'config.json'
        path.write_bytes(b'{"room_name": "\xff"}')
        with self.assertRaisesRegex(config_store.ConfigError, 'UTF-8'):
            config_store.read_config(path)

    def test_unreadable_path_is_rejected(self):
        directory = self.tmp / 'config.json'
        directory.mkdir()
        with self.assertRaisesRegex(config_store.ConfigError, '无法读取配置文件'):
            config_store.read_config(directory)

    def test_main_turns_broken_config_into_exit_code_two(self):
        path = self.tmp / 'config.json'
        path.write_text('{"room_name": "101",}', encoding='utf-8')
        with mock.patch.object(main, '_get_config_path', return_value=path):
            code = main.main(['--once', '--quiet'])
        self.assertEqual(code, main.EXIT_CONFIG)
        self.assertIs(main.ConfigError, config_store.ConfigError)


class ConfigValidationTests(unittest.TestCase):
    def assert_error_contains(self, config, expected):
        errors = config_store.validate_config(config)
        self.assertTrue(
            any(expected in error for error in errors),
            f'期望包含 {expected!r} 的错误，实际: {errors!r}',
        )

    def test_default_template_with_room_fields_is_valid(self):
        self.assertEqual(config_store.validate_config(valid_config()), [])
        self.assertEqual(config_store.validate_config(valid_config(
            server_chan_key='', low_power_threshold=20.5,
            proxy_url='', proxy_fallback_url=None)), [])

    def test_whitespace_only_identity_fields_are_rejected(self):
        for key in ('room_name', 'room_id', 'client'):
            with self.subTest(key=key):
                self.assert_error_contains(valid_config(**{key: '  \t '}), '不能为空')

    def test_non_string_identity_fields_are_rejected(self):
        for key in ('room_name', 'room_id', 'client'):
            with self.subTest(key=key):
                self.assert_error_contains(valid_config(**{key: 8092}), '必须是字符串')

    def test_string_booleans_are_not_accepted_as_flags(self):
        for key in ('remind_daily', 'dry_run'):
            for value in ('false', 'true', 1, None):
                with self.subTest(key=key, value=value):
                    self.assert_error_contains(valid_config(**{key: value}), '布尔值')

    def test_booleans_are_not_accepted_as_numbers(self):
        cases = {
            'interval_day': '正整数',
            'remind_time': '0-23 的整数',
            'low_power_threshold': '正数',
            'push_retries': '1-5 的整数',
            'push_timeout': '1-120 的秒数',
        }
        for key, expected in cases.items():
            with self.subTest(key=key):
                self.assert_error_contains(valid_config(**{key: True}), expected)

    def test_nonfinite_numbers_are_rejected(self):
        for key, expected in (('low_power_threshold', '正数'),
                              ('push_timeout', '1-120 的秒数')):
            for value in (math.nan, math.inf, -math.inf):
                with self.subTest(key=key, value=value):
                    self.assert_error_contains(valid_config(**{key: value}), expected)

    def test_extreme_integers_do_not_break_validation(self):
        huge = 10 ** 400
        self.assertEqual(
            config_store.validate_config(valid_config(low_power_threshold=huge)), [])
        self.assert_error_contains(
            valid_config(push_timeout=huge), '1-120 的秒数')

    def test_non_string_server_key_reports_error_instead_of_raising(self):
        for value in (123, ['SCT123456'], {'key': 'value'}):
            with self.subTest(value=value):
                self.assert_error_contains(
                    valid_config(server_chan_key=value), 'server_chan_key 必须是字符串')

    def test_invalid_egress_types_and_values_are_reported(self):
        self.assert_error_contains(
            valid_config(server_chan_egress=['proxy']), '必须是字符串')
        self.assert_error_contains(
            valid_config(weather_egress='proxy,unknown'), '含未知出口')
        self.assert_error_contains(valid_config(proxy_url=7899), '必须是字符串')


if __name__ == '__main__':
    unittest.main()
