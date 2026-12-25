//go:build !windows

package reporter

import (
	_ "embed"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"syscall"
)

func tryLock(f *os.File) (bool, error) {
	e := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	return errors.Is(e, syscall.EWOULDBLOCK), e
}

func attachConsole()    {}
func alert(error, bool) {}
func configure(c *Config, path string, test func(Config) error) (bool, error) {
	if os.Getenv("DISPLAY") != "" || runtime.GOOS == "darwin" {
		if shell, err := exec.LookPath("tclsh"); err == nil {
			run, err := editDesktop(c, path, shell)
			var status *exec.ExitError
			if !errors.As(err, &status) || status.ExitCode() != 2 {
				return run, err
			}
		}
	}
	if _, err := os.Stat(path); os.IsNotExist(err) {
		if err = c.save(path); err != nil {
			return false, err
		}
	}
	fmt.Println("请编辑配置文件", path)
	return false, nil
}

//go:embed form.tcl
var desktopForm string

// Values travel on stdin, hex encoded so Tcl treats them only as data.
func formInput(values []string) string {
	var script strings.Builder
	script.WriteString("encoding system utf-8\nfconfigure stdin -encoding utf-8\n")
	for i, v := range values {
		fmt.Fprintf(&script, "set field(%d) [encoding convertfrom utf-8 [binary decode hex {%x}]]\n", i, v)
	}
	return script.String() + desktopForm
}

func editDesktop(c *Config, path, shell string) (bool, error) {
	values := []string{c.Room, c.Building, c.Client, c.Key, strconv.Itoa(c.Interval), strconv.Itoa(c.Hour), fmt.Sprint(c.Threshold), strconv.FormatBool(c.Daily), strconv.FormatBool(c.Dry), ""}
	for {
		cmd := exec.Command(shell)
		cmd.Stdin = strings.NewReader(formInput(values))
		b, err := cmd.Output()
		if err != nil {
			return false, err
		}
		if len(b) == 0 {
			return false, nil
		}
		parts := strings.Split(strings.TrimSuffix(strings.ReplaceAll(string(b), "\r\n", "\n"), "\n"), "\n")
		if len(parts) != 10 || (parts[0] != "run" && parts[0] != "save") {
			return false, errors.New("配置窗口输出异常")
		}
		for i, s := range parts[1:] {
			raw, e := hex.DecodeString(s)
			if e != nil {
				return false, e
			}
			values[i] = strings.TrimSpace(string(raw))
		}
		v := *c
		v.Room, v.Building, v.Client, v.Key = values[0], values[1], values[2], values[3]
		var errs [5]error
		v.Interval, errs[0] = strconv.Atoi(values[4])
		v.Hour, errs[1] = strconv.Atoi(values[5])
		v.Threshold, errs[2] = strconv.ParseFloat(values[6], 64)
		v.Daily, errs[3] = strconv.ParseBool(values[7])
		v.Dry, errs[4] = strconv.ParseBool(values[8])
		if errors.Join(errs[:]...) != nil {
			values[9] = "请检查数字格式"
			continue
		}
		if err = v.validate(); err != nil {
			values[9] = err.Error()
			continue
		}
		if err = v.save(path); err != nil {
			return false, err
		}
		*c = v
		return parts[0] == "run", nil
	}
}
