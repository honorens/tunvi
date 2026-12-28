//go:build darwin && !ios

package main

/*
#cgo LDFLAGS: -framework AppKit
void TunviShowInDock(int visible);
void TunviStartTray(void);
*/
import "C"

import (
	"image/color"

	"fyne.io/systray"
)

var (
	trayStart  func()
	trayReopen = make(chan struct{}, 1)
)

// runTray adds the status item on the main thread, once AppKit has launched.
func runTray(ready func()) (stop func()) {
	start, end := systray.RunWithExternalLoop(ready, nil)
	trayStart = start
	C.TunviStartTray()
	return end
}

//export tunviTrayStart
func tunviTrayStart() { trayStart() }

// tunviReopen is called when the app is opened again from Finder or the Dock.
//
//export tunviReopen
func tunviReopen() {
	select {
	case trayReopen <- struct{}{}:
	default:
	}
}

func watchReopen(open func()) {
	go func() {
		for range trayReopen {
			open()
		}
	}()
}

func showInDock(visible bool) {
	flag := C.int(0)
	if visible {
		flag = 1
	}
	C.TunviShowInDock(flag)
}

func trayHosted() bool { return true }

func trayText(s string) string { return s }

func setTrayIcon(connected bool) {
	icon := encodePNG(trayImage(64, connected, color.NRGBA{A: 255}))
	systray.SetTemplateIcon(icon, icon)
}
