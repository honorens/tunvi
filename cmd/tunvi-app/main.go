// Command tunvi-app is the graphical app for desktops and phones.
package main

import (
	"context"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"gioui.org/app"
	"gioui.org/io/event"
	"gioui.org/io/key"
	"gioui.org/layout"
	"gioui.org/op"

	"github.com/honorens/tunvi/internal/clients"
	"github.com/honorens/tunvi/internal/deploy"
	"github.com/honorens/tunvi/internal/gui"
	"github.com/honorens/tunvi/internal/invite"
	"github.com/honorens/tunvi/internal/vpn/profile"
)

const phone = runtime.GOOS == "android" || runtime.GOOS == "ios"

// Native activations can arrive before Gio or the credential store is ready.
// Limit the queue and never block a native UI callback.
var incomingInvites = make(chan profile.Profile, 8)

func receiveInviteURL(raw string) {
	if !strings.HasPrefix(raw, "tunvi://") {
		return
	}
	p, err := invite.Parse(raw)
	if err != nil {
		return
	}
	select {
	case incomingInvites <- p:
	default:
	}
}

func main() {
	if runSetup() {
		return
	}
	go func() {
		if err := run(); err != nil {
			log.Fatal(err)
		}
		os.Exit(0)
	}()
	if runtime.GOOS == "darwin" {
		app.Events(func(e event.Event) bool {
			if activation, ok := e.(app.URLEvent); ok && activation.URL != nil {
				receiveInviteURL(activation.URL.String())
			}
			return true
		})
		return
	}
	app.Main()
}

func run() error {
	data, err := app.DataDir()
	if err != nil {
		return err
	}
	data = filepath.Join(data, "tunvi")
	host := newHost(data)
	if host == nil {
		return nil // the instance that already runs shows its window
	}
	defer host.close()

	installer := &deploy.Installer{KnownHosts: deploy.KnownHosts{File: filepath.Join(data, "known_hosts")}}
	if home, err := os.UserHomeDir(); err == nil && !phone {
		installer.SSHDir = filepath.Join(home, ".ssh")
		installer.KnownHosts.Also = []string{filepath.Join(home, ".ssh", "known_hosts")}
	}
	var links browser
	opts := gui.Options{
		Phone:           phone,
		Clients:         clients.For(runtime.GOOS, runtime.GOARCH),
		OpenURL:         links.open,
		Invalidate:      host.invalidate,
		PreferencesPath: filepath.Join(data, "preferences.json"),
	}
	configureDevice(&opts, data)
	if opts.VPN != nil {
		defer opts.VPN.Close()
	}
	host.configure(&opts)
	ui, err := gui.New(installer, opts)
	if err != nil {
		return err
	}
	defer ui.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go ui.Run(ctx)
	host.start(ui)
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case p := <-incomingInvites:
				ui.ImportProfile(p)
				host.openForInvite()
			}
		}
	}()

	if opts.Started && !host.hide() {
		return nil
	}
	// Each round is one window. In between the app lives in the tray.
	for {
		w := new(app.Window)
		host.opened(w)
		err := show(w, ui, host, &links)
		ui.PauseCamera()
		if err != nil || !host.closed() {
			return err
		}
	}
}

// show runs a window until it is closed.
func show(w *app.Window, ui *gui.App, host *host, links *browser) error {
	background := ui.Background()
	w.Option(
		app.Title("Tunvi"),
		app.Size(940, 620),
		app.MinSize(340, 480),
		app.StatusColor(background),
		app.NavigationColor(background),
	)
	var ops op.Ops
	for {
		switch e := w.Event().(type) {
		case app.DestroyEvent:
			return e.Err
		case app.ViewEvent:
			links.attach(w, e)
			// Mobile hosts suspend capture in their native lifecycle hooks.
			// A system permission dialog may itself temporarily hide the view.
			if !phone && !e.Valid() {
				ui.PauseCamera()
			}
		case app.ConfigEvent:
			minimized := e.Config.Mode == app.Minimized
			host.setMinimized(minimized)
			if !phone && minimized {
				ui.PauseCamera()
			}
		case app.FrameEvent:
			// Draw the tunnel edge-to-edge; only inset interactive content.
			// NewContext would otherwise apply the same insets a second time.
			insets := e.Insets
			e.Insets = app.Insets{}
			gtx := app.NewContext(&ops, e)
			event.Op(gtx.Ops, w)
			for ui.CanGoBack() {
				ev, ok := gtx.Event(key.Filter{Name: key.NameBack}, key.Filter{Name: key.NameEscape})
				if !ok {
					break
				}
				if k, ok := ev.(key.Event); ok && k.State == key.Press {
					ui.Back()
				}
			}
			ui.Layout(gtx, layout.Inset{
				Top: insets.Top, Bottom: insets.Bottom,
				Left: insets.Left, Right: insets.Right,
			})
			e.Frame(gtx.Ops)
			if next := ui.Background(); next != background {
				background = next
				w.Option(app.StatusColor(next), app.NavigationColor(next))
			}
		}
	}
}
