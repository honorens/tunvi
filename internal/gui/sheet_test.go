package gui

import (
	"context"
	"errors"
	"image"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/io/pointer"

	"github.com/honorens/tunvi/internal/deploy"
)

// Every panel of a phone closes with the same swipe, wherever it was opened.
func TestSwipeClosesEveryPanel(t *testing.T) {
	for _, page := range []screen{
		screenServers, screenPreferences, screenForm, screenOptions, screenServerSettings,
		screenConfirm, screenProblem, screenExternal, screenDone,
	} {
		h := newHarness(t, &fakeBackend{})
		h.opts.Phone = true
		h.vpn.add(parsedProfile(sampleVPLink), true)
		h.show(screenWelcome)
		h.inspection = &deploy.Inspection{Fingerprint: "SHA256:example"}
		h.problem = &deploy.Problem{Title: "Example"}
		h.result = &deploy.Result{Link: sampleVPLink}
		if page == screenExternal {
			h.openExternal(screenWelcome)
		}
		h.show(page)
		h.sheet.since = time.Time{} // already open
		h.frame()
		h.frame()
		from, step := f32.Pt(300, 400), f32.Pt(-60, 8) // a little slanted, like a thumb
		if page == screenPreferences {
			from, step = f32.Pt(100, 400), f32.Pt(60, 8)
		}
		at := from
		event := func(kind pointer.Kind, ms int) {
			h.router.Queue(pointer.Event{
				Kind: kind, Source: pointer.Touch, PointerID: 1, Position: at, Time: time.Duration(ms) * time.Millisecond,
			})
			h.frame()
		}
		event(pointer.Press, 0)
		for i := range 4 {
			at = at.Add(step)
			event(pointer.Move, 20*(i+1))
		}
		event(pointer.Release, 100)
		if h.screen != screenWelcome {
			t.Errorf("a swipe left panel %d on screen %d", page, h.screen)
		}
	}
}

// On iOS the text is missing when nothing was copied or the paste was refused.
func TestPasteWithoutText(t *testing.T) {
	for name, err := range map[string]error{"empty": nil, "refused": errors.New("refused")} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t, &fakeBackend{})
			h.opts.ReadClipboard = func(context.Context) (string, error) { return "", err }
			h.server.paste.Click()
			h.frame()
			h.until("the field does not explain the problem", func() bool { return h.server.problem != "" })
			h.openImport(screenWelcome)
			h.frame()
			h.vpn.chooseLink.Click()
			h.frame()
			h.until("the scanner does not reject the paste", func() bool { return h.scanner.state == rejected })
			if h.router.ClipboardRequested() {
				t.Fatal("the crashing clipboard was used")
			}
		})
	}
}

func TestTapLeavesNoHighlight(t *testing.T) {
	h := newHarness(t, &fakeBackend{})
	h.show(screenServers)
	h.sheet.since = time.Time{}
	h.frame()
	h.frame()
	button := &h.vpn.showImport
	var at f32.Point
	for _, n := range h.router.AppendSemantics(nil) {
		if n.Desc.Label == "Add a connection" {
			at = f32.Pt(float32(n.Desc.Bounds.Min.X+9), float32(n.Desc.Bounds.Min.Y+9))
		}
	}
	active := func() bool {
		gtx := tunnelContext(&h.ops, image.Pt(400, 800), time.Now())
		gtx.Source = h.router.Source()
		return h.active(gtx, button)
	}
	h.router.Queue(pointer.Event{Kind: pointer.Press, Source: pointer.Touch, Position: at})
	h.frame()
	h.frame()
	if !active() {
		t.Fatal("the button does not react to the tap")
	}
	h.router.Queue(pointer.Event{Kind: pointer.Release, Source: pointer.Touch, Position: at})
	h.frame()
	h.frame()
	if h.screen != screenImport {
		t.Fatal("the tap did not press the button")
	}
	if !button.Hovered() {
		t.Log("Gio no longer keeps hovering after a tap")
	}
	if active() {
		t.Fatal("a tapped button stays highlighted")
	}
}
