#pragma once
// BinBuf.h — 轻量二进制读写器（header-only，零依赖）
// 用于把消息/文件头编码成字节流、以及从字节流解码。
// 所有整数均为大端（网络字节序），字符串为 [u16 长度][UTF-8 字节]。
#include <cstdint>
#include <cstring>
#include <string>
#include <vector>

namespace lanc {

// 写入器：顺序追加字节
class BinWriter {
public:
    void u8(uint8_t v)  { buf_.push_back(static_cast<char>(v)); }
    void u16(uint16_t v){ buf_.insert(buf_.end(), {char(v>>8), char(v&0xFF)}); }
    void u32(uint32_t v){ buf_.insert(buf_.end(), {char(v>>24), char(v>>16&0xFF), char(v>>8&0xFF), char(v&0xFF)}); }
    void u64(uint64_t v){
        for (int i=56;i>=0;i-=8) buf_.push_back(static_cast<char>((v>>i)&0xFF));
    }
    void str(const std::string& s){
        u16(static_cast<uint16_t>(s.size()));
        buf_.insert(buf_.end(), s.begin(), s.end());
    }
    void bytes(const void* p, size_t n){
        const char* c = static_cast<const char*>(p);
        buf_.insert(buf_.end(), c, c+n);
    }
    void raw(const std::string& s){ buf_.insert(buf_.end(), s.begin(), s.end()); } // 无长度前缀
    const std::vector<char>& data() const { return buf_; }
    size_t size() const { return buf_.size(); }
    void clear(){ buf_.clear(); }
private:
    std::vector<char> buf_;
};

// 读取器：顺序消费字节，越界返回失败标志
class BinReader {
public:
    explicit BinReader(const char* p, size_t n) : p_(p), n_(n), off_(0) {}
    explicit BinReader(const std::vector<char>& v) : p_(v.data()), n_(v.size()), off_(0) {}
    explicit BinReader(const std::string& s) : p_(s.data()), n_(s.size()), off_(0) {}

    bool ok() const { return off_ <= n_; }
    size_t remaining() const { return n_ - off_; }

    bool u8(uint8_t& v){ if(remaining()<1) return false; v=*reinterpret_cast<const uint8_t*>(p_+off_); off_+=1; return true; }
    bool u16(uint16_t& v){ if(remaining()<2) return false; v=(uint16_t)((uint8_t)p_[off_]<<8 | (uint8_t)p_[off_+1]); off_+=2; return true; }
    bool u32(uint32_t& v){ if(remaining()<4) return false; v=((uint32_t)(uint8_t)p_[off_]<<24)|((uint32_t)(uint8_t)p_[off_+1]<<16)|((uint32_t)(uint8_t)p_[off_+2]<<8)|(uint32_t)(uint8_t)p_[off_+3]; off_+=4; return true; }
    bool u64(uint64_t& v){ if(remaining()<8) return false; uint64_t r=0; for(int i=0;i<8;i++){ r=(r<<8)|(uint8_t)p_[off_+i]; } off_+=8; v=r; return true; }
    bool str(std::string& s){
        uint16_t len; if(!u16(len)) return false;
        if(remaining()<len) return false;
        s.assign(p_+off_, len); off_+=len; return true;
    }
    bool bytes(void* dst, size_t n){ if(remaining()<n) return false; std::memcpy(dst, p_+off_, n); off_+=n; return true; }
    // 跳过 n 字节（用于流式数据）
    void skip(size_t n){ off_ += (n<=remaining()? n: remaining()); }
private:
    const char* p_;
    size_t n_;
    size_t off_;
};

} // namespace lanc