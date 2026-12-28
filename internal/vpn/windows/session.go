// Package windows implements service-side Wintun packet I/O. It does not
// configure networking, elevate callers, or implement vpn.Driver.
package windows

import (
	"context"
	"errors"
	"io"
	"sync"
	"unsafe"
)

const MaxPacketSize = 0xffff

var (
	ErrClosed     = errors.New("the Wintun session is closed")
	ErrWouldBlock = errors.New("the Wintun ring is not ready")
	ErrPacketSize = errors.New("invalid Wintun packet size")
	ErrBusy       = errors.New("a Wintun session is already open")
)

type packetRing interface {
	receive() (receivedPacket, error)
	release(receivedPacket)
	send([]byte) error
	wait(context.Context) error
	close() error
}

type receivedPacket struct {
	address unsafe.Pointer
	size    uint32
}

// Session owns one adapter and its packet ring. Use one reader to pair
// ReadPacket with WaitReadable; multiple writers may use WritePacket.
// A Session must not be copied.
type Session struct {
	ring packetRing
	luid uint64
	life context.Context
	stop context.CancelFunc

	mu       sync.RWMutex
	done     sync.Once
	closeErr error
}

func newSession(ring packetRing, luid uint64) *Session {
	life, stop := context.WithCancel(context.Background())
	return &Session{ring: ring, luid: luid, life: life, stop: stop}
}

// LUID identifies this adapter for the lifetime of the session, not across
// restarts. It does not establish ownership of any routes on that adapter.
func (s *Session) LUID() uint64 { return s.luid }

// ReadPacket copies a single layer-3 packet, or returns ErrWouldBlock if no
// packet is ready. If dst is too small, the packet is dropped and the error
// is io.ErrShortBuffer. No Wintun-owned memory escapes this method.
func (s *Session) ReadPacket(dst []byte) (int, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.life.Err() != nil {
		return 0, ErrClosed
	}
	p, err := s.ring.receive()
	if err != nil {
		return 0, err
	}
	defer s.ring.release(p)
	if p.size == 0 || p.size > MaxPacketSize {
		return 0, ErrPacketSize
	}
	if len(dst) < int(p.size) {
		return 0, io.ErrShortBuffer
	}
	return copy(dst, unsafe.Slice((*byte)(p.address), int(p.size))), nil
}

// WritePacket writes one layer-3 packet, or returns ErrWouldBlock if the
// send ring is full. The caller owns retry/drop policy.
func (s *Session) WritePacket(src []byte) error {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.life.Err() != nil {
		return ErrClosed
	}
	if len(src) == 0 || len(src) > MaxPacketSize {
		return ErrPacketSize
	}
	return s.ring.send(src)
}

// WaitReadable waits for the ring's read signal. Call only after ReadPacket
// returned ErrWouldBlock, then retry ReadPacket (signals may be stale).
func (s *Session) WaitReadable(ctx context.Context) error {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.life.Err() != nil {
		return ErrClosed
	}
	wait, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(s.life, cancel)
	defer stop()
	err := s.ring.wait(wait)
	if s.life.Err() != nil {
		return ErrClosed
	}
	return err
}

// Close interrupts WaitReadable, waits for in-flight operations, and then
// releases the session, adapter, and DLL, in that order. It is idempotent.
func (s *Session) Close() error {
	s.done.Do(func() {
		s.stop()
		s.mu.Lock()
		defer s.mu.Unlock()
		s.closeErr = s.ring.close()
	})
	return s.closeErr
}
