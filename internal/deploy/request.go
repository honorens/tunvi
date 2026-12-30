// Package deploy installs tunvi on a server over SSH.
//
// The usual sequence is Normalize, Inspect (who is this server?), then Install.
package deploy

import (
	"net"
	"net/netip"
	"regexp"
	"strconv"
	"strings"
)

// Mode selects who terminates TLS on the server; see docs/advanced.md.
type Mode string

const (
	ModeDefault Mode = "" // let the server choose
	ModeTLS     Mode = "tls"
	ModeReality Mode = "reality"
	ModeProxy   Mode = "proxy"
)

const (
	defaultUser = "root"
	defaultPort = 22
)

// Request is what the user has to tell us. Only Server is mandatory.
type Request struct {
	Server   string // address, user@address, address:port or ssh://user@address:port
	User     string // default root
	Password string // SSH and sudo password, or the passphrase of PrivateKey
	Key      []byte // PEM private key; without Key and Password the user's own SSH keys are tried

	OpenSSHAliases bool   // CLI only: let system OpenSSH handle single-label names other than localhost
	Domain         string // default: DNS hostname or <ip>.sslip.io; aliases leave the choice to the server
	Mode           Mode
	Name           string // of the server in the apps; default: its country
	NewLink        bool   // replace the keys of an existing installation
	AllowRU        bool   // do not block Russian destinations on the server

	host           string
	port           int
	alias, portSet bool
}

// FieldError points at the input that has to be corrected.
type FieldError struct {
	Field   string // "server", "user", "domain", "name" or "mode"
	Message string
}

func (e *FieldError) Error() string { return e.Message }

var (
	domainPattern = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]([a-z0-9-]{0,61}[a-z0-9])$`)
	userPattern   = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._@\\-]*$`)
	namePattern   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9 ._-]{0,63}$`)
	aliasPattern  = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_-]*$`)
)

// Normalize validates the request and splits Server into its parts.
func (r Request) Normalize() (Request, error) {
	server := strings.TrimPrefix(strings.TrimSpace(r.Server), "ssh ")
	server = strings.TrimSpace(server)
	if i := strings.Index(server, "://"); i >= 0 {
		server = server[i+len("://"):]
	}
	server = strings.TrimRight(server, "/")
	r.User = strings.TrimSpace(r.User)
	if i := strings.LastIndex(server, "@"); i >= 0 {
		r.User, server = server[:i], server[i+1:]
	}
	if server == "" {
		return r, &FieldError{"server", "Enter the address of your server."}
	}

	r.host, r.port, r.alias, r.portSet = server, defaultPort, false, false
	if addr, err := netip.ParseAddr(strings.Trim(server, "[]")); err == nil {
		r.host = addr.Unmap().String()
	} else if host, port, err := net.SplitHostPort(server); err == nil {
		n, err := strconv.Atoi(port)
		if err != nil || n < 1 || n > 65535 {
			return r, &FieldError{"server", "The port after “:” must be a number from 1 to 65535."}
		}
		r.host, r.port, r.portSet = host, n, true
	}
	if r.OpenSSHAliases && aliasPattern.MatchString(r.host) && !strings.EqualFold(r.host, "localhost") {
		r.alias = true // preserve the spelling passed to OpenSSH and its Match directives
	} else if _, err := netip.ParseAddr(r.host); err != nil {
		r.host = cleanDomain(r.host)
		if !domainPattern.MatchString(r.host) && r.host != "localhost" {
			return r, &FieldError{"server", "This does not look like a server address. Example: 203.0.113.7"}
		}
	}
	if !r.alias && r.User == "" {
		r.User = defaultUser
	}
	if (r.User != "" && !userPattern.MatchString(r.User)) || (r.alias && strings.ContainsAny(r.User, "@\\")) {
		return r, &FieldError{"user", "This does not look like a user name. It is usually “root”."}
	}

	r.Domain = strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(r.Domain), "https://"), "http://")
	r.Domain = cleanDomain(strings.TrimRight(r.Domain, "/"))
	if r.Domain != "" && (len(r.Domain) > 253 || !domainPattern.MatchString(r.Domain)) {
		return r, &FieldError{"domain", "This does not look like a domain. Example: vpn.example.com"}
	}
	r.Name = strings.TrimSpace(r.Name)
	if r.Name != "" && !namePattern.MatchString(r.Name) {
		return r, &FieldError{"name", "Use letters, digits, spaces, dots, dashes and underscores. Example: NL-2"}
	}
	switch r.Mode {
	case ModeDefault, ModeTLS, ModeReality, ModeProxy:
	default:
		return r, &FieldError{"mode", "The mode must be tls, reality or proxy (leave it empty for automatic selection)."}
	}
	return r, nil
}

func cleanDomain(s string) string {
	return strings.TrimSuffix(strings.ToLower(strings.TrimSpace(s)), ".")
}

func (r Request) address() string { return net.JoinHostPort(r.host, strconv.Itoa(r.port)) }

// UsesOpenSSH reports whether a normalized request selects system OpenSSH.
func (r Request) UsesOpenSSH() bool { return r.alias }

// Target is the server as the user knows it, for messages.
func (r Request) Target() string {
	user := r.User
	if user != "" {
		user += "@"
	}
	if r.port == defaultPort {
		return user + r.host
	}
	return user + r.address()
}
