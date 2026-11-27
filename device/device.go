// Package device 通过 BLE（Windows WinRT，经 tinygo.org/x/bluetooth）与 BS2 Pro 通信。
package device

import (
	"encoding/binary"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/a923946240/flydigi-bs2pro/protocol"

	"tinygo.org/x/bluetooth"
)

var (
	svcUUID    = bluetooth.New16BitUUID(0xFFF0)
	writeUUID  = bluetooth.New16BitUUID(0xFFF2)
	notifyUUID = bluetooth.New16BitUUID(0xFFF1)

	adapterOnce sync.Once
	adapterErr  error
)

// Device 一个已连接的 BS2 Pro。
type Device struct {
	dev     bluetooth.Device
	tx      bluetooth.DeviceCharacteristic
	rx      bluetooth.DeviceCharacteristic
	Verbose bool

	mu      sync.Mutex
	waiters map[byte]chan []byte
	pulseMu sync.RWMutex
	onPulse func(protocol.Pulse)
	onRaw   func([]byte)
	last    *protocol.Pulse
	lastAt  time.Time
}

// LastPulseAt 最近一次收到心跳的时间（用于断线检测）。
func (d *Device) LastPulseAt() time.Time {
	d.pulseMu.RLock()
	defer d.pulseMu.RUnlock()
	return d.lastAt
}

// Open 按地址直连（设备已在 Windows 配对且已连接时无需广播）；addr 为空时自动查找已配对设备。
func Open(addr string) (*Device, error) {
	addr, err := Resolve(addr)
	if err != nil {
		return nil, err
	}
	adapterOnce.Do(func() { adapterErr = bluetooth.DefaultAdapter.Enable() })
	if adapterErr != nil {
		return nil, fmt.Errorf("启用蓝牙适配器失败: %w", adapterErr)
	}
	mac, err := bluetooth.ParseMAC(addr)
	if err != nil {
		return nil, err
	}
	dev, err := bluetooth.DefaultAdapter.Connect(bluetooth.Address{MACAddress: bluetooth.MACAddress{MAC: mac}}, bluetooth.ConnectionParams{})
	if err != nil {
		return nil, fmt.Errorf("连接失败（请先在 Windows 蓝牙设置中配对 BS2 Pro）: %w", err)
	}
	svcs, err := dev.DiscoverServices([]bluetooth.UUID{svcUUID})
	if err != nil || len(svcs) == 0 {
		dev.Disconnect()
		return nil, fmt.Errorf("找不到服务 FFF0: %v", err)
	}
	chars, err := svcs[0].DiscoverCharacteristics([]bluetooth.UUID{writeUUID, notifyUUID})
	if err != nil || len(chars) < 2 {
		dev.Disconnect()
		return nil, fmt.Errorf("找不到特征 FFF1/FFF2: %v", err)
	}
	d := &Device{dev: dev, waiters: map[byte]chan []byte{}}
	for _, c := range chars {
		switch c.UUID() {
		case writeUUID:
			d.tx = c
		case notifyUUID:
			d.rx = c
		}
	}
	if err := d.rx.EnableNotifications(d.handle); err != nil {
		dev.Disconnect()
		return nil, fmt.Errorf("订阅 FFF1 失败: %w", err)
	}
	return d, nil
}

// Close 断开（Windows 上只是释放 GATT 会话，不会解除配对）。
func (d *Device) Close() error {
	_ = d.rx.EnableNotifications(nil)
	return d.dev.Disconnect()
}

// OnPulse 设置心跳回调。
func (d *Device) OnPulse(f func(protocol.Pulse)) { d.pulseMu.Lock(); d.onPulse = f; d.pulseMu.Unlock() }

// OnRaw 设置原始通知回调。
func (d *Device) OnRaw(f func([]byte)) { d.pulseMu.Lock(); d.onRaw = f; d.pulseMu.Unlock() }

// LastPulse 最近一次心跳。
func (d *Device) LastPulse() *protocol.Pulse {
	d.pulseMu.RLock()
	defer d.pulseMu.RUnlock()
	return d.last
}

func (d *Device) handle(buf []byte) {
	data := append([]byte(nil), buf...)
	d.pulseMu.RLock()
	raw, pulse := d.onRaw, d.onPulse
	d.pulseMu.RUnlock()
	if raw != nil {
		raw(data)
	}
	f, err := protocol.Parse(data)
	if err != nil {
		return
	}
	if f.Cmd == protocol.CmdPulse {
		if p, err := protocol.DecodePulse(f.Payload); err == nil {
			d.pulseMu.Lock()
			d.last = &p
			d.lastAt = time.Now()
			d.pulseMu.Unlock()
			if pulse != nil {
				pulse(p)
			}
		}
		return
	}
	d.mu.Lock()
	ch := d.waiters[f.Cmd]
	delete(d.waiters, f.Cmd)
	d.mu.Unlock()
	if ch != nil {
		ch <- f.Payload
	}
}

// ErrNoReply 设备未应答。
var ErrNoReply = errors.New("设备无应答")

// Request 发送指令并等待同 cmd 应答，超时重试。
func (d *Device) Request(cmd byte, payload []byte, retries int) ([]byte, error) {
	frame := protocol.Build(cmd, payload)
	for i := 0; i < retries; i++ {
		ch := make(chan []byte, 1)
		d.mu.Lock()
		d.waiters[cmd] = ch
		d.mu.Unlock()
		if d.Verbose {
			fmt.Printf(">> % x\n", frame)
		}
		if _, err := d.tx.Write(frame); err != nil {
			return nil, fmt.Errorf("写入失败: %w", err)
		}
		select {
		case resp := <-ch:
			if d.Verbose {
				fmt.Printf("<< % x\n", resp)
			}
			return resp, nil
		case <-time.After(500 * time.Millisecond):
			d.mu.Lock()
			delete(d.waiters, cmd)
			d.mu.Unlock()
		}
	}
	return nil, ErrNoReply
}

// Ack 请求类指令：payload[0] != 0 视为成功。
func (d *Device) Ack(cmd byte, payload []byte, retries int) bool {
	r, err := d.Request(cmd, payload, retries)
	return err == nil && len(r) > 0 && r[0] != 0
}

// ---------------- 高层 API ----------------

func (d *Device) Firmware() (string, error) {
	r, err := d.Request(protocol.CmdGetFirmware, nil, 3)
	if err != nil {
		return "", err
	}
	parts := make([]string, len(r))
	for i, b := range r {
		parts[i] = fmt.Sprint(b)
	}
	return strings.Join(parts, "."), nil
}

func (d *Device) MAC() (string, error) {
	r, err := d.Request(protocol.CmdGetMAC, nil, 3)
	if err != nil {
		return "", err
	}
	parts := make([]string, len(r))
	for i, b := range r {
		parts[i] = fmt.Sprintf("%02X", b)
	}
	return strings.Join(parts, ":"), nil
}

func (d *Device) UUID() (string, error) {
	r, err := d.Request(protocol.CmdGetUUID, nil, 3)
	return fmt.Sprintf("%x", r), err
}

func (d *Device) FastCharge() (protocol.FastCharge, error) {
	r, err := d.Request(protocol.CmdGetFastCharge, nil, 3)
	if err != nil || len(r) == 0 {
		return 0, ErrNoReply
	}
	return protocol.FastCharge(r[0]), nil
}

// FanSpeed 当前/目标转速。
func (d *Device) FanSpeed() (cur, target uint16, err error) {
	r, err := d.Request(protocol.CmdFanConsult, nil, 3)
	if err != nil || len(r) < 4 {
		return 0, 0, ErrNoReply
	}
	return binary.LittleEndian.Uint16(r), binary.LittleEndian.Uint16(r[2:]), nil
}

// SetGear 手动档位 1~4。
func (d *Device) SetGear(g int) bool { return d.Ack(protocol.CmdSetManualMode, []byte{byte(g)}, 10) }

func (d *Device) StartSmart() bool {
	for i := 0; i < 10; i++ {
		if r, err := d.Request(protocol.CmdFanStartSmart, nil, 1); err == nil && len(r) > 0 && (r[0] == 1 || r[0] == 3) {
			return true
		}
	}
	return false
}

func (d *Device) EndSmart() bool {
	r, err := d.Request(protocol.CmdFanEndSmart, nil, 3)
	return err == nil && len(r) > 0 && r[0] != 3
}

func le16(v int) []byte { return []byte{byte(v), byte(v >> 8)} }

// SetRPM 智能变频模式下设定目标转速。
func (d *Device) SetRPM(rpm int) bool { return d.Ack(protocol.CmdFanSetSpeed, le16(rpm), 3) }

// SetGearRPM 修改档位 g(1~4) 的转速。
func (d *Device) SetGearRPM(g, rpm int) bool {
	return d.Ack(protocol.CmdFanModeSetting, append([]byte{byte(g - 1)}, le16(rpm)...), 3)
}

func (d *Device) PowerOn() bool { return d.Ack(protocol.CmdOpenDevice, nil, 10) }

func (d *Device) SetAutoStart(on bool) bool {
	v := byte(2)
	if on {
		v = 1
	}
	return d.Ack(protocol.CmdSetAutoStart, []byte{v}, 10)
}

func (d *Device) SetSmartStop(m protocol.SmartStop) bool {
	return d.Ack(protocol.CmdSetSmartStop, []byte{byte(m)}, 10)
}

func b2u(b bool) byte {
	if b {
		return 1
	}
	return 0
}

func (d *Device) SetGearLED(on bool) bool { return d.Ack(protocol.CmdSetGearLED, []byte{b2u(on)}, 10) }

// SetRGBLed 0x0E：档位灯 / RGB 总开关。
func (d *Device) SetRGBLed(rgbOn, gearOn bool) bool {
	return d.Ack(protocol.CmdSetRGBLed, []byte{1 + b2u(gearOn), 1 + b2u(rgbOn)}, 10)
}

// RGBPower 0x46 开关灯光，返回当前是否开启。
func (d *Device) RGBPower(on bool) bool {
	_, _ = d.Request(protocol.CmdRGBSetOn, []byte{b2u(on)}, 1)
	return d.Ack(protocol.CmdRGBIsOn, nil, 3)
}

// RGBSmart 设备内置温控灯效 0 关 / 1~4 / 5 超频。
func (d *Device) RGBSmart(level byte) bool { return d.Ack(protocol.CmdRGBSetSmart, []byte{level}, 10) }

// UploadRGB 下发整套灯效。
func (d *Device) UploadRGB(e *protocol.RGBEffect) error {
	if !d.Ack(protocol.CmdRGBPrepare, nil, 10) {
		return errors.New("RGB 准备（0x41）失败")
	}
	for i, c := range e.Chunks() {
		if !d.Ack(protocol.CmdRGBTransportSeq, c, 10) {
			return fmt.Errorf("RGB 第 %d 包发送失败", i)
		}
	}
	if !d.Ack(protocol.CmdRGBFinish, nil, 10) {
		return errors.New("RGB 完成（0x43）失败")
	}
	return nil
}
