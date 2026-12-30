package lan

// NetUtils.go — 本机信息 / 平台标识（对应 C++ 版 NetUtils.cpp 的纯查询部分）

import (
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
				info.IPs = append(info.IPs, s)
			}
		}
	}

	if len(info.IPs) == 0 {
		info.PreferredIP = "127.0.0.1"
	} else {
		info.PreferredIP = info.IPs[0]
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