package gui

import (
	"context"
	"image"
	"io"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"gioui.org/io/transfer"

	"github.com/honorens/tunvi/internal/deploy"
	"github.com/honorens/tunvi/internal/vpn"
	"github.com/honorens/tunvi/internal/vpn/profile"
)

const sampleVPLink = "vless://00000000-0000-4000-8000-000000000000@vpn.example.com:443" +
	"?encryption=mlkem768x25519plus.native.0rtt.AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA" +
	"&flow=xtls-rprx-vision&type=xhttp&path=%2F0123456789abcdef0123456789abcdef%2F" +
	"&mode=packet-up&security=tls&sni=vpn.example.com&fp=firefox&alpn=h2%2Chttp%2F1.1&host=vpn.example.com#tunvi-test"

var secondLink = strings.NewReplacer("vpn.example.com", "two.example.com", "#tunvi-test", "#Second").Replace(sampleVPLink)

func cancelScan(context.Context) (profile.Profile, error) { return profile.Profile{}, context.Canceled }

// idleCamera works, but there is nothing to see.
func idleCamera(ctx context.Context, _ bool, _ func(*image.Gray)) error {
	<-ctx.Done()
	return ctx.Err()
}

// waitForServer draws until the short pause after a scan is over.
func waitForServer(t *testing.T, h *harness) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); h.screen != screenWelcome; h.frame() {
		if time.Now().After(deadline) {
			t.Fatalf("no server was imported, still on screen %d", h.screen)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if h.vpn.selected == nil || h.vpn.selected.profile.Link() != sampleVPLink {
		t.Fatal("the imported server is not selected")
	}
}

func TestPastedLinkDoesNotConnect(t *testing.T) {
	h, commands := newVPNHarness(t)
	openVPNFromWelcome(t, h)
	h.vpn.chooseLink.Click()
	h.frame()
	h.router.Queue(transfer.DataEvent{Type: clipboardText, Open: func() io.ReadCloser {
		return io.NopCloser(strings.NewReader(sampleVPLink))
	}})
	h.frame()
	waitForServer(t, h)
	if h.opts.VPN.Snapshot().State != vpn.Idle {
		t.Fatal("importing changed the VPN session")
	}
	h.vpn.connect.Click()
	h.frame()
	checkConnect(t, commands)
}

func TestVPNQRChoicesImportWithoutConnecting(t *testing.T) {
	for _, sound := range []bool{false, true} {
		name := "file"
		if sound {
			name = "sound without a camera"
		}
		t.Run(name, func(t *testing.T) {
			h, requests := newVPNHarness(t)
			scan := func(context.Context) (profile.Profile, error) { return profile.Parse(sampleVPLink) }
			if sound {
				h.opts.ListenAudio = scan
				openVPNFromWelcome(t, h)
			} else {
				h.opts.ScanFile = scan
				openVPNFromWelcome(t, h)
				h.vpn.file.Click()
				h.frame()
			}
			waitForServer(t, h)
			if h.vpn.cancelScan != nil {
				t.Fatal("the scan is still running")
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
	h.show(screenServers)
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
	waitForServer(t, h)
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
	h.vpn.add(parsedProfile(sampleVPLink), true)
	first := h.vpn.selected
	h.vpn.add(parsedProfile(secondLink), true)
	if len(h.vpn.servers) != 2 {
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
	if h.screen != screenWelcome {
		t.Fatal("choosing a server did not close the list")
	}
	h.frame()
	h.vpn.connect.Click()
	h.frame()
	checkConnect(t, commands)
}

func TestCancelQRRejectsLateResult(t *testing.T) {
	h := newHarness(t, &fakeBackend{})
	canceled, finish := make(chan struct{}), make(chan struct{})
	h.opts.ScanFile = func(ctx context.Context) (profile.Profile, error) {
		<-ctx.Done()
		close(canceled)
		<-finish
		return profile.Parse(sampleVPLink)
	}
	h.openImport(screenWelcome)
	h.frame()
	h.vpn.file.Click()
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
	h.vpn.add(parsedProfile(sampleVPLink), true)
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
	host    atomic.Pointer[string] // label of the last server
	actions chan string
}

func (d *transitionDriver) Query(context.Context) (vpn.SystemSnapshot, error) {
	s := vpn.State(d.state.Load())
	return vpn.SystemSnapshot{State: s, ProbeVerified: s == vpn.Connected}, nil
}

func (d *transitionDriver) Connect(_ context.Context, r vpn.Request) error {
	label := r.Profile.Label()
	d.host.Store(&label)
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

// Switching from the tray has to work without a single frame: there may be no window.
func TestMenuMovesConnectionToAnotherServer(t *testing.T) {
	driver := &transitionDriver{actions: make(chan string, 4)}
	menus := make(chan Menu, 100)
	a, err := New(&fakeBackend{}, Options{
		VPN:  vpn.NewSession(driver, vpn.Options{PollInterval: 10 * time.Millisecond}),
		Menu: func(m Menu) { menus <- m },
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.opts.VPN.Close)
	a.vpn.add(parsedProfile(sampleVPLink), true)
	a.vpn.add(parsedProfile(secondLink), false)
	go a.Run(t.Context())
	timeout := time.After(10 * time.Second)
	menu := func(ok func(Menu) bool) Menu {
		t.Helper()
		for {
			select {
			case m := <-menus:
				if ok(m) {
					return m
				}
			case <-timeout:
				t.Fatal("the menu did not reach the expected state")
			}
		}
	}
	action := func(want string) {
		t.Helper()
		select {
		case got := <-driver.actions:
			if got != want {
				t.Fatalf("driver got %q, want %q", got, want)
			}
		case <-timeout:
			t.Fatalf("driver did not get %q", want)
		}
	}
	menu(func(m Menu) bool { return m.Toggle == "Connect" })
	a.Toggle()
	menu(func(m Menu) bool { return m.Toggle == "Cancel connection" })
	action("connect")
	driver.state.Store(uint32(vpn.Connected))
	m := menu(func(m Menu) bool { return m.Connected })
	if len(m.Servers) != 2 || !m.Servers[0].Selected || m.Toggle != "Disconnect" {
		t.Fatalf("unexpected menu: %+v", m)
	}
	a.UseServer(m.Servers[1].ID)
	menu(func(m Menu) bool { return m.Servers[1].Selected && m.Toggle == "Cancel connection" })
	action("disconnect")
	action("connect")
	if got := *driver.host.Load(); got != "Second" {
		t.Fatalf("connected to %q", got)
	}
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

// The result of an earlier command says nothing about the move to a server.
func TestServerChosenWhileDisconnectingIsNext(t *testing.T) {
	h := newHarness(t, &fakeBackend{})
	driver := &transitionDriver{actions: make(chan string, 4)}
	driver.state.Store(uint32(vpn.Disconnecting))
	h.opts.VPN = vpn.NewSession(driver, vpn.Options{PollInterval: 10 * time.Millisecond})
	t.Cleanup(h.opts.VPN.Close)
	h.until("the session did not see the system", func() bool { return h.vpnSnapshot().State == vpn.Disconnecting })
	h.vpn.add(parsedProfile(sampleVPLink), true)
	h.vpn.add(parsedProfile(secondLink), false)
	h.vpn.command = vpn.CodeNotActive
	h.useServer(h.vpn.servers[1])
	driver.state.Store(uint32(vpn.Idle))
	h.until("the chosen server was forgotten", func() bool { return len(driver.actions) > 0 })
	if got := <-driver.actions; got != "connect" || *driver.host.Load() != "Second" {
		t.Fatalf("driver got %q for %q", got, *driver.host.Load())
	}
}
