//go:build (darwin || ios) && cgo

package main

/*
#cgo darwin,!ios CFLAGS: -fobjc-arc -fmodules
#cgo darwin,!ios LDFLAGS: -framework AppKit -framework AVFoundation -framework CoreMedia -framework CoreVideo
#include "TunviCamera.h"

extern void tunviCameraFrame(uint64_t id, void *luma, size_t width, size_t height, size_t stride);
extern void tunviCameraFailed(uint64_t id, int32_t code);
static inline void tunviCameraStart(uint64_t id, bool request) {
	TunviCameraStart(id, request, tunviCameraFrame, tunviCameraFailed);
}
*/
import "C"

import (
	"context"
	"image"
	"sync"
	"sync/atomic"
	"unsafe"

	"github.com/honorens/tunvi/internal/camera"
)

type appleCameraStream struct {
	ctx    context.Context
	frames chan *image.Gray
	failed chan error
}

var (
	appleCameraGate = make(chan struct{}, 1)
	appleCameraID   atomic.Uint64
	appleCameras    sync.Map
)

func liveCamera(ctx context.Context, request bool, emit func(*image.Gray)) error {
	select {
	case appleCameraGate <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	defer func() { <-appleCameraGate }()
	if err := ctx.Err(); err != nil {
		return err
	}

	id := appleCameraID.Add(1)
	stream := &appleCameraStream{
		ctx:    ctx,
		frames: make(chan *image.Gray, 1),
		failed: make(chan error, 1),
	}
	appleCameras.Store(id, stream)
	defer appleCameras.Delete(id)
	C.tunviCameraStart(C.uint64_t(id), C.bool(request))
	// Submit stop before a replacement can submit its start.
	defer C.TunviCameraStop(C.uint64_t(id))
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case err := <-stream.failed:
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return err
		case frame := <-stream.frames:
			if ctx.Err() == nil {
				emit(frame)
			}
		}
	}
}

//export tunviCameraFrame
func tunviCameraFrame(id C.uint64_t, data unsafe.Pointer, width, height, stride C.size_t) {
	target, ok := appleCameras.Load(uint64(id))
	if !ok || data == nil || width == 0 || width > 1280 ||
		height == 0 || height > 1280 || stride < width || stride > 8192 {
		return
	}
	stream := target.(*appleCameraStream)
	// One native producer per stream. Skip copying if the receiver fell behind.
	if stream.ctx.Err() != nil || len(stream.frames) != 0 {
		return
	}
	w, h, pitch := int(width), int(height), int(stride)
	src := unsafe.Slice((*byte)(data), (h-1)*pitch+w)
	frame := image.NewGray(image.Rect(0, 0, w, h))
	for y := range h {
		copy(frame.Pix[y*w:(y+1)*w], src[y*pitch:y*pitch+w])
	}
	select {
	case stream.frames <- frame:
	default:
	}
}

//export tunviCameraFailed
func tunviCameraFailed(id C.uint64_t, code C.int32_t) {
	if target, ok := appleCameras.Load(uint64(id)); ok {
		err := camera.ErrUnavailable
		if code == C.TunviCameraPermission {
			err = camera.ErrPermission
		}
		select {
		case target.(*appleCameraStream).failed <- err:
		default:
		}
	}
}
