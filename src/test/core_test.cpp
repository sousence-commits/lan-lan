// core_test.cpp — 核心层端到端测试（文本 + 大文件并行传输 + 吞吐测量）
// 在环回接口上跑两个 LNode 实例（不同端口），验证：
//   1) 文本消息收发
//   2) 大文件并行多流传输完整性 + 吞吐
// 运行：./core_test
#include "LNode.h"
#include "Protocol.h"
#include <cstdio>
#include <cstdlib>
#include <fstream>
#include <iostream>
#include <string>
#include <vector>
#include <chrono>
#include <thread>
#include <filesystem>
#include <algorithm>
#include <cstring>

using namespace lanc;
namespace fs = std::filesystem;

static std::string humanBytes(double b){
    char buf[64];
    const char* u[]={"B","KB","MB","GB"};
    int i=0; double v=b;
    while(v>=1024 && i<3){ v/=1024; i++; }
    snprintf(buf,sizeof(buf),"%.2f %s",v,u[i]);
    return buf;
}

int main(){
    std::cout<<"==== 局域网通信核心层测试 ====\n";

    // 清理/准备目录
    fs::path srcDir="test_src", dstDir="test_recv";
    fs::remove_all(srcDir); fs::remove_all(dstDir);
    fs::create_directories(srcDir); fs::create_directories(dstDir);

    // 两个节点：不同服务端口与发现端口（同机环回，避免端口冲突）
    Config cfgA, cfgB;
    cfgA.servicePort=41332; cfgA.discPort=41241; cfgA.autoAccept=false; cfgA.displayName="NodeA";
    cfgB.servicePort=41333; cfgB.discPort=41242; cfgB.autoAccept=true;  cfgB.displayName="NodeB";
    cfgB.receiveDir=dstDir.string();

    LNode A(cfgA), B(cfgB);
    if(!A.start()){ std::cerr<<"NodeA 启动失败\n"; return 1; }
    if(!B.start()){ std::cerr<<"NodeB 启动失败\n"; return 1; }
    std::cout<<"NodeA 服务端口="<<cfgA.servicePort<<"  NodeB 服务端口="<<cfgB.servicePort<<"\n";
    std::cout<<"NodeA 本机名="<<A.self().computerName<<" IP="<<A.self().preferredIp<<"\n";

    // 手动构造 peerB（绕过发现，环回直连）
    Peer peerB;
    peerB.key="127.0.0.1:"+std::to_string(cfgB.servicePort);
    peerB.ip="127.0.0.1"; peerB.port=cfgB.servicePort;
    peerB.name="NodeB"; peerB.host="NodeB"; peerB.os=(uint8_t)platformId(); peerB.online=true;

    // ---------- 测试 1：文本消息 ----------
    bool textOk = A.sendText(peerB, "你好，局域网通信测试！");
    std::cout<<"\n[文本] 发送结果: "<<(textOk?"成功":"失败")<<"\n";
    // 轮询 B 的事件，找 TextIn
    std::string receivedText;
    auto tTextStart=std::chrono::steady_clock::now();
    bool textRecv=false;
    while(std::chrono::steady_clock::now()-tTextStart < std::chrono::seconds(5)){
        std::vector<Event> evs; B.pollEvents(evs);
        for(auto& e: evs){
            if(e.type==EvType::TextIn){ receivedText=e.text; textRecv=true; break; }
        }
        if(textRecv) break;
        std::this_thread::sleep_for(std::chrono::milliseconds(50));
    }
    std::cout<<"[文本] 接收: "<<(textRecv?("“"+receivedText+"”"):"(未收到)")<<"\n";
    std::cout<<"[文本] 内容匹配: "<<((receivedText=="你好，局域网通信测试！")?"PASS":"FAIL")<<"\n";

    // ---------- 测试 2：大文件并行传输 ----------
    const uint64_t fileSize = 200ull*1024*1024; // 200MB
    fs::path payload = srcDir/"payload.bin";
    {
        std::ofstream f(payload, std::ios::binary);
        std::vector<char> buf(1024*1024, 'A');
        uint64_t written=0;
        while(written<fileSize){
            uint64_t chunk=std::min((uint64_t)buf.size(), fileSize-written);
            f.write(buf.data(), (std::streamsize)chunk);
            written+=chunk;
        }
        f.close();
    }
    std::cout<<"\n[文件] 源文件: "<<payload.string()<<" 大小="<<humanBytes((double)fileSize)<<"\n";
    std::cout<<"[文件] 并行流数="<<cfgA.parallelStreams<<" 块="<<humanBytes((double)cfgA.chunkSize)<<"\n";

    auto t0=std::chrono::steady_clock::now();
    uint32_t fid = A.sendFile(peerB, payload.string());
    std::cout<<"[文件] fileId="<<fid<<" 开始传输\n";

    // 轮询 B 的 TransferDone（接收端收完 = 端到端完成）
    bool done=false; double secs=0; uint64_t lastProg=0;
    auto tStart=std::chrono::steady_clock::now();
    while(std::chrono::steady_clock::now()-tStart < std::chrono::seconds(120)){
        std::vector<Event> evs;
        int n1=B.pollEvents(evs);
        int n2=A.pollEvents(evs);
        (void)n1;(void)n2;
        for(auto& e: evs){
            if(e.type==EvType::FileProgress && e.fileId==fid){
                if(e.transferred!=lastProg){ lastProg=e.transferred; }
            }
            if(e.type==EvType::TransferDone && e.fileId==fid){
                done=true;
            }
            if(e.type==EvType::TransferFail && e.fileId==fid){
                std::cout<<"[文件] 失败: "<<e.reason<<"\n"; done=true;
            }
        }
        if(done) break;
        std::this_thread::sleep_for(std::chrono::milliseconds(50));
    }
    auto t1=std::chrono::steady_clock::now();
    secs=std::chrono::duration<double>(t1-t0).count();

    // 验证接收文件：大小 + 真实内容比对（稀疏预分配会让仅大小校验失真）
    fs::path recvFile = dstDir/"payload.bin";
    bool sizeOk=false; uint64_t recvSize=0; bool contentOk=false;
    if(fs::exists(recvFile)){
        recvSize=fs::file_size(recvFile);
        sizeOk = (recvSize==fileSize);
        if(sizeOk){
            std::ifstream src("test_src/payload.bin", std::ios::binary);
            std::ifstream dst(recvFile.string(), std::ios::binary);
            std::vector<char> sb(1024*1024), db(1024*1024);
            bool ok=true; uint64_t total=0;
            while(true){
                src.read(sb.data(), (std::streamsize)sb.size());
                std::streamsize sn = src.gcount();
                dst.read(db.data(), (std::streamsize)db.size());
                std::streamsize dn = dst.gcount();
                if(sn!=dn){ ok=false; break; }
                if(sn>0 && std::memcmp(sb.data(), db.data(), (size_t)sn)!=0){ ok=false; break; }
                if(sn==0) break;
                total += sn;
            }
            contentOk = ok && (total==fileSize);
        }
    }
    std::cout<<"\n[文件] 传输完成: "<<(done?"是":"否(超时)")<<"\n";
    std::cout<<"[文件] 用时: "<<secs<<" s\n";
    if(secs>0) std::cout<<"[文件] 吞吐: "<<humanBytes((double)fileSize/secs)<<"/s  ("<<(double)fileSize*8/secs/1e6<<" Mbps)\n";
    std::cout<<"[文件] 接收文件大小: "<<recvSize<<"  期望: "<<fileSize<<"  大小: "<<(sizeOk?"PASS":"FAIL")<<"\n";
    std::cout<<"[文件] 内容比对: "<<(contentOk?"PASS":"FAIL")<<"\n";

    // ---------- 汇总 ----------
    bool allPass = textRecv && receivedText=="你好，局域网通信测试！" && done && sizeOk && contentOk;
    std::cout<<"\n==== 结果: "<<(allPass?"全部通过":"有失败项")<<" ====\n";

    A.stop(); B.stop();
    // 清理测试文件
    fs::remove_all(srcDir); fs::remove_all(dstDir);
    return allPass?0:1;
}