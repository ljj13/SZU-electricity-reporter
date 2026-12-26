package reporter

import (
	"errors"
	"fmt"
	"golang.org/x/sys/windows"
	"os"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"unsafe"
)

func tryLock(f *os.File) (bool, error) {
	e := windows.LockFileEx(windows.Handle(f.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, &windows.Overlapped{})
	return errors.Is(e, windows.ERROR_LOCK_VIOLATION), e
}

var user32 = windows.NewLazySystemDLL("user32.dll")
var kernel = windows.NewLazySystemDLL("kernel32.dll")

func ui(name string, args ...uintptr) uintptr {
	result, _, _ := user32.NewProc(name).Call(args...)
	return result
}

func attachConsole() {
	kernel.NewProc("AttachConsole").Call(0xffffffff)
	if _, err := os.Stdout.Stat(); err != nil {
		if file, e := os.OpenFile("CONOUT$", os.O_WRONLY, 0); e == nil {
			os.Stdout = file
			os.Stderr = file
		}
	}
}

func text(s string) *uint16 { p, _ := windows.UTF16PtrFromString(s); return p }
func notice(owner uintptr, body string) {
	windows.MessageBox(windows.HWND(owner), text(body), text("SZU 宿舍电量提醒"), 0)
}

func alert(e error, quiet bool) {
	if !quiet {
		notice(0, e.Error())
	}
}

type windowClass struct {
	style                              uint32
	proc                               uintptr
	extra, windowExtra                 int32
	instance, icon, cursor, background uintptr
	menu, name                         *uint16
}

type winMessage struct {
	hwnd      uintptr
	id        uint32
	w, l      uintptr
	timestamp uint32
	x, y      int32
	private   uint32
}

func windowText(h uintptr) string {
	buf := make([]uint16, ui("GetWindowTextLengthW", h)+1)
	user32.NewProc("GetWindowTextW").Call(h, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	return strings.TrimSpace(windows.UTF16ToString(buf))
}

func configure(c *Config, path string, test func(Config) error, quiet bool) (bool, error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	inst, _, _ := kernel.NewProc("GetModuleHandleW").Call(0)
	var fields [7]uintptr
	var daily, dry uintptr
	var run, saved bool
	var testing bool
	result := make(chan error, 1)
	var choices []string
	for id, name := range buildings {
		choices = append(choices, id+"  "+name)
	}
	sort.Strings(choices)
	checked := func(h uintptr) bool { return ui("SendMessageW", h, 0xf0, 0, 0) == 1 }
	read := func() (Config, error) {
		v := *c
		v.Room = windowText(fields[0])
		v.Building = strings.SplitN(windowText(fields[1]), " ", 2)[0]
		v.Client = windowText(fields[2])
		v.Key = windowText(fields[3])
		var err error
		v.Interval, err = strconv.Atoi(windowText(fields[4]))
		if err != nil {
			return v, errors.New("拉取天数必须是整数")
		}
		v.Hour, err = strconv.Atoi(windowText(fields[5]))
		if err != nil {
			return v, errors.New("提醒小时必须是整数")
		}
		v.Threshold, err = strconv.ParseFloat(windowText(fields[6]), 64)
		if err != nil {
			return v, errors.New("低电量阈值必须是数字")
		}
		v.Daily = checked(daily)
		v.Dry = checked(dry)
		return v, v.validate()
	}
	callback := func(h, msg, w, l uintptr) uintptr {
		switch msg {
		case 2:
			ui("PostQuitMessage", 0)
			return 0
		case 0x8010:
			testing = false
			if err := <-result; err != nil {
				notice(h, err.Error())
			} else {
				notice(h, "测试消息已发送")
			}
			return 0
		case 0x111:
			id := w & 65535
			if id == 2 {
				ui("DestroyWindow", h)
				return 0
			}
			if id != 101 && id != 102 && id != 103 {
				break
			}
			if testing {
				notice(h, "正在测试推送，请稍候")
				return 0
			}
			v, e := read()
			if e != nil {
				notice(h, e.Error())
				return 0
			}
			if id == 103 {
				testing = true
				go func() { result <- test(v); ui("PostMessageW", h, 0x8010, 0, 0) }()
				return 0
			}
			if e = v.save(path); e != nil {
				notice(h, e.Error())
				return 0
			}
			saved = true
			*c = v
			run = id == 102
			notice(h, "配置已保存到 "+path)
			ui("DestroyWindow", h)
			return 0
		}
		return ui("DefWindowProcW", h, msg, w, l)
	}
	class := windowClass{proc: windows.NewCallback(callback), instance: inst, cursor: ui("LoadCursorW", 0, 32512), background: 16, name: text("SZUReporterConfig")}
	if ok, _, err := user32.NewProc("RegisterClassW").Call(uintptr(unsafe.Pointer(&class))); ok == 0 {
		return false, err
	}
	defer user32.NewProc("UnregisterClassW").Call(uintptr(unsafe.Pointer(class.name)), inst)
	create := func(parent uintptr, kind, label string, style, x, y, width, height, id uintptr) uintptr {
		h, _, _ := user32.NewProc("CreateWindowExW").Call(0, uintptr(unsafe.Pointer(text(kind))), uintptr(unsafe.Pointer(text(label))), style, x, y, width, height, parent, id, inst, 0)
		return h
	}
	root := create(0, "SZUReporterConfig", "SZU 宿舍电量提醒 · "+Version, 0xca0000, 0x80000000, 0x80000000, 520, 498, 0)
	if root == 0 {
		return false, errors.New("无法打开配置窗口")
	}
	font, _, _ := windows.NewLazySystemDLL("gdi32.dll").NewProc("GetStockObject").Call(17)
	child := func(kind, label string, style, x, y, width, height, id uintptr) uintptr {
		h := create(root, kind, label, style|0x50000000, x, y, width, height, id)
		ui("SendMessageW", h, 0x30, font, 1)
		return h
	}
	values := []string{c.Room, c.Building, c.Client, c.Key, strconv.Itoa(c.Interval), strconv.Itoa(c.Hour), fmt.Sprint(c.Threshold)}
	for i, label := range []string{"房间号", "楼栋 ID / 选择楼栋", "内网 IP / client", "Server酱 SendKey", "拉取最近天数", "每日提醒小时 (0–23)", "低电量阈值 (度)"} {
		y := uintptr(20 + i*40)
		child("STATIC", label, 0, 20, y+4, 145, 24, 0)
		if i == 1 {
			h := child("COMBOBOX", "", 0x210102, 165, y, 310, 260, 20)
			for _, s := range choices {
				user32.NewProc("SendMessageW").Call(h, 0x143, 0, uintptr(unsafe.Pointer(text(s))))
			}
			user32.NewProc("SetWindowTextW").Call(h, uintptr(unsafe.Pointer(text(c.Building))))
			fields[i] = h
		} else {
			style := uintptr(0x810080)
			if i == 3 {
				style |= 0x20
			}
			fields[i] = child("EDIT", values[i], style, 165, y, 310, 25, uintptr(30+i))
		}
		if fields[i] == 0 {
			return false, errors.New("无法创建输入框")
		}
	}
	daily = child("BUTTON", "每日定时提醒", 0x10003, 22, 301, 180, 26, 41)
	dry = child("BUTTON", "演练模式（不发送微信）", 0x10003, 214, 301, 260, 26, 42)
	if c.Daily {
		ui("SendMessageW", daily, 0xf1, 1, 0)
	}
	if c.Dry {
		ui("SendMessageW", dry, 0xf1, 1, 0)
	}
	child("STATIC", "在校园网查询页面的 selectList.do 请求中查看 roomName、roomId 和 client。高级网络设置可在 config.json 修改。", 0, 22, 340, 450, 52, 0)
	for i, label := range []string{"保存", "保存并运行", "测试推送", "取消"} {
		child("BUTTON", label, 0x10000, 20+uintptr(117*i), 400, 106, 32, []uintptr{101, 102, 103, 2}[i])
	}
	ui("ShowWindow", root, 5)
	ui("SetFocus", fields[0])
	var m winMessage
	for {
		r, _, e := user32.NewProc("GetMessageW").Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(r) == -1 {
			return false, e
		}
		if r == 0 {
			break
		}
		p := uintptr(unsafe.Pointer(&m))
		if ui("IsDialogMessageW", root, p) == 0 {
			ui("TranslateMessage", p)
			ui("DispatchMessageW", p)
		}
	}
	runtime.KeepAlive(&m)
	if !saved {
		return false, errCancelled
	}
	return run, nil
}
