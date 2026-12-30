package gui

import (
	"embed"
	"encoding/json"
	"os"
	"slices"
	"strings"
	"sync"

	"gioui.org/io/system"
	"gioui.org/op/paint"

	"github.com/honorens/tunvi/internal/country"
)

const (
	sourceLanguage = "en"
	automatic      = "auto"
)

// A flag stands for the language in the settings, not for a country of its speakers.
type language struct {
	code, name, flag string
	rtl              bool
}

// languages are ordered by the number of speakers. English is the source
// language: its strings are the keys of every file in locales.
var languages = []language{
	{code: "en", name: "English", flag: "GB"},
	{code: "zh", name: "简体中文", flag: "CN"},
	{code: "hi", name: "हिन्दी", flag: "IN"},
	{code: "es", name: "Español", flag: "ES"},
	{code: "fr", name: "Français", flag: "FR"},
	{code: "ar", name: "العربية", flag: "SA", rtl: true},
	{code: "bn", name: "বাংলা", flag: "BD"},
	{code: "pt", name: "Português", flag: "BR"},
	{code: "ru", name: "Русский", flag: "RU"},
	{code: "ur", name: "اردو", flag: "PK", rtl: true},
	{code: "id", name: "Bahasa Indonesia", flag: "ID"},
	{code: "de", name: "Deutsch", flag: "DE"},
	{code: "ja", name: "日本語", flag: "JP"},
	{code: "tr", name: "Türkçe", flag: "TR"},
	{code: "vi", name: "Tiếng Việt", flag: "VN"},
	{code: "ko", name: "한국어", flag: "KR"},
	{code: "fa", name: "فارسی", flag: "IR", rtl: true},
	{code: "it", name: "Italiano", flag: "IT"},
	{code: "th", name: "ไทย", flag: "TH"},
	{code: "pl", name: "Polski", flag: "PL"},
}

//go:embed locales/*.json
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

var flagImages sync.Map // decoded when they are shown for the first time

// countryFlag is the round flag of a country, whose code must be one of the bundled ones.
func countryFlag(code string) paint.ImageOp {
	if image, ok := flagImages.Load(code); ok {
		return image.(paint.ImageOp)
	}
	img, err := country.Flag(code)
	if err != nil {
		panic(err)
	}
	image, _ := flagImages.LoadOrStore(code, paint.NewImageOp(img))
	return image.(paint.ImageOp)
}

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
	a.lang, a.strings, a.countries = code, translated, country.In(code)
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
