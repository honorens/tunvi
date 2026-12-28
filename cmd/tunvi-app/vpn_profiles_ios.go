package main

/*
#cgo CFLAGS: -I${SRCDIR}/../../apple
#include <stdlib.h>
#include "TunviProfile.h"

extern void tunviProfileReply(uint64_t id, int32_t code, char *link);
static inline void tunviProfileCallback(uint64_t id, int32_t code, const char *link) {
	tunviProfileReply(id, code, (char *)link);
}
static inline void tunviIOSProfileRequest(uint64_t id, int32_t op, const char *link) {
	TunviProfileRequest(id, op, link, tunviProfileCallback);
}
*/
import "C"

import (
	"context"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"github.com/honorens/tunvi/internal/gui"
	"github.com/honorens/tunvi/internal/vpn"
	"github.com/honorens/tunvi/internal/vpn/profile"
)

type appleServerVault struct{}

func configureVPN(opts *gui.Options) {
	if appleVPNAvailable() {
		opts.VPN = vpn.NewSession(appleDriver{}, vpn.Options{})
	}
	opts.Vault = appleServerVault{}
	opts.ScanFile = scanAppleFile
	opts.Camera = liveCamera
	opts.ReadClipboard = readAppleClipboard
}

type appleProfileReply struct {
	text string
	err  error
}

var appleProfiles struct {
	id      atomic.Uint64
	waiting sync.Map
}

func (appleServerVault) Load(ctx context.Context) (string, error) {
	return iosProfileRequest(ctx, C.TunviServersLoad, "")
}

func (appleServerVault) Save(ctx context.Context, text string) error {
	_, err := iosProfileRequest(ctx, C.TunviServersSave, text)
	return err
}

func scanAppleFile(ctx context.Context) (profile.Profile, error) {
	link, err := iosProfileRequest(ctx, C.TunviProfileImportImage, "")
	if err != nil {
		return profile.Profile{}, err
	}
	return profile.Parse(link)
}

// readAppleClipboard replaces the reader of Gio, which crashes on iOS when the
// clipboard has no text or the person does not allow the paste.
func readAppleClipboard(ctx context.Context) (string, error) {
	return iosProfileRequest(ctx, C.TunviClipboardRead, "")
}

func iosProfileRequest(ctx context.Context, op C.int32_t, text string) (string, error) {
	limit := 10 * time.Second
	if op == C.TunviProfileImportImage || op == C.TunviClipboardRead { // waits for a person
		limit = 2 * time.Minute
	}
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	id := appleProfiles.id.Add(1)
	ch := make(chan appleProfileReply, 1)
	appleProfiles.waiting.Store(id, ch)
	defer appleProfiles.waiting.Delete(id)
	secret := C.CString(text)
	C.tunviIOSProfileRequest(C.uint64_t(id), op, secret)
	C.free(unsafe.Pointer(secret))
	select {
	case reply := <-ch:
		return reply.text, reply.err
	case <-ctx.Done():
		C.TunviProfileCancel(C.uint64_t(id))
		return "", ctx.Err()
	}
}

//export tunviProfileReply
func tunviProfileReply(id C.uint64_t, code C.int32_t, text *C.char) {
	target, ok := appleProfiles.waiting.LoadAndDelete(uint64(id))
	if !ok {
		return
	}
	var reply appleProfileReply
	switch code {
	case C.TunviProfileOK:
		if text != nil {
			reply.text = C.GoString(text)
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
