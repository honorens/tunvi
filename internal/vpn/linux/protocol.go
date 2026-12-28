// Package linux implements Tunvi's Linux VPN ownership boundary.
package linux

import (
	"errors"
	"net/netip"
)

// ControlOp identifies a message on the versioned local helper
// channel. It does not invoke any OS operation.
type ControlOp byte

const (
	Start ControlOp = iota + 1
	Dial
	Stop
	TunReady
	StreamReady
	Stopped
	RejectedUnsupported
	RejectedBusy
	FailedClean
	Check
	Healthy
	Ready
)

// ControlPeer is the sender of a Unix control packet.
type ControlPeer uint8

const (
	AppPeer ControlPeer = iota + 1
	HelperPeer
)

const (
	controlVersion byte = 2
	// MaxControlPacket does not include ancillary data.
	MaxControlPacket = 6
	// EndpointPort is never supplied by the app.
	EndpointPort = 443
)

var errControlPacket = errors.New("invalid Linux VPN control packet")

// ControlPacket carries no credentials. Address (in Endpoint) is the pinned
// relay destination on Start and the administrator's DNS address on TunReady.
type ControlPacket struct {
	Op       ControlOp
	Endpoint netip.Addr
}

func wireShape(op ControlOp) (sender ControlPeer, size, fdCount int) {
	switch op {
	case Start:
		return AppPeer, MaxControlPacket, 0
	case Dial, Stop, Check:
		return AppPeer, 2, 0
	case TunReady:
		return HelperPeer, MaxControlPacket, 1
	case StreamReady:
		return HelperPeer, 2, 1
	case Stopped, RejectedUnsupported, RejectedBusy, FailedClean, Healthy, Ready:
		return HelperPeer, 2, 0
	default:
		return 0, 0, 0
	}
}

// EncodeControlPacket encodes one record. The transport must send exactly
// fdCount descriptors via SCM_RIGHTS in that same record.
func EncodeControlPacket(packet ControlPacket, sender ControlPeer) (data []byte, fdCount int, err error) {
	peer, size, count := wireShape(packet.Op)
	if size == 0 || sender != peer {
		return nil, 0, errControlPacket
	}
	data = []byte{controlVersion, byte(packet.Op)}
	if packet.Op == Start || packet.Op == TunReady {
		if !validEndpoint(packet.Endpoint) {
			return nil, 0, errControlPacket
		}
		addr := packet.Endpoint.As4()
		data = append(data, addr[:]...)
	} else if packet.Endpoint != (netip.Addr{}) {
		return nil, 0, errControlPacket
	}
	return data, count, nil
}

// DecodeControlPacket validates a single complete record after the transport
// has rejected truncation and any ancillary data other than SCM_RIGHTS. The
// transport owns any received descriptors even if decoding fails.
func DecodeControlPacket(data []byte, sender ControlPeer, fdCount int) (ControlPacket, error) {
	if len(data) < 2 || len(data) > MaxControlPacket || data[0] != controlVersion {
		return ControlPacket{}, errControlPacket
	}
	op := ControlOp(data[1])
	peer, size, count := wireShape(op)
	if sender != peer || len(data) != size || fdCount != count {
		return ControlPacket{}, errControlPacket
	}
	packet := ControlPacket{Op: op}
	if op == Start || op == TunReady {
		packet.Endpoint = netip.AddrFrom4([4]byte(data[2:]))
		if !validEndpoint(packet.Endpoint) {
			return ControlPacket{}, errControlPacket
		}
	}
	return packet, nil
}

// This v1 policy is deliberately conservative: a LAN or special-use address
// is not a supported endpoint, even when the kernel has a route to it.
var disallowedEndpoints = [...]netip.Prefix{
	netip.PrefixFrom(netip.AddrFrom4([4]byte{0, 0, 0, 0}), 8),
	netip.PrefixFrom(netip.AddrFrom4([4]byte{100, 64, 0, 0}), 10),  // shared address space
	netip.PrefixFrom(netip.AddrFrom4([4]byte{192, 0, 0, 0}), 24),   // protocol assignments
	netip.PrefixFrom(netip.AddrFrom4([4]byte{192, 0, 2, 0}), 24),   // documentation
	netip.PrefixFrom(netip.AddrFrom4([4]byte{192, 88, 99, 0}), 24), // deprecated 6to4 relay
	netip.PrefixFrom(netip.AddrFrom4([4]byte{198, 18, 0, 0}), 15),  // benchmarking
	netip.PrefixFrom(netip.AddrFrom4([4]byte{198, 51, 100, 0}), 24),
	netip.PrefixFrom(netip.AddrFrom4([4]byte{203, 0, 113, 0}), 24),
	netip.PrefixFrom(netip.AddrFrom4([4]byte{240, 0, 0, 0}), 4),
}

func validEndpoint(addr netip.Addr) bool {
	if !addr.Is4() || !addr.IsGlobalUnicast() || addr.IsPrivate() {
		return false
	}
	for _, prefix := range disallowedEndpoints {
		if prefix.Contains(addr) {
			return false
		}
	}
	return true
}
