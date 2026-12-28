package windows

import (
	"net/netip"
	"slices"
	"syscall"
	"testing"
	"unsafe"

	win "golang.org/x/sys/windows"
)

func TestAdapterDNS(t *testing.T) {
	addr4 := win.RawSockaddrInet4{Family: win.AF_INET, Addr: [4]byte{192, 0, 2, 53}}
	addr6 := win.RawSockaddrInet6{Family: win.AF_INET6, Addr: netip.MustParseAddr("fe80::53").As16(), Scope_id: 123}
	server6 := win.IpAdapterDnsServerAdapter{Address: win.SocketAddress{
		Sockaddr: (*syscall.RawSockaddrAny)(unsafe.Pointer(&addr6)), SockaddrLength: int32(unsafe.Sizeof(addr6)),
	}}
	server4 := win.IpAdapterDnsServerAdapter{Next: &server6, Address: win.SocketAddress{
		Sockaddr: (*syscall.RawSockaddrAny)(unsafe.Pointer(&addr4)), SockaddrLength: int32(unsafe.Sizeof(addr4)),
	}}
	list := win.IpAdapterAddresses{Luid: 11, Next: &win.IpAdapterAddresses{Luid: 22, FirstDnsServerAddress: &server4}}
	want := []netip.Addr{netip.MustParseAddr("192.0.2.53"), netip.MustParseAddr("fe80::53%123")}
	got, err := adapterDNS(&list, 22)
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("got %v (%v), want %v", got, err, want)
	}
	if got, err := adapterDNS(&list, 11); err != nil || len(got) != 0 {
		t.Fatalf("adapter without DNS: %v (%v)", got, err)
	}
	if _, err := adapterDNS(&list, 33); err == nil {
		t.Fatal("missing adapter must not be reported as present with empty DNS")
	}
}
