package reporter

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func fixture(t *testing.T) *app {
	c := defaults()
	c.Building = "8092"
	c.Client = "10.0.0.1"
	c.Room = "101"
	c.Key = "SCTfakeSecret"
	c.PushRoute = "direct"
	c.WeatherRoute = "direct"
	c.Retries = 1
	return &app{dir: t.TempDir(), cfg: c, log: log.New(io.Discard, "", 0)}
}

func TestConfig(t *testing.T) {
	a := fixture(t)
	p := a.path("config.json")
	for key, values := range map[string][]string{
		"room_name": {`""`, "null", "true", "123", `" "`}, "room_id": {"null", "123", `""`}, "client": {"null", `""`, "3"},
		"interval_day": {"-1", "null", "true", "0", "1.2", `"14"`}, "remind_time": {"-1", "24", "null", "true", "1.5"},
		"server_chan_key": {"true", "null", "42", `"bad"`}, "low_power_threshold": {"false", "0", "-1", "null", "1e999"},
		"push_retries": {"-1", "0", "6", "true", "null"}, "push_timeout": {"0", "121", "true", "null"},
		"remind_daily": {"1", `"true"`, "null"}, "dry_run": {"null", "1", `"false"`},
		"weather_egress": {`""`, `"bad"`, "null"}, "server_chan_egress": {`"direct,wrong"`, "[]", "false"},
		"proxy_url": {`"bad"`, "12", "[]"}, "proxy_fallback_url": {`"bad"`, "12", "[]"},
	} {
		for _, v := range values {
			t.Run(key+v, func(t *testing.T) {
				raw := fmt.Sprintf(`{"room_name":"a","room_id":"8092","client":"10.0.0.1","%s":%s}`, key, v)
				os.WriteFile(p, []byte(raw), 0600)
				if c, e := readConfig(p); e == nil && c.validate() == nil {
					t.Fatal("accepted invalid config")
				}
			})
		}
	}
	for _, bad := range []string{"null", "[]", "{", string([]byte{255}), `{"client":12,}`} {
		os.WriteFile(p, []byte(bad), 0600)
		if _, e := readConfig(p); e == nil {
			t.Fatal(bad)
		}
	}
	os.WriteFile(p, []byte(`{ // legacy
 "room_name":"101","room_id":"8092","client":"abc","proxy_url":"http://a:b@host:83","custom":"a\"//b","city":"x","proxy_fallback_url":null
 }`), 0600)
	c, e := readConfig(p)
	if e != nil || c.validate() != nil || c.Hour != 9 || c.Interval != 14 || c.Proxy != "http://a:b@host:83" {
		t.Fatal(e, c)
	}
	if e = c.save(p); e != nil {
		t.Fatal(e)
	}
	c, e = readConfig(p)
	if e != nil || c.Fallback != "" || c.extra["city"] != nil || string(c.extra["custom"]) != `"a\"//b"` {
		t.Fatal(e, c.extra)
	}
}

func TestReport(t *testing.T) {
	var pushes, reads atomic.Int32
	var fail atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/campus":
			reads.Add(1)
			if r.FormValue("roomId") != "8092" || r.FormValue("beginTime") != "2025-12-20" {
				t.Error("campus query")
			}
			for i := 0; i < 4; i++ {
				fmt.Fprintf(w, "<tr><td>%d</td><td>1</td><td>%d</td><td>2025-12-%d</td></tr>", 100-2*i, 8*i, 28+i)
			}
		case "/weather":
			fmt.Fprint(w, `{"daily":{"time":["2025-12-31"],"temperature_2m_max":[30.5]}}`)
		case "/SCTfakeSecret.send":
			pushes.Add(1)
			if fail.Load() {
				fmt.Fprint(w, `{"code":1,"message":"SCTfakeSecret"}`)
				return
			}
			if r.FormValue("title") != "预计还有 7 天需要充值电费" || !strings.Contains(r.FormValue("desp"), "12-31 | 30.50") {
				t.Error(r.FormValue("title"))
			}
			fmt.Fprint(w, `{"code":0}`)
		default:
			t.Error("unknown endpoint")
		}
	}))
	defer server.Close()
	a := fixture(t)
	a.urls = endpoints{server.URL + "/campus", server.URL + "/weather", server.URL + "/"}
	now := time.Date(2026, 1, 2, 9, 0, 0, 0, time.Local)
	ctx := context.Background()
	fail.Store(true)
	if e := a.run(ctx, now, false); e == nil || a.done(now.Format(day)) || strings.Contains(e.Error(), a.cfg.Key) {
		t.Fatal(e)
	}
	fail.Store(false)
	if e := a.run(ctx, now, false); e != nil {
		t.Fatal(e)
	}
	p := a.path(stateName)
	before, _ := os.ReadFile(p)
	if !bytes.Contains(before, []byte("冬筑101")) {
		t.Fatal(string(before))
	}
	a.last = ""
	if e := a.run(ctx, now, false); e != nil || pushes.Load() != 2 || reads.Load() != 2 {
		t.Fatal(e)
	}
	a.cfg.Dry = true
	if e := a.run(ctx, now, false); e != nil || pushes.Load() != 2 || reads.Load() != 3 {
		t.Fatal(e)
	}
	after, _ := os.ReadFile(p)
	if !bytes.Equal(before, after) {
		t.Fatal("dry run changed state")
	}
	a.cfg.Dry = false
	if e := a.run(ctx, now, true); e != nil || pushes.Load() != 3 {
		t.Fatal(e)
	}
}

func TestLegacyState(t *testing.T) {
	a := fixture(t)
	p := a.path(stateName)
	date := "2026-01-02"
	for _, s := range []string{date, `{"date":"2026-01-02","sent_at":"...","ok":true}`} {
		os.WriteFile(p, []byte(s), 0600)
		if !a.done(date) || a.done("2026-01-03") {
			t.Fatal(s)
		}
	}
	os.WriteFile(p, []byte{255}, 0600)
	if a.done(date) {
		t.Fatal("invalid state")
	}
	now, _ := time.Parse(day, date)
	a.confirm(now, "title")
	a.last = ""
	os.WriteFile(p, []byte("{"), 0600)
	if !a.done(date) {
		t.Fatal("lost receipt")
	}
	a.dir = a.path("missing")
	a.confirm(now, "test")
	if !a.done(date) {
		t.Fatal("lost memory receipt")
	}
}

func TestCLI(t *testing.T) {
	a := fixture(t)
	t.Setenv("SZU_REPORTER_DIR", a.dir)
	for _, args := range [][]string{{"--once", "--quiet"}, {"--test-push", "--dry-run"}, {"--unknown"}} {
		if Main(args) != 2 {
			t.Fatal(args)
		}
	}
	a.cfg.Dry = true
	a.cfg.save(a.path("config.json"))
	if Main([]string{"--test-push", "--quiet"}) != 2 {
		t.Fatal("dry")
	}
	a.cfg.Dry = false
	a.cfg.save(a.path("config.json"))
	a.confirm(time.Now(), "test")
	if Main([]string{"--once", "--quiet"}) != 0 {
		t.Fatal("skip")
	}
	f, e := os.OpenFile(a.path(".electricity.lock"), os.O_RDWR, 0600)
	if e != nil {
		t.Fatal(e)
	}
	defer f.Close()
	if busy, e := tryLock(f); busy || e != nil {
		t.Fatal(busy, e)
	}
	if Main([]string{"--quiet", "--test-push", "--once"}) != 0 {
		t.Fatal("lock")
	}
}

func TestSchedule(t *testing.T) {
	for i := 0; i < 24; i++ {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			now := time.Date(2024, 12, 31, i, 0, 0, 0, time.UTC)
			d := nextRun(now, 9)
			if !d.After(now) || d.Hour() != 9 || (i >= 9) != (d.Year() == 2025) {
				t.Fatal(d)
			}
		})
	}
}

func TestRetrySemantics(t *testing.T) {
	for _, code := range []int{400, 401, 403, 404, 408, 425, 429, 500, 502, 503} {
		t.Run(fmt.Sprint(code), func(t *testing.T) {
			var calls atomic.Int32
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1); w.WriteHeader(code) }))
			defer s.Close()
			a := fixture(t)
			a.cfg.Proxy = s.URL
			_, e := a.request(context.Background(), query{endpoint: s.URL, route: "proxy,proxy,direct", tries: 1})
			want := int32(1)
			if code >= 500 || code == 408 || code == 425 || code == 429 {
				want = 2
			}
			if e == nil || calls.Load() != want {
				t.Fatal(e, calls.Load())
			}
		})
	}
}

func TestLostResponseAndSecrets(t *testing.T) {
	a := fixture(t)
	var logs bytes.Buffer
	a.log = log.New(&logs, "", 0)
	var calls atomic.Int32
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		conn, _, _ := w.(http.Hijacker).Hijack()
		conn.Close()
	}))
	defer s.Close()
	a.cfg.Proxy = strings.Replace(s.URL, "http://", "http://user:secretpw@", 1)
	a.cfg.PushRoute = "proxy,direct"
	a.urls.push = s.URL + "/"
	err := a.test(context.Background())
	if err == nil || calls.Load() != 1 || strings.Contains(logs.String()+err.Error(), "secretpw") || strings.Contains(logs.String()+err.Error(), a.cfg.Key) {
		t.Fatal(err, logs.String(), calls.Load())
	}
}

func TestLegacyURL(t *testing.T) {
	a := fixture(t)
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/legacy.send" || !strings.Contains(r.FormValue("title"), "测试") {
			t.Error("legacy URL")
		}
		fmt.Fprint(w, `{"code":0}`)
	}))
	defer s.Close()
	a.urls.push = s.URL + "/"
	a.cfg.Key = "https://sc.ftqq.com/legacy.send"
	if e := a.test(context.Background()); e != nil {
		t.Fatal(e)
	}
	if _, e := os.Stat(filepath.Join(a.dir, stateName)); !os.IsNotExist(e) {
		t.Fatal("test wrote state")
	}
}

func TestPreviewHonorsDryRun(t *testing.T) {
	a := fixture(t)
	edited := a.cfg
	edited.Room = "999"
	for _, cliDry := range []bool{true, false} {
		edited.Dry = !cliDry
		err := a.previewPush(t.Context(), cliDry)(edited)
		if err == nil || !strings.Contains(err.Error(), "演练模式") || a.cfg.Room == edited.Room || a.cfg.Dry {
			t.Fatalf("dry-run preview changed running settings or attempted push: %v", err)
		}
	}
}
