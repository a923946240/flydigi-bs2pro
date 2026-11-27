// Package protocol 实现飞智 BS2 Pro 散热器的 BLE 私有协议（帧编解码、心跳解析）。
//
// 协议来源：飞智空间站 3.4.9.5 BLEServiceController.dll 反编译 + 实机验证。
//
//	GATT: 服务 FFF0 / 写 FFF2 / 通知 FFF1
//	帧:   5A A5 | cmd | len | payload | sum
//	      len = len(payload)+2；sum = (cmd+len+payload) & 0xFF；多字节整数小端
//	应答: 同格式同 cmd；"请求类"指令 payload[0] != 0 表示成功
//	心跳: cmd=0xEF，设备主动推送（状态位 + 转速）
package protocol

import (
	"encoding/binary"
	"errors"
	"fmt"
)

// 指令号
const (
	CmdGetFirmware      byte = 0x01 // -> 4 字节
	CmdIsDeviceOpen     byte = 0x02
	CmdStartFactory     byte = 0x03 // 工厂模式，不对外暴露
	CmdGetMAC           byte = 0x04 // -> 6 字节
	CmdOpenDevice       byte = 0x05
	CmdResetDevice      byte = 0x06 // 含义未验证，不对外暴露
	CmdGetFastCharge    byte = 0x07 // -> 0 未定义/1 无/2 QC/3 PD
	CmdSetManualMode    byte = 0x08 // [档位 1~4]
	CmdGetIPID          byte = 0x09
	CmdSetIPID          byte = 0x0A
	CmdGetUUID          byte = 0x0B // -> 13 字节
	CmdSetAutoStart     byte = 0x0C // [1 开 / 2 关]
	CmdSetSmartStop     byte = 0x0D // [0 关 / 1 即时 / 2 延时]
	CmdSetRGBLed        byte = 0x0E // [档位灯 1关/2开, RGB 1关/2开]
	CmdFanSetSpeed      byte = 0x21 // [rpm u16]（智能变频下）
	CmdFanConsult       byte = 0x22 // -> 当前 rpm u16, 目标 rpm u16
	CmdFanStartSmart    byte = 0x23 // -> 1/3 成功
	CmdFanEndSmart      byte = 0x24 // -> 3 失败
	CmdFanDeviceMode    byte = 0x25 // 返回值语义与官方枚举不符，仅参考
	CmdFanModeSetting   byte = 0x26 // [档位-1, rpm u16]
	CmdRGBPrepare       byte = 0x41
	CmdRGBTransport     byte = 0x42
	CmdRGBFinish        byte = 0x43
	CmdRGBSetSmart      byte = 0x44 // [0 关 / 1~4 / 5 超频] 设备内置温控灯效
	CmdRGBIsOn          byte = 0x45
	CmdRGBSetOn         byte = 0x46 // [0/1]
	CmdRGBTransportSeq  byte = 0x47 // [序号, 10 字节]
	CmdSetGearLED       byte = 0x48 // [0/1]
	CmdStopPulse        byte = 0xED
	CmdPulse            byte = 0xEF // 设备心跳
)

var prefix = [2]byte{0x5A, 0xA5}

// Build 封装一帧。
func Build(cmd byte, payload []byte) []byte {
	n := byte(len(payload) + 2)
	out := make([]byte, 0, len(payload)+5)
	out = append(out, prefix[0], prefix[1], cmd, n)
	out = append(out, payload...)
	var sum byte
	for _, b := range out[2:] {
		sum += b
	}
	return append(out, sum)
}

// Frame 是解析后的一帧。
type Frame struct {
	Cmd     byte
	Payload []byte
	SumOK   bool
}

var ErrBadFrame = errors.New("非法帧")

// Parse 解析一帧（容忍尾部多余字节）。
func Parse(data []byte) (Frame, error) {
	if len(data) < 5 || data[0] != prefix[0] || data[1] != prefix[1] {
		return Frame{}, ErrBadFrame
	}
	n := int(data[3])
	if n < 2 || 2+n > len(data) {
		return Frame{}, ErrBadFrame
	}
	body := data[2 : 2+n]
	var sum byte
	for _, b := range body {
		sum += b
	}
	f := Frame{Cmd: data[2], Payload: append([]byte(nil), data[4:2+n]...)}
	f.SumOK = len(data) > 2+n && data[2+n] == sum
	return f, nil
}

// DeviceMode 风扇模式（心跳中解析）。
type DeviceMode int

const (
	ModeGear1 DeviceMode = iota
	ModeGear2
	ModeGear3
	ModeGear4
	ModeSmart
	ModeShutdown
)

func (m DeviceMode) String() string {
	switch m {
	case ModeGear1:
		return "档位1-静音"
	case ModeGear2:
		return "档位2-标准"
	case ModeGear3:
		return "档位3-性能"
	case ModeGear4:
		return "档位4-狂暴"
	case ModeSmart:
		return "智能变频"
	default:
		return "关机"
	}
}

// FastCharge 供电类型。
type FastCharge byte

func (f FastCharge) String() string {
	switch f {
	case 1:
		return "无快充"
	case 2:
		return "QC"
	case 3:
		return "PD"
	default:
		return "未定义"
	}
}

// PowerKey 对应官方曲线配置中的供电键。
func (f FastCharge) PowerKey() string {
	switch f {
	case 2:
		return "9v"
	case 3:
		return "20v"
	default:
		return "5v"
	}
}

// SmartStop 智能启停。
type SmartStop byte

func (s SmartStop) String() string {
	switch s {
	case 1:
		return "即时"
	case 2:
		return "延时"
	default:
		return "关"
	}
}

// Pulse 心跳状态，位定义取自官方 *Pulse.cs。
type Pulse struct {
	Open       bool
	Mode       DeviceMode
	Power      FastCharge
	AutoStart  bool
	SmartStop  SmartStop
	GearLED    bool
	SmartLED   bool
	CurrentRPM uint16
	TargetRPM  uint16
	Counter    uint16
}

func bit(v byte, start, length uint) byte { return (v >> start) & (1<<length - 1) }

// DecodePulse 解析心跳 payload（原始帧 msg[4:]）。
func DecodePulse(p []byte) (Pulse, error) {
	if len(p) < 7 {
		return Pulse{}, fmt.Errorf("心跳过短: %x", p)
	}
	mode := DeviceMode(bit(p[0], 1, 2))
	if bit(p[1], 0, 1) == 1 {
		mode = ModeSmart
	}
	ps := Pulse{
		Open:       bit(p[0], 0, 1) == 0,
		Mode:       mode,
		Power:      FastCharge(bit(p[0], 5, 2)),
		AutoStart:  bit(p[1], 1, 1) == 1,
		SmartStop:  SmartStop(bit(p[1], 2, 2)),
		GearLED:    bit(p[2], 0, 1) == 1,
		SmartLED:   bit(p[2], 1, 1) == 1,
		CurrentRPM: binary.LittleEndian.Uint16(p[3:]),
		TargetRPM:  binary.LittleEndian.Uint16(p[5:]),
	}
	if len(p) >= 9 {
		ps.Counter = binary.LittleEndian.Uint16(p[7:])
	}
	return ps, nil
}

func onoff(b bool) string {
	if b {
		return "开"
	}
	return "关"
}

func (p Pulse) String() string {
	open := "关机"
	if p.Open {
		open = "开机"
	}
	return fmt.Sprintf("%5d/%5d rpm | %s | 供电 %s | %s | 自启 %s | 智能启停 %s | 档位灯 %s",
		p.CurrentRPM, p.TargetRPM, p.Mode, p.Power, open, onoff(p.AutoStart), p.SmartStop, onoff(p.GearLED))
}

// GearRPMs 官方 FanSpeedHelper 中 BS2Pro 各档可选转速。
var GearRPMs = map[int][]int{1: {1300, 1700, 1900}, 2: {2100, 2400, 2700}, 3: {2800, 3000, 3300}, 4: {3500, 3700, 4000}}
