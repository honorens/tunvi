package gui

import (
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"slices"
	"time"

	"gioui.org/io/semantic"
	"gioui.org/io/system"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/paint"
	"gioui.org/text"
	"gioui.org/unit"
	"gioui.org/widget"
	"gioui.org/widget/material"
	"golang.org/x/exp/shiny/materialdesign/icons"

	"github.com/honorens/tunvi/internal/invite"
	"github.com/honorens/tunvi/internal/vpn/profile"
)

// The panel shows one way to share at a time. The other device offers the
// same ways under the same symbols.
type shareTab uint8

const (
	shareQR shareTab = iota
	shareDigits
	shareSound
	shareFiles
)

type sharing struct {
	tab                        shareTab
	tabs                       [4]widget.Clickable
	link, picture, sound, text widget.Clickable
	play                       widget.Clickable
	action                     *widget.Clickable // in progress
	cancel                     context.CancelFunc
	copied                     time.Time
	problem                    string

	// A short code works while both devices are in one network and the VPN
	// is off, which would capture the local traffic. The long one always works.
	other, disconnect widget.Clickable
	previous, next    widget.Clickable
	cancelCode        context.CancelFunc
	code              string
	sent, noCode      bool
	long              bool
	steps             []string
	step              int
}

var (
	addGlyph      = vectorGlyph(icons.ContentAdd)
	devicesGlyph  = vectorGlyph(icons.DeviceDevices)
	digitsGlyph   = vectorGlyph(icons.CommunicationDialpad)
	soundGlyph    = vectorGlyph(icons.AVVolumeUp)
	pictureGlyph  = vectorGlyph(icons.ImageImage)
	textGlyph     = vectorGlyph(icons.ActionDescription)
	linkGlyph     = vectorGlyph(icons.ContentLink)
	previousGlyph = vectorGlyph(icons.NavigationArrowBack)
	nextGlyph     = vectorGlyph(icons.NavigationArrowForward)
)

func (a *App) shareProfile() profile.Profile {
	if a.screen == screenDone && a.result != nil {
		return parsedProfile(a.result.Link)
	}
	if a.screen == screenExternal && a.vpn.selected != nil {
		return a.vpn.selected.profile
	}
	return profile.Profile{}
}

func (a *App) clearShare() {
	a.stopShareAction()
	a.stopCode()
	a.export = sharing{}
}

func (a *App) stopShareAction() {
	s := &a.export
	if s.cancel != nil {
		s.cancel()
	}
	s.cancel, s.action, s.problem = nil, nil, ""
}

func (a *App) stopCode() {
	s := &a.export
	if s.cancelCode != nil {
		s.cancelCode()
	}
	s.cancelCode, s.code = nil, ""
}

func (a *App) updateShare(gtx layout.Context) {
	s, p := &a.export, a.shareProfile()
	if !p.IsValid() {
		return
	}
	for i := range s.tabs {
		if s.tabs[i].Clicked(gtx) {
			a.stopShareAction()
			s.tab, s.long, s.sent = shareTab(i), false, false
		}
	}
	a.updateDigits(gtx, p)
	if s.link.Clicked(gtx) {
		// Keep separate feedback for the external-client (raw) copy.
		rawCopied := a.copiedAt
		a.copy(gtx, invite.Link(p))
		s.copied, a.copiedAt = gtx.Now, rawCopied
	}
	if s.play.Clicked(gtx) && a.opts.PlayAudio != nil {
		if s.action == &s.play {
			a.stopShareAction()
		} else if s.action == nil {
			a.runShareAction(&s.play, "Could not play the sound.", func(ctx context.Context) error {
				wav, err := invite.WAV(p)
				if err != nil || ctx.Err() != nil {
					return err
				}
				return a.opts.PlayAudio(ctx, wav)
			})
		}
	}
	for _, export := range []struct {
		click *widget.Clickable
		file  func(profile.Profile) (invite.File, error)
	}{{&s.picture, invite.PictureFile}, {&s.sound, invite.SoundFile}, {&s.text, invite.TextFile}} {
		if export.click.Clicked(gtx) && s.action == nil && a.opts.SaveFile != nil {
			a.runShareAction(export.click, "Could not save the file.", func(ctx context.Context) error {
				file, err := export.file(p)
				if err != nil || ctx.Err() != nil {
					return err
				}
				return a.opts.SaveFile(ctx, file)
			})
		}
	}
}

func (a *App) runShareAction(click *widget.Clickable, problem string, run func(context.Context) error) {
	ctx, cancel := context.WithCancel(context.Background())
	s := &a.export
	s.action, s.cancel, s.problem = click, cancel, ""
	go func() {
		err := run(ctx)
		a.post(ctx, independentJob, func() {
			if ctx.Err() != nil {
				return
			}
			a.stopShareAction()
			if err != nil && !errors.Is(err, context.Canceled) {
				s.problem = problem
			}
		})
	}()
}

func (a *App) updateDigits(gtx layout.Context, p profile.Profile) {
	s := &a.export
	if s.tab != shareDigits {
		a.stopCode()
		return
	}
	if s.other.Clicked(gtx) {
		s.long = true
	}
	if a.opts.SendNearby == nil || s.noCode {
		s.long = true
	}
	if s.disconnect.Clicked(gtx) {
		a.disconnect()
	}
	switch {
	case s.long:
		a.stopCode()
		if s.steps == nil {
			steps, err := invite.Digits(p)
			if err != nil {
				s.problem = "This connection has no digits. Choose another way."
				s.tab = shareQR
				return
			}
			s.steps = steps
		}
		if s.previous.Clicked(gtx) {
			s.step = max(0, s.step-1)
		}
		if s.next.Clicked(gtx) {
			s.step = min(len(s.steps)-1, s.step+1)
		}
	case a.vpnBusy():
		a.stopCode()
	case !s.sent && s.cancelCode == nil:
		a.startCode(p)
	}
}

// vpnBusy reports a tunnel that is up or changing.
func (a *App) vpnBusy() bool { return !a.vpn.canConnect(a.vpnSnapshot()) }

func (a *App) startCode(p profile.Profile) {
	ctx, cancel := context.WithCancel(context.Background())
	s := &a.export
	s.cancelCode = cancel
	update := func(f func()) {
		a.post(ctx, independentJob, func() {
			if ctx.Err() == nil {
				f()
			}
		})
	}
	go func() {
		err := a.opts.SendNearby(ctx, p, func(code string) { update(func() { s.code = code }) })
		update(func() {
			a.stopCode()
			s.sent, s.noCode = err == nil, err != nil
		})
	}()
}

const stageHeight = unit.Dp(300)

// shareRows are the chosen way to share and the choice below it. The stage
// keeps its height, so that the choice stays under the finger.
func (a *App) shareRows(gtx layout.Context, qr paint.ImageOp) []layout.Widget {
	s := &a.export
	if s.tab == shareQR && qr.Size().X == 0 {
		s.tab = shareFiles // the link is too long for a QR code
	}
	stage := func(gtx layout.Context) layout.Dimensions {
		size := image.Pt(gtx.Constraints.Max.X, gtx.Dp(stageHeight))
		gtx.Constraints = layout.Exact(size)
		gtx.Constraints.Min = image.Point{}
		switch s.tab {
		case shareDigits:
			a.digitsStage(gtx)
		case shareSound:
			a.soundStage(gtx)
		case shareFiles:
			a.filesStage(gtx)
		default:
			gtx.Constraints.Min = size
			layout.Center.Layout(gtx, func(gtx layout.Context) layout.Dimensions { return qrCode(gtx, qr) })
		}
		return layout.Dimensions{Size: size}
	}
	var tabs []control
	for _, tab := range []struct {
		id    shareTab
		name  string
		glyph inputGlyph
		show  bool
	}{
		{shareQR, "QR code", qrGlyph, qr.Size().X > 0},
		{shareDigits, "Digits", digitsGlyph, true},
		{shareSound, "Sound", soundGlyph, a.opts.PlayAudio != nil},
		{shareFiles, "File", fileGlyph, true},
	} {
		if tab.show {
			tabs = append(tabs, control{
				click: &s.tabs[tab.id], name: tab.name, glyph: tab.glyph, caption: true, selected: s.tab == tab.id,
			})
		}
	}
	rows := []layout.Widget{stage, a.controls(tabs...)}
	if s.problem != "" {
		rows = append(rows, a.warning(s.problem))
	}
	return append(rows, centered(hint(a.theme, a.tr("Share only with someone you trust."))))
}

func centered(l material.LabelStyle) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		gtx.Constraints.Min.X = gtx.Constraints.Max.X
		l.Alignment = text.Middle
		return l.Layout(gtx)
	}
}

// stack centers rows on a stage, with the last one at its lower edge.
func (a *App) stack(gtx layout.Context, bottom layout.Widget, rows ...layout.Widget) layout.Dimensions {
	size := gtx.Constraints.Max
	rounded(gtx, size, corner, colors(a.theme).surface)
	gtx.Constraints = layout.Exact(size)
	return layout.UniformInset(12).Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
			layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
				return layout.Center.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
					gtx.Constraints.Min.X = gtx.Constraints.Max.X
					children := make([]layout.FlexChild, len(rows))
					for i, row := range rows {
						children[i] = layout.Rigid(row)
					}
					return layout.Flex{Axis: layout.Vertical, Alignment: layout.Middle, Gap: gtx.Dp(12)}.Layout(gtx, children...)
				})
			}),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				gtx.Constraints.Min.Y = 0
				if bottom == nil {
					return layout.Dimensions{}
				}
				return bottom(gtx)
			}))
	})
}

func (a *App) digitsStage(gtx layout.Context) {
	s, p := &a.export, colors(a.theme)
	other := a.controls(control{click: &s.other, name: "Another way", glyph: digitsGlyph, text: true})
	switch {
	case s.long && len(s.steps) > 0:
		step := s.steps[s.step]
		half := len(step) / 2
		a.stack(gtx, a.controls(
			control{click: enabled(&s.previous, s.step > 0), name: "Previous", glyph: previousGlyph},
			control{click: enabled(&s.next, s.step+1 < len(s.steps)), name: "Next", glyph: nextGlyph, primary: true},
		), a.progressRow(s.step+1, len(s.steps)),
			a.digits(groupDigits(step[:half])+"\n"+groupDigits(step[half:]), 38, p.ink),
			centered(hint(a.theme, a.tr("Enter these digits, then tap the arrow."))))
	case s.sent:
		a.stack(gtx, nil, icon(checkGlyph, p.successInk, 88), centered(strong(a.theme, a.tr("Connection sent"))))
	case a.vpnBusy():
		a.stack(gtx, func(gtx layout.Context) layout.Dimensions {
			return layout.Flex{Axis: layout.Vertical, Gap: gtx.Dp(10)}.Layout(gtx,
				layout.Rigid(a.controls(control{click: &s.disconnect, name: "Disconnect", glyph: powerGlyph, text: true, primary: true})),
				layout.Rigid(other))
		}, centered(strong(a.theme, a.tr("Turn off the VPN to show a short code."))))
	case s.code == "":
		a.stack(gtx, other, a.loader)
	default:
		a.stack(gtx, other, a.digits(groupDigits(s.code), 56, p.accentInk),
			centered(hint(a.theme, a.tr("Enter these digits in Tunvi on the other device."))))
	}
}

func enabled(click *widget.Clickable, on bool) *widget.Clickable {
	if on {
		return click
	}
	return nil
}

func (a *App) soundStage(gtx layout.Context) {
	s, p := &a.export, colors(a.theme)
	c := control{click: &s.play, name: "Play sound", glyph: playGlyph, text: true, primary: true}
	ink := p.muted
	if s.action == &s.play {
		c.name, c.glyph, c.primary, c.selected, ink = "Stop sound", stopGlyph, false, true, p.accentInk
	}
	a.stack(gtx, a.controls(c), icon(soundGlyph, ink, 88),
		centered(hint(a.theme, a.tr("Keep the devices close to each other."))))
}

var playGlyph = vectorGlyph(icons.AVPlayArrow)

func (a *App) filesStage(gtx layout.Context) {
	s := &a.export
	name, glyph, copied := "Copy link", copyGlyph, false
	if until := s.copied.Add(copiedFor); gtx.Now.Before(until) {
		name, glyph, copied = "Copied", checkGlyph, true
		gtx.Execute(op.InvalidateCmd{At: until})
	}
	// The rows share the height of the stage.
	rows := []layout.FlexChild{layout.Flexed(1, a.row(&s.link, a.tr(name), "", linkGlyph, glyph, copied))}
	if a.opts.SaveFile != nil {
		for _, file := range []struct {
			click *widget.Clickable
			name  string
			glyph inputGlyph
		}{{&s.picture, "Save picture", pictureGlyph}, {&s.sound, "Save sound", soundGlyph}, {&s.text, "Save link as a file", textGlyph}} {
			click := enabled(file.click, s.action == nil)
			rows = append(rows, layout.Flexed(1, a.row(click, a.tr(file.name), "", file.glyph, downloadGlyph, s.action == file.click)))
		}
	}
	layout.Flex{Axis: layout.Vertical, Gap: gtx.Dp(10)}.Layout(gtx, rows...)
}

func (a *App) loader(gtx layout.Context) layout.Dimensions {
	side := gtx.Dp(40)
	gtx.Constraints = layout.Exact(image.Pt(side, side))
	l := material.Loader(a.theme)
	l.Color = colors(a.theme).accentInk
	return l.Layout(gtx)
}

// digits are always read from left to right, also between Arabic words.
func (a *App) digits(s string, size unit.Sp, ink color.NRGBA) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		gtx.Locale = digitLocale
		l := code(a.theme, s, size)
		l.Color, l.LineHeightScale = ink, 1.2
		l.TextSize = min(size, digitSize(gtx, len(groupDigits("000000"))))
		return centered(l)(gtx)
	}
}

// digitSize is the largest text that fits so many characters into a line, on
// narrow screens and with large system fonts.
func digitSize(gtx layout.Context, characters int) unit.Sp {
	const advance = .63 // of Overpass Mono, a little rounded up
	return gtx.Metric.PxToSp(int(float32(gtx.Constraints.Max.X) / (advance * float32(characters))))
}

var digitLocale = system.Locale{Language: sourceLanguage, Direction: system.LTR}

// progressRow shows the current step out of all, without the number of digits.
func (a *App) progressRow(step, count int) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		p := colors(a.theme)
		label := fmt.Sprintf("%d / %d", step, count)
		return layout.Flex{Alignment: layout.Middle, Gap: gtx.Dp(12)}.Layout(gtx,
			layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
				size := image.Pt(gtx.Constraints.Max.X, gtx.Dp(6))
				rounded(gtx, size, 3, p.outline)
				if width := size.X * step / count; width > 0 {
					rounded(gtx, image.Pt(max(width, size.Y), size.Y), 3, p.accent)
				}
				return layout.Dimensions{Size: size}
			}),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				semantic.LabelOp(label).Add(gtx.Ops)
				gtx.Locale = digitLocale
				return hint(a.theme, label).Layout(gtx)
			}))
	}
}

// groupDigits separates every third digit, like a phone number.
func groupDigits(digits string) string {
	var result []byte
	for group := range slices.Chunk([]byte(digits), 3) {
		if len(result) > 0 {
			result = append(result, ' ')
		}
		result = append(result, group...)
	}
	return string(result)
}
