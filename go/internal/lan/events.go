package lan

// Events.go — 线程安全事件队列（对应 C++ 版 EventQueue.h）
// 核心线程（发现/传输/连接处理）-> 服务层（SSE 广播）的安全桥。

import "sync"

// EvType 事件类型（与 C++ EvType 顺序一致）
type EvType int

const (
	EvPeerJoin EvType = iota // 新朋友加入
	EvPeerLeave              // 朋友离线/离开
	EvTextIn                 // 收到文本聊天
	EvFileOfferIn            // 收到文件发送请求（待用户确认）
	EvFileAckIn              // 收到文件就绪/拒绝回执（发送端用）
	EvFileDoneIn             // 接收端确认收完（发送端用）
	EvFileProgress           // 文件传输进度（含速度）
	EvTransferDone           // 一次完整传输结束（成功）
	EvTransferFail           // 传输失败
	EvLog                    // 普通日志
	EvImageIn                // 收到图片消息（Go 版扩展，仅内部使用：Img 走 SQLite 存储，不进 SSE 事件 JSON）
	EvTransferCancel         // 传输被取消（Go 版扩展：发送端取消 / 对端取消，前端显示「已取消」）
	EvFileOfferCancel        // 文件请求被对端取消（Go 版扩展：本端尚未确认时收到取消，前端自动关闭确认对话框）
)

// Event 事件负载（字段与 C++ Event 一致，另加 PeerKey 便于历史持久化）
type Event struct {
	Type       EvType
	PeerID     string // peerKey（ip:port）
	PeerName   string
	PeerIP     string
	Text       string // 聊天文本 / 日志内容
	FileName   string
	FileID     uint32
	FileSize   uint64
	Transferred uint64
	Total      uint64
	SpeedBps   float64
	Status     uint8 // ack: 0=ready 1=reject
	Reason     string
	Img        []byte // 图片数据（仅 EvImageIn；不进 SSE JSON，存 SQLite BLOB）
	ImgMime    string // 图片 MIME（仅 EvImageIn）
}

// EventQueue 线程安全队列
type EventQueue struct {
	mu sync.Mutex
	q  []Event
}

func NewEventQueue() *EventQueue { return &EventQueue{} }

// Push 入队
func (q *EventQueue) Push(e Event) {
	q.mu.Lock()
	q.q = append(q.q, e)
	q.mu.Unlock()
}

// Poll 取出全部事件追加到 dst，返回条数
func (q *EventQueue) Poll(dst *[]Event) int {
	q.mu.Lock()
	n := len(q.q)
	if n == 0 {
		q.mu.Unlock()
		return 0
	}
	*dst = append(*dst, q.q...)
	q.q = q.q[:0]
	q.mu.Unlock()
	return n
}