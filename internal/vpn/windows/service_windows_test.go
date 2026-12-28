package windows

import (
	"context"
	"errors"
	"fmt"
	"os"
	"testing"
	"unsafe"

	"github.com/honorens/tunvi/internal/vpn"
	win "golang.org/x/sys/windows"
)

func TestConfiguredOwnerSID(t *testing.T) {
	for _, tc := range []struct {
		sid string
		ok  bool
	}{
		{"S-1-5-21-100-200-300-1001", true},
		{"S-1-12-1-100-200-300-400", true},
		{"S-1-5-21-100-200-300", false},
		{"S-1-5-80-100-200-300-400-500", false},
		{"S-1-5-5-100-200", false},
		{"S-1-5-32-544", false},
		{"S-1-5-18", false},
		{"BA", false},
		{"S-1-1-0", false},
		{"S-1-5-21-100-200-300-1001\x00suffix", false},
	} {
		if _, err := parseOwnerSID(tc.sid); (err == nil) != tc.ok {
			t.Errorf("parseOwnerSID(%q): %v, want accepted=%t", tc.sid, err, tc.ok)
		}
	}
}

func TestPipeSecurity(t *testing.T) {
	sid, err := parseOwnerSID("S-1-5-21-100-200-300-1001")
	if err != nil {
		t.Fatal(err)
	}
	sd, err := pipeSecurity(sid)
	if err != nil {
		t.Fatal(err)
	}
	owner, _, err := sd.Owner()
	if err != nil || !owner.IsWellKnown(win.WinLocalSystemSid) {
		t.Fatalf("unexpected pipe owner: %v (%v)", owner, err)
	}
	dacl, _, err := sd.DACL()
	if err != nil || dacl == nil || dacl.AceCount != 2 {
		t.Fatalf("unexpected pipe DACL: %v (%v)", dacl, err)
	}
	var ace *win.ACCESS_ALLOWED_ACE
	if err := win.GetAce(dacl, 0, &ace); err != nil {
		t.Fatal(err)
	}
	const fileAllAccess = win.STANDARD_RIGHTS_REQUIRED | win.SYNCHRONIZE | 0x1ff
	if ace.Header.AceType != win.ACCESS_ALLOWED_ACE_TYPE ||
		!(*win.SID)(unsafe.Pointer(&ace.SidStart)).IsWellKnown(win.WinLocalSystemSid) ||
		ace.Mask != fileAllAccess {
		t.Fatal("unexpected LocalSystem pipe rights")
	}
	if err := win.GetAce(dacl, 1, &ace); err != nil {
		t.Fatal(err)
	}
	if ace.Header.AceType != win.ACCESS_ALLOWED_ACE_TYPE ||
		!(*win.SID)(unsafe.Pointer(&ace.SidStart)).Equals(sid) ||
		ace.Mask != pipeClientAccess || ace.Mask&(win.FILE_APPEND_DATA|win.GENERIC_WRITE|win.WRITE_DAC|win.WRITE_OWNER) != 0 {
		t.Fatal("unexpected owner pipe rights")
	}
}

func TestPipeTransactions(t *testing.T) {
	const statusRequest = wireMagic + "\x01"
	user, err := win.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	stranger, err := parseOwnerSID("S-1-5-21-100-200-300-1001")
	if err != nil {
		t.Fatal(err)
	}
	if user.User.Sid.Equals(stranger) {
		t.Fatal("test user SID collides with test fixture")
	}
	for _, tc := range []struct {
		name, request string
		owner         *win.SID
		ok            bool
	}{
		{"valid status", statusRequest, user.User.Sid, true},
		{"wrong token user", statusRequest, stranger, false},
		{"truncated", statusRequest[:len(statusRequest)-1], user.User.Sid, false},
		{"trailing bytes", statusRequest + "x", user.User.Sid, false},
		{"unsupported operation", wireMagic + "\xff", user.User.Sid, false},
		{"old protocol", "TNV\x01\x01", user.User.Sid, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Use the process default DACL here so even a non-SYSTEM test
			// can exercise both successful and failed authentication.
			name := fmt.Sprintf(`\\.\pipe\TunviVPN-test-%d-%s`, os.Getpid(), tc.name)
			pipe, err := newPipe(name, nil)
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 2*pipeTimeout)
			done := make(chan error, 1)
			go func() { done <- servePipe(ctx, pipe, tc.owner, &tunnelOwner{}) }()
			defer func() {
				cancel()
				if err := <-done; err != nil {
					t.Error(err)
				}
				_ = win.CloseHandle(pipe)
			}()
			client, err := dialPipe(name)
			if err != nil {
				t.Fatal(err)
			}
			defer win.CloseHandle(client)
			if err := pipeWrite(ctx, client, []byte(tc.request)); err != nil {
				t.Fatal(err)
			}
			reply := make([]byte, wireReply)
			n, err := pipeRead(ctx, client, reply)
			if tc.ok {
				if err != nil || n != len(reply) || string(reply[:wireHeader]) != wireMagic+"\x81" ||
					vpn.State(reply[wireHeader]) != vpn.Idle || vpn.Code(reply[wireHeader+1]) != vpn.CodeOK {
					t.Fatalf("accepted request: %q (%v)", reply[:n], err)
				}
			} else if !(errors.Is(err, win.ERROR_BROKEN_PIPE) || errors.Is(err, win.ERROR_PIPE_NOT_CONNECTED) ||
				errors.Is(err, win.ERROR_NO_DATA)) || n != 0 {
				t.Fatalf("expected pipe disconnection without a reply, got %q (%v)", reply[:n], err)
			}
		})
	}
}

func TestPipeCancelPendingConnect(t *testing.T) {
	name := fmt.Sprintf(`\\.\pipe\TunviVPN-cancel-%d`, os.Getpid())
	pipe, err := newPipe(name, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer win.CloseHandle(pipe)

	deadline, timeout := context.WithTimeout(t.Context(), pipeTimeout)
	defer timeout()
	ctx, cancel := context.WithCancel(deadline)
	defer cancel()
	started, done := make(chan error, 1), make(chan error, 1)
	go func() {
		_, err := pipeIO(ctx, pipe, func(ov *win.Overlapped) (uint32, error) {
			err := win.ConnectNamedPipe(pipe, ov)
			started <- err
			return 0, err
		})
		done <- err
	}()
	select {
	case err := <-started:
		if !errors.Is(err, win.ERROR_IO_PENDING) {
			t.Errorf("ConnectNamedPipe did not pend: %v", err)
		}
	case <-deadline.Done():
		t.Error("ConnectNamedPipe did not start")
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("pipe cancellation: %v", err)
		}
	case <-deadline.Done():
		t.Fatal("pending pipe operation did not complete after cancellation")
	}
}
