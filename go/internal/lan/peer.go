package lan

// Peer.go — 节点（peer）数据模型 + 线程安全注册表（对应 C++ 版 Peer.h）

import (
	"sync"
	"time"
)

type Peer struct {
	Key      string // "ip:port" 唯一键
	Name     string // 显示名（计算机名）
	Host     string // 主机名
	IP       string // IPv4
	Port     uint16 // TCP 服务端口
	OS       uint8  // 0=win 1=mac 2=linux
	LastSeen int64  // 毫秒时间戳
	Online   bool
	MAC      string // 网卡 MAC（小写冒号分隔，可空）——识别同一台机器（IP 会变、名称可能重复）
}

func nowMs() int64 { return time.Now().UnixMilli() }

// PeerRegistry 线程安全 peer 注册表
type PeerRegistry struct {
	mu    sync.Mutex
	peers map[string]Peer
}

func NewPeerRegistry() *PeerRegistry {
	return &PeerRegistry{peers: map[string]Peer{}}
}

// Upsert 新增或更新；返回 true 表示首次加入（新节点）
func (r *PeerRegistry) Upsert(p Peer) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	// MAC 合并：同一台机器换 IP（DHCP）或换服务端口（同机多开、端口自动避让）后
	// key 变化，但 MAC 不变——用 MAC 识别同一台机器，避免朋友列表出现重复条目
	// （旧条目静默移除，前端下次快照刷新即消失）。MAC 为空（旧版节点）不参与合并。
	// 只保留最新一条：同机多实例彼此环回广播，若都不合并会留下多条「自己」。
	if p.MAC != "" {
		for k, old := range r.peers {
			if k != p.Key && old.MAC == p.MAC {
				delete(r.peers, k)
			}
		}
	}
	_, isNew := r.peers[p.Key]
	p.LastSeen = nowMs()
	p.Online = true
	r.peers[p.Key] = p
	return isNew
}

func (r *PeerRegistry) Remove(key string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	_, ok := r.peers[key]
	delete(r.peers, key)
	return ok
}

func (r *PeerRegistry) MarkOffline(key string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if p, ok := r.peers[key]; ok {
		p.Online = false
		p.LastSeen = nowMs()
		r.peers[key] = p
	}
}

func (r *PeerRegistry) Snapshot() []Peer {
	r.mu.Lock()
	defer r.mu.Unlock()
	v := make([]Peer, 0, len(r.peers))
	for _, p := range r.peers {
		v = append(v, p)
	}
	return v
}

func (r *PeerRegistry) Get(key string) (Peer, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	p, ok := r.peers[key]
	return p, ok
}

func (r *PeerRegistry) Count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.peers)
}

// ReapOffline 超时清理：lastSeen 超时的节点标离线，返回被标记的 key
func (r *PeerRegistry) ReapOffline(timeoutMs int64) []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := nowMs()
	var dead []string
	for k, p := range r.peers {
		if p.Online && now-p.LastSeen > timeoutMs {
			p.Online = false
			r.peers[k] = p
			dead = append(dead, k)
		}
	}
	return dead
}