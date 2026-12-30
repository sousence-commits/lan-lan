#pragma once
// LNode.h — 局域网通信节点门面（GUI 调用的核心 API）
// 整合：本机信息、peer 注册表、UDP 发现、TCP 服务（消息+文件流）、文件传输、事件泵。
#include "Config.h"
#include "Peer.h"
#include "EventQueue.h"
#include "Discovery.h"
#include "FileTransfer.h"
#include "NetUtils.h"
#include <thread>
#include <atomic>
#include <string>
#include <vector>
#include <map>
#include <memory>
#include <mutex>

namespace lanc {

class LNode {
public:
    explicit LNode(const Config& cfg = Config{});
    ~LNode();
    bool start();                       // 启动（监听 + 发现）
    void stop();                        // 停止（发 EXIT + 清理）

    const LocalInfo& self() const { return self_; }
    const Config& config() const { return cfg_; }

    std::vector<Peer> peers() const;    // 在线 peer 快照
    bool sendText(const Peer& peer, const std::string& text);
    uint32_t sendFile(const Peer& peer, const std::string& filePath); // 非阻塞
    void acceptFile(uint32_t fileId);   // GUI 确认接收
    void rejectFile(uint32_t fileId, const std::string& reason);
    void refresh();                     // 主动探测在线节点

    // 事件泵：GUI 定时器调用，取出所有待处理事件
    int pollEvents(std::vector<Event>& out);

    // 待确认的文件接收（GUI 查询）
    bool hasPendingOffer(uint32_t fileId);

private:
    void acceptLoop();
    void handleMsgConnection(int fd, const std::string& peerIp, uint16_t peerPort);
    void handleFileStream(int fd, const std::string& peerIp, uint16_t peerPort);
    bool peerAddr(int fd, std::string& ip, uint16_t& port); // 远端 IP+端口（来自 socket）
    Peer resolvePeer(const std::string& ip, uint16_t port); // 注册表找不到时用远端端口兜底

    struct PendingOffer {
        Peer peer;
        std::string fileName;
        uint64_t size = 0;
        int streams = 0;
    };

    Config cfg_;
    LocalInfo self_;
    PeerRegistry reg_;
    EventQueue ev_;
    std::unique_ptr<Discovery> disc_;
    std::unique_ptr<FileTransferManager> ftm_;
    int listenFd_ = -1;
    std::atomic<bool> running_{false};
    std::thread acceptTh_;
    std::mutex pendM_;
    std::map<uint32_t, PendingOffer> pending_;
    bool wsaReady_ = false;
};

} // namespace lanc