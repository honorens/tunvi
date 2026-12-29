package windows

import (
	"encoding/binary"
	"errors"
	"net/netip"
	"time"
	"unsafe"

	"github.com/honorens/tunvi/internal/vpn"
	win "golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const (
	// Write one atomically replaced REG_BINARY before creating an adapter,
	// then record its exact GUID, LUID and intended DNS before IP mutations.
	// Routes and addresses are active-only and scoped to this adapter; WFP
	// objects are dynamic and scoped to a separate process-owned session.
	journalName = "NativeVPNRollbackV1"
	journalSize = 1 + 16 + 16 + 8 + 4

	adapterRemovalTime = 20 * time.Second
)

var regFlush = win.NewLazySystemDLL("advapi32.dll").NewProc("RegFlushKey")

// tunnelDNS answers inside the tunnel, as on the other systems. Its answers
// also prove that the tunnel works.
var tunnelDNS = netip.MustParseAddr("1.1.1.1")

type nativeJournal struct{ key win.Handle }

func newNativeOwner() (*tunnelOwner, func(), error) {
	o := &tunnelOwner{broken: make(chan struct{}, 1)}
	var services win.Handle
	if err := win.RegOpenKeyEx(win.HKEY_LOCAL_MACHINE,
		win.StringToUTF16Ptr(`SYSTEM\CurrentControlSet\Services`), 0, win.KEY_READ, &services); err != nil {
		return nil, nil, err
	}
	defer win.RegCloseKey(services)
	if err := checkRegistryACL(services); err != nil {
		return nil, nil, err
	}
	service, err := openProtectedKey(services, ServiceName)
	if err != nil {
		return nil, nil, err
	}
	defer win.RegCloseKey(service)
	key, err := openProtectedKeyAccess(service, "Parameters", win.KEY_READ|win.KEY_SET_VALUE)
	if err != nil {
		return nil, nil, err
	}
	j := nativeJournal{key: key}
	closeKey := func() { _ = win.RegCloseKey(key) }
	// After a crash Windows removes the adapter of the old process, which can
	// take longer than the restart of the service.
	deadline := time.Now().Add(adapterRemovalTime)
	err = j.reconcile()
	for err != nil && time.Now().Before(deadline) {
		time.Sleep(500 * time.Millisecond)
		err = j.reconcile()
	}
	if err != nil {
		o.state, o.code = vpn.Disconnecting, vpn.CodeCleanupFailed
		return o, closeKey, nil
	}
	o.run = nativeTunnel{journal: j, dns: tunnelDNS}.run
	return o, closeKey, nil
}

func (j nativeJournal) reconcile() error {
	var rec [journalSize]byte
	size, kind := uint32(len(rec)), uint32(0)
	err := win.RegQueryValueEx(j.key, win.StringToUTF16Ptr(journalName), nil, &kind, &rec[0], &size)
	if errors.Is(err, win.ERROR_FILE_NOT_FOUND) {
		return nil
	}
	if err != nil || kind != win.REG_BINARY || size != uint32(len(rec)) || rec[0] != 1 ||
		attemptID(rec[1:17]) == (attemptID{}) {
		return errors.New("invalid native VPN rollback record")
	}
	guid := win.GUID{Data1: binary.LittleEndian.Uint32(rec[17:]), Data2: binary.LittleEndian.Uint16(rec[21:]),
		Data3: binary.LittleEndian.Uint16(rec[23:]), Data4: [8]byte(rec[25:33])}
	if left, err := leftAdapter(guid); err != nil || left {
		return errors.New("an adapter of an interrupted attempt is still active")
	}
	// No stale mutation is replayed based on a name or recycled LUID.
	if err := regFlush.Find(); err != nil {
		return err
	}
	return j.clear()
}

func (j nativeJournal) record(id attemptID, guid win.GUID, luid uint64, dns netip.Addr) error {
	var rec [journalSize]byte
	rec[0] = 1
	copy(rec[1:17], id[:])
	binary.LittleEndian.PutUint32(rec[17:], guid.Data1)
	binary.LittleEndian.PutUint16(rec[21:], guid.Data2)
	binary.LittleEndian.PutUint16(rec[23:], guid.Data3)
	copy(rec[25:33], guid.Data4[:])
	binary.LittleEndian.PutUint64(rec[33:], luid)
	copy(rec[41:], dns.AsSlice())
	if err := registry.Key(j.key).SetBinaryValue(journalName, rec[:]); err != nil {
		return err
	}
	return nativeStatus(regFlush, uintptr(j.key))
}

func (j nativeJournal) clear() error {
	if err := registry.Key(j.key).DeleteValue(journalName); err != nil {
		return err
	}
	return nativeStatus(regFlush, uintptr(j.key))
}

func readServiceString(key win.Handle, name string) (string, error) {
	var value [192]uint16
	size, kind := uint32(unsafe.Sizeof(value)), uint32(0)
	if err := win.RegQueryValueEx(key, win.StringToUTF16Ptr(name), nil, &kind, (*byte)(unsafe.Pointer(&value[0])), &size); err != nil {
		return "", err
	}
	if kind != win.REG_SZ || size < 4 || size%2 != 0 || size > uint32(unsafe.Sizeof(value)) ||
		value[size/2-1] != 0 {
		return "", errors.New("invalid service string")
	}
	for _, c := range value[:size/2-1] {
		if c == 0 {
			return "", errors.New("embedded service string terminator")
		}
	}
	return win.UTF16ToString(value[:size/2]), nil
}
