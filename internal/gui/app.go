package gui

import (
	"context"
	"errors"
	"image"
	"image/color"
	"io"
	"slices"
	"strings"
	"sync"
	"time"

	"gioui.org/gesture"
	"gioui.org/io/clipboard"
	"gioui.org/io/key"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/widget"
	"gioui.org/widget/material"
	"github.com/skip2/go-qrcode"

	"github.com/honorens/tunvi/internal/camera"
	"github.com/honorens/tunvi/internal/clients"
	"github.com/honorens/tunvi/internal/country"
	"github.com/honorens/tunvi/internal/deploy"
	"github.com/honorens/tunvi/internal/invite"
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
	Phone       bool               // no SSH keys on disk, and the VPN app is likely on this device
	Clients     []clients.App      // VPN apps to offer
	OpenURL     func(string) error // opens the browser or the app store; called from other goroutines
	Invalidate  func()             // asks for a new frame; called from other goroutines
	Now         func() time.Time
	VPN         *vpn.Session // nil on builds without a native tunnel
	Vault       ServerVault
	ScanFile    func(context.Context) (profile.Profile, error)
	Camera      camera.Stream
	ListenAudio func(context.Context) (profile.Profile, error)
	PlayAudio   func(context.Context, []byte) error
	SaveFile    func(context.Context, invite.File) error
	// SendNearby gives a profile to a device in the local network that knows
	// the code passed to show. It is nil where the system does not let the app
	// wait for connections. ReceiveNearby looks for the device with a code.
	SendNearby    func(ctx context.Context, p profile.Profile, show func(code string)) error
	ReceiveNearby func(ctx context.Context, code string) (profile.Profile, error)
	// ReadClipboard replaces the clipboard of Gio where that is not usable.
	ReadClipboard func(context.Context) (string, error)
	// DigitKeyboard switches the software keyboard to digits and back on hosts
	// where Gio does not pass on the input hint of a field.
	DigitKeyboard func(on bool)
	// Language is the device locale used when the preference is Automatic.
	// PreferencesPath stores only visual preferences, never profiles.
	Language        string
	PreferencesPath string
	// Menu receives the content of the tray menu whenever it changes. It is
	// called with the app locked, so it must return at once.
	Menu func(Menu)
	// SetProtection makes the system connect when the device starts, also
	// without the app. It is nil where VPN is.
	SetProtection func(context.Context, vpn.Protection) error
	// AutostartAtConnect tells that such a start repeats the last connection,
	// so that the setting only moves without one.
	AutostartAtConnect bool
	// SystemProtection opens the VPN settings of a system that can block all
	// traffic outside the VPN by itself. It is nil on the others.
	SystemProtection func(context.Context) error
	// Started tells that the system started the app with the device, without a
	// window, to connect.
	Started bool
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
	screenCode
)

func (s screen) panel() bool {
	return s != screenWelcome && s != screenImport && s != screenWork
}

const (
	maxLog         = 400 // lines
	independentJob = -1  // not canceled by installer navigation
)

// App is the state of the app. It outlives the window: with the window closed,
// Run alone applies updates. Exported methods may be called from any goroutine.
type App struct {
	mu        sync.Mutex // guards everything below, except updates
	backend   Backend
	opts      Options
	theme     *material.Theme
	tunnel    tunnel
	sheet     sheet
	dial      dial
	scanner   scanner
	export    sharing
	code      codeEntry
	updates   chan func()
	prefs     preferences
	lang      string
	strings   map[string]string // translations into lang
	countries country.Namer     // names in lang
	tooltip   tooltip
	menu      Menu
	prefErr   bool
	// protected closes once the last call of SetProtection is over.
	protected  chan struct{}
	protectErr bool

	screen     screen
	cancel     context.CancelFunc
	job        int // number of the current job; results of older ones are ignored
	inspection *deploy.Inspection
	step       deploy.Step
	log        []string
	result     *deploy.Result
	qr         paint.ImageOp
	problem    *deploy.Problem

	server, user, password, domain, key field
	newServer, existingServer           widget.Clickable
	more, serverSettings                widget.Clickable
	servers, settings                   widget.Clickable
	formImport                          widget.Clickable
	languageChoices                     []widget.Clickable
	deviceLanguage                      widget.Clickable
	themeChoices                        [2]widget.Clickable
	motionChoices                       [2]widget.Clickable
	reality, allowRU, replace           widget.Bool
	killSwitch, autoConnect, autostart  widget.Bool
	systemProtection                    widget.Clickable

	scanBackdrop gesture.Click

	start, accept, back, dismiss, stop, copyLink, copyLog, again, details widget.Clickable
	showDetails                                                           bool
	copiedAt                                                              time.Time
	linkText, fingerprint, logText                                        widget.Selectable
	clients                                                               []widget.Clickable
	openByHand                                                            string // address that could not be opened
	list                                                                  widget.List
	vpn                                                                   vpnView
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
	a.vpn.auto = opts.Started || a.prefs.AutoConnect
	if a.prefs.Autostart {
		a.protect() // the app may have moved since
	}
	a.languageChoices = make([]widget.Clickable, len(languages))
	a.clients = make([]widget.Clickable, len(opts.Clients))
	a.list.Axis = layout.Vertical
	a.server = newField("Server address", "Server address", "Find it in your hosting account.", key.HintURL)
	a.password = newField("Password", "Server password", "", key.HintPassword)
	a.password.Mask = '•'
	if !opts.Phone {
		a.password.help = "Leave this empty if you log in with an SSH key from this computer."
	}
	a.domain = newField("Domain (optional)", "Domain (optional)", "Leave blank for a free domain.", key.HintURL)
	a.user = newField("User name", "root", "", key.HintText)
	a.key = newField("SSH key (optional)", "SSH key (optional)", "Paste a private key to log in without a password. If the key has a passphrase, enter it as the password.", key.HintPassword)
	a.key.SingleLine, a.key.Submit, a.key.mono = false, false, true
	a.key.Mask = '•'
	a.server.glyph, a.password.glyph, a.domain.glyph = serverGlyph, lockGlyph, globeGlyph
	a.user.glyph, a.key.glyph = personGlyph, keyGlyph
	return a, nil
}

// post hands f to Run, unless the job was replaced in the meantime.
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
		if a.screen == screenImport {
			a.clearImport()
		}
		if a.screen == screenCode {
			a.clearCode()
		}
		if a.screen == screenDone || a.screen == screenExternal {
			a.clearShare()
		}
		for _, f := range []*field{&a.server, &a.password, &a.domain, &a.user, &a.key} {
			f.pasteTag = nil
		}
		a.vpn.removeArmed = time.Time{}
		a.sheet.transition(s, a.opts.Now())
		if s == screenServers {
			a.loadServers() // tries again after a failure
		}
	}
	a.screen = s
	a.list.Position = layout.Position{}
}

// Close releases window-owned work. A system-owned VPN is not disconnected.
func (a *App) Close() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.clearImport()
	a.clearCode()
	a.clearShare()
	if a.cancel != nil {
		a.cancel()
	}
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
	a.step = deploy.StepConnect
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
	a.step = deploy.StepConnect
	a.show(screenWork)
	go func() {
		res, err := a.backend.Install(ctx, i, func(p deploy.Progress) {
			a.post(ctx, job, func() {
				if p.Step != "" {
					a.step = p.Step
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
	if p := parsedProfile(res.Link); p.IsValid() {
		a.vpn.add(p, a.vpn.canConnect(a.vpnSnapshot()))
		a.saveServers()
	}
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

func (a *App) returnTo(s screen) {
	if a.cancel != nil {
		a.cancel()
	}
	a.job++
	a.show(s)
}

// CanGoBack reports whether the back button should be handled; on the first screen it leaves the app.
func (a *App) CanGoBack() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.screen != screenWelcome
}

// Background is the current theme's base color, for native system bars.
func (a *App) Background() color.NRGBA {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.theme.Palette.Bg
}

// Back handles the back button of phones and the Escape key.
func (a *App) Back() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.goBack()
}

// parent is the page that Back leads to. Top-level pages only have Close.
func (a *App) parent(s screen) (screen, bool) {
	switch s {
	case screenForm:
		return screenServers, true
	case screenOptions, screenConfirm, screenProblem:
		return screenForm, true
	case screenServerSettings:
		return screenOptions, true
	case screenCode:
		return screenImport, true
	case screenExternal:
		return screenServers, a.vpn.importFrom == screenServers
	}
	return screenWelcome, false
}

func (a *App) goBack() {
	switch a.screen {
	case screenWelcome, screenWork:
		// Running work is only stopped with the Cancel button, not by accident.
	case screenImport:
		a.show(a.vpn.importFrom)
	case screenCode:
		a.openImport(a.vpn.importFrom)
	default:
		a.vpn.exportQR = paint.ImageOp{}
		page, _ := a.parent(a.screen)
		a.returnTo(page)
	}
}

// dismissPanel closes the whole panel, however deep it is.
func (a *App) dismissPanel() {
	a.vpn.exportQR = paint.ImageOp{}
	a.returnTo(screenWelcome)
}

// progress is the finished part of the work, from 0 to 1.
func (a *App) progress() float32 {
	return float32(max(slices.Index(deploy.Steps, a.step), 0)) / float32(len(deploy.Steps))
}

// Run applies the results of background work and follows the VPN until the
// context ends, also while there is no window to draw.
func (a *App) Run(ctx context.Context) {
	if a.opts.Started {
		a.mu.Lock()
		a.loadServers() // there is no window that asks for them
		a.mu.Unlock()
	}
	var session <-chan vpn.Snapshot
	if a.opts.VPN != nil {
		session = a.opts.VPN.Observe(ctx)
	}
	for {
		f := func() {}
		select {
		case <-ctx.Done():
			return
		case f = <-a.updates:
		case _, ok := <-session:
			if !ok {
				session = nil
				continue
			}
		}
		a.mu.Lock()
		f()
		a.settle()
		a.publishMenu()
		a.mu.Unlock()
		a.opts.Invalidate()
	}
}

func (a *App) update(gtx layout.Context) {
	a.tooltip.update(gtx)
	a.updateSheet(gtx)
	if a.screen == screenWelcome || a.screen == screenImport && !a.scanner.busy() {
		if a.servers.Clicked(gtx) {
			a.show(screenServers)
		} else if a.settings.Clicked(gtx) {
			a.show(screenPreferences)
		}
	}
	submitted := false
	if a.screen == screenForm {
		fields := []*field{&a.server, &a.password, &a.domain}
		for i, f := range fields {
			if a.updateInput(gtx, f) {
				if i+1 < len(fields) {
					gtx.Execute(key.FocusCmd{Tag: &fields[i+1].Editor})
				} else {
					submitted = true
				}
			}
		}
		if a.more.Clicked(gtx) {
			hideKeyboard(gtx)
			a.show(screenOptions)
		} else if a.formImport.Clicked(gtx) {
			hideKeyboard(gtx)
			a.openImport(screenForm)
		}
	}
	if a.screen == screenPreferences {
		a.updatePreferences(gtx)
	}
	if a.screen == screenCode {
		a.updateCode(gtx)
	}
	if a.screen == screenOptions {
		if a.updateInput(gtx, &a.user) {
			gtx.Execute(key.FocusCmd{Tag: &a.key.Editor})
		}
		a.updateInput(gtx, &a.key)
	}
	if (a.screen == screenOptions || a.screen == screenProblem && a.problem.Code == deploy.CodeExists) &&
		a.serverSettings.Clicked(gtx) {
		hideKeyboard(gtx)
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
		a.goBack()
	}
	if a.dismiss.Clicked(gtx) {
		hideKeyboard(gtx)
		if a.screen == screenImport {
			a.goBack()
		} else if a.screen.panel() {
			a.dismissPanel()
		}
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
		a.updateShare(gtx)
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

// Layout draws the window; inset keeps the content clear of notches and system bars.
func (a *App) Layout(gtx layout.Context, inset layout.Inset) layout.Dimensions {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.update(gtx)
	a.publishMenu()
	size := gtx.Constraints.Max
	if size.X <= 0 || size.Y <= 0 {
		return layout.Dimensions{}
	}
	gtx.Locale = a.locale()
	defer clip.Rect{Max: size}.Push(gtx.Ops).Pop()
	action := a.primaryAction()
	visible := a.sheet.advance(gtx.Now, a.prefs.ReducedMotion)
	a.animate(gtx, action, visible)
	origin := image.Pt(gtx.Dp(inset.Left), gtx.Dp(inset.Top))
	content := size.Sub(origin).Sub(image.Pt(gtx.Dp(inset.Right), gtx.Dp(inset.Bottom)))
	center := origin.Add(content.Div(2))
	// The disk of the dial covers the far end of the tunnel.
	hidden := float32(a.dialSide(gtx, content)) / 2
	a.tunnel.draw(gtx, center, hidden, colors(a.theme), visible > 0)
	front := gtx
	if visible > 0 || a.screen.panel() {
		front = gtx.Disabled()
	}
	if a.screen == screenImport && front.Enabled() {
		// Keep the backdrop in its own hit area, behind the dial and buttons.
		backdrop := clip.Rect{Max: size}.Push(gtx.Ops)
		a.scanBackdrop.Add(gtx.Ops)
		backdrop.Pop()
	}
	inset.Layout(front, func(gtx layout.Context) layout.Dimensions {
		return a.dashboard(gtx, action)
	})
	if visible > 0 {
		a.drawSheet(gtx, inset, visible)
	}
	a.registerSwipe(gtx)
	a.drawTooltip(gtx)
	return layout.Dimensions{Size: size}
}
