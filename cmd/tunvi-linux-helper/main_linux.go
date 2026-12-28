//go:build linux && !android && (amd64 || arm64)

// The helper is an opt-in preview. It is invoked by pkexec for one control
// peer, or by the boot-local recovery timer after abnormal termination.
package main

import (
	"context"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/honorens/tunvi/internal/vpn/linux"
)

func main() {
	if os.Geteuid() != 0 {
		os.Exit(1)
	}
	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP)
	defer cancel()
	if len(os.Args) == 3 && os.Args[1] == "--check-dns" && os.Getenv("PKEXEC_UID") == "" {
		if _, err := linux.ParsePreviewDNS(os.Args[2]); err != nil {
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 2 && os.Args[1] == "--recover" && os.Getenv("PKEXEC_UID") == "" {
		recovery, stop := context.WithTimeout(ctx, 10*time.Second)
		err := linux.RecoverPrivileged(recovery)
		stop()
		if err != nil {
			os.Exit(1)
		}
		return
	}
	if len(os.Args) != 1 {
		os.Exit(1)
	}
	uid, ok := invokingUID(os.Getenv("PKEXEC_UID"))
	if !ok {
		os.Exit(1)
	}
	channel, err := linux.TakeHelperControl(os.Stdin, uid)
	if err != nil {
		os.Exit(1)
	}
	if !linux.ServePrivileged(ctx, channel) {
		os.Exit(1)
	}
}

func invokingUID(text string) (uint32, bool) {
	uid, err := strconv.ParseUint(text, 10, 32)
	return uint32(uid), err == nil && uid != 0 && uid != uint64(^uint32(0)) && strconv.FormatUint(uid, 10) == text
}
