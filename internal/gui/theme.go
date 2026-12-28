// Package gui draws the Tunvi client and installer with Gio.
package gui

import (
	"cmp"
	"embed"
	"fmt"
	"image/color"
	"slices"
	"strings"

	"gioui.org/font"
	"gioui.org/font/opentype"
	"gioui.org/text"
	"gioui.org/unit"
	"gioui.org/widget"
	"gioui.org/widget/material"
)

var (
	asphalt = rgb(0x080e17)
	surface = rgb(0x141f2d)
	outline = rgb(0x344456)
	chalk   = rgb(0xf6f8fc)
	muted   = rgb(0xabbace)
	sodium  = rgb(0xffbc62)
	exitLit = rgb(0x62ebc4)
	alarm   = rgb(0xff806d)
	white   = rgb(0xffffff)
)

// Background is the color around the content, for system bars.
var Background = asphalt

type uiColors struct {
	light                                bool
	bg, surface, outline, ink, muted     color.NRGBA
	accent, accentInk, onAccent, success color.NRGBA
	successInk, danger, rib              color.NRGBA
}

var darkColors = uiColors{
	bg: asphalt, surface: surface, outline: outline, ink: chalk, muted: muted,
	accent: sodium, accentInk: sodium, onAccent: asphalt,
	success: exitLit, successInk: exitLit, danger: alarm, rib: alpha(asphalt, 85),
}

var lightColors = uiColors{
	light: true,
	bg:    rgb(0xe3eaf1), surface: rgb(0xf9fbff), outline: rgb(0xb9c7d3),
	ink: rgb(0x101d2f), muted: rgb(0x495d72),
	accent: rgb(0xffb757), accentInk: rgb(0x874506), onAccent: asphalt,
	success: rgb(0x5ae5c2), successInk: rgb(0x02654f), danger: rgb(0xae3123),
	rib: alpha(rgb(0x52687c), 48),
}

func colors(th *material.Theme) uiColors {
	if th.Palette.Bg == lightColors.bg {
		return lightColors
	}
	return darkColors
}

// Dark buttons use their fill for shape and interaction. Keep a separate,
// visible outline for keyboard focus without outlining mouse hover.
func (p uiColors) buttonOutline(lightLine color.NRGBA, focused bool) color.NRGBA {
	if p.light {
		return lightLine
	}
	if focused {
		return p.accentInk
	}
	return color.NRGBA{}
}

func applyTheme(th *material.Theme, mode string) {
	p := darkColors
	if mode == themeLight {
		p = lightColors
	}
	th.Palette = material.Palette{Bg: p.bg, Fg: p.ink, ContrastBg: p.accent, ContrastFg: p.onAccent}
}

const (
	overpass     font.Typeface = "Overpass"
	overpassMono font.Typeface = "Overpass Mono"
)

// fontFiles is made by scripts/assets.py, which also evens out the vertical
// metrics: centering a line box in a control centers its visible letters.
//
//go:embed fonts/*.ttf
var fontFiles embed.FS

var bundledFonts = []struct {
	file string
	font font.Font
}{
	{"overpass-regular", font.Font{Typeface: overpass}},
	{"overpass-bold", font.Font{Typeface: overpass, Weight: font.Bold}},
	{"overpass-mono", font.Font{Typeface: overpassMono}},
	{"noto-arabic", font.Font{Typeface: "Noto Arabic"}},
	{"noto-devanagari", font.Font{Typeface: "Noto Devanagari"}},
	{"noto-bengali", font.Font{Typeface: "Noto Bengali"}},
	{"noto-thai", font.Font{Typeface: "Noto Thai"}},
	{"noto-zh", font.Font{Typeface: "Noto zh"}},
	{"noto-ja", font.Font{Typeface: "Noto ja"}},
	{"noto-ko", font.Font{Typeface: "Noto ko"}},
}

// typefaces adds the scripts that Overpass lacks. Chinese and Japanese share
// code points but not letterforms, so the language decides which comes first.
func typefaces(first font.Typeface, lang string) font.Typeface {
	cjk := []string{"Noto zh", "Noto ja", "Noto ko"}
	slices.SortStableFunc(cjk, func(a, b string) int {
		return cmp.Compare(b2i(b == "Noto "+lang), b2i(a == "Noto "+lang))
	})
	return first + ", Noto Arabic, Noto Devanagari, Noto Bengali, Noto Thai, " +
		font.Typeface(strings.Join(cjk, ", "))
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

func newTheme() (*material.Theme, error) {
	var faces []font.FontFace
	for _, f := range bundledFonts {
		data, err := fontFiles.ReadFile("fonts/" + f.file + ".ttf")
		if err != nil {
			return nil, err
		}
		face, err := opentype.Parse(data)
		if err != nil {
			return nil, fmt.Errorf("font %s: %w", f.file, err)
		}
		faces = append(faces, font.FontFace{Font: f.font, Face: face})
	}
	th := material.NewTheme()
	// Only bundled fonts: the app looks the same everywhere, whatever is installed.
	th.Shaper = text.NewShaper(text.NoSystemFonts(), text.WithCollection(faces))
	th.Face = typefaces(overpass, sourceLanguage)
	applyTheme(th, themeDark)
	return th, nil
}

func label(th *material.Theme, size unit.Sp, s string) material.LabelStyle {
	return material.Label(th, size, s)
}

func body(th *material.Theme, s string) material.LabelStyle {
	l := label(th, 16, s)
	l.LineHeightScale = 1.35
	return l
}

func strong(th *material.Theme, s string) material.LabelStyle {
	l := body(th, s)
	l.Font.Weight = font.Bold
	return l
}

func hint(th *material.Theme, s string) material.LabelStyle {
	l := label(th, 14, s)
	l.Color = colors(th).muted
	l.LineHeightScale = 1.3
	return l
}

func code(th *material.Theme, s string, size unit.Sp) material.LabelStyle {
	l := label(th, size, s)
	l.Font.Typeface = overpassMono + ", " + l.Font.Typeface
	l.Color = colors(th).muted
	l.WrapPolicy = text.WrapGraphemes
	return l
}

func selectable(l material.LabelStyle, s *widget.Selectable) material.LabelStyle {
	l.State = s
	l.SelectionColor = alpha(sodium, 0x60)
	return l
}

func rgb(c uint32) color.NRGBA {
	return color.NRGBA{A: 0xff, R: uint8(c >> 16), G: uint8(c >> 8), B: uint8(c)}
}

func alpha(c color.NRGBA, a uint8) color.NRGBA { c.A = a; return c }

// mix blends from a (t=0) to b (t=1).
func mix(a, b color.NRGBA, t float32) color.NRGBA {
	t = min(max(t, 0), 1)
	f := func(x, y uint8) uint8 { return uint8(float32(x) + (float32(y)-float32(x))*t + 0.5) }
	return color.NRGBA{R: f(a.R, b.R), G: f(a.G, b.G), B: f(a.B, b.B), A: f(a.A, b.A)}
}
