//go:build darwin && !ios

package main

/*
#cgo LDFLAGS: -framework ServiceManagement
int TunviSetLoginItem(int on);
int TunviStartedAtLogin(void);
*/
import "C"

import (
	"context"

	"github.com/honorens/tunvi/internal/vpn"
)

// setAutostart starts the app with the session of the user, and the app connects.
func setAutostart(_ context.Context, p vpn.Protection) error {
	on := C.int(0)
	if p.Autostart {
		on = 1
	}
	if C.TunviSetLoginItem(on) == 0 {
		return vpn.CodeUnsupported
	}
	return nil
}

func startedWithSession() bool { return C.TunviStartedAtLogin() == 1 }
