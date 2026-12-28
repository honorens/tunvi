// Package probe verifies that a platform-routed DNS exchange passes through
// both directions of the active Tunvi packet interface.
package probe

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"net"
	"net/netip"
	"sync"
	"time"

	"golang.org/x/net/dns/dnsmessage"
)

var errDNS = errors.New("DNS tunnel path could not be verified")

const checkTimeout = 4 * time.Second

// Dial must connect a UDP socket bound to the VPN, not the physical network.
// Adapter implementations must reject missing or ambiguous VPN bindings.
type Dial func(context.Context, netip.AddrPort) (net.Conn, error)

// DNS correlates a probe with packet I/O in one session. Its zero value is
// ready to use and must not be copied after first use.
type DNS struct {
	mu     sync.Mutex
	active *exchange
}

type exchange struct {
	server  netip.AddrPort
	query   []byte
	answers chan []byte
	source  netip.AddrPort
}

// Check looks up the reserved .invalid name at the configured VPN DNS
// resolver. The request carries no user data, and no result is stored or
// reported externally. Receiving DNS over a directly routed socket is not
// sufficient: the request and response must also traverse this DNS observer.
func (d *DNS) Check(ctx context.Context, server netip.AddrPort, dial Dial) error {
	if !server.Addr().Is4() || !server.Addr().IsGlobalUnicast() || server.Port() != 53 || dial == nil {
		return errDNS
	}
	var id [2]byte
	if _, err := rand.Read(id[:]); err != nil {
		return errDNS
	}
	q := dnsmessage.Message{
		Header: dnsmessage.Header{ID: binary.BigEndian.Uint16(id[:]), RecursionDesired: true},
		Questions: []dnsmessage.Question{{
			Name: dnsmessage.MustNewName("invalid."), Type: dnsmessage.TypeA, Class: dnsmessage.ClassINET,
		}},
	}
	query, err := q.Pack()
	if err != nil {
		return errDNS
	}
	ctx, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()
	conn, err := dial(ctx, server)
	if err != nil || conn == nil {
		return errDNS
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()

	// Filter on the actual bound socket's source tuple; a different DNS
	// exchange with a coincidentally matching ID cannot validate this one.
	addr, ok := conn.LocalAddr().(*net.UDPAddr)
	if !ok || !addr.AddrPort().Addr().Unmap().Is4() || addr.Port <= 0 {
		return errDNS
	}
	attempt := &exchange{
		server: server, query: query, answers: make(chan []byte, 2),
		source: netip.AddrPortFrom(addr.AddrPort().Addr().Unmap(), uint16(addr.Port)),
	}
	d.mu.Lock()
	if d.active != nil {
		d.mu.Unlock()
		return errDNS
	}
	d.active = attempt
	d.mu.Unlock()
	defer func() {
		d.mu.Lock()
		d.active = nil
		d.mu.Unlock()
	}()

	if n, err := conn.Write(query); err != nil || n != len(query) {
		return errDNS
	}
	raw := make([]byte, 512)
	n, err := conn.Read(raw)
	if err != nil {
		return errDNS
	}
	raw = raw[:n]
	var response dnsmessage.Message
	if err := response.Unpack(raw); err != nil ||
		response.ID != q.ID || !response.Response || response.OpCode != q.OpCode ||
		response.Truncated || response.RCode != dnsmessage.RCodeNameError ||
		len(response.Questions) != 1 || response.Questions[0] != q.Questions[0] {
		return errDNS
	}
	for {
		select {
		case seen := <-attempt.answers:
			if bytes.Equal(seen, raw) && ctx.Err() == nil {
				return nil
			}
		case <-ctx.Done():
			return errDNS
		}
	}
}

// Outgoing observes packets pulled from the OS into the engine.
func (d *DNS) Outgoing(packet []byte) {
	src, dst, payload := udpPayload(packet)
	d.mu.Lock()
	defer d.mu.Unlock()
	if a := d.active; a != nil && src == a.source && dst == a.server && bytes.Equal(payload, a.query) {
		a.query = nil // Arm the reply check only after observing the exact query.
	}
}

// Incoming observes packets sent by the engine back to the OS. The socket
// must also receive an identical response for the probe to pass.
func (d *DNS) Incoming(packet []byte) {
	src, dst, payload := udpPayload(packet)
	d.mu.Lock()
	defer d.mu.Unlock()
	a := d.active
	if a != nil && a.query == nil && src == a.server && dst == a.source && len(payload) >= 12 && len(payload) <= 512 {
		select {
		case a.answers <- bytes.Clone(payload):
		default:
		}
	}
}

func udpPayload(packet []byte) (src, dst netip.AddrPort, payload []byte) {
	if len(packet) < 28 || packet[0]>>4 != 4 || packet[9] != 17 {
		return
	}
	ihl := int(packet[0]&15) * 4
	total := int(binary.BigEndian.Uint16(packet[2:4]))
	fragmented := binary.BigEndian.Uint16(packet[6:8])&0x3fff != 0
	if ihl < 20 || total != len(packet) || total < ihl+8 || fragmented {
		return
	}
	udp := packet[ihl:total]
	if int(binary.BigEndian.Uint16(udp[4:6])) != len(udp) {
		return
	}
	src = netip.AddrPortFrom(netip.AddrFrom4([4]byte(packet[12:16])), binary.BigEndian.Uint16(udp[:2]))
	dst = netip.AddrPortFrom(netip.AddrFrom4([4]byte(packet[16:20])), binary.BigEndian.Uint16(udp[2:4]))
	return src, dst, udp[8:]
}
