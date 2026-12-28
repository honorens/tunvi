package gui

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/honorens/tunvi/internal/deploy"
	"github.com/honorens/tunvi/internal/vpn"
	"github.com/honorens/tunvi/internal/vpn/profile"
)

const sampleVPLink = "vless://00000000-0000-4000-8000-000000000000@vpn.example.com:443" +
	"?encryption=mlkem768x25519plus.native.0rtt.AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA" +
	"&flow=xtls-rprx-vision&type=xhttp&path=%2F0123456789abcdef0123456789abcdef%2F" +
	"&mode=packet-up&security=tls&sni=vpn.example.com&fp=firefox&alpn=h2%2Chttp%2F1.1&host=vpn.example.com#tunvi-test"

func cancelScan(context.Context) (profile.Profile, error) { return profile.Profile{}, context.Canceled }

func TestVPNImportsDoNotConnect(t *testing.T) {
	h, commands := newVPNHarness(t)
	openVPNFromWelcome(t, h)
	h.vpn.chooseLink.Click()
	h.frame()
	if !h.vpn.linkEntry {
		t.Fatal("the link form did not open")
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

func TestVPNQRChoicesImportWithoutConnecting(t *testing.T) {
	for _, camera := range []bool{false, true} {
		name := "image"
		if camera {
			name = "camera"
		}
		t.Run(name, func(t *testing.T) {
			h, requests := newVPNHarness(t)
			scan := func(context.Context) (profile.Profile, error) { return profile.Parse(sampleVPLink) }
			if camera {
				h.opts.ScanCamera = scan
			} else {
				h.opts.ScanFile = scan
			}
			openVPNFromWelcome(t, h)
			if camera {
				h.vpn.camera.Click()
			} else {
				h.vpn.file.Click()
			}
			h.frame()
			select {
			case <-h.wake:
				h.frame()
			case <-time.After(time.Second):
				t.Fatal("the selected QR source was not called")
			}
			if h.screen != screenWelcome || h.vpn.cancelScan != nil || h.vpn.link.Text() != "" ||
				h.vpn.selected == nil || h.vpn.selected.profile.Link() != sampleVPLink {
				t.Fatal("QR scanning should select an imported server without leaving credentials in the editor")
			}
			select {
			case <-requests:
				t.Fatal("QR input started a connection")
			default:
			}
		})
	}
}

func openVPNFromWelcome(t *testing.T, h *harness) {
	t.Helper()
	h.show(screenWelcome)
	h.frame()
	h.existingServer.Click()
	h.frame()
	if h.screen != screenImport {
		t.Fatal("the independent entry point did not open")
	}
}

func TestVPNConnectUsesInstallResult(t *testing.T) {
	h, commands := newVPNHarness(t)
	if err := h.finish(&deploy.Result{Link: sampleVPLink, Domain: "vpn.example.com"}); err != nil {
		t.Fatal("synthetic result was rejected")
	}
	h.frame()
	h.vpn.fromResult.Click()
	h.frame()
	if h.screen != screenWelcome {
		t.Fatal("the installation action did not open VPN status")
	}
	checkConnect(t, commands)
}

func TestDesktopQRExportWithoutNativeVPN(t *testing.T) {
	h := newHarness(t, &fakeBackend{})
	h.opts.ScanFile = func(context.Context) (profile.Profile, error) { return profile.Parse(sampleVPLink) }
	h.show(screenWelcome)
	h.frame()
	h.newServer.Click()
	h.frame()
	h.server.SetText("preserve.example.com")
	h.formImport.Click()
	h.frame()
	if h.screen != screenImport {
		t.Fatal("New VPN lacks a QR import path")
	}
	h.vpn.file.Click()
	h.frame()
	h.waitFor(screenWelcome)
	if h.server.Text() != "preserve.example.com" || h.vpn.selected == nil {
		t.Fatal("the scanner did not preserve the installer form and import the profile")
	}
	h.existingServer.Click()
	h.frame()
	if h.screen != screenExternal || h.vpn.exportQR.Size().X == 0 {
		t.Fatal("desktop build did not offer external QR export")
	}
	h.copyLink.Click()
	h.frame()
	mime, data, ok := h.router.WriteClipboard()
	if !ok || mime != clipboardText || string(data) != sampleVPLink {
		t.Fatal("copy did not export the selected link")
	}
}

func TestServerSelectionUsesChosenProfile(t *testing.T) {
	h, commands := newVPNHarness(t)
	h.vpn.add(parsedProfile(sampleVPLink))
	first := h.vpn.selected
	h.vpn.add(parsedProfile(strings.Replace(sampleVPLink, "#tunvi-test", "#Second", 1)))
	if len(h.vpn.profiles) != 2 {
		t.Fatal("could not import two profiles")
	}
	h.show(screenWelcome)
	h.frame()
	h.servers.Click()
	h.frame()
	if h.screen != screenServers {
		t.Fatal("server manager did not open")
	}
	first.choose.Click()
	h.frame()
	h.Back()
	h.frame()
	h.vpn.connect.Click()
	h.frame()
	checkConnect(t, commands)
}

func TestCancelQRRejectsLateResult(t *testing.T) {
	h := newHarness(t, &fakeBackend{})
	canceled, finish := make(chan struct{}), make(chan struct{})
	h.opts.ScanCamera = func(ctx context.Context) (profile.Profile, error) {
		<-ctx.Done()
		close(canceled)
		<-finish
		return profile.Parse(sampleVPLink)
	}
	h.openImport(screenWelcome)
	h.frame()
	h.vpn.camera.Click()
	h.frame()
	if h.vpn.cancelScan == nil {
		t.Fatal("missing pending scan")
	}
	h.Back()
	select {
	case <-canceled:
	case <-time.After(time.Second):
		t.Fatal("scan context was not canceled")
	}
	close(finish)
	h.Back()
	h.frame()
	if h.screen != screenWelcome || h.vpn.selected != nil {
		t.Fatal("a canceled QR scan changed the selection or navigation")
	}
}

func TestPrimaryActionCancelsAndDisconnects(t *testing.T) {
	h := newHarness(t, &fakeBackend{})
	driver := &transitionDriver{actions: make(chan string, 4)}
	h.opts.VPN = vpn.NewSession(driver, vpn.Options{PollInterval: 10 * time.Millisecond})
	t.Cleanup(h.opts.VPN.Close)
	waitFor := func(want vpn.State) {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		for s := range h.opts.VPN.Observe(ctx) {
			if s.State == want {
				h.frame()
				return
			}
		}
		t.Fatalf("session state: %v, want %v", h.opts.VPN.Snapshot(), want)
	}
	action := func(want string) {
		t.Helper()
		select {
		case got := <-driver.actions:
			if got != want {
				t.Fatalf("driver got %q, want %q", got, want)
			}
		case <-time.After(time.Second):
			t.Fatalf("driver did not get %q", want)
		}
	}
	h.show(screenWelcome)
	h.vpn.add(parsedProfile(sampleVPLink))
	waitFor(vpn.Idle)
	h.vpn.connect.Click()
	h.frame()
	action("connect")
	waitFor(vpn.AwaitingPermission)
	h.vpn.cancelConnect.Click()
	h.frame()
	action("cancel")
	waitFor(vpn.Idle)
	h.vpn.connect.Click()
	h.frame()
	action("connect")
	driver.state.Store(uint32(vpn.Connected))
	waitFor(vpn.Connected)
	h.vpn.stop.Click()
	h.frame()
	action("disconnect")
	waitFor(vpn.Idle)
}

type transitionDriver struct {
	state   atomic.Uint32
	actions chan string
}

func (d *transitionDriver) Query(context.Context) (vpn.SystemSnapshot, error) {
	s := vpn.State(d.state.Load())
	return vpn.SystemSnapshot{State: s, ProbeVerified: s == vpn.Connected}, nil
}

func (d *transitionDriver) Connect(context.Context, vpn.Request) error {
	d.state.Store(uint32(vpn.AwaitingPermission))
	d.actions <- "connect"
	return nil
}

func (d *transitionDriver) Cancel(context.Context) error {
	d.state.Store(uint32(vpn.Idle))
	d.actions <- "cancel"
	return nil
}

func (d *transitionDriver) Disconnect(context.Context) error {
	d.state.Store(uint32(vpn.Idle))
	d.actions <- "disconnect"
	return nil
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
