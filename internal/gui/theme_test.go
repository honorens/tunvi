package gui

import (
	"image/color"
	"testing"
)

func TestDarkButtonsOnlyOutlineKeyboardFocus(t *testing.T) {
	for _, line := range []color.NRGBA{darkColors.outline, alpha(darkColors.ink, 60), darkColors.ink, darkColors.accent} {
		if got := darkColors.buttonOutline(line, false); got.A != 0 {
			t.Errorf("dark button has an outline without focus: %v", got)
		}
		if got := darkColors.buttonOutline(line, true); got != darkColors.accentInk {
			t.Errorf("dark button lost its keyboard focus accent: %v", got)
		}
	}
	for _, focused := range []bool{false, true} {
		if got := lightColors.buttonOutline(lightColors.outline, focused); got != lightColors.outline {
			t.Errorf("light button outline changed: %v", got)
		}
	}
}
