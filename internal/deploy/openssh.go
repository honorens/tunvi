package deploy

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/netip"
	"os/exec"
	"strconv"
	"time"
)

// PrepareOpenSSH validates an alias without connecting. OpenSSH verifies the
// destination host key itself before uploading or executing anything.
func (in *Installer) PrepareOpenSSH(ctx context.Context, r Request) (*Inspection, error) {
	r, err := r.Normalize()
	if err != nil {
		return nil, err
	}
	if !r.UsesOpenSSH() {
		return nil, errors.New("expected an OpenSSH alias")
	}
	if err := aliasCredentials(r); err != nil {
		return nil, err
	}
	domain, _ := checkDomain(ctx, in.Resolver, r, netip.Addr{})
	return &Inspection{Request: r, Domain: domain}, nil
}

func aliasCredentials(r Request) error {
	if r.Password != "" || len(r.Key) != 0 {
		return &Problem{
			Code: "openssh_options", Title: "OpenSSH aliases cannot use a supplied password or key.",
			Fix: "Use your SSH configuration and agent, or connect using the server's IP address instead.",
		}
	}
	return nil
}

func openSSHArgs(r Request, command string) []string {
	args := []string{"-T", "-a", "-x", "-S", "none"}
	for _, option := range []string{
		"BatchMode=yes", "StrictHostKeyChecking=yes", "UpdateHostKeys=no",
		"ControlMaster=no", "ClearAllForwardings=yes", "Tunnel=no",
		"PermitLocalCommand=no", "RemoteCommand=none", "SessionType=default",
		"ForkAfterAuthentication=no", "StdinNull=no", "EscapeChar=none",
		"ConnectTimeout=15", "ServerAliveInterval=15", "ServerAliveCountMax=3",
	} {
		args = append(args, "-o", option)
	}
	if r.User != "" {
		args = append(args, "-l", r.User)
	}
	if r.portSet {
		args = append(args, "-p", strconv.Itoa(r.port))
	}
	return append(args, "--", r.host, posix(command))
}

// Do the work on a single verified connection, with stdin reserved for the
// archive. No passwords, tty, local command or configured forwards are needed.
func runOpenSSH(ctx context.Context, r Request, args []string, env map[string]string, report func(Progress)) (*Result, error) {
	if err := aliasCredentials(r); err != nil {
		return nil, err
	}
	var bundle bytes.Buffer
	if err := WriteBundle(&bundle); err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, "ssh", openSSHArgs(r, openSSHScript(args, env))...)
	cmd.Stdin = &bundle
	cmd.WaitDelay = time.Second
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	defer stdout.Close()
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return nil, err
	}
	defer stderr.Close()
	if err := cmd.Start(); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, &Problem{
			Code: "openssh_start", Title: "Cannot start the OpenSSH client.",
			Fix: "Install OpenSSH and make sure ssh is on your PATH.", Err: err,
		}
	}
	stop := context.AfterFunc(ctx, func() {
		// A proxy subprocess might still hold an output pipe after ssh is killed.
		stdout.Close()
		stderr.Close()
	})
	defer stop()
	res, err := readEvents(stdout, stderr, cmd.Wait, false, report)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	return res, err
}

func openSSHScript(args []string, env map[string]string) string {
	return fmt.Sprintf(`die() { printf '@tv error %%s\n' "$*"; exit 1; }
set -- $(%s)
[ "$#" = 3 ] && [ "$1" = Linux ] || die unsupported_os 'This is not a Linux server.'
[ "$3" = 3 ] || die unsupported_os 'This Linux system is too minimal: bash, tar or gzip is missing.'
if [ "$2" = 0 ]; then
  set --
else
  sudo -n true </dev/null || die openssh_sudo 'This SSH alias needs root or non-interactive sudo.'
  set -- sudo -n
fi
dir=$(mktemp -d) || die upload 'Could not create a temporary directory on the server.'
trap 'rm -rf -- "$dir"' EXIT
trap 'exit 1' HUP INT TERM
tar -xzf - -C "$dir" || die upload 'Could not copy the files to the server.'
"$@" %s`, linuxFacts, installerCommand(`"$dir/install.sh"`, args, env))
}
