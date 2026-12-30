package gui

import (
	"context"
	"reflect"

	"github.com/honorens/tunvi/internal/vpn"
)

// Menu is the content of the tray menu, already in the language of the app.
type Menu struct {
	Status    string
	Connected bool
	Toggle    string // the action of the power item; "" without a native tunnel
	Servers   []MenuServer
	Open      string
	Quit      string
}

// MenuServer is a server in the tray menu.
type MenuServer struct {
	ID       int
	Name     string
	Selected bool
}

func (a *App) publishMenu() {
	if a.opts.Menu == nil {
		return
	}
	v, s := &a.vpn, a.vpnSnapshot()
	m := Menu{
		Status: a.tr(a.vpnStatus(s.State)), Connected: s.State == vpn.Connected,
		Open: a.tr("Open Tunvi"), Quit: a.tr("Quit Tunvi"),
	}
	switch {
	case a.opts.VPN == nil:
		m.Status = "Tunvi"
	case v.canConnect(s):
		if v.selected != nil {
			m.Toggle = a.tr("Connect")
		}
	case s.State == vpn.AwaitingPermission, s.State == vpn.Connecting:
		m.Toggle = a.tr("Cancel connection")
	case s.State != vpn.Disconnecting:
		m.Toggle = a.tr("Disconnect")
	}
	for _, group := range v.groups() {
		for _, row := range group.rows {
			m.Servers = append(m.Servers, MenuServer{ID: row.id, Name: a.serverLabel(row), Selected: row == v.selected})
		}
	}
	if !reflect.DeepEqual(m, a.menu) {
		a.menu = m
		a.opts.Menu(m)
	}
}

// Toggle connects the selected server or disconnects, as Menu.Toggle says.
func (a *App) Toggle() {
	a.post(context.Background(), independentJob, func() {
		switch v := &a.vpn; {
		case a.opts.VPN == nil:
		case v.canConnect(a.vpnSnapshot()):
			a.connectSelected()
		default:
			a.disconnect()
		}
	})
}

// UseServer connects to a server from the menu, or only selects it in a build
// without a native tunnel.
func (a *App) UseServer(id int) {
	a.post(context.Background(), independentJob, func() {
		for _, row := range a.vpn.servers {
			if row.id != id {
				continue
			}
			a.useServer(row)
			if a.opts.VPN != nil && a.vpn.canConnect(a.vpnSnapshot()) {
				a.connectSelected()
			}
			return
		}
	})
}
