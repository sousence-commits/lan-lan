#pragma once
// NetUtils.h — 跨平台网络/系统工具（零依赖，仅标准库 + OS API）
// 供核心层使用：获取本机名/IP、socket 选项、监听端口创建。
#include <string>
#include <vector>
#include <cstdint>

namespace lanc {

// 本机信息快照
struct LocalInfo {
    std::string computerName;            // 计算机名（作为显示名，满足"以自己计算机命名"）
    std::string hostName;                // 主机名
    std::vector<std::string> ips;        // 本机所有 IPv4（点分十进制）
    std::string preferredIp;             // 首选 IPv4（用于显示与广播）
};

// 获取本机信息（计算机名 + 主机名 + IPv4 列表 + 首选 IP）
LocalInfo getLocalInfo();

// 给定一个 IPv4，推算其子网广播地址（如 192.168.1.5 -> 192.168.1.255）
std::string subnetBroadcast(const std::string& ip);

// ---- socket 选项（fd 为原生套接字描述符）----
void setSocketRecvBuffer(int fd, int bytes);
void setSocketSendBuffer(int fd, int bytes);
void setTcpNoDelay(int fd, bool on);
void setSocketReuseAddr(int fd, bool on);
bool setSocketBroadcast(int fd, bool on);

// 创建并绑定 TCP 监听 socket，返回 fd（失败返回 -1）
int createTcpListener(uint16_t port, int backlog = 64);

// 平台标识：0=Windows 1=macOS 2=Linux/其它
int platformId();
const char* platformName();

// 简单睡眠（毫秒），用于线程等待
void sleepMs(int ms);

} // namespace lanc