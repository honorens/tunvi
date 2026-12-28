package gui

import (
	"image"
	"strings"

	"gioui.org/f32"
	"gioui.org/io/pointer"
	"gioui.org/io/semantic"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/widget"
	"golang.org/x/exp/shiny/materialdesign/icons"

	"github.com/honorens/tunvi/internal/deploy"
)

func (a *App) rows(gtx layout.Context, page screen) []layout.Widget {
	switch page {
	case screenServers:
		return a.serversScreen(gtx)
	case screenPreferences:
		return a.preferencesScreen()
	case screenOptions:
		return []layout.Widget{
			a.fieldRow(&a.user), a.fieldRow(&a.key),
			a.controls(control{click: &a.serverSettings, name: "VPN settings", glyph: tuneGlyph}),
		}
	case screenServerSettings:
		return []layout.Widget{
			a.option(&a.reality, "Reality mode", "Hides the VPN better from strict networks."),
			a.option(&a.allowRU, "Allow Russian sites", "By default the server blocks these destinations."),
			a.option(&a.replace, "Replace the existing setup", "Creates a new link. Links you already shared stop working."),
		}
	case screenConfirm:
		return a.confirmScreen()
	case screenDone, screenExternal:
		return a.exportScreen(gtx, page == screenDone)
	case screenProblem:
		return a.problemScreen(gtx)
	default:
		return []layout.Widget{
			a.fieldRow(&a.server), a.fieldRow(&a.password), a.fieldRow(&a.domain),
			a.controls(control{click: &a.more, name: "More options", glyph: tuneGlyph},
				control{click: &a.formImport, name: "Import QR code", glyph: qrGlyph},
				control{click: &a.start, name: "Set up my server", glyph: cloudGlyph, primary: true}),
		}
	}
}

func (a *App) fieldRow(f *field) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions { return a.field(gtx, f) }
}

// Settings that affect remote access or invalidate credentials must not be
// guessed from an icon. Keep the switch name and expose the destructive effect.
func (a *App) option(state *widget.Bool, name, detail string) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		p := colors(a.theme)
		return state.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			semantic.Switch.Add(gtx.Ops)
			semantic.LabelOp(a.tr(name)).Add(gtx.Ops)
			semantic.DescriptionOp(a.tr(detail)).Add(gtx.Ops)
			pointer.CursorPointer.Add(gtx.Ops)
			fill := p.surface
			if gtx.Focused(state) {
				fill = mix(fill, p.accent, .12)
			}
			return a.box(gtx, fill, func(gtx layout.Context) layout.Dimensions {
				return layout.Flex{Alignment: layout.Middle, Gap: gtx.Dp(12)}.Layout(gtx,
					layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
						if state == &a.replace && state.Value {
							return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
								layout.Rigid(strong(a.theme, a.tr(name)).Layout),
								layout.Rigid(hint(a.theme, a.tr(detail)).Layout))
						}
						return strong(a.theme, a.tr(name)).Layout(gtx)
					}),
					layout.Rigid(func(gtx layout.Context) layout.Dimensions {
						track, knob, x := p.outline, p.surface, gtx.Dp(4)
						if state.Value {
							track, knob, x = p.accent, p.onAccent, gtx.Dp(24)
						}
						size := image.Pt(gtx.Dp(48), gtx.Dp(28))
						rounded(gtx, size, 14, track)
						defer op.Offset(image.Pt(x, gtx.Dp(4))).Push(gtx.Ops).Pop()
						rounded(gtx, image.Pt(gtx.Dp(20), gtx.Dp(20)), 10, knob)
						return layout.Dimensions{Size: size}
					}))
			})
		})
	}
}

func (a *App) warning(lines ...string) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		p := colors(a.theme)
		return a.box(gtx, mix(p.surface, p.danger, .09), func(gtx layout.Context) layout.Dimensions {
			var children []layout.FlexChild
			for i, line := range lines {
				l := hint(a.theme, a.tr(line))
				if i == 0 {
					l.Color = p.danger
				}
				children = append(children, layout.Rigid(l.Layout))
			}
			return layout.Flex{Axis: layout.Vertical, Gap: gtx.Dp(4)}.Layout(gtx, children...)
		})
	}
}

func (a *App) confirmScreen() []layout.Widget {
	th, i := a.theme, a.inspection
	var rows []layout.Widget
	if !i.Known {
		rows = append(rows,
			strong(th, i.Request.Target()).Layout,
			hint(th, a.tr("Verify the SSH fingerprint")).Layout,
			selectable(code(th, i.Fingerprint, 14), &a.fingerprint).Layout,
		)
	}
	accept := control{click: &a.accept, name: "Yes, continue", glyph: checkGlyph, primary: true}
	if i.DNS != nil {
		rows = append(rows, a.warning(i.DNS.Title, i.DNS.Fix))
		accept.name, accept.danger = "Continue anyway", true
	}
	return append(rows, a.controls(accept))
}

func (a *App) copyAction(gtx layout.Context, click *widget.Clickable) control {
	c := control{click: click, name: "Copy", glyph: copyGlyph, text: true}
	if !a.copiedAt.IsZero() && gtx.Now.Sub(a.copiedAt) < copiedFor {
		c.name, c.glyph, c.selected = "Copied", checkGlyph, true
	}
	return c
}

func (a *App) exportScreen(gtx layout.Context, installed bool) []layout.Widget {
	var rows []layout.Widget
	qr := a.vpn.exportQR
	if installed {
		qr = a.qr
		if w := a.result.Warning; w != nil {
			rows = append(rows, a.warning(w.Title, w.Fix))
		}
	}
	if qr.Size().X > 0 {
		rows = append(rows, func(gtx layout.Context) layout.Dimensions {
			return layout.Center.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
				return qrCode(gtx, qr)
			})
		})
	}
	var actions []control
	if a.shareProfile().IsValid() {
		actions = append(actions, a.shareControls(gtx)...)
	}
	if a.opts.VPN == nil {
		// External VPN clients accept the raw profile, not Tunvi invitations.
		raw := a.copyAction(gtx, &a.copyLink)
		raw.text = len(actions) == 0
		actions = append(actions, raw)
	}
	if len(actions) > 0 {
		rows = append(rows, a.controls(actions...))
		rows = append(rows, hint(a.theme, a.tr("Share only with someone you trust.")).Layout)
	}
	if a.export.problem != "" {
		rows = append(rows, a.warning(a.export.problem, ""))
	}
	if installed && a.opts.VPN != nil && a.vpn.canConnect(a.vpnSnapshot()) && !a.vpn.loading {
		rows = append(rows, a.controls(control{click: &a.vpn.fromResult, name: "Connect on this device", glyph: powerGlyph, primary: true}))
	}
	if a.opts.VPN == nil {
		for i, c := range a.opts.Clients {
			glyph := computerGlyph
			switch c.Device {
			case "Android":
				glyph = androidGlyph
			case "iPhone, iPad":
				glyph = iphoneGlyph
			}
			rows = append(rows, a.row(&a.clients[i], c.Name, a.tr(c.Device), glyph, downloadGlyph, false))
		}
		if a.openByHand != "" {
			rows = append(rows, selectable(code(a.theme, a.openByHand, 13), &a.linkText).Layout)
		}
	}
	return rows
}

var (
	computerGlyph = vectorGlyph(icons.HardwareComputer)
	androidGlyph  = vectorGlyph(icons.ActionAndroid)
	iphoneGlyph   = vectorGlyph(icons.HardwarePhoneIPhone)
)

func qrCode(gtx layout.Context, qr paint.ImageOp) layout.Dimensions {
	modules := qr.Size().X
	const quiet = 4
	// A four-module quiet zone and integer scaling keep exports scannable.
	scale := min(gtx.Constraints.Max.X, gtx.Dp(300)) / (modules + 2*quiet)
	if scale == 0 || modules == 0 {
		return layout.Dimensions{}
	}
	size := scale * (modules + 2*quiet)
	rounded(gtx, image.Pt(size, size), 6, white)
	defer op.Offset(image.Pt(scale*quiet, scale*quiet)).Push(gtx.Ops).Pop()
	defer clip.Rect{Max: image.Pt(scale*modules, scale*modules)}.Push(gtx.Ops).Pop()
	defer op.Affine(f32.Affine2D{}.Scale(f32.Point{}, f32.Pt(float32(scale), float32(scale)))).Push(gtx.Ops).Pop()
	qr.Add(gtx.Ops)
	paint.PaintOp{}.Add(gtx.Ops)
	return layout.Dimensions{Size: image.Pt(size, size)}
}

func (a *App) problemScreen(gtx layout.Context) []layout.Widget {
	p := a.problem
	actions := []control{{click: &a.again, name: "Try again", glyph: retryGlyph, primary: true}}
	if p.Code == deploy.CodeExists {
		actions = append(actions, control{click: &a.serverSettings, name: "Review VPN settings", glyph: tuneGlyph})
	}
	if len(a.log) != 0 {
		actions = append(actions, control{click: &a.details, name: "Show technical details", glyph: detailsGlyph, selected: a.showDetails})
	}
	rows := []layout.Widget{a.warning(p.Title, p.Fix), a.controls(actions...)}
	if a.showDetails {
		lines := a.log[max(0, len(a.log)-30):]
		rows = append(rows, selectable(code(a.theme, strings.Join(lines, "\n"), 12), &a.logText).Layout,
			a.controls(a.copyAction(gtx, &a.copyLog)))
	}
	return rows
}
