package linux

import (
	"bytes"
	"net/netip"
	"testing"
)

func TestControlPacketWireFormat(t *testing.T) {
	tests := []struct {
		op     ControlOp
		sender ControlPeer
		wire   []byte
		fds    int
	}{
		{Start, AppPeer, []byte{3, 1, 1, 2, 3, 4, 1}, 0},
		{Dial, AppPeer, []byte{3, 2}, 0},
		{Stop, AppPeer, []byte{3, 3}, 0},
		{TunReady, HelperPeer, []byte{3, 4, 1, 2, 3, 4}, 1},
		{StreamReady, HelperPeer, []byte{3, 5}, 1},
		{Stopped, HelperPeer, []byte{3, 6}, 0},
		{RejectedUnsupported, HelperPeer, []byte{3, 7}, 0},
		{RejectedBusy, HelperPeer, []byte{3, 8}, 0},
		{FailedClean, HelperPeer, []byte{3, 9}, 0},
		{Check, AppPeer, []byte{3, 10}, 0},
		{Healthy, HelperPeer, []byte{3, 11}, 0},
		{Ready, HelperPeer, []byte{3, 12}, 0},
		{Unhealthy, HelperPeer, []byte{3, 13}, 0},
		{DialFailed, HelperPeer, []byte{3, 14}, 0},
	}
	for _, test := range tests {
		packet := ControlPacket{Op: test.op, KillSwitch: test.op == Start}
		if test.op == Start || test.op == TunReady {
			packet.Endpoint = netip.MustParseAddr("1.2.3.4")
		}
		wire, fds, err := EncodeControlPacket(packet, test.sender)
		if err != nil || !bytes.Equal(wire, test.wire) || fds != test.fds {
			t.Fatalf("encode op %d: %v, %d descriptors, %v", test.op, wire, fds, err)
		}
		got, err := DecodeControlPacket(test.wire, test.sender, test.fds)
		if err != nil || got != packet {
			t.Fatalf("decode op %d: %v, %v", test.op, got, err)
		}
		wrongSender := AppPeer
		if test.sender == AppPeer {
			wrongSender = HelperPeer
		}
		if _, _, err := EncodeControlPacket(packet, wrongSender); err == nil {
			t.Errorf("encoded op %d from the wrong sender", test.op)
		}
		if _, err := DecodeControlPacket(test.wire, wrongSender, test.fds); err == nil {
			t.Errorf("accepted op %d from the wrong sender", test.op)
		}
		if _, err := DecodeControlPacket(test.wire, test.sender, test.fds+1); err == nil {
			t.Errorf("accepted an extra descriptor on op %d", test.op)
		}
		if test.fds != 0 {
			if _, err := DecodeControlPacket(test.wire, test.sender, 0); err == nil {
				t.Errorf("accepted missing descriptor on op %d", test.op)
			}
		}
		for n := range len(test.wire) {
			if _, err := DecodeControlPacket(test.wire[:n], test.sender, test.fds); err == nil {
				t.Errorf("accepted truncated op %d of length %d", test.op, n)
			}
		}
		extra := append(bytes.Clone(test.wire), 0)
		if _, err := DecodeControlPacket(extra, test.sender, test.fds); err == nil {
			t.Errorf("accepted trailing data on op %d", test.op)
		}
	}
	for _, wire := range [][]byte{{1, 2}, {2, 2}, {3, 0}, {3, 255}, {3, 1, 1, 2, 3, 4, 2}} {
		if _, err := DecodeControlPacket(wire, AppPeer, 0); err == nil {
			t.Errorf("accepted unknown version or opcode: %v", wire)
		}
	}
}

func TestControlPacketEndpointValidation(t *testing.T) {
	for _, text := range []string{
		"0.1.2.3", "10.0.0.1", "100.64.0.1", "100.127.255.255", "127.0.0.1",
		"169.254.1.2", "172.16.0.1", "192.0.0.1", "192.0.2.1", "192.88.99.1",
		"192.168.1.1", "198.18.0.1", "198.19.255.255", "198.51.100.1", "203.0.113.1",
		"224.1.2.3", "240.1.2.3", "255.255.255.255", "::ffff:1.2.3.4", "2001:4860::1",
	} {
		addr := netip.MustParseAddr(text)
		if _, _, err := EncodeControlPacket(ControlPacket{Op: Start, Endpoint: addr}, AppPeer); err == nil {
			t.Errorf("encoded disallowed endpoint %s", text)
		}
		if addr.Is4() {
			raw := addr.As4()
			wire := append(append([]byte{3, 1}, raw[:]...), 0)
			if _, err := DecodeControlPacket(wire, AppPeer, 0); err == nil {
				t.Errorf("decoded disallowed endpoint %s", text)
			}
		}
	}
	for _, packet := range []ControlPacket{
		{Op: Start},
		{Op: Dial, Endpoint: netip.MustParseAddr("1.2.3.4")},
		{Op: Stop, Endpoint: netip.MustParseAddr("1.2.3.4")},
		{Op: Stop, KillSwitch: true},
	} {
		if _, _, err := EncodeControlPacket(packet, AppPeer); err == nil {
			t.Errorf("encoded invalid packet %v", packet)
		}
	}
}

func FuzzControlPacket(f *testing.F) {
	f.Add([]byte{3, 1, 1, 2, 3, 4, 1}, uint8(AppPeer), 0)
	f.Add([]byte{3, 4, 1, 2, 3, 4}, uint8(HelperPeer), 1)
	f.Add([]byte{1}, uint8(AppPeer), 0)
	f.Fuzz(func(t *testing.T, data []byte, peer uint8, fdCount int) {
		packet, err := DecodeControlPacket(data, ControlPeer(peer), fdCount)
		if err != nil {
			return
		}
		wire, fds, err := EncodeControlPacket(packet, ControlPeer(peer))
		if err != nil || !bytes.Equal(wire, data) || fds != fdCount {
			t.Fatalf("accepted noncanonical packet: %v, peer %d, %d descriptors", data, peer, fdCount)
		}
	})
}
