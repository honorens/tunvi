// Package vpn coordinates an OS-owned VPN session without depending on a UI or
// a particular tunnel implementation.
package vpn

import (
	"context"
	"sync"
	"time"

	"github.com/honorens/tunvi/internal/vpn/profile"
)

// Policy selects the routing policy specified in docs/adr/0001-embedded-vpn.md.
// A driver that cannot enforce the selected policy must reject it, not silently
// substitute another one.
type Policy uint8

const (
	Strict       Policy = iota // Route through the tunnel; do not bypass Russian destinations.
	RussiaBypass               // Explicit opt-in to bypass only Russian destinations.
)

// Request contains credentials. Pass it only to the driver; do not log it.
type Request struct {
	Profile profile.Profile
	Policy  Policy
	// KillSwitch keeps an established tunnel in place when its server or the
	// network is lost: the driver reports Reconnecting, lets nothing past the
	// tunnel, and tries again until Disconnect. Without it such a loss ends in
	// Failed after a while, and the system routes normally.
	KillSwitch bool
}

// Protection is what a platform has to remember while the app is not running.
type Protection struct {
	KillSwitch bool // for tunnels that the system starts without the app
	Autostart  bool // connect to the selected server when the device starts
}

type State uint8

const (
	Idle State = iota
	AwaitingPermission
	Connecting
	Connected // The tunnel data plane has been independently verified.
	Reconnecting
	Disconnecting
	Failed
)

// Code is a safe diagnostic for display, telemetry, or localization. CodeOK
// means no diagnostic; when returning an error, drivers should return nil
// instead of CodeOK. No driver error text or profile data appears in a
// Snapshot or command result.
type Code uint8

const (
	CodeOK Code = iota
	CodeInvalidProfile
	CodeInvalidPolicy
	CodeBusy
	CodeClosed
	CodeNotActive
	CodeStatusUnavailable
	CodeUnsupported
	CodePermissionDenied
	CodeConnectFailed
	CodeProbeFailed
	CodeDisconnectFailed
	CodeCleanupFailed
	CodeTimeout
)

func (c Code) Error() string {
	switch c {
	case CodeOK:
		return "no error"
	case CodeInvalidProfile:
		return "invalid VPN profile"
	case CodeInvalidPolicy:
		return "invalid VPN routing policy"
	case CodeBusy:
		return "VPN operation already in progress or active"
	case CodeClosed:
		return "VPN session controller closed"
	case CodeNotActive:
		return "no matching VPN operation"
	case CodeStatusUnavailable:
		return "VPN status unavailable"
	case CodeUnsupported:
		return "VPN operation or policy unsupported"
	case CodePermissionDenied:
		return "VPN permission denied"
	case CodeConnectFailed:
		return "VPN connection failed"
	case CodeProbeFailed:
		return "VPN data-plane verification failed"
	case CodeDisconnectFailed:
		return "VPN disconnection failed"
	case CodeCleanupFailed:
		return "VPN startup cleanup could not be confirmed"
	case CodeTimeout:
		return "VPN operation timed out"
	default:
		return "VPN operation failed"
	}
}

// Snapshot is safe to present to a UI. Failed can mean unknown status or
// unconfirmed teardown, not necessarily that the tunnel is down.
type Snapshot struct {
	State State
	Code  Code
}

// SystemSnapshot describes the driver's own system session, not other VPNs.
// Idle and Failed must mean that no tunnel, pending start/permission result,
// or partially installed resources remain. A Failed snapshot carries a Code.
type SystemSnapshot struct {
	State State
	Code  Code
	// ProbeVerified must only be true when State is Connected and a fresh,
	// independent data-plane probe succeeded through this tunnel with the
	// requested routing policy in force. The probe must use the tunnel data
	// path to reach a controlled endpoint. An OS "connected" notification,
	// a process starting, or a direct (non-tunnel) probe does not qualify.
	// Invalidate the result on session replacement, relevant network or
	// route changes, or lost/stale health.
	ProbeVerified bool
}

// Driver controls a platform-owned VPN that can outlive this controller.
//
// Query MUST read the current authoritative state (including after app
// restart), not replay an old notification. Connect MUST submit at most one
// start, reject a conflicting start without replacing an active system session,
// and return after submission is observable by Query. It MUST NOT wait for
// permission or verification; report those via AwaitingPermission, Connecting,
// Reconnecting, or a terminal snapshot. Never bring up a tunnel with weaker
// routing than requested. The platform owner MUST independently bound and
// roll back unsuccessful startup even if the controller detaches. Recovery of
// an established session is also owned by the driver; report Reconnecting
// until it is verified again or a terminal failure has been cleaned up.
//
// Cancel withdraws pending permission/startup and rolls back a partially
// started tunnel, including one that just completed the canceled start.
// It MUST target that attempt, not a different or preexisting session.
// Adapters must ensure a stale query or late OS callback cannot cause Cancel
// to affect a replacement attempt.
// Disconnect stops the owned tunnel, including a pending startup. Both are
// idempotent; a nil return means teardown was accepted, not that it finished.
// The driver MUST fence late callbacks so a canceled/stopped attempt cannot
// resurrect. That ownership/fencing applies across reattachments as well.
// If the driver cannot determine status or confirm cleanup, it must report
// an error or a nonterminal state, never Idle or Failed.
//
// Methods are serialized by one Session. All MUST return promptly on context
// cancellation; finishing or canceling an RPC is not itself an OS teardown.
// Return a documented Code directly for a safe diagnosis; other errors are
// treated generically and never exposed. A Connect conflict with an existing
// owned session MUST return CodeBusy.
type Driver interface {
	Query(context.Context) (SystemSnapshot, error)
	Connect(context.Context, Request) error
	Disconnect(context.Context) error
	Cancel(context.Context) error
}

// Options bounds status polling and operations. Nonpositive values use the
// defaults. StartupTimeout includes permission and probe; OperationTimeout
// bounds a query and separately bounds a complete stop or rollback.
type Options struct {
	PollInterval     time.Duration // Default: 500ms.
	StartupTimeout   time.Duration // Default: 60s.
	OperationTimeout time.Duration // Default: 15s.
}

// Session is a concurrency-safe controller. Share one controller per owned
// system session in the app. Dispose of UI observers separately from Session.
type Session struct {
	driver  Driver
	options Options
	ctx     context.Context
	detach  context.CancelFunc
	wake    chan struct{}
	done    chan struct{}

	mu          sync.Mutex
	closed      bool
	snapshot    Snapshot
	observed    SystemSnapshot
	known       bool
	intent      *intent
	revision    uint64 // Invalidates in-flight observations even if intent goes nil → set → nil.
	interrupt   context.CancelFunc
	failure     Code // Keep a local failure visible while idle.
	unconfirmed bool // A failed stop must not be mistaken for a completed stop.
	observers   map[chan Snapshot]func() bool
}

type operation uint8

const (
	query operation = iota
	start
	stop
	cancelStart
)

type intent struct {
	op       operation
	request  Request
	deadline time.Time
	pending  bool
	rollback Code // On confirmed cleanup, publish the original startup failure.
	stopCode Code // Remember a stop RPC failure while checking for completion.
}

// NewSession starts observation and initially reports status unavailable
// until an authoritative query has completed. Driver must not be nil.
func NewSession(driver Driver, options Options) *Session {
	if options.PollInterval <= 0 {
		options.PollInterval = 500 * time.Millisecond
	}
	if options.StartupTimeout <= 0 {
		options.StartupTimeout = time.Minute
	}
	if options.OperationTimeout <= 0 {
		options.OperationTimeout = 15 * time.Second
	}
	ctx, cancel := context.WithCancel(context.Background())
	s := &Session{
		driver: driver, options: options, ctx: ctx, detach: cancel,
		wake: make(chan struct{}, 1), done: make(chan struct{}),
		snapshot:  Snapshot{Failed, CodeStatusUnavailable},
		observers: make(map[chan Snapshot]func() bool),
	}
	go s.run()
	return s
}

// Snapshot returns the last published observation without querying the OS.
// After Close it remains frozen; attach a new Session for live observations.
func (s *Session) Snapshot() Snapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.snapshot
}

// Observe delivers the current snapshot and then changes, coalescing updates
// for slow consumers. Cancel ctx to detach; this never affects the tunnel.
func (s *Session) Observe(ctx context.Context) <-chan Snapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	ch := make(chan Snapshot, 1)
	if s.closed || ctx.Err() != nil {
		close(ch)
		return ch
	}
	ch <- s.snapshot
	s.observers[ch] = context.AfterFunc(ctx, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if _, ok := s.observers[ch]; ok {
			delete(s.observers, ch)
			close(ch)
		}
	})
	return ch
}

// Close detaches the controller and its observers, drops unsubmitted commands,
// and waits for in-flight driver I/O to return. It does not stop the system VPN.
func (s *Session) Close() {
	s.mu.Lock()
	if !s.closed {
		s.closed = true
		s.intent = nil
		s.detach()
		for ch, cancel := range s.observers {
			cancel()
			close(ch)
			delete(s.observers, ch)
		}
	}
	s.mu.Unlock()
	<-s.done
}

// Connect requests a start (or retry using a fresh Request). CodeOK means
// accepted by this controller. Follow Observe or Snapshot for the outcome.
func (s *Session) Connect(request Request) Code {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case s.closed:
		return CodeClosed
	case !request.Profile.IsValid():
		return CodeInvalidProfile
	case request.Policy != Strict && request.Policy != RussiaBypass:
		return CodeInvalidPolicy
	case s.intent != nil || s.unconfirmed:
		return CodeBusy
	case !s.known:
		return CodeStatusUnavailable
	case !terminal(s.observed.State):
		return CodeBusy
	}
	s.setIntent(&intent{
		op: start, request: request, pending: true,
		deadline: time.Now().Add(s.options.StartupTimeout),
	}, Connecting)
	return CodeOK
}

// Cancel requests cancellation of a pending startup, including permission.
// Use Disconnect to stop an independently established session.
func (s *Session) Cancel() Code { return s.requestStop(true) }

// Disconnect requests teardown. It can also be used if current status is
// unavailable or a previous attempt to stop could not be confirmed.
func (s *Session) Disconnect() Code { return s.requestStop(false) }

func (s *Session) requestStop(cancelOnly bool) Code {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return CodeClosed
	}
	var starting bool
	switch {
	case s.intent != nil:
		if s.intent.op != start {
			return CodeBusy
		}
		if s.intent.pending {
			// The request has not been submitted, so there is nothing to
			// cancel in the OS (and no ownership of any competing start).
			s.finish(CodeOK, false)
			return CodeOK
		}
		starting = true
	case s.known && !s.unconfirmed:
		switch s.observed.State {
		case Idle, Failed:
			return CodeNotActive
		case AwaitingPermission, Connecting:
			starting = true
		}
	}
	if cancelOnly && !starting {
		return CodeNotActive
	}
	op := stop
	if starting {
		op = cancelStart
	}
	s.setIntent(&intent{op: op, pending: true,
		deadline: time.Now().Add(s.options.OperationTimeout)}, Disconnecting)
	return CodeOK
}

// The following helpers are called with mu held.
func (s *Session) setIntent(i *intent, state State) {
	s.intent = i
	s.revision++
	s.failure, s.unconfirmed = CodeOK, false
	s.publish(Snapshot{State: state})
	if s.interrupt != nil {
		s.interrupt()
	}
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

func (s *Session) publish(next Snapshot) {
	if s.snapshot == next {
		return
	}
	s.snapshot = next
	for ch := range s.observers {
		select {
		case <-ch:
		default:
		}
		ch <- next
	}
}

func (s *Session) finish(code Code, unconfirmed bool) {
	s.intent, s.failure, s.unconfirmed = nil, code, unconfirmed
	s.revision++
	if code != CodeOK {
		s.publish(Snapshot{Failed, code})
	} else {
		s.publish(Snapshot{State: Idle})
	}
}

func (s *Session) rollback(code Code) {
	s.setIntent(&intent{op: cancelStart, rollback: code, pending: true,
		deadline: time.Now().Add(s.options.OperationTimeout)}, Disconnecting)
}

func (s *Session) run() {
	defer close(s.done)
	var nextQuery time.Time
	for {
		s.mu.Lock()
		if s.closed {
			s.mu.Unlock()
			return
		}
		now := time.Now()
		s.expire(now)
		i, revision := s.intent, s.revision
		op, wakeAt := query, nextQuery
		deadline := now.Add(s.options.OperationTimeout)
		var request Request
		if i != nil {
			if wakeAt.After(i.deadline) {
				wakeAt = i.deadline
			}
			if deadline.After(i.deadline) || i.pending {
				deadline = i.deadline
			}
			if i.pending {
				op, wakeAt = i.op, now
				i.pending = false
				request, i.request = i.request, Request{}
			}
		}
		if now.Before(wakeAt) {
			s.mu.Unlock()
			timer := time.NewTimer(time.Until(wakeAt))
			select {
			case <-timer.C:
			case <-s.wake:
			case <-s.ctx.Done():
			}
			timer.Stop()
			continue
		}
		ctx, cancel := context.WithDeadline(s.ctx, deadline)
		s.interrupt = cancel
		s.mu.Unlock()

		var observed SystemSnapshot
		var err error
		switch op {
		case query:
			observed, err = s.driver.Query(ctx)
		case start:
			err = s.driver.Connect(ctx, request)
		case stop:
			err = s.driver.Disconnect(ctx)
		case cancelStart:
			err = s.driver.Cancel(ctx)
		}
		if ctx.Err() != nil && !(op == start && err == CodeBusy) {
			err = ctx.Err()
		}
		cancel()

		s.mu.Lock()
		s.interrupt = nil
		switch {
		case !s.closed && op == start && err == CodeBusy:
			// Query found no session when the request was queued, but the OS
			// rejected submission. Do not cancel a different owner's start,
			// even if our user canceled or the startup deadline just expired.
			s.known = false
			if s.intent == i {
				s.finish(CodeBusy, false)
			} else {
				s.intent = nil
				s.publish(Snapshot{Failed, CodeStatusUnavailable})
			}
			nextQuery = time.Time{}
		case s.closed || s.revision != revision:
			// A user command superseded this result; re-query, never publish it.
			nextQuery = time.Time{}
		case s.expire(time.Now()):
			nextQuery = time.Time{}
		case op == query:
			s.applyQuery(observed, err)
			nextQuery = time.Now().Add(s.options.PollInterval)
		case op == start:
			if err != nil {
				s.rollback(diagnosis(err, CodeConnectFailed))
			}
			nextQuery = time.Time{}
		default:
			if err != nil {
				i.stopCode = diagnosis(err, CodeDisconnectFailed)
			}
			// Even a failing RPC may have successfully stopped the tunnel.
			nextQuery = time.Time{}
		}
		s.mu.Unlock()
	}
}

func (s *Session) expire(now time.Time) bool {
	i := s.intent
	if i == nil || now.Before(i.deadline) {
		return false
	}
	switch {
	case i.op == start && i.pending:
		s.finish(CodeTimeout, false)
	case i.op == start:
		s.rollback(CodeTimeout)
	case i.rollback != CodeOK:
		s.finish(CodeCleanupFailed, true)
	case i.stopCode != CodeOK && i.stopCode != CodeTimeout:
		s.finish(i.stopCode, true)
	default:
		// CodeTimeout is left to a startup whose rollback was confirmed.
		s.finish(CodeDisconnectFailed, true)
	}
	return true
}

func (s *Session) applyQuery(observed SystemSnapshot, err error) {
	if err != nil || observed.State > Failed {
		s.known = false
		if s.intent == nil && !s.unconfirmed {
			s.publish(Snapshot{Failed, CodeStatusUnavailable})
		}
		return
	}
	s.observed, s.known = observed, true
	next := Snapshot{State: observed.State}
	if observed.State == Connected && !observed.ProbeVerified {
		next.State = Reconnecting
	}
	if observed.State == Failed {
		next.Code = diagnosis(observed.Code, CodeConnectFailed)
	}
	if i := s.intent; i != nil {
		if i.op != start {
			if terminal(observed.State) {
				s.finish(i.rollback, false)
			}
			return
		}
		switch next.State {
		case Connected:
			s.intent = nil
		case Idle:
			s.rollback(CodeConnectFailed)
			return
		case Failed:
			s.rollback(next.Code)
			return
		}
	} else if terminal(observed.State) {
		s.unconfirmed = false
		if s.failure != CodeOK {
			next = Snapshot{Failed, s.failure}
		}
	} else if s.unconfirmed {
		// Allow another stop, not a start, until the OS confirms teardown.
		return
	} else {
		s.failure = CodeOK
	}
	s.publish(next)
}

func terminal(state State) bool { return state == Idle || state == Failed }

func diagnosis(err error, fallback Code) Code {
	switch err {
	case CodeUnsupported, CodePermissionDenied, CodeConnectFailed, CodeProbeFailed,
		CodeDisconnectFailed, CodeCleanupFailed, CodeTimeout:
		return err.(Code)
	case context.DeadlineExceeded:
		return CodeTimeout
	default:
		return fallback
	}
}
