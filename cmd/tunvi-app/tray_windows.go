package main

import (
	"bytes"
	"encoding/binary"
	"image/color"
	"runtime"
	"strings"

	"fyne.io/systray"
)

// runTray gives the hidden tray window its own thread: Windows delivers
// messages only to the thread that created a window.
func runTray(ready func()) (stop func()) {
	go func() {
		runtime.LockOSThread()
		systray.Run(ready, nil)
	}()
	return systray.Quit
}

func watchReopen(func()) {}
func showInDock(bool)    {}
func trayHosted() bool   { return true }

// A single ampersand would underline the next letter.
func trayText(s string) string { return strings.ReplaceAll(s, "&", "&&") }

func setTrayIcon(connected bool) {
	ink := color.NRGBA{R: 0xff, G: 0xa9, B: 0x3a, A: 255}
	if connected {
		ink = color.NRGBA{R: 0x2f, G: 0xc9, B: 0x9e, A: 255}
	}
	systray.SetIcon(trayICO(connected, ink))
}

// trayICO is an icon file with one 32-bit bitmap.
func trayICO(connected bool, ink color.NRGBA) []byte {
	const size = 32
	const mask = size * size / 8 // unused with an alpha channel, but required
	img := trayImage(size, connected, ink)
	var out bytes.Buffer
	write := func(values ...any) {
		for _, v := range values {
			_ = binary.Write(&out, binary.LittleEndian, v) // a buffer accepts everything
		}
	}
	write(uint16(0), uint16(1), uint16(1)) // one icon
	write([4]uint8{size, size}, uint16(1), uint16(32), uint32(40+4*size*size+mask), uint32(22))
	write(uint32(40), int32(size), int32(2*size), uint16(1), uint16(32), [6]uint32{})
	for y := size - 1; y >= 0; y-- {
		for x := range size {
			c := img.NRGBAAt(x, y)
			write([4]uint8{c.B, c.G, c.R, c.A})
		}
	}
	write([mask]uint8{})
	return out.Bytes()
}
