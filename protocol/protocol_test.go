package protocol

import (
	"bytes"
	"encoding/hex"
	"testing"
)

func mustHex(s string) []byte {
	b, err := hex.DecodeString(s)
	if err != nil {
		panic(err)
	}
	return b
}

// 实机抓到/发送过的帧
func TestBuild(t *testing.T) {
	cases := []struct {
		cmd     byte
		payload string
		want    string
	}{
		{CmdGetFirmware, "", "5aa5010203"},
		{CmdSetManualMode, "01", "5aa508030 10c"},
		{CmdFanSetSpeed, "dc05", "5aa52104dc0506"},
		{CmdFanSetSpeed, "ac0d", "5aa52104ac0dde"},
		{CmdSetGearLED, "00", "5aa54803004b"},
		{CmdRGBSetSmart, "00", "5aa5440300 47"},
	}
	for _, c := range cases {
		want := mustHex(stripSpaces(c.want))
		if got := Build(c.cmd, mustHex(c.payload)); !bytes.Equal(got, want) {
			t.Errorf("Build(%#x,%s) = %x, want %x", c.cmd, c.payload, got, want)
		}
	}
}

func stripSpaces(s string) string {
	return string(bytes.ReplaceAll([]byte(s), []byte(" "), nil))
}

func TestParsePulse(t *testing.T) {
	f, err := Parse(mustHex("5aa5ef0b4a0b01b80bb80b72064e"))
	if err != nil || !f.SumOK || f.Cmd != CmdPulse {
		t.Fatalf("parse: %+v %v", f, err)
	}
	p, err := DecodePulse(f.Payload)
	if err != nil {
		t.Fatal(err)
	}
	if !p.Open || p.Mode != ModeSmart || p.Power.String() != "QC" || !p.AutoStart ||
		p.SmartStop != 2 || !p.GearLED || p.CurrentRPM != 3000 || p.TargetRPM != 3000 || p.Counter != 0x0672 {
		t.Errorf("pulse = %+v", p)
	}
}

func TestParseAck(t *testing.T) {
	// 0x21 应答，len=3 payload=01
	f, err := Parse(mustHex("5aa521030125"))
	if err != nil || f.Cmd != CmdFanSetSpeed || !bytes.Equal(f.Payload, []byte{1}) || !f.SumOK {
		t.Fatalf("%+v %v", f, err)
	}
}

// 与官方配置文件中保存的流光灯效逐字节一致
func TestStreamerMatchesOfficial(t *testing.T) {
	e := Streamer(5, 100)
	b := e.Bytes()
	if len(b) != RGBCfgLen {
		t.Fatalf("len %d", len(b))
	}
	if !bytes.Equal(b[:6], []byte{0, 2, 0, 5, 5, 100}) {
		t.Errorf("header %x", b[:6])
	}
	led0 := mustHex("0000ff007f7f00ff007f7f00ff00007f007f")
	led1 := mustHex("007f7f00ff007f7f00ff00007f007f0000ff")
	if !bytes.Equal(b[6:6+18], led0) || !bytes.Equal(b[6+30:6+30+18], led1) {
		t.Errorf("led0 %x led1 %x", b[6:24], b[36:54])
	}
	ch := e.Chunks()
	if len(ch) != 31 || ch[30][0] != 30 || len(ch[30]) != 11 {
		t.Errorf("chunks %d", len(ch))
	}
}
