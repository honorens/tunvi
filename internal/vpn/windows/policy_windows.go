package windows

import (
	"context"
	"errors"
	"math"
	"math/bits"
	"net"
	"net/netip"
	"runtime"
	"slices"
	"syscall"
	"unsafe"

	win "golang.org/x/sys/windows"
)

var (
	bestRoute       = ipHelper.NewProc("GetBestRoute2")
	initRoute       = ipHelper.NewProc("InitializeIpForwardEntry")
	createRoute     = ipHelper.NewProc("CreateIpForwardEntry2")
	deleteRoute     = ipHelper.NewProc("DeleteIpForwardEntry2")
	initAddress     = ipHelper.NewProc("InitializeUnicastIpAddressEntry")
	createAddress   = ipHelper.NewProc("CreateUnicastIpAddressEntry")
	deleteAddress   = ipHelper.NewProc("DeleteUnicastIpAddressEntry")
	setInterfaceDNS = ipHelper.NewProc("SetInterfaceDnsSettings")

	tun4Addr  = netip.MustParseAddr("198.18.175.1")
	tun6Addr  = netip.MustParseAddr("fd25:444c:dd77:55cd::1")
	tunRoutes = [...]netip.Prefix{
		netip.MustParsePrefix("0.0.0.0/1"), netip.MustParsePrefix("128.0.0.0/1"),
		netip.MustParsePrefix("::/1"), netip.MustParsePrefix("8000::/1"),
	}
)

var errPolicy = errors.New("Windows strict VPN policy unavailable")

type dnsSettings struct {
	version         uint32
	flags           uint64
	domain          *uint16
	nameserver      *uint16
	search          *uint16
	registerDNS     uint32
	registerAdapter uint32
	llmnr           uint32
	queryAdapter    uint32
	profileDNS      *uint16
}

// ipInterfaceRowSize is the size of MIB_IPINTERFACE_ROW. The declaration in
// x/sys is longer, because it gives the two offload bit fields at the end four
// bytes instead of one. Everything before them is at the right place.
const ipInterfaceRowSize = 168

func preflightPolicy() error {
	if runtime.GOARCH != "amd64" && runtime.GOARCH != "arm64" {
		return errPolicy
	}
	for _, proc := range []*win.LazyProc{bestRoute, initRoute, createRoute, deleteRoute,
		initAddress, createAddress, deleteAddress, setInterfaceDNS, regFlush} {
		if err := proc.Find(); err != nil {
			return err
		}
	}
	// Forwarding/weak hosts or an existing split route need an explicit
	// composition policy. Do not rely on changing another interface.
	var interfaces *win.MibIpInterfaceTable
	if err := win.GetIpInterfaceTable(win.AF_UNSPEC, &interfaces); err != nil {
		return err
	}
	defer win.FreeMibTable(unsafe.Pointer(interfaces))
	for i := range interfaces.NumEntries {
		row := (*win.MibIpInterfaceRow)(unsafe.Add(unsafe.Pointer(&interfaces.Table[0]), uintptr(i)*ipInterfaceRowSize))
		if row.Connected != 0 && (row.ForwardingEnabled != 0 || row.WeakHostSend != 0 || row.WeakHostReceive != 0) {
			return errPolicy
		}
	}
	var routes *win.MibIpForwardTable2
	if err := win.GetIpForwardTable2(win.AF_UNSPEC, &routes); err != nil {
		return err
	}
	defer win.FreeMibTable(unsafe.Pointer(routes))
	for _, row := range routes.Rows() {
		addr := rawAddr(row.DestinationPrefix.Prefix)
		if !addr.IsValid() {
			return errPolicy
		}
		prefix := netip.PrefixFrom(addr, int(row.DestinationPrefix.PrefixLength))
		if row.DestinationPrefix.PrefixLength == 1 ||
			(row.DestinationPrefix.PrefixLength > 0 && (prefix.Contains(tun4Addr) || prefix.Contains(tun6Addr))) {
			return errPolicy
		}
	}
	return nil
}

func rawIP(addr netip.Addr) (out win.RawSockaddrInet) {
	if addr.Is4() {
		*(*win.RawSockaddrInet4)(unsafe.Pointer(&out)) = win.RawSockaddrInet4{Family: win.AF_INET, Addr: addr.As4()}
	} else {
		*(*win.RawSockaddrInet6)(unsafe.Pointer(&out)) = win.RawSockaddrInet6{Family: win.AF_INET6, Addr: addr.As16()}
	}
	return
}

func rawAddr(raw win.RawSockaddrInet) netip.Addr {
	switch raw.Family {
	case win.AF_INET:
		return netip.AddrFrom4((*win.RawSockaddrInet4)(unsafe.Pointer(&raw)).Addr)
	case win.AF_INET6:
		return netip.AddrFrom16((*win.RawSockaddrInet6)(unsafe.Pointer(&raw)).Addr)
	default:
		return netip.Addr{}
	}
}

type linkBinding struct {
	index  uint32
	luid   uint64
	guid   win.GUID
	source netip.Addr
}

func selectLink(addr netip.Addr, index uint32) (linkBinding, error) {
	var row win.MibIpForwardRow2
	var source win.RawSockaddrInet
	dst := rawIP(addr)
	if err := nativeStatus(bestRoute, 0, uintptr(index), 0, uintptr(unsafe.Pointer(&dst)), 0,
		uintptr(unsafe.Pointer(&row)), uintptr(unsafe.Pointer(&source))); err != nil {
		return linkBinding{}, err
	}
	ip := rawAddr(source)
	if row.InterfaceIndex == 0 || row.InterfaceLuid == 0 || index != 0 && row.InterfaceIndex != index ||
		!ip.IsGlobalUnicast() || ip.Is4() != addr.Is4() {
		return linkBinding{}, errPolicy
	}
	guid, err := interfaceGUID(row.InterfaceLuid)
	return linkBinding{row.InterfaceIndex, row.InterfaceLuid, guid, ip}, err
}

func (l linkBinding) dial(ctx context.Context, network string, dst netip.AddrPort) (net.Conn, error) {
	// Check the constrained route; after split routes are installed an
	// unconstrained lookup would return the newly-created tunnel itself.
	if current, err := selectLink(dst.Addr(), l.index); err != nil || current != l {
		return nil, errPolicy
	}
	ip := net.IP(l.source.AsSlice())
	d := net.Dialer{ControlContext: func(ctx context.Context, actual, target string, raw syscall.RawConn) error {
		if ctx.Err() != nil || actual != network || target != dst.String() {
			return errPolicy
		}
		var sockErr error
		if err := raw.Control(func(fd uintptr) {
			// Windows IP_UNICAST_IF expects the IPv4 index in network
			// byte order. Both supported architectures are little-endian.
			const ipUnicastIF = 31
			sockErr = win.SetsockoptInt(win.Handle(fd), win.IPPROTO_IP, ipUnicastIF, int(bits.ReverseBytes32(l.index)))
		}); err != nil {
			return err
		}
		return sockErr
	}}
	switch network {
	case "tcp4":
		d.LocalAddr = &net.TCPAddr{IP: ip}
		d.SetMultipathTCP(false)
	case "udp4":
		d.LocalAddr = &net.UDPAddr{IP: ip}
	default:
		return nil, errPolicy
	}
	return d.DialContext(ctx, network, dst.String())
}

type adapterPolicy struct {
	s          *Session
	guid       win.GUID
	dns        netip.Addr
	changedDNS bool
	ipv6       bool
	routes     []win.MibIpForwardRow2
	addrs      []win.MibUnicastIpAddressRow
}

func (p *adapterPolicy) exactAdapter() error {
	guid, err := interfaceGUID(p.s.LUID())
	if err != nil || guid != p.guid {
		return errPolicy
	}
	return nil
}

func (p *adapterPolicy) apply(ctx context.Context) error {
	if err := p.exactAdapter(); err != nil {
		return err
	}
	for _, addr := range []netip.Addr{tun4Addr, tun6Addr} {
		if err := ctx.Err(); err != nil {
			return err
		}
		if addr.Is6() && !p.ipv6 {
			continue
		}
		var row win.MibUnicastIpAddressRow
		initAddress.Call(uintptr(unsafe.Pointer(&row)))
		raw := rawIP(addr)
		row.Address = *(*win.RawSockaddrInet6)(unsafe.Pointer(&raw))
		row.InterfaceLuid = p.s.LUID()
		row.OnLinkPrefixLength = uint8(addr.BitLen())
		row.PreferredLifetime, row.ValidLifetime, row.DadState = math.MaxUint32, math.MaxUint32, win.IpDadStatePreferred
		if err := nativeStatus(createAddress, uintptr(unsafe.Pointer(&row))); err != nil {
			return err
		}
		if err := win.GetUnicastIpAddressEntry(&row); err != nil {
			return err // Exact adapter close is still required.
		}
		p.addrs = append(p.addrs, row)
	}
	for _, prefix := range tunRoutes {
		if err := ctx.Err(); err != nil {
			return err
		}
		if prefix.Addr().Is6() && !p.ipv6 {
			continue
		}
		var row win.MibIpForwardRow2
		initRoute.Call(uintptr(unsafe.Pointer(&row)))
		row.InterfaceLuid = p.s.LUID()
		row.DestinationPrefix = win.IpAddressPrefix{Prefix: rawIP(prefix.Addr()), PrefixLength: 1}
		row.NextHop = rawIP(netip.IPv6Unspecified())
		if prefix.Addr().Is4() {
			row.NextHop = rawIP(netip.IPv4Unspecified())
		}
		row.Protocol, row.Metric = win.MIB_IPPROTO_NETMGMT, 0
		if err := nativeStatus(createRoute, uintptr(unsafe.Pointer(&row))); err != nil {
			return err
		}
		if err := win.GetIpForwardEntry2(&row); err != nil {
			return err
		}
		p.routes = append(p.routes, row)
	}
	before, err := interfaceDNS(p.s.LUID())
	if err != nil || len(before) != 0 {
		return errPolicy
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	p.changedDNS = true // Even a failed native setter needs observation.
	return putDNS(p.guid, p.dns.String())
}

func putDNS(guid win.GUID, value string) error {
	settings := dnsSettings{version: 1, flags: 2 /* DNS_SETTING_NAMESERVER */, nameserver: win.StringToUTF16Ptr(value)}
	switch runtime.GOARCH {
	case "amd64":
		// AMD64 passes a 16-byte struct indirectly.
		return nativeStatus(setInterfaceDNS, uintptr(unsafe.Pointer(&guid)), uintptr(unsafe.Pointer(&settings)))
	case "arm64":
		words := *(*[2]uintptr)(unsafe.Pointer(&guid))
		return nativeStatus(setInterfaceDNS, words[0], words[1], uintptr(unsafe.Pointer(&settings)))
	default:
		return errPolicy
	}
}

func (p *adapterPolicy) verify() bool {
	if p.exactAdapter() != nil {
		return false
	}
	dns, err := interfaceDNS(p.s.LUID())
	if err != nil || !slices.Equal(dns, []netip.Addr{p.dns}) {
		return false
	}
	for _, want := range p.routes {
		got := want
		if win.GetIpForwardEntry2(&got) != nil || !sameRoute(got, want) {
			return false
		}
	}
	for _, want := range p.addrs {
		got := want
		if win.GetUnicastIpAddressEntry(&got) != nil || got.DadState != win.IpDadStatePreferred ||
			got.CreationTimeStamp != want.CreationTimeStamp || got.OnLinkPrefixLength != want.OnLinkPrefixLength {
			return false
		}
	}
	return p.exactAdapter() == nil
}

func sameRoute(got, want win.MibIpForwardRow2) bool {
	got.Age, want.Age = 0, 0 // Only the kernel-maintained age may differ.
	return got == want
}

func (p *adapterPolicy) rollback() (err error) {
	if !p.changedDNS && len(p.routes) == 0 && len(p.addrs) == 0 {
		return nil
	}
	if err := p.exactAdapter(); err != nil {
		return err
	}
	if p.changedDNS {
		dns, e := interfaceDNS(p.s.LUID())
		switch {
		case e != nil:
			err = errors.Join(err, e)
		case slices.Equal(dns, []netip.Addr{p.dns}):
			err = errors.Join(err, putDNS(p.guid, ""))
			dns, e = interfaceDNS(p.s.LUID())
			if e != nil || len(dns) != 0 {
				err = errors.Join(err, errPolicy)
			}
		case len(dns) != 0:
			err = errors.Join(err, errPolicy) // Ambiguous, do not reset it.
		}
	}
	for i := len(p.routes) - 1; i >= 0; i-- {
		want := p.routes[i]
		got := want
		switch e := win.GetIpForwardEntry2(&got); {
		case isAbsent(e):
		case e != nil || !sameRoute(got, want):
			err = errors.Join(err, errPolicy)
		default:
			err = errors.Join(err, nativeStatus(deleteRoute, uintptr(unsafe.Pointer(&got))))
		}
	}
	for i := len(p.addrs) - 1; i >= 0; i-- {
		want := p.addrs[i]
		got := want
		switch e := win.GetUnicastIpAddressEntry(&got); {
		case isAbsent(e):
		case e != nil || got.CreationTimeStamp != want.CreationTimeStamp ||
			got.OnLinkPrefixLength != want.OnLinkPrefixLength:
			err = errors.Join(err, errPolicy)
		default:
			err = errors.Join(err, nativeStatus(deleteAddress, uintptr(unsafe.Pointer(&got))))
		}
	}
	return err
}

func isAbsent(err error) bool {
	return errors.Is(err, win.ERROR_NOT_FOUND) || errors.Is(err, win.ERROR_FILE_NOT_FOUND)
}
