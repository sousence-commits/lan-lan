#pragma once
// FileTransfer.h — 并行多流文件传输（冲网卡极限的核心）
//
// 发送端：把文件按字节范围切成 N 段，每段一条 TCP 连接（CH_FILE 通道），
//         各段在独立线程里以大块（默认 1MB）发送 => 多流并行逼近网卡极限。
// 接收端：收到 FILE_OFFER 后预分配目标文件，每条流按 offset 用 pwrite/WriteFile
//         原子写入对应区间，累计字节达到 totalSize 即完成并回 FILE_DONE。
#include "Config.h"
#include "Peer.h"
#include "EventQueue.h"
#include "Protocol.h"
#include "BinBuf.h"
#include <string>
#include <map>
#include <memory>
#include <mutex>
#include <condition_variable>
#include <atomic>
#include <thread>
#include <vector>

namespace lanc {

// 发送会话
struct SendSession {
    uint32_t fileId = 0;
    std::string fileName;
    uint64_t fileSize = 0;
    int streams = 0;
    Peer peer;
    std::atomic<uint64_t> sentBytes{0};
    std::atomic<bool> cancelled{false};
    std::atomic<int> ackState{0};   // 0=等待 1=ready 2=reject
    std::mutex ackMtx;
    std::condition_variable ackCv;
    std::atomic<bool> finished{false};
    std::atomic<int> errCount{0};
    std::string errMsg;
    std::mutex errMtx;
};

// 接收会话
struct RecvSession {
    uint32_t fileId = 0;
    std::string fileName;
    uint64_t totalSize = 0;
    int expectedStreams = 0;
    std::atomic<uint64_t> receivedBytes{0};
    std::atomic<bool> complete{false};
    std::string receivePath;
    // 平台文件句柄
    #ifdef _WIN32
    void* handle = nullptr;          // HANDLE
    std::string widePath;            // 宽字符路径（支持中文文件名）
    #else
    int fd = -1;
    #endif
    std::mutex ioMtx;                // 保护句柄
    Peer peer;
};

class FileTransferManager {
public:
    FileTransferManager(const Config& cfg, EventQueue& ev);
    ~FileTransferManager();

    // ---- 发送端 ----
    // 向 peer 发送文件（非阻塞，内部起协调线程 + N 条流线程）。返回 fileId（0=失败）
    uint32_t startSend(const Peer& peer, const std::string& filePath);
    // 收到 FILE_ACK：status 0=ready 1=reject
    void notifyAck(uint32_t fileId, uint8_t status);
    // 收到 FILE_DONE（接收端收完）
    void notifyDone(uint32_t fileId);
    void cancelSend(uint32_t fileId);

    // ---- 接收端 ----
    // 处理 FILE_OFFER：预分配文件、建会话、回 ACK ready。fileId 来自发送端。
    uint32_t acceptOffer(const Peer& peer, uint32_t fileId, const std::string& fileName,
                         uint64_t size, int streams, const std::string& destDir);
    void rejectOffer(uint32_t fileId, const std::string& reason);
    // 处理文件流的一个分块（LNode 从 socket 读到的原始字节，按 offset 写入）
    void handleStreamChunk(uint32_t fileId, uint64_t offset, const char* data, size_t len);
    void cancelRecv(uint32_t fileId);

    // 供 LNode 调用：发控制消息（offer/ack/done）到 peer
    // type 为 MsgType；fields 为 type 之后的字段字节（不含 type 本身）
    bool sendControl(const Peer& peer, uint16_t type, const std::vector<char>& fields);

private:
    void sendCoordinator(std::shared_ptr<SendSession> s, std::string filePath);
    void sendOneStream(std::shared_ptr<SendSession> s, const std::string& filePath,
                       uint64_t offset, uint64_t len);
    bool writeAt(RecvSession* rs, uint64_t offset, const char* data, size_t len);
    static std::string defaultReceiveDir();

    Config cfg_;
    EventQueue& ev_;
    std::mutex sessM_;
    std::map<uint32_t, std::shared_ptr<SendSession>> sends_;
    std::map<uint32_t, std::shared_ptr<RecvSession>> recvs_;
    std::vector<std::thread> coordThreads_;   // 协调线程（析构时 join，避免悬空）
    std::atomic<uint32_t> nextFileId_{1};
};

} // namespace lanc