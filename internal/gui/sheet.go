package gui

import (
	"image"
	"math"
	"time"

	"gioui.org/f32"
	"gioui.org/io/event"
	"gioui.org/io/pointer"
	"gioui.org/io/semantic"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/widget"
	"gioui.org/widget/material"
)

// A sheet retains its outgoing page while animating away. Only the current
// page can receive input. Desktop uses the same contents in a centered modal.
type sheet struct {
	page             screen
	start, value, to float32
	since            time.Time
	shade, shield    widget.Clickable
	swipe            swipe
}

type swipe struct {
	down, dragging bool
	id             pointer.ID
	origin         f32.Point
	at             time.Duration
}

func (s *sheet) transition(page screen, now time.Time) {
	s.start, s.since = s.value, now
	s.swipe = swipe{}
	if page.panel() {
		s.page, s.to = page, 1
	} else {
		s.to = 0
	}
}

func (s *sheet) advance(now time.Time, reduced bool) float32 {
	if s.swipe.dragging {
		return s.value
	}
	t := min(1, max(0, float32(now.Sub(s.since).Seconds()/.24)))
	if reduced || t >= 1 {
		s.value = s.to
	} else {
		s.value = s.start + (s.to-s.start)*(1-(1-t)*(1-t)*(1-t))
	}
	return s.value
}

func (a *App) swipeEnabled() bool {
	return a.opts.Phone && (a.screen == screenWelcome || a.screen == screenImport && !a.scanner.busy() ||
		a.screen == screenServers || a.screen == screenPreferences)
}

func (a *App) registerSwipe(gtx layout.Context) {
	if a.swipeEnabled() {
		// Observe alongside the controls. Only a horizontal pan may grab
		// the pointer; taps and vertical list scrolling remain native to Gio.
		defer pointer.PassOp{}.Push(gtx.Ops).Pop()
		event.Op(gtx.Ops, &a.sheet.swipe)
	}
}

func drawerWidth(gtx layout.Context) int {
	return min(gtx.Dp(384), max(1, gtx.Constraints.Max.X-gtx.Dp(48)))
}

func (a *App) updateSheet(gtx layout.Context) {
	s := &a.sheet
	g := &s.swipe
	if a.swipeEnabled() {
		for {
			ev, ok := gtx.Event(pointer.Filter{Target: g, Kinds: pointer.Press | pointer.Drag | pointer.Release | pointer.Cancel})
			if !ok {
				break
			}
			e := ev.(pointer.Event)
			switch e.Kind {
			case pointer.Press:
				if !g.down && (s.value == 0 || s.value == 1) {
					*g = swipe{down: true, id: e.PointerID, origin: e.Position, at: e.Time}
				}
			case pointer.Cancel:
				if g.dragging {
					s.transition(a.screen, gtx.Now)
				}
				*g = swipe{}
			case pointer.Drag, pointer.Release:
				if !g.down || e.PointerID != g.id {
					continue
				}
				dx, dy := e.Position.X-g.origin.X, e.Position.Y-g.origin.Y
				ax, ay := max(dx, -dx), max(dy, -dy)
				if !g.dragging {
					slop := float32(gtx.Dp(12))
					if ay >= slop && ay >= ax || e.Kind == pointer.Release {
						g.down = false
						continue
					}
					if ax < slop || ax < 1.3*ay {
						continue
					}
					if !a.screen.panel() {
						s.page = screenServers
						if dx < 0 {
							s.page = screenPreferences
						}
						a.list.Position = layout.Position{}
					}
					g.dragging = true
					gtx.Execute(pointer.GrabCmd{Tag: g, ID: g.id})
				}
				if s.page == screenPreferences {
					dx = -dx
				}
				opening := !a.screen.panel()
				if !opening {
					dx = -dx
				}
				fraction := min(1, max(0, dx/float32(drawerWidth(gtx))))
				s.value = fraction
				if !opening {
					s.value = 1 - fraction
				}
				if e.Kind == pointer.Release {
					flick := e.Time-g.at < 320*time.Millisecond && dx >= float32(gtx.Dp(36))
					switch {
					case fraction < .32 && !flick:
						s.transition(a.screen, gtx.Now)
					case opening:
						a.show(s.page)
					default:
						a.dismissPanel()
					}
				}
			}
		}
	}
	if s.shade.Clicked(gtx) && a.screen.panel() && !g.dragging {
		hideKeyboard(gtx)
		a.dismissPanel()
	}
}

func (a *App) drawSheet(gtx layout.Context, safe layout.Inset, amount float32) {
	s, p := &a.sheet, colors(a.theme)
	screenSize := gtx.Constraints.Max
	if a.screen != s.page || s.swipe.dragging {
		gtx = gtx.Disabled()
	}
	s.shade.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		paint.Fill(gtx.Ops, alpha(rgb(0x030810), uint8(158*amount)))
		return layout.Dimensions{Size: screenSize}
	})
	width := min(gtx.Dp(432), max(1, screenSize.X-gtx.Dp(32)))
	height := max(1, screenSize.Y-gtx.Dp(48))
	contentInset := layout.Inset{}
	if a.opts.Phone {
		width, height = drawerWidth(gtx), screenSize.Y
		contentInset = safe
		if s.page == screenPreferences {
			contentInset.Left = 0
		} else {
			contentInset.Right = 0
		}
	}
	gtx.Constraints = layout.Constraints{Min: image.Pt(width, 0), Max: image.Pt(width, height)}
	if a.opts.Phone {
		gtx.Constraints.Min.Y = height
	}
	rec := op.Record(gtx.Ops)
	size := contentInset.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		return a.panelContent(gtx, s.page)
	}).Size
	content := rec.Stop()
	at := screenSize.Sub(size).Div(2)
	radius := gtx.Dp(28)
	shape := clip.UniformRRect(image.Rectangle{Max: size}, radius)
	if a.opts.Phone {
		shift := int(math.Round(float64(1-amount) * float64(width)))
		at.X, at.Y = -shift, 0
		if s.page == screenPreferences {
			at.X = screenSize.X - width + shift
			shape.NE, shape.SE = 0, 0
		} else {
			shape.NW, shape.SW = 0, 0
		}
	} else {
		at.Y += int(float32(gtx.Dp(18)) * (1 - amount))
		if amount < 1 {
			defer paint.PushOpacity(gtx.Ops, amount).Pop()
		}
	}
	defer op.Offset(at).Push(gtx.Ops).Pop()
	defer shape.Push(gtx.Ops).Pop()
	s.shield.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		paint.Fill(gtx.Ops, mix(p.bg, p.surface, .4))
		stroke(gtx, shape.Path(gtx.Ops), float32(gtx.Dp(2)), alpha(p.outline, 160))
		return layout.Dimensions{Size: size}
	})
	content.Add(gtx.Ops)
}

func (a *App) panelContent(gtx layout.Context, page screen) layout.Dimensions {
	glyph, name := serverGlyph, "Servers"
	switch page {
	case screenPreferences:
		glyph, name = prefsGlyph, "Settings"
	case screenForm:
		glyph, name = cloudGlyph, "New VPN"
	case screenOptions, screenServerSettings:
		glyph, name = tuneGlyph, "VPN settings"
	case screenConfirm:
		glyph, name = fingerprintGlyph, "Is this your server?"
	case screenDone, screenExternal:
		glyph, name = qrGlyph, "Scan on another device"
	case screenProblem:
		glyph, name = alertGlyph, "The tunnel is blocked"
	}
	semantic.DescriptionOp(a.tr(name)).Add(gtx.Ops)
	children := []layout.FlexChild{
		// Back is always at the top left and Close at the top right. They stay
		// pinned, even with the software keyboard.
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return layout.UniformInset(8).Layout(gtx, func(gtx layout.Context) layout.Dimensions {
				return layout.Flex{Alignment: layout.Middle, Spacing: layout.SpaceBetween}.Layout(gtx,
					layout.Rigid(func(gtx layout.Context) layout.Dimensions {
						if _, ok := a.parent(page); !ok {
							return layout.Dimensions{Size: image.Pt(gtx.Dp(48), gtx.Dp(48))}
						}
						return a.iconButton(gtx, &a.back, a.tr("Back"), "Back", backGlyph)
					}),
					layout.Rigid(icon(glyph, colors(a.theme).muted, 24)),
					layout.Rigid(func(gtx layout.Context) layout.Dimensions {
						return a.iconButton(gtx, &a.dismiss, a.tr("Close"), "Close", cancelGlyph)
					}),
				)
			})
		}),
		layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
			if !a.opts.Phone {
				gtx.Constraints.Min.Y = 0
			}
			rows := a.rows(gtx, page)
			l := material.List(a.theme, &a.list)
			l.AnchorStrategy = material.Overlay
			l.Indicator.MinorWidth, l.Indicator.Color = 3, alpha(colors(a.theme).muted, 110)
			return l.Layout(gtx, len(rows), func(gtx layout.Context, i int) layout.Dimensions {
				pad := layout.Inset{Left: 20, Right: 20, Bottom: 12}
				if i == len(rows)-1 {
					pad.Bottom = 24
				}
				return pad.Layout(gtx, rows[i])
			})
		}),
	}
	if page == screenServers {
		// Adding a server stays in place however long the list is.
		children = append(children, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return layout.Inset{Left: 20, Right: 20, Top: 4, Bottom: 20}.Layout(gtx, a.addServerRow())
		}))
	}
	return layout.Flex{Axis: layout.Vertical}.Layout(gtx, children...)
}
