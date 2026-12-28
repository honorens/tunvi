package windows

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/honorens/tunvi/internal/vpn"
	"github.com/honorens/tunvi/internal/vpn/profile"
)

const testLink = "vless://00112233-4455-4677-8899-aabbccddeeff@vpn.example.com:443?" +
	"encryption=mlkem768x25519plus.native.0rtt.AQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQE" +
	"&flow=xtls-rprx-vision&type=xhttp&path=%2F0123456789abcdef0123456789abcdef%2F" +
	"&mode=packet-up&security=tls&sni=vpn.example.com&fp=firefox&alpn=h2%2Chttp%2F1.1" +
	"&host=vpn.example.com#tunvi-vpn.example.com"

func TestNativeAcceptanceRequiresExplicitOptInAndControlledIPv4(t *testing.T) {
	for _, tc := range []struct {
		mode uint32
		dns  string
		want bool
		fail bool
	}{
		{0, "", false, false},
		{0, "10.80.1.53", false, false},
		{1, "10.80.1.53", true, false},
		{1, "", false, true},
		{1, "127.0.0.1", false, true},
		{1, "239.0.0.53", false, true},
		{1, "::ffff:10.80.1.53", false, true},
		{1, "10.80.1.053", false, true},
		{2, "10.80.1.53", false, true},
	} {
		got, err := acceptanceDNS(tc.mode, tc.dns)
		if got.IsValid() != tc.want || (err != nil) != tc.fail {
			t.Errorf("native opt-in (%d, %q): got %v (%v)", tc.mode, tc.dns, got, err)
		}
	}
}

func TestOwnerFencesLateStartAndStop(t *testing.T) {
	entered := make(chan reportState, 2)
	canceled := make(chan struct{}, 2)
	release := make(chan struct{})
	o := tunnelOwner{run: func(ctx context.Context, _ attemptID, _ vpn.Request, publish reportState) vpn.Code {
		entered <- publish
		<-ctx.Done()
		canceled <- struct{}{}
		<-release
		return vpn.CodeConnectFailed
	}}
	t.Cleanup(func() {
		close(release)
		o.shutdown(func() {})
	})
	p, err := profile.Parse(testLink)
	if err != nil {
		t.Fatal(err)
	}
	req := vpn.Request{Profile: p, Policy: vpn.Strict}
	first, next := attemptID{1}, attemptID{2}
	if code := o.start(first, req); code != vpn.CodeOK {
		t.Fatal(code)
	}
	oldPublish := receive(t, entered)
	a := o.attempt
	if code := o.stop(first); code != vpn.CodeOK {
		t.Fatal(code)
	}
	receive(t, canceled)
	oldPublish(vpn.Connected, func() bool { return true })
	if id, state, _ := o.status(); id != first || state != vpn.Disconnecting {
		t.Fatalf("old verification resurrected attempt: %v, %v", id, state)
	}
	if code := o.start(next, req); code != vpn.CodeBusy {
		t.Fatalf("replacement was not fenced during rollback: %v", code)
	}
	select {
	case release <- struct{}{}:
	case <-time.After(time.Second):
		t.Fatal("cleanup did not start")
	}
	receive(t, a.done)
	if id, state, code := o.status(); id != (attemptID{}) || state != vpn.Idle || code != vpn.CodeOK {
		t.Fatalf("stop did not finish in idle: %v, %v, %v", id, state, code)
	}
	if code := o.start(next, req); code != vpn.CodeOK {
		t.Fatal(code)
	}
	newPublish := receive(t, entered)
	_ = o.stop(first)
	oldPublish(vpn.Failed, nil)
	newPublish(vpn.Connected, nil)
	if _, state, _ := o.status(); state != vpn.Reconnecting {
		t.Fatalf("health was advertised without a fresh probe: %v", state)
	}
	newPublish(vpn.Connected, func() bool { return true })
	if id, state, _ := o.status(); id != next || state != vpn.Connected {
		t.Fatalf("stale operations affected replacement: %v, %v", id, state)
	}
}

func TestOwnerCleanupFailureIsNonterminal(t *testing.T) {
	o := tunnelOwner{run: func(context.Context, attemptID, vpn.Request, reportState) vpn.Code {
		return vpn.CodeCleanupFailed
	}}
	p, err := profile.Parse(testLink)
	if err != nil {
		t.Fatal(err)
	}
	req := vpn.Request{Profile: p}
	if code := o.start(attemptID{1}, req); code != vpn.CodeOK {
		t.Fatal(code)
	}
	if code := o.shutdown(func() {}); code != vpn.CodeCleanupFailed {
		t.Fatalf("cleanup loss not surfaced to SCM: %v", code)
	}
	if _, state, code := o.status(); state != vpn.Disconnecting || code != vpn.CodeCleanupFailed {
		t.Fatalf("cleanup loss reported terminal or idle: %v, %v", state, code)
	}
}

func TestProtocolRejectsInvalidAndGatedRequests(t *testing.T) {
	var o tunnelOwner
	start := func(policy vpn.Policy, link string) []byte {
		b := append([]byte(wireMagic), opStart)
		id := attemptID{42}
		b = append(b, id[:]...)
		b = append(b, byte(policy))
		return append(b, link...)
	}
	for _, tt := range []struct {
		name string
		raw  []byte
		code vpn.Code
	}{
		{"configured but gated", start(vpn.Strict, testLink), vpn.CodeUnsupported},
		{"bad profile", start(vpn.Strict, "not a link"), vpn.CodeInvalidProfile},
		{"too much data", start(vpn.Strict, strings.Repeat("x", profile.MaxLinkBytes+1)), vpn.CodeOK},
		{"truncated stop", append([]byte(wireMagic), opStop, 42), vpn.CodeOK},
		{"unrecognized op", append([]byte(wireMagic), 0xfe), vpn.CodeOK},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got := handleRequest(&o, tt.raw)
			if tt.code == vpn.CodeOK {
				if got != nil {
					t.Fatal("malformed frame accepted")
				}
			} else if len(got) != wireReply || vpn.Code(got[wireHeader+1]) != tt.code {
				t.Fatal("unexpected command response")
			}
			if id, state, code := o.status(); id != (attemptID{}) || state != vpn.Idle || code != vpn.CodeOK {
				t.Fatalf("rejected request changed state: %v, %v, %v", id, state, code)
			}
		})
	}
}

func receive[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for owner transition")
		var zero T
		return zero
	}
}
