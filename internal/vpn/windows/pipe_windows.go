package windows

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"runtime"
	"time"
	"unsafe"

	"github.com/honorens/tunvi/internal/vpn"
	win "golang.org/x/sys/windows"
)

const (
	// No write-generic, append (FILE_CREATE_PIPE_INSTANCE), ACL/owner
	// modification or other administrative rights for the client. CreateFile
	// always asks for the attributes and for synchronization as well.
	pipeClientAccess = win.FILE_READ_ATTRIBUTES | win.FILE_READ_DATA | win.FILE_WRITE_DATA | win.READ_CONTROL | win.SYNCHRONIZE
	pipeName         = `\\.\pipe\TunviVPN.v3`
	pipeTimeout      = 3 * time.Second
)

func vpnRPC(ctx context.Context, op byte, id attemptID, req vpn.Request) (attemptID, vpn.State, vpn.Code, error) {
	reply, err := exchangeRPC(ctx, op, id, req)
	if err != nil {
		return attemptID{}, 0, 0, err
	}
	state, code := vpn.State(reply[wireHeader]), vpn.Code(reply[wireHeader+1])
	copy(id[:], reply[wireHeader+2:])
	valid := code <= vpn.CodeTimeout
	switch {
	case op != opQuery:
		valid = valid && state == vpn.Idle && id == (attemptID{})
	case state == vpn.Idle:
		valid = valid && code == vpn.CodeOK && id == (attemptID{})
	case state == vpn.Failed:
		valid = valid && code != vpn.CodeOK && code != vpn.CodeCleanupFailed && id == (attemptID{})
	case state == vpn.Disconnecting && code == vpn.CodeCleanupFailed:
		valid = valid && id == (attemptID{})
	default:
		valid = valid && state >= vpn.Connecting && state <= vpn.Disconnecting &&
			code == vpn.CodeOK && id != (attemptID{})
	}
	if !valid {
		return attemptID{}, 0, 0, vpn.CodeStatusUnavailable
	}
	return id, state, code, nil
}

func exchangeRPC(ctx context.Context, op byte, id attemptID, req vpn.Request) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, pipeTimeout)
	defer cancel()
	var pipe win.Handle
	for {
		if ctx.Err() != nil {
			return nil, vpn.CodeTimeout
		}
		var err error
		pipe, err = dialPipe(pipeName)
		if err == nil {
			break
		}
		switch {
		case errors.Is(err, win.ERROR_PIPE_BUSY):
			timer := time.NewTimer(30 * time.Millisecond)
			select {
			case <-ctx.Done():
				timer.Stop()
				return nil, vpn.CodeTimeout
			case <-timer.C:
			}
		case errors.Is(err, win.ERROR_ACCESS_DENIED):
			return nil, vpn.CodePermissionDenied
		default:
			return nil, vpn.CodeStatusUnavailable
		}
	}
	defer win.CloseHandle(pipe)
	// A first-instance pipe name can still be squatted while SCM is stopped.
	// An ordinary local process cannot assign LocalSystem as its pipe owner.
	sd, err := win.GetSecurityInfo(pipe, win.SE_FILE_OBJECT, win.OWNER_SECURITY_INFORMATION)
	if err != nil {
		return nil, vpn.CodeStatusUnavailable
	}
	owner, _, err := sd.Owner()
	if err != nil || owner == nil || !owner.IsWellKnown(win.WinLocalSystemSid) {
		return nil, vpn.CodePermissionDenied
	}
	request := make([]byte, 0, wireMax)
	request = append(request, wireMagic...)
	request = append(request, op)
	if op == opStart || op == opStop {
		request = append(request, id[:]...)
	}
	if op == opStart {
		var flags byte
		if req.KillSwitch {
			flags |= flagKillSwitch
		}
		request = append(request, byte(req.Policy), flags)
		request = append(request, req.Profile.Link()...)
	}
	defer clear(request)
	if err := pipeWrite(ctx, pipe, request); err != nil {
		if ctx.Err() != nil {
			return nil, vpn.CodeTimeout
		}
		return nil, vpn.CodeStatusUnavailable
	}
	reply := make([]byte, wireReply+1)
	n, err := pipeRead(ctx, pipe, reply)
	if err != nil {
		if ctx.Err() != nil {
			return nil, vpn.CodeTimeout
		}
		return nil, vpn.CodeStatusUnavailable
	}
	if n != wireReply || !bytes.Equal(reply[:len(wireMagic)], []byte(wireMagic)) || reply[len(wireMagic)] != op|0x80 {
		return nil, vpn.CodeStatusUnavailable
	}
	return reply[:n], nil
}

func dialPipe(name string) (win.Handle, error) {
	// Even a squatter can only identify, never impersonate, the caller.
	return win.CreateFile(win.StringToUTF16Ptr(name), pipeClientAccess, 0, nil, win.OPEN_EXISTING,
		win.FILE_FLAG_OVERLAPPED|win.SECURITY_SQOS_PRESENT|win.SECURITY_IDENTIFICATION, 0)
}

func pipeSecurity(owner *win.SID) (*win.SECURITY_DESCRIPTOR, error) {
	return win.SecurityDescriptorFromString(fmt.Sprintf("O:SYG:SYD:P(A;;FA;;;SY)(A;;0x%x;;;%s)", pipeClientAccess, owner))
}

func ownerPipe(owner *win.SID) (win.Handle, error) {
	sd, err := pipeSecurity(owner)
	if err != nil {
		return 0, err
	}
	sa := win.SecurityAttributes{SecurityDescriptor: sd}
	sa.Length = uint32(unsafe.Sizeof(sa))
	return newPipe(pipeName, &sa)
}

func newPipe(name string, sa *win.SecurityAttributes) (win.Handle, error) {
	return win.CreateNamedPipe(win.StringToUTF16Ptr(name),
		win.PIPE_ACCESS_DUPLEX|win.FILE_FLAG_FIRST_PIPE_INSTANCE|win.FILE_FLAG_OVERLAPPED,
		win.PIPE_TYPE_MESSAGE|win.PIPE_READMODE_MESSAGE|win.PIPE_REJECT_REMOTE_CLIENTS,
		1, uint32(wireReply), uint32(wireMax), uint32(pipeTimeout/time.Millisecond), sa)
}

func servePipe(ctx context.Context, pipe win.Handle, owner *win.SID, tunnel *tunnelOwner) error {
	for ctx.Err() == nil {
		_, err := pipeIO(ctx, pipe, func(ov *win.Overlapped) (uint32, error) {
			err := win.ConnectNamedPipe(pipe, ov)
			if errors.Is(err, win.ERROR_PIPE_CONNECTED) {
				err = nil // Client connected before ConnectNamedPipe.
			}
			return 0, err
		})
		if ctx.Err() != nil {
			return nil
		}
		switch {
		case err == nil:
			clientCtx, cancel := context.WithTimeout(ctx, pipeTimeout)
			serveClient(clientCtx, pipe, owner, tunnel)
			cancel()
		case errors.Is(err, win.ERROR_NO_DATA):
			// The previous client closed before ConnectNamedPipe.
		default:
			return err
		}
		if err := win.DisconnectNamedPipe(pipe); err != nil && !errors.Is(err, win.ERROR_PIPE_NOT_CONNECTED) {
			return err
		}
	}
	return nil
}

func serveClient(ctx context.Context, pipe win.Handle, owner *win.SID, tunnel *tunnelOwner) {
	// Message-mode read rejects oversized messages (ERROR_MORE_DATA).
	request := make([]byte, wireMax)
	defer clear(request)
	n, err := pipeRead(ctx, pipe, request)
	if err != nil || n < wireHeader || !clientIsOwner(pipe, owner) || ctx.Err() != nil {
		return
	}
	reply := handleRequest(tunnel, request[:n])
	if reply == nil {
		return
	}
	if err := pipeWrite(ctx, pipe, reply); err != nil {
		if request[len(wireMagic)] == opStart && vpn.Code(reply[wireHeader+1]) == vpn.CodeOK {
			_ = tunnel.stop(attemptID(request[wireHeader : wireHeader+len(attemptID{})]))
		}
		return
	}
	// Disconnect discards unread output. Wait for the client to read and
	// close, bounded by the same deadline, rather than blocking in FlushFileBuffers.
	_, _ = pipeRead(ctx, pipe, make([]byte, 1))
}

var impersonatePipeClient = win.NewLazySystemDLL("advapi32.dll").NewProc("ImpersonateNamedPipeClient")

func clientIsOwner(pipe win.Handle, owner *win.SID) bool {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	// This uses the security context of the last message read, not an
	// independently opened process identified by a client-supplied PID.
	if ok, _, _ := impersonatePipeClient.Call(uintptr(pipe)); ok == 0 {
		return false
	}
	defer func() {
		if win.RevertToSelf() != nil {
			// Never return this thread to the scheduler under a client token.
			os.Exit(1)
		}
	}()
	var token win.Token
	if err := win.OpenThreadToken(win.CurrentThread(), win.TOKEN_QUERY, true, &token); err != nil {
		return false
	}
	defer token.Close()
	user, err := token.GetTokenUser()
	return err == nil && user.User.Sid.Equals(owner)
}

func pipeRead(ctx context.Context, pipe win.Handle, buf []byte) (int, error) {
	var pin runtime.Pinner
	pin.Pin(&buf[0])
	defer pin.Unpin()
	n, err := pipeIO(ctx, pipe, func(ov *win.Overlapped) (uint32, error) {
		var n uint32
		err := win.ReadFile(pipe, buf, &n, ov)
		return n, err
	})
	return int(n), err
}

func pipeWrite(ctx context.Context, pipe win.Handle, buf []byte) error {
	var pin runtime.Pinner
	pin.Pin(&buf[0])
	defer pin.Unpin()
	n, err := pipeIO(ctx, pipe, func(ov *win.Overlapped) (uint32, error) {
		var n uint32
		err := win.WriteFile(pipe, buf, &n, ov)
		return n, err
	})
	if err == nil && n != uint32(len(buf)) {
		return io.ErrShortWrite
	}
	return err
}

func pipeIO(ctx context.Context, pipe win.Handle, start func(*win.Overlapped) (uint32, error)) (uint32, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	event, err := win.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		return 0, err
	}
	defer win.CloseHandle(event)
	ov := &win.Overlapped{HEvent: event}
	var pin runtime.Pinner
	pin.Pin(ov)
	defer pin.Unpin()
	n, err := start(ov)
	if errors.Is(err, win.ERROR_IO_PENDING) {
		stopped := make(chan struct{})
		stop := context.AfterFunc(ctx, func() {
			defer close(stopped)
			_ = win.CancelIoEx(pipe, ov)
		})
		// CancelIoEx does not wait for completion; do not release/reuse the
		// operation, handle or buffer until the kernel and callback are done.
		err = win.GetOverlappedResult(pipe, ov, &n, true)
		if !stop() {
			<-stopped
		}
	}
	if ctx.Err() != nil {
		return 0, ctx.Err()
	}
	return n, err
}
