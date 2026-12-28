//go:build !android && !ios

package main

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"math"
)

// trayImage draws the mouth of a tunnel with a road: solid while connected,
// an outline otherwise, so that the state does not depend on color alone.
func trayImage(size int, connected bool, ink color.NRGBA) *image.NRGBA {
	const samples = 4
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	arch := func(x, y, r float64) bool { // open at the bottom, .8 below the center
		return y < .8 && (y >= 0 && math.Abs(x) < r || math.Hypot(x, y) < r)
	}
	for j := range size {
		for i := range size {
			hits := 0
			for s := range samples * samples {
				x := 2*(float64(i)+(float64(s%samples)+.5)/samples)/float64(size) - 1
				y := 2*(float64(j)+(float64(s/samples)+.5)/samples)/float64(size) - .95
				road := y > -.1 && math.Abs(x) < .09+.16*(y+.1)
				if arch(x, y, .88) && (connected && !road || !connected && (!arch(x, y, .66) || road)) {
					hits++
				}
			}
			c := ink
			c.A = uint8(hits * 255 / (samples * samples))
			img.SetNRGBA(i, j, c)
		}
	}
	return img
}

func encodePNG(img image.Image) []byte {
	var out bytes.Buffer
	_ = png.Encode(&out, img) // a buffer accepts everything
	return out.Bytes()
}
