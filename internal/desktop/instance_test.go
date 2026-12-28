//go:build !android && !ios

package desktop

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestSecondInstanceOpensTheFirst(t *testing.T) {
	dir, err := os.MkdirTemp("", "tunvi") // t.TempDir can exceed the length of a socket path
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	socket := filepath.Join(dir, "app.sock")
	opened := make(chan struct{}, 1)
	first, err := Claim(socket, func() { opened <- struct{}{} })
	if err != nil || first == nil {
		t.Fatalf("could not start: %v", err)
	}
	if second, err := Claim(socket, func() {}); second != nil || err != nil {
		t.Fatalf("a second instance started: %v", err)
	}
	select {
	case <-opened:
	case <-time.After(5 * time.Second):
		t.Fatal("the running instance was not asked to open")
	}
	first.Close()
	// A crashed instance leaves its file behind.
	if err := os.WriteFile(socket, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	next, err := Claim(socket, func() {})
	if err != nil || next == nil {
		t.Fatalf("could not start again: %v", err)
	}
	next.Close()
}
