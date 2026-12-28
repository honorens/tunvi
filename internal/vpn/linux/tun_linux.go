//go:build linux && !android && (amd64 || arm64)

package linux

import (
	"errors"
	"io"
	"os"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

const (
	tunFlags = unix.IFF_TUN | unix.IFF_NO_PI
	// MaxIPPacket matches the engine's IPv4 datagram buffer. The owner must
	// not configure a link MTU larger than this or enable packet offloads.
	MaxIPPacket = 65535
)

var errTUN = errors.New("invalid Linux VPN TUN descriptor")

// TUNPackets implements the packet I/O contract of engine.Start without
// making the privileged side depend on Xray. A read and write can run
// concurrently. Close unblocks both and is safe to call repeatedly.
type TUNPackets struct {
	file    *os.File
	raw     syscall.RawConn
	once    sync.Once
	closing atomic.Bool
	err     error
}

// OpenOwnedTUN creates one exclusively owned, nonpersistent, initially down
// interface. It never attaches to an existing link and does not install routes
// or DNS. Without descriptor sharing, closing the packets (or process death)
// releases the link. This function deliberately does not support handing a
// descriptor to another process; that requires explicit link deletion.
func OpenOwnedTUN() (packets *TUNPackets, name string, err error) {
	return openOwnedTUN("tunvi%d")
}

func openOwnedTUN(name string) (packets *TUNPackets, actual string, err error) {
	req, err := unix.NewIfreq(name)
	if err != nil {
		return nil, "", err
	}
	fd, err := unix.Open("/dev/net/tun", unix.O_RDWR|unix.O_NONBLOCK|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
	if err != nil {
		return nil, "", err
	}
	if err := checkTUNFile(fd); err != nil {
		_ = unix.Close(fd)
		return nil, "", err
	}
	req.SetUint16(tunFlags | unix.IFF_TUN_EXCL)
	if err := unix.IoctlIfreq(fd, unix.TUNSETIFF, req); err != nil {
		_ = unix.Close(fd)
		return nil, "", err
	}
	return TakeTUNPackets(os.NewFile(uintptr(fd), "vpn-tun"))
}

// TakeTUNPackets consumes a descriptor for a nonpersistent, nonblocking
// single-queue IFF_TUN|IFF_NO_PI device, even on rejection. Ownership of
// routes, DNS and the link itself remains with the privileged owner.
func TakeTUNPackets(file *os.File) (packets *TUNPackets, name string, err error) {
	if file == nil {
		return nil, "", errTUN
	}
	defer func() {
		if err != nil {
			_ = file.Close()
		}
	}()
	raw, err := file.SyscallConn()
	if err != nil {
		return nil, "", err
	}
	req, err := unix.NewIfreq("")
	if err != nil {
		return nil, "", err
	}
	var checkErr error
	if err := raw.Control(func(fd uintptr) {
		checkErr = checkTUNFile(int(fd))
		if checkErr == nil {
			checkErr = unix.IoctlIfreq(int(fd), unix.TUNGETIFF, req)
		}
	}); err != nil {
		return nil, "", err
	}
	if checkErr != nil {
		return nil, "", checkErr
	}
	// IFF_NOFILTER aliases IFF_NO_PI on Linux. Masking it out would
	// reject every valid queue, including the one we just created.
	if req.Uint16() != tunFlags || req.Name() == "" {
		return nil, "", errTUN
	}
	packets, err = newTUNPackets(file, raw)
	if err != nil {
		return nil, "", err
	}
	return packets, req.Name(), nil
}

func checkTUNFile(fd int) error {
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		return err
	}
	// Check the actual character device, not the filename.
	if st.Mode&unix.S_IFMT != unix.S_IFCHR || unix.Major(st.Rdev) != 10 || unix.Minor(st.Rdev) != 200 {
		return errTUN
	}
	flags, err := unix.FcntlInt(uintptr(fd), unix.F_GETFL, 0)
	if err != nil {
		return err
	}
	fdFlags, err := unix.FcntlInt(uintptr(fd), unix.F_GETFD, 0)
	if err != nil {
		return err
	}
	if flags&(unix.O_ACCMODE|unix.O_NONBLOCK) != unix.O_RDWR|unix.O_NONBLOCK || fdFlags&unix.FD_CLOEXEC == 0 {
		return errTUN
	}
	return nil
}

func newTUNPackets(file *os.File, raw syscall.RawConn) (*TUNPackets, error) {
	// RawConn's readiness waits must use the Go poller so Close can stop I/O.
	// A zero deadline checks pollability without arming a timer.
	if err := file.SetDeadline(time.Time{}); err != nil {
		return nil, err
	}
	return &TUNPackets{file: file, raw: raw}, nil
}

// ReadPacket reads one datagram. Require the full datagram buffer to avoid
// Linux silently truncating a packet when userspace supplies too little space.
func (t *TUNPackets) ReadPacket(packet []byte) (int, error) {
	if len(packet) < MaxIPPacket {
		return 0, io.ErrShortBuffer
	}
	var n int
	var readErr error
	err := t.raw.Read(func(fd uintptr) bool {
		for {
			n, readErr = unix.Read(int(fd), packet)
			if readErr != unix.EINTR {
				return readErr != unix.EAGAIN
			}
		}
	})
	if err != nil {
		return 0, t.pollError(err)
	}
	if readErr != nil {
		return 0, readErr
	}
	if n == 0 {
		return 0, io.EOF
	}
	return n, nil
}

// WritePacket uses a single successful write. A stream-style retry of the
// remainder after a short write would inject a second, corrupt IP packet.
func (t *TUNPackets) WritePacket(packet []byte) error {
	if len(packet) == 0 || len(packet) > MaxIPPacket {
		return errTUN
	}
	var n int
	var writeErr error
	err := t.raw.Write(func(fd uintptr) bool {
		for {
			n, writeErr = unix.Write(int(fd), packet)
			if writeErr != unix.EINTR {
				return writeErr != unix.EAGAIN
			}
		}
	})
	if err != nil {
		return t.pollError(err)
	}
	if writeErr != nil {
		return writeErr
	}
	if n != len(packet) {
		return io.ErrShortWrite
	}
	return nil
}

// SyscallConn returns the poller's private error on shutdown, unlike
// os.File.Read. Normalize only interrupted waits on our own closing queue.
func (t *TUNPackets) pollError(err error) error {
	if t.closing.Load() {
		return os.ErrClosed
	}
	return err
}

func (t *TUNPackets) Close() error {
	t.once.Do(func() {
		t.closing.Store(true)
		t.err = t.file.Close()
	})
	return t.err
}
