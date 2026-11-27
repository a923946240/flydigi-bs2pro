package main

import (
	"bytes"
	"encoding/binary"
	"math"
)

// makeIcon 生成 32×32 的风扇图标（ICO，32 位 BGRA DIB），bg 为圆底颜色。
func makeIcon(bg [3]byte) []byte {
	const n = 32
	px := make([]byte, n*n*4) // BGRA，自下而上
	c := float64(n-1) / 2
	for y := 0; y < n; y++ {
		for x := 0; x < n; x++ {
			dx, dy := float64(x)-c, float64(y)-c
			r := math.Hypot(dx, dy)
			var col [3]byte
			var a float64
			switch {
			case r <= 15.5:
				col, a = bg, math.Min(1, 15.5-r+0.5)
				th := math.Atan2(dy, dx)
				// 三片弯曲叶片 + 轮毂
				blade := math.Sin(3*th+r*0.28) > 0.35 && r > 4 && r < 12.5
				if r < 3.6 || blade {
					col = [3]byte{255, 255, 255}
				}
			}
			if a <= 0 {
				continue
			}
			i := ((n-1-y)*n + x) * 4
			px[i], px[i+1], px[i+2], px[i+3] = col[2], col[1], col[0], byte(255*a)
		}
	}
	var b bytes.Buffer
	w := func(v any) { _ = binary.Write(&b, binary.LittleEndian, v) }
	mask := make([]byte, n*4) // AND 掩码：32 行 × 4 字节，全 0（用 alpha）
	imgSize := 40 + len(px) + len(mask)
	// ICONDIR
	w(uint16(0))
	w(uint16(1))
	w(uint16(1))
	// ICONDIRENTRY
	b.WriteByte(n)
	b.WriteByte(n)
	b.WriteByte(0)
	b.WriteByte(0)
	w(uint16(1))
	w(uint16(32))
	w(uint32(imgSize))
	w(uint32(6 + 16))
	// BITMAPINFOHEADER
	w(uint32(40))
	w(int32(n))
	w(int32(n * 2))
	w(uint16(1))
	w(uint16(32))
	w(uint32(0))
	w(uint32(len(px) + len(mask)))
	w(int32(0))
	w(int32(0))
	w(uint32(0))
	w(uint32(0))
	b.Write(px)
	b.Write(mask)
	return b.Bytes()
}

var (
	iconOnline  = makeIcon([3]byte{0x25, 0x63, 0xeb}) // 蓝：已连接
	iconOffline = makeIcon([3]byte{0x8a, 0x8f, 0x98}) // 灰：未连接
	iconHot     = makeIcon([3]byte{0xe8, 0x59, 0x0c}) // 橙：高转速
)
