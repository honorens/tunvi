package gui

import (
	"image"
	"testing"
	"time"

	"gioui.org/gpu/headless"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"
)

func tunnelContext(ops *op.Ops, size image.Point, now time.Time) layout.Context {
	return layout.Context{
		Ops: ops, Now: now, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(size),
	}
}

func TestTunnelBakesOncePerSize(t *testing.T) {
	var tun tunnel
	var ops op.Ops
	now := time.Unix(1_700_000_000, 0)
	draw := func(size image.Point, tick time.Duration) image.Point {
		now = now.Add(tick)
		ops.Reset()
		tun.step(now, 1, sodium, false)
		tun.draw(tunnelContext(&ops, size, now), size.Div(2), 60, darkColors, false)
		return tun.bake.size
	}
	first, second := image.Pt(200, 300), image.Pt(320, 200)
	draw(first, 0)
	wall := tun.bake.wall
	tun.tint = exitLit // a new lamp color needs no new images
	draw(first, time.Second)
	if tun.bake.wall != wall {
		t.Fatal("the still image was drawn again")
	}
	if draw(second, time.Millisecond) != first {
		t.Fatal("a resize in progress has to stretch the old image")
	}
	if draw(second, resizeDelay) != second {
		t.Fatal("the image was not drawn for the new size")
	}
}

func BenchmarkBakeTunnel(b *testing.B) {
	for b.Loop() {
		bakeTunnel(image.Pt(1080, 1920), image.Pt(540, 960), darkColors)
	}
}

// BenchmarkFrame renders the home screen of a phone, GPU work included.
func BenchmarkFrame(b *testing.B) {
	size := image.Pt(1080, 1920)
	w, err := headless.NewWindow(size.X, size.Y)
	if err != nil {
		b.Skip("no headless graphics device")
	}
	defer w.Release()
	a, err := New(nil, Options{Phone: true})
	if err != nil {
		b.Fatal(err)
	}
	var ops op.Ops
	pixel := image.NewRGBA(image.Rect(0, 0, 1, 1))
	now := time.Now()
	frame := func() {
		now = now.Add(time.Second / 60)
		ops.Reset()
		gtx := tunnelContext(&ops, size, now)
		gtx.Metric = unit.Metric{PxPerDp: 3, PxPerSp: 3}
		a.Layout(gtx, layout.Inset{})
		if err := w.Frame(&ops); err != nil {
			b.Fatal(err)
		}
		if err := w.Screenshot(pixel); err != nil { // waits for the GPU
			b.Fatal(err)
		}
	}
	for range 30 { // the still images are ready
		frame()
	}
	for b.Loop() {
		frame()
	}
}

// The glow of a lamp ends where the lamp ends. The rectangle that shows it
// must not cut a corner off its sides.
func TestLampRectanglesHoldTheGlow(t *testing.T) {
	s := newTunnelWall(darkColors, 400, 300)
	for _, tt := range []struct {
		name  string
		glows [4]beam
		// The axis on which the lamp is cut, and the limit across it.
		along, across func(x, y float32) float32
		cut, reach    float32
	}{
		{"ceiling", s.ceilingGlow, func(_, y float32) float32 { return -y }, func(x, _ float32) float32 { return x }, .866, ceilingReach},
		{"wall", s.wallGlow, func(x, _ float32) float32 { return x }, func(_, y float32) float32 { return y }, .98, wallReach},
	} {
		for i, glow := range tt.glows {
			for _, side := range []float32{-1, 1} {
				x, y := glow.at.X+side*glow.side.X, glow.at.Y+side*glow.side.Y
				// Follow the edge of the glow to the near end of the lamp.
				if across := tt.across(x, y) * tt.cut / tt.along(x, y); across > tt.reach || across < 0 {
					t.Errorf("%s glow %d reaches %.3f, but the rectangle ends at %.3f", tt.name, i, across, tt.reach)
				}
			}
		}
	}
}
