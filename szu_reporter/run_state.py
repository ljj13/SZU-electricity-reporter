"""进程锁、每日成功状态和错误记录。"""
import datetime
import json
import logging
import os
from pathlib import Path
import re
import sys
import traceback

import requests

from szu_reporter.atomic_file import write_text as _atomic_write_text

logger = logging.getLogger('electricity')

SCRIPT_DIR = Path(__file__).resolve().parents[1]
# exe 模式下用 exe 所在目录，否则用脚本所在目录
# SZU_REPORTER_DIR 仅供自动化测试重定向运行目录，生产环境不设置。
_env_dir = os.environ.get('SZU_REPORTER_DIR')
APP_DIR = (Path(_env_dir) if _env_dir else
           (Path(sys.executable).parent if getattr(sys, 'frozen', False) else SCRIPT_DIR))
LOG_FILE = APP_DIR / 'electricity.log'
RUN_STATE_FILE = APP_DIR / 'last_success_date.txt'
LAST_ERROR_FILE = APP_DIR / 'last_error.txt'
RESOLVED_ERROR_FILE = APP_DIR / 'last_error.resolved.txt'
INSTANCE_LOCK_FILE = APP_DIR / '.electricity.lock'

_instance_lock_handle = None


def acquire_single_instance_lock() -> bool:
    """Acquire an OS-backed lock so concurrent triggers cannot both send."""
    global _instance_lock_handle
    handle = open(INSTANCE_LOCK_FILE, 'a+b')
    try:
        handle.seek(0, os.SEEK_END)
        if handle.tell() == 0:
            handle.write(b'\0')
            handle.flush()
        handle.seek(0)

        if os.name == 'nt':
            import msvcrt
            msvcrt.locking(handle.fileno(), msvcrt.LK_NBLCK, 1)
        else:
            import fcntl
            fcntl.flock(handle.fileno(), fcntl.LOCK_EX | fcntl.LOCK_NB)
    except OSError:
        handle.close()
        return False

    _instance_lock_handle = handle
    return True


def release_single_instance_lock():
    global _instance_lock_handle
    handle = _instance_lock_handle
    if handle is None:
        return
    try:
        handle.seek(0)
        if os.name == 'nt':
            import msvcrt
            msvcrt.locking(handle.fileno(), msvcrt.LK_UNLCK, 1)
        else:
            import fcntl
            fcntl.flock(handle.fileno(), fcntl.LOCK_UN)
    finally:
        handle.close()
        _instance_lock_handle = None


def redact_secrets(text):
    """日志与错误文件共用的最后一道脱敏检查，包含异常堆栈。"""
    text = re.sub(r'https?://\S+', '[URL]', text, flags=re.I)
    return re.sub(r'SCT[\w-]+', '[SendKey]', text)


def record_error(message: str, exc: BaseException = None):
    """Write the latest user-visible failure to last_error.txt."""
    lines = [
        f'time: {datetime.datetime.now().strftime("%Y-%m-%d %H:%M:%S")}',
        f'error: {redact_secrets(message)}',
    ]
    if exc:
        lines.append('')
        if isinstance(exc, requests.RequestException):
            lines.append(type(exc).__name__)
        else:
            lines.append(redact_secrets(''.join(traceback.format_exception(
                type(exc), exc, exc.__traceback__))))
    try:
        _atomic_write_text(LAST_ERROR_FILE, '\n'.join(lines))
    except OSError as error:
        logger.error('无法写入错误记录: %s', error)


def clear_error():
    """成功一次后归档上一次的失败记录（保留证据，同时清空“当前故障”信号）。"""
    if LAST_ERROR_FILE.exists():
        try:
            os.replace(LAST_ERROR_FILE, RESOLVED_ERROR_FILE)
        except OSError:
            pass


def _read_run_state(state_path: Path) -> dict:
    try:
        text = state_path.read_text(encoding='utf-8').strip()
    except FileNotFoundError:
        return {}
    except (UnicodeError, OSError) as exc:
        logger.warning('无法读取状态文件 %s (%s)', state_path, type(exc).__name__)
        return {}
    if not text:
        return {}
    if text.startswith('{'):
        try:
            return json.loads(text)
        except ValueError:
            logger.warning('状态文件损坏，忽略此记录: %s', state_path)
            return {}
    return {'date': text}


def _write_run_state(state_path: Path, today: str, info: dict = None):
    state = {
        'date': today,
        'sent_at': datetime.datetime.now().strftime('%Y-%m-%d %H:%M:%S'),
        'ok': True,
    }
    if info:
        state.update({k: v for k, v in info.items() if k != 'update_state'})
    _atomic_write_text(Path(state_path), json.dumps(state, ensure_ascii=False, indent=2) + '\n')


# 仅在两份落盘记录均失败时使用，避免常驻进程再次发送。
_memory_receipts = {}


def _receipt_path(path):
    return path.with_name(path.name + '.receipt')


def already_done_today(today: str = None, state_path: Path = RUN_STATE_FILE) -> bool:
    today = today or str(datetime.date.today())
    path = Path(state_path)
    return (_memory_receipts.get(path) == today
            or _read_run_state(path).get('date') == today
            or _read_run_state(_receipt_path(path)).get('date') == today)


def _confirm_delivery(path, today, info):
    """服务商已确认。独立保存最小日期凭据和详情，写入失败不重发。"""
    saved = False
    try:
        _atomic_write_text(_receipt_path(path), today + '\n')
        saved = True
    except OSError as exc:
        logger.warning('推送已成功，备用日期记录写入失败: %s', exc)
    try:
        _write_run_state(path, today, info)
        saved = True
    except OSError as exc:
        logger.warning('推送已成功，主状态写入失败: %s', exc)
    if saved:
        _memory_receipts.pop(path, None)
        clear_error()
    else:
        _memory_receipts[path] = today
        message = '推送已成功，但两份状态均无法保存，进程重启后可能重复推送，请检查磁盘及权限'
        logger.error(message)
        record_error(message)


def _task_success(result) -> bool:
    if isinstance(result, dict):
        return bool(result.get('ok'))
    return bool(result)


def _should_record(result) -> bool:
    """dry-run 等“不算成功推送”的结果不占用当天名额，正式推送仍会执行。"""
    if not _task_success(result):
        return False
    if isinstance(result, dict):
        return bool(result.get('update_state', True))
    return True


def run_once_per_day(task, today: str = None, state_path: Path = RUN_STATE_FILE,
                     force: bool = False) -> str:
    """同一天最多执行一次成功推送；失败不占用当天名额。

    返回 ``skipped`` / ``success`` / ``failed``。
    """
    today = today or str(datetime.date.today())
    state_path = Path(state_path)

    if not force and already_done_today(today, state_path):
        logger.info('今日任务已成功执行过，跳过本次触发')
        return 'skipped'

    try:
        result = task()
    except Exception as exc:  # 兜底：任务异常绝不允许终止进程或吞掉退出码
        logger.exception('任务执行异常')
        record_error('任务执行异常', exc)
        return 'failed'

    if not _task_success(result):
        return 'failed'

    if _should_record(result):
        info = result if isinstance(result, dict) else {}
        _confirm_delivery(state_path, today, info)
    return 'success'
