package main

import (
	"errors"
	"fmt"
	"log"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/a923946240/flydigi-bs2pro/device"
	"github.com/a923946240/flydigi-bs2pro/fancurve"
	"github.com/a923946240/flydigi-bs2pro/protocol"
	"github.com/a923946240/flydigi-bs2pro/temps"
)

const (
	tickInterval   = 2 * time.Second
	reconnectEvery = 5 * time.Second
	pulseTimeout   = 12 * time.Second
	historyLen     = 150 // 5 分钟 @ 2s
)

// Sample 历史采样点。
type Sample struct {
	T      int64    `json:"t"`
	CPU    *float64 `json:"cpu"`
	GPU    *float64 `json:"gpu"`
	RPM    int      `json:"rpm"`
	Target int      `json:"target"`
}

// PulseView 面板用的心跳视图。
type PulseView struct {
	Open       bool   `json:"open"`
	Mode       string `json:"mode"`
	ModeIndex  int    `json:"modeIndex"`
	Power      string `json:"power"`
	AutoStart  bool   `json:"autoStart"`
	SmartStop  int    `json:"smartStop"`
	GearLED    bool   `json:"gearLed"`
	CurrentRPM int    `json:"currentRpm"`
	TargetRPM  int    `json:"targetRpm"`
}

// State 面板状态快照。
type State struct {
	Connected       bool              `json:"connected"`
	Connecting      bool              `json:"connecting"`
	Error           string            `json:"error"`
	OfficialRunning bool              `json:"officialRunning"`
	Power           string            `json:"power"`
	Cap             int               `json:"cap"`
	Pulse           *PulseView        `json:"pulse"`
	CPU             *float64          `json:"cpu"`
	GPU             *float64          `json:"gpu"`
	CPUSource       string            `json:"cpuSource"`
	Target          int               `json:"target"`
	Firmware        string            `json:"firmware"`
	Config          Config            `json:"config"`
	Presets         []fancurve.Preset `json:"presets"`
	History         []Sample          `json:"history"`
	LaunchAtLogin   bool              `json:"launchAtLogin"`
}

// Service 唯一持有设备连接；所有设备操作都在 mu 下串行执行。
type Service struct {
	mu          sync.Mutex
	cfg         Config
	dev         *device.Device
	tr          *temps.Reader
	gov         *fancurve.Governor
	power       protocol.FastCharge
	firmware    string
	presets     []fancurve.Preset
	smartActive bool
	appliedGear int
	target      int
	cpu, gpu    *float64
	lastErr     string
	lastTry     time.Time
	connecting  bool
	fails       int
	official    bool
	history     []Sample

	onChange func() // 状态变化回调（托盘刷新）
	stop     chan struct{}
	done     chan struct{}
}

func NewService(cfg Config) *Service {
	s := &Service{cfg: cfg, tr: temps.New(), stop: make(chan struct{}), done: make(chan struct{})}
	s.gov = &fancurve.Governor{}
	s.applyGovernorCfg()
	s.loadPresets(cfg.LastPower)
	return s
}

// loadPresets 按供电加载官方曲线；读不到时用内置默认。
func (s *Service) loadPresets(power string) {
	if power == "" {
		power = "5v"
	}
	if p, _, err := fancurve.OfficialPresets(power); err == nil && len(p) > 0 {
		s.presets = p
	} else {
		s.presets = []fancurve.Preset{{Name: "内置默认", CPU: fancurve.DefaultCurve, GPU: fancurve.DefaultCurve}}
	}
}

func (s *Service) applyGovernorCfg() {
	s.gov.Smoothing = s.cfg.Smoothing
	s.gov.DownDelay = time.Duration(s.cfg.DownDelay * float64(time.Second))
	s.gov.DownStep = s.cfg.DownStep
}

func officialRunning() bool {
	cmd := exec.Command("tasklist", "/FI", "IMAGENAME eq FlydigiSpaceStation.exe", "/NH")
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
	out, err := cmd.Output()
	return err == nil && strings.Contains(string(out), "FlydigiSpaceStation")
}

// Start 启动后台循环。
func (s *Service) Start() {
	go func() {
		defer close(s.done)
		t := time.NewTicker(tickInterval)
		defer t.Stop()
		n := 0
		for {
			if n%5 == 0 {
				off := officialRunning()
				s.mu.Lock()
				s.official = off
				s.mu.Unlock()
			}
			n++
			s.tick()
			select {
			case <-s.stop:
				return
			case <-t.C:
			}
		}
	}()
}

// Stop 停止循环，恢复档位并断开。
func (s *Service) Stop() {
	close(s.stop)
	<-s.done
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.dev != nil {
		if s.smartActive {
			s.dev.EndSmart()
		}
		if s.cfg.Mode != "gear" {
			s.dev.SetGear(s.cfg.ExitGear)
			log.Printf("退出：恢复档位 %d", s.cfg.ExitGear)
		}
		s.dev.Close()
		s.dev = nil
	}
}

func (s *Service) notify() {
	if s.onChange != nil {
		go s.onChange()
	}
}

func (s *Service) tick() {
	cpu, gpu := s.tr.Read()
	s.mu.Lock()
	s.cpu, s.gpu = cpu, gpu
	if s.dev == nil {
		if time.Since(s.lastTry) >= reconnectEvery {
			s.lastTry = time.Now()
			s.connectLocked()
		}
	}
	if s.dev != nil {
		if at := s.dev.LastPulseAt(); !at.IsZero() && time.Since(at) > pulseTimeout {
			s.dropLocked("心跳超时")
		} else {
			s.applyLocked(cpu, gpu)
		}
	}
	s.recordLocked(cpu, gpu)
	s.mu.Unlock()
	s.notify()
}

func (s *Service) connectLocked() {
	s.connecting = true
	s.mu.Unlock()
	d, err := device.Open(s.cfg.Addr)
	s.mu.Lock()
	s.connecting = false
	if err != nil {
		s.lastErr = err.Error()
		return
	}
	fc, err := d.FastCharge()
	if err != nil {
		d.Close()
		s.lastErr = "读取供电类型失败"
		return
	}
	s.dev, s.power, s.lastErr, s.fails = d, fc, "", 0
	s.firmware, _ = d.Firmware()
	s.smartActive, s.appliedGear = false, 0
	s.gov.Reset()
	s.loadPresets(fc.PowerKey())
	if s.cfg.LastPower != fc.PowerKey() {
		s.cfg.LastPower = fc.PowerKey()
		if err := saveConfig(s.cfg); err != nil {
			log.Printf("保存配置失败: %v", err)
		}
	}
	log.Printf("已连接 BS2 Pro，固件 %s，供电 %s", s.firmware, fc)
}

func (s *Service) dropLocked(reason string) {
	log.Printf("断开：%s", reason)
	if s.dev != nil {
		s.dev.Close()
	}
	s.dev, s.smartActive, s.appliedGear = nil, false, 0
	s.lastErr = reason
	s.lastTry = time.Time{}
}

func (s *Service) curvesLocked() (fancurve.Curve, fancurve.Curve) {
	if s.cfg.Preset >= 0 && s.cfg.Preset < len(s.presets) {
		p := s.presets[s.cfg.Preset]
		return p.CPU, p.GPU
	}
	if s.cfg.SameCurve {
		return s.cfg.CPU, s.cfg.CPU
	}
	return s.cfg.CPU, s.cfg.GPU
}

func (s *Service) capLocked() int { return fancurve.CapFor(s.power.PowerKey()) }

// applyLocked 按当前模式驱动设备（每个 tick 调用，兼作保活）。
func (s *Service) applyLocked(cpu, gpu *float64) {
	d := s.dev
	switch s.cfg.Mode {
	case "auto", "fixed":
		if !s.smartActive {
			if !d.StartSmart() {
				s.failLocked("进入智能变频失败")
				return
			}
			s.smartActive, s.appliedGear = true, 0
		}
		var rpm int
		if s.cfg.Mode == "auto" {
			c, g := s.curvesLocked()
			rpm = s.gov.Next(cpu, gpu, c, g, s.cfg.Step, s.capLocked())
		} else {
			rpm = max(1300, min(s.capLocked(), s.cfg.FixedRPM))
			s.gov.Next(cpu, gpu, s.cfg.CPU, s.cfg.CPU, false, rpm) // 仅保持温度平滑
		}
		if d.SetRPM(rpm) {
			s.target, s.fails = rpm, 0
		} else {
			s.failLocked("下发转速无应答")
		}
	case "gear":
		if s.smartActive {
			d.EndSmart()
			s.smartActive = false
		}
		p := d.LastPulse()
		wrong := p != nil && int(p.Mode) != s.cfg.Gear-1
		if s.appliedGear != s.cfg.Gear || wrong {
			if d.SetGear(s.cfg.Gear) {
				s.appliedGear, s.fails = s.cfg.Gear, 0
			} else {
				s.failLocked("切换档位无应答")
			}
		}
		if p != nil {
			s.target = int(p.TargetRPM)
		}
	}
}

func (s *Service) failLocked(msg string) {
	s.fails++
	s.lastErr = msg
	if s.fails >= 3 {
		s.dropLocked(msg)
	}
}

func (s *Service) recordLocked(cpu, gpu *float64) {
	smp := Sample{T: time.Now().Unix(), CPU: cpu, GPU: gpu, Target: s.target}
	if s.dev != nil {
		if p := s.dev.LastPulse(); p != nil {
			smp.RPM = int(p.CurrentRPM)
		}
	}
	s.history = append(s.history, smp)
	if len(s.history) > historyLen {
		s.history = s.history[len(s.history)-historyLen:]
	}
}

// Snapshot 面板状态。
func (s *Service) Snapshot(withHistory bool) State {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := State{
		Connected: s.dev != nil, Connecting: s.connecting, Error: s.lastErr, OfficialRunning: s.official,
		CPU: s.cpu, GPU: s.gpu, CPUSource: s.tr.CPUSource(), Target: s.target, Config: s.cfg,
		Presets: s.presets, Firmware: s.firmware, LaunchAtLogin: launchAtLoginEnabled(),
	}
	if s.dev != nil {
		st.Power, st.Cap = s.power.String(), s.capLocked()
		if p := s.dev.LastPulse(); p != nil {
			st.Pulse = &PulseView{
				Open: p.Open, Mode: p.Mode.String(), ModeIndex: int(p.Mode), Power: p.Power.String(),
				AutoStart: p.AutoStart, SmartStop: int(p.SmartStop), GearLED: p.GearLED,
				CurrentRPM: int(p.CurrentRPM), TargetRPM: int(p.TargetRPM),
			}
		}
	}
	if withHistory {
		st.History = append([]Sample(nil), s.history...)
	}
	return st
}

var errOffline = errors.New("设备未连接")

// update 修改配置并立即生效。
func (s *Service) update(f func(c *Config) error) error {
	s.mu.Lock()
	defer func() { s.mu.Unlock(); s.notify() }()
	c := s.cfg
	if err := f(&c); err != nil {
		return err
	}
	modeChanged := c.Mode != s.cfg.Mode || c.Gear != s.cfg.Gear
	s.cfg = c
	s.applyGovernorCfg()
	if err := saveConfig(c); err != nil {
		log.Printf("保存配置失败: %v", err)
	}
	if s.dev != nil && modeChanged {
		s.appliedGear = 0
		s.applyLocked(s.cpu, s.gpu)
	}
	return nil
}

// withDevice 在连接状态下执行设备操作。
func (s *Service) withDevice(f func(d *device.Device) error) error {
	s.mu.Lock()
	defer func() { s.mu.Unlock(); s.notify() }()
	if s.dev == nil {
		return errOffline
	}
	return f(s.dev)
}

func boolErr(ok bool, what string) error {
	if ok {
		return nil
	}
	return fmt.Errorf("%s失败（设备无应答）", what)
}

// ApplyLight 下发灯效。
func (s *Service) ApplyLight(lc LightConfig) error {
	var cols []protocol.Color
	for _, h := range lc.Colors {
		c, err := protocol.ParseColor(h)
		if err != nil {
			return err
		}
		cols = append(cols, c)
	}
	speed, ok := protocol.RGBSpeed[lc.Speed]
	if !ok {
		speed = 10
	}
	br := byte(max(0, min(100, lc.Brightness)))
	need := func(n int) error {
		if len(cols) < n {
			return fmt.Errorf("至少需要 %d 个颜色", n)
		}
		return nil
	}
	var e *protocol.RGBEffect
	switch lc.Effect {
	case "pure":
		if err := need(1); err != nil {
			return err
		}
		e = protocol.Pure(cols[0], br)
	case "breathe":
		if err := need(1); err != nil {
			return err
		}
		e = protocol.Breathe(cols, speed, br)
	case "rotate":
		if err := need(1); err != nil {
			return err
		}
		e = protocol.Rotate(cols, speed, br)
	case "streamer":
		e = protocol.Streamer(speed, br)
	case "multi":
		if err := need(1); err != nil {
			return err
		}
		e = protocol.Multicolor(cols, br)
	case "leds":
		if err := need(1); err != nil {
			return err
		}
		e = protocol.PerLED(cols, br)
	case "smart":
	default:
		return fmt.Errorf("未知灯效 %s", lc.Effect)
	}
	err := s.withDevice(func(d *device.Device) error {
		if lc.Effect == "smart" {
			return boolErr(d.RGBSmart(byte(max(1, min(5, lc.SmartLevel)))), "设置温控灯效")
		}
		d.RGBSmart(0)
		return d.UploadRGB(e)
	})
	if err == nil {
		s.update(func(c *Config) error { c.Light = lc; return nil })
	}
	return err
}
