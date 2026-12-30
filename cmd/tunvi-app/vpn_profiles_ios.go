package main

/*
#cgo CFLAGS: -I${SRCDIR}/../../apple
#include <stdlib.h>
#include "TunviKeyboard.h"
#include "TunviProfile.h"
#include "TunviVPN.h"

extern void tunviProfileReply(uint64_t id, int32_t code, void *bytes, size_t length);
static inline void tunviProfileCallback(uint64_t id, int32_t code, const void *bytes, size_t length) {
	tunviProfileReply(id, code, (void *)bytes, length);
}
static inline void tunviIOSProfileRequest(uint64_t id, int32_t op, const char *name, const void *bytes, size_t length) {
	TunviProfileRequest(id, op, name, bytes, length, tunviProfileCallback);
}
*/
import "C"

import (
	"bytes"
	"context"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"github.com/honorens/tunvi/internal/gui"
	"github.com/honorens/tunvi/internal/invite"
	"github.com/honorens/tunvi/internal/nearby"
	"github.com/honorens/tunvi/internal/vpn"
	"github.com/honorens/tunvi/internal/vpn/profile"
)

type appleServerVault struct{}

func configureVPN(opts *gui.Options) {
	if appleVPNAvailable() {
		opts.VPN = vpn.NewSession(appleDriver{}, vpn.Options{})
		opts.SetProtection = setOnDemand
		opts.AutostartAtConnect = true
	}
	opts.Vault = appleServerVault{}
	opts.ScanFile = scanAppleFile
	opts.Camera = liveCamera
	opts.ReadClipboard = readAppleClipboard
	opts.DigitKeyboard = func(on bool) { C.TunviKeyboardDigits(C.bool(on)) }
	configureAudio(opts)
	configureNearby(opts, nearby.Interfaces)
}

// setOnDemand makes the next connection one that iOS keeps up by itself, also
// after a restart of the device. iOS never starts the app for that.
func setOnDemand(ctx context.Context, p vpn.Protection) error {
	return appleVPNCommand(ctx, C.TunviVPNAutostart, vpn.Request{KillSwitch: p.Autostart})
}

type appleProfileReply struct {
	data []byte
	err  error
}

var appleProfiles struct {
	id      atomic.Uint64
	waiting sync.Map
}

func (appleServerVault) Load(ctx context.Context) (string, error) {
	data, err := iosProfileRequest(ctx, C.TunviServersLoad, nil)
	return string(data), err
}

func (appleServerVault) Save(ctx context.Context, text string) error {
	_, err := iosProfileRequest(ctx, C.TunviServersSave, []byte(text))
	return err
}

var appleImportGate = make(chan struct{}, 1)

func scanAppleFile(ctx context.Context) (profile.Profile, error) {
	if err := acquireAppleOperation(ctx, appleImportGate); err != nil {
		return profile.Profile{}, err
	}
	defer func() { <-appleImportGate }()
	data, err := iosProfileRequest(ctx, C.TunviProfileImport, nil)
	if err != nil {
		return profile.Profile{}, err
	}
	p, err := invite.Read(bytes.NewReader(data))
	if ctxErr := ctx.Err(); ctxErr != nil {
		return profile.Profile{}, ctxErr
	}
	return p, err
}

func saveAppleFile(ctx context.Context, file invite.File) error {
	name := C.CString(file.Name)
	defer C.free(unsafe.Pointer(name))
	_, err := iosNamedRequest(ctx, C.TunviProfileExport, name, file.Data)
	return err
}

// readAppleClipboard replaces the reader of Gio, which crashes on iOS when the
// clipboard has no text or the person does not allow the paste.
func readAppleClipboard(ctx context.Context) (string, error) {
	data, err := iosProfileRequest(ctx, C.TunviClipboardRead, nil)
	return string(data), err
}

func iosProfileRequest(ctx context.Context, op C.int32_t, data []byte) ([]byte, error) {
	return iosNamedRequest(ctx, op, nil, data)
}

func iosNamedRequest(ctx context.Context, op C.int32_t, name *C.char, data []byte) ([]byte, error) {
	limit := 10 * time.Second
	if op == C.TunviProfileImport || op == C.TunviClipboardRead || op == C.TunviProfileExport {
		limit = 2 * time.Minute
	}
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	id := appleProfiles.id.Add(1)
	ch := make(chan appleProfileReply, 1)
	appleProfiles.waiting.Store(id, ch)
	defer appleProfiles.waiting.Delete(id)
	C.tunviIOSProfileRequest(C.uint64_t(id), op, name, unsafe.Pointer(unsafe.SliceData(data)), C.size_t(len(data)))
	select {
	case reply := <-ch:
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return reply.data, reply.err
	case <-ctx.Done():
		C.TunviProfileCancel(C.uint64_t(id))
		return nil, ctx.Err()
	}
}

//export tunviProfileReply
func tunviProfileReply(id C.uint64_t, code C.int32_t, data unsafe.Pointer, length C.size_t) {
	target, ok := appleProfiles.waiting.LoadAndDelete(uint64(id))
	if !ok {
		return
	}
	var reply appleProfileReply
	switch code {
	case C.TunviProfileOK:
		if length > 16<<20 || (length > 0 && data == nil) {
			reply.err = vpn.CodeInvalidProfile
		} else if length > 0 {
			reply.data = C.GoBytes(data, C.int(length))
		}
	case C.TunviProfileCanceled:
		reply.err = context.Canceled
	case C.TunviProfileInvalid:
		reply.err = vpn.CodeInvalidProfile
	case C.TunviProfileBusy:
		reply.err = vpn.CodeBusy
	case C.TunviProfileUnavailable:
		reply.err = vpn.CodeUnsupported
	default:
		reply.err = vpn.CodeStatusUnavailable
	}
	target.(chan appleProfileReply) <- reply
}
