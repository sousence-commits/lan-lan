// Command lanserve — 局域网通信「网页版」服务端（Go 版）
//
// 架构：把界面与传输引擎彻底拆开。
//   - 传输引擎 = internal/lan（UDP 发现 + TCP 消息 + 并行多流文件传输，纯标准库）
//   - 界面     = 浏览器打开的网页（QQ 风格），由本服务托管
//   - 本服务   = 启动 Node + 内置 HTTP 服务（静态页 + REST API + SSE 实时推送）
//
// 端点：
//   GET  /                      网页入口（web/index.html）
//   GET  /api/state             当前快照 JSON（本机信息 + 朋友列表）
//   GET  /api/events            SSE 实时事件流
//   POST /api/send-text         ?peerKey=&text=      发送文本
//   POST /api/send-file         ?peerKey=&name=      body=原始文件字节（暂存->发送）
//   POST /api/pick-file         ?peerKey=            弹本机原生选件框（仅限本机回环），返回 dialogId
//   GET  /api/pick-file-result  ?dialogId=           轮询原生选件框结果（仅限本机回环）
//   POST /api/send-file-path    ?peerKey=&path=      按路径直发（本机服务直接读盘，不上传/不暂存，仅限本机回环）
//   POST /api/send-image        ?peerKey=&name=      body=图片字节（≤10MB，消息通道单帧）
//   GET  /api/image/<id>        图片数据（SQLite BLOB，聊天回显）
//   POST /api/accept-file       ?fileId=&dest=       确认接收（dest=保存目录，可选）
//   POST /api/reject-file       ?fileId=&reason=     拒绝接收
//   POST /api/cancel-file       ?fileId=             取消进行中的文件传输（发送端/接收端均可）
//   GET  /api/history           ?peerKey=&limit=&before=  本地聊天记录（before=记录id 向上分页取更早）
//   GET  /api/dests             可选的保存目录列表
//
// 与 C++ 版协议字节级兼容，新旧版本可互通。

package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"lanchat/internal/lan"
)

// ===================== SSE Hub =====================

type sseHub struct {
	mu      sync.Mutex
	clients map[chan string]struct{}
}

func newSSEHub() *sseHub {
	return &sseHub{clients: map[chan string]struct{}{}}
}

func (h *sseHub) Add() chan string {
	ch := make(chan string, 256)
	h.mu.Lock()
	h.clients[ch] = struct{}{}
	h.mu.Unlock()
	return ch
}

func (h *sseHub) Remove(ch chan string) {
	h.mu.Lock()
	delete(h.clients, ch)
	h.mu.Unlock()
	close(ch)
}

// Broadcast 非阻塞推送（慢客户端丢弃，不阻塞广播循环）
func (h *sseHub) Broadcast(msg string) {
	h.mu.Lock()
	for ch := range h.clients {
		select {
		case ch <- msg:
		default:
		}
	}
	h.mu.Unlock()
}

// ===================== 应用状态 =====================

type fileMeta struct {
	dir      string // out=本机发出 / in=本机接收
	peerKey  string
	peerName string
	name     string
	size     uint64
}

type App struct {
	node  *lan.Node
	store *lan.Store // 可为 nil（历史不可用时）

	webRoot    string
	stagingDir string
	dataDir    string
	httpPort   int

	hub *sseHub

	// 上传暂存：fileId -> 暂存路径（传输完成后清理）
	upMu sync.Mutex
	uploads map[uint32]string

	// 传输元数据（用于聊天记录方向判断）：fileId -> meta
	metaMu sync.Mutex
	meta   map[uint32]fileMeta

	// 原生文件选择（按路径直发）：dialogId -> 选择状态（前端弹原生框，轮询结果）
	pickMu  sync.Mutex
	picks   map[string]*pickState
	pickSeq uint64

	running bool
}

// pickState 一次原生文件选择框的状态（done 后由前端取走结果并删除）
type pickState struct {
	done    bool
	path    string
	errMsg  string
	created time.Time
}

var app App

// ===================== 事件 -> JSON =====================

func eventType(t lan.EvType) string {
	switch t {
	case lan.EvPeerJoin:
		return "peerjoin"
	case lan.EvPeerLeave:
		return "peerleave"
	case lan.EvTextIn:
		return "text"
	case lan.EvFileOfferIn:
		return "offer"
	case lan.EvFileAckIn:
		return "ack"
	case lan.EvFileDoneIn:
		return "filedone"
	case lan.EvFileProgress:
		return "progress"
	case lan.EvTransferDone:
		return "done"
	case lan.EvTransferFail:
		return "fail"
	case lan.EvTransferCancel:
		return "cancel"
	case lan.EvFileOfferCancel:
		return "offer-cancel"
	default:
		return "log"
	}
}

func eventToJSON(e lan.Event) string {
	m := map[string]any{"type": eventType(e.Type)}
	if e.PeerID != "" {
		m["peerKey"] = e.PeerID
	}
	if e.PeerName != "" {
		m["peer"] = e.PeerName
	}
	if e.PeerIP != "" {
		m["peerIp"] = e.PeerIP
	}
	if e.Text != "" {
		m["text"] = e.Text
	}
	if e.FileName != "" {
		m["name"] = e.FileName
	}
	if e.FileID != 0 {
		m["fileId"] = e.FileID
	}
	if e.FileSize != 0 {
		m["size"] = e.FileSize
	}
	if e.Transferred != 0 {
		m["transferred"] = e.Transferred
	}
	if e.Total != 0 {
		m["total"] = e.Total
	}
	if e.SpeedBps > 0 {
		m["speed"] = uint64(e.SpeedBps)
	}
	if e.Status != 0 {
		m["status"] = e.Status
	}
	if e.Reason != "" {
		m["reason"] = e.Reason
	}
	b, err := json.Marshal(m)
	if err != nil {
		return `{"type":"log","text":"event encode error"}`
	}
	return string(b)
}

func stateJSON() string {
	self := app.node.Self()
	m := map[string]any{
		"self": map[string]any{
			"name": app.node.Config().DisplayName,
			"ip":   self.PreferredIP,
			"os":   lan.PlatformID(),
		},
		"peers":   []any{},
		"pending": []any{},
	}
	peers := app.node.Peers()
	ps := make([]map[string]any, 0, len(peers))
	for _, p := range peers {
		ps = append(ps, map[string]any{
			"key": p.Key, "name": p.Name, "ip": p.IP,
			"port": p.Port, "os": p.OS, "online": p.Online,
			"mac":  p.MAC,
		})
	}
	m["peers"] = ps
	b, err := json.Marshal(m)
	if err != nil {
		return `{"error":"state encode error"}`
	}
	return string(b)
}

func snapshotMsg() string {
	return `{"type":"peers","data":` + stateJSON() + "}"
}

// ===================== 广播循环 =====================

func broadcasterLoop() {
	lastSnap := time.Now()
	for app.running {
		events := make([]lan.Event, 0, 64)
		n := app.node.Events().Poll(&events)
		peerChanged := false
		for _, e := range events {
			if e.Type == lan.EvPeerJoin || e.Type == lan.EvPeerLeave {
				peerChanged = true
			}
			// 图片消息：存 SQLite（dir=in）并广播 imgId 引用（BLOB 不进 SSE JSON）
			if e.Type == lan.EvImageIn {
				imgID := int64(0)
				if app.store != nil {
					imgID = app.store.Append(lan.ChatRecord{
						PeerKey: e.PeerID, Peer: e.PeerName,
						Dir: "in", Kind: "image",
						Name: e.FileName, Size: uint64(len(e.Img)),
						Img: e.Img, ImgMime: e.ImgMime,
					})
				}
				m := map[string]any{"type": "image", "peerKey": e.PeerID, "peer": e.PeerName,
					"name": e.FileName, "size": len(e.Img), "imgId": imgID}
				if b, err := json.Marshal(m); err == nil {
					app.hub.Broadcast(string(b))
				}
				continue
			}
			// 传输结束/失败/取消：清理暂存文件 + 持久化聊天记录
			if (e.Type == lan.EvTransferDone || e.Type == lan.EvTransferFail || e.Type == lan.EvTransferCancel) && e.FileID != 0 {
				app.upMu.Lock()
				if p, ok := app.uploads[e.FileID]; ok {
					os.Remove(p)
					delete(app.uploads, e.FileID)
				}
				app.upMu.Unlock()
				app.metaMu.Lock()
				meta, ok := app.meta[e.FileID]
				if ok {
					delete(app.meta, e.FileID)
				}
				app.metaMu.Unlock()
				if ok && app.store != nil {
					status := "done"
					if e.Type == lan.EvTransferFail {
						status = "fail"
					}
					if e.Type == lan.EvTransferCancel {
						status = "cancel"
					}
					app.store.Append(lan.ChatRecord{
						PeerKey: meta.peerKey, Peer: meta.peerName,
						Dir: meta.dir, Kind: "file",
						Name: meta.name, Size: meta.size,
						Status: status, Reason: e.Reason,
					})
				}
			}
			// 收到的文本也持久化
			if e.Type == lan.EvTextIn && app.store != nil {
				app.store.Append(lan.ChatRecord{
					PeerKey: e.PeerID, Peer: e.PeerName,
					Dir: "in", Kind: "text", Text: e.Text,
				})
			}
			app.hub.Broadcast(eventToJSON(e))
		}
		// 上下线事件后立即推一次完整快照，前端列表立刻变灰/恢复在线（不等 2 秒周期兜底）
		if peerChanged {
			app.hub.Broadcast(snapshotMsg())
			lastSnap = time.Now()
		}
		// 周期性朋友列表快照（兜底，防漏）
		if time.Since(lastSnap) > 2*time.Second {
			app.hub.Broadcast(snapshotMsg())
			lastSnap = time.Now()
		}
		if n > 0 {
			time.Sleep(10 * time.Millisecond)
		} else {
			time.Sleep(50 * time.Millisecond)
		}
	}
}

// ===================== HTTP 处理 =====================

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.WriteHeader(status)
	b, err := json.Marshal(v)
	if err != nil {
		b = []byte(`{"error":"encode error"}`)
	}
	w.Write(b)
}

func writeErr(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

func (a *App) handleState(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	io.WriteString(w, stateJSON())
}

func (a *App) handleEvents(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeErr(w, 500, "SSE not supported")
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.WriteHeader(http.StatusOK)

	ch := a.hub.Add()
	defer a.hub.Remove(ch)

	// 立即推一份快照
	fmt.Fprintf(w, "data: %s\n\n", snapshotMsg())
	flusher.Flush()

	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case msg := <-ch:
			fmt.Fprintf(w, "data: %s\n\n", msg)
			flusher.Flush()
		case <-ticker.C:
			fmt.Fprintf(w, ": ping\n\n")
			flusher.Flush()
		}
	}
}

func findPeerByKey(key string) (lan.Peer, bool) {
	for _, p := range app.node.Peers() {
		if p.Key == key {
			return p, true
		}
	}
	return lan.Peer{}, false
}

func (a *App) handleSendText(w http.ResponseWriter, r *http.Request) {
	peerKey := r.URL.Query().Get("peerKey")
	peer, ok := findPeerByKey(peerKey)
	if !ok {
		writeErr(w, 400, "peer 不存在")
		return
	}
	text := r.URL.Query().Get("text")
	okSend := app.node.SendText(peer, text)
	if okSend && app.store != nil {
		app.store.Append(lan.ChatRecord{
			PeerKey: peerKey, Peer: peer.Name,
			Dir: "out", Kind: "text", Text: text,
			SelfName: app.node.Config().DisplayName,
		})
	}
	writeJSON(w, 200, map[string]any{"ok": okSend})
}

func (a *App) handleSendFile(w http.ResponseWriter, r *http.Request) {
	peerKey := r.URL.Query().Get("peerKey")
	peer, ok := findPeerByKey(peerKey)
	if !ok {
		writeErr(w, 400, "peer 不存在")
		return
	}
	name := filepath.Base(r.URL.Query().Get("name")) // 防路径穿越
	if name == "" || name == "." {
		name = "upload.bin"
	}
	stage := filepath.Join(a.stagingDir, name)
	f, err := os.Create(stage)
	if err != nil {
		writeErr(w, 500, "无法创建暂存文件")
		return
	}
	written, err := io.Copy(f, r.Body)
	f.Close()
	if err != nil {
		os.Remove(stage)
		writeErr(w, 500, "上传中断: "+err.Error())
		return
	}
	if written == 0 {
		os.Remove(stage)
		writeErr(w, 400, "空文件")
		return
	}
	fileID := app.node.SendFile(peer, stage)
	if fileID == 0 {
		os.Remove(stage)
		writeErr(w, 500, "发起传输失败")
		return
	}
	a.upMu.Lock()
	a.uploads[fileID] = stage
	a.upMu.Unlock()
	a.metaMu.Lock()
	a.meta[fileID] = fileMeta{dir: "out", peerKey: peerKey, peerName: peer.Name, name: name, size: uint64(written)}
	a.metaMu.Unlock()
	writeJSON(w, 200, map[string]any{"ok": true, "fileId": fileID, "size": written})
}

// ===================== 原生选件框 + 按路径直发（仅限本机回环访问） =====================

// isLocalRequest 判断请求是否来自本机回环地址（网页界面与服务同机）。
// 原生选件框 / 按路径直发端点只对本机开放：防止局域网内其它机器调用这些端点
// 读取本机任意文件（HTTP 服务监听所有网卡，必须挡住远程调用）。
func isLocalRequest(r *http.Request) bool {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return false
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// handlePickFile 弹出本机原生文件选择框（Windows PowerShell / macOS osascript），立即返回 dialogId。
// 选件框在后台 goroutine 阻塞等待用户操作；前端轮询 /api/pick-file-result 取结果。
func (a *App) handlePickFile(w http.ResponseWriter, r *http.Request) {
	if !isLocalRequest(r) {
		writeErr(w, 403, "仅限本机访问")
		return
	}
	peerKey := r.URL.Query().Get("peerKey")
	if _, ok := findPeerByKey(peerKey); !ok {
		writeErr(w, 400, "peer 不存在")
		return
	}
	a.pickMu.Lock()
	// 懒清理：移除超 2 分钟仍未被取走的失效选择（前端中断轮询等场景）
	now := time.Now()
	for id, st := range a.picks {
		if now.Sub(st.created) > 2*time.Minute {
			delete(a.picks, id)
		}
	}
	a.pickSeq++
	id := strconv.FormatUint(a.pickSeq, 10)
	a.picks[id] = &pickState{created: now}
	a.pickMu.Unlock()

	go func() {
		path, err := openFileDialog("选择要发送的文件")
		a.pickMu.Lock()
		if st := a.picks[id]; st != nil {
			st.done = true
			if err != nil {
				st.errMsg = err.Error()
			} else {
				st.path = path
			}
		}
		a.pickMu.Unlock()
	}()
	writeJSON(w, 200, map[string]any{"ok": true, "dialogId": id})
}

// handlePickFileResult 轮询原生选件框结果（仅限本机）。waiting=用户还在选择；done=已取走结果。
func (a *App) handlePickFileResult(w http.ResponseWriter, r *http.Request) {
	if !isLocalRequest(r) {
		writeErr(w, 403, "仅限本机访问")
		return
	}
	id := r.URL.Query().Get("dialogId")
	a.pickMu.Lock()
	st, ok := a.picks[id]
	if ok && st.done {
		delete(a.picks, id) // 结果被读取即删除，避免重复取走
	}
	a.pickMu.Unlock()
	if !ok {
		writeJSON(w, 200, map[string]any{"ok": false, "status": "gone", "error": "选件框不存在或已过期"})
		return
	}
	if !st.done {
		writeJSON(w, 200, map[string]any{"ok": true, "status": "waiting"})
		return
	}
	if st.errMsg != "" {
		writeJSON(w, 200, map[string]any{"ok": false, "status": "done", "error": st.errMsg})
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "status": "done", "path": st.path})
}

// handleSendFilePath 按文件路径直发（仅限本机）：本机服务直接从磁盘读取并经 TCP 发给对方，
// 不经过浏览器上传、也不写暂存文件（省掉「上传中」阶段与 5G 暂存占用）。
func (a *App) handleSendFilePath(w http.ResponseWriter, r *http.Request) {
	if !isLocalRequest(r) {
		writeErr(w, 403, "仅限本机访问")
		return
	}
	peerKey := r.URL.Query().Get("peerKey")
	peer, ok := findPeerByKey(peerKey)
	if !ok {
		writeErr(w, 400, "peer 不存在")
		return
	}
	path := r.URL.Query().Get("path")
	if path == "" {
		writeErr(w, 400, "缺 path")
		return
	}
	fi, err := os.Stat(path)
	if err != nil {
		writeErr(w, 400, "文件不存在或不可读: "+err.Error())
		return
	}
	if fi.IsDir() || fi.Size() == 0 {
		writeErr(w, 400, "不是非空文件")
		return
	}
	name := filepath.Base(path)
	fileID := app.node.SendFile(peer, path)
	if fileID == 0 {
		writeErr(w, 500, "发起传输失败")
		return
	}
	// 只登记元数据（取消方向 + 聊天记录）；绝不放进 uploads —— uploads 会触发暂存清理而误删用户原文件。
	a.metaMu.Lock()
	a.meta[fileID] = fileMeta{dir: "out", peerKey: peerKey, peerName: peer.Name, name: name, size: uint64(fi.Size())}
	a.metaMu.Unlock()
	writeJSON(w, 200, map[string]any{"ok": true, "fileId": fileID, "size": fi.Size(), "name": name})
}

const maxImgSize = 10 * 1024 * 1024 // 图片消息上限 10MB（帧上限 16MB 留余量）

// handleSendImage 发送图片消息：body=图片字节，存 SQLite（dir=out）并走消息通道单帧发送
func (a *App) handleSendImage(w http.ResponseWriter, r *http.Request) {
	peerKey := r.URL.Query().Get("peerKey")
	peer, ok := findPeerByKey(peerKey)
	if !ok {
		writeErr(w, 400, "peer 不存在")
		return
	}
	name := filepath.Base(r.URL.Query().Get("name")) // 防路径穿越
	if name == "" || name == "." {
		name = "image"
	}
	data, err := io.ReadAll(io.LimitReader(r.Body, maxImgSize+1))
	if err != nil {
		writeErr(w, 500, "上传中断: "+err.Error())
		return
	}
	if len(data) == 0 {
		writeErr(w, 400, "空图片")
		return
	}
	if len(data) > maxImgSize {
		writeErr(w, 400, "图片超过 10MB 上限")
		return
	}
	if !app.node.SendImage(peer, name, data) {
		writeErr(w, 500, "发送图片失败")
		return
	}
	imgID := int64(0)
	if app.store != nil {
		imgID = app.store.Append(lan.ChatRecord{
			PeerKey: peerKey, Peer: peer.Name,
			Dir: "out", Kind: "image",
			Name: name, Size: uint64(len(data)),
			Img: data, ImgMime: lan.ImageMime(name),
			SelfName: app.node.Config().DisplayName,
		})
	}
	writeJSON(w, 200, map[string]any{"ok": true, "imgId": imgID, "size": len(data)})
}

// handleImage 按记录 ID 返回图片 BLOB（聊天回显；immutable 缓存）
func (a *App) handleImage(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(strings.TrimPrefix(r.URL.Path, "/api/image/"), 10, 64)
	if err != nil || id <= 0 {
		writeErr(w, 400, "无效 id")
		return
	}
	if a.store == nil {
		writeErr(w, 404, "图片不存在")
		return
	}
	img, mime, err := a.store.Image(id)
	if err != nil || len(img) == 0 {
		writeErr(w, 404, "图片不存在")
		return
	}
	if mime == "" {
		mime = "application/octet-stream"
	}
	w.Header().Set("Content-Type", mime)
	w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.Write(img)
}

func (a *App) handleAcceptFile(w http.ResponseWriter, r *http.Request) {
	fileID, err := strconv.ParseUint(r.URL.Query().Get("fileId"), 10, 32)
	if err != nil {
		writeErr(w, 400, "缺 fileId")
		return
	}
	dest := r.URL.Query().Get("dest") // 接收端选择的保存目录（可选）
	// AcceptFile 原子地检查+消费 pending offer：若 offer 已被对端取消（MsgFileCancel 先到达），
	// 返回 false => 回 404，前端据此提示「对方已取消」，不会创建假的 0% 传输条目
	po, ok := app.node.AcceptFile(uint32(fileID), dest)
	if !ok {
		writeErr(w, 404, "offer 不存在、已被取消或已处理")
		return
	}
	// 记录方向（接收），供聊天记录持久化
	a.metaMu.Lock()
	a.meta[uint32(fileID)] = fileMeta{dir: "in", peerKey: po.Peer.Key, peerName: po.Peer.Name, name: po.FileName, size: po.Size}
	a.metaMu.Unlock()
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (a *App) handleRejectFile(w http.ResponseWriter, r *http.Request) {
	fileID, err := strconv.ParseUint(r.URL.Query().Get("fileId"), 10, 32)
	if err != nil {
		writeErr(w, 400, "缺 fileId")
		return
	}
	app.node.RejectFile(uint32(fileID), r.URL.Query().Get("reason"))
	writeJSON(w, 200, map[string]any{"ok": true})
}

// handleCancelFile 取消进行中的文件传输：按传输方向（meta）取消发送或接收；
// 方向未知时两端都尝试（各自无会话则空操作）。取消会对端通知 + 写「已取消」历史。
func (a *App) handleCancelFile(w http.ResponseWriter, r *http.Request) {
	fileID, err := strconv.ParseUint(r.URL.Query().Get("fileId"), 10, 32)
	if err != nil {
		writeErr(w, 400, "缺 fileId")
		return
	}
	fid := uint32(fileID)
	a.metaMu.Lock()
	meta, ok := a.meta[fid]
	dir := ""
	if ok {
		dir = meta.dir
	}
	a.metaMu.Unlock()
	if dir == "out" {
		app.node.CancelSendFile(fid)
	} else if dir == "in" {
		app.node.CancelRecvFile(fid)
	} else {
		app.node.CancelSendFile(fid)
		app.node.CancelRecvFile(fid)
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (a *App) handleHistory(w http.ResponseWriter, r *http.Request) {
	if a.store == nil {
		writeJSON(w, 200, map[string]any{"records": []any{}})
		return
	}
	peerKey := r.URL.Query().Get("peerKey")
	limit := 500
	if l := r.URL.Query().Get("limit"); l != "" {
		if v, err := strconv.Atoi(l); err == nil && v > 0 {
			limit = v
		}
	}
	// 分页加载：before=<记录id> 时返回比该 id 更早的记录（往上翻加载历史）；否则返回最新 limit 条
	var records []lan.ChatRecord
	var err error
	if b := r.URL.Query().Get("before"); b != "" {
		if bid, pe := strconv.ParseInt(b, 10, 64); pe == nil {
			records, err = a.store.HistoryBefore(peerKey, bid, limit)
		} else {
			records, err = a.store.History(peerKey, limit)
		}
	} else {
		records, err = a.store.History(peerKey, limit)
	}
	if err != nil {
		writeErr(w, 500, "读取历史失败: "+err.Error())
		return
	}
	if records == nil {
		records = []lan.ChatRecord{}
	}
	writeJSON(w, 200, map[string]any{"records": records})
}

// handleDests 返回可选的保存目录（存在且可写的常用目录）
func (a *App) handleDests(w http.ResponseWriter, r *http.Request) {
	candidates := []string{
		a.node.Config().ReceiveDir, // 启动参数 --recv 指定
		lan.DefaultReceiveDir(),    // 系统下载目录
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		candidates = append(candidates,
			filepath.Join(home, "Desktop"),
			filepath.Join(home, "Documents"),
		)
	}
	seen := map[string]bool{}
	dests := []string{}
	for _, d := range candidates {
		if d == "" || seen[d] {
			continue
		}
		seen[d] = true
		if fi, err := os.Stat(d); err == nil && fi.IsDir() {
			dests = append(dests, d)
		}
	}
	writeJSON(w, 200, map[string]any{"dests": dests})
}

func (a *App) serveStatic(w http.ResponseWriter, r *http.Request) {
	// 防目录穿越：清理后必须仍在 webRoot 内
	clean := filepath.Clean("/" + r.URL.Path)
	if !strings.HasPrefix(clean, "/") {
		clean = "/" + clean
	}
	full := filepath.Join(a.webRoot, filepath.FromSlash(strings.TrimPrefix(clean, "/")))
	// 再确认前缀
	absRoot, _ := filepath.Abs(a.webRoot)
	absFull, _ := filepath.Abs(full)
	if !strings.HasPrefix(absFull, absRoot) {
		writeErr(w, 403, "forbidden")
		return
	}
	http.ServeFile(w, r, full)
}

func (a *App) handler(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, "/api/image/") {
		a.handleImage(w, r)
		return
	}
	switch r.URL.Path {
	case "/api/events":
		a.handleEvents(w, r)
	case "/api/state":
		a.handleState(w, r)
	case "/api/send-text":
		a.handleSendText(w, r)
	case "/api/send-file":
		a.handleSendFile(w, r)
	case "/api/pick-file":
		a.handlePickFile(w, r)
	case "/api/pick-file-result":
		a.handlePickFileResult(w, r)
	case "/api/send-file-path":
		a.handleSendFilePath(w, r)
	case "/api/send-image":
		a.handleSendImage(w, r)
	case "/api/accept-file":
		a.handleAcceptFile(w, r)
	case "/api/reject-file":
		a.handleRejectFile(w, r)
	case "/api/cancel-file":
		a.handleCancelFile(w, r)
	case "/api/history":
		a.handleHistory(w, r)
	case "/api/dests":
		a.handleDests(w, r)
	default:
		a.serveStatic(w, r) // "/" 由 ServeFile 自动找 index.html
	}
}

// ===================== 端口工具 =====================

func tcpPortAvailable(port int) bool {
	ln, err := net.Listen("tcp", ":"+strconv.Itoa(port))
	if err != nil {
		return false
	}
	ln.Close()
	return true
}

func exeDir() string {
	exe, err := os.Executable()
	if err != nil {
		return "."
	}
	dir, err := filepath.Abs(filepath.Dir(exe))
	if err != nil {
		return "."
	}
	return dir
}

// ===================== main =====================

func main() {
	// 参数：--port N（HTTP 起始端口，被占用时自动顺延），--web DIR，--name 显示名，--recv DIR
	httpPort := lan.DefaultHTTPPort
	webRootOverride, displayName, recvDir := "", "", ""
	for i := 1; i < len(os.Args); i++ {
		a := os.Args[i]
		switch a {
		case "--port":
			if i+1 < len(os.Args) {
				if v, err := strconv.Atoi(os.Args[i+1]); err == nil {
					httpPort = v
				}
				i++
			}
		case "--web":
			if i+1 < len(os.Args) {
				webRootOverride = os.Args[i+1]
				i++
			}
		case "--name":
			if i+1 < len(os.Args) {
				displayName = os.Args[i+1]
				i++
			}
		case "--recv":
			if i+1 < len(os.Args) {
				recvDir = os.Args[i+1]
				i++
			}
		}
	}

	setConsoleUTF8()

	// 端口自动避让：HTTP / 核心 TCP 端口作为一组整体顺延（保持 service = http - 1），
	// 避免同机多实例端口互相撞号。
	// 注意：UDP 发现端口固定为默认 41231，不参与顺延——发现频道必须局域网统一，
	// 顺延后的实例若换了发现端口，就和其它机器（默认 41231）互相收不到广播，朋友列表会空。
	// 同机多实例共享发现端口由 Discovery 的 SO_REUSEPORT/SO_REUSEADDR 保证。
	chosenHTTP, freeService := 0, 0
	for off := 0; off < 100; off++ {
		h := httpPort + off
		s := h - 1
		if h > 65535 || s < 1 {
			break
		}
		if tcpPortAvailable(h) && tcpPortAvailable(s) {
			chosenHTTP, freeService = h, s
			break
		}
	}
	if chosenHTTP == 0 {
		fmt.Fprintln(os.Stderr, "[lanserve] 未找到可用端口（HTTP 起始", httpPort, "）")
		os.Exit(1)
	}
	freeDisc := int(lan.DefaultDiscPort)

	// web 根目录
	webRoot := webRootOverride
	if webRoot == "" {
		webRoot = filepath.Join(exeDir(), "web")
	}

	// 暂存目录（发出去的文件先落这里）
	stagingDir := filepath.Join(os.TempDir(), "LanChat_uploads")
	os.MkdirAll(stagingDir, 0o755)

	// 数据目录（聊天记录）：exe 同级 data/，不可写则退回临时目录
	dataDir := filepath.Join(exeDir(), "data")
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		dataDir = filepath.Join(os.TempDir(), "LanChat_data")
		os.MkdirAll(dataDir, 0o755)
	}

	// 配置核心节点
	cfg := lan.DefaultConfig()
	cfg.DiscPort = uint16(freeDisc)
	cfg.ServicePort = uint16(freeService)
	cfg.DisplayName = displayName
	cfg.ReceiveDir = recvDir
	cfg.AutoAccept = false // 保持需确认（安全），前端弹确认按钮

	node := lan.NewNode(cfg)
	app.node = node
	app.webRoot = webRoot
	app.stagingDir = stagingDir
	app.dataDir = dataDir
	app.httpPort = chosenHTTP
	app.hub = newSSEHub()
	app.uploads = map[uint32]string{}
	app.meta = map[uint32]fileMeta{}
	app.picks = map[string]*pickState{}
	app.running = true

	if err := node.Start(); err != nil {
		// 打印具体失败原因（事件队列里记录了详细日志）
		events := []lan.Event{}
		node.Events().Poll(&events)
		for _, e := range events {
			if e.Type == lan.EvLog {
				fmt.Fprintln(os.Stderr, "[lanserve]", e.Text)
			}
		}
		fmt.Fprintln(os.Stderr, "[lanserve] 核心节点启动失败")
		fmt.Fprintln(os.Stderr, "  服务端口", freeService, "/ 发现端口", freeDisc, "，请检查防火墙或端口占用")
		os.Exit(1)
	}

	// 聊天记录存储（失败只警告，不阻断）
	store, err := lan.NewStore(dataDir)
	if err != nil {
		fmt.Fprintln(os.Stderr, "[lanserve] 聊天记录存储不可用:", err.Error())
	} else {
		app.store = store
	}

	// 事件广播
	go broadcasterLoop()

	// HTTP 服务
	srv := &http.Server{
		Handler:           http.HandlerFunc(app.handler),
		ReadHeaderTimeout: 10 * time.Second,
	}
	ln, err := net.Listen("tcp", ":"+strconv.Itoa(chosenHTTP))
	if err != nil {
		fmt.Fprintln(os.Stderr, "[lanserve] HTTP 端口", chosenHTTP, "监听失败:", err.Error())
		app.running = false
		node.Stop()
		os.Exit(1)
	}
	go func() {
		if err := srv.Serve(ln); err != nil && err != http.ErrServerClosed {
			fmt.Fprintln(os.Stderr, "[lanserve] HTTP 服务错误:", err.Error())
		}
	}()

	// 把实际 HTTP 端口写入 exe 同级 .lanserve.port，方便启动脚本读取
	portFile := filepath.Join(exeDir(), ".lanserve.port")
	os.WriteFile(portFile, []byte(strconv.Itoa(chosenHTTP)+"\n"), 0o644)

	// HTTP 监听已在运行，再输出端口信息：启动脚本拿到 LANSERVE_PORT 时浏览器即可访问
	fmt.Printf("LANSERVE_PORT=%d\n", chosenHTTP) // 供启动脚本读取实际使用的 HTTP 端口
	fmt.Println("[lanserve] 网页版服务启动")
	fmt.Println("  本机:", node.Config().DisplayName, "@", node.Self().PreferredIP)
	fmt.Println("  网页: http://"+node.Self().PreferredIP+":", chosenHTTP, "/")
	fmt.Println("  核心端口: TCP", freeService, "/ UDP", freeDisc)
	fmt.Println("  网页根:", webRoot)
	fmt.Println("  暂存:", stagingDir)
	fmt.Println("  聊天记录:", func() string {
		if app.store != nil {
			return app.store.Path()
		}
		return "(不可用)"
	}())
	os.Stdout.Sync()

	// 等待退出信号：Ctrl+C（INT）、kill（TERM）、关闭终端窗口（HUP）
	// HUP 必须接住：之前没处理，关掉 Mac 终端窗口时进程被直接杀死，
	// 来不及广播 EXIT，对端要等心跳超时（几十秒）才察觉我下线
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	<-sigCh

	// 优雅退出
	app.running = false
	srv.Close()
	node.Stop() // 发 EXIT 通知朋友我离线
	if app.store != nil {
		app.store.Close()
	}
	os.Remove(portFile)
	fmt.Println("[lanserve] 已停止")
}