//go:build windows

package lan

// Socket 选项（Windows）：SO_BROADCAST 等。
// Windows 的 socket 是 syscall.Handle，与 POSIX 的 int fd 类型不同，需分平台编译。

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
		setErr = syscall.SetsockoptInt(syscall.Handle(fd), syscall.SOL_SOCKET, syscall.SO_BROADCAST, 1)
	})
	return setErr
}