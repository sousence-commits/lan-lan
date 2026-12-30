#pragma once
// Peer.h — 节点（peer）数据模型 + 线程安全注册表（header-only）
#include <string>
#include <vector>
#include <map>
#include <mutex>
#include <cstdint>
#include <chrono>

namespace lanc {

struct Peer {
    std::string key;       // "ip:port" 唯一键
    std::string name;      // 显示名（计算机名）
    std::string host;      // 主机名
    std::string ip;        // IPv4
    uint16_t port = 0;     // TCP 服务端口
    uint8_t os = 0;        // 0=win 1=mac 2=linux
    uint64_t lastSeen = 0; // 毫秒时间戳
    bool online = true;
};

inline uint64_t nowMs(){
    using namespace std::chrono;
    return duration_cast<milliseconds>(steady_clock::now().time_since_epoch()).count();
}

// 线程安全 peer 注册表
class PeerRegistry {
    mutable std::mutex m_;
    std::map<std::string, Peer> peers_;
public:
    // 新增或更新；返回 true 表示首次加入（新节点）
    bool upsert(const Peer& p){
        std::lock_guard<std::mutex> lk(m_);
        auto it = peers_.find(p.key);
        bool isNew = (it == peers_.end());
        peers_[p.key] = p;
        peers_[p.key].lastSeen = nowMs();
        peers_[p.key].online = true;
        return isNew;
    }
    bool remove(const std::string& key){
        std::lock_guard<std::mutex> lk(m_);
        return peers_.erase(key) > 0;
    }
    void markOffline(const std::string& key){
        std::lock_guard<std::mutex> lk(m_);
        auto it = peers_.find(key);
        if(it!=peers_.end()){ it->second.online=false; it->second.lastSeen=nowMs(); }
    }
    std::vector<Peer> snapshot() const {
        std::lock_guard<std::mutex> lk(m_);
        std::vector<Peer> v;
        v.reserve(peers_.size());
        for(auto& kv: peers_) v.push_back(kv.second);
        return v;
    }
    bool get(const std::string& key, Peer& out) const {
        std::lock_guard<std::mutex> lk(m_);
        auto it = peers_.find(key);
        if(it==peers_.end()) return false;
        out = it->second;
        return true;
    }
    size_t count() const {
        std::lock_guard<std::mutex> lk(m_);
        return peers_.size();
    }
    // 超时清理：lastSeen 超时的节点标离线，返回被标记的 key
    std::vector<std::string> reapOffline(uint64_t timeoutMs){
        uint64_t now = nowMs();
        std::lock_guard<std::mutex> lk(m_);
        std::vector<std::string> dead;
        for(auto& kv: peers_){
            if(kv.second.online && now - kv.second.lastSeen > timeoutMs){
                kv.second.online = false;
                dead.push_back(kv.first);
            }
        }
        return dead;
    }
};

} // namespace lanc