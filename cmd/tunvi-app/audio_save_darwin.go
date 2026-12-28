//go:build darwin && !ios && cgo

package main

/*
#include "TunviAudio.h"

extern void tunviAudioDone(uint64_t id, int32_t code);
static inline void saveAppleAudio(uint64_t id, const void *wav, size_t length) {
	TunviAudioSave(id, wav, length, tunviAudioDone);
}
*/
import "C"

import (
	"context"
	"unsafe"
)

var appleSaveGate = make(chan struct{}, 1)

func saveAppleAudio(ctx context.Context, wav []byte) error {
	return runAppleAudio(ctx, wav, appleSaveGate, func(id uint64, data unsafe.Pointer, length int) {
		C.saveAppleAudio(C.uint64_t(id), data, C.size_t(length))
	}, func(id uint64) { C.TunviAudioCancelSave(C.uint64_t(id)) })
}
