package lan

// Discovery.go — UDP 发现实现（对应 C++ 版 Discovery.cpp）
// 启动即广播 ANNOUNCE + WHO 探测；心跳保活；超时判离线；收到 EXIT 立即移除。
// 与 C++ 版保持字节级兼容（新旧版本可互通）。

import (
	"net"
	"strconv"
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
	}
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
	addr := &net.UDPAddr{IP: net.IPv4zero, Port: int(d.cfg.DiscPort)}
	conn, err := net.ListenUDP("udp4", addr)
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
		if now.Sub(lastReap) >= reap {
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
		// 忽略自己发出的包（多网卡/虚拟网卡机器：回环包的源 IP 未必是 PreferredIP，须比对全部本机 IP）
		if src != nil && d.isSelfIP(src.IP.String()) {
			continue
		}
		p, ok := DecodeDisc(buf[:n])
		if !ok {
			continue
		}
		// 防呆：自己 IP + 自己服务端口 + 自己名字 => 是本实例的广播被环回，不注册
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
			}
			d.reg.Upsert(np)
			if isNew || wasOffline {
				d.ev.Push(Event{Type: EvPeerJoin, PeerID: key, PeerName: p.Name, PeerIP: np.IP, Status: p.OS})
			}
			// 对 ANNOUNCE 回 ANSWER（与 C++ 版一致：发到对方服务端口，属冗余应答，对方会丢弃）
			if p.Cmd == DiscAnnounce {
				d.sendPacket(DiscAnswer, orDefault(p.IP, srcIP(src)), p.Port)
			}
		case DiscWho:
			// 有人探测，回 HERE（单播，与 C++ 版一致发到对方声明的端口）
			d.sendPacket(DiscHere, srcIP(src), p.Port)
		case DiscExit:
			d.reg.Remove(key)
			d.ev.Push(Event{Type: EvPeerLeave, PeerID: key, PeerName: p.Name, PeerIP: p.IP})
		}
	}
}

// isSelfIP ip 是否属于本机（含所有网卡，不只 PreferredIP——多网卡/虚拟网卡机器
// 上自己的广播可能以另一块网卡的 IP 作为源地址回来，只比对 PreferredIP 会把自己注册成朋友）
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