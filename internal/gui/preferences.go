package gui

import (
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"io"
	"os"
	"path/filepath"

	"gioui.org/io/semantic"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/widget"
	"golang.org/x/exp/shiny/materialdesign/icons"

	"github.com/honorens/tunvi/internal/vpn"
)

const (
	themeDark   = "dark"
	themeLight  = "light"
	maxPrefSize = 4096
)

// This file never contains credentials, which belong in ServerVault.
type preferences struct {
	Language      string `json:"language"`
	Theme         string `json:"theme"`
	ReducedMotion bool   `json:"reducedMotion,omitempty"`
	KillSwitch    bool   `json:"killSwitch"`
	AutoConnect   bool   `json:"autoConnect"` // when the app opens
	Autostart     bool   `json:"autostart"`   // when the device starts
}

var defaultPreferences = preferences{KillSwitch: true}.normalized()

func (p preferences) normalized() preferences {
	if languageIndex(p.Language) < 0 {
		p.Language = automatic
	}
	if p.Theme != themeLight {
		p.Theme = themeDark
	}
	return p
}

func readPreferences(path string) (preferences, error) {
	defaults := defaultPreferences
	if path == "" {
		return defaults, nil
	}
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return defaults, nil
	}
	if err != nil {
		return defaults, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxPrefSize+1))
	if err != nil {
		return defaults, err
	}
	if len(data) > maxPrefSize {
		return defaults, errors.New("preferences file is too large")
	}
	p := defaults // for whatever an older version did not write
	if err := json.Unmarshal(data, &p); err != nil {
		return defaults, err
	}
	return p.normalized(), nil
}

func writePreferences(path string, p preferences) error {
	if path == "" {
		return nil
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".preferences-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(p)
	if err := errors.Join(err, f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

func (a *App) applyPreferences() {
	lang := a.prefs.Language
	if lang == automatic {
		lang = deviceLanguage(a.opts.Language)
	}
	a.setLanguage(lang)
	applyTheme(a.theme, a.prefs.Theme)
	a.killSwitch.Value, a.autoConnect.Value, a.autostart.Value = a.prefs.KillSwitch, a.prefs.AutoConnect, a.prefs.Autostart
}

// protect passes the settings to the system, which acts on them without the app.
func (a *App) protect() {
	if a.opts.SetProtection == nil {
		return
	}
	next := vpn.Protection{KillSwitch: a.prefs.KillSwitch, Autostart: a.prefs.Autostart}
	previous := a.protected // applied in the order of the changes
	done := make(chan struct{})
	a.protected = done
	go func() {
		defer close(done)
		if previous != nil {
			<-previous
		}
		ctx, cancel := context.WithTimeout(context.Background(), vaultTimeout)
		defer cancel()
		err := a.opts.SetProtection(ctx, next)
		a.post(context.Background(), independentJob, func() { a.protectErr = err != nil })
	}()
}

func (a *App) updatePreferences(gtx layout.Context) {
	p := a.prefs
	clicked := false
	if a.deviceLanguage.Clicked(gtx) {
		p.Language, clicked = automatic, true
	}
	for i, l := range languages {
		if a.languageChoices[i].Clicked(gtx) {
			p.Language, clicked = l.code, true
		}
	}
	for i, theme := range []string{themeDark, themeLight} {
		if a.themeChoices[i].Clicked(gtx) {
			p.Theme, clicked = theme, true
		}
	}
	for i := range a.motionChoices {
		if a.motionChoices[i].Clicked(gtx) {
			p.ReducedMotion, clicked = i == 1, true
		}
	}
	// What an active tunnel already depends on only moves without one.
	idle := a.vpn.canConnect(a.vpnSnapshot())
	if idle && a.killSwitch.Update(gtx) {
		p.KillSwitch, clicked = a.killSwitch.Value, true
	}
	if a.autoConnect.Update(gtx) {
		p.AutoConnect, clicked = a.autoConnect.Value, true
	}
	if (idle || !a.opts.AutostartAtConnect) && a.autostart.Update(gtx) {
		p.Autostart, clicked = a.autostart.Value, true
	}
	if a.systemProtection.Clicked(gtx) {
		go func() {
			err := a.opts.SystemProtection(context.Background())
			a.post(context.Background(), independentJob, func() { a.protectErr = err != nil })
		}()
	}
	if p != a.prefs || (clicked && a.prefErr) {
		system := p.KillSwitch != a.prefs.KillSwitch || p.Autostart != a.prefs.Autostart
		a.prefs = p
		a.applyPreferences()
		a.prefErr = writePreferences(a.opts.PreferencesPath, p) != nil
		if system {
			a.protect()
		}
	}
}

var (
	nightGlyph  = vectorGlyph(icons.ImageBrightness3)
	dayGlyph    = vectorGlyph(icons.ImageWBSunny)
	motionGlyph = vectorGlyph(icons.AVSlowMotionVideo)
	stillGlyph  = vectorGlyph(icons.AVPause)
)

func flagGlyph(code string) inputGlyph {
	return func(gtx layout.Context, _ color.NRGBA) layout.Dimensions {
		size := gtx.Constraints.Max
		defer op.Offset(size.Div(2)).Push(gtx.Ops).Pop()
		drawTexture(gtx, countryFlag(code), float32(size.X), float32(size.Y))
		return layout.Dimensions{Size: size}
	}
}

func (a *App) preferencesScreen() []layout.Widget {
	group := func(name string, options ...control) layout.Widget {
		return func(gtx layout.Context) layout.Dimensions {
			semantic.DescriptionOp(a.tr(name)).Add(gtx.Ops)
			return a.controls(options...)(gtx)
		}
	}
	rows := []layout.Widget{
		group("Theme",
			control{click: &a.themeChoices[0], name: "Dark", glyph: nightGlyph, selected: a.prefs.Theme == themeDark},
			control{click: &a.themeChoices[1], name: "Light", glyph: dayGlyph, selected: a.prefs.Theme == themeLight}),
		group("Motion",
			control{click: &a.motionChoices[0], name: "Animate tunnel", glyph: motionGlyph, selected: !a.prefs.ReducedMotion},
			control{click: &a.motionChoices[1], name: "Reduce motion", glyph: stillGlyph, selected: a.prefs.ReducedMotion}),
		a.languageScreen,
	}
	if a.opts.VPN != nil {
		rows = append(a.protectionRows(), rows...)
	}
	if a.prefErr {
		rows = append(rows, a.warning("Preferences could not be read or saved. Choose an option to try saving again."))
	}
	return rows
}

func (a *App) protectionRows() []layout.Widget {
	idle := a.vpn.canConnect(a.vpnSnapshot())
	option := func(state *widget.Bool, name, detail string, locked bool) layout.Widget {
		if !locked {
			return a.option(state, name, detail, detail != "")
		}
		row := a.option(state, name, "Turn off the VPN to change this.", true)
		return func(gtx layout.Context) layout.Dimensions { return row(gtx.Disabled()) }
	}
	rows := []layout.Widget{option(&a.killSwitch, "Kill switch", "Blocks the internet if the VPN drops.", !idle),
		option(&a.autoConnect, "Connect when the app opens", "", false)}
	if a.opts.SetProtection != nil {
		rows = append(rows, option(&a.autostart, "Connect when the device starts", "", !idle && a.opts.AutostartAtConnect))
	}
	if a.opts.SystemProtection != nil {
		rows = append(rows, a.row(&a.systemProtection, a.tr("Always-on VPN in the system settings"), "", lockGlyph, externalGlyph, false))
	}
	if a.protectErr {
		rows = append(rows, a.warning("The system did not accept this setting."))
	}
	return rows
}

// languageScreen is a full block of flags: the device language, then the rest.
func (a *App) languageScreen(gtx layout.Context) layout.Dimensions {
	semantic.DescriptionOp(a.tr("Language")).Add(gtx.Ops)
	const columns = 7
	items := make([]control, 0, len(languages)+1)
	items = append(items, control{click: &a.deviceLanguage, name: "Automatic", glyph: globeGlyph, selected: a.prefs.Language == automatic})
	for i, l := range languages {
		items = append(items, control{click: &a.languageChoices[i], name: l.name, glyph: flagGlyph(l.flag), selected: a.prefs.Language == l.code})
	}
	cell := gtx.Constraints.Max.X / columns
	gap := gtx.Dp(4)
	for i, item := range items {
		at := op.Offset(image.Pt(i%columns*cell+gap/2, i/columns*cell+gap/2)).Push(gtx.Ops)
		a.button(gtx, item, cell-gap, true)
		at.Pop()
	}
	rows := (len(items) + columns - 1) / columns
	return layout.Dimensions{Size: image.Pt(gtx.Constraints.Max.X, rows*cell)}
}
