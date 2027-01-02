//go:build linux && !android && (amd64 || arm64)

package linux

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/honorens/tunvi/internal/vpn"
	"github.com/vishvananda/netlink"
	"golang.org/x/sys/unix"
)

func testPlan() policyPlan {
	return policyPlan{
		Token: "bacdf190ffa01230", TUN: 21, Uplink: 5, UplinkName: "eth7",
		Endpoint: netip.MustParseAddr("1.2.3.4"), Source: netip.MustParseAddr("192.168.7.2"),
		Gateway: netip.MustParseAddr("192.168.7.1"), DNS: netip.MustParseAddr("1.2.3.5"),
	}
}

func TestPolicyPlanSeparatesPhysicalRelayAndCapture(t *testing.T) {
	p := testPlan()
	if !p.valid() || p.relayTable() == p.captureTable() {
		t.Fatal("plan is invalid or route tables collide")
	}
	rules := p.rules()
	if len(rules) != 2 || rules[0].Table != p.relayTable() || rules[0].Mark != p.mark() ||
		rules[0].Mask == nil || *rules[0].Mask != ^uint32(0) || rules[0].Priority >= rules[1].Priority ||
		rules[1].Table != p.captureTable() || rules[1].Mark != 0 {
		t.Fatalf("invalid policy rule separation: %+v", rules)
	}
	for _, hook := range []string{"output", "postrouting"} {
		guard := p.guard()
		required := []string{
			"hook " + hook,
			fmt.Sprintf("%s meta nfproto ipv4 oif 21 oifname %q accept", hook, p.name()),
			fmt.Sprintf("%s oif 5 oifname \"eth7\" meta mark %#x meta skuid 0 ip saddr 192.168.7.2 ip daddr 1.2.3.4 tcp dport 443 accept", hook, p.mark()),
		}
		for _, line := range required {
			if !strings.Contains(guard, line) {
				t.Errorf("guard is missing %q", line)
			}
		}
	}
	if strings.Count(p.guard(), "policy drop") != 3 || strings.Contains(p.guard(), p.DNS.String()) {
		t.Fatal("guard has an unexpected policy or a physical DNS exception")
	}
	p.UplinkName = "bad\"\nadd rule"
	if p.valid() {
		t.Fatal("admitted an unsafe interface name")
	}
}

func TestDesktopCancelsOnlyCurrentRun(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	d := &desktopDriver{}
	if err := d.Connect(t.Context(), vpn.Request{Policy: vpn.RussiaBypass}); err != vpn.CodeUnsupported {
		t.Fatalf("unsupported split routing = %v", err)
	}
	d.run = &desktopRun{ctx: ctx, cancel: cancel}
	if err := d.Cancel(t.Context()); err != nil || ctx.Err() == nil {
		t.Fatalf("Cancel = %v, context = %v", err, ctx.Err())
	}
	d.update(d.run, vpn.SystemSnapshot{State: vpn.Connected, ProbeVerified: true})
	if s, err := d.Query(t.Context()); err != nil || s.State != vpn.Disconnecting || s.ProbeVerified {
		t.Fatalf("late probe resurrected a canceled run: %+v, %v", s, err)
	}
}

func TestStubConfigurationRefusesCompetingNSSOrNameserver(t *testing.T) {
	const stub = "nameserver 127.0.0.53\noptions edns0 trust-ad\nsearch .\n"
	const nss = "passwd: files\nhosts: files resolve [!UNAVAIL=return] dns # comment\n"
	if !supportedStub(stub, nss) {
		t.Fatal("refused supported stub configuration")
	}
	for _, tc := range []struct{ stub, nss string }{
		{stub + "nameserver 127.0.0.54\n", nss},
		{stub + "search lan\n", nss},
		{stub + "options ndots:5\n", nss},
		{stub, "hosts: files mdns4 dns\n"},
		{stub, nss + "hosts: dns\n"},
		{"nameserver 8.8.8.8\n", nss},
	} {
		if supportedStub(tc.stub, tc.nss) {
			t.Errorf("admitted unsupported settings: %+v", tc)
		}
	}
}

func TestCanceledDialKeepsChannelAndDiscardsItsAnswer(t *testing.T) {
	app, helper := testControlPair(t)
	p := helperPipe{channel: app, lock: make(chan struct{}, 1)}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	canceled := make(chan error, 1)
	go func() {
		_, err := p.dial(ctx)
		canceled <- err
	}()
	got, _, err := helper.Receive()
	if err != nil || got.Op != Dial {
		t.Fatalf("Dial request = %+v, %v", got, err)
	}
	cancel()
	select {
	case err := <-canceled:
		if err == nil {
			t.Fatal("canceled Dial succeeded")
		}
	case <-time.After(time.Second):
		t.Fatal("canceled Dial did not unblock")
	}
	// The helper answers late. Closing the channel instead would end the guard
	// of the kill switch, and the next Dial must not get this stream.
	answer := func() *net.UnixConn {
		t.Helper()
		stream, file, err := socketPair(unix.SOCK_STREAM)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { stream.Close() })
		defer file.Close()
		if err := helper.Send(ControlPacket{Op: StreamReady}, file); err != nil {
			t.Fatal(err)
		}
		if err := stream.SetDeadline(time.Now().Add(3 * time.Second)); err != nil {
			t.Fatal(err)
		}
		return stream
	}
	type dialed struct {
		conn net.Conn
		err  error
	}
	next := make(chan dialed, 1)
	go func() {
		conn, err := p.dial(t.Context())
		next <- dialed{conn, err}
	}()
	late := answer()
	if got, _, err := helper.Receive(); err != nil || got.Op != Dial {
		t.Fatalf("second Dial request = %+v, %v", got, err)
	}
	own := answer()
	d := <-next
	if d.err != nil {
		t.Fatalf("the channel did not survive a canceled Dial: %v", d.err)
	}
	defer d.conn.Close()
	if n, err := late.Read(make([]byte, 1)); n != 0 || !errors.Is(err, io.EOF) {
		t.Fatalf("the late stream is still open: %d, %v", n, err)
	}
	if _, err := own.Write([]byte{'x'}); err != nil {
		t.Fatal(err)
	}
	b := make([]byte, 1)
	if _, err := io.ReadFull(d.conn, b); err != nil || b[0] != 'x' {
		t.Fatalf("the second Dial got another stream: %q, %v", b, err)
	}
}

func TestPacketRelayRejectsOversizedDatagram(t *testing.T) {
	local, raw, err := socketPair(unix.SOCK_SEQPACKET)
	if err != nil {
		t.Fatal(err)
	}
	defer local.Close()
	peer, err := takePacketRelay(raw)
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	if _, err := local.Write(make([]byte, tunnelMTU+1)); err != nil {
		t.Fatal(err)
	}
	if _, err := peer.ReadPacket(make([]byte, tunnelMTU)); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("oversized ReadPacket: %v", err)
	}
}

func TestPolicyInIsolatedNamespace(t *testing.T) {
	requireIsolatedNamespace(t)
	ctx := t.Context()
	o, err := openPolicy()
	if err != nil {
		t.Fatal(err)
	}
	defer o.close()
	p := testPlan()
	uplink := &netlink.Dummy{LinkAttrs: netlink.LinkAttrs{Name: p.UplinkName}}
	if err := o.h.LinkAdd(uplink); err != nil {
		t.Fatal(err)
	}
	defer o.h.LinkDel(uplink)
	p.Uplink = uplink.Index
	if err := o.h.LinkSetUp(uplink); err != nil {
		t.Fatal(err)
	}
	address := &net.IPNet{IP: net.IP(p.Source.AsSlice()), Mask: net.CIDRMask(24, 32)}
	if err := o.h.AddrAdd(uplink, &netlink.Addr{IPNet: address}); err != nil {
		t.Fatal(err)
	}
	tun, name, err := openOwnedTUN(p.name())
	if err != nil {
		t.Fatal(err)
	}
	defer tun.Close()
	link, err := o.h.LinkByName(name)
	if err != nil {
		t.Fatal(err)
	}
	p.TUN = link.Attrs().Index
	if err := o.h.LinkSetUp(link); err != nil {
		t.Fatal(err)
	}
	if err := o.h.AddrAdd(link, &netlink.Addr{
		IPNet: &net.IPNet{IP: net.IP(tunnelAddress.AsSlice()), Mask: net.CIDRMask(32, 32)},
		Flags: unix.IFA_F_NOPREFIXROUTE,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := nft(ctx, o.nft, p.guard(), "-f", "-"); err != nil {
		t.Fatalf("kernel rejected guard transaction: %v", err)
	}
	defer nft(ctx, o.nft, "delete table inet "+p.table()+"\n", "-f", "-")
	raw, err := nft(ctx, o.nft, "", "-j", "-a", "list", "table", "inet", p.table())
	if err != nil || !onlyGuard(raw, p) {
		t.Fatalf("installed guard doesn't have the expected shape: %v", err)
	}
	routes := p.routes()
	for _, route := range routes {
		if err := o.h.RouteAdd(&route); err != nil {
			t.Fatalf("kernel rejected owned route %v: %v", route, err)
		}
		defer o.h.RouteDel(&route)
	}
	for _, rule := range p.rules() {
		if err := o.h.RuleAdd(&rule); err != nil {
			t.Fatal(err)
		}
		defer o.h.RuleDel(&rule)
	}
	// An uplink that goes down takes its route along; the kill switch repairs it.
	o.plan = p
	if err := o.h.LinkSetDown(uplink); err != nil {
		t.Fatal(err)
	}
	if got, err := getRoutes(o.h, p.relayTable()); err != nil || len(got) != 1 {
		t.Fatalf("routes without the uplink: %+v, %v", got, err)
	}
	if err := o.h.LinkSetUp(uplink); err != nil {
		t.Fatal(err)
	}
	o.repair(ctx)
	if got, err := getRoutes(o.h, p.relayTable()); err != nil || len(got) != 2 {
		t.Fatalf("routes after the repair: %+v, %v", got, err)
	}
	if !checkRules(o.h, &p) {
		t.Fatal("kernel's rules do not match the policy")
	}
	for mark, index := range map[uint32]int{0: p.TUN, p.mark(): p.Uplink} {
		got, err := o.h.RouteGetWithOptions(net.IP(p.Endpoint.AsSlice()), &netlink.RouteGetOptions{Mark: mark})
		if err != nil || len(got) != 1 || got[0].LinkIndex != index {
			t.Fatalf("route with mark %#x: %+v, %v", mark, got, err)
		}
	}
	if err := o.h.RouteDel(&routes[1]); err != nil {
		t.Fatal(err)
	}
	if got, err := o.h.RouteGetWithOptions(net.IP(p.Endpoint.AsSlice()), &netlink.RouteGetOptions{Mark: p.mark()}); err == nil {
		t.Fatalf("marked lookup fell back after loss of pinned route: %+v", got)
	}
}
