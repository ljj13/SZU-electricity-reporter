package reporter

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"
)

// Golden outputs captured from v1.1.2 processingData and predict_usage.
func TestPythonParity(t *testing.T) {
	f, e := os.Open("testdata/v1.jsonl")
	if e != nil {
		t.Fatal(e)
	}
	defer f.Close()
	scanner := bufio.NewScanner(f)
	n := 0
	for scanner.Scan() {
		var test struct {
			Raw        [][]any
			Costs      []float64
			Prediction []int
		}
		if e := json.Unmarshal(scanner.Bytes(), &test); e != nil {
			t.Fatal(e)
		}
		n++
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			var body strings.Builder
			for _, r := range test.Raw {
				fmt.Fprintf(&body, "<tr><td>room</td><td>%v</td><td>1,000</td><td>%v</td><td><b>%s</b> 00:00</td></tr>", r[1], r[2], r[0])
			}
			rows, e := parseTable([]byte(body.String()))
			if e != nil || len(rows) != len(test.Raw) {
				t.Fatal(e, rows)
			}
			for i, v := range test.Costs {
				if math.Abs(*rows[i+1].Cost-v) > 1e-9 {
					t.Fatal(rows[i+1], v)
				}
			}
			p := predict(rows, 20)
			if test.Prediction == nil {
				if p != nil {
					t.Fatal(p)
				}
				return
			}
			if p == nil || p.Days != test.Prediction[0] || p.Lower != test.Prediction[1] || p.Upper != test.Prediction[2] {
				t.Fatal(p, test.Prediction)
			}
		})
	}
	if n != 80 || scanner.Err() != nil {
		t.Fatal(n, scanner.Err())
	}
}

func TestHistory(t *testing.T) {
	now := time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)
	path := t.TempDir() + "/electricity_history.csv"
	legacy := []byte("date,cost,rest,charge,temp\r\n12-31,10,100,-,15\r\n2025-01-01,1,12,-,-\r\n")
	if err := os.WriteFile(path, legacy, 0600); err != nil {
		t.Fatal(err)
	}
	recent := calculate(map[string]reading{"2026-01-01": {90, 0}, "2026-01-02": {80, 0}})
	rows, e := updateHistory(path, now, recent, map[string]float64{"2026-01-01": 22})
	if e != nil || len(rows) != 4 || rows[3].Temp != nil || *rows[1].Temp != 22 || rows[2].Date != "2025-12-31" {
		t.Fatal(rows, e)
	}
	data, _ := os.ReadFile(path)
	if !bytes.Contains(data, []byte("interval_days")) {
		t.Fatal(string(data))
	}
	updateHistory(path, now, recent, nil)
	backup, _ := os.ReadFile(path + ".bak")
	if !bytes.Equal(backup, legacy) {
		t.Fatal("lost backup")
	}
	os.WriteFile(path, []byte("broken"), 0600)
	rows, _, e = loadHistory(path, now)
	if e != nil || len(rows) != 2 {
		t.Fatal(e)
	}
	bad, _ := os.ReadFile(path + ".corrupt")
	if string(bad) != "broken" {
		t.Fatal("missing corrupt copy")
	}
}

func TestCorruptCSV(t *testing.T) {
	for _, s := range []string{"", "bad", "date,rest,cost\n2025-01-01,NaN,2", "date,rest,cost\n2025-02-30,1,2", "date,rest,cost\n2025-01-01,10", "date,rest,cost,interval_days\n2025-01-01,2,1,-1"} {
		p := t.TempDir() + "/history.csv"
		os.WriteFile(p, []byte(s), 0600)
		if _, err := updateHistory(p, time.Now(), nil, nil); err == nil {
			t.Fatal(s)
		}
		b, _ := os.ReadFile(p)
		if string(b) != s {
			t.Fatal("overwritten")
		}
	}
}

func TestAnalysis(t *testing.T) {
	rows := calculate(map[string]reading{"2024-02-28": {100, 0}, "2024-03-02": {70, 0}, "2024-03-03": {60, 0}, "2024-03-04": {50, 0}})
	for i := range rows {
		rows[i].Temp = ptr(22)
	}
	s := analyze(rows)
	for _, want := range []string{"2024-02 累计用电 **20.0", "2024-03 累计用电 **30.0", "最近 5 天", "暂无法计算相关性", "周末"} {
		if !strings.Contains(s, want) {
			t.Fatal(s)
		}
	}
	for i := 1; i <= 3; i++ {
		rows[i].Temp = ptr(float64(20 + i*5))
		rows[i].Cost = ptr(float64(i))
	}
	if !strings.Contains(analyze(rows), "正相关") {
		t.Fatal(analyze(rows))
	}
	for _, cost := range []bool{true, false} {
		raw, e := url.QueryUnescape(strings.TrimPrefix(chart(rows, cost), "https://quickchart.io/chart?c="))
		if e != nil || !json.Valid([]byte(raw)) || cost && !strings.Contains(raw, "y-temp") {
			t.Fatal(e, raw)
		}
	}
}

func TestSingleAndDuplicate(t *testing.T) {
	if _, e := parseTable([]byte("<html>error</html>")); e == nil {
		t.Fatal("no data")
	}
	r, e := parseTable([]byte(strings.Repeat("<tr><td>5</td><td>6</td><td>7</td><td>2026-01-01</td></tr>", 2)))
	if e != nil || len(r) != 1 {
		t.Fatal(e)
	}
	title, body := message(defaults(), r, "")
	if !strings.Contains(title, "低于") || strings.Count(body, "quickchart.io") != 1 {
		t.Fatal(title, body)
	}
}
