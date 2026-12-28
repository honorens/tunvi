package invite

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"io"
	"math/rand/v2"
	"testing"

	"github.com/honorens/tunvi/internal/vpn/profile"
)

func testWAV(t *testing.T) []byte {
	t.Helper()
	wav, err := WAV(testProfile(t))
	if err != nil {
		t.Fatal(err)
	}
	return wav
}

func TestWAV(t *testing.T) {
	wav := testWAV(t)
	p, err := Read(bytes.NewReader(wav))
	requireProfile(t, p, err)
	if _, err := WAV(profile.Profile{}); !errors.Is(err, errLink) {
		t.Fatal("exported an invalid profile")
	}

	// RIFF metadata can precede the audio; odd chunks have a pad byte.
	metadata := append(bytes.Clone(wav[:36]), []byte("JUNK\x03\x00\x00\x00abc\x00")...)
	metadata = append(metadata, wav[36:]...)
	binary.LittleEndian.PutUint32(metadata[4:], uint32(len(metadata)-8))
	p, err = Read(bytes.NewReader(metadata))
	requireProfile(t, p, err)

	for name, bad := range map[string]func([]byte) []byte{
		"truncated":  func(w []byte) []byte { return w[:len(w)-80] },
		"trailing":   func(w []byte) []byte { return append(w, 0) },
		"chunk size": func(w []byte) []byte { binary.LittleEndian.PutUint32(w[40:], ^uint32(0)); return w },
		"channels":   func(w []byte) []byte { w[22] = 2; return w },
		"sample rate": func(w []byte) []byte {
			binary.LittleEndian.PutUint32(w[24:], 44100)
			return w
		},
		"bit depth": func(w []byte) []byte { w[34] = 8; return w },
	} {
		t.Run(name, func(t *testing.T) {
			if p, err := Read(bytes.NewReader(bad(bytes.Clone(wav)))); p.IsValid() || !errors.Is(err, errFile) {
				t.Fatal("accepted invalid WAV")
			}
		})
	}
}

func TestListenChunkedNoisyAndSkewed(t *testing.T) {
	clean := testWAV(t)[44:]
	for _, skew := range []float64{0.993, 1, 1.007} {
		rng := rand.New(rand.NewPCG(32, 11))
		// Non-aligned lead-in, DC offset, noise, a delayed echo, and
		// slightly mismatched playback/capture sample clocks.
		var noisy []byte
		for i := -8573; i < int(float64(len(clean)/2-2)/skew); i++ {
			sample := func(i int) float64 {
				pos := float64(i) * skew
				if pos < 0 {
					return 0
				}
				j := int(pos)
				fraction := pos - float64(j)
				a := int16(binary.LittleEndian.Uint16(clean[2*j:]))
				b := int16(binary.LittleEndian.Uint16(clean[2*j+2:]))
				return (1-fraction)*float64(a) + fraction*float64(b)
			}
			v := .45*sample(i) + .14*sample(i-73) + float64(1200+rng.IntN(7601)-3800)
			noisy = binary.LittleEndian.AppendUint16(noisy, uint16(int16(v)))
		}
		src := bytes.NewReader(noisy)
		p, err := Listen(t.Context(), readFunc(func(buf []byte) (int, error) {
			if src.Len() == 0 {
				t.Fatal("decoder waited for EOF rather than returning the frame")
			}
			return src.Read(buf[:1+rng.IntN(len(buf))])
		}))
		requireProfile(t, p, err)
	}
}

func TestListenRejectsBadFramesAndResynchronizes(t *testing.T) {
	good := testWAV(t)[44:]
	replaceByte := func(pcm []byte, at int, value byte) {
		byteOffset := 2 * (silenceSamples + samplesPerSymbol*(preambleBits+64+8*at))
		for i := range 8 {
			bit := value >> (7 - i) & 1
			for _, tone := range tones {
				binary.LittleEndian.PutUint16(pcm[byteOffset:], uint16(int16(14000*tone[2*bit])))
				byteOffset += 2
			}
		}
	}
	badCRC, tooLarge, incomplete := bytes.Clone(good), bytes.Clone(good), bytes.Clone(good)
	replaceByte(badCRC, 2, 'w')
	replaceByte(tooLarge, 0, 0xff)
	replaceByte(incomplete, 0, 0x10)
	replaceByte(incomplete, 1, 0)
	badProfile := bytes.Clone(good)
	invalid := []byte(testLink)
	invalid[0] = 'w'
	replaceByte(badProfile, 2, invalid[0])
	frame := binary.BigEndian.AppendUint16(nil, uint16(len(invalid)))
	frame = append(frame, invalid...)
	// Reuse a checksum computed on the corrupted payload so parsing, not
	// the CRC, rejects this frame.
	crc := binary.BigEndian.AppendUint32(nil, crc32.ChecksumIEEE(frame))
	for i, b := range crc {
		replaceByte(badProfile, len(frame)+i, b)
	}
	for name, bad := range map[string][]byte{
		"CRC": badCRC, "oversize": tooLarge, "incomplete": incomplete,
		"invalid profile": badProfile,
	} {
		t.Run(name, func(t *testing.T) {
			if p, err := Listen(t.Context(), bytes.NewReader(bad)); p.IsValid() || !errors.Is(err, errAudio) {
				t.Fatal("accepted bad frame")
			}
			p, err := Listen(t.Context(), io.MultiReader(bytes.NewReader(bad), bytes.NewReader(good)))
			requireProfile(t, p, err)
		})
	}
}

func TestListenCancellationAndReadErrors(t *testing.T) {
	for _, cause := range []error{errors.New(testLink), nil} {
		if p, err := Listen(t.Context(), readFunc(func([]byte) (int, error) {
			return 0, cause
		})); p.IsValid() || !errors.Is(err, errAudio) {
			t.Fatal("did not bound a failed or stalled read, or disclosed its error")
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	if p, err := Listen(ctx, readFunc(func([]byte) (int, error) {
		cancel()
		return 0, io.EOF
	})); p.IsValid() || !errors.Is(err, context.Canceled) {
		t.Fatal("ignored cancellation during read")
	}
}
