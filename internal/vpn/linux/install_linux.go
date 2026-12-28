//go:build linux && !android && (amd64 || arm64)

package linux

import (
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

const (
	PkexecPath = "/usr/bin/pkexec"
	HelperPath = "/usr/libexec/tunvi-linux-helper"
	gatePath   = "/etc/tunvi/linux-vpn.enabled"
	runDir     = "/run/tunvi-linux-vpn"
	planPath   = runDir + "/session"
)

var errUnsupported = errors.New("unsupported Linux VPN environment")

// trustedPath disallows caller-controlled executables and configuration. The
// absolute paths and every parent component must be owned and writable only
// by root. In particular no symlinks, user PATH, or LD_* settings are used.
func trustedPath(path string, kind os.FileMode) bool {
	if !filepath.IsAbs(path) || path != filepath.Clean(path) {
		return false
	}
	for {
		info, err := os.Lstat(path)
		if err != nil || info.Mode().Type() != kind || info.Mode().Perm()&0022 != 0 ||
			info.Sys().(*syscall.Stat_t).Uid != 0 {
			return false
		}
		if path == "/" {
			return true
		}
		path, kind = filepath.Dir(path), os.ModeDir
	}
}

func gateDNS() (netip.Addr, error) {
	if !trustedPath(gatePath, 0) {
		return netip.Addr{}, errUnsupported
	}
	st, err := os.Stat(gatePath)
	if err != nil || st.Size() > 64 {
		return netip.Addr{}, errUnsupported
	}
	raw, err := os.ReadFile(gatePath)
	if err != nil {
		return netip.Addr{}, errUnsupported
	}
	return ParsePreviewDNS(strings.TrimSpace(string(raw)))
}

// ParsePreviewDNS validates the administrator's controlled resolver address.
func ParsePreviewDNS(address string) (netip.Addr, error) {
	ip, err := netip.ParseAddr(address)
	if err != nil || !validEndpoint(ip) {
		return netip.Addr{}, errUnsupported
	}
	return ip, nil
}

func installed() bool {
	_, err := gateDNS()
	return err == nil && os.Geteuid() != 0 && trustedPath(PkexecPath, 0) && trustedPath(HelperPath, 0)
}

func hostNamespace() bool {
	for _, ns := range []string{"net", "user", "mnt"} {
		current, err := os.Stat("/proc/self/ns/" + ns)
		init, initErr := os.Stat("/proc/1/ns/" + ns)
		if err != nil || initErr != nil || !os.SameFile(current, init) {
			return false
		}
	}
	return true
}

func openLock() (*os.File, error) {
	if err := os.Mkdir(runDir, 0755); err != nil && !errors.Is(err, os.ErrExist) {
		return nil, err
	}
	if !trustedPath(runDir, os.ModeDir) {
		return nil, errUnsupported
	}
	fd, err := unix.Open(runDir+"/lock", unix.O_RDWR|unix.O_CREAT|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0600)
	if err != nil {
		return nil, err
	}
	lock := os.NewFile(uintptr(fd), "tunvi-linux-lock")
	if !trustedPath(runDir+"/lock", 0) {
		lock.Close()
		return nil, errUnsupported
	}
	if err := unix.Flock(fd, unix.LOCK_EX|unix.LOCK_NB); err != nil {
		lock.Close()
		return nil, err
	}
	return lock, nil
}
