// LNode.cpp — 局域网节点门面实现
#include "LNode.h"
#include "Protocol.h"
#include "BinBuf.h"
#include <cstring>
#include <algorithm>

#ifdef _WIN32
  #include <winsock2.h>
  #include <ws2tcpip.h>
  #pragma comment(lib, "ws2_32.lib")
  using socklen_t = int;
  #define CLOSE_SOCKET closesocket
#else
  #include <unistd.h>
  #include <sys/socket.h>
  #include <sys/select.h>
  #include <netinet/in.h>
  #include <arpa/inet.h>
  #define SOCKET int
  #define INVALID_SOCKET (-1)
  #define CLOSE_SOCKET close
#endif

namespace lanc {

// ---- socket 收发辅助 ----
static bool recvAll(int fd, char* buf, size_t n){
    size_t got=0;
    while(got<n){
        ssize_t r = recv(fd, buf+got, (int)(n-got), 0);
        if(r<=0) return false;
        got += (size_t)r;
    }
    return true;
}
static bool sendAll(int fd, const char* buf, size_t n){
    size_t sent=0;
    while(sent<n){
        ssize_t r = send(fd, buf+sent, (int)(n-sent), 0);
        if(r<=0) return false;
        sent += (size_t)r;
    }
    return true;
}
static uint32_t readU32BE(const char* p){
    return ((uint32_t)(uint8_t)p[0]<<24)|((uint32_t)(uint8_t)p[1]<<16)|((uint32_t)(uint8_t)p[2]<<8)|(uint32_t)(uint8_t)p[3];
}

LNode::LNode(const Config& cfg) : cfg_(cfg){
    self_ = getLocalInfo();
    if(cfg_.displayName.empty()) cfg_.displayName = self_.computerName;
    disc_ = std::make_unique<Discovery>(cfg_, self_, reg_, ev_);
    ftm_  = std::make_unique<FileTransferManager>(cfg_, ev_);
}

LNode::~LNode(){ stop(); }

bool LNode::start(){
    #ifdef _WIN32
    if(!wsaReady_){
        WSADATA wsa;
        if(WSAStartup(MAKEWORD(2,2), &wsa)!=0){
            Event e; e.type=EvType::Log; e.text="WSAStartup 失败"; ev_.push(e); return false;
        }
        wsaReady_ = true;
    }
    #endif
    listenFd_ = createTcpListener(cfg_.servicePort, 128);
    if(listenFd_ < 0){
        Event e; e.type=EvType::Log; e.text=("监听端口 "+std::to_string(cfg_.servicePort)+" 失败").c_str();
        ev_.push(e); return false;
    }
    running_ = true;
    acceptTh_ = std::thread(&LNode::acceptLoop, this);
    disc_->start();
    Event e; e.type=EvType::Log;
    e.text = ("已启动: "+cfg_.displayName+" @ "+self_.preferredIp+" 服务端口 "+std::to_string(cfg_.servicePort));
    ev_.push(e);
    return true;
}

void LNode::stop(){
    if(!running_) return;
    disc_->stop();
    running_ = false;
    // 关闭监听 socket 使 select/accept 退出
    if(listenFd_>=0){ CLOSE_SOCKET(listenFd_); listenFd_=-1; }
    if(acceptTh_.joinable()) acceptTh_.join();
    ftm_.reset(); // 析构 FileTransferManager（取消+join 协调线程）
    #ifdef _WIN32
    if(wsaReady_){ WSACleanup(); wsaReady_=false; }
    #endif
    Event e; e.type=EvType::Log; e.text="已停止"; ev_.push(e);
}

void LNode::acceptLoop(){
    while(running_){
        fd_set rfds; FD_ZERO(&rfds); FD_SET(listenFd_, &rfds);
        timeval tv{0, 200000}; // 200ms 超时，便于检查 running_
        int r = select(listenFd_+1, &rfds, nullptr, nullptr, &tv);
        if(r<=0) continue;
        int fd = (int)accept(listenFd_, nullptr, nullptr);
        if(fd<0) continue;
        uint8_t ch;
        if(!recvAll(fd, (char*)&ch, 1)){ CLOSE_SOCKET(fd); continue; }
        std::string pip; uint16_t pport=0;
        peerAddr(fd, pip, pport);
        if(ch==CH_MSG){
            std::thread(&LNode::handleMsgConnection, this, fd, pip, pport).detach();
        } else if(ch==CH_FILE){
            std::thread(&LNode::handleFileStream, this, fd, pip, pport).detach();
        } else {
            CLOSE_SOCKET(fd);
        }
    }
}

bool LNode::peerAddr(int fd, std::string& ip, uint16_t& port){
    sockaddr_in a{};
    socklen_t len=sizeof(a);
    if(getpeername(fd, (sockaddr*)&a, &len)!=0) return false;
    char ipbuf[INET_ADDRSTRLEN]{};
    inet_ntop(AF_INET, &a.sin_addr, ipbuf, sizeof(ipbuf));
    ip = ipbuf;
    port = ntohs(a.sin_port);   // 远端服务端口（ACK/控制要回这里，不是本机端口）
    return true;
}

Peer LNode::resolvePeer(const std::string& ip, uint16_t port){
    auto ps = reg_.snapshot();
    for(auto& p : ps) if(p.ip==ip) return p;
    // 注册表没有：用 socket 来的远端端口兜底（绝不能用本机 cfg_.servicePort）
    Peer p;
    p.key = ip + ":" + std::to_string(port);
    p.ip = ip; p.name = ip; p.host = ip;
    p.port = port; p.os = (uint8_t)platformId();
    p.online = true;
    return p;
}

void LNode::handleMsgConnection(int fd, const std::string& peerIp, uint16_t peerPort){
    Peer peer = resolvePeer(peerIp, peerPort);
    while(running_){
        char lbuf[4];
        if(!recvAll(fd, lbuf, 4)) break;
        uint32_t len = readU32BE(lbuf);
        if(len==0 || len > 16u*1024u*1024u) break;
        std::string payload(len, '\0');
        if(!recvAll(fd, &payload[0], len)) break;
        BinReader r(payload);
        uint16_t type;
        if(!r.u16(type)) continue;
        switch(type){
        case MSG_TEXT: {
            std::string senderName, text;
            if(readTextFields(r, senderName, text)){
                Event e; e.type=EvType::TextIn;
                e.peerId=peer.key; e.peerName=peer.name.empty()?senderName:peer.name;
                e.peerIp=peer.ip; e.text=text;
                ev_.push(e);
            }
            break;
        }
        case MSG_FILE_OFFER: {
            uint32_t fileId; uint64_t size; std::string name; uint8_t streams; uint16_t senderPort=0;
            if(r.u32(fileId) && r.u64(size) && r.str(name) && r.u8(streams) && r.u16(senderPort)){
                // 用发送端声明的服务端口（ACK/FILE_DONE 要回到这里，不能用 socket 临时端口）
                peer.port = senderPort;
                peer.key = peer.ip + ":" + std::to_string(senderPort);
                PendingOffer po; po.peer=peer; po.fileName=name; po.size=size; po.streams=streams;
                { std::lock_guard<std::mutex> lk(pendM_); pending_[fileId]=po; }
                Event e; e.type=EvType::FileOfferIn;
                e.fileId=fileId; e.fileName=name; e.fileSize=size;
                e.peerId=peer.key; e.peerName=peer.name; e.peerIp=peer.ip;
                ev_.push(e);
                if(cfg_.autoAccept){
                    ftm_->acceptOffer(peer, fileId, name, size, streams, cfg_.receiveDir);
                }
            }
            break;
        }
        case MSG_FILE_ACK: {
            uint32_t fileId; uint8_t status;
            if(r.u32(fileId) && r.u8(status)) ftm_->notifyAck(fileId, status);
            break;
        }
        case MSG_FILE_DONE: {
            uint32_t fileId; if(r.u32(fileId)) ftm_->notifyDone(fileId);
            break;
        }
        case MSG_FILE_CANCEL: {
            uint32_t fileId; if(r.u32(fileId)) ftm_->cancelRecv(fileId);
            break;
        }
        default: break;
        }
    }
    CLOSE_SOCKET(fd);
}

void LNode::handleFileStream(int fd, const std::string& peerIp, uint16_t peerPort){
    Peer peer = resolvePeer(peerIp, peerPort);
    (void)peer;
    // 读流头：[u32 headerLen][header...]
    char lbuf[4];
    if(!recvAll(fd, lbuf, 4)){ CLOSE_SOCKET(fd); return; }
    uint32_t hl = readU32BE(lbuf);
    if(hl==0 || hl > 1024u*1024u){ CLOSE_SOCKET(fd); return; }
    std::string all(4+hl, '\0');
    std::memcpy(all.data(), lbuf, 4);
    if(!recvAll(fd, &all[4], hl)){ CLOSE_SOCKET(fd); return; }
    BinReader r(all);
    FileStreamHeader h;
    if(!readFileStreamHeader(r, h)){ CLOSE_SOCKET(fd); return; }
    // 流式读取数据并按 offset 写入（不整段入内存）
    uint64_t remaining = h.len;
    uint64_t cur = h.offset;
    std::vector<char> buf(cfg_.chunkSize);
    while(remaining>0 && running_){
        size_t want = (size_t)std::min<uint64_t>(remaining, (uint64_t)cfg_.chunkSize);
        if(!recvAll(fd, buf.data(), want)) break;
        ftm_->handleStreamChunk(h.fileId, cur, buf.data(), want);
        cur += want;
        remaining -= want;
    }
    CLOSE_SOCKET(fd);
}

std::vector<Peer> LNode::peers() const { return reg_.snapshot(); }

bool LNode::sendText(const Peer& peer, const std::string& text){
    BinWriter fw;
    fw.str(cfg_.displayName.empty() ? self_.computerName : cfg_.displayName);
    fw.u32((uint32_t)text.size());
    fw.raw(text);
    return ftm_->sendControl(peer, MSG_TEXT, fw.data());
}

uint32_t LNode::sendFile(const Peer& peer, const std::string& filePath){
    return ftm_->startSend(peer, filePath);
}

void LNode::acceptFile(uint32_t fileId){
    PendingOffer po; bool had=false;
    { std::lock_guard<std::mutex> lk(pendM_);
      auto it=pending_.find(fileId);
      if(it!=pending_.end()){ po=it->second; had=true; pending_.erase(it); } }
    if(had) ftm_->acceptOffer(po.peer, fileId, po.fileName, po.size, po.streams, cfg_.receiveDir);
}

void LNode::rejectFile(uint32_t fileId, const std::string& reason){
    PendingOffer po; bool had=false;
    { std::lock_guard<std::mutex> lk(pendM_);
      auto it=pending_.find(fileId);
      if(it!=pending_.end()){ po=it->second; had=true; pending_.erase(it); } }
    if(had){
        BinWriter af; af.u32(fileId); af.u8(1);
        ftm_->sendControl(po.peer, MSG_FILE_ACK, af.data());
        Event e; e.type=EvType::TransferFail; e.fileId=fileId; e.fileName=po.fileName;
        e.reason=reason.empty()?"已拒绝":reason; ev_.push(e);
    }
}

void LNode::refresh(){ disc_->probe(); }

int LNode::pollEvents(std::vector<Event>& out){
    Event e; int n=0;
    while(ev_.pop(e)){ out.push_back(std::move(e)); n++; }
    return n;
}

bool LNode::hasPendingOffer(uint32_t fileId){
    std::lock_guard<std::mutex> lk(pendM_);
    return pending_.count(fileId)>0;
}

} // namespace lanc