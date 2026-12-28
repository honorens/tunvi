package windows

import (
	"context"
	"crypto/rand"

	"github.com/honorens/tunvi/internal/vpn"
)

// Driver is an unprivileged SCM client. A vpn.Session serializes its methods.
// It never starts or installs a service or changes the host's network.
type Driver struct {
	observed, submitted attemptID
	observedState       vpn.State
}

var _ vpn.Driver = (*Driver)(nil)

func (d *Driver) Query(ctx context.Context) (vpn.SystemSnapshot, error) {
	id, state, code, err := vpnRPC(ctx, opQuery, attemptID{}, vpn.Request{})
	if err != nil {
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
	var id attemptID
	if _, err := rand.Read(id[:]); err != nil || id == (attemptID{}) {
		return vpn.CodeConnectFailed
	}
	// Keep our token even when the response is lost. Cancellation after an
	// ambiguous submission must never target somebody else's attempt.
	d.submitted = id
	_, _, code, err := vpnRPC(ctx, opStart, id, req)
	if err != nil {
		return err
	}
	if code != vpn.CodeOK {
		return code
	}
	return nil
}

func (d *Driver) Cancel(ctx context.Context) error {
	id := d.submitted
	if id == (attemptID{}) && d.observedState == vpn.Connecting {
		id = d.observed
	}
	return d.stop(ctx, id)
}

func (d *Driver) Disconnect(ctx context.Context) error {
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
