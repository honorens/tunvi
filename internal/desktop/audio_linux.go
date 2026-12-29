//go:build linux && !android && cgo

package desktop

/*
#cgo LDFLAGS: -ldl -pthread
#include <dlfcn.h>
#include <errno.h>
#include <pthread.h>

// Link to the ALSA runtime, not its development package. Distributions with
// PulseAudio or PipeWire route the ALSA default PCM via their usual plugins.
typedef struct _snd_pcm snd_pcm_t;
static int (*alsa_open)(snd_pcm_t **, const char *, int, int);
static int (*alsa_set_params)(snd_pcm_t *, int, int, unsigned, unsigned, int, unsigned);
static long (*alsa_read)(snd_pcm_t *, void *, unsigned long);
static long (*alsa_write)(snd_pcm_t *, const void *, unsigned long);
static int (*alsa_prepare)(snd_pcm_t *);
static int (*alsa_start)(snd_pcm_t *);
static int (*alsa_drain)(snd_pcm_t *);
static int (*alsa_drop)(snd_pcm_t *);
static int (*alsa_close)(snd_pcm_t *);
static pthread_once_t alsa_once = PTHREAD_ONCE_INIT;
static int alsa_ready;

static void load_alsa(void) {
	void *lib = dlopen("libasound.so.2", RTLD_NOW | RTLD_LOCAL);
	if (!lib) return;
	#define LOAD(name, symbol) do { alsa_##name = dlsym(lib, "snd_pcm_" #symbol); if (!alsa_##name) goto fail; } while (0)
	LOAD(open, open);
	LOAD(set_params, set_params);
	LOAD(read, readi);
	LOAD(write, writei);
	LOAD(prepare, prepare);
	LOAD(start, start);
	LOAD(drain, drain);
	LOAD(drop, drop);
	LOAD(close, close);
	#undef LOAD
	alsa_ready = 1;
	return;
fail:
	dlclose(lib);
}

static int open_pcm(snd_pcm_t **p, int capture, unsigned rate) {
	pthread_once(&alsa_once, load_alsa);
	if (!alsa_ready) return -ENOSYS;
	// SND_PCM_STREAM_{PLAYBACK,CAPTURE}, SND_PCM_NONBLOCK.
	int err = alsa_open(p, "default", capture, 1);
	if (err < 0) return err;
	// SND_PCM_FORMAT_S16_LE, SND_PCM_ACCESS_RW_INTERLEAVED. Capture gets half
	// a second of latency: a late read must not lose samples.
	err = alsa_set_params(*p, 2, 3, 1, rate, 1, capture ? 500000 : 80000);
	if (!err && capture) err = alsa_start(*p);
	if (err < 0) {
		alsa_close(*p);
		*p = NULL;
	}
	return err;
}

static long read_pcm(snd_pcm_t *p, void *buf, unsigned long frames) {
	long ret = alsa_read(p, buf, frames);
	if (ret != -EPIPE && ret != -ESTRPIPE) return ret;
	// Discard a discontinuity caused by overrun/suspend and resume capture.
	int err = alsa_prepare(p);
	if (!err) err = alsa_start(p);
	return err < 0 ? err : -EAGAIN;
}

static long write_pcm(snd_pcm_t *p, const void *buf, unsigned long frames) {
	return alsa_write(p, buf, frames);
}

static int drain_pcm(snd_pcm_t *p) { return alsa_drain(p); }
static void close_pcm(snd_pcm_t *p) { alsa_drop(p); alsa_close(p); }
*/
import "C"

import (
	"context"
	"fmt"
	"syscall"
	"unsafe"

	"github.com/honorens/tunvi/internal/invite"
	"github.com/honorens/tunvi/internal/vpn/profile"
)

// NativeAudio reports whether this build includes desktop audio.
const NativeAudio = true

func ListenAudio(ctx context.Context) (profile.Profile, error) {
	pcm, err := openPCM(ctx, true)
	if err != nil {
		return profile.Profile{}, err
	}
	defer stopPCM(pcm)
	return invite.Listen(ctx, alsaInput{ctx, pcm})
}

func PlayAudio(ctx context.Context, wav []byte) error {
	samples, err := playbackPCM(wav)
	if err != nil {
		return err
	}
	pcm, err := openPCM(ctx, false)
	if err != nil {
		return err
	}
	defer stopPCM(pcm)
	for len(samples) > 0 {
		if err := ctx.Err(); err != nil {
			return err
		}
		// The plugin processes these buffers synchronously. Keep increments
		// small even when a default PCM has unusually large buffers.
		chunk := samples[:min(len(samples), 4096)]
		r := int(C.write_pcm(pcm, unsafe.Pointer(&chunk[0]), C.ulong(len(chunk)/2)))
		switch {
		case r > 0:
			samples = samples[2*r:]
		case r == 0 || r == -int(syscall.EAGAIN) || r == -int(syscall.EINTR):
			if err := audioWait(ctx); err != nil {
				return err
			}
		default:
			// An underrun corrupts a modem frame; report failure rather
			// than quietly continuing after a hole in the signal.
			return alsaError("play audio", r)
		}
	}
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		switch r := int(C.drain_pcm(pcm)); r {
		case 0:
			return nil
		case -int(syscall.EAGAIN), -int(syscall.EINTR):
			if err := audioWait(ctx); err != nil {
				return err
			}
		default:
			return alsaError("finish playback", r)
		}
	}
}

func openPCM(ctx context.Context, capture bool) (*C.snd_pcm_t, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var pcm *C.snd_pcm_t
	var stream C.int
	if capture {
		stream = 1
	}
	r := int(C.open_pcm(&pcm, stream, invite.SampleRate))
	if r < 0 {
		if capture && (r == -int(syscall.EACCES) || r == -int(syscall.EPERM)) {
			return nil, ErrAudioPermission
		}
		return nil, alsaError("open audio device", r)
	}
	return pcm, nil
}

func alsaError(operation string, r int) error {
	return fmt.Errorf("%s: %w", operation, syscall.Errno(-r))
}

func stopPCM(pcm *C.snd_pcm_t) { C.close_pcm(pcm) }

type alsaInput struct {
	ctx context.Context
	pcm *C.snd_pcm_t
}

func (a alsaInput) Read(b []byte) (int, error) {
	if len(b) < 2 {
		return 0, nil
	}
	for {
		if err := a.ctx.Err(); err != nil {
			return 0, err
		}
		r := int(C.read_pcm(a.pcm, unsafe.Pointer(&b[0]), C.ulong(len(b)/2)))
		switch {
		case r > 0:
			return 2 * r, nil
		case r == 0 || r == -int(syscall.EAGAIN) || r == -int(syscall.EINTR):
			if err := audioWait(a.ctx); err != nil {
				return 0, err
			}
		default:
			return 0, alsaError("capture audio", r)
		}
	}
}
