#pragma once
// Protocol.h — 局域网通信协议定义（仿飞鸽传书，升级为并行多流文件传输）
//
// 设计要点（参考 IPMsg Draft-9）：
//  - 发现：UDP 广播 "announce/answer/who/here/exit"，心跳保活，超时判离线。
//  - 消息：TCP 持久连接，长度前缀帧，承载文本聊天与文件控制（offer/ack/cancel/done）。
//  - 文件：TCP 并行多流。发送端把文件按字节范围切 N 段，每段一条连接，
//          接收端按 offset 写入预分配文件。大缓冲 + 多流 => 逼近网卡极限。
//
// 所有整数大端（网络序）；字符串 [u16 len][UTF-8]。

#include <cstdint>
#include <string>
#include <vector>
#include "BinBuf.h"

namespace lanc {

// ---- 发现协议命令（UDP）----
enum DiscCmd : uint8_t {
    DISC_ANNOUNCE = 1,  // "我来也"：广播自身信息（等价 IPMSG_BR_ENTRY）
    DISC_ANSWER   = 2,  // 回应某个 announce（等价 IPMSG_ANSENTRY）
    DISC_EXIT     = 3,  // "我去也"：离线通知（等价 IPMSG_BR_EXIT）
    DISC_WHO      = 4,  // 主动探测：谁在线？
    DISC_HERE     = 5   // 对 WHO 的回应（单播）
};

// ---- TCP 消息类型 ----
enum MsgType : uint16_t {
    MSG_TEXT       = 1, // 文本聊天
    MSG_FILE_OFFER = 2, // 我要给你发一个文件（fileId,size,name,streams）
    MSG_FILE_ACK   = 3, // 接收端就绪/拒绝（fileId,status）
    MSG_FILE_CANCEL= 4, // 取消传输
    MSG_FILE_DONE  = 5, // 接收端确认收完（fileId）
    MSG_PING       = 6,
    MSG_PONG       = 7
};

// ---- TCP 连接首字节：通道标识 ----
enum Channel : uint8_t {
    CH_MSG  = 0x01,  // 消息通道（持久，双向，长度前缀帧）
    CH_FILE = 0x02   // 文件流通道（一次性：头 + 原始数据）
};

constexpr const char* DISC_MAGIC = "LA";
constexpr uint8_t PROTO_VERSION = 1;

// 默认端口（可在配置中覆盖）
constexpr uint16_t DEFAULT_DISC_PORT     = 41231; // UDP 发现
constexpr uint16_t DEFAULT_SERVICE_PORT  = 41232; // TCP 服务（消息+文件流）

// ================= 发现包编解码（UDP） =================
struct DiscPacket {
    uint8_t cmd;
    std::string name;   // 显示名（计算机名）
    std::string host;   // 主机名
    std::string ip;     // 该节点的 IPv4
    uint16_t port;      // TCP 服务端口
    uint8_t os;         // 0=win 1=mac 2=linux
    uint32_t seq;       // 序列号（去重/心跳）
};

inline void writeDiscPacket(BinWriter& w, const DiscPacket& p){
    w.u8('L'); w.u8('A');
    w.u8(PROTO_VERSION);
    w.u8(p.cmd);
    w.str(p.name);
    w.str(p.host);
    w.u8((uint8_t)p.ip.size());
    w.raw(p.ip);
    w.u16(p.port);
    w.u8(p.os);
    w.u32(p.seq);
}

inline bool readDiscPacket(BinReader& r, DiscPacket& p){
    uint8_t m0, m1;
    if(!r.u8(m0) || !r.u8(m1)) return false;
    if(m0!='L' || m1!='A') return false;
    uint8_t ver;
    if(!r.u8(ver) || ver!=PROTO_VERSION) return false;
    uint8_t cmd;
    if(!r.u8(cmd)) return false;
    bool ok1 = r.str(p.name);
    bool ok2 = r.str(p.host);
    uint8_t iplen;
    if(!r.u8(iplen)) return false;
    if(r.remaining() < iplen) return false;
    std::string ip(iplen, '\0');
    if(iplen>0 && !r.bytes(&ip[0], iplen)) return false;
    p.ip = ip;
    uint16_t port; if(!r.u16(port)) return false;
    uint8_t os;    if(!r.u8(os))   return false;
    uint32_t seq;  if(!r.u32(seq)) return false;
    p.cmd=cmd; p.port=port; p.os=os; p.seq=seq;
    return ok1 && ok2;
}

// ================= 文件流头编解码（TCP 文件流通道） =================
struct FileStreamHeader {
    uint32_t fileId;
    uint64_t offset;
    uint64_t len;
    uint64_t totalSize;
    std::string name;
};

// 发送端：写 [u32 headerLen][header][raw data...]
inline void writeFileStreamHeader(BinWriter& out, const FileStreamHeader& h){
    BinWriter hdr;
    hdr.u32(h.fileId); hdr.u64(h.offset); hdr.u64(h.len); hdr.u64(h.totalSize); hdr.str(h.name);
    out.u32((uint32_t)hdr.size());
    out.bytes(hdr.data().data(), hdr.size());
}

// 接收端：读 [u32 headerLen] 然后解析头字段
inline bool readFileStreamHeader(BinReader& r, FileStreamHeader& h){
    uint32_t hl;
    if(!r.u32(hl)) return false;
    if(r.remaining() < hl) return false;
    bool ok1=r.u32(h.fileId);
    bool ok2=r.u64(h.offset);
    bool ok3=r.u64(h.len);
    bool ok4=r.u64(h.totalSize);
    bool ok5=r.str(h.name);
    return ok1&&ok2&&ok3&&ok4&&ok5;
}

// ================= 消息帧（TCP 消息通道） =================
// 帧 = [u32 BE payloadLen][payload]
// payload = [u16 type][type 专属字段...]
// 文本 payload:  u16 type | u16 nameLen | name | u32 textLen | text
// 文件offer:     u16 type | u32 fileId | u64 size | u16 nameLen | name | u8 streams
// 文件ack:       u16 type | u32 fileId | u8 status(0=ready,1=reject)
// 文件done:      u16 type | u32 fileId

// 文本 payload（type 之后的字段）：[u16 nameLen][name][u32 textLen][text]
// 注意：调用方（LNode 分发器）已先读出 u16 type 做 switch，本函数只解析 type 之后的字段。
inline void writeTextFields(BinWriter& w, const std::string& senderName, const std::string& text){
    w.str(senderName);
    w.u32((uint32_t)text.size());
    w.raw(text);
}

inline bool readTextFields(BinReader& r, std::string& senderName, std::string& text){
    bool ok1=r.str(senderName);
    uint32_t tlen; if(!r.u32(tlen)) return false;
    if(r.remaining()<tlen) return false;
    text.assign(tlen, '\0');
    if(tlen>0 && !r.bytes(&text[0], tlen)) return false;
    return ok1;
}

} // namespace lanc