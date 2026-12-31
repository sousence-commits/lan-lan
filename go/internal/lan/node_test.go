package lan

// node_test.go — 双节点集成测试（同机回环）
// 验证：文本收发、文件 offer->ack->并行多流->done 全管线、接收文件内容一致性。
// 同机广播发现不可用（两个实例监听不同 UDP 端口），故手动互注册 peer。

import (
	"crypto/rand"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func waitEvent(t *testing.T, n *Node, typ EvType, timeout time.Duration) Event {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		events := []Event{}
		n.Events().Poll(&events)
		for _, e := range events {
			if e.Type == typ {
				return e
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("等待事件 %v 超时", typ)
	return Event{}
}

func drainEvents(n *Node) {
	events := []Event{}
	n.Events().Poll(&events)
}

func TestTextAndFileTransfer(t *testing.T) {
	selfA := GetLocalInfo()
	selfB := GetLocalInfo()

	cfgA := DefaultConfig()
	cfgA.ServicePort = 42101
	cfgA.DiscPort = 42111
	cfgA.DisplayName = "NodeA"

	cfgB := DefaultConfig()
	cfgB.ServicePort = 42102
	cfgB.DiscPort = 42112
	cfgB.DisplayName = "NodeB"
	cfgB.ReceiveDir = t.TempDir()

	nodeA := NewNode(cfgA)
	nodeB := NewNode(cfgB)

	if err := nodeA.Start(); err != nil {
		t.Skipf("端口 42101 被占用，跳过: %v", err)
	}
	defer nodeA.Stop()
	if err := nodeB.Start(); err != nil {
		nodeA.Stop()
		t.Skipf("端口 42102 被占用，跳过: %v", err)
	}
	defer nodeB.Stop()

	ipA := selfA.PreferredIP
	ipB := selfB.PreferredIP
	// 手动互注册（同机无法通过广播发现）
	infoB := Peer{Key: ipB + ":42102", Name: "NodeB", Host: selfB.HostName, IP: ipB, Port: 42102, OS: uint8(PlatformID()), Online: true}
	infoA := Peer{Key: ipA + ":42101", Name: "NodeA", Host: selfA.HostName, IP: ipA, Port: 42101, OS: uint8(PlatformID()), Online: true}
	nodeA.reg.Upsert(infoB) // A 注册 B
	nodeB.reg.Upsert(infoA) // B 注册 A
	drainEvents(nodeA)
	drainEvents(nodeB)

	// ---- 1) 文本 A -> B ----
	if !nodeA.SendText(infoB, "你好，B！") {
		t.Fatal("SendText 失败")
	}
	e := waitEvent(t, nodeB, EvTextIn, 5*time.Second)
	if e.Text != "你好，B！" || e.PeerName != "NodeA" {
		t.Fatalf("文本事件不符: %+v", e)
	}

	// ---- 2) 文件 A -> B（3MB 随机数据，4 流并行）----
	dir := t.TempDir()
	src := filepath.Join(dir, "testfile.bin")
	data := make([]byte, 3*1024*1024)
	if _, err := rand.Read(data); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(src, data, 0o644); err != nil {
		t.Fatal(err)
	}

	fileID := nodeA.SendFile(infoB, src)
	if fileID == 0 {
		t.Fatal("SendFile 返回 0")
	}

	// B 收到 offer -> 确认接收（保存到 B 的 ReceiveDir）
	offer := waitEvent(t, nodeB, EvFileOfferIn, 5*time.Second)
	if offer.FileID != fileID || offer.FileName != "testfile.bin" || offer.FileSize != uint64(len(data)) {
		t.Fatalf("offer 事件不符: %+v", offer)
	}
	nodeB.AcceptFile(fileID, cfgB.ReceiveDir)

	// B（接收端）完成、A（发送端）完成。
	// 注：A 侧的 FileDoneIn 存在天然竞态（B 的 DONE 晚于 A 清理会话时会被静默丢弃，
	// 与 C++ 版行为一致），不作为断言目标。
	doneB := waitEvent(t, nodeB, EvTransferDone, 30*time.Second)
	if doneB.FileID != fileID || doneB.Total != uint64(len(data)) {
		t.Fatalf("B 侧 done 事件不符: %+v", doneB)
	}
	doneA := waitEvent(t, nodeA, EvTransferDone, 30*time.Second)
	if doneA.FileID != fileID || doneA.Total != uint64(len(data)) {
		t.Fatalf("A 侧 done 事件不符: %+v", doneA)
	}

	// 校验接收文件内容
	gotPath := filepath.Join(cfgB.ReceiveDir, "testfile.bin")
	got, err := os.ReadFile(gotPath)
	if err != nil {
		t.Fatalf("读取接收文件失败: %v", err)
	}
	if len(got) != len(data) {
		t.Fatalf("大小不符: got %d want %d", len(got), len(data))
	}
	if !bytesEqual(got, data) {
		t.Fatal("文件内容不一致（并行流写入错误）")
	}
	t.Logf("文件传输验证通过: %d 字节, fileId=%d", len(data), fileID)
}

func bytesEqual(a, b []byte) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestImageTransfer(t *testing.T) {
	// 字段编解码往返
	imgData := []byte{0x89, 'P', 'N', 'G', 0x0D, 0x0A, 0x1A, 0x0A, 1, 2, 3}
	f := EncodeImageFields("发送者", "photo.png", imgData)
	sender, fname, got, ok := DecodeImageFields(f)
	if !ok || sender != "发送者" || fname != "photo.png" || !bytesEqual(got, imgData) {
		t.Fatal("图片字段编解码往返失败")
	}
	if ImageMime("a/b.JPG") != "image/jpeg" || ImageMime("x.png") != "image/png" || ImageMime("noext") != "application/octet-stream" {
		t.Fatal("ImageMime 映射错误")
	}

	selfA := GetLocalInfo()
	selfB := GetLocalInfo()
	cfgA := DefaultConfig()
	cfgA.ServicePort = 42141
	cfgA.DiscPort = 42151
	cfgA.DisplayName = "NodeA"
	cfgB := DefaultConfig()
	cfgB.ServicePort = 42142
	cfgB.DiscPort = 42152
	cfgB.DisplayName = "NodeB"

	nodeA := NewNode(cfgA)
	nodeB := NewNode(cfgB)
	if err := nodeA.Start(); err != nil {
		t.Skipf("端口 42141 被占用，跳过: %v", err)
	}
	defer nodeA.Stop()
	if err := nodeB.Start(); err != nil {
		nodeA.Stop()
		t.Skipf("端口 42142 被占用，跳过: %v", err)
	}
	defer nodeB.Stop()

	ipA, ipB := selfA.PreferredIP, selfB.PreferredIP
	infoB := Peer{Key: ipB + ":42142", Name: "NodeB", Host: selfB.HostName, IP: ipB, Port: 42142, OS: uint8(PlatformID()), Online: true}
	infoA := Peer{Key: ipA + ":42141", Name: "NodeA", Host: selfA.HostName, IP: ipA, Port: 42141, OS: uint8(PlatformID()), Online: true}
	nodeA.reg.Upsert(infoB)
	nodeB.reg.Upsert(infoA)
	drainEvents(nodeA)
	drainEvents(nodeB)

	// 图片 A -> B（1MB 随机数据，模拟真实图片负载）
	data := make([]byte, 1024*1024)
	if _, err := rand.Read(data); err != nil {
		t.Fatal(err)
	}
	if !nodeA.SendImage(infoB, "snap.png", data) {
		t.Fatal("SendImage 失败")
	}
	e := waitEvent(t, nodeB, EvImageIn, 5*time.Second)
	if e.FileName != "snap.png" || e.PeerName != "NodeA" || !bytesEqual(e.Img, data) {
		t.Fatalf("图片事件不符: name=%q peer=%q size=%d", e.FileName, e.PeerName, len(e.Img))
	}
	if e.ImgMime != "image/png" {
		t.Fatalf("MIME 不符: %q", e.ImgMime)
	}
	t.Logf("图片消息验证通过: %d 字节", len(data))
}

func TestRejectOffer(t *testing.T) {
	cfgA := DefaultConfig()
	cfgA.ServicePort = 42121
	cfgA.DiscPort = 42131
	cfgB := DefaultConfig()
	cfgB.ServicePort = 42122
	cfgB.DiscPort = 42132

	nodeA := NewNode(cfgA)
	nodeB := NewNode(cfgB)
	if err := nodeA.Start(); err != nil {
		t.Skipf("端口被占用: %v", err)
	}
	defer nodeA.Stop()
	if err := nodeB.Start(); err != nil {
		nodeA.Stop()
		t.Skipf("端口被占用: %v", err)
	}
	defer nodeB.Stop()

	infoB := Peer{Key: GetLocalInfo().PreferredIP + ":42122", Name: "NodeB", IP: GetLocalInfo().PreferredIP, Port: 42122, Online: true}
	infoA := Peer{Key: GetLocalInfo().PreferredIP + ":42121", Name: "NodeA", IP: GetLocalInfo().PreferredIP, Port: 42121, Online: true}
	nodeA.reg.Upsert(infoB)
	nodeB.reg.Upsert(infoA)
	drainEvents(nodeA)
	drainEvents(nodeB)

	dir := t.TempDir()
	src := filepath.Join(dir, "small.txt")
	os.WriteFile(src, []byte("hello"), 0o644)

	nodeA.SendFile(infoB, src)
	offer := waitEvent(t, nodeB, EvFileOfferIn, 5*time.Second)
	// B 拒绝
	nodeB.RejectFile(offer.FileID, "不想收")
	// A 应收到 fail（对端拒绝接收）
	fail := waitEvent(t, nodeA, EvTransferFail, 5*time.Second)
	if fail.Reason != "对端拒绝接收" {
		t.Fatalf("fail 原因不符: %q", fail.Reason)
	}
}

// TestCancelSend 验证取消链路：发送端取消后协调 goroutine 汇总「已取消」，
// 并向对端发 MsgFileCancel（对端据此清理待确认 offer，不再等待用户确认）。
func TestCancelSend(t *testing.T) {
	cfgA := DefaultConfig()
	cfgA.ServicePort = 42161
	cfgA.DiscPort = 42171
	cfgA.DisplayName = "NodeA"
	cfgB := DefaultConfig()
	cfgB.ServicePort = 42162
	cfgB.DiscPort = 42172
	cfgB.DisplayName = "NodeB"

	nodeA := NewNode(cfgA)
	nodeB := NewNode(cfgB)
	if err := nodeA.Start(); err != nil {
		t.Skipf("端口 42161 被占用，跳过: %v", err)
	}
	defer nodeA.Stop()
	if err := nodeB.Start(); err != nil {
		nodeA.Stop()
		t.Skipf("端口 42162 被占用，跳过: %v", err)
	}
	defer nodeB.Stop()

	ipA, ipB := GetLocalInfo().PreferredIP, GetLocalInfo().PreferredIP
	infoB := Peer{Key: ipB + ":42162", Name: "NodeB", IP: ipB, Port: 42162, OS: uint8(PlatformID()), Online: true}
	infoA := Peer{Key: ipA + ":42161", Name: "NodeA", IP: ipA, Port: 42161, OS: uint8(PlatformID()), Online: true}
	nodeA.reg.Upsert(infoB)
	nodeB.reg.Upsert(infoA)
	drainEvents(nodeA)
	drainEvents(nodeB)

	dir := t.TempDir()
	src := filepath.Join(dir, "cancel.bin")
	os.WriteFile(src, make([]byte, 1024*1024), 0o644)

	fileID := nodeA.SendFile(infoB, src)
	if fileID == 0 {
		t.Fatal("SendFile 返回 0")
	}
	// 先确保 B 已收到 offer（pending 建立），再取消——避免 offer/cancel 到达顺序竞态
	offer := waitEvent(t, nodeB, EvFileOfferIn, 5*time.Second)
	if !nodeB.HasPendingOffer(offer.FileID) {
		t.Fatal("B 应持有待确认 offer")
	}

	// 发送端取消（此时处于等待 ACK 阶段）
	nodeA.CancelSendFile(fileID)
	// A 应收到 EvTransferCancel「已取消」
	e := waitEvent(t, nodeA, EvTransferCancel, 5*time.Second)
	if e.Reason != "已取消" || e.FileID != fileID {
		t.Fatalf("取消事件不符: %+v", e)
	}
	// 对端 B 收到 MsgFileCancel 后应清理待确认 offer
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && nodeB.HasPendingOffer(fileID) {
		time.Sleep(20 * time.Millisecond)
	}
	if nodeB.HasPendingOffer(fileID) {
		t.Fatal("对端待确认 offer 未被取消消息清理")
	}
	t.Logf("取消验证通过: fileId=%d", fileID)
}

// TestCancelBeforeAccept 验证：发送端在接收端「尚未确认」时取消，
// 接收端应收到 EvFileOfferCancel（前端据此自动关闭确认对话框）、pending 被清理、
// 之后再确认返回 false（HTTP 层据此回 404，前端不会创建假的 0% 传输条目）。
func TestCancelBeforeAccept(t *testing.T) {
	cfgA := DefaultConfig()
	cfgA.ServicePort = 42163
	cfgA.DiscPort = 42173
	cfgA.DisplayName = "NodeA"
	cfgB := DefaultConfig()
	cfgB.ServicePort = 42164
	cfgB.DiscPort = 42174
	cfgB.DisplayName = "NodeB"
	cfgB.ReceiveDir = t.TempDir()

	nodeA := NewNode(cfgA)
	nodeB := NewNode(cfgB)
	if err := nodeA.Start(); err != nil {
		t.Skipf("端口 42163 被占用，跳过: %v", err)
	}
	defer nodeA.Stop()
	if err := nodeB.Start(); err != nil {
		nodeA.Stop()
		t.Skipf("端口 42164 被占用，跳过: %v", err)
	}
	defer nodeB.Stop()

	ipA, ipB := GetLocalInfo().PreferredIP, GetLocalInfo().PreferredIP
	infoB := Peer{Key: ipB + ":42164", Name: "NodeB", IP: ipB, Port: 42164, OS: uint8(PlatformID()), Online: true}
	infoA := Peer{Key: ipA + ":42163", Name: "NodeA", IP: ipA, Port: 42163, OS: uint8(PlatformID()), Online: true}
	nodeA.reg.Upsert(infoB)
	nodeB.reg.Upsert(infoA)
	drainEvents(nodeA)
	drainEvents(nodeB)

	dir := t.TempDir()
	src := filepath.Join(dir, "pending.bin")
	os.WriteFile(src, make([]byte, 512*1024), 0o644)

	fileID := nodeA.SendFile(infoB, src)
	if fileID == 0 {
		t.Fatal("SendFile 返回 0")
	}
	// 先确保 B 已收到 offer（pending 建立），再取消——避免 offer/cancel 到达顺序竞态
	offer := waitEvent(t, nodeB, EvFileOfferIn, 5*time.Second)
	if offer.FileID != fileID || !nodeB.HasPendingOffer(fileID) {
		t.Fatal("B 应持有待确认 offer")
	}

	// 发送端取消（B 尚未确认）
	nodeA.CancelSendFile(fileID)
	// A 应收到 EvTransferCancel「已取消」
	e := waitEvent(t, nodeA, EvTransferCancel, 5*time.Second)
	if e.Reason != "已取消" || e.FileID != fileID {
		t.Fatalf("取消事件不符: %+v", e)
	}
	// B 应收到 EvFileOfferCancel（前端据此自动关闭确认对话框）
	oc := waitEvent(t, nodeB, EvFileOfferCancel, 5*time.Second)
	if oc.FileID != fileID || oc.FileName != "pending.bin" {
		t.Fatalf("offer-cancel 事件不符: %+v", oc)
	}
	// pending 已清理；此时再确认应返回 false（HTTP 层据此回 404）
	if nodeB.HasPendingOffer(fileID) {
		t.Fatal("B 应清理待确认 offer")
	}
	if _, ok := nodeB.AcceptFile(fileID, cfgB.ReceiveDir); ok {
		t.Fatal("已取消的 offer 再确认应返回 false")
	}
	// 接收目录不应残留任何预分配文件
	entries, _ := os.ReadDir(cfgB.ReceiveDir)
	if len(entries) != 0 {
		t.Fatalf("接收目录不应残留预分配文件: %v", entries)
	}
	t.Logf("接收前取消验证通过: fileId=%d", fileID)
}

// TestCancelMidTransfer 验证传输中途取消：接收端关闭会话并删除预分配文件，
// 双方都收到取消事件（B 的原因应为「对端已取消」，前端据此显示而非卡在 0%）。
func TestCancelMidTransfer(t *testing.T) {
	cfgA := DefaultConfig()
	cfgA.ServicePort = 42165
	cfgA.DiscPort = 42175
	cfgA.DisplayName = "NodeA"
	cfgB := DefaultConfig()
	cfgB.ServicePort = 42166
	cfgB.DiscPort = 42176
	cfgB.DisplayName = "NodeB"
	cfgB.ReceiveDir = t.TempDir()

	nodeA := NewNode(cfgA)
	nodeB := NewNode(cfgB)
	if err := nodeA.Start(); err != nil {
		t.Skipf("端口 42165 被占用，跳过: %v", err)
	}
	defer nodeA.Stop()
	if err := nodeB.Start(); err != nil {
		nodeA.Stop()
		t.Skipf("端口 42166 被占用，跳过: %v", err)
	}
	defer nodeB.Stop()

	ipA, ipB := GetLocalInfo().PreferredIP, GetLocalInfo().PreferredIP
	infoB := Peer{Key: ipB + ":42166", Name: "NodeB", IP: ipB, Port: 42166, OS: uint8(PlatformID()), Online: true}
	infoA := Peer{Key: ipA + ":42165", Name: "NodeA", IP: ipA, Port: 42165, OS: uint8(PlatformID()), Online: true}
	nodeA.reg.Upsert(infoB)
	nodeB.reg.Upsert(infoA)
	drainEvents(nodeA)
	drainEvents(nodeB)

	// 128MB：确保取消消息到达时传输仍在进行（不会先完成）
	dir := t.TempDir()
	src := filepath.Join(dir, "mid.bin")
	os.WriteFile(src, make([]byte, 128*1024*1024), 0o644)

	fileID := nodeA.SendFile(infoB, src)
	if fileID == 0 {
		t.Fatal("SendFile 返回 0")
	}
	offer := waitEvent(t, nodeB, EvFileOfferIn, 5*time.Second)
	if _, ok := nodeB.AcceptFile(offer.FileID, cfgB.ReceiveDir); !ok {
		t.Fatal("AcceptFile 应成功")
	}
	// 等首个进度事件（传输已进行中），再取消
	waitEvent(t, nodeB, EvFileProgress, 5*time.Second)
	nodeA.CancelSendFile(fileID)

	// 轮询双方事件直到都收到取消（上限 10 秒）
	deadline := time.Now().Add(10 * time.Second)
	var aReason, bReason string
	aCancel, bCancel := false, false
	for time.Now().Before(deadline) && !(aCancel && bCancel) {
		ea := []Event{}
		nodeA.Events().Poll(&ea)
		for _, e := range ea {
			if e.FileID == fileID && e.Type == EvTransferCancel {
				aCancel, aReason = true, e.Reason
			}
		}
		eb := []Event{}
		nodeB.Events().Poll(&eb)
		for _, e := range eb {
			if e.FileID == fileID && e.Type == EvTransferCancel {
				bCancel, bReason = true, e.Reason
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !aCancel || !bCancel {
		t.Fatalf("取消事件未全部到达: A=%v(%q) B=%v(%q)", aCancel, aReason, bCancel, bReason)
	}
	if aReason != "已取消" {
		t.Fatalf("A 取消原因不符: %q", aReason)
	}
	if bReason != "对端已取消" {
		t.Fatalf("B 取消原因不符（应为「对端已取消」）: %q", bReason)
	}
	// 预分配的半截文件应已被删除
	if _, err := os.Stat(filepath.Join(cfgB.ReceiveDir, "mid.bin")); err == nil {
		t.Fatal("取消后预分配文件未删除")
	}
	t.Logf("传输中取消验证通过: fileId=%d", fileID)
}

// TestSelfPeerFilter 验证朋友列表排除自己：
// 多网卡机器上自己的广播可能以另一块网卡的 IP 环回，只比对 PreferredIP 会把自己注册成朋友。
func TestSelfPeerFilter(t *testing.T) {
	// Discovery.isSelfIP：比对全部本机 IP，不只 PreferredIP
	d := &Discovery{self: LocalInfo{IPs: []string{"192.168.1.5", "192.168.1.6", "172.16.0.1"}, PreferredIP: "192.168.1.5"}}
	if !d.isSelfIP("192.168.1.5") {
		t.Fatal("PreferredIP 应识别为自己")
	}
	if !d.isSelfIP("192.168.1.6") {
		t.Fatal("本机非首选网卡 IP 应识别为自己（环回广播场景）")
	}
	if d.isSelfIP("192.168.2.7") {
		t.Fatal("其它机器 IP 不应识别为自己")
	}
	if d.isSelfIP("") {
		t.Fatal("空 IP 不应识别为自己")
	}

	// Node.isSelfPeer：本机 IP + 本机服务端口 = 自己实例（兜底过滤误注册）
	// 多网卡机器：本机有 192.168.1.5（首选）与 192.168.1.6 两块网卡
	n := &Node{cfg: Config{ServicePort: 6518}, self: LocalInfo{IPs: []string{"192.168.1.5", "192.168.1.6"}, PreferredIP: "192.168.1.5"}}
	selfPeer := Peer{Key: "192.168.1.5:6518", Name: "me", IP: "192.168.1.5", Port: 6518}
	otherNic := Peer{Key: "192.168.1.6:6518", Name: "me", IP: "192.168.1.6", Port: 6518} // 本机另一网卡 + 同服务端口
	otherPort := Peer{Key: "192.168.1.5:7000", Name: "local2", IP: "192.168.1.5", Port: 7000} // 本机另一实例（端口自动避让）
	remote := Peer{Key: "192.168.2.7:6518", Name: "remote", IP: "192.168.2.7", Port: 6518}
	if !n.isSelfPeer(selfPeer) {
		t.Fatal("自己实例应被识别")
	}
	if !n.isSelfPeer(otherNic) {
		t.Fatal("本机其它网卡 IP + 同服务端口应识别为自己（环回注册场景）")
	}
	if n.isSelfPeer(otherPort) {
		t.Fatal("同机不同端口的另一实例不应被过滤")
	}
	if n.isSelfPeer(remote) {
		t.Fatal("远程朋友不应被过滤")
	}
}