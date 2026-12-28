package probe

import (
	"context"
	"encoding/binary"
	"net"
	"net/netip"
	"testing"
	"time"

	"golang.org/x/net/dns/dnsmessage"
)

func TestDNSRequiresBothDirections(t *testing.T) {
	source := netip.MustParseAddrPort("192.0.2.1:60031")
	server := netip.MustParseAddrPort("192.0.2.53:53")
	for _, tc := range []struct {
		name            string
		outgoing, reply bool
		wrongPort       bool
		want            bool
	}{
		{name: "both directions", outgoing: true, reply: true, want: true},
		{name: "no tunnel packets"},
		{name: "no query", reply: true},
		{name: "no reply", outgoing: true},
		{name: "wrong socket", outgoing: true, reply: true, wrongPort: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var observer DNS
			ctx, cancel := context.WithTimeout(t.Context(), 150*time.Millisecond)
			defer cancel()
			dial := func(ctx context.Context, _ netip.AddrPort) (net.Conn, error) {
				c, peer := net.Pipe()
				go func() {
					defer peer.Close()
					buf := make([]byte, 512)
					n, err := peer.Read(buf)
					if err != nil {
						return
					}
					var message dnsmessage.Message
					if err := message.Unpack(buf[:n]); err != nil {
						return
					}
					remoteSource := source
					if tc.wrongPort {
						remoteSource = netip.AddrPortFrom(source.Addr(), source.Port()+1)
					}
					if tc.outgoing {
						observer.Outgoing(testUDP(remoteSource, server, buf[:n]))
					}
					message.Response = true
					message.RCode = dnsmessage.RCodeNameError
					response, err := message.Pack()
					if err != nil {
						return
					}
					if tc.reply {
						observer.Incoming(testUDP(server, remoteSource, response))
					}
					_, _ = peer.Write(response)
				}()
				return udpLocal{Conn: c, src: source}, nil
			}
			if got := observer.Check(ctx, server, dial) == nil; got != tc.want {
				t.Fatalf("verification = %v, want %v", got, tc.want)
			}
		})
	}
}

type udpLocal struct {
	net.Conn
	src netip.AddrPort
}

func (c udpLocal) LocalAddr() net.Addr { return net.UDPAddrFromAddrPort(c.src) }

func testUDP(src, dst netip.AddrPort, data []byte) []byte {
	p := make([]byte, 28+len(data))
	p[0], p[9] = 0x45, 17
	binary.BigEndian.PutUint16(p[2:4], uint16(len(p)))
	copy(p[12:16], src.Addr().AsSlice())
	copy(p[16:20], dst.Addr().AsSlice())
	binary.BigEndian.PutUint16(p[20:22], src.Port())
	binary.BigEndian.PutUint16(p[22:24], dst.Port())
	binary.BigEndian.PutUint16(p[24:26], uint16(len(p)-20))
	copy(p[28:], data)
	return p
}
