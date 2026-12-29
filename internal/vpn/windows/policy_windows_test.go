package windows

import (
	"net/netip"
	"runtime"
	"testing"
	"unsafe"

	win "golang.org/x/sys/windows"
)

func TestWindowsNativeLayouts(t *testing.T) {
	if runtime.GOARCH != "amd64" && runtime.GOARCH != "arm64" {
		t.Skip("only 64-bit Windows is supported")
	}
	for _, tc := range []struct {
		name string
		have uintptr
		want uintptr
	}{
		{"FWPM_SESSION0 size", unsafe.Sizeof(wfpSession{}), 72},
		{"FWPM_SUBLAYER0 size", unsafe.Sizeof(wfpLayer{}), 72},
		{"FWPM_FILTER0 size", unsafe.Sizeof(wfpFilter{}), 200},
		{"FWPM_FILTER0 context offset", unsafe.Offsetof(wfpFilter{}.context), 152},
		{"FWPM_FILTER_CONDITION0 size", unsafe.Sizeof(wfpCondition{}), 40},
		{"FWPM_FILTER_CONDITION0 value offset", unsafe.Offsetof(wfpCondition{}.value), 24},
		{"DNS_INTERFACE_SETTINGS size", unsafe.Sizeof(dnsSettings{}), 64},
	} {
		if tc.have != tc.want {
			t.Errorf("%s: got %d, want %d", tc.name, tc.have, tc.want)
		}
	}
}

func TestEndpointPolicy(t *testing.T) {
	for _, text := range []string{"0.0.0.1", "192.168.0.1", "100.64.0.1", "127.0.0.1", "169.254.169.254", "224.0.0.1", "240.0.1.1", "::1"} {
		if publicEndpoint(netip.MustParseAddr(text)) {
			t.Errorf("endpoint must not target local or special-use address %s", text)
		}
	}
	if !publicEndpoint(netip.MustParseAddr("1.2.3.4")) {
		t.Fatal("public unicast endpoint rejected")
	}
	for _, text := range []string{"0.0.0.0", "198.18.175.1", "::", "fd25:444c:dd77:55cd::1"} {
		ip := netip.MustParseAddr(text)
		if got := rawAddr(rawIP(ip)); got != ip {
			t.Errorf("sockaddr round trip: got %v, want %v", got, ip)
		}
	}
}

// Every row has to name an interface of this computer.
func TestInterfaceTableLayout(t *testing.T) {
	var table *win.MibIpInterfaceTable
	if err := win.GetIpInterfaceTable(win.AF_UNSPEC, &table); err != nil {
		t.Fatal(err)
	}
	defer win.FreeMibTable(unsafe.Pointer(table))
	for i := range table.NumEntries {
		row := (*win.MibIpInterfaceRow)(unsafe.Add(unsafe.Pointer(&table.Table[0]), uintptr(i)*ipInterfaceRowSize))
		same := win.MibIpInterfaceRow{Family: row.Family, InterfaceLuid: row.InterfaceLuid}
		if err := win.GetIpInterfaceEntry(&same); err != nil || same.InterfaceIndex != row.InterfaceIndex {
			t.Fatalf("row %d is not an interface: family %d, index %d (%v)", i, row.Family, row.InterfaceIndex, err)
		}
	}
}
