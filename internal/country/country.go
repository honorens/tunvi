// Package country recognizes the country in the name of a server and has its
// flag and its name in every language of the app.
//
// A name is a country followed by an optional number that tells the servers of
// one country apart: "NL", "NL-2", "Netherlands", "South Korea 3". The country
// is an ISO 3166 code or a name in one of the languages of the app. A flag
// emoji in front of it, as in many server lists, is accepted as well.
package country

import (
	"bytes"
	"embed"
	"encoding/json"
	"errors"
	"image"
	"image/png"
	"strconv"
	"strings"
	"sync"
	"unicode"
)

//go:embed names/*.json flags/*.png
var files embed.FS

const maxNumber = 999

// Place is what the name of a server says about its location.
type Place struct {
	Code   string // ISO 3166-1 alpha-2, in capital letters
	Number int    // 0 without a number
}

// names are the countries of a language by code.
func names(language string) map[string]string {
	data, err := files.ReadFile("names/" + language + ".json")
	if err != nil {
		return nil
	}
	var result map[string]string
	if json.Unmarshal(data, &result) != nil {
		return nil
	}
	return result
}

// codes finds a country by its folded name or code.
var codes = sync.OnceValue(func() map[string]string {
	entries, err := files.ReadDir("names")
	if err != nil {
		panic("missing bundled country names")
	}
	result := map[string]string{}
	for _, entry := range entries {
		for code, name := range names(strings.TrimSuffix(entry.Name(), ".json")) {
			result[fold(name)] = code
		}
	}
	// A code always wins over a name that looks the same.
	for code := range names("en") {
		result[fold(code)] = code
	}
	// Common names that differ from the official ones.
	for name, code := range map[string]string{"usa": "US", "uk": "GB", "england": "GB", "uae": "AE", "holland": "NL", "turkey": "TR"} {
		result[name] = code
	}
	return result
})

func fold(name string) string { return strings.Join(strings.Fields(strings.ToLower(name)), " ") }

// Parse reports false if the name does not follow the template. Such a name is
// shown as it is.
func Parse(name string) (Place, bool) {
	name, flag := cutFlag(strings.TrimSpace(name))
	base := strings.TrimRightFunc(name, func(r rune) bool { return r >= '0' && r <= '9' })
	number := 0
	if digits := name[len(base):]; digits != "" {
		var err error
		if number, err = strconv.Atoi(digits); err != nil || number < 1 || number > maxNumber {
			return Place{}, false
		}
		separated := strings.TrimRight(base, " -_#")
		if separated == base && base != "" {
			return Place{}, false // "NL2" may be anything
		}
		base = separated
	}
	if base == "" && flag != "" {
		return Place{Code: flag, Number: number}, true
	}
	code := codes()[fold(base)]
	if code == "" || flag != "" && flag != code {
		return Place{}, false
	}
	return Place{Code: code, Number: number}, true
}

// cutFlag removes a leading flag emoji, which is a code in regional indicators.
func cutFlag(name string) (rest, code string) {
	const first = '\U0001F1E6'
	runes := []rune(name)
	if len(runes) < 2 || runes[0] < first || runes[0] > first+25 || runes[1] < first || runes[1] > first+25 {
		return name, ""
	}
	code = codes()[strings.ToLower(string([]rune{'A' + runes[0] - first, 'A' + runes[1] - first}))]
	if code == "" {
		return name, ""
	}
	return strings.TrimLeftFunc(string(runes[2:]), unicode.IsSpace), code
}

// Namer translates codes into one language.
type Namer map[string]string

// In returns the names in a language, or the English ones.
func In(language string) Namer {
	if n := names(language); n != nil {
		return n
	}
	return names("en")
}

// Name of a country, or its code if it is unknown.
func (n Namer) Name(code string) string {
	if name := n[code]; name != "" {
		return name
	}
	return code
}

// Flag decodes the round flag of a country.
func Flag(code string) (image.Image, error) {
	data, err := files.ReadFile("flags/" + strings.ToLower(code) + ".png")
	if err != nil {
		return nil, errors.New("unknown country: " + code)
	}
	return png.Decode(bytes.NewReader(data))
}
