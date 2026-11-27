// bs2pro —— 飞智 BS2 Pro 散热器命令行控制工具（Go 版）。
package main

import (
	"context"
	"encoding/hex"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"strconv"
	"strings"
	"time"

	"github.com/a923946240/flydigi-bs2pro/device"
	"github.com/a923946240/flydigi-bs2pro/fancurve"
	"github.com/a923946240/flydigi-bs2pro/protocol"
)

const usage = `飞智 BS2 Pro 控制工具

用法: bs2pro [-addr MAC] [-v] <命令> [参数]

设备信息
  info                          固件/MAC/UUID/供电/转速/状态
  monitor [秒]                  实时解码状态心跳
  raw [秒]                      打印 FFF1 原始帧

风扇
  gear <1-4>                    手动档位（静音/标准/性能/狂暴）
  smart on|off                  进入/退出智能变频（由主机下发转速）
  rpm <转速>                    智能变频下设定目标转速
  gear-rpm <1-4> <转速>         修改某个档位的转速
  auto [选项]                   温控调速（auto -h 查看选项）

设置
  power on                      开机
  autostart on|off              上电自动启动
  smartstop off|instant|delay   智能启停
  led on|off                    档位指示灯
  rgb on|off [档位灯 on|off]    RGB 总开关（0x0E）

灯效
  light on|off                  灯光开关（0x46）
  light pure <色>               纯色
  light breathe <色1> [..色5]   呼吸
  light rotate <色1> [..色6]    旋转
  light streamer                官方流光
  light multi <色1> <色2> <色3> 三色分区
  light leds <色1> .. <色6>     每颗灯单独颜色
  light smart <0-5>             设备内置温控灯效（0 关）
    选项: -speed fast|medium|slow|数字  -bright 0-100（放在效果名之前）
    颜色: RRGGBB 或 red/green/blue/white/yellow/cyan/purple/orange/pink

调试
  send <cmd hex> [payload hex]  发送任意指令（自动封帧）

注意：飞智空间站运行时会覆盖本工具的设置，请先退出它。`

func die(format string, a ...any) {
	fmt.Fprintf(os.Stderr, "错误: "+format+"\n", a...)
	os.Exit(1)
}

func parseOnOff(s string) bool {
	switch strings.ToLower(s) {
	case "on", "1", "true", "开":
		return true
	case "off", "0", "false", "关":
		return false
	}
	die("参数应为 on/off：%s", s)
	return false
}

func atoi(s string) int {
	v, err := strconv.Atoi(s)
	if err != nil {
		die("不是数字：%s", s)
	}
	return v
}

func need(args []string, n int) {
	if len(args) < n {
		fmt.Println(usage)
		os.Exit(2)
	}
}

func ok(b bool) string {
	if b {
		return "成功"
	}
	return "失败"
}

func officialRunning() bool {
	out, err := exec.Command("tasklist", "/FI", "IMAGENAME eq FlydigiSpaceStation.exe", "/NH").Output()
	return err == nil && strings.Contains(string(out), "FlydigiSpaceStation")
}

func signalCtx() (context.Context, context.CancelFunc) {
	return signal.NotifyContext(context.Background(), os.Interrupt)
}

func sleepOrSignal(secs int) {
	ctx, cancel := signalCtx()
	defer cancel()
	if secs > 0 {
		var c2 context.CancelFunc
		ctx, c2 = context.WithTimeout(ctx, time.Duration(secs)*time.Second)
		defer c2()
	}
	<-ctx.Done()
}

func main() {
	addr := flag.String("addr", "", "BS2 Pro 的 BLE 地址（默认自动查找已配对设备）")
	verbose := flag.Bool("v", false, "打印收发的帧")
	flag.Usage = func() { fmt.Println(usage) }
	flag.Parse()
	args := flag.Args()
	need(args, 1)
	cmd, args := args[0], args[1:]

	if cmd == "auto" {
		runAuto(*addr, args)
		return
	}
	if officialRunning() {
		fmt.Println("⚠ 检测到飞智空间站正在运行，它可能覆盖本工具的设置。")
	}

	d, err := device.Open(*addr)
	if err != nil {
		die("%v", err)
	}
	defer d.Close()
	d.Verbose = *verbose

	switch cmd {
	case "info":
		fw, _ := d.Firmware()
		mac, _ := d.MAC()
		uuid, _ := d.UUID()
		fc, _ := d.FastCharge()
		fmt.Println("固件版本 :", fw)
		fmt.Println("MAC      :", mac)
		fmt.Println("UUID     :", uuid)
		fmt.Println("供电     :", fc)
		if cur, tgt, err := d.FanSpeed(); err == nil {
			fmt.Printf("转速     : 当前 %d / 目标 %d rpm\n", cur, tgt)
		}
		for i := 0; i < 30 && d.LastPulse() == nil; i++ {
			time.Sleep(100 * time.Millisecond)
		}
		if p := d.LastPulse(); p != nil {
			fmt.Println("状态     :", p)
		}
	case "monitor", "raw":
		if cmd == "monitor" {
			d.OnPulse(func(p protocol.Pulse) { fmt.Println(p) })
			d.OnRaw(func(b []byte) {
				if f, err := protocol.Parse(b); err == nil && f.Cmd != protocol.CmdPulse {
					fmt.Printf("<< % x\n", b)
				}
			})
		} else {
			d.OnRaw(func(b []byte) { fmt.Printf("<< % x\n", b) })
		}
		secs := 0
		if len(args) > 0 {
			secs = atoi(args[0])
		}
		sleepOrSignal(secs)
	case "gear":
		need(args, 1)
		g := atoi(args[0])
		if g < 1 || g > 4 {
			die("档位 1~4")
		}
		fmt.Println("切换档位:", ok(d.SetGear(g)))
	case "smart":
		need(args, 1)
		if parseOnOff(args[0]) {
			fmt.Println("进入智能变频:", ok(d.StartSmart()))
		} else {
			fmt.Println("退出智能变频:", ok(d.EndSmart()))
		}
	case "rpm":
		need(args, 1)
		fmt.Println("设定转速:", ok(d.SetRPM(atoi(args[0]))))
	case "gear-rpm":
		need(args, 2)
		g, rpm := atoi(args[0]), atoi(args[1])
		if g < 1 || g > 4 {
			die("档位 1~4")
		}
		found := false
		for _, v := range protocol.GearRPMs[g] {
			found = found || v == rpm
		}
		if !found {
			fmt.Printf("提示：官方档位%d可选 %v，%d 非官方值\n", g, protocol.GearRPMs[g], rpm)
		}
		fmt.Println("设定档位转速:", ok(d.SetGearRPM(g, rpm)))
	case "power":
		need(args, 1)
		if args[0] != "on" {
			die("仅支持 power on")
		}
		fmt.Println("开机:", ok(d.PowerOn()))
	case "autostart":
		need(args, 1)
		fmt.Println("自动启动:", ok(d.SetAutoStart(parseOnOff(args[0]))))
	case "smartstop":
		need(args, 1)
		m := map[string]protocol.SmartStop{"off": 0, "instant": 1, "delay": 2}
		v, found := m[args[0]]
		if !found {
			die("smartstop 取值 off|instant|delay")
		}
		fmt.Println("智能启停:", ok(d.SetSmartStop(v)))
	case "led":
		need(args, 1)
		fmt.Println("档位灯:", ok(d.SetGearLED(parseOnOff(args[0]))))
	case "rgb":
		need(args, 1)
		gear := true
		if len(args) > 1 {
			gear = parseOnOff(args[1])
		}
		fmt.Println("RGB:", ok(d.SetRGBLed(parseOnOff(args[0]), gear)))
	case "light":
		runLight(d, args)
	case "send":
		need(args, 1)
		c, err := strconv.ParseUint(args[0], 16, 8)
		if err != nil {
			die("cmd 应为 16 进制字节")
		}
		if byte(c) == protocol.CmdStartFactory || byte(c) == protocol.CmdResetDevice {
			die("拒绝发送工厂模式/重置指令（含义未验证，可能导致设备异常）")
		}
		payload, err := hex.DecodeString(strings.Join(args[1:], ""))
		if err != nil {
			die("payload 应为 16 进制")
		}
		fmt.Printf(">> % x\n", protocol.Build(byte(c), payload))
		if r, err := d.Request(byte(c), payload, 3); err == nil {
			fmt.Printf("<< % x\n", r)
		} else {
			fmt.Println("<< (无应答)")
		}
	default:
		fmt.Println(usage)
		os.Exit(2)
	}
}

func runLight(d *device.Device, args []string) {
	fs := flag.NewFlagSet("light", flag.ExitOnError)
	speedS := fs.String("speed", "", "fast|medium|slow|数字")
	bright := fs.Int("bright", 100, "亮度 0-100")
	fs.Parse(args)
	rest := fs.Args()
	need(rest, 1)
	eff := rest[0]
	var cols []protocol.Color
	if eff != "smart" {
		for _, s := range rest[1:] {
			c, err := protocol.ParseColor(s)
			if err != nil {
				die("%v", err)
			}
			cols = append(cols, c)
		}
	}
	speed := byte(10)
	if eff == "streamer" {
		speed = 5
	}
	if *speedS != "" {
		if v, found := protocol.RGBSpeed[*speedS]; found {
			speed = v
		} else {
			speed = byte(atoi(*speedS))
		}
	}
	br := byte(max(0, min(100, *bright)))

	switch eff {
	case "on", "off":
		state := "关"
		if d.RGBPower(eff == "on") {
			state = "开"
		}
		fmt.Println("灯光:", state)
		return
	case "smart":
		lvl := 1
		if len(rest) > 1 {
			lvl = atoi(rest[1])
		}
		fmt.Println("温控灯效:", ok(d.RGBSmart(byte(lvl))))
		return
	}
	needCols := map[string]bool{"pure": true, "breathe": true, "rotate": true, "multi": true, "leds": true}
	if needCols[eff] && len(cols) == 0 {
		die("%s 需要至少一个颜色", eff)
	}
	var e *protocol.RGBEffect
	switch eff {
	case "pure":
		e = protocol.Pure(cols[0], br)
	case "breathe":
		e = protocol.Breathe(cols, speed, br)
	case "rotate":
		e = protocol.Rotate(cols, speed, br)
	case "streamer":
		e = protocol.Streamer(speed, br)
	case "multi":
		e = protocol.Multicolor(cols, br)
	case "leds":
		e = protocol.PerLED(cols, br)
	default:
		fmt.Println(usage)
		os.Exit(2)
	}
	d.RGBSmart(0) // 先退出温控灯效，否则自定义灯效不生效
	if err := d.UploadRGB(e); err != nil {
		die("%v", err)
	}
	fmt.Printf("上传灯效 %s: 成功\n", eff)
}

func runAuto(addr string, args []string) {
	fs := flag.NewFlagSet("auto", flag.ExitOnError)
	o := fancurve.Options{Addr: addr}
	fs.StringVar(&o.CurveFile, "curve", "", `自定义曲线 JSON：{"cpu":[[40,1300],[70,2700]],"gpu":[...]}`)
	fs.IntVar(&o.Mode, "mode", -1, "官方曲线序号 0 静音 / 1 性能 / 2 自定义（默认用官方当前所选）")
	fs.BoolVar(&o.Step, "step", false, "阶梯曲线（官方行为），默认线性插值")
	fs.DurationVar(&o.Interval, "interval", 2*time.Second, "采样/下发间隔")
	fs.Float64Var(&o.Smoothing, "smoothing", 0.4, "温度 EMA 系数 0~1，越小越平滑")
	fs.DurationVar(&o.DownDelay, "down-delay", 10*time.Second, "降速前需持续的时间")
	fs.IntVar(&o.DownStep, "down-step", 200, "每次最多降多少 rpm")
	fs.IntVar(&o.ExitGear, "exit-gear", 2, "退出时恢复的档位 1~4")
	fs.BoolVar(&o.DryRun, "dry-run", false, "只计算不下发")
	dur := fs.Duration("duration", 0, "运行多久后自动退出（0 = 一直运行）")
	fs.Parse(args)
	if o.ExitGear < 1 || o.ExitGear > 4 {
		die("exit-gear 取值 1~4")
	}
	if officialRunning() {
		fmt.Println("⚠ 检测到飞智空间站正在运行，它会覆盖本程序的转速设置，建议先退出。")
	}
	ctx, cancel := signalCtx()
	defer cancel()
	if *dur > 0 {
		var c2 context.CancelFunc
		ctx, c2 = context.WithTimeout(ctx, *dur)
		defer c2()
	}
	fancurve.Run(ctx, o)
}
