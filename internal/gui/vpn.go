package gui

import (
	"context"
	"errors"
	"time"

	"gioui.org/io/key"
	"gioui.org/layout"
	"gioui.org/op/paint"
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
	link          field
	profiles      []*profileRow
	selected      *profileRow
	remembered    profile.Profile
	active        *profileRow // non-nil only for a start requested in this window
	command       vpn.Code
	vaultMessage  string
	importFrom    screen
	exportQR      paint.ImageOp
	cancelScan    context.CancelFunc
	vaultLoaded   bool
	vaultBusy     bool
	linkEntry     bool
	fromResult    widget.Clickable
	chooseLink    widget.Clickable
	importLink    widget.Clickable
	showImports   widget.Clickable
	file, camera  widget.Clickable
	connect, stop widget.Clickable
	cancelConnect widget.Clickable
	remember      widget.Clickable
	remove        widget.Clickable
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
			if len(v.profiles) > 0 {
				v.selected = v.profiles[min(i, len(v.profiles)-1)]
			}
			return
		}
	}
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

func (a *App) updateVPN(gtx layout.Context) {
	session, v := a.opts.VPN, &a.vpn
	s := a.vpnSnapshot()
	if canSelect(s) {
		v.active = nil
	}
	if session != nil && a.screen == screenDone && a.result != nil && v.fromResult.Clicked(gtx) {
		a.show(screenWelcome)
		if v.canConnect(s) && !v.vaultBusy {
			if v.add(parsedProfile(a.result.Link)) {
				a.connectSelected()
			} else {
				v.command = vpn.CodeInvalidProfile
			}
		}
		return
	}
	switch a.screen {
	case screenWelcome:
		if session != nil && v.cancelConnect.Clicked(gtx) {
			v.command = session.Cancel()
		} else if session != nil && v.stop.Clicked(gtx) && (needsStop(s) || s.State == vpn.Connected || s.State == vpn.Reconnecting) {
			v.command = session.Disconnect()
		} else if canSelect(s) && !v.vaultBusy {
			if session != nil && v.connect.Clicked(gtx) && v.selected != nil && v.canConnect(s) {
				a.connectSelected()
			} else if a.existingServer.Clicked(gtx) {
				if session == nil && v.selected != nil {
					a.openExternal(screenWelcome)
				} else {
					a.openImport(screenWelcome)
				}
			}
		}
		// Load after handling the visible actions. During load, no profile
		// mutation can race a storage operation.
		if a.screen == screenWelcome && canSelect(s) && a.opts.Vault != nil && !v.vaultLoaded && !v.vaultBusy {
			a.updateVault(vaultRead)
		}
	case screenServers:
		if !canSelect(s) || v.vaultBusy {
			return
		}
		if v.showImports.Clicked(gtx) {
			a.openImport(screenServers)
			return
		}
		for _, row := range v.profiles {
			if row.choose.Clicked(gtx) {
				v.selected, v.command = row, vpn.CodeOK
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
	case screenImport:
		a.updateImport(gtx)
	}
}

func (a *App) connectSelected() {
	v := &a.vpn
	v.command = a.opts.VPN.Connect(vpn.Request{Profile: v.selected.profile, Policy: vpn.Strict})
	if v.command == vpn.CodeOK {
		v.active = v.selected
	}
}

func (a *App) openImport(from screen) {
	a.vpn.importFrom = from
	a.clearImport()
	a.show(screenImport)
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

func (a *App) updateImport(gtx layout.Context) {
	v := &a.vpn
	if v.cancelScan != nil || v.vaultBusy {
		return
	}
	if v.linkEntry {
		v.link.updateInput(gtx)
		if v.importLink.Clicked(gtx) && v.add(parsedProfile(v.link.Text())) {
			hideKeyboard(gtx)
			a.finishImport()
		}
		return
	}
	switch {
	case a.opts.ScanCamera != nil && v.camera.Clicked(gtx):
		a.scanProfile(a.opts.ScanCamera)
	case a.opts.ScanFile != nil && v.file.Clicked(gtx):
		a.scanProfile(a.opts.ScanFile)
	case v.chooseLink.Clicked(gtx):
		v.linkEntry = true
		v.link.problem = ""
		a.list.Position = layout.Position{}
	}
}

func (a *App) clearImport() {
	v := &a.vpn
	if v.cancelScan != nil {
		v.cancelScan()
		v.cancelScan = nil
	}
	v.linkEntry = false
	v.link.pasteTag = nil
	v.link.SetText("")
	v.link.problem = ""
}

func (a *App) backImport() {
	v := &a.vpn
	if v.cancelScan != nil || v.linkEntry {
		a.clearImport()
		a.list.Position = layout.Position{}
		return
	}
	a.show(v.importFrom)
}

func (a *App) finishImport() {
	a.clearImport()
	a.vpn.command = vpn.CodeOK
	if a.vpn.importFrom == screenServers {
		a.show(screenServers)
	} else {
		a.show(screenWelcome)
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
	// Navigation must not cancel a write or leave the UI out of sync with
	// the vault. Serialize vault operations separately from installer jobs.
	ctx, cancel := context.WithTimeout(context.Background(), vaultTimeout)
	vault, v := a.opts.Vault, &a.vpn
	selected := v.selected
	v.vaultBusy, v.vaultMessage = true, ""
	go func() {
		defer cancel()
		var err error
		var stored profile.Profile
		switch op {
		case vaultRead:
			stored, err = vault.Load(ctx)
		case vaultSave:
			stored, err = selected.profile, vault.Save(ctx, selected.profile)
		case vaultDelete:
			err = vault.Delete(ctx)
		}
		a.post(context.Background(), independentJob, func() {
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
	ctx, cancel := context.WithCancel(context.Background())
	v := &a.vpn
	v.cancelScan, v.link.problem = cancel, ""
	go func() {
		p, err := scan(ctx)
		a.post(ctx, independentJob, func() {
			if ctx.Err() != nil {
				return // dismissed, even if a callback was already queued
			}
			cancel()
			v.cancelScan = nil
			switch {
			case errors.Is(err, context.Canceled):
			case err != nil || !p.IsValid():
				v.link.problem = "No supported Tunvi QR code was imported."
			case v.add(p):
				a.finishImport()
			}
		})
	}()
}

func (a *App) importScreen() []layout.Widget {
	th, v := a.theme, &a.vpn
	if v.cancelScan != nil {
		return []layout.Widget{
			a.backTitle("Import QR code", "Cancel import"), gap(18),
			body(th, a.tr("Waiting for a QR code…")).Layout,
		}
	}
	if v.linkEntry {
		return []layout.Widget{
			a.backTitle("Paste a link", "Back to import"), gap(18),
			a.fieldRow(&v.link), gap(14),
			func(gtx layout.Context) layout.Dimensions {
				return signButton(gtx, th, &v.importLink, a.tr("Import link"))
			},
		}
	}
	rows := []layout.Widget{a.backTitle(a.importLabel(), "Back"), gap(12)}
	if v.link.problem != "" {
		rows = append(rows, a.errorRow(v.link.problem), gap(12))
	}
	rows = append(rows, hint(th, a.tr("Importing adds a server. It does not start the VPN.")).Layout, gap(14))
	if v.vaultBusy {
		return append(rows, body(th, a.tr("Accessing protected profile storage…")).Layout)
	}
	add := func(click *widget.Clickable, name, detail string, glyph inputGlyph, primary bool) {
		rows = append(rows, func(gtx layout.Context) layout.Dimensions {
			return choiceCard(gtx, th, click, a.tr(name), a.tr(detail), glyph, primary)
		}, gap(8))
	}
	if a.opts.ScanCamera != nil {
		add(&v.camera, "Scan with camera", "Point your camera at a QR code.", cameraGlyph, true)
	}
	if a.opts.ScanFile != nil {
		add(&v.file, "Choose QR photo", "Use a saved photo or screenshot.", imageGlyph, a.opts.ScanCamera == nil)
	}
	add(&v.chooseLink, "Paste a link", "Use the server link you were given.", linkGlyph, !a.hasScanner())
	return rows
}

func (a *App) serversScreen() []layout.Widget {
	th, v := a.theme, &a.vpn
	rows := []layout.Widget{a.backTitle("Servers", "Back to start"), gap(12)}
	s := a.vpnSnapshot()
	if v.vaultBusy {
		return append(rows, body(th, a.tr("Accessing protected profile storage…")).Layout)
	}
	change := canSelect(s)
	if !change {
		rows = append(rows, hint(th, a.tr("Disconnect the VPN before changing servers.")).Layout, gap(12))
	}
	if len(v.profiles) == 0 {
		rows = append(rows, hint(th, a.tr("No servers added yet.")).Layout, gap(12))
	}
	if change {
		rows = append(rows, a.importButton(&v.showImports), gap(12))
	}
	if v.vaultMessage != "" {
		rows = append(rows, body(th, a.tr(v.vaultMessage)).Layout, gap(10))
	}
	// Put management actions before the list so they stay easy to find even
	// with many servers. The selected server's name is visible right here.
	if change && v.selected != nil {
		rows = append(rows, hint(th, a.tr("Selected server")).Layout, strong(th, v.selected.profile.Label()).Layout)
		if a.opts.Vault != nil && !v.isRemembered(v.selected.profile) {
			label := "Remember selected profile"
			if v.remembered.IsValid() {
				label = "Replace remembered profile"
			}
			rows = append(rows, a.secondaryButton(&v.remember, label))
		}
		rows = append(rows, a.secondaryButton(&v.remove, "Remove selected profile"), gap(8))
	}
	for _, row := range v.profiles {
		detail := "Select server"
		if row == v.selected {
			detail = "Selected server"
		} else if !change {
			detail = "VPN server"
		}
		detail = a.tr(detail)
		if v.isRemembered(row.profile) {
			detail += " · " + a.tr("saved on this device")
		}
		rows = append(rows, func(gtx layout.Context) layout.Dimensions {
			if !change {
				gtx = gtx.Disabled()
			}
			return choiceCard(gtx, th, &row.choose, row.profile.Label(), detail, serverGlyph, row == v.selected, row == v.selected)
		}, gap(8))
	}
	note := "Profiles aren't saved after you quit Tunvi."
	if a.opts.Vault != nil {
		note = "You can remember one profile on this device. Other profiles aren't saved after you quit Tunvi."
	}
	return append(rows, hint(th, a.tr(note)).Layout)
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
