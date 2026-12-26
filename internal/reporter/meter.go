package reporter

import (
	"bytes"
	"errors"
	"golang.org/x/net/html"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"
)

const day = "2006-01-02"

type Row struct {
	Date                     string
	Rest, Cost, Charge, Temp *float64
	Days                     int
}

func ptr(n float64) *float64 { return &n }
func finite(n float64) bool  { return !math.IsNaN(n) && !math.IsInf(n, 0) }
func number(s string) (float64, bool) {
	n, e := strconv.ParseFloat(strings.ReplaceAll(strings.TrimSpace(s), ",", ""), 64)
	return n, e == nil && finite(n)
}

func dateIn(s string) string {
	for i := 0; i+10 <= len(s); i++ {
		if s[i+4] == '-' && s[i+7] == '-' {
			if strings.Trim(s[i:i+4]+s[i+5:i+7]+s[i+8:i+10], "0123456789") == "" {
				return s[i : i+10]
			}
		}
	}
	return ""
}

type reading struct{ rest, purchased float64 }

func parseTable(data []byte) ([]Row, error) {
	z := html.NewTokenizer(bytes.NewReader(data))
	var cells []string
	var cell strings.Builder
	active := false
	meter := map[string]reading{}
	for {
		kind := z.Next()
		if kind == html.ErrorToken {
			break
		}
		switch kind {
		case html.StartTagToken:
			name, _ := z.TagName()
			switch string(name) {
			case "tr":
				cells = nil
			case "th", "td":
				active = true
				cell.Reset()
			}
		case html.TextToken:
			if active {
				cell.Write(z.Text())
			}
		case html.EndTagToken:
			name, _ := z.TagName()
			switch string(name) {
			case "td", "th":
				if active {
					cells = append(cells, cell.String())
					active = false
				}
			case "tr":
				for i := 3; i < len(cells); i++ {
					d := dateIn(cells[i])
					if d == "" {
						continue
					}
					rest, r := number(cells[i-3])
					_, u := number(cells[i-2])
					p, b := number(cells[i-1])
					if _, err := time.Parse(day, d); err != nil && r && u && b {
						return nil, errors.New("抄表日期非法，已停止本次日报")
					}
					if r && u && b {
						meter[d] = reading{rest, p}
					}
					break
				}
			}
		}
	}
	if len(meter) == 0 {
		return nil, errors.New("查询页无有效抄表记录，请检查校园网及房间配置")
	}
	return calculate(meter), nil
}

func daysBetween(start, end string) int {
	a, _ := time.Parse(day, start)
	b, _ := time.Parse(day, end)
	return int((b.Unix() - a.Unix()) / 86400)
}

// Rows are newest first. The starting date owns the following interval.
func calculate(m map[string]reading) []Row {
	var dates []string
	for d := range m {
		dates = append(dates, d)
	}
	sort.Sort(sort.Reverse(sort.StringSlice(dates)))
	out := make([]Row, len(dates))
	for i, d := range dates {
		x := m[d]
		r := Row{Date: d, Rest: ptr(x.rest)}
		if i > 0 {
			next := m[dates[i-1]]
			r.Days = daysBetween(d, dates[i-1])
			charge := next.purchased - x.purchased
			if charge != 0 {
				r.Charge = ptr(charge)
			}
			r.Cost = ptr((x.rest - next.rest + charge) / float64(r.Days))
		}
		out[i] = r
	}
	return out
}

type forecast struct {
	Days, Lower, Upper int
	Rate               float64
}

func median(x []float64) float64 {
	sort.Float64s(x)
	return (x[(len(x)-1)/2] + x[len(x)/2]) / 2
}

func predict(rows []Row, reserve float64) *forecast {
	var rates []float64
	for _, r := range rows {
		if r.Cost != nil && *r.Cost > 0 {
			rates = append(rates, *r.Cost)
			if len(rates) == 3 {
				break
			}
		}
	}
	if len(rates) < 2 || rows[0].Rest == nil {
		return nil
	}
	rate := median(rates)
	for i, v := range rates {
		rates[i] = math.Abs(v - rate)
	}
	spread := max(1.4826*median(rates), 0.15*rate)
	usable := max(0, *rows[0].Rest-reserve)
	low := int(math.Floor(usable / (rate + spread)))
	high := max(low, int(math.Ceil(usable/max(0.1, rate-spread))))
	return &forecast{max(low, min(high, int(math.RoundToEven(usable/rate)))), low, high, rate}
}
