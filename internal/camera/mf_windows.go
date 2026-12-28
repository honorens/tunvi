package camera

import (
	"fmt"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	ole32 = windows.NewLazySystemDLL("ole32.dll")
	mf    = windows.NewLazySystemDLL("mf.dll")
	mfp   = windows.NewLazySystemDLL("mfplat.dll")
	mfrw  = windows.NewLazySystemDLL("mfreadwrite.dll")

	coInitializeEx = ole32.NewProc("CoInitializeEx")
	coUninitialize = ole32.NewProc("CoUninitialize")
	coTaskMemAlloc = ole32.NewProc("CoTaskMemAlloc")
	coTaskMemFree  = ole32.NewProc("CoTaskMemFree")

	mfStartup            = mfp.NewProc("MFStartup")
	mfShutdown           = mfp.NewProc("MFShutdown")
	mfCreateAttributes   = mfp.NewProc("MFCreateAttributes")
	mfCreateMediaType    = mfp.NewProc("MFCreateMediaType")
	mfEnumDeviceSources  = mf.NewProc("MFEnumDeviceSources")
	mfCreateSourceReader = mfrw.NewProc("MFCreateSourceReaderFromMediaSource")
)

func loadMediaFoundation() error {
	for _, p := range []*windows.LazyProc{
		coInitializeEx, coUninitialize, coTaskMemAlloc, coTaskMemFree,
		mfStartup, mfShutdown, mfCreateAttributes, mfCreateMediaType,
		mfEnumDeviceSources, mfCreateSourceReader,
	} {
		if err := p.Find(); err != nil {
			return fmt.Errorf("%w: %v", ErrUnavailable, err)
		}
	}
	return nil
}

type mfHRESULT uint32

const (
	mfNoMoreTypes = mfHRESULT(0xc00d36b9)
	hrNoInterface = 0x80004002
	hrBadPointer  = 0x80004003
)

func (hr mfHRESULT) failed() bool { return int32(hr) < 0 }

func (hr mfHRESULT) err(op string) error {
	if !hr.failed() {
		return nil
	}
	kind := ErrUnavailable
	switch hr {
	case 0x80070005, // E_ACCESSDENIED
		0x80070312, // HRESULT_FROM_WIN32(ERROR_ACCESS_DISABLED_NO_SAFER_UI_BY_POLICY)
		0x800704ec, // HRESULT_FROM_WIN32(ERROR_ACCESS_DISABLED_BY_POLICY)
		0xc00d3701: // MF_E_UNAUTHORIZED
		kind = ErrPermission
	}
	return fmt.Errorf("%w: %s (HRESULT 0x%08X)", kind, op, uint32(hr))
}

// The slot numbers below include the three inherited IUnknown methods, then
// any other base interface methods in their Windows SDK declaration order.
const (
	comQueryInterface = 0
	comAddRef         = 1
	comRelease        = 2

	attrGetU32     = 7
	attrGetU64     = 8
	attrGetGUID    = 10
	attrSetU32     = 21
	attrSetU64     = 22
	attrSetGUID    = 24
	attrSetUnknown = 27

	activateObject   = 33
	activateShutdown = 34

	readerSelectStream = 4
	readerNativeType   = 5
	readerCurrentType  = 6
	readerSetType      = 7
	readerRead         = 9

	sampleContiguousBuffer = 41
	bufferLock             = 3
	bufferUnlock           = 4
	buffer2DUnlock         = 4
	buffer2DLockSize       = 10
	eventGetType           = 33
	eventGetStatus         = 35
)

var (
	iidUnknown      = mfGUID(0, 0, 0, [8]byte{0xc0, 0, 0, 0, 0, 0, 0, 0x46})
	iidMediaSource  = mfGUID(0x279a808d, 0xaec7, 0x40c8, [8]byte{0x9c, 0x6b, 0xa6, 0xb4, 0x92, 0xc7, 0x8a, 0x66})
	iidReadCallback = mfGUID(0xdeec8d99, 0xfa1d, 0x4d82, [8]byte{0x84, 0xc2, 0x2c, 0x89, 0x69, 0x94, 0x48, 0x67})
	iidBuffer2D     = mfGUID(0x33ae5ea6, 0x4316, 0x436f, [8]byte{0x8d, 0xdd, 0xd7, 0x3d, 0x22, 0xf8, 0x29, 0xec})

	attrSourceType = mfGUID(0xc60ac5fe, 0x252a, 0x478f, [8]byte{0xa0, 0xef, 0xbc, 0x8f, 0xa5, 0xf7, 0xca, 0xd3})
	sourceVideo    = mfGUID(0x8ac3587a, 0x4ae7, 0x42d8, [8]byte{0x99, 0xe0, 0x0a, 0x60, 0x13, 0xee, 0xf9, 0x0f})
	attrCallback   = mfGUID(0x1e3dbeac, 0xbb43, 0x4c35, [8]byte{0xb5, 0x07, 0xcd, 0x64, 0x44, 0x64, 0xc9, 0x65})
	attrVideoProc  = mfGUID(0xfb394f3d, 0xccf1, 0x42ee, [8]byte{0xbb, 0xb3, 0xf9, 0xb8, 0x45, 0xd5, 0x68, 0x1d})
	attrDisconnect = mfGUID(0x56b67165, 0x219e, 0x456d, [8]byte{0xa2, 0x2e, 0x2d, 0x30, 0x04, 0xc7, 0xfe, 0x56})

	attrMajorType = mfGUID(0x48eba18e, 0xf8c9, 0x4687, [8]byte{0xbf, 0x11, 0x0a, 0x74, 0xc9, 0xf9, 0x6a, 0x8f})
	attrSubtype   = mfGUID(0xf7e34c9a, 0x42e8, 0x4714, [8]byte{0xb7, 0x4b, 0xcb, 0x29, 0xd7, 0x2c, 0x35, 0xe5})
	attrFrameSize = mfGUID(0x1652c33d, 0xd6b2, 0x4012, [8]byte{0xb8, 0x34, 0x72, 0x03, 0x08, 0x49, 0xa3, 0x7d})
	attrFrameRate = mfGUID(0xc459a2e8, 0x3d2c, 0x4e44, [8]byte{0xb1, 0x32, 0xfe, 0xe5, 0x15, 0x6c, 0x7b, 0xb0})
	attrStride    = mfGUID(0x644b4e48, 0x1e02, 0x4516, [8]byte{0xb0, 0xeb, 0xc0, 0x1c, 0xa9, 0xd4, 0x9a, 0xc6})
	attrRotation  = mfGUID(0xc380465d, 0x2271, 0x428c, [8]byte{0x9b, 0x83, 0xec, 0xea, 0x3b, 0x4a, 0x85, 0xc1})
	mediaVideo    = mfFormat(0x73646976) // "vids"
	formatNV12    = mfFormat(0x3231564e) // "NV12"
	formatYUY2    = mfFormat(0x32595559) // "YUY2"
	formatUYVY    = mfFormat(0x59565955) // "UYVY"
	formatRGB32   = mfFormat(22)         // D3DFMT_X8R8G8B8
)

func mfGUID(a uint32, b, c uint16, d [8]byte) windows.GUID {
	return windows.GUID{Data1: a, Data2: b, Data3: c, Data4: d}
}

func mfFormat(code uint32) windows.GUID {
	return mfGUID(code, 0, 0x10, [8]byte{0x80, 0, 0, 0xaa, 0, 0x38, 0x9b, 0x71})
}

type mfObject struct{ vtable *[64]uintptr }

//go:uintptrescapes
func (obj *mfObject) call(slot int, args ...uintptr) mfHRESULT {
	var argv [7]uintptr // This plus at most six explicit arguments.
	argv[0] = uintptr(unsafe.Pointer(obj))
	copy(argv[1:], args)
	r, _, _ := syscall.SyscallN(obj.vtable[slot], argv[:1+len(args)]...)
	return mfHRESULT(r)
}

func (obj *mfObject) release() {
	if obj != nil {
		obj.call(comRelease)
	}
}

func (obj *mfObject) u32(key *windows.GUID) (uint32, bool) {
	var v uint32
	hr := obj.call(attrGetU32, uintptr(unsafe.Pointer(key)), uintptr(unsafe.Pointer(&v)))
	return v, !hr.failed()
}

func (obj *mfObject) u64(key *windows.GUID) uint64 {
	var v uint64
	obj.call(attrGetU64, uintptr(unsafe.Pointer(key)), uintptr(unsafe.Pointer(&v)))
	return v
}

func (obj *mfObject) guid(key *windows.GUID) windows.GUID {
	var v windows.GUID
	obj.call(attrGetGUID, uintptr(unsafe.Pointer(key)), uintptr(unsafe.Pointer(&v)))
	return v
}

func (obj *mfObject) setGUID(key, value *windows.GUID) mfHRESULT {
	return obj.call(attrSetGUID, uintptr(unsafe.Pointer(key)), uintptr(unsafe.Pointer(value)))
}

func createMFAttributes(capacity uintptr) (*mfObject, error) {
	var attrs *mfObject
	r, _, _ := mfCreateAttributes.Call(uintptr(unsafe.Pointer(&attrs)), capacity)
	return attrs, mfHRESULT(r).err("create capture attributes")
}

type mfReadResult struct {
	status mfHRESULT
	flags  uint32
	sample *mfObject
}

type mfCallbackState struct {
	refs   uintptr
	closed bool
	result chan mfReadResult
	fault  chan error
}

// The COM object and its vtable are allocated in native memory; native code
// never retains a Go pointer. Go state lives in this table until COM's final
// Release. The mutex also synchronizes queue closure with incoming callbacks.
type mfCallbackObject struct {
	mfObject
	methods [64]uintptr
}

var mfCallbacks = struct {
	sync.Mutex
	state map[*mfObject]*mfCallbackState
}{state: make(map[*mfObject]*mfCallbackState)}

var mfCallbackMethods = sync.OnceValue(func() [6]uintptr {
	return [6]uintptr{
		windows.NewCallback(mfCallbackQuery),
		windows.NewCallback(mfCallbackAddRef),
		windows.NewCallback(mfCallbackRelease),
		windows.NewCallback(mfCallbackRead),
		windows.NewCallback(mfCallbackFlush),
		windows.NewCallback(mfCallbackEvent),
	}
})

func newMFCallback() (*mfObject, *mfCallbackState, error) {
	r, _, _ := coTaskMemAlloc.Call(unsafe.Sizeof(mfCallbackObject{}))
	if r == 0 {
		return nil, nil, fmt.Errorf("%w: allocate capture callback", ErrUnavailable)
	}
	obj := (*mfCallbackObject)(unsafe.Pointer(r))
	obj.vtable = &obj.methods
	methods := mfCallbackMethods()
	copy(obj.methods[:], methods[:])
	state := &mfCallbackState{
		refs:   1,
		result: make(chan mfReadResult, 1),
		fault:  make(chan error, 1),
	}
	mfCallbacks.Lock()
	mfCallbacks.state[&obj.mfObject] = state
	mfCallbacks.Unlock()
	return &obj.mfObject, state, nil
}

func (s *mfCallbackState) stopDelivery() {
	mfCallbacks.Lock()
	s.closed = true
	mfCallbacks.Unlock()
	// No callback can enqueue after closed is set.
	select {
	case result := <-s.result:
		result.sample.release()
	default:
	}
}

func mfCallbackQuery(obj *mfObject, iid *windows.GUID, out **mfObject) uintptr {
	if out == nil {
		return hrBadPointer
	}
	*out = nil
	if iid == nil {
		return hrBadPointer
	}
	if *iid != iidUnknown && *iid != iidReadCallback {
		return hrNoInterface
	}
	mfCallbackAddRef(obj)
	*out = obj
	return 0
}

func mfCallbackAddRef(obj *mfObject) uintptr {
	mfCallbacks.Lock()
	defer mfCallbacks.Unlock()
	s := mfCallbacks.state[obj]
	s.refs++
	return s.refs
}

func mfCallbackRelease(obj *mfObject) uintptr {
	mfCallbacks.Lock()
	s := mfCallbacks.state[obj]
	s.refs--
	refs := s.refs
	if refs == 0 {
		delete(mfCallbacks.state, obj)
	}
	mfCallbacks.Unlock()
	if refs == 0 {
		coTaskMemFree.Call(uintptr(unsafe.Pointer(obj)))
	}
	return refs
}

func mfCallbackRead(obj *mfObject, status, _stream, flags, _timestamp uintptr, sample *mfObject) uintptr {
	if sample != nil {
		sample.call(comAddRef)
	}
	mfCallbacks.Lock()
	if s := mfCallbacks.state[obj]; s != nil && !s.closed {
		select {
		case s.result <- mfReadResult{mfHRESULT(status), uint32(flags), sample}:
			sample = nil // The capture loop owns this reference now.
		default:
		}
	}
	mfCallbacks.Unlock()
	sample.release()
	return 0 // S_OK (status was delivered to the capture loop).
}

func mfCallbackFlush(_ *mfObject, _ uintptr) uintptr { return 0 }

func mfCallbackEvent(obj *mfObject, _ uintptr, event *mfObject) uintptr {
	if event == nil {
		return 0
	}
	var status mfHRESULT
	event.call(eventGetStatus, uintptr(unsafe.Pointer(&status)))
	err := status.err("camera event")
	if err == nil {
		var kind uint32
		event.call(eventGetType, uintptr(unsafe.Pointer(&kind)))
		switch kind {
		case 1: // MEError
			err = fmt.Errorf("%w: camera reported an error", ErrUnavailable)
		case 800: // MEVideoCaptureDeviceRemoved
			err = fmt.Errorf("%w: camera disconnected", ErrUnavailable)
		default:
			return 0
		}
	}
	mfCallbacks.Lock()
	if s := mfCallbacks.state[obj]; s != nil && !s.closed {
		select {
		case s.fault <- err:
		default:
		}
	}
	mfCallbacks.Unlock()
	return 0
}
