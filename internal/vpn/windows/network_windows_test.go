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
	unset := win.RawSockaddrInet6{Family: win.AF_INET6, Addr: netip.MustParseAddr("fec0:0:0:ffff::1").As16(), Scope_id: 1}
	placeholder := win.IpAdapterDnsServerAdapter{Address: win.SocketAddress{
		Sockaddr: (*syscall.RawSockaddrAny)(unsafe.Pointer(&unset)), SockaddrLength: int32(unsafe.Sizeof(unset)),
	}}
	server6 := win.IpAdapterDnsServerAdapter{Next: &placeholder, Address: win.SocketAddress{
		Sockaddr: (*syscall.RawSockaddrAny)(unsafe.Pointer(&addr6)), SockaddrLength: int32(unsafe.Sizeof(addr6)),
	}}
	server4 := win.IpAdapterDnsServerAdapter{Next: &server6, Address: win.SocketAddress{
		Sockaddr: (*syscall.RawSockaddrAny)(unsafe.Pointer(&addr4)), SockaddrLength: int32(unsafe.Sizeof(addr4)),
	}}
	want := []netip.Addr{netip.MustParseAddr("192.0.2.53"), netip.MustParseAddr("fe80::53%123")}
	got, err := adapterDNS(&win.IpAdapterAddresses{FirstDnsServerAddress: &server4})
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("got %v (%v), want %v", got, err, want)
	}
	if got, err := adapterDNS(&win.IpAdapterAddresses{FirstDnsServerAddress: &placeholder}); err != nil || len(got) != 0 {
		t.Fatalf("adapter without DNS: %v (%v)", got, err)
	}
	if _, err := interfaceDNS(1); err == nil {
		t.Fatal("missing adapter must not be reported as present with empty DNS")
	}
}

func TestAdapterRemoval(t *testing.T) {
	guid, err := win.GenerateGUID()
	if err != nil {
		t.Fatal(err)
	}
	if err := confirmAdapterRemoved(guid); err != nil {
		t.Fatalf("an adapter that never existed is not absent: %v", err)
	}
	if left, err := leftAdapter(guid); err != nil || left {
		t.Fatalf("an adapter that never existed is active (%v)", err)
	}
	link, err := selectLink(netip.MustParseAddr("127.0.0.1"), 0)
	if err != nil {
		t.Skip("no loopback interface: ", err)
	}
	if !interfaceActive(link.luid) {
		t.Fatal("the loopback interface is not active")
	}
}
