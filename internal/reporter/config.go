package reporter

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

type Config struct {
	Room         string  `json:"room_name"`
	Building     string  `json:"room_id"`
	Client       string  `json:"client"`
	Key          string  `json:"server_chan_key"`
	Interval     int     `json:"interval_day"`
	Daily        bool    `json:"remind_daily"`
	Hour         int     `json:"remind_time"`
	Dry          bool    `json:"dry_run"`
	Threshold    float64 `json:"low_power_threshold"`
	Proxy        string  `json:"proxy_url"`
	Fallback     string  `json:"proxy_fallback_url"`
	PushRoute    string  `json:"server_chan_egress"`
	WeatherRoute string  `json:"weather_egress"`
	Retries      int     `json:"push_retries"`
	Timeout      float64 `json:"push_timeout"`
	extra        map[string]json.RawMessage
}

func defaults() Config {
	return Config{Interval: 14, Hour: 9, Threshold: 20, Proxy: "http://127.0.0.1:7899", Fallback: "http://127.0.0.1:7890", PushRoute: "proxy,fallback,direct", WeatherRoute: "proxy,fallback,direct", Retries: 2, Timeout: 20}
}

// Accept v1 line comments without touching URL literals or escaped quotes.
func stripComments(b []byte) []byte {
	quoted := false
	for i := 0; i < len(b); i++ {
		if quoted && b[i] == '\\' {
			i++
			continue
		}
		if b[i] == '"' {
			quoted = !quoted
		}
		if !quoted && b[i] == '/' && i+1 < len(b) && b[i+1] == '/' {
			for i < len(b) && b[i] != '\n' {
				b[i] = ' '
				i++
			}
		}
	}
	return b
}

func readConfig(path string) (Config, error) {
	c := defaults()
	b, err := os.ReadFile(path)
	if err != nil {
		return c, err
	}
	b = stripComments(bytes.TrimPrefix(b, []byte{239, 187, 191}))
	if !utf8.Valid(b) || json.Unmarshal(b, &c.extra) != nil || c.extra == nil {
		return c, errors.New("config.json 必须为 UTF-8 JSON 对象")
	}
	if string(c.extra["proxy_fallback_url"]) == "null" {
		c.Fallback = ""
	}
	known, _ := json.Marshal(c)
	var fields map[string]json.RawMessage
	json.Unmarshal(known, &fields)
	// encoding/json matches struct tags without regard to case. Reject
	// aliases and duplicate keys before decoding any operational settings.
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.Token() // already validated as an object
	seen := map[string]bool{}
	for dec.More() {
		token, err := dec.Token()
		if err != nil {
			return c, err
		}
		key := token.(string)
		if seen[key] {
			return c, errors.New("配置包含重复字段")
		}
		seen[key] = true
		for canonical := range fields {
			if key != canonical && strings.EqualFold(key, canonical) {
				return c, fmt.Errorf("配置字段大小写错误，请使用 %s", canonical)
			}
		}
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			return c, err
		}
	}
	for k := range fields {
		if string(c.extra[k]) == "null" && k != "proxy_url" && k != "proxy_fallback_url" {
			return c, fmt.Errorf("配置 %s 不能为 null", k)
		}
		delete(c.extra, k)
	}
	delete(c.extra, "city")
	if err = json.Unmarshal(b, &c); err != nil {
		var t *json.UnmarshalTypeError
		if errors.As(err, &t) {
			return c, fmt.Errorf("配置 %s 类型错误", t.Field)
		}
		return c, errors.New("配置格式错误")
	}
	return c, nil
}

func (c Config) save(path string) error {
	b, e := json.Marshal(c)
	if e != nil {
		return e
	}
	fields := map[string]json.RawMessage{}
	for k, v := range c.extra {
		fields[k] = v
	}
	if e = json.Unmarshal(b, &fields); e != nil {
		return e
	}
	b, e = json.MarshalIndent(fields, "", "  ")
	if e != nil {
		return e
	}
	return atomicWrite(path, append(b, '\n'))
}

func (c Config) validate() error {
	for k, v := range map[string]string{"room_name": c.Room, "room_id": c.Building, "client": c.Client} {
		if strings.TrimSpace(v) == "" {
			return fmt.Errorf("请填写 %s", k)
		}
	}
	switch {
	case c.Interval < 1 || c.Interval > 365000:
		return errors.New("interval_day 超出日期范围")
	case c.Hour < 0 || c.Hour > 23:
		return errors.New("remind_time 须在 0–23 之间")
	case !(c.Threshold > 0) || !finite(c.Threshold):
		return errors.New("low_power_threshold 须为正数")
	case c.Retries < 1 || c.Retries > 5:
		return errors.New("push_retries 须为 1–5")
	case c.Timeout < 1 || c.Timeout > 120:
		return errors.New("push_timeout 须为 1–120 秒")
	}
	if c.Key != "" && !strings.HasPrefix(c.Key, "SCT") && !validURL(c.Key) {
		return errors.New("server_chan_key 应为 SCT 开头的 SendKey 或旧版 URL")
	}
	for _, s := range []string{c.Proxy, c.Fallback} {
		if s != "" && !validURL(s) {
			return errors.New("代理地址须为有效 HTTP(S) URL")
		}
	}
	for _, s := range []string{c.PushRoute, c.WeatherRoute} {
		if len(routes(s)) == 0 {
			return errors.New("出口链仅支持 proxy,fallback,direct")
		}
	}
	return nil
}

func validURL(s string) bool {
	u, e := url.Parse(s)
	return e == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Hostname() != ""
}

func atomicWrite(path string, b []byte) error {
	f, e := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*.tmp")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	if _, e = f.Write(b); e == nil {
		e = f.Sync()
	}
	closeErr := f.Close()
	if e != nil {
		return e
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), path)
}
