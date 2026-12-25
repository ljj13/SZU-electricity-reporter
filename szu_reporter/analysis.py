import datetime
import logging

import numpy as np
from szu_reporter import data_store

logger = logging.getLogger('electricity')


def _daily_rows(rows):
    """按区间起点分摊至下一次抄表前一天，旧 CSV 用相邻日期推算跨度。"""
    daily = []
    next_date = None
    for row in rows:  # 最新抄表在前，含尚未产生用量的末次读数
        try:
            start = datetime.date.fromisoformat(row['date'])
        except (TypeError, ValueError):
            continue
        gap = (next_date - start).days if next_date else None
        next_date = start
        if not isinstance(row.get('cost'), (int, float)):
            continue
        days = int(row.get('interval_days') or gap or 1)
        if gap is not None:
            days = min(days, gap)
        for offset in reversed(range(days)):
            day = start + datetime.timedelta(days=offset)
            daily.append(dict(row, date=day.isoformat(),
                              temp=row.get('temp') if offset == 0 else None))
    return daily


def analyze() -> str:
    """分析历史用电数据，返回格式化文本。"""
    valid = _daily_rows(data_store.load())
    if len(valid) < 3:
        return '（历史数据不足，暂无法分析）'

    lines = ['**用电规律分析**\n']

    # ── 周末 vs 工作日 ──
    weekday_costs = []
    weekend_costs = []
    for row in valid:
        try:
            dt = datetime.date.fromisoformat(row['date'])
            if dt.weekday() < 5:
                weekday_costs.append(row['cost'])
            else:
                weekend_costs.append(row['cost'])
        except (ValueError, AttributeError):
            continue

    if weekday_costs and weekend_costs:
        avg_wd = sum(weekday_costs) / len(weekday_costs)
        avg_we = sum(weekend_costs) / len(weekend_costs)
        diff = avg_we - avg_wd
        if diff > 1:
            lines.append(f'- 周末比工作日多用 **{diff:.1f}** 度/天（周末 {avg_we:.1f} vs 工作日 {avg_wd:.1f}）')
        elif diff < -1:
            lines.append(f'- 工作日比周末多用 **{-diff:.1f}** 度/天（工作日 {avg_wd:.1f} vs 周末 {avg_we:.1f}）')
        else:
            lines.append(f'- 周末与工作日用电接近（工作日 {avg_wd:.1f}，周末 {avg_we:.1f}）')

    # ── 最近 7 天均值 ──
    end = datetime.date.fromisoformat(valid[0]['date'])
    cutoff = (end - datetime.timedelta(days=6)).isoformat()
    recent = [row for row in valid[:7] if row['date'] >= cutoff]
    avg_7 = sum(r['cost'] for r in recent) / len(recent)
    lines.append(f'- 最近 {len(recent)} 天平均用电 **{avg_7:.1f}** 度/天')

    # ── 用电最高/最低日 ──
    max_row = max(valid, key=lambda r: r['cost'])
    min_row = min(valid, key=lambda r: r['cost'])
    lines.append(f'- 用电最高：{max_row["date"]}（{max_row["cost"]:.1f} 度）')
    lines.append(f'- 用电最低：{min_row["date"]}（{min_row["cost"]:.1f} 度）')

    # ── 月度汇总 ──
    monthly = {}
    for row in valid:
        try:
            dt = datetime.date.fromisoformat(row['date'])
            key = dt.strftime('%Y-%m')
            monthly[key] = monthly.get(key, 0) + row['cost']
        except (ValueError, AttributeError):
            continue

    if len(monthly) >= 2:
        months = sorted(monthly.items())
        cur_month = months[-1]
        prev_month = months[-2]
        lines.append(f'- {cur_month[0]} 累计用电 **{cur_month[1]:.1f}** 度，{prev_month[0]} 为 {prev_month[1]:.1f} 度')

    # ── 气温与用电相关性 ──
    temp_rows = [r for r in valid
                 if isinstance(r.get('temp'), (int, float)) and r['temp'] != '-']
    if len(temp_rows) >= 3:
        temps = np.array([r['temp'] for r in temp_rows], dtype=float)
        costs = np.array([r['cost'] for r in temp_rows], dtype=float)
        if np.ptp(temps) == 0 or np.ptp(costs) == 0:
            lines.append('- 气温或用电量无变化，暂无法计算相关性')
        else:
            corr = np.corrcoef(temps, costs)[0, 1]

            lines.append('')
            if corr > 0.3:
                lines.append(f'- 气温与用电正相关（r={corr:.2f}），气温越高用电越多')
            elif corr < -0.3:
                lines.append(f'- 气温与用电负相关（r={corr:.2f}），气温越高用电越少')
            else:
                lines.append(f'- 气温与用电相关性较弱（r={corr:.2f}）')

        # 高温 vs 凉爽日对比
        hot = [r for r in temp_rows if r['temp'] >= 30]
        cool = [r for r in temp_rows if r['temp'] < 25]
        if hot and cool:
            avg_hot = sum(r['cost'] for r in hot) / len(hot)
            avg_cool = sum(r['cost'] for r in cool) / len(cool)
            diff = avg_hot - avg_cool
            if diff > 1:
                lines.append(f'- 高温日（≥30°C）比凉爽日（<25°C）多用 **{diff:.1f}** 度/天（{avg_hot:.1f} vs {avg_cool:.1f}）')
            elif diff < -1:
                lines.append(f'- 凉爽日比高温日多用 **{-diff:.1f}** 度/天（{avg_cool:.1f} vs {avg_hot:.1f}）')

    return '\n'.join(lines)
