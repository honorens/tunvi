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

func TestSoundActionsAndCompactImportLayout(t *testing.T) {
	h, _ := newVPNHarness(t)
	h.opts.ScanCamera = cancelScan
	h.opts.ListenAudio = func(context.Context) (profile.Profile, error) { return profile.Parse(sampleVPLink) }
	h.opts.ScanFile = cancelScan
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
	closeButton, mic := positions["Close"], positions["Listen for a connection"]
	if closeButton.Empty() || mic.Empty() || closeButton.Min.Y >= 100 || mic.Min.Y <= 480 ||
		closeButton.Min.X != mic.Min.X || mic.Overlaps(positions["Choose a file"]) || mic.Overlaps(positions["Paste a link"]) {
		t.Fatalf("close and microphone should be centered above and below the scanner: %v, %v", closeButton, mic)
	}
	h.vpn.microphone.Click()
	h.frame()
	waitForServer(t, h)

	saved, playing, stopped := make(chan []byte, 1), make(chan []byte, 1), make(chan struct{})
	h.opts.PlayAudio = func(ctx context.Context, wav []byte) error {
		playing <- wav
		<-ctx.Done()
		close(stopped)
		return ctx.Err()
	}
	h.opts.SaveAudio = func(_ context.Context, wav []byte) error { saved <- wav; return nil }
	h.openExternal(screenServers)
	h.frame()
	h.export.play.Click()
	h.frame()
	deadline := time.After(3 * time.Second)
	select {
	case wav := <-playing:
		if p, err := invite.Read(bytes.NewReader(wav)); err != nil || p.Link() != sampleVPLink {
			t.Fatal("wrong WAV played")
		}
	case <-deadline:
		t.Fatal("audio was not played")
	}
	h.export.play.Click()
	h.frame()
	select {
	case <-stopped:
	case <-deadline:
		t.Fatal("stop button did not stop the audio")
	}
	h.export.save.Click()
	h.frame()
	select {
	case wav := <-saved:
		if p, err := invite.Read(bytes.NewReader(wav)); err != nil || p.Link() != sampleVPLink {
			t.Fatal("wrong WAV saved")
		}
	case <-deadline:
		t.Fatal("audio was not saved")
	}
}
