package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/a923946240/flydigi-bs2pro/device"
	"github.com/a923946240/flydigi-bs2pro/fancurve"
	"github.com/a923946240/flydigi-bs2pro/protocol"

	"golang.org/x/sys/windows/registry"
)

const runKey = `Software\Microsoft\Windows\CurrentVersion\Run`
const runName = "BS2ProControl"

func launchAtLoginEnabled() bool {
	k, err := registry.OpenKey(registry.CURRENT_USER, runKey, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer k.Close()
	_, _, err = k.GetStringValue(runName)
	return err == nil
}

func setLaunchAtLogin(on bool) error {
	k, err := registry.OpenKey(registry.CURRENT_USER, runKey, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	if !on {
		if err := k.DeleteValue(runName); err != nil && err != registry.ErrNotExist {
			return err
		}
		return nil
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	return k.SetStringValue(runName, `"`+exe+`" --minimized`)
}

// Call 面板 → Go 的统一入口：window.bs2(method, arg)。
func (s *Service) Call(method string, arg json.RawMessage) (any, error) {
	dec := func(v any) error {
		if len(arg) == 0 || string(arg) == "null" {
			return nil
		}
		return json.Unmarshal(arg, v)
	}
	switch method {
	case "state":
		var a struct {
			History bool `json:"history"`
		}
		_ = dec(&a)
		return s.Snapshot(a.History), nil

	case "setMode":
		var a struct {
			Mode string `json:"mode"`
			Gear int    `json:"gear"`
			RPM  int    `json:"rpm"`
		}
		if err := dec(&a); err != nil {
			return nil, err
		}
		return nil, s.update(func(c *Config) error {
			switch a.Mode {
			case "auto":
			case "fixed":
				if a.RPM > 0 {
					c.FixedRPM = max(1300, min(4000, a.RPM))
				}
			case "gear":
				if a.Gear < 1 || a.Gear > 4 {
					return fmt.Errorf("档位 1~4")
				}
				c.Gear = a.Gear
			default:
				return fmt.Errorf("未知模式 %s", a.Mode)
			}
			c.Mode = a.Mode
			return nil
		})

	case "setCurve":
		var a struct {
			Preset    int            `json:"preset"`
			CPU       fancurve.Curve `json:"cpu"`
			GPU       fancurve.Curve `json:"gpu"`
			SameCurve bool           `json:"sameCurve"`
			Step      bool           `json:"step"`
		}
		if err := dec(&a); err != nil {
			return nil, err
		}
		return nil, s.update(func(c *Config) error {
			c.Preset, c.SameCurve, c.Step = a.Preset, a.SameCurve, a.Step
			if len(a.CPU) >= 2 {
				c.CPU = a.CPU
			}
			if len(a.GPU) >= 2 {
				c.GPU = a.GPU
			}
			return nil
		})

	case "setTuning":
		var a struct {
			Smoothing float64 `json:"smoothing"`
			DownDelay float64 `json:"downDelay"`
			DownStep  int     `json:"downStep"`
			ExitGear  int     `json:"exitGear"`
		}
		if err := dec(&a); err != nil {
			return nil, err
		}
		return nil, s.update(func(c *Config) error {
			if a.Smoothing > 0 && a.Smoothing <= 1 {
				c.Smoothing = a.Smoothing
			}
			if a.DownDelay >= 0 {
				c.DownDelay = a.DownDelay
			}
			if a.DownStep >= 100 {
				c.DownStep = a.DownStep
			}
			if a.ExitGear >= 1 && a.ExitGear <= 4 {
				c.ExitGear = a.ExitGear
			}
			return nil
		})

	case "applyLight":
		var a LightConfig
		if err := dec(&a); err != nil {
			return nil, err
		}
		return nil, s.ApplyLight(a)

	case "lightPower":
		var a struct {
			On bool `json:"on"`
		}
		if err := dec(&a); err != nil {
			return nil, err
		}
		var on bool
		err := s.withDevice(func(d *device.Device) error { on = d.RGBPower(a.On); return nil })
		return on, err

	case "deviceOption":
		var a struct {
			AutoStart *bool `json:"autoStart"`
			SmartStop *int  `json:"smartStop"`
			GearLED   *bool `json:"gearLed"`
		}
		if err := dec(&a); err != nil {
			return nil, err
		}
		return nil, s.withDevice(func(d *device.Device) error {
			if a.AutoStart != nil {
				if err := boolErr(d.SetAutoStart(*a.AutoStart), "设置上电自启"); err != nil {
					return err
				}
			}
			if a.SmartStop != nil {
				if err := boolErr(d.SetSmartStop(protocol.SmartStop(*a.SmartStop)), "设置智能启停"); err != nil {
					return err
				}
			}
			if a.GearLED != nil {
				if err := boolErr(d.SetGearLED(*a.GearLED), "设置档位灯"); err != nil {
					return err
				}
			}
			return nil
		})

	case "launchAtLogin":
		var a struct {
			On bool `json:"on"`
		}
		if err := dec(&a); err != nil {
			return nil, err
		}
		return nil, setLaunchAtLogin(a.On)
	}
	return nil, fmt.Errorf("未知方法 %s", method)
}
