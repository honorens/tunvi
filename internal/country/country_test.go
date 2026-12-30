package country

import (
	"strings"
	"testing"
)

func TestParse(t *testing.T) {
	for name, want := range map[string]Place{
		"NL": {"NL", 0}, "nl": {"NL", 0}, "NL-2": {"NL", 2}, "NL 2": {"NL", 2}, "NL #12": {"NL", 12},
		"Netherlands": {"NL", 0}, " netherlands-3 ": {"NL", 3}, "South  Korea 2": {"KR", 2},
		"Нидерланды": {"NL", 0}, "日本-1": {"JP", 1}, "USA-4": {"US", 4}, "UK": {"GB", 0},
		"🇳🇱": {"NL", 0}, "🇳🇱 Netherlands 2": {"NL", 2}, "🇩🇪-7": {"DE", 7},
		"Guinea-Bissau": {"GW", 0}, "Guinea-Bissau-2": {"GW", 2},
	} {
		if got, ok := Parse(name); !ok || got != want {
			t.Errorf("Parse(%q) = %v, %v, want %v", name, got, ok, want)
		}
	}
	for _, name := range []string{
		"", "-2", "2", "NL2", "NL-0", "NL-1000", "NL-99999999999999999999", "NL-2-3", "XX", "ZZ-1", "Home", "tunvi-vpn.example.com",
		"tunvi-203-0-113-7.sslip.io", "🇩🇪 Netherlands", "Netherlands office",
	} {
		if got, ok := Parse(name); ok {
			t.Errorf("Parse(%q) = %v, want no country", name, got)
		}
	}
}

func TestEveryCountryIsComplete(t *testing.T) {
	english := names("en")
	if len(english) < 200 {
		t.Fatalf("only %d countries", len(english))
	}
	entries, err := files.ReadDir("names")
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		language := strings.TrimSuffix(entry.Name(), ".json")
		translated := In(language)
		for code := range english {
			if strings.TrimSpace(translated[code]) == "" {
				t.Errorf("%s has no name in %s", code, language)
			}
			if place, ok := Parse(translated[code] + "-2"); !ok || place != (Place{code, 2}) {
				t.Errorf("%s: %q leads to %v", language, translated[code], place)
			}
		}
	}
	for code := range english {
		if img, err := Flag(code); err != nil || img.Bounds().Dx() != 96 || img.Bounds().Dy() != 96 {
			t.Errorf("flag of %s: %v", code, err)
		}
	}
	if _, err := Flag("../names/en"); err == nil {
		t.Error("a flag outside of its directory")
	}
	if In("xx").Name("NL") != "Netherlands" || In("ru").Name("QQ") != "QQ" {
		t.Error("no fallback for unknown languages and codes")
	}
}
