//go:build !android && !ios

package main

import (
	"path/filepath"

	"github.com/jeandeaual/go-locale"

	"github.com/honorens/tunvi/internal/desktop"
	"github.com/honorens/tunvi/internal/gui"
)

func configureDevice(opts *gui.Options, data string) {
	opts.Language, _ = locale.GetLocale()
	opts.ScanFile = desktop.PickInvite
	opts.SaveAudio = desktop.SaveAudio
	opts.Camera = liveCamera
	opts.Vault = desktop.Vault{File: filepath.Join(data, "servers")}
	configureAudio(opts)
	configureVPN(opts)
}
