// Package engine connects raw IP packets to Tunvi's embedded Xray transport.
// The caller installs and owns platform routes and determines which traffic
// reaches the packet interface; the engine never opens a TUN device itself.
package engine

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/netip"
	"sync"

	"github.com/honorens/tunvi/internal/vpn/profile"
	"github.com/xtls/xray-core/core/configpb"
	"github.com/xtls/xray-core/core/runtime"
	"github.com/xtls/xray-core/proxy/tun"
)

// PacketIO exchanges complete, unframed IP datagrams. An individual read or
// write is serialized with other reads or writes respectively. Read and write
// may run concurrently. Close must unblock pending I/O and prevent new I/O.
// The buffers belong to the caller and may not be retained.
type PacketIO interface {
	ReadPacket([]byte) (int, error)
	WritePacket([]byte) error
	Close() error
}

type Options struct {
	Profile  profile.Profile
	Endpoint netip.Addr // Already resolved IPv4 address of the profile's server.
	Packets  PacketIO
	MTU      int // Zero uses 1500; otherwise use the platform's IPv4 MTU.
	// Protect is called before connecting any outbound socket. It must arrange
	// the platform's VPN exemption or binding and return an error if it cannot.
	// It must return promptly, must not retain the fd, and must not call Close.
	Protect func(network, address string, fd uintptr) error
	// DialStream is an alternative to Protect for a platform that owns the
	// transport socket outside this process. It must honor cancellation and
	// return a fresh stream to the pinned endpoint only. Supply exactly one.
	DialStream func(context.Context) (net.Conn, error)
}

const (
	defaultMTU = 1500
	packetMax  = 65535
	queueCap   = 64
)

var (
	errConfig  = errors.New("invalid VPN engine options")
	errStartup = errors.New("could not start VPN engine")
	errRead    = errors.New("VPN packet read failed")
	errWrite   = errors.New("VPN packet write failed")
	errClose   = errors.New("VPN engine cleanup failed")
)

// Engine owns one strict VPN data plane.
type Engine struct {
	cancel context.CancelCauseFunc
	done   chan struct{}
	result error // Written only before closing done.
}

// Start consumes opts.Packets, including on startup failure. A successful
// return reports local readiness, not that the remote peer is reachable.
// Cancel ctx or call Close to stop the engine.
func Start(ctx context.Context, opts Options) (*Engine, error) {
	return start(ctx, opts, buildOutbound)
}

func start(ctx context.Context, opts Options, outbound func(profile.Profile, netip.AddrPort) (*configpb.OutboundHandlerConfig, error)) (*Engine, error) {
	packets := opts.Packets
	if packets == nil {
		return nil, errConfig
	}
	mtu := opts.MTU
	if mtu == 0 {
		mtu = defaultMTU
	}
	endpoint := netip.AddrPortFrom(opts.Endpoint, opts.Profile.Port())
	config, err := outbound(opts.Profile, endpoint)
	if err != nil || (opts.Protect == nil) == (opts.DialStream == nil) || mtu < 576 || mtu > packetMax {
		return nil, startupError(packets, errConfig)
	}
	if err := ctx.Err(); err != nil {
		return nil, startupError(packets, err)
	}
	if !configureXray() {
		return nil, startupError(packets, errStartup)
	}

	ctx, cancel := context.WithCancelCause(ctx)
	gate := &dialGate{
		ctx: ctx, fail: cancel, endpoint: endpoint, protect: opts.Protect,
		stream: opts.DialStream, conns: make(map[*protectedConn]struct{}),
	}
	instance, handler, err := assemble(ctx, config, gate)
	if err != nil {
		cancel(nil)
		gate.close()
		return nil, startupError(packets, err)
	}
	port := &packetTun{ctx: ctx, outgoing: make(chan []byte, queueCap)}
	stack, err := tun.NewStack(instance.Ctx, tun.StackOptions{
		Tun: port, MTU: uint32(mtu), IdleTimeout: instance.Policy.ForLevel(0).Timeouts.ConnectionIdle,
	}, handler)
	if err == nil {
		err = instance.Start()
	}
	if err != nil {
		startErr := ctx.Err()
		if startErr == nil {
			startErr = errStartup
		}
		cancel(nil)
		gate.close()
		cleanupErr := closeXray(handler, stack, instance)
		if packets.Close() != nil || cleanupErr != nil {
			startErr = errors.Join(startErr, errClose)
		}
		return nil, startErr
	}

	engine := &Engine{cancel: cancel, done: make(chan struct{})}
	var ioWorkers sync.WaitGroup
	ioWorkers.Go(func() { readPackets(ctx, packets, stack, cancel) })
	ioWorkers.Go(func() { writePackets(ctx, packets, port.outgoing, cancel) })
	go func() {
		<-ctx.Done()
		gate.close()
		packetErr := packets.Close()
		ioWorkers.Wait()
		xrayErr := closeXray(handler, stack, instance)
		if cause := context.Cause(ctx); cause == errRead || cause == errWrite || cause == errProtect {
			engine.result = cause
		}
		if packetErr != nil || xrayErr != nil {
			engine.result = errors.Join(engine.result, errClose)
		}
		close(engine.done)
	}()
	return engine, nil
}

func startupError(packets PacketIO, err error) error {
	if packets.Close() != nil {
		return errors.Join(err, errClose)
	}
	return err
}

func closeXray(handler *tun.Handler, stack tun.Stack, instance *runtime.Instance) error {
	handlerErr := handler.Close()
	var stackErr error
	if stack != nil {
		stackErr = stack.Close()
	}
	if instance.Close() != nil || handlerErr != nil || stackErr != nil {
		return errClose
	}
	return nil
}

// Done closes after shutdown, including when packet I/O or protection fails.
func (e *Engine) Done() <-chan struct{} { return e.done }

// Close requests shutdown and waits for cleanup. It is safe to call repeatedly
// and concurrently. Its result includes any terminal engine error.
func (e *Engine) Close() error {
	e.cancel(nil)
	<-e.done
	return e.result
}

func readPackets(ctx context.Context, packets PacketIO, stack tun.Stack, fail context.CancelCauseFunc) {
	packet := make([]byte, packetMax)
	for ctx.Err() == nil {
		n, err := packets.ReadPacket(packet)
		if err != nil || n <= 0 || n > len(packet) {
			fail(errRead)
			return
		}
		if ctx.Err() == nil && admitPacket(packet[:n]) {
			stack.Input(packet[:n])
		}
	}
}

func writePackets(ctx context.Context, packets PacketIO, outgoing <-chan []byte, fail context.CancelCauseFunc) {
	for {
		select {
		case <-ctx.Done():
			return
		case packet := <-outgoing:
			if ctx.Err() != nil {
				return
			}
			if packets.WritePacket(packet) != nil {
				fail(errWrite)
				return
			}
		}
	}
}

func isUnicastIPv4(addr netip.Addr) bool {
	return addr.Is4() && addr.IsGlobalUnicast()
}

func admitPacket(packet []byte) bool {
	if len(packet) < 20 || packet[0]>>4 != 4 {
		return false
	}
	header := int(packet[0]&0x0f) * 4
	return header >= 20 && header <= len(packet) && int(binary.BigEndian.Uint16(packet[2:4])) == len(packet) &&
		(packet[9] == 6 || packet[9] == 17) &&
		isUnicastIPv4(netip.AddrFrom4([4]byte(packet[12:16]))) &&
		isUnicastIPv4(netip.AddrFrom4([4]byte(packet[16:20])))
}

// Stack.Input is driven by our own reader, rather than Stack.Start, so read
// errors reach the engine and Stack.Close never races the input worker.
type packetTun struct {
	ctx      context.Context
	outgoing chan []byte
}

var _ tun.Tun = (*packetTun)(nil)

func (*packetTun) Start() error                      { return nil }
func (*packetTun) Close() error                      { return nil }
func (*packetTun) Name() (string, error)             { return "tunvi-packets", nil }
func (*packetTun) Index() (int, error)               { return 0, errors.ErrUnsupported }
func (*packetTun) ReadPacket([]byte) ([]byte, error) { return nil, errors.ErrUnsupported }

func (t *packetTun) WritePacket(header, payload []byte) error {
	if t.ctx.Err() != nil {
		return io.ErrClosedPipe
	}
	packet := make([]byte, len(header)+len(payload))
	copy(packet, header)
	copy(packet[len(header):], payload)
	select {
	case t.outgoing <- packet:
	default:
		// Congestion is a datagram drop, never a blocked Xray flow.
	}
	return nil
}
