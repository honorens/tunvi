package gui

import (
	"bytes"
	"context"
	"image"
	"testing"
	"time"

	"gioui.org/io/semantic"
	"gioui.org/layout"
	"gioui.org/unit"

	"github.com/honorens/tunvi/internal/camera"
	"github.com/honorens/tunvi/internal/invite"
	"github.com/honorens/tunvi/internal/vpn"
	"github.com/honorens/tunvi/internal/vpn/profile"
)

func TestInvitationCopiesAndImportsWithoutConnecting(t *testing.T) {
	h, commands := newVPNHarness(t)
	p := parsedProfile(sampleVPLink)
	h.vpn.add(p, true)
	h.openExternal(screenServers)
	h.frame()
	h.export.tabs[shareFiles].Click()
	h.frame()
	h.export.link.Click()
	h.frame()
	mime, data, ok := h.router.WriteClipboard()
	if !ok || mime != clipboardText || string(data) != invite.Link(p) {
		t.Fatal("did not copy the shareable invitation")
	}
	decoded, err := invite.Parse(string(data))
	if err != nil {
		t.Fatal(err)
	}
	h.ImportProfile(decoded)
	if h.vpn.selected == nil || h.screen != screenWelcome || len(h.vpn.servers) != 1 || h.vpnSnapshot().State != vpn.Idle {
		t.Fatal("invitation should select the imported profile once and leave the VPN off")
	}
	select {
	case <-commands:
		t.Fatal("import requested a connection")
	default:
	}
}

func TestUnavailableCameraStartsAudioAndCloseStopsIt(t *testing.T) {
	h, _ := newVPNHarness(t)
	h.opts.Camera = func(context.Context, bool, func(*image.Gray)) error { return camera.ErrUnavailable }
	started, stopped := make(chan struct{}), make(chan struct{})
	h.opts.ListenAudio = func(ctx context.Context) (profile.Profile, error) {
		close(started)
		<-ctx.Done()
		close(stopped)
		return profile.Profile{}, ctx.Err()
	}
	openVPNFromWelcome(t, h)
	deadline := time.After(3 * time.Second)
	for h.scanner.state != listening {
		select {
		case <-h.wake:
			h.frame()
		case <-deadline:
			t.Fatal("camera unavailability did not activate audio")
		}
	}
	select {
	case <-started:
	case <-deadline:
		t.Fatal("audio adapter was never started")
	}
	h.dismiss.Click()
	h.frame()
	select {
	case <-stopped:
	case <-deadline:
		t.Fatal("closing import left audio capture running")
	}
}

func TestCameraAndMicrophoneWorkTogether(t *testing.T) {
	h, _ := newVPNHarness(t)
	t.Cleanup(h.Close)
	picture := make(chan struct{})
	cameraStopped, asked := make(chan struct{}), make(chan bool, 1)
	h.opts.Camera = func(ctx context.Context, request bool, emit func(*image.Gray)) error {
		asked <- request
		<-picture
		emit(image.NewGray(image.Rect(0, 0, 64, 64)))
		<-ctx.Done()
		close(cameraStopped)
		return ctx.Err()
	}
	heard := make(chan struct{})
	h.opts.ListenAudio = func(ctx context.Context) (profile.Profile, error) {
		select {
		case <-heard:
			return profile.Parse(sampleVPLink)
		case <-ctx.Done():
			return profile.Profile{}, ctx.Err()
		}
	}
	openVPNFromWelcome(t, h)
	if !<-asked {
		t.Fatal("opening the scanner did not ask for the camera")
	}
	h.frame()
	if h.scanner.audio != audioOff {
		t.Fatal("the microphone question must wait for the camera question")
	}
	close(picture)
	h.until("the microphone did not follow the camera", func() bool { return h.scanner.audio == audioLive })
	if h.scanner.state != viewfinder {
		t.Fatal("the microphone replaced the viewfinder")
	}
	close(heard)
	waitForServer(t, h)
	select {
	case <-cameraStopped:
	case <-time.After(3 * time.Second):
		t.Fatal("the sound did not stop the camera")
	}
}

func TestScannerWithoutInputs(t *testing.T) {
	denied := func(context.Context, bool, func(*image.Gray)) error { return camera.ErrPermission }
	silent := func(context.Context) (profile.Profile, error) { return profile.Profile{}, ErrAudioPermission }
	for name, tt := range map[string]struct {
		camera camera.Stream
		audio  func(context.Context) (profile.Profile, error)
		want   scanState
	}{
		"nothing":           {nil, nil, noInput},
		"camera denied":     {denied, nil, permission},
		"both denied":       {denied, silent, permission},
		"microphone denied": {nil, silent, audioPermission},
	} {
		t.Run(name, func(t *testing.T) {
			h, _ := newVPNHarness(t)
			t.Cleanup(h.Close)
			h.opts.Camera, h.opts.ListenAudio = tt.camera, tt.audio
			openVPNFromWelcome(t, h)
			h.until("the scanner did not settle", func() bool { return h.scanner.state == tt.want })
			if tt.want == noInput {
				h.vpn.scan.Click()
				h.frame()
				if h.screen != screenCode {
					t.Fatal("a device without a camera and a microphone does not offer the digits")
				}
				h.Back()
				if h.screen != screenImport {
					t.Fatal("Back did not return to the other ways to import")
				}
			}
		})
	}
}

func TestSharedFilesAndSound(t *testing.T) {
	h, _ := newVPNHarness(t)
	h.vpn.add(parsedProfile(sampleVPLink), true)
	files, playing, stopped := make(chan invite.File, 1), make(chan []byte, 1), make(chan struct{})
	h.opts.PlayAudio = func(ctx context.Context, wav []byte) error {
		playing <- wav
		<-ctx.Done()
		close(stopped)
		return ctx.Err()
	}
	h.opts.SaveFile = func(_ context.Context, file invite.File) error { files <- file; return nil }
	h.openExternal(screenServers)
	h.frame()
	check := func(data []byte) {
		t.Helper()
		if p, err := invite.Read(bytes.NewReader(data)); err != nil || p.Link() != sampleVPLink {
			t.Fatalf("the other device cannot read it: %v", err)
		}
	}
	h.export.tabs[shareFiles].Click()
	h.frame()
	for _, click := range []func(){h.export.picture.Click, h.export.sound.Click, h.export.text.Click} {
		click()
		h.frame()
		check((<-files).Data)
		h.until("saving did not end", func() bool { return h.export.action == nil })
	}
	h.export.tabs[shareSound].Click()
	h.frame()
	h.export.play.Click()
	h.frame()
	check(<-playing)
	h.export.play.Click()
	h.frame()
	select {
	case <-stopped:
	case <-time.After(3 * time.Second):
		t.Fatal("the stop button did not stop the sound")
	}
}

func TestCompactImportLayout(t *testing.T) {
	h, _ := newVPNHarness(t)
	t.Cleanup(h.Close)
	h.opts.Camera, h.opts.ScanFile = idleCamera, cancelScan
	openVPNFromWelcome(t, h)
	h.ops.Reset()
	h.Layout(layout.Context{
		Ops: &h.ops, Source: h.router.Source(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
		Now: time.Now(), Constraints: layout.Exact(image.Pt(360, 600)),
	}, layout.Inset{Top: 24, Bottom: 24})
	h.router.Frame(&h.ops)
	positions := make(map[string]image.Rectangle)
	for _, node := range h.router.AppendSemantics(nil) {
		if node.Desc.Class == semantic.Button {
			positions[node.Desc.Label] = node.Desc.Bounds
		}
	}
	closeButton, digits := positions["Close"], positions["Enter the digits"]
	if closeButton.Empty() || digits.Empty() || closeButton.Min.Y >= 100 || digits.Min.Y <= 480 ||
		closeButton.Min.X != digits.Min.X || digits.Overlaps(positions["Choose a file"]) || digits.Overlaps(positions["Paste a link"]) {
		t.Fatalf("close and digits should be centered above and below the scanner: %v, %v", closeButton, digits)
	}
}
