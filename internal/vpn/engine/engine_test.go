package engine

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/netip"
	"net/url"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/honorens/tunvi/internal/vpn/profile"
	"github.com/xtls/xray-core/app/proxyman"
	xnet "github.com/xtls/xray-core/common/net"
	"github.com/xtls/xray-core/common/version"
	"github.com/xtls/xray-core/proxy/vless"
	vlessout "github.com/xtls/xray-core/proxy/vless/outbound"
	"github.com/xtls/xray-core/transport/internet"
	"github.com/xtls/xray-core/transport/internet/reality"
	"github.com/xtls/xray-core/transport/internet/splithttp"
	"github.com/xtls/xray-core/transport/internet/tls"
)

const fixtureID = "003336ff-431a-45a2-96c5-f8119cf9d210"
const fixtureKey = "CQAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"

var fixtureAddr = netip.MustParseAddr("203.0.113.42")
var errPrivate = errors.New("private platform detail")

func TestServerPin(t *testing.T) {
	data, err := os.ReadFile("../../../Dockerfile")
	if err != nil {
		t.Fatal(err)
	}
	for line := range strings.SplitSeq(string(data), "\n") {
		if line == "ARG XRAY_VERSION=v"+version.String() {
			return
		}
	}
	t.Fatal("server Dockerfile does not pin the embedded Xray release")
}

func fixture(t *testing.T, transport string) profile.Profile {
	t.Helper()
	q := url.Values{
		"encryption": {"mlkem768x25519plus.native.0rtt." + fixtureKey},
		"flow":       {"xtls-rprx-vision"},
		"type":       {"xhttp"},
		"security":   {transport},
		"sni":        {"tls.example.org"},
		"fp":         {"firefox"},
		"path":       {"/0123456789abcdef0123456789abcdef/"},
	}
	if transport == "reality" {
		q.Set("mode", "auto")
		q.Set("pbk", fixtureKey)
		q.Set("sid", "0123456789abcdef")
		q.Set("spx", "/")
	} else {
		q.Set("mode", "packet-up")
		q.Set("host", "http.example.org")
		q.Set("alpn", "h2,http/1.1")
	}
	p, err := profile.Parse("vless://" + fixtureID + "@vps.example.org:443?" + q.Encode() + "#tunvi-test")
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestConfigAndStartup(t *testing.T) {
	for _, security := range []string{"tls", "reality"} {
		t.Run(security, func(t *testing.T) {
			p := fixture(t, security)
			cfg, err := buildOutbound(p, netip.AddrPortFrom(fixtureAddr, 443))
			if err != nil {
				t.Fatal(err)
			}
			proxy, err := cfg.ProxySettings.GetInstance()
			if err != nil {
				t.Fatal(err)
			}
			endpoint := proxy.(*vlessout.Config).Vnext
			if endpoint.Address.AsAddress().String() != fixtureAddr.String() || endpoint.Port != 443 {
				t.Fatal("outbound did not use the pre-resolved IP")
			}
			user, err := endpoint.User.Account.GetInstance()
			if err != nil {
				t.Fatal(err)
			}
			account := user.(*vless.Account)
			if account.Id != fixtureID || account.Flow != vless.XRV || account.Encryption != fixtureKey || account.Seconds != 1 {
				t.Fatal("incorrect VLESS credentials or flow")
			}
			sender, err := cfg.SenderSettings.GetInstance()
			if err != nil {
				t.Fatal(err)
			}
			stream := sender.(*proxyman.SenderConfig).StreamSettings
			xhttp, err := stream.GetEffectiveTransportSettings()
			if err != nil || stream.GetEffectiveProtocol() != "xhttp" {
				t.Fatal("incorrect XHTTP transport")
			}
			http := xhttp.(*splithttp.Config)
			if http.GetNormalizedPath() != "/0123456789abcdef0123456789abcdef/" {
				t.Fatal("incorrect XHTTP path")
			}
			settings, err := stream.GetEffectiveSecuritySettings()
			if err != nil {
				t.Fatal(err)
			}
			switch v := settings.(type) {
			case *tls.Config:
				if security != "tls" || http.Host != "http.example.org" || http.Mode != "packet-up" ||
					v.ServerName != "tls.example.org" || v.Fingerprint != "firefox" || v.DisableSystemRoot ||
					len(v.NextProtocol) != 2 || v.NextProtocol[0] != "h2" || v.NextProtocol[1] != "http/1.1" {
					t.Fatal("incorrect TLS or HTTP options")
				}
			case *reality.Config:
				if security != "reality" || http.Host != "" || http.Mode != "auto" ||
					v.ServerName != "tls.example.org" || v.Fingerprint != "firefox" || len(v.PublicKey) != 32 ||
					len(v.ShortId) != 8 || v.ShortId[0] != 1 || v.SpiderX != "/" || v.Show {
					t.Fatal("incorrect Reality or HTTP options")
				}
			default:
				t.Fatal("missing transport security")
			}

			packets := newPacketStub()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			e, err := Start(ctx, Options{Profile: p, Endpoint: fixtureAddr, Packets: packets, Protect: noDial(t)})
			if err != nil {
				t.Fatal(err)
			}
			cancel()
			ensureDone(t, e)
			var callers sync.WaitGroup
			for range 3 {
				callers.Go(func() {
					if err := e.Close(); err != nil {
						t.Error(err)
					}
				})
			}
			callers.Wait()
			if packets.closes.Load() != 1 {
				t.Fatal("packet I/O not closed exactly once")
			}
		})
	}
}

func TestStartWithoutProtector(t *testing.T) {
	p := newPacketStub()
	e, err := Start(t.Context(), Options{Profile: fixture(t, "tls"), Endpoint: fixtureAddr, Packets: p})
	if e != nil || err != errConfig || p.closes.Load() != 1 {
		t.Fatalf("unexpected result: err=%v, packet closes=%d", err, p.closes.Load())
	}
}

func TestRelayDialGate(t *testing.T) {
	ctx, cancel := context.WithCancelCause(t.Context())
	defer cancel(nil)
	ep := netip.AddrPortFrom(fixtureAddr, 443)
	client, peer := net.Pipe()
	defer peer.Close()
	calls := 0
	gate := &dialGate{ctx: ctx, endpoint: ep, conns: make(map[*protectedConn]struct{}),
		stream: func(ctx context.Context) (net.Conn, error) {
			calls++
			if _, ok := ctx.Deadline(); !ok {
				t.Fatal("unbounded relay request")
			}
			if calls == 1 {
				return nil, errPrivate
			}
			return client, nil
		}}
	if _, err := gate.dial(ctx, netip.AddrPortFrom(fixtureAddr, 444)); err != errDial || calls != 0 {
		t.Fatal("unexpected relay request")
	}
	if _, err := gate.dial(ctx, ep); err != errDial || calls != 1 {
		t.Fatal("relay failure not isolated")
	}
	conn, err := gate.dial(ctx, ep)
	if err != nil || conn == nil || calls != 2 {
		t.Fatal("relay not connected")
	}
	cancel(nil)
	gate.close()
	if err := peer.SetWriteDeadline(time.Now().Add(time.Second)); err != nil && !errors.Is(err, io.ErrClosedPipe) {
		t.Fatal(err)
	}
	if _, err := peer.Write([]byte{0}); !errors.Is(err, io.ErrClosedPipe) {
		t.Fatal("relay not closed")
	}
	if _, err := gate.dial(t.Context(), ep); err != errDial || calls != 2 {
		t.Fatal("retired relay reused")
	}
}

func TestRelayAndProtectorAreExclusive(t *testing.T) {
	packets := newPacketStub()
	e, err := Start(t.Context(), Options{
		Profile: fixture(t, "tls"), Endpoint: fixtureAddr, Packets: packets, Protect: noDial(t),
		DialStream: func(context.Context) (net.Conn, error) {
			t.Error("ambiguous configuration opened a connection")
			return nil, errPrivate
		},
	})
	if e != nil || err != errConfig || packets.closes.Load() != 1 {
		t.Fatal("ambiguous transport configuration did not fail closed")
	}
}

func TestPacketFailures(t *testing.T) {
	for _, tc := range []struct {
		name string
		fail error
		feed []byte
	}{
		{"read", errRead, nil},
		{"write", errWrite, ipv4Packet(6)}, // A SYN causes a local SYN+ACK without an outbound dial.
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := newPacketStub()
			p.packets <- tc.feed
			e, err := Start(t.Context(), Options{Profile: fixture(t, "tls"), Endpoint: fixtureAddr, Packets: p, MTU: 1500, Protect: noDial(t)})
			if err != nil {
				t.Fatal(err)
			}
			ensureDone(t, e)
			if err := e.Close(); err != tc.fail || p.closes.Load() != 1 {
				t.Fatalf("unexpected result: err=%v, packet closes=%d", err, p.closes.Load())
			}
		})
	}
}

func TestProtectFailureStopsEngine(t *testing.T) {
	p := newPacketStub()
	p.packets <- ipv4Packet(17)
	var calls atomic.Int32
	e, err := Start(t.Context(), Options{
		Profile: fixture(t, "tls"), Endpoint: fixtureAddr, Packets: p,
		Protect: func(network, address string, fd uintptr) error {
			calls.Add(1)
			if network != "tcp4" || address != "203.0.113.42:443" {
				t.Error("unexpected protected socket destination")
			}
			// The socket will never connect after this callback fails.
			return errPrivate
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	ensureDone(t, e)
	if err := e.Close(); err != errProtect || calls.Load() == 0 || p.closes.Load() != 1 {
		t.Fatalf("unexpected result: err=%v, protector calls=%d, packet closes=%d", err, calls.Load(), p.closes.Load())
	}
}

func TestProtectedDialerRejectsOtherSockets(t *testing.T) {
	ctx, cancel := context.WithCancelCause(t.Context())
	gate := &dialGate{ctx: ctx, fail: cancel, endpoint: netip.AddrPortFrom(fixtureAddr, 443), protect: noDial(t)}
	settings := new(internet.SocketConfig)
	gate.register(settings)
	defer func() { cancel(nil); gate.close() }()

	ip := xnet.IPAddress(fixtureAddr.AsSlice())
	dialer := protectedDialer{}
	for _, tc := range []struct {
		dst  xnet.Destination
		sock *internet.SocketConfig
	}{
		{xnet.TCPDestination(ip, 443), nil},
		{xnet.TCPDestination(ip, 443), new(internet.SocketConfig)},
		{xnet.TCPDestination(ip, 444), settings},
		{xnet.TCPDestination(xnet.ParseAddress("203.0.113.43"), 443), settings},
		{xnet.TCPDestination(xnet.DomainAddress("vps.example.org"), 443), settings},
		{xnet.UDPDestination(ip, 443), settings},
	} {
		if conn, err := dialer.Dial(ctx, nil, tc.dst, tc.sock); conn != nil || err != errDial {
			t.Fatal("unauthorized socket was not rejected")
		}
	}
}

func TestPacketAdmission(t *testing.T) {
	if !admitPacket(ipv4Packet(6)) || !admitPacket(ipv4Packet(17)) {
		t.Fatal("IPv4 TCP or UDP rejected")
	}
	v6 := ipv4Packet(6)
	v6[0] = 0x60
	multicast := ipv4Packet(17)
	multicast[16] = 224
	for _, b := range [][]byte{nil, v6, multicast, ipv4Packet(1), ipv4Packet(6)[:20]} {
		if admitPacket(b) {
			t.Fatal("invalid or non-app packet admitted")
		}
	}
}

func TestOutputQueue(t *testing.T) {
	tun := &packetTun{ctx: t.Context(), outgoing: make(chan []byte, 1)}
	header, body := []byte{1}, []byte{2}
	if err := tun.WritePacket(header, body); err != nil {
		t.Fatal(err)
	}
	header[0], body[0] = 3, 4
	if err := tun.WritePacket(header, body); err != nil {
		t.Fatal(err)
	}
	if packet := <-tun.outgoing; len(packet) != 2 || packet[0] != 1 || packet[1] != 2 || len(tun.outgoing) != 0 {
		t.Fatal("queue did not preserve original datagram and drop overflow")
	}
}

type packetStub struct {
	packets chan []byte
	closed  chan struct{}
	closes  atomic.Int32
}

func newPacketStub() *packetStub {
	return &packetStub{packets: make(chan []byte, 1), closed: make(chan struct{})}
}

func (p *packetStub) ReadPacket(b []byte) (int, error) {
	select {
	case packet := <-p.packets:
		if packet == nil {
			return 0, errPrivate
		}
		return copy(b, packet), nil
	case <-p.closed:
		return 0, io.ErrClosedPipe
	}
}

func (*packetStub) WritePacket([]byte) error { return errPrivate }

func (p *packetStub) Close() error {
	if p.closes.Add(1) == 1 {
		close(p.closed)
	}
	return nil
}

func noDial(t *testing.T) func(string, string, uintptr) error {
	return func(string, string, uintptr) error {
		t.Error("unexpected invocation of the socket protector")
		return errPrivate
	}
}

func ensureDone(t *testing.T, e *Engine) {
	t.Helper()
	select {
	case <-e.Done():
	case <-time.After(4 * time.Second):
		e.cancel(nil)
		t.Fatal("engine did not shut down")
	}
}

func ipv4Packet(protocol byte) []byte {
	// 20 bytes of IP header and either a TCP header or UDP with a DNS header.
	b := make([]byte, 40)
	b[0], b[8], b[9] = 0x45, 64, protocol
	binary.BigEndian.PutUint16(b[2:4], uint16(len(b)))
	copy(b[12:16], []byte{10, 0, 0, 2})
	copy(b[16:20], []byte{192, 0, 2, 53})
	binary.BigEndian.PutUint16(b[20:22], 54321)
	if protocol == 17 {
		binary.BigEndian.PutUint16(b[22:24], 53)
		binary.BigEndian.PutUint16(b[24:26], uint16(len(b)-20))
	} else {
		binary.BigEndian.PutUint16(b[22:24], 80)
		b[32], b[33] = 0x50, 0x02
		binary.BigEndian.PutUint16(b[34:36], 65535)
	}
	return b
}
