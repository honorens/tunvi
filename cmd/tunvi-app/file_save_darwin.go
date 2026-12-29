//go:build darwin && !ios && cgo

package main

/*
#include <stdlib.h>
#include "TunviAudio.h"

extern void tunviAudioDone(uint64_t id, int32_t code);
static inline void saveAppleFile(uint64_t id, const char *name, const void *data, size_t length) {
	TunviFileSave(id, name, data, length, tunviAudioDone);
}
*/
import "C"

import (
	"context"
	"unsafe"

	"github.com/honorens/tunvi/internal/invite"
)

var appleSaveGate = make(chan struct{}, 1)

func saveAppleFile(ctx context.Context, file invite.File) error {
	return runAppleAudio(ctx, file.Data, appleSaveGate, func(id uint64, data unsafe.Pointer, length int) {
		name := C.CString(file.Name)
		defer C.free(unsafe.Pointer(name))
		C.saveAppleFile(C.uint64_t(id), name, data, C.size_t(length))
	}, func(id uint64) { C.TunviFileCancelSave(C.uint64_t(id)) })
}
