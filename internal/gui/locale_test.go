package gui

import (
	"maps"
	"slices"
	"strings"
	"testing"
	"unicode"

	"gioui.org/font"
	"gioui.org/io/system"
	"gioui.org/text"
	"golang.org/x/image/math/fixed"

	"github.com/honorens/tunvi/internal/country"
)

func TestLocalesAreComplete(t *testing.T) {
	reference, err := readLocale("ru")
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range languages[1:] {
		translated, err := readLocale(l.code)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(slices.Sorted(maps.Keys(translated)), slices.Sorted(maps.Keys(reference))) {
			t.Errorf("%s does not have the same strings as ru", l.code)
		}
		for source, value := range translated {
			if strings.TrimSpace(value) == "" || strings.Count(value, "%s") != strings.Count(source, "%s") {
				t.Errorf("%s: bad translation of %q: %q", l.code, source, value)
			}
		}
	}
	if len(languages) != 20 {
		t.Error("the app offers 20 languages")
	}
	for _, l := range languages {
		if countryFlag(l.flag).Size().X == 0 {
			t.Errorf("%s has no flag", l.code)
		}
	}
}

// A missing character means that scripts/assets.py has to run again.
func TestFontsCoverEveryLocale(t *testing.T) {
	th, err := newTheme()
	if err != nil {
		t.Fatal(err)
	}
	covered := func(face font.Typeface, weight font.Weight, l language, s string) bool {
		th.Shaper.LayoutString(text.Parameters{
			Font: font.Font{Typeface: face, Weight: weight}, PxPerEm: fixed.I(24), MaxWidth: 1 << 20,
			Locale: system.Locale{Language: l.code},
		}, s)
		for {
			g, ok := th.Shaper.NextGlyph()
			if !ok {
				return true
			}
			// The upper bits of an ID are the face; glyph 0 is the box for a missing character.
			if gid := uint32(g.ID); gid == 0 && g.Runes > 0 && g.Advance > 0 {
				return false
			}
		}
	}
	for _, l := range languages {
		translated, err := readLocale(l.code)
		if err != nil {
			t.Fatal(err)
		}
		characters := map[rune]bool{}
		values := append(slices.Collect(maps.Values(translated)), l.name)
		for _, value := range slices.AppendSeq(values, maps.Values(country.In(l.code))) {
			for _, r := range value {
				characters[r] = true
			}
		}
		for r := range characters {
			if !unicode.IsGraphic(r) || unicode.IsSpace(r) || unicode.IsMark(r) {
				continue
			}
			for _, weight := range []font.Weight{font.Normal, font.Bold} {
				if !covered(typefaces(overpass, l.code), weight, l, string(r)) {
					t.Errorf("%s: no glyph for %q", l.code, r)
				}
			}
		}
	}
	if covered(typefaces(overpass, "en"), font.Normal, languages[0], "\U0001F9FF") {
		t.Fatal("this test cannot recognize a missing glyph")
	}
}

func TestDeviceLanguage(t *testing.T) {
	for locale, want := range map[string]string{
		"ru-RU": "ru", "pt_BR.UTF-8": "pt", "zh-Hans-CN": "zh", "in_ID": "id", "xx": "en", "C": "en",
	} {
		if got := deviceLanguage(locale); got != want {
			t.Errorf("deviceLanguage(%q) = %q, want %q", locale, got, want)
		}
	}
}
