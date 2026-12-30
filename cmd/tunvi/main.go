// Command tunvi sets up a VPN server over SSH from a terminal.
package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"

	"github.com/skip2/go-qrcode"
	"golang.org/x/term"

	"github.com/honorens/tunvi"
	"github.com/honorens/tunvi/internal/clients"
	"github.com/honorens/tunvi/internal/deploy"
)

const usage = `tunvi — your own VPN server in a few minutes

  tunvi                              guided setup: just answer the questions
  tunvi install [flags] <server>     set up or update a server
  tunvi check [flags] <server>       preview setup without changing the server
  tunvi link <server>                show the link and QR code again
  tunvi uninstall <server>           remove tunvi from the server
  tunvi bundle <file.tar.gz>         write the server files (used for releases)
  tunvi version

<server> is an address such as 203.0.113.7, admin@203.0.113.7 or root@vpn.example.com:2222,
or an OpenSSH alias such as vps. Aliases use the SSH config, agent and verified known hosts.

Flags:
`

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	err := run(ctx, os.Args[1:], os.Stdin, os.Stdout, os.Stderr)
	switch {
	case err == nil, errors.Is(err, flag.ErrHelp):
	case errors.Is(err, context.Canceled):
		fmt.Fprintln(os.Stderr, "\nStopped. It is safe to run the setup again.")
		os.Exit(130)
	default:
		os.Exit(1)
	}
}

type cli struct {
	ui
	installer     *deploy.Installer
	request       deploy.Request
	keyFile       string
	fingerprint   string
	aliasOverride bool
}

func run(ctx context.Context, args []string, stdin *os.File, stdout, stderr io.Writer) error {
	c := &cli{ui: newUI(stdin, stdout, stderr), request: deploy.Request{OpenSSHAliases: true}}
	command := "install"
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		command, args = args[0], args[1:]
	}

	flags := flag.NewFlagSet("tunvi", flag.ContinueOnError)
	flags.SetOutput(stderr)
	flags.Usage = func() {
		fmt.Fprint(stderr, usage)
		flags.PrintDefaults()
		fmt.Fprint(stderr, "\nFor scripts using an address, set the password in TUNVI_PASSWORD.\n")
	}
	flags.StringVar(&c.request.Domain, "domain", "", "your own `name`, for example vpn.example.com (default: a free automatic one)")
	flags.StringVar(&c.request.Name, "name", "", "`name` of the server in the apps, for example NL-2 (default: its country)")
	flags.StringVar((*string)(&c.request.Mode), "mode", "", "`tls, reality or proxy` (default: auto)")
	flags.StringVar(&c.keyFile, "key", "", "private SSH key `file` (default: your usual keys)")
	flags.StringVar(&c.fingerprint, "fingerprint", "", "expected `SHA256:…` of the server, instead of asking")
	flags.BoolVar(&c.request.NewLink, "new-link", false, "replace all keys; old links stop working")
	flags.BoolVar(&c.request.AllowRU, "allow-ru", false, "do not block Russian sites on the server (applies to new links)")
	if err := flags.Parse(args); err != nil {
		return err
	}
	flags.Visit(func(f *flag.Flag) {
		if f.Name == "key" || f.Name == "fingerprint" {
			c.aliasOverride = true
		}
	})

	switch command {
	case "install", "check", "link", "uninstall":
		if flags.NArg() > 1 {
			flags.Usage()
			return errors.New("too many arguments")
		}
		c.request.Server = flags.Arg(0)
		err := c.serverCommand(ctx, command)
		if err != nil && ctx.Err() == nil {
			c.problem(err)
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return err
	case "bundle":
		if flags.NArg() != 1 {
			flags.Usage()
			return errors.New("missing file name")
		}
		return writeBundle(flags.Arg(0))
	case "version":
		fmt.Fprintln(stdout, tunvi.Version())
		return nil
	case "help":
		flags.Usage()
		return nil
	}
	flags.Usage()
	return fmt.Errorf("unknown command %q", command)
}

func (c *cli) serverCommand(ctx context.Context, command string) error {
	config, err := os.UserConfigDir()
	if err != nil {
		return err
	}
	c.installer = &deploy.Installer{KnownHosts: deploy.KnownHosts{File: filepath.Join(config, "tunvi", "known_hosts")}}
	if home, err := os.UserHomeDir(); err == nil {
		c.installer.SSHDir = filepath.Join(home, ".ssh")
		c.installer.KnownHosts.Also = []string{filepath.Join(home, ".ssh", "known_hosts")}
	}
	if command == "check" && c.request.NewLink {
		return &deploy.Problem{Code: "usage", Title: "check does not accept -new-link.", Fix: "Use -new-link only when installing."}
	}

	c.banner()
	if c.request.Server == "" {
		if err := c.askServer(command); err != nil {
			return err
		}
	}
	r, err := c.request.Normalize()
	if err != nil {
		return err
	}
	password, hasPassword := os.LookupEnv("TUNVI_PASSWORD")
	var inspection *deploy.Inspection
	if r.UsesOpenSSH() {
		if c.aliasOverride || hasPassword {
			return &deploy.Problem{
				Code: "openssh_options", Title: "OpenSSH aliases cannot use -fingerprint, -key or TUNVI_PASSWORD.",
				Fix: "Use your SSH configuration, verified known hosts and agent, or enter the server's IP address.",
			}
		}
		inspection, err = c.installer.PrepareOpenSSH(ctx, r)
	} else {
		r.Password = password
		if c.keyFile != "" {
			if r.Key, err = os.ReadFile(c.keyFile); err != nil {
				return &deploy.Problem{Code: "key_file", Title: "Cannot read the SSH key.", Fix: "Check the file name after -key.", Err: err}
			}
		}
		inspection, err = c.installer.Inspect(ctx, r)
	}
	if err != nil {
		return err
	}
	if err := c.confirm(inspection, command); err != nil {
		return err
	}

	for {
		err := c.execute(ctx, command, inspection)
		p, ok := errors.AsType[*deploy.Problem](err)
		canRetry := ok && c.interactive && !r.UsesOpenSSH() && (p.Code == deploy.CodeAuth || p.Code == deploy.CodeSudoPassword || p.Code == deploy.CodeKeyLocked)
		if !canRetry {
			return err
		}
		if inspection.Request.Password != "" {
			c.problem(err)
		}
		inspection.Request.Password, err = c.askSecret(fmt.Sprintf("Password for %s: ", inspection.Request.Target()))
		if err != nil {
			return err
		}
	}
}

func (c *cli) execute(ctx context.Context, command string, i *deploy.Inspection) error {
	progress := c.startProgress()
	defer progress.stop()
	switch command {
	case "check":
		plan, err := c.installer.Check(ctx, i, progress.report)
		if err != nil {
			return err
		}
		progress.finish()
		_, err = fmt.Fprintln(c.stdout, plan)
		return err
	case "uninstall":
		if err := c.installer.Uninstall(ctx, i, progress.report); err != nil {
			return err
		}
		progress.finish()
		fmt.Fprintln(c.out, "tunvi was removed from the server.")
		return nil
	case "link":
		res, err := c.installer.Link(ctx, i, progress.report)
		if err != nil {
			return err
		}
		progress.finish()
		return c.showLink(res)
	default:
		res, err := c.installer.Install(ctx, i, progress.report)
		if err != nil {
			return err
		}
		progress.finish()
		return c.showLink(res)
	}
}

func (c *cli) askServer(command string) error {
	if !c.interactive {
		return &deploy.Problem{Code: "usage", Title: "No server given.", Fix: "Example: tunvi " + command + " root@203.0.113.7"}
	}
	fmt.Fprintln(c.out, "You need a server with Ubuntu or Debian. Enter its address or an OpenSSH alias.")
	fmt.Fprintln(c.out)
	var alias bool
	for {
		server, err := c.ask("Server address: ")
		if err != nil {
			return err
		}
		c.request.Server = server
		r, err := c.request.Normalize()
		if err != nil {
			if field, ok := errors.AsType[*deploy.FieldError](err); !ok || (field.Field != "server" && field.Field != "user") {
				return err
			}
			c.problem(err)
			continue
		}
		alias = r.UsesOpenSSH()
		break
	}
	if !alias && !strings.Contains(c.request.Server, "@") {
		user, err := c.ask("User name [root]: ")
		if err != nil {
			return err
		}
		c.request.User = user
	}
	if (command != "install" && command != "check") || c.request.Domain != "" {
		return nil
	}
	for {
		domain, err := c.ask("Your domain [none, use a free automatic one]: ")
		if err != nil {
			return err
		}
		c.request.Domain = domain
		if _, err := c.request.Normalize(); err != nil {
			c.problem(err)
			continue
		}
		return nil
	}
}

func (c *cli) confirm(i *deploy.Inspection, command string) error {
	if c.fingerprint != "" && c.fingerprint != i.Fingerprint {
		return &deploy.Problem{
			Code: "fingerprint", Title: "The fingerprint of the server is different: " + i.Fingerprint,
			Fix: "Check the address. If it is correct, someone may be intercepting the connection.",
		}
	}
	if !i.Request.UsesOpenSSH() && !i.Known && c.fingerprint == "" {
		fmt.Fprintf(c.out, "First connection to %s.\nFingerprint: %s\n", i.Address, i.Fingerprint)
		if !c.interactive {
			return &deploy.Problem{Code: "unknown_host", Title: "This server is not known yet.", Fix: "Pass -fingerprint " + i.Fingerprint + " if it is correct."}
		}
		if err := c.agree("Is this your server?"); err != nil {
			return err
		}
	}
	if command == "install" && i.DNS != nil {
		c.problem(i.DNS)
		if c.interactive {
			if err := c.agree("Continue anyway?"); err != nil {
				return err
			}
		}
	}
	if command == "uninstall" && c.interactive {
		return c.agree("Remove tunvi and its keys? All links stop working.")
	}
	return nil
}

func (c *cli) showLink(res *deploy.Result) error {
	if res.Link == "" {
		return errors.New("the server did not return a link")
	}
	if res.Warning != nil {
		c.problem(res.Warning)
	}
	if c.interactive {
		code, err := qrcode.New(res.Link, qrcode.Low)
		if err != nil {
			return err
		}
		fmt.Fprint(c.out, code.ToSmallString(false))
		fmt.Fprintln(c.out, "1. Get a VPN app:")
		for _, app := range clients.For(runtime.GOOS, runtime.GOARCH) {
			fmt.Fprintf(c.out, "   %-8s for %-14s %s\n", app.Name, app.Device, app.URL)
		}
		fmt.Fprint(c.out, "2. Scan the code with it, or import this link:\n\n")
	}
	fmt.Fprintln(c.stdout, res.Link)
	if c.interactive {
		fmt.Fprintln(c.out, "\n3. Connect.\n\nAnyone with this link can use your server: share it only privately.")
	}
	return nil
}

func writeBundle(name string) (err error) {
	f, err := os.Create(name)
	if err != nil {
		return err
	}
	w := bufio.NewWriter(f)
	return errors.Join(deploy.WriteBundle(w), w.Flush(), f.Close())
}

func isTerminal(f any) bool {
	file, ok := f.(*os.File)
	return ok && term.IsTerminal(int(file.Fd()))
}
