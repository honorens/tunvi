package vpn

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/honorens/tunvi/internal/vpn/profile"
)

const testLink = "vless://00112233-4455-4677-8899-aabbccddeeff@private.example:443?" +
	"encryption=mlkem768x25519plus.native.0rtt.AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA&" +
	"flow=xtls-rprx-vision&type=xhttp&path=%2F0123456789abcdef0123456789abcdef%2F&" +
	"security=tls&mode=packet-up&sni=private.example&fp=firefox&alpn=h2%2Chttp%2F1.1&" +
	"host=private.example#private-label"

func testRequest(t *testing.T, policy Policy) Request {
	t.Helper()
	p, err := profile.Parse(testLink)
	if err != nil {
		t.Fatalf("parse test profile: %v", err)
	}
	return Request{Profile: p, Policy: policy}
}

type testDriver struct {
	mu    sync.Mutex
	state SystemSnapshot
	err   error

	query      func(context.Context) (SystemSnapshot, error)
	connect    func(context.Context, Request) error
	disconnect func(context.Context) error
	cancel     func(context.Context) error
	starts     atomic.Int32
	stops      atomic.Int32
	cancels    atomic.Int32
}

func (d *testDriver) set(state State, code Code, verified bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.state, d.err = SystemSnapshot{state, code, verified}, nil
}

func (d *testDriver) loseStatus(err error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.err = err
}

func (d *testDriver) status() (SystemSnapshot, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.state, d.err
}

func (d *testDriver) Query(ctx context.Context) (SystemSnapshot, error) {
	if d.query != nil {
		return d.query(ctx)
	}
	return d.status()
}

func (d *testDriver) Connect(ctx context.Context, r Request) error {
	d.starts.Add(1)
	if d.connect != nil {
		return d.connect(ctx, r)
	}
	d.set(AwaitingPermission, CodeOK, false)
	return nil
}

func (d *testDriver) Disconnect(ctx context.Context) error {
	d.stops.Add(1)
	if d.disconnect != nil {
		return d.disconnect(ctx)
	}
	d.set(Idle, CodeOK, false)
	return nil
}

func (d *testDriver) Cancel(ctx context.Context) error {
	d.cancels.Add(1)
	if d.cancel != nil {
		return d.cancel(ctx)
	}
	d.set(Idle, CodeOK, false)
	return nil
}

func attach(t *testing.T, d Driver) (*Session, <-chan Snapshot) {
	t.Helper()
	s := NewSession(d, Options{time.Millisecond, time.Second, 100 * time.Millisecond})
	t.Cleanup(s.Close)
	return s, s.Observe(context.Background())
}

func awaitSnapshot(t *testing.T, ch <-chan Snapshot, want Snapshot) {
	t.Helper()
	timeout := time.NewTimer(2 * time.Second)
	defer timeout.Stop()
	var last Snapshot
	for {
		select {
		case got, ok := <-ch:
			if !ok {
				t.Fatal("observer closed unexpectedly")
			}
			last = got
			if got == want {
				return
			}
		case <-timeout.C:
			t.Fatalf("wait for %#v; last seen %#v", want, last)
		}
	}
}

func checkCode(t *testing.T, got, want Code) {
	t.Helper()
	if got != want {
		t.Fatalf("got %v; want %v", got, want)
	}
}

func TestSessionLifecycleAndReattachment(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		driver := &testDriver{}
		submitted := make(chan Request, 1)
		driver.connect = func(_ context.Context, request Request) error {
			submitted <- request
			driver.set(AwaitingPermission, CodeOK, false)
			return nil
		}
		stopping := make(chan struct{})
		driver.disconnect = func(context.Context) error {
			driver.set(Disconnecting, CodeOK, false)
			close(stopping)
			return nil
		}
		s, updates := attach(t, driver)
		awaitSnapshot(t, updates, Snapshot{State: Idle})
		checkCode(t, s.Connect(Request{}), CodeInvalidProfile)
		checkCode(t, s.Connect(testRequest(t, Policy(255))), CodeInvalidPolicy)
		checkCode(t, s.Cancel(), CodeNotActive)
		checkCode(t, s.Disconnect(), CodeNotActive)

		request := testRequest(t, RussiaBypass)
		checkCode(t, s.Connect(request), CodeOK)
		awaitSnapshot(t, updates, Snapshot{State: AwaitingPermission})
		got := <-submitted
		if got.Policy != RussiaBypass || got.Profile.Link() != request.Profile.Link() {
			t.Fatal("driver did not receive the requested profile and bypass policy")
		}
		checkCode(t, s.Connect(request), CodeBusy)
		driver.set(Connecting, CodeOK, false)
		awaitSnapshot(t, updates, Snapshot{State: Connecting})
		driver.set(Connected, CodeOK, false)
		awaitSnapshot(t, updates, Snapshot{State: Reconnecting})
		driver.set(Connected, CodeOK, true)
		awaitSnapshot(t, updates, Snapshot{State: Connected})
		checkCode(t, s.Cancel(), CodeNotActive)

		ctx, cancel := context.WithCancel(context.Background())
		observer := s.Observe(ctx)
		awaitSnapshot(t, observer, Snapshot{State: Connected})
		cancel()
		if _, ok := <-observer; ok {
			t.Fatal("canceled observer remained attached")
		}
		s.Close()
		for range updates {
		}
		if driver.stops.Load() != 0 || driver.cancels.Load() != 0 {
			t.Fatal("detach interfered with OS session")
		}
		checkCode(t, s.Disconnect(), CodeClosed)
		checkCode(t, s.Connect(request), CodeClosed)

		resumed, updates := attach(t, driver)
		awaitSnapshot(t, updates, Snapshot{State: Connected})
		checkCode(t, resumed.Connect(request), CodeBusy)
		driver.loseStatus(errors.New(testLink))
		awaitSnapshot(t, updates, Snapshot{Failed, CodeStatusUnavailable})
		checkCode(t, resumed.Connect(request), CodeStatusUnavailable)
		driver.set(Reconnecting, CodeOK, false)
		awaitSnapshot(t, updates, Snapshot{State: Reconnecting})
		driver.set(Connected, CodeOK, true)
		awaitSnapshot(t, updates, Snapshot{State: Connected})
		checkCode(t, resumed.Disconnect(), CodeOK)
		awaitSnapshot(t, updates, Snapshot{State: Disconnecting})
		checkCode(t, resumed.Disconnect(), CodeBusy)
		checkCode(t, resumed.Connect(request), CodeBusy)
		<-stopping
		driver.set(Idle, CodeOK, false)
		awaitSnapshot(t, updates, Snapshot{State: Idle})
		if driver.starts.Load() != 1 || driver.stops.Load() != 1 {
			t.Fatal("unexpected start or stop submission")
		}
	})
}

func TestSessionStartupTimeoutRollsBackBeforeRetry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		driver := &testDriver{}
		cancelled := make(chan struct{}, 1)
		driver.cancel = func(context.Context) error {
			driver.set(Disconnecting, CodeOK, false)
			cancelled <- struct{}{}
			return nil
		}
		s, updates := attach(t, driver)
		awaitSnapshot(t, updates, Snapshot{State: Idle})
		request := testRequest(t, Strict)
		checkCode(t, s.Connect(request), CodeOK)
		awaitSnapshot(t, updates, Snapshot{State: AwaitingPermission})
		<-cancelled
		awaitSnapshot(t, updates, Snapshot{State: Disconnecting})
		checkCode(t, s.Connect(request), CodeBusy)
		driver.set(Idle, CodeOK, false)
		awaitSnapshot(t, updates, Snapshot{Failed, CodeTimeout})
		if driver.cancels.Load() != 1 {
			t.Fatal("expected one rollback")
		}
		checkCode(t, s.Connect(request), CodeOK)
		awaitSnapshot(t, updates, Snapshot{State: AwaitingPermission})
		driver.set(Connected, CodeOK, true)
		awaitSnapshot(t, updates, Snapshot{State: Connected})
	})
}

func TestSessionRollbackRedactionAndUnconfirmedTeardown(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		driver := &testDriver{}
		driver.connect = func(context.Context, Request) error {
			driver.set(Connecting, CodeOK, false) // A partially installed tunnel.
			return fmt.Errorf("startup failed for %s", testLink)
		}
		driver.cancel = func(context.Context) error {
			return fmt.Errorf("rollback failed for %s", testLink)
		}
		s, updates := attach(t, driver)
		awaitSnapshot(t, updates, Snapshot{State: Idle})
		request := testRequest(t, Strict)
		checkCode(t, s.Connect(request), CodeOK)
		awaitSnapshot(t, updates, Snapshot{Failed, CodeCleanupFailed})
		diagnostic := fmt.Sprintf("%v %+v %#v", s.Snapshot().Code, s.Snapshot(), s.Snapshot())
		for _, secret := range []string{"00112233", "private.example", "private-label", "vless://"} {
			if strings.Contains(diagnostic, secret) {
				t.Fatal("driver error data escaped into a public diagnostic")
			}
		}
		checkCode(t, s.Connect(request), CodeBusy)
		checkCode(t, s.Disconnect(), CodeOK)
		awaitSnapshot(t, updates, Snapshot{State: Idle})
		if driver.cancels.Load() != 1 || driver.stops.Load() != 1 {
			t.Fatal("expected rollback and then explicit recovery")
		}
	})
}

func TestSessionRollbackConfirmsDownAndReportsSafeStartupFailure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		driver := &testDriver{}
		driver.connect = func(context.Context, Request) error {
			driver.set(Connecting, CodeOK, false)
			return errors.New(testLink)
		}
		s, updates := attach(t, driver)
		awaitSnapshot(t, updates, Snapshot{State: Idle})
		checkCode(t, s.Connect(testRequest(t, Strict)), CodeOK)
		awaitSnapshot(t, updates, Snapshot{Failed, CodeConnectFailed})
		status, err := driver.status()
		if err != nil || status.State != Idle || driver.cancels.Load() != 1 {
			t.Fatal("startup failure was reported before successful cleanup")
		}
	})
}

func TestSessionStopErrorIsReconciledWithSystemStatus(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		driver := &testDriver{}
		driver.set(Connected, CodeOK, true)
		driver.disconnect = func(context.Context) error {
			if driver.stops.Load() > 1 {
				driver.set(Idle, CodeOK, false)
			}
			return errors.New(testLink)
		}
		s, updates := attach(t, driver)
		awaitSnapshot(t, updates, Snapshot{State: Connected})
		checkCode(t, s.Disconnect(), CodeOK)
		awaitSnapshot(t, updates, Snapshot{Failed, CodeDisconnectFailed})
		checkCode(t, s.Connect(testRequest(t, Strict)), CodeBusy)
		checkCode(t, s.Disconnect(), CodeOK)
		awaitSnapshot(t, updates, Snapshot{State: Idle})
	})
}

func TestSessionUnconfirmedStopIsNoStartupTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		driver := &testDriver{}
		driver.set(Connected, CodeOK, true)
		driver.disconnect = func(ctx context.Context) error {
			if driver.stops.Load() == 1 {
				<-ctx.Done() // the system does not answer
				return ctx.Err()
			}
			driver.set(Idle, CodeOK, false)
			return nil
		}
		s, updates := attach(t, driver)
		awaitSnapshot(t, updates, Snapshot{State: Connected})
		checkCode(t, s.Disconnect(), CodeOK)
		awaitSnapshot(t, updates, Snapshot{Failed, CodeDisconnectFailed})
		checkCode(t, s.Disconnect(), CodeOK)
		awaitSnapshot(t, updates, Snapshot{State: Idle})
	})
}

func TestSessionProbeFailureAndSafeCodes(t *testing.T) {
	for _, tt := range []struct {
		name string
		code Code
		want Code
	}{
		{"probe failure", CodeProbeFailed, CodeProbeFailed},
		{"permission denied", CodePermissionDenied, CodePermissionDenied},
		{"unknown driver code", Code(255), CodeConnectFailed},
	} {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				driver := &testDriver{}
				driver.connect = func(context.Context, Request) error {
					driver.set(Failed, tt.code, false)
					return nil
				}
				s, updates := attach(t, driver)
				awaitSnapshot(t, updates, Snapshot{State: Idle})
				checkCode(t, s.Connect(testRequest(t, Strict)), CodeOK)
				awaitSnapshot(t, updates, Snapshot{Failed, tt.want})
				if driver.cancels.Load() != 1 {
					t.Fatal("terminal startup failure did not run cleanup")
				}
			})
		})
	}
}

func TestSessionConcurrentStartAndCancelIgnoresLateProbe(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		driver := &testDriver{}
		inQuery := make(chan struct{})
		var stale atomic.Bool
		driver.query = func(ctx context.Context) (SystemSnapshot, error) {
			if stale.CompareAndSwap(true, false) {
				close(inQuery)
				<-ctx.Done()
				return SystemSnapshot{State: Connected, ProbeVerified: true}, nil
			}
			return driver.status()
		}
		teardown := make(chan struct{})
		driver.cancel = func(ctx context.Context) error {
			select {
			case <-teardown:
			case <-ctx.Done():
				return ctx.Err()
			}
			driver.set(Idle, CodeOK, false)
			return nil
		}
		s, updates := attach(t, driver)
		awaitSnapshot(t, updates, Snapshot{State: Idle})
		request := testRequest(t, Strict)
		results := make(chan Code, 32)
		var wg sync.WaitGroup
		for range cap(results) {
			wg.Go(func() { results <- s.Connect(request) })
		}
		wg.Wait()
		close(results)
		var accepted int
		for code := range results {
			if code == CodeOK {
				accepted++
			} else {
				checkCode(t, code, CodeBusy)
			}
		}
		if accepted != 1 {
			t.Fatalf("accepted %d starts; want 1", accepted)
		}
		awaitSnapshot(t, updates, Snapshot{State: AwaitingPermission})
		stale.Store(true)
		<-inQuery
		checkCode(t, s.Cancel(), CodeOK)
		checkCode(t, s.Cancel(), CodeBusy)
		synctest.Wait()
		if got := s.Snapshot(); got != (Snapshot{State: Disconnecting}) {
			t.Fatalf("late probe overwrote cancellation: %#v", got)
		}
		close(teardown)
		awaitSnapshot(t, updates, Snapshot{State: Idle})
		if driver.starts.Load() != 1 || driver.cancels.Load() != 1 {
			t.Fatal("expected exactly one start and cancel")
		}
	})
}

func TestSessionCancelDuringSubmissionDoesNotStopConflict(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		driver := &testDriver{}
		inConnect := make(chan struct{})
		driver.connect = func(ctx context.Context, _ Request) error {
			close(inConnect)
			<-ctx.Done()
			driver.set(Connected, CodeOK, true)
			return CodeBusy
		}
		s, updates := attach(t, driver)
		awaitSnapshot(t, updates, Snapshot{State: Idle})
		checkCode(t, s.Connect(testRequest(t, Strict)), CodeOK)
		<-inConnect
		checkCode(t, s.Cancel(), CodeOK)
		awaitSnapshot(t, updates, Snapshot{State: Connected})
		if driver.cancels.Load() != 0 || driver.stops.Load() != 0 {
			t.Fatal("canceled request interfered with competing OS session")
		}
	})
}

func TestSessionCancelBeforeSubmissionDoesNotCallDriver(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		driver := &testDriver{}
		querying := make(chan struct{})
		release := make(chan struct{})
		unblock := sync.OnceFunc(func() { close(release) })
		var block atomic.Bool
		driver.query = func(context.Context) (SystemSnapshot, error) {
			if block.CompareAndSwap(true, false) {
				close(querying)
				// Keep this RPC in flight until both user commands are queued.
				<-release
				return SystemSnapshot{State: Connected, ProbeVerified: true}, nil
			}
			return driver.status()
		}
		s, updates := attach(t, driver)
		defer unblock()
		awaitSnapshot(t, updates, Snapshot{State: Idle})
		block.Store(true)
		<-querying
		checkCode(t, s.Connect(testRequest(t, Strict)), CodeOK)
		checkCode(t, s.Cancel(), CodeOK)
		awaitSnapshot(t, updates, Snapshot{State: Idle})
		unblock()
		synctest.Wait()
		if got := s.Snapshot(); got != (Snapshot{State: Idle}) {
			t.Fatalf("stale in-flight query replaced canceled intent: %#v", got)
		}
		if driver.starts.Load() != 0 || driver.cancels.Load() != 0 {
			t.Fatal("canceling unsubmitted intent called the OS")
		}
	})
}

func TestSessionCancelReattachedPendingStart(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		driver := &testDriver{}
		driver.set(AwaitingPermission, CodeOK, false)
		s, updates := attach(t, driver)
		awaitSnapshot(t, updates, Snapshot{State: AwaitingPermission})
		checkCode(t, s.Cancel(), CodeOK)
		awaitSnapshot(t, updates, Snapshot{State: Idle})
		if driver.cancels.Load() != 1 || driver.starts.Load() != 0 {
			t.Fatal("reattached controller did not cancel the OS-owned startup")
		}
	})
}
