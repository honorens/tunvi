package gui

import (
	"context"
	"errors"
	"image"
	"io"
	"strings"
	"time"

	"gioui.org/gesture"
	"gioui.org/io/key"
	"gioui.org/io/transfer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/paint"

	"github.com/honorens/tunvi/internal/camera"
	"github.com/honorens/tunvi/internal/invite"
	"github.com/honorens/tunvi/internal/vpn"
	"github.com/honorens/tunvi/internal/vpn/profile"
)

type scanState uint8

const (
	viewfinder scanState = iota
	permission
	noInput // neither a camera nor a microphone
	paused
	picking
	pasting
	validating
	rejected
	listening // without a camera
	audioPermission
)

type audioState uint8

const (
	audioOff audioState = iota
	audioLive
	audioDenied
	audioMissing
)

// ErrAudioPermission lets a native input distinguish denial from a missing
// microphone. Permission is only requested while the import screen is open.
var ErrAudioPermission = errors.New("microphone permission required")

// An encoded invitation can be larger than a raw profile.
const maxPastedInvite = 2 * profile.MaxLinkBytes

// The camera and the microphone work at the same time, so nobody has to know
// which of them the other device needs.
type scanner struct {
	state        scanState
	capture      context.Context
	cameraDenied bool
	audio        audioState
	pasteTag     *pasteRequest
	frames       chan paint.ImageOp
	preview      paint.ImageOp
	deadline     time.Time
	candidate    profile.Profile
}

func (s scanner) busy() bool {
	return s.state == picking || s.state == pasting || s.state == validating
}

func (a *App) openImport(from screen) {
	a.vpn.importFrom = from
	a.show(screenImport)
	a.startScan()
}

func (a *App) clearImport() {
	v := &a.vpn
	if v.cancelScan != nil {
		v.cancelScan()
		v.cancelScan = nil
	}
	v.problem = ""
	a.scanner = scanner{}
}

// PauseCamera drops the preview and stops window-owned capture and playback.
// Regaining a window must not turn capture back on without a new gesture.
func (a *App) PauseCamera() {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.screen == screenImport && (a.scanner.state == viewfinder || a.scanner.state == listening) {
		a.pauseScan()
	}
	if a.export.action == &a.export.play {
		a.stopShareAction()
	}
}

func (a *App) pauseScan() {
	a.clearImport()
	a.scanner.state = paused
}

// startScan opens the camera. The system shows one permission question at a
// time, so the microphone follows with the first picture, or without a camera.
func (a *App) startScan() {
	ctx := a.beginScan()
	if a.opts.Camera == nil {
		a.cameraEnded(camera.ErrUnavailable)
		return
	}
	frames := make(chan paint.ImageOp, 1)
	a.scanner.frames = frames
	a.scan(ctx, func(ctx context.Context) (profile.Profile, error) {
		return camera.Scan(ctx, a.opts.Camera, true, func(frame *image.Gray) {
			if len(frames) == 0 && ctx.Err() == nil {
				// Convert the preview off the UI thread. This channel belongs
				// only to this attempt, including after a cancel and restart.
				frames <- paint.NewImageOp(frame)
				a.opts.Invalidate()
			}
		})
	}, a.cameraEnded)
}

func (a *App) beginScan() context.Context {
	a.clearImport()
	ctx, cancel := context.WithCancel(context.Background())
	a.vpn.cancelScan, a.scanner.capture = cancel, ctx
	return ctx
}

// scan runs one input. The first profile ends all inputs of the attempt.
func (a *App) scan(ctx context.Context, read func(context.Context) (profile.Profile, error), ended func(error)) {
	go func() {
		p, err := read(ctx)
		a.post(ctx, independentJob, func() {
			switch {
			case ctx.Err() != nil:
			case err != nil:
				ended(err)
			default:
				a.validateImport(p)
			}
		})
	}()
}

func (a *App) cameraEnded(err error) {
	s := &a.scanner
	s.frames, s.preview = nil, paint.ImageOp{}
	switch {
	case errors.Is(err, context.Canceled):
		a.pauseScan()
		return
	case errors.Is(err, camera.ErrPermission):
		s.cameraDenied = true
	case !errors.Is(err, camera.ErrUnavailable):
		a.validateImport(profile.Profile{})
		return
	}
	s.state = listening
	switch s.audio {
	case audioOff:
		a.startAudio()
	case audioDenied, audioMissing:
		a.withoutInput()
	}
}

func (a *App) startAudio() {
	if a.opts.ListenAudio == nil {
		a.audioEnded(errNoAudio)
		return
	}
	a.scanner.audio = audioLive
	a.scan(a.scanner.capture, a.opts.ListenAudio, a.audioEnded)
}

var errNoAudio = errors.New("no microphone")

func (a *App) audioEnded(err error) {
	s := &a.scanner
	switch {
	case errors.Is(err, context.Canceled):
		s.audio = audioOff // starts again with the next picture
		if s.state == listening {
			a.pauseScan()
		}
		return
	case errors.Is(err, ErrAudioPermission):
		s.audio = audioDenied
	default:
		s.audio = audioMissing
	}
	if s.state == listening {
		a.withoutInput()
	}
}

func (a *App) withoutInput() {
	state := noInput
	switch s := a.scanner; {
	case s.cameraDenied:
		state = permission
	case s.audio == audioDenied:
		state = audioPermission
	}
	a.clearImport()
	a.scanner.state = state
}

func (a *App) pickFile() {
	ctx := a.beginScan()
	a.scanner.state = picking
	a.scan(ctx, a.opts.ScanFile, func(err error) {
		if errors.Is(err, context.Canceled) {
			a.startScan()
		} else {
			a.validateImport(profile.Profile{})
		}
	})
}

// ImportProfile receives a validated profile from a system link activation.
// It never changes or starts an active VPN connection.
func (a *App) ImportProfile(p profile.Profile) {
	if !p.IsValid() {
		return
	}
	a.mu.Lock()
	if a.screen == screenWork {
		// Do not dismiss an unattended installation in progress.
		if a.vpn.add(p, false) {
			a.saveServers()
		}
	} else {
		a.acceptImport(p)
	}
	a.publishMenu()
	a.mu.Unlock()
	a.opts.Invalidate()
}

func (a *App) acceptImport(p profile.Profile) bool {
	v := &a.vpn
	if v.add(p, v.canConnect(a.vpnSnapshot())) {
		v.command = vpn.CodeOK
		a.saveServers()
		a.show(screenWelcome)
		return true
	}
	if p.IsValid() {
		a.show(screenServers)
		v.problem = "Remove a server before adding more."
		return true
	}
	return false
}

func pastedInvite(text string) profile.Profile {
	p, _ := invite.Parse(text)
	return p
}

func (a *App) validateImport(p profile.Profile) {
	a.clearImport()
	s := &a.scanner
	s.state, s.candidate = validating, p
	// Let the aperture contract before presenting a second, very different
	// action at the same location. No queued tap can start a connection.
	s.deadline = a.opts.Now().Add(420 * time.Millisecond)
}

func (a *App) updateImport(gtx layout.Context) {
	for {
		e, ok := a.scanBackdrop.Update(gtx.Source)
		if !ok {
			break
		}
		if e.Kind == gesture.KindClick {
			hideKeyboard(gtx)
			a.goBack()
			return
		}
	}
	v, s := &a.vpn, &a.scanner
	if !s.deadline.IsZero() && gtx.Now.Before(s.deadline) {
		gtx.Execute(op.InvalidateCmd{At: s.deadline})
	}
	switch s.state {
	case picking:
		return
	case pasting:
		if e, ok := gtx.Event(transfer.TargetFilter{Target: s.pasteTag, Type: clipboardText}); ok {
			if data, ok := e.(transfer.DataEvent); ok {
				// Do not put an imported credential in an editor's undo history.
				value, _ := readPaste(data.Open(), maxPastedInvite, true)
				a.validateImport(pastedInvite(value))
				return
			}
		}
		if !gtx.Now.Before(s.deadline) {
			a.validateImport(profile.Profile{})
		}
		return
	case validating:
		if gtx.Now.Before(s.deadline) {
			return
		}
		// An active connection keeps its server; the new one joins the list.
		if a.acceptImport(s.candidate) {
			return
		}
		s.state, s.deadline = rejected, gtx.Now.Add(1100*time.Millisecond)
		gtx.Execute(op.InvalidateCmd{At: s.deadline})
	case rejected:
		if !gtx.Now.Before(s.deadline) {
			a.startScan()
		}
	case viewfinder:
		select {
		case s.preview = <-s.frames:
			if s.audio == audioOff {
				a.startAudio()
			}
		default:
		}
	}

	paste := v.chooseLink.Clicked(gtx)
	if e, ok := gtx.Event(key.Filter{Name: "V", Required: key.ModShortcut}); ok {
		if k, ok := e.(key.Event); ok && k.State == key.Press {
			paste = true
		}
	}
	switch {
	case a.opts.ScanFile != nil && v.file.Clicked(gtx):
		a.pickFile()
	case paste:
		a.clearImport()
		s.state, s.deadline = pasting, gtx.Now.Add(5*time.Second)
		if a.opts.ReadClipboard != nil {
			s.deadline = gtx.Now.Add(2 * time.Minute) // the system may ask for permission
		}
		tag := new(pasteRequest)
		s.pasteTag = tag
		a.readClipboard(gtx, tag, func(text string) {
			if a.scanner.pasteTag == tag {
				value, _ := readPaste(io.NopCloser(strings.NewReader(text)), maxPastedInvite, true)
				a.validateImport(pastedInvite(value))
			}
		})
	case v.digits.Clicked(gtx):
		a.openCode()
	case v.scan.Clicked(gtx):
		if s.state == noInput {
			a.openCode()
		} else {
			a.startScan()
		}
	}
}
