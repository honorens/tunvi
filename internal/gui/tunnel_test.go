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
