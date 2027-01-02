package gui

import (
	"cmp"
	"context"
	"encoding/json"
	"image"
	"image/color"
	"slices"
	"strconv"
	"time"

	"gioui.org/font"
	"gioui.org/io/pointer"
	"gioui.org/io/semantic"
	"gioui.org/layout"
	"gioui.org/text"
	"gioui.org/unit"
	"gioui.org/widget"

	"github.com/honorens/tunvi/internal/country"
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
	i := slices.IndexFunc(v.servers, func(row *serverRow) bool { return row.profile.SameServer(p) })
	if i >= 0 {
		v.servers[i].profile = p // it may have a new name
	} else {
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

// serverGroup is a country with its servers, or one server without a country.
type serverGroup struct {
	country string // code
	rows    []*serverRow
}

func (r *serverRow) place() (country.Place, bool) { return country.Parse(r.profile.Label()) }

// groups brings the servers of a country together, sorted by their numbers.
// Groups keep the order in which their first servers were added.
func (v *vpnView) groups() []serverGroup {
	var groups []serverGroup
	for _, row := range v.servers {
		place, ok := row.place()
		if ok {
			if i := slices.IndexFunc(groups, func(g serverGroup) bool { return g.country == place.Code }); i >= 0 {
				groups[i].rows = append(groups[i].rows, row)
				continue
			}
		}
		groups = append(groups, serverGroup{country: place.Code, rows: []*serverRow{row}})
	}
	for _, group := range groups {
		slices.SortStableFunc(group.rows, func(a, b *serverRow) int {
			first, _ := a.place()
			second, _ := b.place()
			return cmp.Compare(first.Number, second.Number)
		})
	}
	return groups
}

// serverLabel translates the name of a server that follows the template of
// package country, and leaves other names alone.
func (a *App) serverLabel(row *serverRow) string {
	place, ok := row.place()
	if !ok {
		return row.profile.Label()
	}
	name := a.countries.Name(place.Code)
	if place.Number > 0 {
		name += " " + strconv.Itoa(place.Number)
	}
	return name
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
	if canConnect(s) {
		v.command = vpn.CodeOK
		return
	}
	if row == previous || a.opts.VPN == nil || needsStop(s) {
		return
	}
	v.next, v.command = row, vpn.CodeOK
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
	for _, group := range v.groups() {
		if len(group.rows) > 1 {
			rows = append(rows, func(gtx layout.Context) layout.Dimensions {
				return a.countryCard(gtx, group, connected)
			})
			continue
		}
		rows = append(rows, func(gtx layout.Context) layout.Dimensions {
			return a.serverCard(gtx, group.rows[0], connected && group.rows[0] == v.selected, false)
		})
	}
	return rows
}

// countryCard holds the servers of one country under its flag and name.
func (a *App) countryCard(gtx layout.Context, group serverGroup, connected bool) layout.Dimensions {
	return layout.Background{}.Layout(gtx,
		func(gtx layout.Context) layout.Dimensions {
			rounded(gtx, gtx.Constraints.Min, corner, colors(a.theme).surface)
			return layout.Dimensions{Size: gtx.Constraints.Min}
		},
		func(gtx layout.Context) layout.Dimensions {
			children := []layout.FlexChild{layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				gtx.Constraints.Min = image.Pt(gtx.Constraints.Max.X, gtx.Dp(56))
				return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
					layout.Rigid(serverIcon(flagGlyph(group.country), colors(a.theme).muted, 28)),
					layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
						gtx.Constraints.Min.Y = 0
						l := label(a.theme, 16, a.countries.Name(group.country))
						l.Font.Weight, l.MaxLines = font.Bold, 1
						return l.Layout(gtx)
					}))
			})}
			for _, row := range group.rows {
				children = append(children, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					return layout.Inset{Left: 6, Right: 6, Bottom: 6}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
						return a.serverCard(gtx, row, connected && row == a.vpn.selected, true)
					})
				}))
			}
			return layout.Flex{Axis: layout.Vertical}.Layout(gtx, children...)
		})
}

// serverIcon is the space in front of the name of a server.
func serverIcon(glyph inputGlyph, ink color.NRGBA, side unit.Dp) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		gtx.Constraints = layout.Exact(image.Pt(gtx.Dp(52), gtx.Dp(48)))
		return layout.Center.Layout(gtx, icon(glyph, ink, side))
	}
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
// In the card of its country a server is told apart by its number and address.
func (a *App) serverCard(gtx layout.Context, row *serverRow, connected, grouped bool) layout.Dimensions {
	v, p := &a.vpn, colors(a.theme)
	selected := row == v.selected
	fill, ink := p.surface, p.muted
	radius := corner
	if grouped {
		radius = corner - 6 // parallel to the card around it
	}
	if selected {
		fill, ink = mix(fill, p.accent, .12), p.accentInk
	}
	if connected {
		fill, ink = mix(p.surface, p.success, .12), p.successInk
	}
	if a.active(gtx, &row.choose) {
		fill = mix(fill, p.ink, .06)
	}
	return layout.Background{}.Layout(gtx,
		func(gtx layout.Context) layout.Dimensions {
			size := gtx.Constraints.Min
			rounded(gtx, size, radius, fill)
			focused := gtx.Focused(&row.choose)
			if line := p.buttonOutline(ink, focused); line.A != 0 && (selected || !p.light && focused) {
				border(gtx, size, 1, radius-1, 1, line)
			}
			return layout.Dimensions{Size: size}
		},
		func(gtx layout.Context) layout.Dimensions {
			children := []layout.FlexChild{layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
				return row.choose.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
					return a.serverName(gtx, row, ink, selected, connected, grouped)
				})
			})}
			if selected {
				children = append(children, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					return a.iconButton(gtx, &v.share, a.tr("Connect another device"), "Connect another device", devicesGlyph)
				}))
				if canConnect(a.vpnSnapshot()) {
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

func (a *App) serverName(gtx layout.Context, row *serverRow, ink color.NRGBA, selected, connected, grouped bool) layout.Dimensions {
	pointer.CursorPointer.Add(gtx.Ops)
	semantic.Button.Add(gtx.Ops)
	semantic.SelectedOp(selected).Add(gtx.Ops)
	name, place := a.serverLabel(row), country.Place{}
	semantic.LabelOp(name).Add(gtx.Ops)
	detail := "Select server"
	switch {
	case connected:
		detail = "Connected"
	case selected:
		detail = "Selected server"
	}
	semantic.DescriptionOp(row.profile.Host() + " · " + a.tr(detail)).Add(gtx.Ops)
	left := serverIcon(serverGlyph, ink, 22)
	if parsed, ok := row.place(); ok {
		place = parsed
		left = serverIcon(flagGlyph(place.Code), ink, 28)
	}
	height := gtx.Dp(64)
	lines := []layout.FlexChild{
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			l := label(a.theme, 16, name)
			l.Font.Weight, l.MaxLines = font.Bold, 1
			return l.Layout(gtx)
		}),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			l := label(a.theme, 13, row.profile.Host())
			l.Color, l.MaxLines = colors(a.theme).muted, 1
			return l.Layout(gtx)
		}),
	}
	if grouped {
		height = gtx.Dp(52)
		left = serverIcon(serverGlyph, ink, 20)
		if place.Number > 0 {
			left = func(gtx layout.Context) layout.Dimensions {
				// As wide as the flag above it.
				gtx.Constraints = layout.Exact(image.Pt(gtx.Dp(46), gtx.Dp(48)))
				l := strong(a.theme, strconv.Itoa(place.Number))
				l.Color, l.MaxLines = ink, 1
				return layout.Center.Layout(gtx, l.Layout)
			}
		}
		lines = []layout.FlexChild{layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			l := label(a.theme, 14, row.profile.Host())
			l.MaxLines = 1
			return l.Layout(gtx)
		})}
	}
	gtx.Constraints.Min = image.Pt(gtx.Constraints.Max.X, height)
	children := []layout.FlexChild{
		layout.Rigid(left),
		layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
			gtx.Constraints.Min.Y = 0
			return layout.Flex{Axis: layout.Vertical}.Layout(gtx, lines...)
		}),
	}
	if connected {
		children = append(children, layout.Rigid(icon(lockedGlyph, ink, 20)))
	}
	return layout.Flex{Alignment: layout.Middle}.Layout(gtx, children...)
}

func (a *App) addServerRow() layout.Widget {
	v := &a.vpn
	return a.controls(
		control{click: &v.showImport, name: "Add a connection", glyph: addGlyph, primary: len(v.servers) == 0},
		control{click: &a.newServer, name: "Set up my server", glyph: cloudGlyph},
	)
}
