//go:build !android && !ios

package main

import (
	"fyne.io/systray"

	"github.com/honorens/tunvi/internal/gui"
)

// tray is the icon in the menu bar of macOS, or in the notification area of
// Windows and Linux.
type tray struct {
	menu  chan gui.Menu
	ready chan struct{}
	stop  func()
}

func (t *tray) start(h *host, ui *gui.App) {
	t.ready = make(chan struct{})
	t.stop = runTray(func() {
		close(t.ready)
		go t.show(h, ui)
	})
}

// visible reports whether the user can get back to the app from the tray.
func (t *tray) visible() bool {
	select {
	case <-t.ready:
		return trayHosted()
	default:
		return false
	}
}

func (t *tray) close() {
	select {
	case <-t.ready:
		t.stop()
	default:
	}
}

// show rebuilds the menu for each change of its content.
func (t *tray) show(h *host, ui *gui.App) {
	var done chan struct{}
	for m := range t.menu {
		if done != nil {
			close(done)
		}
		done = make(chan struct{})
		setTrayIcon(m.Connected)
		systray.SetTooltip("Tunvi")
		if m.Status != "Tunvi" {
			systray.SetTooltip("Tunvi · " + m.Status)
		}
		systray.ResetMenu()
		systray.AddMenuItem(trayText(m.Status), "").Disable()
		if m.Toggle != "" {
			onClick(done, systray.AddMenuItem(trayText(m.Toggle), ""), ui.Toggle)
		}
		systray.AddSeparator()
		for _, server := range m.Servers {
			item := systray.AddMenuItemCheckbox(trayText(server.Name), "", server.Selected)
			onClick(done, item, func() { ui.UseServer(server.ID) })
		}
		if len(m.Servers) > 0 {
			systray.AddSeparator()
		}
		onClick(done, systray.AddMenuItem(trayText(m.Open), ""), h.open)
		onClick(done, systray.AddMenuItem(trayText(m.Quit), ""), h.quit)
	}
}

func onClick(done <-chan struct{}, item *systray.MenuItem, action func()) {
	go func() {
		for {
			select {
			case <-done:
				return
			case <-item.ClickedCh:
				action()
			}
		}
	}()
}
