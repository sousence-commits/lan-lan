//go:build darwin

package lan

// UDP 发现端口共享绑定（macOS / BSD）。
// 发现端口固定为 41231、不随 HTTP/TCP 顺延；同机多实例用 SO_REUSEPORT 共享同一
// 发现端口，保证所有实例都在同一个发现频道上（否则顺延后的实例收不到局域网广播，
// 朋友列表为空）。

import (
	"context"
	"net"
	"strconv"
	"syscall"
)

func listenUDPReuse(port int) (*net.UDPConn, error) {
	lc := net.ListenConfig{
		Control: func(network, address string, c syscall.RawConn) error {
			var serr error
			if err := c.Control(func(fd uintptr) {
				if err := syscall.SetsockoptInt(int(fd), syscall.SOL_SOCKET, syscall.SO_REUSEADDR, 1); err != nil {
					serr = err
					return
				}
				_ = syscall.SetsockoptInt(int(fd), syscall.SOL_SOCKET, syscall.SO_REUSEPORT, 1)
			}); err != nil {
				return err
			}
			return serr
		},
	}
	pc, err := lc.ListenPacket(context.Background(), "udp4", "0.0.0.0:"+strconv.Itoa(port))
	if err != nil {
		return nil, err
	}
	uc, ok := pc.(*net.UDPConn)
	if !ok {
		pc.Close()
		return nil, net.InvalidAddrError("unexpected packet conn")
	}
	return uc, nil
}
