//go:build linux && !android && (amd64 || arm64)

package linux

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"sync"
	"sync/atomic"
	"time"

	"github.com/honorens/tunvi/internal/vpn"
	"github.com/honorens/tunvi/internal/vpn/probe"
	"github.com/honorens/tunvi/internal/vpn/profile"
)

// EngineInput is the unprivileged data plane contract. The helper deliberately
// does not link the Xray engine or process an imported profile.
type EngineInput struct {
	Profile  profile.Profile
	Endpoint netip.Addr
	MTU      int
	Packets  interface {
		ReadPacket([]byte) (int, error)
		WritePacket([]byte) error
		Close() error
	}
	DialStream func(context.Context) (net.Conn, error)
}

type Engine interface {
	Done() <-chan struct{}
	Close() error
}

// NewDriver attaches a controller to this application's Linux owner. It
// returns nil for portable installations. The gate is rechecked at Connect
// and again independently by the helper.
func NewDriver(start func(context.Context, EngineInput) (Engine, error)) vpn.Driver {
	if start == nil || !installed() {
		return nil
	}
	return &desktopDriver{start: start}
}

type desktopDriver struct {
	start    func(context.Context, EngineInput) (Engine, error)
	mu       sync.Mutex
	run      *desktopRun
	snapshot vpn.SystemSnapshot
	lastGood time.Time
}

type desktopRun struct {
	ctx    context.Context
	cancel context.CancelFunc
}

func noRecoveryPending() bool {
	_, err := os.Lstat(planPath)
	return errors.Is(err, os.ErrNotExist)
}

func (d *desktopDriver) Query(ctx context.Context) (vpn.SystemSnapshot, error) {
	if err := ctx.Err(); err != nil {
		return vpn.SystemSnapshot{}, err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.run == nil {
		switch {
		case !noRecoveryPending():
			// Another app owns the private channel, or recovery is pending.
			// Never present it as idle or as a disconnected failed attempt.
			return vpn.SystemSnapshot{}, vpn.CodeStatusUnavailable
		case !installed():
			return vpn.SystemSnapshot{State: vpn.Failed, Code: vpn.CodeUnsupported}, nil
		}
	}
	s := d.snapshot
	if s.State == vpn.Connected && time.Since(d.lastGood) > 13*time.Second {
		return vpn.SystemSnapshot{State: vpn.Reconnecting}, nil
	}
	return s, nil
}

func (d *desktopDriver) Connect(ctx context.Context, request vpn.Request) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if request.Policy != vpn.Strict {
		return vpn.CodeUnsupported
	}
	if !request.Profile.IsValid() {
		return vpn.CodeInvalidProfile
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.run != nil || !noRecoveryPending() {
		return vpn.CodeBusy
	}
	if !installed() {
		return vpn.CodeUnsupported
	}
	run := &desktopRun{}
	run.ctx, run.cancel = context.WithCancel(context.Background())
	d.run = run
	d.snapshot = vpn.SystemSnapshot{State: vpn.Connecting}
	go d.own(run, request)
	return nil
}

func (d *desktopDriver) Disconnect(ctx context.Context) error { return d.stop(ctx) }
func (d *desktopDriver) Cancel(ctx context.Context) error     { return d.stop(ctx) }

func (d *desktopDriver) stop(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.run == nil {
		if !noRecoveryPending() {
			return vpn.CodeStatusUnavailable
		}
		return nil
	}
	d.snapshot = vpn.SystemSnapshot{State: vpn.Disconnecting}
	d.run.cancel()
	return nil
}

func (d *desktopDriver) update(run *desktopRun, s vpn.SystemSnapshot) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.run != run || d.snapshot.State == vpn.Disconnecting && s.State != vpn.Disconnecting {
		return
	}
	d.snapshot = s
	if s.ProbeVerified {
		d.lastGood = time.Now()
	}
}

func (d *desktopDriver) own(run *desktopRun, request vpn.Request) {
	code := d.connect(run, request)
	d.mu.Lock()
	defer d.mu.Unlock()
	run.cancel()
	d.run = nil
	if d.snapshot.State == vpn.Disconnecting && code != vpn.CodeCleanupFailed {
		code = vpn.CodeOK
	}
	d.snapshot = vpn.SystemSnapshot{State: vpn.Idle}
	if code != vpn.CodeOK {
		d.snapshot = vpn.SystemSnapshot{State: vpn.Failed, Code: code}
	}
}

func (d *desktopDriver) connect(run *desktopRun, request vpn.Request) (result vpn.Code) {
	bootstrap, cancel := context.WithTimeout(run.ctx, 5*time.Second)
	ips, err := net.DefaultResolver.LookupNetIP(bootstrap, "ip4", request.Profile.Host()+".")
	cancel()
	if err != nil {
		return vpn.CodeConnectFailed
	}
	var endpoint netip.Addr
	for _, addr := range ips {
		if validEndpoint(addr.Unmap()) {
			endpoint = addr.Unmap()
			break
		}
	}
	if !endpoint.IsValid() || run.ctx.Err() != nil {
		return vpn.CodeConnectFailed
	}
	channel, exited, abortLaunch, err := launchHelper()
	if err != nil {
		return vpn.CodePermissionDenied
	}
	var plane Engine
	ack, submitted := false, false
	var pipe = helperPipe{channel: channel, lock: make(chan struct{}, 1)}
	defer func() {
		if !submitted {
			channel.Close()
			abortLaunch()
			return // No Start was sent, so no mutation was possible.
		}
		if !ack {
			stop, cancel := context.WithTimeout(context.Background(), 11*time.Second)
			packet, file, err := pipe.exchange(stop, ControlPacket{Op: Stop})
			cancel()
			if file != nil {
				file.Close()
			}
			ack = err == nil && (packet.Op == Stopped || packet.Op == FailedClean)
		}
		channel.Close()
		if plane != nil {
			_ = plane.Close()
		}
		// An EOF is not an ACK. If the control died, wait for the helper
		// process to exit and reconcile the protected crash record.
		if !ack {
			d.update(run, vpn.SystemSnapshot{State: vpn.Disconnecting})
			<-exited
			if !noRecoveryPending() {
				result = vpn.CodeCleanupFailed
			}
		}
	}()
	d.update(run, vpn.SystemSnapshot{State: vpn.AwaitingPermission})
	startup, startupCancel := context.WithTimeout(run.ctx, 45*time.Second)
	defer startupCancel()
	stopReady := context.AfterFunc(startup, func() { channel.Close() })
	ready, fd, err := channel.Receive()
	stopReady()
	if fd != nil {
		fd.Close()
	}
	if err != nil || ready.Op != Ready || startup.Err() != nil {
		return vpn.CodePermissionDenied
	}
	submitted = true
	packet, file, err := pipe.exchange(startup, ControlPacket{Op: Start, Endpoint: endpoint, KillSwitch: request.KillSwitch})
	if err != nil {
		return vpn.CodePermissionDenied
	}
	switch packet.Op {
	case RejectedBusy:
		ack = true
		return vpn.CodeBusy
	case RejectedUnsupported:
		ack = true
		return vpn.CodeUnsupported
	case FailedClean:
		ack = true
		return vpn.CodeConnectFailed
	case TunReady:
	default:
		if file != nil {
			file.Close()
		}
		channel.Close()
		return vpn.CodeConnectFailed
	}
	packets, err := takePacketRelay(file)
	if err != nil {
		return vpn.CodeConnectFailed
	}
	d.update(run, vpn.SystemSnapshot{State: vpn.Connecting})
	// The engine must not fall back to a direct or locally marked TCP socket.
	observed := &observedPackets{packetRelay: packets}
	plane, err = d.start(run.ctx, EngineInput{
		Profile: request.Profile, Endpoint: endpoint, Packets: observed, MTU: tunnelMTU, DialStream: pipe.dial,
	})
	if err != nil || plane == nil {
		_ = observed.Close()
		return vpn.CodeConnectFailed
	}
	server := netip.AddrPortFrom(packet.Endpoint, 53)
	verify := func(ctx context.Context) bool {
		answered := observed.probe.Check(ctx, server, dialProbe) == nil
		if !answered && !request.KillSwitch {
			return false
		}
		// The helper also learns from this that the app still wants the guard.
		response, fd, err := pipe.complete(ctx, 6*time.Second, ControlPacket{Op: Check})
		if fd != nil {
			fd.Close()
		}
		if response.Op == FailedClean || response.Op == Stopped {
			ack = true
		}
		return answered && err == nil && response.Op == Healthy
	}
	if !verify(startup) {
		return vpn.CodeProbeFailed
	}
	startupCancel()
	d.update(run, vpn.SystemSnapshot{State: vpn.Connected, ProbeVerified: true})
	ticker := time.NewTicker(7 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-run.ctx.Done():
			return vpn.CodeOK
		case <-plane.Done():
			return vpn.CodeConnectFailed
		case <-ticker.C:
			if !verify(run.ctx) {
				d.update(run, vpn.SystemSnapshot{State: vpn.Reconnecting})
				for !verify(run.ctx) {
					// Without the kill switch the second failure is the last. With it
					// the helper blocks everything until the server answers again. A
					// helper that is gone has cleaned up, and there is nothing to keep.
					if !request.KillSwitch || ack || pipe.closed.Load() || run.ctx.Err() != nil {
						return vpn.CodeProbeFailed
					}
					select {
					case <-run.ctx.Done():
						return vpn.CodeOK
					case <-plane.Done():
						return vpn.CodeConnectFailed
					case <-time.After(3 * time.Second):
					}
				}
			}
			d.update(run, vpn.SystemSnapshot{State: vpn.Connected, ProbeVerified: true})
		}
	}
}

func launchHelper() (*ControlChannel, <-chan struct{}, func(), error) {
	app, input, err := NewControlPair()
	if err != nil {
		return nil, nil, nil, err
	}
	defer input.Close()
	cmd := exec.Command(PkexecPath, "--disable-internal-agent", HelperPath)
	cmd.Dir, cmd.Env, cmd.Stdin = "/", []string{"LANG=C", "LC_ALL=C"}, input
	if err := cmd.Start(); err != nil {
		app.Close()
		return nil, nil, nil, err
	}
	exited := make(chan struct{})
	go func() {
		_ = cmd.Wait() // No inherited output and no credential-bearing argv.
		close(exited)
	}()
	return app, exited, func() { _ = cmd.Process.Kill() }, nil
}

type helperPipe struct {
	channel *ControlChannel
	lock    chan struct{}
	closed  atomic.Bool // the channel works no more, so the helper ends
}

// exchange gives up when ctx ends, even in the middle of a request. That closes
// the channel, and the helper then removes the tunnel with its guard.
func (p *helperPipe) exchange(ctx context.Context, request ControlPacket) (ControlPacket, *os.File, error) {
	if err := p.turn(ctx); err != nil {
		return ControlPacket{}, nil, err
	}
	defer func() { <-p.lock }()
	return p.roundTrip(ctx, request)
}

// complete also returns when ctx ends, but lets a request that is under way
// finish and discards its answer. Nobody else gets a turn before that. The
// limit starts with the request itself, so that neither a queue behind an
// unreachable server nor a canceled caller costs the channel.
func (p *helperPipe) complete(ctx context.Context, limit time.Duration, request ControlPacket) (ControlPacket, *os.File, error) {
	if err := p.turn(ctx); err != nil {
		return ControlPacket{}, nil, err
	}
	type answer struct {
		packet ControlPacket
		file   *os.File
		err    error
	}
	answers := make(chan answer)
	go func() {
		defer func() { <-p.lock }()
		limited, cancel := context.WithTimeout(context.WithoutCancel(ctx), limit)
		defer cancel()
		packet, file, err := p.roundTrip(limited, request)
		select {
		case answers <- answer{packet, file, err}:
		case <-ctx.Done():
			if file != nil {
				file.Close()
			}
		}
	}()
	select {
	case a := <-answers:
		return a.packet, a.file, a.err
	case <-ctx.Done():
		return ControlPacket{}, nil, ctx.Err()
	}
}

// turn waits until no other request is under way.
func (p *helperPipe) turn(ctx context.Context) error {
	select {
	case p.lock <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	if err := ctx.Err(); err != nil {
		<-p.lock
		return err
	}
	return nil
}

func (p *helperPipe) roundTrip(ctx context.Context, request ControlPacket) (ControlPacket, *os.File, error) {
	stop := context.AfterFunc(ctx, func() { p.channel.Close() })
	defer stop()
	deadline, _ := ctx.Deadline()
	if err := p.channel.SetDeadline(deadline); err != nil {
		return ControlPacket{}, nil, err
	}
	if err := p.channel.Send(request, nil); err != nil {
		p.closed.Store(true)
		return ControlPacket{}, nil, err
	}
	packet, file, err := p.channel.Receive()
	if err != nil {
		p.closed.Store(true)
	}
	return packet, file, err
}

func (p *helperPipe) dial(ctx context.Context) (net.Conn, error) {
	packet, file, err := p.complete(ctx, 9*time.Second, ControlPacket{Op: Dial})
	if err != nil {
		return nil, err
	}
	if packet.Op == DialFailed {
		return nil, vpn.CodeConnectFailed
	}
	if packet.Op != StreamReady {
		if file != nil {
			file.Close()
		}
		p.channel.Close()
		return nil, vpn.CodeConnectFailed
	}
	conn, err := TakeRelayStream(file)
	if err != nil {
		p.channel.Close()
	}
	return conn, err
}

type observedPackets struct {
	packetRelay
	probe probe.DNS
}

func (p *observedPackets) ReadPacket(buf []byte) (int, error) {
	n, err := p.packetRelay.ReadPacket(buf)
	if err == nil {
		p.probe.Outgoing(buf[:n])
	}
	return n, err
}

func (p *observedPackets) WritePacket(buf []byte) error {
	p.probe.Incoming(buf)
	return p.packetRelay.WritePacket(buf)
}

func dialProbe(ctx context.Context, server netip.AddrPort) (net.Conn, error) {
	// The policy gives this nonphysical source address to the TUN alone.
	// The observer independently requires the exact datagrams in both
	// directions of this session's packet path.
	dial := net.Dialer{LocalAddr: &net.UDPAddr{IP: net.IP(tunnelAddress.AsSlice())}}
	return dial.DialContext(ctx, "udp4", server.String())
}
