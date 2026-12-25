import csv
import datetime
import io
import logging
import math
import os
import sys
from pathlib import Path

from szu_reporter import atomic_file

logger = logging.getLogger('electricity')

SCRIPT_DIR = Path(__file__).resolve().parents[1]
_env_dir = os.environ.get('SZU_REPORTER_DIR')
APP_DIR = (Path(_env_dir) if _env_dir else
           (Path(sys.executable).parent if getattr(sys, 'frozen', False) else SCRIPT_DIR))
CSV_FILE = APP_DIR / 'electricity_history.csv'
FIELDS = ['date', 'cost', 'rest', 'charge', 'temp', 'interval_days']


def _parse_history(raw):
    reader = csv.DictReader(io.StringIO(raw.decode('utf-8-sig')), strict=True)
    if not {'date', 'rest', 'cost'}.issubset(reader.fieldnames or []):
        raise ValueError('历史文件表头损坏')
    rows = []
    for row in reader:
        if None in row or None in row.values():
            raise ValueError('历史文件列数不匹配')
        row['date'] = normalize_date(row['date'])
        datetime.date.fromisoformat(row['date'])
        for key in ('rest', 'cost', 'charge', 'temp'):
            value = row.get(key, '')
            if value not in ('', '-') and not math.isfinite(float(value)):
                raise ValueError('历史文件包含无效数值')
        if row.get('interval_days') and not 1 <= int(row['interval_days']) <= (
                datetime.date.max - datetime.date.fromisoformat(row['date'])).days:
            raise ValueError('无效抄表间隔')
        rows.append(row)
    if not rows:
        raise ValueError('历史文件没有数据行')
    return rows


def _read_history():
    if not CSV_FILE.exists():
        return []
    raw = CSV_FILE.read_bytes()
    try:
        return _parse_history(raw)
    except (ValueError, csv.Error):
        backup = CSV_FILE.with_suffix('.csv.bak')
        if not backup.exists():
            raise
        previous = backup.read_bytes()
        rows = _parse_history(previous)
        atomic_file.write_bytes(CSV_FILE.with_suffix('.csv.corrupt'), raw)
        atomic_file.write_bytes(CSV_FILE, previous)
        logger.warning('历史文件损坏，已保留损坏副本并恢复上次备份')
        return rows


def _write_history(rows):
    stream = io.StringIO(newline='')
    writer = csv.DictWriter(stream, fieldnames=FIELDS, extrasaction='ignore')
    writer.writeheader()
    writer.writerows(rows)
    data = stream.getvalue()
    _parse_history(data.encode('utf-8'))
    if CSV_FILE.exists():
        atomic_file.write_bytes(CSV_FILE.with_suffix('.csv.bak'), CSV_FILE.read_bytes())
    atomic_file.write_text(CSV_FILE, data)


def save(data: list):
    """将电量数据写入 CSV；已有日期用新数据补全，缺失日期追加。"""
    existing_rows = _read_history()
    rows_by_date = {row['date']: row for row in existing_rows}

    added = 0
    updated = 0
    for row in data:
        date = row.get('date')
        if not date:
            continue
        clean = _clean_row(row)
        date = clean['date']
        existing = rows_by_date.get(date)
        if existing is None:
            existing_rows.append(clean)
            rows_by_date[date] = clean
            added += 1
            continue
        if _merge_row(existing, clean):
            updated += 1

    if added == 0 and updated == 0:
        logger.info('CSV 中已包含最新数据，跳过写入')
        return

    _write_history(existing_rows)
    logger.info('CSV 已新增 %d 条、更新 %d 条: %s', added, updated, CSV_FILE.name)


def _clean_row(row: dict) -> dict:
    clean = {}
    for k in FIELDS:
        v = row.get(k, '')
        if k == 'date':
            clean[k] = normalize_date(v)
        elif k in ('interval_days', 'cost'):
            clean[k] = str(v)
        elif isinstance(v, float):
            clean[k] = str(round(v, 2))
        else:
            clean[k] = v if v != '' else ''
    return clean


def normalize_date(date_str: str, today: datetime.date = None) -> str:
    """将 YYYY-MM-DD 或 MM-DD 日期归一化为 YYYY-MM-DD。"""
    date_str = str(date_str).strip()
    if not date_str:
        return ''
    if len(date_str) >= 10 and date_str[4] == '-' and date_str[7] == '-':
        return date_str[:10]

    month, day = map(int, date_str[:5].split('-'))
    today = today or datetime.date.today()
    year = today.year
    if month > today.month:
        year -= 1
    return f'{year:04d}-{month:02d}-{day:02d}'


def same_day(left: str, right: str) -> bool:
    """比较日期，兼容旧 MM-DD 与新 YYYY-MM-DD。"""
    return normalize_date(left) == normalize_date(right)


def _merge_row(existing: dict, incoming: dict) -> bool:
    changed = False
    for key in FIELDS:
        old = existing.get(key, '')
        new = incoming.get(key, '')
        if new not in ('', '-') and old != new:
            existing[key] = new
            changed = True
    return changed


def update_temperatures(temperatures: dict) -> int:
    """按完整日期批量补全缺失气温。"""
    if not CSV_FILE.exists() or not temperatures:
        return 0

    temperatures = {normalize_date(k): v for k, v in temperatures.items()}
    rows = _read_history()
    updated = 0
    for row in rows:
        temp = temperatures.get(row['date'])
        if temp is not None and row.get('temp') in ('', '-', None):
            row['temp'] = round(float(temp), 1)
            updated += 1
    if not updated:
        return 0
    _write_history(rows)
    logger.info('批量补全 %d 条气温数据', updated)
    return updated


def update_temp(date: str, temp: float):
    """兼容旧调用：更新单日气温。"""
    return update_temperatures({date: temp})


def load() -> list:
    """读取全部历史数据，返回字典列表（最新日期在前）。"""
    rows = _read_history()
    for row in rows:
        for key in ('cost', 'rest', 'charge', 'temp'):
            val = row.get(key, '')
            row[key] = '-' if val in ('', '-') else float(val)
    rows.sort(key=lambda r: r['date'], reverse=True)
    return rows
