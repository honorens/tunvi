package deploy

import (
	"errors"
	"fmt"
)

// Problem is an error written for people: what went wrong and what to do about it.
type Problem struct {
	Code  string // stable identifier
	Title string // one sentence: what happened
	Fix   string // one or two sentences: what to do
	Err   error  // technical cause, may be nil
}

func (p *Problem) Error() string {
	if p.Err != nil {
		return fmt.Sprintf("%s (%v)", p.Title, p.Err)
	}
	return p.Title
}

func (p *Problem) Unwrap() error { return p.Err }

// Problem codes that callers react to.
const (
	CodeAuth         = "auth"
	CodeSudoPassword = "sudo_password"
	CodeKeyLocked    = "key_locked"
	CodeExists       = "exists"
	CodeNotInstalled = "not_installed"
)

// fixes maps the error and warning codes of install.sh to advice.
var fixes = map[string]string{
	"unsupported_os":   "Use a server with Ubuntu or Debian. Any hosting provider offers them.",
	"unsupported_arch": "Order a server with an ordinary 64-bit processor (x86-64 or ARM64).",
	"packages":         "Install the missing dependency first. On an existing Docker host, tunvi leaves packages alone.",
	"port_busy":        "Keep your existing web server. See “Behind an existing web server” in docs/advanced.md.",
	"docker":           "Check docker info and docker compose version on the server. Do not replace a working container runtime.",
	"conflict":         "Inspect the installation directory and the tunvi Compose project before making changes.",
	"proxy":            "Check the shared Caddy configuration, Docker network and site ownership in docs/advanced.md.",
	"dns":              "Point the VPN name directly at this server. On Cloudflare, use DNS only for this record.",
	"openssh_sudo":     "Use an SSH alias for root or a user with passwordless sudo.",
	"download":         "Check that the server can reach github.com, then try again.",
	"no_ipv4":          "Enter a domain that points to this server, or order a server with an IPv4 address.",
	"config":           "Try again. If it keeps failing, open the details and report the problem.",
	"start":            "Check the tunvi containers and available memory. Leave other projects running.",
	"certificate":      "Open ports 80 and 443 in the firewall of your hosting provider and check that the domain points to the server.",
	CodeExists:         "Turn on “Replace the existing setup”. Links you already shared will stop working.",
	CodeNotInstalled:   "Set the server up first.",
}

func remoteProblem(code, message string) *Problem {
	fix, ok := fixes[code]
	if !ok {
		fix = "Try again. If it keeps failing, open the details and report the problem."
	}
	return &Problem{Code: code, Title: message, Fix: fix}
}

// AsProblem turns any error into a Problem.
func AsProblem(err error) *Problem {
	if p, ok := errors.AsType[*Problem](err); ok {
		return p
	}
	return &Problem{
		Code:  "internal",
		Title: "Something went wrong.",
		Fix:   "Try again: it is safe to repeat the setup at any time.",
		Err:   err,
	}
}
