package invite

import (
	"context"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"io"
	"math"

	"github.com/honorens/tunvi/internal/vpn/profile"
)

// SampleRate is the required PCM sample rate, in Hz.
const SampleRate = 48000

// The physical layer is noncoherent binary FSK at 1200 baud, using orthogonal
// 1200 Hz (0) and 2400 Hz (1) tones. The preamble trains the receiver's bit
// clock. The sync word is followed by a big-endian uint16 byte count, the raw
// VLESS link, and a big-endian IEEE CRC-32 of the count and payload. Bits are
// sent most significant first. CRC detects corruption, not impersonation.
const (
	samplesPerSymbol = SampleRate / 1200
	samplesPerTick   = 5
	ticksPerSymbol   = samplesPerSymbol / samplesPerTick
	preambleBits     = 192
	syncWord         = uint64(0xd391da26a7bc4e15)
	silenceSamples   = SampleRate * 80 / 1000
)

var errAudio = errors.New("no valid Tunvi invite found in the audio")

var tones = func() [samplesPerSymbol][4]float64 {
	var table [samplesPerSymbol][4]float64
	for i := range table {
		phase := 2 * math.Pi * float64(i) / samplesPerSymbol
		table[i][0], table[i][1] = math.Sincos(phase)
		table[i][2], table[i][3] = math.Sincos(2 * phase)
	}
	return table
}()

// WAV encodes the confidential profile as a mono, signed 16-bit PCM WAV file.
func WAV(p profile.Profile) ([]byte, error) {
	raw := p.Link()
	if raw == "" || len(raw) > profile.MaxLinkBytes {
		return nil, errLink
	}
	frame := make([]byte, 2+len(raw)+4)
	binary.BigEndian.PutUint16(frame, uint16(len(raw)))
	copy(frame[2:], raw)
	binary.BigEndian.PutUint32(frame[len(frame)-4:], crc32.ChecksumIEEE(frame[:len(frame)-4]))

	pcmBytes := 2 * (2*silenceSamples + samplesPerSymbol*(preambleBits+64+8*len(frame)))
	wav := make([]byte, 44+pcmBytes)
	le := binary.LittleEndian
	copy(wav, "RIFF")
	le.PutUint32(wav[4:], uint32(len(wav)-8))
	copy(wav[8:], "WAVEfmt ")
	le.PutUint32(wav[16:], 16)
	le.PutUint16(wav[20:], 1) // PCM
	le.PutUint16(wav[22:], 1) // mono
	le.PutUint32(wav[24:], SampleRate)
	le.PutUint32(wav[28:], SampleRate*2)
	le.PutUint16(wav[32:], 2)
	le.PutUint16(wav[34:], 16)
	copy(wav[36:], "data")
	le.PutUint32(wav[40:], uint32(pcmBytes))

	pcm := wav[44+2*silenceSamples:]
	// Both tones make an integer number of cycles per symbol, so switching
	// tones at symbol boundaries preserves phase continuity.
	symbol := func(bit uint64) {
		for _, tone := range tones {
			le.PutUint16(pcm, uint16(int16(14000*tone[bit*2])))
			pcm = pcm[2:]
		}
	}
	for i := range preambleBits {
		symbol(uint64(i & 1))
	}
	for i := 63; i >= 0; i-- {
		symbol(syncWord >> i & 1)
	}
	for _, b := range frame {
		for i := 7; i >= 0; i-- {
			symbol(uint64(b>>i) & 1)
		}
	}
	return wav, nil
}

// Listen reads signed 16-bit mono little-endian PCM at SampleRate and returns
// as soon as it receives a valid frame. It does not close pcm. Cancellation
// is checked between reads; the caller must unblock a pending Read (for
// example by closing the capture stream) if the reader can block indefinitely.
func Listen(ctx context.Context, pcm io.Reader) (profile.Profile, error) {
	var d decoder
	var buf [2048]byte
	var lo byte
	odd := false
	source := progressReader{r: pcm}
	for {
		if err := ctx.Err(); err != nil {
			return profile.Profile{}, err
		}
		n, readErr := source.Read(buf[:])
		if err := ctx.Err(); err != nil {
			return profile.Profile{}, err
		}
		for _, b := range buf[:n] {
			if odd {
				p := d.sample(int16(uint16(b)<<8 | uint16(lo)))
				if p.IsValid() {
					return p, nil
				}
			} else {
				lo = b
			}
			odd = !odd
		}
		if readErr != nil {
			// Reader errors may contain filenames or other private data.
			return profile.Profile{}, errAudio
		}
	}
}

// progressReader bounds the number of consecutive empty reads from a broken
// source without treating a temporary empty read as end of input.
type progressReader struct {
	r     io.Reader
	empty int
}

func (r *progressReader) Read(p []byte) (int, error) {
	n, err := r.r.Read(p)
	if n < 0 || n > len(p) {
		return 0, io.ErrNoProgress
	}
	if n > 0 || err != nil || len(p) == 0 {
		r.empty = 0
	} else if r.empty++; r.empty >= 100 {
		return 0, io.ErrNoProgress
	}
	return n, err
}

type decoder struct {
	// The duplicated ring makes each oldest-to-newest window contiguous.
	samples          [2 * samplesPerSymbol]float64
	pos, samplesSeen int
	level            uint64
	sync             uint64
	acquire          int
	payloadClock     int
	adjusted         bool
	active           bool

	frame    [2 + profile.MaxLinkBytes + 4]byte
	used     int
	want     int
	bitCount int
	value    byte
}

func (d *decoder) sample(sample int16) profile.Profile {
	d.samples[d.pos] = float64(sample)
	d.samples[d.pos+samplesPerSymbol] = float64(sample)
	d.pos++
	if d.pos == samplesPerSymbol {
		d.pos = 0
	}
	if d.samplesSeen < samplesPerSymbol {
		d.samplesSeen++
	}
	if d.samplesSeen < samplesPerSymbol || d.pos%samplesPerTick != 0 {
		return profile.Profile{}
	}

	// Quadrature correlation estimates both tone energies independently
	// of phase. A full symbol's window also rejects constant DC offsets.
	var loSin, loCos, hiSin, hiCos float64
	for i, x := range d.samples[d.pos : d.pos+samplesPerSymbol] {
		tone := tones[i]
		loSin += x * tone[0]
		loCos += x * tone[1]
		hiSin += x * tone[2]
		hiCos += x * tone[3]
	}
	lo := loSin*loSin + loCos*loCos
	hi := hiSin*hiSin + hiCos*hiCos
	prev := d.level
	// Hysteresis suppresses ambiguous decisions on transition edges.
	switch {
	case hi > 1.25*lo:
		d.level = 1
	case lo > 1.25*hi:
		d.level = 0
	}
	edge := d.level != prev

	// Always search for new sync, including during a damaged or incomplete
	// frame. Acquisition locks to the latest edge; payload timing instead
	// follows plausible edges gently to ride through individual glitches.
	d.acquire--
	if edge {
		d.acquire = ticksPerSymbol / 2
	}
	if d.acquire <= 0 {
		d.acquire = ticksPerSymbol
		d.sync = d.sync<<1 | d.level
		if d.sync == syncWord {
			d.active, d.adjusted = true, false
			d.payloadClock = ticksPerSymbol
			d.used, d.want, d.bitCount, d.value = 0, 0, 0, 0
			return profile.Profile{}
		}
	}
	if !d.active {
		return profile.Profile{}
	}
	d.payloadClock--
	half := ticksPerSymbol / 2
	if edge && !d.adjusted && d.payloadClock >= half-2 && d.payloadClock <= half+2 {
		if d.payloadClock < half {
			d.payloadClock++
		} else if d.payloadClock > half {
			d.payloadClock--
		}
		d.adjusted = true
	}
	if d.payloadClock > 0 {
		return profile.Profile{}
	}
	d.payloadClock, d.adjusted = ticksPerSymbol, false
	return d.payloadBit(byte(d.level))
}

func (d *decoder) payloadBit(bit byte) profile.Profile {
	d.value = d.value<<1 | bit
	d.bitCount++
	if d.bitCount != 8 {
		return profile.Profile{}
	}
	d.frame[d.used] = d.value
	d.used++
	d.bitCount, d.value = 0, 0
	if d.used == 2 {
		size := int(binary.BigEndian.Uint16(d.frame[:2]))
		if size == 0 || size > profile.MaxLinkBytes {
			d.active = false
		}
		d.want = 2 + size + 4
	}
	if d.used != d.want {
		return profile.Profile{}
	}
	d.active = false
	data, checksum := d.frame[:d.used-4], d.frame[d.used-4:d.used]
	if crc32.ChecksumIEEE(data) != binary.BigEndian.Uint32(checksum) {
		return profile.Profile{}
	}
	p, _ := parseRaw(string(data[2:]))
	return p
}
