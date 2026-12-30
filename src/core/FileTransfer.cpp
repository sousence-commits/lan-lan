// FileTransfer.cpp — 并行多流文件传输实现
#include "FileTransfer.h"
#include "NetUtils.h"
#include <cstring>
#include <cstdio>
#include <cstdlib>
#include <algorithm>

#ifdef _WIN32
  #include <winsock2.h>
  #include <ws2tcpip.h>
  #include <windows.h>
  #include <io.h>
  #include <direct.h>
  #pragma comment(lib, "ws2_32.lib")
  using socklen_t = int;
  #define CLOSE_SOCKET closesocket
#else
  #include <unistd.h>
  #include <sys/socket.h>
  #include <sys/stat.h>
  #include <netinet/in.h>
  #include <netinet/tcp.h>
  #include <arpa/inet.h>
  #include <fcntl.h>
  #define SOCKET int
  #define INVALID_SOCKET (-1)
  #define CLOSE_SOCKET close
#endif

namespace lanc {

// ---------- 平台辅助 ----------
#ifdef _WIN32
static std::wstring utf8ToWString(const std::string& s){
    int n = MultiByteToWideChar(CP_UTF8, 0, s.c_str(), (int)s.size(), nullptr, 0);
    if(n<=0) return {};
    std::wstring w(n, L'\0');
    MultiByteToWideChar(CP_UTF8, 0, s.c_str(), (int)s.size(), &w[0], n);
    return w;
}
#endif

static FILE* openRead(const std::string& path){
    #ifdef _WIN32
    std::wstring w = utf8ToWString(path);
    return _wfopen(w.c_str(), L"rb");
    #else
    return fopen(path.c_str(), "rb");
    #endif
}

static bool seek64(FILE* f, int64_t off){
    #ifdef _WIN32
    return _fseeki64(f, off, SEEK_SET)==0;
    #else
    return fseeko(f, off, SEEK_SET)==0;
    #endif
}

static std::string baseName(const std::string& path){
    // find_last_of("/\\") 找最后出现的 / 或 \（一次性，避免 max(npos,·) 陷阱）
    size_t p = path.find_last_of("/\\");
    return p==std::string::npos ? path : path.substr(p+1);
}

std::string FileTransferManager::defaultReceiveDir(){
    #ifdef _WIN32
    char buf[MAX_PATH];
    if(GetEnvironmentVariableA("USERPROFILE", buf, MAX_PATH)>0)
        return std::string(buf) + "\\Downloads";
    return "C:\\Downloads";
    #else
    const char* home = getenv("HOME");
    if(home && *home) return std::string(home) + "/Downloads";
    return "/tmp";
    #endif
}

// ---------- TCP 连接 ----------
int tcpConnectTo(const std::string& ip, uint16_t port, int recvBuf, int sendBuf){
    int s = (int)socket(AF_INET, SOCK_STREAM, IPPROTO_TCP);
    if(s==(int)INVALID_SOCKET) return -1;
    setSocketRecvBuffer(s, recvBuf);
    setSocketSendBuffer(s, sendBuf);
    setTcpNoDelay(s, true);
    sockaddr_in a{};
    a.sin_family = AF_INET;
    a.sin_port = htons(port);
    a.sin_addr.s_addr = inet_addr(ip.c_str());
    if(connect(s, (sockaddr*)&a, sizeof(a))!=0){ CLOSE_SOCKET(s); return -1; }
    return s;
}

FileTransferManager::FileTransferManager(const Config& cfg, EventQueue& ev)
    : cfg_(cfg), ev_(ev) {}

FileTransferManager::~FileTransferManager(){
    // 1) 取消所有未完成发送（唤醒等待 ack 的协调线程，让流线程退出）
    std::vector<std::shared_ptr<SendSession>> toCancel;
    {
        std::lock_guard<std::mutex> lk(sessM_);
        for(auto& kv : sends_){
            auto s = kv.second;
            if(s && !s->finished) toCancel.push_back(s);
        }
    }
    for(auto& s : toCancel){
        s->cancelled = true;
        s->ackState = 2;            // 唤醒等待中的协调线程
        s->ackCv.notify_all();
    }
    // 2) 关闭所有接收文件句柄
    {
        std::lock_guard<std::mutex> lk(sessM_);
        for(auto& kv : recvs_){
            if(kv.second){
                #ifdef _WIN32
                if(kv.second->handle && kv.second->handle != INVALID_HANDLE_VALUE) CloseHandle(kv.second->handle);
                #else
                if(kv.second->fd >= 0) close(kv.second->fd);
                #endif
            }
        }
        recvs_.clear();
    }
    // 3) 等待所有协调线程结束（避免悬空 this）
    for(auto& t : coordThreads_) if(t.joinable()) t.join();
}

uint32_t FileTransferManager::startSend(const Peer& peer, const std::string& filePath){
    uint32_t fileId = nextFileId_.fetch_add(1);
    auto s = std::make_shared<SendSession>();
    s->fileId = fileId;
    s->fileName = baseName(filePath);
    s->peer = peer;
    // 取文件大小
    FILE* f = openRead(filePath);
    if(!f){
        Event e; e.type=EvType::TransferFail; e.fileId=fileId; e.fileName=s->fileName; e.reason="无法打开源文件";
        ev_.push(e); return 0;
    }
    #ifdef _WIN32
    _fseeki64(f, 0, SEEK_END);
    long long sz = _ftelli64(f);
    #else
    fseeko(f, 0, SEEK_END);
    off_t sz = ftello(f);
    #endif
    fclose(f);
    if(sz<=0){
        Event e; e.type=EvType::TransferFail; e.fileId=fileId; e.fileName=s->fileName; e.reason="空文件或读取失败";
        ev_.push(e); return 0;
    }
    s->fileSize = (uint64_t)sz;
    s->streams = std::max(1, cfg_.parallelStreams);
    {
        std::lock_guard<std::mutex> lk(sessM_);
        sends_[fileId] = s;
    }
    // 起协调线程（存入列表，析构时 join）
    {
        std::lock_guard<std::mutex> lk(sessM_);
        coordThreads_.emplace_back(&FileTransferManager::sendCoordinator, this, s, filePath);
    }
    return fileId;
}

void FileTransferManager::sendCoordinator(std::shared_ptr<SendSession> s, std::string filePath){
    // 1) 发 FILE_OFFER
    BinWriter fw;
    fw.u32(s->fileId);
    fw.u64(s->fileSize);
    fw.str(s->fileName);
    fw.u8((uint8_t)s->streams);
    fw.u16((uint16_t)cfg_.servicePort);   // 发送端服务端口：接收端据此回 ACK（不依赖发现注册表/socket临时端口）
    bool ok = sendControl(s->peer, MSG_FILE_OFFER, fw.data());
    if(!ok){
        Event e; e.type=EvType::TransferFail; e.fileId=s->fileId; e.fileName=s->fileName; e.reason="无法连接对端";
        ev_.push(e);
        std::lock_guard<std::mutex> lk(sessM_); sends_.erase(s->fileId);
        return;
    }
    // 2) 等 ACK（最多 10s）
    {
        std::unique_lock<std::mutex> lk(s->ackMtx);
        bool got = s->ackCv.wait_for(lk, std::chrono::seconds(60), [&]{ return s->ackState.load()!=0; });
        if(!got || s->ackState.load()==2){
            Event e; e.type=EvType::TransferFail; e.fileId=s->fileId; e.fileName=s->fileName;
            e.reason = got ? "对端拒绝接收" : "对端未应答(超时)";
            ev_.push(e);
            std::lock_guard<std::mutex> lk2(sessM_); sends_.erase(s->fileId);
            return;
        }
    }
    // 3) 切分文件为 N 段，起 N 条流线程
    uint64_t total = s->fileSize;
    int n = s->streams;
    uint64_t per = total / n;
    uint64_t rem = total % n;
    uint64_t offset = 0;
    std::atomic<int> active{0};
    std::vector<std::thread> threads;
    for(int i=0;i<n;i++){
        uint64_t len = per + ((uint64_t)i < rem ? 1 : 0); // 余数分给前 rem 段
        if(len==0) continue;
        active.fetch_add(1);
        threads.emplace_back([this, s, filePath, offset, len, &active](){
            sendOneStream(s, filePath, offset, len);
            active.fetch_sub(1);
        });
        offset += len;
    }
    // 4) 轮询进度，等所有流完成
    uint64_t lastBytes = 0;
    uint64_t lastEmit = nowMs();
    int guard = 0;
    while(active.load()>0 && guard++ < 36000){
        sleepMs(100);
        uint64_t now = nowMs();
        if(now - lastEmit >= 100){
            double dt = (double)(now - lastEmit)/1000.0;
            double speed = dt>0 ? (double)(s->sentBytes.load()-lastBytes)/dt : 0;
            Event e; e.type=EvType::FileProgress; e.fileId=s->fileId; e.fileName=s->fileName;
            e.transferred=s->sentBytes.load(); e.total=s->fileSize; e.speedBps=speed;
            ev_.push(e);
            lastEmit = now; lastBytes = s->sentBytes.load();
        }
    }
    for(auto& t : threads) t.join();
    // 5) 汇总结果
    s->finished = true;
    bool fail = (s->errCount.load()>0) || s->cancelled.load();
    if(fail){
        std::lock_guard<std::mutex> lk(s->errMtx);
        Event e; e.type=EvType::TransferFail; e.fileId=s->fileId; e.fileName=s->fileName;
        e.reason = s->cancelled.load() ? "已取消" : s->errMsg;
        ev_.push(e);
    } else {
        Event e; e.type=EvType::TransferDone; e.fileId=s->fileId; e.fileName=s->fileName;
        e.transferred=s->fileSize; e.total=s->fileSize;
        ev_.push(e);
    }
    std::lock_guard<std::mutex> lk(sessM_);
    sends_.erase(s->fileId);
}

void FileTransferManager::sendOneStream(std::shared_ptr<SendSession> s, const std::string& filePath,
                                        uint64_t offset, uint64_t len){
    int fd = tcpConnectTo(s->peer.ip, s->peer.port, cfg_.socketBuffer, cfg_.socketBuffer);
    if(fd<0){
        std::lock_guard<std::mutex> lk(s->errMtx); s->errCount++; s->errMsg="流连接失败";
        return;
    }
    uint8_t ch = CH_FILE;
    send(fd, (const char*)&ch, 1, 0);
    // 文件流头
    FileStreamHeader h{ s->fileId, offset, len, s->fileSize, s->fileName };
    BinWriter bw; writeFileStreamHeader(bw, h);
    if(send(fd, bw.data().data(), (int)bw.size(), 0) <= 0){
        std::lock_guard<std::mutex> lk(s->errMtx); s->errCount++; s->errMsg="流头发送失败"; CLOSE_SOCKET(fd); return;
    }
    // 数据
    FILE* f = openRead(filePath);
    if(!f){
        std::lock_guard<std::mutex> lk(s->errMtx); s->errCount++; s->errMsg="源文件打开失败"; CLOSE_SOCKET(fd); return;
    }
    if(!seek64(f, (int64_t)offset)){
        std::lock_guard<std::mutex> lk(s->errMtx); s->errCount++; s->errMsg="源文件定位失败"; fclose(f); CLOSE_SOCKET(fd); return;
    }
    std::vector<char> buf(cfg_.chunkSize);
    uint64_t remaining = len;
    while(remaining>0 && !s->cancelled.load()){
        size_t want = (size_t)std::min<uint64_t>(remaining, (uint64_t)cfg_.chunkSize);
        size_t rd = fread(buf.data(), 1, want, f);
        if(rd==0) break;
        size_t sent = 0;
        while(sent < rd){
            ssize_t nr = send(fd, buf.data()+sent, (int)(rd-sent), 0);
            if(nr <= 0){
                std::lock_guard<std::mutex> lk(s->errMtx); s->errCount++; s->errMsg="流发送中断";
                fclose(f); CLOSE_SOCKET(fd); return;
            }
            sent += (size_t)nr;
        }
        s->sentBytes.fetch_add(rd);
        remaining -= rd;
    }
    fclose(f);
    CLOSE_SOCKET(fd);
}

void FileTransferManager::notifyAck(uint32_t fileId, uint8_t status){
    std::shared_ptr<SendSession> s;
    {
        std::lock_guard<std::mutex> lk(sessM_);
        auto it = sends_.find(fileId);
        if(it!=sends_.end()) s = it->second;
    }
    if(!s) return;
    s->ackState.store(status==0 ? 1 : 2);
    s->ackCv.notify_all();
}

void FileTransferManager::notifyDone(uint32_t fileId){
    std::shared_ptr<SendSession> s;
    {
        std::lock_guard<std::mutex> lk(sessM_);
        auto it = sends_.find(fileId);
        if(it!=sends_.end()) s = it->second;
    }
    if(!s) return;
    Event e; e.type=EvType::FileDoneIn; e.fileId=fileId; e.fileName=s->fileName;
    e.transferred=s->fileSize; e.total=s->fileSize;
    ev_.push(e);
}

void FileTransferManager::cancelSend(uint32_t fileId){
    std::shared_ptr<SendSession> s;
    {
        std::lock_guard<std::mutex> lk(sessM_);
        auto it = sends_.find(fileId);
        if(it!=sends_.end()) s = it->second;
    }
    if(s) s->cancelled = true;
}

bool FileTransferManager::sendControl(const Peer& peer, uint16_t type, const std::vector<char>& fields){
    int fd = tcpConnectTo(peer.ip, peer.port, 64*1024, 64*1024);
    if(fd<0) return false;
    uint8_t ch = CH_MSG;
    send(fd, (const char*)&ch, 1, 0);
    std::vector<char> payload;
    payload.push_back((char)(type>>8));
    payload.push_back((char)(type&0xFF));
    payload.insert(payload.end(), fields.begin(), fields.end());
    uint32_t len = (uint32_t)payload.size();
    char hdr[4] = { char(len>>24), char((len>>16)&0xFF), char((len>>8)&0xFF), char(len&0xFF) };
    if(send(fd, hdr, 4, 0) <= 0 || send(fd, payload.data(), (int)payload.size(), 0) <= 0){
        CLOSE_SOCKET(fd); return false;
    }
    CLOSE_SOCKET(fd);
    return true;
}

// ---------- 接收端 ----------
uint32_t FileTransferManager::acceptOffer(const Peer& peer, uint32_t fileId, const std::string& fileName,
                                          uint64_t size, int streams, const std::string& destDir){
    std::string dir = destDir.empty() ? defaultReceiveDir() : destDir;
    std::string path = dir + (dir.empty()||dir.back()=='/'||dir.back()=='\\' ? "" : "/") + fileName;
    auto rs = std::make_shared<RecvSession>();
    rs->fileId = fileId;
    rs->fileName = fileName;
    rs->totalSize = size;
    rs->expectedStreams = streams;
    rs->peer = peer;
    rs->receivePath = path;
    // 打开/预分配文件
    #ifdef _WIN32
    std::wstring wpath = utf8ToWString(path);
    rs->handle = CreateFileW(wpath.c_str(), GENERIC_WRITE, 0, nullptr, CREATE_ALWAYS, FILE_ATTRIBUTE_NORMAL, nullptr);
    if(rs->handle == INVALID_HANDLE_VALUE){
        Event e; e.type=EvType::TransferFail; e.fileId=fileId; e.fileName=fileName; e.reason="无法创建接收文件";
        ev_.push(e); return 0;
    }
    LARGE_INTEGER sz; sz.QuadPart = (LONGLONG)size;
    SetFilePointerEx(rs->handle, sz, nullptr, FILE_BEGIN);
    SetEndOfFile(rs->handle);
    #else
    rs->fd = open(path.c_str(), O_CREAT|O_RDWR|O_TRUNC, 0644);
    if(rs->fd < 0){
        Event e; e.type=EvType::TransferFail; e.fileId=fileId; e.fileName=fileName; e.reason="无法创建接收文件";
        ev_.push(e); return 0;
    }
    if(ftruncate(rs->fd, (off_t)size)!=0){
        close(rs->fd); rs->fd=-1;
        Event e; e.type=EvType::TransferFail; e.fileId=fileId; e.fileName=fileName; e.reason="预分配失败";
        ev_.push(e); return 0;
    }
    #endif
    {
        std::lock_guard<std::mutex> lk(sessM_);
        recvs_[fileId] = rs;
    }
    // 自动回 ACK ready（LNode 在用户确认后调用本函数即视为接受）
    BinWriter af; af.u32(fileId); af.u8(0);
    sendControl(peer, MSG_FILE_ACK, af.data());
    return fileId;
}

void FileTransferManager::rejectOffer(uint32_t fileId, const std::string& reason){
    std::shared_ptr<RecvSession> rs;
    {
        std::lock_guard<std::mutex> lk(sessM_);
        auto it = recvs_.find(fileId);
        if(it!=recvs_.end()) rs = it->second;
    }
    if(!rs) return;
    BinWriter af; af.u32(fileId); af.u8(1);
    sendControl(rs->peer, MSG_FILE_ACK, af.data());
    #ifdef _WIN32
    if(rs->handle && rs->handle!=INVALID_HANDLE_VALUE) CloseHandle(rs->handle);
    #else
    if(rs->fd>=0) close(rs->fd);
    #endif
    std::lock_guard<std::mutex> lk(sessM_);
    recvs_.erase(fileId);
    Event e; e.type=EvType::TransferFail; e.fileId=fileId; e.fileName=rs->fileName; e.reason=reason.empty()?"已拒绝":reason;
    ev_.push(e);
}

bool FileTransferManager::writeAt(RecvSession* rs, uint64_t offset, const char* data, size_t len){
    #ifdef _WIN32
    std::lock_guard<std::mutex> lk(rs->ioMtx);
    LARGE_INTEGER off; off.QuadPart = (LONGLONG)offset;
    if(!SetFilePointerEx(rs->handle, off, nullptr, FILE_BEGIN)) return false;
    DWORD written=0;
    BOOL ok = WriteFile(rs->handle, data, (DWORD)len, &written, nullptr);
    return ok && written==(DWORD)len;
    #else
    ssize_t wr = pwrite(rs->fd, data, len, (off_t)offset);
    return wr == (ssize_t)len;
    #endif
}

void FileTransferManager::handleStreamChunk(uint32_t fileId, uint64_t offset, const char* data, size_t len){
    std::shared_ptr<RecvSession> rs;
    {
        std::lock_guard<std::mutex> lk(sessM_);
        auto it = recvs_.find(fileId);
        if(it!=recvs_.end()) rs = it->second;
    }
    if(!rs){
        return; // 会话不存在（未接受或已结束），丢弃该分块
    }
    bool ok = writeAt(rs.get(), offset, data, len);
    if(!ok){
        Event e; e.type=EvType::TransferFail; e.fileId=fileId; e.fileName=rs->fileName; e.reason="写入失败";
        ev_.push(e); return;
    }
    uint64_t recvNow = rs->receivedBytes.fetch_add(len) + len;
    // 进度
    {
        Event e; e.type=EvType::FileProgress; e.fileId=fileId; e.fileName=rs->fileName;
        e.transferred=recvNow; e.total=rs->totalSize;
        ev_.push(e);
    }
    // 完成判定（CAS 保证只有一个流线程进入完成块：避免重复发 DONE / 双重关句柄）
    bool expectedDone = false;
    if(recvNow >= rs->totalSize && rs->complete.compare_exchange_strong(expectedDone, true)){
        #ifdef _WIN32
        if(rs->handle && rs->handle!=INVALID_HANDLE_VALUE) CloseHandle(rs->handle);
        rs->handle = nullptr;
        #else
        if(rs->fd>=0){ close(rs->fd); rs->fd=-1; }
        #endif
        BinWriter df; df.u32(fileId);
        sendControl(rs->peer, MSG_FILE_DONE, df.data());
        Event e; e.type=EvType::TransferDone; e.fileId=fileId; e.fileName=rs->fileName;
        e.transferred=rs->totalSize; e.total=rs->totalSize; e.peerId=rs->peer.key; e.peerName=rs->peer.name;
        ev_.push(e);
        std::lock_guard<std::mutex> lk(sessM_);
        recvs_.erase(fileId);
    }
}

void FileTransferManager::cancelRecv(uint32_t fileId){
    std::shared_ptr<RecvSession> rs;
    {
        std::lock_guard<std::mutex> lk(sessM_);
        auto it = recvs_.find(fileId);
        if(it!=recvs_.end()) rs = it->second;
    }
    if(!rs) return;
    #ifdef _WIN32
    if(rs->handle && rs->handle!=INVALID_HANDLE_VALUE) CloseHandle(rs->handle);
    #else
    if(rs->fd>=0) close(rs->fd);
    #endif
    BinWriter cf; cf.u32(fileId);
    sendControl(rs->peer, MSG_FILE_CANCEL, cf.data());
    std::lock_guard<std::mutex> lk(sessM_);
    recvs_.erase(fileId);
}

} // namespace lanc