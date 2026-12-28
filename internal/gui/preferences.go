package gui

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"

	"gioui.org/layout"
)

const (
	themeDark   = "dark"
	themeLight  = "light"
	maxPrefSize = 4096
)

// This file contains UI preferences only. Credentials remain in ProfileVault
// (when explicitly requested) or in memory.
type preferences struct {
	Language string `json:"language"`
	Theme    string `json:"theme"`
}

func (p preferences) normalized() preferences {
	switch p.Language {
	case "en", "ru":
	default:
		p.Language = "auto"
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

func deviceLanguage(locale string) string {
	if locale == "" {
		for _, key := range []string{"LC_ALL", "LC_MESSAGES", "LANG"} {
			if locale = os.Getenv(key); locale != "" {
				break
			}
		}
	}
	locale = strings.ToLower(strings.TrimSpace(locale))
	if i := strings.IndexAny(locale, "-_.@"); i >= 0 {
		locale = locale[:i]
	}
	if locale == "ru" {
		return "ru"
	}
	return "en"
}

func (a *App) applyPreferences() {
	a.lang = a.prefs.Language
	if a.lang == "auto" {
		a.lang = deviceLanguage(a.opts.Language)
	}
	applyTheme(a.theme, a.prefs.Theme)
}

func (a *App) updatePreferences(gtx layout.Context) {
	p := a.prefs
	clicked := false
	for i, lang := range []string{"auto", "en", "ru"} {
		if a.languageChoices[i].Clicked(gtx) {
			p.Language, clicked = lang, true
		}
	}
	for i, theme := range []string{themeDark, themeLight} {
		if a.themeChoices[i].Clicked(gtx) {
			p.Theme, clicked = theme, true
		}
	}
	if p != a.prefs || (clicked && a.prefErr) {
		a.prefs = p
		a.applyPreferences()
		a.prefErr = writePreferences(a.opts.PreferencesPath, p) != nil
	}
}

func (a *App) preferencesScreen() []layout.Widget {
	rows := []layout.Widget{a.backTitle("Settings", "Back to start"), gap(10)}
	if a.prefErr {
		rows = append(rows, a.errorRow("Preferences could not be read or saved. Choose an option to try saving again."), gap(10))
	}
	rows = append(rows, strong(a.theme, a.tr("Language")).Layout, gap(8))
	for i, name := range []string{"Automatic", "English", "Русский"} {
		selected := a.prefs.Language == []string{"auto", "en", "ru"}[i]
		detail := ""
		if selected {
			detail = a.tr("Selected")
		}
		rows = append(rows, func(gtx layout.Context) layout.Dimensions {
			return choiceCard(gtx, a.theme, &a.languageChoices[i], a.tr(name), detail, langGlyph, selected, selected)
		}, gap(8))
	}
	rows = append(rows, gap(4), strong(a.theme, a.tr("Theme")).Layout, gap(8))
	for i, name := range []string{"Dark", "Light"} {
		selected := a.prefs.Theme == []string{themeDark, themeLight}[i]
		detail := ""
		if selected {
			detail = a.tr("Selected")
		}
		rows = append(rows, func(gtx layout.Context) layout.Dimensions {
			return choiceCard(gtx, a.theme, &a.themeChoices[i], a.tr(name), detail, themeGlyph, selected, selected)
		}, gap(8))
	}
	return rows
}
