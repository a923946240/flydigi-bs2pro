# flydigi-bs2pro

飞智 BS2 Pro 散热器的第三方开源控制工具（Windows）：托盘程序 + 控制面板 + 命令行。
不需要官方「飞智空间站」，也不需要管理员权限。

> 非官方项目，与飞智（Flydigi）无关。协议通过分析官方客户端得到，仅用于让自己的设备与本软件互通。
> 使用风险自负；本工具刻意不提供工厂模式、重置等含义未验证的指令。

| 概览 | 风扇曲线 | 灯效 |
|---|---|---|
| ![概览](docs/overview.png) | ![风扇](docs/fan.png) | ![灯效](docs/light.png) |

## 功能

- **温控调速**：按 CPU / GPU 温度查曲线自动调速（替代官方「智能变频」）；内置官方的静音 / 性能曲线（按 5V/9V/20V 供电自动选择；装了飞智空间站时优先读取它的曲线配置），也可以在面板里拖动编辑自己的曲线；线性或阶梯插值、温度平滑、降速迟滞
- **风扇**：手动档位 1~4、固定转速
- **RGB 灯效**：纯色、呼吸、旋转、流光、三色分区、逐灯颜色（官方没有）、设备内置温控变色；速度与亮度可调
- **设备设置**：上电自启、智能启停、档位指示灯
- **托盘**：图标颜色反映状态，悬停看转速和温度，右键快速切换模式；可设开机启动
- 自动识别 Windows 已配对的 BS2 / BS2 Pro，断线自动重连

已在 BS2 Pro（固件 0.0.3.5）实机验证。BS1 / BS2 协议相同但未测试。

## 使用

1. 在 Windows「设置 → 蓝牙和设备」中配对 BS2 Pro
2. **退出飞智空间站**（同一时间只能有一个程序连接设备，否则会连接失败或互相覆盖设置）
3. 运行 `bs2pro-gui.exe`；关闭面板窗口后程序留在托盘，托盘「退出」会把设备恢复到设定档位

需要 Windows 10/11（WebView2 运行时，Win11 自带）。

### 命令行

```powershell
.\bs2pro.exe info                         # 固件、供电、转速、状态
.\bs2pro.exe monitor                      # 实时状态
.\bs2pro.exe gear 3                       # 手动档位
.\bs2pro.exe smart on; .\bs2pro.exe rpm 2500
.\bs2pro.exe light -bright 60 pure ff6090
.\bs2pro.exe light -speed slow breathe red blue
.\bs2pro.exe light leds red orange yellow green cyan purple
.\bs2pro.exe auto                         # 命令行版温控调速，Ctrl+C 退出
.\bs2pro.exe auto -curve my.json          # {"cpu":[[40,1300],[70,2700],[85,3300]]}
```

有多台设备或自动识别失败时，用 `-addr AA:BB:CC:DD:EE:FF` 指定。

## 构建

需要 Go 1.26+，无 CGO。

```powershell
go install github.com/a923946240/flydigi-bs2pro/cmd/bs2pro@latest   # 只装命令行
# 或克隆后本地构建：
go test ./...
go build -o bs2pro.exe ./cmd/bs2pro
go build -ldflags "-H windowsgui -s -w" -o bs2pro-gui.exe ./cmd/bs2pro-gui
```

## 目录

| 路径 | 内容 |
|---|---|
| `protocol/` | 帧编解码、指令表、心跳解析、RGB 灯效生成（含单元测试） |
| `device/` | BLE 传输（[tinygo.org/x/bluetooth](https://github.com/tinygo-org/bluetooth)，WinRT）、已配对设备查找、高层 API |
| `temps/` | 温度：CPU 取 ACPI 热区（PDH），GPU 取 nvidia-smi |
| `fancurve/` | 曲线插值、温度平滑与降速迟滞、读取官方曲线配置 |
| `cmd/bs2pro/` | 命令行 |
| `cmd/bs2pro-gui/` | 托盘程序：后台服务（唯一持有设备连接）、WebView2 面板、托盘菜单 |
| `cmd/bs2pro-gui/ui/index.html` | 面板页面，内嵌进 exe，经 WebView2 `Bind` 与 Go 通信，不监听任何端口 |

配置与日志：`%APPDATA%\bs2pro\`。开机启动写入 `HKCU\Software\Microsoft\Windows\CurrentVersion\Run`。

## 协议

BLE GATT：服务 `FFF0`，写 `FFF2`，通知 `FFF1`。

```
帧:  5A A5 | cmd | len | payload | sum
     len = len(payload) + 2
     sum = (cmd + len + payload 各字节) & 0xFF
     多字节整数小端；请求类指令应答 payload[0] != 0 表示成功
```

| cmd | 作用 | payload |
|---|---|---|
| `0x01` | 固件版本 | → 4 字节 |
| `0x04` | MAC | → 6 字节 |
| `0x05` | 开机 | |
| `0x07` | 供电类型 | → 1 无 / 2 QC / 3 PD |
| `0x08` | 手动档位 | 档位 1~4 |
| `0x0B` | UUID | → 13 字节 |
| `0x0C` | 上电自启 | 1 开 / 2 关 |
| `0x0D` | 智能启停 | 0 关 / 1 即时 / 2 延时 |
| `0x0E` | 档位灯 + RGB 总开关 | [档位灯 1关/2开, RGB 1关/2开] |
| `0x21` | 设定转速（智能变频下） | rpm u16 |
| `0x22` | 查询转速 | → 当前 u16, 目标 u16 |
| `0x23` / `0x24` | 进入 / 退出智能变频 | |
| `0x26` | 修改档位转速 | [档位-1, rpm u16] |
| `0x41` / `0x47` / `0x43` | RGB 准备 / 分包传输 / 完成 | `0x47`: [序号, 10 字节] |
| `0x44` | 内置温控灯效 | 0 关 / 1~4 / 5 超频 |
| `0x45` / `0x46` | RGB 是否开启 / 开关 | 0 / 1 |
| `0x48` | 档位指示灯 | 0 / 1 |
| `0xEF` | 设备心跳（主动推送） | 状态位 + 当前/目标转速 |

**心跳 `0xEF`**：`p[0]` bit0=0 开机、bit1-2 档位、bit5-6 供电；`p[1]` bit0 智能变频、bit1 上电自启、bit2-3 智能启停；`p[2]` bit0 档位灯；`p[3:5]` 当前转速；`p[5:7]` 目标转速。

**RGB 配置（306 字节）**：`[00 02] [循环起始帧] [循环结束帧] [帧间隔 快5/中10/慢15] [亮度 0~100]` + 10 颗灯 × 10 帧 × RGB。设备在起止帧之间循环并渐变；BS2 Pro 实际使用前 6 颗灯。

智能变频模式下需要主机持续下发转速，否则设备会回落到手动档位。

## License

[MIT](LICENSE)
