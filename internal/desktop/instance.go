//go:build !android && !ios

package desktop

import (
	"net"
	"os"
	"path/filepath"
	"time"
)

// Instance makes the app run once per user. An app that lives in the tray has
// no window, so starting it again has to open that one rather than a copy.
type Instance struct{ listener net.Listener }

// Claim reports nil when another instance runs; that one was asked to open its
// window. Sockets are not available everywhere: then Claim returns the error
// together with a usable Instance.
func Claim(socket string, open func()) (*Instance, error) {
	if conn, err := net.DialTimeout("unix", socket, time.Second); err == nil {
		return nil, conn.Close()
	}
	if err := os.MkdirAll(filepath.Dir(socket), 0o700); err != nil {
		return &Instance{}, err
	}
	// Nobody answered: a file that is still there belongs to a crashed process.
	_ = os.Remove(socket)
	listener, err := net.Listen("unix", socket)
	if err != nil {
		return &Instance{}, err
	}
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			_ = conn.Close()
			open()
		}
	}()
	return &Instance{listener}, nil
}

// Close lets the next start become the running instance.
func (i *Instance) Close() {
	if i.listener != nil {
		_ = i.listener.Close()
	}
}
