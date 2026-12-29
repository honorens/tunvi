package gui

import (
	"context"
	"encoding/json"
	"image"
	"image/color"
	"slices"
	"time"

	"gioui.org/font"
	"gioui.org/io/pointer"
	"gioui.org/io/semantic"
	"gioui.org/layout"
	"gioui.org/text"
	"gioui.org/widget"

	"github.com/honorens/tunvi/internal/vpn"
	"github.com/honorens/tunvi/internal/vpn/profile"
)

// ServerVault keeps the server list in the credential store of the system.
// The text contains secrets: an implementation must encrypt it at rest and
// must not log it. Load returns "" when nothing is saved, and saving "" erases it.
type ServerVault interface {
	Load(context.Context) (string, error)
	Save(context.Context, string) error
}

const (
	maxServers   = 32
	vaultTimeout = 30 * time.Second
)

type serverRow struct {
	id      int // stable while the app runs, for the tray menu
	profile profile.Profile
	choose  widget.Clickable
}

// savedServers is the format of the vault.
type savedServers struct {
	Selected int      `json:"selected"`
	Links    []string `json:"links"`
}

func (v *vpnView) encode() (string, error) {
	if len(v.servers) == 0 {
		return "", nil
	}
	saved := savedServers{Selected: slices.Index(v.servers, v.selected)}
	for _, row := range v.servers {
		saved.Links = append(saved.Links, row.profile.Link())
	}
	data, err := json.Marshal(saved)
	return string(data), err
}

// restore adds the saved servers in front of those imported while loading.
func (v *vpnView) restore(data string) {
	var saved savedServers
	if json.Unmarshal([]byte(data), &saved) != nil {
		return // nothing usable: the next change replaces it
	}
	added, selected := v.servers, v.selected
	v.servers, v.selected = nil, nil
	for i, link := range saved.Links {
		if v.add(parsedProfile(link), false) && i == saved.Selected {
			v.selected = v.servers[len(v.servers)-1]
		}
	}
	for _, row := range added {
		v.add(row.profile, row == selected)
	}
	if v.selected == nil && len(v.servers) > 0 {
		v.selected = v.servers[0]
	}
	v.problem = ""
}

func (v *vpnView) add(p profile.Profile, choose bool) bool {
	if !p.IsValid() {
		v.problem = "This isn't a supported Tunvi link."
		return false
	}
	i := slices.IndexFunc(v.servers, func(row *serverRow) bool { return row.profile.Link() == p.Link() })
	if i < 0 {
		if len(v.servers) >= maxServers {
			v.problem = "Remove a server before adding more."
			return false
		}
		v.lastID++
		i = len(v.servers)
		v.servers = append(v.servers, &serverRow{id: v.lastID, profile: p})
	}
	if choose || v.selected == nil {
		v.selected = v.servers[i]
	}
	v.problem = ""
	return true
}

func (v *vpnView) removeSelected() {
	i := slices.Index(v.servers, v.selected)
	if i < 0 {
		return
	}
	v.servers = slices.Delete(v.servers, i, i+1)
	v.selected, v.command = nil, vpn.CodeOK
	if len(v.servers) > 0 {
		v.selected = v.servers[min(i, len(v.servers)-1)]
	}
}

func (a *App) loadServers() {
	v := &a.vpn
	if a.opts.Vault == nil || v.loaded || v.loading {
		return
	}
	v.loading, v.asked = true, true
	ctx, cancel := context.WithTimeout(context.Background(), vaultTimeout)
	go func() {
		defer cancel()
		data, err := a.opts.Vault.Load(ctx)
		a.post(context.Background(), independentJob, func() {
			v.loading = false
			if err != nil {
				v.unsaved = true
				return
			}
			fresh := len(v.servers) > 0
			v.loaded, v.unsaved = true, false
			v.restore(data)
			if fresh {
				a.saveServers()
			}
		})
	}()
}

// saveServers writes the list after a change. Writes are serialized, and a
// list that could not be read is never overwritten.
func (a *App) saveServers() {
	v := &a.vpn
	if a.opts.Vault == nil || !v.loaded {
		return
	}
	if v.saving {
		v.changed = true
		return
	}
	data, err := v.encode()
	if err != nil {
		v.unsaved = true
		return
	}
	v.saving, v.changed = true, false
	ctx, cancel := context.WithTimeout(context.Background(), vaultTimeout)
	go func() {
		defer cancel()
		err := a.opts.Vault.Save(ctx, data)
		a.post(context.Background(), independentJob, func() {
			v.saving, v.unsaved = false, err != nil
			if v.changed {
				a.saveServers()
			}
		})
	}()
}

// useServer selects a server. An active connection moves over to it.
func (a *App) useServer(row *serverRow) {
	v, s := &a.vpn, a.vpnSnapshot()
	previous := v.selected
	v.selected, v.problem = row, ""
	a.saveServers()
	if v.canConnect(s) {
		v.command = vpn.CodeOK
		return
	}
	if row == previous || a.opts.VPN == nil || needsStop(s) {
		return
	}
	v.next = row
	switch s.State {
	case vpn.Connected, vpn.Reconnecting:
		v.command = a.opts.VPN.Disconnect()
	case vpn.AwaitingPermission, vpn.Connecting:
		v.command = a.opts.VPN.Cancel()
	}
	if v.command != vpn.CodeOK {
		v.next = nil
	}
}

func (a *App) serversScreen(gtx layout.Context) []layout.Widget {
	v := &a.vpn
	var rows []layout.Widget
	if v.problem != "" {
		rows = append(rows, a.warning(v.problem))
	}
	if v.unsaved {
		rows = append(rows, a.warning("Protected storage is unavailable. Your servers will not be saved."))
	}
	if len(v.servers) == 0 {
		return append(rows, a.noServers)
	}
	connected := a.vpnSnapshot().State == vpn.Connected
	for _, row := range v.servers {
		rows = append(rows, func(gtx layout.Context) layout.Dimensions {
			return a.serverCard(gtx, row, connected && row == v.selected)
		})
	}
	return rows
}

func (a *App) noServers(gtx layout.Context) layout.Dimensions {
	name := "No servers yet"
	if a.vpn.loading {
		name = "Loading servers…"
	}
	gtx.Constraints.Min.X = gtx.Constraints.Max.X
	return layout.Inset{Top: 28, Bottom: 28}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		return layout.Flex{Axis: layout.Vertical, Alignment: layout.Middle, Gap: gtx.Dp(12)}.Layout(gtx,
			layout.Rigid(icon(serverGlyph, alpha(colors(a.theme).muted, 110), 56)),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				l := hint(a.theme, a.tr(name))
				l.Alignment = text.Middle
				return l.Layout(gtx)
			}))
	})
}

// serverCard is one line: the server itself, and for the selected one what can
// be done with it. Name and address share a single keyboard and reader target.
func (a *App) serverCard(gtx layout.Context, row *serverRow, connected bool) layout.Dimensions {
	v, p := &a.vpn, colors(a.theme)
	selected := row == v.selected
	fill, ink, glyph := p.surface, p.muted, serverGlyph
	if selected {
		fill, ink = mix(fill, p.accent, .12), p.accentInk
	}
	if connected {
		fill, ink, glyph = mix(p.surface, p.success, .12), p.successInk, lockedGlyph
	}
	if a.active(gtx, &row.choose) {
		fill = mix(fill, p.ink, .06)
	}
	return layout.Background{}.Layout(gtx,
		func(gtx layout.Context) layout.Dimensions {
			size := gtx.Constraints.Min
			rounded(gtx, size, corner, fill)
			focused := gtx.Focused(&row.choose)
			if line := p.buttonOutline(ink, focused); line.A != 0 && (selected || !p.light && focused) {
				border(gtx, size, 1, corner-1, 1, line)
			}
			return layout.Dimensions{Size: size}
		},
		func(gtx layout.Context) layout.Dimensions {
			children := []layout.FlexChild{layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
				return row.choose.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
					return a.serverName(gtx, row, glyph, ink, selected)
				})
			})}
			if selected {
				children = append(children, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					return a.iconButton(gtx, &v.share, a.tr("Connect another device"), "Connect another device", devicesGlyph)
				}))
				if v.canConnect(a.vpnSnapshot()) {
					name, glyph := "Remove server", deleteGlyph
					if v.removing(gtx.Now) {
						name, glyph = "Tap again to remove", checkGlyph
					}
					children = append(children, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
						return a.iconButton(gtx, &v.remove, a.tr(name), name, glyph)
					}))
				}
				children = append(children, layout.Rigid(layout.Spacer{Width: 4}.Layout))
			}
			return layout.Flex{Alignment: layout.Middle}.Layout(gtx, children...)
		})
}

func (a *App) serverName(gtx layout.Context, row *serverRow, glyph inputGlyph, ink color.NRGBA, selected bool) layout.Dimensions {
	pointer.CursorPointer.Add(gtx.Ops)
	semantic.Button.Add(gtx.Ops)
	semantic.SelectedOp(selected).Add(gtx.Ops)
	semantic.LabelOp(row.profile.Label()).Add(gtx.Ops)
	detail := "Select server"
	if selected {
		detail = "Selected server"
	}
	semantic.DescriptionOp(a.tr(detail)).Add(gtx.Ops)
	gtx.Constraints.Min = image.Pt(gtx.Constraints.Max.X, gtx.Dp(64))
	return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			gtx.Constraints = layout.Exact(image.Pt(gtx.Dp(52), gtx.Dp(48)))
			return layout.Center.Layout(gtx, icon(glyph, ink, 22))
		}),
		layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
			gtx.Constraints.Min.Y = 0
			return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
				layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					l := label(a.theme, 16, row.profile.Label())
					l.Font.Weight, l.MaxLines = font.Bold, 1
					return l.Layout(gtx)
				}),
				layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					l := label(a.theme, 13, row.profile.Host())
					l.Color, l.MaxLines = colors(a.theme).muted, 1
					return l.Layout(gtx)
				}))
		}),
	)
}

func (a *App) addServerRow() layout.Widget {
	v := &a.vpn
	return a.controls(
		control{click: &v.showImport, name: "Add a connection", glyph: addGlyph, primary: len(v.servers) == 0},
		control{click: &a.newServer, name: "Set up my server", glyph: cloudGlyph},
	)
}
