// Package camera defines the live QR viewfinder shared by the native hosts.
package camera

import (
	"context"
	"errors"
	"image"
)

var (
	ErrPermission  = errors.New("camera access required")
	ErrUnavailable = errors.New("camera unavailable")
)

// Stream runs until canceled or the camera becomes unavailable. The first call
// checks existing authorization; only request=true may prompt for permission.
// Each frame is an upright, immutable luma image owned by the receiver. The
// receiver is non-blocking; drivers should drop frames rather than queue them.
type Stream func(ctx context.Context, request bool, emit func(*image.Gray)) error
