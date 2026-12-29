package gui

import (
	"context"
	"image"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/io/pointer"

	"github.com/honorens/tunvi/internal/vpn/profile"
)

func TestImportBackdropStopsCapture(t *testing.T) {
	for _, tc := range []struct {
		name   string
		source pointer.Source
		state  scanState
		from   screen
	}{
		{"camera mouse click", pointer.Mouse, viewfinder, screenWelcome},
		{"microphone touch tap", pointer.Touch, listening, screenServers},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, _ := newVPNHarness(t)
			t.Cleanup(h.Close)
			h.opts.Phone = tc.source == pointer.Touch
			h.prefs.ReducedMotion = true
			started, stopped := make(chan struct{}), make(chan struct{})
			capture := func(ctx context.Context) error {
				close(started)
				<-ctx.Done()
				close(stopped)
				return ctx.Err()
			}
			if tc.state == viewfinder {
				h.opts.Camera = func(ctx context.Context, _ bool, _ func(*image.Gray)) error { return capture(ctx) }
			} else {
				h.opts.ScanCamera = cancelScan
				h.opts.ListenAudio = func(ctx context.Context) (profile.Profile, error) {
					return profile.Profile{}, capture(ctx)
				}
			}
			h.show(tc.from)
			h.frame()
			h.openImport(tc.from)
			h.frame()
			h.frame()

			var id pointer.ID
			tap := func(at f32.Point) {
				if tc.source == pointer.Touch {
					id++
				}
				h.router.Queue(pointer.Event{
					Kind: pointer.Press, Source: tc.source, PointerID: id, Position: at, Buttons: pointer.ButtonPrimary,
				})
				h.frame()
				h.router.Queue(pointer.Event{Kind: pointer.Release, Source: tc.source, PointerID: id, Position: at})
				h.frame()
			}
			if tc.state == listening {
				tap(f32.Pt(200, 750))
			}
			select {
			case <-started:
			case <-time.After(3 * time.Second):
				t.Fatal("capture never started")
			}
			if h.screen != screenImport || h.scanner.state != tc.state {
				t.Fatal("scanner or microphone button was intercepted by the backdrop")
			}
			tap(f32.Pt(200, 400))
			if h.screen != screenImport || h.scanner.state != tc.state {
				t.Fatal("tapping the dial dismissed the scanner")
			}

			tap(f32.Pt(32, 180))
			if h.screen != tc.from || h.vpn.cancelScan != nil {
				t.Fatal("tapping the backdrop did not close the scanner and return to its source")
			}
			select {
			case <-stopped:
			case <-time.After(3 * time.Second):
				t.Fatal("capture kept running after backdrop dismissal")
			}
		})
	}
}
