//go:build linux && !android && cgo

package main

import (
	"context"
	"image"

	"github.com/honorens/tunvi/internal/camera"
)

func liveCamera(ctx context.Context, request bool, emit func(*image.Gray)) error {
	return camera.LiveLinux(ctx, request, emit)
}
