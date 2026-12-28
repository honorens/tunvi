//go:build linux && !android && (amd64 || arm64)

package linux

import (
	"errors"
	"io"
	"net"
	"os"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestTUNRejectsNonDevice(t *testing.T) {
	f, err := os.Open("/dev/null")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if packets, name, err := TakeTUNPackets(f); packets != nil || name != "" || !errors.Is(err, errTUN) {
		t.Fatalf("adopted a non-TUN file: %v, %q, %v", packets, name, err)
	}
	// SyscallConn can return an object for a closed os.File. Verify actual
	// descriptor access instead of testing object construction.
	raw, err := f.SyscallConn()
	if err == nil {
		err = raw.Control(func(uintptr) { t.Error("descriptor is still open") })
	}
	if !errors.Is(err, os.ErrClosed) {
		t.Fatalf("rejected descriptor not closed: %v", err)
	}
}

func testTUNPackets(t *testing.T) (*TUNPackets, int) {
	t.Helper()
	fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_SEQPACKET|unix.SOCK_CLOEXEC|unix.SOCK_NONBLOCK, 0)
	if err != nil {
		t.Fatal(err)
	}
	file := os.NewFile(uintptr(fds[0]), "test-packet-fd")
	t.Cleanup(func() { file.Close(); unix.Close(fds[1]) })
	raw, err := file.SyscallConn()
	if err != nil {
		t.Fatal(err)
	}
	if err := file.SetDeadline(time.Now().Add(3 * time.Second)); err != nil {
		t.Fatal(err)
	}
	packets, err := newTUNPackets(file, raw)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { packets.Close() })
	return packets, fds[1]
}

func TestTUNPacketBoundaries(t *testing.T) {
	packets, peer := testTUNPackets(t)
	if _, err := packets.ReadPacket(make([]byte, MaxIPPacket-1)); !errors.Is(err, io.ErrShortBuffer) {
		t.Fatalf("short buffer admitted: %v", err)
	}
	for _, want := range []string{"one", "another packet"} {
		if n, err := unix.Write(peer, []byte(want)); n != len(want) || err != nil {
			t.Fatalf("peer write: %d, %v", n, err)
		}
	}
	buf := make([]byte, MaxIPPacket)
	for _, want := range []string{"one", "another packet"} {
		n, err := packets.ReadPacket(buf)
		if err != nil || string(buf[:n]) != want {
			t.Fatalf("read: %q, %v, want %q", buf[:n], err, want)
		}
		if err := packets.WritePacket([]byte(want)); err != nil {
			t.Fatal(err)
		}
		n, err = unix.Read(peer, buf)
		if err != nil || string(buf[:n]) != want {
			t.Fatalf("peer read: %q, %v, want %q", buf[:n], err, want)
		}
	}
}

func TestTUNCloseInterruptsReadAndWrite(t *testing.T) {
	packets, _ := testTUNPackets(t)
	// Fill the write queue without the peer reading from it.
	const packetSize = 256
	packet := make([]byte, packetSize)
	var writeErr error
	if err := packets.raw.Control(func(fd uintptr) {
		for writeErr == nil {
			_, writeErr = unix.Write(int(fd), packet)
		}
	}); err != nil || writeErr != unix.EAGAIN {
		t.Fatalf("fill queue: %v, %v", err, writeErr)
	}
	done := make(chan error, 2)
	go func() {
		_, err := packets.ReadPacket(make([]byte, MaxIPPacket))
		done <- err
	}()
	go func() { done <- packets.WritePacket(packet) }()
	if err := packets.Close(); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		select {
		case err := <-done:
			if !errors.Is(err, os.ErrClosed) {
				t.Fatalf("I/O after close: %v", err)
			}
		case <-time.After(time.Second):
			t.Fatal("Close did not release packet I/O")
		}
	}
	if err := packets.Close(); err != nil {
		t.Fatalf("repeat close: %v", err)
	}
}

func TestOwnedTUNInIsolatedNamespace(t *testing.T) {
	requireIsolatedNamespace(t)
	packets, name, err := OpenOwnedTUN()
	if err != nil {
		t.Fatal(err)
	}
	defer packets.Close()
	link, err := net.InterfaceByName(name)
	if err != nil || link.Flags&net.FlagUp != 0 {
		t.Fatalf("new TUN must exist and be down: %v, %v", link, err)
	}
	if err := packets.Close(); err != nil {
		t.Fatal(err)
	}
	links, err := net.Interfaces()
	if err != nil {
		t.Fatal(err)
	}
	for _, iface := range links {
		if iface.Name == name {
			t.Fatalf("owned TUN still exists: %s", name)
		}
	}
}

func requireIsolatedNamespace(t *testing.T) {
	t.Helper()
	if os.Getenv("TUNVI_TEST_ISOLATED_NETNS") != "1" {
		t.Skip("requires an isolated network namespace and /dev/net/tun")
	}
	current, err := os.Stat("/proc/self/ns/net")
	if err != nil {
		t.Fatal(err)
	}
	init, err := os.Stat("/proc/1/ns/net")
	if err != nil {
		t.Fatal(err)
	}
	if os.SameFile(current, init) {
		t.Fatal("refusing to create a test TUN in PID 1's network namespace")
	}
}
