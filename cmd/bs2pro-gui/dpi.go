package main

import "golang.org/x/sys/windows"

// 未声明 DPI 感知时，Windows 会把窗口按 96 DPI 渲染后整体拉伸到系统缩放比例（150% 等），导致界面模糊。
// 必须在创建任何窗口（托盘、WebView2）之前调用。
func enableHighDPI() {
	u := windows.NewLazySystemDLL("user32.dll")
	// DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2 = -4（Win10 1703+）
	if p := u.NewProc("SetProcessDpiAwarenessContext"); p.Find() == nil {
		if r, _, _ := p.Call(^uintptr(3)); r != 0 {
			return
		}
	}
	// 旧系统回退：系统级 DPI 感知
	if p := u.NewProc("SetProcessDPIAware"); p.Find() == nil {
		p.Call()
	}
}

// dpiScale 返回系统缩放比例（1.0 = 100%）。
func dpiScale() float64 {
	if p := windows.NewLazySystemDLL("user32.dll").NewProc("GetDpiForSystem"); p.Find() == nil {
		if r, _, _ := p.Call(); r > 0 {
			return float64(r) / 96
		}
	}
	return 1
}

func scaled(v int) int { return int(float64(v)*dpiScale() + 0.5) }
