//go:build linux && !android && (amd64 || arm64)

package linux

import (
	"encoding/binary"
	"errors"
	"io"
	"net"
	"os"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

var errControlSocket = errors.New("invalid Linux VPN control socket")

// ControlChannel owns a private Linux AF_UNIX/SOCK_SEQPACKET endpoint.
// It enforces wire framing and direction, not the VPN session state machine.
// Close the channel on any out-of-order message or unanswered request. Only one
// exchange may be in flight, also when nobody waits for its answer any more.
type ControlChannel struct {
	conn  *net.UnixConn
	raw   syscall.RawConn
	local ControlPeer
	peer  ControlPeer
	once  sync.Once
	err   error
}

// NewControlPair returns the app endpoint and the file to pass on helper stdin.
// Both are close-on-exec; the caller must close its copy of helperInput after
// starting the process (or if launch fails).
func NewControlPair() (app *ControlChannel, helperInput *os.File, err error) {
	fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_SEQPACKET|unix.SOCK_NONBLOCK|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		return nil, nil, err
	}
	helperInput = os.NewFile(uintptr(fds[1]), "vpn-helper-stdin")
	conn, err := takePrivateUnixSocket(os.NewFile(uintptr(fds[0]), "vpn-app-control"), unix.SOCK_SEQPACKET, nil)
	if err != nil {
		helperInput.Close()
		return nil, nil, err
	}
	app, err = newControlChannel(conn, AppPeer, HelperPeer)
	if err != nil {
		helperInput.Close()
		return nil, nil, err
	}
	return app, helperInput, nil
}

// TakeHelperControl consumes helper stdin, even on error. The entry point
// must first verify effective root and obtain the invoking UID from pkexec.
// SO_PEERCRED identifies the user who created the other endpoint, not the
// child process that inherited stdin.
func TakeHelperControl(input *os.File, invokingUID uint32) (*ControlChannel, error) {
	conn, err := takePrivateUnixSocket(input, unix.SOCK_SEQPACKET, &invokingUID)
	if err != nil {
		return nil, err
	}
	return newControlChannel(conn, HelperPeer, AppPeer)
}

// TakeRelayStream consumes a StreamReady descriptor, even on error, and
// accepts only an unmarked, connected, unnamed Unix stream. In particular a
// privileged IP socket cannot become the engine's transport.
func TakeRelayStream(input *os.File) (net.Conn, error) {
	conn, err := takePrivateUnixSocket(input, unix.SOCK_STREAM, nil)
	if err != nil {
		return nil, err
	}
	return conn, nil
}

func takePrivateUnixSocket(input *os.File, kind int, uid *uint32) (*net.UnixConn, error) {
	if input == nil {
		return nil, errControlSocket
	}
	defer input.Close()
	raw, err := input.SyscallConn()
	if err != nil {
		return nil, err
	}
	var valid bool
	if err := raw.Control(func(rawFD uintptr) {
		fd := int(rawFD)
		domain, domainErr := unix.GetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_DOMAIN)
		mode, modeErr := unix.GetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_TYPE)
		mark, markErr := unix.GetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_MARK)
		if domainErr != nil || domain != unix.AF_UNIX || modeErr != nil || mode != kind || markErr != nil || mark != 0 ||
			!unnamedUnixAddress(fd, unix.SYS_GETSOCKNAME) || !unnamedUnixAddress(fd, unix.SYS_GETPEERNAME) {
			return
		}
		if uid != nil {
			cred, err := unix.GetsockoptUcred(fd, unix.SOL_SOCKET, unix.SO_PEERCRED)
			if err != nil || cred.Uid != *uid || cred.Pid <= 0 {
				return
			}
		}
		valid = true
	}); err != nil {
		return nil, err
	}
	if !valid {
		return nil, errControlSocket
	}

	conn, err := net.FileConn(input)
	if err != nil {
		return nil, err
	}
	u, ok := conn.(*net.UnixConn)
	if !ok {
		conn.Close()
		return nil, errControlSocket
	}
	return u, nil
}

func unnamedUnixAddress(fd int, call uintptr) bool {
	// The raw length distinguishes an unnamed socket (family only) from an
	// abstract socket with an empty name (family plus leading NUL).
	var addr unix.RawSockaddrUnix
	size := uint32(unix.SizeofSockaddrUnix)
	_, _, errno := unix.Syscall(call, uintptr(fd), uintptr(unsafe.Pointer(&addr)), uintptr(unsafe.Pointer(&size)))
	return errno == 0 && addr.Family == unix.AF_UNIX && size == uint32(unsafe.Offsetof(addr.Path))
}

func newControlChannel(conn *net.UnixConn, local, peer ControlPeer) (*ControlChannel, error) {
	raw, err := conn.SyscallConn()
	if err != nil {
		conn.Close()
		return nil, err
	}
	return &ControlChannel{conn: conn, raw: raw, local: local, peer: peer}, nil
}

// SetDeadline applies to both sends and receives. Deadline or I/O failure
// closes the channel rather than leaving a late response for a later request.
func (c *ControlChannel) SetDeadline(deadline time.Time) error {
	return c.conn.SetDeadline(deadline)
}

// Close releases the channel and unblocks any pending send or receive.
func (c *ControlChannel) Close() error {
	c.once.Do(func() { c.err = c.conn.Close() })
	return c.err
}

// Send transmits one record. The caller retains ownership of file.
func (c *ControlChannel) Send(packet ControlPacket, file *os.File) error {
	data, wantFDs, err := EncodeControlPacket(packet, c.local)
	if err != nil || (file != nil) != (wantFDs == 1) {
		_ = c.Close()
		return errControlPacket
	}
	if file == nil {
		err = c.send(data, nil)
	} else {
		var source syscall.RawConn
		source, err = file.SyscallConn()
		if err == nil {
			var sendErr error
			err = source.Control(func(fd uintptr) { sendErr = c.send(data, unix.UnixRights(int(fd))) })
			if err == nil {
				err = sendErr
			}
		}
	}
	if err != nil {
		_ = c.Close()
	}
	return err
}

func (c *ControlChannel) send(data, rights []byte) error {
	var n int
	var sendErr error
	err := c.raw.Write(func(fd uintptr) bool {
		for {
			n, sendErr = unix.SendmsgN(int(fd), data, rights, nil, unix.MSG_DONTWAIT|unix.MSG_NOSIGNAL)
			if sendErr != unix.EINTR {
				return sendErr != unix.EAGAIN
			}
		}
	})
	if err != nil {
		return err
	}
	if sendErr != nil {
		return sendErr
	}
	if n != len(data) {
		return io.ErrShortWrite
	}
	return nil
}

// Receive accepts one record and transfers any returned file to the caller.
// Rejected messages close the channel and all delivered descriptors.
func (c *ControlChannel) Receive() (ControlPacket, *os.File, error) {
	var data [MaxControlPacket]byte
	// Room for one fd. Linux closes excess SCM_RIGHTS not copied into the
	// ancillary buffer; all fds that did fit are parsed and closed below.
	oob := make([]byte, unix.CmsgSpace(4))
	var n, oobn, flags int
	var recvErr error
	err := c.raw.Read(func(fd uintptr) bool {
		for {
			n, oobn, flags, _, recvErr = unix.Recvmsg(int(fd), data[:], oob, unix.MSG_DONTWAIT|unix.MSG_CMSG_CLOEXEC)
			if recvErr != unix.EINTR {
				return recvErr != unix.EAGAIN
			}
		}
	})
	if err == nil {
		err = recvErr
	}
	if err != nil {
		_ = c.Close()
		return ControlPacket{}, nil, err
	}

	fds, valid := controlRights(oob[:oobn])
	packet, decodeErr := DecodeControlPacket(data[:n], c.peer, len(fds))
	if !valid || flags&(unix.MSG_TRUNC|unix.MSG_CTRUNC) != 0 || decodeErr != nil {
		for _, fd := range fds {
			_ = unix.Close(fd)
		}
		_ = c.Close()
		if n == 0 && oobn == 0 && flags&(unix.MSG_TRUNC|unix.MSG_CTRUNC) == 0 {
			return ControlPacket{}, nil, io.EOF
		}
		return ControlPacket{}, nil, errControlPacket
	}
	if len(fds) == 1 {
		return packet, os.NewFile(uintptr(fds[0]), "vpn-received-fd"), nil
	}
	return packet, nil, nil
}

func controlRights(oob []byte) (fds []int, valid bool) {
	valid = true
	messages := 0
	for len(oob) != 0 {
		if len(oob) < unix.CmsgLen(0) {
			return fds, false
		}
		hdr, data, rest, err := unix.ParseOneSocketControlMessage(oob)
		if err != nil {
			return fds, false
		}
		oob = rest
		messages++
		// SCM_PIDFD can also install an fd if a caller changes socket options
		// on an inherited endpoint. Never admit it, but close it on rejection.
		if messages != 1 || hdr.Level != unix.SOL_SOCKET || hdr.Type != unix.SCM_RIGHTS || len(data) != 4 {
			valid = false
		}
		if hdr.Level == unix.SOL_SOCKET && (hdr.Type == unix.SCM_RIGHTS || hdr.Type == unix.SCM_PIDFD) {
			for len(data) >= 4 {
				fds = append(fds, int(binary.NativeEndian.Uint32(data[:4])))
				data = data[4:]
			}
		}
	}
	return fds, valid
}
