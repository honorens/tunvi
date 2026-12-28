package gui

import (
	"image"
	"image/color"

	"gioui.org/font"
	"gioui.org/io/pointer"
	"gioui.org/io/semantic"
	"gioui.org/layout"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/text"
	"gioui.org/widget"
	"gioui.org/widget/material"
	"golang.org/x/exp/shiny/materialdesign/icons"

	"github.com/honorens/tunvi/internal/vpn"
)

var (
	serverGlyph = vectorGlyph(icons.DeviceStorage)
	tunnelGlyph = vectorGlyph(icons.ActionLockOutline)
	powerGlyph  = vectorGlyph(icons.ActionPowerSettingsNew)
	cancelGlyph = vectorGlyph(icons.NavigationClose)
	addGlyph    = vectorGlyph(icons.ContentAdd)
	helpGlyph   = vectorGlyph(icons.ActionHelpOutline)
	prefsGlyph  = vectorGlyph(icons.ActionSettings)
	langGlyph   = vectorGlyph(icons.ActionLanguage)
	themeGlyph  = vectorGlyph(icons.ActionSettingsBrightness)
	linkGlyph   = vectorGlyph(icons.ContentLink)
	cameraGlyph = vectorGlyph(icons.ImagePhotoCamera)
	imageGlyph  = vectorGlyph(icons.ImagePhotoLibrary)
	nextGlyph   = vectorGlyph(icons.NavigationChevronRight)
	backGlyph   = vectorGlyph(icons.NavigationArrowBack)
)

func (a *App) backTitle(name, backLabel string, actions ...layout.Widget) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		children := []layout.FlexChild{
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return inputIcon(gtx, a.theme, &a.back, a.tr(backLabel), backGlyph)
			}),
			layout.Rigid(gap(4)),
			layout.Flexed(1, title(a.theme, a.tr(name)).Layout),
		}
		for _, action := range actions {
			children = append(children, layout.Rigid(action))
		}
		return layout.Flex{Alignment: layout.Middle}.Layout(gtx, children...)
	}
}

func (a *App) welcomeScreen(viewport layout.Context) []layout.Widget {
	th, v := a.theme, &a.vpn
	status, detail, action := "External VPN app required", "", "Use a VPN app"
	click, glyph, accent := &a.existingServer, tunnelGlyph, colors(th).accent
	warning := ""
	s := a.vpnSnapshot()
	if a.opts.VPN != nil {
		status, action, glyph = vpnStatus(s.State), a.importLabel(), a.importGlyph()
		code := s.Code
		if v.command != vpn.CodeOK {
			code = v.command
		}
		if code != vpn.CodeOK {
			warning = code.Error()
		}
		switch s.State {
		case vpn.AwaitingPermission, vpn.Connecting:
			action, click, glyph = "Cancel connection", &v.cancelConnect, cancelGlyph
		case vpn.Connected, vpn.Reconnecting:
			action, click, glyph = "Disconnect", &v.stop, powerGlyph
			if s.State == vpn.Connected {
				accent = colors(th).success
			}
		case vpn.Disconnecting:
			click, action, glyph = nil, "Disconnecting", powerGlyph
		default:
			switch {
			case !v.canConnect(s):
				action, click, glyph = "Stop VPN", &v.stop, powerGlyph
			case v.vaultBusy:
				click, action = nil, "Loading profiles…"
			case v.selected != nil:
				action, click, glyph = "Connect", &v.connect, powerGlyph
			}
		}
		if canSelect(s) && v.selected != nil {
			detail = v.selected.profile.Label()
		} else if v.active != nil {
			detail = v.active.profile.Label()
		}
	} else if v.vaultBusy {
		click, action = nil, "Loading profiles…"
	} else if v.selected == nil {
		action, glyph = a.importLabel(), a.importGlyph()
	} else {
		detail = v.selected.profile.Label()
	}
	var rows []layout.Widget
	if v.selected != nil || warning != "" || s.State != vpn.Idle {
		rows = append(rows, a.centered(a.tr(status), true))
	}
	if detail != "" {
		rows = append(rows, gap(4), a.centered(detail, false))
	}
	// The list gives items unbounded height. Size the icon against the safe
	// viewport instead, preserving room for both actions in landscape.
	available := viewport.Constraints.Max.Y - viewport.Dp(224)
	if len(rows) != 0 {
		available -= viewport.Dp(68)
	}
	diameter := max(viewport.Dp(72), min(viewport.Dp(188), available))
	rows = append(rows, gap(12), func(gtx layout.Context) layout.Dimensions {
		return a.heroAction(gtx, click, a.tr(action), glyph, accent, diameter)
	})
	if warning != "" {
		rows = append(rows, gap(10), a.errorRow(warning))
	}
	return append(rows, gap(22), func(gtx layout.Context) layout.Dimensions {
		return layout.Center.Layout(gtx, a.iconText(&a.newServer, "New VPN", addGlyph))
	})
}

func (a *App) homeToolbar(gtx layout.Context) layout.Dimensions {
	gtx.Constraints.Min.X = gtx.Constraints.Max.X
	actions := []layout.FlexChild{layout.Flexed(1, strong(a.theme, "Tunvi").Layout)}
	actions = append(actions, layout.Rigid(a.toolbarIcon(&a.servers, "Servers", serverGlyph)))
	actions = append(actions, layout.Rigid(a.toolbarIcon(&a.help, "Help", helpGlyph)),
		layout.Rigid(a.toolbarIcon(&a.settings, "Settings", prefsGlyph)))
	return layout.Flex{Alignment: layout.Middle}.Layout(gtx, actions...)
}

func (a *App) toolbarIcon(click *widget.Clickable, label string, glyph inputGlyph) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		return inputIcon(gtx, a.theme, click, a.tr(label), glyph)
	}
}

func (a *App) centered(value string, heading bool) layout.Widget {
	l := body(a.theme, value)
	if heading {
		l = title(a.theme, value)
	}
	l.Alignment = text.Middle
	return func(gtx layout.Context) layout.Dimensions {
		gtx.Constraints.Min.X = gtx.Constraints.Max.X
		return l.Layout(gtx)
	}
}

func (a *App) heroAction(gtx layout.Context, click *widget.Clickable, name string, glyph inputGlyph, accent color.NRGBA, diameter int) layout.Dimensions {
	p := colors(a.theme)
	return layout.Center.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		gtx.Constraints.Max.X = min(gtx.Constraints.Max.X, gtx.Dp(300))
		gtx.Constraints.Min.X = gtx.Constraints.Max.X
		content := func(gtx layout.Context) layout.Dimensions {
			semantic.Button.Add(gtx.Ops)
			semantic.LabelOp(name).Add(gtx.Ops)
			semantic.EnabledOp(click != nil).Add(gtx.Ops)
			fill := accent
			if click == nil {
				fill = mix(p.surface, p.muted, 0.35)
			} else {
				pointer.CursorPointer.Add(gtx.Ops)
				if click.Pressed() {
					fill = mix(fill, p.surface, 0.12)
				}
			}
			l := label(a.theme, 24, name)
			l.Alignment, l.Font.Weight, l.Color = text.Middle, font.ExtraBold, p.ink
			return layout.Flex{Axis: layout.Vertical, Alignment: layout.Middle}.Layout(gtx,
				layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					side := min(diameter, gtx.Constraints.Max.X, gtx.Constraints.Max.Y)
					gtx.Constraints = layout.Exact(image.Pt(side, side))
					bounds := image.Rectangle{Max: gtx.Constraints.Max}
					ring := uint8(0x38)
					if click != nil && (click.Hovered() || gtx.Focused(click)) {
						ring = 0xaa
					}
					paint.FillShape(gtx.Ops, alpha(fill, ring), clip.Ellipse(bounds).Op(gtx.Ops))
					paint.FillShape(gtx.Ops, p.bg, clip.Ellipse(bounds.Inset(side/70)).Op(gtx.Ops))
					paint.FillShape(gtx.Ops, fill, clip.Ellipse(bounds.Inset(side/15)).Op(gtx.Ops))
					return layout.Center.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
						size := side * 2 / 5
						gtx.Constraints = layout.Exact(image.Pt(size, size))
						return glyph(gtx, p.onAccent)
					})
				}), layout.Rigid(gap(12)), layout.Rigid(l.Layout),
			)
		}
		if click == nil {
			return content(gtx)
		}
		return click.Layout(gtx, content)
	})
}

func (a *App) hasScanner() bool { return a.opts.ScanCamera != nil || a.opts.ScanFile != nil }

func (a *App) importLabel() string {
	if a.hasScanner() {
		return "Import QR code"
	}
	return "Import server link"
}

func (a *App) importGlyph() inputGlyph {
	if a.hasScanner() {
		return qrGlyph
	}
	return linkGlyph
}

func (a *App) importButton(click *widget.Clickable) layout.Widget {
	return a.iconText(click, a.importLabel(), a.importGlyph())
}

func (a *App) iconText(click *widget.Clickable, label string, glyph inputGlyph) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		return click.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			label := a.tr(label)
			semantic.Button.Add(gtx.Ops)
			semantic.LabelOp(label).Add(gtx.Ops)
			pointer.CursorPointer.Add(gtx.Ops)
			return layout.Background{}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
				p := colors(a.theme)
				rounded(gtx, gtx.Constraints.Min, 18, p.surface)
				if click.Hovered() || click.Pressed() || gtx.Focused(click) {
					border(gtx, gtx.Constraints.Min, 1, 17, 2, p.accent)
				}
				return layout.Dimensions{Size: gtx.Constraints.Min}
			}, func(gtx layout.Context) layout.Dimensions {
				return layout.Inset{Left: 16, Right: 16, Top: 11, Bottom: 11}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
					return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
						layout.Rigid(func(gtx layout.Context) layout.Dimensions {
							size := gtx.Constraints.Constrain(image.Pt(gtx.Dp(26), gtx.Dp(26)))
							gtx.Constraints = layout.Exact(size)
							return glyph(gtx, colors(a.theme).muted)
						}), layout.Rigid(gap(10)), layout.Rigid(strong(a.theme, label).Layout),
					)
				})
			})
		})
	}
}

func (a *App) secondaryButton(click *widget.Clickable, label string) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		return textButton(gtx, a.theme, click, a.tr(label))
	}
}

func (a *App) errorRow(message string) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		l := body(a.theme, a.tr(message))
		l.Color = colors(a.theme).danger
		return a.box(gtx, colors(a.theme).surface, l.Layout)
	}
}

func (a *App) helpScreen() []layout.Widget {
	th := a.theme
	return []layout.Widget{
		a.backTitle("Help", "Back to start"), gap(18),
		strong(th, a.tr("Already have a server?")).Layout,
		body(th, a.tr(a.importHelp())).Layout, gap(14),
		strong(th, a.tr("Starting from scratch?")).Layout,
		body(th, a.tr("Choose New VPN to set up a server you rent. Tunvi will show a QR code and a link to use on other devices.")).Layout, gap(14),
		hint(th, a.tr("This VPN does not bypass server blocks. Sites blocked by your server won't open.")).Layout,
	}
}

func (a *App) importHelp() string {
	if a.opts.VPN == nil {
		return "Add your server using a server link or an available QR option, then open it in a compatible VPN app."
	}
	return "Add it using a QR code or a server link. Importing does not start the VPN; choose Connect when you're ready."
}

func (a *App) externalScreen() []layout.Widget {
	th := a.theme
	rows := []layout.Widget{
		a.backTitle("Use a VPN app", "Back"), gap(12),
		body(th, a.tr("This version of Tunvi sets up servers. To connect, import your link or QR code into a compatible VPN app.")).Layout,
		gap(18),
	}
	if v := &a.vpn; v.selected != nil {
		rows = append(rows, strong(th, v.selected.profile.Label()).Layout, gap(10),
			func(gtx layout.Context) layout.Dimensions {
				return signButton(gtx, th, &a.copyLink, a.copyLabel(gtx, "Copy the link"))
			}, gap(10))
	}
	for i, c := range a.opts.Clients {
		rows = append(rows, func(gtx layout.Context) layout.Dimensions {
			return linkCard(gtx, th, &a.clients[i], c.Name, a.tr("for")+" "+a.tr(c.Device), a.tr("Download →"))
		}, gap(8))
	}
	if a.openByHand != "" {
		rows = append(rows, hint(th, a.tr("Open this address in your browser:")).Layout,
			selectable(code(th, a.openByHand, 13), &a.linkText).Layout, gap(12))
	}
	if a.vpn.exportQR.Size().X > 0 {
		rows = append(rows, gap(8), hint(th, a.tr("Scan on another device")).Layout, gap(10),
			func(gtx layout.Context) layout.Dimensions {
				return layout.Center.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
					return qrCode(gtx, a.vpn.exportQR)
				})
			})
	}
	return rows
}

// choiceCard is a large road-sign action with a recognizable pictogram,
// readable text and a single focus and activation target.
func choiceCard(gtx layout.Context, th *material.Theme, click *widget.Clickable, title, detail string, glyph inputGlyph, primary bool, selected ...bool) layout.Dimensions {
	gtx.Constraints.Min.X = gtx.Constraints.Max.X
	return click.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		semantic.Button.Add(gtx.Ops)
		semantic.LabelOp(title).Add(gtx.Ops)
		semantic.DescriptionOp(detail).Add(gtx.Ops)
		if len(selected) != 0 {
			semantic.SelectedOp(selected[0]).Add(gtx.Ops)
		}
		if gtx.Enabled() {
			pointer.CursorPointer.Add(gtx.Ops)
		}

		p := colors(th)
		accent, fill := p.successInk, p.surface
		if primary {
			accent = p.accentInk
			fill = mix(p.surface, p.accent, 0.08)
		}
		line := mix(p.outline, accent, 0.4)
		switch {
		case click.Pressed():
			line, fill = accent, mix(fill, accent, 0.19)
		case click.Hovered() || gtx.Focused(click):
			line, fill = accent, mix(fill, accent, 0.11)
		}
		return panel(gtx, fill, line, 16, func(gtx layout.Context) layout.Dimensions {
			return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
				layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					badge := image.Pt(gtx.Dp(46), gtx.Dp(46))
					rounded(gtx, badge, corner, mix(fill, accent, 0.17))
					gtx.Constraints = layout.Exact(badge)
					return layout.Center.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
						gtx.Constraints = layout.Exact(image.Pt(gtx.Dp(24), gtx.Dp(24)))
						return glyph(gtx, accent)
					})
				}),
				layout.Rigid(gap(14)),
				layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
					heading := strong(th, title)
					heading.TextSize = 19
					if detail == "" {
						return heading.Layout(gtx)
					}
					return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
						layout.Rigid(heading.Layout),
						layout.Rigid(gap(4)),
						layout.Rigid(hint(th, detail).Layout),
					)
				}),
				layout.Rigid(gap(8)),
				layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					gtx.Constraints = layout.Exact(image.Pt(gtx.Dp(18), gtx.Dp(18)))
					return nextGlyph(gtx, accent)
				}),
			)
		})
	})
}
