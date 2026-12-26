package reporter

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

type endpoints struct{ campus, weather, push string }

var production = endpoints{"http://192.168.84.3:9090/cgcSims/selectList.do", "https://api.open-meteo.com/v1/forecast", "https://sctapi.ftqq.com/"}

func routes(spec string) []string {
	var result []string
	seen := map[string]bool{}
	for _, token := range strings.Split(strings.ToLower(spec), ",") {
		token = strings.TrimSpace(token)
		switch token {
		case "":
			continue
		case "proxy", "fallback", "direct":
		default:
			return nil
		}
		if !seen[token] {
			result = append(result, token)
			seen[token] = true
		}
	}
	return result
}

func (c Config) proxy(name string) string {
	if name == "proxy" {
		if c.Proxy == "" {
			return defaults().Proxy
		}
		return c.Proxy
	}
	if name == "fallback" {
		return c.Fallback
	}
	return ""
}

type query struct {
	endpoint     string
	form         url.Values
	route        string
	tries        int
	campus, push bool
}

func (a *app) request(ctx context.Context, q query) ([]byte, error) {
	timeout := time.Duration(a.cfg.Timeout * float64(time.Second))
	dial := 4 * time.Second
	if q.campus {
		q.route = "direct"
		q.tries = 3
		timeout = 15 * time.Second
		dial = 5 * time.Second
	}
	var last = errors.New("没有可用出口")
	for _, name := range routes(q.route) {
		proxy := a.cfg.proxy(name)
		if name != "direct" && proxy == "" {
			continue
		}
		tr := &http.Transport{DialContext: (&net.Dialer{Timeout: dial}).DialContext, TLSHandshakeTimeout: dial, ResponseHeaderTimeout: timeout, DisableKeepAlives: true}
		if proxy != "" {
			u, e := url.Parse(proxy)
			if e != nil {
				continue
			}
			tr.Proxy = http.ProxyURL(u)
		}
		client := &http.Client{Transport: tr, Timeout: timeout + dial, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		for i := 0; i < q.tries; i++ {
			if i > 0 {
				delay := 2 * time.Second
				if q.campus {
					delay = []time.Duration{3 * time.Second, 8 * time.Second}[i-1]
				}
				select {
				case <-ctx.Done():
					return nil, ctx.Err()
				case <-time.After(delay):
				}
			}
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			var sent atomic.Bool
			trace := &httptrace.ClientTrace{WroteRequest: func(w httptrace.WroteRequestInfo) {
				if w.Err == nil {
					sent.Store(true)
				}
			}}
			requestCtx := httptrace.WithClientTrace(ctx, trace)
			method := "GET"
			var body io.Reader
			if q.form != nil {
				method = "POST"
				body = strings.NewReader(q.form.Encode())
			}
			req, e := http.NewRequestWithContext(requestCtx, method, q.endpoint, body)
			if e != nil {
				return nil, errors.New("请求地址无效")
			}
			if body != nil {
				req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			}
			res, e := client.Do(req)
			if e != nil {
				// Never print the request URL or the underlying error: both may contain credentials.
				if q.push && sent.Load() {
					return nil, errors.New("推送已发出但未收到确认，停止本轮重试")
				}
				last = fmt.Errorf("%s 连接失败", name)
			} else {
				data, readErr := io.ReadAll(io.LimitReader(res.Body, (8<<20)+1))
				res.Body.Close()
				status := res.StatusCode
				if status >= 200 && status < 300 {
					if len(data) > 8<<20 {
						return nil, errors.New("响应超过 8 MiB，拒绝使用截断数据")
					}
					if readErr == nil {
						return data, nil
					}
					last = errors.New("响应读取中断")
					if q.push {
						return nil, last
					}
				} else {
					last = fmt.Errorf("%s HTTP %d", name, status)
					if q.push && (status == 408 || status >= 500) {
						return nil, fmt.Errorf("%w，推送结果不确定，停止本轮重试", last)
					}
					if status < 500 && status != 408 && status != 425 && status != 429 {
						return nil, last
					}
				}
			}
			a.log.Printf("请求失败（第 %d 次）: %v", i+1, last)
		}
	}
	return nil, last
}

func (a *app) crawl(ctx context.Context, now time.Time) ([]Row, error) {
	c := a.cfg
	form := url.Values{"hiddenType": {""}, "isHost": {"0"}, "beginTime": {now.AddDate(0, 0, 1-c.Interval).Format(day)}, "endTime": {now.Format(day)}, "type": {"2"}, "client": {c.Client}, "roomId": {c.Building}, "roomName": {c.Room}, "building": {""}}
	data, e := a.request(ctx, query{endpoint: a.urls.campus, form: form, campus: true})
	if e != nil {
		return nil, e
	}
	return parseTable(data)
}

func (a *app) temperatures(ctx context.Context) map[string]float64 {
	vals := url.Values{"latitude": {"22.5333"}, "longitude": {"113.9298"}, "daily": {"temperature_2m_max"}, "timezone": {"Asia/Shanghai"}, "past_days": {strconv.Itoa(min(92, a.cfg.Interval))}, "forecast_days": {"1"}}
	data, e := a.request(ctx, query{endpoint: a.urls.weather + "?" + vals.Encode(), route: a.cfg.WeatherRoute, tries: 1})
	var w struct {
		Daily struct {
			Time []string
			Max  []*float64 `json:"temperature_2m_max"`
		}
	}
	if e != nil || json.Unmarshal(data, &w) != nil || len(w.Daily.Time) != len(w.Daily.Max) {
		a.log.Print("气温不可用，继续生成日报")
		return nil
	}
	out := map[string]float64{}
	for i, d := range w.Daily.Time {
		if v := w.Daily.Max[i]; v != nil {
			out[d] = math.RoundToEven(*v*10) / 10
		}
	}
	return out
}

func (a *app) send(ctx context.Context, title, detail string) error {
	key := strings.TrimSpace(a.cfg.Key)
	if validURL(key) {
		u, _ := url.Parse(key)
		parts := strings.Split(strings.TrimRight(u.Path, "/"), "/")
		key = strings.TrimSuffix(parts[len(parts)-1], ".send")
	}
	if key == "" {
		return errors.New("未配置 SendKey")
	}
	data, e := a.request(ctx, query{endpoint: a.urls.push + url.PathEscape(key) + ".send", form: url.Values{"title": {title}, "desp": {detail}}, route: a.cfg.PushRoute, tries: a.cfg.Retries, push: true})
	if e != nil {
		return e
	}
	var reply struct{ Code *int }
	if json.Unmarshal(data, &reply) != nil || reply.Code == nil {
		return errors.New("Server酱返回无效响应")
	}
	if *reply.Code != 0 {
		return fmt.Errorf("Server酱错误码 %d", *reply.Code)
	}
	return nil
}
