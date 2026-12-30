package windows

import (
	"net"
	"net/netip"
	"os"
	"testing"
	"time"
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
