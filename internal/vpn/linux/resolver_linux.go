//go:build linux && !android && (amd64 || arm64)

package linux

import (
	"context"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/godbus/dbus/v5"
	"golang.org/x/sys/unix"
)

const (
	resolveName    = "org.freedesktop.resolve1"
	resolveManager = resolveName + ".Manager"
	resolveLink    = resolveName + ".Link"
	resolvePath    = "/org/freedesktop/resolve1"
	stubPath       = "/run/systemd/resolve/stub-resolv.conf"
)

type globalDNS struct {
	Index, Family int32
	Address       []byte
}

type globalDNSEx struct {
	Index, Family int32
	Address       []byte
	Port          uint16
	Name          string
}

type globalDomain struct {
	Index     int32
	Domain    string
	RouteOnly bool
}

type linkDNS struct {
	Family  int32
	Address []byte
}

type linkDomain struct {
	Domain    string
	RouteOnly bool
}

type resolver struct {
	conn  *dbus.Conn
	owner string
}

func openResolver(ctx context.Context) (*resolver, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	const path = "/run/dbus/system_bus_socket"
	if !trustedPath(filepath.Dir(path), os.ModeDir) {
		return nil, errUnsupported
	}
	dialer := net.Dialer{}
	sock, err := dialer.DialContext(ctx, "unix", path)
	if err != nil {
		return nil, err
	}
	deadline, _ := ctx.Deadline()
	_ = sock.SetDeadline(deadline)
	conn, err := dbus.NewConn(sock)
	if err != nil {
		sock.Close()
		return nil, err
	}
	if err = conn.Auth([]dbus.Auth{dbus.AuthExternal("0")}); err == nil {
		err = conn.Hello()
	}
	if err != nil {
		conn.Close()
		return nil, err
	}
	_ = sock.SetDeadline(time.Time{})
	r := &resolver{conn: conn}
	r.owner, err = r.currentOwner(ctx)
	if err != nil {
		conn.Close()
		return nil, err
	}
	return r, nil
}

func (r *resolver) currentOwner(ctx context.Context) (owner string, err error) {
	err = r.conn.BusObject().CallWithContext(ctx, "org.freedesktop.DBus.GetNameOwner", 0, resolveName).Store(&owner)
	return
}

func (r *resolver) manager() dbus.BusObject {
	return r.conn.Object(r.owner, resolvePath)
}

func readProperty(ctx context.Context, obj dbus.BusObject, iface, key string, target any) error {
	var value dbus.Variant
	if err := obj.CallWithContext(ctx, "org.freedesktop.DBus.Properties.Get", 0, iface, key).Store(&value); err != nil {
		return err
	}
	return value.Store(target)
}

func localStubConfig() bool {
	path, err := filepath.EvalSymlinks("/etc/resolv.conf")
	if err != nil || path != stubPath || !trustedPath(stubPath, 0) || !trustedPath("/etc/nsswitch.conf", 0) {
		return false
	}
	stub, err := os.ReadFile(stubPath)
	nss, nssErr := os.ReadFile("/etc/nsswitch.conf")
	return err == nil && nssErr == nil && supportedStub(string(stub), string(nss))
}

func supportedStub(stub, nss string) bool {
	servers, hosts := 0, 0
	for line := range strings.SplitSeq(stub, "\n") {
		content, _, _ := strings.Cut(line, "#")
		fields := strings.Fields(content)
		if len(fields) == 0 {
			continue
		}
		switch {
		case slices.Equal(fields, []string{"nameserver", "127.0.0.53"}):
			servers++
		case slices.Equal(fields, []string{"search", "."}):
		case fields[0] == "options" && len(fields) > 1:
			for _, f := range fields[1:] {
				if f != "edns0" && f != "trust-ad" {
					return false
				}
			}
		default:
			return false
		}
	}
	for line := range strings.SplitSeq(nss, "\n") {
		content, _, _ := strings.Cut(line, "#")
		name, methods, ok := strings.Cut(content, ":")
		if !ok || strings.TrimSpace(name) != "hosts" {
			continue
		}
		hosts++
		switch strings.Join(strings.Fields(methods), " ") {
		case "files dns", "files resolve [!UNAVAIL=return] dns":
		default:
			return false
		}
	}
	return servers == 1 && hosts == 1
}

func (r *resolver) verify(ctx context.Context, index int, dns netip.Addr) error {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	manager := r.manager()
	var stub string
	var domains []globalDomain
	var servers []globalDNSEx
	owner, err := r.currentOwner(ctx)
	if !localStubConfig() || err != nil || owner != r.owner ||
		readProperty(ctx, manager, resolveManager, "DNSStubListener", &stub) != nil || stub != "yes" ||
		readProperty(ctx, manager, resolveManager, "Domains", &domains) != nil ||
		readProperty(ctx, manager, resolveManager, "DNSEx", &servers) != nil ||
		slices.ContainsFunc(servers, func(s globalDNSEx) bool { return s.Index == 0 }) {
		return errUnsupported
	}
	if index == 0 {
		if len(domains) != 0 {
			return errUnsupported
		}
		return nil
	}
	if len(domains) != 1 || domains[0] != (globalDomain{int32(index), ".", true}) {
		return errUnsupported
	}
	count := 0
	for _, server := range servers {
		if server.Index != int32(index) {
			continue
		}
		count++
		addr, ok := netip.AddrFromSlice(server.Address)
		if !ok || addr != dns || server.Family != unix.AF_INET || (server.Port != 0 && server.Port != 53) || server.Name != "" {
			return errUnsupported
		}
	}
	if count != 1 {
		return errUnsupported
	}
	var path dbus.ObjectPath
	if err := manager.CallWithContext(ctx, resolveManager+".GetLink", 0, int32(index)).Store(&path); err != nil {
		return err
	}
	link := r.conn.Object(r.owner, path)
	var defaultRoute bool
	if err := readProperty(ctx, link, resolveLink, "DefaultRoute", &defaultRoute); err != nil || !defaultRoute {
		return errUnsupported
	}
	for _, property := range []string{"LLMNR", "MulticastDNS", "DNSOverTLS", "DNSSEC"} {
		var got string
		if readProperty(ctx, link, resolveLink, property, &got) != nil || got != "no" {
			return errUnsupported
		}
	}
	return nil
}

func (r *resolver) configure(ctx context.Context, index int, dns netip.Addr) error {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	// Only our owned link. Do not modify the uplink, global defaults, or
	// the stub file. All partial changes disappear with the link.
	for _, setting := range []struct {
		method string
		value  any
	}{
		{"SetLinkLLMNR", "no"}, {"SetLinkMulticastDNS", "no"},
		{"SetLinkDNSOverTLS", "no"}, {"SetLinkDNSSEC", "no"},
		{"SetLinkDNS", []linkDNS{{unix.AF_INET, dns.AsSlice()}}},
		{"SetLinkDomains", []linkDomain{{".", true}}},
		{"SetLinkDefaultRoute", true},
	} {
		if err := r.manager().CallWithContext(ctx, resolveManager+"."+setting.method, 0, int32(index), setting.value).Err; err != nil {
			return err
		}
	}
	return nil
}

func (r *resolver) linkGone(ctx context.Context, index int) bool {
	var domains []globalDomain
	var servers []globalDNS
	owner, err := r.currentOwner(ctx)
	return err == nil && owner == r.owner &&
		readProperty(ctx, r.manager(), resolveManager, "Domains", &domains) == nil &&
		readProperty(ctx, r.manager(), resolveManager, "DNS", &servers) == nil &&
		!slices.ContainsFunc(domains, func(d globalDomain) bool { return d.Index == int32(index) }) &&
		!slices.ContainsFunc(servers, func(d globalDNS) bool { return d.Index == int32(index) })
}
