package windows

import (
	"net/netip"
	"runtime"
	"testing"
	"unsafe"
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
