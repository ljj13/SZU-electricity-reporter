package reporter

import (
	"bytes"
	"encoding/csv"
	"errors"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

var errUnsupportedDate = errors.New("不支持的历史日期格式，保留原文件")
var header = []string{"date", "cost", "rest", "charge", "temp", "interval_days"}

func parseHistory(raw []byte, now time.Time) ([]Row, error) {
	bad := errors.New("历史文件损坏")
	if !utf8.Valid(raw) {
		return nil, bad
	}
	records, e := csv.NewReader(bytes.NewReader(bytes.TrimPrefix(raw, []byte{239, 187, 191}))).ReadAll()
	if e != nil || len(records) < 2 {
		return nil, bad
	}
	columns := map[string]int{}
	for i, k := range records[0] {
		columns[k] = i
	}
	for _, k := range header[:3] {
		if _, ok := columns[k]; !ok {
			return nil, bad
		}
	}
	var rows []Row
	for _, record := range records[1:] {
		get := func(k string) string {
			if i, ok := columns[k]; ok {
				return strings.TrimSpace(record[i])
			}
			return ""
		}
		date := get("date")
		if len(date) > 10 && (date[10] == ' ' || date[10] == 'T') {
			if _, err := time.Parse(time.DateTime, date); err != nil {
				if _, err = time.Parse(time.RFC3339, date); err != nil {
					if _, err = time.Parse("2006-01-02T15:04:05", date); err != nil {
						return nil, errUnsupportedDate
					}
				}
			}
			date = date[:10]
		}
		if len(date) == 5 {
			year := now.Year()
			if date[:2] > now.Format("01") {
				year--
			}
			date = fmt.Sprintf("%04d-%s", year, date)
		}
		if len(date) != 10 && len(date) > 5 {
			return nil, errUnsupportedDate
		}
		if _, e = time.Parse(day, date); e != nil {
			return nil, bad
		}
		r := Row{Date: date}
		for k, target := range map[string]**float64{"cost": &r.Cost, "rest": &r.Rest, "charge": &r.Charge, "temp": &r.Temp} {
			v := get(k)
			if v == "" || v == "-" {
				continue
			}
			n, ok := number(v)
			if !ok {
				return nil, bad
			}
			*target = ptr(n)
		}
		if v := get("interval_days"); v != "" && v != "-" {
			r.Days, e = strconv.Atoi(v)
			if e != nil || r.Days < 1 || r.Days > daysBetween(date, "9999-12-31") {
				return nil, bad
			}
		}
		rows = append(rows, r)
	}
	return rows, nil
}

func loadHistory(path string, now time.Time, logf ...func(string, ...any)) ([]Row, []byte, error) {
	raw, e := os.ReadFile(path)
	if os.IsNotExist(e) {
		return nil, nil, nil
	}
	if e != nil {
		return nil, nil, e
	}
	rows, e := parseHistory(raw, now)
	if e == nil || errors.Is(e, errUnsupportedDate) {
		return rows, raw, e
	}
	backup, readErr := os.ReadFile(path + ".bak")
	if readErr != nil {
		return nil, nil, e
	}
	rows, e = parseHistory(backup, now)
	if e != nil {
		return nil, nil, e
	}
	corrupt := path + ".corrupt"
	if _, statErr := os.Stat(corrupt); !os.IsNotExist(statErr) {
		corrupt += "." + time.Now().Format("20060102-150405.000000000")
	}
	if e = atomicWrite(corrupt, raw); e != nil {
		return nil, nil, e
	}
	if e = atomicWrite(path, backup); e != nil {
		return nil, nil, e
	}
	if len(logf) > 0 {
		logf[0]("已恢复历史备份，原文件保存在 %s", corrupt)
	}
	return rows, backup, nil
}

func decimal(n *float64) string {
	if n == nil {
		return "-"
	}
	return strconv.FormatFloat(*n, 'f', -1, 64)
}

func encodeHistory(rows []Row) ([]byte, error) {
	var b bytes.Buffer
	w := csv.NewWriter(&b)
	w.UseCRLF = true
	w.Write(header)
	for _, r := range rows {
		span := ""
		if r.Days > 0 {
			span = strconv.Itoa(r.Days)
		}
		w.Write([]string{r.Date, decimal(r.Cost), decimal(r.Rest), decimal(r.Charge), decimal(r.Temp), span})
	}
	w.Flush()
	return b.Bytes(), w.Error()
}

func updateHistory(path string, now time.Time, latest []Row, temps map[string]float64, logf ...func(string, ...any)) ([]Row, error) {
	old, raw, e := loadHistory(path, now, logf...)
	if e != nil {
		return nil, e
	}
	index := map[string]Row{}
	for _, r := range old {
		index[r.Date] = r
	}
	for _, r := range latest {
		previous := index[r.Date]
		if r.Cost == nil {
			r.Cost = previous.Cost
			r.Charge = previous.Charge
			r.Days = previous.Days
		}
		if previous.Temp != nil {
			r.Temp = previous.Temp
		}
		index[r.Date] = r
	}
	rows := make([]Row, 0, len(index))
	for d, r := range index {
		if v, ok := temps[d]; ok && r.Temp == nil {
			r.Temp = ptr(v)
		}
		rows = append(rows, r)
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].Date > rows[j].Date })
	preserveIntervals(rows, old, latest)
	data, e := encodeHistory(rows)
	if e != nil {
		return rows, e
	}
	if bytes.Equal(data, raw) {
		return rows, nil
	}
	if _, e = parseHistory(data, now); e != nil {
		return rows, e
	}
	if len(raw) > 0 {
		if e = atomicWrite(path+".bak", raw); e != nil {
			return rows, e
		}
	}
	return rows, atomicWrite(path, data)
}

// Rows are newest first. A coarse reading must not replace one part of an
// already measured interval while leaving the other parts counted again.
func preserveIntervals(rows, old, latest []Row) {
	if len(old) == 0 {
		return
	}
	prior := make(map[string]Row, len(old))
	for _, r := range old {
		prior[r.Date] = r
	}
	positions := make(map[string]int, len(rows))
	for i, r := range rows {
		positions[r.Date] = i
	}
	for i, r := range latest {
		if i == 0 || r.Cost == nil || r.Days < 2 {
			continue
		}
		start, end := positions[r.Date], positions[latest[i-1].Date]
		if start <= end+1 {
			continue
		}
		remaining := *r.Cost * float64(r.Days)
		charge := 0.0
		if r.Charge != nil {
			charge = *r.Charge
		}
		var gaps []int
		missing := 0
		for j := start; j > end; j-- {
			part := &rows[j]
			span := daysBetween(part.Date, rows[j-1].Date)
			prev := prior[part.Date]
			part.Days = span
			if prev.Cost != nil && (prev.Days == span || prev.Days == 0) {
				part.Cost, part.Charge = prev.Cost, prev.Charge
				remaining -= *prev.Cost * float64(span)
				if prev.Charge != nil {
					charge -= *prev.Charge
				}
			} else {
				gaps = append(gaps, j)
				missing += span
			}
		}
		// Only distribute the unaccounted total, including any new recharge.
		for _, j := range gaps {
			rows[j].Cost = ptr(remaining / float64(missing))
			rows[j].Charge = nil
		}
		if len(gaps) > 0 && charge != 0 {
			rows[gaps[0]].Charge = ptr(charge)
		}
	}
}
