package lan

// store.go — 聊天记录本地持久化（SQLite）
// 驱动：modernc.org/sqlite（纯 Go 实现，无需 CGO / C 编译器，跨平台）。
// 每条记录一行；图片消息以 BLOB 存储，前端通过 /api/image/<id> 回显。

import (
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"
)

// ChatRecord 一条聊天记录
type ChatRecord struct {
	ID       int64  `json:"id"`             // 记录 ID（图片消息凭此回显）
	Ts       int64  `json:"ts"`             // 毫秒时间戳
	PeerKey  string `json:"peerKey"`        // 对方 key（ip:port）
	Peer     string `json:"peer"`           // 对方显示名
	Dir      string `json:"dir"`            // in=收到 / out=发出
	Kind     string `json:"kind"`           // text / file / image
	Text     string `json:"text,omitempty"`
	Name     string `json:"name,omitempty"`   // 文件名
	Size     uint64 `json:"size,omitempty"`   // 文件大小
	Status   string `json:"status,omitempty"` // done / fail（文件传输）
	Reason   string `json:"reason,omitempty"` // 失败原因
	SelfName string `json:"self,omitempty"`   // 本机显示名（发出时）
	Img      []byte `json:"-"`               // 图片数据（kind=image；不进历史 JSON）
	ImgMime  string `json:"-"`               // 图片 MIME
}

// Store 聊天记录存储（SQLite）
type Store struct {
	mu   sync.Mutex
	db   *sql.DB
	path string
}

// NewStore 在 dir 下创建/打开 chat.db
func NewStore(dir string) (*Store, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	path := filepath.Join(dir, "chat.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	// SQLite 单写者：连接数限 1，配合互斥锁串行化；WAL 提升读性能
	db.SetMaxOpenConns(1)
	if _, err := db.Exec("PRAGMA journal_mode=WAL;"); err != nil {
		db.Close()
		return nil, err
	}
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS chat (
		id        INTEGER PRIMARY KEY AUTOINCREMENT,
		ts        INTEGER NOT NULL,
		peer_key  TEXT NOT NULL,
		peer      TEXT,
		dir       TEXT NOT NULL,
		kind      TEXT NOT NULL,
		text      TEXT,
		name      TEXT,
		size      INTEGER,
		status    TEXT,
		reason    TEXT,
		self_name TEXT,
		img       BLOB,
		img_mime  TEXT
	)`); err != nil {
		db.Close()
		return nil, err
	}
	if _, err := db.Exec("CREATE INDEX IF NOT EXISTS idx_chat_peer ON chat(peer_key)"); err != nil {
		db.Close()
		return nil, err
	}
	return &Store{db: db, path: path}, nil
}

// Path 返回存储文件路径（供日志展示）
func (s *Store) Path() string { return s.path }

// Append 追加一条记录，返回记录 ID（0=失败）
func (s *Store) Append(rec ChatRecord) int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	if rec.Ts == 0 {
		rec.Ts = time.Now().UnixMilli()
	}
	res, err := s.db.Exec(`INSERT INTO chat
		(ts, peer_key, peer, dir, kind, text, name, size, status, reason, self_name, img, img_mime)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		rec.Ts, rec.PeerKey, rec.Peer, rec.Dir, rec.Kind, rec.Text, rec.Name,
		int64(rec.Size), rec.Status, rec.Reason, rec.SelfName, rec.Img, rec.ImgMime)
	if err != nil {
		return 0
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0
	}
	return id
}

// scanChatRows 把查询结果行读入记录切片（跳过损坏行）；不含图片 BLOB
func scanChatRows(rows *sql.Rows) ([]ChatRecord, error) {
	var out []ChatRecord
	for rows.Next() {
		var rec ChatRecord
		var size int64
		if err := rows.Scan(&rec.ID, &rec.Ts, &rec.PeerKey, &rec.Peer, &rec.Dir, &rec.Kind,
			&rec.Text, &rec.Name, &size, &rec.Status, &rec.Reason, &rec.SelfName); err != nil {
			continue // 跳过损坏行
		}
		rec.Size = uint64(size)
		out = append(out, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// History 读取某 peer 的历史记录（最多 limit 条，按时间正序）；不含图片 BLOB
func (s *Store) History(peerKey string, limit int) ([]ChatRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	q := "SELECT id, ts, peer_key, peer, dir, kind, text, name, size, status, reason, self_name FROM chat"
	args := []any{}
	if peerKey != "" {
		q += " WHERE peer_key = ?"
		args = append(args, peerKey)
	}
	q += " ORDER BY id ASC"
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out, err := scanChatRows(rows)
	if err != nil {
		return nil, err
	}
	if limit > 0 && len(out) > limit {
		out = out[len(out)-limit:]
	}
	return out, nil
}

// HistoryBefore 读取比 beforeID 更早的历史记录（最多 limit 条，按时间正序）；不含图片 BLOB。
// 用于聊天历史分页加载：前端首屏取最新一页，往上翻时用最早记录的 id 作为 beforeID 拉取更早记录。
func (s *Store) HistoryBefore(peerKey string, beforeID int64, limit int) ([]ChatRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	q := "SELECT id, ts, peer_key, peer, dir, kind, text, name, size, status, reason, self_name FROM chat"
	conds := []string{}
	args := []any{}
	if peerKey != "" {
		conds = append(conds, "peer_key = ?")
		args = append(args, peerKey)
	}
	if beforeID > 0 {
		conds = append(conds, "id < ?")
		args = append(args, beforeID)
	}
	if len(conds) > 0 {
		q += " WHERE " + strings.Join(conds, " AND ")
	}
	// 取「最近 limit 条更早记录」：按 id 倒序 + LIMIT，再反转成时间正序
	q += " ORDER BY id DESC"
	if limit > 0 {
		q += " LIMIT ?"
		args = append(args, limit)
	}
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out, err := scanChatRows(rows)
	if err != nil {
		return nil, err
	}
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out, nil
}

// Image 按记录 ID 读取图片数据（供 /api/image/<id>）
func (s *Store) Image(id int64) ([]byte, string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var img []byte
	var mime string
	if err := s.db.QueryRow("SELECT img, img_mime FROM chat WHERE id = ?", id).Scan(&img, &mime); err != nil {
		return nil, "", err
	}
	return img, mime, nil
}

// Close 关闭数据库
func (s *Store) Close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db != nil {
		s.db.Close()
		s.db = nil
	}
}
