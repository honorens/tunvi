package gui

import (
	"context"
	"errors"
	"io"

	"gioui.org/io/clipboard"
	"gioui.org/io/event"
	"gioui.org/io/key"
	"gioui.org/io/transfer"
	"gioui.org/layout"
	"gioui.org/widget"

	"github.com/honorens/tunvi/internal/vpn"
	"github.com/honorens/tunvi/internal/vpn/profile"
)

// ProfileVault holds an explicitly remembered profile in a platform credential
// store. Load returns an invalid zero profile and nil when nothing is saved.
// Implementations must not persist secrets in clear text.
type ProfileVault interface {
	Load(context.Context) (profile.Profile, error)
	Save(context.Context, profile.Profile) error
	Delete(context.Context) error
}

type vpnView struct {
	link              field
	profiles          []*profileRow
	selected          *profileRow
	remembered        profile.Profile
	command           vpn.Code
	vaultMessage      string
	scanning          bool
	vaultLoaded       bool
	vaultBusy         bool
	open, fromResult  widget.Clickable
	paste, importLink widget.Clickable
	clipboardTag      struct{ marker byte }
	file, camera      widget.Clickable
	connect, stop     widget.Clickable
	remember, remove  widget.Clickable
}

type profileRow struct {
	profile profile.Profile
	choose  widget.Clickable
}

const maxWindowProfiles = 32

func (v *vpnView) add(p profile.Profile) bool {
	if !p.IsValid() {
		v.link.problem = "This isn't a supported Tunvi link."
		return false
	}
	for _, row := range v.profiles {
		if row.profile.Link() == p.Link() {
			v.selected = row
			v.link.problem = ""
			return true
		}
	}
	if len(v.profiles) == maxWindowProfiles {
		v.link.problem = "Remove a profile before importing more."
		return false
	}
	v.selected = &profileRow{profile: p}
	v.profiles = append(v.profiles, v.selected)
	v.link.problem = ""
	return true
}

func (v *vpnView) deleteSelection() {
	for i, row := range v.profiles {
		if row == v.selected {
			copy(v.profiles[i:], v.profiles[i+1:])
			v.profiles[len(v.profiles)-1] = nil
			v.profiles = v.profiles[:len(v.profiles)-1]
			v.selected = nil
			return
		}
	}
}

func (a *App) updateVPN(gtx layout.Context) {
	session, v := a.opts.VPN, &a.vpn
	if session == nil {
		return
	}
	snapshot := session.Snapshot()
	canChange := snapshot.State == vpn.Idle || snapshot.State == vpn.Failed
	if a.screen == screenForm && v.open.Clicked(gtx) {
		v.command = vpn.CodeOK
		a.show(screenVPN)
	}
	if a.screen == screenDone && a.result != nil && v.fromResult.Clicked(gtx) {
		a.show(screenVPN)
		if canChange && !v.add(parsedProfile(a.result.Link)) {
			v.command = vpn.CodeInvalidProfile
		} else if canChange {
			v.command = session.Connect(vpn.Request{Profile: v.selected.profile, Policy: vpn.Strict})
		}
	}
	if a.screen != screenVPN {
		return
	}
	if a.opts.Vault != nil && !v.vaultLoaded && !v.vaultBusy && !v.scanning && canChange {
		a.updateVault(vaultRead)
	}
	// The Gio editor handles the user's explicit paste action. Do not issue
	// a clipboard read command on view entry or focus.
	for {
		e, ok := v.link.Update(gtx)
		if !ok {
			break
		}
		if _, changed := e.(widget.ChangeEvent); changed {
			v.link.problem = ""
		}
	}
	if canChange && !v.scanning && !v.vaultBusy {
		v.updatePaste(gtx)
		for _, row := range v.profiles {
			if row.choose.Clicked(gtx) {
				v.selected = row
				v.command = vpn.CodeOK
			}
		}
		if v.importLink.Clicked(gtx) {
			v.command = vpn.CodeOK
			if v.add(parsedProfile(v.link.Text())) {
				v.link.SetText("")
				gtx.Execute(key.SoftKeyboardCmd{Show: false})
				gtx.Execute(key.FocusCmd{})
			}
		}
		if v.remember.Clicked(gtx) && v.selected != nil && a.opts.Vault != nil {
			a.updateVault(vaultSave)
		} else if v.remove.Clicked(gtx) && v.selected != nil {
			if v.isRemembered(v.selected.profile) && a.opts.Vault != nil {
				a.updateVault(vaultDelete)
			} else {
				v.deleteSelection()
				v.command = vpn.CodeOK
			}
		}
		if v.vaultBusy {
			return
		}
		if v.connect.Clicked(gtx) && v.selected != nil {
			v.command = session.Connect(vpn.Request{Profile: v.selected.profile, Policy: vpn.Strict})
		}
		if a.opts.ScanFile != nil && v.file.Clicked(gtx) {
			a.scanProfile(a.opts.ScanFile)
		} else if a.opts.ScanCamera != nil && v.camera.Clicked(gtx) {
			a.scanProfile(a.opts.ScanCamera)
		}
	}
	if !canChange && v.stop.Clicked(gtx) {
		switch snapshot.State {
		case vpn.AwaitingPermission, vpn.Connecting:
			v.command = session.Cancel()
		case vpn.Connected, vpn.Reconnecting:
			v.command = session.Disconnect()
		}
	} else if canChange && snapshot.State == vpn.Failed && v.stop.Clicked(gtx) {
		v.command = session.Disconnect()
	}
}

func (v *vpnView) updatePaste(gtx layout.Context) {
	for {
		e, ok := gtx.Event(transfer.TargetFilter{Target: &v.clipboardTag, Type: "application/text"})
		if !ok {
			break
		}
		if data, ok := e.(transfer.DataEvent); ok {
			read := data.Open()
			b, err := io.ReadAll(io.LimitReader(read, profile.MaxLinkBytes+1))
			_ = read.Close()
			v.link.SetText("")
			if err != nil || len(b) > profile.MaxLinkBytes {
				v.vaultMessage = "The clipboard does not contain a supported Tunvi link."
			} else {
				v.link.SetText(string(b))
				v.vaultMessage = ""
			}
		}
	}
	if v.paste.Clicked(gtx) {
		gtx.Execute(clipboard.ReadCmd{Tag: &v.clipboardTag})
	}
}

func (v *vpnView) isRemembered(p profile.Profile) bool {
	return v.remembered.IsValid() && p.Link() == v.remembered.Link()
}

type vaultOp uint8

const (
	vaultRead vaultOp = iota
	vaultSave
	vaultDelete
)

func (a *App) updateVault(op vaultOp) {
	ctx, job := a.begin()
	vault, v := a.opts.Vault, &a.vpn
	var selected profile.Profile
	if v.selected != nil {
		selected = v.selected.profile
	}
	v.vaultBusy, v.vaultMessage = true, ""
	go func() {
		var err error
		var stored profile.Profile
		switch op {
		case vaultRead:
			stored, err = vault.Load(ctx)
		case vaultSave:
			stored, err = selected, vault.Save(ctx, selected)
		case vaultDelete:
			err = vault.Delete(ctx)
		}
		a.post(ctx, job, func() {
			v.vaultBusy, v.vaultLoaded = false, true
			if err != nil {
				v.vaultMessage = "Protected profile storage is unavailable. No plaintext copy was saved."
				return
			}
			v.remembered = stored
			switch op {
			case vaultRead:
				if stored.IsValid() {
					previous := v.selected
					if v.add(stored) && previous != nil {
						v.selected = previous
					}
				}
			case vaultSave:
				v.vaultMessage = "Saved on this device."
			case vaultDelete:
				v.deleteSelection()
			}
		})
	}()
}

func parsedProfile(link string) profile.Profile {
	p, _ := profile.Parse(link) // Parse returns an invalid zero value on error.
	return p
}

func (a *App) scanProfile(scan func(context.Context) (profile.Profile, error)) {
	ctx, job := a.begin()
	a.vpn.scanning = true
	a.vpn.command = vpn.CodeOK
	a.vpn.link.problem = ""
	go func() {
		p, err := scan(ctx)
		if ctx.Err() != nil {
			return
		}
		a.post(ctx, job, func() {
			a.vpn.scanning = false
			if err != nil {
				if !errors.Is(err, context.Canceled) {
					a.vpn.link.problem = "No supported Tunvi QR code was imported."
				}
				return
			}
			a.vpn.add(p)
		})
	}()
}

func (a *App) vpnScreen() []layout.Widget {
	th, v := a.theme, &a.vpn
	snapshot := a.opts.VPN.Snapshot()
	rows := []layout.Widget{
		title(th, "Connect to a server").Layout,
		gap(14),
		strong(th, vpnStatus(snapshot.State)).Layout,
		hint(th, "Strict routing: no site bypasses. If your server blocks Russian destinations, they won't open.").Layout,
		gap(16),
	}
	if snapshot.Code != vpn.CodeOK || v.command != vpn.CodeOK {
		code := snapshot.Code
		if v.command != vpn.CodeOK {
			code = v.command
		}
		rows = append(rows, body(th, code.Error()).Layout, gap(14))
	}
	btn := func(click *widget.Clickable, label string) layout.Widget {
		return func(gtx layout.Context) layout.Dimensions { return textButton(gtx, th, click, label) }
	}
	switch snapshot.State {
	case vpn.Idle, vpn.Failed:
		if snapshot.State == vpn.Failed && (snapshot.Code == vpn.CodeStatusUnavailable ||
			snapshot.Code == vpn.CodeDisconnectFailed || snapshot.Code == vpn.CodeCleanupFailed ||
			snapshot.Code == vpn.CodeTimeout) {
			rows = append(rows, btn(&v.stop, "Stop VPN"), gap(12))
		}
		for _, row := range v.profiles {
			detail := "Select profile"
			if row == v.selected {
				detail = "Selected"
			}
			if v.isRemembered(row.profile) {
				detail += " · saved on this device"
			}
			rows = append(rows, func(gtx layout.Context) layout.Dimensions {
				return linkCard(gtx, th, &row.choose, row.profile.Label(), detail)
			}, gap(8))
		}
		if v.vaultBusy {
			rows = append(rows, body(th, "Accessing protected profile storage…").Layout)
			break
		}
		if v.selected != nil && !v.scanning {
			rows = append(rows, func(gtx layout.Context) layout.Dimensions {
				return signButton(gtx, th, &v.connect, "Connect")
			}, btn(&v.remove, "Remove selected profile"))
			if a.opts.Vault != nil && !v.isRemembered(v.selected.profile) {
				rows = append(rows, btn(&v.remember, "Remember selected profile"))
			}
			rows = append(rows, gap(20))
		}
		rows = append(rows,
			func(gtx layout.Context) layout.Dimensions {
				event.Op(gtx.Ops, &v.clipboardTag)
				return v.link.Layout(gtx, th)
			}, gap(8))
		if v.scanning {
			rows = append(rows, body(th, "Waiting for a QR code…").Layout)
		} else {
			rows = append(rows, btn(&v.paste, "Paste link"), btn(&v.importLink, "Import link"))
			if a.opts.ScanFile != nil {
				rows = append(rows, btn(&v.file, "Import QR image"))
			}
			if a.opts.ScanCamera != nil {
				rows = append(rows, btn(&v.camera, "Scan QR with camera"))
			}
		}
		if a.opts.Vault == nil {
			rows = append(rows, hint(th, "Profiles on this screen aren't saved after you quit Tunvi.").Layout)
		} else {
			rows = append(rows, hint(th, "You can remember one profile on this device. Other profiles aren't saved after you quit Tunvi.").Layout)
		}
		if v.vaultMessage != "" {
			rows = append(rows, body(th, v.vaultMessage).Layout)
		}
	case vpn.AwaitingPermission, vpn.Connecting:
		rows = append(rows, btn(&v.stop, "Cancel connection"))
	case vpn.Connected, vpn.Reconnecting:
		rows = append(rows, btn(&v.stop, "Disconnect"))
	}
	return append(rows, gap(12), btn(&a.back, "Back to setup"))
}

func vpnStatus(state vpn.State) string {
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
		return "Reconnecting"
	case vpn.Disconnecting:
		return "Disconnecting"
	default:
		return "VPN error"
	}
}
