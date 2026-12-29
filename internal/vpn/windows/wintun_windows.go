package windows

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"syscall"
	"unsafe"

	win "golang.org/x/sys/windows"
)

const (
	ringCapacity  = 4 << 20
	adapterPrefix = "Tunvi "
)

var opened atomic.Bool

type wintunAPI struct {
	createAdapter, closeAdapter, getAdapterLUID                         uintptr
	startSession, endSession, getReadWaitEvent                          uintptr
	receivePacket, releaseReceivePacket, allocateSendPacket, sendPacket uintptr
}

func resolveWintun(module win.Handle) (wintunAPI, error) {
	var api wintunAPI
	for _, entry := range []struct {
		name string
		addr *uintptr
	}{
		{"WintunCreateAdapter", &api.createAdapter},
		{"WintunCloseAdapter", &api.closeAdapter},
		{"WintunGetAdapterLUID", &api.getAdapterLUID},
		{"WintunStartSession", &api.startSession},
		{"WintunEndSession", &api.endSession},
		{"WintunGetReadWaitEvent", &api.getReadWaitEvent},
		{"WintunReceivePacket", &api.receivePacket},
		{"WintunReleaseReceivePacket", &api.releaseReceivePacket},
		{"WintunAllocateSendPacket", &api.allocateSendPacket},
		{"WintunSendPacket", &api.sendPacket},
	} {
		addr, err := win.GetProcAddress(module, entry.name)
		if err != nil {
			return wintunAPI{}, fmt.Errorf("resolve %s: %w", entry.name, err)
		}
		*entry.addr = addr
	}
	return api, nil
}

type wintunRing struct {
	api              wintunAPI
	module, read     win.Handle
	adapter, session uintptr
	guid             win.GUID
}

// Open creates a fresh Tunvi adapter and one packet ring. Only the installed
// privileged service may call it; this function never requests elevation.
// It never borrows an existing adapter or changes addresses, routes or DNS.
// Wintun may install its signed driver if needed.
func Open() (_ *Session, err error) {
	if !opened.CompareAndSwap(false, true) {
		return nil, ErrBusy
	}
	r := &wintunRing{}
	defer func() {
		if err != nil {
			err = errors.Join(err, r.close())
		}
	}()
	r.module, err = loadWintun()
	if err != nil {
		return nil, err
	}
	r.api, err = resolveWintun(r.module)
	if err != nil {
		return nil, err
	}
	id, err := win.GenerateGUID()
	if err != nil {
		return nil, fmt.Errorf("generate Wintun adapter name: %w", err)
	}
	name := win.StringToUTF16Ptr(adapterPrefix + id.String())
	kind := win.StringToUTF16Ptr("Tunvi")
	handle, _, callErr := syscall.SyscallN(r.api.createAdapter, uintptr(unsafe.Pointer(name)), uintptr(unsafe.Pointer(kind)), 0)
	if handle == 0 {
		return nil, wintunError("create adapter", callErr)
	}
	r.adapter = handle
	var luid uint64
	syscall.SyscallN(r.api.getAdapterLUID, r.adapter, uintptr(unsafe.Pointer(&luid)))
	if luid == 0 {
		return nil, errors.New("Wintun returned no adapter LUID")
	}
	r.guid, err = interfaceGUID(luid)
	if err != nil {
		return nil, fmt.Errorf("identify newly created Wintun adapter: %w", err)
	}
	handle, _, callErr = syscall.SyscallN(r.api.startSession, r.adapter, ringCapacity)
	if handle == 0 {
		return nil, wintunError("start packet session", callErr)
	}
	r.session = handle
	handle, _, callErr = syscall.SyscallN(r.api.getReadWaitEvent, r.session)
	if handle == 0 || win.Handle(handle) == win.InvalidHandle {
		return nil, wintunError("get read event", callErr)
	}
	r.read = win.Handle(handle)
	return newSession(r, luid), nil
}

func wintunError(op string, err syscall.Errno) error {
	if err == 0 {
		err = win.ERROR_GEN_FAILURE
	}
	return fmt.Errorf("Wintun %s: %w", op, err)
}

// packetAddress converts an ABI result into a pointer to non-Go memory.
func packetAddress(addr uintptr) unsafe.Pointer {
	return *(*unsafe.Pointer)(unsafe.Pointer(&addr))
}

func (r *wintunRing) receive() (receivedPacket, error) {
	var size uint32
	addr, _, err := syscall.SyscallN(r.api.receivePacket, r.session, uintptr(unsafe.Pointer(&size)))
	if addr == 0 {
		if err == win.ERROR_NO_MORE_ITEMS {
			return receivedPacket{}, ErrWouldBlock
		}
		return receivedPacket{}, wintunError("receive packet", err)
	}
	return receivedPacket{packetAddress(addr), size}, nil
}

func (r *wintunRing) release(p receivedPacket) {
	syscall.SyscallN(r.api.releaseReceivePacket, r.session, uintptr(p.address))
}

func (r *wintunRing) send(packet []byte) error {
	addr, _, err := syscall.SyscallN(r.api.allocateSendPacket, r.session, uintptr(len(packet)))
	if addr == 0 {
		if err == win.ERROR_BUFFER_OVERFLOW {
			return ErrWouldBlock
		}
		return wintunError("allocate send packet", err)
	}
	copy(unsafe.Slice((*byte)(packetAddress(addr)), len(packet)), packet)
	syscall.SyscallN(r.api.sendPacket, r.session, addr)
	return nil
}

func (r *wintunRing) wait(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	event, err := win.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		return fmt.Errorf("create Wintun wait cancellation event: %w", err)
	}
	defer win.CloseHandle(event)
	signaled := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		defer close(signaled)
		win.SetEvent(event)
	})
	defer func() {
		if !stop() {
			<-signaled // The callback must finish before its handle is closed.
		}
	}()
	handles := []win.Handle{event, r.read}
	for {
		// A finite timeout also covers an unexpected SetEvent failure.
		result, err := win.WaitForMultipleObjects(handles, false, 250)
		if err != nil {
			return fmt.Errorf("wait for Wintun packet: %w", err)
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		switch result {
		case win.WAIT_OBJECT_0 + 1:
			return nil
		case uint32(win.WAIT_TIMEOUT):
			continue
		default:
			return fmt.Errorf("unexpected Wintun wait result: %d", result)
		}
	}
}

func (r *wintunRing) close() (err error) {
	if r.session != 0 {
		syscall.SyscallN(r.api.endSession, r.session)
	}
	if r.adapter != 0 {
		syscall.SyscallN(r.api.closeAdapter, r.adapter)
		err = confirmAdapterRemoved(r.guid)
	}
	if r.module != 0 {
		if unloadErr := win.FreeLibrary(r.module); unloadErr != nil {
			err = errors.Join(err, fmt.Errorf("unload Wintun: %w", unloadErr))
		}
	}
	if err == nil {
		opened.Store(false)
	}
	return err
}
