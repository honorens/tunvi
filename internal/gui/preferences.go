package gui

import (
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
	"golang.org/x/exp/shiny/materialdesign/icons"
)

const (
	themeDark   = "dark"
	themeLight  = "light"
	maxPrefSize = 4096
)

// This file contains UI preferences only. Credentials belong in ServerVault.
type preferences struct {
	Language      string `json:"language"`
	Theme         string `json:"theme"`
	ReducedMotion bool   `json:"reducedMotion,omitempty"`
}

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
	defaults := preferences{}.normalized()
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
	var p preferences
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
	if p != a.prefs || (clicked && a.prefErr) {
		a.prefs = p
		a.applyPreferences()
		a.prefErr = writePreferences(a.opts.PreferencesPath, p) != nil
	}
}

var (
	nightGlyph  = vectorGlyph(icons.ImageBrightness3)
	dayGlyph    = vectorGlyph(icons.ImageWBSunny)
	motionGlyph = vectorGlyph(icons.AVSlowMotionVideo)
	stillGlyph  = vectorGlyph(icons.AVPause)
)

func flagGlyph(i int) inputGlyph {
	return func(gtx layout.Context, _ color.NRGBA) layout.Dimensions {
		size := gtx.Constraints.Max
		defer op.Offset(size.Div(2)).Push(gtx.Ops).Pop()
		drawTexture(gtx, flags()[i], float32(size.X), float32(size.Y))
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
	if a.prefErr {
		rows = append(rows, a.warning("Preferences could not be read or saved. Choose an option to try saving again."))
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
		items = append(items, control{click: &a.languageChoices[i], name: l.name, glyph: flagGlyph(i), selected: a.prefs.Language == l.code})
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
