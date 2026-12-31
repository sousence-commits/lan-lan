package lan

// Discovery.go — UDP 发现实现（对应 C++ 版 Discovery.cpp）
// 启动即广播 ANNOUNCE + WHO 探测；心跳保活；超时判离线；收到 EXIT 立即移除。
// 与 C++ 版保持字节级兼容（新旧版本可互通）。

import (
	"net"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type Discovery struct {
	cfg     Config
	self    LocalInfo
	reg     *PeerRegistry
	ev      *EventQueue
	conn    *net.UDPConn
	seq     atomic.Uint32
	running atomic.Bool
	stopCh  chan struct{}
	once    sync.Once
}

func NewDiscovery(cfg Config, self LocalInfo, reg *PeerRegistry, ev *EventQueue) *Discovery {
	return &Discovery{cfg: cfg, self: self, reg: reg, ev: ev, stopCh: make(chan struct{})}
}

func (d *Discovery) displayName() string {
	if d.cfg.DisplayName != "" {
		return d.cfg.DisplayName
	}
	return d.self.ComputerName
}

func (d *Discovery) buildOwn(cmd uint8) DiscPacket {
	return DiscPacket{
		Cmd:  cmd,
		Name: d.displayName(),
		Host: d.self.HostName,
		IP:   d.self.PreferredIP,
		Port: d.cfg.ServicePort,
		OS:   uint8(PlatformID()),
		Seq:  d.seq.Add(1) - 1,
		MAC:  primaryMAC(d.self),
	}
}

// primaryMAC 本机首选网卡 MAC（供发现包携带，识别同一台机器用；无 MAC 时为空）。
// 必须是「与实际收发数据的网卡一致」的 MAC —— 用 GetLocalInfo 算好的 PrefMAC。
// 不能退回 MACs[0]：macOS 上虚拟网卡（Thunderbolt 网桥 anpi*、bridge* 等）排在
// 物理网卡前面，MACs[0] 会是另一块网卡的 MAC，对端按 MAC 认自己时会认不出来，
// 于是把自己注册成朋友（朋友列表里出现自己）。
func primaryMAC(self LocalInfo) string {
	if self.PrefMAC != "" {
		return self.PrefMAC
	}
	if len(self.MACs) == 0 {
		return ""
	}
	return self.MACs[0]
}

// sendPacket 发一个发现包到 dstIp:dstPort
func (d *Discovery) sendPacket(cmd uint8, dstIP string, dstPort uint16) {
	if d.conn == nil {
		return
	}
	p := d.buildOwn(cmd)
	buf := EncodeDisc(p)
	addr := &net.UDPAddr{IP: net.ParseIP(dstIP), Port: int(dstPort)}
	if addr.IP == nil {
		return
	}
	_, err := d.conn.WriteToUDP(buf, addr)
	// 尽力而为：广播包丢失无所谓，心跳会补
	_ = err
}

// probe 向广播发 WHO，触发现存节点回 HERE
func (d *Discovery) probe() {
	d.sendPacket(DiscWho, "255.255.255.255", d.cfg.DiscPort)
	for _, ip := range d.self.IPs {
		d.sendPacket(DiscWho, SubnetBroadcast(ip), d.cfg.DiscPort)
	}
}

// Start 绑定发现端口并起接收循环
func (d *Discovery) Start() error {
	if d.running.Load() {
		return nil
	}
	// 共享绑定：发现端口固定不随 HTTP/TCP 顺延，同机多实例靠 SO_REUSEPORT/SO_REUSEADDR
	// 共享同一发现端口，避免顺延后的实例掉出局域网发现频道（朋友列表为空）
	conn, err := listenUDPReuse(int(d.cfg.DiscPort))
	if err != nil {
		d.ev.Push(Event{Type: EvLog, Text: "发现: 绑定端口 " + strconv.Itoa(int(d.cfg.DiscPort)) + " 失败: " + err.Error()})
		return err
	}
	d.conn = conn
	// SO_BROADCAST：允许发广播（失败只记日志，单播仍能工作）
	if err := setBroadcast(conn); err != nil {
		d.ev.Push(Event{Type: EvLog, Text: "发现: 设置广播选项失败: " + err.Error()})
	}
	d.running.Store(true)
	go d.run()
	// 启动即广播 ANNOUNCE + 主动 WHO 探测
	d.sendPacket(DiscAnnounce, "255.255.255.255", d.cfg.DiscPort)
	d.probe()
	return nil
}

// Stop 发 EXIT 通知他人我离线，关闭 socket
func (d *Discovery) Stop() {
	if !d.running.Swap(false) {
		return
	}
	d.sendPacket(DiscExit, "255.255.255.255", d.cfg.DiscPort)
	d.once.Do(func() { close(d.stopCh) })
	if d.conn != nil {
		d.conn.Close() // 唤醒阻塞的 ReadFromUDP
		d.conn = nil
	}
}

func (d *Discovery) run() {
	hb := time.Duration(d.cfg.HeartbeatSec) * time.Second
	reap := time.Duration(d.cfg.PeerTimeoutSec) * time.Second
	if hb <= 0 {
		hb = 5 * time.Second
	}
	if reap <= 0 {
		reap = 20 * time.Second
	}
	var lastAnnounce time.Time
	var lastReap = time.Now()
	// 超时清理按固定 1 秒节拍检查：原来检查间隔 = PeerTimeoutSec，
	// 最坏要等 2 倍超时时长才判离线（关掉窗口后对端四十几秒才变灰）
	reapTick := time.Second
	buf := make([]byte, 2048)

	for d.running.Load() {
		now := time.Now()
		// 心跳
		if now.Sub(lastAnnounce) >= hb {
			d.sendPacket(DiscAnnounce, "255.255.255.255", d.cfg.DiscPort)
			for _, ip := range d.self.IPs {
				d.sendPacket(DiscAnnounce, SubnetBroadcast(ip), d.cfg.DiscPort)
			}
			lastAnnounce = now
		}
		// 超时清理
		if now.Sub(lastReap) >= reapTick {
			dead := d.reg.ReapOffline(reap.Milliseconds())
			for _, k := range dead {
				if p, ok := d.reg.Get(k); ok {
					d.ev.Push(Event{Type: EvPeerLeave, PeerID: k, PeerName: p.Name, PeerIP: p.IP})
				}
			}
			lastReap = now
		}
		// 接收（1 秒读超时，便于检查停止标志）
		if d.conn == nil {
			time.Sleep(100 * time.Millisecond)
			continue
		}
		_ = d.conn.SetReadDeadline(now.Add(time.Second))
		n, src, err := d.conn.ReadFromUDP(buf)
		if err != nil {
			if !d.running.Load() {
				break
			}
			continue // 超时或瞬时错误，继续循环检查定时
		}
		p, ok := DecodeDisc(buf[:n])
		if !ok {
			continue
		}
		// 防呆：对端声称的 MAC 属于本机全部网卡（含虚拟网卡）=> 是本机广播被环回。
		// macOS 上 Thunderbolt 网桥（anpi*）、bridge* 等虚拟网卡排在物理网卡前面，
		// 广播可能以另一块网卡的 MAC/IP 作为源地址回来；同机多实例（端口自动避让）
		// 也共享发现端口彼此环回。按 MAC 识别自己，不依赖 IP 与端口
		//（IP 会变、名称可能重复），不注册为朋友。
		if p.MAC != "" && d.isSelfMAC(p.MAC) {
			continue
		}
		// 兜底：本机取不到 MAC（或对端旧版无 MAC）时，按本机 IP + 服务端口识别自己
		if d.isSelfIP(p.IP) && p.Port == d.cfg.ServicePort && p.Name == d.displayName() {
			continue
		}
		key := p.IP + ":" + strconv.Itoa(int(p.Port))

		switch p.Cmd {
		case DiscAnnounce, DiscHere:
			prev, had := d.reg.Get(key)
			wasOffline := had && !prev.Online
			isNew := !had
			np := Peer{
				Key: key, Name: p.Name, Host: p.Host,
				IP: orDefault(p.IP, srcIP(src)),
				Port: p.Port, OS: p.OS, Online: true,
				MAC: p.MAC,
			}
			d.reg.Upsert(np)
			if isNew || wasOffline {
				d.ev.Push(Event{Type: EvPeerJoin, PeerID: key, PeerName: p.Name, PeerIP: np.IP, Status: p.OS})
			}
			// 对 ANNOUNCE 回 ANSWER（冗余应答；发现端口全网统一，回发现端口才能被收到）
			if p.Cmd == DiscAnnounce {
				d.sendPacket(DiscAnswer, orDefault(p.IP, srcIP(src)), d.cfg.DiscPort)
			}
		case DiscWho:
			// 有人探测，回 HERE（单播到对方的发现端口；广播被 AP 隔离时靠这条兜底）
			d.sendPacket(DiscHere, srcIP(src), d.cfg.DiscPort)
		case DiscExit:
			// 对方主动下线：标记离线而不是从注册表删除——保留条目让前端显示灰色「离线」，
			// 聊天记录（按 peerKey 存本地库）仍然能点开查看，只是不能再发消息
			d.reg.MarkOffline(key)
			d.ev.Push(Event{Type: EvPeerLeave, PeerID: key, PeerName: p.Name, PeerIP: p.IP})
		}
	}
}

// isSelfMAC mac 是否属于本机（含所有网卡，不只 PreferredIP——macOS 上 Thunderbolt
// 网桥 anpi*、bridge* 等虚拟网卡排在物理网卡前面，自己的广播可能以另一块网卡的
// MAC/IP 作为源地址回来；只比对首选网卡会把自己注册成朋友，即「朋友列表里出现自己」）。
// 这是识别自己的主判据：MAC 不随 IP 变化、也不与别人重复（相对名称而言）
func (d *Discovery) isSelfMAC(mac string) bool {
	if mac == "" {
		return false
	}
	mac = strings.ToLower(strings.TrimSpace(mac))
	for _, m := range d.self.MACs {
		if strings.ToLower(m) == mac {
			return true
		}
	}
	return false
}

// isSelfIP ip 是否属于本机（兜底判据：本机取不到 MAC 时按全部本机 IP 识别自己）
func (d *Discovery) isSelfIP(ip string) bool {
	if ip == "" {
		return false
	}
	if ip == d.self.PreferredIP {
		return true
	}
	for _, s := range d.self.IPs {
		if s == ip {
			return true
		}
	}
	return false
}

func srcIP(a *net.UDPAddr) string {
	if a == nil {
		return ""
	}
	return a.IP.String()
}

func orDefault(s, fallback string) string {
	if s != "" {
		return s
	}
	return fallback
}