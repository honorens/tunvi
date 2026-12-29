package windows

import (
	"context"
	"crypto/rand"
	"errors"
	"sync"
	"time"

	"github.com/honorens/tunvi/internal/vpn"
	win "golang.org/x/sys/windows"
)

// Driver is an unprivileged client of the service. A vpn.Session serializes
// its methods. When the service is missing or older than the app, Connect
// asks Windows to install the one inside the app.
type Driver struct {
	observed, submitted attemptID
	observedState       vpn.State
	setup               *setup
}

var _ vpn.Driver = (*Driver)(nil)

// Available reports whether this build contains the service.
func Available() bool {
	_, err := embeddedPayload()
	return err == nil
}

// setup is an installation with the start that follows it.
type setup struct {
	mu       sync.Mutex
	canceled bool
	started  bool // the start was submitted; the service knows the rest
	done     bool
	code     vpn.Code
}

func (d *Driver) Query(ctx context.Context) (vpn.SystemSnapshot, error) {
	if s := d.setup; s != nil {
		s.mu.Lock()
		done, code := s.done, s.code
		s.mu.Unlock()
		switch {
		case !done:
			return vpn.SystemSnapshot{State: vpn.AwaitingPermission}, nil
		case code != vpn.CodeOK:
			return vpn.SystemSnapshot{State: vpn.Failed, Code: code}, nil
		}
		d.setup = nil
	}
	id, state, code, err := vpnRPC(ctx, opQuery, attemptID{}, vpn.Request{})
	if err != nil {
		if errors.Is(err, vpn.CodePermissionDenied) || registeredService() != serviceReady {
			// No service, or one for another account: no tunnel of ours.
			d.observed, d.submitted, d.observedState = attemptID{}, attemptID{}, vpn.Idle
			return vpn.SystemSnapshot{State: vpn.Idle}, nil
		}
		return vpn.SystemSnapshot{}, err
	}
	if code == vpn.CodeCleanupFailed {
		return vpn.SystemSnapshot{}, code
	}
	if id != d.submitted {
		// A successful status transaction follows any previous submission
		// on the single-instance pipe. The old attempt is no longer ours
		// to cancel; allow a later, observed startup to be canceled.
		d.submitted = attemptID{}
	}
	d.observed, d.observedState = id, state
	return vpn.SystemSnapshot{State: state, Code: code, ProbeVerified: state == vpn.Connected}, nil
}

func (d *Driver) Connect(ctx context.Context, req vpn.Request) error {
	if !req.Profile.IsValid() {
		return vpn.CodeInvalidProfile
	}
	if req.Policy != vpn.Strict {
		return vpn.CodeUnsupported
	}
	if d.setup != nil {
		if _, err := d.Query(ctx); err != nil {
			return err
		}
		if s := d.setup; s != nil {
			s.mu.Lock()
			done := s.done
			s.mu.Unlock()
			if !done {
				return vpn.CodeBusy
			}
			d.setup = nil // a new attempt after a failed one
		}
	}
	var id attemptID
	if _, err := rand.Read(id[:]); err != nil || id == (attemptID{}) {
		return vpn.CodeConnectFailed
	}
	// Keep our token even when the response is lost. Cancellation after an
	// ambiguous submission must never target somebody else's attempt.
	d.submitted = id
	if installedService() == serviceReady {
		if _, _, _, err := vpnRPC(ctx, opQuery, attemptID{}, vpn.Request{}); !errors.Is(err, vpn.CodePermissionDenied) {
			return submit(ctx, id, req)
		}
	}
	d.setup = &setup{}
	go d.setup.run(id, req)
	return nil
}

func submit(ctx context.Context, id attemptID, req vpn.Request) error {
	_, _, code, err := vpnRPC(ctx, opStart, id, req)
	if err != nil {
		return err
	}
	if code != vpn.CodeOK {
		return code
	}
	return nil
}

func (s *setup) run(id attemptID, req vpn.Request) {
	code := vpn.CodeOK
	if !restarted() {
		code = install()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if code == vpn.CodeOK && !s.canceled {
		s.started = true
		ctx, cancel := context.WithTimeout(context.Background(), 2*pipeTimeout)
		defer cancel()
		if err := submit(ctx, id, req); err != nil {
			code = vpn.CodeConnectFailed
			_ = errors.As(err, &code)
		}
	}
	s.done, s.code = true, code
}

// restarted waits for a service that Windows starts again after a crash.
func restarted() bool {
	for deadline := time.Now().Add(restartTime); ; time.Sleep(200 * time.Millisecond) {
		switch installedService() {
		case serviceReady:
			_, _, _, err := vpnRPC(context.Background(), opQuery, attemptID{}, vpn.Request{})
			return !errors.Is(err, vpn.CodePermissionDenied)
		case serviceStopped:
			if time.Now().Before(deadline) {
				continue
			}
		}
		return false
	}
}

const restartTime = 5 * time.Second

// install returns after the person has answered and the service runs.
func install() vpn.Code {
	sid, err := CurrentUser()
	if err != nil {
		return vpn.CodeUnsupported
	}
	exit, err := runElevated(SetupArgument, sid)
	switch {
	case errors.Is(err, win.ERROR_CANCELLED):
		return vpn.CodePermissionDenied
	case err != nil || exit != 0:
		return vpn.CodeUnsupported
	}
	return vpn.CodeOK
}

func (d *Driver) Cancel(ctx context.Context) error {
	if s := d.setup; s != nil {
		// The question of Windows stays open, but nothing starts after it.
		s.mu.Lock()
		s.canceled = true
		started := s.started
		s.mu.Unlock()
		d.setup = nil
		if !started {
			d.submitted = attemptID{}
			return nil
		}
	}
	id := d.submitted
	if id == (attemptID{}) && d.observedState == vpn.Connecting {
		id = d.observed
	}
	return d.stop(ctx, id)
}

func (d *Driver) Disconnect(ctx context.Context) error {
	if d.setup != nil {
		return d.Cancel(ctx)
	}
	id := d.observed
	if id == (attemptID{}) {
		id = d.submitted
	}
	return d.stop(ctx, id)
}

func (d *Driver) stop(ctx context.Context, id attemptID) error {
	if id == (attemptID{}) {
		return ctx.Err()
	}
	_, _, code, err := vpnRPC(ctx, opStop, id, vpn.Request{})
	if err != nil {
		return err
	}
	if code != vpn.CodeOK {
		return code
	}
	if d.submitted == id {
		d.submitted = attemptID{}
	}
	return nil
}
