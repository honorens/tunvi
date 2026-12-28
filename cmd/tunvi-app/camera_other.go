//go:build !android && !ios && !windows && !(linux && cgo) && !(darwin && cgo)

package main

import "github.com/honorens/tunvi/internal/camera"

// Platforms without a camera host can still import images and links.
var liveCamera camera.Stream
