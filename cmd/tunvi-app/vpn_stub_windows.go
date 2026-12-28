//go:build !tunvi_windows_preview

package main

import "github.com/honorens/tunvi/internal/gui"

func configureVPN(*gui.Options) {}
