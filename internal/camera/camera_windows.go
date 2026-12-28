package camera

import (
	"context"
	"errors"
	"fmt"
	"image"
	"runtime"
	"sort"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	mfFirstVideoStream = 0xfffffffc
	mfAllStreams       = 0xfffffffe
	mfCurrentTypeIndex = 0xffffffff
	mfReadErrorOrEnd   = 0x01 | 0x02
	mfReadTypeChanged  = 0x10 | 0x20

	previewInterval = 100 * time.Millisecond
	cameraTimeout   = 8 * time.Second
)

// A restart waits for the previous reader and media source to release the
// hardware, rather than opening another session against the same camera.
var cameraSession = make(chan struct{}, 1)

// LiveWindows captures the first usable Media Foundation video source. Win32
// desktop capture does not display an authorization prompt for either value of
// request: the user controls it through Windows Camera privacy settings.
func LiveWindows(ctx context.Context, _ bool, emit func(*image.Gray)) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case cameraSession <- struct{}{}:
		defer func() { <-cameraSession }()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	// Windows amd64 and arm64 both pass the 64-bit callback timestamp in a
	// single argument slot, as well as UINT64 IMFAttributes values.
	if unsafe.Sizeof(uintptr(0)) != 8 {
		return ErrUnavailable
	}
	if err := loadMediaFoundation(); err != nil {
		return err
	}

	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	r, _, _ := coInitializeEx.Call(0, 0) // COINIT_MULTITHREADED
	if err := mfHRESULT(r).err("initialize camera COM apartment"); err != nil {
		return err
	}
	defer coUninitialize.Call()
	r, _, _ = mfStartup.Call(0x00020070, 0) // MF_VERSION, MFSTARTUP_FULL
	if err := mfHRESULT(r).err("start Media Foundation"); err != nil {
		return err
	}
	defer mfShutdown.Call()

	attrs, err := createMFAttributes(1)
	if err != nil {
		return err
	}
	defer attrs.release()
	if err := attrs.setGUID(&attrSourceType, &sourceVideo).err("select video devices"); err != nil {
		return err
	}
	var list **mfObject
	var count uint32
	r, _, _ = mfEnumDeviceSources.Call(
		uintptr(unsafe.Pointer(attrs)), uintptr(unsafe.Pointer(&list)), uintptr(unsafe.Pointer(&count)))
	if err := mfHRESULT(r).err("enumerate cameras"); err != nil {
		return err
	}
	if list != nil {
		defer coTaskMemFree.Call(uintptr(unsafe.Pointer(list)))
	}
	if list == nil || count == 0 {
		return fmt.Errorf("%w: no video capture devices found", ErrUnavailable)
	}
	devices := unsafe.Slice(list, int(count))
	defer func() {
		for _, device := range devices {
			device.release()
		}
	}()
	lastErr := ErrUnavailable
	for _, device := range devices {
		if err := ctx.Err(); err != nil {
			return err
		}
		if device == nil {
			continue
		}
		started, err := captureDevice(ctx, device, emit)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if started {
			return err
		}
		if !errors.Is(lastErr, ErrPermission) || errors.Is(err, ErrPermission) {
			lastErr = err
		}
	}
	return lastErr
}

func captureDevice(ctx context.Context, device *mfObject, emit func(*image.Gray)) (bool, error) {
	var source *mfObject
	hr := device.call(activateObject, uintptr(unsafe.Pointer(&iidMediaSource)), uintptr(unsafe.Pointer(&source)))
	if err := hr.err("open camera"); err != nil {
		return false, err
	}
	defer source.release()
	defer device.call(activateShutdown)

	callback, state, err := newMFCallback()
	if err != nil {
		return false, err
	}
	defer callback.release()
	attrs, err := createMFAttributes(3)
	if err != nil {
		return false, err
	}
	defer attrs.release()
	if err := attrs.call(attrSetUnknown, uintptr(unsafe.Pointer(&attrCallback)), uintptr(unsafe.Pointer(callback))).err("set camera callback"); err != nil {
		return false, err
	}
	if err := attrs.call(attrSetU32, uintptr(unsafe.Pointer(&attrVideoProc)), 1).err("enable camera format conversion"); err != nil {
		return false, err
	}
	// The activation object owns shutdown, including reader-creation failure.
	if err := attrs.call(attrSetU32, uintptr(unsafe.Pointer(&attrDisconnect)), 1).err("configure camera shutdown"); err != nil {
		return false, err
	}
	var reader *mfObject
	r, _, _ := mfCreateSourceReader.Call(
		uintptr(unsafe.Pointer(source)), uintptr(unsafe.Pointer(attrs)), uintptr(unsafe.Pointer(&reader)))
	if err := mfHRESULT(r).err("create camera reader"); err != nil {
		return false, err
	}
	defer reader.release()
	defer state.stopDelivery()
	if err := reader.call(readerSelectStream, mfAllStreams, 0).err("deselect camera streams"); err != nil {
		return false, err
	}
	if err := reader.call(readerSelectStream, mfFirstVideoStream, 1).err("select camera video stream"); err != nil {
		return false, err
	}
	layout, err := setCameraMode(ctx, reader)
	if err != nil {
		return false, err
	}
	return captureFrames(ctx, reader, state, layout, emit)
}

type cameraMode struct {
	mediaType  *mfObject
	size, rate uint64
	format     windows.GUID
	score      int
}

func setCameraMode(ctx context.Context, reader *mfObject) (cameraLayout, error) {
	var modes []cameraMode
	defer func() {
		for _, mode := range modes {
			mode.mediaType.release()
		}
	}()
	for index := uint32(0); ; index++ {
		if err := ctx.Err(); err != nil {
			return cameraLayout{}, err
		}
		var mediaType *mfObject
		hr := reader.call(readerNativeType, mfFirstVideoStream, uintptr(index), uintptr(unsafe.Pointer(&mediaType)))
		if hr == mfNoMoreTypes {
			break
		}
		if err := hr.err("enumerate camera formats"); err != nil {
			return cameraLayout{}, err
		}
		size := mediaType.u64(&attrFrameSize)
		width, height := cameraDimensions(size)
		if !validCameraSize(width, height) {
			mediaType.release()
			continue
		}
		rate := mediaType.u64(&attrFrameRate)
		format := mediaType.guid(&attrSubtype)
		score := cameraModeScore(width, height, rate, format)
		modes = append(modes, cameraMode{mediaType, size, rate, format, score})
	}
	sort.SliceStable(modes, func(i, j int) bool { return modes[i].score < modes[j].score })
	for _, mode := range modes {
		if err := ctx.Err(); err != nil {
			return cameraLayout{}, err
		}
		err := reader.call(readerSetType, mfFirstVideoStream, 0, uintptr(unsafe.Pointer(mode.mediaType))).err("select native camera format")
		if err == nil && cameraPixelStep(mode.format) == 0 {
			// For compressed native modes, let Media Foundation decode and
			// convert to software RGB32 at the selected size and cadence.
			err = setRGBOutput(reader, mode.size, mode.rate)
		}
		if err == nil {
			var layout cameraLayout
			layout, err = currentCameraLayout(reader)
			if err == nil {
				return layout, nil
			}
		}
		if errors.Is(err, ErrPermission) {
			return cameraLayout{}, err
		}
	}
	// Some readers only negotiate from a partial type. Let the reader pick the
	// size/rate itself as a last resort.
	if err := ctx.Err(); err != nil {
		return cameraLayout{}, err
	}
	if err := setRGBOutput(reader, 0, 0); err != nil {
		return cameraLayout{}, err
	}
	return currentCameraLayout(reader)
}

func setRGBOutput(reader *mfObject, size, rate uint64) error {
	var output *mfObject
	r, _, _ := mfCreateMediaType.Call(uintptr(unsafe.Pointer(&output)))
	if err := mfHRESULT(r).err("create camera RGB format"); err != nil {
		return err
	}
	defer output.release()
	if err := output.setGUID(&attrMajorType, &mediaVideo).err("set camera output type"); err != nil {
		return err
	}
	if err := output.setGUID(&attrSubtype, &formatRGB32).err("set camera RGB format"); err != nil {
		return err
	}
	if size != 0 {
		if err := output.call(attrSetU64, uintptr(unsafe.Pointer(&attrFrameSize)), uintptr(size)).err("set camera frame size"); err != nil {
			return err
		}
	}
	if uint32(rate>>32) != 0 && uint32(rate) != 0 {
		if err := output.call(attrSetU64, uintptr(unsafe.Pointer(&attrFrameRate)), uintptr(rate)).err("set camera frame rate"); err != nil {
			return err
		}
	}
	return reader.call(readerSetType, mfFirstVideoStream, 0, uintptr(unsafe.Pointer(output))).err("negotiate camera RGB output")
}

func cameraModeScore(width, height int, rate uint64, format windows.GUID) int {
	long, short := max(width, height), min(width, height)
	score := 2*absCamera(short-720) + absCamera(long-1280)
	if short > 720 || long > 1280 {
		score += short/4 + long/4 // Avoid excess bandwidth when modes are close.
	}
	if num, den := int(rate>>32), int(uint32(rate)); num != 0 && den != 0 {
		fps := num / den
		score += min(absCamera(fps-15), 90)
		if fps < 10 {
			score += 600
		}
	} else {
		score += 40
	}
	if cameraPixelStep(format) == 0 {
		score += 50
	}
	return score
}

func absCamera(n int) int {
	if n < 0 {
		return -n
	}
	return n
}

func cameraDimensions(size uint64) (int, int) {
	return int(size >> 32), int(uint32(size))
}

func validCameraSize(width, height int) bool {
	return width > 0 && height > 0 && width <= 8192 && height <= 8192 && width*height <= 16<<20
}

// Number of bytes between successive pixels' luminance or BGR values.
func cameraPixelStep(format windows.GUID) int {
	switch format {
	case formatNV12:
		return 1
	case formatYUY2, formatUYVY:
		return 2
	case formatRGB32:
		return 4
	default:
		return 0
	}
}

type cameraLayout struct {
	width, height int
	stride        int
	format        windows.GUID
	rotation      uint32
}

func currentCameraLayout(reader *mfObject) (cameraLayout, error) {
	var mediaType *mfObject
	hr := reader.call(readerCurrentType, mfFirstVideoStream, uintptr(unsafe.Pointer(&mediaType)))
	if err := hr.err("get camera output format"); err != nil {
		return cameraLayout{}, err
	}
	defer mediaType.release()
	width, height := cameraDimensions(mediaType.u64(&attrFrameSize))
	format := mediaType.guid(&attrSubtype)
	step := cameraPixelStep(format)
	if !validCameraSize(width, height) || step == 0 {
		return cameraLayout{}, fmt.Errorf("%w: unsupported camera output format", ErrUnavailable)
	}
	rawStride, _ := mediaType.u32(&attrStride)
	stride := int(int32(rawStride))
	if stride == 0 {
		stride = width * step
		if format == formatRGB32 {
			stride = -stride // Contiguous RGB32 uses bottom-up DIB order by default.
		}
	}
	rotation, hasRotation := mediaType.u32(&attrRotation)
	if !hasRotation {
		var nativeType *mfObject
		if hr := reader.call(readerNativeType, mfFirstVideoStream, mfCurrentTypeIndex, uintptr(unsafe.Pointer(&nativeType))); !hr.failed() {
			rotation, _ = nativeType.u32(&attrRotation)
			nativeType.release()
		}
	}
	return cameraLayout{width, height, stride, format, rotation}, nil
}

func captureFrames(ctx context.Context, reader *mfObject, state *mfCallbackState, layout cameraLayout, emit func(*image.Gray)) (bool, error) {
	var next time.Time
	started := false
	timer := time.NewTimer(cameraTimeout)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return started, ctx.Err()
		case err := <-state.fault:
			return started, err
		case <-timer.C:
			return started, fmt.Errorf("%w: camera stopped supplying frames", ErrUnavailable)
		default:
		}
		// Asynchronous ReadSample requires null output arguments. Keep one
		// request in flight so there is never a queue of stale preview frames.
		if err := reader.call(readerRead, mfFirstVideoStream, 0, 0, 0, 0, 0).err("read camera frame"); err != nil {
			return started, err
		}
		var result mfReadResult
		select {
		case <-ctx.Done():
			return started, ctx.Err()
		case err := <-state.fault:
			return started, err
		case <-timer.C:
			return started, fmt.Errorf("%w: camera stopped supplying frames", ErrUnavailable)
		case result = <-state.result:
		}
		if err := result.status.err("capture camera frame"); err != nil {
			result.sample.release()
			return started, err
		}
		if result.flags&mfReadErrorOrEnd != 0 {
			result.sample.release()
			return started, fmt.Errorf("%w: camera stream ended", ErrUnavailable)
		}
		if result.flags&mfReadTypeChanged != 0 {
			var err error
			layout, err = currentCameraLayout(reader)
			if err != nil {
				result.sample.release()
				return started, err
			}
		}
		if result.sample == nil {
			continue // Stream tick or type change without a sample.
		}
		now := time.Now()
		if now.Before(next) {
			result.sample.release()
			continue
		}
		frame, err := copyCameraSample(result.sample, layout)
		result.sample.release()
		if err != nil {
			return started, err
		}
		if err := ctx.Err(); err != nil {
			return started, err
		}
		if next.IsZero() {
			next = now.Add(previewInterval)
		} else {
			// Keep the cadence across producer jitter without accumulating
			// credit after slow frames or trying to catch up with a burst.
			next = now.Add(previewInterval - now.Sub(next)%previewInterval)
		}
		started = true
		timer.Reset(cameraTimeout)
		emit(frame)
	}
}

func copyCameraSample(sample *mfObject, layout cameraLayout) (*image.Gray, error) {
	var buffer *mfObject
	if err := sample.call(sampleContiguousBuffer, uintptr(unsafe.Pointer(&buffer))).err("get camera frame buffer"); err != nil {
		return nil, err
	}
	defer buffer.release()
	var surface *mfObject
	hr := buffer.call(comQueryInterface, uintptr(unsafe.Pointer(&iidBuffer2D)), uintptr(unsafe.Pointer(&surface)))
	if !hr.failed() {
		defer surface.release()
		var row0, start *byte
		var pitch int32
		var length uint32
		hr := surface.call(buffer2DLockSize, 1, /* MF2DBuffer_LockFlags_Read */
			uintptr(unsafe.Pointer(&row0)), uintptr(unsafe.Pointer(&pitch)),
			uintptr(unsafe.Pointer(&start)), uintptr(unsafe.Pointer(&length)))
		if !hr.failed() {
			defer surface.call(buffer2DUnlock)
			if start == nil || row0 == nil || uintptr(unsafe.Pointer(row0))-uintptr(unsafe.Pointer(start)) > uintptr(length) {
				return nil, fmt.Errorf("%w: invalid camera surface bounds", ErrUnavailable)
			}
			offset := int(uintptr(unsafe.Pointer(row0)) - uintptr(unsafe.Pointer(start)))
			return layout.copyLuma(unsafe.Slice(start, int(length)), offset, int(pitch))
		}
	}
	var start *byte
	var length uint32
	hr = buffer.call(bufferLock, uintptr(unsafe.Pointer(&start)), 0, uintptr(unsafe.Pointer(&length)))
	if err := hr.err("lock camera frame buffer"); err != nil {
		return nil, err
	}
	defer buffer.call(bufferUnlock)
	if start == nil || length == 0 {
		return nil, fmt.Errorf("%w: empty camera frame buffer", ErrUnavailable)
	}
	offset := 0
	if layout.stride < 0 {
		offset = -layout.stride * (layout.height - 1)
	}
	return layout.copyLuma(unsafe.Slice(start, int(length)), offset, layout.stride)
}

func (layout cameraLayout) copyLuma(src []byte, offset, pitch int) (*image.Gray, error) {
	step := cameraPixelStep(layout.format)
	rowBytes := layout.width * step
	lastRow := offset + pitch*(layout.height-1)
	if absCamera(pitch) < rowBytes || min(offset, lastRow) < 0 || max(offset, lastRow)+rowBytes > len(src) {
		return nil, fmt.Errorf("%w: invalid camera frame stride or length", ErrUnavailable)
	}
	w, h := layout.width, layout.height
	if layout.rotation == 90 || layout.rotation == 270 {
		w, h = h, w
	}
	// Do not upscale small cameras. Limit larger fallback modes before
	// allocating an owned frame for the viewfinder and QR reader.
	if long, short := max(w, h), min(w, h); long > 1280 || short > 720 {
		if long*720 < short*1280 {
			w, h = max(1, w*720/short), max(1, h*720/short)
		} else {
			w, h = max(1, w*1280/long), max(1, h*1280/long)
		}
	}
	out := image.NewGray(image.Rect(0, 0, w, h))
	xExtent, yExtent := layout.width, layout.height
	if layout.rotation == 90 || layout.rotation == 270 {
		xExtent, yExtent = yExtent, xExtent
	}
	for y := range h {
		v := y
		if h != yExtent {
			v = y * yExtent / h
		}
		dst := out.Pix[y*out.Stride : y*out.Stride+w]
		for x := range dst {
			u := x
			if w != xExtent {
				u = x * xExtent / w
			}
			sx, sy := u, v
			// MF's 90° metadata describes counterclockwise rotation already
			// present in the input; correct it by rotating clockwise.
			switch layout.rotation {
			case 90:
				sx, sy = v, layout.height-1-u
			case 180:
				sx, sy = layout.width-1-u, layout.height-1-v
			case 270:
				sx, sy = layout.width-1-v, u
			}
			i := offset + sy*pitch + sx*step
			switch layout.format {
			case formatRGB32:
				b, g, r := int(src[i]), int(src[i+1]), int(src[i+2])
				dst[x] = byte((77*r + 150*g + 29*b + 128) >> 8)
			case formatUYVY:
				dst[x] = src[i+1]
			default:
				dst[x] = src[i]
			}
		}
	}
	return out, nil
}
