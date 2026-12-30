package gui

import (
	"context"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"gioui.org/io/key"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/widget"

	"github.com/honorens/tunvi/internal/invite"
	"github.com/honorens/tunvi/internal/nearby"
)

// codeEntry takes the digits that another device shows. There is one field for
// both kinds: a short code is looked up in the local network after a moment
// without typing, and the steps of a long one are checked one by one.
type codeEntry struct {
	field     field
	digits    string // in the field, without spaces
	focused   bool
	searchAt  time.Time
	cancel    context.CancelFunc // while searching
	failed    bool
	again     widget.Clickable
	reader    invite.DigitReader
	searching bool
}

const (
	typingPause          = 700 * time.Millisecond
	shortCodePlaceholder = "000 000" // the first digits may be of either kind
)

func (a *App) openCode() {
	a.show(screenCode)
	f := newField("Digits", shortCodePlaceholder, "Enter the digits from the other device.", key.HintTelephone)
	f.large = true
	a.code = codeEntry{field: f}
	if a.opts.DigitKeyboard != nil {
		a.opts.DigitKeyboard(true)
	}
}

func (a *App) clearCode() {
	a.stopSearch()
	a.code = codeEntry{}
	if a.opts.DigitKeyboard != nil {
		a.opts.DigitKeyboard(false)
	}
}

func (a *App) stopSearch() {
	c := &a.code
	if c.cancel != nil {
		c.cancel()
	}
	c.cancel, c.searching, c.failed, c.searchAt = nil, false, false, time.Time{}
}

func (a *App) updateCode(gtx layout.Context) {
	c := &a.code
	if !c.focused {
		c.focused = true
		gtx.Execute(key.FocusCmd{Tag: &c.field.Editor})
		gtx.Execute(key.SoftKeyboardCmd{Show: true})
	}
	submitted := a.updateInput(gtx, &c.field)
	if digits := c.normalize(); digits != c.digits {
		a.stopSearch()
		c.digits, c.field.problem = digits, ""
		switch done, _ := c.reader.Progress(); {
		case len(digits) == invite.StepDigits:
			a.addStep(digits)
			return
		case done == 0 && len(digits) == nearby.CodeDigits && a.opts.ReceiveNearby != nil:
			c.searchAt = gtx.Now.Add(typingPause)
		}
	}
	if (submitted || c.again.Clicked(gtx)) && !c.searching &&
		len(c.digits) == nearby.CodeDigits && a.opts.ReceiveNearby != nil {
		a.search(c.digits)
	}
	if !c.searchAt.IsZero() {
		if gtx.Now.Before(c.searchAt) {
			gtx.Execute(op.InvalidateCmd{At: c.searchAt})
		} else {
			a.search(c.digits)
		}
	}
}

// normalize groups the digits in the field and returns them. It accepts the
// digits of every script that the app is translated into.
func (c *codeEntry) normalize() string {
	text := c.field.Text()
	caret, _ := c.field.Selection()
	var digits []byte
	before, index := 0, 0
	for _, r := range text {
		if d, ok := digit(r); ok && len(digits) < invite.StepDigits {
			digits = append(digits, d)
			if index < caret {
				before++
			}
		}
		index++
	}
	if grouped := groupDigits(string(digits)); grouped != text {
		c.field.SetText(grouped)
		position := utf8.RuneCountInString(groupDigits(string(digits[:before])))
		c.field.SetCaret(position, position)
	}
	return string(digits)
}

func digit(r rune) (byte, bool) {
	// ASCII, Arabic, Persian and Urdu, Hindi, Bengali, Thai, and full width.
	for _, zero := range []rune{'0', '\u0660', '\u06f0', '\u0966', '\u09e6', '\u0e50', '\uff10'} {
		if r >= zero && r <= zero+9 {
			return byte('0' + r - zero), true
		}
	}
	return 0, false
}

func (a *App) addStep(digits string) {
	c := &a.code
	if c.reader.Add(digits) != nil {
		c.field.problem = "Check these digits and correct them."
		return
	}
	c.field.SetText("")
	c.field.placeholder = groupDigits(strings.Repeat("0", invite.StepDigits))
	c.digits = ""
	if !c.reader.Complete() {
		return
	}
	p, err := c.reader.Profile()
	if err != nil {
		c.reader = invite.DigitReader{}
		c.field.placeholder = shortCodePlaceholder
		c.field.problem = "These digits did not work. Start again from the first ones."
		return
	}
	a.acceptImport(p)
}

func (a *App) search(code string) {
	a.stopSearch()
	ctx, cancel := context.WithCancel(context.Background())
	c := &a.code
	c.cancel, c.searching, c.field.problem = cancel, true, ""
	go func() {
		p, err := a.opts.ReceiveNearby(ctx, code)
		a.post(ctx, independentJob, func() {
			if ctx.Err() != nil {
				return
			}
			a.stopSearch()
			if err == nil && a.acceptImport(p) {
				return
			}
			c.failed = true
			switch {
			case errors.Is(err, nearby.ErrCode):
				c.field.problem = "These digits are not right. Check them on the other device."
			case a.vpnBusy():
				c.field.problem = "Turn off the VPN and try again."
			default:
				c.field.problem = "The other device was not found. Connect both devices to the same Wi-Fi."
			}
		})
	}()
}

func (a *App) codeScreen() []layout.Widget {
	c := &a.code
	done, count := c.reader.Progress()
	text := "Enter the digits from the other device."
	if done > 0 {
		text = "Enter the next digits."
	}
	rows := []layout.Widget{strong(a.theme, a.tr(text)).Layout, a.fieldRow(&c.field)}
	switch {
	case c.searching:
		rows = append(rows, func(gtx layout.Context) layout.Dimensions {
			return layout.Flex{Alignment: layout.Middle, Gap: gtx.Dp(14)}.Layout(gtx,
				layout.Rigid(a.loader), layout.Flexed(1, hint(a.theme, a.tr("Searching for the other device…")).Layout))
		})
	case c.failed:
		rows = append(rows, a.controls(control{click: &c.again, name: "Try again", glyph: retryGlyph, text: true, primary: true}))
	case done > 0:
		// The step that is being typed, as the other device shows it.
		rows = append(rows, a.progressRow(done+1, count))
	}
	return rows
}
