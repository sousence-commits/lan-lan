// Discovery.cpp — UDP 发现实现
#include "Discovery.h"
#include "Protocol.h"
#include "BinBuf.h"
#include <cstring>
#include <cstdio>

#ifdef _WIN32
  #include <winsock2.h>
  #include <ws2tcpip.h>
  #pragma comment(lib, "ws2_32.lib")
  using socklen_t = int;
  #define CLOSE_SOCKET closesocket
#else
  #include <unistd.h>
  #include <sys/socket.h>
  #include <netinet/in.h>
  #include <arpa/inet.h>
  #define SOCKET int
  #define INVALID_SOCKET (-1)
  #define CLOSE_SOCKET close
#endif

namespace lanc {

Discovery::Discovery(const Config& cfg, const LocalInfo& self, PeerRegistry& reg, EventQueue& ev)
    : cfg_(cfg), self_(self), reg_(reg), ev_(ev) {}

Discovery::~Discovery(){ stop(); }

void Discovery::buildOwn(DiscPacket& p, uint8_t cmd){
    p.cmd = cmd;
    p.name = cfg_.displayName.empty() ? self_.computerName : cfg_.displayName;
    p.host = self_.hostName;
    p.ip   = self_.preferredIp;
    p.port = cfg_.servicePort;
    p.os   = (uint8_t)platformId();
    p.seq  = seq_++;
}

void Discovery::sendPacket(uint8_t cmd, const std::string& dstIp, uint16_t dstPort, bool broadcast){
    if(udpFd_ < 0) return;
    DiscPacket p; buildOwn(p, cmd);
    BinWriter w; writeDiscPacket(w, p);
    const std::vector<char>& buf = w.data();

    sockaddr_in to{};
    to.sin_family = AF_INET;
    to.sin_port = htons(dstPort);
    to.sin_addr.s_addr = inet_addr(dstIp.c_str());

    ssize_t sent = sendto(udpFd_, buf.data(), (int)buf.size(), 0, (sockaddr*)&to, sizeof(to));
    (void)sent;
}

void Discovery::probe(){
    // 向广播发 WHO，触发现存节点回 HERE
    sendPacket(DISC_WHO, "255.255.255.255", cfg_.discPort, true);
    for(const auto& ip : self_.ips){
        sendPacket(DISC_WHO, subnetBroadcast(ip), cfg_.discPort, true);
    }
}

void Discovery::start(){
    if(running_) return;
    // 创建 UDP socket
    udpFd_ = (int)socket(AF_INET, SOCK_DGRAM, IPPROTO_UDP);
    if(udpFd_ == (int)INVALID_SOCKET){
        Event e; e.type=EvType::Log; e.text="发现: 无法创建 UDP socket"; ev_.push(e);
        return;
    }
    setSocketBroadcast(udpFd_, true);
    setSocketReuseAddr(udpFd_, true);
    // 接收超时 1s，便于检查停止标志
    #ifdef _WIN32
    { DWORD t=1000; setsockopt(udpFd_, SOL_SOCKET, SO_RCVTIMEO, (const char*)&t, sizeof(t)); }
    #else
    { struct timeval tv{1,0}; setsockopt(udpFd_, SOL_SOCKET, SO_RCVTIMEO, &tv, sizeof(tv)); }
    #endif

    sockaddr_in bindAddr{};
    bindAddr.sin_family = AF_INET;
    bindAddr.sin_addr.s_addr = htonl(INADDR_ANY);
    bindAddr.sin_port = htons(cfg_.discPort);
    if(bind(udpFd_, (sockaddr*)&bindAddr, sizeof(bindAddr))!=0){
        Event e; e.type=EvType::Log; e.text=("发现: 绑定端口 "+std::to_string(cfg_.discPort)+" 失败").c_str(); ev_.push(e);
        CLOSE_SOCKET(udpFd_); udpFd_=-1; return;
    }

    running_ = true;
    th_ = std::thread(&Discovery::run, this);
    // 启动即广播 ANNOUNCE + 主动 WHO 探测
    sendPacket(DISC_ANNOUNCE, "255.255.255.255", cfg_.discPort, true);
    probe();
}

void Discovery::stop(){
    // 发 EXIT 通知他人我离线
    sendPacket(DISC_EXIT, "255.255.255.255", cfg_.discPort, true);
    running_ = false;
    if(th_.joinable()) th_.join();
    if(udpFd_>=0){ CLOSE_SOCKET(udpFd_); udpFd_=-1; }
}

void Discovery::run(){
    uint64_t lastAnnounce = 0;
    uint64_t lastReap = nowMs();
    const uint64_t hbMs = (uint64_t)cfg_.heartbeatSec * 1000;
    const uint64_t reapMs = (uint64_t)cfg_.peerTimeoutSec * 1000;

    char buf[2048];
    while(running_){
        uint64_t now = nowMs();
        // 心跳
        if(now - lastAnnounce >= hbMs){
            sendPacket(DISC_ANNOUNCE, "255.255.255.255", cfg_.discPort, true);
            for(const auto& ip : self_.ips) sendPacket(DISC_ANNOUNCE, subnetBroadcast(ip), cfg_.discPort, true);
            lastAnnounce = now;
        }
        // 超时清理
        if(now - lastReap >= reapMs){
            auto dead = reg_.reapOffline(reapMs);
            for(const auto& k : dead){
                Peer p; if(reg_.get(k, p)){
                    Event e; e.type=EvType::PeerLeave; e.peerId=k; e.peerName=p.name; e.peerIp=p.ip;
                    ev_.push(e);
                }
            }
            lastReap = now;
        }
        // 接收
        sockaddr_in from{};
        socklen_t fl = sizeof(from);
        ssize_t n = recvfrom(udpFd_, buf, sizeof(buf), 0, (sockaddr*)&from, &fl);
        if(n <= 0) continue; // 超时或错误，继续循环检查停止/定时

        // 忽略自己发出的包
        char selfIp[64]; inet_ntop(AF_INET, &from.sin_addr, selfIp, sizeof(selfIp));
        if(selfIp == self_.preferredIp) continue;

        BinReader r(buf, (size_t)n);
        DiscPacket p;
        if(!readDiscPacket(r, p)) continue;

        std::string key = p.ip + ":" + std::to_string(p.port);

        if(p.cmd == DISC_ANNOUNCE || p.cmd == DISC_HERE){
            Peer prev; bool had = reg_.get(key, prev);
            bool wasOffline = had && !prev.online;
            bool isNew = !had;
            Peer np;
            np.key = key;
            np.name = p.name;
            np.host = p.host;
            np.ip = p.ip.empty() ? std::string(selfIp) : p.ip;
            np.port = p.port;
            np.os = p.os;
            np.lastSeen = nowMs();
            np.online = true;
            reg_.upsert(np);
            if(isNew || wasOffline){
                Event e; e.type=EvType::PeerJoin; e.peerId=key; e.peerName=p.name; e.peerIp=np.ip; e.status=p.os;
                ev_.push(e);
            }
            // 对 ANNOUNCE 回 ANSWER（等价飞鸽 ANSENTRY）
            if(p.cmd == DISC_ANNOUNCE){
                std::string dstIp = p.ip.empty() ? std::string(selfIp) : p.ip;
                sendPacket(DISC_ANSWER, dstIp, p.port, false);
            }
        } else if(p.cmd == DISC_WHO){
            // 有人探测，回 HERE（单播）
            sendPacket(DISC_HERE, selfIp, p.port, false);
        } else if(p.cmd == DISC_EXIT){
            reg_.remove(key);
            Event e; e.type=EvType::PeerLeave; e.peerId=key; e.peerName=p.name; e.peerIp=p.ip;
            ev_.push(e);
        }
    }
}

} // namespace lanc