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
	noCamera
	paused
	picking
	pasting
	validating
	rejected
	listening
	audioPermission
	noAudio
)

// ErrAudioPermission lets a native input distinguish denial from a missing
// microphone. Permission is only requested while the import screen is open.
var ErrAudioPermission = errors.New("microphone permission required")

// An encoded invitation can be larger than a raw profile.
const maxPastedInvite = 2 * profile.MaxLinkBytes

type scanner struct {
	state     scanState
	requested bool
	resumeQR  bool
	pasteTag  *pasteRequest
	frames    chan paint.ImageOp
	preview   paint.ImageOp
	deadline  time.Time
	candidate profile.Profile
}

func (s scanner) busy() bool {
	return s.state == picking || s.state == pasting || s.state == validating
}

func (s scanner) audioMode() bool {
	return s.state == listening || s.state == audioPermission || s.state == noAudio
}

func (a *App) openImport(from screen) {
	a.vpn.importFrom = from
	a.show(screenImport)
	a.startCamera(false)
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
		a.clearImport()
		a.scanner.state = paused
	}
	if a.export.action == sharePlaying {
		a.clearShare()
	}
}

func (a *App) startCamera(request bool) {
	a.clearImport()
	a.scanner.requested = request
	if a.opts.Camera == nil {
		if a.opts.ScanCamera != nil {
			a.scanner.state = paused
			if request {
				a.scanProfile(a.opts.ScanCamera)
			}
		} else {
			a.cameraUnavailable()
		}
		return
	}
	frames := make(chan paint.ImageOp, 1)
	a.scanner.frames = frames
	a.scanProfile(func(ctx context.Context) (profile.Profile, error) {
		return camera.Scan(ctx, a.opts.Camera, request, func(frame *image.Gray) {
			if len(frames) == 0 && ctx.Err() == nil {
				// Convert the preview off the UI thread. This channel belongs
				// only to this attempt, including after a cancel and restart.
				frames <- paint.NewImageOp(frame)
				a.opts.Invalidate()
			}
		})
	})
}

func (a *App) cameraUnavailable() {
	if a.opts.ListenAudio == nil {
		a.scanner.state = noCamera
		return
	}
	a.startAudio(false)
}

func (a *App) startAudio(resumeQR bool) {
	if a.opts.ListenAudio == nil {
		return
	}
	a.clearImport()
	a.scanner.state, a.scanner.resumeQR = listening, resumeQR
	a.scanProfile(a.opts.ListenAudio)
}

// The live stream and native picker share a single, cancelable import slot.
func (a *App) scanProfile(scan func(context.Context) (profile.Profile, error)) {
	ctx, cancel := context.WithCancel(context.Background())
	a.vpn.cancelScan = cancel
	go func() {
		p, err := scan(ctx)
		a.post(ctx, independentJob, func() {
			if ctx.Err() != nil {
				return
			}
			cancel()
			a.vpn.cancelScan = nil
			s := &a.scanner
			s.frames, s.preview = nil, paint.ImageOp{}
			switch {
			case errors.Is(err, context.Canceled):
				if s.state == picking {
					a.startCamera(false)
				} else {
					s.state = paused
				}
			case errors.Is(err, camera.ErrPermission), errors.Is(err, vpn.CodePermissionDenied):
				if s.requested && a.opts.ListenAudio != nil {
					a.startAudio(false)
				} else {
					s.state = permission
				}
			case errors.Is(err, camera.ErrUnavailable):
				a.cameraUnavailable()
			case errors.Is(err, ErrAudioPermission):
				s.state = audioPermission
			case s.state == listening && err != nil:
				s.state = noAudio
			case err != nil:
				a.validateImport(profile.Profile{})
			default:
				a.validateImport(p)
			}
		})
	}()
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
			a.startCamera(false)
		}
	case viewfinder:
		select {
		case s.preview = <-s.frames:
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
		a.clearImport()
		s.state = picking
		a.scanProfile(a.opts.ScanFile)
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
	case a.opts.ListenAudio != nil && v.microphone.Clicked(gtx):
		switch {
		case s.audioMode() && s.resumeQR:
			a.startCamera(false)
		case s.audioMode():
			a.clearImport()
			a.scanner.state = paused
		default:
			a.startAudio(s.state == viewfinder || s.state == permission)
		}
	case v.audioRetry.Clicked(gtx) && (s.state == audioPermission || s.state == noAudio):
		a.startAudio(s.resumeQR)
	case v.camera.Clicked(gtx):
		a.startCamera(true)
	}
}
