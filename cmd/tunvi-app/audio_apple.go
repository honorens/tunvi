//go:build (darwin || ios) && cgo

package main

/*
#cgo darwin,!ios CFLAGS: -fobjc-arc -fmodules
#cgo darwin,!ios LDFLAGS: -framework AppKit -framework AVFoundation -framework UniformTypeIdentifiers
#include "TunviAudio.h"

extern int tunviAudioSamples(uint64_t id, void *pcm, size_t length);
extern void tunviAudioDone(uint64_t id, int32_t code);
static inline void listenAppleAudio(uint64_t id, uint32_t rate) {
	TunviAudioListen(id, rate, tunviAudioSamples, tunviAudioDone);
}
static inline void playAppleAudio(uint64_t id, const void *wav, size_t length) {
	TunviAudioPlay(id, wav, length, tunviAudioDone);
}
*/
import "C"

import (
	"context"
	"errors"
	"io"
	"sync"
	"sync/atomic"
	"unsafe"

	"github.com/honorens/tunvi/internal/gui"
	"github.com/honorens/tunvi/internal/invite"
	"github.com/honorens/tunvi/internal/vpn/profile"
)

type appleAudioRequest struct {
	ctx      context.Context
	samples  chan []byte
	done     chan error
	buffer   []byte // reader-owned
	terminal error  // reader-owned
}

var (
	appleAudioID   atomic.Uint64
	appleAudioGate = make(chan struct{}, 1)
	appleAudioOps  sync.Map
	errAppleAudio  = errors.New("audio unavailable")
)

func configureAudio(opts *gui.Options) {
	opts.ListenAudio = listenAppleAudio
	opts.PlayAudio = playAppleAudio
	opts.SaveAudio = saveAppleAudio
}

func acquireAppleOperation(ctx context.Context, gate chan struct{}) error {
	select {
	case gate <- struct{}{}:
		if err := ctx.Err(); err != nil {
			<-gate
			return err
		}
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func listenAppleAudio(ctx context.Context) (profile.Profile, error) {
	if err := acquireAppleOperation(ctx, appleAudioGate); err != nil {
		return profile.Profile{}, err
	}
	defer func() { <-appleAudioGate }()
	id := appleAudioID.Add(1)
	request := &appleAudioRequest{ctx: ctx, samples: make(chan []byte, 32), done: make(chan error, 1)}
	appleAudioOps.Store(id, request)
	defer appleAudioOps.Delete(id)
	C.listenAppleAudio(C.uint64_t(id), C.uint32_t(invite.SampleRate))
	defer C.TunviAudioStop(C.uint64_t(id))
	p, err := invite.Listen(ctx, request)
	if ctxErr := ctx.Err(); ctxErr != nil {
		return profile.Profile{}, ctxErr
	}
	if request.terminal != nil {
		return profile.Profile{}, request.terminal
	}
	return p, err
}

func (r *appleAudioRequest) Read(dst []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	// Prefer a terminal event to processing queued samples after a failure.
	select {
	case r.terminal = <-r.done:
		return 0, terminalAudioError(r.terminal)
	default:
	}
	if len(r.buffer) == 0 {
		select {
		case <-r.ctx.Done():
			return 0, r.ctx.Err()
		case r.buffer = <-r.samples:
		case r.terminal = <-r.done:
			return 0, terminalAudioError(r.terminal)
		}
	}
	n := copy(dst, r.buffer)
	r.buffer = r.buffer[n:]
	return n, nil
}

func terminalAudioError(err error) error {
	if err == nil {
		return io.EOF
	}
	return err
}

func runAppleAudio(ctx context.Context, wav []byte, gate chan struct{}, start func(uint64, unsafe.Pointer, int), stop func(uint64)) error {
	if err := acquireAppleOperation(ctx, gate); err != nil {
		return err
	}
	defer func() { <-gate }()
	if len(wav) == 0 {
		return errAppleAudio
	}
	id := appleAudioID.Add(1)
	request := &appleAudioRequest{ctx: ctx, done: make(chan error, 1)}
	appleAudioOps.Store(id, request)
	defer appleAudioOps.Delete(id)
	start(id, unsafe.Pointer(&wav[0]), len(wav))
	defer stop(id)
	select {
	case <-ctx.Done():
		return ctx.Err()
	case err := <-request.done:
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		return err
	}
}

func playAppleAudio(ctx context.Context, wav []byte) error {
	return runAppleAudio(ctx, wav, appleAudioGate, func(id uint64, data unsafe.Pointer, length int) {
		C.playAppleAudio(C.uint64_t(id), data, C.size_t(length))
	}, func(id uint64) { C.TunviAudioStop(C.uint64_t(id)) })
}

//export tunviAudioSamples
func tunviAudioSamples(id C.uint64_t, pcm unsafe.Pointer, length C.size_t) C.int {
	entry, ok := appleAudioOps.Load(uint64(id))
	if !ok || pcm == nil || length == 0 || length > 384000 {
		return 0
	}
	request := entry.(*appleAudioRequest)
	if request.ctx.Err() != nil || len(request.samples) == cap(request.samples) {
		return 0
	}
	select {
	case request.samples <- C.GoBytes(pcm, C.int(length)):
		return 1
	default:
		return 0
	}
}

//export tunviAudioDone
func tunviAudioDone(id C.uint64_t, code C.int32_t) {
	entry, ok := appleAudioOps.LoadAndDelete(uint64(id))
	if !ok {
		return
	}
	var err error
	switch code {
	case C.TunviAudioOK:
	case C.TunviAudioPermission:
		err = gui.ErrAudioPermission
	case C.TunviAudioCanceled:
		err = context.Canceled
	default:
		err = errAppleAudio
	}
	entry.(*appleAudioRequest).done <- err
}
