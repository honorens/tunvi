package main

/*
#include "vpn_jni_android.h"
*/
import "C"

import (
	"context"
	"errors"
	"io"
	"net"
	"net/netip"
	"os"
	"runtime"
	"sync"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/unix"

	"github.com/honorens/tunvi/internal/vpn/engine"
	"github.com/honorens/tunvi/internal/vpn/probe"
	"github.com/honorens/tunvi/internal/vpn/profile"
)

var androidVPN struct {
	sync.Mutex
	run *androidTunnel
}

type androidTunnel struct {
	ctx     context.Context
	cancel  context.CancelFunc
	done    chan struct{}
	packets androidPackets
	dns     netip.AddrPort
	vm      *C.JavaVM
	javaMu  sync.RWMutex
	service C.jobject
}

type androidPackets struct {
	file  *os.File
	probe probe.DNS
}

func (a *androidPackets) ReadPacket(packet []byte) (int, error) {
	n, err := a.file.Read(packet)
	if err == nil {
		a.probe.Outgoing(packet[:n])
	}
	return n, err
}

func (a *androidPackets) WritePacket(packet []byte) error {
	a.probe.Incoming(packet)
	n, err := a.file.Write(packet)
	if err == nil && n != len(packet) {
		return io.ErrShortWrite
	}
	return err
}

func (a *androidPackets) Close() error { return a.file.Close() }

func androidString(env *C.JNIEnv, value C.jstring, limit int) string {
	if value == 0 {
		return ""
	}
	n := int(C.tunviVPNStringLength(env, value))
	if n <= 0 || n > limit {
		return ""
	}
	buf := C.tunviVPNStringChars(env, value)
	if buf == nil {
		return ""
	}
	defer C.tunviVPNReleaseStringChars(env, value, buf)
	return string(utf16.Decode(unsafe.Slice((*uint16)(unsafe.Pointer(buf)), n)))
}

//export tunviAndroidStart
func tunviAndroidStart(env *C.JNIEnv, link, endpoint, dns C.jstring, fd C.jint, service C.jobject) C.int {
	if fd < 0 {
		return 1
	}
	if err := unix.SetNonblock(int(fd), true); err != nil {
		_ = unix.Close(int(fd))
		return 1
	}
	file := os.NewFile(uintptr(fd), "Tunvi VPN packet interface")
	if file == nil {
		_ = unix.Close(int(fd))
		return 1
	}
	p, parseErr := profile.Parse(androidString(env, link, profile.MaxLinkBytes))
	peer, endpointErr := netip.ParseAddr(androidString(env, endpoint, 15))
	resolver, dnsErr := netip.ParseAddr(androidString(env, dns, 15))
	vm := C.tunviVPNJavaVM(env)
	if parseErr != nil || endpointErr != nil || dnsErr != nil || vm == nil || service == 0 ||
		!resolver.Is4() || !resolver.IsGlobalUnicast() {
		_ = file.Close()
		return 1
	}

	androidVPN.Lock()
	if androidVPN.run != nil {
		androidVPN.Unlock()
		_ = file.Close()
		return 1
	}
	object := C.tunviVPNRetain(env, service)
	if object == 0 {
		androidVPN.Unlock()
		_ = file.Close()
		return 1
	}
	ctx, cancel := context.WithCancel(context.Background())
	run := &androidTunnel{
		ctx: ctx, cancel: cancel, done: make(chan struct{}),
		packets: androidPackets{file: file}, dns: netip.AddrPortFrom(resolver, 53),
		vm: vm, service: object,
	}
	androidVPN.run = run
	androidVPN.Unlock()

	// Publish the cancellation handle before asking whether Java still owns
	// this attempt. A stop before publication is then seen here, while a
	// stop after publication can cancel and join the run.
	attempt := C.tunviVPNAttemptId(env, service)
	if attempt == 0 || ctx.Err() != nil {
		_ = file.Close()
		run.finish()
		return 1
	}

	e, err := engine.Start(ctx, engine.Options{
		Profile: p, Endpoint: peer, Packets: &run.packets, MTU: 1280,
		Protect: func(_, _ string, fd uintptr) error { return run.configureSocket(fd, false) },
	})
	if err != nil {
		run.finish()
		return 1
	}
	go func() {
		<-e.Done()
		if ctx.Err() == nil {
			// Report spontaneous engine failure immediately, not on the
			// next health check. Java rejects callbacks from an old attempt.
			runtime.LockOSThread()
			C.tunviVPNReportFailure(run.vm, run.service, attempt)
			runtime.UnlockOSThread()
		}
		run.finish()
	}()
	// Android may not publish the VPN Network immediately after establish().
	// Retry within the service's startup window, including on slow route
	// publication. Every retry is VPN-bound; no default-network fallback.
	startup, stopStartup := context.WithTimeout(ctx, 20*time.Second)
	defer stopStartup()
	for startup.Err() == nil {
		if run.probe(startup) && ctx.Err() == nil {
			return 0
		}
		select {
		case <-startup.Done():
		case <-time.After(500 * time.Millisecond):
		}
	}
	aborted := ctx.Err() != nil
	cancel()
	<-run.done
	if aborted {
		return 1
	}
	return 2
}

func (r *androidTunnel) configureSocket(fd uintptr, probing bool) error {
	r.javaMu.RLock()
	defer r.javaMu.RUnlock()
	if r.ctx.Err() != nil || r.service == 0 {
		return errors.New("VPN session closed")
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	var mode C.int
	if probing {
		mode = 1
	}
	if C.tunviVPNConfigureSocket(r.vm, r.service, C.int(fd), mode) == 0 {
		return errors.New("VPN socket binding failed")
	}
	return nil
}

func (r *androidTunnel) finish() {
	r.cancel()
	r.javaMu.Lock()
	runtime.LockOSThread()
	C.tunviVPNRelease(r.vm, r.service)
	runtime.UnlockOSThread()
	r.service = 0
	r.javaMu.Unlock()

	androidVPN.Lock()
	androidVPN.run = nil
	close(r.done)
	androidVPN.Unlock()
}

func (r *androidTunnel) probe(ctx context.Context) bool {
	dial := net.Dialer{Control: func(_, _ string, c syscall.RawConn) error {
		var bindErr error
		if err := c.Control(func(fd uintptr) { bindErr = r.configureSocket(fd, true) }); err != nil {
			return err
		}
		return bindErr
	}}
	return r.packets.probe.Check(ctx, r.dns, func(ctx context.Context, target netip.AddrPort) (net.Conn, error) {
		return dial.DialContext(ctx, "udp4", target.String())
	}) == nil
}

//export tunviAndroidProbe
func tunviAndroidProbe() C.int {
	androidVPN.Lock()
	r := androidVPN.run
	androidVPN.Unlock()
	// One lost datagram is no reason to restart the tunnel. Both attempts fit
	// into PROBE_TIMEOUT of the service.
	for range 2 {
		if r != nil && r.probe(r.ctx) {
			return 1
		}
	}
	return 0
}

//export tunviAndroidStop
func tunviAndroidStop() {
	androidVPN.Lock()
	r := androidVPN.run
	androidVPN.Unlock()
	if r != nil {
		r.cancel()
		<-r.done
	}
}
