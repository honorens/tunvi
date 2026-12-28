package engine

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"io"
	"net"
	"net/netip"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/honorens/tunvi/internal/vpn/profile"
	"github.com/xtls/xray-core/app/proxyman"
	"github.com/xtls/xray-core/common/serial"
	"github.com/xtls/xray-core/core/configpb"
	"github.com/xtls/xray-core/transport/internet/tls"
)

// Run against an isolated fixture using the official Xray v26.12.22 server
// from the repository Dockerfile and a synthetic setup.sh profile:
//
//	go test -c -o "$testbin" ./internal/vpn/engine
//	TUNVI_ENGINE_LIVE=1 TUNVI_ENGINE_ENDPOINT=10.250.73.2 \
//	  TUNVI_ENGINE_DNS=10.250.74.3:53535 \
//	  "$testbin" -test.run '^TestLiveEngineUDP$' -test.timeout=50s < "$linkfile"
//
// Run the test binary with stdin redirected from the generated, private
// link.txt; the Go driver does not pass stdin through to `go test` tests.
// Endpoint is the pre-resolved IPv4 address of the server-facing listener on
// the profile port. DNS is a controlled IPv4 UDP egress behind the server;
// route it explicitly before setup.sh's private-address block in the test
// server configuration. See testdata/live_dns.py for the exact wire reply.
//
// Local Reality works without a CA change. For an isolated TLS/proxy
// fixture set TUNVI_ENGINE_TEST_CA to its CA's PEM file. That CA is added
// only to this test binary; certificate and server name checks still run.
func TestLiveEngineUDP(t *testing.T) {
	if os.Getenv("TUNVI_ENGINE_LIVE") != "1" {
		t.Skip("local Xray fixture not enabled")
	}
	endpoint, err := netip.ParseAddr(os.Getenv("TUNVI_ENGINE_ENDPOINT"))
	if err != nil || !isUnicastIPv4(endpoint) {
		t.Fatal("TUNVI_ENGINE_ENDPOINT must be the pre-resolved IPv4 fixture address")
	}
	dns, err := netip.ParseAddrPort(os.Getenv("TUNVI_ENGINE_DNS"))
	if err != nil || !isUnicastIPv4(dns.Addr()) || dns.Port() == 0 || dns.Port() == 443 {
		t.Fatal("TUNVI_ENGINE_DNS must be an IPv4 fixture resolver address and UDP port other than 443")
	}
	link, err := io.ReadAll(io.LimitReader(os.Stdin, profile.MaxLinkBytes+1))
	if err != nil || len(link) == 0 || len(link) > profile.MaxLinkBytes {
		clear(link)
		t.Fatal("expected one generated Tunvi fixture link on stdin")
	}
	p, err := profile.Parse(string(link))
	clear(link)
	if err != nil {
		t.Fatal("invalid Tunvi fixture link")
	}
	configure := buildOutbound
	if path := os.Getenv("TUNVI_ENGINE_TEST_CA"); path != "" && p.Connection().Security == "tls" {
		ca, err := os.ReadFile(path)
		if err != nil {
			t.Fatal("could not read the local fixture CA")
		}
		configure = func(p profile.Profile, endpoint netip.AddrPort) (*configpb.OutboundHandlerConfig, error) {
			return liveOutboundWithCA(p, endpoint, ca)
		}
	}

	for _, tc := range []struct {
		name   string
		reject bool
		relay  bool
	}{
		{name: "protected-round-trip"},
		{name: "relayed-round-trip", relay: true},
		{name: "protection-rejected", reject: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			defer cancel()

			query, wantReply := liveDNSMessages(t)
			client := netip.MustParseAddrPort("192.0.2.2:44053")
			packets := &livePacketIO{packetStub: newPacketStub(), replies: make(chan []byte, 1)}
			packets.packets <- liveUDPDatagram(client, dns, query)

			vps := netip.AddrPortFrom(endpoint, p.Port()).String()
			var protected atomic.Int32
			opts := Options{
				Profile: p, Endpoint: endpoint, Packets: packets, MTU: 1500,
				Protect: func(network, address string, _ uintptr) error {
					if network != "tcp4" || address != vps {
						t.Error("protector received a socket outside the exact VPS endpoint")
						return errPrivate
					}
					protected.Add(1)
					if tc.reject {
						return errPrivate
					}
					// The isolated fixture has no OS VPN to bind around. Verify
					// the engine's hook and allow only the socket checked above.
					return nil
				},
			}
			if tc.relay {
				opts.Protect = nil
				opts.DialStream = func(dialCtx context.Context) (net.Conn, error) {
					// Reproduce the helper boundary: no TCP descriptor or
					// TCP-specific connection methods reach the engine.
					protected.Add(1)
					out, err := new(net.Dialer).DialContext(dialCtx, "tcp4", vps)
					if err != nil {
						return nil, err
					}
					app, relay := net.Pipe()
					copyStream := func(dst, src net.Conn) {
						defer dst.Close()
						defer src.Close()
						_, _ = io.Copy(dst, src)
					}
					go copyStream(relay, out)
					go copyStream(out, relay)
					return app, nil
				}
			}
			e, err := start(ctx, opts, configure)
			if err != nil {
				t.Fatal("engine failed to start")
			}
			t.Cleanup(func() { _ = e.Close() })

			select {
			case reply := <-packets.replies:
				if tc.reject {
					t.Fatal("received a datagram after protection was refused")
				}
				if !liveUDPReplyMatches(reply, dns, client, wantReply) {
					t.Fatal("fixture reply did not match the expected IPv4/UDP tuple and DNS bytes")
				}
				if err := e.Close(); err != nil {
					t.Fatal("engine did not close cleanly")
				}
			case <-e.Done():
				if !tc.reject || e.Close() != errProtect {
					t.Fatal("engine stopped before the expected fixture result")
				}
				if len(packets.replies) != 0 {
					t.Fatal("received a datagram despite failed socket protection")
				}
			case <-ctx.Done():
				t.Fatalf("timed out waiting for fixture result (protector calls: %d)", protected.Load())
			}
			if protected.Load() == 0 {
				t.Fatal("engine never invoked the VPS socket protector")
			}
		})
	}
}

func liveOutboundWithCA(p profile.Profile, endpoint netip.AddrPort, ca []byte) (*configpb.OutboundHandlerConfig, error) {
	outbound, err := buildOutbound(p, endpoint)
	if err != nil {
		return nil, err
	}
	msg, err := outbound.SenderSettings.GetInstance()
	if err != nil {
		return nil, err
	}
	sender := msg.(*proxyman.SenderConfig)
	sec, err := sender.StreamSettings.GetEffectiveSecuritySettings()
	if err != nil {
		return nil, err
	}
	conf := sec.(*tls.Config)
	conf.Certificate = append(conf.Certificate, &tls.Certificate{Certificate: ca, Usage: tls.Certificate_AUTHORITY_VERIFY})
	sender.StreamSettings.SecuritySettings = []*serial.TypedMessage{serial.ToTypedMessage(conf)}
	outbound.SenderSettings = serial.ToTypedMessage(sender)
	return outbound, nil
}

type livePacketIO struct {
	*packetStub
	replies chan []byte
}

func (p *livePacketIO) WritePacket(packet []byte) error {
	select {
	case <-p.closed:
		return io.ErrClosedPipe
	case p.replies <- bytes.Clone(packet):
		return nil
	default:
		return io.ErrShortWrite
	}
}

func liveDNSMessages(t *testing.T) (query, expected []byte) {
	t.Helper()
	const question = "\x06engine\x04test\x00\x00\x01\x00\x01" // engine.test. IN A
	query = append([]byte{0, 0, 1, 0, 0, 1, 0, 0, 0, 0, 0, 0}, question...)
	if _, err := rand.Read(query[:2]); err != nil {
		t.Fatal("could not generate a DNS transaction ID")
	}
	expected = bytes.Clone(query)
	binary.BigEndian.PutUint16(expected[2:4], 0x8180) // response, recursion desired/available
	binary.BigEndian.PutUint16(expected[6:8], 1)      // one answer
	const answer = "\xc0\x0c\x00\x01\x00\x01\x00\x00\x00\x3c\x00\x04\xc0\x00\x02\x7b"
	return query, append(expected, answer...) // compressed name, TTL 60, 192.0.2.123
}

func liveUDPDatagram(source, destination netip.AddrPort, payload []byte) []byte {
	packet := make([]byte, 28+len(payload))
	packet[0], packet[8], packet[9] = 0x45, 64, 17
	binary.BigEndian.PutUint16(packet[2:4], uint16(len(packet)))
	copy(packet[12:16], source.Addr().AsSlice())
	copy(packet[16:20], destination.Addr().AsSlice())
	binary.BigEndian.PutUint16(packet[10:12], liveIPv4Checksum(packet[:20]))
	binary.BigEndian.PutUint16(packet[20:22], source.Port())
	binary.BigEndian.PutUint16(packet[22:24], destination.Port())
	binary.BigEndian.PutUint16(packet[24:26], uint16(8+len(payload)))
	// A zero UDP checksum is permitted in IPv4.
	copy(packet[28:], payload)
	return packet
}

func liveUDPReplyMatches(packet []byte, source, destination netip.AddrPort, payload []byte) bool {
	if len(packet) < 28 || packet[0]>>4 != 4 || packet[9] != 17 {
		return false
	}
	headerLen := int(packet[0]&15) * 4
	if headerLen < 20 || headerLen+8 > len(packet) ||
		int(binary.BigEndian.Uint16(packet[2:4])) != len(packet) ||
		binary.BigEndian.Uint16(packet[6:8])&0x3fff != 0 || liveIPv4Checksum(packet[:headerLen]) != 0 {
		return false
	}
	udp := packet[headerLen:]
	gotSource := netip.AddrPortFrom(netip.AddrFrom4([4]byte(packet[12:16])), binary.BigEndian.Uint16(udp[:2]))
	gotDestination := netip.AddrPortFrom(netip.AddrFrom4([4]byte(packet[16:20])), binary.BigEndian.Uint16(udp[2:4]))
	return gotSource == source && gotDestination == destination &&
		int(binary.BigEndian.Uint16(udp[4:6])) == len(udp) && bytes.Equal(udp[8:], payload)
}

func liveIPv4Checksum(header []byte) uint16 {
	var sum uint32
	for len(header) > 0 {
		sum += uint32(binary.BigEndian.Uint16(header[:2]))
		header = header[2:]
	}
	for sum > 0xffff {
		sum = (sum >> 16) + (sum & 0xffff)
	}
	return ^uint16(sum)
}
