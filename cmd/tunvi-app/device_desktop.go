//go:build !android && !ios

package main

import (
	"path/filepath"

	"github.com/jeandeaual/go-locale"

	"github.com/honorens/tunvi/internal/desktop"
	"github.com/honorens/tunvi/internal/gui"
	"github.com/honorens/tunvi/internal/nearby"
)

func configureDevice(opts *gui.Options, data string) {
	opts.Language, _ = locale.GetLocale()
	opts.ScanFile = desktop.PickInvite
	opts.SaveFile = desktop.SaveInvite
	opts.Camera = liveCamera
	opts.Vault = desktop.Vault{File: filepath.Join(data, "servers")}
	configureAudio(opts)
	configureNearby(opts, nearby.Interfaces)
	configureVPN(opts)
}
