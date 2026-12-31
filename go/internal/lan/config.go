package lan

// Config 运行配置（对应 C++ 版 Config.h）
type Config struct {
	DiscPort       uint16 // UDP 发现端口（默认 41231）
	ServicePort    uint16 // TCP 服务端口：消息+文件流（默认 41232）
	ParallelStreams int    // 文件并行流数（默认 4）
	ChunkSize      int     // 每次读写块（默认 1MB）
	SocketBuffer   int     // socket 收/发缓冲（默认 4MB）
	HeartbeatSec   int     // 心跳（announce）间隔秒（默认 5）
	PeerTimeoutSec int     // 超过此时长未心跳 => 判离线（默认 15，约为 3 个心跳周期）
	ReceiveDir     string  // 文件接收目录（空 => 系统下载目录）
	DisplayName    string  // 覆盖显示名（空 => 计算机名）
	AutoAccept     bool    // 自动接收文件（无需确认）
}

const (
	DefaultDiscPort    = 41231
	DefaultServicePort = 41232
	DefaultHTTPPort    = 41233
)

// DefaultConfig 返回默认配置
func DefaultConfig() Config {
	return Config{
		DiscPort:        DefaultDiscPort,
		ServicePort:     DefaultServicePort,
		ParallelStreams: 4,
		ChunkSize:       1024 * 1024,
		SocketBuffer:    4 * 1024 * 1024,
		HeartbeatSec:    5,
		PeerTimeoutSec:  15,
	}
}