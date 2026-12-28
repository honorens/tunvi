//go:build linux && !android && (amd64 || arm64)

package linux

import (
	"encoding/binary"
	"io"
	"net"
	"net/netip"
	"os"

	"golang.org/x/sys/unix"
)

const tunnelMTU = 1280

var tunnelAddress = netip.MustParseAddr("198.18.0.1")

type packetRelay struct{ *net.UnixConn }

func socketPair(kind int) (*net.UnixConn, *os.File, error) {
	fds, err := unix.Socketpair(unix.AF_UNIX, kind|unix.SOCK_NONBLOCK|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		return nil, nil, err
	}
	file := os.NewFile(uintptr(fds[1]), "tunvi-relay-peer")
	local, err := takePrivateUnixSocket(os.NewFile(uintptr(fds[0]), "tunvi-relay"), kind, nil)
	if err != nil {
		file.Close()
		return nil, nil, err
	}
	return local, file, nil
}

func takePacketRelay(file *os.File) (packetRelay, error) {
	conn, err := takePrivateUnixSocket(file, unix.SOCK_SEQPACKET, nil)
	return packetRelay{conn}, err
}

func (p packetRelay) ReadPacket(buf []byte) (int, error) {
	if len(buf) < tunnelMTU {
		return 0, io.ErrShortBuffer
	}
	// ReadMsgUnix consumes no ancillary data with an empty oob buffer; the
	// kernel discards any attached descriptors rather than installing them.
	n, _, flags, _, err := p.ReadMsgUnix(buf, nil)
	if err != nil {
		return 0, err
	}
	if n == 0 {
		return 0, io.EOF
	}
	if flags&(unix.MSG_TRUNC|unix.MSG_CTRUNC) != 0 || n > tunnelMTU {
		return 0, io.ErrUnexpectedEOF
	}
	return n, nil
}

func (p packetRelay) WritePacket(buf []byte) error {
	if len(buf) == 0 || len(buf) > tunnelMTU {
		return io.ErrShortBuffer
	}
	n, err := p.Write(buf)
	if err == nil && n != len(buf) {
		return io.ErrShortWrite
	}
	return err
}

// The privileged helper never transfers the TUN FD. Only IPv4 TCP/UDP
// datagrams can travel through its unprivileged packet bridge.
func relayIPv4(buf []byte) bool {
	if len(buf) < 20 || len(buf) > tunnelMTU || buf[0]>>4 != 4 ||
		int(binary.BigEndian.Uint16(buf[2:4])) != len(buf) || (buf[9] != 6 && buf[9] != 17) {
		return false
	}
	header := int(buf[0]&15) * 4
	src := netip.AddrFrom4([4]byte(buf[12:16]))
	dst := netip.AddrFrom4([4]byte(buf[16:20]))
	return header >= 20 && header <= len(buf) && src.IsGlobalUnicast() && dst.IsGlobalUnicast()
}
