package windows

import (
	"errors"
	"fmt"
	"net/netip"
	"runtime"
	"strconv"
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
		case win.ERROR_FILE_NOT_FOUND, win.ERROR_NOT_FOUND:
			return nil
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

func interfaceDNS(luid uint64) ([]netip.Addr, error) {
	const flags = win.GAA_FLAG_SKIP_UNICAST | win.GAA_FLAG_SKIP_ANYCAST | win.GAA_FLAG_SKIP_MULTICAST |
		win.GAA_FLAG_SKIP_FRIENDLY_NAME | win.GAA_FLAG_INCLUDE_ALL_INTERFACES
	size := uint32(15 * 1024) // Recommended initial size for GetAdaptersAddresses.
	for attempt := 0; attempt < 3 && size <= 8<<20; attempt++ {
		buf := make([]byte, size)
		head := (*win.IpAdapterAddresses)(unsafe.Pointer(&buf[0]))
		err := win.GetAdaptersAddresses(win.AF_UNSPEC, flags, 0, head, &size)
		if errors.Is(err, win.ERROR_BUFFER_OVERFLOW) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("list adapter DNS servers: %w", err)
		}
		addrs, err := adapterDNS(head, luid)
		runtime.KeepAlive(buf)
		return addrs, err
	}
	return nil, errors.New("adapter DNS table changed size or exceeded its limit")
}

func adapterDNS(head *win.IpAdapterAddresses, luid uint64) ([]netip.Addr, error) {
	for adapter := head; adapter != nil; adapter = adapter.Next {
		if adapter.Luid != luid {
			continue
		}
		var addrs []netip.Addr
		for server := adapter.FirstDnsServerAddress; server != nil; server = server.Next {
			if server.Address.Sockaddr == nil || server.Address.SockaddrLength < 0 {
				return nil, errors.New("invalid adapter DNS server address")
			}
			ip, ok := netip.AddrFromSlice(server.Address.IP())
			if !ok {
				return nil, errors.New("invalid adapter DNS server address family")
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
	return nil, errors.New("owned adapter missing from IP Helper DNS table")
}
