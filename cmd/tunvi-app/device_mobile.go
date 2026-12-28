//go:build ios || android

package main

import (
	"github.com/jeandeaual/go-locale"

	"github.com/honorens/tunvi/internal/gui"
)

func configureDevice(opts *gui.Options, _ string) {
	configureVPN(opts)
	if opts.Language == "" {
		opts.Language, _ = locale.GetLocale()
	}
}
