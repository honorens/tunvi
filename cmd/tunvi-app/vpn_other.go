//go:build !darwin && !linux && !windows

package main

import "github.com/honorens/tunvi/internal/gui"

// The installer and external client exports remain available in builds
// without a native VPN adapter.
func configureVPN(*gui.Options) {}
