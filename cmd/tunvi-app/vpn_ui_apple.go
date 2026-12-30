//go:build (darwin || ios) && cgo

package main

/*
#include <stdlib.h>
#include "TunviVPN.h"

extern void tunviVPNReply(uint64_t id, int32_t state, int32_t code, int32_t verified);
static inline void tunviAppleVPNRequest(uint64_t id, int32_t op, const char *link, int32_t policy, int32_t enabled) {
	TunviVPNRequest(id, op, link, policy, enabled, tunviVPNReply);
}
*/
import "C"

import (
	"context"
	"sync"
	"sync/atomic"
	"unsafe"

	"github.com/honorens/tunvi/internal/vpn"
)

type appleDriver struct{}

type appleReply struct {
	state    int32
	code     vpn.Code
	verified bool
}

var appleRPC struct {
	id      atomic.Uint64
	waiting sync.Map
}

func appleVPNAvailable() bool { return C.TunviVPNAvailable() == 1 }

func (appleDriver) Query(ctx context.Context) (vpn.SystemSnapshot, error) {
	reply, err := appleVPNRequest(ctx, C.TunviVPNQuery, vpn.Request{})
	if err != nil {
		return vpn.SystemSnapshot{}, err
	}
	if reply.state == -1 && reply.code != vpn.CodeOK {
		return vpn.SystemSnapshot{}, reply.code
	}
	if reply.state < 0 || reply.state > int32(vpn.Failed) {
		return vpn.SystemSnapshot{}, vpn.CodeStatusUnavailable
	}
	return vpn.SystemSnapshot{State: vpn.State(reply.state), Code: reply.code, ProbeVerified: reply.verified}, nil
}

func (appleDriver) Connect(ctx context.Context, req vpn.Request) error {
	return appleVPNCommand(ctx, C.TunviVPNConnect, req)
}

func (appleDriver) Disconnect(ctx context.Context) error {
	return appleVPNCommand(ctx, C.TunviVPNDisconnect, vpn.Request{})
}

func (appleDriver) Cancel(ctx context.Context) error {
	return appleVPNCommand(ctx, C.TunviVPNCancel, vpn.Request{})
}

func appleVPNCommand(ctx context.Context, op C.int32_t, req vpn.Request) error {
	reply, err := appleVPNRequest(ctx, op, req)
	if err != nil {
		return err
	}
	if reply.state != -1 {
		return vpn.CodeStatusUnavailable
	}
	if reply.code != vpn.CodeOK {
		return reply.code
	}
	return nil
}

func appleVPNRequest(ctx context.Context, op C.int32_t, req vpn.Request) (appleReply, error) {
	if ctx.Err() != nil {
		return appleReply{}, vpn.CodeTimeout
	}
	id := appleRPC.id.Add(1)
	ch := make(chan appleReply, 1)
	appleRPC.waiting.Store(id, ch)
	defer appleRPC.waiting.Delete(id)
	var secret *C.char
	if req.Profile.IsValid() {
		secret = C.CString(req.Profile.Link())
	}
	enabled := C.int32_t(0)
	if req.KillSwitch {
		enabled = 1
	}
	C.tunviAppleVPNRequest(C.uint64_t(id), op, secret, C.int32_t(req.Policy), enabled)
	if secret != nil {
		C.free(unsafe.Pointer(secret))
	}
	select {
	case <-ctx.Done():
		return appleReply{}, vpn.CodeTimeout
	case reply := <-ch:
		if reply.code > vpn.CodeTimeout {
			return appleReply{}, vpn.CodeStatusUnavailable
		}
		return reply, nil
	}
}

//export tunviVPNReply
func tunviVPNReply(id C.uint64_t, state, code, verified C.int32_t) {
	if code < 0 || code > C.int32_t(vpn.CodeTimeout) {
		code = C.int32_t(vpn.CodeStatusUnavailable)
	}
	if target, ok := appleRPC.waiting.LoadAndDelete(uint64(id)); ok {
		target.(chan appleReply) <- appleReply{int32(state), vpn.Code(code), verified == 1}
	}
}
