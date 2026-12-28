package gui

import (
	"image"
	"image/color"
	"math"
	"runtime"
	"sync"

	"gioui.org/f32"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
)

const (
	// Larger windows stretch their bake. This bounds memory and baking time.
	maxBakePixels = 3 << 20

	ribWidth     = .035 // of the vertical radius
	ribEdge      = .003
	ribEdgeAlpha = 30
	ribReach     = 1.06    // of the radius; includes the line
	ribFull      = 1 / 1.4 // smaller joints fade into the distance
	ribFades     = 6
	ribTexels    = 1024
)

// tunnelBake holds the still parts of the tunnel for one window size: the
// walls with every lamp off, and with every lamp on. Alpha is not coverage
// here, it is how much of the lamp color behind the image is blocked, so a
// change of that color needs no new images.
type tunnelBake struct {
	size, center image.Point
	palette      uiColors
	wall, lit    paint.ImageOp
	ribs         [ribFades]paint.ImageOp // from faint to full strength
}

func (b *tunnelBake) ready() bool { return b.wall.Size().X != 0 }

// paint copies the part of a baked image that belongs in r, in window pixels.
func (b *tunnelBake) paint(gtx layout.Context, img paint.ImageOp, r image.Rectangle) {
	defer clip.Rect(r).Push(gtx.Ops).Pop()
	if window, texels := gtx.Constraints.Max, img.Size(); window != texels {
		scale := f32.Pt(float32(window.X)/float32(texels.X), float32(window.Y)/float32(texels.Y))
		defer op.Affine(f32.AffineId().Scale(f32.Point{}, scale)).Push(gtx.Ops).Pop()
	}
	img.Add(gtx.Ops)
	paint.PaintOp{}.Add(gtx.Ops)
}

// paintRib scales a joint to the given radii. The empty middle, more than half
// of the image, is left out.
func (b *tunnelBake) paintRib(gtx layout.Context, rx, ry, strength float32) {
	rib := b.ribs[min(ribFades-1, int(strength*ribFades))]
	size := rib.Size()
	unit := f32.Pt(rx*2*ribReach/float32(size.X), ry*(ribReach+road)/float32(size.Y))
	place := f32.AffineId().Scale(f32.Point{}, unit).Offset(f32.Pt(-rx*ribReach, -ry*ribReach))
	for _, part := range [...][4]float32{
		{-.87, -ribReach, .87, -road},
		{-ribReach, -road, -.72, road},
		{.72, -road, ribReach, road},
	} {
		area := clip.Rect(image.Rect(
			int(math.Round(float64(part[0]*rx))), int(math.Round(float64(part[1]*ry))),
			int(math.Round(float64(part[2]*rx))), int(math.Round(float64(part[3]*ry))),
		)).Push(gtx.Ops)
		t := op.Affine(place).Push(gtx.Ops)
		rib.Add(gtx.Ops)
		paint.PaintOp{}.Add(gtx.Ops)
		t.Pop()
		area.Pop()
	}
}

func bakeTunnel(size, center image.Point, palette uiColors) tunnelBake {
	texels, scale := size, float32(1)
	if area := float64(size.X) * float64(size.Y); area > maxBakePixels {
		scale = float32(math.Sqrt(maxBakePixels / area))
		texels = image.Pt(max(1, int(float32(size.X)*scale)), max(1, int(float32(size.Y)*scale)))
	}
	sx, sy := tunnelScale(size)
	wall, lit := image.NewRGBA(image.Rectangle{Max: texels}), image.NewRGBA(image.Rectangle{Max: texels})
	s := newTunnelWall(palette, sx*scale, sy*scale)
	eachRow(texels.Y, func(j int) {
		y := ((float32(j)+.5)/scale - float32(center.Y)) / sy
		row := j * wall.Stride
		for i := range texels.X {
			x := ((float32(i)+.5)/scale - float32(center.X)) / sx
			at := row + 4*i
			s.shade(x, y, wall.Pix[at:at+4:at+4], lit.Pix[at:at+4:at+4])
		}
	})
	b := tunnelBake{
		size: size, center: center, palette: palette,
		wall: paint.NewImageOp(wall), lit: paint.NewImageOp(lit),
	}
	for i := range b.ribs {
		texels := ribTexels
		if i < ribFades-1 {
			texels /= 2 // fainter ones are far away, and small
		}
		b.ribs[i] = bakeRib(texels, sy/sx, float32(i+1)/ribFades, palette.rib)
	}
	if texels == size {
		b.wall.Filter, b.lit.Filter = paint.FilterNearest, paint.FilterNearest // copied 1:1
	}
	return b
}

// bakeRib draws one joint. Its line is equally wide in window pixels on every
// side, so it depends on the aspect ratio of the cross section.
func bakeRib(texels int, aspect, strength float32, shade color.NRGBA) paint.ImageOp {
	unit := float32(texels) / (2 * ribReach) // texels per radius
	img := image.NewRGBA(image.Rect(0, 0, texels, int(unit*(ribReach+road))))
	dark, edge := linear(shade), linear(white)
	eachRow(img.Rect.Max.Y, func(j int) {
		y := (float32(j)+.5)/unit - ribReach
		for i := range texels {
			x := (float32(i)+.5)/unit - ribReach
			r := hypot(x, y)
			if r < .9 {
				continue
			}
			// Distance to the ellipse, in vertical radii.
			d := abs(r-1) / max(.1, hypot(x/r*aspect, y/r))
			var p light
			p.over(dark, strength*coverage(ribWidth/2-d, unit)*float32(shade.A)/255)
			p.over(edge, strength*coverage(ribEdge/2-d, unit)*ribEdgeAlpha/255)
			p.store(img.Pix[j*img.Stride+4*i:])
		}
	})
	return paint.NewImageOp(img)
}

// coverage of a pixel whose center lies inside a shape by the given distance.
func coverage(inside, unit float32) float32 { return min(1, max(0, inside*unit+.5)) }

func eachRow(rows int, f func(int)) {
	workers := max(1, min(runtime.GOMAXPROCS(0), rows))
	var wg sync.WaitGroup
	for w := range workers {
		wg.Go(func() {
			for j := w; j < rows; j += workers {
				f(j)
			}
		})
	}
	wg.Wait()
}

// light is a color in linear space, over some amount of the lamp color.
type light struct {
	color   [3]float32
	blocked float32 // 1 hides the lamp color behind the image
}

func (l *light) over(c [3]float32, a float32) {
	for i := range l.color {
		l.color[i] += (c[i] - l.color[i]) * a
	}
	l.blocked += (1 - l.blocked) * a
}

// shine lets a of the lamp color through.
func (l *light) shine(a float32) {
	for i := range l.color {
		l.color[i] *= 1 - a
	}
	l.blocked *= 1 - a
}

func (l *light) store(pix []byte) {
	for i, c := range l.color {
		pix[i] = fromLinear[int(min(1, max(0, c))*4095+.5)]
	}
	pix[3] = uint8(l.blocked*255 + .5)
}

var toLinear, fromLinear = func() (to [256]float32, from [4096]uint8) {
	for i := range to {
		c := float64(i) / 255
		if c <= .04045 {
			to[i] = float32(c / 12.92)
		} else {
			to[i] = float32(math.Pow((c+.055)/1.055, 2.4))
		}
	}
	for i := range from {
		c := float64(i) / float64(len(from)-1)
		if c <= .0031308 {
			c *= 12.92
		} else {
			c = 1.055*math.Pow(c, 1/2.4) - .055
		}
		from[i] = uint8(c*255 + .5)
	}
	return
}()

func linear(c color.NRGBA) [3]float32 {
	return [3]float32{toLinear[c.R], toLinear[c.G], toLinear[c.B]}
}

func abs(x float32) float32      { return max(x, -x) }
func hypot(x, y float32) float32 { return float32(math.Sqrt(float64(x*x + y*y))) }
func falloff(x float32) float32  { return 1 / (1 + x*x) }

// beam is a stripe that runs along the tunnel: the cross-section point at,
// widened by side to both directions.
type beam struct {
	at, side f32.Point
	cross    float32
	width    float32 // half the width at radius 1, in texels
}

func newBeam(x, y, dx, dy, sx, sy float32) beam {
	cross := x*dy - y*dx
	return beam{
		at: f32.Pt(x, y), side: f32.Pt(dx, dy), cross: cross,
		width: abs(cross) * sx * sy / hypot(x*sx, y*sy),
	}
}

// cover is the antialiased coverage of a pixel, and the radius it lies on.
func (b *beam) cover(x, y float32) (cover, radius float32) {
	radius = (x*b.side.Y - y*b.side.X) / b.cross
	if radius <= .02 {
		return 0, 0
	}
	across := abs(x*b.at.Y-y*b.at.X) / abs(b.cross) // 1 on the edge at radius 1
	half := radius * b.width
	return max(0, min(1, 2*half, (radius-across)*b.width+.5)), radius
}

type tunnelWall struct {
	light            bool
	base, steel      color.NRGBA
	ink, dark, white [3]float32
	noise            [256][256]float32

	ceilingCase, ceilingLamp beam
	wallCase, wallLamp       beam
	ceilingGlow, wallGlow    [4]beam
	curb, curbLine, lane     beam
	dash, reflection         beam
}

func newTunnelWall(palette uiColors, sx, sy float32) *tunnelWall {
	s := &tunnelWall{
		light: palette.light, base: rgb(0x060b13), steel: rgb(0x3e5067),
		ink: linear(palette.ink), dark: linear(asphalt), white: linear(white),
	}
	if s.light {
		s.base, s.steel = rgb(0x8598ad), rgb(0xf9fcff)
	}
	seed := uint32(37)
	for j := range s.noise {
		for i := range s.noise[j] {
			seed = seed*1664525 + 1013904223
			s.noise[j][i] = float32(seed>>24)/255 - .5
		}
	}
	// The tunnel is symmetric, so only the right side is described.
	b := func(x, y, dx, dy float32) beam { return newBeam(x, y, dx, dy, sx, sy) }
	s.ceilingCase, s.ceilingLamp = b(.5, -.866, .055, .032), b(.5, -.866, .026, .015)
	s.wallCase, s.wallLamp = b(.98, .2, -.009, .04), b(.98, .2, -.003, .013)
	for j := range s.ceilingGlow {
		glow := float32((j+1)*(j+1)) * .01
		s.ceilingGlow[j] = b(.5, -.866, glow, glow*.58)
		s.wallGlow[j] = b(.98, .2, -glow*.21, glow)
	}
	s.curb, s.curbLine = b(.8, road, .055, -.036), b(.8, road, .008, -.006)
	s.lane, s.dash, s.reflection = b(.68, road, .009, 0), b(0, road, .015, 0), b(.57, road, .04, 0)
	return s
}

// grain is soft noise with 256 cells per radius.
func (s *tunnelWall) grain(x, y float32) float32 {
	x, y = x*256+4096, y*256+4096
	i, j := int(x), int(y)
	fx, fy := x-float32(i), y-float32(j)
	at := func(i, j int) float32 { return s.noise[j&255][i&255] }
	top := at(i, j) + (at(i+1, j)-at(i, j))*fx
	bottom := at(i, j+1) + (at(i+1, j+1)-at(i, j+1))*fx
	return top + (bottom-top)*fy
}

// shade computes one pixel with the lamps off and on. Cool reflected light
// sits between the ribs, with a darker, grainier road below.
func (s *tunnelWall) shade(x, y float32, wall, lit []byte) {
	grain := s.grain(x, y)
	x = abs(x)
	r := max(.001, hypot(x, y))
	var lum float32
	if y > .75*x {
		u := road * x / y
		lum = .14 + .32*falloff((u-.58)*12) + .16*falloff((u-.75)*65) + .055*grain
	} else {
		v := y / r
		lum = .24 + .25*falloff((v+.55)*5) + .24*falloff((v-.23)*9) +
			.32*falloff((v+.866)*19) + .025*grain
		for _, seam := range [...]float32{-.973, -.76, -.27, .04, .39, .55} {
			if d := abs(v - seam); d < .1 {
				lum += .08*falloff((v-seam-.006)*310) - .14*falloff(d*420)
			}
		}
	}
	lum += .3*falloff(3*r) - .12*r*r
	if s.light {
		lum = .46 + .54*lum
	}
	p := light{color: linear(mix(s.base, s.steel, lum)), blocked: 1}
	if y < 0 {
		c, _ := s.ceilingCase.cover(x, y)
		p.over(s.dark, c*100/255)
		p.store(wall)
		for j := len(s.ceilingGlow) - 1; j >= 0; j-- {
			c, near := s.ceilingGlow[j].cover(x, y)
			p.shine(c * 40 / 255 / float32(j+1) * min(1, near*1.3))
		}
		if c, _ := s.ceilingLamp.cover(x, y); c > 0 {
			p.shine(c)
			p.over(s.white, c*.47)
		}
		p.store(lit)
		return
	}
	c, _ := s.wallCase.cover(x, y)
	p.over(s.dark, c*120/255)
	c, _ = s.curb.cover(x, y)
	p.over(s.dark, c*165/255)
	c, _ = s.curbLine.cover(x, y)
	p.shine(c * 185 / 255)
	c, _ = s.lane.cover(x, y)
	p.over(s.ink, c*105/255)
	p.store(wall)

	c, near := s.dash.cover(x, y)
	p.over(s.ink, c*145/255*min(1, near*1.3))
	c, near = s.reflection.cover(x, y)
	p.shine(c * 16 / 255 * min(1, near*1.3))
	for j := len(s.wallGlow) - 1; j >= 0; j-- {
		c, near := s.wallGlow[j].cover(x, y)
		p.shine(c * 28 / 255 / float32(j+1) * min(1, near*1.3))
	}
	c, _ = s.wallLamp.cover(x, y)
	p.shine(c)
	p.store(lit)
}
