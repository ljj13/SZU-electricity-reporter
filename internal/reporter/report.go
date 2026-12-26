package reporter

import (
	"encoding/json"
	"fmt"
	"math"
	"net/url"
	"sort"
	"strings"
	"time"
)

type group struct {
	sum float64
	n   int
}

func (g *group) add(x float64) { g.n++; g.sum += x }
func (g group) mean() float64  { return g.sum / float64(g.n) }

func analyze(rows []Row) string {
	var wd, we, recent, hot, cool group
	months := map[string]float64{}
	var dates []string
	var oldest time.Time
	var peakDate, minDate string
	peak, low := math.Inf(-1), math.Inf(1)
	var count int
	var avgX, avgY, xx, yy, xy float64
	var pairs float64
	for i, r := range rows {
		if r.Cost == nil {
			continue
		}
		cost := *r.Cost
		start, _ := time.Parse(day, r.Date)
		span := r.Days
		if i > 0 {
			gap := daysBetween(r.Date, rows[i-1].Date)
			if span == 0 || span > gap {
				span = gap
			}
		} else if span == 0 {
			span = 1
		}
		for j := span - 1; j >= 0; j-- {
			d := start.AddDate(0, 0, j)
			if count == 0 {
				oldest = d.AddDate(0, 0, -6)
			}
			count++
			if !d.Before(oldest) {
				recent.add(cost)
			}
			if d.Weekday() == time.Saturday || d.Weekday() == time.Sunday {
				we.add(cost)
			} else {
				wd.add(cost)
			}
			if cost > peak {
				peak = cost
				peakDate = d.Format(day)
			}
			if cost < low {
				low = cost
				minDate = d.Format(day)
			}
			month := d.Format("2006-01")
			if _, ok := months[month]; !ok {
				dates = append(dates, month)
			}
			months[month] += cost
		}
		// Match measured temperature only to its actual date.
		if r.Temp != nil && span > 0 {
			x := *r.Temp
			pairs++
			dx, dy := x-avgX, cost-avgY
			avgX += dx / pairs
			avgY += dy / pairs
			xx += dx * (x - avgX)
			yy += dy * (cost - avgY)
			xy += dx * (cost - avgY)
			if x >= 30 {
				hot.add(cost)
			} else if x < 25 {
				cool.add(cost)
			}
		}
	}
	if count < 3 {
		return "（历史数据不足，暂无法分析）"
	}
	var b strings.Builder
	b.WriteString("**用电规律分析**\n\n")
	if we.n*wd.n != 0 {
		compare(&b, "周末", "工作日", we.mean(), wd.mean())
		fmt.Fprintf(&b, "- 周末 %.1f 度/天，工作日 %.1f 度/天\n", we.mean(), wd.mean())
	}
	fmt.Fprintf(&b, "- 最近 %d 天平均用电 **%.1f** 度/天\n- 用电最高：%s（%.1f 度）\n- 用电最低：%s（%.1f 度）\n", recent.n, recent.mean(), peakDate, peak, minDate, low)
	sort.Sort(sort.Reverse(sort.StringSlice(dates)))
	for _, d := range dates[:min(2, len(dates))] {
		fmt.Fprintf(&b, "- %s 累计用电 **%.1f** 度\n", d, months[d])
	}
	if pairs >= 3 {
		if xx > 0 && yy > 0 {
			r := xy / math.Sqrt(xx*yy)
			text := "相关性较弱"
			if r > 0.3 {
				text = "正相关"
			} else if r < -0.3 {
				text = "负相关"
			}
			fmt.Fprintf(&b, "- 气温与用电%s（r=%.2f）\n", text, r)
		} else {
			b.WriteString("- 气温或用电量无变化，暂无法计算相关性\n")
		}
		if hot.n*cool.n > 0 {
			compare(&b, "高温日", "凉爽日", hot.mean(), cool.mean())
			fmt.Fprintf(&b, "- 高温日（≥30°C）%.1f 度/天，凉爽日（<25°C）%.1f 度/天\n", hot.mean(), cool.mean())
		}
	}
	return b.String()
}

type object = map[string]any

func chart(rows []Row, cost bool) string {
	var labels []string
	var values []float64
	var temps []*float64
	lo, hi := math.Inf(1), math.Inf(-1)
	label, title, color, pad := "剩余电量(度)", "剩余电量趋势", "#4FC3F7", 0.2
	if cost {
		label, title, color, pad = "用电量(度)", "每日用电量与气温", "#FF7043", 0.1
	}
	for i := len(rows) - 1; i >= 0; i-- {
		r := rows[i]
		v := r.Rest
		if cost {
			v = r.Cost
		}
		if v == nil {
			continue
		}
		labels = append(labels, r.Date[5:])
		values = append(values, *v)
		temps = append(temps, r.Temp)
		lo = min(lo, *v)
		hi = max(hi, *v)
	}
	if len(values) == 0 {
		return ""
	}
	delta := (hi - lo) * pad
	if delta == 0 {
		delta = 10
	}
	sets := []object{{"label": label, "data": values, "borderColor": color, "backgroundColor": color + "33", "fill": true, "yAxisID": "power", "pointRadius": 4, "tension": 0.3}}
	axes := []object{{"id": "power", "position": "left", "ticks": object{"min": min(lo, max(0, lo-delta)), "max": hi + delta}}}
	if cost {
		sets = append(sets, object{"label": "气温(°C)", "data": temps, "borderColor": "#66BB6A", "fill": false, "yAxisID": "y-temp", "borderDash": []int{5, 5}})
		axes = append(axes, object{"id": "y-temp", "position": "right", "gridLines": object{"drawOnChartArea": false}})
	}
	data, _ := json.Marshal(object{"type": "line", "data": object{"labels": labels, "datasets": sets}, "options": object{"title": object{"display": true, "text": title}, "scales": object{"yAxes": axes}}})
	return "https://quickchart.io/chart?c=" + strings.ReplaceAll(url.QueryEscape(string(data)), "+", "%20")
}

func display(v *float64) string {
	if v == nil {
		return "-"
	}
	return fmt.Sprintf("%.2f", *v)
}

func message(c Config, rows []Row, analysis string) (string, string) {
	title := "暂无法预测充值时间"
	detail := "有效日耗数据不足"
	if *rows[0].Rest <= c.Threshold {
		title = fmt.Sprintf("剩余电量 %.2f 度，低于 %g 度阈值", *rows[0].Rest, c.Threshold)
		detail = "电量偏低，请尽快充值。"
	} else if p := predict(rows, c.Threshold); p != nil {
		title = fmt.Sprintf("预计还有 %d 天需要充值电费", p.Days)
		if p.Days == 0 {
			title = "电量即将进入充值阈值，请尽快充值"
		}
		detail = fmt.Sprintf("每天约 %.1f 度，合理范围 %d～%d 天。", p.Rate, p.Lower, p.Upper)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s%s电量查询\n\n**%s**\n\n%s\n\n", buildings[c.Building], c.Room, title, detail)
	for i, label := range []string{"剩余电量趋势", "每日用电量与气温"} {
		if u := chart(rows, i == 1); u != "" {
			fmt.Fprintf(&b, "**%s**\n\n![%s](%s)\n\n", label, label, u)
		}
	}
	b.WriteString(analysis + "\n\n| 日期 | 温度 | 用电 | 剩余 | 充电 |\n| :---: | :---: | :---: | :---: | :---: |\n")
	for _, r := range rows {
		fmt.Fprintf(&b, "| %s | %s | %s | %s | %s |\n", r.Date[5:], display(r.Temp), display(r.Cost), display(r.Rest), display(r.Charge))
	}
	return title, b.String()
}

func compare(b *strings.Builder, left, right string, x, y float64) {
	if x < y {
		left, right, x, y = right, left, y, x
	}
	if x-y > 1 {
		fmt.Fprintf(b, "- %s比%s多用 **%.1f** 度/天\n", left, right, x-y)
	} else {
		fmt.Fprintf(b, "- %s与%s用电接近\n", left, right)
	}
}
