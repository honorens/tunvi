//go:build linux && !android && cgo

package camera

/*
#include <errno.h>
#include <sys/ioctl.h>
#include <sys/time.h>
#include <time.h>
#include <linux/videodev2.h>

static int camera_ioctl(int fd, unsigned long op, void *arg) {
	int rc;
	do {
		rc = ioctl(fd, op, arg);
	} while (rc < 0 && errno == EINTR);
	return rc;
}

static int camera_capture_capable(int fd) {
	struct v4l2_capability cap = {0};
	if (camera_ioctl(fd, VIDIOC_QUERYCAP, &cap) < 0)
		return -1;
	__u32 flags = (cap.capabilities & V4L2_CAP_DEVICE_CAPS)
		? cap.device_caps : cap.capabilities;
	return (flags & (V4L2_CAP_VIDEO_CAPTURE | V4L2_CAP_STREAMING))
		== (V4L2_CAP_VIDEO_CAPTURE | V4L2_CAP_STREAMING);
}

static int camera_format(int fd, unsigned int width, unsigned int height,
		unsigned int fourcc, struct v4l2_pix_format *pix) {
	struct v4l2_format fmt = {0};
	fmt.type = V4L2_BUF_TYPE_VIDEO_CAPTURE;
	fmt.fmt.pix.width = width;
	fmt.fmt.pix.height = height;
	fmt.fmt.pix.pixelformat = fourcc;
	fmt.fmt.pix.field = V4L2_FIELD_ANY;
	if (camera_ioctl(fd, VIDIOC_S_FMT, &fmt) < 0)
		return -1;
	*pix = fmt.fmt.pix;
	return 0;
}

static void camera_set_rate(int fd) {
	struct v4l2_streamparm parm = {0};
	parm.type = V4L2_BUF_TYPE_VIDEO_CAPTURE;
	parm.parm.capture.timeperframe.numerator = 1;
	parm.parm.capture.timeperframe.denominator = 10;
	camera_ioctl(fd, VIDIOC_S_PARM, &parm);
}

static int camera_rotation(int fd) {
#ifdef V4L2_CID_CAMERA_SENSOR_ROTATION
	struct v4l2_control ctrl = {0};
	ctrl.id = V4L2_CID_CAMERA_SENSOR_ROTATION;
	if (camera_ioctl(fd, VIDIOC_G_CTRL, &ctrl) == 0)
		return ctrl.value;
#endif
	return 0;
}

static int camera_request_buffers(int fd, unsigned int count, unsigned int *actual) {
	struct v4l2_requestbuffers req = {0};
	req.type = V4L2_BUF_TYPE_VIDEO_CAPTURE;
	req.memory = V4L2_MEMORY_MMAP;
	req.count = count;
	if (camera_ioctl(fd, VIDIOC_REQBUFS, &req) < 0)
		return -1;
	*actual = req.count;
	return 0;
}

static int camera_query_buffer(int fd, unsigned int index, unsigned int *offset,
		unsigned int *length) {
	struct v4l2_buffer buf = {0};
	buf.type = V4L2_BUF_TYPE_VIDEO_CAPTURE;
	buf.memory = V4L2_MEMORY_MMAP;
	buf.index = index;
	if (camera_ioctl(fd, VIDIOC_QUERYBUF, &buf) < 0)
		return -1;
	*offset = buf.m.offset;
	*length = buf.length;
	return 0;
}

static int camera_queue(int fd, unsigned int index) {
	struct v4l2_buffer buf = {0};
	buf.type = V4L2_BUF_TYPE_VIDEO_CAPTURE;
	buf.memory = V4L2_MEMORY_MMAP;
	buf.index = index;
	return camera_ioctl(fd, VIDIOC_QBUF, &buf);
}

static int camera_dequeue(int fd, unsigned int *index, unsigned int *used) {
	struct v4l2_buffer buf = {0};
	buf.type = V4L2_BUF_TYPE_VIDEO_CAPTURE;
	buf.memory = V4L2_MEMORY_MMAP;
	if (camera_ioctl(fd, VIDIOC_DQBUF, &buf) < 0)
		return -1;
	*index = buf.index;
	*used = (buf.flags & V4L2_BUF_FLAG_ERROR) ? 0 : buf.bytesused;
	return 0;
}

static int camera_stream(int fd, int on) {
	enum v4l2_buf_type type = V4L2_BUF_TYPE_VIDEO_CAPTURE;
	return camera_ioctl(fd, on ? VIDIOC_STREAMON : VIDIOC_STREAMOFF, &type);
}
*/
import "C"

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

const (
	viewWidth        = 1280
	viewHeight       = 720
	maxCaptureWidth  = 4096
	maxCaptureHeight = 3072
	maxBufferSize    = 64 << 20
	frameInterval    = 90 * time.Millisecond // Allow jitter at the requested 10 fps.
	frameTimeout     = 3 * time.Second
)

// Serializing capture lets a new viewfinder wait for the old one to release the
// device after cancellation, rather than immediately getting EBUSY.
var linuxCapture = make(chan struct{}, 1)

// LiveLinux streams from a V4L2 capture device. Both authorization modes use
// the same device ACL check: direct V4L2 access does not prompt.
func LiveLinux(ctx context.Context, _ bool, emit func(*image.Gray)) error {
	select {
	case linuxCapture <- struct{}{}:
		defer func() { <-linuxCapture }()
	case <-ctx.Done():
		return ctx.Err()
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	devices, err := os.ReadDir("/dev")
	if err != nil {
		return linuxCameraError(err)
	}
	var denied, unavailable error
	for _, device := range devices {
		suffix, ok := strings.CutPrefix(device.Name(), "video")
		if !ok || suffix == "" || strings.Trim(suffix, "0123456789") != "" {
			continue
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		path := filepath.Join("/dev", device.Name())
		delivered, err := streamLinuxDevice(ctx, path, emit)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			err = fmt.Errorf("%s: %w", path, err)
		}
		if delivered {
			return linuxCameraError(err)
		}
		if err == nil {
			continue // Not an image capture node (e.g. UVC metadata).
		}
		if permissionDenied(err) {
			if denied == nil {
				denied = err
			}
		} else if unavailable == nil {
			unavailable = err
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if denied != nil {
		return linuxCameraError(denied)
	}
	return linuxCameraError(unavailable)
}

func permissionDenied(err error) bool {
	return errors.Is(err, unix.EACCES) || errors.Is(err, unix.EPERM)
}

func linuxCameraError(err error) error {
	switch {
	case err == nil:
		return ErrUnavailable
	case permissionDenied(err):
		return fmt.Errorf("%w: %w", ErrPermission, err)
	default:
		return fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
}

func streamLinuxDevice(ctx context.Context, path string, emit func(*image.Gray)) (bool, error) {
	fd, err := unix.Open(path, unix.O_RDWR|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return false, err
	}
	defer unix.Close(fd)
	cfd := C.int(fd)
	switch rc, err := C.camera_capture_capable(cfd); {
	case rc < 0:
		return false, fmt.Errorf("query capabilities: %w", err)
	case rc == 0:
		return false, nil
	}
	var firstErr error
	for _, size := range [...]image.Point{image.Pt(viewWidth, viewHeight), image.Pt(640, 480)} {
		// MJPEG reduces bus bandwidth, while YUYV also works on cameras
		// without a compressed format.
		for _, format := range [...]C.uint{C.V4L2_PIX_FMT_MJPEG, C.V4L2_PIX_FMT_YUYV} {
			if err := ctx.Err(); err != nil {
				return false, err
			}
			delivered, err := streamLinuxMode(ctx, cfd, size, format, emit)
			if delivered || permissionDenied(err) {
				return delivered, err
			}
			if firstErr == nil {
				firstErr = err
			}
		}
	}
	return false, firstErr
}

func streamLinuxMode(ctx context.Context, fd C.int, size image.Point, format C.uint, emit func(*image.Gray)) (bool, error) {
	var pix C.struct_v4l2_pix_format
	if rc, err := C.camera_format(fd, C.uint(size.X), C.uint(size.Y), format, &pix); rc < 0 {
		return false, fmt.Errorf("set capture format: %w", err)
	}
	if C.uint(pix.pixelformat) != format || !validCaptureSize(int(pix.width), int(pix.height)) {
		return false, errors.New("unsupported capture format or size")
	}
	C.camera_set_rate(fd) // Optional; frame delivery is also throttled below.
	rotation := int(C.camera_rotation(fd))

	var count C.uint
	if rc, err := C.camera_request_buffers(fd, 3, &count); rc < 0 {
		return false, fmt.Errorf("request capture buffers: %w", err)
	}
	defer C.camera_request_buffers(fd, 0, &count)
	if count == 0 || count > 16 {
		return false, errors.New("invalid capture buffer count")
	}
	buffers := make([][]byte, count)
	defer func() {
		for _, buffer := range buffers {
			if buffer != nil {
				_ = unix.Munmap(buffer)
			}
		}
	}()
	// Also try STREAMOFF after partial setup to discard any queued buffers.
	defer C.camera_stream(fd, 0)
	for i := range buffers {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		index := C.uint(i)
		var offset, length C.uint
		if rc, err := C.camera_query_buffer(fd, index, &offset, &length); rc < 0 {
			return false, fmt.Errorf("query capture buffer: %w", err)
		}
		if length == 0 || length > maxBufferSize {
			return false, errors.New("invalid capture buffer size")
		}
		buffer, err := unix.Mmap(int(fd), int64(offset), int(length), unix.PROT_READ|unix.PROT_WRITE, unix.MAP_SHARED)
		if err != nil {
			return false, fmt.Errorf("map capture buffer: %w", err)
		}
		buffers[i] = buffer
		if rc, err := C.camera_queue(fd, index); rc < 0 {
			return false, fmt.Errorf("queue capture buffer: %w", err)
		}
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if rc, err := C.camera_stream(fd, 1); rc < 0 {
		return false, fmt.Errorf("start capture: %w", err)
	}
	return readLinuxFrames(ctx, fd, buffers, pix, rotation, emit)
}

func readLinuxFrames(ctx context.Context, fd C.int, buffers [][]byte, pix C.struct_v4l2_pix_format, rotation int, emit func(*image.Gray)) (bool, error) {
	poll := []unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}}
	delivered := false
	lastFrame := time.Now()
	var nextFrame time.Time
	for {
		if err := ctx.Err(); err != nil {
			return delivered, err
		}
		if time.Since(lastFrame) >= frameTimeout {
			return delivered, errors.New("timed out waiting for camera frames")
		}
		n, err := unix.Poll(poll, 100)
		if errors.Is(err, unix.EINTR) {
			continue
		}
		if err != nil {
			return delivered, fmt.Errorf("poll capture device: %w", err)
		}
		if n == 0 {
			continue
		}
		if poll[0].Revents&(unix.POLLERR|unix.POLLHUP|unix.POLLNVAL) != 0 {
			return delivered, errors.New("capture device stopped responding")
		}
		if err := ctx.Err(); err != nil {
			return delivered, err
		}
		var index, used C.uint
		if rc, err := C.camera_dequeue(fd, &index, &used); rc < 0 {
			if errors.Is(err, unix.EAGAIN) {
				continue
			}
			return delivered, fmt.Errorf("dequeue capture buffer: %w", err)
		}
		if uint64(index) >= uint64(len(buffers)) {
			return delivered, errors.New("invalid capture buffer index")
		}
		buffer := buffers[index]
		var frame *image.Gray
		now := time.Now()
		if used > 0 && uint64(used) <= uint64(len(buffer)) && !now.Before(nextFrame) {
			nextFrame = now.Add(frameInterval)
			frame = linuxGrayFrame(buffer[:used], pix, rotation)
		}
		if rc, err := C.camera_queue(fd, index); rc < 0 {
			return delivered, fmt.Errorf("requeue capture buffer: %w", err)
		}
		if frame != nil && ctx.Err() == nil {
			delivered = true
			lastFrame = now
			emit(frame)
		}
	}
}

func validCaptureSize(width, height int) bool {
	return width > 0 && height > 0 && width <= maxCaptureWidth && height <= maxCaptureHeight
}

func grayView(width, height int) *image.Gray {
	maxWidth, maxHeight := viewWidth, viewHeight
	if width < height {
		maxWidth, maxHeight = maxHeight, maxWidth
	}
	w, h := width, height
	if width*maxHeight > height*maxWidth && width > maxWidth {
		w, h = maxWidth, max(1, height*maxWidth/width)
	} else if height > maxHeight {
		w, h = max(1, width*maxHeight/height), maxHeight
	}
	return image.NewGray(image.Rect(0, 0, w, h))
}

func linuxGrayFrame(data []byte, pix C.struct_v4l2_pix_format, rotation int) *image.Gray {
	if pix.pixelformat == C.V4L2_PIX_FMT_MJPEG {
		reader := bytes.NewReader(data)
		cfg, err := jpeg.DecodeConfig(reader)
		if err != nil || !validCaptureSize(cfg.Width, cfg.Height) {
			return nil
		}
		reader.Reset(data)
		img, err := jpeg.Decode(reader)
		if err != nil {
			return nil
		}
		bounds := img.Bounds()
		if !validCaptureSize(bounds.Dx(), bounds.Dy()) {
			return nil
		}
		switch src := img.(type) {
		case *image.Gray:
			return sampleGray(bounds.Dx(), bounds.Dy(), rotation, func(x, y int) uint8 {
				return src.GrayAt(bounds.Min.X+x, bounds.Min.Y+y).Y
			})
		case *image.YCbCr:
			return sampleGray(bounds.Dx(), bounds.Dy(), rotation, func(x, y int) uint8 {
				return src.Y[src.YOffset(bounds.Min.X+x, bounds.Min.Y+y)]
			})
		default:
			return sampleGray(bounds.Dx(), bounds.Dy(), rotation, func(x, y int) uint8 {
				return color.GrayModel.Convert(img.At(bounds.Min.X+x, bounds.Min.Y+y)).(color.Gray).Y
			})
		}
	}
	width, height := int(pix.width), int(pix.height)
	stride := uint64(pix.bytesperline)
	row := uint64(width * 2)
	if stride == 0 {
		stride = row
	}
	if stride < row || uint64(height-1)*stride+row > uint64(len(data)) {
		return nil
	}
	return sampleGray(width, height, rotation, func(x, y int) uint8 {
		return data[uint64(y)*stride+uint64(x*2)] // YUYV has a luma byte at every even offset.
	})
}

func sampleGray(width, height, rotation int, at func(x, y int) uint8) *image.Gray {
	// V4L2 reports the counterclockwise correction to the sensor image.
	srcWidth, srcHeight, nativeAt := width, height, at
	switch rotation {
	case 90:
		width, height = srcHeight, srcWidth
		at = func(x, y int) uint8 { return nativeAt(srcWidth-1-y, x) }
	case 180:
		at = func(x, y int) uint8 { return nativeAt(srcWidth-1-x, srcHeight-1-y) }
	case 270:
		width, height = srcHeight, srcWidth
		at = func(x, y int) uint8 { return nativeAt(y, srcHeight-1-x) }
	}
	frame := grayView(width, height)
	w, h := frame.Rect.Dx(), frame.Rect.Dy()
	if w == width && h == height {
		for y := range h {
			row := frame.Pix[y*frame.Stride : y*frame.Stride+w]
			for x := range row {
				row[x] = at(x, y)
			}
		}
		return frame
	}
	for y := range h {
		row := frame.Pix[y*frame.Stride : y*frame.Stride+w]
		for x := range row {
			row[x] = at(x*width/w, y*height/h)
		}
	}
	return frame
}
