package lan

// Protocol.go — 局域网通信协议（对应 C++ 版 Protocol.h / BinBuf.h）
// 所有整数大端（网络序）；字符串 [u16 len][UTF-8]。
// 与 C++ 版保持字节级兼容，新旧版本可互通。

import (
	"encoding/binary"
	"strings"
)

// ---- 发现协议命令（UDP）----
const (
	DiscAnnounce uint8 = 1 // "我来也"：广播自身信息
	DiscAnswer   uint8 = 2 // 回应某个 announce
	DiscExit     uint8 = 3 // "我去也"：离线通知
	DiscWho      uint8 = 4 // 主动探测：谁在线？
	DiscHere     uint8 = 5 // 对 WHO 的回应（单播）
)

// ---- TCP 消息类型 ----
const (
	MsgText       uint16 = 1 // 文本聊天
	MsgFileOffer  uint16 = 2 // 我要给你发一个文件
	MsgFileAck    uint16 = 3 // 接收端就绪/拒绝
	MsgFileCancel uint16 = 4 // 取消传输
	MsgFileDone   uint16 = 5 // 接收端确认收完
	MsgPing       uint16 = 6
	MsgPong       uint16 = 7
	MsgImage      uint16 = 8 // 图片消息（Go 版扩展：单帧携带图片，≤10MB）
)

// ---- TCP 连接首字节：通道标识 ----
const (
	ChMsg  byte = 0x01 // 消息通道（持久，双向，长度前缀帧）
	ChFile byte = 0x02 // 文件流通道（一次性：头 + 原始数据）
)

const protoVersion = 1

// ================= 二进制读写器 =================

// Writer 顺序追加字节
type Writer struct{ b []byte }

func NewWriter() *Writer { return &Writer{} }

func (w *Writer) U8(v byte) { w.b = append(w.b, v) }

func (w *Writer) U16(v uint16) {
	var t [2]byte
	binary.BigEndian.PutUint16(t[:], v)
	w.b = append(w.b, t[:]...)
}

func (w *Writer) U32(v uint32) {
	var t [4]byte
	binary.BigEndian.PutUint32(t[:], v)
	w.b = append(w.b, t[:]...)
}

func (w *Writer) U64(v uint64) {
	var t [8]byte
	binary.BigEndian.PutUint64(t[:], v)
	w.b = append(w.b, t[:]...)
}

// Str 写 [u16 长度][内容]
func (w *Writer) Str(s string) {
	w.U16(uint16(len(s)))
	w.b = append(w.b, s...)
}

// Raw 无长度前缀追加
func (w *Writer) Raw(s string) { w.b = append(w.b, s...) }

// RawBytes 无长度前缀追加原始字节
func (w *Writer) RawBytes(b []byte) { w.b = append(w.b, b...) }

func (w *Writer) Bytes() []byte { return w.b }
func (w *Writer) Size() int     { return len(w.b) }

// Reader 顺序消费字节，越界返回 false
type Reader struct {
	b   []byte
	off int
}

func NewReader(b []byte) *Reader { return &Reader{b: b} }

func (r *Reader) Remaining() int { return len(r.b) - r.off }

func (r *Reader) U8() (byte, bool) {
	if r.Remaining() < 1 {
		return 0, false
	}
	v := r.b[r.off]
	r.off++
	return v, true
}

func (r *Reader) U16() (uint16, bool) {
	if r.Remaining() < 2 {
		return 0, false
	}
	v := binary.BigEndian.Uint16(r.b[r.off:])
	r.off += 2
	return v, true
}

func (r *Reader) U32() (uint32, bool) {
	if r.Remaining() < 4 {
		return 0, false
	}
	v := binary.BigEndian.Uint32(r.b[r.off:])
	r.off += 4
	return v, true
}

func (r *Reader) U64() (uint64, bool) {
	if r.Remaining() < 8 {
		return 0, false
	}
	v := binary.BigEndian.Uint64(r.b[r.off:])
	r.off += 8
	return v, true
}

func (r *Reader) Str() (string, bool) {
	n, ok := r.U16()
	if !ok {
		return "", false
	}
	if r.Remaining() < int(n) {
		return "", false
	}
	s := string(r.b[r.off : r.off+int(n)])
	r.off += int(n)
	return s, true
}

func (r *Reader) ReadN(n int) ([]byte, bool) {
	if r.Remaining() < n {
		return nil, false
	}
	s := r.b[r.off : r.off+n]
	r.off += n
	return s, true
}

// ================= 发现包（UDP） =================

type DiscPacket struct {
	Cmd  uint8
	Name string // 显示名（计算机名）
	Host string // 主机名
	IP   string // 该节点的 IPv4
	Port uint16 // TCP 服务端口
	OS   uint8  // 0=win 1=mac 2=linux
	Seq  uint32 // 序列号
	MAC  string // 可选：本机网卡 MAC（小写冒号分隔）。追加在包尾——旧版忽略尾部、新版容错缺字段，保持字节级兼容
}

func EncodeDisc(p DiscPacket) []byte {
	w := NewWriter()
	w.U8('L')
	w.U8('A')
	w.U8(protoVersion)
	w.U8(p.Cmd)
	w.Str(p.Name)
	w.Str(p.Host)
	w.U8(byte(len(p.IP)))
	w.Raw(p.IP)
	w.U16(p.Port)
	w.U8(p.OS)
	w.U32(p.Seq)
	// MAC 可选字段（追加在包尾，保持与旧版字节级兼容：旧版解码到此结束、忽略尾部多余字节）
	if p.MAC != "" {
		w.U8(byte(len(p.MAC)))
		w.Raw(p.MAC)
	}
	return w.Bytes()
}

func DecodeDisc(b []byte) (DiscPacket, bool) {
	r := NewReader(b)
	m0, ok := r.U8()
	if !ok || m0 != 'L' {
		return DiscPacket{}, false
	}
	m1, ok := r.U8()
	if !ok || m1 != 'A' {
		return DiscPacket{}, false
	}
	ver, ok := r.U8()
	if !ok || ver != protoVersion {
		return DiscPacket{}, false
	}
	cmd, ok := r.U8()
	if !ok {
		return DiscPacket{}, false
	}
	name, ok1 := r.Str()
	host, ok2 := r.Str()
	iplen, ok := r.U8()
	if !ok || r.Remaining() < int(iplen) {
		return DiscPacket{}, false
	}
	ipBytes, ok := r.ReadN(int(iplen))
	if !ok {
		return DiscPacket{}, false
	}
	port, ok := r.U16()
	if !ok {
		return DiscPacket{}, false
	}
	osId, ok := r.U8()
	if !ok {
		return DiscPacket{}, false
	}
	seq, ok := r.U32()
	if !ok {
		return DiscPacket{}, false
	}
	// MAC 可选（旧版包无此字段：剩余字节为 0，跳过；新版包带 MAC 则读取）
	mac := ""
	if r.Remaining() >= 1 {
		if ml, ok := r.U8(); ok && ml > 0 && ml <= 32 && r.Remaining() >= int(ml) {
			if b, ok := r.ReadN(int(ml)); ok {
				mac = string(b)
			}
		}
	}
	return DiscPacket{
		Cmd: cmd, Name: name, Host: host,
		IP: string(ipBytes), Port: port, OS: osId, Seq: seq, MAC: mac,
	}, ok1 && ok2
}

// ================= 文件流头（TCP 文件流通道） =================

type FileStreamHeader struct {
	FileID    uint32
	Offset    uint64
	Len       uint64
	TotalSize uint64
	Name      string
}

// 发送端：写 [u32 headerLen][header][raw data...]
func EncodeStreamHeader(h FileStreamHeader) []byte {
	var inner Writer
	inner.U32(h.FileID)
	inner.U64(h.Offset)
	inner.U64(h.Len)
	inner.U64(h.TotalSize)
	inner.Str(h.Name)
	w := NewWriter()
	w.U32(uint32(inner.Size()))
	w.Raw(string(inner.Bytes()))
	return w.Bytes()
}

// 接收端：读 [u32 headerLen] 然后解析头字段
func DecodeStreamHeader(b []byte) (FileStreamHeader, bool) {
	r := NewReader(b)
	hl, ok := r.U32()
	if !ok || r.Remaining() < int(hl) {
		return FileStreamHeader{}, false
	}
	inner := NewReader(r.b[r.off : r.off+int(hl)])
	r.off += int(hl)
	fid, ok1 := inner.U32()
	off, ok2 := inner.U64()
	ln, ok3 := inner.U64()
	total, ok4 := inner.U64()
	name, ok5 := inner.Str()
	return FileStreamHeader{
		FileID: fid, Offset: off, Len: ln, TotalSize: total, Name: name,
	}, ok1 && ok2 && ok3 && ok4 && ok5
}

// ================= 消息帧（TCP 消息通道） =================
// 帧 = [u32 BE payloadLen][payload]
// payload = [u16 type][type 专属字段...]
// 文本 payload:  u16 type | u16 nameLen | name | u32 textLen | text
// 文件offer:     u16 type | u32 fileId | u64 size | u16 nameLen | name | u8 streams | u16 senderPort
// 文件ack:       u16 type | u32 fileId | u8 status(0=ready,1=reject)
// 文件done:      u16 type | u32 fileId
// 图片消息:      u16 type | u16 nameLen | name | u16 fileNameLen | fileName | u32 imgLen | imgBytes
// （图片走消息通道单帧，不走文件 offer/确认管线；上限 10MB，帧上限 16MB 留余量）

// 文本字段（type 之后）：[u16 nameLen][name][u32 textLen][text]
func EncodeTextFields(senderName, text string) []byte {
	w := NewWriter()
	w.Str(senderName)
	w.U32(uint32(len(text)))
	w.Raw(text)
	return w.Bytes()
}

func DecodeTextFields(b []byte) (string, string, bool) {
	r := NewReader(b)
	name, ok1 := r.Str()
	tlen, ok := r.U32()
	if !ok || r.Remaining() < int(tlen) {
		return "", "", false
	}
	txt, ok2 := r.ReadN(int(tlen))
	if !ok2 {
		return "", "", false
	}
	return name, string(txt), ok1
}

// ================= 图片消息字段（type 之后） =================
// 格式：[u16 nameLen][senderName][u16 fileNameLen][fileName][u32 imgLen][imgBytes]

// EncodeImageFields 编码图片消息字段
func EncodeImageFields(senderName, fileName string, img []byte) []byte {
	w := NewWriter()
	w.Str(senderName)
	w.Str(fileName)
	w.U32(uint32(len(img)))
	w.RawBytes(img)
	return w.Bytes()
}

// DecodeImageFields 解码图片消息字段（int64 比较防 uint32 溢出）
func DecodeImageFields(b []byte) (senderName, fileName string, img []byte, ok bool) {
	r := NewReader(b)
	sender, ok1 := r.Str()
	fname, ok2 := r.Str()
	n, ok3 := r.U32()
	if !ok1 || !ok2 || !ok3 {
		return "", "", nil, false
	}
	if int64(n) > int64(r.Remaining()) {
		return "", "", nil, false
	}
	img, ok4 := r.ReadN(int(n))
	if !ok4 {
		return "", "", nil, false
	}
	return sender, fname, img, true
}

// ImageMime 按扩展名推断图片 MIME（兼容 / 与 \ 分隔符）
func ImageMime(fileName string) string {
	i := strings.LastIndex(fileName, ".")
	if i < 0 {
		return "application/octet-stream"
	}
	ext := strings.ToLower(fileName[i+1:])
	switch ext {
	case "jpg", "jpeg":
		return "image/jpeg"
	case "png":
		return "image/png"
	case "gif":
		return "image/gif"
	case "webp":
		return "image/webp"
	case "bmp":
		return "image/bmp"
	case "svg":
		return "image/svg+xml"
	case "ico":
		return "image/x-icon"
	case "tif", "tiff":
		return "image/tiff"
	case "avif":
		return "image/avif"
	default:
		return "application/octet-stream"
	}
}