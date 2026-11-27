package main

import (
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/a923946240/flydigi-bs2pro/fancurve"
)

// LightConfig 最近一次应用的灯效（设备不可回读，仅用于面板回显）。
type LightConfig struct {
	Effect     string   `json:"effect"`
	Colors     []string `json:"colors"`
	Speed      string   `json:"speed"`
	Brightness int      `json:"brightness"`
	SmartLevel int      `json:"smartLevel"`
}

// Config 持久化到 %APPDATA%\bs2pro\config.json。
type Config struct {
	Addr       string         `json:"addr"`
	Mode       string         `json:"mode"` // auto | fixed | gear
	Gear       int            `json:"gear"`
	FixedRPM   int            `json:"fixedRpm"`
	Preset     int            `json:"preset"` // 官方预设序号；-1 = 自定义曲线
	CPU        fancurve.Curve `json:"cpu"`
	GPU        fancurve.Curve `json:"gpu"`
	SameCurve  bool           `json:"sameCurve"`
	Step       bool           `json:"step"`
	Smoothing  float64        `json:"smoothing"`
	DownDelay  float64        `json:"downDelay"` // 秒
	DownStep   int            `json:"downStep"`
	ExitGear   int            `json:"exitGear"`
	Light      LightConfig    `json:"light"`
	LastPower  string         `json:"lastPower"` // 上次连接时的供电键（5v/9v/20v），离线时用于加载官方曲线
}

func defaultConfig() Config {
	return Config{
		Addr: "", Mode: "auto", // Addr 为空 = 自动查找已配对设备 Gear: 2, FixedRPM: 2400, Preset: 0,
		CPU: fancurve.DefaultCurve, GPU: fancurve.DefaultCurve, SameCurve: true,
		Smoothing: 0.4, DownDelay: 10, DownStep: 200, ExitGear: 2,
		Light: LightConfig{Effect: "streamer", Colors: []string{"#0000ff", "#00ff00", "#ff0000"}, Speed: "fast", Brightness: 100, SmartLevel: 1},
	}
}

func appDir() string {
	dir, err := os.UserConfigDir()
	if err != nil {
		dir = os.TempDir()
	}
	p := filepath.Join(dir, "bs2pro")
	_ = os.MkdirAll(p, 0o755)
	return p
}

func configPath() string { return filepath.Join(appDir(), "config.json") }

func loadConfig() Config {
	c := defaultConfig()
	if b, err := os.ReadFile(configPath()); err == nil {
		_ = json.Unmarshal(b, &c)
	}
	if c.Gear < 1 || c.Gear > 4 {
		c.Gear = 2
	}
	if c.ExitGear < 1 || c.ExitGear > 4 {
		c.ExitGear = 2
	}
	if len(c.CPU) < 2 {
		c.CPU = fancurve.DefaultCurve
	}
	if len(c.GPU) < 2 {
		c.GPU = c.CPU
	}
	if c.Smoothing <= 0 || c.Smoothing > 1 {
		c.Smoothing = 0.4
	}
	if c.DownStep <= 0 {
		c.DownStep = 200
	}
	return c
}

func saveConfig(c Config) error {
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	tmp := configPath() + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, configPath())
}
