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

// Use a separate hit target rather than Clickable.Hovered. A button can keep
// its last hover state if it stops receiving events while a sheet covers it.
// The tooltip target is registered only when that button is interactive.
type tooltipTarget struct{ control *widget.Clickable }

func (t *tooltip) hover(gtx layout.Context, click *widget.Clickable, name string) {
	target := tooltipTarget{click}
	pass := pointer.PassOp{}.Push(gtx.Ops)
	event.Op(gtx.Ops, target)
	pass.Pop()

	for {
		e, ok := gtx.Event(pointer.Filter{
			Target: target, Kinds: pointer.Enter | pointer.Move | pointer.Leave | pointer.Press | pointer.Cancel,
		})
		if !ok {
			break
		}
		p := e.(pointer.Event)
		switch p.Kind {
		case pointer.Enter, pointer.Move:
			if p.Source == pointer.Mouse && t.over != click {
				t.over, t.since, t.pressed, t.seen = click, gtx.Now, false, false
			}
		case pointer.Leave, pointer.Cancel:
			if t.over == click {
				t.clear()
			}
		case pointer.Press:
			if t.over == click {
				t.pressed = true
			}
		}
	}
	if t.over == click {
		t.name, t.seen = name, true
	}
}

func (t *tooltip) clear() {
	t.over, t.name, t.seen, t.pressed = nil, "", false, false
}

func (t *tooltip) update(gtx layout.Context) {
	t.seen = false
	for {
		e, ok := gtx.Event(pointer.Filter{Target: t, Kinds: pointer.Move | pointer.Enter | pointer.Press | pointer.Leave | pointer.Cancel})
		if !ok {
			return
		}
		p := e.(pointer.Event)
		if p.Kind == pointer.Leave || p.Kind == pointer.Cancel {
			t.mouse = false
			t.clear()
		} else {
			t.cursor, t.mouse = p.Position.Round(), p.Source == pointer.Mouse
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
		t.clear()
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
