package gui

import (
	"image"
	"image/color"

	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/paint"
)

const (
	faceReach  = .62 // radius of the face with the light around it, in dial diameters
	waveReach  = .665
	waveTexels = 144
	// A face that changes in every frame is drafted at this size.
	draftTexels = 224
)

// bakeWave draws a ripple that leaves the dial while phase goes from 0 to 1.
// It is soft, so a tiny image is enough and may change in every frame.
func bakeWave(tint color.NRGBA, phase float32) paint.ImageOp {
	const n = waveTexels
	const unit = n / (2 * waveReach) // texels per diameter
	img := image.NewNRGBA(image.Rect(0, 0, n, n))
	radius, strength := .505+.15*phase, 110*(1-phase)*(1-phase)
	for j := range n / 2 {
		y := (float32(j) + .5 - n/2) / unit
		for i := range n / 2 {
			x := (float32(i) + .5 - n/2) / unit
			if q := x*x + y*y; q < .48*.48 || q > waveReach*waveReach {
				continue
			}
			crest := 1 - abs(hypot(x, y)-radius)*unit/1.2
			if crest <= 0 {
				continue
			}
			c := alpha(tint, uint8(strength*crest))
			for _, at := range [...]image.Point{{X: i, Y: j}, {X: n - 1 - i, Y: j}, {X: i, Y: n - 1 - j}, {X: n - 1 - i, Y: n - 1 - j}} {
				img.SetNRGBA(at.X, at.Y, c)
			}
		}
	}
	return paint.NewImageOp(img)
}

// dialLook is everything that the image of the dial depends on.
type dialLook struct {
	side int
	tint color.NRGBA
	lit  bool // a filled button rather than a dark disk
	open bool // leaves room for a progress arc instead of the inner ring
}

// dialFace keeps the image of the dial. Copying one is much cheaper for a weak
// GPU than several large circles.
type dialFace struct {
	look   dialLook
	sharp  bool
	moving bool // it changed in the last frame, too
	image  paint.ImageOp
}

// draw centers the face on the origin.
func (f *dialFace) draw(gtx layout.Context, look dialLook) {
	size := 2 * int(faceReach*float32(look.side)+1)
	// A single change, such as hovering, is worth a sharp image at once. While
	// color or size keep changing, drafts do until they settle.
	changed := f.look != look
	sharp := !changed || !f.moving
	if changed || sharp && !f.sharp {
		texels := size
		if !sharp {
			texels = min(size, draftTexels)
		}
		f.look, f.sharp, f.image = look, sharp, bakeFace(look, texels)
	}
	f.moving = changed
	if f.sharp {
		defer op.Offset(image.Pt(-size/2, -size/2)).Push(gtx.Ops).Pop()
		f.image.Add(gtx.Ops)
		paint.PaintOp{}.Add(gtx.Ops)
		return
	}
	drawTexture(gtx, f.image, float32(size), float32(size))
}

func bakeFace(look dialLook, texels int) paint.ImageOp {
	img := image.NewRGBA(image.Rect(0, 0, texels, texels))
	size := 2 * int(faceReach*float32(look.side)+1)
	unit := float32(look.side) * float32(texels) / float32(size) // texels per diameter
	disk, tint := linear(mix(asphalt, surface, .42)), linear(look.tint)
	top, bottom := linear(mix(look.tint, white, .26)), linear(mix(look.tint, asphalt, .09))
	eachRow(texels, func(j int) {
		y := (float32(j) + .5 - float32(texels)/2) / unit
		var face [3]float32
		for i := range face {
			face[i] = top[i] + (bottom[i]-top[i])*min(1, max(0, y/.86+.5))
		}
		for i := range texels {
			q := hypot((float32(i)+.5-float32(texels)/2)/unit, y)
			if q > faceReach {
				continue
			}
			line := func(radius, width float32) float32 { return coverage(width/2-abs(q-radius), unit) }
			var p light
			glow := (faceReach - q) / (faceReach - .49)
			p.over(tint, min(1, glow*glow)*52/255)
			p.over(disk, coverage(.5-q, unit))
			p.over(tint, line(.495, .008)*165/255)
			p.over(tint, line(.46, .016)*48/255)
			if !look.open {
				p.over(tint, line(.46, .012))
			}
			if look.lit {
				p.over(face, coverage(.43-q, unit))
			}
			p.store(img.Pix[j*img.Stride+4*i:])
		}
	})
	return paint.NewImageOp(img)
}
