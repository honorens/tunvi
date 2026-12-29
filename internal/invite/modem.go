package invite

import (
	"bytes"
	"compress/flate"
	"context"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"io"
	"math"
	"math/cmplx"

	"github.com/honorens/tunvi/internal/vpn/profile"
)

// SampleRate is the required PCM sample rate, in Hz.
const SampleRate = 48000

// The physical layer is designed for small speakers and microphones in rooms
// with echoes. A frame is a linear chirp, a pause, a header block with the
// payload size, and a payload block:
//
//   - Each symbol plays one of 16 tones in each of 6 adjacent bands, which
//     carries 24 coded bits. Tones are only compared within their band, so an
//     uneven frequency response or automatic gain does not matter.
//   - Symbols are much longer than typical echoes, and the receiver ignores
//     their beginning. Successive symbols alternate between even and odd FFT
//     bins, so the remaining echo of one symbol misses the tones of the next.
//   - Blocks have a CRC, and a convolutional code whose bits are interleaved
//     over the whole block. Lost bands and short noises can be corrected.
//
// The payload is the DEFLATE-compressed VLESS link. The CRC detects
// corruption, not impersonation.
const (
	toneBits    = 4
	bandTones   = 1 << toneBits
	bands       = 6
	symbolBits  = bands * toneBits
	windowSize  = 2048 // Analyzed part of a symbol; bins are 23.4 Hz apart.
	guardSize   = windowSize / 2
	symbolSize  = windowSize + guardSize
	rampSize    = guardSize / 4 // Fades at both ends of a symbol avoid clicks.
	windowStart = guardSize - 2*rampSize
	firstBin    = 64 // 1.5 kHz
	lastBin     = firstBin + 2*bands*bandTones

	chirpSize   = 8192
	chirpPause  = 2048
	silenceSize = SampleRate / 4 // Lets output devices wake up and drain.
	searchSize  = 4 * chirpSize
	searchStep  = searchSize / 2

	// minChirpMatch is the minimum fraction of the in-band energy that must
	// correlate with the chirp. Noise stays near 1/500; echoes spread the
	// energy of a real chirp over many delays, but its best path is above.
	minChirpMatch = 0.04

	headerBytes  = 4 // Payload size and the low half of its CRC-32.
	payloadExtra = 4 // CRC-32
	maxPayload   = 1024
)

var (
	errAudio = errors.New("no valid Tunvi invite found in the audio")

	// linkDictionary primes DEFLATE with the fixed parts of a link. Both
	// devices must use the same dictionary.
	linkDictionary = []byte("0123456789abcdef-%2F.org.net.com" +
		"&security=reality&sni=&fp=firefox&pbk=&sid=&spx=%2F&mode=auto" +
		"&mode=packet-up&security=tls&sni=&fp=firefox&alpn=h2%2Chttp%2F1.1&host=" +
		"vless://@:443?encryption=mlkem768x25519plus.native.0rtt." +
		"&flow=xtls-rprx-vision&type=xhttp&path=%2F#tunvi-")
)

// chirpAt returns the analytic synchronization signal.
func chirpAt(i int) complex128 {
	const low, high = float64(firstBin) / windowSize, float64(lastBin) / windowSize
	t := float64(i)
	return cmplx.Rect(1, 2*math.Pi*(low*t+(high-low)*t*t/(2*chirpSize)))
}

func toneBin(symbol, band, tone int) int {
	return firstBin + 2*(band*bandTones+tone) + symbol%2
}

// interleave returns the position of each coded bit in a block. Its stride
// near the golden ratio moves neighboring bits to distant symbols.
func interleave(size int) func(int) int {
	stride := int(float64(size) / math.Phi)
	for gcd(stride, size) != 1 {
		stride++
	}
	return func(i int) int { return i * stride % size }
}

func gcd(a, b int) int {
	for b != 0 {
		a, b = b, a%b
	}
	return a
}

// blockSymbols returns the number of symbols for a block of size bytes.
func blockSymbols(size int) int { return (codedBits(size) + symbolBits - 1) / symbolBits }

// appendBlock modulates one block with unit amplitude per tone.
func appendBlock(signal []float64, message []byte) []float64 {
	symbols := blockSymbols(len(message))
	block := make([]uint8, symbols*symbolBits)
	position := interleave(len(block))
	for i, bit := range encodeFEC(message) {
		block[position(i)] = bit
	}
	for symbol := range symbols {
		var step, phase [bands]float64
		for band := range bands {
			tone := 0
			for _, bit := range block[symbol*symbolBits+band*toneBits:][:toneBits] {
				tone = tone<<1 | int(bit)
			}
			step[band] = 2 * math.Pi * float64(toneBin(symbol, band, tone)) / windowSize
			// Quadratic phases keep the tones from peaking together.
			phase[band] = math.Pi * float64(band*band) / bands
		}
		for i := range symbolSize {
			var v float64
			for band := range bands {
				v += math.Sin(step[band]*float64(i) + phase[band])
			}
			signal = append(signal, v*fade(i, symbolSize))
		}
	}
	return signal
}

// fade is a raised-cosine envelope for a sound of size samples.
func fade(i, size int) float64 {
	edge := min(i, size-1-i)
	if edge >= rampSize {
		return 1
	}
	return 0.5 - 0.5*math.Cos(math.Pi*(float64(edge)+0.5)/rampSize)
}

func modulate(payload []byte) []float64 {
	header := binary.BigEndian.AppendUint16(nil, uint16(len(payload)))
	header = binary.BigEndian.AppendUint16(header, uint16(crc32.ChecksumIEEE(header)))
	payload = binary.BigEndian.AppendUint32(bytes.Clone(payload), crc32.ChecksumIEEE(payload))

	signal := make([]float64, silenceSize, 2*silenceSize+chirpSize+chirpPause+
		symbolSize*(blockSymbols(len(header))+blockSymbols(len(payload))))
	for i := range chirpSize {
		// The chirp has about the same power as a symbol.
		signal = append(signal, math.Sqrt(bands)*imag(chirpAt(i))*fade(i, chirpSize))
	}
	signal = append(signal, make([]float64, chirpPause)...)
	signal = appendBlock(signal, header)
	signal = appendBlock(signal, payload)
	return append(signal, make([]float64, silenceSize)...)
}

// WAV encodes the confidential profile as a mono, signed 16-bit PCM WAV file.
func WAV(p profile.Profile) ([]byte, error) {
	if !p.IsValid() {
		return nil, errLink
	}
	payload, err := compressLink(p.Link())
	if err != nil {
		return nil, err
	}
	signal := modulate(payload)
	var peak float64
	for _, v := range signal {
		peak = max(peak, math.Abs(v))
	}

	le := binary.LittleEndian
	pcmBytes := 2 * len(signal)
	wav := make([]byte, 0, 44+pcmBytes)
	wav = append(wav, "RIFF"...)
	wav = le.AppendUint32(wav, uint32(cap(wav)-8))
	wav = append(wav, "WAVEfmt "...)
	wav = le.AppendUint32(wav, 16)
	wav = le.AppendUint16(wav, 1) // PCM
	wav = le.AppendUint16(wav, 1) // mono
	wav = le.AppendUint32(wav, SampleRate)
	wav = le.AppendUint32(wav, SampleRate*2)
	wav = le.AppendUint16(wav, 2)
	wav = le.AppendUint16(wav, 16)
	wav = append(wav, "data"...)
	wav = le.AppendUint32(wav, uint32(pcmBytes))
	for _, v := range signal {
		// Leave headroom for resampling in the output device.
		wav = le.AppendUint16(wav, uint16(int16(0.8*math.MaxInt16*v/peak)))
	}
	return wav, nil
}

func compressLink(link string) ([]byte, error) {
	var out bytes.Buffer
	w, err := flate.NewWriterDict(&out, flate.BestCompression, linkDictionary)
	if err != nil {
		return nil, err
	}
	if _, err := io.WriteString(w, link); err != nil {
		return nil, err
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	if out.Len() > maxPayload {
		return nil, errLink
	}
	return out.Bytes(), nil
}

func decompressLink(payload []byte) (profile.Profile, error) {
	r := flate.NewReaderDict(bytes.NewReader(payload), linkDictionary)
	defer r.Close()
	link, err := io.ReadAll(io.LimitReader(r, profile.MaxLinkBytes+1))
	if err != nil {
		return profile.Profile{}, errLink
	}
	return parseRaw(string(link))
}

// Listen reads signed 16-bit mono little-endian PCM at SampleRate and returns
// as soon as it receives a valid frame. It does not close pcm. Cancellation
// is checked between reads; the caller must unblock a pending Read (for
// example by closing the capture stream) if the reader can block indefinitely.
func Listen(ctx context.Context, pcm io.Reader) (profile.Profile, error) {
	d := newDecoder()
	source := progressReader{r: pcm}
	var buf [4096]byte
	odd := 0 // An incomplete sample left at the start of buf.
	for {
		if err := ctx.Err(); err != nil {
			return profile.Profile{}, err
		}
		n, readErr := source.Read(buf[odd:])
		if err := ctx.Err(); err != nil {
			return profile.Profile{}, err
		}
		n += odd
		if p := d.write(buf[:n&^1]); p.IsValid() {
			return p, nil
		}
		if odd = n & 1; odd == 1 {
			buf[0] = buf[n-1]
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

// decoder searches the stream for chirps and receives a frame after each one.
// Frames are independent: a false or damaged start never hides a later one.
type decoder struct {
	samples  []float64 // Recent samples that are still needed.
	offset   int       // Stream position of samples[0].
	searched int       // Stream position of the next chirp search.
	frames   []*frame

	search, symbol        fft
	chirp                 []complex128 // Conjugate spectrum.
	band, match, spectrum []complex128 // Reused buffers.
}

func newDecoder() *decoder {
	d := &decoder{
		search: newFFT(searchSize), symbol: newFFT(windowSize),
		chirp: make([]complex128, searchSize),
		band:  make([]complex128, searchSize), match: make([]complex128, searchSize),
		spectrum: make([]complex128, windowSize),
	}
	for i := range chirpSize {
		d.chirp[i] = chirpAt(i)
	}
	d.search.forward(d.chirp)
	for i, v := range d.chirp {
		d.chirp[i] = cmplx.Conj(v)
	}
	return d
}

func (d *decoder) write(pcm []byte) profile.Profile {
	for ; len(pcm) != 0; pcm = pcm[2:] {
		d.samples = append(d.samples, float64(int16(binary.LittleEndian.Uint16(pcm))))
	}
	end := d.offset + len(d.samples)
	for d.searched+searchSize <= end {
		if at, ok := d.findChirp(d.samples[d.searched-d.offset:][:searchSize]); ok {
			d.frames = append(d.frames, newFrame(d.searched+at+chirpSize+chirpPause))
		}
		d.searched += searchStep
	}

	needed := d.searched
	active := d.frames[:0]
	for _, f := range d.frames {
		for !f.failed && f.next+symbolSize <= end {
			if p := f.add(d.bandEnergies(f)); p.IsValid() {
				return p
			}
		}
		if !f.failed {
			active = append(active, f)
			needed = min(needed, f.next)
		}
	}
	clear(d.frames[len(active):])
	d.frames = active
	if drop := needed - d.offset; drop > 0 {
		d.samples = d.samples[:copy(d.samples, d.samples[drop:])]
		d.offset = needed
	}
	return profile.Profile{}
}

// findChirp returns the best match that starts in the first searchStep
// samples, normalized by the in-band energy at the same place.
func (d *decoder) findChirp(samples []float64) (int, bool) {
	for i, v := range samples {
		d.band[i] = complex(v, 0)
	}
	d.search.forward(d.band)
	// Keep only positive in-band frequencies: noise elsewhere is irrelevant
	// and the magnitude of an analytic signal does not depend on its phase.
	const scale = searchSize / windowSize
	clear(d.band[:firstBin*scale])
	clear(d.band[lastBin*scale:])
	for i, v := range d.band {
		d.match[i] = v * d.chirp[i]
	}
	d.search.inverse(d.band)
	d.search.inverse(d.match)
	// Both inverse transforms have the same scale, which cancels out below.
	power := func(v complex128) float64 { return real(v)*real(v) + imag(v)*imag(v) }
	// Digital silence leaves only rounding errors, far below one PCM step.
	const silence = 1e-4 * chirpSize * searchSize * searchSize
	var energy float64
	for _, v := range d.band[:chirpSize] {
		energy += power(v)
	}
	at, best := 0, 0.0
	for i := range searchStep {
		if energy > silence {
			if match := power(d.match[i]) / (energy * chirpSize); match > best {
				at, best = i, match
			}
		}
		energy += power(d.band[i+chirpSize]) - power(d.band[i])
	}
	return at, best >= minChirpMatch
}

// bandEnergies measures all tones of the next symbol of a frame.
func (d *decoder) bandEnergies(f *frame) (energies [bands][bandTones]float64) {
	window := d.samples[f.next-d.offset+windowStart:][:windowSize]
	for i, v := range window {
		d.spectrum[i] = complex(v, 0)
	}
	d.symbol.forward(d.spectrum)
	for band := range bands {
		for tone := range bandTones {
			v := d.spectrum[toneBin(f.symbol, band, tone)]
			energies[band][tone] = real(v)*real(v) + imag(v)*imag(v)
		}
	}
	return energies
}

// frame collects the soft bits of the header block and then of the payload.
type frame struct {
	next    int // Stream position of the next symbol.
	symbol  int // Index of the next symbol in its block.
	size    int // Block size in bytes.
	payload bool
	failed  bool
	soft    []float64
}

func newFrame(start int) *frame { return &frame{next: start, size: headerBytes} }

func (f *frame) add(energies [bands][bandTones]float64) profile.Profile {
	for _, band := range energies {
		var total float64
		for _, energy := range band {
			total += energy
		}
		// The share of a band's energy bounds the weight of any one symbol:
		// a band without a clear tone contributes little.
		for bit := toneBits - 1; bit >= 0; bit-- {
			var best [2]float64
			for tone, energy := range band {
				value := tone >> bit & 1
				best[value] = max(best[value], energy)
			}
			var soft float64
			if total > 0 {
				soft = (best[1] - best[0]) / total
			}
			f.soft = append(f.soft, soft)
		}
	}
	f.next += symbolSize
	f.symbol++
	if f.symbol < blockSymbols(f.size) {
		return profile.Profile{}
	}

	position := interleave(len(f.soft))
	coded := make([]float64, codedBits(f.size))
	for i := range coded {
		coded[i] = f.soft[position(i)]
	}
	message := decodeFEC(coded, f.size)
	if f.payload {
		f.failed = true // The frame is over, whether or not it is valid.
		data, checksum := message[:f.size-payloadExtra], message[f.size-payloadExtra:]
		if crc32.ChecksumIEEE(data) != binary.BigEndian.Uint32(checksum) {
			return profile.Profile{}
		}
		p, _ := decompressLink(data)
		return p
	}
	size := int(binary.BigEndian.Uint16(message))
	if uint16(crc32.ChecksumIEEE(message[:2])) != binary.BigEndian.Uint16(message[2:]) ||
		size == 0 || size > maxPayload {
		f.failed = true
		return profile.Profile{}
	}
	*f = frame{next: f.next, size: size + payloadExtra, payload: true}
	return profile.Profile{}
}
