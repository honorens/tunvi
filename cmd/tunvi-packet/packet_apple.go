//go:build tunvi_packet && (ios || darwin) && cgo

package main

/*
#cgo CFLAGS: -I${SRCDIR}/../../apple
#include "TunviPacket.h"
*/
import "C"

import (
	"context"
	"errors"
	"io"
	"net"
	"net/netip"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"github.com/honorens/tunvi/internal/vpn/engine"
	"github.com/honorens/tunvi/internal/vpn/probe"
	"github.com/honorens/tunvi/internal/vpn/profile"
)

const (
	packetMTU    = 1500
	recheckAfter = 5 * time.Second
	healthTTL    = 15 * time.Second
)

type packetPort struct {
	input  chan []byte
	closed chan struct{}
	dns    probe.DNS
}

func (p *packetPort) ReadPacket(buf []byte) (int, error) {
	select {
	case <-p.closed:
		return 0, io.EOF
	case packet := <-p.input:
		if len(packet) > len(buf) {
			return 0, io.ErrShortBuffer
		}
		p.dns.Outgoing(packet)
		return copy(buf, packet), nil
	}
}

func (p *packetPort) WritePacket(packet []byte) error {
	if len(packet) == 0 {
		return io.ErrShortWrite
	}
	p.dns.Incoming(packet)
	if C.TunviPacketOutput(unsafe.Pointer(&packet[0]), C.int32_t(len(packet))) != 1 {
		return io.ErrShortWrite
	}
	return nil
}

func (p *packetPort) Close() error {
	close(p.closed) // engine.Start owns this port, including on startup failure.
	return nil
}

type packetRun struct {
	cancel context.CancelFunc
	engine *engine.Engine
	port   *packetPort
	probe  chan struct{}
	health atomic.Pointer[time.Time]
}

var current atomic.Pointer[packetRun]

//export TunviPacketStart
func TunviPacketStart(link, endpoint, dns *C.char, policy C.int32_t) C.int32_t {
	if link == nil || endpoint == nil || dns == nil || policy != 0 || current.Load() != nil {
		return 0
	}
	p, parseErr := profile.Parse(C.GoString(link))
	peer, endpointErr := netip.ParseAddr(C.GoString(endpoint))
	resolver, dnsErr := netip.ParseAddr(C.GoString(dns))
	if parseErr != nil || endpointErr != nil || dnsErr != nil ||
		!resolver.Is4() || !resolver.IsGlobalUnicast() {
		return 0
	}
	port := &packetPort{input: make(chan []byte, 32), closed: make(chan struct{})}
	ctx, cancel := context.WithCancel(context.Background())
	e, err := engine.Start(ctx, engine.Options{
		Profile: p, Endpoint: peer, Packets: port, MTU: packetMTU,
		Protect: func(_, _ string, fd uintptr) error {
			if C.TunviPacketProtect(C.int32_t(fd)) != 1 {
				return errors.New("VPN socket binding failed")
			}
			return nil
		},
	})
	if err != nil {
		cancel()
		return 0
	}
	run := &packetRun{cancel: cancel, engine: e, port: port, probe: make(chan struct{})}
	current.Store(run)
	go run.check(ctx, netip.AddrPortFrom(resolver, 53))
	return 1 // Local readiness; the provider starts reading packets before the probe.
}

//export TunviPacketStop
func TunviPacketStop() {
	if run := current.Swap(nil); run != nil {
		run.cancel()
		_ = run.engine.Close()
		<-run.probe
	}
}

//export TunviPacketInput
func TunviPacketInput(packet unsafe.Pointer, size C.int32_t) C.int32_t {
	run := current.Load()
	if run == nil || packet == nil || size <= 0 || size > packetMTU {
		return 0
	}
	select {
	case <-run.port.closed:
		return 0
	default:
	}
	if len(run.port.input) == cap(run.port.input) {
		return 0
	}
	data := C.GoBytes(packet, C.int(size))
	select {
	case run.port.input <- data:
		return 1
	default:
		return 0
	}
}

//export TunviPacketHealth
func TunviPacketHealth() C.int32_t {
	run := current.Load()
	if run == nil {
		return -1
	}
	select {
	case <-run.engine.Done():
		return -1
	default:
	}
	if t := run.health.Load(); t != nil && time.Since(*t) < healthTTL {
		return 1
	}
	return 0
}

func (r *packetRun) check(ctx context.Context, resolver netip.AddrPort) {
	defer close(r.probe)
	dial := net.Dialer{Control: func(_, _ string, c syscall.RawConn) error {
		var ok bool
		if err := c.Control(func(fd uintptr) { ok = C.TunviPacketBindProbe(C.int32_t(fd)) == 1 }); err != nil {
			return err
		}
		if !ok {
			return errors.New("VPN probe binding failed")
		}
		return nil
	}}

	for ctx.Err() == nil {
		if r.port.dns.Check(ctx, resolver, func(ctx context.Context, target netip.AddrPort) (net.Conn, error) {
			return dial.DialContext(ctx, "udp4", target.String())
		}) == nil {
			t := time.Now()
			r.health.Store(&t)
		} else {
			r.health.Store(nil)
		}
		select {
		case <-ctx.Done():
			return
		case <-r.engine.Done():
			return
		case <-time.After(recheckAfter):
		}
	}
}
