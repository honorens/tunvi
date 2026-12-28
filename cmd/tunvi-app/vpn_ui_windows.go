//go:build tunvi_windows_preview

package main

import (
	"github.com/honorens/tunvi/internal/gui"
	"github.com/honorens/tunvi/internal/vpn"
	vpnwindows "github.com/honorens/tunvi/internal/vpn/windows"
)

func configureVPN(opts *gui.Options) {
	opts.VPN = vpn.NewSession(&vpnwindows.Driver{}, vpn.Options{})
}
