package gui

import (
	"context"
	"errors"
	"image"
	"io"
	"strings"
	"time"

	"gioui.org/io/key"
	"gioui.org/io/transfer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/paint"

	"github.com/honorens/tunvi/internal/camera"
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
)

type scanner struct {
	state     scanState
	requested bool
	pasteTag  *pasteRequest
	frames    chan paint.ImageOp
	preview   paint.ImageOp
	deadline  time.Time
	candidate profile.Profile
}

func (s scanner) busy() bool {
	return s.state == picking || s.state == pasting || s.state == validating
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

// PauseCamera drops the last image as well as the stream. Regaining a window
// must not turn on the camera without a new gesture.
func (a *App) PauseCamera() {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.screen == screenImport && a.scanner.state == viewfinder {
		a.clearImport()
		a.scanner.state = paused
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
			a.scanner.state = noCamera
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
				s.state = permission
			case errors.Is(err, camera.ErrUnavailable):
				s.state = noCamera
			case err != nil:
				a.validateImport(profile.Profile{})
			default:
				a.validateImport(p)
			}
		})
	}()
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
				value, _ := readPaste(data.Open(), profile.MaxLinkBytes, true)
				a.validateImport(parsedProfile(value))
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
		if v.add(s.candidate, v.canConnect(a.vpnSnapshot())) {
			v.command = vpn.CodeOK
			a.saveServers()
			a.show(screenWelcome)
			return
		}
		if s.candidate.IsValid() {
			// A valid profile that did not fit: offer the list for removal.
			a.show(screenServers)
			v.problem = "Remove a server before adding more."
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
				value, _ := readPaste(io.NopCloser(strings.NewReader(text)), profile.MaxLinkBytes, true)
				a.validateImport(parsedProfile(value))
			}
		})
	case v.camera.Clicked(gtx):
		a.startCamera(true)
	}
}
