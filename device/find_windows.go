package device

import (
	"errors"
	"fmt"
	"strings"

	"golang.org/x/sys/windows/registry"
)

// ErrNotPaired 没有找到已配对的 BS2 系列设备。
var ErrNotPaired = errors.New("没有找到已配对的飞智 BS2 / BS2 Pro，请先在 Windows 蓝牙设置中配对")

// FindPaired 在 Windows 已配对的 BLE 设备中查找飞智 BS1/BS2/BS2 Pro，返回其 MAC（AA:BB:CC:DD:EE:FF）。
// 数据来自 HKLM\SYSTEM\CurrentControlSet\Enum\BTHLE\Dev_<mac>\<实例>\FriendlyName，普通用户可读。
func FindPaired() (string, error) {
	const root = `SYSTEM\CurrentControlSet\Enum\BTHLE`
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, root, registry.ENUMERATE_SUB_KEYS)
	if err != nil {
		return "", fmt.Errorf("读取已配对设备失败: %w", err)
	}
	defer k.Close()
	devs, err := k.ReadSubKeyNames(-1)
	if err != nil {
		return "", err
	}
	for _, dev := range devs {
		hex, ok := strings.CutPrefix(strings.ToLower(dev), "dev_")
		if !ok || len(hex) != 12 {
			continue
		}
		dk, err := registry.OpenKey(k, dev, registry.ENUMERATE_SUB_KEYS)
		if err != nil {
			continue
		}
		insts, _ := dk.ReadSubKeyNames(-1)
		for _, inst := range insts {
			ik, err := registry.OpenKey(dk, inst, registry.QUERY_VALUE)
			if err != nil {
				continue
			}
			name, _, _ := ik.GetStringValue("FriendlyName")
			ik.Close()
			if isBS(name) {
				dk.Close()
				return formatMAC(hex), nil
			}
		}
		dk.Close()
	}
	return "", ErrNotPaired
}

func isBS(name string) bool {
	n := strings.ToLower(name)
	return strings.HasPrefix(n, "flydigi bs")
}

func formatMAC(hex string) string {
	u := strings.ToUpper(hex)
	parts := make([]string, 0, 6)
	for i := 0; i < 12; i += 2 {
		parts = append(parts, u[i:i+2])
	}
	return strings.Join(parts, ":")
}

// Resolve 地址为空时自动查找已配对设备。
func Resolve(addr string) (string, error) {
	if addr != "" {
		return addr, nil
	}
	return FindPaired()
}
