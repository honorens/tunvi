package gui

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/honorens/tunvi/internal/deploy"
	"github.com/honorens/tunvi/internal/vpn"
)

const sampleVPLink = "vless://00000000-0000-4000-8000-000000000000@vpn.example.com:443" +
	"?encryption=mlkem768x25519plus.native.0rtt.AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA" +
	"&flow=xtls-rprx-vision&type=xhttp&path=%2F0123456789abcdef0123456789abcdef%2F" +
	"&mode=packet-up&security=tls&sni=vpn.example.com&fp=firefox&alpn=h2%2Chttp%2F1.1&host=vpn.example.com#tunvi-test"

func TestVPNImportsDoNotConnect(t *testing.T) {
	h, commands := newVPNHarness(t)
	h.vpn.open.Click()
	h.frame()
	if h.screen != screenVPN {
		t.Fatal("the independent entry point did not open")
	}
	h.vpn.link.SetText(sampleVPLink)
	h.vpn.importLink.Click()
	h.frame()
	if h.vpn.selected == nil || len(h.vpn.profiles) != 1 || h.vpn.link.Text() != "" {
		t.Fatal("link was not imported and cleared from the editor")
	}
	if h.opts.VPN.Snapshot().State != vpn.Idle {
		t.Fatal("importing changed the VPN session")
	}
	h.vpn.connect.Click()
	h.frame()
	checkConnect(t, commands)
}

func TestVPNConnectUsesInstallResult(t *testing.T) {
	h, commands := newVPNHarness(t)
	if err := h.finish(&deploy.Result{Link: sampleVPLink, Domain: "vpn.example.com"}); err != nil {
		t.Fatal("synthetic result was rejected")
	}
	h.frame()
	h.vpn.fromResult.Click()
	h.frame()
	if h.screen != screenVPN {
		t.Fatal("the installation action did not open VPN status")
	}
	checkConnect(t, commands)
}

func newVPNHarness(t *testing.T) (*harness, <-chan vpn.Request) {
	t.Helper()
	h := newHarness(t, &fakeBackend{})
	driver := guiVPNDriver{started: make(chan vpn.Request, 1)}
	h.opts.VPN = vpn.NewSession(driver, vpn.Options{})
	t.Cleanup(h.opts.VPN.Close)
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	for snapshot := range h.opts.VPN.Observe(ctx) {
		if snapshot.State == vpn.Idle {
			return h, driver.started
		}
	}
	t.Fatal("controller did not reconcile with the fake OS")
	return nil, nil
}

func checkConnect(t *testing.T, requests <-chan vpn.Request) {
	t.Helper()
	select {
	case req := <-requests:
		if !strings.EqualFold(req.Profile.Host(), "vpn.example.com") ||
			req.Profile.Link() != sampleVPLink || req.Policy != vpn.Strict {
			t.Fatal("connect did not use the imported profile and strict routing")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no start request reached the fake driver")
	}
}

type guiVPNDriver struct{ started chan vpn.Request }

func (guiVPNDriver) Query(context.Context) (vpn.SystemSnapshot, error) {
	return vpn.SystemSnapshot{State: vpn.Idle}, nil
}

func (d guiVPNDriver) Connect(ctx context.Context, req vpn.Request) error {
	select {
	case d.started <- req:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (guiVPNDriver) Disconnect(context.Context) error { return nil }
func (guiVPNDriver) Cancel(context.Context) error     { return nil }
