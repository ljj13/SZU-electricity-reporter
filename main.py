"""命令行入口、日志配置和定时调度。"""
import argparse
import datetime
import logging
from logging.handlers import TimedRotatingFileHandler
import signal
import socket
import sys
import threading

import requests
import schedule

from szu_reporter import buildings
from szu_reporter import config_gui
from szu_reporter import config_store
from szu_reporter import net_egress
from szu_reporter import sc_sender
from szu_reporter.atomic_file import write_text as _atomic_write_text
from szu_reporter.reporting import egress_options, log_egress_summary, processingData, run_report
from szu_reporter.run_state import (
    LOG_FILE, RUN_STATE_FILE, acquire_single_instance_lock, already_done_today,
    record_error, redact_secrets, release_single_instance_lock, run_once_per_day,
)


def _ensure_stdio_encoding():
    """兼顾非中文 Windows 环境（如英文 Windows / CI 中的 cp1252 终端）：
    当标准流编码无法表达中文时，平滑重配置为 UTF-8，避免输出帮助文本或日志时触发 UnicodeEncodeError。
    """
    for stream in (sys.stdout, sys.stderr):
        if stream and hasattr(stream, 'reconfigure'):
            try:
                if stream.encoding:
                    try:
                        '中文'.encode(stream.encoding)
                    except (UnicodeEncodeError, LookupError):
                        stream.reconfigure(encoding='utf-8')
                else:
                    stream.reconfigure(encoding='utf-8')
            except Exception:
                pass


_ensure_stdio_encoding()

# ── 日志配置 ──────────────────────────────────────────────
# ── 退出码（供 cron 判定）────────────────────────────────
EXIT_OK = 0             # 成功或今日已成功（含 dry-run）
EXIT_TASK_FAILED = 1    # 采集/推送任务失败
EXIT_CONFIG = 2         # 配置缺失或非法
EXIT_PUSH_FAILED = 3    # --test-push 推送失败

class _SafeFormatter(logging.Formatter):
    def format(self, record):
        return redact_secrets(super().format(record))


logger = logging.getLogger('electricity')
logger.setLevel(logging.DEBUG)

# 控制台 handler（cron 用 --quiet 关闭，避免依赖 stdout 管道）
_console_handler = None
if sys.stdout:
    _console_handler = logging.StreamHandler(sys.stdout)
    _console_handler.setLevel(logging.INFO)
    _console_handler.setFormatter(_SafeFormatter('[%(levelname)s] %(message)s'))
    logger.addHandler(_console_handler)

# 文件 handler（按天轮转，保留 7 天）
_fh = TimedRotatingFileHandler(LOG_FILE, when='midnight', backupCount=7, encoding='utf-8')
_fh.setLevel(logging.DEBUG)
_fh.setFormatter(_SafeFormatter(
    '%(asctime)s [%(levelname)s] %(message)s', datefmt='%Y-%m-%d %H:%M:%S'))
_fh.suffix = '%Y-%m-%d'
logger.addHandler(_fh)


def _disable_console_logging():
    """--quiet：移除 stdout handler，cron 下不再依赖管道输出。"""
    global _console_handler
    if _console_handler is not None:
        logger.removeHandler(_console_handler)
        _console_handler = None


ConfigError = config_store.ConfigError


# ── 全局标志 ─────────────────────────────────────────────
_running = True
_shutdown_event = threading.Event()


def _shutdown_handler(signum, frame):
    global _running
    logger.info('收到终止信号 (%s)，正在退出...', signum)
    _running = False
    _shutdown_event.set()


signal.signal(signal.SIGINT, _shutdown_handler)
signal.signal(signal.SIGTERM, _shutdown_handler)


def _get_config_path():
    """获取 config.json 路径（exe 所在目录或脚本所在目录）。"""
    return config_store.get_config_path()


def getConfig():
    config_path = _get_config_path()
    if not config_path.exists():
        if getattr(sys, 'frozen', False):
            return config_store.DEFAULT_CONFIG.copy()
        try:
            _atomic_write_text(config_path, config_store.CONFIG_TEMPLATE)
        except OSError as exc:
            raise ConfigError(f'无法创建配置模板 {config_path}: {exc}') from exc
        logger.info('已生成配置模板: %s', config_path)
        logger.error('请填写 config.json 后重新运行')
        raise ConfigError(f'缺少配置文件: {config_path}')
    return config_store.read_config(config_path)


def validate_config(config: dict) -> list:
    """校验配置参数，返回错误列表（空列表表示全部通过）。"""
    return config_store.validate_config(config)


def job(config: dict = None):
    return run_report(config or getConfig(), record_error)


def run_test_push(config: dict) -> int:
    """受控连通性测试：只发一条明确标注的测试消息，绝不写入 last_success_date.txt。"""
    sc_key = (config.get('server_chan_key') or '').strip()
    if not sc_key:
        logger.error('未配置 server_chan_key，无法进行测试推送')
        return EXIT_CONFIG

    opts = egress_options(config)
    building = buildings.get_building_name(config.get('room_id', ''))
    room = config.get('room_name', '')
    location = f'{building}{room}' if building else room
    try:
        hostname = socket.gethostname()
    except OSError:
        hostname = 'unknown'

    payload = {
        'text': '【测试】电费推送链路连通性测试',
        'desp': (
            '这是一条**人工触发的链路测试消息，不是当日电费日报**。\n\n'
            f'- 触发时间：{datetime.datetime.now().strftime("%Y-%m-%d %H:%M:%S")}\n'
            f'- 设备：{hostname}\n'
            f'- 位置：{location or "-"}\n'
            f'- 出口链：{net_egress.describe(opts["server_chan_egress"], opts["proxy_url"], opts["proxy_fallback_url"])}\n\n'
            '收到本消息说明 Server酱 推送链路正常；当日正式日报仍会按 09:00 定时任务发送。'
        ),
    }

    logger.info('开始测试推送（不写入 last_success_date.txt，不影响当日日报）')
    try:
        ok = sc_sender.send(
            key_url=sc_key, data=payload,
            egress=opts['server_chan_egress'],
            proxy_url=opts['proxy_url'],
            fallback_proxy_url=opts['proxy_fallback_url'],
            retries=opts['push_retries'],
            timeout=opts['push_timeout'])
    except requests.RequestException as exc:
        logger.error('测试推送失败: %s', net_egress.short_error(exc))
        return EXIT_PUSH_FAILED
    if not ok:
        logger.error('测试推送失败（Server酱返回错误）')
        return EXIT_PUSH_FAILED
    logger.info('测试推送成功')
    return EXIT_OK


__version__ = '1.1.2'


# ── 主入口 ───────────────────────────────────────────────
def parse_args(argv=None):
    parser = argparse.ArgumentParser(description='SZU 宿舍电量微信提醒')
    parser.add_argument('--version', action='version', version=f'%(prog)s {__version__}')
    parser.add_argument('--force', action='store_true',
                        help='忽略今天已成功执行记录，强制运行一次')
    modes = parser.add_mutually_exclusive_group()
    modes.add_argument('--dry-run', action='store_true',
                        help='本次只抓取和保存，不发送微信')
    parser.add_argument('--configure', action='store_true',
                        help='打开配置窗口并保存 config.json')
    parser.add_argument('--once', action='store_true',
                        help='执行一次后退出，供 Windows 任务计划程序调用')
    modes.add_argument('--test-push', action='store_true',
                        help='只发送一条标注为测试的消息，不写状态、不影响当日日报')
    parser.add_argument('--quiet', action='store_true',
                        help='不输出到 stdout（cron 使用，日志仍写入 electricity.log）')
    return parser.parse_args(argv)


def main(argv=None) -> int:
    global _running
    _running = True
    _shutdown_event.clear()
    args = parse_args(argv)
    if args.quiet:
        _disable_console_logging()

    try:
        config_path = _get_config_path()
        if args.configure and not config_path.exists():
            config = config_store.DEFAULT_CONFIG.copy()
        else:
            config = getConfig()
    except ConfigError as exc:
        logger.error('配置不可用: %s', exc)
        return EXIT_CONFIG

    # 配置校验
    errors = validate_config(config)
    if args.configure or (getattr(sys, 'frozen', False) and errors):
        configured = config_gui.configure(
            config, config_store.DEFAULT_CONFIG, validate_config, _get_config_path(), errors)
        if configured is None:
            logger.error('配置未保存，程序退出')
            return EXIT_CONFIG
        config, should_run = configured
        if not should_run:
            logger.info('配置已保存，程序退出')
            return EXIT_OK
        errors = validate_config(config)

    if errors:
        for err in errors:
            logger.error('配置错误: %s', err)
        logger.error('请检查 config.json 后重新运行')
        return EXIT_CONFIG

    if args.dry_run:
        config['dry_run'] = True
    log_egress_summary(config)

    if args.test_push and config.get('dry_run'):
        logger.error('演练模式下不能发送测试消息')
        return EXIT_CONFIG
    if args.test_push:
        return run_test_push(config)

    remind_daily = config.get('remind_daily', False)
    remind_time = config.get('remind_time', 9)
    # 所有触发器共用同一成功状态，每天最多成功推送一次。
    # dry-run 是演练：即使今天已成功也要抓取，但 job 不会写成功状态。
    force_run = args.force or bool(config.get('dry_run'))
    status = run_once_per_day(lambda: job(config), force=force_run)
    logger.info('本次运行结果: %s', status)

    if args.once:
        logger.info('单次任务处理完成，程序退出')
        return EXIT_OK if status in ('success', 'skipped') else EXIT_TASK_FAILED

    if not remind_daily:
        logger.info('未开启每日提醒，程序退出')
        return EXIT_OK if status in ('success', 'skipped') else EXIT_TASK_FAILED

    # 使用 schedule 安排每日定时任务
    schedule.every().day.at(f'{remind_time:02d}:00').do(
        run_once_per_day, lambda: job(config))
    logger.info('已开启每日提醒，每天 %02d:00 执行', remind_time)

    while _running:
        next_run = schedule.idle_seconds()
        if next_run is None:
            break
        if next_run > 0:
            if _shutdown_event.wait(next_run):
                break
        schedule.run_pending()

    logger.info('程序已退出')
    return EXIT_OK


if __name__ == '__main__':
    if not acquire_single_instance_lock():
        logger.info('已有一个电量提醒任务正在运行，本次触发退出')
        sys.exit(EXIT_OK)
    else:
        try:
            sys.exit(main())
        finally:
            release_single_instance_lock()
