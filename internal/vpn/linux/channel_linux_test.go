//go:build linux && !android && (amd64 || arm64)

package linux

import (
	"errors"
	"io"
	"net"
	"net/netip"
	"os"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func testControlPair(t *testing.T) (*ControlChannel, *ControlChannel) {
	t.Helper()
	app, input, err := NewControlPair()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { app.Close() })
	helper, err := TakeHelperControl(input, uint32(os.Geteuid()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { helper.Close() })
	for _, channel := range []*ControlChannel{app, helper} {
		if err := channel.SetDeadline(time.Now().Add(3 * time.Second)); err != nil {
			t.Fatal(err)
		}
	}
	return app, helper
}

func TestControlAuthenticatesInvokingUID(t *testing.T) {
	app, input, err := NewControlPair()
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	defer input.Close()
	if err := app.SetDeadline(time.Now().Add(3 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := TakeHelperControl(input, uint32(os.Geteuid())+1); !errors.Is(err, errControlSocket) {
		t.Fatalf("wrong invoking UID: %v", err)
	}
	if _, _, err := app.Receive(); !errors.Is(err, io.EOF) {
		t.Fatalf("rejected endpoint was not closed: %v", err)
	}
}

func TestControlRecordAndDescriptorHandoff(t *testing.T) {
	app, helper := testControlPair(t)
	start := ControlPacket{Op: Start, Endpoint: netip.MustParseAddr("1.2.3.4")}
	if err := app.Send(start, nil); err != nil {
		t.Fatal(err)
	}
	got, fd, err := helper.Receive()
	if got != start || fd != nil || err != nil {
		t.Fatalf("Start: %+v, %v, %v", got, fd, err)
	}

	sockets, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM|unix.SOCK_NONBLOCK|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(sockets[0])
	stream := os.NewFile(uintptr(sockets[1]), "relay")
	if err := helper.Send(ControlPacket{Op: StreamReady}, stream); err != nil {
		stream.Close()
		t.Fatal(err)
	}
	stream.Close()
	got, file, err := app.Receive()
	if got.Op != StreamReady || file == nil || err != nil {
		t.Fatalf("StreamReady: %+v, %v, %v", got, file, err)
	}
	defer file.Close()
	flags, err := unix.FcntlInt(file.Fd(), unix.F_GETFD, 0)
	if err != nil || flags&unix.FD_CLOEXEC == 0 {
		t.Fatalf("received descriptor is inheritable: flags %x, %v", flags, err)
	}
	conn, err := TakeRelayStream(file)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := conn.SetDeadline(time.Now().Add(3 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if n, err := conn.Write([]byte("relay")); n != 5 || err != nil {
		t.Fatalf("relay write: %d, %v", n, err)
	}
	msg := make([]byte, 5)
	if n, err := unix.Read(sockets[0], msg); n != len(msg) || string(msg) != "relay" || err != nil {
		t.Fatalf("socket peer read: %d, %q, %v", n, msg, err)
	}
}

func TestControlRejectsAndClosesReceivedDescriptors(t *testing.T) {
	for _, test := range []struct {
		name        string
		data        []byte
		descriptors int
		useApp      bool
		credentials bool
	}{
		{"wrong direction", []byte{2, byte(Dial)}, 1, true, false},
		{"fd on app request", []byte{2, byte(Dial)}, 1, false, false},
		{"truncated data", []byte{2, byte(StreamReady), 0, 0, 0, 0, 0}, 1, true, false},
		{"extra rights", []byte{2, byte(StreamReady)}, 2, true, false},
		{"truncated rights", []byte{2, byte(StreamReady)}, 16, true, false},
		{"credentials", []byte{2, byte(StreamReady)}, 1, true, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			app, helper := testControlPair(t)
			send, recv := app, helper
			if test.useApp {
				send, recv = helper, app
			}
			if test.credentials {
				var socketErr error
				err := recv.raw.Control(func(fd uintptr) {
					socketErr = unix.SetsockoptInt(int(fd), unix.SOL_SOCKET, unix.SO_PASSCRED, 1)
				})
				if socketErr != nil || err != nil {
					t.Fatalf("SO_PASSCRED: %v, %v", socketErr, err)
				}
			}
			var pipe [2]int
			if err := unix.Pipe2(pipe[:], unix.O_CLOEXEC|unix.O_NONBLOCK); err != nil {
				t.Fatal(err)
			}
			defer unix.Close(pipe[0])
			rights := make([]int, test.descriptors)
			for i := range rights {
				rights[i] = pipe[1]
			}
			err := send.send(test.data, unix.UnixRights(rights...))
			_ = unix.Close(pipe[1])
			if err != nil {
				t.Fatal(err)
			}
			if _, fd, err := recv.Receive(); fd != nil || !errors.Is(err, errControlPacket) {
				if fd != nil {
					fd.Close()
				}
				t.Fatalf("malformed message accepted: %v, %v", fd, err)
			}
			if n, err := unix.Read(pipe[0], make([]byte, 1)); n != 0 || err != nil {
				t.Fatalf("received descriptor leaked: pipe read returned %d, %v, want EOF", n, err)
			}
			if _, _, err := recv.Receive(); !errors.Is(err, net.ErrClosed) {
				t.Fatalf("channel not closed: %v", err)
			}
		})
	}
}

func TestControlDeadlineClosesChannel(t *testing.T) {
	app, helper := testControlPair(t)
	if err := app.SetDeadline(time.Now().Add(-time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := app.Receive(); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("expected expired receive: %v", err)
	}
	if _, _, err := helper.Receive(); !errors.Is(err, io.EOF) {
		t.Fatalf("peer loss not observed: %v", err)
	}
}

func TestRelayRejectsIPSocket(t *testing.T) {
	fd, err := unix.Socket(unix.AF_INET, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	file := os.NewFile(uintptr(fd), "not-a-relay")
	defer file.Close()
	if conn, err := TakeRelayStream(file); conn != nil || !errors.Is(err, errControlSocket) {
		t.Fatalf("IP socket accepted: %v, %v", conn, err)
	}
	raw, err := file.SyscallConn()
	if err == nil {
		err = raw.Control(func(uintptr) { t.Error("descriptor is still open") })
	}
	if !errors.Is(err, os.ErrClosed) {
		t.Fatalf("rejected descriptor not closed: %v", err)
	}
}
