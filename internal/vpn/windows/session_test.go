package windows

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"testing"
	"time"
	"unsafe"
)

type testRing struct {
	packet     []byte
	sent       []byte
	releases   int
	closes     int
	waiting    chan struct{}
	waitExited bool
	closeErr   error
}

func (r *testRing) receive() (receivedPacket, error) {
	if r.packet == nil {
		return receivedPacket{}, ErrWouldBlock
	}
	return receivedPacket{unsafe.Pointer(unsafe.SliceData(r.packet)), uint32(len(r.packet))}, nil
}

func (r *testRing) release(receivedPacket) {
	r.releases++
	clear(r.packet)
	r.packet = nil
}

func (r *testRing) send(packet []byte) error {
	r.sent = bytes.Clone(packet)
	return nil
}

func (r *testRing) wait(ctx context.Context) error {
	close(r.waiting)
	<-ctx.Done()
	r.waitExited = true
	return ctx.Err()
}

func (r *testRing) close() error {
	r.closes++
	if r.waiting != nil && !r.waitExited {
		return errors.New("closed ring with wait in progress")
	}
	return r.closeErr
}

func TestPacketIO(t *testing.T) {
	r := &testRing{packet: []byte{1, 2, 3}}
	s := newSession(r, 42)
	t.Cleanup(func() { _ = s.Close() })
	if s.LUID() != 42 {
		t.Fatal("adapter LUID not preserved")
	}
	buf := make([]byte, MaxPacketSize)
	n, err := s.ReadPacket(buf)
	if err != nil || n != 3 || !bytes.Equal(buf[:n], []byte{1, 2, 3}) || r.releases != 1 {
		t.Fatalf("read packet: n=%d, error=%v, release count=%d", n, err, r.releases)
	}
	if _, err := s.ReadPacket(buf); !errors.Is(err, ErrWouldBlock) {
		t.Fatalf("read empty ring: %v", err)
	}
	r.packet = []byte{4, 5, 6}
	if n, err := s.ReadPacket(buf[:2]); n != 0 || !errors.Is(err, io.ErrShortBuffer) || r.releases != 2 {
		t.Fatalf("read short buffer: n=%d, error=%v, release count=%d", n, err, r.releases)
	}
	r.packet = make([]byte, MaxPacketSize+1)
	if _, err := s.ReadPacket(buf); !errors.Is(err, ErrPacketSize) || r.releases != 3 {
		t.Fatalf("read oversized packet: error=%v, release count=%d", err, r.releases)
	}
	if err := s.WritePacket(nil); !errors.Is(err, ErrPacketSize) {
		t.Fatalf("send empty packet: %v", err)
	}
	if err := s.WritePacket(make([]byte, MaxPacketSize+1)); !errors.Is(err, ErrPacketSize) {
		t.Fatalf("send oversized packet: %v", err)
	}
	if err := s.WritePacket(buf); err != nil || !bytes.Equal(r.sent, buf) {
		t.Fatalf("write maximum-sized packet: %v", err)
	}
}

func TestCloseUnblocksWait(t *testing.T) {
	closeErr := errors.New("close result")
	r := &testRing{waiting: make(chan struct{}), closeErr: closeErr}
	s := newSession(r, 1)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	waitResult := make(chan error, 1)
	go func() { waitResult <- s.WaitReadable(ctx) }()
	select {
	case <-r.waiting:
	case <-ctx.Done():
		t.Fatal("wait did not start")
	}
	closed := make(chan error, 1)
	go func() { closed <- s.Close() }()
	select {
	case err := <-closed:
		if err != closeErr {
			t.Fatalf("close result: %v", err)
		}
	case <-ctx.Done():
		t.Fatal("close did not wake reader")
	}
	if err := <-waitResult; !errors.Is(err, ErrClosed) {
		t.Fatalf("wait after close: %v", err)
	}
	if err := s.Close(); err != closeErr || r.closes != 1 {
		t.Fatalf("second close: error=%v, close count=%d", err, r.closes)
	}
	if _, err := s.ReadPacket(nil); !errors.Is(err, ErrClosed) {
		t.Fatalf("read after close: %v", err)
	}
	if err := s.WritePacket(nil); !errors.Is(err, ErrClosed) {
		t.Fatalf("write after close: %v", err)
	}
}

func TestWaitCancellationDoesNotCloseSession(t *testing.T) {
	r := &testRing{waiting: make(chan struct{})}
	s := newSession(r, 1)
	t.Cleanup(func() { _ = s.Close() })
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := s.WaitReadable(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("wait: %v", err)
	}
	if err := s.WritePacket([]byte{1}); err != nil {
		t.Fatalf("canceled wait stopped packet session: %v", err)
	}
}

func TestVerifyComponent(t *testing.T) {
	data := []byte("component fixture")
	digest := fmt.Sprintf("%x", sha256.Sum256(data))
	if err := verifyComponent(bytes.NewReader(data), digest); err != nil {
		t.Fatal(err)
	}
	data[0] ^= 1
	if err := verifyComponent(bytes.NewReader(data), digest); err == nil {
		t.Fatal("accepted a changed component")
	}
	if err := verifyComponent(bytes.NewReader(data), wintunSHA256("386")); err == nil {
		t.Fatal("accepted an unsupported architecture")
	}
	oversized := make([]byte, maxWintunDLLSize+1)
	if err := verifyComponent(bytes.NewReader(oversized), fmt.Sprintf("%x", sha256.Sum256(oversized))); err == nil {
		t.Fatal("accepted an oversized component")
	}
}
