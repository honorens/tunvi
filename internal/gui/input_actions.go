package gui

import (
	"image"
	"image/color"
	"io"
	"strings"
	"unicode/utf8"

	"gioui.org/io/clipboard"
	"gioui.org/io/pointer"
	"gioui.org/io/semantic"
	"gioui.org/io/transfer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/widget"
	"gioui.org/widget/material"
	"golang.org/x/exp/shiny/materialdesign/icons"
)

const fieldClipboardLimit = 64 << 10
const clipboardText = "application/text"

// The tag is unique to this paste action, not just the editor. A delayed
// clipboard response cannot populate a field after navigating away.
type pasteRequest byte // A zero-size allocation would not guarantee unique pointers.

func (f *field) updateInput(gtx layout.Context) (submitted bool) {
	for {
		e, ok := f.Editor.Update(gtx)
		if !ok {
			break
		}
		switch e.(type) {
		case widget.ChangeEvent:
			f.problem = ""
		case widget.SubmitEvent:
			submitted = true
		}
	}
	if f.pasteTag != nil {
		if e, ok := gtx.Event(transfer.TargetFilter{Target: f.pasteTag, Type: clipboardText}); ok {
			if data, ok := e.(transfer.DataEvent); ok {
				f.pasteTag = nil
				f.applyPaste(data.Open())
			}
		}
	}
	if f.paste.Clicked(gtx) {
		f.pasteTag = new(pasteRequest)
		gtx.Execute(clipboard.ReadCmd{Tag: f.pasteTag})
	}
	return submitted
}

func (f *field) applyPaste(r io.ReadCloser) {
	defer r.Close()
	limit := f.pasteLimit
	if limit == 0 {
		limit = fieldClipboardLimit
	}
	data, err := io.ReadAll(io.LimitReader(r, int64(limit)+1))
	defer clear(data)
	switch {
	case err != nil || !utf8.Valid(data):
		f.problem = "The clipboard does not contain readable text."
	case len(data) == 0:
		f.problem = "The clipboard is empty."
	case len(data) > limit:
		f.problem = "The clipboard text is too long for this field."
	default:
		value := string(data)
		if f.SingleLine {
			value = strings.TrimRight(value, "\r\n")
			if strings.ContainsAny(value, "\r\n") {
				f.problem = "Paste one line of text into this field."
				return
			}
		}
		f.SetText(value)
		f.problem = ""
	}
}

type inputGlyph func(layout.Context, color.NRGBA) layout.Dimensions

func inputIcon(gtx layout.Context, th *material.Theme, click *widget.Clickable, name string, glyph inputGlyph) layout.Dimensions {
	return click.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		size := gtx.Constraints.Constrain(image.Pt(gtx.Dp(48), gtx.Dp(48)))
		gtx.Constraints = layout.Exact(size)
		semantic.Button.Add(gtx.Ops)
		semantic.LabelOp(name).Add(gtx.Ops)
		pointer.CursorPointer.Add(gtx.Ops)
		p := colors(th)
		ink := p.muted
		if click.Hovered() || click.Pressed() || gtx.Focused(click) {
			ink = p.accentInk
			inset := gtx.Dp(5)
			offset := op.Offset(image.Pt(inset, inset)).Push(gtx.Ops)
			rounded(gtx, size.Sub(image.Pt(2*inset, 2*inset)), corner, alpha(p.accentInk, 0x18))
			offset.Pop()
		}
		if !gtx.Enabled() {
			ink = alpha(p.muted, 0x60)
		}
		return layout.Center.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			side := min(gtx.Dp(21), size.X, size.Y)
			gtx.Constraints = layout.Exact(image.Pt(side, side))
			return glyph(gtx, ink)
		})
	})
}

func vectorGlyph(data []byte) inputGlyph {
	icon, err := widget.NewIcon(data)
	if err != nil {
		panic("invalid bundled input icon")
	}
	return icon.Layout
}

var pasteGlyph = vectorGlyph(icons.ContentContentPaste)

func qrGlyph(gtx layout.Context, c color.NRGBA) layout.Dimensions {
	// A QR pictogram, not an encoded profile.
	const cells = "###.###" +
		"#.#.#.#" +
		"###.###" +
		"......." +
		"###.#.#" +
		"#.#..#." +
		"###.#.#"
	size := gtx.Constraints.Max
	for i := range len(cells) {
		if cells[i] != '#' {
			continue
		}
		x, y := i%7, i/7
		rect := image.Rect(x*size.X/7, y*size.Y/7, (x+1)*size.X/7, (y+1)*size.Y/7)
		paint.FillShape(gtx.Ops, c, clip.Rect(rect).Op())
	}
	return layout.Dimensions{Size: size}
}
