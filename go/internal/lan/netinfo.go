package lan

// NetUtils.go — 本机信息 / 平台标识（对应 C++ 版 NetUtils.cpp 的纯查询部分）

import (
	"fmt"
	"net"
	"os"
	"runtime"
	"strings"
)

// LocalInfo 本机信息快照
type LocalInfo struct {
	ComputerName string   // 计算机名（作为显示名）
	HostName     string   // 主机名
	IPs          []string // 本机所有 IPv4（点分十进制）
	PreferredIP  string   // 首选 IPv4
	MACs         []string // 本机所有网卡 MAC（小写冒号分隔）——识别同一台机器用（IP 会变、名称可能重复）
	PrefMAC      string   // 首选网卡 MAC（与实际发广播的网卡一致；识别自己用，见 primaryMAC）
}

// GetLocalInfo 获取本机信息
func GetLocalInfo() LocalInfo {
	var info LocalInfo
	host, err := os.Hostname()
	if err == nil {
		info.HostName = host
		info.ComputerName = host
	}
	if info.ComputerName == "" {
		info.ComputerName = "LAN-Node"
	}

	ifaces, err := net.Interfaces()
	if err == nil {
		for _, ifi := range ifaces {
			if ifi.Flags&net.FlagLoopback != 0 {
				continue
			}
			var ips []string
			addrs, _ := ifi.Addrs()
			for _, a := range addrs {
				ipnet, ok := a.(*net.IPNet)
				if !ok {
					continue
				}
				ip4 := ipnet.IP.To4()
				if ip4 == nil {
					continue
				}
				s := ip4.String()
				if strings.HasPrefix(s, "127.") || strings.HasPrefix(s, "0.") {
					continue
				}
				ips = append(ips, s)
			}
			info.IPs = append(info.IPs, ips...)
			// 网卡 MAC：识别同一台机器用（比 IP 更可靠——IP 会变、名称可能重复）；
			// 跳过无效/全零 MAC（部分虚拟网卡会出现）
			if ha := ifi.HardwareAddr; len(ha) >= 6 && !isZeroMAC(ha) {
				m := formatMAC(ha)
				info.MACs = append(info.MACs, m)
				// 首选 MAC = 与实际发广播的网卡（带 IPv4 的那块）一致的 MAC。
				// 不能取 MACs[0]：macOS 上 Thunderbolt/网桥等虚拟网卡（anpi*/bridge*）
				// 排在物理网卡前面，会把「另一块网卡的 MAC」当成自己发出去，
				// 而真正收发用的 en0 的 MAC 不在其中 => 自己把自己认成朋友。
				if len(ips) > 0 && info.PrefMAC == "" {
					info.PrefMAC = m
				}
			}
		}
	}

	if len(info.IPs) == 0 {
		info.PreferredIP = "127.0.0.1"
	} else {
		info.PreferredIP = info.IPs[0]
	}
	// 找不到带 IPv4 的网卡时（极少数环境），退回第一块有效网卡的 MAC
	if info.PrefMAC == "" && len(info.MACs) > 0 {
		info.PrefMAC = info.MACs[0]
	}
	return info
}

// SubnetBroadcast 按 /24 推算子网广播地址（192.168.1.5 -> 192.168.1.255）
func SubnetBroadcast(ip string) string {
	last := strings.LastIndex(ip, ".")
	if last < 0 {
		return "255.255.255.255"
	}
	return ip[:last+1] + "255"
}

// PlatformID 0=Windows 1=macOS 2=Linux/其它
func PlatformID() int {
	switch runtime.GOOS {
	case "windows":
		return 0
	case "darwin":
		return 1
	default:
		return 2
	}
}

// PlatformName windows / macos / linux
func PlatformName() string {
	switch runtime.GOOS {
	case "windows":
		return "windows"
	case "darwin":
		return "macos"
	default:
		return "linux"
	}
}

// formatMAC 规范化为小写冒号分隔（取前 6 字节，兼容 EUI-64 的 8 字节形式）
func formatMAC(ha net.HardwareAddr) string {
	if len(ha) < 6 {
		return ""
	}
	b := make([]byte, 6)
	copy(b, ha[:6])
	return fmt.Sprintf("%02x:%02x:%02x:%02x:%02x:%02x", b[0], b[1], b[2], b[3], b[4], b[5])
}

// isZeroMAC 全零 MAC 视为无效（部分虚拟网卡会出现）
func isZeroMAC(ha net.HardwareAddr) bool {
	for _, b := range ha[:6] {
		if b != 0 {
			return false
		}
	}
	return true
}