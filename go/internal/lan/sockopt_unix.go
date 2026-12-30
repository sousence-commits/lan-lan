//go:build !windows

package lan

// Socket 选项（Linux / macOS）：SO_BROADCAST 等。

import (
	"errors"
	"net"
	"syscall"
)

// setBroadcast 让 UDP socket 允许发送广播包
func setBroadcast(conn net.PacketConn) error {
	sc, ok := conn.(syscall.Conn)
	if !ok {
		return errors.New("conn 不支持 syscall 访问")
	}
	raw, err := sc.SyscallConn()
	if err != nil {
		return err
	}
	var setErr error
	raw.Control(func(fd uintptr) {
		setErr = syscall.SetsockoptInt(int(fd), syscall.SOL_SOCKET, syscall.SO_BROADCAST, 1)
	})
	return setErr
}