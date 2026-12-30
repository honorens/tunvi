//go:build (linux && !android) || windows

package main

import (
	"context"
	"os"

	"github.com/honorens/tunvi/internal/desktop"
	"github.com/honorens/tunvi/internal/vpn"
)

// setAutostart starts the app with the session of the user, and the app
// connects. The kill switch belongs to a tunnel, which the app starts.
func setAutostart(ctx context.Context, p vpn.Protection) error {
	return desktop.SetAutostart(ctx, p.Autostart)
}

func startedWithSession() bool { return desktop.InBackground(os.Args[1:]) }
