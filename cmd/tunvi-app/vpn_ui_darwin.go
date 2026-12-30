//go:build darwin && !ios && cgo

package main

/*
#cgo CFLAGS: -fobjc-arc -fmodules
#cgo LDFLAGS: -framework Foundation -framework NetworkExtension -framework Security -framework SystemExtensions
*/
import "C"

import (
	"github.com/honorens/tunvi/internal/gui"
	"github.com/honorens/tunvi/internal/vpn"
)

func configureVPN(opts *gui.Options) {
	opts.Camera = liveCamera
	if appleVPNAvailable() {
		opts.VPN = vpn.NewSession(appleDriver{}, vpn.Options{})
		opts.SetProtection = setAutostart
	}
}
