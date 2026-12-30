package gui

import (
	"context"
	"time"

	"gioui.org/io/key"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/paint"
	"gioui.org/widget"

	"github.com/honorens/tunvi/internal/vpn"
	"github.com/honorens/tunvi/internal/vpn/profile"
)

type vpnView struct {
	servers            []*serverRow
	selected           *serverRow
	next               *serverRow // connects as soon as the current tunnel is down
	auto               bool       // connects once the servers and the status are known
	lastID             int
	command            vpn.Code
	problem            string // about the last import
	importFrom         screen
	exportQR           paint.ImageOp
	cancelScan         context.CancelFunc
	asked              bool // the vault was read at least once
	loading            bool
	loaded             bool
	saving             bool
	changed            bool // since the save in progress started
	unsaved            bool // the vault does not work
	removeArmed        time.Time
	fromResult         widget.Clickable
	showImport         widget.Clickable
	chooseLink         widget.Clickable
	file, digits, scan widget.Clickable

	connect, stop, cancelConnect widget.Clickable
	share, remove                widget.Clickable
}

// Some failure codes allow the tunnel to still be running. Offer teardown
// rather than replacing a possibly active connection.
func needsStop(s vpn.Snapshot) bool {
	if s.State != vpn.Failed {
		return false
	}
	switch s.Code {
	case vpn.CodeStatusUnavailable, vpn.CodeDisconnectFailed, vpn.CodeCleanupFailed, vpn.CodeTimeout:
		return true
	default:
		return false
	}
}

func canSelect(s vpn.Snapshot) bool { return s.State == vpn.Idle || s.State == vpn.Failed }

func (v *vpnView) canConnect(s vpn.Snapshot) bool {
	return canSelect(s) && (!needsStop(s) || s.Code == vpn.CodeTimeout && v.command == vpn.CodeNotActive)
}

func (a *App) vpnSnapshot() vpn.Snapshot {
	if a.opts.VPN == nil {
		return vpn.Snapshot{State: vpn.Idle}
	}
	return a.opts.VPN.Snapshot()
}

func hideKeyboard(gtx layout.Context) {
	gtx.Execute(key.SoftKeyboardCmd{Show: false})
	gtx.Execute(key.FocusCmd{})
}

// Removing a server needs a second tap. Selecting another server or leaving
// the page disarms it.
const removeWindow = 3 * time.Second

func (v *vpnView) removing(now time.Time) bool {
	return !v.removeArmed.IsZero() && now.Sub(v.removeArmed) < removeWindow
}

func (a *App) updateVPN(gtx layout.Context) {
	if !a.vpn.asked {
		a.loadServers()
	}
	a.settle()
	switch a.screen {
	case screenWelcome:
		a.updateWelcome(gtx)
	case screenServers:
		a.updateServers(gtx)
	case screenImport:
		a.updateImport(gtx)
	case screenDone:
		if a.opts.VPN == nil || a.result == nil || !a.vpn.fromResult.Clicked(gtx) {
			return
		}
		if !a.vpn.canConnect(a.vpnSnapshot()) || a.vpn.loading {
			return
		}
		if !a.vpn.add(parsedProfile(a.result.Link), true) {
			a.show(screenServers)
			return
		}
		a.saveServers()
		a.show(screenWelcome)
		a.connectSelected()
	}
}

func (a *App) updateWelcome(gtx layout.Context) {
	session, v, s := a.opts.VPN, &a.vpn, a.vpnSnapshot()
	switch {
	case session != nil && v.cancelConnect.Clicked(gtx), session != nil && v.stop.Clicked(gtx):
		a.disconnect()
	case !v.canConnect(s) || v.loading:
	case session != nil && v.connect.Clicked(gtx):
		a.connectSelected()
	case a.existingServer.Clicked(gtx):
		if session == nil && v.selected != nil {
			a.openExternal(screenWelcome)
		} else {
			a.openImport(screenWelcome)
		}
	}
}

func (a *App) updateServers(gtx layout.Context) {
	v := &a.vpn
	switch {
	case v.showImport.Clicked(gtx):
		a.openImport(screenServers)
		return
	case a.newServer.Clicked(gtx):
		a.show(screenForm)
		return
	case v.share.Clicked(gtx) && v.selected != nil:
		a.openExternal(screenServers)
		return
	}
	for _, row := range v.servers {
		if row.choose.Clicked(gtx) {
			a.useServer(row)
			a.show(screenWelcome)
			return
		}
	}
	if v.remove.Clicked(gtx) && v.selected != nil && v.canConnect(a.vpnSnapshot()) {
		if v.removing(gtx.Now) {
			v.removeArmed, v.problem = time.Time{}, ""
			v.removeSelected()
			a.saveServers()
			return
		}
		v.removeArmed = gtx.Now
	}
	if v.removing(gtx.Now) {
		gtx.Execute(op.InvalidateCmd{At: v.removeArmed.Add(removeWindow)})
	}
}

// settle connects without a tap: when the app has started, and to another
// server once the old tunnel is down.
func (a *App) settle() {
	v, s := &a.vpn, a.vpnSnapshot()
	if v.auto && v.loaded && a.opts.VPN != nil && s != (vpn.Snapshot{State: vpn.Failed, Code: vpn.CodeStatusUnavailable}) {
		v.auto = false
		if v.canConnect(s) {
			a.connectSelected()
			s = a.vpnSnapshot()
		}
	}
	if v.next == nil {
		return
	}
	switch {
	case needsStop(s):
		v.next = nil // the old tunnel may still be up
	case v.canConnect(s):
		if v.next == v.selected {
			a.connectSelected()
		}
		v.next = nil
	}
}

func (a *App) connectSelected() {
	v := &a.vpn
	v.auto = false
	if v.selected != nil {
		v.command = a.opts.VPN.Connect(vpn.Request{
			Profile: v.selected.profile, Policy: vpn.Strict, KillSwitch: a.prefs.KillSwitch,
		})
	}
}

// disconnect also withdraws a pending connection.
func (a *App) disconnect() {
	v, s := &a.vpn, a.vpnSnapshot()
	v.next, v.auto = nil, false
	switch s.State {
	case vpn.AwaitingPermission, vpn.Connecting:
		v.command = a.opts.VPN.Cancel()
	case vpn.Connected, vpn.Reconnecting:
		v.command = a.opts.VPN.Disconnect()
	default:
		if needsStop(s) {
			v.command = a.opts.VPN.Disconnect()
		}
	}
}

func (a *App) openExternal(from screen) {
	v := &a.vpn
	v.importFrom = from
	v.exportQR = paint.ImageOp{}
	if v.selected != nil {
		v.exportQR, _ = profileQR(v.selected.profile.Link()) // Copy link is still offered if too long for QR.
	}
	a.openByHand, a.copiedAt = "", time.Time{}
	a.show(screenExternal)
}

func parsedProfile(link string) profile.Profile {
	p, _ := profile.Parse(link) // Parse returns an invalid zero value on error.
	return p
}

const blockedStatus = "Reconnecting. The internet stays blocked until the VPN is back."

func (a *App) vpnStatus(state vpn.State) string {
	switch state {
	case vpn.Idle:
		return "Not connected"
	case vpn.AwaitingPermission:
		return "Waiting for system permission"
	case vpn.Connecting:
		return "Connecting"
	case vpn.Connected:
		return "Connected"
	case vpn.Reconnecting:
		if a.prefs.KillSwitch {
			return blockedStatus
		}
		return "Reconnecting"
	case vpn.Disconnecting:
		return "Disconnecting"
	default:
		return "VPN error"
	}
}
