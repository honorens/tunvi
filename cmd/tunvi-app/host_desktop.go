//go:build !android && !ios

package main

import (
	"log"
	"os"
	"path/filepath"
	"sync"
	"time"

	"gioui.org/app"
	"gioui.org/io/system"

	"github.com/honorens/tunvi/internal/desktop"
	"github.com/honorens/tunvi/internal/gui"
)

// host is the life of the app around its windows: one instance per user that
// stays in the tray when its window is closed.
type host struct {
	instance *desktop.Instance
	tray     tray

	mu        sync.Mutex
	window    *app.Window // nil while the app is only in the tray
	hasOpened bool
	ready     bool // Gio has delivered the first window configuration
	minimized bool
	quitting  bool
	wake      chan struct{} // the window is wanted, or the app quits
}

// newHost returns nil if the app is already running; that one opens its window.
func newHost(data string) *host {
	h := &host{wake: make(chan struct{}, 1)}
	launch := desktop.LaunchURL(os.Args[1:])
	instance, err := desktop.Claim(filepath.Join(data, "app.sock"), launch, func(url string) {
		if url == "" {
			h.open()
		} else {
			receiveInviteURL(url)
		}
	})
	if err != nil {
		log.Printf("Tunvi launch coordination: %v", err)
	}
	if instance == nil {
		return nil
	}
	h.instance = instance
	if launch != "" {
		receiveInviteURL(launch)
	}
	return h
}

func (h *host) configure(opts *gui.Options) {
	opts.Started = opts.VPN != nil && startedWithSession()
	h.tray.menu = make(chan gui.Menu, 1)
	opts.Menu = func(m gui.Menu) {
		// Only the latest content matters. The app calls this with its lock
		// held, so there is a single sender.
		select {
		case <-h.tray.menu:
		default:
		}
		h.tray.menu <- m
	}
}

func (h *host) start(ui *gui.App) {
	h.tray.start(h, ui)
	watchReopen(h.open)
	go func() {
		if err := registerOpenURL(); err != nil {
			log.Printf("Tunvi protocol registration: %v", err)
		}
	}()
}

func (h *host) openForInvite() { h.open() }

// hide keeps an app that the system has started in the tray until its window
// is wanted. Without a tray the window opens at once. It reports false when
// the app has to quit.
func (h *host) hide() bool {
	h.mu.Lock()
	h.hasOpened = true // from now on open asks for a window
	h.mu.Unlock()
	// The tray of a desktop that is just starting may come late.
	for deadline := time.Now().Add(30 * time.Second); !h.tray.visible(); time.Sleep(200 * time.Millisecond) {
		if time.Now().After(deadline) {
			return true
		}
	}
	return h.waitForWindow()
}

func (h *host) waitForWindow() bool {
	showInDock(false)
	<-h.wake
	h.mu.Lock()
	defer h.mu.Unlock()
	return !h.quitting
}

func (h *host) opened(w *app.Window) {
	h.mu.Lock()
	h.window, h.hasOpened, h.ready, h.minimized = w, true, false, false
	h.mu.Unlock()
	showInDock(true)
}

// closed waits in the tray until the window is wanted again. It reports false
// when the app has to quit, also because there is no tray to return from.
func (h *host) closed() bool {
	h.mu.Lock()
	h.window = nil
	quit := h.quitting
	h.mu.Unlock()
	if quit || !h.tray.visible() {
		return false
	}
	return h.waitForWindow()
}

func (h *host) setMinimized(minimized bool) {
	h.mu.Lock()
	h.ready, h.minimized = true, minimized
	h.mu.Unlock()
}

func (h *host) invalidate() {
	h.mu.Lock()
	w := h.window
	h.mu.Unlock()
	if w != nil {
		w.Invalidate()
	}
}

// open shows the window, whatever state it is in.
func (h *host) open() {
	h.mu.Lock()
	w, minimized, ready, hasOpened, quitting := h.window, h.minimized, h.ready, h.hasOpened, h.quitting
	h.mu.Unlock()
	if !hasOpened || quitting {
		return // the first window opens automatically; don't queue an extra one
	}
	if w == nil {
		h.signal()
		return
	}
	if !ready {
		return // Gio is already bringing this window up
	}
	if minimized {
		w.Option(app.Windowed.Option())
	}
	w.Perform(system.ActionRaise)
}

func (h *host) quit() {
	h.mu.Lock()
	h.quitting = true
	w := h.window
	h.mu.Unlock()
	if w == nil {
		h.signal()
		return
	}
	w.Perform(system.ActionClose)
}

func (h *host) signal() {
	select {
	case h.wake <- struct{}{}:
	default:
	}
}

func (h *host) close() {
	h.tray.close()
	h.instance.Close()
}
