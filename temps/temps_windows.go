// Package temps 读取 CPU / GPU 温度（无需管理员）。
//
//	CPU: ACPI 热区 "High Precision Temperature"（PDH API，单位 0.1K），取最大值
//	GPU: nvidia-smi
package temps

import (
	"errors"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	pdh                          = windows.NewLazySystemDLL("pdh.dll")
	procPdhOpenQueryW            = pdh.NewProc("PdhOpenQueryW")
	procPdhAddEnglishCounterW    = pdh.NewProc("PdhAddEnglishCounterW")
	procPdhCollectQueryData      = pdh.NewProc("PdhCollectQueryData")
	procPdhGetFormattedCounterAr = pdh.NewProc("PdhGetFormattedCounterArrayW")
)

const (
	pdhFmtDouble = 0x200
	pdhMoreData  = 0x800007D2
	acpiPath     = `\Thermal Zone Information(*)\High Precision Temperature`
)

// PDH_FMT_COUNTERVALUE_ITEM_W（64 位布局）
type counterItem struct {
	name    *uint16
	cstatus uint32
	_       uint32
	value   float64
}

// Reader 温度读取器。
type Reader struct {
	query, counter uintptr
	acpiOK         bool
	nvsmi          string
}

// New 初始化（ACPI 不可用时 CPU 返回 nil）。
func New() *Reader {
	r := &Reader{}
	if p, err := exec.LookPath("nvidia-smi"); err == nil {
		r.nvsmi = p
	}
	if ret, _, _ := procPdhOpenQueryW.Call(0, 0, uintptr(unsafe.Pointer(&r.query))); ret != 0 {
		return r
	}
	path, _ := syscall.UTF16PtrFromString(acpiPath)
	if ret, _, _ := procPdhAddEnglishCounterW.Call(r.query, uintptr(unsafe.Pointer(path)), 0, uintptr(unsafe.Pointer(&r.counter))); ret != 0 {
		return r
	}
	procPdhCollectQueryData.Call(r.query)
	r.acpiOK = true
	return r
}

// CPUSource 描述 CPU 温度来源。
func (r *Reader) CPUSource() string {
	if r.acpiOK {
		return "ACPI 热区"
	}
	return "不可用"
}

func (r *Reader) cpu() (float64, error) {
	if !r.acpiOK {
		return 0, errors.New("ACPI 不可用")
	}
	if ret, _, _ := procPdhCollectQueryData.Call(r.query); ret != 0 {
		return 0, errors.New("PdhCollectQueryData 失败")
	}
	var size, count uint32
	ret, _, _ := procPdhGetFormattedCounterAr.Call(r.counter, pdhFmtDouble,
		uintptr(unsafe.Pointer(&size)), uintptr(unsafe.Pointer(&count)), 0)
	if uint32(ret) != pdhMoreData || size == 0 {
		return 0, errors.New("无热区数据")
	}
	buf := make([]byte, size)
	ret, _, _ = procPdhGetFormattedCounterAr.Call(r.counter, pdhFmtDouble,
		uintptr(unsafe.Pointer(&size)), uintptr(unsafe.Pointer(&count)), uintptr(unsafe.Pointer(&buf[0])))
	if ret != 0 {
		return 0, errors.New("读取热区失败")
	}
	items := unsafe.Slice((*counterItem)(unsafe.Pointer(&buf[0])), count)
	best, ok := 0.0, false
	for _, it := range items {
		if it.cstatus != 0 {
			continue
		}
		v := it.value/10 - 273.15
		if !ok || v > best {
			best, ok = v, true
		}
	}
	if !ok {
		return 0, errors.New("热区数据无效")
	}
	return best, nil
}

func (r *Reader) gpu() (float64, error) {
	if r.nvsmi == "" {
		return 0, errors.New("没有 nvidia-smi")
	}
	cmd := exec.Command(r.nvsmi, "--query-gpu=temperature.gpu", "--format=csv,noheader,nounits")
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
	out, err := cmd.Output()
	if err != nil {
		return 0, err
	}
	best, ok := 0.0, false
	for _, f := range strings.Fields(string(out)) {
		if v, err := strconv.ParseFloat(f, 64); err == nil && (!ok || v > best) {
			best, ok = v, true
		}
	}
	if !ok {
		return 0, errors.New("nvidia-smi 无输出")
	}
	return best, nil
}

// Read 返回 CPU、GPU 温度，不可用的为 nil。
func (r *Reader) Read() (cpu, gpu *float64) {
	if v, err := r.cpu(); err == nil {
		cpu = &v
	}
	if v, err := r.gpu(); err == nil {
		gpu = &v
	}
	return
}
