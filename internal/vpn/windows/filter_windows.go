package windows

import (
	"encoding/binary"
	"errors"
	"net/netip"
	"os"
	"runtime"
	"syscall"
	"unsafe"

	win "golang.org/x/sys/windows"
)

var (
	wfpDLL      = win.NewLazySystemDLL("fwpuclnt.dll")
	wfpOpen     = wfpDLL.NewProc("FwpmEngineOpen0")
	wfpClose    = wfpDLL.NewProc("FwpmEngineClose0")
	wfpBegin    = wfpDLL.NewProc("FwpmTransactionBegin0")
	wfpCommit   = wfpDLL.NewProc("FwpmTransactionCommit0")
	wfpAbort    = wfpDLL.NewProc("FwpmTransactionAbort0")
	wfpSublayer = wfpDLL.NewProc("FwpmSubLayerAdd0")
	wfpAdd      = wfpDLL.NewProc("FwpmFilterAdd0")
	wfpGetAppID = wfpDLL.NewProc("FwpmGetAppIdFromFileName0")
	wfpFree     = wfpDLL.NewProc("FwpmFreeMemory0")
)

// These are fixed SDK GUIDs, never read from a client's request.
var (
	aleConnect4   = sdkGUID("{c38d57d1-05a7-4c33-904f-7fbceee60e82}")
	aleConnect6   = sdkGUID("{4a72393b-319f-44bc-84c3-ba54dcb3b6b4}")
	aleAccept4    = sdkGUID("{e1cd9fe7-f4b5-4273-96c0-592e487b8650}")
	aleAccept6    = sdkGUID("{a3b42c97-9f04-4672-b87e-cee9c483257f}")
	ifLUIDField   = sdkGUID("{4cd62a49-59c3-4969-b7f3-bda5d32890a4}")
	ifIndexField  = sdkGUID("{667fd755-d695-434a-8af5-d3835a1259bc}")
	localIPField  = sdkGUID("{d9ee00de-c1ef-4617-bfe3-ffd8f5a08957}")
	remoteIPField = sdkGUID("{b235ae9a-1d64-49b8-a44c-5ff3d9095045}")
	localPort     = sdkGUID("{0c1ba1af-5765-453f-af22-a8f791ac775b}")
	remotePort    = sdkGUID("{c35a604d-d22b-4e1a-91b4-68f674ee674b}")
	protocolField = sdkGUID("{3971ef2b-623e-4f9a-8cb1-6e79b806b9a7}")
	appIDField    = sdkGUID("{d78e1e87-8644-4ea5-9437-d809ecefc971}")
	userIDField   = sdkGUID("{af043a0a-b34d-4f86-979c-c90371af6e66}")
	flagsField    = sdkGUID("{632ce23b-5167-435c-86d7-e903684aa80c}")
	outPacket4    = sdkGUID("{1e5c9fae-8a84-4135-a331-950b54229ecd}")
	outPacket6    = sdkGUID("{a3b3ab6b-3564-488c-9117-f34e82142763}")
	outTransport4 = sdkGUID("{09e61aea-d214-46e2-9b21-b26b0b2f28c8}")
	outTransport6 = sdkGUID("{e1735bde-013f-4655-b351-a49e15762df0}")
	ipForward4    = sdkGUID("{a82acc24-4ee1-4ee1-b465-fd1d25cb10a4}")
	ipForward6    = sdkGUID("{7b964818-19c7-493a-b71f-832c3684d28c}")
)

func sdkGUID(s string) win.GUID {
	guid, err := win.GUIDFromString(s)
	if err != nil {
		panic("invalid Windows SDK GUID")
	}
	return guid
}

// 64-bit FWPM native layouts (amd64 and arm64). A condition's native union
// can hold either an inline scalar or a pointer. Store pointer-valued
// conditions explicitly until FwpmFilterAdd0 returns.
type wfpDisplay struct{ name, description *uint16 }
type wfpBlob struct {
	size uint32
	data *byte
}
type wfpSession struct {
	key            win.GUID
	display        wfpDisplay
	flags, timeout uint32
	pid            uint32
	sid            *win.SID
	user           *uint16
	kernel         int32
}
type wfpLayer struct {
	key      win.GUID
	display  wfpDisplay
	flags    uint32
	provider *win.GUID
	data     wfpBlob
	weight   uint16
}
type wfpValue struct {
	kind uint32
	data uintptr
}
type wfpCondition struct {
	key   win.GUID
	match uint32
	value wfpValue
}
type wfpFilter struct {
	key      win.GUID
	display  wfpDisplay
	flags    uint32
	provider *win.GUID
	data     wfpBlob
	layer    win.GUID
	sublayer win.GUID
	weight   wfpValue
	count    uint32
	conds    *wfpCondition
	action   uint32
	callout  win.GUID
	_        [4]byte // Align the raw-context/GUID union at 8 bytes.
	context  win.GUID
	reserved *win.GUID
	id       uint64
	actual   wfpValue
}

//go:uintptrescapes
func nativeStatus(proc *win.LazyProc, args ...uintptr) error {
	ret, _, _ := syscall.SyscallN(proc.Addr(), args...)
	if ret != 0 {
		return syscall.Errno(uint32(ret))
	}
	return nil
}

func wfpScalar(key win.GUID, kind uint32, value uintptr) wfpCondition {
	return wfpCondition{key: key, value: wfpValue{kind, value}}
}

func closeFirewall(handle win.Handle) error {
	if handle == 0 {
		return nil
	}
	return nativeStatus(wfpClose, uintptr(handle))
}

type addRule func(layer win.GUID, weight uint8, permit bool, conds ...wfpCondition) error

// openFirewall creates all rules atomically in one dynamic WFP session, which
// Windows ends together with this process. The conditions app and system match
// only this program running as LocalSystem.
func openFirewall(rules func(add addRule, app, system wfpCondition) error) (win.Handle, error) {
	for _, proc := range []*win.LazyProc{wfpOpen, wfpClose, wfpBegin, wfpCommit, wfpAbort, wfpSublayer, wfpAdd, wfpGetAppID, wfpFree} {
		if err := proc.Find(); err != nil {
			return 0, err
		}
	}
	exe, err := os.Executable()
	if err != nil {
		return 0, err
	}
	path, err := win.UTF16PtrFromString(exe)
	if err != nil {
		return 0, err
	}
	var app *wfpBlob
	if err := nativeStatus(wfpGetAppID, uintptr(unsafe.Pointer(path)), uintptr(unsafe.Pointer(&app))); err != nil || app == nil {
		return 0, errors.New("WFP service identity unavailable")
	}
	runtime.KeepAlive(path)
	defer func() { wfpFree.Call(uintptr(unsafe.Pointer(&app))) }()
	// FWP_ACTRL_MATCH_FILTER (1) restricted to LocalSystem; the match
	// also requires the protected service executable and the exact tuple.
	system, err := win.SecurityDescriptorFromString("O:SYG:SYD:P(A;;0x1;;;SY)")
	if err != nil {
		return 0, err
	}
	token := wfpBlob{size: system.Length(), data: (*byte)(unsafe.Pointer(system))}
	var pin runtime.Pinner
	pin.Pin(&token)
	defer pin.Unpin()
	key, err := win.GenerateGUID()
	if err != nil {
		return 0, err
	}
	label := wfpDisplay{name: win.StringToUTF16Ptr("Tunvi VPN session")}
	session := wfpSession{display: label, flags: 1 /* dynamic */, timeout: 1500}
	var handle win.Handle
	if err := nativeStatus(wfpOpen, 0, 10 /* RPC_C_AUTHN_WINNT */, 0,
		uintptr(unsafe.Pointer(&session)), uintptr(unsafe.Pointer(&handle))); err != nil {
		return 0, err
	}
	runtime.KeepAlive(session)
	fail := func(err error) (win.Handle, error) {
		if closeErr := closeFirewall(handle); closeErr != nil {
			return handle, errors.Join(err, closeErr)
		}
		return 0, err
	}
	if err := nativeStatus(wfpBegin, uintptr(handle), 0); err != nil {
		return fail(err)
	}
	install := func() error {
		sublayer := wfpLayer{key: key, display: label, weight: 0xffff}
		err := nativeStatus(wfpSublayer, uintptr(handle), uintptr(unsafe.Pointer(&sublayer)), 0)
		runtime.KeepAlive(sublayer)
		if err != nil {
			return err
		}
		add := func(layer win.GUID, weight uint8, permit bool, conds ...wfpCondition) error {
			filter := wfpFilter{display: label, layer: layer, sublayer: key, weight: wfpValue{1, uintptr(weight)},
				count: uint32(len(conds)), action: 0x1001 /* FWP_ACTION_BLOCK */}
			if permit {
				filter.action = 0x1002 // Soft permit; other firewall policy may still block.
			}
			if len(conds) != 0 {
				filter.conds = &conds[0]
			}
			err := nativeStatus(wfpAdd, uintptr(handle), uintptr(unsafe.Pointer(&filter)), 0, 0)
			runtime.KeepAlive(filter)
			return err
		}
		return rules(add, wfpScalar(appIDField, 12, uintptr(unsafe.Pointer(app))),
			wfpScalar(userIDField, 14, uintptr(unsafe.Pointer(&token))))
	}
	if err := install(); err != nil {
		_ = nativeStatus(wfpAbort, uintptr(handle))
		return fail(err)
	}
	if err := nativeStatus(wfpCommit, uintptr(handle)); err != nil {
		_ = nativeStatus(wfpAbort, uintptr(handle))
		return fail(err)
	}
	return handle, nil
}

func loopbackOnly() wfpCondition {
	c := wfpScalar(flagsField, 3, 1)
	c.match = 6 // FWP_MATCH_FLAGS_ALL_SET
	return c
}

// addressLease matches the DHCP client. Without it the network below a tunnel
// loses its address when the lease ends, and the tunnel with it.
func addressLease() []wfpCondition {
	return []wfpCondition{
		wfpScalar(protocolField, 1, win.IPPROTO_UDP), wfpScalar(localPort, 2, 68), wfpScalar(remotePort, 2, 67),
	}
}

// installFirewall holds all traffic in the tunnel, except for the address lease
// of the physical link. Keep it open until the engine and the owned adapter
// have quiesced.
func installFirewall(tunLUID uint64, tun4, tun6 uint32, physical linkBinding, endpoint netip.AddrPort, dns netip.Addr) (win.Handle, error) {
	var pin runtime.Pinner
	pin.Pin(&tunLUID)
	pin.Pin(&physical.luid)
	defer pin.Unpin()
	// The packet layer knows no ports, so there the lease is a matter of
	// addresses. The layers above let only the DHCP client reach them.
	leaseServers := []netip.Addr{netip.AddrFrom4([4]byte{255, 255, 255, 255})}
	server, err := dhcpServer(physical.luid)
	if err != nil {
		return 0, err
	}
	if server.IsValid() {
		leaseServers = append(leaseServers, server)
	}
	return openFirewall(func(add addRule, app, system wfpCondition) error {
		loopback := loopbackOnly()
		tunALE := wfpScalar(ifLUIDField, 4, uintptr(unsafe.Pointer(&tunLUID)))
		phyALE := wfpScalar(ifLUIDField, 4, uintptr(unsafe.Pointer(&physical.luid)))
		ipPair := []wfpCondition{
			wfpScalar(localIPField, 3, uintptr(binary.BigEndian.Uint32(physical.source.AsSlice()))),
			wfpScalar(remoteIPField, 3, uintptr(binary.BigEndian.Uint32(endpoint.Addr().AsSlice()))),
		}
		transport := append(append([]wfpCondition{}, ipPair...),
			wfpScalar(protocolField, 1, win.IPPROTO_TCP), wfpScalar(remotePort, 2, uintptr(endpoint.Port())))
		auth := append(append([]wfpCondition{}, transport...), phyALE, app, system)
		dnsOnly := func(layer win.GUID, tun wfpCondition) error {
			port := wfpScalar(remotePort, 2, 53)
			server := wfpScalar(remoteIPField, 3, uintptr(binary.BigEndian.Uint32(dns.AsSlice())))
			return errors.Join(add(layer, 14, true, tun, port, server), add(layer, 13, false, port))
		}
		for _, layer := range []win.GUID{aleConnect4, aleAccept4, aleConnect6, aleAccept6} {
			if layer == aleConnect4 || layer == aleAccept4 {
				if err := errors.Join(add(layer, 15, true, auth...), add(layer, 15, true, append(addressLease(), phyALE)...)); err != nil {
					return err
				}
			}
			if layer == aleConnect4 {
				if err := dnsOnly(layer, tunALE); err != nil {
					return err
				}
			}
			if err := errors.Join(add(layer, 12, true, tunALE), add(layer, 15, true, loopback), add(layer, 0, false)); err != nil {
				return err
			}
		}
		for _, layer := range []win.GUID{outPacket4, outTransport4, outPacket6, outTransport6} {
			tunIndex := tun4
			if layer == outPacket6 || layer == outTransport6 {
				tunIndex = tun6
			} else {
				link := wfpScalar(ifIndexField, 3, uintptr(physical.index))
				var err error
				if layer == outTransport4 {
					err = errors.Join(add(layer, 15, true, append([]wfpCondition{link}, transport...)...),
						add(layer, 15, true, append(addressLease(), link)...))
				} else {
					err = add(layer, 15, true, append([]wfpCondition{link}, ipPair...)...)
					for _, server := range leaseServers {
						err = errors.Join(err, add(layer, 15, true, link,
							wfpScalar(remoteIPField, 3, uintptr(binary.BigEndian.Uint32(server.AsSlice())))))
					}
				}
				if err != nil {
					return err
				}
			}
			tunInterface := wfpScalar(ifIndexField, 3, uintptr(tunIndex))
			if tunIndex == 0 { // no IPv6 on this computer: only loopback
				if err := errors.Join(add(layer, 15, true, loopback), add(layer, 0, false)); err != nil {
					return err
				}
				continue
			}
			if layer == outTransport4 {
				if err := dnsOnly(layer, tunInterface); err != nil {
					return err
				}
			}
			if err := errors.Join(add(layer, 12, true, tunInterface), add(layer, 15, true, loopback), add(layer, 0, false)); err != nil {
				return err
			}
		}
		return errors.Join(add(ipForward4, 0, false), add(ipForward6, 0, false))
	})
}

// installLockdown blocks everything while there is no tunnel, except what
// leads to the next one: the server for this service, and an address lease on
// another network. A block in one sublayer wins over a permit in another, so
// it has to be closed after installFirewall has succeeded.
func installLockdown(endpoint netip.AddrPort) (win.Handle, error) {
	return openFirewall(func(add addRule, app, system wfpCondition) error {
		loopback := loopbackOnly()
		server := []wfpCondition{
			wfpScalar(remoteIPField, 3, uintptr(binary.BigEndian.Uint32(endpoint.Addr().AsSlice()))),
			wfpScalar(protocolField, 1, win.IPPROTO_TCP), wfpScalar(remotePort, 2, uintptr(endpoint.Port())),
		}
		lease := addressLease()
		for _, layer := range []win.GUID{aleConnect4, aleAccept4} {
			if err := errors.Join(add(layer, 15, true, append(server[:len(server):len(server)], app, system)...),
				add(layer, 15, true, lease...)); err != nil {
				return err
			}
		}
		if err := errors.Join(add(outTransport4, 15, true, server...), add(outTransport4, 15, true, lease...)); err != nil {
			return err
		}
		for _, layer := range []win.GUID{aleConnect4, aleAccept4, aleConnect6, aleAccept6, outTransport4, outTransport6} {
			if err := errors.Join(add(layer, 15, true, loopback), add(layer, 0, false)); err != nil {
				return err
			}
		}
		return errors.Join(add(ipForward4, 0, false), add(ipForward6, 0, false))
	})
}
