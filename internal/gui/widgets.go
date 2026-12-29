package gui

import (
	"fmt"
	"image"
	"image/color"
	"slices"
	"time"

	"gioui.org/f32"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/io/semantic"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"
	"gioui.org/widget"
	"gioui.org/widget/material"
	"golang.org/x/exp/shiny/materialdesign/icons"
)

const corner = unit.Dp(16)

var (
	backGlyph        = vectorGlyph(icons.NavigationArrowBack)
	checkGlyph       = vectorGlyph(icons.NavigationCheck)
	cloudGlyph       = vectorGlyph(icons.FileCloudUpload)
	copyGlyph        = vectorGlyph(icons.ContentContentCopy)
	deleteGlyph      = vectorGlyph(icons.ActionDelete)
	detailsGlyph     = vectorGlyph(icons.ActionCode)
	downloadGlyph    = vectorGlyph(icons.FileFileDownload)
	fingerprintGlyph = vectorGlyph(icons.ActionFingerprint)
	globeGlyph       = vectorGlyph(icons.ActionLanguage)
	keyGlyph         = vectorGlyph(icons.CommunicationVPNKey)
	personGlyph      = vectorGlyph(icons.SocialPersonOutline)
	tuneGlyph        = vectorGlyph(icons.ImageTune)
)

func rounded(gtx layout.Context, size image.Point, radius unit.Dp, c color.NRGBA) {
	paint.FillShape(gtx.Ops, c, clip.UniformRRect(image.Rectangle{Max: size}, gtx.Dp(radius)).Op(gtx.Ops))
}

func border(gtx layout.Context, size image.Point, inset, radius, width unit.Dp, c color.NRGBA) {
	line := float32(max(1, gtx.Dp(width)))
	edge := float32(gtx.Dp(inset)) - line/2
	r, to := float32(gtx.Dp(radius))+line/2, layout.FPt(size)
	frame(gtx, f32.Pt(edge, edge), to.Sub(f32.Pt(edge, edge)), f32.Pt(r, r), line, c)
}

// ring is a circle or ellipse around the origin with the line centered on radius.
func ring(gtx layout.Context, radius f32.Point, width float32, c color.NRGBA) {
	outer := radius.Add(f32.Pt(width/2, width/2))
	frame(gtx, outer.Mul(-1), outer, outer, width, c)
}

// frame fills the space between a rounded rectangle and the same one inset by
// width. Unlike a stroke it needs no flattening, which Gio repeats on the
// processor for every frame.
func frame(gtx layout.Context, from, to, radius f32.Point, width float32, c color.NRGBA) {
	size := to.Sub(from)
	if size.X <= 0 || size.Y <= 0 {
		return
	}
	radius = f32.Pt(min(radius.X, size.X/2), min(radius.Y, size.Y/2))
	var p clip.Path
	p.Begin(gtx.Ops)
	addRounded(&p, from, to, radius, false)
	if 2*width < min(size.X, size.Y) {
		w := f32.Pt(width, width)
		addRounded(&p, from.Add(w), to.Sub(w), f32.Pt(max(0, radius.X-width), max(0, radius.Y-width)), true)
	}
	paint.FillShape(gtx.Ops, c, clip.Outline{Path: p.End()}.Op())
}

// addRounded adds a closed contour. A reversed one cuts a hole.
func addRounded(p *clip.Path, a, b, r f32.Point, reverse bool) {
	const round = .5522848 // a cubic with these control points is nearly circular
	k := f32.Pt(r.X*(1-round), r.Y*(1-round))
	// Per corner: where the curve starts and ends, with the control points between.
	corners := [4][4]f32.Point{
		{f32.Pt(a.X, a.Y+r.Y), f32.Pt(a.X, a.Y+k.Y), f32.Pt(a.X+k.X, a.Y), f32.Pt(a.X+r.X, a.Y)},
		{f32.Pt(b.X-r.X, a.Y), f32.Pt(b.X-k.X, a.Y), f32.Pt(b.X, a.Y+k.Y), f32.Pt(b.X, a.Y+r.Y)},
		{f32.Pt(b.X, b.Y-r.Y), f32.Pt(b.X, b.Y-k.Y), f32.Pt(b.X-k.X, b.Y), f32.Pt(b.X-r.X, b.Y)},
		{f32.Pt(a.X+r.X, b.Y), f32.Pt(a.X+k.X, b.Y), f32.Pt(a.X, b.Y-k.Y), f32.Pt(a.X, b.Y-r.Y)},
	}
	if reverse {
		slices.Reverse(corners[:])
		for i := range corners {
			slices.Reverse(corners[i][:])
		}
	}
	p.MoveTo(corners[0][0])
	for _, c := range corners {
		p.LineTo(c[0])
		p.CubeTo(c[1], c[2], c[3])
	}
	p.Close()
}

func icon(glyph inputGlyph, ink color.NRGBA, side unit.Dp) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		n := min(gtx.Dp(side), gtx.Constraints.Max.X, gtx.Constraints.Max.Y)
		gtx.Constraints = layout.Exact(image.Pt(n, n))
		return glyph(gtx, ink)
	}
}

func glyphAt(gtx layout.Context, at image.Point, size int, glyph inputGlyph, ink color.NRGBA) {
	if size < 1 {
		return
	}
	defer op.Offset(at.Sub(image.Pt(size/2, size/2))).Push(gtx.Ops).Pop()
	gtx.Constraints = layout.Exact(image.Pt(size, size))
	glyph(gtx, ink)
}

type control struct {
	click    *widget.Clickable
	name     string
	glyph    inputGlyph
	text     bool // shows the name next to the icon, not only while hovering
	caption  bool // shows the name under the icon
	primary  bool
	selected bool
	danger   bool
}

func (a *App) controls(items ...control) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		children := make([]layout.FlexChild, 0, len(items))
		for _, item := range items {
			children = append(children, layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
				height := gtx.Dp(56)
				if item.caption {
					height = gtx.Dp(68)
				}
				return a.button(gtx, item, height, false)
			}))
		}
		return layout.Flex{Gap: gtx.Dp(10)}.Layout(gtx, children...)
	}
}

func (a *App) button(gtx layout.Context, item control, height int, round bool) layout.Dimensions {
	size := image.Pt(gtx.Constraints.Max.X, height)
	if round {
		size.X = height
	}
	gtx.Constraints = layout.Exact(size)
	p := colors(a.theme)
	render := func(gtx layout.Context) layout.Dimensions {
		semantic.Button.Add(gtx.Ops)
		semantic.LabelOp(a.tr(item.name)).Add(gtx.Ops)
		semantic.SelectedOp(item.selected).Add(gtx.Ops)
		fill, ink, line := p.surface, p.ink, p.outline
		if round {
			fill, line = alpha(p.bg, 208), alpha(p.ink, 60)
		}
		if item.selected {
			fill, ink, line = mix(p.surface, p.accent, .14), p.accentInk, p.accentInk
		}
		if item.primary {
			fill, ink, line = p.accent, p.onAccent, p.accent
		}
		if item.danger {
			ink, line = p.danger, p.danger
			fill = mix(p.surface, p.danger, .10)
		}
		if item.click != nil && gtx.Enabled() {
			pointer.CursorPointer.Add(gtx.Ops)
			a.tooltip.hover(gtx, item.click, a.tr(item.name))
			switch {
			case item.click.Pressed():
				fill, line = mix(fill, ink, .16), ink
			case a.active(gtx, item.click):
				line, fill = p.ink, mix(fill, ink, .08)
			}
		}
		radius := corner
		if round {
			radius = gtx.Metric.PxToDp(height / 2)
		}
		rounded(gtx, size, radius, fill)
		focused := item.click != nil && gtx.Focused(item.click)
		if line = p.buttonOutline(line, focused); line.A != 0 {
			border(gtx, size, 1, radius-1, 1, line)
		}
		n := min(gtx.Dp(24), size.X/2, height/2)
		if item.click != nil && !a.prefs.ReducedMotion {
			// Compress on contact, then spring back even when the pointer
			// was released between frames.
			if history := item.click.History(); len(history) > 0 {
				last := history[len(history)-1]
				elapsed := gtx.Now.Sub(last.Start)
				if !last.Cancelled && elapsed < 200*time.Millisecond {
					t := max(0, float32(elapsed)/float32(200*time.Millisecond))
					n -= int(float32(n) * .16 * 4 * t * (1 - t))
					gtx.Execute(op.InvalidateCmd{})
				}
			}
		}
		if item.caption {
			a.underlined(gtx, item, n, ink)
		} else if item.text {
			a.captioned(gtx, item, n, ink)
		} else {
			glyphAt(gtx, size.Div(2), n, item.glyph, ink)
		}
		return layout.Dimensions{Size: size}
	}
	if item.click == nil {
		return render(gtx)
	}
	return item.click.Layout(gtx, render)
}

// underlined puts the name under the icon, for a choice between equal ways.
func (a *App) underlined(gtx layout.Context, item control, side int, ink color.NRGBA) {
	size := gtx.Constraints.Max
	glyphAt(gtx, image.Pt(size.X/2, gtx.Dp(25)), side, item.glyph, ink)
	defer op.Offset(image.Pt(gtx.Dp(2), gtx.Dp(43))).Push(gtx.Ops).Pop()
	gtx.Constraints = layout.Constraints{Max: image.Pt(max(0, size.X-gtx.Dp(4)), size.Y)}
	l := label(a.theme, 12, a.tr(item.name))
	l.Color, l.MaxLines = ink, 1
	centered(l)(gtx)
}

// captioned centers the icon together with its name.
func (a *App) captioned(gtx layout.Context, item control, side int, ink color.NRGBA) {
	size := gtx.Constraints.Max
	layout.Center.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		return layout.Flex{Alignment: layout.Middle, Gap: gtx.Dp(10)}.Layout(gtx,
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				glyphAt(gtx, image.Pt(side/2, side/2), side, item.glyph, ink)
				return layout.Dimensions{Size: image.Pt(side, side)}
			}),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				gtx.Constraints.Max.X = max(0, size.X-side-gtx.Dp(34))
				l := strong(a.theme, a.tr(item.name))
				l.Color, l.MaxLines = ink, 1
				return l.Layout(gtx)
			}))
	})
}

func (a *App) box(gtx layout.Context, c color.NRGBA, w layout.Widget) layout.Dimensions {
	return layout.Background{}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		rounded(gtx, gtx.Constraints.Min, corner, c)
		return layout.Dimensions{Size: gtx.Constraints.Min}
	}, func(gtx layout.Context) layout.Dimensions {
		return layout.UniformInset(16).Layout(gtx, w)
	})
}

// A row is one keyboard and screen-reader target, even with two icons.
func (a *App) row(click *widget.Clickable, name, description string, left, right inputGlyph, selected bool) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		if click == nil {
			gtx = gtx.Disabled()
		}
		render := func(gtx layout.Context) layout.Dimensions {
			p := colors(a.theme)
			fill, ink := p.surface, p.muted
			if selected {
				fill, ink = mix(fill, p.accent, .13), p.accentInk
			}
			if click != nil {
				semantic.Button.Add(gtx.Ops)
				pointer.CursorPointer.Add(gtx.Ops)
				if a.active(gtx, click) {
					fill = mix(fill, p.ink, .1)
				}
			}
			semantic.LabelOp(name).Add(gtx.Ops)
			semantic.DescriptionOp(description).Add(gtx.Ops)
			semantic.SelectedOp(selected).Add(gtx.Ops)
			return a.box(gtx, fill, func(gtx layout.Context) layout.Dimensions {
				l := strong(a.theme, name)
				l.MaxLines = 2
				return layout.Flex{Alignment: layout.Middle, Gap: gtx.Dp(12)}.Layout(gtx,
					layout.Rigid(icon(left, ink, 24)),
					layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
						gtx.Constraints.Min.Y = 0 // centered in a row of any height
						return l.Layout(gtx)
					}),
					layout.Rigid(icon(right, ink, 22)),
				)
			})
		}
		if click == nil {
			return render(gtx)
		}
		return click.Layout(gtx, render)
	}
}

type field struct {
	widget.Editor
	label, placeholder, help string
	problem                  string
	mono                     bool
	large                    bool // digits that are compared with another screen
	glyph                    inputGlyph
	paste                    widget.Clickable
	pasteLimit               int
	pasteTag                 *pasteRequest
}

func newField(label, placeholder, help string, kind key.InputHint) field {
	return field{
		Editor: widget.Editor{SingleLine: true, Submit: true, InputHint: kind},
		label:  label, placeholder: placeholder, help: help,
	}
}

func (a *App) field(gtx layout.Context, f *field) layout.Dimensions {
	return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			semantic.DescriptionOp(a.tr(f.help)).Add(gtx.Ops)
			return a.input(gtx, f)
		}),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			if f.problem == "" {
				return layout.Dimensions{}
			}
			l := hint(a.theme, a.tr(f.problem))
			l.Color = colors(a.theme).danger
			return layout.Inset{Top: 6, Left: 12, Right: 12}.Layout(gtx, l.Layout)
		}),
	)
}

func (a *App) input(gtx layout.Context, f *field) layout.Dimensions {
	p := colors(a.theme)
	line, width := p.outline, unit.Dp(1)
	if gtx.Focused(&f.Editor) {
		line, width = p.accentInk, 2
	}
	if f.problem != "" {
		line = p.danger
	}
	name := a.tr(f.label)
	return layout.Background{}.Layout(gtx,
		func(gtx layout.Context) layout.Dimensions {
			size := gtx.Constraints.Min
			rounded(gtx, size, corner, p.surface)
			border(gtx, size, 1, corner-1, width, line)
			return layout.Dimensions{Size: size}
		},
		func(gtx layout.Context) layout.Dimensions {
			gtx.Constraints.Min = image.Pt(gtx.Constraints.Max.X, min(gtx.Dp(56), gtx.Constraints.Max.Y))
			return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
				layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					if f.glyph == nil {
						return layout.Dimensions{Size: image.Pt(gtx.Dp(16), 0)}
					}
					gtx.Constraints = layout.Exact(image.Pt(gtx.Dp(48), gtx.Dp(48)))
					return layout.Center.Layout(gtx, icon(f.glyph, p.muted, 21))
				}),
				layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
					// The editor takes its natural height and the row centers it.
					// A minimum height would leave the text at the top of the box.
					gtx.Constraints.Min.Y = 0
					return layout.Inset{Top: 10, Bottom: 10}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
						semantic.LabelOp(name).Add(gtx.Ops)
						e := material.Editor(a.theme, &f.Editor, a.tr(f.placeholder))
						e.TextSize, e.HintColor, e.SelectionColor = 17, p.muted, alpha(p.accent, 0x60)
						if f.mono {
							e.TextSize, e.Font.Typeface = 14, overpassMono+", "+e.Font.Typeface
						}
						if f.large {
							gtx.Locale = digitLocale
							e.TextSize, e.Font.Typeface = min(28, digitSize(gtx, len(groupDigits("000000000000")))), overpassMono+", "+e.Font.Typeface
						}
						if !f.SingleLine {
							gtx.Constraints.Max.Y = min(gtx.Constraints.Max.Y, gtx.Sp(88))
						}
						return e.Layout(gtx)
					})
				}),
				layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					return a.iconButton(gtx, &f.paste, fmt.Sprintf(a.tr("Paste into %s"), name), "Paste", pasteGlyph)
				}),
			)
		},
	)
}
