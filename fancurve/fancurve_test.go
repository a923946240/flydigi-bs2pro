package fancurve

import "testing"

func TestBuiltinPresets(t *testing.T) {
	for power, cap := range PowerMax {
		ps := BuiltinPresets(power)
		if len(ps) != 2 || ps[0].Name != "静音模式" || ps[1].Name != "性能模式" {
			t.Fatalf("%s: %+v", power, ps)
		}
		for _, p := range ps {
			if len(p.CPU) != 8 {
				t.Errorf("%s %s: %d 个点", power, p.Name, len(p.CPU))
			}
			// 曲线最高点不超过该供电的转速上限（20V 上限 4000）
			if top := p.CPU.Lookup(100, false); top > float64(max(cap, 3500)) {
				t.Errorf("%s %s: 最高 %v 超过上限 %d", power, p.Name, top, cap)
			}
		}
	}
	// 与飞智空间站 9V 静音模式一致
	if got := BuiltinPresets("9v")[0].CPU.Lookup(80, true); got != 3000 {
		t.Errorf("9v 静音 80°C = %v，期望 3000", got)
	}
}

func TestLookup(t *testing.T) {
	c := Curve{{40, 1300}, {60, 2100}, {80, 3000}}
	cases := []struct {
		t    float64
		step bool
		want float64
	}{
		{20, false, 1300}, {50, false, 1700}, {70, false, 2550}, {95, false, 3000},
		{50, true, 1300}, {79.9, true, 2100}, {80, true, 3000},
	}
	for _, k := range cases {
		if got := c.Lookup(k.t, k.step); got != k.want {
			t.Errorf("Lookup(%v,%v) = %v，期望 %v", k.t, k.step, got, k.want)
		}
	}
}
