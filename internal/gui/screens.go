package gui

import (
	"image"
	"image/color"
	"slices"
	"strings"

	"gioui.org/f32"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/text"
	"gioui.org/unit"

	"github.com/honorens/tunvi/internal/deploy"
)

func (a *App) rows(gtx layout.Context) []layout.Widget {
	switch a.screen {
	case screenWelcome:
		return a.welcomeScreen(gtx)
	case screenExternal:
		return a.externalScreen()
	case screenOptions:
		return a.optionsScreen()
	case screenServerSettings:
		return a.serverSettingsScreen()
	case screenConfirm:
		return a.confirmScreen()
	case screenWork:
		return a.workScreen(gtx)
	case screenDone:
		return a.doneScreen(gtx)
	case screenProblem:
		return a.problemScreen(gtx)
	case screenImport:
		return a.importScreen()
	case screenServers:
		return a.serversScreen()
	case screenHelp:
		return a.helpScreen()
	case screenPreferences:
		return a.preferencesScreen()
	}
	return a.formScreen()
}

func (a *App) formScreen() []layout.Widget {
	th := a.theme
	return []layout.Widget{
		a.backTitle("New VPN", "Back to start", a.toolbarIcon(&a.formImport, a.importLabel(), a.importGlyph())), gap(12),
		a.fieldRow(&a.server), gap(13),
		a.fieldRow(&a.password), gap(13),
		a.fieldRow(&a.domain), gap(12),
		func(gtx layout.Context) layout.Dimensions {
			return signButton(gtx, th, &a.start, a.tr("Set up my server"))
		},
		func(gtx layout.Context) layout.Dimensions {
			return textButton(gtx, th, &a.more, a.tr("More options"))
		},
	}
}

func (a *App) fieldRow(f *field) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions { return f.Layout(gtx, a.theme, a.tr) }
}

func (a *App) optionsScreen() []layout.Widget {
	return []layout.Widget{
		a.backTitle("More options", "Back to server setup"), gap(14),
		a.fieldRow(&a.user), gap(14),
		a.fieldRow(&a.key), gap(18),
		func(gtx layout.Context) layout.Dimensions {
			return choiceCard(gtx, a.theme, &a.serverSettings, a.tr("VPN settings"),
				a.tr("Change the connection mode or replace an old link."), tunnelGlyph, false)
		},
	}
}

func (a *App) serverSettingsScreen() []layout.Widget {
	th := a.theme
	return []layout.Widget{
		a.backTitle("VPN settings", "Back to more options"), gap(16),
		func(gtx layout.Context) layout.Dimensions {
			return option(gtx, th, &a.reality, a.tr("Reality mode"), a.tr("Hides the VPN better from strict networks."))
		}, gap(20),
		func(gtx layout.Context) layout.Dimensions {
			return option(gtx, th, &a.allowRU, a.tr("Allow Russian sites"), a.tr("By default the server blocks these destinations."))
		}, gap(20),
		func(gtx layout.Context) layout.Dimensions {
			return option(gtx, th, &a.replace, a.tr("Replace the existing setup"), a.tr("Creates a new link. Links you already shared stop working."))
		},
	}
}

func (a *App) confirmScreen() []layout.Widget {
	th, i := a.theme, a.inspection
	rows := []layout.Widget{title(th, a.tr("Is this your server?")).Layout, gap(18)}
	if i.Known {
		rows = []layout.Widget{title(th, a.tr("Check your domain")).Layout, gap(18)}
	} else {
		rows = append(rows,
			func(gtx layout.Context) layout.Dimensions {
				p := colors(th)
				return panel(gtx, p.surface, p.outline, 18, func(gtx layout.Context) layout.Dimensions {
					gtx.Constraints.Min.X = gtx.Constraints.Max.X
					return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
						layout.Rigid(strong(th, i.Request.Target()).Layout),
						layout.Rigid(gap(10)),
						layout.Rigid(hint(th, a.tr("Fingerprint")).Layout),
						layout.Rigid(selectable(code(th, i.Fingerprint, 14), &a.fingerprint).Layout),
					)
				})
			}, gap(14),
			hint(th, a.tr("You connect to this server for the first time. If your hosting provider shows a fingerprint (ED25519), compare it with this one.")).Layout,
			gap(18),
		)
	}
	if i.DNS != nil {
		rows = append(rows, func(gtx layout.Context) layout.Dimensions {
			return notice(gtx, th, colors(th).accentInk, a.tr(i.DNS.Title), a.tr(i.DNS.Fix))
		}, gap(18))
	}
	return append(rows,
		func(gtx layout.Context) layout.Dimensions {
			label := "Yes, continue"
			if i.DNS != nil {
				label = "Continue anyway"
			}
			return signButton(gtx, th, &a.accept, a.tr(label))
		}, gap(4),
		a.secondaryButton(&a.back, "Go back"),
	)
}

func (a *App) workScreen(gtx layout.Context) []layout.Widget {
	th := a.theme
	rows := []layout.Widget{
		title(th, a.tr("Building your tunnel")).Layout, gap(6),
		hint(th, a.tr("This usually takes two to five minutes. Keep the app open.")).Layout, gap(14),
	}
	rows = append(rows, a.stepRows(gtx, lampOn)...)
	rows = append(rows, gap(6), a.secondaryButton(&a.stop, "Cancel"))
	return rows
}

func (a *App) stepRows(gtx layout.Context, current lamp) []layout.Widget {
	var rows []layout.Widget
	at := slices.Index(deploy.Steps, a.step)
	for i, s := range deploy.Steps {
		state, detail := lampOff, ""
		switch {
		case i < at:
			state = lampDone
		case i == at:
			state = current
			if current == lampOn {
				detail = a.elapsed(gtx.Now)
			}
		}
		rows = append(rows, func(gtx layout.Context) layout.Dimensions {
			return stepRow(gtx, a.theme, state, a.tr(s.Title()), detail)
		})
	}
	return rows
}

func (a *App) doneScreen(gtx layout.Context) []layout.Widget {
	th, res := a.theme, a.result
	rows := []layout.Widget{title(th, a.tr("Your VPN server is ready")).Layout, gap(16)}
	if res.Warning != nil {
		rows = []layout.Widget{
			title(th, a.tr("Almost there")).Layout, gap(14),
			func(gtx layout.Context) layout.Dimensions {
				return notice(gtx, th, colors(th).accentInk, a.tr(res.Warning.Title), a.tr(res.Warning.Fix))
			}, gap(18),
		}
	}
	next := "Then scan the code with it, or copy the link and import it, and connect."
	if a.opts.Phone {
		next = "Then copy the link, choose “Import from clipboard” in the app and connect. Other devices can scan the code."
	}
	if a.opts.VPN != nil {
		s := a.vpnSnapshot()
		if a.vpn.canConnect(s) && !a.vpn.vaultBusy {
			rows = append(rows, func(gtx layout.Context) layout.Dimensions {
				return signButton(gtx, th, &a.vpn.fromResult, a.tr("Connect on this device"))
			}, gap(18))
		}
		next = "On another device, import the link or scan the QR code. You don't need to set up the server again."
	}
	rows = append(rows,
		a.exitSign, gap(16),
		func(gtx layout.Context) layout.Dimensions {
			return signButton(gtx, th, &a.copyLink, a.copyLabel(gtx, "Copy the link"))
		}, gap(22),
		strong(th, a.tr("No VPN app yet? Get one:")).Layout, gap(10),
	)
	for i, c := range a.opts.Clients {
		rows = append(rows, func(gtx layout.Context) layout.Dimensions {
			return linkCard(gtx, th, &a.clients[i], c.Name, a.tr("for")+" "+a.tr(c.Device), a.tr("Download →"))
		}, gap(8))
	}
	if a.openByHand != "" {
		rows = append(rows,
			hint(th, a.tr("The browser did not open. Go to this address yourself:")).Layout,
			selectable(code(th, a.openByHand, 13), &a.linkText).Layout, gap(8))
	}
	return append(rows,
		gap(6), body(th, a.tr(next)).Layout, gap(14),
		hint(th, a.tr("Anyone with this link can use your server, so share it only privately. To see it again, set up the same server once more: nothing changes on it.")).Layout,
		gap(4),
		a.secondaryButton(&a.back, "Set up another server"),
	)
}

// exitSign is the green sign at the end of the tunnel; the way out is the QR code.
func (a *App) exitSign(gtx layout.Context) layout.Dimensions {
	th := a.theme
	return panel(gtx, exit, alpha(white, 0xd0), 20, func(gtx layout.Context) layout.Dimensions {
		gtx.Constraints.Min.X = gtx.Constraints.Max.X
		return layout.Flex{Axis: layout.Vertical, Alignment: layout.Middle}.Layout(gtx,
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				l := strong(th, a.result.Domain)
				l.Color, l.Alignment, l.MaxLines = white, text.Middle, 2
				return l.Layout(gtx)
			}),
			layout.Rigid(gap(14)),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions { return qrCode(gtx, a.qr) }),
		)
	})
}

func qrCode(gtx layout.Context, qr paint.ImageOp) layout.Dimensions {
	modules := qr.Size().X
	quiet := 4 // light modules around the code, required by the standard
	// Whole pixels per module keep the code sharp and easy to scan.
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
	th, p := a.theme, a.problem
	rows := []layout.Widget{
		title(th, a.tr("The tunnel is blocked")).Layout, gap(16),
		func(gtx layout.Context) layout.Dimensions {
			return notice(gtx, th, colors(th).danger, a.tr(p.Title), a.tr(p.Fix))
		},
		gap(18),
		func(gtx layout.Context) layout.Dimensions {
			return signButton(gtx, th, &a.back, a.tr("Change the details"))
		},
		gap(4),
		a.secondaryButton(&a.again, "Try again"),
	}
	if p.Code == deploy.CodeExists {
		rows = append(rows, a.secondaryButton(&a.serverSettings, "Review VPN settings"))
	}
	if len(a.log) == 0 {
		return rows
	}
	rows = append(rows, func(gtx layout.Context) layout.Dimensions {
		label := "Show technical details"
		if a.showDetails {
			label = "Hide technical details"
		}
		return textButton(gtx, th, &a.details, a.tr(label))
	})
	if a.showDetails {
		// The end of the log is what explains the failure.
		lines := a.log[max(0, len(a.log)-30):]
		rows = append(rows, func(gtx layout.Context) layout.Dimensions {
			return a.box(gtx, colors(th).surface, selectable(code(th, strings.Join(lines, "\n"), 12), &a.logText).Layout)
		}, func(gtx layout.Context) layout.Dimensions {
			return textButton(gtx, th, &a.copyLog, a.copyLabel(gtx, "Copy the details"))
		})
	}
	return rows
}

func (a *App) box(gtx layout.Context, c color.NRGBA, w layout.Widget) layout.Dimensions {
	return layout.Background{}.Layout(gtx,
		func(gtx layout.Context) layout.Dimensions {
			rounded(gtx, gtx.Constraints.Min, corner, c)
			return layout.Dimensions{Size: gtx.Constraints.Min}
		},
		func(gtx layout.Context) layout.Dimensions {
			return layout.UniformInset(unit.Dp(14)).Layout(gtx, w)
		},
	)
}
