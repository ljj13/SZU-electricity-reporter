package reporter

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func writeFixture(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestLegacyTimestampsBeforeRecovery(t *testing.T) {
	a := fixture(t)
	p := a.path("electricity_history.csv")
	for _, ts := range []string{"2025-01-02 00:00:00", "2025-01-02T01:02:03", "2025-01-02T00:00:00+08:00"} {
		writeFixture(t, p, "date,cost,rest\n"+ts+",1,10\n")
		writeFixture(t, p+".bak", "date,cost,rest\n2025-01-01,1,11\n")
		h, _, err := loadHistory(p, time.Now())
		if err != nil || len(h) != 1 || h[0].Date != "2025-01-02" {
			t.Fatal(err, h)
		}
		if _, err := os.Stat(p + ".corrupt"); !os.IsNotExist(err) {
			t.Fatal("unexpected rollback")
		}
	}
	writeFixture(t, p, "date,cost,rest\n2025-01-02 unknown,1,10\n")
	if _, _, err := loadHistory(p, time.Now()); err == nil {
		t.Fatal("unrecognized format replaced")
	}
	writeFixture(t, p, "bad")
	writeFixture(t, p+".corrupt", "original")
	logged := false
	if _, _, err := loadHistory(p, time.Now(), func(string, ...any) { logged = true }); err != nil || !logged {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(p + ".corrupt"); string(b) != "original" {
		t.Fatal("lost previous recovery")
	}
}

func TestHistoryOverlapAndTemperature(t *testing.T) {
	for _, recharge := range []float64{0, 50} {
		for _, reverse := range []bool{false, true} {
			p := t.TempDir() + "/history.csv"
			m := map[string]reading{"2026-01-30": {100, 0}, "2026-01-31": {98, 0}, "2026-02-01": {90 + recharge, recharge}, "2026-02-02": {85 + recharge, recharge}}
			full := calculate(m)
			delete(m, "2026-01-31")
			coarse := calculate(m)
			if reverse {
				full, coarse = coarse, full
			}
			full[1].Temp = ptr(30)
			coarse[1].Temp = ptr(29)
			if _, err := updateHistory(p, time.Now(), full, nil); err != nil {
				t.Fatal(err)
			}
			h, err := updateHistory(p, time.Now(), coarse, nil)
			if err != nil || len(h) != 4 || *h[1].Temp != 30 || *h[2].Cost != 8 || *h[3].Cost != 2 || h[3].Days != 1 {
				t.Fatal(err, h)
			}
			if recharge > 0 && (h[2].Charge == nil || *h[2].Charge != recharge || h[3].Charge != nil) {
				t.Fatal("incorrect recharge")
			}
			for _, s := range []string{"2026-01 累计用电 **10.0", "2026-02 累计用电 **5.0", "最近 3 天平均用电 **5.0"} {
				if !strings.Contains(analyze(h), s) {
					t.Fatal(analyze(h))
				}
			}
		}
	}
}

func TestAmbiguousConfig(t *testing.T) {
	a := fixture(t)
	p := a.path("config.json")
	for _, fields := range []string{`"dry_run":true,"DRY_RUN":false`, `"DRY_RUN":false,"dry_run":true`, `"dry_run":true,"dry_run":false`, `"Room_Id":"2"`, `"SERVER_CHAN_KEY":"SCTfake"`} {
		writeFixture(t, p, `{"room_name":"x","room_id":"1","client":"a",`+fields+"}")
		if _, err := readConfig(p); err == nil {
			t.Fatal("accepted", fields)
		}
	}
}

func TestBadReadingNeverConfirms(t *testing.T) {
	good := "<tr><td>10</td><td>10</td><td>20</td><td>2025-02-28</td></tr>"
	for _, tail := range []string{strings.Replace(good, "02-28", "02-30", 1), strings.Repeat(" ", 8<<20)} {
		var other atomic.Int32
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/meter" {
				fmt.Fprint(w, good, tail)
				return
			}
			other.Add(1)
			fmt.Fprint(w, `{"code":0}`)
		}))
		a := fixture(t)
		a.urls = endpoints{s.URL + "/meter", s.URL + "/weather", s.URL + "/"}
		now := time.Now()
		err := a.run(t.Context(), now, false)
		s.Close()
		if err == nil || a.done(now.Format(day)) || other.Load() != 0 {
			t.Fatal("partial response processed", err)
		}
		if _, err = os.Stat(a.path("electricity_history.csv")); !os.IsNotExist(err) {
			t.Fatal("history changed")
		}
	}
}

func TestPushGatewayUncertainty(t *testing.T) {
	for _, code := range []int{408, 500, 502, 503, 504} {
		var count atomic.Int32
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { count.Add(1); w.WriteHeader(code) }))
		a := fixture(t)
		a.cfg.Proxy = s.URL
		a.cfg.PushRoute = "proxy,direct"
		a.cfg.Retries = 2
		a.urls.push = s.URL + "/"
		err := a.test(t.Context())
		s.Close()
		if err == nil || count.Load() != 1 || !strings.Contains(err.Error(), "不确定") {
			t.Fatal(code, err, count.Load())
		}
	}
}

func TestReportDetailsAndTime(t *testing.T) {
	h := []Row{{Date: "2026-01-05", Cost: ptr(1), Temp: ptr(20)}, {Date: "2026-01-04", Cost: ptr(9), Temp: ptr(31)}, {Date: "2026-01-03", Cost: ptr(9), Temp: ptr(32)}}
	for _, s := range []string{"周末比工作日多用 **8.0", "高温日比凉爽日多用 **8.0"} {
		if !strings.Contains(analyze(h), s) {
			t.Fatal(analyze(h))
		}
	}
	a := fixture(t)
	start := time.Now().Add(-48 * time.Hour)
	a.confirm(start, "ok")
	b, err := os.ReadFile(a.path(stateName))
	if err != nil || !a.done(start.Format(day)) || strings.Contains(string(b), start.Format(time.DateTime)) {
		t.Fatal(err, string(b))
	}
}

func TestOfflineCheckNeverRestores(t *testing.T) {
	a := fixture(t)
	t.Setenv("SZU_REPORTER_DIR", a.dir)
	p := a.path("electricity_history.csv")
	writeFixture(t, p, "bad")
	writeFixture(t, p+".bak", "date,cost,rest\n2025-01-01,1,11\n")
	if Main([]string{"--self-check"}) != 1 {
		t.Fatal("invalid history accepted")
	}
	if b, _ := os.ReadFile(p); string(b) != "bad" {
		t.Fatal("self-check changed file")
	}
}

func TestHistoryPartialCoverage(t *testing.T) {
	p := t.TempDir() + "/history.csv"
	first := calculate(map[string]reading{"2026-01-01": {100, 0}, "2026-01-02": {98, 0}})
	later := calculate(map[string]reading{"2026-01-01": {100, 0}, "2026-01-03": {140, 50}})
	if _, err := updateHistory(p, time.Now(), first, nil); err != nil {
		t.Fatal(err)
	}
	h, err := updateHistory(p, time.Now(), later, nil)
	if err != nil || len(h) != 3 || *h[1].Cost != 8 || *h[2].Cost != 2 || *h[1].Charge != 50 {
		t.Fatal(h, err)
	}
}
