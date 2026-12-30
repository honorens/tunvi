package windows

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"github.com/honorens/tunvi/internal/vpn"
	"github.com/honorens/tunvi/internal/vpn/engine"
	"github.com/honorens/tunvi/internal/vpn/probe"
	win "golang.org/x/sys/windows"
)

type nativeTunnel struct {
	journal nativeJournal
	dns     netip.Addr
}

// Packet ownership is split from adapter ownership: engine.Close drains
// packet and transport workers, but must leave the adapter intact for native
// rollback under WFP protection.
type observedPackets struct {
	ctx   context.Context
	stop  context.CancelFunc
	s     *Session
	probe probe.DNS
}

func (p *observedPackets) Close() error {
	p.stop()
	return nil
}

func (p *observedPackets) ReadPacket(buf []byte) (int, error) {
	for p.ctx.Err() == nil {
		n, err := p.s.ReadPacket(buf)
		if !errors.Is(err, ErrWouldBlock) {
			if err == nil {
				p.probe.Outgoing(buf[:n])
			}
			return n, err
		}
		if err := p.s.WaitReadable(p.ctx); err != nil {
			return 0, err
		}
	}
	return 0, p.ctx.Err()
}

func (p *observedPackets) WritePacket(buf []byte) error {
	if err := p.ctx.Err(); err != nil {
		return err
	}
	err := p.s.WritePacket(buf)
	if errors.Is(err, ErrWouldBlock) {
		return nil // Saturation drops datagrams; do not report them to the probe.
	}
	if err == nil {
		p.probe.Incoming(buf)
	}
	return err
}

// lockdown is the kill switch between two attempts of one request.
type lockdown struct {
	server   netip.AddrPort // valid once a tunnel to it has worked
	firewall win.Handle
}

func (l *lockdown) close() error {
	err := closeFirewall(l.firewall)
	l.firewall = 0
	return err
}

// run connects, and with the kill switch connects again until the request is
// canceled. In between, the lockdown takes over before the firewall of the
// tunnel is gone, and leaves after the next one is there.
func (n nativeTunnel) run(ctx context.Context, id attemptID, req vpn.Request, publish reportState) vpn.Code {
	var lock lockdown
	for pause := firstPause; ; pause = min(2*pause, lastPause) {
		begin := time.Now()
		code := n.connect(ctx, id, req, publish, &lock)
		if lock.firewall == 0 || ctx.Err() != nil || code == vpn.CodeCleanupFailed {
			if lock.close() != nil {
				code = vpn.CodeCleanupFailed
			}
			return code
		}
		publish(vpn.Reconnecting, nil)
		if time.Since(begin) > time.Minute {
			pause = firstPause // it had worked for a while
		}
		select {
		case <-ctx.Done():
		case <-time.After(pause):
		}
	}
}

func (n nativeTunnel) connect(ctx context.Context, id attemptID, req vpn.Request, publish reportState, lock *lockdown) (code vpn.Code) {
	start, cancelStart := context.WithTimeout(ctx, 35*time.Second)
	defer cancelStart()
	if req.Policy != vpn.Strict || preflightPolicy() != nil {
		return vpn.CodeUnsupported
	}
	// This is the only DNS bootstrap. The resolver runs before the first
	// mutation. Behind the lockdown the address stays pinned.
	var ips []netip.Addr
	if lock.server.IsValid() {
		ips = []netip.Addr{lock.server.Addr()}
	} else {
		var err error
		if ips, err = net.DefaultResolver.LookupNetIP(start, "ip4", req.Profile.Host()+"."); err != nil {
			return vpn.CodeConnectFailed
		}
	}
	var endpoint netip.Addr
	var physical linkBinding
	for _, ip := range ips {
		ip = ip.Unmap()
		if !publicEndpoint(ip) || ip == n.dns {
			continue
		}
		link, err := selectLink(ip, 0)
		if err == nil {
			endpoint, physical = ip, link
			break
		}
	}
	if !endpoint.IsValid() || start.Err() != nil {
		return vpn.CodeConnectFailed
	}
	target := netip.AddrPortFrom(endpoint, req.Profile.Port())
	// Fail before making system changes when the pinned endpoint cannot
	// even be reached. This is just TCP reachability, never VPN health.
	preflight, stop := context.WithTimeout(start, 5*time.Second)
	conn, err := physical.dial(preflight, "tcp4", target)
	stop()
	if err != nil {
		return vpn.CodeConnectFailed
	}
	_ = conn.Close()
	if start.Err() != nil || n.journal.reconcile() != nil {
		return vpn.CodeConnectFailed
	}
	if err := n.journal.record(id, win.GUID{}, 0, n.dns); err != nil {
		return vpn.CodeCleanupFailed // A partially committed intent is ambiguous.
	}

	var (
		s      *Session
		wfp    win.Handle
		tunnel *engine.Engine
		policy *adapterPolicy
		watch  *routeWatch
	)
	defer func() {
		var cleanup error
		if lock.server.IsValid() && ctx.Err() == nil {
			publish(vpn.Reconnecting, nil)
			if lock.firewall == 0 {
				var err error
				if lock.firewall, err = installLockdown(lock.server); err != nil {
					cleanup = errors.Join(cleanup, lock.close())
				}
			}
		} else {
			publish(vpn.Disconnecting, nil)
		}
		if watch != nil {
			cleanup = errors.Join(cleanup, watch.close())
		}
		if tunnel != nil {
			// The engine may report a previous data-plane failure, but
			// its Close always waits for it to stop. It owns no OS state.
			_ = tunnel.Close()
		}
		if policy != nil {
			cleanup = errors.Join(cleanup, policy.rollback())
		}
		if s != nil {
			cleanup = errors.Join(cleanup, s.Close())
		} else if opened.Load() {
			cleanup = errors.Join(cleanup, errPolicy)
		}
		cleanup = errors.Join(cleanup, closeFirewall(wfp))
		if cleanup == nil {
			cleanup = n.journal.clear()
		}
		if cleanup != nil {
			code = vpn.CodeCleanupFailed
		}
	}()

	s, err = Open()
	if err != nil {
		return vpn.CodeConnectFailed
	}
	if4, if6, err := waitForInterfaces(start, s.LUID())
	if err != nil {
		return vpn.CodeConnectFailed
	}
	baseline, err := s.NetworkSnapshot()
	if err != nil || len(baseline.DNSServers) != 0 || start.Err() != nil {
		return vpn.CodeConnectFailed
	}
	if err := n.journal.record(id, baseline.GUID, baseline.LUID, n.dns); err != nil {
		return vpn.CodeConnectFailed
	}
	policy = &adapterPolicy{s: s, guid: baseline.GUID, dns: n.dns}
	if if4.NlMtu < 576 || if4.NlMtu > MaxPacketSize ||
		physical.luid == s.LUID() || policy.exactAdapter() != nil {
		return vpn.CodeUnsupported
	}
	policy.ipv6 = if6.InterfaceIndex != 0
	wfp, err = installFirewall(s.LUID(), if4.InterfaceIndex, if6.InterfaceIndex, physical, target, n.dns)
	if err != nil || start.Err() != nil || lock.close() != nil {
		return vpn.CodeConnectFailed
	}
	packetCtx, stopPackets := context.WithCancel(ctx)
	packets := &observedPackets{ctx: packetCtx, stop: stopPackets, s: s}
	defer stopPackets()
	tunnel, err = engine.Start(ctx, engine.Options{
		Profile: req.Profile, Endpoint: endpoint, Packets: packets, MTU: int(if4.NlMtu),
		DialStream: func(ctx context.Context) (net.Conn, error) { return physical.dial(ctx, "tcp4", target) },
	})
	if err != nil || start.Err() != nil {
		return vpn.CodeConnectFailed
	}
	if policy.apply(start) != nil {
		return vpn.CodeConnectFailed
	}
	// CreateUnicastIpAddressEntry may return while DAD is still pending;
	// registering before those notifications arrive would invalidate every
	// startup and verifying before Preferred would report a false failure.
	if !waitForPolicy(start, policy) {
		return vpn.CodeConnectFailed
	}
	watch, err = watchRoutes()
	if err != nil {
		return vpn.CodeConnectFailed
	}
	dns := netip.AddrPortFrom(n.dns, 53)
	check := func(ctx context.Context) bool {
		if watch.changed.Load() || !policy.verify() {
			return false
		}
		tun, err := selectLink(n.dns, 0)
		if err != nil || tun.luid != s.LUID() || tun.source != tun4Addr || tun.guid != baseline.GUID {
			return false
		}
		if err := packets.probe.Check(ctx, dns, func(ctx context.Context, addr netip.AddrPort) (net.Conn, error) {
			return tun.dial(ctx, "udp4", addr)
		}); err != nil {
			return false
		}
		select {
		case <-tunnel.Done():
			return false
		default:
			return ctx.Err() == nil && !watch.changed.Load() && policy.verify()
		}
	}

	works := func(ctx context.Context) bool {
		watch.rearm()
		link, err := selectLink(endpoint, physical.index)
		return err == nil && link == physical && check(ctx)
	}
	// Networks change all the time: an address lease is renewed, Wi-Fi drops
	// for a moment. The firewall keeps all traffic in the tunnel meanwhile, so
	// it is safe to wait until the same physical link works again.
	settled := func(ctx context.Context) bool {
		for ctx.Err() == nil {
			if works(ctx) {
				return true
			}
			select {
			case <-ctx.Done():
			case <-tunnel.Done():
				return false
			case <-time.After(retryPause):
			}
		}
		return false
	}

	// No health is published for a successful Wintun, engine, route or
	// transport open alone. The DNS exchange must be observed on both sides
	// of the actual Wintun ring and received on a VPN-bound UDP socket.
	if !settled(start) {
		return vpn.CodeProbeFailed
	}
	cancelStart()
	if req.KillSwitch {
		lock.server = target
	}
	publishHealthy := func() {
		expires := time.Now().Add(checkPeriod + 5*time.Second)
		publish(vpn.Connected, func() bool {
			select {
			case <-tunnel.Done():
				return false
			default:
				return !watch.changed.Load() && time.Now().Before(expires)
			}
		})
	}
	publishHealthy()
	ticker := time.NewTicker(checkPeriod)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return vpn.CodeOK
		case <-tunnel.Done():
			return vpn.CodeConnectFailed
		case <-watch.event:
		case <-ticker.C:
		}
		if works(ctx) {
			publishHealthy()
			continue
		}
		publish(vpn.Reconnecting, nil)
		recovery, stop := context.WithTimeout(ctx, recoveryTime)
		ok := settled(recovery)
		stop()
		if !ok {
			return vpn.CodeProbeFailed
		}
		publishHealthy()
	}
}

const (
	checkPeriod  = 10 * time.Second
	recoveryTime = 45 * time.Second
	retryPause   = 500 * time.Millisecond

	firstPause = time.Second
	lastPause  = 30 * time.Second
)

// waitForInterfaces returns the IP settings of a new adapter, which Windows
// adds a moment later. IPv6 may be turned off on this computer; its row then
// stays empty, and the firewall blocks IPv6 altogether.
func waitForInterfaces(ctx context.Context, luid uint64) (if4, if6 win.MibIpInterfaceRow, err error) {
	const limit4, limit6 = 10 * time.Second, 3 * time.Second
	for begin := time.Now(); ; {
		if4 = win.MibIpInterfaceRow{Family: win.AF_INET, InterfaceLuid: luid}
		if6 = win.MibIpInterfaceRow{Family: win.AF_INET6, InterfaceLuid: luid}
		err4, err6 := win.GetIpInterfaceEntry(&if4), win.GetIpInterfaceEntry(&if6)
		if err6 != nil {
			if6 = win.MibIpInterfaceRow{}
		}
		if waited := time.Since(begin); err4 == nil && (err6 == nil || waited > limit6) || waited > limit4 {
			return if4, if6, err4
		}
		select {
		case <-ctx.Done():
			return if4, if6, ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
}

func waitForPolicy(ctx context.Context, p *adapterPolicy) bool {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for ctx.Err() == nil {
		if p.verify() {
			return true
		}
		select {
		case <-ctx.Done():
		case <-ticker.C:
		}
	}
	return false
}

var rejectEndpointPrefixes = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"), netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"), netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"), netip.MustParsePrefix("240.0.0.0/4"),
}

func publicEndpoint(ip netip.Addr) bool {
	if !ip.Is4() || !ip.IsGlobalUnicast() || ip.IsPrivate() {
		return false
	}
	for _, prefix := range rejectEndpointPrefixes {
		if prefix.Contains(ip) {
			return false
		}
	}
	return true
}

type routeWatch struct {
	changed atomic.Bool
	event   chan struct{}
	handles []win.Handle
}

var (
	activeRouteWatch atomic.Pointer[routeWatch]
	routeWatchCB     = syscall.NewCallback(func(_, _, _ uintptr) uintptr {
		if w := activeRouteWatch.Load(); w != nil && !w.changed.Swap(true) {
			select {
			case w.event <- struct{}{}:
			default:
			}
		}
		return 0
	})
)

func watchRoutes() (*routeWatch, error) {
	w := &routeWatch{event: make(chan struct{}, 1)}
	if !activeRouteWatch.CompareAndSwap(nil, w) {
		return nil, errPolicy
	}
	for _, register := range []func(uint16, uintptr, unsafe.Pointer, bool, *win.Handle) error{
		win.NotifyRouteChange2, win.NotifyIpInterfaceChange, win.NotifyUnicastIpAddressChange,
	} {
		var handle win.Handle
		if err := register(win.AF_UNSPEC, routeWatchCB, nil, false, &handle); err != nil {
			return w, err
		}
		w.handles = append(w.handles, handle)
	}
	return w, nil
}

// rearm forgets the changes so far. What they did is checked afterwards.
func (w *routeWatch) rearm() {
	select {
	case <-w.event:
	default:
	}
	w.changed.Store(false)
}

func (w *routeWatch) close() (err error) {
	for _, h := range w.handles {
		err = errors.Join(err, win.CancelMibChangeNotify2(h))
	}
	if err == nil {
		activeRouteWatch.CompareAndSwap(w, nil)
	}
	return err
}
