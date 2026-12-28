//go:build (linux && !android) || windows

package desktop

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"time"

	"github.com/honorens/tunvi/internal/invite"
)

var (
	ErrAudioPermission = errors.New("microphone permission required")
	errPlaybackFormat  = errors.New("expected a generated Tunvi WAV")
)

// playbackPCM accepts the canonical header written by invite.WAV. File
// import (which supports additional RIFF chunks) is handled by invite.Read.
func playbackPCM(wav []byte) ([]byte, error) {
	le := binary.LittleEndian
	if len(wav) <= 44 || len(wav) > 16<<20 || len(wav)%2 != 0 ||
		!bytes.Equal(wav[:4], []byte("RIFF")) || int(le.Uint32(wav[4:8])) != len(wav)-8 ||
		!bytes.Equal(wav[8:16], []byte("WAVEfmt ")) || le.Uint32(wav[16:20]) != 16 ||
		le.Uint16(wav[20:22]) != 1 || le.Uint16(wav[22:24]) != 1 ||
		le.Uint32(wav[24:28]) != invite.SampleRate || le.Uint32(wav[28:32]) != invite.SampleRate*2 ||
		le.Uint16(wav[32:34]) != 2 || le.Uint16(wav[34:36]) != 16 ||
		!bytes.Equal(wav[36:40], []byte("data")) || int(le.Uint32(wav[40:44])) != len(wav)-44 {
		return nil, errPlaybackFormat
	}
	return wav[44:], nil
}

// Audio backends use short cancellable waits when a nonblocking device is
// not ready. Async overflow/error propagation still comes from the device.
func audioWait(ctx context.Context) error {
	timer := time.NewTimer(5 * time.Millisecond)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
