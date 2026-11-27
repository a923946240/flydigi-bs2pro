package protocol

import (
	"encoding/hex"
	"fmt"
	"strings"
)

// RGB 灯效配置 = 306 字节，整体下发（设备不可回读）:
//
//	[0:2] 版本 00 02 | [2] LoopStart | [3] LoopEnd | [4] 帧间隔(官方 快5/中10/慢15)
//	[5] 亮度 0~100   | [6:] 10 颗灯 × 10 帧 × RGB
//
// 设备在 LoopStart..LoopEnd 间循环播放帧并渐变，BS2 Pro 实际使用 6 颗灯。
// 下发: 0x41 准备 → 0x47 分包([序号]+10 字节，共 31 包) → 0x43 完成
const (
	RGBLEDs   = 10
	RGBFrames = 10
	RGBCfgLen = 6 + RGBLEDs*RGBFrames*3
	RGBChunk  = 10
)

// RGBSpeed 官方速度档。
var RGBSpeed = map[string]byte{"fast": 5, "medium": 10, "slow": 15}

type Color [3]byte

var Black = Color{}

var namedColors = map[string]string{
	"red": "ff0000", "green": "00ff00", "blue": "0000ff", "white": "ffffff", "yellow": "ffff00",
	"cyan": "00ffff", "purple": "ff00ff", "orange": "ff7f00", "pink": "ff6090", "off": "000000",
}

// ParseColor 解析 RRGGBB / #RRGGBB / 颜色名。
func ParseColor(s string) (Color, error) {
	h, ok := namedColors[strings.ToLower(s)]
	if !ok {
		h = strings.TrimPrefix(s, "#")
	}
	b, err := hex.DecodeString(h)
	if err != nil || len(b) != 3 {
		return Color{}, fmt.Errorf("颜色格式应为 RRGGBB 或颜色名：%s", s)
	}
	return Color{b[0], b[1], b[2]}, nil
}

// RGBEffect Frames[灯][帧]，与官方 RGBConfig 结构一致。
type RGBEffect struct {
	LoopStart, LoopEnd byte
	Speed              byte
	Brightness         byte
	Frames             [RGBLEDs][RGBFrames]Color
}

func newEffect(speed, bright byte) *RGBEffect {
	if bright > 100 {
		bright = 100
	}
	return &RGBEffect{Speed: speed, Brightness: bright}
}

// Bytes 序列化为 306 字节。
func (e *RGBEffect) Bytes() []byte {
	out := make([]byte, 0, RGBCfgLen)
	out = append(out, 0, 2, e.LoopStart, e.LoopEnd, e.Speed, e.Brightness)
	for _, led := range e.Frames {
		for _, c := range led {
			out = append(out, c[:]...)
		}
	}
	return out
}

// Chunks 返回 0x47 分包 payload（[序号] + 10 字节，不足补 0）。
func (e *RGBEffect) Chunks() [][]byte {
	data := e.Bytes()
	var out [][]byte
	for i := 0; i < len(data); i += RGBChunk {
		p := make([]byte, RGBChunk+1)
		p[0] = byte(i / RGBChunk)
		copy(p[1:], data[i:min(i+RGBChunk, len(data))])
		out = append(out, p)
	}
	return out
}

// Pure 纯色。
func Pure(c Color, bright byte) *RGBEffect {
	e := newEffect(10, bright)
	for i := range e.Frames {
		e.Frames[i][0] = c
	}
	return e
}

// Breathe 呼吸：偶数帧黑、奇数帧颜色，最多 5 色。
func Breathe(colors []Color, speed, bright byte) *RGBEffect {
	colors = colors[:min(len(colors), 5)]
	e := newEffect(speed, bright)
	e.LoopEnd = byte(min(len(colors)*2-1, 9))
	for i := range e.Frames {
		for j := 0; j < RGBFrames; j++ {
			if j%2 == 1 && j <= len(colors)*2 {
				e.Frames[i][j] = colors[j/2%len(colors)]
			}
		}
	}
	return e
}

// Rotate 旋转：6 颗灯颜色逐帧移位，最多 6 色。
func Rotate(colors []Color, speed, bright byte) *RGBEffect {
	colors = colors[:min(len(colors), 6)]
	e := newEffect(speed, bright)
	e.LoopEnd = 5
	for k := 0; k < 6; k++ {
		for l, c := range colors {
			e.Frames[k][(6+l-k)%6] = c
		}
	}
	return e
}

// Streamer 官方固定 6 色流光。
func Streamer(speed, bright byte) *RGBEffect {
	pal := []Color{{0, 0, 255}, {0, 127, 127}, {0, 255, 0}, {127, 127, 0}, {255, 0, 0}, {127, 0, 127}}
	e := newEffect(speed, bright)
	e.LoopEnd = 5
	for k := 0; k < 6; k++ {
		for u := 0; u < 6; u++ {
			e.Frames[k][u] = pal[(u+k%3)%6]
		}
	}
	return e
}

// Multicolor 三色分区：灯 0~2 与 3~5 各取一色。
func Multicolor(colors []Color, bright byte) *RGBEffect {
	e := newEffect(10, bright)
	for j := 0; j < 3; j++ {
		c := colors[j%len(colors)]
		e.Frames[j][0] = c
		e.Frames[j+3][0] = c
	}
	return e
}

// PerLED 每颗灯单独静态颜色（官方未提供）。
func PerLED(colors []Color, bright byte) *RGBEffect {
	e := newEffect(10, bright)
	for i, c := range colors[:min(len(colors), RGBLEDs)] {
		e.Frames[i][0] = c
	}
	return e
}
