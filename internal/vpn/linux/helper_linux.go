//go:build linux && !android && (amd64 || arm64)

package linux

import (
	"context"
	"errors"
	"io"
	"net"
	"net/netip"
	"os"
	"reflect"
	"slices"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/godbus/dbus/v5"
	"github.com/vishvananda/netlink"
	"golang.org/x/sys/unix"
)

// RecoverPrivileged is used by a fixed systemd timer, never by polkit or the
// GUI. The lock prevents it from operating on a live helper's session.
func RecoverPrivileged(ctx context.Context) error {
	if os.Geteuid() != 0 || !hostNamespace() {
		return errUnsupported
	}
	if _, err := os.Lstat(planPath); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	lock, err := openLock()
	if errors.Is(err, unix.EWOULDBLOCK) {
		return nil
	}
	if err != nil {
		return err
	}
	defer lock.Close()
	p, err := readPlan()
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	o, err := openPolicy()
	if err != nil {
		return err
	}
	defer o.close()
	o.plan = p
	return o.cleanup(ctx)
}

func (o *policyOwner) cleanup(ctx context.Context) error {
	if o.tun != nil {
		_ = o.tun.Close()
	}
	p := o.plan
	if p.Token == "" {
		return nil // Nothing that can outlive our descriptor was attempted.
	}
	if !p.valid() {
		return errUnsupported
	}
	var cleanupErr error
	for _, owned := range p.rules() {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		rules, err := o.h.RuleList(unix.AF_INET)
		if err != nil {
			cleanupErr = errors.Join(cleanupErr, err)
			continue
		}
		for _, rule := range rules {
			if reflect.DeepEqual(rule, owned) {
				cleanupErr = errors.Join(cleanupErr, o.h.RuleDel(&owned))
			} else if rule.Table == owned.Table {
				// Never change an object that isn't identical to our record.
				cleanupErr = errors.Join(cleanupErr, errUnsupported)
			}
		}
	}
	for _, table := range []int{p.relayTable(), p.captureTable()} {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		routes, err := getRoutes(o.h, table)
		if err != nil {
			cleanupErr = errors.Join(cleanupErr, err)
			continue
		}
		for _, route := range routes {
			if slices.ContainsFunc(p.routes(), func(r netlink.Route) bool { return routeEqual(route, r) }) {
				cleanupErr = errors.Join(cleanupErr, o.h.RouteDel(&route))
			} else {
				cleanupErr = errors.Join(cleanupErr, errUnsupported)
			}
		}
	}
	link, err := o.h.LinkByName(p.name())
	var notFound netlink.LinkNotFoundError
	switch {
	case errors.As(err, &notFound):
	case err != nil:
		cleanupErr = errors.Join(cleanupErr, err)
	case link.Attrs().Index == p.TUN && link.Type() == "tuntap":
		cleanupErr = errors.Join(cleanupErr, o.h.LinkDel(link))
	default:
		cleanupErr = errors.Join(cleanupErr, errUnsupported)
	}
	if cleanupErr != nil {
		return cleanupErr
	}
	rules, err := o.h.RuleList(unix.AF_INET)
	if err != nil || slices.ContainsFunc(rules, func(r netlink.Rule) bool { return r.Table == p.relayTable() || r.Table == p.captureTable() }) {
		return errUnsupported
	}
	for _, table := range []int{p.relayTable(), p.captureTable()} {
		routes, err := getRoutes(o.h, table)
		if err != nil || len(routes) != 0 {
			return errUnsupported
		}
	}
	if _, err := o.h.LinkByName(p.name()); !errors.As(err, &notFound) {
		return errUnsupported
	}
	if p.DNSPending {
		// A resolved restart invalidates the live owner. For cleanup, use the
		// current owner and wait for it to observe link removal.
		resolved, err := openResolver(ctx)
		if err != nil {
			return err
		}
		defer resolved.conn.Close()
		dnsCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		for !resolved.linkGone(dnsCtx, p.TUN) {
			select {
			case <-dnsCtx.Done():
				return dnsCtx.Err()
			case <-time.After(100 * time.Millisecond):
			}
		}
	}
	// The egress guard is last. A failed/ambiguous cleanup leaves it closed
	// and the journal in place, for the recovery timer to retry.
	readGuard := func() ([]byte, bool, error) {
		raw, err := nft(ctx, o.nft, "", "-j", "-a", "list", "ruleset")
		entries, parseErr := nftEntries(raw)
		if err != nil || parseErr != nil {
			return nil, false, errUnsupported
		}
		found := slices.ContainsFunc(entries, func(e nftEntry) bool {
			t, ok := e["table"]
			return ok && t.Family == "inet" && t.Name == p.table()
		})
		return raw, found, nil
	}
	_, found, err := readGuard()
	if err != nil {
		return err
	}
	if found {
		raw, err := nft(ctx, o.nft, "", "-j", "-a", "list", "table", "inet", p.table())
		if err != nil || !onlyGuard(raw, p) {
			return errUnsupported
		}
		if _, err := nft(ctx, o.nft, "delete table inet "+p.table()+"\n", "-f", "-"); err != nil {
			return err
		}
		if _, found, err := readGuard(); err != nil || found {
			return errUnsupported
		}
	}
	return os.Remove(planPath)
}

func recoveryReady(ctx context.Context, r *resolver) bool {
	const systemd = "org.freedesktop.systemd1"
	manager := r.conn.Object(systemd, "/org/freedesktop/systemd1")
	var path dbus.ObjectPath
	if manager.CallWithContext(ctx, systemd+".Manager.GetUnit", 0, "tunvi-linux-vpn-recover.timer").Store(&path) != nil {
		return false
	}
	var state string
	return readProperty(ctx, r.conn.Object(systemd, path), systemd+".Unit", "ActiveState", &state) == nil && state == "active"
}

// ServePrivileged owns all mutations for one authenticated control peer.
// Neither an unprivileged TUN descriptor nor a marked IP socket leaves it.
func ServePrivileged(ctx context.Context, channel *ControlChannel) bool {
	defer channel.Close()
	_ = channel.SetDeadline(time.Now().Add(3 * time.Second))
	if channel.Send(ControlPacket{Op: Ready}, nil) != nil {
		return false
	}
	start, _, err := channel.Receive()
	if err != nil || start.Op != Start {
		return false
	}
	_ = channel.SetDeadline(time.Time{})
	reply := func(op ControlOp, addr netip.Addr, fd *os.File) bool {
		_ = channel.conn.SetWriteDeadline(time.Now().Add(2 * time.Second))
		return channel.Send(ControlPacket{Op: op, Endpoint: addr}, fd) == nil
	}
	reject := func(op ControlOp) bool { return reply(op, netip.Addr{}, nil) }
	dns, err := gateDNS()
	if ctx.Err() != nil || os.Geteuid() != 0 || err != nil || !hostNamespace() {
		return reject(RejectedUnsupported)
	}
	lock, err := openLock()
	if errors.Is(err, unix.EWOULDBLOCK) {
		return reject(RejectedBusy)
	}
	if err != nil {
		return reject(RejectedUnsupported)
	}
	defer lock.Close()
	if _, err := readPlan(); !errors.Is(err, os.ErrNotExist) {
		// An earlier owner hasn't confirmed cleanup. The service is the
		// only process allowed to reconcile that record.
		return false
	}
	o, err := openPolicy()
	if err != nil {
		return reject(RejectedUnsupported)
	}
	defer o.close()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	ops := make(chan ControlOp, 1)
	stopped := make(chan struct{})
	var ready atomic.Bool
	go func() {
		defer cancel()
		for {
			packet, _, err := channel.Receive()
			if err != nil {
				return
			}
			switch packet.Op {
			case Stop:
				close(stopped)
				return
			case Dial, Check:
				if !ready.Load() {
					_ = channel.Close()
					return
				}
				select {
				case ops <- packet.Op:
				default:
					_ = channel.Close()
					return
				}
			default:
				_ = channel.Close()
				return
			}
		}
	}()
	setup, setupCancel := context.WithTimeout(ctx, 14*time.Second)
	r, err := openResolver(setup)
	if err == nil {
		gate, gateCancel := context.WithTimeout(setup, 2*time.Second)
		if !recoveryReady(gate, r) {
			err = errUnsupported
		}
		gateCancel()
		r.conn.Close()
	}
	if err == nil {
		err = o.setup(setup, start.Endpoint, dns)
	}
	setupCancel()
	if err == nil && ctx.Err() == nil {
		o.run(ctx, cancel, start.KillSwitch, ops, func(op ControlOp, address netip.Addr, file *os.File) bool {
			if op == TunReady {
				ready.Store(true)
			}
			return reply(op, address, file)
		})
	}
	cancel()
	cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cleanupCancel()
	if o.cleanup(cleanupCtx) != nil {
		return false
	}
	select {
	case <-stopped:
		return reject(Stopped)
	default:
		if errors.Is(err, errUnsupported) && o.plan.Token == "" {
			return reject(RejectedUnsupported)
		}
		return reject(FailedClean)
	}
}

// run serves a tunnel until the app stops it or is gone. With the kill switch
// neither a lost server nor a lost network ends it: the guard keeps blocking,
// and the policy is repaired when the same uplink is back.
func (o *policyOwner) run(ctx context.Context, cancel context.CancelFunc, killSwitch bool, ops <-chan ControlOp, reply func(ControlOp, netip.Addr, *os.File) bool) {
	peer, file, err := socketPair(unix.SOCK_SEQPACKET)
	if err != nil {
		return
	}
	ok := reply(TunReady, o.plan.DNS, file)
	file.Close()
	if !ok {
		peer.Close()
		return
	}
	var workers sync.WaitGroup
	workers.Go(func() { defer cancel(); copyPackets(packetRelay{peer}, o.tun) })
	workers.Go(func() { defer cancel(); copyPackets(o.tun, packetRelay{peer}) })
	health := time.NewTicker(2 * time.Second)
	defer health.Stop()
	expiry := time.NewTimer(25 * time.Second)
	defer expiry.Stop()
	slots := make(chan struct{}, 32)
	defer func() {
		cancel()
		peer.Close()
		o.tun.Close()
		workers.Wait()
	}()
	for {
		select {
		case <-ctx.Done():
			return
		case <-expiry.C:
			return
		case <-health.C:
			if o.verify(ctx) != nil {
				if !killSwitch {
					return
				}
				o.repair(ctx)
			}
		case op := <-ops:
			if ctx.Err() != nil {
				return
			}
			if killSwitch {
				expiry.Reset(25 * time.Second) // the app is alive, whatever the network does
			}
			switch op {
			case Check:
				result := Healthy
				if o.verify(ctx) != nil {
					if !killSwitch {
						return
					}
					result = Unhealthy
				}
				if !reply(result, netip.Addr{}, nil) {
					return
				}
				expiry.Reset(25 * time.Second)
			case Dial:
				select {
				case slots <- struct{}{}:
				default:
					return
				}
				tcp, err := o.plan.dial(ctx)
				if err != nil {
					<-slots
					if killSwitch && reply(DialFailed, netip.Addr{}, nil) {
						continue
					}
					return
				}
				stream, file, err := socketPair(unix.SOCK_STREAM)
				if err != nil {
					tcp.Close()
					return
				}
				ok := reply(StreamReady, netip.Addr{}, file)
				file.Close()
				if !ok {
					stream.Close()
					tcp.Close()
					return
				}
				workers.Go(func() { defer func() { <-slots }(); relayStream(ctx, tcp, stream) })
			}
		}
	}
}

func copyPackets(dst interface{ WritePacket([]byte) error }, src interface{ ReadPacket([]byte) (int, error) }) {
	buf := make([]byte, MaxIPPacket)
	for {
		n, err := src.ReadPacket(buf)
		if err != nil {
			return
		}
		if relayIPv4(buf[:n]) && dst.WritePacket(buf[:n]) != nil {
			return
		}
	}
}

func (p policyPlan) dial(ctx context.Context) (*net.TCPConn, error) {
	dialer := net.Dialer{
		Timeout:   5 * time.Second,
		LocalAddr: &net.TCPAddr{IP: net.IP(p.Source.AsSlice())},
		Control: func(_, _ string, raw syscall.RawConn) error {
			var result error
			if err := raw.Control(func(fd uintptr) {
				result = unix.SetsockoptString(int(fd), unix.SOL_SOCKET, unix.SO_BINDTODEVICE, p.UplinkName)
				if result == nil {
					result = unix.SetsockoptInt(int(fd), unix.SOL_SOCKET, unix.SO_MARK, int(p.mark()))
				}
			}); err != nil {
				return err
			}
			return result
		},
	}
	dialer.SetMultipathTCP(false)
	conn, err := dialer.DialContext(ctx, "tcp4", netip.AddrPortFrom(p.Endpoint, EndpointPort).String())
	if err != nil {
		return nil, err
	}
	return conn.(*net.TCPConn), nil
}

func relayStream(ctx context.Context, tcp *net.TCPConn, stream *net.UnixConn) {
	closeBoth := func() { _ = tcp.Close(); _ = stream.Close() }
	defer closeBoth()
	stop := context.AfterFunc(ctx, closeBoth)
	defer stop()
	var wg sync.WaitGroup
	wg.Go(func() {
		if _, err := io.Copy(tcp, stream); err != nil {
			closeBoth()
		}
		_ = tcp.CloseWrite()
		_ = tcp.SetReadDeadline(time.Now().Add(15 * time.Second))
	})
	if _, err := io.Copy(stream, tcp); err != nil {
		closeBoth()
	}
	_ = stream.CloseWrite()
	_ = stream.SetReadDeadline(time.Now().Add(15 * time.Second))
	wg.Wait()
}
