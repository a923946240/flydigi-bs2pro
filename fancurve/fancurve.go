// Package fancurve 温控调速：按 CPU/GPU 温度查曲线，在智能变频模式下持续下发转速。
package fancurve

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/a923946240/flydigi-bs2pro/device"
	"github.com/a923946240/flydigi-bs2pro/temps"
)

// OfficialCfg 飞智空间站保存的智能温控曲线。
const OfficialCfg = `C:\Program Files\FlydigiSpaceStation\config\bs\intelligent_thermalv4.json`

const minRPM, maxRPM = 1300, 4000

// PowerMax 官方按供电限制的最高转速。
var PowerMax = map[string]int{"5v": 2700, "9v": 3300, "20v": 4000}

// DefaultCurve 官方 BS2Pro 静音模式 9V 曲线。
var DefaultCurve = Curve{{30, 1300}, {40, 1300}, {50, 1700}, {60, 2100}, {70, 2700}, {80, 3000}, {90, 3300}, {100, 3300}}

// Curve [[温度, 转速], ...]
type Curve [][2]float64

// Lookup 线性插值或阶梯查表。
func (c Curve) Lookup(t float64, step bool) float64 {
	pts := append(Curve(nil), c...)
	sort.Slice(pts, func(i, j int) bool { return pts[i][0] < pts[j][0] })
	if t <= pts[0][0] {
		return pts[0][1]
	}
	if t >= pts[len(pts)-1][0] {
		return pts[len(pts)-1][1]
	}
	i := sort.Search(len(pts), func(i int) bool { return pts[i][0] > t }) - 1
	if step {
		return pts[i][1]
	}
	x0, y0, x1, y1 := pts[i][0], pts[i][1], pts[i+1][0], pts[i+1][1]
	return y0 + (y1-y0)*(t-x0)/(x1-x0)
}

// Options 运行参数。
type Options struct {
	Addr       string
	CurveFile  string
	Mode       int // -1 = 使用官方当前所选
	Step       bool
	Interval   time.Duration
	Smoothing  float64
	DownDelay  time.Duration
	DownStep   int
	ExitGear   int
	DryRun     bool
}

// Preset 官方曲线预设。
type Preset struct {
	Name string `json:"name"`
	CPU  Curve  `json:"cpu"`
	GPU  Curve  `json:"gpu"`
}

// OfficialPresets 读取官方配置中 BS2Pro 的所有曲线（按供电），以及官方当前所选序号。
func OfficialPresets(power string) ([]Preset, int, error) {
	var cfg struct {
		CoolerTypes map[string]struct {
			SelectedMode  int `json:"selectedMode"`
			FanSpeedModes []struct {
				Name      string `json:"name"`
				PowerMode map[string]struct {
					CPU Curve `json:"cpu"`
					GPU Curve `json:"gpu"`
				} `json:"powerMode"`
			} `json:"fanSpeedModes"`
		} `json:"coolerTypes"`
	}
	b, err := os.ReadFile(OfficialCfg)
	if err != nil {
		return nil, 0, err
	}
	if err := json.Unmarshal([]byte(strings.TrimPrefix(string(b), string(rune(0xFEFF)))), &cfg); err != nil {
		return nil, 0, err
	}
	c, ok := cfg.CoolerTypes["BS2Pro"]
	if !ok {
		return nil, 0, fmt.Errorf("官方配置中没有 BS2Pro")
	}
	var out []Preset
	for _, m := range c.FanSpeedModes {
		pm, ok := m.PowerMode[power]
		if !ok {
			pm = m.PowerMode["5v"]
		}
		if len(pm.CPU) == 0 {
			continue
		}
		if len(pm.GPU) == 0 {
			pm.GPU = pm.CPU
		}
		out = append(out, Preset{Name: m.Name, CPU: pm.CPU, GPU: pm.GPU})
	}
	return out, c.SelectedMode, nil
}

// Governor 温度平滑 + 降速迟滞，把温度变成要下发的转速。
type Governor struct {
	Smoothing float64
	DownDelay time.Duration
	DownStep  int

	cpuEMA, gpuEMA *float64
	current        int
	downSince      time.Time
}

// Reset 清空状态（重连后调用）。
func (g *Governor) Reset() { g.current = 0; g.downSince = time.Time{} }

// Temps 平滑后的温度。
func (g *Governor) Temps() (cpu, gpu *float64) { return g.cpuEMA, g.gpuEMA }

func (g *Governor) smooth(dst **float64, v *float64) {
	if v == nil {
		return
	}
	if *dst == nil {
		x := *v
		*dst = &x
		return
	}
	**dst += g.Smoothing * (*v - **dst)
}

// Next 根据新温度计算目标转速。
func (g *Governor) Next(cpu, gpu *float64, cpuC, gpuC Curve, step bool, capRPM int) int {
	g.smooth(&g.cpuEMA, cpu)
	g.smooth(&g.gpuEMA, gpu)
	var want float64
	if g.cpuEMA != nil {
		want = math.Max(want, cpuC.Lookup(*g.cpuEMA, step))
	}
	if g.gpuEMA != nil {
		want = math.Max(want, gpuC.Lookup(*g.gpuEMA, step))
	}
	want = math.Max(minRPM, math.Min(float64(capRPM), want))
	g.current = g.decide(want)
	return g.current
}

// decide 升速立即生效；降速需持续 DownDelay，且每次最多降 DownStep。
func (g *Governor) decide(want float64) int {
	w := int(math.Round(want/100) * 100)
	if g.current == 0 || w >= g.current {
		g.downSince = time.Time{}
		return w
	}
	if w > g.current-100 {
		return g.current
	}
	if g.downSince.IsZero() {
		g.downSince = time.Now()
	}
	if time.Since(g.downSince) < g.DownDelay {
		return g.current
	}
	return max(w, g.current-g.DownStep)
}

// CapFor 供电对应的最高转速。
func CapFor(power string) int {
	if v, ok := PowerMax[power]; ok {
		return min(v, maxRPM)
	}
	return PowerMax["5v"]
}

func loadCurves(o Options, power string) (cpu, gpu Curve, name string) {
	if o.CurveFile != "" {
		var j struct {
			CPU Curve `json:"cpu"`
			GPU Curve `json:"gpu"`
		}
		b, err := os.ReadFile(o.CurveFile)
		if err == nil {
			err = json.Unmarshal(b, &j)
		}
		if err == nil && len(j.CPU) > 0 {
			if len(j.GPU) == 0 {
				j.GPU = j.CPU
			}
			return j.CPU, j.GPU, "自定义 " + o.CurveFile
		}
		fmt.Printf("[曲线] 读取 %s 失败（%v），改用官方曲线\n", o.CurveFile, err)
	}
	var cfg struct {
		CoolerTypes map[string]struct {
			SelectedMode  int `json:"selectedMode"`
			FanSpeedModes []struct {
				Name      string `json:"name"`
				PowerMode map[string]struct {
					CPU Curve `json:"cpu"`
					GPU Curve `json:"gpu"`
				} `json:"powerMode"`
			} `json:"fanSpeedModes"`
		} `json:"coolerTypes"`
	}
	b, err := os.ReadFile(OfficialCfg)
	if err == nil {
		b = []byte(strings.TrimPrefix(string(b), "\ufeff"))
		err = json.Unmarshal(b, &cfg)
	}
	if c, ok := cfg.CoolerTypes["BS2Pro"]; err == nil && ok {
		mode := c.SelectedMode
		if o.Mode >= 0 {
			mode = o.Mode
		}
		if mode < len(c.FanSpeedModes) {
			m := c.FanSpeedModes[mode]
			pm, ok := m.PowerMode[power]
			if !ok {
				pm = m.PowerMode["5v"]
			}
			if len(pm.CPU) > 0 {
				return pm.CPU, pm.GPU, fmt.Sprintf("官方「%s」%s", m.Name, power)
			}
		}
	}
	fmt.Printf("[曲线] 读取官方配置失败（%v），使用内置默认曲线\n", err)
	return DefaultCurve, DefaultCurve, "内置默认"
}

type controller struct {
	o  Options
	tr *temps.Reader
	g  *Governor
}

func fmtT(v *float64) string {
	if v == nil {
		return "  -- "
	}
	return fmt.Sprintf("%5.1f", *v)
}

func (c *controller) session(ctx context.Context) error {
	d, err := device.Open(c.o.Addr)
	if err != nil {
		return err
	}
	defer d.Close()
	fc, err := d.FastCharge()
	if err != nil {
		return fmt.Errorf("读取供电类型失败: %w", err)
	}
	power := fc.PowerKey()
	cpuC, gpuC, name := loadCurves(c.o, power)
	capRPM := CapFor(power)
	mode := "线性"
	if c.o.Step {
		mode = "阶梯"
	}
	fmt.Printf("[启动] 供电 %s → %s，最高 %d rpm | 曲线 %s | %s | CPU 温度来源 %s\n", fc, power, capRPM, name, mode, c.tr.CPUSource())
	fmt.Printf("       CPU 曲线 %v\n       GPU 曲线 %v\n", cpuC, gpuC)
	if !c.o.DryRun && !d.StartSmart() {
		return fmt.Errorf("进入智能变频失败")
	}
	defer func() {
		if c.o.DryRun {
			return
		}
		d.EndSmart()
		if d.SetGear(c.o.ExitGear) {
			fmt.Printf("[退出] 已恢复到档位 %d\n", c.o.ExitGear)
		} else {
			fmt.Println("[退出] 恢复档位失败")
		}
	}()

	tick := time.NewTicker(c.o.Interval)
	defer tick.Stop()
	for {
		cpu, gpu := c.tr.Read()
		target := c.g.Next(cpu, gpu, cpuC, gpuC, c.o.Step, capRPM)
		ok := true
		if !c.o.DryRun {
			ok = d.SetRPM(target) // 每轮都发，兼作保活
		}
		real, devMode := "-", ""
		if p := d.LastPulse(); p != nil {
			real, devMode = fmt.Sprint(p.CurrentRPM), p.Mode.String()
		}
		note := ""
		if !ok {
			note = " (未确认)"
		}
		fmt.Printf("%s CPU %s°C GPU %s°C → 目标 %4d rpm%s | 实际 %s rpm | %s\n",
			time.Now().Format("15:04:05"), fmtT(cpu), fmtT(gpu), target, note, real, devMode)
		select {
		case <-ctx.Done():
			return nil
		case <-tick.C:
		}
	}
}

// Run 运行直到 ctx 取消；断线自动重连。
func Run(ctx context.Context, o Options) {
	c := &controller{o: o, tr: temps.New(), g: &Governor{Smoothing: o.Smoothing, DownDelay: o.DownDelay, DownStep: o.DownStep}}
	for {
		err := c.session(ctx)
		if ctx.Err() != nil {
			return
		}
		fmt.Printf("[连接] %v，5 秒后重连…\n", err)
		c.g.Reset()
		select {
		case <-ctx.Done():
			return
		case <-time.After(5 * time.Second):
		}
	}
}
