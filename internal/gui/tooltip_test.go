package gui

import (
	"image"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/io/pointer"
	"gioui.org/io/semantic"
)

func TestTooltipFollowsCurrentControlAfterServerSheet(t *testing.T) {
	h := newHarness(t, &fakeBackend{})
	t.Cleanup(h.Close)
	h.opts.Camera, h.opts.ScanFile = idleCamera, cancelScan
	h.show(screenWelcome)
	h.sheet.since = time.Time{}
	h.frame()
	h.frame()

	button := func(name string) f32.Point {
		t.Helper()
		for _, n := range h.router.AppendSemantics(nil) {
			if n.Desc.Class == semantic.Button && n.Desc.Label == name && !n.Desc.Bounds.Empty() {
				return f32.Pt(float32(n.Desc.Bounds.Min.X+n.Desc.Bounds.Dx()/2), float32(n.Desc.Bounds.Min.Y+n.Desc.Bounds.Dy()/2))
			}
		}
		t.Fatalf("no %q button", name)
		return f32.Point{}
	}
	event := func(kind pointer.Kind, at f32.Point, buttons pointer.Buttons) {
		h.router.Queue(pointer.Event{Kind: kind, Source: pointer.Mouse, Position: at, Buttons: buttons})
		h.frame()
		h.frame()
	}
	click := func(at f32.Point) {
		event(pointer.Move, at, 0)
		event(pointer.Press, at, pointer.ButtonPrimary)
		event(pointer.Release, at, 0)
	}
	servers := button("Servers")
	event(pointer.Move, servers, 0)
	if !h.tooltip.seen || h.tooltip.over != &h.servers {
		t.Fatal("server button did not start a tooltip")
	}
	click(servers)
	if h.screen != screenServers {
		t.Fatal("server sheet was not opened")
	}
	h.sheet.since = time.Time{}
	h.frame()
	h.frame()
	click(button("Add a connection"))
	if h.screen != screenImport {
		t.Fatal("the add button did not open the scanner")
	}
	h.sheet.since = time.Time{}
	h.frame()
	h.frame()
	background := f32.Pt(200, 160)
	event(pointer.Move, background, 0)
	if h.tooltip.seen || h.tooltip.over != nil {
		t.Fatalf("the cursor is over the background but the tooltip is %q", h.tooltip.name)
	}
	file := button("Choose a file")
	event(pointer.Move, file, 0)
	if !h.tooltip.seen || h.tooltip.over != &h.vpn.file || h.tooltip.name != "Choose a file" {
		t.Fatalf("expected file tooltip, got %q", h.tooltip.name)
	}
	event(pointer.Move, background, 0)
	if h.tooltip.seen || h.tooltip.over != nil {
		t.Fatal("leaving the file button did not clear its tooltip")
	}
	event(pointer.Move, servers, 0)
	if !h.tooltip.seen || h.tooltip.over != &h.servers || h.tooltip.cursor != (image.Pt(int(servers.X), int(servers.Y))) {
		t.Fatal("returning to the server button did not restore its tooltip")
	}
}
