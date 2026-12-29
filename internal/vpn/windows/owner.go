package windows

import (
	"context"
	"sync"
	"time"

	"github.com/honorens/tunvi/internal/vpn"
)

type attemptID [16]byte

// The platform runner owns all resources until it returns. It must not return
// a terminal code until rollback is confirmed, except for CodeCleanupFailed.
type reportState func(vpn.State, func() bool)
type tunnelRunner func(context.Context, attemptID, vpn.Request, reportState) vpn.Code

type tunnelOwner struct {
	mu      sync.Mutex
	attempt *ownedAttempt
	state   vpn.State
	code    vpn.Code
	closed  bool
	run     tunnelRunner
	// broken receives a value when a cleanup could not be confirmed. A new
	// process starts without anything that this one still holds.
	broken chan struct{}
}

type ownedAttempt struct {
	id     attemptID
	cancel context.CancelFunc
	done   chan struct{}
	fresh  func() bool // Nonblocking validity witness for Connected.
}

func (o *tunnelOwner) status() (attemptID, vpn.State, vpn.Code) {
	o.mu.Lock()
	defer o.mu.Unlock()
	var id attemptID
	state := o.state
	if a := o.attempt; a != nil {
		id = a.id
		if state == vpn.Connected && (a.fresh == nil || !a.fresh()) {
			state = vpn.Reconnecting
		}
	}
	return id, state, o.code
}

func (o *tunnelOwner) start(id attemptID, req vpn.Request) vpn.Code {
	o.mu.Lock()
	defer o.mu.Unlock()
	switch {
	case o.closed:
		return vpn.CodeClosed
	case o.code == vpn.CodeCleanupFailed:
		return vpn.CodeCleanupFailed
	case o.attempt != nil:
		return vpn.CodeBusy
	case o.run == nil:
		return vpn.CodeUnsupported
	case id == (attemptID{}) || !req.Profile.IsValid():
		return vpn.CodeInvalidProfile
	case req.Policy != vpn.Strict:
		return vpn.CodeUnsupported
	}
	ctx, cancel := context.WithCancel(context.Background())
	a := &ownedAttempt{id: id, cancel: cancel, done: make(chan struct{})}
	o.attempt, o.state, o.code = a, vpn.Connecting, vpn.CodeOK
	go func() {
		defer close(a.done)
		defer cancel()
		code := o.run(ctx, id, req, func(state vpn.State, fresh func() bool) {
			o.mu.Lock()
			defer o.mu.Unlock()
			if o.attempt == a && o.state != vpn.Disconnecting {
				o.state, a.fresh = state, fresh
			}
		})
		o.mu.Lock()
		defer o.mu.Unlock()
		if code != vpn.CodeCleanupFailed && ctx.Err() != nil {
			code = vpn.CodeOK
		}
		o.attempt, o.code = nil, code
		switch code {
		case vpn.CodeOK:
			o.state = vpn.Idle
		case vpn.CodeCleanupFailed:
			o.state = vpn.Disconnecting // Unconfirmed cleanup is not terminal.
			select {
			case o.broken <- struct{}{}:
			default:
			}
		default:
			o.state = vpn.Failed
		}
	}()
	return vpn.CodeOK
}

func (o *tunnelOwner) stop(id attemptID) vpn.Code {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.code == vpn.CodeCleanupFailed {
		return o.code
	}
	if a := o.attempt; a != nil && a.id == id {
		o.state = vpn.Disconnecting
		a.cancel()
	}
	return vpn.CodeOK
}

func (o *tunnelOwner) shutdown(tick func()) vpn.Code {
	o.mu.Lock()
	o.closed = true
	a := o.attempt
	if a != nil {
		o.state = vpn.Disconnecting
		a.cancel()
	}
	o.mu.Unlock()
	if a != nil {
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-a.done:
				_, _, code := o.status()
				return code
			case <-ticker.C:
				tick()
			}
		}
	}
	_, _, code := o.status()
	return code
}
