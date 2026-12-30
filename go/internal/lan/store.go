package lan

// Store.go — 聊天记录本地持久化（JSONL 追加写）
// 每条记录一行 JSON；按 peerKey 查询历史。文件很小（局域网聊天），全量扫描可接受。

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// ChatRecord 一条聊天记录
type ChatRecord struct {
	Ts       int64  `json:"ts"`        // 毫秒时间戳
	PeerKey  string `json:"peerKey"`   // 对方 key（ip:port）
	Peer     string `json:"peer"`      // 对方显示名
	Dir      string `json:"dir"`       // in=收到 / out=发出
	Kind     string `json:"kind"`      // text / file
	Text     string `json:"text,omitempty"`
	Name     string `json:"name,omitempty"`  // 文件名
	Size     uint64 `json:"size,omitempty"`  // 文件大小
	Status   string `json:"status,omitempty"` // done / fail（文件传输）
	Reason   string `json:"reason,omitempty"` // 失败原因
	SelfName string `json:"self,omitempty"`   // 本机显示名（发出时）
}

// Store 聊天记录存储
type Store struct {
	mu   sync.Mutex
	path string
	f    *os.File
}

// NewStore 在 dir 下创建/打开 chat.jsonl（追加模式）
func NewStore(dir string) (*Store, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	path := filepath.Join(dir, "chat.jsonl")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return nil, err
	}
	return &Store{path: path, f: f}, nil
}

// Path 返回存储文件路径（供日志展示）
func (s *Store) Path() string { return s.path }

// Append 追加一条记录
func (s *Store) Append(rec ChatRecord) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if rec.Ts == 0 {
		rec.Ts = time.Now().UnixMilli()
	}
	b, err := json.Marshal(rec)
	if err != nil {
		return
	}
	b = append(b, '\n')
	_, _ = s.f.Write(b)
}

// History 读取某 peer 的历史记录（最多 limit 条，按时间正序）
func (s *Store) History(peerKey string, limit int) ([]ChatRecord, error) {
	s.mu.Lock()
	f, err := os.Open(s.path)
	s.mu.Unlock()
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	defer f.Close()

	var out []ChatRecord
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024) // 单行最大 4MB
	for sc.Scan() {
		line := sc.Bytes()
		if len(line) == 0 {
			continue
		}
		var rec ChatRecord
		if err := json.Unmarshal(line, &rec); err != nil {
			continue // 跳过损坏行
		}
		if peerKey != "" && rec.PeerKey != peerKey {
			continue
		}
		out = append(out, rec)
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	if limit > 0 && len(out) > limit {
		out = out[len(out)-limit:]
	}
	return out, nil
}

// Close 关闭文件
func (s *Store) Close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.f != nil {
		s.f.Close()
		s.f = nil
	}
}