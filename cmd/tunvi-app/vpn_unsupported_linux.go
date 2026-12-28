//go:build linux && !android && !amd64 && !arm64

package main

import "github.com/honorens/tunvi/internal/gui"

func configureVPN(*gui.Options) {}
