#pragma once
// Config.h — 运行配置（header-only）
#include <string>
#include <cstdint>
#include "Protocol.h"

namespace lanc {

struct Config {
    uint16_t discPort      = DEFAULT_DISC_PORT;     // UDP 发现端口
    uint16_t servicePort   = DEFAULT_SERVICE_PORT;  // TCP 服务端口（消息+文件流）
    int parallelStreams    = 4;      // 文件并行流数（越大越能冲网卡极限，建议 4~8）
    int chunkSize          = 1024*1024;   // 每次读写块（1MB）
    int socketBuffer       = 4*1024*1024; // socket 收/发缓冲（4MB）
    int heartbeatSec       = 5;      // 心跳（announce）间隔秒
    int peerTimeoutSec     = 20;     // 超过此时长未心跳 => 判离线
    std::string receiveDir;          // 文件接收目录（空 => 系统下载目录）
    std::string displayName;         // 覆盖显示名（空 => 计算机名）
    bool autoAccept        = false;  // 自动接收文件（无需确认）
};

} // namespace lanc