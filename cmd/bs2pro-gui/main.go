// bs2pro-gui —— 飞智 BS2 Pro 托盘程序 + 控制面板。
//
// 构建: go build -ldflags "-H windowsgui" -o bs2pro-gui.exe ./cmd/bs2pro-gui
package main

import (
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/a923946240/flydigi-bs2pro/device"

	"fyne.io/systray"
	"golang.org/x/sys/windows"
)

func main() {
	enableHighDPI()
	// 单实例：已运行则通知旧实例弹出控制面板，然后退出
	name, _ := windows.UTF16PtrFromString(`Local\BS2ProControlGUI`)
	evName, _ := windows.UTF16PtrFromString(`Local\BS2ProControlShow`)
	if _, err := windows.CreateMutex(nil, false, name); err == windows.ERROR_ALREADY_EXISTS {
		if h, err := windows.OpenEvent(windows.EVENT_MODIFY_STATE, false, evName); err == nil {
			windows.SetEvent(h)
			windows.CloseHandle(h)
		}
		return
	}
	showEvent, _ := windows.CreateEvent(nil, 0, 0, evName)

	if f, err := os.OpenFile(filepath.Join(appDir(), "bs2pro.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644); err == nil {
		log.SetOutput(f)
		defer f.Close()
	}
	log.Println("启动")

	minimized := false
	for _, a := range os.Args[1:] {
		if a == "--minimized" {
			minimized = true
		}
	}

	svc := NewService(loadConfig())
	panel := &Panel{svc: svc}
	t := &tray{svc: svc, panel: panel}
	svc.onChange = t.refresh
	if showEvent != 0 {
		go func() {
			for {
				if ev, _ := windows.WaitForSingleObject(showEvent, windows.INFINITE); ev == windows.WAIT_OBJECT_0 {
					panel.Show()
				}
			}
		}()
	}

	systray.Run(func() {
		t.build()
		svc.Start()
		if !minimized {
			go panel.Show()
		}
	}, func() {
		panel.Close()
		svc.Stop()
		log.Println("退出")
	})
}

type tray struct {
	svc   *Service
	panel *Panel
	mu    sync.Mutex

	status, open, auto, light, login, quit *systray.MenuItem
	gears                                  [4]*systray.MenuItem
	lastIcon                               []byte
}

func (t *tray) build() {
	systray.SetIcon(iconOffline)
	systray.SetTitle("BS2 Pro")
	systray.SetTooltip("BS2 Pro：连接中…")
	systray.SetOnTapped(func() { go t.panel.Show() })

	t.status = systray.AddMenuItem("连接中…", "")
	t.status.Disable()
	systray.AddSeparator()
	t.open = systray.AddMenuItem("打开控制面板", "")
	systray.AddSeparator()
	t.auto = systray.AddMenuItemCheckbox("温控自动", "按 CPU/GPU 温度自动调速", false)
	names := []string{"静音", "标准", "性能", "狂暴"}
	for i := range t.gears {
		t.gears[i] = systray.AddMenuItemCheckbox(fmt.Sprintf("档位 %d · %s", i+1, names[i]), "", false)
	}
	systray.AddSeparator()
	t.light = systray.AddMenuItemCheckbox("灯光", "开关 RGB 灯光", true)
	t.login = systray.AddMenuItemCheckbox("开机时启动", "", launchAtLoginEnabled())
	systray.AddSeparator()
	t.quit = systray.AddMenuItem("退出", "退出并恢复设备档位")

	go t.loop()
	t.refresh()
}

func (t *tray) loop() {
	gearCh := make(chan int)
	for i, g := range t.gears {
		go func(i int, ch <-chan struct{}) {
			for range ch {
				gearCh <- i + 1
			}
		}(i, g.ClickedCh)
	}
	for {
		select {
		case <-t.open.ClickedCh:
			go t.panel.Show()
		case <-t.auto.ClickedCh:
			t.setMode("auto", 0)
		case g := <-gearCh:
			t.setMode("gear", g)
		case <-t.light.ClickedCh:
			on := !t.light.Checked()
			var now bool
			if err := t.svc.withDevice(func(d *device.Device) error { now = d.RGBPower(on); return nil }); err == nil {
				check(t.light, now)
			}
		case <-t.login.ClickedCh:
			on := !t.login.Checked()
			if err := setLaunchAtLogin(on); err != nil {
				log.Printf("设置开机启动失败: %v", err)
			}
			t.refresh()
		case <-t.quit.ClickedCh:
			systray.Quit()
			return
		}
	}
}

func (t *tray) setMode(mode string, gear int) {
	err := t.svc.update(func(c *Config) error {
		c.Mode = mode
		if gear > 0 {
			c.Gear = gear
		}
		return nil
	})
	if err != nil {
		log.Printf("切换模式失败: %v", err)
	}
}

func check(m *systray.MenuItem, on bool) {
	if on {
		m.Check()
	} else {
		m.Uncheck()
	}
}

// refresh 根据服务状态更新托盘图标、提示和菜单勾选。
func (t *tray) refresh() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.status == nil {
		return
	}
	st := t.svc.Snapshot(false)
	icon := iconOffline
	var tip, status string
	temp := func(v *float64) string {
		if v == nil {
			return "--"
		}
		return fmt.Sprintf("%.0f°C", *v)
	}
	if st.Connected && st.Pulse != nil {
		icon = iconOnline
		if st.Pulse.CurrentRPM >= 3300 {
			icon = iconHot
		}
		status = fmt.Sprintf("%d rpm · CPU %s · GPU %s", st.Pulse.CurrentRPM, temp(st.CPU), temp(st.GPU))
		tip = "BS2 Pro\n" + status + "\n" + modeText(st.Config)
	} else if st.Connected {
		icon, status, tip = iconOnline, "已连接", "BS2 Pro：已连接"
	} else {
		status = "未连接"
		if st.Error != "" {
			status += "：" + truncate(st.Error, 40)
		}
		tip = "BS2 Pro：" + status
	}
	if st.OfficialRunning {
		tip += "\n⚠ 飞智空间站正在运行"
	}
	if &icon[0] != firstByte(t.lastIcon) {
		systray.SetIcon(icon)
		t.lastIcon = icon
	}
	systray.SetTooltip(truncate(tip, 120))
	t.status.SetTitle(status)
	check(t.auto, st.Config.Mode == "auto")
	for i, g := range t.gears {
		check(g, st.Config.Mode == "gear" && st.Config.Gear == i+1)
	}
	check(t.login, st.LaunchAtLogin)
}

func firstByte(b []byte) *byte {
	if len(b) == 0 {
		return nil
	}
	return &b[0]
}

func modeText(c Config) string {
	switch c.Mode {
	case "auto":
		return "模式：温控自动"
	case "fixed":
		return fmt.Sprintf("模式：固定 %d rpm", c.FixedRPM)
	default:
		return fmt.Sprintf("模式：档位 %d", c.Gear)
	}
}

func truncate(s string, n int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) <= n {
		return string(r)
	}
	return string(r[:n-1]) + "…"
}
