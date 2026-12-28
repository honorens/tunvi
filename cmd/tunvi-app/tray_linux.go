//go:build !android

package main

import (
	"image/color"
	"strings"

	"fyne.io/systray"
	"github.com/godbus/dbus/v5"
)

func runTray(ready func()) (stop func()) {
	if _, err := dbus.SessionBus(); err != nil {
		return func() {} // no desktop session to show an icon in
	}
	start, end := systray.RunWithExternalLoop(ready, nil)
	go start()
	return end
}

func watchReopen(func()) {}
func showInDock(bool)    {}

// trayHosted asks the desktop: some, like plain GNOME, show no tray at all.
func trayHosted() bool {
	bus, err := dbus.SessionBus()
	if err != nil {
		return false
	}
	watcher := bus.Object("org.kde.StatusNotifierWatcher", "/StatusNotifierWatcher")
	hosted, err := watcher.GetProperty("org.kde.StatusNotifierWatcher.IsStatusNotifierHostRegistered")
	if err != nil {
		return false
	}
	value, ok := hosted.Value().(bool)
	return ok && value
}

// A single underscore would mark the next letter as a mnemonic.
func trayText(s string) string { return strings.ReplaceAll(s, "_", "__") }

func setTrayIcon(connected bool) {
	ink := color.NRGBA{R: 0xff, G: 0xa9, B: 0x3a, A: 255}
	if connected {
		ink = color.NRGBA{R: 0x2f, G: 0xc9, B: 0x9e, A: 255}
	}
	systray.SetIcon(encodePNG(trayImage(64, connected, ink)))
}
