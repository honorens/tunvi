package gui

import (
	"image"
	"image/color"
	"math"
	"time"

	"gioui.org/f32"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
)

// The camera looks down a tube with a road at y=.6. A point on the wall
// (x,y) projects to (x/z,y/z). Both lighting and moving geometry use the
// same coordinates, so the vanishing point stays locked to the control.
//
// Everything that keeps its place on the screen is baked once (tunnel_bake.go).
// A frame then costs a few untransformed rectangles: Gio copies those directly,
// while every path or scaled image needs its own stencil pass.
type tunnel struct {
	bake     tunnelBake
	resized  time.Time
	size     image.Point
	last     time.Time
	distance float64
	speed    float64
	tint     color.NRGBA
}

const (
	eye      = 1.7 // projection: a cross section at depth z has radius eye/z
	nearest  = .45 // depth of the closest visible cross section
	road     = .6
	lampGap  = 2.0
	lampSize = 1.15
	// How far the widest glow (tunnel_bake.go) reaches at the near end of a lamp.
	ceilingReach = .75
	wallReach    = .38
	// A live resize stretches the old bake, and paints a sharp one when it ends.
	resizeDelay = 200 * time.Millisecond
)

func (t *tunnel) step(now time.Time, speed float64, tint color.NRGBA, reduced bool) {
	if t.last.IsZero() || reduced {
		t.speed, t.tint, t.last = speed, tint, now
	}
	dt := min(.08, max(0, now.Sub(t.last).Seconds()))
	t.last = now
	ease := 1 - math.Exp(-dt*4)
	t.speed += (speed - t.speed) * ease
	t.tint = mix(t.tint, tint, float32(ease))
	t.distance = math.Mod(t.distance+t.speed*dt, 4)
}

// prepare keeps the bake in step with the window and the theme.
func (t *tunnel) prepare(gtx layout.Context, center image.Point, palette uiColors, busy bool) {
	size := gtx.Constraints.Max
	if t.size != size {
		t.size, t.resized = size, gtx.Now
	}
	b := &t.bake
	if b.ready() && b.palette == palette {
		if b.size == size && b.center == center {
			return
		}
		// A keyboard or a drag changes the size many times in a row.
		if busy {
			return
		}
		if wait := t.resized.Add(resizeDelay); gtx.Now.Before(wait) {
			gtx.Execute(op.InvalidateCmd{At: wait})
			return
		}
	}
	*b = bakeTunnel(size, center, palette)
}

// draw paints the tunnel. Nothing within hidden pixels of the center is visible.
func (t *tunnel) draw(gtx layout.Context, center image.Point, hidden float32, palette uiColors, busy bool) {
	t.prepare(gtx, center, palette, busy)
	b, size := &t.bake, gtx.Constraints.Max
	// The lamp color shines through the transparent parts of both images.
	paint.Fill(gtx.Ops, t.tint)
	b.paint(gtx, b.wall, image.Rectangle{Max: size})

	sx, sy := tunnelScale(size)
	window := image.Rectangle{Max: size}
	// reveal shows the lit wall in a rectangle given in cross-section units.
	reveal := func(x0, y0, x1, y1 float32) {
		r := image.Rect(
			center.X+int(math.Round(float64(x0*sx))), center.Y+int(math.Round(float64(y0*sy))),
			center.X+int(math.Round(float64(x1*sx))), center.Y+int(math.Round(float64(y1*sy))),
		).Intersect(window)
		if r.Empty() {
			return
		}
		paint.FillShape(gtx.Ops, t.tint, clip.Rect(r).Op())
		b.paint(gtx, b.lit, r)
	}
	for z := 1.35 - float32(math.Mod(t.distance, lampGap)); ; z += lampGap {
		near, far := eye/max(nearest, z), eye/max(.1, z+lampSize)
		if reach := near * float32(math.Hypot(float64(sx), float64(sy))); reach < hidden || near < .1 {
			break
		}
		// Each group of lamps has its own axis along which it travels. Its
		// rectangle ends there at right angles, but is wide enough for the
		// whole glow: its other edges must never cut the light.
		reveal(-ceilingReach*near, -.866*near, ceilingReach*near, -.866*far)
		reveal(-.62*near, road*far, .62*near, road*near)
		for _, side := range [...]float32{-1, 1} {
			x0, x1 := side*.98*far, side*.98*near
			reveal(min(x0, x1), 0, max(x0, x1), wallReach*near)
		}
	}
	t.ribs(gtx, center, sx, sy, hidden)
}

// ribs are the receding expansion joints. The floor cuts off their lower edge.
func (t *tunnel) ribs(gtx layout.Context, center image.Point, sx, sy, hidden float32) {
	size := gtx.Constraints.Max
	corner := image.Pt(max(center.X, size.X-center.X), max(center.Y, size.Y-center.Y))
	outside := 1.05 * hypot(float32(corner.X)/sx, float32(corner.Y)/sy)
	defer op.Offset(center).Push(gtx.Ops).Pop()
	for z := .9 - float32(math.Mod(t.distance, 1)); ; z++ {
		if z < nearest || eye/z > outside {
			continue
		}
		k := eye / z
		if k*max(sx, sy) < hidden || k < .13 {
			return
		}
		t.bake.paintRib(gtx, k*sx, k*sy, k/ribFull)
	}
}

// tunnelScale is the size of the cross section with radius 1, in pixels.
func tunnelScale(size image.Point) (sx, sy float32) {
	w, h := float32(size.X), float32(size.Y)
	return max(w*.50, h*.37), max(h*.50, w*.32)
}

func drawTexture(gtx layout.Context, texture paint.ImageOp, w, h float32) {
	size := texture.Size()
	if size.X == 0 || size.Y == 0 {
		return
	}
	transform := f32.AffineId().Scale(f32.Point{}, f32.Pt(w/float32(size.X), h/float32(size.Y))).Offset(f32.Pt(-w/2, -h/2))
	defer op.Affine(transform).Push(gtx.Ops).Pop()
	texture.Add(gtx.Ops)
	paint.PaintOp{}.Add(gtx.Ops)
}

func stroke(gtx layout.Context, path clip.PathSpec, width float32, c color.NRGBA) {
	paint.FillShape(gtx.Ops, c, clip.Stroke{Path: path, Width: width}.Op())
}
