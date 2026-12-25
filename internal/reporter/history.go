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
		if len(date) == 5 {
			year := now.Year()
			if date[:2] > now.Format("01") {
				year--
			}
			date = fmt.Sprintf("%04d-%s", year, date)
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

func loadHistory(path string, now time.Time) ([]Row, []byte, error) {
	raw, e := os.ReadFile(path)
	if os.IsNotExist(e) {
		return nil, nil, nil
	}
	if e != nil {
		return nil, nil, e
	}
	rows, e := parseHistory(raw, now)
	if e == nil {
		return rows, raw, nil
	}
	backup, readErr := os.ReadFile(path + ".bak")
	if readErr != nil {
		return nil, nil, e
	}
	rows, e = parseHistory(backup, now)
	if e != nil {
		return nil, nil, e
	}
	if e = atomicWrite(path+".corrupt", raw); e != nil {
		return nil, nil, e
	}
	if e = atomicWrite(path, backup); e != nil {
		return nil, nil, e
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

func updateHistory(path string, now time.Time, latest []Row, temps map[string]float64) ([]Row, error) {
	old, raw, e := loadHistory(path, now)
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
		if r.Temp == nil {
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
