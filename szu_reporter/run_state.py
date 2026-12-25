"""进程锁、每日成功状态和错误记录。"""
import datetime
import json
import logging
import os
from pathlib import Path
import re
import sys
import traceback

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


def record_error(message: str, exc: BaseException = None):
    """Write the latest user-visible failure to last_error.txt."""
    def _mask_secret(text: str) -> str:
        return re.sub(r'(SCT[A-Za-z0-9]{6})[A-Za-z0-9]+', r'\1***', text)

    lines = [
        f'time: {datetime.datetime.now().strftime("%Y-%m-%d %H:%M:%S")}',
        f'error: {_mask_secret(message)}',
    ]
    if exc:
        lines.append('')
        lines.append('traceback:')
        lines.append(_mask_secret(
            ''.join(traceback.format_exception(type(exc), exc, exc.__traceback__))))
    _atomic_write_text(LAST_ERROR_FILE, '\n'.join(lines))


def clear_error():
    """成功一次后归档上一次的失败记录（保留证据，同时清空“当前故障”信号）。"""
    if LAST_ERROR_FILE.exists():
        try:
            os.replace(LAST_ERROR_FILE, RESOLVED_ERROR_FILE)
        except OSError:
            pass


def _read_run_state(state_path: Path) -> dict:
    if not state_path.exists():
        return {}
    try:
        text = state_path.read_text(encoding='utf-8').strip()
    except OSError:
        return {}
    if not text:
        return {}
    if text.startswith('{'):
        try:
            return json.loads(text)
        except ValueError:
            logger.warning('状态文件损坏，按未执行处理: %s', state_path)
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


def already_done_today(today: str = None, state_path: Path = RUN_STATE_FILE) -> bool:
    today = today or str(datetime.date.today())
    state = _read_run_state(Path(state_path))
    return state.get('date') == today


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
        _write_run_state(state_path, today, info)
        clear_error()
    return 'success'
