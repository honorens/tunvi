//go:build windows && !tunvi_windows_vpn

package windows

// Plain development builds set up and share servers, but have no VPN.
var embeddedArchive []byte
