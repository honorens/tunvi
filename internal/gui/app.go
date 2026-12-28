package gui

import (
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"io"
	"slices"
	"strings"
	"time"

	"gioui.org/io/clipboard"
	"gioui.org/io/key"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/paint"
	"gioui.org/unit"
	"gioui.org/widget"
	"gioui.org/widget/material"
	"github.com/skip2/go-qrcode"

	"github.com/honorens/tunvi/internal/clients"
	"github.com/honorens/tunvi/internal/deploy"
	"github.com/honorens/tunvi/internal/vpn"
	"github.com/honorens/tunvi/internal/vpn/profile"
)

// Backend does the work; *deploy.Installer in the real app.
type Backend interface {
	Inspect(context.Context, deploy.Request) (*deploy.Inspection, error)
	Install(context.Context, *deploy.Inspection, func(deploy.Progress)) (*deploy.Result, error)
}

// Options describe the device the app runs on.
type Options struct {
	Phone      bool               // no SSH keys on disk, and the VPN app is likely on this device
	Clients    []clients.App      // VPN apps to offer
	OpenURL    func(string) error // opens the browser or the app store; called from other goroutines
	Invalidate func()             // asks for a new frame; called from other goroutines
	Now        func() time.Time
	VPN        *vpn.Session // nil on builds without a native tunnel
	Vault      ProfileVault
	ScanFile   func(context.Context) (profile.Profile, error)
	ScanCamera func(context.Context) (profile.Profile, error)
	// Language is the device locale used when the preference is Automatic.
	// PreferencesPath stores only the app language and theme, never profiles.
	Language        string
	PreferencesPath string
}

type screen int

const (
	screenWelcome screen = iota
	screenForm
	screenConfirm
	screenWork
	screenDone
	screenProblem
	screenExternal
	screenOptions
	screenServerSettings
	screenImport
	screenServers
	screenPreferences
	screenHelp
)

const (
	maxLog         = 400 // lines
	independentJob = -1  // not canceled by installer navigation
	vaultTimeout   = 30 * time.Second
)

// App is the state of the window. All methods except post run on the event loop.
type App struct {
	backend Backend
	opts    Options
	theme   *material.Theme
	tunnel  tunnel
	updates chan func()
	prefs   preferences
	lang    string
	prefErr bool

	screen     screen
	cancel     context.CancelFunc
	job        int // number of the current job; results of older ones are ignored
	inspection *deploy.Inspection
	step       deploy.Step
	stepSince  time.Time
	log        []string
	result     *deploy.Result
	qr         paint.ImageOp
	problem    *deploy.Problem

	server, user, password, domain, key field
	newServer, existingServer           widget.Clickable
	more, serverSettings                widget.Clickable
	help, servers, settings             widget.Clickable
	formImport                          widget.Clickable
	languageChoices                     [3]widget.Clickable
	themeChoices                        [2]widget.Clickable
	reality, allowRU, replace           widget.Bool

	start, accept, back, stop, copyLink, copyLog, again, details widget.Clickable
	showDetails                                                  bool
	copiedAt                                                     time.Time
	linkText, fingerprint, logText                               widget.Selectable
	clients                                                      []widget.Clickable
	openByHand                                                   string // address that could not be opened
	list                                                         widget.List
	vpn                                                          vpnView
}

// New creates the app.
func New(backend Backend, opts Options) (*App, error) {
	th, err := newTheme()
	if err != nil {
		return nil, err
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	a := &App{backend: backend, opts: opts, theme: th, updates: make(chan func(), 64)}
	a.prefs, err = readPreferences(opts.PreferencesPath)
	a.prefErr = err != nil
	a.applyPreferences()
	if a.opts.Invalidate == nil {
		a.opts.Invalidate = func() {}
	}
	a.clients = make([]widget.Clickable, len(opts.Clients))
	a.list.Axis = layout.Vertical
	a.server = newField("Server address", "203.0.113.7", "Find it in your hosting account.", key.HintURL)
	a.password = newField("Password", "Server password", "", key.HintPassword)
	a.password.Mask = '•'
	if !opts.Phone {
		a.password.help = "Leave this empty if you log in with an SSH key from this computer."
	}
	a.domain = newField("Domain (optional)", "vpn.example.com", "Leave blank for a free domain.", key.HintURL)
	a.user = newField("User name", "root", "", key.HintText)
	a.key = newField("SSH key (optional)", "-----BEGIN OPENSSH PRIVATE KEY-----", "Paste a private key to log in without a password. If the key has a passphrase, enter it as the password.", key.HintText)
	a.key.SingleLine, a.key.Submit, a.key.mono = false, false, true
	a.vpn.link = newField("Server link", "vless://…", "Paste the link you received. Importing won't connect you.", key.HintPassword)
	// Retain one extra character so truncation can't make an oversized link valid.
	a.vpn.link.Mask, a.vpn.link.MaxLen = '•', profile.MaxLinkBytes+1
	a.vpn.link.pasteLimit = profile.MaxLinkBytes
	a.vpn.link.Submit = false
	return a, nil
}

// post runs f on the event loop, unless the job was replaced in the meantime.
func (a *App) post(ctx context.Context, job int, f func()) {
	select {
	case a.updates <- func() {
		if job == independentJob || job == a.job {
			f()
		}
	}:
		a.opts.Invalidate()
	case <-ctx.Done():
	}
}

func (a *App) begin() (context.Context, int) {
	if a.cancel != nil {
		a.cancel()
	}
	ctx, cancel := context.WithCancel(context.Background())
	a.cancel = cancel
	a.job++
	return ctx, a.job
}

func (a *App) show(s screen) {
	if a.screen != s {
		for _, f := range []*field{&a.server, &a.password, &a.domain, &a.user, &a.key, &a.vpn.link} {
			f.pasteTag = nil
		}
	}
	a.screen = s
	a.list.Position = layout.Position{}
}

func (a *App) request() deploy.Request {
	r := deploy.Request{
		Server:   a.server.Text(),
		User:     a.user.Text(),
		Password: a.password.Text(),
		Domain:   a.domain.Text(),
		Key:      []byte(strings.TrimSpace(a.key.Text())),
		NewLink:  a.replace.Value,
		AllowRU:  a.allowRU.Value,
	}
	if a.reality.Value {
		r.Mode = deploy.ModeReality
	}
	if len(r.Key) > 0 {
		r.Key = append(r.Key, '\n')
	}
	return r
}

func (a *App) submit() {
	r := a.request()
	a.server.problem, a.user.problem, a.domain.problem = "", "", ""
	if _, err := r.Normalize(); err != nil {
		if f, ok := errors.AsType[*deploy.FieldError](err); ok {
			switch f.Field {
			case "user":
				a.user.problem = f.Message
				a.show(screenOptions)
			case "domain":
				a.domain.problem = f.Message
			default:
				a.server.problem = f.Message
			}
			a.list.Position = layout.Position{}
			return
		}
	}
	ctx, job := a.begin()
	a.log, a.showDetails, a.result, a.inspection = nil, false, nil, nil
	a.setStep(deploy.StepConnect)
	a.show(screenWork)
	go func() {
		i, err := a.backend.Inspect(ctx, r)
		a.post(ctx, job, func() {
			if err != nil {
				a.fail(err)
				return
			}
			a.inspection = i
			if i.Known && i.DNS == nil {
				a.install()
				return
			}
			a.show(screenConfirm)
		})
	}()
}

func (a *App) install() {
	ctx, job := a.begin()
	i := a.inspection
	a.setStep(deploy.StepConnect)
	a.show(screenWork)
	go func() {
		res, err := a.backend.Install(ctx, i, func(p deploy.Progress) {
			a.post(ctx, job, func() {
				if p.Step != "" {
					a.setStep(p.Step)
					return
				}
				a.log = append(a.log, p.Log)
				if len(a.log) > maxLog {
					a.log = slices.Delete(a.log, 0, len(a.log)-maxLog)
				}
			})
		})
		a.post(ctx, job, func() {
			if err == nil {
				err = a.finish(res)
			}
			if err != nil {
				a.fail(err)
			}
		})
	}()
}

func (a *App) finish(res *deploy.Result) error {
	qr, err := profileQR(res.Link)
	if err != nil {
		return err
	}
	a.qr = qr
	a.result = res
	a.linkText.SetText(res.Link)
	// The secrets are not needed any more.
	a.password.SetText("")
	a.key.SetText("")
	a.replace.Value = false
	a.show(screenDone)
	return nil
}

func profileQR(link string) (paint.ImageOp, error) {
	code, err := qrcode.New(link, qrcode.Low)
	if err != nil {
		return paint.ImageOp{}, err
	}
	code.DisableBorder = true
	// One pixel per module; the GPU scales it without blurring.
	qr := paint.NewImageOp(code.Image(len(code.Bitmap())))
	qr.Filter = paint.FilterNearest
	return qr, nil
}

func (a *App) fail(err error) {
	a.problem = deploy.AsProblem(err)
	if a.problem.Err != nil {
		a.log = append(a.log, a.problem.Err.Error())
	}
	a.show(screenProblem)
}

func (a *App) setStep(s deploy.Step) {
	if a.step != s || a.screen != screenWork {
		a.stepSince = a.opts.Now()
	}
	a.step = s
}

func (a *App) returnTo(s screen) {
	if a.cancel != nil {
		a.cancel()
	}
	a.job++
	a.show(s)
}

// CanGoBack reports whether the back button should be handled; on the first screen it leaves the app.
func (a *App) CanGoBack() bool { return a.screen != screenWelcome }

// Background is the current theme's base color, for native system bars.
func (a *App) Background() color.NRGBA { return a.theme.Palette.Bg }

// Back handles the back button of phones and the Escape key.
func (a *App) Back() {
	// Running work is only stopped with the Cancel button, not by accident.
	switch a.screen {
	case screenWelcome, screenWork:
	case screenForm, screenServers, screenPreferences, screenHelp:
		a.returnTo(screenWelcome)
	case screenExternal:
		a.vpn.exportQR = paint.ImageOp{}
		a.returnTo(a.vpn.importFrom)
	case screenOptions:
		a.returnTo(screenForm)
	case screenServerSettings:
		a.returnTo(screenOptions)
	case screenImport:
		a.backImport()
	default:
		a.returnTo(screenForm)
	}
}

// progress is the finished part of the work, from 0 to 1.
func (a *App) progress() float32 {
	return float32(max(slices.Index(deploy.Steps, a.step), 0)) / float32(len(deploy.Steps))
}

func (a *App) update(gtx layout.Context) {
	for {
		select {
		case f := <-a.updates:
			f()
			continue
		default:
		}
		break
	}
	submitted := false
	if a.screen == screenWelcome {
		if a.newServer.Clicked(gtx) {
			a.show(screenForm)
		} else if a.help.Clicked(gtx) {
			a.show(screenHelp)
		} else if a.settings.Clicked(gtx) {
			a.show(screenPreferences)
		} else if a.servers.Clicked(gtx) {
			a.show(screenServers)
		}
	}
	if a.screen == screenForm {
		for _, f := range []*field{&a.server, &a.password, &a.domain} {
			submitted = f.updateInput(gtx) || submitted
		}
		if a.more.Clicked(gtx) {
			a.show(screenOptions)
		} else if a.formImport.Clicked(gtx) {
			hideKeyboard(gtx)
			a.openImport(screenForm)
		}
	}
	if a.screen == screenPreferences {
		a.updatePreferences(gtx)
	}
	if a.screen == screenOptions {
		a.user.updateInput(gtx)
		a.key.updateInput(gtx)
	}
	if (a.screen == screenOptions || a.screen == screenProblem && a.problem.Code == deploy.CodeExists) &&
		a.serverSettings.Clicked(gtx) {
		a.show(screenServerSettings)
	}
	if a.screen == screenForm && (a.start.Clicked(gtx) || submitted) {
		hideKeyboard(gtx)
		a.submit()
	}
	if a.screen == screenConfirm && a.accept.Clicked(gtx) {
		a.install()
	}
	if a.screen == screenWork && a.stop.Clicked(gtx) {
		a.returnTo(screenForm)
	}
	if a.back.Clicked(gtx) {
		hideKeyboard(gtx)
		a.Back()
	}
	if a.screen == screenProblem && a.again.Clicked(gtx) {
		a.submit()
	}
	if a.screen == screenProblem && a.details.Clicked(gtx) {
		a.showDetails = !a.showDetails
	}
	if (a.screen == screenDone || a.screen == screenExternal) && a.copyLink.Clicked(gtx) {
		if a.screen == screenDone && a.result != nil {
			a.copy(gtx, a.result.Link)
		} else if a.screen == screenExternal && a.vpn.selected != nil {
			a.copy(gtx, a.vpn.selected.profile.Link())
		}
	}
	if a.screen == screenDone || a.screen == screenExternal {
		for i := range a.clients {
			if a.clients[i].Clicked(gtx) {
				a.open(a.opts.Clients[i].URL)
			}
		}
	}
	if a.screen == screenProblem && a.copyLog.Clicked(gtx) {
		a.copy(gtx, strings.Join(a.log, "\n"))
	}
	a.updateVPN(gtx)
}

func (a *App) open(url string) {
	a.openByHand = ""
	job := a.job
	go func() {
		if a.opts.OpenURL == nil || a.opts.OpenURL(url) != nil {
			a.post(context.Background(), job, func() { a.openByHand = url })
		}
	}()
}

func (a *App) copy(gtx layout.Context, s string) {
	gtx.Execute(clipboard.WriteCmd{Type: "application/text", Data: io.NopCloser(strings.NewReader(s))})
	a.copiedAt = gtx.Now
	gtx.Execute(op.InvalidateCmd{At: gtx.Now.Add(copiedFor)})
}

const copiedFor = 2 * time.Second

func (a *App) copyLabel(gtx layout.Context, label string) string {
	if gtx.Now.Sub(a.copiedAt) < copiedFor {
		return a.tr("Copied")
	}
	return a.tr(label)
}

// Layout draws the window; inset keeps the content clear of notches and system bars.
func (a *App) Layout(gtx layout.Context, inset layout.Inset) layout.Dimensions {
	a.update(gtx)
	m, frame, progress := idle, time.Second/30, float32(0)
	if a.opts.VPN != nil {
		switch a.opts.VPN.Snapshot().State {
		case vpn.Connected:
			m = arrived
		case vpn.AwaitingPermission, vpn.Connecting, vpn.Reconnecting:
			m, progress = driving, 0.4
		}
	}
	switch a.screen {
	case screenWork:
		m, progress = driving, a.progress()
	case screenDone:
		m = arrived
	case screenProblem:
		m = blocked
	}
	a.tunnel.step(gtx.Now, m, progress)
	if m != blocked || a.tunnel.speed > 0.01 {
		gtx.Execute(op.InvalidateCmd{At: gtx.Now.Add(frame)})
	}

	a.tunnel.Layout(gtx)
	p := colors(a.theme)
	if a.screen == screenWelcome {
		shadeDashboard(gtx, p.bg, a.prefs.Theme == themeLight)
	} else {
		paint.Fill(gtx.Ops, alpha(p.bg, 0xe0))
	}
	margin := unit.Dp(18)
	if gtx.Constraints.Max.X >= gtx.Dp(760) {
		margin = 24
	}
	return a.page(gtx, inset, margin)
}

// page scrolls the content of the screen and centers it when there is room.
func (a *App) page(gtx layout.Context, inset layout.Inset, margin unit.Dp) layout.Dimensions {
	gtx.Constraints.Min = gtx.Constraints.Max
	return inset.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		rows := a.rows(gtx)
		if a.screen == screenWelcome {
			// Keep navigation at the edges, not in the middle of the animation.
			// On very short windows the entire dashboard scrolls together.
			if gtx.Constraints.Max.Y < gtx.Dp(400) {
				rows = append([]layout.Widget{a.homeToolbar}, rows...)
			} else {
				return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
					layout.Rigid(func(gtx layout.Context) layout.Dimensions {
						return layout.Inset{Top: margin / 2, Left: margin, Right: margin}.Layout(gtx, a.homeToolbar)
					}),
					layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
						return a.pageList(gtx, margin, rows)
					}),
				)
			}
		}
		return a.pageList(gtx, margin, rows)
	})
}

func (a *App) pageList(gtx layout.Context, margin unit.Dp, rows []layout.Widget) layout.Dimensions {
	l := material.List(a.theme, &a.list)
	l.AnchorStrategy = material.Overlay
	l.Indicator.MinorWidth, l.Indicator.Color = 4, alpha(colors(a.theme).muted, 0x80)
	return layout.Center.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		gtx.Constraints.Min = image.Point{}
		return l.Layout(gtx, len(rows), func(gtx layout.Context, i int) layout.Dimensions {
			side := layout.Inset{Left: margin, Right: margin}
			if i == 0 {
				side.Top = margin * 0.8
			}
			if i == len(rows)-1 {
				side.Bottom = margin
			}
			width := unit.Dp(560)
			if a.screen == screenWelcome {
				width = 440
			}
			gtx.Constraints.Max.X = min(gtx.Constraints.Max.X, gtx.Dp(width))
			gtx.Constraints.Min.X = gtx.Constraints.Max.X
			return side.Layout(gtx, rows[i])
		})
	})
}

func (a *App) elapsed(now time.Time) string {
	d := now.Sub(a.stepSince)
	if d < 3*time.Second {
		return ""
	}
	return fmt.Sprintf("%d:%02d", int(d.Minutes()), int(d.Seconds())%60)
}
