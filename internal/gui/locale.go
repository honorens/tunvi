package gui

import (
	"embed"
	"encoding/json"
	"image"
	_ "image/png"
	"os"
	"slices"
	"strings"
	"sync"

	"gioui.org/io/system"
	"gioui.org/op/paint"
)

const (
	sourceLanguage = "en"
	automatic      = "auto"
)

type language struct {
	code, name string
	rtl        bool
}

// languages are ordered by the number of speakers. English is the source
// language: its strings are the keys of every file in locales.
var languages = []language{
	{code: "en", name: "English"},
	{code: "zh", name: "简体中文"},
	{code: "hi", name: "हिन्दी"},
	{code: "es", name: "Español"},
	{code: "fr", name: "Français"},
	{code: "ar", name: "العربية", rtl: true},
	{code: "bn", name: "বাংলা"},
	{code: "pt", name: "Português"},
	{code: "ru", name: "Русский"},
	{code: "ur", name: "اردو", rtl: true},
	{code: "id", name: "Bahasa Indonesia"},
	{code: "de", name: "Deutsch"},
	{code: "ja", name: "日本語"},
	{code: "tr", name: "Türkçe"},
	{code: "vi", name: "Tiếng Việt"},
	{code: "ko", name: "한국어"},
	{code: "fa", name: "فارسی", rtl: true},
	{code: "it", name: "Italiano"},
	{code: "th", name: "ไทย"},
	{code: "pl", name: "Polski"},
}

//go:embed locales/*.json flags/*.png
var localeFiles embed.FS

func languageIndex(code string) int {
	return slices.IndexFunc(languages, func(l language) bool { return l.code == code })
}

// readLocale returns the translations into a language; user-provided server
// names, URL examples and technical output are not translated.
func readLocale(code string) (map[string]string, error) {
	if code == sourceLanguage {
		return nil, nil
	}
	data, err := localeFiles.ReadFile("locales/" + code + ".json")
	if err != nil {
		return nil, err
	}
	var translated map[string]string
	return translated, json.Unmarshal(data, &translated)
}

// flags are decoded when the settings are opened for the first time.
var flags = sync.OnceValue(func() []paint.ImageOp {
	images := make([]paint.ImageOp, len(languages))
	for i, l := range languages {
		f, err := localeFiles.Open("flags/" + l.code + ".png")
		if err != nil {
			panic("missing bundled flag: " + l.code)
		}
		img, _, err := image.Decode(f)
		_ = f.Close()
		if err != nil {
			panic("invalid bundled flag: " + l.code)
		}
		images[i] = paint.NewImageOp(img)
	}
	return images
})

func (a *App) tr(source string) string {
	if localized, ok := a.strings[source]; ok {
		return localized
	}
	return source
}

func (a *App) setLanguage(code string) {
	translated, err := readLocale(code)
	if err != nil {
		code, translated = sourceLanguage, nil
	}
	a.lang, a.strings = code, translated
	a.theme.Face = typefaces(overpass, code)
}

func (a *App) locale() system.Locale {
	l := system.Locale{Language: a.lang}
	if i := languageIndex(a.lang); i >= 0 && languages[i].rtl {
		l.Direction = system.RTL
	}
	return l
}

func deviceLanguage(locale string) string {
	if locale == "" {
		for _, key := range []string{"LC_ALL", "LC_MESSAGES", "LANG"} {
			if locale = os.Getenv(key); locale != "" {
				break
			}
		}
	}
	code := strings.ToLower(strings.TrimSpace(locale))
	if i := strings.IndexAny(code, "-_.@"); i >= 0 {
		code = code[:i]
	}
	if code == "in" { // the older code that Java still reports for Indonesian
		code = "id"
	}
	if languageIndex(code) < 0 {
		return sourceLanguage
	}
	return code
}
