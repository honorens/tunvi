package nearby

import (
	"net"
	"net/netip"
	"slices"
)

// Interfaces implements Networks on systems that let Go list the interfaces.
// Android does not.
func Interfaces() []netip.Prefix {
	interfaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	var prefixes []netip.Prefix
	for _, i := range interfaces {
		if i.Flags&net.FlagUp == 0 || i.Flags&(net.FlagLoopback|net.FlagPointToPoint) != 0 {
			continue
		}
		addresses, err := i.Addrs()
		if err != nil {
			continue
		}
		for _, address := range addresses {
			if prefix, err := netip.ParsePrefix(address.String()); err == nil {
				prefixes = append(prefixes, prefix)
			}
		}
	}
	return prefixes
}

// local keeps the private IPv4 networks that have room for another device.
func local(prefixes []netip.Prefix) []netip.Prefix {
	var result []netip.Prefix
	for _, p := range prefixes {
		p = netip.PrefixFrom(p.Addr().Unmap(), p.Bits())
		if a := p.Addr(); a.Is4() && (a.IsPrivate() || a.IsLinkLocalUnicast()) && p.Bits() >= 0 && p.Bits() <= 30 {
			result = append(result, p)
		}
	}
	return result
}

// hosts lists the other addresses of the networks. Those close to the own
// address come first: home routers hand out neighboring ones.
func hosts(own []netip.Prefix) []netip.Addr {
	var result []netip.Addr
	seen := make(map[netip.Addr]bool)
	for _, p := range own {
		seen[p.Addr()] = true
	}
	for _, p := range own {
		network := netip.PrefixFrom(p.Addr(), max(p.Bits(), 32-maxHostBits)).Masked()
		var first, last netip.Addr
		var candidates []netip.Addr
		for a := network.Addr(); network.Contains(a); a = a.Next() {
			if !first.IsValid() {
				first = a
			}
			last = a
			candidates = append(candidates, a)
		}
		index := number(p.Addr())
		slices.SortStableFunc(candidates, func(a, b netip.Addr) int {
			return distance(number(a), index) - distance(number(b), index)
		})
		for _, a := range candidates {
			if a != first && a != last && !seen[a] {
				seen[a] = true
				result = append(result, a)
			}
		}
	}
	return result
}

func number(a netip.Addr) int {
	b := a.As4()
	return int(b[0])<<24 | int(b[1])<<16 | int(b[2])<<8 | int(b[3])
}

func distance(a, b int) int { return max(a-b, b-a) }

func isLocal(address net.Addr) bool {
	remote, err := netip.ParseAddrPort(address.String())
	if err != nil {
		return false
	}
	a := remote.Addr().Unmap()
	return a.IsPrivate() || a.IsLinkLocalUnicast() || a.IsLoopback()
}
