//go:build !android && !ios

package main

import (
	"github.com/jeandeaual/go-locale"

	"github.com/honorens/tunvi/internal/desktop"
	"github.com/honorens/tunvi/internal/gui"
)

func configureDevice(opts *gui.Options) {
	opts.Language, _ = locale.GetLocale()
	opts.ScanFile = desktop.PickCode
	opts.Vault = desktop.Vault{}
	configureVPN(opts)
}
