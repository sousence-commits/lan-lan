#pragma once
// Discovery.h — UDP 发现协议（仿飞鸽传书 BR_ENTRY/ANSENTRY，增加心跳+超时+主动探测）
#include "Config.h"
#include "Peer.h"
#include "EventQueue.h"
#include "NetUtils.h"
#include <thread>
#include <atomic>
#include <string>
#include <vector>

namespace lanc {

class Discovery {
public:
    Discovery(const Config& cfg, const LocalInfo& self, PeerRegistry& reg, EventQueue& ev);
    ~Discovery();
    void start();          // 启动发现线程（非阻塞）
    void stop();           // 发 EXIT 并停线程
    bool isRunning() const { return running_; }
    // 主动探测：向广播发送 WHO，触发在线节点回 HERE（用于"刷新"）
    void probe();

private:
    void run();
    // 发送一个发现包到指定目标；broadcast=true 走广播地址
    void sendPacket(uint8_t cmd, const std::string& dstIp, uint16_t dstPort, bool broadcast);
    void buildOwn(DiscPacket& p, uint8_t cmd);

    Config cfg_;
    LocalInfo self_;
    PeerRegistry& reg_;
    EventQueue& ev_;
    std::atomic<bool> running_{false};
    std::thread th_;
    int udpFd_ = -1;
    uint32_t seq_ = 1;
};

} // namespace lanc