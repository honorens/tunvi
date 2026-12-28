package engine

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"sync"
	"syscall"
	"time"

	"github.com/xtls/xray-core/common/http2"
	xlog "github.com/xtls/xray-core/common/log"
	xnet "github.com/xtls/xray-core/common/net"
	"github.com/xtls/xray-core/transport/internet"
	"github.com/xtls/xray-core/transport/internet/browser_dialer"
	"github.com/xtls/xray-core/transport/internet/splithttp"
)

var (
	errDial    = errors.New("VPN transport dial failed")
	errProtect = errors.New("VPN socket protection failed")
	dialGates  sync.Map // *internet.SocketConfig -> *dialGate
)

type silentLog struct{}

func (silentLog) Handle(xlog.Message)     {}
func (silentLog) Severity() xlog.Severity { return xlog.Severity_Unknown }

// Xray's system dialer and log sink are process-wide, with no scoped setter.
// Install the strict hook once; unknown or retired stream settings always fail
// closed. This package owns the embedded Xray process settings.
var configureXray = sync.OnceValue(func() bool {
	// These upstream modes can log with the standard logger or delegate sockets
	// to an external browser independently of Xray's system dialer.
	if http2.VerboseLogs || browser_dialer.HasBrowserDialer() {
		return false
	}
	xlog.RegisterHandler(silentLog{})
	internet.UseAlternativeSystemDialer(protectedDialer{})
	internet.Transports["xhttp"] = internet.Transport{
		NewConfig: func() interface{} { return new(splithttp.Config) },
		NewDialer: splithttp.NewDialer,
	}
	return true
})

type protectedDialer struct{}

func (protectedDialer) DestIpAddress() xnet.IP { return nil }

func (protectedDialer) Dial(ctx context.Context, source xnet.Address, destination xnet.Destination, settings *internet.SocketConfig) (net.Conn, error) {
	if settings == nil || destination.Network != xnet.Network_TCP || destination.Address == nil ||
		!destination.Address.Family().IsIPv4() || (source != nil && source != xnet.AnyIP) {
		return nil, errDial
	}
	owner, ok := dialGates.Load(settings)
	if !ok {
		return nil, errDial
	}
	addr, ok := netip.AddrFromSlice(destination.Address.IP())
	if !ok {
		return nil, errDial
	}
	return owner.(*dialGate).dial(ctx, netip.AddrPortFrom(addr, uint16(destination.Port)))
}

type dialGate struct {
	ctx      context.Context
	fail     context.CancelCauseFunc
	endpoint netip.AddrPort
	protect  func(string, string, uintptr) error
	stream   func(context.Context) (net.Conn, error)
	settings *internet.SocketConfig

	mu    sync.Mutex
	conns map[*protectedConn]struct{}
}

func (g *dialGate) register(settings *internet.SocketConfig) {
	g.settings = settings
	dialGates.Store(settings, g)
}

func (g *dialGate) dial(ctx context.Context, endpoint netip.AddrPort) (net.Conn, error) {
	if endpoint != g.endpoint || g.ctx.Err() != nil || ctx.Err() != nil {
		return nil, errDial
	}
	ctx, cancel := context.WithTimeout(ctx, 16*time.Second)
	defer cancel()
	stop := context.AfterFunc(g.ctx, cancel)
	defer stop()

	var conn net.Conn
	var err error
	if g.stream != nil {
		conn, err = g.stream(ctx)
	} else {
		dialer := net.Dialer{ControlContext: g.control}
		// Don't allow secondary paths that never run ControlContext.
		dialer.SetMultipathTCP(false)
		conn, err = dialer.DialContext(ctx, "tcp4", g.endpoint.String())
	}
	if err != nil || conn == nil {
		if conn != nil {
			_ = conn.Close()
		}
		return nil, errDial
	}
	tracked := &protectedConn{Conn: conn, gate: g}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.ctx.Err() != nil || ctx.Err() != nil || g.conns == nil {
		_ = conn.Close()
		return nil, errDial
	}
	g.conns[tracked] = struct{}{}
	return tracked, nil
}

func (g *dialGate) control(ctx context.Context, network, address string, raw syscall.RawConn) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if ctx.Err() != nil || g.ctx.Err() != nil || network != "tcp4" || address != g.endpoint.String() {
		return errDial
	}
	var protected bool
	if err := raw.Control(func(fd uintptr) {
		protected = g.protect != nil && g.protect(network, address, fd) == nil
	}); err != nil || !protected {
		g.fail(errProtect)
		return errProtect
	}
	if ctx.Err() != nil || g.ctx.Err() != nil {
		return errDial
	}
	return nil
}

func (g *dialGate) close() {
	if g.settings != nil {
		dialGates.Delete(g.settings)
	}
	g.mu.Lock()
	conns := g.conns
	g.conns = nil
	g.mu.Unlock()
	for conn := range conns {
		_ = conn.Close()
	}
}

type protectedConn struct {
	net.Conn
	gate *dialGate
}

func (c *protectedConn) Close() error {
	err := c.Conn.Close()
	c.gate.mu.Lock()
	delete(c.gate.conns, c)
	c.gate.mu.Unlock()
	return err
}
