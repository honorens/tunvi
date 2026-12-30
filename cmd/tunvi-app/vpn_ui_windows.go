package main

import (
	"log"
	"os"
	"time"

	"github.com/honorens/tunvi/internal/gui"
	"github.com/honorens/tunvi/internal/vpn"
	vpnwindows "github.com/honorens/tunvi/internal/vpn/windows"
)

func configureVPN(opts *gui.Options) {
	if vpnwindows.Available() {
		// The first start includes the question for an administrator.
		opts.VPN = vpn.NewSession(&vpnwindows.Driver{}, vpn.Options{StartupTimeout: 3 * time.Minute})
		opts.SetProtection = setAutostart
	}
}

// runSetup handles the elevated start of the app that installs the service.
func runSetup() bool {
	if len(os.Args) != 3 || os.Args[1] != vpnwindows.SetupArgument {
		return false
	}
	if err := vpnwindows.Setup(os.Args[2]); err != nil {
		log.Fatalf("Tunvi VPN service: %v", err)
	}
	return true
}
