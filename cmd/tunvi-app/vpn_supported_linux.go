//go:build linux && !android && (amd64 || arm64)

package main

import (
	"context"

	"github.com/honorens/tunvi/internal/gui"
	"github.com/honorens/tunvi/internal/vpn"
	"github.com/honorens/tunvi/internal/vpn/engine"
	"github.com/honorens/tunvi/internal/vpn/linux"
)

func configureVPN(opts *gui.Options) {
	driver := linux.NewDriver(func(ctx context.Context, input linux.EngineInput) (linux.Engine, error) {
		e, err := engine.Start(ctx, engine.Options{
			Profile: input.Profile, Endpoint: input.Endpoint, MTU: input.MTU,
			Packets: input.Packets, DialStream: input.DialStream,
		})
		if err != nil {
			return nil, err
		}
		return e, nil
	})
	if driver != nil {
		opts.VPN = vpn.NewSession(driver, vpn.Options{})
		opts.SetProtection = setAutostart
	}
}
