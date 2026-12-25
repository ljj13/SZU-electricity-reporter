"""日耗换算与预测：处理缺日、乱序、充值和持续性用电上涨。"""

import datetime
import unittest

from szu_reporter import charts
import main


class ProcessingDataTests(unittest.TestCase):
    def test_multi_day_gap_is_recorded_as_daily_average(self):
        raw = [
            ['2026-12-17', 21.41, 0.0, 100.0],
            ['2026-12-20', 15.70, 0.0, 100.0],
        ]
        data = main.processingData(raw)

        self.assertEqual([row['date'] for row in data], ['2026-12-20', '2026-12-17'])
        self.assertEqual(data[0]['cost'], '-')
        self.assertAlmostEqual(data[1]['cost'], (21.41 - 15.70) / 3)
        self.assertAlmostEqual(data[1]['rest'], 21.41)
        self.assertEqual(data[1]['charge'], '-')

    def test_input_order_does_not_change_result(self):
        raw = [
            ['2026-12-17', 21.41, 0.0, 100.0],
            ['2026-12-15', 27.20, 0.0, 100.0],
            ['2026-12-20', 15.70, 0.0, 100.0],
        ]
        self.assertEqual(main.processingData(raw), main.processingData(list(reversed(raw))))

    def test_charge_is_added_to_period_cost_before_averaging(self):
        raw = [
            ['2026-12-10', 100.0, 0.0, 100.0],
            ['2026-12-11', 90.0, 0.0, 100.0],
            ['2026-12-14', 60.0, 0.0, 100.0],
            ['2026-12-15', 65.0, 0.0, 110.0],
        ]
        data = main.processingData(raw)
        by_date = {row['date']: row for row in data}

        self.assertEqual([row['date'] for row in data],
                         ['2026-12-15', '2026-12-14', '2026-12-11', '2026-12-10'])
        self.assertEqual(data[0]['cost'], '-')
        self.assertAlmostEqual(by_date['2026-12-14']['cost'], 5.0)
        self.assertAlmostEqual(by_date['2026-12-14']['charge'], 10.0)
        self.assertAlmostEqual(by_date['2026-12-14']['rest'], 60.0)
        self.assertAlmostEqual(by_date['2026-12-11']['cost'], 10.0)
        self.assertAlmostEqual(by_date['2026-12-10']['cost'], 10.0)

    def test_gap_across_year_boundary_uses_real_calendar_days(self):
        raw = [
            ['2026-12-30', 20.0, 0.0, 0.0],
            ['2027-01-02', 14.0, 0.0, 0.0],
        ]
        data = main.processingData(raw)
        self.assertEqual(data[1]['date'], '2026-12-30')
        self.assertAlmostEqual(data[1]['cost'], 2.0)

    def test_duplicate_date_keeps_last_record_without_negative_cost(self):
        raw = [
            ['2026-12-10', 100.0, 0.0, 0.0],
            ['2026-12-11', 80.0, 0.0, 0.0],
            ['2026-12-11', 90.0, 0.0, 0.0],
            ['2026-12-12', 85.0, 0.0, 0.0],
        ]
        data = main.processingData(raw)
        self.assertEqual([row['date'] for row in data], ['2026-12-12', '2026-12-11', '2026-12-10'])
        self.assertAlmostEqual(data[1]['cost'], 5.0)
        self.assertAlmostEqual(data[2]['cost'], 10.0)

    def test_single_and_empty_inputs(self):
        self.assertEqual(main.processingData([]), [])
        self.assertEqual(main.processingData([['2026-12-25', 8.29, 0.0, 0.0]]), [
            {'date': '2026-12-25', 'cost': '-', 'rest': 8.29, 'charge': '-'},
        ])

    def test_invalid_date_is_rejected_with_context(self):
        with self.assertRaisesRegex(ValueError, '日期格式非法'):
            main.processingData([['not-a-date', 10.0, 0.0, 0.0]])


def usage_rows(rates, start_rest):
    """按给定日耗序列构造 ISO 日期格式的、最新日期在前的记录。"""
    rows = []
    rest = float(start_rest)
    first_day = datetime.date(2026, 12, 1)
    rows.append({'date': first_day.isoformat(), 'rest': rest})
    for offset, rate in enumerate(rates, start=1):
        rest -= rate
        rows.append({
            'date': (first_day + datetime.timedelta(days=offset)).isoformat(),
            'rest': rest,
        })
    rows.reverse()
    return rows


class PredictionTests(unittest.TestCase):
    def test_charges_do_not_reduce_predicted_usage(self):
        data = main.processingData([
            ['2025-01-01', 100, 0, 0],
            ['2025-01-02', 98, 0, 8],
            ['2025-01-03', 96, 0, 16],
            ['2025-01-04', 86, 0, 16],
        ])
        prediction = charts.predict_usage(data)
        self.assertEqual(prediction.daily_usage, 10)
        self.assertEqual(prediction.days, 9)

    def test_sustained_rise_is_kept_as_new_usage_level(self):
        prediction = charts.predict_usage(
            usage_rows([5, 5, 5, 5, 5, 20, 20], start_rest=225), reserve=20)

        self.assertIsNotNone(prediction)
        self.assertEqual(prediction.daily_usage, 20.0)
        self.assertEqual(prediction.days, 7)
        self.assertEqual(prediction.lower_days, 6)
        self.assertEqual(prediction.upper_days, 9)
        self.assertEqual(prediction.sample_days, 3)

    def test_single_isolated_spike_does_not_distort_forecast(self):
        prediction = charts.predict_usage(
            usage_rows([5, 5, 5, 5, 5, 5, 20], start_rest=200), reserve=20)

        self.assertIsNotNone(prediction)
        self.assertEqual(prediction.daily_usage, 5.0)
        self.assertGreater(prediction.days, 20)
        self.assertLess(prediction.days, 30)

    def test_prediction_needs_at_least_two_rates(self):
        self.assertIsNone(charts.predict_usage(usage_rows([5], start_rest=100)))
        self.assertIsNone(charts.predict_usage([]))


class ChartGuardTests(unittest.TestCase):
    def test_empty_range_and_missing_cost_return_none(self):
        self.assertIsNone(charts._calc_range([]))
        self.assertIsNone(charts.build_cost_chart_url([]))
        self.assertIsNone(charts.build_cost_chart_url([
            {'date': '12-25', 'cost': '-', 'rest': 8.29, 'temp': '-'},
        ]))

    def test_single_rest_point_still_builds_chart(self):
        url = charts.build_rest_chart_url([
            {'date': '12-25', 'cost': '-', 'rest': 8.29, 'temp': '-'},
        ])
        self.assertTrue(url.startswith(charts.QUICKCHART_BASE))


if __name__ == '__main__':
    unittest.main()
