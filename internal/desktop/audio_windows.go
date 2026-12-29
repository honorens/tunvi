package desktop

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"github.com/honorens/tunvi/internal/invite"
	"github.com/honorens/tunvi/internal/vpn/profile"
)

var (
	winmm   = windows.NewLazySystemDLL("winmm.dll")
	waveIn  = waveProcs("waveIn", "AddBuffer")
	waveOut = waveProcs("waveOut", "Write")

	// Keep pins reachable if a driver fails both unprepare and close.
	orphanedWaveBuffers sync.Map
)

type waveAPI struct {
	open, prepare, submit, reset, unprepare, close *windows.LazyProc
}

func waveProcs(prefix, submit string) waveAPI {
	return waveAPI{
		open:      winmm.NewProc(prefix + "Open"),
		prepare:   winmm.NewProc(prefix + "PrepareHeader"),
		submit:    winmm.NewProc(prefix + submit),
		reset:     winmm.NewProc(prefix + "Reset"),
		unprepare: winmm.NewProc(prefix + "UnprepareHeader"),
		close:     winmm.NewProc(prefix + "Close"),
	}
}

// NativeAudio reports whether this build includes desktop audio.
const NativeAudio = true

const waveDone = 1 // WHDR_DONE

// WAVEFORMATEX and WAVEHDR use native pointer alignment on amd64 and arm64.
type waveFormat struct {
	format, channels   uint16
	rate, bytesPerSec  uint32
	block, bits, extra uint16
}

type waveHeader struct {
	data             *byte
	length, recorded uint32
	user             uintptr
	flags, loops     uint32
	next, reserved   uintptr
}

type waveBuffer struct {
	header   *waveHeader
	samples  []byte
	pin      runtime.Pinner
	prepared bool
}

type waveDevice struct {
	api     waveAPI
	handle  uintptr
	buffers []*waveBuffer
}

func openWave(ctx context.Context, api waveAPI) (*waveDevice, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	device := &waveDevice{api: api}
	format := waveFormat{format: 1, channels: 1, rate: invite.SampleRate, bytesPerSec: 2 * invite.SampleRate, block: 2, bits: 16}
	// WAVE_MAPPER selects the preferred system device. CALLBACK_NULL uses
	// WAVEHDR completion flags, without callbacks into the Go runtime.
	res, _, _ := api.open.Call(uintptr(unsafe.Pointer(&device.handle)), uintptr(^uint32(0)), uintptr(unsafe.Pointer(&format)), 0, 0, 0)
	if err := waveError(api.open, res); err != nil {
		return nil, err
	}
	return device, nil
}

func (d *waveDevice) buffer(size int) (*waveBuffer, error) {
	// WinMM owns both addresses until reset/unprepare. Pin them for the
	// entire native operation, not just for the syscall that submits them.
	buf := &waveBuffer{
		header:  new(waveHeader),
		samples: make([]byte, size),
	}
	buf.header.data, buf.header.length = &buf.samples[0], uint32(size)
	buf.pin.Pin(buf.header)
	buf.pin.Pin(buf.header.data)
	d.buffers = append(d.buffers, buf)
	if err := d.callHeader(d.api.prepare, buf); err != nil {
		return nil, err
	}
	buf.prepared = true
	return buf, nil
}

func (d *waveDevice) callHeader(proc *windows.LazyProc, b *waveBuffer) error {
	res, _, _ := proc.Call(d.handle, uintptr(unsafe.Pointer(b.header)), unsafe.Sizeof(waveHeader{}))
	return waveError(proc, res)
}

func (d *waveDevice) close() error {
	r, _, _ := d.api.reset.Call(d.handle)
	err := waveError(d.api.reset, r)
	for _, b := range d.buffers {
		if b.prepared {
			e := d.callHeader(d.api.unprepare, b)
			err = errors.Join(err, e)
			b.prepared = e != nil
		}
	}
	r, _, _ = d.api.close.Call(d.handle)
	err = errors.Join(err, waveError(d.api.close, r))
	for _, b := range d.buffers {
		// Never return memory still owned by the driver, even if the
		// device unexpectedly fails both unprepare and close.
		if r == 0 || !b.prepared {
			b.pin.Unpin()
		} else {
			orphanedWaveBuffers.Store(b, struct{}{})
		}
	}
	return err
}

func waveError(proc *windows.LazyProc, code uintptr) error {
	if code == 0 {
		return nil
	}
	return fmt.Errorf("%s failed (WinMM status %d)", proc.Name, code)
}

func (b *waveBuffer) await(ctx context.Context) error {
	for atomic.LoadUint32(&b.header.flags)&waveDone == 0 {
		if err := audioWait(ctx); err != nil {
			return err
		}
	}
	return ctx.Err()
}

func PlayAudio(ctx context.Context, wav []byte) (err error) {
	pcm, err := playbackPCM(wav)
	if err != nil {
		return err
	}
	d, err := openWave(ctx, waveOut)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, d.close()) }()
	b, err := d.buffer(len(pcm))
	if err != nil {
		return err
	}
	copy(b.samples, pcm)
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := d.callHeader(d.api.submit, b); err != nil {
		return err
	}
	return b.await(ctx)
}

func ListenAudio(ctx context.Context) (_ profile.Profile, err error) {
	if err := ctx.Err(); err != nil {
		return profile.Profile{}, err
	}
	if microphoneDenied() {
		return profile.Profile{}, ErrAudioPermission
	}
	d, err := openWave(ctx, waveIn)
	if err != nil {
		return profile.Profile{}, err
	}
	defer func() { err = errors.Join(err, d.close()) }()
	for range 25 { // Half a second: a late read must not lose samples.
		b, err := d.buffer(invite.SampleRate * 2 / 50) // 20 ms of PCM
		if err != nil {
			return profile.Profile{}, err
		}
		if err := d.callHeader(d.api.submit, b); err != nil {
			return profile.Profile{}, err
		}
	}
	start := winmm.NewProc("waveInStart")
	res, _, _ := start.Call(d.handle)
	if err := waveError(start, res); err != nil {
		return profile.Profile{}, err
	}
	return invite.Listen(ctx, &waveReader{ctx: ctx, device: d})
}

type waveReader struct {
	ctx    context.Context
	device *waveDevice
	index  int
	offset int
}

func (r *waveReader) Read(dst []byte) (int, error) {
	for {
		b := r.device.buffers[r.index]
		if err := b.await(r.ctx); err != nil {
			return 0, err
		}
		size := int(b.header.recorded)
		if size > len(b.samples) || size%2 != 0 || size < r.offset {
			return 0, errors.New("invalid WinMM capture buffer")
		}
		n := copy(dst, b.samples[r.offset:size])
		r.offset += n
		if r.offset == size {
			if err := r.device.callHeader(r.device.api.submit, b); err != nil {
				return n, err
			}
			r.index = (r.index + 1) % len(r.device.buffers)
			r.offset = 0
		}
		if n != 0 || len(dst) == 0 {
			return n, nil
		}
	}
}

func microphoneDenied() bool {
	// WinMM reports denied devices as unavailable on some Windows versions
	// rather than distinguishing privacy from a missing audio device.
	const microphone = `Software\Microsoft\Windows\CurrentVersion\CapabilityAccessManager\ConsentStore\microphone`
	denied := func(root registry.Key, path string) bool {
		key, err := registry.OpenKey(root, path, registry.QUERY_VALUE)
		if err != nil {
			return false
		}
		defer key.Close()
		value, _, err := key.GetStringValue("Value")
		return err == nil && strings.EqualFold(value, "Deny")
	}
	return denied(registry.LOCAL_MACHINE, microphone) || denied(registry.CURRENT_USER, microphone+`\NonPackaged`)
}
