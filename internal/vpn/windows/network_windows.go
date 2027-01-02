package windows

import (
	"errors"
	"fmt"
	"net/netip"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unsafe"

	win "golang.org/x/sys/windows"
)

// NetworkSnapshot identifies an owned interface and describes only its local
// active routes and DNS server addresses. It is not an atomic snapshot,
// evidence of resolver policy, or an in-tunnel connectivity probe.
type NetworkSnapshot struct {
	GUID       win.GUID
	LUID       uint64
	Routes     []win.MibIpForwardRow2
	DNSServers []netip.Addr
}

// NetworkSnapshot queries IPv4 and IPv6 settings through IP Helper. It does
// not set addresses, routes, metrics or DNS anywhere.
func (s *Session) NetworkSnapshot() (NetworkSnapshot, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.life.Err() != nil {
		return NetworkSnapshot{}, ErrClosed
	}
	ring, ok := s.ring.(*wintunRing)
	if !ok {
		return NetworkSnapshot{}, errors.New("session does not own a Wintun adapter")
	}
	checkIdentity := func() error {
		guid, err := interfaceGUID(s.luid)
		if err != nil {
			return err
		}
		if guid != ring.guid {
			return errors.New("adapter identity changed")
		}
		return nil
	}
	if err := checkIdentity(); err != nil {
		return NetworkSnapshot{}, err
	}
	routes, err := interfaceRoutes(s.luid)
	if err != nil {
		return NetworkSnapshot{}, err
	}
	dns, err := interfaceDNS(s.luid)
	if err != nil {
		return NetworkSnapshot{}, err
	}
	if err := checkIdentity(); err != nil {
		return NetworkSnapshot{}, err
	}
	return NetworkSnapshot{ring.guid, s.luid, routes, dns}, nil
}

var (
	ipHelper                   = win.NewLazySystemDLL("iphlpapi.dll")
	convertInterfaceLUIDToGUID = ipHelper.NewProc("ConvertInterfaceLuidToGuid")
	convertInterfaceGUIDToLUID = ipHelper.NewProc("ConvertInterfaceGuidToLuid")
)

func interfaceGUID(luid uint64) (win.GUID, error) {
	if err := convertInterfaceLUIDToGUID.Find(); err != nil {
		return win.GUID{}, err
	}
	var guid win.GUID
	result, _, _ := convertInterfaceLUIDToGUID.Call(uintptr(unsafe.Pointer(&luid)), uintptr(unsafe.Pointer(&guid)))
	if result != 0 {
		return win.GUID{}, syscall.Errno(uint32(result))
	}
	if guid == (win.GUID{}) {
		return win.GUID{}, errors.New("IP Helper did not return the adapter identity")
	}
	return guid, nil
}

func confirmAdapterRemoved(guid win.GUID) error {
	if guid == (win.GUID{}) {
		return errors.New("cannot confirm adapter removal without its GUID")
	}
	if err := convertInterfaceGUIDToLUID.Find(); err != nil {
		return err
	}
	deadline := time.Now().Add(time.Second)
	for {
		var luid uint64
		result, _, _ := convertInterfaceGUIDToLUID.Call(uintptr(unsafe.Pointer(&guid)), uintptr(unsafe.Pointer(&luid)))
		switch status := syscall.Errno(uint32(result)); status {
		case win.ERROR_FILE_NOT_FOUND, win.ERROR_NOT_FOUND, win.ERROR_INVALID_PARAMETER:
			return nil // Windows reports an unknown GUID as an invalid one.
		case 0:
			if time.Now().After(deadline) {
				return errors.New("Wintun adapter still exists after close")
			}
			time.Sleep(25 * time.Millisecond)
		default:
			return fmt.Errorf("confirm Wintun adapter removal: %w", status)
		}
	}
}

// interfaceActive reports whether an adapter still takes part in networking.
// Windows keeps a disconnected record of an adapter whose process crashed. It
// has no addresses and no routes, and Wintun deletes it before the next use.
func interfaceActive(luid uint64) bool {
	for _, family := range []uint16{win.AF_INET, win.AF_INET6} {
		row := win.MibIpInterfaceRow{Family: family, InterfaceLuid: luid}
		if !isAbsent(win.GetIpInterfaceEntry(&row)) {
			return true // also if Windows cannot tell
		}
	}
	return false
}

// leftAdapter finds an active adapter of an earlier process. Its GUID is zero
// if that process ended before it knew it.
func leftAdapter(guid win.GUID) (bool, error) {
	if guid != (win.GUID{}) {
		var luid uint64
		if nativeStatus(convertInterfaceGUIDToLUID, uintptr(unsafe.Pointer(&guid)), uintptr(unsafe.Pointer(&luid))) != nil {
			return false, nil
		}
		return interfaceActive(luid), nil
	}
	found := false
	err := eachAdapter(func(a *win.IpAdapterAddresses) bool {
		found = strings.HasPrefix(win.UTF16PtrToString(a.FriendlyName), adapterPrefix) && interfaceActive(a.Luid)
		return !found
	})
	return found, err
}

func interfaceRoutes(luid uint64) ([]win.MibIpForwardRow2, error) {
	var table *win.MibIpForwardTable2
	if err := win.GetIpForwardTable2(win.AF_UNSPEC, &table); err != nil {
		return nil, fmt.Errorf("list active routes: %w", err)
	}
	if table == nil {
		return nil, errors.New("IP Helper did not return an active route table")
	}
	defer win.FreeMibTable(unsafe.Pointer(table))
	var routes []win.MibIpForwardRow2
	for _, route := range table.Rows() {
		if route.InterfaceLuid == luid {
			routes = append(routes, route)
		}
	}
	return routes, nil
}

func interfaceDNS(luid uint64) (addrs []netip.Addr, err error) {
	err = errors.Join(eachAdapter(func(a *win.IpAdapterAddresses) bool {
		if a.Luid != luid {
			return true
		}
		addrs, err = adapterDNS(a)
		luid = 0
		return false
	}), err)
	if err == nil && luid != 0 {
		err = errors.New("owned adapter missing from IP Helper DNS table")
	}
	return addrs, err
}

// dhcpServer returns the server that leases the IPv4 address of an adapter, or
// an invalid address if that one is fixed.
func dhcpServer(luid uint64) (server netip.Addr, err error) {
	err = eachAdapter(func(a *win.IpAdapterAddresses) bool {
		if a.Luid != luid {
			return true
		}
		if ip, ok := netip.AddrFromSlice(a.Dhcpv4Server.IP()); ok && ip.Unmap().Is4() {
			server = ip.Unmap()
		}
		return false
	})
	return server, err
}

// eachAdapter calls f for the adapters of this computer until it returns false.
func eachAdapter(f func(*win.IpAdapterAddresses) bool) error {
	const flags = win.GAA_FLAG_SKIP_UNICAST | win.GAA_FLAG_SKIP_ANYCAST | win.GAA_FLAG_SKIP_MULTICAST |
		win.GAA_FLAG_INCLUDE_ALL_INTERFACES
	size := uint32(15 * 1024) // Recommended initial size for GetAdaptersAddresses.
	for attempt := 0; attempt < 3 && size <= 8<<20; attempt++ {
		buf := make([]byte, size)
		head := (*win.IpAdapterAddresses)(unsafe.Pointer(&buf[0]))
		err := win.GetAdaptersAddresses(win.AF_UNSPEC, flags, 0, head, &size)
		if errors.Is(err, win.ERROR_BUFFER_OVERFLOW) {
			continue
		}
		if err != nil {
			return fmt.Errorf("list adapters: %w", err)
		}
		for a := head; a != nil && f(a); a = a.Next {
		}
		runtime.KeepAlive(buf)
		return nil
	}
	return errors.New("the adapter table changed its size or exceeded its limit")
}

var unsetDNS = netip.MustParsePrefix("fec0:0:0:ffff::/64")

func adapterDNS(adapter *win.IpAdapterAddresses) ([]netip.Addr, error) {
	var addrs []netip.Addr
	for server := adapter.FirstDnsServerAddress; server != nil; server = server.Next {
		if server.Address.Sockaddr == nil || server.Address.SockaddrLength < 0 {
			return nil, errors.New("invalid adapter DNS server address")
		}
		ip, ok := netip.AddrFromSlice(server.Address.IP())
		if !ok {
			return nil, errors.New("invalid adapter DNS server address family")
		}
		// Windows lists these obsolete addresses on every adapter that has
		// no IPv6 server. Nothing answers there.
		if unsetDNS.Contains(ip) {
			continue
		}
		if ip.Is6() {
			scope := (*win.RawSockaddrInet6)(unsafe.Pointer(server.Address.Sockaddr)).Scope_id
			if scope != 0 {
				ip = ip.WithZone(strconv.FormatUint(uint64(scope), 10))
			}
		}
		addrs = append(addrs, ip.Unmap())
	}
	return addrs, nil
}
