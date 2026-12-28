package windows

import (
	"encoding/binary"
	"errors"
	"net/netip"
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
)

var regFlush = win.NewLazySystemDLL("advapi32.dll").NewProc("RegFlushKey")

type nativeJournal struct{ key win.Handle }

func newNativeOwner() (*tunnelOwner, func(), error) {
	o := &tunnelOwner{}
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
	acceptance, err := configuredAcceptance(key)
	if err != nil {
		closeKey()
		return nil, nil, err
	}
	// A disabled installation still surfaces an unresolved prior attempt
	// and does not write its journal without the explicit administrator opt-in.
	if err := j.reconcile(acceptance.IsValid()); err != nil {
		o.state, o.code = vpn.Disconnecting, vpn.CodeCleanupFailed
		return o, closeKey, nil
	}
	if acceptance.IsValid() {
		o.run = nativeTunnel{journal: j, dns: acceptance}.run
	}
	return o, closeKey, nil
}

func configuredAcceptance(key win.Handle) (netip.Addr, error) {
	var data [4]byte
	size, kind := uint32(len(data)), uint32(0)
	err := win.RegQueryValueEx(key, win.StringToUTF16Ptr("NativeAcceptance"), nil, &kind, &data[0], &size)
	if errors.Is(err, win.ERROR_FILE_NOT_FOUND) {
		return netip.Addr{}, nil // Default preview: no network mutations.
	}
	if err != nil || kind != win.REG_DWORD || size != uint32(len(data)) {
		return netip.Addr{}, errors.New("invalid native acceptance opt-in")
	}
	mode := binary.LittleEndian.Uint32(data[:])
	if mode != 1 {
		return acceptanceDNS(mode, "")
	}
	dns, err := readServiceString(key, "ProbeDNS")
	if err != nil {
		return netip.Addr{}, errors.New("native acceptance requires a controlled IPv4 ProbeDNS")
	}
	return acceptanceDNS(mode, dns)
}

func (j nativeJournal) reconcile(allowWrite bool) error {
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
	if !allowWrite || guid == (win.GUID{}) || binary.LittleEndian.Uint64(rec[33:]) == 0 ||
		confirmAdapterRemoved(guid) != nil {
		return errors.New("previous native VPN rollback cannot be confirmed")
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
