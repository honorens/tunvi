package windows

import (
	"errors"
	"net/netip"
)

// acceptanceDNS validates the values from the protected SCM service key.
// A resolver address on its own never enables native network mutations.
func acceptanceDNS(mode uint32, text string) (netip.Addr, error) {
	switch mode {
	case 0:
		return netip.Addr{}, nil
	case 1:
		dns, err := netip.ParseAddr(text)
		if err != nil || !dns.Is4() || !dns.IsGlobalUnicast() || dns.String() != text {
			return netip.Addr{}, errors.New("native acceptance requires a canonical unicast IPv4 ProbeDNS")
		}
		return dns, nil
	default:
		return netip.Addr{}, errors.New("invalid native acceptance opt-in")
	}
}
