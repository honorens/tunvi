package gui

import (
	"image"
	"image/color"
	"io"
	"math"
	"strings"
	"testing"
	"time"

	"gioui.org/gpu/headless"
	"gioui.org/io/key"
	"gioui.org/io/semantic"
	"gioui.org/io/transfer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/paint"
	"gioui.org/unit"
	"gioui.org/widget"
)

func TestInputPasteReplacesOnlyItsField(t *testing.T) {
	h := newHarness(t, &fakeBackend{})
	for _, tt := range []struct {
		name, value string
		field       *field
	}{
		{"server", "203.0.113.7", &h.server},
		{"password", "  example password  ", &h.password},
		{"domain", "vpn.example.com\r\n", &h.domain},
		{"user", "admin", &h.user},
		{"ssh key", "example first line\nexample second line", &h.key},
	} {
		t.Run(tt.name, func(t *testing.T) {
			h.show(screenForm)
			if tt.field == &h.user || tt.field == &h.key {
				h.show(screenOptions)
			}
			fields := []*field{&h.server, &h.password, &h.domain, &h.user, &h.key}
			before := make(map[*field]string)
			for _, f := range fields {
				before[f] = f.Text()
			}
			h.frame()
			if h.router.ClipboardRequested() {
				t.Fatal("rendering the form requested clipboard data")
			}
			tt.field.paste.Click()
			h.frame()
			if !h.router.ClipboardRequested() {
				t.Fatal("the paste button did not request the clipboard")
			}
			h.router.Queue(transfer.DataEvent{Type: clipboardText, Open: func() io.ReadCloser {
				return io.NopCloser(strings.NewReader(tt.value))
			}})
			h.frame()
			if !tt.field.SingleLine {
				before[tt.field] = tt.value
			} else {
				before[tt.field] = strings.TrimRight(tt.value, "\r\n")
			}
			for _, f := range fields {
				if f.Text() != before[f] {
					t.Fatal("paste did not update exactly the requested field")
				}
			}
		})
	}
}

func TestInputRejectsOversizeAndMultilinePaste(t *testing.T) {
	f := newField("Example", "", "", key.HintText)
	f.SetText("keep")
	f.pasteLimit = 10
	for _, s := range []string{"", "two\nlines", "eleven chars", "\xff"} {
		f.applyPaste(io.NopCloser(strings.NewReader(s)))
		if f.Text() != "keep" || f.problem == "" {
			t.Fatal("invalid clipboard content replaced the field")
		}
	}
}

// Text sits in the middle of its control because the line box is centered and
// the bundled fonts have even metrics. Nothing is shifted by hand.
func TestTextIsVerticallyCentered(t *testing.T) {
	const width, height, scale = 640, 200, 2
	w, err := headless.NewWindow(width, height)
	if err != nil {
		t.Skip("no headless graphics device")
	}
	defer w.Release()
	h := newHarness(t, &fakeBackend{})
	input := func(hint, value string) layout.Widget {
		f := newField("Example", hint, "", key.HintText)
		f.SetText(value)
		return func(gtx layout.Context) layout.Dimensions { return h.input(gtx, &f) }
	}
	blank := func(gtx layout.Context, _ color.NRGBA) layout.Dimensions {
		return layout.Dimensions{Size: gtx.Constraints.Max}
	}
	// Flat letters: neither ascenders nor descenders move the middle.
	for name, draw := range map[string]layout.Widget{
		"placeholder": input("EXAMPLE", ""),
		"value":       input("EXAMPLE", "EXAMPLE"),
		"cyrillic":    input("ПРИМЕР", "ПРИМЕР"),
		"client":      h.row(new(widget.Clickable), "EXAMPLE", "", blank, blank, false),
	} {
		t.Run(name, func(t *testing.T) {
			var ops op.Ops
			paint.Fill(&ops, asphalt)
			dims := draw(layout.Context{
				Constraints: layout.Constraints{Max: image.Pt(width, height)},
				Metric:      unit.Metric{PxPerDp: scale, PxPerSp: scale}, Ops: &ops,
			})
			if err := w.Frame(&ops); err != nil {
				t.Fatal(err)
			}
			img := image.NewRGBA(image.Rect(0, 0, width, height))
			if err := w.Screenshot(img); err != nil {
				t.Fatal(err)
			}
			top, bottom := dims.Size.Y, -1
			for y := 8; y < dims.Size.Y-8; y++ {
				for x := 26; x < 380; x++ { // between the border and the paste icon
					if img.RGBAAt(x, y).R > surface.R+40 {
						top, bottom = min(top, y), max(bottom, y)
					}
				}
			}
			if bottom < top {
				t.Fatal("no visible text")
			}
			if off := float64(top+bottom+1-dims.Size.Y) / 2 / scale; math.Abs(off) > 1 {
				t.Fatalf("text is %.1f dp off the center", off)
			}
		})
	}
}

func TestDashboardFitsLandscape(t *testing.T) {
	h, _ := newVPNHarness(t)
	h.show(screenWelcome)
	h.opts.ScanFile = cancelScan
	h.setLanguage("ru")
	for range 2 {
		h.ops.Reset()
		h.Layout(layout.Context{
			Ops: &h.ops, Source: h.router.Source(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
			Constraints: layout.Exact(image.Pt(640, 360)),
		}, layout.Inset{Top: 20, Bottom: 20, Left: 36, Right: 36})
		h.router.Frame(&h.ops)
	}
	nodes := h.router.AppendSemantics(nil)
	for _, name := range []string{"Открыть QR-код", "Серверы", "Настройки"} {
		found := false
		for _, node := range nodes {
			if node.Desc.Class == semantic.Button && node.Desc.Label == name {
				found = true
				if b := node.Desc.Bounds; b.Empty() || !b.In(image.Rect(36, 20, 604, 340)) {
					t.Errorf("%s exceeds landscape safe area: %v", name, b)
				}
			}
		}
		if !found {
			t.Errorf("%s is not fully visible in landscape", name)
		}
	}
}

func TestPrimaryActionsFitCompactPhone(t *testing.T) {
	h, _ := newVPNHarness(t)
	for _, tt := range []struct {
		screen screen
		labels []string
	}{
		{screenWelcome, []string{"Import QR code", "Servers", "Settings"}},
		{screenServers, []string{"Close", "Import QR code", "Set up my server"}},
		{screenForm, []string{"Back", "Close", "Import QR code", "Paste into Domain (optional)", "Set up my server", "More options"}},
		{screenOptions, []string{"Back", "Close", "Paste into User name", "Paste into SSH key (optional)", "VPN settings"}},
		{screenImport, []string{"Close", "Paste a link", "Scan with camera", "Choose a file", "Listen for a connection"}},
	} {
		h.opts.ScanFile, h.opts.ScanCamera = cancelScan, cancelScan
		h.opts.ListenAudio = cancelScan
		h.show(tt.screen)
		if tt.screen == screenImport {
			h.openImport(screenWelcome)
		}
		for range 2 {
			h.ops.Reset()
			h.Layout(layout.Context{
				Ops: &h.ops, Source: h.router.Source(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
				Now: time.Now().Add(time.Second), Constraints: layout.Exact(image.Pt(360, 600)),
			}, layout.Inset{Top: 24, Bottom: 24})
			h.router.Frame(&h.ops)
		}
		nodes := h.router.AppendSemantics(nil)
		for _, label := range tt.labels {
			found := false
			for _, node := range nodes {
				if node.Desc.Label == label && node.Desc.Bounds.Min.Y >= 24 &&
					node.Desc.Bounds.Max.Y <= 576 {
					found = true
					break
				}
			}
			if !found {
				t.Errorf("screen %d: %q does not fit the initial viewport", tt.screen, label)
				for _, node := range nodes {
					if node.Desc.Label != "" {
						t.Logf("visible control %q: %v", node.Desc.Label, node.Desc.Bounds)
					}
				}
			}
		}
	}
}

func TestWelcomeOffersSeparatePaths(t *testing.T) {
	h := newHarness(t, &fakeBackend{})
	h.show(screenWelcome)
	h.frame()
	if h.router.ClipboardRequested() || h.CanGoBack() {
		t.Fatal("the welcome screen read the clipboard or claimed a previous screen")
	}
	h.servers.Click()
	h.frame()
	h.newServer.Click()
	h.frame()
	if h.screen != screenForm {
		t.Fatal("the setup choice did not open the installer")
	}
	h.back.Click()
	h.frame()
	if h.screen != screenServers {
		t.Fatal("Back did not return to the previous page")
	}
	h.newServer.Click()
	h.frame()
	h.dismiss.Click()
	h.frame()
	if h.screen != screenWelcome {
		t.Fatal("Close did not leave the whole panel")
	}
	h.existingServer.Click()
	h.frame()
	if h.screen != screenImport {
		t.Fatal("an installer-only build should still offer an import path")
	}
}
