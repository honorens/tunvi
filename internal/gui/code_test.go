package gui

import (
	"context"
	"testing"

	"github.com/honorens/tunvi/internal/invite"
	"github.com/honorens/tunvi/internal/nearby"
	"github.com/honorens/tunvi/internal/vpn"
	"github.com/honorens/tunvi/internal/vpn/profile"
)

func TestShortCodeStartsSearch(t *testing.T) {
	h, commands := newVPNHarness(t)
	t.Cleanup(h.Close)
	codes := make(chan string, 4)
	h.opts.ReceiveNearby = func(_ context.Context, code string) (profile.Profile, error) {
		codes <- code
		if code != "482915" {
			return profile.Profile{}, nearby.ErrCode
		}
		return profile.Parse(sampleVPLink)
	}
	digitKeyboard := false
	h.opts.DigitKeyboard = func(on bool) { digitKeyboard = on }
	openVPNFromWelcome(t, h)
	h.vpn.digits.Click()
	h.frame()
	h.frame()
	if !digitKeyboard {
		t.Fatal("the usual keyboard was opened for digits")
	}
	h.code.field.SetText("48291٤") // an Arabic digit
	h.frame()
	if got := h.code.field.Text(); got != "482 914" {
		t.Fatalf("the field shows %q", got)
	}
	h.until("a wrong code was not reported", func() bool { return h.code.failed })
	if h.code.field.problem == "" {
		t.Fatal("a wrong code has no explanation")
	}
	h.code.field.SetText("482 915")
	h.frame()
	waitForServer(t, h)
	if digitKeyboard {
		t.Fatal("other fields got the digit keyboard")
	}
	if <-codes != "482914" || <-codes != "482915" {
		t.Fatal("unexpected codes")
	}
	select {
	case <-commands:
		t.Fatal("receiving a profile started a connection")
	default:
	}
}

func TestLongCodeIsCheckedStepByStep(t *testing.T) {
	h, _ := newVPNHarness(t)
	t.Cleanup(h.Close)
	h.opts.ReceiveNearby = func(context.Context, string) (profile.Profile, error) {
		t.Error("typing a long code started a search")
		return profile.Profile{}, nearby.ErrNotFound
	}
	h.vpn.add(parsedProfile(sampleVPLink), true)
	h.openExternal(screenServers)
	h.frame()
	h.export.tabs[shareDigits].Click() // no SendNearby: only the long code
	h.frame()
	var steps []string
	for {
		steps = append(steps, h.export.steps[h.export.step])
		if len(steps) == len(h.export.steps) {
			break
		}
		h.export.next.Click()
		h.frame()
	}
	h.vpn.servers, h.vpn.selected = nil, nil
	openVPNFromWelcome(t, h)
	h.vpn.digits.Click()
	h.frame()
	h.code.field.SetText(steps[1])
	h.frame()
	if h.code.field.problem == "" || h.code.field.Text() == "" {
		t.Fatal("a step in the wrong place was accepted or erased")
	}
	for i, step := range steps {
		if i > 0 && h.code.field.placeholder != "000 000 000 000" {
			t.Fatalf("step %d has the placeholder %q", i+1, h.code.field.placeholder)
		}
		h.code.field.SetText(step[:6])
		h.frame()
		h.code.field.SetText(step)
		h.frame()
	}
	waitForServer(t, h)
}

func TestShortCodeNeedsVPNOff(t *testing.T) {
	h, _ := newVPNHarness(t)
	t.Cleanup(h.Close)
	started, canceled := make(chan struct{}), make(chan struct{})
	deliver := make(chan struct{})
	h.opts.SendNearby = func(ctx context.Context, p profile.Profile, show func(string)) error {
		if p.Link() != sampleVPLink {
			t.Error("another profile is sent")
		}
		show("482915")
		started <- struct{}{}
		select {
		case <-deliver:
			return nil
		case <-ctx.Done():
			close(canceled)
			return ctx.Err()
		}
	}
	h.vpn.add(parsedProfile(sampleVPLink), true)
	h.openExternal(screenServers)
	h.vpn.command = vpn.CodeOK
	h.frame()
	h.export.tabs[shareDigits].Click()
	h.frame()
	<-started
	h.until("the code is not shown", func() bool { return h.export.code == "482915" })
	h.export.tabs[shareQR].Click()
	h.frame()
	<-canceled // a hidden code no longer works
	h.export.tabs[shareDigits].Click()
	h.frame()
	<-started
	close(deliver)
	h.until("the sender does not see the end", func() bool { return h.export.sent })
	h.export.other.Click()
	h.frame()
	if steps, err := invite.Digits(h.shareProfile()); err != nil || len(h.export.steps) != len(steps) {
		t.Fatal("the long code is not available")
	}
}
