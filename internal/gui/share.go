package gui

import (
	"context"
	"errors"
	"time"

	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/widget"
	"golang.org/x/exp/shiny/materialdesign/icons"

	"github.com/honorens/tunvi/internal/invite"
	"github.com/honorens/tunvi/internal/vpn/profile"
)

type shareAction uint8

const (
	shareIdle shareAction = iota
	sharePlaying
	shareSaving
)

type shareAudio struct {
	link, play, save widget.Clickable
	action           shareAction
	cancel           context.CancelFunc
	copied           time.Time
	problem          string
}

var (
	linkGlyph = vectorGlyph(icons.ContentLink)
	playGlyph = vectorGlyph(icons.AVPlayArrow)
	saveGlyph = vectorGlyph(icons.FileFileDownload)
)

func (a *App) shareProfile() profile.Profile {
	if a.screen == screenDone && a.result != nil {
		return parsedProfile(a.result.Link)
	}
	if a.screen == screenExternal && a.vpn.selected != nil {
		return a.vpn.selected.profile
	}
	return profile.Profile{}
}

func (a *App) clearShare() {
	a.stopShareAudio()
	a.export.copied = time.Time{}
}

func (a *App) stopShareAudio() {
	s := &a.export
	if s.cancel != nil {
		s.cancel()
	}
	s.cancel, s.action, s.problem = nil, shareIdle, ""
}

func (a *App) updateShare(gtx layout.Context) {
	s := &a.export
	link, play, save := s.link.Clicked(gtx), s.play.Clicked(gtx), s.save.Clicked(gtx)
	if !link && !play && !save {
		return
	}
	p := a.shareProfile()
	if !p.IsValid() {
		return
	}
	switch {
	case link:
		if url := invite.Link(p); url != "" {
			// Keep separate feedback for the external-client (raw) copy.
			rawCopied := a.copiedAt
			a.copy(gtx, url)
			s.copied, a.copiedAt = gtx.Now, rawCopied
		}
	case play && s.action == sharePlaying:
		a.stopShareAudio()
	case s.action != shareIdle:
	case play && a.opts.PlayAudio != nil:
		a.runShareAudio(p, sharePlaying, a.opts.PlayAudio, "Could not play the sound.")
	case save && a.opts.SaveAudio != nil:
		a.runShareAudio(p, shareSaving, a.opts.SaveAudio, "Could not save the sound.")
	}
}

func (a *App) runShareAudio(p profile.Profile, action shareAction, send func(context.Context, []byte) error, problem string) {
	ctx, cancel := context.WithCancel(context.Background())
	s := &a.export
	s.action, s.cancel, s.problem = action, cancel, ""
	go func() {
		wav, err := invite.WAV(p)
		if err == nil && ctx.Err() == nil {
			err = send(ctx, wav)
		}
		a.post(ctx, independentJob, func() {
			if ctx.Err() != nil {
				return
			}
			a.stopShareAudio()
			if err != nil && !errors.Is(err, context.Canceled) {
				s.problem = problem
			}
		})
	}()
}

func (a *App) shareControls(gtx layout.Context) []control {
	s := &a.export
	inviteLink := control{click: &s.link, name: "Copy invitation link", glyph: linkGlyph}
	if until := s.copied.Add(copiedFor); gtx.Now.Before(until) {
		inviteLink.name, inviteLink.glyph, inviteLink.selected = "Copied", checkGlyph, true
		gtx.Execute(op.InvalidateCmd{At: until})
	}
	items := []control{inviteLink}
	if a.opts.PlayAudio != nil {
		c := control{click: &s.play, name: "Play connection sound", glyph: playGlyph}
		switch s.action {
		case sharePlaying:
			c.name, c.glyph, c.selected = "Stop sound", stopGlyph, true
		case shareSaving:
			c.click = nil
		}
		items = append(items, c)
	}
	if a.opts.SaveAudio != nil {
		c := control{click: &s.save, name: "Save connection sound", glyph: saveGlyph}
		c.selected = s.action == shareSaving
		if s.action != shareIdle {
			c.click = nil
		}
		items = append(items, c)
	}
	return items
}
