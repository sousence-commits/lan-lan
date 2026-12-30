// NetUtils.cpp — 跨平台实现（Windows / macOS / Linux）
#include "NetUtils.h"

#include <cstdio>
#include <cstring>
#include <thread>
#include <chrono>

#ifdef _WIN32
  #ifndef _WIN32_WINNT
  #define _WIN32_WINNT 0x0601
  #endif
  #include <winsock2.h>
  #include <ws2tcpip.h>
  #include <windows.h>
  #include <iphlpapi.h>
  #include <stdlib.h>
  #pragma comment(lib, "ws2_32.lib")
  #pragma comment(lib, "iphlpapi.lib")
  using socklen_t = int;
#else
  #include <unistd.h>
  #include <sys/socket.h>
  #include <netinet/in.h>
  #include <netinet/tcp.h>
  #include <arpa/inet.h>
  #include <ifaddrs.h>
  #include <net/if.h>
  #include <netdb.h>
  #include <sys/types.h>
  #include <fcntl.h>
  #define SOCKET int
  #define INVALID_SOCKET (-1)
  #define SOCKET_ERROR (-1)
  #define closesocket close
#endif

namespace lanc {

static std::string wideToUtf8(const wchar_t* w){
    if(!w) return {};
    #ifdef _WIN32
    int n = WideCharToMultiByte(CP_UTF8, 0, w, -1, nullptr, 0, nullptr, nullptr);
    if(n<=0) return {};
    std::string s(n-1, '\0');
    WideCharToMultiByte(CP_UTF8, 0, w, -1, &s[0], n, nullptr, nullptr);
    return s;
    #else
    // macOS/Linux: wchar_t 通常为 4 字节 UTF-32，手动转 UTF-8
    std::string s;
    for(const wchar_t* p=w; *p; ++p){
        uint32_t cp = (uint32_t)*p;
        if(cp<0x80) s.push_back((char)cp);
        else if(cp<0x800){ s.push_back((char)(0xC0|(cp>>6))); s.push_back((char)(0x80|(cp&0x3F))); }
        else if(cp<0x10000){ s.push_back((char)(0xE0|(cp>>12))); s.push_back((char)(0x80|((cp>>6)&0x3F))); s.push_back((char)(0x80|(cp&0x3F))); }
        else { s.push_back((char)(0xF0|(cp>>18))); s.push_back((char)(0x80|((cp>>12)&0x3F))); s.push_back((char)(0x80|((cp>>6)&0x3F))); s.push_back((char)(0x80|(cp&0x3F))); }
    }
    return s;
    #endif
}

LocalInfo getLocalInfo(){
    LocalInfo info;
    // 主机名（Winsock gethostname 只接受 char*；主机名通常为 ASCII，无需转换）
    char host[256]{};
    #ifdef _WIN32
    if(gethostname(host, sizeof(host))==0) info.hostName = host;
    // 计算机名（显示名，用宽字符 API 取，再转 UTF-8）
    wchar_t wname[256]{}; DWORD nlen=256;
    if(GetComputerNameExW(ComputerNameDnsHostname, wname, &nlen)) info.computerName = wideToUtf8(wname);
    #else
    if(gethostname(host, sizeof(host))==0) info.hostName = host;
    info.computerName = info.hostName; // 非 Windows 用主机名兜底
    #endif
    if(info.computerName.empty()) info.computerName = "LAN-Node";

    // 枚举 IPv4
    #ifdef _WIN32
    IP_ADAPTER_ADDRESSES* aa=nullptr; DWORD sz=16384;
    ULONG err = GetAdaptersAddresses(AF_INET, GAA_FLAG_INCLUDE_PREFIX, nullptr, aa, &sz);
    if(err==ERROR_BUFFER_OVERFLOW){
        aa=(IP_ADAPTER_ADDRESSES*)malloc(sz);
        err = GetAdaptersAddresses(AF_INET, GAA_FLAG_INCLUDE_PREFIX, nullptr, aa, &sz);
    }
    if(err==NO_ERROR && aa){
        for(IP_ADAPTER_ADDRESSES* a=aa; a; a=a->Next){
            if(a->IfType==IF_TYPE_SOFTWARE_LOOPBACK) continue;
            for(IP_ADAPTER_UNICAST_ADDRESS* u=a->FirstUnicastAddress; u; u=u->Next){
                if(u->Address.lpSockaddr->sa_family!=AF_INET) continue;
                sockaddr_in* sin=reinterpret_cast<sockaddr_in*>(u->Address.lpSockaddr);
                char ip[INET_ADDRSTRLEN]{};
                inet_ntop(AF_INET, &sin->sin_addr, ip, sizeof(ip));
                // 跳过 127.x 与 0.x
                if(strncmp(ip,"127.",5)==0 || strncmp(ip,"0.",2)==0) continue;
                info.ips.push_back(ip);
            }
        }
        free(aa);
    }
    #else
    struct ifaddrs* ifa=nullptr;
    if(getifaddrs(&ifa)==0){
        for(struct ifaddrs* it=ifa; it; it=it->ifa_next){
            if(!it->ifa_addr) continue;
            if(it->ifa_addr->sa_family!=AF_INET) continue;
            // 跳过回环与链路本地
            if((it->ifa_flags & IFF_LOOPBACK)) continue;
            char ip[INET_ADDRSTRLEN]{};
            inet_ntop(AF_INET, &((struct sockaddr_in*)it->ifa_addr)->sin_addr, ip, sizeof(ip));
            info.ips.push_back(ip);
        }
        freeifaddrs(ifa);
    }
    #endif

    if(info.ips.empty()) info.preferredIp = "127.0.0.1";
    else info.preferredIp = info.ips.front();
    return info;
}

std::string subnetBroadcast(const std::string& ip){
    // 默认按 /24 计算（绝大多数家庭/办公局域网）
    // 192.168.1.5 -> 192.168.1.255
    size_t last = ip.find_last_of('.');
    if(last==std::string::npos) return "255.255.255.255";
    return ip.substr(0, last+1) + "255";
}

void setSocketRecvBuffer(int fd, int bytes){
    int v=bytes;
    setsockopt(fd, SOL_SOCKET, SO_RCVBUF, (const char*)&v, sizeof(v));
}
void setSocketSendBuffer(int fd, int bytes){
    int v=bytes;
    setsockopt(fd, SOL_SOCKET, SO_SNDBUF, (const char*)&v, sizeof(v));
}
void setTcpNoDelay(int fd, bool on){
    int v=on?1:0;
    setsockopt(fd, IPPROTO_TCP, TCP_NODELAY, (const char*)&v, sizeof(v));
}
void setSocketReuseAddr(int fd, bool on){
    int v=on?1:0;
    setsockopt(fd, SOL_SOCKET, SO_REUSEADDR, (const char*)&v, sizeof(v));
}
bool setSocketBroadcast(int fd, bool on){
    int v=on?1:0;
    return setsockopt(fd, SOL_SOCKET, SO_BROADCAST, (const char*)&v, sizeof(v))==0;
}

int createTcpListener(uint16_t port, int backlog){
    SOCKET s = socket(AF_INET, SOCK_STREAM, IPPROTO_TCP);
    if(s==INVALID_SOCKET) return -1;
    setSocketReuseAddr(s, true);
    setSocketRecvBuffer(s, 1024*1024); // 1MB 接收缓冲（利于吞吐）
    setSocketSendBuffer(s, 1024*1024); // 1MB 发送缓冲

    sockaddr_in addr{};
    addr.sin_family = AF_INET;
    addr.sin_addr.s_addr = htonl(INADDR_ANY);
    addr.sin_port = htons(port);
    if(bind(s, (sockaddr*)&addr, sizeof(addr))!=0){ closesocket(s); return -1; }
    if(listen(s, backlog)!=0){ closesocket(s); return -1; }
    return (int)s;
}

int platformId(){
    #ifdef _WIN32
    return 0;
    #elif defined(__APPLE__)
    return 1;
    #else
    return 2;
    #endif
}
const char* platformName(){
    #ifdef _WIN32
    return "windows";
    #elif defined(__APPLE__)
    return "macos";
    #else
    return "linux";
    #endif
}

void sleepMs(int ms){ std::this_thread::sleep_for(std::chrono::milliseconds(ms)); }

} // namespace lanc