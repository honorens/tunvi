package windows

import (
	"context"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"testing"
	"time"

	win "golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// The rules affect the whole computer for a moment, so this runs only on
// request and as an administrator.
func TestLockdownBlocksEverythingElse(t *testing.T) {
	if os.Getenv("TUNVI_TEST_FIREWALL") != "1" {
		t.Skip("set TUNVI_TEST_FIREWALL=1 to block the network for a moment")
	}
	const outside = "1.1.1.1:443"
	reach := func(address string) error {
		conn, err := net.DialTimeout("tcp4", address, 3*time.Second)
		if err == nil {
			_ = conn.Close()
		}
		return err
	}
	if err := reach(outside); err != nil {
		t.Fatalf("this test needs a network: %v", err)
	}
	local, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer local.Close()

	// Even the server is only for the service, which runs as LocalSystem.
	handle, err := installLockdown(netip.MustParseAddrPort(outside))
	if err != nil {
		t.Fatal(err)
	}
	blocked, loopback := reach(outside), reach(local.Addr().String())
	if err := closeFirewall(handle); err != nil {
		t.Fatal(err)
	}
	if blocked == nil {
		t.Error("traffic passed the lockdown")
	}
	if loopback != nil {
		t.Errorf("the lockdown blocks this computer itself: %v", loopback)
	}
	if err := reach(outside); err != nil {
		t.Errorf("the network did not come back: %v", err)
	}
}

// A tunnel outlives the address lease of the network below it, so Windows has
// to be able to renew that lease while the firewall of the tunnel is in place.
func TestTunnelFirewallLetsWindowsRenewItsLease(t *testing.T) {
	if os.Getenv("TUNVI_TEST_FIREWALL") != "1" {
		t.Skip("set TUNVI_TEST_FIREWALL=1 to block the network for a moment")
	}
	server := netip.MustParseAddrPort("9.9.9.9:443")
	physical, err := selectLink(server.Addr(), 0)
	if err != nil {
		t.Fatal(err)
	}
	obtained := func() uint64 {
		t.Helper()
		key, err := registry.OpenKey(registry.LOCAL_MACHINE,
			`SYSTEM\CurrentControlSet\Services\Tcpip\Parameters\Interfaces\`+physical.guid.String(), registry.QUERY_VALUE)
		if err != nil {
			t.Fatal(err)
		}
		defer key.Close()
		if on, _, err := key.GetIntegerValue("EnableDHCP"); err != nil || on == 0 {
			t.Skip("this network has a fixed address")
		}
		at, _, err := key.GetIntegerValue("LeaseObtainedTime")
		if err != nil {
			t.Fatal(err)
		}
		return at
	}
	renew := func() {
		ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
		defer cancel()
		_ = exec.CommandContext(ctx, "ipconfig", "/renew").Run() // the time of the lease tells the result
	}
	before := obtained()
	loopback := win.MibIpInterfaceRow{Family: win.AF_INET, InterfaceIndex: 1}
	if err := win.GetIpInterfaceEntry(&loopback); err != nil {
		t.Fatal(err)
	}
	handle, err := installFirewall(loopback.InterfaceLuid, 1, 1, physical, server, tunnelDNS)
	if err != nil {
		t.Fatal(err)
	}
	renew()
	during := obtained()
	conn, leak := net.DialTimeout("tcp4", "1.1.1.1:443", 2*time.Second)
	if err := closeFirewall(handle); err != nil {
		t.Fatal(err)
	}
	if leak == nil {
		conn.Close()
		t.Error("other traffic passed the firewall")
	}
	if during == before {
		renew() // leave the network as it was
		t.Errorf("the lease was not renewed behind the firewall; without it: %v", obtained() != before)
	}
}
