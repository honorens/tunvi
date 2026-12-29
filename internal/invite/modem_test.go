package invite

import (
	"bytes"
	"cmp"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"math"
	"math/rand/v2"
	"strings"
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

// room models a small speaker, an echoing room, and a microphone.
type room struct {
	reverb float64 // Echo energy relative to the direct sound.
	decay  float64 // Seconds until echoes fall by 60 dB.
	tilt   float64 // Loss at 1.5 kHz relative to 6 kHz, in dB.
	noise  float64 // White noise relative to the received signal, RMS.
	skew   float64 // Clock ratio of the two devices.
	drive  float64 // Gain before the speaker clips softly.
}

// record returns what the microphone captures, with noise around the frame.
func (r room) record(pcm []byte, seed uint64) []byte {
	rng := rand.New(rand.NewPCG(seed, 11))
	const lead = 28573 // Not aligned with symbols or searches.
	skew := cmp.Or(r.skew, 1)
	count := int(float64(len(pcm)/2-1) / skew)
	size := 1
	for size < lead+count+SampleRate {
		size *= 2
	}
	signal, response := make([]complex128, size), make([]complex128, size)
	for i := range count {
		position := float64(i) * skew
		j := int(position)
		a := float64(int16(binary.LittleEndian.Uint16(pcm[2*j:])))
		b := float64(int16(binary.LittleEndian.Uint16(pcm[2*j+2:])))
		v := (a + (b-a)*(position-float64(j))) / math.MaxInt16
		if r.drive != 0 {
			v = math.Tanh(r.drive * v)
		}
		signal[lead+i] = complex(v, 0)
	}
	response[0] = 1
	if r.reverb != 0 {
		var energy float64
		tail := int(r.decay * SampleRate)
		for i := 48; i < tail; i++ {
			v := rng.NormFloat64() * math.Pow(10, -3*float64(i)/float64(tail))
			response[i] = complex(v, 0)
			energy += v * v
		}
		for i := 48; i < tail; i++ {
			response[i] *= complex(math.Sqrt(r.reverb/energy), 0)
		}
	}
	transform := newFFT(size)
	transform.forward(signal)
	transform.forward(response)
	for i := range signal {
		frequency := float64(min(i, size-i)) * SampleRate / float64(size)
		octaves := math.Log2(6000 / max(frequency, 100))
		signal[i] *= response[i] * complex(math.Pow(10, -r.tilt*octaves/2/20), 0)
	}
	transform.inverse(signal)
	var power float64
	for _, v := range signal[lead : lead+count] {
		power += real(v) * real(v) / float64(count)
	}
	out := make([]byte, 0, 2*(lead+count+SampleRate))
	for _, v := range signal[:lead+count+SampleRate] {
		level := real(v)/math.Sqrt(power) + r.noise*rng.NormFloat64()
		// A quiet recording with a constant microphone offset.
		out = binary.LittleEndian.AppendUint16(out, uint16(int16(900*level/(1+r.noise)+300)))
	}
	return out
}

func TestListenInRooms(t *testing.T) {
	clean := testWAV(t)[44:]
	for name, r := range map[string]room{
		"near":         {noise: 0.1},
		"slow clock":   {noise: 0.3, skew: 0.9995},
		"fast clock":   {noise: 0.3, skew: 1.0005},
		"loud noise":   {noise: 3, reverb: 1, decay: 0.3},
		"echoes":       {noise: 0.3, reverb: 4, decay: 0.6},
		"tiny speaker": {noise: 1, reverb: 1, decay: 0.4, tilt: 18, drive: 3},
	} {
		t.Run(name, func(t *testing.T) {
			for seed := range uint64(3) {
				rng := rand.New(rand.NewPCG(seed, 32))
				src := bytes.NewReader(r.record(clean, seed))
				p, err := Listen(t.Context(), readFunc(func(buf []byte) (int, error) {
					if src.Len() == 0 {
						t.Fatal("decoder waited for EOF rather than returning the frame")
					}
					return src.Read(buf[:1+rng.IntN(len(buf))])
				}))
				requireProfile(t, p, err)
			}
		})
	}
}

func TestListenCorrectsGaps(t *testing.T) {
	pcm := testWAV(t)[44:]
	// Lose a quarter of a second in the middle of the payload.
	clear(pcm[len(pcm)/2:][:SampleRate/2])
	p, err := Listen(t.Context(), bytes.NewReader(pcm))
	requireProfile(t, p, err)
}

func TestListenRejectsBadFramesAndResynchronizes(t *testing.T) {
	encode := func(payload []byte) []byte {
		var pcm []byte
		for _, v := range modulate(payload) {
			pcm = binary.LittleEndian.AppendUint16(pcm, uint16(int16(4000*v)))
		}
		return pcm
	}
	compress := func(link string) []byte {
		payload, err := compressLink(link)
		if err != nil {
			t.Fatal(err)
		}
		return payload
	}
	good := testWAV(t)[44:]
	header := 2 * (silenceSize + chirpSize + chirpPause)
	payload := header + 2*symbolSize*blockSymbols(headerBytes)
	noHeader, noPayload := bytes.Clone(good), bytes.Clone(good)
	clear(noHeader[header:payload])
	clear(noPayload[payload : payload+(len(good)-payload)*3/4])
	for name, bad := range map[string][]byte{
		"lost header":      noHeader,
		"lost payload":     noPayload,
		"cut off":          good[:len(good)/2],
		"empty":            encode(nil),
		"oversize":         encode(make([]byte, maxPayload+1)),
		"not compressed":   encode([]byte(testLink)),
		"invalid profile":  encode(compress("w" + testLink[1:])),
		"too much content": encode(compress(strings.Repeat("0", 100*profile.MaxLinkBytes))),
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

func TestWAVFitsLongestNames(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 2))
	domain := func() string {
		name := make([]byte, 253)
		for i := range name {
			name[i] = byte('a' + rng.IntN(26))
			if i%64 == 63 {
				name[i] = '.'
			}
		}
		return string(name)
	}
	server, front := domain(), domain()
	link := strings.Replace(testLink, "@vpn.example.com", "@"+server, 1)
	link = strings.ReplaceAll(link, "=vpn.example.com", "="+front)
	link = strings.Replace(link, "#tunvi-test", "#tunvi-"+server, 1)
	want, err := profile.Parse(link)
	if err != nil {
		t.Fatal(err)
	}
	wav, err := WAV(want)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := Read(bytes.NewReader(wav)); err != nil || got.Link() != link {
		t.Fatalf("could not recover a long profile: %v", err)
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
