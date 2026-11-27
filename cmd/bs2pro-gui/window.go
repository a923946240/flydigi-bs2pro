package main

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"log"
	"path/filepath"
	"runtime"
	"sync"
	"unsafe"

	webview2 "github.com/jchv/go-webview2"
	"golang.org/x/sys/windows"
)

//go:embed ui/index.html
var indexHTML string

var (
	user32              = windows.NewLazySystemDLL("user32.dll")
	procShowWindow      = user32.NewProc("ShowWindow")
	procSetForeground   = user32.NewProc("SetForegroundWindow")
	procSendMessageW    = user32.NewProc("SendMessageW")
	procCreateIconFromR = user32.NewProc("CreateIconFromResourceEx")
)

// Panel 控制面板窗口：关闭即销毁，下次打开重新创建；同时只存在一个。
type Panel struct {
	svc  *Service
	mu   sync.Mutex
	w    webview2.WebView
	open bool
}

func (p *Panel) Show() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.open {
		w := p.w
		w.Dispatch(func() {
			hwnd := uintptr(w.Window())
			procShowWindow.Call(hwnd, 9) // SW_RESTORE
			procSetForeground.Call(hwnd)
		})
		return
	}
	p.open = true
	ready := make(chan struct{})
	go func() {
		runtime.LockOSThread() // WebView2 窗口与消息循环必须在同一线程
		defer runtime.UnlockOSThread()
		w := webview2.NewWithOptions(webview2.WebViewOptions{
			AutoFocus: true,
			DataPath:  filepath.Join(appDir(), "webview"),
			WindowOptions: webview2.WindowOptions{
				// 进程已声明 DPI 感知，窗口尺寸是物理像素，需按缩放比例换算
				Title: "BS2 Pro 控制面板", Width: uint(scaled(980)), Height: uint(scaled(700)), Center: true,
			},
		})
		if w == nil {
			log.Println("创建 WebView2 窗口失败（需要 Microsoft Edge WebView2 运行时）")
			p.mu.Lock()
			p.open = false
			p.mu.Unlock()
			close(ready)
			return
		}
		setWindowIcon(uintptr(w.Window()), iconOnline)
		w.SetSize(scaled(760), scaled(560), webview2.HintMin)
		// Bind 回调在 UI 线程同步执行；设备操作可能耗时，改为异步并通过 __bs2cb 回传结果
		if err := w.Bind("bs2post", func(id int, method string, arg json.RawMessage) error {
			go func() {
				res, err := p.svc.Call(method, arg)
				ok, data := true, []byte("null")
				if err != nil {
					ok = false
					data, _ = json.Marshal(err.Error())
				} else if b, err := json.Marshal(res); err == nil {
					data = b
				}
				js := fmt.Sprintf("window.__bs2cb(%d,%t,%s)", id, ok, data)
				w.Dispatch(func() { w.Eval(js) })
			}()
			return nil
		}); err != nil {
			log.Printf("Bind 失败: %v", err)
		}
		w.SetHtml(indexHTML)
		p.w = w
		close(ready)
		w.Run()
		w.Destroy()
		p.mu.Lock()
		p.open, p.w = false, nil
		p.mu.Unlock()
	}()
	p.mu.Unlock()
	<-ready
	p.mu.Lock()
}

// Close 关闭窗口（退出程序时）。
func (p *Panel) Close() {
	p.mu.Lock()
	w := p.w
	p.mu.Unlock()
	if w != nil {
		w.Dispatch(func() { w.Terminate() })
	}
}

// setWindowIcon 用 ICO 字节设置窗口图标（WM_SETICON）。
func setWindowIcon(hwnd uintptr, ico []byte) {
	if hwnd == 0 || len(ico) < 22 {
		return
	}
	// ICONDIRENTRY 中的偏移与大小
	size := uint32(ico[14]) | uint32(ico[15])<<8 | uint32(ico[16])<<16 | uint32(ico[17])<<24
	off := uint32(ico[18]) | uint32(ico[19])<<8 | uint32(ico[20])<<16 | uint32(ico[21])<<24
	if int(off+size) > len(ico) {
		return
	}
	img := ico[off : off+size]
	h, _, _ := procCreateIconFromR.Call(uintptr(unsafe.Pointer(&img[0])), uintptr(size), 1, 0x00030000, 32, 32, 0)
	if h == 0 {
		return
	}
	const wmSetIcon = 0x0080
	procSendMessageW.Call(hwnd, wmSetIcon, 0, h) // ICON_SMALL
	procSendMessageW.Call(hwnd, wmSetIcon, 1, h) // ICON_BIG
}
