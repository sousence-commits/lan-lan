#pragma once
// EventQueue.h — 线程安全事件队列（核心线程 -> GUI 线程的安全桥，header-only）
#include <string>
#include <deque>
#include <mutex>
#include <cstdint>

namespace lanc {

enum class EvType {
    PeerJoin,      // 新节点加入
    PeerLeave,     // 节点离线/离开
    TextIn,        // 收到文本聊天
    FileOfferIn,   // 收到文件发送请求（待用户确认）
    FileAckIn,     // 收到文件就绪/拒绝回执（发送端用）
    FileDoneIn,    // 接收端确认收完（发送端用）
    FileProgress,  // 文件传输进度（含速度）
    TransferDone,  // 一次完整传输结束（成功）
    TransferFail,  // 传输失败
    Log            // 普通日志
};

struct Event {
    EvType type;
    std::string peerId;
    std::string peerName;
    std::string peerIp;
    std::string text;       // 聊天文本 / 日志内容
    std::string fileName;   // 文件相关名称
    uint32_t fileId = 0;
    uint64_t fileSize = 0;
    uint64_t transferred = 0;
    uint64_t total = 0;
    double speedBps = 0;    // 字节/秒
    uint8_t status = 0;     // ack: 0=ready 1=reject; 也用于 os
    std::string reason;
};

class EventQueue {
    mutable std::mutex m_;
    std::deque<Event> q_;
public:
    void push(Event e){
        std::lock_guard<std::mutex> lk(m_);
        q_.push_back(std::move(e));
    }
    bool pop(Event& e){
        std::lock_guard<std::mutex> lk(m_);
        if(q_.empty()) return false;
        e = std::move(q_.front());
        q_.pop_front();
        return true;
    }
    bool empty() const {
        std::lock_guard<std::mutex> lk(m_);
        return q_.empty();
    }
    size_t size() const {
        std::lock_guard<std::mutex> lk(m_);
        return q_.size();
    }
    void clear(){
        std::lock_guard<std::mutex> lk(m_);
        q_.clear();
    }
};

} // namespace lanc