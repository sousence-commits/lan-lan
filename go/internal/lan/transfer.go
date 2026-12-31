package lan

// Transfer.go — 并行多流文件传输（对应 C++ 版 FileTransfer.cpp）
//
// 发送端：把文件按字节范围切成 N 段，每段一条 TCP 连接（CH_FILE 通道），
//         各段在独立 goroutine 里以大块（默认 1MB）发送 => 多流并行逼近网卡极限。
// 接收端：收到 FILE_OFFER 后预分配目标文件，每条流按 offset 用 WriteAt
//         原子写入对应区间，累计字节达到 totalSize 即完成并回 FILE_DONE。
//
// 与 C++ 版字节级兼容（新旧版本可互通）。

import (
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
)

// ---------- 平台辅助 ----------

// defaultReceiveDir 默认接收目录（与 C++ 版一致）
func defaultReceiveDir() string {
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return filepath.Join(home, "Downloads")
	}
	return os.TempDir()
}

// DefaultReceiveDir 导出给 HTTP 层（/api/dests）使用
func DefaultReceiveDir() string { return defaultReceiveDir() }

// ---------- TCP 连接 ----------

func tcpConnect(ip string, port uint16, recvBuf, sendBuf int) (*net.Conn, error) {
	d := net.Dialer{Timeout: 15 * time.Second}
	c, err := d.Dial("tcp", net.JoinHostPort(ip, strconv.Itoa(int(port))))
	if err != nil {
		return nil, err
	}
	if tc, ok := c.(*net.TCPConn); ok {
		tc.SetNoDelay(true)
		if recvBuf > 0 {
			_ = tc.SetReadBuffer(recvBuf)
		}
		if sendBuf > 0 {
			_ = tc.SetWriteBuffer(sendBuf)
		}
	}
	return &c, nil
}

// ---------- 会话 ----------

// SendSession 发送会话
type SendSession struct {
	FileID   uint32
	FileName string
	FileSize uint64
	Streams  int
	Peer     Peer

	sentBytes atomic.Int64
	cancelled atomic.Bool
	// ackState: 0=等待 1=ready 2=reject 3=cancelled
	ackState atomic.Int32
	finished atomic.Bool
	errCount atomic.Int32

	errMu sync.Mutex
	errMsg string
}

func (s *SendSession) setError(msg string) {
	s.errMu.Lock()
	if s.errMsg == "" {
		s.errMsg = msg
	}
	s.errMu.Unlock()
	s.errCount.Add(1)
}

func (s *SendSession) errorMsg() string {
	s.errMu.Lock()
	defer s.errMu.Unlock()
	return s.errMsg
}

// RecvSession 接收会话
type RecvSession struct {
	FileID          uint32
	FileName        string
	TotalSize       uint64
	ExpectedStreams int
	Peer            Peer
	ReceivePath     string

	f        *os.File
	closeMu  sync.Mutex
	closed   bool
	ioMu     sync.Mutex // 保护并发 WriteAt
	received atomic.Int64
	complete atomic.Bool
	// 接收端速度采样：HandleStreamChunk 被多个流并发、高频（每分块一次）调用，
	// 速度按 100ms 窗口节流采样，窗口内复用上次估计值（见 sampleSpeed）
	speedMu    sync.Mutex
	speedBytes int64
	speedTime  time.Time
	lastSpeed  float64
}

func (rs *RecvSession) close() {
	rs.closeMu.Lock()
	defer rs.closeMu.Unlock()
	if !rs.closed {
		rs.closed = true
		rs.f.Close()
	}
}

// isClosed 会话是否已关闭（取消/完成）
func (rs *RecvSession) isClosed() bool {
	rs.closeMu.Lock()
	defer rs.closeMu.Unlock()
	return rs.closed
}

// closeAndRemove 关闭句柄并删除预分配文件（取消场景：半截文件无用；
// Windows 下必须先关句柄才能删除，故先 close 再 Remove）
func (rs *RecvSession) closeAndRemove() {
	rs.close()
	if rs.ReceivePath != "" {
		_ = os.Remove(rs.ReceivePath)
	}
}

// sampleSpeed 计算接收速度（字节/秒）。HandleStreamChunk 被多个流并发、高频（每分块一次）调用，
// 故按 100ms 窗口节流采样：达到窗口才按字节增量更新速度，否则复用上次估计值。
// 首次调用只建立基准（返回 0，前端暂不显示速度），避免除以 0 或失真。
func (rs *RecvSession) sampleSpeed(recvNow int64) float64 {
	rs.speedMu.Lock()
	defer rs.speedMu.Unlock()
	now := time.Now()
	if rs.speedTime.IsZero() {
		rs.speedBytes = recvNow
		rs.speedTime = now
		return 0
	}
	dt := now.Sub(rs.speedTime).Seconds()
	if dt >= 0.1 { // 100ms 窗口：按增量更新速度
		rs.lastSpeed = float64(recvNow-rs.speedBytes) / dt
		rs.speedBytes = recvNow
		rs.speedTime = now
	}
	return rs.lastSpeed
}

// ---------- 管理器 ----------

type TransferManager struct {
	cfg Config
	ev  *EventQueue

	sessMu sync.Mutex
	sends  map[uint32]*SendSession
	recvs  map[uint32]*RecvSession

	nextFileID atomic.Uint32 // 从 1 开始（与 C++ nextFileId_{1} 一致）
}

func NewTransferManager(cfg Config, ev *EventQueue) *TransferManager {
	return &TransferManager{
		cfg: cfg, ev: ev,
		sends: map[uint32]*SendSession{},
		recvs: map[uint32]*RecvSession{},
	}
}

// ===================== 发送端 =====================

// StartSend 向 peer 发送文件（非阻塞，内部起协调 goroutine + N 条流）。返回 fileId（0=失败）
func (m *TransferManager) StartSend(peer Peer, filePath string) uint32 {
	fileID := m.nextFileID.Add(1)
	fi, err := os.Stat(filePath)
	if err != nil || fi.Size() <= 0 {
		m.ev.Push(Event{Type: EvTransferFail, FileID: fileID, FileName: filepath.Base(filePath), Reason: "无法打开源文件"})
		return 0
	}
	name := filepath.Base(filePath)
	s := &SendSession{
		FileID: fileID, FileName: name, FileSize: uint64(fi.Size()),
		Streams: max(1, m.cfg.ParallelStreams), Peer: peer,
	}
	m.sessMu.Lock()
	m.sends[fileID] = s
	m.sessMu.Unlock()
	go m.sendCoordinator(s, filePath)
	return fileID
}

func (m *TransferManager) sendCoordinator(s *SendSession, filePath string) {
	// 1) 发 FILE_OFFER
	fw := NewWriter()
	fw.U32(s.FileID)
	fw.U64(s.FileSize)
	fw.Str(s.FileName)
	fw.U8(uint8(s.Streams))
	fw.U16(m.cfg.ServicePort) // 发送端服务端口：接收端据此回 ACK
	payload := buildControlPayload(MsgFileOffer, fw.Bytes())
	if !m.sendControl(s.Peer, payload) {
		m.ev.Push(Event{Type: EvTransferFail, FileID: s.FileID, FileName: s.FileName,
			PeerID: s.Peer.Key, PeerName: s.Peer.Name, Reason: "无法连接对端"})
		m.sessMu.Lock()
		delete(m.sends, s.FileID)
		m.sessMu.Unlock()
		return
	}
	// 2) 等 ACK（最多 60 秒，每 50ms 轮询）
	deadline := time.Now().Add(60 * time.Second)
	for time.Now().Before(deadline) {
		st := s.ackState.Load()
		if st != 0 {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	st := s.ackState.Load()
	if st == 0 {
		m.ev.Push(Event{Type: EvTransferFail, FileID: s.FileID, FileName: s.FileName,
			PeerID: s.Peer.Key, PeerName: s.Peer.Name, Reason: "对端未应答(超时)"})
		m.sessMu.Lock()
		delete(m.sends, s.FileID)
		m.sessMu.Unlock()
		return
	}
	if st == 2 {
		m.ev.Push(Event{Type: EvTransferFail, FileID: s.FileID, FileName: s.FileName,
			PeerID: s.Peer.Key, PeerName: s.Peer.Name, Reason: "对端拒绝接收"})
		m.sessMu.Lock()
		delete(m.sends, s.FileID)
		m.sessMu.Unlock()
		return
	}
	if st == 3 || s.cancelled.Load() {
		m.ev.Push(Event{Type: EvTransferCancel, FileID: s.FileID, FileName: s.FileName,
			PeerID: s.Peer.Key, PeerName: s.Peer.Name, Reason: "已取消"})
		m.sessMu.Lock()
		delete(m.sends, s.FileID)
		m.sessMu.Unlock()
		return
	}
	// 3) 切分文件为 N 段，起 N 条流
	var wg sync.WaitGroup
	total := s.FileSize
	n := s.Streams
	per := total / uint64(n)
	rem := total % uint64(n)
	var offset uint64 = 0
	var active int32
	for i := 0; i < n; i++ {
		l := per
		if uint64(i) < rem {
			l++
		}
		if l == 0 {
			continue
		}
		active++
		wg.Add(1)
		go func(off, ln uint64) {
			defer wg.Done()
			m.sendOneStream(s, filePath, off, ln)
			atomic.AddInt32(&active, -1)
		}(offset, l)
		offset += l
	}
	// 4) 轮询进度，等所有流完成（上限 1 小时防挂死）
	var lastBytes int64
	lastEmit := time.Now()
	guard := 0
	for active > 0 && guard < 36000 {
		time.Sleep(100 * time.Millisecond)
		now := time.Now()
		if now.Sub(lastEmit) >= 100*time.Millisecond {
			dt := now.Sub(lastEmit).Seconds()
			var speed float64
			if dt > 0 {
				speed = float64(s.sentBytes.Load()-lastBytes) / dt
			}
			m.ev.Push(Event{Type: EvFileProgress, FileID: s.FileID, FileName: s.FileName,
				PeerID: s.Peer.Key, PeerName: s.Peer.Name,
				Transferred: uint64(s.sentBytes.Load()), Total: s.FileSize, SpeedBps: speed})
			lastEmit = now
			lastBytes = s.sentBytes.Load()
		}
		guard++
	}
	wg.Wait()
	// 5) 汇总结果
	s.finished.Store(true)
	if s.cancelled.Load() {
		m.ev.Push(Event{Type: EvTransferCancel, FileID: s.FileID, FileName: s.FileName,
			PeerID: s.Peer.Key, PeerName: s.Peer.Name, Reason: "已取消"})
	} else if s.errCount.Load() > 0 {
		reason := s.errorMsg()
		if reason == "" {
			reason = "传输失败"
		}
		m.ev.Push(Event{Type: EvTransferFail, FileID: s.FileID, FileName: s.FileName,
			PeerID: s.Peer.Key, PeerName: s.Peer.Name, Reason: reason})
	} else {
		m.ev.Push(Event{Type: EvTransferDone, FileID: s.FileID, FileName: s.FileName,
			PeerID: s.Peer.Key, PeerName: s.Peer.Name,
			Transferred: s.FileSize, Total: s.FileSize})
	}
	m.sessMu.Lock()
	delete(m.sends, s.FileID)
	m.sessMu.Unlock()
}

func (m *TransferManager) sendOneStream(s *SendSession, filePath string, offset, length uint64) {
	c, err := tcpConnect(s.Peer.IP, s.Peer.Port, m.cfg.SocketBuffer, m.cfg.SocketBuffer)
	if err != nil {
		s.setError("流连接失败")
		return
	}
	defer func() { (*c).Close() }()

	// 通道标识
	if _, err := (*c).Write([]byte{ChFile}); err != nil {
		s.setError("流通道写入失败")
		return
	}
	// 文件流头
	h := FileStreamHeader{FileID: s.FileID, Offset: offset, Len: length, TotalSize: s.FileSize, Name: s.FileName}
	hdr := EncodeStreamHeader(h)
	if _, err := (*c).Write(hdr); err != nil {
		s.setError("流头发送失败")
		return
	}
	// 数据（ReadAt 按偏移读，不动文件指针）
	f, err := os.Open(filePath)
	if err != nil {
		s.setError("源文件打开失败")
		return
	}
	defer f.Close()

	buf := make([]byte, m.cfg.ChunkSize)
	var remaining uint64 = length
	var cur uint64 = offset
	for remaining > 0 && !s.cancelled.Load() {
		want := remaining
		if want > uint64(len(buf)) {
			want = uint64(len(buf))
		}
		n, rerr := f.ReadAt(buf[:want], int64(cur))
		if rerr != nil && !errors.Is(rerr, io.EOF) {
			s.setError("源文件读取失败")
			return
		}
		if n <= 0 {
			break
		}
		if _, werr := (*c).Write(buf[:n]); werr != nil {
			s.setError("流发送中断")
			return
		}
		s.sentBytes.Add(int64(n))
		cur += uint64(n)
		remaining -= uint64(n)
	}
}

// NotifyAck 收到 FILE_ACK：status 0=ready 1=reject
func (m *TransferManager) NotifyAck(fileID uint32, status uint8) {
	m.sessMu.Lock()
	s, ok := m.sends[fileID]
	m.sessMu.Unlock()
	if !ok {
		return
	}
	if status == 0 {
		s.ackState.Store(1)
	} else {
		s.ackState.Store(2)
	}
}

// NotifyDone 收到 FILE_DONE（接收端收完）
func (m *TransferManager) NotifyDone(fileID uint32) {
	m.sessMu.Lock()
	s, ok := m.sends[fileID]
	m.sessMu.Unlock()
	if !ok {
		return
	}
	m.ev.Push(Event{Type: EvFileDoneIn, FileID: fileID, FileName: s.FileName,
		PeerID: s.Peer.Key, PeerName: s.Peer.Name,
		Transferred: s.FileSize, Total: s.FileSize})
}

// CancelSend 取消发送：置取消标记唤醒协调 goroutine，并通知对端停止接收（清理预分配文件）
func (m *TransferManager) CancelSend(fileID uint32) {
	m.sessMu.Lock()
	s, ok := m.sends[fileID]
	m.sessMu.Unlock()
	if !ok {
		return
	}
	s.cancelled.Store(true)
	s.ackState.CompareAndSwap(0, 3) // 唤醒等待中的协调 goroutine
	// 通知对端：停止接收并清理（对端据此关闭接收文件、显示「已取消」）
	payload := buildControlPayload(MsgFileCancel, func() []byte {
		w := NewWriter()
		w.U32(fileID)
		return w.Bytes()
	}())
	m.sendControl(s.Peer, payload)
}

// CancelFile 处理收到的 MsgFileCancel（对端取消）：
//   发送端 => 停止发送（不回发，避免乒乓）
//   接收端 => 清理本地会话并通知前端（不回发）
func (m *TransferManager) CancelFile(fileID uint32) {
	m.sessMu.Lock()
	s, isSend := m.sends[fileID]
	rs, isRecv := m.recvs[fileID]
	m.sessMu.Unlock()
	if isSend {
		s.cancelled.Store(true)
		s.ackState.CompareAndSwap(0, 3)
		return
	}
	if isRecv {
		rs.closeAndRemove() // 删除预分配的半截文件
		m.sessMu.Lock()
		delete(m.recvs, fileID)
		m.sessMu.Unlock()
		m.ev.Push(Event{Type: EvTransferCancel, FileID: fileID, FileName: rs.FileName,
			PeerID: rs.Peer.Key, PeerName: rs.Peer.Name, Reason: "对端已取消"})
	}
}

// ===================== 接收端 =====================

// AcceptOffer 处理 FILE_OFFER：预分配文件、建会话、回 ACK ready。
// destDir 为空时用 cfg.ReceiveDir，再为空时用系统下载目录。
func (m *TransferManager) AcceptOffer(peer Peer, fileID uint32, fileName string, size uint64, streams int, destDir string) uint32 {
	dir := destDir
	if dir == "" {
		dir = m.cfg.ReceiveDir
	}
	if dir == "" {
		dir = defaultReceiveDir()
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		m.ev.Push(Event{Type: EvTransferFail, FileID: fileID, FileName: fileName,
			PeerID: peer.Key, PeerName: peer.Name, Reason: "无法创建保存目录"})
		return 0
	}
	path := filepath.Join(dir, fileName)
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR|os.O_TRUNC, 0o644)
	if err != nil {
		m.ev.Push(Event{Type: EvTransferFail, FileID: fileID, FileName: fileName,
			PeerID: peer.Key, PeerName: peer.Name, Reason: "无法创建接收文件"})
		return 0
	}
	if err := f.Truncate(int64(size)); err != nil {
		f.Close()
		m.ev.Push(Event{Type: EvTransferFail, FileID: fileID, FileName: fileName,
			PeerID: peer.Key, PeerName: peer.Name, Reason: "预分配失败"})
		return 0
	}
	rs := &RecvSession{
		FileID: fileID, FileName: fileName, TotalSize: size,
		ExpectedStreams: streams, Peer: peer, ReceivePath: path, f: f,
	}
	m.sessMu.Lock()
	m.recvs[fileID] = rs
	m.sessMu.Unlock()
	// 自动回 ACK ready
	payload := buildControlPayload(MsgFileAck, func() []byte {
		w := NewWriter()
		w.U32(fileID)
		w.U8(0)
		return w.Bytes()
	}())
	m.sendControl(peer, payload)
	return fileID
}

// HandleStreamChunk 处理文件流的一个分块（按 offset 写入）
func (m *TransferManager) HandleStreamChunk(fileID uint32, offset uint64, data []byte) {
	m.sessMu.Lock()
	rs, ok := m.recvs[fileID]
	m.sessMu.Unlock()
	if !ok {
		return // 会话不存在（未接受或已结束），丢弃该分块
	}
	rs.ioMu.Lock()
	if rs.isClosed() { // 已取消/已结束：丢弃在途分块，不报错
		rs.ioMu.Unlock()
		return
	}
	_, werr := rs.f.WriteAt(data, int64(offset))
	rs.ioMu.Unlock()
	if werr != nil {
		if rs.isClosed() { // 关闭与写入竞态（对端取消）：按取消处理，不误报失败
			return
		}
		m.ev.Push(Event{Type: EvTransferFail, FileID: fileID, FileName: rs.FileName,
			PeerID: rs.Peer.Key, PeerName: rs.Peer.Name, Reason: "写入失败"})
		return
	}
	recvNow := rs.received.Add(int64(len(data)))
	m.ev.Push(Event{Type: EvFileProgress, FileID: fileID, FileName: rs.FileName,
		PeerID: rs.Peer.Key, PeerName: rs.Peer.Name,
		Transferred: uint64(recvNow), Total: rs.TotalSize, SpeedBps: rs.sampleSpeed(recvNow)})
	// 完成判定（CAS 保证只有一个流进入完成块：避免重复发 DONE / 双重关句柄）
	if uint64(recvNow) >= rs.TotalSize && rs.complete.CompareAndSwap(false, true) {
		rs.close()
		payload := buildControlPayload(MsgFileDone, func() []byte {
			w := NewWriter()
			w.U32(fileID)
			return w.Bytes()
		}())
		m.sendControl(rs.Peer, payload)
		m.ev.Push(Event{Type: EvTransferDone, FileID: fileID, FileName: rs.FileName,
			PeerID: rs.Peer.Key, PeerName: rs.Peer.Name,
			Transferred: rs.TotalSize, Total: rs.TotalSize})
		m.sessMu.Lock()
		delete(m.recvs, fileID)
		m.sessMu.Unlock()
	}
}

// CancelRecv 取消接收（关闭句柄并删除预分配文件 + 通知对端停止发送 + 记录「已取消」供前端/历史）
func (m *TransferManager) CancelRecv(fileID uint32) {
	m.sessMu.Lock()
	rs, ok := m.recvs[fileID]
	m.sessMu.Unlock()
	if !ok {
		return
	}
	rs.closeAndRemove()
	payload := buildControlPayload(MsgFileCancel, func() []byte {
		w := NewWriter()
		w.U32(fileID)
		return w.Bytes()
	}())
	m.sendControl(rs.Peer, payload)
	m.sessMu.Lock()
	delete(m.recvs, fileID)
	m.sessMu.Unlock()
	m.ev.Push(Event{Type: EvTransferCancel, FileID: fileID, FileName: rs.FileName,
		PeerID: rs.Peer.Key, PeerName: rs.Peer.Name, Reason: "已取消"})
}

// Shutdown 取消所有未完成发送、关闭所有接收句柄（节点停止时调用）
func (m *TransferManager) Shutdown() {
	m.sessMu.Lock()
	var toCancel []*SendSession
	for _, s := range m.sends {
		if !s.finished.Load() {
			toCancel = append(toCancel, s)
		}
	}
	m.sessMu.Unlock()
	for _, s := range toCancel {
		s.cancelled.Store(true)
		s.ackState.CompareAndSwap(0, 3) // 唤醒等待中的协调 goroutine
	}
	m.sessMu.Lock()
	for _, rs := range m.recvs {
		rs.close()
	}
	m.recvs = map[uint32]*RecvSession{}
	m.sessMu.Unlock()
}

// ===================== 控制消息 =====================

// buildControlPayload 组装 [u16 type][fields...]
func buildControlPayload(msgType uint16, fields []byte) []byte {
	w := NewWriter()
	w.U16(msgType)
	w.Raw(string(fields))
	return w.Bytes()
}

// sendControl 发控制消息到 peer 的服务端口（一次性连接：CH_MSG + 一帧 + 关闭）
func (m *TransferManager) sendControl(peer Peer, payload []byte) bool {
	c, err := tcpConnect(peer.IP, peer.Port, 64*1024, 64*1024)
	if err != nil {
		return false
	}
	defer func() { (*c).Close() }()
	if _, err := (*c).Write([]byte{ChMsg}); err != nil {
		return false
	}
	frame := make([]byte, 4+len(payload))
	frame[0] = byte(len(payload) >> 24)
	frame[1] = byte(len(payload) >> 16)
	frame[2] = byte(len(payload) >> 8)
	frame[3] = byte(len(payload))
	copy(frame[4:], payload)
	if _, err := (*c).Write(frame); err != nil {
		return false
	}
	return true
}