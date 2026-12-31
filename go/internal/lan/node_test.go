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
// 主判据按 MAC（对端声称的 MAC 属于本机全部网卡 + 同服务端口 => 自己实例），
// 不依赖 IP（IP 会变、名称可能重复）；对端无 MAC（旧版）时回退按本机 IP 识别。
func TestSelfPeerFilter(t *testing.T) {
	// Discovery.isSelfMAC：比对全部本机网卡 MAC（不只首选）
	d := &Discovery{self: LocalInfo{MACs: []string{"aa:11:22:33:44:55", "bb:11:22:33:44:55"}}}
	if !d.isSelfMAC("aa:11:22:33:44:55") {
		t.Fatal("本机网卡 MAC 应识别为自己")
	}
	if !d.isSelfMAC("bb:11:22:33:44:55") {
		t.Fatal("本机另一网卡 MAC 应识别为自己（环回广播场景）")
	}
	if !d.isSelfMAC("AA:11:22:33:44:55") {
		t.Fatal("MAC 应大小写不敏感")
	}
	if d.isSelfMAC("cc:11:22:33:44:55") {
		t.Fatal("其它机器 MAC 不应识别为自己")
	}
	if d.isSelfMAC("") {
		t.Fatal("空 MAC 不应识别为自己")
	}

	// Discovery.isSelfIP：兜底判据（本机取不到 MAC 时按全部本机 IP 识别自己）
	d2 := &Discovery{self: LocalInfo{IPs: []string{"192.168.1.5", "192.168.1.6", "172.16.0.1"}, PreferredIP: "192.168.1.5"}}
	if !d2.isSelfIP("192.168.1.6") {
		t.Fatal("本机非首选网卡 IP 应识别为自己（兜底）")
	}
	if d2.isSelfIP("192.168.2.7") {
		t.Fatal("其它机器 IP 不应识别为自己")
	}

	// Node.isSelfPeer：按 MAC 识别自己（主判据）
	// 本机有 aa:11:...（首选网卡）与 bb:11:... 两块网卡，服务端口 6518
	n := &Node{cfg: Config{ServicePort: 6518}, self: LocalInfo{
		MACs: []string{"aa:11:22:33:44:55", "bb:11:22:33:44:55"},
		IPs:  []string{"192.168.1.5", "192.168.1.6"}, PreferredIP: "192.168.1.5",
	}}
	selfPeer := Peer{Key: "192.168.1.5:6518", Name: "me", IP: "192.168.1.5", Port: 6518, MAC: "aa:11:22:33:44:55"}
	otherNic := Peer{Key: "192.168.1.6:6518", Name: "me", IP: "192.168.1.6", Port: 6518, MAC: "bb:11:22:33:44:55"} // 本机另一网卡 MAC + 同服务端口
	sameMacOtherPort := Peer{Key: "192.168.1.5:7000", Name: "local2", IP: "192.168.1.5", Port: 7000, MAC: "aa:11:22:33:44:55"} // 同机多开（端口自动避让）
	remote := Peer{Key: "192.168.2.7:6518", Name: "remote", IP: "192.168.2.7", Port: 6518, MAC: "cc:11:22:33:44:55"}
	if !n.isSelfPeer(selfPeer) {
		t.Fatal("自己实例应被识别（MAC 匹配）")
	}
	if !n.isSelfPeer(otherNic) {
		t.Fatal("本机另一网卡 MAC 应识别为自己（环回注册场景）")
	}
	// 同机多开（端口自动避让）也排除：共享发现端口彼此环回，留着会让列表出现「另一个我」
	if !n.isSelfPeer(sameMacOtherPort) {
		t.Fatal("同机多开的另一实例应被排除（同 MAC、不同端口）")
	}
	if n.isSelfPeer(remote) {
		t.Fatal("远程朋友不应被过滤")
	}
	// 兜底：对端无 MAC（旧版节点）时按本机 IP 识别自己
	noMacSelf := Peer{Key: "192.168.1.6:6518", Name: "me", IP: "192.168.1.6", Port: 6518}
	if !n.isSelfPeer(noMacSelf) {
		t.Fatal("无 MAC 的旧版对端应按本机 IP 兜底识别（环回注册场景）")
	}
	noMacOther := Peer{Key: "192.168.2.7:6518", Name: "remote", IP: "192.168.2.7", Port: 6518}
	if n.isSelfPeer(noMacOther) {
		t.Fatal("无 MAC 的远程朋友不应被兜底过滤")
	}
}

// TestDiscMACCompat 验证发现包 MAC 字段：
// 新版包带 MAC 往返一致；旧版包（无 MAC 尾字段）新版仍能解码（MAC 为空）——保持字节级兼容。
func TestDiscMACCompat(t *testing.T) {
	// 新版包带 MAC：编码后解码应一致
	p := DiscPacket{Cmd: DiscAnnounce, Name: "pcA", Host: "pcA", IP: "192.168.1.10", Port: 6518, OS: 0, Seq: 7, MAC: "aa:bb:cc:dd:ee:ff"}
	b := EncodeDisc(p)
	got, ok := DecodeDisc(b)
	if !ok {
		t.Fatal("带 MAC 的包解码失败")
	}
	if got.MAC != p.MAC {
		t.Fatalf("MAC 往返不符: got %q", got.MAC)
	}
	if got.Name != p.Name || got.IP != p.IP || got.Port != p.Port || got.Seq != p.Seq {
		t.Fatal("其它字段往返不符")
	}
	// 旧版包（无 MAC 尾字段）：新版应能解码、MAC 为空
	old := EncodeDisc(DiscPacket{Cmd: DiscWho, Name: "pcB", Host: "pcB", IP: "192.168.1.11", Port: 6518, OS: 1, Seq: 3})
	got2, ok := DecodeDisc(old)
	if !ok {
		t.Fatal("旧版包（无 MAC）解码失败")
	}
	if got2.MAC != "" {
		t.Fatalf("旧版包 MAC 应为空: got %q", got2.MAC)
	}
	if got2.Name != "pcB" || got2.IP != "192.168.1.11" {
		t.Fatal("旧版包其它字段不符")
	}
	// 多余尾部字节：应容错忽略，不影响解码（MAC 字段本身正常读出）
	tail := append(EncodeDisc(DiscPacket{Cmd: DiscAnnounce, Name: "pcC", Host: "pcC", IP: "192.168.1.12", Port: 6518, OS: 0, Seq: 1, MAC: "aa:bb:cc:dd:ee:ff"}), 0x00)
	got3, ok := DecodeDisc(tail)
	if !ok {
		t.Fatal("带多余尾部的包解码失败")
	}
	if got3.MAC != "aa:bb:cc:dd:ee:ff" || got3.Name != "pcC" || got3.IP != "192.168.1.12" {
		t.Fatalf("多余尾部不应影响解码: MAC=%q Name=%q IP=%q", got3.MAC, got3.Name, got3.IP)
	}
}

// TestMACMerge 验证 PeerRegistry 按 MAC 合并：
// 同一台机器换 IP（DHCP）后 key 变化但 MAC 不变——合并为一条，不出现重复条目。
func TestMACMerge(t *testing.T) {
	r := NewPeerRegistry()
	// 首次加入：192.168.1.10:6518，MAC aa:...
	r.Upsert(Peer{Key: "192.168.1.10:6518", Name: "pcA", IP: "192.168.1.10", Port: 6518, MAC: "aa:bb:cc:dd:ee:ff"})
	// 同一台机器换 IP：192.168.1.20:6518，MAC 相同 → 旧条目合并移除，只剩一条
	r.Upsert(Peer{Key: "192.168.1.20:6518", Name: "pcA", IP: "192.168.1.20", Port: 6518, MAC: "aa:bb:cc:dd:ee:ff"})
	if r.Count() != 1 {
		t.Fatalf("同 MAC 换 IP 应合并为一条: got %d", r.Count())
	}
	if _, ok := r.Get("192.168.1.10:6518"); ok {
		t.Fatal("旧 IP 条目应被移除")
	}
	if p, ok := r.Get("192.168.1.20:6518"); !ok || p.IP != "192.168.1.20" {
		t.Fatal("应保留最新 IP 条目")
	}
	// MAC 为空（旧版节点）不参与合并：不同 key 应各自保留
	r.Upsert(Peer{Key: "192.168.1.30:6518", Name: "pcOld", IP: "192.168.1.30", Port: 6518})
	r.Upsert(Peer{Key: "192.168.1.31:6518", Name: "pcOld", IP: "192.168.1.31", Port: 6518})
	if r.Count() != 3 {
		t.Fatalf("无 MAC 节点不应合并: got %d", r.Count())
	}
	// 不同 MAC 不合并
	r.Upsert(Peer{Key: "192.168.1.40:6518", Name: "pcD", IP: "192.168.1.40", Port: 6518, MAC: "cc:cc:cc:cc:cc:cc"})
	if r.Count() != 4 {
		t.Fatalf("不同 MAC 不应合并: got %d", r.Count())
	}
	// 同 MAC 换服务端口（同机多开、端口自动避让）：合并为一条，不留「另一个我」
	r.Upsert(Peer{Key: "192.168.1.10:7000", Name: "pcA", IP: "192.168.1.10", Port: 7000, MAC: "aa:bb:cc:dd:ee:ff"})
	if r.Count() != 4 {
		t.Fatalf("同 MAC 换端口应合并为一条: got %d", r.Count())
	}
	if _, ok := r.Get("192.168.1.10:6518"); ok {
		t.Fatal("同 MAC 的旧端口条目应被移除")
	}
	if p, ok := r.Get("192.168.1.10:7000"); !ok || p.Port != 7000 {
		t.Fatal("应保留最新端口条目")
	}
}

// TestPrefMACNotFirstNIC 回归测试：macOS 上 Thunderbolt 网桥（anpi*）、bridge* 等
// 虚拟网卡排在物理网卡前面，GetLocalInfo 的 MACs[0] 会是虚拟网卡的 MAC，
// 而真正收发数据的物理网卡（带 IPv4 的那块）MAC 不同。
// 发现包必须携带「收发网卡」的 MAC（PrefMAC），否则对端按 MAC 认自己时认不出来，
// 把自己注册成朋友 —— 即「朋友列表里出现自己」。
func TestPrefMACNotFirstNIC(t *testing.T) {
	// 模拟本机：虚拟网卡 anpi1（无 IPv4）在前，物理网卡 en0（有 IPv4）在后
	info := LocalInfo{
		ComputerName: "myMac", HostName: "myMac.local",
		IPs:         []string{"192.168.1.112"},
		PreferredIP: "192.168.1.112",
		MACs:        []string{"b2:7c:31:33:aa:6a", "60:3e:5f:35:9a:3f"},
		PrefMAC:     "60:3e:5f:35:9a:3f", // 带 IPv4 的 en0
	}
	got := primaryMAC(info)
	if got != "60:3e:5f:35:9a:3f" {
		t.Fatalf("发现包应携带收发网卡的 MAC，got %q（MACs[0]=%q 是虚拟网卡）", got, info.MACs[0])
	}
	// 发现包解码后 MAC 一致（对端据此认出自己）
	p := DiscPacket{Cmd: DiscAnnounce, Name: info.ComputerName, Host: info.HostName,
		IP: info.PreferredIP, Port: 41232, OS: 1, Seq: 1, MAC: got}
	back, ok := DecodeDisc(EncodeDisc(p))
	if !ok || back.MAC != got {
		t.Fatalf("MAC 往返不符: ok=%v mac=%q", ok, back.MAC)
	}
	// 对端看到这条包时应认出是自己（本机全部网卡 MAC 都算自己）
	peerOnOtherSide := Peer{Key: "192.168.1.112:41232", Name: info.ComputerName,
		IP: info.PreferredIP, Port: 41232, MAC: back.MAC}
	self := LocalInfo{MACs: info.MACs, PreferredIP: info.PreferredIP}
	d := &Discovery{self: self}
	if !d.isSelfMAC(peerOnOtherSide.MAC) {
		t.Fatal("对端应按本机网卡 MAC 认出自己（否则朋友列表出现自己）")
	}
	// 无带 IPv4 网卡时退回 MACs[0]（少数环境）
	info2 := LocalInfo{MACs: []string{"aa:bb:cc:dd:ee:ff"}}
	if primaryMAC(info2) != "aa:bb:cc:dd:ee:ff" {
		t.Fatal("无 PrefMAC 时应退回第一块有效网卡 MAC")
	}
	// 完全无网卡 MAC：为空（旧版兼容，对端按 IP 兜底识别）
	if primaryMAC(LocalInfo{}) != "" {
		t.Fatal("无 MAC 时应为空")
	}
}
// TestDiscoverySharedPort 验证发现端口共享绑定：
// 发现端口固定不随 HTTP/TCP 顺延，同机多实例（端口顺延后的第二个实例）仍能绑定
// 同一发现端口，不会因端口被占而掉出局域网发现频道（否则朋友列表为空）。
func TestDiscoverySharedPort(t *testing.T) {
	const port = 42199
	c1, err := listenUDPReuse(port)
	if err != nil {
		t.Skipf("UDP 端口 %d 被占用，跳过: %v", port, err)
	}
	defer c1.Close()
	c2, err := listenUDPReuse(port)
	if err != nil {
		t.Fatalf("第二个实例共享发现端口 %d 绑定失败: %v", port, err)
	}
	c2.Close()
}
