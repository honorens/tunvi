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

type appleProfileVault struct{}

func configureVPN(opts *gui.Options) {
	if appleVPNAvailable() {
		opts.VPN = vpn.NewSession(appleDriver{}, vpn.Options{})
	}
	opts.Vault = appleProfileVault{}
	opts.ScanFile = scanAppleFile
	opts.ScanCamera = scanAppleCamera
}

type appleProfileReply struct {
	value profile.Profile
	err   error
}

var appleProfiles struct {
	id      atomic.Uint64
	waiting sync.Map
}

func (appleProfileVault) Load(ctx context.Context) (profile.Profile, error) {
	return iosProfileRequest(ctx, C.TunviProfileLoad, profile.Profile{})
}

func (appleProfileVault) Save(ctx context.Context, p profile.Profile) error {
	if !p.IsValid() {
		return vpn.CodeInvalidProfile
	}
	_, err := iosProfileRequest(ctx, C.TunviProfileSave, p)
	return err
}

func (appleProfileVault) Delete(ctx context.Context) error {
	_, err := iosProfileRequest(ctx, C.TunviProfileDelete, profile.Profile{})
	return err
}

func scanAppleFile(ctx context.Context) (profile.Profile, error) {
	return iosProfileRequest(ctx, C.TunviProfileImportImage, profile.Profile{})
}

func scanAppleCamera(ctx context.Context) (profile.Profile, error) {
	return iosProfileRequest(ctx, C.TunviProfileScanCamera, profile.Profile{})
}

func iosProfileRequest(ctx context.Context, op C.int32_t, p profile.Profile) (profile.Profile, error) {
	limit := 10 * time.Second
	if op == C.TunviProfileImportImage || op == C.TunviProfileScanCamera {
		limit = 2 * time.Minute
	}
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return profile.Profile{}, err
	}
	id := appleProfiles.id.Add(1)
	ch := make(chan appleProfileReply, 1)
	appleProfiles.waiting.Store(id, ch)
	defer appleProfiles.waiting.Delete(id)
	var link *C.char
	if p.IsValid() {
		link = C.CString(p.Link())
	}
	C.tunviIOSProfileRequest(C.uint64_t(id), op, link)
	if link != nil {
		C.free(unsafe.Pointer(link))
	}
	select {
	case reply := <-ch:
		return reply.value, reply.err
	case <-ctx.Done():
		C.TunviProfileCancel(C.uint64_t(id))
		return profile.Profile{}, ctx.Err()
	}
}

//export tunviProfileReply
func tunviProfileReply(id C.uint64_t, code C.int32_t, link *C.char) {
	target, ok := appleProfiles.waiting.LoadAndDelete(uint64(id))
	if !ok {
		return
	}
	var reply appleProfileReply
	switch code {
	case C.TunviProfileOK:
		if link != nil {
			reply.value, reply.err = profile.Parse(C.GoString(link))
		}
	case C.TunviProfileCanceled:
		reply.err = context.Canceled
	case C.TunviProfileInvalid:
		reply.err = vpn.CodeInvalidProfile
	case C.TunviProfilePermissionDenied:
		reply.err = vpn.CodePermissionDenied
	case C.TunviProfileBusy:
		reply.err = vpn.CodeBusy
	case C.TunviProfileUnavailable:
		reply.err = vpn.CodeUnsupported
	default:
		reply.err = vpn.CodeStatusUnavailable
	}
	target.(chan appleProfileReply) <- reply
}
