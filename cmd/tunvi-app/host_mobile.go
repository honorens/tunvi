//go:build ios || android

package main

import (
	"sync/atomic"

	"gioui.org/app"

	"github.com/honorens/tunvi/internal/gui"
)

// host is the life of the app around its windows. The system manages that on phones.
type host struct{ window atomic.Pointer[app.Window] }

func newHost(string) *host             { return new(host) }
func (h *host) configure(*gui.Options) {}
func (h *host) start(*gui.App)         {}
func (h *host) opened(w *app.Window)   { h.window.Store(w) }
func (h *host) closed() bool           { return false }
func (h *host) setMinimized(bool)      {}
func (h *host) close()                 {}
func (h *host) openForInvite()         {}
func (h *host) hide() bool             { return true }

func (h *host) invalidate() {
	if w := h.window.Load(); w != nil {
		w.Invalidate()
	}
}
