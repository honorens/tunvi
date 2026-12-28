package gui

import (
	"image"
	"time"

	"gioui.org/io/event"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/widget"
)

const tooltipDelay = 450 * time.Millisecond

// tooltip names the control under a mouse. Like a native one it appears next
// to the cursor after a pause, and goes away with a click.
type tooltip struct {
	over    *widget.Clickable
	name    string
	since   time.Time
	pressed bool
	seen    bool // the control was laid out and hovered in this frame
	cursor  image.Point
	mouse   bool
}

func (t *tooltip) hover(gtx layout.Context, click *widget.Clickable, name string) {
	if !click.Hovered() {
		return
	}
	if t.over != click {
		t.over, t.since, t.pressed = click, gtx.Now, false
	}
	t.pressed = t.pressed || click.Pressed()
	t.name, t.seen = name, true
}

func (t *tooltip) update(gtx layout.Context) {
	t.seen = false
	for {
		e, ok := gtx.Event(pointer.Filter{Target: t, Kinds: pointer.Move | pointer.Enter | pointer.Press})
		if !ok {
			return
		}
		if e, ok := e.(pointer.Event); ok {
			t.cursor, t.mouse = e.Position.Round(), e.Source == pointer.Mouse
		}
	}
}

// active reports whether to highlight a control. After a tap Gio still counts
// the finger as hovering, which would leave the button lit.
func (a *App) active(gtx layout.Context, click *widget.Clickable) bool {
	return click.Pressed() || click.Hovered() && a.tooltip.mouse || gtx.Focused(click)
}

// drawTooltip comes last, on top of everything.
func (a *App) drawTooltip(gtx layout.Context) {
	t := &a.tooltip
	pass := pointer.PassOp{}.Push(gtx.Ops)
	event.Op(gtx.Ops, t)
	pass.Pop()
	if !t.seen {
		t.over = nil
		return
	}
	if !t.mouse || t.pressed || t.name == "" {
		return
	}
	if wait := t.since.Add(tooltipDelay); gtx.Now.Before(wait) {
		gtx.Execute(op.InvalidateCmd{At: wait})
		return
	}
	window, p := gtx.Constraints.Max, colors(a.theme)
	gtx.Constraints = layout.Constraints{Max: image.Pt(min(gtx.Dp(280), window.X), window.Y)}
	l := label(a.theme, 13, t.name)
	l.Color = p.bg
	record := op.Record(gtx.Ops)
	size := layout.Inset{Top: 6, Bottom: 6, Left: 10, Right: 10}.Layout(gtx, l.Layout).Size
	text := record.Stop()
	at := t.cursor.Add(image.Pt(gtx.Dp(10), gtx.Dp(20)))
	if at.Y+size.Y > window.Y {
		at.Y = t.cursor.Y - size.Y - gtx.Dp(8)
	}
	at.X = max(0, min(at.X, window.X-size.X-gtx.Dp(4)))
	defer op.Offset(at).Push(gtx.Ops).Pop()
	defer clip.UniformRRect(image.Rectangle{Max: size}, gtx.Dp(8)).Push(gtx.Ops).Pop()
	rounded(gtx, size, 8, p.ink)
	text.Add(gtx.Ops)
}
