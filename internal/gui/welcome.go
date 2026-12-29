package gui

import (
	"image"
	"image/color"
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
	"gioui.org/text"
	"gioui.org/widget"
	"golang.org/x/exp/shiny/materialdesign/icons"

	"github.com/honorens/tunvi/internal/vpn"
)

var (
	serverGlyph   = vectorGlyph(icons.DeviceStorage)
	powerGlyph    = vectorGlyph(icons.ActionPowerSettingsNew)
	cancelGlyph   = vectorGlyph(icons.NavigationClose)
	prefsGlyph    = vectorGlyph(icons.ActionSettings)
	cameraGlyph   = vectorGlyph(icons.ImagePhotoCamera)
	fileGlyph     = vectorGlyph(icons.FileFolderOpen)
	micGlyph      = vectorGlyph(icons.AVMic)
	micOffGlyph   = vectorGlyph(icons.AVMicOff)
	lockGlyph     = vectorGlyph(icons.ActionLockOutline)
	lockedGlyph   = vectorGlyph(icons.ActionLock)
	externalGlyph = vectorGlyph(icons.ActionOpenInNew)
	retryGlyph    = vectorGlyph(icons.NavigationRefresh)
	alertGlyph    = vectorGlyph(icons.AlertErrorOutline)
	stopGlyph     = vectorGlyph(icons.AVStop)
	tapGlyph      = vectorGlyph(icons.ActionTouchApp)
)

type dialMode uint8

const (
	dialQR dialMode = iota
	dialLens
	dialPermission
	dialUnavailable
	dialLoading
	dialInvalid
	dialPower
	dialExternal
	dialConnecting
	dialConnected
	dialDisconnecting
	dialStop
	dialRetry
	dialSetup
	dialListening
)

type action struct {
	mode  dialMode
	click *widget.Clickable
	glyph inputGlyph
	name  string
}

func (a *App) primaryAction() action {
	v := &a.vpn
	switch a.screen {
	case screenImport:
		switch a.scanner.state {
		case permission:
			if a.scanner.requested {
				return action{dialPermission, &v.camera, tapGlyph, "Allow camera in device settings"}
			}
			return action{dialPermission, &v.camera, cameraGlyph, "Tap to allow camera"}
		case noCamera:
			return action{dialUnavailable, &v.camera, cameraGlyph, "Camera unavailable. Try again."}
		case paused:
			return action{dialUnavailable, &v.camera, cameraGlyph, "Scan with camera"}
		case rejected:
			return action{dialInvalid, &v.camera, alertGlyph, "No Tunvi connection was found."}
		case listening:
			return action{dialListening, nil, micGlyph, "Listening… Play the sound on another device."}
		case audioPermission:
			return action{dialPermission, &v.audioRetry, micGlyph, "Tap to allow microphone"}
		case noAudio:
			return action{dialPermission, &v.audioRetry, micOffGlyph, "Microphone unavailable. Try again."}
		case viewfinder:
			return action{dialLens, nil, nil, "Point your camera at a QR code."}
		default:
			return action{dialLoading, nil, nil, "Import server link"}
		}
	case screenWork:
		return action{dialSetup, &a.stop, cancelGlyph, "Cancel"}
	}
	s := a.vpnSnapshot()
	switch s.State {
	case vpn.AwaitingPermission, vpn.Connecting:
		return action{dialConnecting, &v.cancelConnect, cancelGlyph, "Cancel connection"}
	case vpn.Connected:
		return action{dialConnected, &v.stop, powerGlyph, "Disconnect"}
	case vpn.Reconnecting:
		return action{dialConnecting, &v.stop, stopGlyph, "Disconnect"}
	case vpn.Disconnecting:
		return action{dialDisconnecting, nil, nil, "Disconnecting"}
	}
	switch {
	case !v.canConnect(s):
		return action{dialStop, &v.stop, stopGlyph, "Stop VPN"}
	case v.loading:
		return action{dialLoading, nil, nil, "Loading servers…"}
	case v.selected == nil:
		return action{dialQR, &a.existingServer, qrGlyph, "Import QR code"}
	case a.opts.VPN == nil:
		return action{dialExternal, &a.existingServer, powerGlyph, "Use a VPN app"}
	case s.State == vpn.Failed || v.command != vpn.CodeOK:
		return action{dialRetry, &v.connect, powerGlyph, "Connect"}
	default:
		return action{dialPower, &v.connect, powerGlyph, "Connect"}
	}
}

type dial struct {
	face     dialFace
	pace     pace
	mode     dialMode
	changed  time.Time
	time     float64
	aperture float32
	press    float32
	tint     color.NRGBA
}

func (m dialMode) spinning() bool {
	return m == dialLoading || m == dialConnecting || m == dialDisconnecting || m == dialSetup || m == dialListening
}

func (a *App) animate(gtx layout.Context, act action, sheet float32) {
	d, p := &a.dial, colors(a.theme)
	speed, tint := .52, p.accent
	switch act.mode {
	case dialConnected:
		speed, tint = 1.25, p.success
	case dialLoading, dialConnecting, dialSetup:
		speed = 3.8
	case dialStop, dialRetry, dialInvalid:
		speed, tint = .12, p.danger
	case dialLens, dialPermission, dialUnavailable:
		speed = .22
	}
	if a.screen == screenProblem {
		speed, tint = 0, p.danger
	}
	if a.screen == screenDone {
		tint = p.success
	}
	motion := !a.prefs.ReducedMotion
	dt := min(.08, max(0, gtx.Now.Sub(a.tunnel.last).Seconds()))
	ease := float32(1 - math.Exp(-dt*15))
	if d.changed.IsZero() || !motion {
		d.tint, ease = tint, 1
	}
	if act.mode != d.mode || d.changed.IsZero() {
		d.mode, d.changed = act.mode, gtx.Now
	}
	aperture, press := float32(0), float32(0)
	if act.mode == dialLens || act.mode == dialPermission || act.mode == dialUnavailable || act.mode == dialListening {
		aperture = 1
	}
	if act.click != nil && act.click.Pressed() && !a.screen.panel() {
		press = 1
	}
	d.aperture += (aperture - d.aperture) * ease
	d.press += (press - d.press) * ease
	d.tint = mix(d.tint, tint, ease)
	if motion || act.mode.spinning() {
		d.time = math.Mod(d.time+dt, 120)
	}
	a.tunnel.step(gtx.Now, speed*(1-.85*float64(sheet)), tint, !motion)
	if motion || act.mode.spinning() {
		d.pace.next(gtx, sheet == 1)
	}
}

// pace draws at the refresh rate of the display. A device that cannot keep up
// gets an even half rate instead: that looks smoother than dropped frames.
type pace struct {
	last    time.Time
	average float64 // seconds between frames at full rate
	frames  int
	slow    bool
}

const (
	paceSample = 40 // frames before the average counts
	paceLimit  = .023
	// Shorter than two refreshes of a 60 Hz display, so that a frame is asked
	// for just before the second one rather than after it.
	halfRate = 20 * time.Millisecond
)

func (p *pace) next(gtx layout.Context, covered bool) {
	if p.slow || covered { // under an open panel motion is barely visible
		p.last = time.Time{}
		gtx.Execute(op.InvalidateCmd{At: gtx.Now.Add(halfRate)})
		return
	}
	// A pause between frames, such as a hidden window, says nothing about speed.
	if dt := gtx.Now.Sub(p.last).Seconds(); !p.last.IsZero() && dt > 0 && dt < .25 {
		if p.frames == 0 {
			p.average = dt
		}
		p.average += (dt - p.average) * .05
		p.frames++
		p.slow = p.frames > paceSample && p.average > paceLimit
	}
	p.last = gtx.Now
	gtx.Execute(op.InvalidateCmd{})
}

// dialSide is the diameter of the control in a content area of this size.
func (a *App) dialSide(gtx layout.Context, size image.Point) int {
	short := min(size.X, size.Y)
	pad, button := cornerMetrics(gtx, short)
	diameter := min(float32(gtx.Dp(214)), .55*float32(short))
	lens := min(float32(gtx.Dp(344)), .78*float32(short))
	if a.screen == screenImport {
		// Close sits on the longer axis; keep the viewfinder clear of it.
		lens = min(lens, float32(max(size.X, size.Y)-2*(pad+button+gtx.Dp(8))))
		if a.opts.ListenAudio != nil {
			lens = min(lens, float32(size.Y-2*(pad+button+gtx.Dp(8))))
		}
		lens = max(lens, float32(short)*.4)
	}
	diameter += (lens - diameter) * a.dial.aperture
	return max(0, int(diameter*(1-.045*a.dial.press)+.5))
}

func cornerMetrics(gtx layout.Context, short int) (pad, button int) {
	return min(gtx.Dp(28), max(gtx.Dp(12), short/22)), min(gtx.Dp(52), short/3)
}

// dashboard uses one fixed center, independent of which corner actions exist.
func (a *App) dashboard(gtx layout.Context, act action) layout.Dimensions {
	size := gtx.Constraints.Max
	short := min(size.X, size.Y)
	if short <= 0 {
		return layout.Dimensions{}
	}
	pad, button := cornerMetrics(gtx, short)
	showCorners := a.screen != screenWork && (a.screen != screenImport || !a.scanner.busy())
	if showCorners {
		a.cornerButton(gtx, image.Pt(pad, pad), button, &a.servers, "Servers", serverGlyph)
		a.cornerButton(gtx, image.Pt(size.X-pad-button, pad), button, &a.settings, "Settings", prefsGlyph)
	}
	if a.screen == screenImport {
		bottom := size.Y - pad - button
		if !a.scanner.busy() {
			if a.opts.ScanFile != nil {
				a.cornerButton(gtx, image.Pt(pad, bottom), button, &a.vpn.file, "Choose a file", fileGlyph)
			}
			if a.opts.ListenAudio != nil {
				name, glyph := "Listen for a connection", micGlyph
				if a.scanner.audioMode() {
					name, glyph = "Stop listening", micOffGlyph
				}
				a.cornerButton(gtx, image.Pt((size.X-button)/2, bottom), button, &a.vpn.microphone, name, glyph)
			}
			a.cornerButton(gtx, image.Pt(size.X-pad-button, bottom), button, &a.vpn.chooseLink, "Paste a link", pasteGlyph)
		}
		// On narrow screens the mic takes the old bottom-center spot.
		closeAt := image.Pt((size.X-button)/2, pad)
		if size.X > size.Y {
			closeAt = image.Pt(size.X-pad-button, (size.Y-button)/2)
		}
		a.cornerButton(gtx, closeAt, button, &a.dismiss, "Close", cancelGlyph)
	}
	side := a.dialSide(gtx, size)
	if side < 2 {
		return layout.Dimensions{Size: size}
	}
	gtx.Constraints = layout.Exact(image.Pt(side, side))
	defer op.Offset(size.Sub(gtx.Constraints.Max).Div(2)).Push(gtx.Ops).Pop()
	a.drawDial(gtx, act, side)
	// Register only the circular face, never the surrounding pulse.
	defer clip.Ellipse{Max: gtx.Constraints.Max}.Push(gtx.Ops).Pop()
	target := func(gtx layout.Context) layout.Dimensions {
		semantic.LabelOp(a.tr(act.name)).Add(gtx.Ops)
		if act.click != nil {
			semantic.Button.Add(gtx.Ops)
			pointer.CursorPointer.Add(gtx.Ops)
			if gtx.Enabled() {
				a.tooltip.hover(gtx, act.click, a.tr(act.name))
			}
		}
		if a.screen == screenWork {
			semantic.DescriptionOp(a.tr(a.step.Title())).Add(gtx.Ops)
		} else if a.screen == screenWelcome {
			s := a.vpnSnapshot()
			detail := a.tr(vpnStatus(s.State))
			if s.Code != vpn.CodeOK {
				detail = a.tr(s.Code.Error())
			} else if a.vpn.selected != nil {
				detail += " · " + a.vpn.selected.profile.Label()
			}
			semantic.DescriptionOp(detail).Add(gtx.Ops)
		}
		return layout.Dimensions{Size: gtx.Constraints.Max}
	}
	if act.click == nil {
		if a.screen == screenImport && gtx.Enabled() {
			// A live preview or listening dial is not empty backdrop.
			event.Op(gtx.Ops, &a.dial)
		}
		target(gtx)
	} else {
		act.click.Layout(gtx, target)
	}
	return layout.Dimensions{Size: size}
}

// wave is the progress of the ripple that invites to press the dial. A device
// that struggles goes without it.
func (a *App) wave(act action) float32 {
	if !a.prefs.ReducedMotion && !a.dial.pace.slow {
		switch act.mode {
		case dialQR, dialPower, dialExternal, dialPermission:
			return float32(math.Mod(a.dial.time/2, 1))
		}
	}
	return 1
}

func (a *App) cornerButton(gtx layout.Context, at image.Point, side int, click *widget.Clickable, name string, glyph inputGlyph) {
	defer op.Offset(at).Push(gtx.Ops).Pop()
	c := control{click: click, name: name, glyph: glyph}
	a.button(gtx, c, side, true)
}

func (a *App) drawDial(gtx layout.Context, act action, side int) {
	d, p := &a.dial, colors(a.theme)
	r := side / 2
	defer op.Offset(image.Pt(r, r)).Push(gtx.Ops).Pop()
	scale := float32(side)
	ellipse := func(q float32) clip.Ellipse {
		radius := max(1, int(scale*q+.5))
		return clip.Ellipse(image.Rect(-radius, -radius, radius, radius))
	}
	lit := act.mode == dialQR || act.mode == dialPower || act.mode == dialExternal || act.mode == dialConnected
	look := dialLook{side: side, tint: d.tint, lit: lit, open: act.mode.spinning()}
	if act.click != nil && a.active(gtx, act.click) {
		amount := float32(.14)
		if p.light {
			amount = .22
		}
		look.tint = mix(look.tint, white, amount)
		if line := p.buttonOutline(p.ink, gtx.Focused(act.click)); line.A != 0 {
			ring(gtx, f32.Pt(scale*.528, scale*.528), .009*scale, line)
		}
	}
	if wave := a.wave(act); wave < 1 {
		reach := scale * 2 * waveReach
		drawTexture(gtx, bakeWave(look.tint, wave), reach, reach)
	}
	d.face.draw(gtx, look)
	tint, ink := look.tint, look.tint
	if lit {
		ink = asphalt
	}
	if act.mode.spinning() {
		start := float32(d.time * math.Pi * 2)
		span := float32(1.6 + .8*math.Sin(d.time*3))
		if act.mode == dialSetup {
			start, span = -math.Pi/2, 2*math.Pi*(a.progress()+.045)
			if !a.prefs.ReducedMotion {
				span += .11 * float32(1+math.Sin(d.time*3))
			}
		}
		arc(gtx, .46*scale, start, span, .022*scale, tint)
	}
	if act.mode == dialLens {
		crop := ellipse(.43).Push(gtx.Ops)
		drawTexture(gtx, a.scanner.preview, scale*.86, scale*.86)
		a.focusMarks(gtx, scale, tint)
		crop.Pop()
		return
	}
	if act.mode == dialPermission || act.mode == dialListening {
		a.permissionPrompt(gtx, act, side, tint)
		return
	}
	if act.glyph == nil {
		return
	}
	k := float32(.42)
	if act.mode == dialQR {
		k = .40
	}
	if !a.prefs.ReducedMotion {
		t := max(0, min(1, gtx.Now.Sub(d.changed).Seconds()/.26))
		k *= float32(1 - .7*(1-t)*(1-t))
	}
	x := 0
	if act.mode == dialInvalid && !a.prefs.ReducedMotion {
		t := min(1, max(0, gtx.Now.Sub(d.changed).Seconds()/.4))
		x = int(.04 * float64(side) * (1 - t) * math.Sin(6*math.Pi*t))
	}
	glyphAt(gtx, image.Pt(x, 0), int(k*scale), act.glyph, ink)
	switch act.mode {
	case dialConnected:
		glyphAt(gtx, image.Pt(0, int(.285*scale)), side/8, lockedGlyph, ink)
	case dialExternal:
		glyphAt(gtx, image.Pt(0, int(.285*scale)), side/8, externalGlyph, ink)
	case dialRetry:
		glyphAt(gtx, image.Pt(0, int(.285*scale)), side/8, retryGlyph, ink)
	case dialUnavailable:
		if a.scanner.state == noCamera {
			var slash clip.Path
			slash.Begin(gtx.Ops)
			slash.MoveTo(f32.Pt(-k*scale/2, -k*scale/2))
			slash.LineTo(f32.Pt(k*scale/2, k*scale/2))
			stroke(gtx, slash.End(), scale*.04, asphalt)
			glyphAt(gtx, image.Pt(0, int(.285*scale)), side/8, retryGlyph, ink)
		}
	}
}

func (a *App) permissionPrompt(gtx layout.Context, act action, side int, tint color.NRGBA) {
	bob := 0
	if !a.prefs.ReducedMotion {
		bob = int(.018 * float64(side) * math.Sin(a.dial.time*math.Pi*2))
	}
	glyphAt(gtx, image.Pt(0, -side/6+bob), side/5, act.glyph, tint)
	box := image.Pt(side*64/100, side*29/100)
	defer op.Offset(image.Pt(-box.X/2, side/10-box.Y/2)).Push(gtx.Ops).Pop()
	gtx.Constraints = layout.Exact(box)
	l := strong(a.theme, a.tr(act.name))
	l.Color, l.Alignment, l.MaxLines = chalk, text.Middle, 2
	l.TextSize = min(17, gtx.Metric.PxToSp(max(1, side/15)))
	layout.Center.Layout(gtx, l.Layout)
}

func (a *App) focusMarks(gtx layout.Context, size float32, tint color.NRGBA) {
	for _, sx := range []float32{-1, 1} {
		for _, sy := range []float32{-1, 1} {
			x, y := sx*size, sy*size
			var p clip.Path
			p.Begin(gtx.Ops)
			p.MoveTo(f32.Pt(x*.19, y*.28))
			p.LineTo(f32.Pt(x*.25, y*.28))
			p.QuadTo(f32.Pt(x*.28, y*.28), f32.Pt(x*.28, y*.25))
			p.LineTo(f32.Pt(x*.28, y*.19))
			stroke(gtx, p.End(), size*.014, tint)
		}
	}
	if !a.prefs.ReducedMotion {
		y, x := int(.25*float64(size)*math.Sin(a.dial.time*math.Pi)), int(size*.255)
		for i := 3; i > 0; i-- {
			dy := max(1, int(size*.004*float32(i*i)))
			paint.FillShape(gtx.Ops, alpha(tint, uint8(255/(i*i))), clip.Rect(image.Rect(-x, y-dy, x, y+dy)).Op())
		}
	}
}

func arc(gtx layout.Context, r, start, span, width float32, c color.NRGBA) {
	var path clip.Path
	path.Begin(gtx.Ops)
	path.MoveTo(f32.Pt(r*float32(math.Cos(float64(start))), r*float32(math.Sin(float64(start)))))
	path.ArcTo(f32.Point{}, f32.Point{}, span)
	stroke(gtx, path.End(), width, c)
}
