package reporter

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
)

const Version = "2.0.1"

var errCancelled = errors.New("已取消配置")

const stateName = "last_success_date.txt"

type app struct {
	dir  string
	cfg  Config
	log  *log.Logger
	urls endpoints
	last string
}

func (a *app) path(name string) string { return filepath.Join(a.dir, name) }
func (a *app) done(date string) bool {
	if a.last == date {
		return true
	}
	for _, name := range []string{stateName, stateName + ".receipt"} {
		b, e := os.ReadFile(a.path(name))
		if e != nil {
			continue
		}
		var s struct{ Date string }
		if strings.TrimSpace(string(b)) == date || json.Unmarshal(b, &s) == nil && s.Date == date {
			return true
		}
	}
	return false
}

func (a *app) confirm(now time.Time, title string) {
	date := now.Format(day)
	a.last = date
	data, _ := json.MarshalIndent(object{"date": date, "ok": true, "sent_at": time.Now().In(now.Location()).Format(time.DateTime), "location": buildings[a.cfg.Building] + a.cfg.Room, "title": title}, "", "  ")
	r := atomicWrite(a.path(stateName+".receipt"), []byte(date+"\n"))
	s := atomicWrite(a.path(stateName), append(data, '\n'))
	if r != nil || s != nil {
		a.log.Print("推送成功，但状态记录写入不完整，请检查磁盘和权限")
	}
	if r != nil && s != nil {
		a.record(errors.New("推送成功但状态无法保存，重启后可能重复推送"))
		return
	}
	os.Rename(a.path("last_error.txt"), a.path("last_error.resolved.txt"))
}

func (a *app) record(e error) {
	a.log.Print(e)
	if err := atomicWrite(a.path("last_error.txt"), []byte("time: "+time.Now().Format(time.DateTime)+"\nerror: "+e.Error()+"\n")); err != nil {
		a.log.Print("错误记录无法写入")
	}
}

func (a *app) run(ctx context.Context, now time.Time, force bool) error {
	c := a.cfg
	if !c.Dry && !force && a.done(now.Format(day)) {
		a.log.Print("今日已成功推送，跳过")
		return nil
	}
	rows, e := a.crawl(ctx, now)
	if e != nil {
		return fmt.Errorf("电量查询失败: %w", e)
	}
	temps := a.temperatures(ctx)
	for i, r := range rows {
		if t, ok := temps[r.Date]; ok {
			rows[i].Temp = ptr(t)
		}
		a.log.Printf("%s 用电 %s 剩余 %s 充值 %s", r.Date, display(r.Cost), display(r.Rest), display(r.Charge))
	}
	history, e := updateHistory(a.path("electricity_history.csv"), now, rows, temps, a.log.Printf)
	if e != nil {
		a.log.Printf("历史读写异常，保留原数据: %v", e)
	}
	analysis := analyze(history)
	a.log.Print(analysis)
	if c.Dry || c.Key == "" {
		a.log.Print("演练模式或未配置 SendKey，未发送微信")
		return nil
	}
	title, body := message(c, rows, analysis)
	if e = a.send(ctx, title, body); e != nil {
		return fmt.Errorf("推送失败: %w", e)
	}
	a.confirm(now, title)
	a.log.Print("已发送至微信")
	return nil
}

// Keep edits and the command-line dry-run override local to the test request.
func (a *app) previewPush(ctx context.Context, dry bool) func(Config) error {
	return func(v Config) error {
		v.Dry = dry || v.Dry
		probe := app{cfg: v, log: a.log, urls: a.urls}
		return probe.test(ctx)
	}
}

func (a *app) test(ctx context.Context) error {
	if a.cfg.Dry || a.cfg.Key == "" {
		return errors.New("演练模式或未配置 SendKey，不能测试推送")
	}
	host, _ := os.Hostname()
	return a.send(ctx, "【测试】电费推送链路连通性测试", fmt.Sprintf("这是一条人工触发的链路测试消息，不是当日电费日报。\n\n- 触发时间：%s\n- 设备：%s\n- 位置：%s%s\n- 出口链：%s", time.Now().Format(time.DateTime), host, buildings[a.cfg.Building], a.cfg.Room, a.cfg.PushRoute))
}

func nextRun(now time.Time, hour int) time.Time {
	next := time.Date(now.Year(), now.Month(), now.Day(), hour, 0, 0, 0, now.Location())
	if !next.After(now) {
		next = next.AddDate(0, 0, 1)
	}
	return next
}

// Reopen per line so a sleeping daemon and separate invocations share rotation.
type dailyLog string

func (l dailyLog) Write(b []byte) (int, error) {
	path := string(l)
	if info, e := os.Stat(path); e == nil && info.ModTime().Format(day) != time.Now().Format(day) {
		if os.Rename(path, path+"."+info.ModTime().Format(day)) == nil {
			entries, _ := os.ReadDir(filepath.Dir(path))
			for _, x := range entries {
				if suffix, ok := strings.CutPrefix(x.Name(), "electricity.log."); ok {
					if d, err := time.ParseInLocation(day, suffix, time.Local); err == nil && d.AddDate(0, 0, 8).Before(time.Now()) {
						os.Remove(filepath.Join(filepath.Dir(path), x.Name()))
					}
				}
			}
		}
	}
	f, e := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if e != nil {
		return 0, e
	}
	defer f.Close()
	return f.Write(b)
}

func Main(args []string) int {
	attachConsole()
	fs := flag.NewFlagSet("szu-reporter", flag.ContinueOnError)
	fs.SetOutput(os.Stdout)
	version := fs.Bool("version", false, "显示版本")
	force := fs.Bool("force", false, "忽略今日记录运行一次")
	dry := fs.Bool("dry-run", false, "只抓取、保存和分析")
	test := fs.Bool("test-push", false, "发送测试消息，不影响日报")
	once := fs.Bool("once", false, "执行一次后退出")
	quiet := fs.Bool("quiet", false, "仅写文件日志")
	selfCheck := fs.Bool("self-check", false, "离线检查配置、历史文件和抄表计算")
	edit := fs.Bool("configure", false, "配置宿舍及推送参数")
	if e := fs.Parse(args); e == flag.ErrHelp {
		return 0
	} else if e != nil || fs.NArg() != 0 || (*test && *dry) {
		return 2
	}
	if *version {
		fmt.Println("szu-reporter", Version)
		return 0
	}
	dir := os.Getenv("SZU_REPORTER_DIR")
	if dir == "" {
		exe, e := os.Executable()
		if e != nil {
			return 1
		}
		dir = filepath.Dir(exe)
	}
	if *selfCheck {
		return offlineCheck(dir)
	}
	a := &app{dir: dir, urls: production}
	var out io.Writer = dailyLog(a.path("electricity.log"))
	if !*quiet {
		out = io.MultiWriter(out, os.Stdout)
	}
	a.log = log.New(out, "", log.LstdFlags)
	lock, e := os.OpenFile(a.path(".electricity.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if e != nil {
		a.log.Print(e)
		return 1
	}
	defer lock.Close()
	busy, e := tryLock(lock)
	if busy {
		a.log.Print("已有任务正在运行")
		return 0
	}
	if e != nil {
		a.log.Print(e)
		return 1
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	path := a.path("config.json")
	c, e := readConfig(path)
	missing := os.IsNotExist(e)
	if e != nil && !missing {
		a.log.Print(e)
		alert(e, *quiet)
		return 2
	}
	if *edit || (runtime.GOOS == "windows" && !*quiet && c.validate() != nil && len(args) == 0) {
		run, err := configure(&c, path, a.previewPush(ctx, *dry), *quiet)
		if errors.Is(err, errCancelled) {
			return 2
		}
		if err != nil {
			a.log.Print(err)
			alert(err, *quiet)
			return 2
		}
		if !run {
			return 0
		}
	} else if missing {
		if e = c.save(path); e != nil {
			a.log.Print(e)
		} else {
			a.log.Print("已创建配置模板，请填写 ", path)
		}
		return 2
	}
	if e = c.validate(); e != nil {
		a.log.Print(e)
		return 2
	}
	c.Dry = c.Dry || *dry
	a.cfg = c
	a.log.Printf("网络出口 内网=direct 推送=%s 天气=%s", c.PushRoute, c.WeatherRoute)
	if *test {
		if c.Dry || c.Key == "" {
			a.log.Print("测试推送需要关闭演练并配置 SendKey")
			return 2
		}
		if e = a.test(ctx); e != nil {
			a.log.Print(e)
			return 3
		}
		a.log.Print("测试推送成功")
		return 0
	}
	for first := true; ; first = false {
		code := 0
		if e = a.run(ctx, time.Now(), first && *force); e != nil {
			a.record(e)
			code = 1
		}
		if *once || !c.Daily {
			return code
		}
		next := nextRun(time.Now(), c.Hour)
		a.log.Printf("下次运行 %s", next.Format(time.DateTime))
		select {
		case <-ctx.Done():
			return 0
		case <-time.After(time.Until(next)):
		}
	}
}

// Read only. Never restore backups, acquire production locks or contact services.
func offlineCheck(dir string) int {
	c, err := readConfig(filepath.Join(dir, "config.json"))
	if err == nil {
		err = c.validate()
	}
	if err != nil && !os.IsNotExist(err) {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	raw, err := os.ReadFile(filepath.Join(dir, "electricity_history.csv"))
	if err == nil {
		_, err = parseHistory(raw, time.Now())
	}
	if err != nil && !os.IsNotExist(err) {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	rows, err := parseTable([]byte("<tr><td>40</td><td>0</td><td>50</td><td>2026-01-01</td></tr><tr><td>44</td><td>6</td><td>60</td><td>2026-01-03</td></tr>"))
	if err != nil || len(rows) != 2 || rows[1].Cost == nil || *rows[1].Cost != 3 {
		return 1
	}
	return 0
}
