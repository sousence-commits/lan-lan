// lanserve.cpp — 局域网通信「网页版」服务端
//
// 架构：把界面与传输引擎彻底拆开。
//   - 传输引擎 = 现有核心层 LNode（UDP 发现 + TCP 消息 + 并行多流文件传输，零依赖）
//   - 界面     = 浏览器打开的网页（QQ 风格），由本服务托管
//   - 本服务   = 启动 LNode + 内置轻量 HTTP 服务（静态页 + REST API + SSE 实时推送）
//
// 浏览器只是「遥控器」：点“发给谁、发哪个文件”→ 本机服务负责搬运（并行多流、断点续传
// 都在核心层），所以文件传输速度不受浏览器影响，照样冲网卡极限。
//
// 端点：
//   GET  /                      网页入口（web/index.html）
//   GET  /api/state             当前快照 JSON（本机信息 + 在线 peer + 待确认文件）
//   GET  /api/events            SSE 实时事件流（peer 变化 / 聊天 / 文件 offer / 进度 / 完成）
//   POST /api/send-text         ?peerKey=&text=      发送文本
//   POST /api/send-file         ?peerKey=&name=      body=原始文件字节（上传到本机暂存→sendFile）
//   POST /api/accept-file       ?fileId=             确认接收一个文件 offer
//   POST /api/reject-file       ?fileId=&reason=     拒绝一个文件 offer
//
// 仅依赖标准库 + OS socket API（与核心层一致），Windows 用 ws2_32，POSIX 用 <sys/socket.h>。

#include "LNode.h"
#include "NetUtils.h"

#include <atomic>
#include <chrono>
#include <cstdio>
#include <cstdlib>
#include <cstring>
#include <algorithm>
#include <cctype>
#include <fstream>
#include <iostream>
#include <map>
#include <memory>
#include <mutex>
#include <string>
#include <thread>
#include <vector>
#include <filesystem>

namespace fs = std::filesystem;
using namespace lanc;

// ===================== 平台 socket 抽象 =====================
#ifdef _WIN32
  #include <winsock2.h>
  #include <ws2tcpip.h>
  #include <windows.h>
  #pragma comment(lib, "ws2_32.lib")
  using socklen_t = int;
  typedef SOCKET socket_t;
  #define INVALID_SOCK INVALID_SOCKET
  #define CLOSE_SOCKET closesocket
  #define SOCK_ERR WSAGetLastError()
#else
  #include <unistd.h>
  #include <sys/socket.h>
  #include <sys/select.h>
  #include <netinet/in.h>
  #include <arpa/inet.h>
  #include <fcntl.h>
  #ifdef __APPLE__
    #include <mach-o/dyld.h>   // _NSGetExecutablePath（macOS 没有 /proc/self/exe）
  #endif
  typedef int socket_t;
  #define INVALID_SOCK -1
  #define CLOSE_SOCKET close
  #define SOCK_ERR errno
#endif

// ===================== 小工具 =====================
static bool sendAll(socket_t fd, const char* buf, size_t n){
    size_t sent=0;
    while(sent<n){
        int r=(int)send(fd, buf+sent, (int)(n-sent), 0);
        if(r<=0) return false;
        sent += (size_t)r;
    }
    return true;
}
static bool recvSome(socket_t fd, char* buf, size_t cap, size_t& out){
    int r=(int)recv(fd, buf, (int)cap, 0);
    if(r<0) return false;
    out=(size_t)r;
    return true;
}
static std::string urlDecode(const std::string& s){
    std::string out; out.reserve(s.size());
    for(size_t i=0;i<s.size();++i){
        if(s[i]=='%' && i+2<s.size()){
            auto hex=[](char c)->int{ if(c>='0'&&c<='9')return c-'0'; if(c>='a'&&c<='f')return c-'a'+10; if(c>='A'&&c<='F')return c-'A'+10; return -1; };
            int h=hex(s[i+1]), l=hex(s[i+2]);
            if(h>=0 && l>=0){ out.push_back((char)((h<<4)|l)); i+=2; }
            else { out.push_back(s[i]); }
        } else if(s[i]=='+'){ out.push_back(' '); }
        else out.push_back(s[i]);
    }
    return out;
}
// JSON 字符串转义（UTF-8 原样透传，只转义 ASCII 特殊字符）
static std::string jsonEscape(const std::string& s){
    std::string out; out.reserve(s.size()+8);
    for(unsigned char c : s){
        switch(c){
        case '"':  out += "\\\""; break;
        case '\\': out += "\\\\"; break;
        case '\n': out += "\\n";  break;
        case '\r': out += "\\r";  break;
        case '\t': out += "\\t";  break;
        case '\b': out += "\\b";  break;
        case '\f': out += "\\f";  break;
        default:
            if(c < 0x20){ char b[8]; snprintf(b,sizeof(b),"\\u%04x",c); out += b; }
            else out.push_back((char)c);
        }
    }
    return out;
}

// ===================== 全局应用状态 =====================
struct SSEClient {
    socket_t fd = INVALID_SOCK;
    std::mutex writeMtx;
    std::atomic<bool> alive{true};
};

struct App {
    LNode* node = nullptr;
    fs::path webRoot;           // 网页静态资源目录（宽字符路径，避免中文目录在 MSVC 下乱码）
    std::string stagingDir;     // 上传暂存目录（发出去的文件先落这里）
    uint16_t httpPort = 41233;  // HTTP 服务端口

    // SSE 客户端注册表
    std::mutex sseMtx;
    std::vector<std::shared_ptr<SSEClient>> sseClients;

    // 上传暂存：fileId -> 暂存路径（传输完成后清理）
    std::mutex upMtx;
    std::map<uint32_t, std::string> uploads;

    std::atomic<bool> running{false};
};
static App g_app;

// ===================== HTTP 请求 =====================
struct HttpReq {
    std::string method, target, version;
    std::string path, query;
    std::map<std::string,std::string> params;   // query 参数（已 urlDecode）
    std::map<std::string,std::string> headers;  // header 名小写 -> 值
    long long contentLength = 0;
};

// 读到 "\r\n\r\n" 为止（头部），返回头部总字节数；失败返回 -1
static int readHeaders(socket_t fd, std::string& buf){
    char tmp[4096];
    size_t total=0;
    const size_t MAXH = 64*1024; // 头部上限
    while(total < MAXH){
        size_t got=0;
        if(!recvSome(fd, tmp, sizeof(tmp), got)) return -1;
        if(got==0) return -1;
        buf.append(tmp, got);
        total += got;
        size_t p = buf.find("\r\n\r\n");
        if(p != std::string::npos) return (int)(p+4);
    }
    return -1;
}
static bool parseHttp(const std::string& head, HttpReq& req){
    // 首行：METHOD TARGET VERSION
    size_t lineEnd = head.find("\r\n");
    if(lineEnd==std::string::npos) return false;
    std::string first = head.substr(0, lineEnd);
    // 拆 method / target / version
    size_t s1=first.find(' '); if(s1==std::string::npos) return false;
    size_t s2=first.find(' ', s1+1); if(s2==std::string::npos) return false;
    req.method = first.substr(0,s1);
    req.target = first.substr(s1+1, s2-s1-1);
    req.version= first.substr(s2+1);
    // path / query
    size_t q = req.target.find('?');
    if(q==std::string::npos){ req.path=req.target; }
    else { req.path=req.target.substr(0,q); req.query=req.target.substr(q+1); }
    // query 参数
    {
        size_t i=0;
        while(i<req.query.size()){
            size_t amp=req.query.find('&', i);
            std::string kv = req.query.substr(i, (amp==std::string::npos?req.query.size():amp)-i);
            size_t eq=kv.find('=');
            if(eq==std::string::npos) req.params[urlDecode(kv)]="";
            else req.params[urlDecode(kv.substr(0,eq))]=urlDecode(kv.substr(eq+1));
            if(amp==std::string::npos) break;
            i=amp+1;
        }
    }
    // headers
    size_t pos=lineEnd+2;
    while(pos<head.size()){
        size_t le=head.find("\r\n", pos);
        if(le==std::string::npos) le=head.size();
        std::string line=head.substr(pos, le-pos);
        if(line.empty()) break;
        size_t colon=line.find(':');
        if(colon!=std::string::npos){
            std::string name=line.substr(0,colon);
            std::string val=line.substr(colon+1);
            // 去前导空格 + 转小写 name
            while(!val.empty() && (val[0]==' '||val[0]=='\t')) val.erase(val.begin());
            for(auto& c:name) c=(char)tolower((unsigned char)c);
            req.headers[name]=val;
            if(name=="content-length") req.contentLength=atoll(val.c_str());
        }
        pos = (le==head.size())? head.size() : le+2;
    }
    return true;
}

// ===================== HTTP 响应辅助 =====================
static void sendResponse(socket_t fd, const std::string& status, const std::string& contentType, const std::string& body){
    std::string hdr = "HTTP/1.1 " + status + "\r\n"
        "Content-Type: " + contentType + "\r\n"
        "Content-Length: " + std::to_string(body.size()) + "\r\n"
        "Connection: close\r\n"
        "Access-Control-Allow-Origin: *\r\n"
        "\r\n";
    sendAll(fd, hdr.data(), hdr.size());
    if(!body.empty()) sendAll(fd, body.data(), body.size());
}
static void sendJson(socket_t fd, const std::string& json){
    sendResponse(fd, "200 OK", "application/json; charset=utf-8", json);
}
static void sendError(socket_t fd, int code, const std::string& msg){
    std::string j = "{\"error\":\"" + jsonEscape(msg) + "\"}";
    char st[16]; snprintf(st,sizeof(st),"%d",code);
    sendResponse(fd, st, "application/json; charset=utf-8", j);
}

// ===================== 静态文件 =====================
static std::string mimeOf(const std::string& path){
    std::string ext; size_t dot=path.find_last_of('.');
    if(dot!=std::string::npos) ext=path.substr(dot);
    if(ext==".html"||ext==".htm") return "text/html; charset=utf-8";
    if(ext==".js")   return "application/javascript; charset=utf-8";
    if(ext==".css")  return "text/css; charset=utf-8";
    if(ext==".json") return "application/json; charset=utf-8";
    if(ext==".png")  return "image/png";
    if(ext==".svg")  return "image/svg+xml";
    if(ext==".ico")  return "image/x-icon";
    return "application/octet-stream";
}
static bool serveStatic(socket_t fd, const std::string& relPath){
    // 防目录穿越：只允许 webRoot 下的文件
    std::string clean = relPath;
    while(clean.find("../") != std::string::npos) clean.erase(clean.find("../"),3);
    fs::path full = fs::path(g_app.webRoot) / clean.substr(1); // 去掉前导 '/'
    std::ifstream f(full, std::ios::binary);
    if(!f) { sendError(fd, 404, "not found"); return false; }
    std::string body((std::istreambuf_iterator<char>(f)), std::istreambuf_iterator<char>());
    sendResponse(fd, "200 OK", mimeOf(clean), body);
    return true;
}

// ===================== /api/state =====================
static std::string buildStateJson(){
    const auto& self = g_app.node->self();
    std::string j = "{";
    j += "\"self\":{\"name\":\""+jsonEscape(g_app.node->config().displayName)+"\","
       + "\"ip\":\""+jsonEscape(self.preferredIp)+"\",\"os\":"+std::to_string(platformId())+"},";
    j += "\"peers\":[";
    auto peers = g_app.node->peers();
    bool first=true;
    for(const auto& p : peers){
        if(!first) j += ",";
        first=false;
        j += "{\"key\":\""+jsonEscape(p.key)+"\",\"name\":\""+jsonEscape(p.name)+"\","
           + "\"ip\":\""+jsonEscape(p.ip)+"\",\"port\":"+std::to_string(p.port)+","
           + "\"os\":"+std::to_string(p.os)+",\"online\":"+(p.online?"true":"false")+"}";
    }
    j += "],\"pending\":[";
    // 待确认文件：从事件里不好拿，这里用 hasPendingOffer 不可枚举；改为前端靠 offer 事件维护。
    // 这里返回空数组占位（前端用 SSE offer 事件构建待确认列表）。
    j += "]}";
    return j;
}

// ===================== 事件 -> JSON =====================
static std::string eventToJson(const Event& e){
    std::string j = "{";
    // type 映射
    const char* t="log";
    switch(e.type){
    case EvType::PeerJoin: t="peerjoin"; break;
    case EvType::PeerLeave:t="peerleave"; break;
    case EvType::TextIn:   t="text"; break;
    case EvType::FileOfferIn:t="offer"; break;
    case EvType::FileAckIn:t="ack"; break;
    case EvType::FileDoneIn:t="filedone"; break;
    case EvType::FileProgress:t="progress"; break;
    case EvType::TransferDone:t="done"; break;
    case EvType::TransferFail:t="fail"; break;
    case EvType::Log: t="log"; break;
    }
    j += "\"type\":\""+std::string(t)+"\"";
    if(!e.peerId.empty())   j += ",\"peerKey\":\""+jsonEscape(e.peerId)+"\"";
    if(!e.peerName.empty()) j += ",\"peer\":\""+jsonEscape(e.peerName)+"\"";
    if(!e.peerIp.empty())   j += ",\"peerIp\":\""+jsonEscape(e.peerIp)+"\"";
    if(!e.text.empty())     j += ",\"text\":\""+jsonEscape(e.text)+"\"";
    if(!e.fileName.empty()) j += ",\"name\":\""+jsonEscape(e.fileName)+"\"";
    if(e.fileId)            j += ",\"fileId\":"+std::to_string(e.fileId);
    if(e.fileSize)          j += ",\"size\":"+std::to_string(e.fileSize);
    if(e.transferred)       j += ",\"transferred\":"+std::to_string(e.transferred);
    if(e.total)             j += ",\"total\":"+std::to_string(e.total);
    if(e.speedBps>0)        j += ",\"speed\":"+std::to_string((uint64_t)e.speedBps);
    if(e.status)            j += ",\"status\":"+std::to_string(e.status);
    if(!e.reason.empty())   j += ",\"reason\":\""+jsonEscape(e.reason)+"\"";
    j += "}";
    return j;
}

// 把一条事件推给所有 SSE 客户端；返回存活客户端数
static int broadcastEvent(const std::string& json){
    std::lock_guard<std::mutex> lk(g_app.sseMtx);
    int alive=0;
    for(auto& c : g_app.sseClients){
        if(!c->alive.load()) continue;
        std::lock_guard<std::mutex> wl(c->writeMtx);
        std::string frame = "data: " + json + "\n\n";
        if(!sendAll(c->fd, frame.data(), frame.size())){
            c->alive=false; // 客户端断开
        } else alive++;
    }
    // 清理已断开的
    g_app.sseClients.erase(
        std::remove_if(g_app.sseClients.begin(), g_app.sseClients.end(),
            [](const std::shared_ptr<SSEClient>& c){ return !c->alive.load(); }),
        g_app.sseClients.end());
    return alive;
}
static void broadcastPeerSnapshot(){
    broadcastEvent("{\"type\":\"peers\",\"data\":" + buildStateJson() + "}");
}

// ===================== 事件广播线程 =====================
static void broadcasterLoop(){
    using namespace std::chrono;
    auto lastSnap = steady_clock::now();
    while(g_app.running.load()){
        std::vector<Event> evs;
        int n = g_app.node->pollEvents(evs);
        for(auto& e : evs){
            // 上传暂存清理：传输完成/失败后删掉暂存文件
            if((e.type==EvType::TransferDone || e.type==EvType::TransferFail) && e.fileId){
                std::lock_guard<std::mutex> ul(g_app.upMtx);
                auto it=g_app.uploads.find(e.fileId);
                if(it!=g_app.uploads.end()){
                    std::error_code ec; fs::remove(it->second, ec);
                    g_app.uploads.erase(it);
                }
            }
            broadcastEvent(eventToJson(e));
        }
        // 周期性 peer 快照（兜底，防漏）
        if(steady_clock::now() - lastSnap > seconds(2)){
            broadcastPeerSnapshot();
            lastSnap = steady_clock::now();
        }
        std::this_thread::sleep_for(milliseconds(n>0?10:50));
    }
}

// ===================== SSE 处理 =====================
static void handleSSE(socket_t fd){
    auto client = std::make_shared<SSEClient>();
    client->fd = fd;
    {
        std::lock_guard<std::mutex> lk(g_app.sseMtx);
        g_app.sseClients.push_back(client);
    }
    // 响应头（SSE）
    std::string hdr = "HTTP/1.1 200 OK\r\n"
        "Content-Type: text/event-stream\r\n"
        "Cache-Control: no-cache\r\n"
        "Connection: keep-alive\r\n"
        "Access-Control-Allow-Origin: *\r\n"
        "\r\n";
    sendAll(fd, hdr.data(), hdr.size());
    // 立即推一份快照
    std::string snap = "data: {\"type\":\"peers\",\"data\":" + buildStateJson() + "}\n\n";
    sendAll(fd, snap.data(), snap.size());
    // 心跳保活 + 检测断开
    using namespace std::chrono;
    auto last = steady_clock::now();
    while(g_app.running.load() && client->alive.load()){
        std::this_thread::sleep_for(milliseconds(500));
        if(steady_clock::now() - last > seconds(15)){
            // 心跳注释行（防代理/浏览器超时断开）
            std::lock_guard<std::mutex> wl(client->writeMtx);
            if(!sendAll(fd, ": ping\n\n", 7)){ client->alive=false; break; }
            last = steady_clock::now();
        }
    }
    client->alive=false;
    CLOSE_SOCKET(fd);
}

// ===================== 各 API =====================
static bool findPeerByKey(const std::string& key, Peer& out){
    for(auto& p : g_app.node->peers()){ if(p.key==key){ out=p; return true; } }
    return false;
}

static void handleSendText(socket_t fd, const HttpReq& req){
    auto it=req.params.find("peerKey");
    Peer peer;
    if(it==req.params.end() || !findPeerByKey(it->second, peer)){ sendError(fd,400,"peer 不存在"); return; }
    auto tit=req.params.find("text");
    std::string text = tit==req.params.end()? "" : tit->second;
    bool ok = g_app.node->sendText(peer, text);
    sendJson(fd, ok? "{\"ok\":true}" : "{\"ok\":false}");
}

static void handleSendFile(socket_t fd, const HttpReq& req){
    auto itk=req.params.find("peerKey");
    Peer peer;
    if(itk==req.params.end() || !findPeerByKey(itk->second, peer)){ sendError(fd,400,"peer 不存在"); return; }
    auto itn=req.params.find("name");
    std::string name = itn==req.params.end()? "" : itn->second;
    if(name.empty()) name = "upload.bin";
    // 暂存路径：stagingDir/<原始文件名>（sendFile 用 baseName 作为对方收到的名字）
    fs::path stage = fs::path(g_app.stagingDir) / name;
    // 流式把 body 写入暂存文件（不整段入内存）
    std::ofstream out(stage, std::ios::binary | std::ios::trunc);
    if(!out){ sendError(fd,500,"无法创建暂存文件"); return; }
    long long remaining = req.contentLength;
    std::vector<char> buf(1024*1024); // 1MB
    uint64_t written=0;
    while(remaining>0){
        size_t want=(size_t)std::min<long long>(remaining, (long long)buf.size());
        size_t got=0;
        if(!recvSome(fd, buf.data(), want, got)) break;
        if(got==0) break;
        out.write(buf.data(), (std::streamsize)got);
        written += got;
        remaining -= (long long)got;
    }
    out.close();
    if(written==0){ sendError(fd,400,"空文件"); fs::remove(stage); return; }
    // 发起发送
    uint32_t fileId = g_app.node->sendFile(peer, stage.string());
    if(fileId==0){ sendError(fd,500,"发起传输失败"); fs::remove(stage); return; }
    { std::lock_guard<std::mutex> ul(g_app.upMtx); g_app.uploads[fileId]=stage.string(); }
    sendJson(fd, "{\"ok\":true,\"fileId\":"+std::to_string(fileId)+",\"size\":"+std::to_string(written)+"}");
}

static void handleAcceptFile(socket_t fd, const HttpReq& req){
    auto it=req.params.find("fileId");
    if(it==req.params.end()){ sendError(fd,400,"缺 fileId"); return; }
    uint32_t fileId=(uint32_t)strtoul(it->second.c_str(), nullptr, 10);
    if(!g_app.node->hasPendingOffer(fileId)){ sendError(fd,404,"offer 不存在或已处理"); return; }
    g_app.node->acceptFile(fileId);
    sendJson(fd, "{\"ok\":true}");
}
static void handleRejectFile(socket_t fd, const HttpReq& req){
    auto it=req.params.find("fileId");
    if(it==req.params.end()){ sendError(fd,400,"缺 fileId"); return; }
    uint32_t fileId=(uint32_t)strtoul(it->second.c_str(), nullptr, 10);
    auto ir=req.params.find("reason");
    std::string reason = ir==req.params.end()? "" : ir->second;
    g_app.node->rejectFile(fileId, reason);
    sendJson(fd, "{\"ok\":true}");
}

// ===================== 连接处理 =====================
static void handleConnection(socket_t fd){
    std::string head;
    int hlen = readHeaders(fd, head);
    if(hlen<0){ CLOSE_SOCKET(fd); return; }
    HttpReq req;
    if(!parseHttp(head.substr(0,hlen), req)){ CLOSE_SOCKET(fd); return; }

    // 路由
    if(req.path=="/api/events"){
        handleSSE(fd); return;
    }
    if(req.path=="/api/state"){
        sendJson(fd, buildStateJson()); CLOSE_SOCKET(fd); return;
    }
    if(req.path=="/api/send-text"){ handleSendText(fd, req); CLOSE_SOCKET(fd); return; }
    if(req.path=="/api/send-file"){ handleSendFile(fd, req); CLOSE_SOCKET(fd); return; }
    if(req.path=="/api/accept-file"){ handleAcceptFile(fd, req); CLOSE_SOCKET(fd); return; }
    if(req.path=="/api/reject-file"){ handleRejectFile(fd, req); CLOSE_SOCKET(fd); return; }
    // 静态资源
    if(req.path=="/" || req.path==""){ serveStatic(fd, "/index.html"); }
    else serveStatic(fd, req.path);
    CLOSE_SOCKET(fd);
}

static void acceptLoop(socket_t listenFd){
    using namespace std::chrono;
    while(g_app.running.load()){
        fd_set rfds; FD_ZERO(&rfds); FD_SET(listenFd,&rfds);
        timeval tv{0,200000};
        int r=select((int)listenFd+1,&rfds,nullptr,nullptr,&tv);
        if(r<=0) continue;
        socket_t fd=accept(listenFd,nullptr,nullptr);
        if(fd==INVALID_SOCK) continue;
        std::thread(&handleConnection, fd).detach();
    }
}

// ===================== 定位可执行目录 / 网页根 =====================
// Windows 上 argv / GetModuleFileName 拿到的是系统代码页（GBK）字节，
// 而本程序统一用 UTF-8 输出，故把路径/参数统一转成 UTF-8，避免混合编码乱码。
static std::string toUtf8(const std::string& s){
    #ifdef _WIN32
    if(s.empty()) return s;
    int wlen = MultiByteToWideChar(CP_ACP, 0, s.c_str(), (int)s.size(), nullptr, 0);
    if(wlen<=0) return s;
    std::wstring w(wlen, L'\0');
    MultiByteToWideChar(CP_ACP, 0, s.c_str(), (int)s.size(), &w[0], wlen);
    int ulen = WideCharToMultiByte(CP_UTF8, 0, w.c_str(), wlen, nullptr, 0, nullptr, nullptr);
    if(ulen<=0) return s;
    std::string u(ulen, '\0');
    WideCharToMultiByte(CP_UTF8, 0, w.c_str(), wlen, &u[0], ulen, nullptr, nullptr);
    return u;
    #else
    return s; // POSIX 下 argv 本就是 UTF-8
    #endif
}
// UTF-8 窄串 -> 宽串（用于把 --web 参数交给 fs::path 宽字符构造）
static std::wstring toWide(const std::string& utf8){
    #ifdef _WIN32
    if(utf8.empty()) return {};
    int wlen = MultiByteToWideChar(CP_UTF8, 0, utf8.c_str(), (int)utf8.size(), nullptr, 0);
    if(wlen<=0) return {};
    std::wstring w(wlen, L'\0');
    MultiByteToWideChar(CP_UTF8, 0, utf8.c_str(), (int)utf8.size(), &w[0], wlen);
    return w;
    #else
    return std::wstring(utf8.begin(), utf8.end());
    #endif
}
// 宽字符 -> UTF-8 窄串（仅用于打印日志）
static std::string toUtf8Wide(const std::wstring& w){
    #ifdef _WIN32
    if(w.empty()) return {};
    int ulen = WideCharToMultiByte(CP_UTF8, 0, w.c_str(), (int)w.size(), nullptr, 0, nullptr, nullptr);
    if(ulen<=0) return {};
    std::string u(ulen, '\0');
    WideCharToMultiByte(CP_UTF8, 0, w.c_str(), (int)w.size(), &u[0], ulen, nullptr, nullptr);
    return u;
    #else
    std::string s;
    for(wchar_t c : w) s.push_back((char)(uint8_t)c);
    return s;
    #endif
}
// 可执行文件所在目录（宽字符，供 fs::path 拼接 web/ 子目录）
static fs::path exeDirWide(){
    #ifdef _WIN32
    wchar_t buf[MAX_PATH];
    GetModuleFileNameW(nullptr, buf, MAX_PATH);
    return fs::path(buf).parent_path();
    #elif defined(__APPLE__)
    // macOS 没有 /proc/self/exe，用 _NSGetExecutablePath 获取可执行文件绝对路径
    char buf[4096];
    uint32_t size = sizeof(buf);
    if(_NSGetExecutablePath(buf, &size) != 0) return ".";
    return fs::path(buf).parent_path();
    #else
    // Linux: /proc/self/exe
    char buf[4096];
    ssize_t n=readlink("/proc/self/exe", buf, sizeof(buf)-1);
    if(n<=0) return ".";
    buf[n]=0;
    return fs::path(buf).parent_path();
    #endif
}

// 检测 TCP 端口能否绑定（未被其它进程 LISTEN 占用）
static bool isTcpPortAvailable(uint16_t port){
    if(port==0) return false;
    socket_t s = socket(AF_INET, SOCK_STREAM, IPPROTO_TCP);
    if(s==INVALID_SOCK) return false;
    #ifndef _WIN32
    // POSIX: 允许复用 TIME_WAIT 状态端口，但正在 LISTEN 的端口依然无法绑定
    int on=1; setsockopt(s, SOL_SOCKET, SO_REUSEADDR, (const char*)&on, sizeof(on));
    #endif
    sockaddr_in a{};
    a.sin_family = AF_INET;
    a.sin_addr.s_addr = htonl(INADDR_ANY);
    a.sin_port = htons(port);
    bool ok = (bind(s, (sockaddr*)&a, sizeof(a)) == 0);
    CLOSE_SOCKET(s);
    return ok;
}

// ===================== main =====================
int main(int argc, char** argv){
    // 参数：--port N（HTTP 起始端口，被占用时自动顺延），--web DIR（网页根），--name 显示名，--recv DIR
    uint16_t httpPort=41233;
    std::string webRootOverride, displayName, recvDir;
    for(int i=1;i<argc;++i){
        std::string a=toUtf8(argv[i]);
        if(a=="--port" && i+1<argc){ httpPort=(uint16_t)atoi(argv[++i]); }
        else if(a=="--web" && i+1<argc){ webRootOverride=toUtf8(argv[++i]); }
        else if(a=="--name" && i+1<argc){ displayName=toUtf8(argv[++i]); }
        else if(a=="--recv" && i+1<argc){ recvDir=toUtf8(argv[++i]); }
    }

    #ifdef _WIN32
    // 控制台输出切换为 UTF-8（源码中文串是 UTF-8，避免 GBK 代码页乱码）
    SetConsoleOutputCP(CP_UTF8);
    WSADATA wsa; WSAStartup(MAKEWORD(2,2), &wsa);
    #endif

    // 端口自动避让：HTTP / 核心 TCP / UDP 发现端口作为一组整体顺延，
    // 保持 service = http - 1、disc = http - 2，避免同机多实例端口互相撞号。
    uint16_t httpStart = httpPort;
    uint16_t chosenHttp = 0, freeService = 0, freeDisc = 0;
    for(int off=0; off<100; ++off){
        int h = (int)httpStart + off;
        int s = h - 1;
        int d = h - 2;
        if(h > 65535 || d < 1) break;
        if(isTcpPortAvailable((uint16_t)h) && isTcpPortAvailable((uint16_t)s)){
            chosenHttp = (uint16_t)h;
            freeService = (uint16_t)s;
            freeDisc = (uint16_t)d;
            break;
        }
    }
    if(!chosenHttp){
        std::cerr<<"[lanserve] 未找到可用端口（HTTP 起始 "<<httpStart<<"）\n";
        return 1;
    }
    httpPort = chosenHttp;

    // webRoot 用宽字符 fs::path（MSVC 下窄字符串按 GBK 解码，中文目录会乱码）
    if(!webRootOverride.empty()){
        g_app.webRoot = fs::path(toWide(webRootOverride));
    } else {
        g_app.webRoot = fs::path(exeDirWide()) / "web";
    }
    g_app.httpPort = httpPort;

    // 暂存目录（发出去的文件先落这里）
    g_app.stagingDir = (fs::temp_directory_path()/"LanChat_uploads").string();
    std::error_code ec; fs::create_directories(g_app.stagingDir, ec);

    // 配置核心节点（使用自动避让后的端口）
    Config cfg;
    cfg.discPort = freeDisc;
    cfg.servicePort = freeService;
    if(!displayName.empty()) cfg.displayName=displayName;
    if(!recvDir.empty()) cfg.receiveDir=recvDir;
    // 网页版默认自动接收？不——保持需确认（安全），前端弹确认按钮。
    cfg.autoAccept=false;

    LNode node(cfg);
    g_app.node=&node;

    if(!node.start()){
        // 打印具体失败原因（事件队列里记录了详细日志：监听端口失败 / WSAStartup 失败）
        std::vector<Event> evs;
        node.pollEvents(evs);
        for(const auto& e : evs){
            if(e.type==EvType::Log) std::cerr<<"[lanserve] "<<e.text<<"\n";
        }
        std::cerr<<"[lanserve] 核心节点启动失败\n"
                 <<"  服务端口 "<<cfg.servicePort<<" / 发现端口 "<<cfg.discPort
                 <<"，请检查防火墙或端口占用\n";
        return 1;
    }
    std::cout<<"LANSERVE_PORT="<<httpPort<<"\n"  // 供启动脚本读取实际使用的 HTTP 端口
             <<"[lanserve] 网页版服务启动\n"
             <<"  本机: "<<node.config().displayName<<" @ "<<node.self().preferredIp<<"\n"
             <<"  网页: http://"<<node.self().preferredIp<<":"<<httpPort<<"/\n"
             <<"  核心端口: TCP "<<cfg.servicePort<<" / UDP "<<cfg.discPort<<"\n"
             <<"  网页根: "<<toUtf8Wide(g_app.webRoot.wstring())<<"\n"
             <<"  暂存: "<<g_app.stagingDir<<"\n"
             <<std::flush;

    g_app.running=true;
    // 事件广播线程
    std::thread broadcaster(&broadcasterLoop);
    // HTTP 监听 + accept
    socket_t listenFd = createTcpListener(httpPort, 64);
    if(listenFd==INVALID_SOCK){
        std::cerr<<"[lanserve] HTTP 端口 "<<httpPort<<" 监听失败\n";
        g_app.running=false;
        broadcaster.join();
        node.stop(); return 1;
    }
    // 把实际 HTTP 端口写入 exe 同级 .lanserve.port，方便 Windows 批处理读取
    fs::path portFile = fs::path(exeDirWide()) / ".lanserve.port";
    { std::ofstream pf(portFile); if(pf) pf << httpPort << "\n"; }
    acceptLoop(listenFd);
    std::error_code pec; fs::remove(portFile, pec);

    // （acceptLoop 只在 !running 时退出）
    g_app.running=false;
    broadcaster.join();
    CLOSE_SOCKET(listenFd);
    node.stop();
    #ifdef _WIN32
    WSACleanup();
    #endif
    return 0;
}