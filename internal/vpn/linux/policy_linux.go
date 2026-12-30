//go:build linux && !android && (amd64 || arm64)

package linux

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/vishvananda/netlink"
	"golang.org/x/sys/unix"
)

const ownProtocol = 0xfd

// A boot-local, root-only write-ahead record. Only the random table/link
// names and the fully specified objects in this record may be recovered.
type policyPlan struct {
	Token                          string
	TUN, Uplink                    int
	UplinkName                     string
	Endpoint, Source, Gateway, DNS netip.Addr
	DNSPending                     bool
}

func (p policyPlan) token() []byte {
	buf, _ := hex.DecodeString(p.Token)
	if len(buf) != 8 || hex.EncodeToString(buf) != p.Token {
		return nil
	}
	return buf
}

func (p policyPlan) valid() bool {
	return p.token() != nil && p.TUN > 0 && p.Uplink > 0 && p.TUN != p.Uplink && simpleInterface(p.UplinkName) &&
		validEndpoint(p.Endpoint) && validEndpoint(p.DNS) && p.Endpoint != p.DNS && ipv4Unicast(p.Source) &&
		ipv4Unicast(p.Gateway) && p.Source != tunnelAddress && p.Source != p.Endpoint && p.Source != p.DNS
}

func (p policyPlan) name() string  { return "tv" + p.Token[:12] }
func (p policyPlan) table() string { return "tunvi_" + p.Token }
func (p policyPlan) mark() uint32  { return binary.BigEndian.Uint32(p.token()[4:]) | (1 << 31) }
func (p policyPlan) relayTable() int {
	return int(binary.BigEndian.Uint32(p.token())&0x1ffffffe) + 1024
}
func (p policyPlan) captureTable() int { return p.relayTable() + 1 }

func writePlan(p policyPlan) error {
	if !p.valid() {
		return errUnsupported
	}
	f, err := os.CreateTemp(runDir, "plan-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(p)
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), planPath)
}

func readPlan() (policyPlan, error) {
	var p policyPlan
	info, err := os.Lstat(planPath)
	if err != nil {
		return p, err
	}
	if !trustedPath(planPath, 0) || info.Size() > 4096 || info.Mode().Perm() != 0600 {
		return p, errUnsupported
	}
	raw, err := os.ReadFile(planPath)
	if err != nil || json.Unmarshal(raw, &p) != nil || !p.valid() {
		return policyPlan{}, errUnsupported
	}
	return p, nil
}

func simpleInterface(name string) bool {
	return name != "" && len(name) < unix.IFNAMSIZ && !strings.ContainsFunc(name, func(c rune) bool {
		return !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-' || c == '.')
	})
}

func ipv4Unicast(a netip.Addr) bool { return a.Is4() && a.IsGlobalUnicast() }
func ipv4(ip net.IP) netip.Addr {
	a, _ := netip.AddrFromSlice(ip)
	return a.Unmap()
}

func (p policyPlan) rules() []netlink.Rule {
	relay, capture := netlink.NewRule(), netlink.NewRule()
	relay.Priority, capture.Priority = 90, 91
	relay.Table, capture.Table = p.relayTable(), p.captureTable()
	mask := ^uint32(0)
	relay.Mark, relay.Mask = p.mark(), &mask
	for _, r := range []*netlink.Rule{relay, capture} {
		r.Family, r.Protocol = unix.AF_INET, ownProtocol
	}
	return []netlink.Rule{*relay, *capture}
}

func (p policyPlan) routes() []netlink.Route {
	return []netlink.Route{
		{Table: p.relayTable(), Type: unix.RTN_UNREACHABLE, Family: unix.AF_INET, Protocol: ownProtocol,
			Dst: &net.IPNet{IP: net.IPv4zero, Mask: net.CIDRMask(0, 32)}},
		{Table: p.relayTable(), Type: unix.RTN_UNICAST, Family: unix.AF_INET, Protocol: ownProtocol,
			LinkIndex: p.Uplink, Dst: &net.IPNet{IP: net.IP(p.Endpoint.AsSlice()), Mask: net.CIDRMask(32, 32)},
			Src: net.IP(p.Source.AsSlice()), Gw: net.IP(p.Gateway.AsSlice())},
		{Table: p.captureTable(), Type: unix.RTN_UNICAST, Family: unix.AF_INET, Protocol: ownProtocol,
			LinkIndex: p.TUN, Src: net.IP(tunnelAddress.AsSlice()), Scope: netlink.SCOPE_LINK},
	}
}

func defaultRule(family, priority, table int, protocol uint8) netlink.Rule {
	r := netlink.NewRule()
	r.Family, r.Priority, r.Table, r.Protocol = family, priority, table, protocol
	return *r
}

func checkRules(h *netlink.Handle, p *policyPlan) bool {
	for _, family := range []int{unix.AF_INET, unix.AF_INET6} {
		want := []netlink.Rule{
			defaultRule(family, 0, unix.RT_TABLE_LOCAL, 0),
			defaultRule(family, 32766, unix.RT_TABLE_MAIN, 0),
		}
		if family == unix.AF_INET {
			want = append(want, defaultRule(family, 32767, unix.RT_TABLE_DEFAULT, 0))
			if p != nil {
				want = append(want, p.rules()...)
			}
		}
		got, err := h.RuleList(family)
		if err != nil || len(got) != len(want) {
			return false
		}
		// Older kernels omit FRA_PROTOCOL on their built-in default rules.
		for i := range got {
			if got[i].Protocol == unix.RTPROT_KERNEL {
				got[i].Protocol = 0
			}
		}
		for _, rule := range want {
			if !slices.ContainsFunc(got, func(r netlink.Rule) bool { return reflect.DeepEqual(r, rule) }) {
				return false
			}
		}
	}
	return true
}

func getRoutes(h *netlink.Handle, table int) ([]netlink.Route, error) {
	return h.RouteListFiltered(unix.AF_INET, &netlink.Route{Table: table}, netlink.RT_FILTER_TABLE)
}

func isDefaultRoute(r netlink.Route) bool {
	if r.Dst == nil {
		return true
	}
	ones, bits := r.Dst.Mask.Size()
	return ones == 0 && bits == 32 && r.Dst.IP.Equal(net.IPv4zero)
}

func physicalRoute(h *netlink.Handle, endpoint netip.Addr) (netlink.Route, string, error) {
	main, err := getRoutes(h, unix.RT_TABLE_MAIN)
	if err != nil {
		return netlink.Route{}, "", err
	}
	var defaults []netlink.Route
	for _, r := range main {
		if isDefaultRoute(r) {
			defaults = append(defaults, r)
		}
	}
	if len(defaults) != 1 || !ipv4Unicast(ipv4(defaults[0].Gw)) || defaults[0].Type != unix.RTN_UNICAST {
		return netlink.Route{}, "", errUnsupported
	}
	uid := uint32(0)
	routes, err := h.RouteGetWithOptions(net.IP(endpoint.AsSlice()), &netlink.RouteGetOptions{UID: &uid})
	if err != nil || len(routes) != 1 {
		return netlink.Route{}, "", errUnsupported
	}
	r := routes[0]
	if r.LinkIndex != defaults[0].LinkIndex || !r.Gw.Equal(defaults[0].Gw) || r.Type != unix.RTN_UNICAST ||
		!ipv4Unicast(ipv4(r.Src)) || r.Encap != nil || r.Via != nil || len(defaults[0].MultiPath) != 0 ||
		defaults[0].Encap != nil || defaults[0].Via != nil || !physicalLink(h, r.LinkIndex, 0) {
		return netlink.Route{}, "", errUnsupported
	}
	link, err := h.LinkByIndex(r.LinkIndex)
	if err != nil {
		return netlink.Route{}, "", err
	}
	return r, link.Attrs().Name, nil
}

func physicalLink(h *netlink.Handle, uplink, tun int) bool {
	links, err := h.LinkList()
	if err != nil {
		return false
	}
	found := false
	for _, link := range links {
		a := link.Attrs()
		switch {
		case a.Index == uplink:
			found = link.Type() == "device" && a.EncapType == "ether" && a.MasterIndex == 0 &&
				a.Flags&net.FlagUp != 0 && simpleInterface(a.Name) && looseRPF(a.Name)
		case a.Index == tun || a.Flags&net.FlagLoopback != 0:
		case a.Flags&net.FlagUp != 0:
			return false
		}
	}
	return found
}

func looseRPF(name string) bool {
	read := func(key string) (int, error) {
		b, err := os.ReadFile("/proc/sys/net/ipv4/conf/" + key + "/rp_filter")
		if err != nil {
			return 0, err
		}
		return strconv.Atoi(strings.TrimSpace(string(b)))
	}
	global, e1 := read("all")
	link, e2 := read(name)
	return e1 == nil && e2 == nil && max(global, link) != 1
}

func nftBinary() string {
	for _, path := range []string{"/usr/sbin/nft", "/usr/bin/nft"} {
		if trustedPath(path, 0) {
			return path
		}
	}
	return ""
}

func nft(ctx context.Context, path, input string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if path == "" {
		return nil, errUnsupported
	}
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Dir, cmd.Env, cmd.Stdin = "/", []string{"LANG=C", "LC_ALL=C"}, strings.NewReader(input)
	return cmd.Output()
}

func (p policyPlan) guard() string {
	// install in a single nft transaction. Output protects existing sockets
	// as well as new ones; postrouting repeats the check after route changes.
	// No routed IPv6 is permitted. No private mark is ever passed to the app.
	var b strings.Builder
	fmt.Fprintf(&b, "create table inet %s\n", p.table())
	for _, hook := range []struct {
		name     string
		priority int
	}{{"output", -300}, {"postrouting", 300}} {
		fmt.Fprintf(&b, "add chain inet %[1]s %[2]s { type filter hook %[2]s priority %[3]d; policy drop; }\n", p.table(), hook.name, hook.priority)
		fmt.Fprintf(&b, "add rule inet %s %s oifname \"lo\" accept\n", p.table(), hook.name)
		fmt.Fprintf(&b, "add rule inet %s %s meta nfproto ipv4 oif %d oifname %q accept\n", p.table(), hook.name, p.TUN, p.name())
		fmt.Fprintf(&b, "add rule inet %s %s oif %d oifname %q meta mark %#x meta skuid 0 ip saddr %s ip daddr %s tcp dport %d accept\n",
			p.table(), hook.name, p.Uplink, p.UplinkName, p.mark(), p.Source, p.Endpoint, EndpointPort)
	}
	fmt.Fprintf(&b, "add chain inet %s forward { type filter hook forward priority -300; policy drop; }\n", p.table())
	return b.String()
}

type nftEntry map[string]struct {
	Family string
	Table  string
	Name   string
}

func nftEntries(raw []byte) ([]nftEntry, error) {
	var dump struct{ Nftables []nftEntry }
	err := json.Unmarshal(raw, &dump)
	if err != nil || len(dump.Nftables) == 0 || len(dump.Nftables[0]) != 1 {
		return nil, errUnsupported
	}
	if _, metadata := dump.Nftables[0]["metainfo"]; !metadata {
		return nil, errUnsupported
	}
	return dump.Nftables[1:], nil
}

func legacyFirewallClear() bool {
	for _, f := range []string{"ip_tables_names", "ip6_tables_names", "arp_tables_names", "ebtables_names"} {
		b, err := os.ReadFile("/proc/net/" + f)
		if err != nil && !errors.Is(err, os.ErrNotExist) || len(bytes.TrimSpace(b)) != 0 {
			return false
		}
	}
	return true
}

type policyOwner struct {
	h             *netlink.Handle
	nft           string
	plan          policyPlan
	tun           *TUNPackets
	resolver      *resolver
	guardSnapshot []byte
	mainSnapshot  []netlink.Route
	localSnapshot []netlink.Route
}

func openPolicy() (*policyOwner, error) {
	h, err := netlink.NewHandle(unix.NETLINK_ROUTE)
	if err != nil {
		return nil, err
	}
	if err := h.SetSocketTimeout(600 * time.Millisecond); err != nil {
		h.Close()
		return nil, err
	}
	return &policyOwner{h: h, nft: nftBinary()}, nil
}

func (o *policyOwner) close() {
	if o.resolver != nil {
		o.resolver.conn.Close()
	}
	o.h.Close()
}

func (o *policyOwner) setup(ctx context.Context, endpoint, dns netip.Addr) error {
	raw, err := nft(ctx, o.nft, "", "-j", "list", "ruleset")
	entries, parseErr := nftEntries(raw)
	if err != nil || parseErr != nil || len(entries) != 0 || !legacyFirewallClear() || !checkRules(o.h, nil) {
		return errUnsupported
	}
	if o.resolver, err = openResolver(ctx); err != nil || o.resolver.verify(ctx, 0, netip.Addr{}) != nil {
		return errUnsupported
	}
	route, name, err := physicalRoute(o.h, endpoint)
	if err != nil || ctx.Err() != nil || endpoint == dns {
		return errUnsupported
	}
	// Detect local/loopback targets before introducing the capture rule.
	for _, addr := range []netip.Addr{dns, tunnelAddress} {
		r, err := o.h.RouteGet(net.IP(addr.AsSlice()))
		if err != nil || len(r) != 1 || r[0].Type != unix.RTN_UNICAST || r[0].LinkIndex != route.LinkIndex {
			return errUnsupported
		}
	}
	var token [8]byte
	if _, err := rand.Read(token[:]); err != nil {
		return err
	}
	plan := policyPlan{Token: hex.EncodeToString(token[:]), Uplink: route.LinkIndex, UplinkName: name,
		Endpoint: endpoint, Source: ipv4(route.Src), Gateway: ipv4(route.Gw), DNS: dns}
	for _, table := range []int{plan.captureTable(), plan.relayTable()} {
		routes, err := getRoutes(o.h, table)
		if err != nil || len(routes) != 0 {
			return errUnsupported
		}
	}
	tun, actual, err := openOwnedTUN(plan.name())
	if err != nil {
		return err
	}
	o.tun = tun
	link, err := o.h.LinkByName(actual)
	if err != nil || actual != plan.name() {
		return errUnsupported
	}
	plan.TUN = link.Attrs().Index
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err := writePlan(plan); err != nil {
		return err
	}
	o.plan = plan
	if _, err := nft(ctx, o.nft, plan.guard(), "-f", "-"); err != nil {
		return err
	}
	if o.guardSnapshot, err = nft(ctx, o.nft, "", "-j", "-a", "list", "ruleset"); err != nil || !onlyGuard(o.guardSnapshot, plan) {
		return errUnsupported
	}
	if ctx.Err() != nil || o.h.LinkSetMTU(link, tunnelMTU) != nil ||
		o.h.AddrAdd(link, &netlink.Addr{IPNet: &net.IPNet{IP: net.IP(tunnelAddress.AsSlice()), Mask: net.CIDRMask(32, 32)}, Flags: unix.IFA_F_NOPREFIXROUTE}) != nil ||
		o.h.LinkSetUp(link) != nil {
		return errUnsupported
	}
	for _, route := range plan.routes() {
		if ctx.Err() != nil || o.h.RouteAdd(&route) != nil {
			return errUnsupported
		}
	}
	for _, rule := range plan.rules() {
		if ctx.Err() != nil || o.h.RuleAdd(&rule) != nil {
			return errUnsupported
		}
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	plan.DNSPending = true
	if err := writePlan(plan); err != nil {
		return err
	}
	o.plan = plan
	if err := o.resolver.configure(ctx, plan.TUN, dns); err != nil {
		return err
	}
	if o.mainSnapshot, err = getRoutes(o.h, unix.RT_TABLE_MAIN); err != nil {
		return err
	}
	if o.localSnapshot, err = getRoutes(o.h, unix.RT_TABLE_LOCAL); err != nil {
		return err
	}
	return o.verify(ctx)
}

func onlyGuard(raw []byte, p policyPlan) bool {
	entries, err := nftEntries(raw)
	if err != nil || len(entries) != 10 { // table, three chains, six rules
		return false
	}
	for _, entry := range entries {
		if len(entry) != 1 {
			return false
		}
		for typ, item := range entry {
			if item.Family != "inet" || !(typ == "table" && item.Name == p.table() ||
				(typ == "chain" || typ == "rule") && item.Table == p.table()) {
				return false
			}
		}
	}
	return true
}

func routeEqual(got, want netlink.Route) bool {
	for _, r := range []*netlink.Route{&got, &want} {
		if isDefaultRoute(*r) {
			r.Dst = nil
		}
	}
	return got.Equal(want)
}

// repair restores the routes that the kernel drops together with an uplink. It
// changes only objects of the plan, and the guard was in place all the time.
func (o *policyOwner) repair(ctx context.Context) {
	for _, route := range o.plan.routes() {
		if ctx.Err() == nil {
			_ = o.h.RouteReplace(&route) // verify decides whether it worked
		}
	}
}

func (o *policyOwner) verify(ctx context.Context) error {
	p := o.plan
	raw, err := nft(ctx, o.nft, "", "-j", "-a", "list", "ruleset")
	if err != nil || !bytes.Equal(raw, o.guardSnapshot) || !legacyFirewallClear() ||
		!checkRules(o.h, &p) || !physicalLink(o.h, p.Uplink, p.TUN) {
		return errUnsupported
	}
	for _, baseline := range []struct {
		table  int
		routes []netlink.Route
	}{{unix.RT_TABLE_MAIN, o.mainSnapshot}, {unix.RT_TABLE_LOCAL, o.localSnapshot}} {
		got, err := getRoutes(o.h, baseline.table)
		if err != nil || len(got) != len(baseline.routes) {
			return errUnsupported
		}
		for _, route := range baseline.routes {
			if !slices.ContainsFunc(got, func(r netlink.Route) bool { return routeEqual(r, route) }) {
				return errUnsupported
			}
		}
	}
	uplink, err := o.h.LinkByIndex(p.Uplink)
	if err != nil || uplink.Attrs().Name != p.UplinkName {
		return errUnsupported
	}
	link, err := o.h.LinkByIndex(p.TUN)
	if err != nil || link.Attrs().Name != p.name() || link.Attrs().Flags&net.FlagUp == 0 || link.Attrs().MTU != tunnelMTU {
		return errUnsupported
	}
	for _, table := range []int{p.relayTable(), p.captureTable()} {
		got, err := getRoutes(o.h, table)
		want := slices.DeleteFunc(p.routes(), func(r netlink.Route) bool { return r.Table != table })
		if err != nil || len(got) != len(want) {
			return errUnsupported
		}
		for _, route := range want {
			if !slices.ContainsFunc(got, func(r netlink.Route) bool { return routeEqual(r, route) }) {
				return errUnsupported
			}
		}
	}
	for _, dest := range []netip.Addr{p.Endpoint, p.DNS} {
		routes, err := o.h.RouteGet(net.IP(dest.AsSlice()))
		if err != nil || len(routes) != 1 || routes[0].LinkIndex != p.TUN || ipv4(routes[0].Src) != tunnelAddress {
			return errUnsupported
		}
	}
	routes, err := o.h.RouteGetWithOptions(net.IP(p.Endpoint.AsSlice()), &netlink.RouteGetOptions{Mark: p.mark()})
	if err != nil || len(routes) != 1 || routes[0].LinkIndex != p.Uplink || ipv4(routes[0].Gw) != p.Gateway || ipv4(routes[0].Src) != p.Source {
		return errUnsupported
	}
	return o.resolver.verify(ctx, p.TUN, p.DNS)
}
