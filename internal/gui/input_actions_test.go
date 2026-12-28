package gui

import (
	"image"
	"io"
	"math"
	"strings"
	"testing"

	"gioui.org/gpu/headless"
	"gioui.org/io/input"
	"gioui.org/io/key"
	"gioui.org/io/semantic"
	"gioui.org/io/transfer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/paint"
	"gioui.org/unit"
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

func TestInputTextSlotCentered(t *testing.T) {
	th, err := newTheme()
	if err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		name, text string
		scale      float32
		mono       bool
	}{
		{name: "placeholder", scale: 1},
		{name: "filled", text: "Example", scale: 1},
		{name: "large font", text: "Example", scale: 2},
		{name: "multiline key", text: "example line one\nexample line two", scale: 1, mono: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newField("Example", "Placeholder", "", key.HintText)
			f.mono, f.SingleLine = tt.mono, !tt.mono
			f.SetText(tt.text)
			r := new(input.Router)
			ops := new(op.Ops)
			f.input(layout.Context{
				Constraints: layout.Constraints{Max: image.Pt(320, 180)},
				Metric:      unit.Metric{PxPerDp: 1, PxPerSp: tt.scale},
				Ops:         ops,
				Source:      r.Source(),
			}, th)
			r.Frame(ops)
			var editor, action image.Rectangle
			for _, node := range r.AppendSemantics(nil) {
				switch {
				case node.Desc.Class == semantic.Editor:
					editor = node.Desc.Bounds
				case node.Desc.Class == semantic.Button && node.Desc.Label == "Paste into Example":
					action = node.Desc.Bounds
				}
			}
			if editor.Empty() || action.Empty() {
				t.Fatal("input or paste action is missing from the accessibility tree")
			}
			difference := editor.Min.Y + editor.Max.Y - action.Min.Y - action.Max.Y
			if difference < 4 || difference > 8 {
				t.Fatalf("the editor line box is %.1f px below the button center, want a 3 px optical correction", float64(difference)/2)
			}
			if action.Dx() < 48 || action.Dy() < 48 {
				t.Fatal("the paste target is smaller than 48 dp")
			}
		})
	}
}

func TestInputInkIsOpticallyCentered(t *testing.T) {
	th, err := newTheme()
	if err != nil {
		t.Fatal(err)
	}
	w, err := headless.NewWindow(320, 96)
	if err != nil {
		t.Skip("no headless graphics device")
	}
	defer w.Release()
	for _, tt := range []struct{ name, hint, value string }{
		{"numeric hint", "203.0.113.7", ""},
		{"domain hint", "vpn.example.com", ""},
		{"domain text", "vpn.example.com", "vpn.example.com"},
		{"password hint", "Server password", ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newField("Example", tt.hint, "", key.HintText)
			f.SetText(tt.value)
			var ops op.Ops
			paint.Fill(&ops, asphalt)
			dims := f.input(layout.Context{
				Constraints: layout.Constraints{Max: image.Pt(320, 96)},
				Metric:      unit.Metric{PxPerDp: 1, PxPerSp: 1}, Ops: &ops,
			}, th)
			if err := w.Frame(&ops); err != nil {
				t.Fatal(err)
			}
			img := image.NewRGBA(image.Rect(0, 0, 320, 96))
			if err := w.Screenshot(img); err != nil {
				t.Fatal(err)
			}
			top, bottom := dims.Size.Y, -1
			for y := 4; y < dims.Size.Y-4; y++ {
				for x := 13; x < 190; x++ {
					// No border or icon in this crop. Ignore antialiasing
					// close to the fill color, and measure visible ink only.
					if img.RGBAAt(x, y).R > surface.R+32 {
						top, bottom = min(top, y), max(bottom, y)
					}
				}
			}
			if bottom < top {
				t.Fatal("the editor rendered no visible text")
			}
			delta := float64(top+bottom+1-dims.Size.Y) / 2
			if math.Abs(delta) > 2 {
				t.Fatalf("visible text center is %.1f px from the input center", delta)
			}
		})
	}
}

func TestDashboardFitsLandscape(t *testing.T) {
	h, _ := newVPNHarness(t)
	h.show(screenWelcome)
	h.opts.ScanFile = cancelScan
	h.lang = "ru"
	for range 2 {
		h.ops.Reset()
		h.Layout(layout.Context{
			Ops: &h.ops, Source: h.router.Source(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
			Constraints: layout.Exact(image.Pt(640, 360)),
		}, layout.Inset{Top: 20, Bottom: 20, Left: 36, Right: 36})
		h.router.Frame(&h.ops)
	}
	nodes := h.router.AppendSemantics(nil)
	for _, name := range []string{"Открыть QR-код", "Новый VPN", "Настройки"} {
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
		{screenWelcome, []string{"New VPN", "Import QR code", "Servers", "Help", "Settings"}},
		{screenForm, []string{"Import QR code", "Paste into Domain (optional)", "Set up my server", "More options"}},
		{screenOptions, []string{"Paste into User name", "Paste into SSH key (optional)", "VPN settings"}},
		{screenImport, []string{"Paste a link", "Scan with camera", "Choose QR photo"}},
	} {
		h.opts.ScanFile, h.opts.ScanCamera = cancelScan, cancelScan
		h.show(tt.screen)
		for range 2 {
			h.ops.Reset()
			h.Layout(layout.Context{
				Ops: &h.ops, Source: h.router.Source(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
				Constraints: layout.Exact(image.Pt(360, 600)),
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
	h.newServer.Click()
	h.frame()
	if h.screen != screenForm {
		t.Fatal("the setup choice did not open the installer")
	}
	h.Back()
	h.frame()
	h.existingServer.Click()
	h.frame()
	if h.screen != screenImport {
		t.Fatal("an installer-only build should still offer an import path")
	}
}
