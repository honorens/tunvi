package gui

import (
	"context"
	"image"
	"image/color"
	"io"
	"slices"
	"strings"
	"unicode/utf8"

	"gioui.org/io/clipboard"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/io/semantic"
	"gioui.org/io/transfer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/widget"
	"golang.org/x/exp/shiny/materialdesign/icons"
)

const fieldClipboardLimit = 64 << 10
const clipboardText = "application/text"

// The tag is unique to this paste action, not just the editor. A delayed
// clipboard response cannot populate a field after navigating away.
type pasteRequest byte // A zero-size allocation would not guarantee unique pointers.

func (a *App) updateInput(gtx layout.Context, f *field) (submitted bool) {
	paste := f.paste.Clicked(gtx)
	if a.opts.ReadClipboard != nil {
		// The editor would ask Gio for the clipboard.
		if e, ok := gtx.Event(key.Filter{Focus: &f.Editor, Name: "V", Required: key.ModShortcut}); ok {
			if k, ok := e.(key.Event); ok && k.State == key.Press {
				paste = true
			}
		}
	}
	for {
		e, ok := f.Update(gtx)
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
	if paste {
		tag := new(pasteRequest)
		f.pasteTag = tag
		a.readClipboard(gtx, tag, func(text string) {
			if f.pasteTag == tag {
				f.pasteTag = nil
				f.applyPaste(io.NopCloser(strings.NewReader(text)))
			}
		})
	}
	return submitted
}

// readClipboard sends the text to tag as a transfer event or, on hosts with
// their own reader, to receive.
func (a *App) readClipboard(gtx layout.Context, tag *pasteRequest, receive func(string)) {
	read := a.opts.ReadClipboard
	if read == nil {
		gtx.Execute(clipboard.ReadCmd{Tag: tag})
		return
	}
	go func() {
		text, err := read(context.Background())
		if err != nil {
			text = "" // the same as an empty clipboard
		}
		a.post(context.Background(), independentJob, func() { receive(text) })
	}()
}

func (f *field) applyPaste(r io.ReadCloser) {
	limit := f.pasteLimit
	if limit == 0 {
		limit = fieldClipboardLimit
	}
	value, problem := readPaste(r, limit, f.SingleLine)
	f.problem = problem
	if problem == "" {
		f.SetText(value)
	}
}

func readPaste(r io.ReadCloser, limit int, singleLine bool) (string, string) {
	defer r.Close()
	data, err := io.ReadAll(io.LimitReader(r, int64(limit)+1))
	defer clear(data)
	switch {
	case err != nil || !utf8.Valid(data):
		return "", "The clipboard does not contain readable text."
	case len(data) == 0:
		return "", "The clipboard is empty."
	case len(data) > limit:
		return "", "The clipboard text is too long for this field."
	}
	value := string(data)
	if singleLine {
		value = strings.TrimRight(value, "\r\n")
		if strings.ContainsAny(value, "\r\n") {
			return "", "Paste one line of text into this field."
		}
	}
	return value, ""
}

type inputGlyph func(layout.Context, color.NRGBA) layout.Dimensions

// iconButton is a bare icon. The description is read aloud, the shorter name
// is shown while hovering.
func (a *App) iconButton(gtx layout.Context, click *widget.Clickable, description, name string, glyph inputGlyph) layout.Dimensions {
	return click.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		size := gtx.Constraints.Constrain(image.Pt(gtx.Dp(48), gtx.Dp(48)))
		gtx.Constraints = layout.Exact(size)
		semantic.Button.Add(gtx.Ops)
		semantic.LabelOp(description).Add(gtx.Ops)
		pointer.CursorPointer.Add(gtx.Ops)
		p := colors(a.theme)
		ink := p.muted
		if gtx.Enabled() {
			a.tooltip.hover(gtx, click, a.tr(name))
		} else {
			ink = alpha(p.muted, 0x60)
		}
		if a.active(gtx, click) {
			ink = p.accentInk
			inset := gtx.Dp(5)
			offset := op.Offset(image.Pt(inset, inset)).Push(gtx.Ops)
			rounded(gtx, size.Sub(image.Pt(2*inset, 2*inset)), corner, alpha(p.accentInk, 0x18))
			offset.Pop()
		}
		glyphAt(gtx, size.Div(2), min(gtx.Dp(21), size.X, size.Y), glyph, ink)
		return layout.Dimensions{Size: size}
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

// qrGlyph is three rounded finder marks, not an encoded profile. The holes
// stay transparent, so the same glyph works over the dial and on small tiles.
// Like an icon it is drawn once per size and color.
var qrGlyph = func() inputGlyph {
	type key struct {
		size  int
		color color.NRGBA
	}
	var drawn [4]struct {
		key   key
		image paint.ImageOp
	}
	next := 0
	return func(gtx layout.Context, c color.NRGBA) layout.Dimensions {
		k := key{gtx.Constraints.Max.X, c}
		if k.size < 1 {
			return layout.Dimensions{}
		}
		i := slices.IndexFunc(drawn[:], func(d struct {
			key   key
			image paint.ImageOp
		}) bool {
			return d.key == k
		})
		if i < 0 {
			i, next = next, (next+1)%len(drawn)
			drawn[i].key, drawn[i].image = k, bakeQR(k.size, c)
		}
		defer clip.Rect{Max: image.Pt(k.size, k.size)}.Push(gtx.Ops).Pop()
		drawn[i].image.Add(gtx.Ops)
		paint.PaintOp{}.Add(gtx.Ops)
		return layout.Dimensions{Size: image.Pt(k.size, k.size)}
	}
}()

func bakeQR(size int, c color.NRGBA) paint.ImageOp {
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	unit := float32(size) / 16
	// inside is the distance from a point to the edge of a rounded rectangle.
	inside := func(x, y float32, r [5]float32) float32 {
		dx := abs(x-r[0]-r[2]/2) - r[2]/2 + r[4]
		dy := abs(y-r[1]-r[3]/2) - r[3]/2 + r[4]
		return r[4] - hypot(max(dx, 0), max(dy, 0)) - min(max(dx, dy), 0)
	}
	for j := range size {
		for i := range size {
			x, y := (float32(i)+.5)/unit, (float32(j)+.5)/unit
			var cover float32
			for _, at := range [...][2]float32{{1, 1}, {10, 1}, {1, 10}} {
				edge := inside(x, y, [5]float32{at[0], at[1], 5, 5, 1})
				dot := inside(x, y, [5]float32{at[0] + 1.5, at[1] + 1.5, 2, 2, .5})
				cover = max(cover, coverage(.8-abs(edge), unit), coverage(dot, unit))
			}
			for _, r := range [...][5]float32{
				{9, 9, 2, 4, 0}, {11, 11, 2, 2, 0}, {13, 9, 3, 2, 0}, {9, 14, 2, 2, 0}, {13, 13, 3, 3, 1},
			} {
				cover = max(cover, coverage(inside(x, y, r), unit))
			}
			img.SetNRGBA(i, j, alpha(c, uint8(float32(c.A)*cover+.5)))
		}
	}
	return paint.NewImageOp(img)
}
