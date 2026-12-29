package main

import (
	"context"
	"runtime"

	"github.com/honorens/tunvi/internal/gui"
	"github.com/honorens/tunvi/internal/nearby"
	"github.com/honorens/tunvi/internal/vpn/profile"
)

func configureNearby(opts *gui.Options, networks nearby.Networks) {
	opts.ReceiveNearby = func(ctx context.Context, code string) (profile.Profile, error) {
		return nearby.Receive(ctx, networks, code)
	}
	// Windows answers a program that waits for connections with a firewall
	// question that needs an administrator. It only looks for other devices.
	if runtime.GOOS != "windows" {
		opts.SendNearby = func(ctx context.Context, p profile.Profile, show func(string)) error {
			return nearby.Send(ctx, networks, p, show)
		}
	}
}
