"""采集抄表记录、计算日耗、补充分析并发送日报。"""
import datetime
import logging
import math

import requests

from szu_reporter import analysis
from szu_reporter import buildings
from szu_reporter import crawler
from szu_reporter import data_store
from szu_reporter import net_egress
from szu_reporter import sc_sender
from szu_reporter import weather

logger = logging.getLogger('electricity')


def egress_options(config: dict) -> dict:
    """从配置中提取网络出口参数，供各模块使用。"""
    return {
        'server_chan_egress': config.get('server_chan_egress', net_egress.DEFAULT_SPEC),
        'weather_egress': config.get('weather_egress', net_egress.DEFAULT_SPEC),
        'proxy_url': config.get('proxy_url', net_egress.DEFAULT_PROXY_URL),
        'proxy_fallback_url': config.get('proxy_fallback_url',
                                         net_egress.DEFAULT_FALLBACK_PROXY_URL),
        'push_retries': config.get('push_retries', net_egress.DEFAULT_RETRIES),
        'push_timeout': config.get('push_timeout', net_egress.DEFAULT_READ_TIMEOUT),
    }


def log_egress_summary(config: dict):
    opts = egress_options(config)
    logger.info('网络出口：内网=direct(强制) | Server酱=%s | 天气=%s',
                net_egress.describe(opts['server_chan_egress'], opts['proxy_url'],
                                    opts['proxy_fallback_url']),
                net_egress.describe(opts['weather_egress'], opts['proxy_url'],
                                    opts['proxy_fallback_url']))


def run_report(config: dict, record_error):
    """执行一次电量查询 + 推送，带异常保护，不会因单次失败退出整个程序。"""
    try:
        room_name = config['room_name']
        room_id = config['room_id']
        client = config['client']
        opts = egress_options(config)

        building = buildings.get_building_name(room_id)
        interval_day = config['interval_day']
        sc_key = config.get('server_chan_key', '')
        dry_run = config.get('dry_run', False)
        low_power_threshold = config.get('low_power_threshold')

        if room_name == '' or room_id == '':
            message = '未配置 config.json 中的 room_name / room_id'
            logger.error(message)
            record_error(message)
            return False

        # 获得数据（校园内网强制直连）
        logger.info('开始爬取电量数据...')
        table_data = crawler.crawlData(client, room_name, room_id, interval_day)
        if len(table_data) == 0:
            message = '爬取数据失败，请检查是否能访问电费查询网站 http://192.168.84.3:9090/cgcSims/'
            logger.error(message)
            record_error(message)
            return False
        logger.info('爬取数据结束，共 %d 条记录', len(table_data))

        # 处理数据
        data = processingData(table_data)
        logger.info('数据处理结束')

        # 在控制台格式化输出
        printData(data)

        # 保存到 CSV（失败只告警，不影响推送）
        try:
            data_store.save(data)
        except Exception:
            logger.warning('CSV 写入失败，已跳过（不影响电费推送）', exc_info=True)

        # 天气为可选增强项：任何失败都不得阻止推送
        temp_map = {}
        try:
            temp_map = weather.fetch_temperature(
                past_days=interval_day, forecast_days=1,
                egress=opts['weather_egress'],
                proxy_url=opts['proxy_url'],
                fallback_proxy_url=opts['proxy_fallback_url'],
                timeout=opts['push_timeout'])
            data_store.update_temperatures(temp_map)
        except Exception:
            logger.warning('气温数据处理异常，已跳过（不影响电费推送）', exc_info=True)
        for row in data:
            if row['date'] in temp_map:
                row['temp'] = temp_map[row['date']]
        logger.info('气温数据更新完成')

        # 用电规律分析（同样不阻断推送）
        try:
            analysis_text = analysis.analyze()
        except Exception:
            logger.warning('用电规律分析失败，已省略该段（不影响电费推送）', exc_info=True)
            analysis_text = ''
        logger.info('分析完成')

        location = f'{building}{room_name}' if building else room_name
        describe = f'{location}电量查询'

        if dry_run:
            logger.info('dry_run=true，已跳过微信推送')
            return {
                'ok': True,
                'update_state': False,
                'title': 'dry_run，未发送微信',
                'location': location,
            }
        elif sc_key:
            send_msg = sc_sender.handle(
                data, describe, analysis_text,
                low_power_threshold=low_power_threshold)
            try:
                sent = sc_sender.send(
                    key_url=sc_key, data=send_msg,
                    egress=opts['server_chan_egress'],
                    proxy_url=opts['proxy_url'],
                    fallback_proxy_url=opts['proxy_fallback_url'],
                    retries=opts['push_retries'],
                    timeout=opts['push_timeout'])
            except requests.RequestException as exc:
                message = '推送网络失败：所有出口均不可用 (%s)' % net_egress.short_error(exc)
                logger.error(message)
                record_error(message, exc)
                return False
            if not sent:
                record_error('Server酱推送失败，请查看 electricity.log')
                return False
            logger.info('已发送至微信')
            return {
                'ok': True,
                'title': send_msg.get('text', ''),
                'location': location,
            }
        else:
            logger.info('未配置 server_chan_key，跳过微信推送')
            return {
                'ok': True,
                'update_state': False,
                'title': '未配置 server_chan_key，未发送微信',
                'location': location,
            }

    except Exception as exc:
        logger.exception('任务执行异常')
        record_error('任务执行异常', exc)
        return False


# ── 数据处理（相邻抄表区间折算为日均用电量） ─────────────
def processingData(table_data: list):
    """把抄表记录换算成日耗，返回最新日期在前的列表。

    相邻两条抄表记录可能相隔多天（中间日期缺失）。此时 `cost` 记录该
    区间的日均用电量，而不是把整个区间的耗电全部归到起始日。输入会先
    按日期排序，重复日期保留最后一条记录。
    """
    if not table_data:
        return []

    rows_by_date = {}
    for raw in table_data:
        if len(raw) < 4:
            raise ValueError(f'电量数据列数不足: {raw!r}')
        raw_date = str(raw[0]).strip()
        try:
            date = datetime.date.fromisoformat(raw_date[:10])
        except ValueError as exc:
            raise ValueError(f'电量数据日期格式非法: {raw_date!r}') from exc
        try:
            rest = float(raw[1])
            purchased = float(raw[3])
        except (TypeError, ValueError) as exc:
            raise ValueError(f'电量数据数值格式非法: {raw!r}') from exc
        if not math.isfinite(rest) or not math.isfinite(purchased):
            raise ValueError(f'电量数据包含非有限数值: {raw!r}')
        if date in rows_by_date:
            logger.warning('电量数据存在重复日期 %s，保留最后一条记录', date)
        rows_by_date[date] = (rest, purchased)

    ordered = sorted(rows_by_date.items())
    data = []
    for (date, (rest, purchased)), (next_date, (next_rest, next_purchased)) in zip(
            ordered, ordered[1:]):
        elapsed_days = (next_date - date).days
        charge = next_purchased - purchased
        total_cost = rest - next_rest
        if charge != 0:
            total_cost += charge
        data.append({
            'date': date.isoformat(),
            'cost': total_cost / elapsed_days,
            'interval_days': elapsed_days,
            'rest': rest,
            'charge': charge if charge != 0 else '-',
        })
        if elapsed_days > 1:
            logger.info('%s 至 %s 相隔 %d 天，用电按日均 %.2f 度记录',
                        date, next_date, elapsed_days, total_cost / elapsed_days)

    last_date, (last_rest, _) = ordered[-1]
    data.append({
        'date': last_date.isoformat(),
        'cost': '-',
        'rest': last_rest,
        'charge': '-',
    })

    data.reverse()
    return data


# ── 控制台输出（原逻辑不变） ─────────────────────────────
def printData(data: list):
    header = f"{'日期':<8}{'用电':<8}{'剩余':<8}{'充电':<8}"
    logger.info(header)
    for row in data:
        parts = []
        for datum in ('date', 'cost', 'rest', 'charge'):
            value = row[datum]
            if isinstance(value, float):
                parts.append(f'{value:<12.2f}')
            else:
                parts.append(f'{str(value):<12}')
        logger.info(''.join(parts))
