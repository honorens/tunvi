//go:build !android && !ios

package desktop

import (
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Instance makes the app run once per user. An app that lives in the tray has
// no window, so starting it again has to open that one rather than a copy.
type Instance struct {
	listener *net.UnixListener
	lock     *os.File
	socket   string
	done     chan struct{}
	close    sync.Once
}

// Claim either owns the launch socket or forwards the requested URL (empty
// for a normal launch) to the owner. A file lock serializes startup and stale
// socket removal; the OS releases it even if the owner crashes.
func Claim(socket, launch string, open func(string)) (*Instance, error) {
	if err := os.MkdirAll(filepath.Dir(socket), 0o700); err != nil {
		return &Instance{}, err
	}
	lock, err := os.OpenFile(socket+".lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return &Instance{}, err
	}
	defer func() {
		if lock != nil {
			_ = lock.Close()
		}
	}()
	deadline := time.Now().Add(3 * time.Second)
	for {
		acquired, err := lockInstance(lock)
		if err != nil {
			return &Instance{}, err
		}
		if acquired {
			break
		}
		conn, err := net.DialTimeout("unix", socket, 100*time.Millisecond)
		if err == nil {
			_ = conn.SetWriteDeadline(deadline)
			_, err = io.WriteString(conn, launch)
			_ = conn.Close()
			return nil, err
		}
		if time.Now().After(deadline) {
			return nil, err // a live owner is holding the lock
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err := os.Remove(socket); err != nil && !errors.Is(err, os.ErrNotExist) {
		return &Instance{}, err
	}
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: socket, Net: "unix"})
	if err != nil {
		return &Instance{}, err
	}
	// Windows does not unlink an AF_UNIX pathname when its listener closes.
	listener.SetUnlinkOnClose(false)
	if err := os.Chmod(socket, 0o600); err != nil {
		_ = listener.Close()
		_ = os.Remove(socket)
		return &Instance{}, err
	}
	i := &Instance{listener: listener, lock: lock, socket: socket, done: make(chan struct{})}
	lock = nil
	go func() {
		defer close(i.done)
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			_ = conn.SetReadDeadline(time.Now().Add(time.Second))
			data, err := io.ReadAll(io.LimitReader(conn, maxLaunchURL+1))
			_ = conn.Close()
			if err == nil && len(data) <= maxLaunchURL {
				open(string(data))
			}
		}
	}()
	return i, nil
}

// Close lets the next start become the running instance.
func (i *Instance) Close() {
	i.close.Do(func() {
		if i.listener == nil {
			return
		}
		_ = i.listener.Close()
		<-i.done
		_ = os.Remove(i.socket)
		_ = i.lock.Close()
	})
}

const maxLaunchURL = 16 << 10

// LaunchURL extracts one protocol URL without interpreting arbitrary argv as
// raw profiles. The invite parser validates its contents before import.
func LaunchURL(args []string) string {
	for _, arg := range args {
		const prefix = "tunvi:"
		if len(arg) > len(prefix) && len(arg) <= maxLaunchURL && strings.EqualFold(arg[:len(prefix)], prefix) {
			return prefix + arg[len(prefix):]
		}
	}
	return ""
}
