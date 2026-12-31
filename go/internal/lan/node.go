package lan

// Node.go — 局域网节点门面（对应 C++ 版 LNode.cpp）
// TCP 服务端口：首字节区分消息通道（CH_MSG）/ 文件流通道（CH_FILE）。

import (
	"encoding/binary"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
)

// PendingOffer 待用户确认的文件 offer
type PendingOffer struct {
	Peer     Peer
	FileName string
	Size     uint64
	Streams  int
}

type Node struct {
	cfg  Config
	self LocalInfo

	reg *PeerRegistry
	ev  *EventQueue
	ftm *TransferManager
	disc *Discovery

	listener net.Listener
	running  atomic.Bool
	stopCh   chan struct{}
	wg       sync.WaitGroup

	pendMu sync.Mutex
	pending map[uint32]PendingOffer
}

func NewNode(cfg Config) *Node {
	self := GetLocalInfo()
	if cfg.DisplayName == "" {
		cfg.DisplayName = self.ComputerName
	}
	ev := NewEventQueue()
	reg := NewPeerRegistry()
	return &Node{
		cfg:     cfg,
		self:    self,
		reg:     reg,
		ev:      ev,
		ftm:     NewTransferManager(cfg, ev),
		disc:    NewDiscovery(cfg, self, reg, ev),
		pending: map[uint32]PendingOffer{},
		stopCh:  make(chan struct{}),
	}
}

func (n *Node) Start() error {
	ln, err := net.Listen("tcp", net.JoinHostPort("0.0.0.0", strconv.Itoa(int(n.cfg.ServicePort))))
	if err != nil {
		n.ev.Push(Event{Type: EvLog, Text: "监听端口 " + strconv.Itoa(int(n.cfg.ServicePort)) + " 失败: " + err.Error()})
		return err
	}
	n.listener = ln
	n.running.Store(true)

	n.wg.Add(1)
	go func() {
		defer n.wg.Done()
		n.acceptLoop()
	}()

	if err := n.disc.Start(); err != nil {
		// 发现端口绑定失败不致命（TCP 服务仍可用），只记日志
		_ = err
	}
	n.ev.Push(Event{Type: EvLog, Text: "已启动: " + n.cfg.DisplayName + " @ " + n.self.PreferredIP +
		" 服务端口 " + strconv.Itoa(int(n.cfg.ServicePort))})
	return nil
}

func (n *Node) Stop() {
	if !n.running.Swap(false) {
		return
	}
	close(n.stopCh)
	if n.disc != nil {
		n.disc.Stop()
	}
	if n.listener != nil {
		n.listener.Close() // 唤醒阻塞的 Accept
	}
	n.wg.Wait()
	n.ftm.Shutdown() // 取消未完成发送、关闭接收句柄
	n.ev.Push(Event{Type: EvLog, Text: "已停止"})
}

func (n *Node) acceptLoop() {
	for n.running.Load() {
		conn, err := n.listener.Accept()
		if err != nil {
			if !n.running.Load() {
				break
			}
			continue
		}
		if tc, ok := conn.(*net.TCPConn); ok {
			tc.SetNoDelay(true)
		}
		// 读首字节：通道标识
		var ch [1]byte
		if _, err := io.ReadFull(conn, ch[:]); err != nil {
			conn.Close()
			continue
		}
		ip, port := peerAddr(conn)
		switch ch[0] {
		case ChMsg:
			n.wg.Add(1)
			go func() {
				defer n.wg.Done()
				n.handleMsgConn(conn, ip, port)
			}()
		case ChFile:
			n.wg.Add(1)
			go func() {
				defer n.wg.Done()
				n.handleFileStream(conn, ip, port)
			}()
		default:
			conn.Close()
		}
	}
}

// peerAddr 远端地址（ACK/控制要回这里，不是本机端口）
func peerAddr(conn net.Conn) (string, uint16) {
	host, portStr, err := net.SplitHostPort(conn.RemoteAddr().String())
	if err != nil {
		return "", 0
	}
	port, err := strconv.Atoi(portStr)
	if err != nil {
		return host, 0
	}
	return host, uint16(port)
}

// resolvePeer 注册表兜底：按 IP 找已注册 peer；没有则用 socket 远端端口构造
func (n *Node) resolvePeer(ip string, port uint16) Peer {
	for _, p := range n.reg.Snapshot() {
		if p.IP == ip {
			return p
		}
	}
	p := Peer{
		Key:    ip + ":" + strconv.Itoa(int(port)),
		IP:     ip,
		Name:   ip,
		Host:   ip,
		Port:   port,
		OS:     uint8(PlatformID()),
		Online: true,
	}
	return p
}

const maxFrameLen = 16 * 1024 * 1024 // 16MB 帧上限（与 C++ 一致）

func (n *Node) handleMsgConn(conn net.Conn, peerIP string, peerPort uint16) {
	defer conn.Close()
	peer := n.resolvePeer(peerIP, peerPort)
	for n.running.Load() {
		var lbuf [4]byte
		if _, err := io.ReadFull(conn, lbuf[:]); err != nil {
			break
		}
		length := binary.BigEndian.Uint32(lbuf[:])
		if length == 0 || length > maxFrameLen {
			break
		}
		payload := make([]byte, length)
		if _, err := io.ReadFull(conn, payload); err != nil {
			break
		}
		r := NewReader(payload)
		msgType, ok := r.U16()
		if !ok {
			continue
		}
		switch msgType {
		case MsgText:
			senderName, text, ok := DecodeTextFields(payload[2:])
			if ok {
				name := peer.Name
				if name == "" {
					name = senderName
				}
				n.ev.Push(Event{Type: EvTextIn, PeerID: peer.Key, PeerName: name, PeerIP: peer.IP, Text: text})
			}
		case MsgFileOffer:
			fileID, ok1 := r.U32()
			size, ok2 := r.U64()
			name, ok3 := r.Str()
			streams, ok4 := r.U8()
			senderPort, ok5 := r.U16()
			if ok1 && ok2 && ok3 && ok4 && ok5 {
				// 用发送端声明的服务端口（ACK/FILE_DONE 要回到这里）
				peer.Port = senderPort
				peer.Key = peer.IP + ":" + strconv.Itoa(int(senderPort))
				po := PendingOffer{Peer: peer, FileName: name, Size: size, Streams: int(streams)}
				n.pendMu.Lock()
				n.pending[fileID] = po
				n.pendMu.Unlock()
				n.ev.Push(Event{Type: EvFileOfferIn, FileID: fileID, FileName: name, FileSize: size,
					PeerID: peer.Key, PeerName: peer.Name, PeerIP: peer.IP})
				if n.cfg.AutoAccept {
					n.ftm.AcceptOffer(peer, fileID, name, size, int(streams), n.cfg.ReceiveDir)
				}
			}
		case MsgFileAck:
			fileID, ok1 := r.U32()
			status, ok2 := r.U8()
			if ok1 && ok2 {
				n.ftm.NotifyAck(fileID, status)
			}
		case MsgFileDone:
			fileID, ok := r.U32()
			if ok {
				n.ftm.NotifyDone(fileID)
			}
		case MsgFileCancel:
			fileID, ok := r.U32()
			if ok {
				// 对端取消：清掉待确认 offer（别再等用户确认），并取消本端会话
				n.pendMu.Lock()
				po, had := n.pending[fileID]
				delete(n.pending, fileID)
				n.pendMu.Unlock()
				if had {
					// 尚未确认就被取消：通知前端自动关闭确认对话框（否则对话框一直挂着）
					n.ev.Push(Event{Type: EvFileOfferCancel, FileID: fileID, FileName: po.FileName,
						FileSize: po.Size, PeerID: po.Peer.Key, PeerName: po.Peer.Name, PeerIP: po.Peer.IP,
						Reason: "对端已取消"})
				}
				n.ftm.CancelFile(fileID)
			}
		case MsgImage:
			senderName, fileName, img, ok := DecodeImageFields(payload[2:])
			if ok && len(img) > 0 {
				name := peer.Name
				if name == "" {
					name = senderName
				}
				if fileName == "" {
					fileName = "image"
				}
				n.ev.Push(Event{Type: EvImageIn, PeerID: peer.Key, PeerName: name, PeerIP: peer.IP,
					FileName: fileName, Img: img, ImgMime: ImageMime(fileName)})
			}
		default:
			// PING/PONG 等：忽略
		}
	}
}

const maxHeaderLen = 1024 * 1024 // 流头上限 1MB（与 C++ 一致）

func (n *Node) handleFileStream(conn net.Conn, peerIP string, peerPort uint16) {
	defer conn.Close()
	// 读流头：[u32 headerLen][header...]（与 C++ 一致：完整缓冲区含长度前缀传入解码）
	var lbuf [4]byte
	if _, err := io.ReadFull(conn, lbuf[:]); err != nil {
		return
	}
	hl := binary.BigEndian.Uint32(lbuf[:])
	if hl == 0 || hl > maxHeaderLen {
		return
	}
	all := make([]byte, 4+int(hl))
	copy(all, lbuf[:])
	if _, err := io.ReadFull(conn, all[4:]); err != nil {
		return
	}
	h, ok := DecodeStreamHeader(all)
	if !ok {
		return
	}
	// 流式读取数据并按 offset 写入（不整段入内存）
	buf := make([]byte, n.cfg.ChunkSize)
	var remaining uint64 = h.Len
	var cur uint64 = h.Offset
	for remaining > 0 && n.running.Load() {
		want := remaining
		if want > uint64(len(buf)) {
			want = uint64(len(buf))
		}
		nr, err := conn.Read(buf[:want])
		if err != nil {
			break
		}
		if nr <= 0 {
			break
		}
		n.ftm.HandleStreamChunk(h.FileID, cur, buf[:nr])
		cur += uint64(nr)
		remaining -= uint64(nr)
	}
}

// ---------- 对外 API ----------

// isSelfPeer 该 peer 是否其实是本机自己。
// 按 MAC 识别（主判据）：对端声称的 MAC 属于本机全部网卡（含虚拟网卡）=> 自己。
// 不用 IP 匹配（IP 会变、名称可能重复）；对端无 MAC（旧版）时回退按本机 IP 识别。
//
// 同机多开（端口自动避让后的第二、第三个实例）也一并排除：它们与当前实例共享
// 同一个 UDP 发现端口（SO_REUSEPORT），广播彼此环回，对端看到的「另一个我」
// 没有任何意义，留着只会让朋友列表出现重复/自己。
// 注意：这依赖 MAC 判据，旧版节点（无 MAC）只能按 IP+服务端口识别，
// 同机多开的旧版实例仍会显示 —— 这是协议兼容的必要妥协。
func (n *Node) isSelfPeer(p Peer) bool {
	if p.MAC != "" {
		return n.isSelfMAC(p.MAC) // 本机网卡 MAC（含虚拟网卡）=> 是自己，不区分端口
	}
	// 兜底：对端无 MAC（旧版）时按本机 IP + 服务端口识别
	if p.Port != n.cfg.ServicePort {
		return false
	}
	if p.IP == n.self.PreferredIP {
		return true
	}
	for _, s := range n.self.IPs {
		if s == p.IP {
			return true
		}
	}
	return false
}

// isSelfMAC mac 是否属于本机（含所有网卡）
func (n *Node) isSelfMAC(mac string) bool {
	if mac == "" {
		return false
	}
	mac = strings.ToLower(strings.TrimSpace(mac))
	for _, m := range n.self.MACs {
		if strings.ToLower(m) == mac {
			return true
		}
	}
	return false
}

// Peers 朋友列表快照（排除本机自己）
func (n *Node) Peers() []Peer {
	all := n.reg.Snapshot()
	out := make([]Peer, 0, len(all))
	for _, p := range all {
		if n.isSelfPeer(p) {
			continue
		}
		out = append(out, p)
	}
	return out
}
func (n *Node) Self() LocalInfo    { return n.self }
func (n *Node) Config() Config     { return n.cfg }
func (n *Node) Events() *EventQueue { return n.ev }

// SendText 发送文本聊天
func (n *Node) SendText(peer Peer, text string) bool {
	fw := NewWriter()
	fw.Str(n.cfg.DisplayName)
	fw.U32(uint32(len(text)))
	fw.Raw(text)
	return n.ftm.sendControl(peer, buildControlPayload(MsgText, fw.Bytes()))
}

// SendImage 发送图片消息（单帧，≤10MB；走消息通道而非文件管线）
func (n *Node) SendImage(peer Peer, name string, img []byte) bool {
	return n.ftm.sendControl(peer, buildControlPayload(MsgImage, EncodeImageFields(n.cfg.DisplayName, name, img)))
}

// SendFile 发送文件（非阻塞）。返回 fileId（0=失败）
func (n *Node) SendFile(peer Peer, filePath string) uint32 {
	return n.ftm.StartSend(peer, filePath)
}

// CancelSendFile 取消本机发起的文件发送（通知对端停止接收）
func (n *Node) CancelSendFile(fileID uint32) { n.ftm.CancelSend(fileID) }

// CancelRecvFile 取消本机接收的文件（通知对端停止发送）
func (n *Node) CancelRecvFile(fileID uint32) { n.ftm.CancelRecv(fileID) }

// AcceptFile 确认接收文件 offer；destDir 为接收端选择的保存目录（空 => 默认）。
// 返回 (offer详情, 是否成功)：offer 已被对端取消或已处理时返回 false，
// HTTP 层据此回错，避免前端创建假的 0% 传输条目。
func (n *Node) AcceptFile(fileID uint32, destDir string) (PendingOffer, bool) {
	n.pendMu.Lock()
	po, had := n.pending[fileID]
	if had {
		delete(n.pending, fileID)
	}
	n.pendMu.Unlock()
	if !had {
		return PendingOffer{}, false
	}
	n.ftm.AcceptOffer(po.Peer, fileID, po.FileName, po.Size, po.Streams, destDir)
	return po, true
}

// RejectFile 拒绝文件 offer
func (n *Node) RejectFile(fileID uint32, reason string) {
	n.pendMu.Lock()
	po, had := n.pending[fileID]
	if had {
		delete(n.pending, fileID)
	}
	n.pendMu.Unlock()
	if had {
		w := NewWriter()
		w.U32(fileID)
		w.U8(1)
		n.ftm.sendControl(po.Peer, buildControlPayload(MsgFileAck, w.Bytes()))
		if reason == "" {
			reason = "已拒绝"
		}
		n.ev.Push(Event{Type: EvTransferFail, FileID: fileID, FileName: po.FileName,
			PeerID: po.Peer.Key, PeerName: po.Peer.Name, Reason: reason})
	}
}

// HasPendingOffer 是否有待确认的 offer
func (n *Node) HasPendingOffer(fileID uint32) bool {
	n.pendMu.Lock()
	defer n.pendMu.Unlock()
	_, ok := n.pending[fileID]
	return ok
}

// GetPendingOffer 取待确认 offer 详情（不删除）
func (n *Node) GetPendingOffer(fileID uint32) (PendingOffer, bool) {
	n.pendMu.Lock()
	defer n.pendMu.Unlock()
	po, ok := n.pending[fileID]
	return po, ok
}

// Refresh 主动探测（发 WHO）
func (n *Node) Refresh() {
	if n.disc != nil {
		n.disc.probe()
	}
}