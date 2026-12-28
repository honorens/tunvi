// Package gui is the graphical VPN client and installer. It looks like a drive through a road tunnel:
// sodium lamps on asphalt, highway lettering, and a green exit at the end.
package gui

import (
	"embed"
	"fmt"
	"image/color"
	"strings"
	"unicode"

	"gioui.org/font"
	"gioui.org/font/gofont"
	"gioui.org/font/opentype"
	"gioui.org/text"
	"gioui.org/unit"
	"gioui.org/widget"
	"gioui.org/widget/material"
	"golang.org/x/image/font/gofont/gobold"
)

var (
	asphalt = rgb(0x14181b)
	surface = rgb(0x20262a)
	outline = rgb(0x46515a)
	chalk   = rgb(0xf4f1e8)
	muted   = rgb(0xa9b2b8)
	sodium  = rgb(0xffb02e)
	exit    = rgb(0x12805a)
	exitLit = rgb(0x4fe0a6)
	alarm   = rgb(0xff6b57)
	white   = rgb(0xffffff)
)

// Background is the color around the content, for system bars.
var Background = asphalt

type uiColors struct {
	bg, surface, outline, ink, muted     color.NRGBA
	accent, accentInk, onAccent, success color.NRGBA
	successInk, danger                   color.NRGBA
}

var darkColors = uiColors{
	bg: asphalt, surface: surface, outline: outline, ink: chalk, muted: muted,
	accent: sodium, accentInk: sodium, onAccent: asphalt,
	success: exitLit, successInk: exitLit, danger: alarm,
}

var lightColors = uiColors{
	bg: rgb(0xf3ede2), surface: rgb(0xfffaf2), outline: rgb(0x9c9185),
	ink: rgb(0x262219), muted: rgb(0x574f42),
	accent: rgb(0xffbf55), accentInk: rgb(0x754500), onAccent: rgb(0x2a2112),
	success: rgb(0x8de5bd), successInk: rgb(0x0b664a), danger: rgb(0xa52c22),
}

func colors(th *material.Theme) uiColors {
	if th.Palette.Bg == lightColors.bg {
		return lightColors
	}
	return darkColors
}

func applyTheme(th *material.Theme, mode string) {
	p := darkColors
	if mode == themeLight {
		p = lightColors
	}
	th.Palette = material.Palette{Bg: p.bg, Fg: p.ink, ContrastBg: p.accent, ContrastFg: p.onAccent}
}

const mono font.Typeface = "Overpass Mono"
const cyrillic font.Typeface = "Go Cyrillic"

//go:embed fonts/*.otf
var fontFiles embed.FS

func newTheme() (*material.Theme, error) {
	var faces []font.FontFace
	for _, f := range []struct {
		file string
		font font.Font
	}{
		{"overpass-regular", font.Font{Typeface: "Overpass"}},
		{"overpass-bold", font.Font{Typeface: "Overpass", Weight: font.Bold}},
		{"overpass-extrabold", font.Font{Typeface: "Overpass", Weight: font.ExtraBold}},
		{"overpass-mono-regular", font.Font{Typeface: mono}},
	} {
		data, err := fontFiles.ReadFile("fonts/" + f.file + ".otf")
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
	// Overpass's bundled subset is Latin. Use Go fonts explicitly for Cyrillic,
	// rather than relying on Gio's weight-specific fallback or system fonts.
	regular := gofont.Regular()[0]
	regular.Font.Typeface = cyrillic
	bold, err := opentype.Parse(gobold.TTF)
	if err != nil {
		return nil, fmt.Errorf("font Go Bold: %w", err)
	}
	faces = append(faces, regular, font.FontFace{Font: font.Font{Typeface: cyrillic, Weight: font.Bold}, Face: bold})
	// Only bundled fonts: the app looks the same everywhere, whatever is installed.
	th.Shaper = text.NewShaper(text.NoSystemFonts(), text.WithCollection(faces))
	th.Face = "Overpass"
	applyTheme(th, themeDark)
	return th, nil
}

func hasCyrillic(s string) bool {
	return strings.ContainsFunc(s, func(r rune) bool { return unicode.Is(unicode.Cyrillic, r) })
}

func label(th *material.Theme, size unit.Sp, s string) material.LabelStyle {
	l := material.Label(th, size, s)
	if hasCyrillic(s) {
		l.Font.Typeface = cyrillic
	}
	return l
}

func title(th *material.Theme, s string) material.LabelStyle {
	l := label(th, 30, s)
	l.Font.Weight = font.ExtraBold
	l.LineHeightScale = 1.1
	return l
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
	if l.Font.Typeface != cyrillic {
		l.Font.Typeface = mono
	}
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
